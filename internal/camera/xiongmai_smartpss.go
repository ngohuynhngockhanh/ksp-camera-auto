package camera

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/xiongmai"
)

// Compile-time interface conformance checks for all 9 SmartPSS / NVR Superpower
// interfaces supported by *xiongmaiCamera. (ImouPTZExtrasManager is intentionally
// omitted — not applicable to Xiongmai/XMEye.)
var (
	_ PTZPresetManager           = (*xiongmaiCamera)(nil)
	_ HDDHealthDevice            = (*xiongmaiCamera)(nil)
	_ SystemTelemetryDevice      = (*xiongmaiCamera)(nil)
	_ SMDManager                 = (*xiongmaiCamera)(nil)
	_ DeterrenceManager          = (*xiongmaiCamera)(nil)
	_ NVRChannelManager          = (*xiongmaiCamera)(nil)
	_ DeviceLogReader            = (*xiongmaiCamera)(nil)
	_ UsersSessionsManager       = (*xiongmaiCamera)(nil)
	_ ConfigBackupRestoreManager = (*xiongmaiCamera)(nil)
)

// discoverXiongmaiUDP indirection allows deterministic unit testing of LAN
// discovery while defaulting to xiongmai.DiscoverUDP (UDP :34569 Sofia 1530/1531).
var discoverXiongmaiUDP = xiongmai.DiscoverUDP

// ============================================================================
// 1. PTZ Presets List (/api/ptz/presets)
// ============================================================================

func (x *xiongmaiCamera) GetPTZPresets(ctx context.Context, channel int) ([]PTZPresetInfo, error) {
	ch, err := x.xiongmaiChannel(channel)
	if err != nil {
		return nil, err
	}
	presets, err := x.client.GetPTZPresets(ctx, ch)
	if err != nil {
		return nil, wrapXiongmaiErr("GetPTZPresets", err)
	}
	out := make([]PTZPresetInfo, 0, len(presets))
	for _, p := range presets {
		out = append(out, PTZPresetInfo{
			Index:    p.Index,
			Name:     p.Name,
			StayTime: p.StayTime,
			Speed:    p.Speed,
			Enabled:  p.Enabled,
		})
	}
	return out, nil
}

// ============================================================================
// 2. Honest HDD Health (StorageInfo — SmartSupported: false)
// ============================================================================

func formatXiongmaiDiskHealthReason(d xiongmai.DiskHealthInfo) string {
	var parts []string
	if r := strings.TrimSpace(d.HealthReason); r != "" {
		parts = append(parts, r)
	}
	parts = append(parts, fmt.Sprintf("status=%d, mode=%s, free=%dMB", d.Status, d.WorkMode, d.FreeMB))
	startTS := d.OldStartTime
	if startTS == "" {
		startTS = d.NewStartTime
	}
	endTS := d.NewEndTime
	if endTS == "" {
		endTS = d.OldEndTime
	}
	if startTS != "" || endTS != "" {
		parts = append(parts, fmt.Sprintf("rec=%s..%s", startTS, endTS))
	}
	return strings.Join(parts, "; ")
}

func (x *xiongmaiCamera) GetHDDHealth(ctx context.Context) ([]HDDHealthInfo, error) {
	disks, err := x.client.GetDiskHealth(ctx)
	if err != nil {
		return nil, wrapXiongmaiErr("GetDiskHealth", err)
	}
	out := make([]HDDHealthInfo, 0, len(disks))
	for _, d := range disks {
		lowerModel := strings.ToLower(d.Model)
		lowerName := strings.ToLower(d.Name)
		isSD := strings.Contains(lowerModel, "sd") ||
			strings.Contains(lowerModel, "mmc") ||
			strings.Contains(lowerName, "mmc")
		out = append(out, HDDHealthInfo{
			Name:           d.Name,
			Model:          d.Model,
			Serial:         d.Serial,
			WorkGroup:      d.WorkMode,
			CapacityMB:     d.CapacityMB,
			UsedMB:         d.UsedMB,
			Health:         d.Health,
			HealthReason:   formatXiongmaiDiskHealthReason(d),
			SmartSupported: false,
			IsSD:           isSD,
			Attributes:     []dahua.SMARTAttribute{},
		})
	}
	return out, nil
}

// ============================================================================
// 3. System Telemetry (SystemInfo DeviceRunTime*60, Model, Serial, Firmware; CPU/RAM=0)
// ============================================================================

func (x *xiongmaiCamera) GetSystemTelemetry(ctx context.Context) (SystemTelemetryInfo, error) {
	sys, err := x.client.GetSystemInfo(ctx)
	if err != nil {
		return SystemTelemetryInfo{}, wrapXiongmaiErr("GetSystemInfo", err)
	}
	uptimeSec := int64(sys.DeviceRunTimeMin) * 60
	if up, uerr := x.client.GetUptime(ctx); uerr == nil && up > 0 {
		uptimeSec = int64(up / time.Second)
	}
	if uptimeSec < 0 {
		uptimeSec = 0
	}
	devType := strings.TrimSpace(sys.DeviceModel)
	if devType == "" {
		devType = strings.TrimSpace(sys.Hardware)
	}
	return SystemTelemetryInfo{
		CPUUsagePercent:   0,
		MemoryTotalMB:     0,
		MemoryFreeMB:      0,
		MemoryUsedMB:      0,
		MemoryUsedPercent: 0,
		UptimeSeconds:     uptimeSec,
		SerialNumber:      sys.SerialNo,
		DeviceType:        devType,
		FirmwareVersion:   sys.SoftWareVersion,
		Processor:         sys.Hardware,
	}, nil
}

// ============================================================================
// 4. Smart Motion Detection (IPC HumanDetection + NVR Analyze / CarShape)
// ============================================================================

func mapXiongmaiSMDToInfo(s xiongmai.SMDConfig) SMDConfigInfo {
	return SMDConfigInfo{
		Enabled:     s.Enabled,
		Sensitivity: s.Sensitivity,
		Human:       s.Human,
		Vehicle:     s.Vehicle,
		Animal:      false,
		Supported:   s.Supported,
		TableName:   s.TableName,
	}
}

func (x *xiongmaiCamera) GetSMD(ctx context.Context, channel int) (SMDConfigInfo, error) {
	ch, err := x.xiongmaiChannel(channel)
	if err != nil {
		return SMDConfigInfo{}, err
	}
	s, err := x.client.GetSMD(ctx, ch)
	if err != nil {
		return SMDConfigInfo{}, wrapXiongmaiErr("GetSMD", err)
	}
	return mapXiongmaiSMDToInfo(s), nil
}

func (x *xiongmaiCamera) SetSMD(ctx context.Context, channel int, req SMDConfigUpdate) (SMDConfigInfo, error) {
	ch, err := x.xiongmaiChannel(channel)
	if err != nil {
		return SMDConfigInfo{}, err
	}
	if req.Sensitivity != nil {
		switch strings.ToLower(strings.TrimSpace(*req.Sensitivity)) {
		case "low", "middle", "medium", "normal", "high":
		default:
			return SMDConfigInfo{}, fmt.Errorf("sensitivity %q must be Low, Middle, or High: %w", *req.Sensitivity, ErrInvalidParam)
		}
	}
	s, err := x.client.SetSMD(ctx, ch, xiongmai.SMDConfigUpdate{
		Enabled:     req.Enabled,
		Sensitivity: req.Sensitivity,
		Human:       req.Human,
		Vehicle:     req.Vehicle,
	})
	if err != nil {
		return SMDConfigInfo{}, wrapXiongmaiErr("SetSMD", err)
	}
	return mapXiongmaiSMDToInfo(s), nil
}

// ============================================================================
// 5. Active Deterrence (Camera.WhiteLight + SupportAlarmVoiceTips)
// ============================================================================

func mapXiongmaiDeterrenceToInfo(st xiongmai.DeterrenceState) DeterrenceInfo {
	return DeterrenceInfo{
		Supported:        st.Supported,
		SupportedLight:   st.SupportedLight,
		SupportedSpeaker: st.SupportedSpeaker,
		LightOn:          st.LightOn,
		SpeakerOn:        st.SpeakerOn,
	}
}

func (x *xiongmaiCamera) GetDeterrence(ctx context.Context, channel int) (DeterrenceInfo, error) {
	ch, err := x.xiongmaiChannel(channel)
	if err != nil {
		return DeterrenceInfo{}, err
	}
	st, err := x.client.GetDeterrence(ctx, ch)
	if err != nil {
		return DeterrenceInfo{}, wrapXiongmaiErr("GetDeterrence", err)
	}
	return mapXiongmaiDeterrenceToInfo(st), nil
}

func (x *xiongmaiCamera) TriggerDeterrence(ctx context.Context, channel int, target string, enable bool) (DeterrenceInfo, error) {
	ch, err := x.xiongmaiChannel(channel)
	if err != nil {
		return DeterrenceInfo{}, err
	}
	var xmTarget string
	switch strings.ToLower(strings.TrimSpace(target)) {
	case "white_light", "whitelight", "light", "spotlight", "led":
		xmTarget = "light"
	case "speaker", "siren", "voice", "audio", "alarm":
		xmTarget = "speaker"
	case "all", "both":
		xmTarget = "all"
	default:
		return DeterrenceInfo{}, fmt.Errorf("deterrence target %q must be white_light, speaker, or all: %w", target, ErrInvalidParam)
	}
	st, err := x.client.TriggerDeterrence(ctx, ch, xmTarget, enable)
	if err != nil {
		return DeterrenceInfo{}, wrapXiongmaiErr("TriggerDeterrence", err)
	}
	return mapXiongmaiDeterrenceToInfo(st), nil
}

// ============================================================================
// 6. NVR Live Channels, LAN UDP :34569 Discovery & Channel Management
// ============================================================================

func normalizeXiongmaiNVRStatus(rawStatus, ip string, enabled bool) string {
	s := strings.TrimSpace(rawStatus)
	switch {
	case strings.EqualFold(s, "Connected"):
		return "Connected"
	case strings.EqualFold(s, "NoConfig"):
		return "Unconfigured"
	case s == "" && ip == "" && !enabled:
		return "Unconfigured"
	default:
		return "Disconnected"
	}
}

func (x *xiongmaiCamera) GetNVRChannelsLive(ctx context.Context) (NVRChannelsLiveInfo, error) {
	live, err := x.client.GetNVRChannelsLive(ctx)
	if err != nil {
		return NVRChannelsLiveInfo{}, wrapXiongmaiErr("GetNVRChannelsLive", err)
	}
	channels := make([]NVRChannelLiveInfo, 0, len(live.Channels))
	for _, ch := range live.Channels {
		vendor := ""
		if strings.EqualFold(ch.Protocol, "NETIP") {
			vendor = "xiongmai"
		} else if ch.Protocol != "" {
			vendor = strings.ToLower(ch.Protocol)
		}
		// Security invariant: NVRChannelLiveInfo NEVER carries a remote password.
		channels = append(channels, NVRChannelLiveInfo{
			Channel:     ch.Channel,
			Name:        ch.Name,
			IP:          ch.IP,
			Port:        ch.Port,
			Protocol:    ch.Protocol,
			Vendor:      vendor,
			Username:    ch.Username,
			Enable:      ch.Enable,
			Status:      normalizeXiongmaiNVRStatus(ch.Status, ch.IP, ch.Enable),
			Online:      ch.Online,
			BitRateKbps: ch.BitrateKbps,
		})
	}
	return NVRChannelsLiveInfo{
		TotalChannels:  live.TotalChannels,
		ActiveChannels: live.ActiveChannels,
		CurLocal:       live.LocalChannels,
		CurRemote:      live.RemoteChannels,
		Channels:       channels,
	}, nil
}

func ipInRangeV4(ipStr, beginStr, endStr string) bool {
	ip := net.ParseIP(strings.TrimSpace(ipStr)).To4()
	b := net.ParseIP(strings.TrimSpace(beginStr)).To4()
	e := net.ParseIP(strings.TrimSpace(endStr)).To4()
	if ip == nil || b == nil || e == nil {
		return false
	}
	return bytes.Compare(ip, b) >= 0 && bytes.Compare(ip, e) <= 0
}

func (x *xiongmaiCamera) DiscoverNVRCameras(ctx context.Context, ipBegin, ipEnd string, timeoutSeconds int) ([]NVRDiscoveredCamera, error) {
	ipBegin = strings.TrimSpace(ipBegin)
	ipEnd = strings.TrimSpace(ipEnd)
	if ipBegin != "" || ipEnd != "" {
		if !validXiongmaiIPv4(ipBegin) || !validXiongmaiIPv4(ipEnd) {
			return nil, fmt.Errorf("invalid IPv4 scan range %q..%q: %w", ipBegin, ipEnd, ErrInvalidParam)
		}
		if bytes.Compare(net.ParseIP(ipBegin).To4(), net.ParseIP(ipEnd).To4()) > 0 {
			return nil, fmt.Errorf("ipBegin %q is greater than ipEnd %q: %w", ipBegin, ipEnd, ErrInvalidParam)
		}
	}

	timeout := time.Duration(timeoutSeconds) * time.Second
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	if timeout > 10*time.Second {
		timeout = 10 * time.Second
	}

	devs, err := discoverXiongmaiUDP(ctx, timeout)
	if err != nil {
		return nil, wrapXiongmaiErr("DiscoverUDP", err)
	}
	out := make([]NVRDiscoveredCamera, 0, len(devs))
	for _, d := range devs {
		if ipBegin != "" && !ipInRangeV4(d.IP, ipBegin, ipEnd) {
			continue
		}
		out = append(out, NVRDiscoveredCamera{
			IP:          d.IP,
			Port:        d.TCPPort,
			HTTPPort:    d.HTTPPort,
			RTSPPort:    554,
			Vendor:      "xiongmai",
			Model:       d.DeviceModel,
			MAC:         d.MAC,
			Serial:      d.SerialNo,
			Protocol:    "NETIP",
			Initialized: true,
		})
	}
	return out, nil
}

func (x *xiongmaiCamera) ManageNVRChannel(ctx context.Context, req NVRChannelManageRequest) error {
	action := strings.ToLower(strings.TrimSpace(req.Action))
	if req.Channel < 0 {
		return fmt.Errorf("channel %d must be >= 0: %w", req.Channel, ErrInvalidParam)
	}
	switch action {
	case "add":
		if !validXiongmaiIPv4(req.IP) {
			return fmt.Errorf("valid IPv4 ip is required for add action (got %q): %w", req.IP, ErrInvalidParam)
		}
	case "update":
		if strings.TrimSpace(req.IP) != "" && !validXiongmaiIPv4(req.IP) {
			return fmt.Errorf("invalid IPv4 ip %q: %w", req.IP, ErrInvalidParam)
		}
	case "delete":
	default:
		return fmt.Errorf("action %q must be add, update, or delete: %w", req.Action, ErrInvalidParam)
	}

	err := x.client.ManageNVRChannel(ctx, xiongmai.NVRChannelManageRequest{
		Action:        action,
		Channel:       req.Channel,
		Name:          req.Name,
		IP:            strings.TrimSpace(req.IP),
		Port:          req.Port,
		Protocol:      req.Protocol,
		Username:      req.Username,
		Password:      req.Password,
		RemoteChannel: req.RemoteChannel,
		Enable:        req.Enable,
	})
	if err != nil {
		if strings.Contains(err.Error(), "out of range") || strings.Contains(err.Error(), "invalid IPv4") {
			return fmt.Errorf("%v: %w", err, ErrInvalidParam)
		}
		return wrapXiongmaiErr("ManageNVRChannel", err)
	}
	return nil
}

// ============================================================================
// 7. Device Audit Logs (Paginated OPLogQuery)
// ============================================================================

func sanitizeXiongmaiLogDetail(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	low := strings.ToLower(s)
	for _, kw := range []string{"password", "passwd", "secret"} {
		if strings.Contains(low, kw+"=") {
			return "[redacted]"
		}
	}
	return s
}

func (x *xiongmaiCamera) QueryDeviceLogs(ctx context.Context, start, end time.Time, limit int) ([]DeviceLogItem, error) {
	if !start.IsZero() && !end.IsZero() && end.Before(start) {
		return nil, fmt.Errorf("end time cannot be before start time: %w", ErrInvalidParam)
	}
	if limit < 0 {
		return nil, fmt.Errorf("limit %d must be >= 0: %w", limit, ErrInvalidParam)
	}
	entries, err := x.client.QueryDeviceLogs(ctx, start, end, limit)
	if err != nil {
		return nil, wrapXiongmaiErr("QueryDeviceLogs", err)
	}
	out := make([]DeviceLogItem, 0, len(entries))
	for _, e := range entries {
		out = append(out, DeviceLogItem{
			ID:     int64(e.Position),
			Time:   e.Time,
			Type:   e.Type,
			User:   e.User,
			Detail: sanitizeXiongmaiLogDetail(e.Data),
		})
	}
	return out, nil
}

// ============================================================================
// 8. Users & Groups (Graceful 107 Degradation, ZERO Hashes, Honest KickSession)
// ============================================================================

func (x *xiongmaiCamera) GetUsersAndSessions(ctx context.Context) (UsersSessionsInfo, error) {
	snap, err := x.client.GetUsersAndGroups(ctx)
	if err != nil {
		return UsersSessionsInfo{}, wrapXiongmaiErr("GetUsersAndGroups", err)
	}
	// Security invariant: ZERO password hashes are ever read or serialized.
	users := make([]dahua.DeviceUserInfo, 0, len(snap.Users))
	for i, u := range snap.Users {
		users = append(users, dahua.DeviceUserInfo{
			ID:            i + 1,
			Name:          u.Name,
			Group:         u.Group,
			Memo:          u.Memo,
			AuthorityList: nonNilStrings(u.AuthorityList),
			Reserved:      u.Reserved,
			Sharable:      u.Sharable,
		})
	}
	groups := make([]dahua.DeviceUserGroup, 0, len(snap.Groups))
	for _, g := range snap.Groups {
		groups = append(groups, dahua.DeviceUserGroup{
			Name:          g.Name,
			Memo:          g.Memo,
			AuthorityList: nonNilStrings(g.AuthorityList),
		})
	}
	return UsersSessionsInfo{
		AuthorityLimited: snap.AuthorityLimited,
		DeniedMethods:    snap.DeniedMethods,
		Users:            users,
		Groups:           groups,
		Sessions:         []dahua.ActiveUserSession{},
	}, nil
}

func (x *xiongmaiCamera) KickSession(_ context.Context, _ int64) error {
	return fmt.Errorf("xiongmai: active session termination is not supported by XMEye/Sofia firmware: %w", ErrUnsupported)
}

func (x *xiongmaiCamera) ManageUser(ctx context.Context, req ManageUserRequest) error {
	action := strings.ToLower(strings.TrimSpace(req.Action))
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return fmt.Errorf("username is required: %w", ErrInvalidParam)
	}
	switch action {
	case "create":
		if req.Password == "" {
			return fmt.Errorf("password is required to create a user: %w", ErrInvalidParam)
		}
		err := x.client.CreateDeviceUser(ctx, xiongmai.AddUserRequest{
			Name:          name,
			Password:      req.Password,
			Group:         req.Group,
			Memo:          req.Memo,
			AuthorityList: req.AuthorityList,
			Sharable:      req.Sharable,
		})
		return wrapXiongmaiErr("CreateDeviceUser", err)
	case "delete":
		return wrapXiongmaiErr("DeleteDeviceUser", x.client.DeleteDeviceUser(ctx, name))
	default:
		return fmt.Errorf("action %q must be create or delete: %w", req.Action, ErrInvalidParam)
	}
}

// ============================================================================
// 9. Config Backup Export & Safe Selective Restore
// ============================================================================

func (x *xiongmaiCamera) ExportConfigBackup(ctx context.Context) (ConfigBackupInfo, error) {
	meta, err := x.client.ExportConfigBackup(ctx)
	if err != nil {
		return ConfigBackupInfo{}, wrapXiongmaiErr("ExportConfigBackup", err)
	}
	return ConfigBackupInfo{
		Format:     meta.Format,
		FileName:   meta.FileName,
		SizeBytes:  meta.SizeBytes,
		SHA256:     meta.SHA256,
		Sections:   nonNilStrings(meta.Sections),
		ExportedAt: meta.ExportedAt,
	}, nil
}

func (x *xiongmaiCamera) RestoreConfigSafe(ctx context.Context, preserveTables []string) ([]string, error) {
	preserved, err := x.client.RestoreConfigSafe(ctx, preserveTables...)
	if err != nil {
		return nil, wrapXiongmaiErr("RestoreConfigSafe", err)
	}
	return preserved, nil
}
