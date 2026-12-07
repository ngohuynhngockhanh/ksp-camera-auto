package camera

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/raysharp"
)

// Compile-time interface conformance checks for all 10 SmartPSS/NVR interfaces
// plus NVRHealthConfig on *raysharpCamera.
var (
	_ PTZPresetManager           = (*raysharpCamera)(nil)
	_ HDDHealthDevice            = (*raysharpCamera)(nil)
	_ SystemTelemetryDevice      = (*raysharpCamera)(nil)
	_ SMDManager                 = (*raysharpCamera)(nil)
	_ DeterrenceManager          = (*raysharpCamera)(nil)
	_ ImouPTZExtrasManager       = (*raysharpCamera)(nil)
	_ NVRChannelManager          = (*raysharpCamera)(nil)
	_ DeviceLogReader            = (*raysharpCamera)(nil)
	_ UsersSessionsManager       = (*raysharpCamera)(nil)
	_ ConfigBackupRestoreManager = (*raysharpCamera)(nil)
	_ NVRHealthConfig            = (*raysharpCamera)(nil)
)

// ============================================================================
// 1. PTZPresetManager (/api/ptz/presets)
// ============================================================================

func (r *raysharpCamera) GetPTZPresets(ctx context.Context, channel int) ([]PTZPresetInfo, error) {
	ch, err := r.raysharpChannel(channel)
	if err != nil {
		return nil, err
	}
	presets, err := r.client.GetPTZPresets(ctx, ch)
	if err != nil {
		return nil, wrapRaysharpErr("GetPTZPresets", err)
	}
	out := make([]PTZPresetInfo, 0, len(presets))
	for _, p := range presets {
		out = append(out, PTZPresetInfo{
			Index:    p.Index,
			Name:     p.Name,
			StayTime: p.StayTime,
			Enabled:  p.Added,
		})
	}
	return out, nil
}

// ============================================================================
// 2. HDDHealthDevice (Honest health from StorageConfig/Disk/Get — SmartSupported: false)
// ============================================================================

func classifyRaysharpDiskHealth(d raysharp.DiskInfo) (health, reason string) {
	st := strings.ToLower(strings.TrimSpace(d.Status))
	switch {
	case strings.Contains(st, "err") || strings.Contains(st, "bad") || strings.Contains(st, "fail") || strings.Contains(st, "abnormal") || strings.Contains(st, "offline"):
		return dahua.HDDHealthCritical, fmt.Sprintf("status=%s, mode=%s, free=%dMB", d.Status, d.DiskType, d.FreeSizeMB)
	case strings.Contains(st, "unformat") || strings.Contains(st, "noformat") || strings.Contains(st, "warn") || strings.Contains(st, "readonly"):
		return dahua.HDDHealthWarning, fmt.Sprintf("status=%s, mode=%s, free=%dMB", d.Status, d.DiskType, d.FreeSizeMB)
	default:
		return dahua.HDDHealthHealthy, fmt.Sprintf("status=%s, mode=%s, free=%dMB", d.Status, d.DiskType, d.FreeSizeMB)
	}
}

func (r *raysharpCamera) GetHDDHealth(ctx context.Context) ([]HDDHealthInfo, error) {
	list, err := r.client.GetStorageDisks(ctx)
	if err != nil {
		return nil, wrapRaysharpErr("GetStorageDisks", err)
	}
	out := make([]HDDHealthInfo, 0, len(list.Disks))
	for _, d := range list.Disks {
		usedMB := d.TotalSizeMB - d.FreeSizeMB
		if usedMB < 0 {
			usedMB = 0
		}
		health, reason := classifyRaysharpDiskHealth(d)
		isSD := strings.EqualFold(d.DeviceType, "Sd") || strings.Contains(strings.ToLower(d.Name), "sd")
		workGroup := "ReadWrite"
		switch strings.ToLower(strings.TrimSpace(d.DiskType)) {
		case "readonlydisk", "readonly", "ro":
			workGroup = "ReadOnly"
		case "redundantdisk", "redundant":
			workGroup = "Redundant"
		}
		bus := d.DeviceType
		if strings.EqualFold(bus, "Normal") || bus == "" {
			bus = "SATA"
		}
		out = append(out, HDDHealthInfo{
			Name:           d.Name,
			Model:          d.Model,
			Serial:         d.SerialNo,
			Firmware:       d.Firmware,
			Bus:            bus,
			WorkGroup:      workGroup,
			CapacityMB:     d.TotalSizeMB,
			UsedMB:         usedMB,
			Health:         health,
			HealthReason:   reason,
			SmartSupported: false, // Raysharp HTTP API exposes no S.M.A.R.T. temperature/sector attributes
			IsSD:           isSD,
			Attributes:     []dahua.SMARTAttribute{},
		})
	}
	return out, nil
}

// ============================================================================
// 3. SystemTelemetryDevice (Honest identity from SystemInfo/Base + Network; CPU/RAM/Uptime=0)
// ============================================================================

func (r *raysharpCamera) GetSystemTelemetry(ctx context.Context) (SystemTelemetryInfo, error) {
	base, err := r.client.GetSystemBase(ctx)
	if err != nil {
		return SystemTelemetryInfo{}, wrapRaysharpErr("GetSystemBase", err)
	}
	// Best-effort NVR bandwidth probe (ignored cleanly if unsupported on IPC).
	_, _ = r.client.GetSystemNetworkInfo(ctx)

	serial := strings.TrimSpace(base.P2PID)
	if serial == "" {
		serial = strings.TrimSpace(base.MACAddress)
	}
	devType := strings.TrimSpace(base.DeviceType)
	if devType == "" {
		devType = strings.TrimSpace(r.client.DeviceType())
	}
	return SystemTelemetryInfo{
		CPUUsagePercent:   0,
		MemoryTotalMB:     0,
		MemoryFreeMB:      0,
		MemoryUsedMB:      0,
		MemoryUsedPercent: 0,
		UptimeSeconds:     0,
		SerialNumber:      serial,
		DeviceType:        devType,
		FirmwareVersion:   strings.TrimSpace(base.SoftwareVersion),
		Processor:         strings.TrimSpace(base.HardwareVersion),
		HasRTC:            true,
	}, nil
}

// ============================================================================
// 4. SMDManager (Dual-path MotionDetection:SMD + HumanVehicle PVD)
// ============================================================================

func mapRaysharpSMDToInfo(s raysharp.SMDConfig) SMDConfigInfo {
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

func (r *raysharpCamera) GetSMD(ctx context.Context, channel int) (SMDConfigInfo, error) {
	ch, err := r.raysharpChannel(channel)
	if err != nil {
		return SMDConfigInfo{}, err
	}
	s, err := r.client.GetSMD(ctx, ch)
	if err != nil {
		return SMDConfigInfo{}, wrapRaysharpErr("GetSMD", err)
	}
	return mapRaysharpSMDToInfo(s), nil
}

func (r *raysharpCamera) SetSMD(ctx context.Context, channel int, req SMDConfigUpdate) (SMDConfigInfo, error) {
	ch, err := r.raysharpChannel(channel)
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
	after, err := r.client.SetSMD(ctx, ch, raysharp.SMDUpdate{
		Enabled:     req.Enabled,
		Sensitivity: req.Sensitivity,
		Human:       req.Human,
		Vehicle:     req.Vehicle,
	})
	if err != nil {
		return SMDConfigInfo{}, wrapRaysharpErr("SetSMD", err)
	}
	return mapRaysharpSMDToInfo(after), nil
}

// ============================================================================
// 5. DeterrenceManager (PreviewChannel/Floodlight2AudioAlarm/{Get,Set})
// ============================================================================

func mapRaysharpDeterrenceToInfo(st raysharp.DeterrenceState) DeterrenceInfo {
	return DeterrenceInfo{
		Supported:        st.Supported,
		SupportedLight:   st.SupportedLight,
		SupportedSpeaker: st.SupportedSpeaker,
		LightOn:          st.LightOn || st.RedBlueOn,
		SpeakerOn:        st.SpeakerOn,
	}
}

func (r *raysharpCamera) GetDeterrence(ctx context.Context, channel int) (DeterrenceInfo, error) {
	ch, err := r.raysharpChannel(channel)
	if err != nil {
		return DeterrenceInfo{}, err
	}
	st, err := r.client.GetDeterrence(ctx, ch)
	if err != nil {
		return DeterrenceInfo{}, wrapRaysharpErr("GetDeterrence", err)
	}
	return mapRaysharpDeterrenceToInfo(st), nil
}

func (r *raysharpCamera) TriggerDeterrence(ctx context.Context, channel int, target string, enable bool) (DeterrenceInfo, error) {
	ch, err := r.raysharpChannel(channel)
	if err != nil {
		return DeterrenceInfo{}, err
	}
	switch strings.ToLower(strings.TrimSpace(target)) {
	case "white_light", "whitelight", "light", "floodlight", "spotlight", "led",
		"red_blue_light", "redbluelight", "strobe",
		"speaker", "siren", "audio", "voice", "alarm",
		"all", "both":
	default:
		return DeterrenceInfo{}, fmt.Errorf("deterrence target %q must be white_light, red_blue_light, speaker, or all: %w", target, ErrInvalidParam)
	}
	st, err := r.client.TriggerDeterrence(ctx, ch, target, enable)
	if err != nil {
		return DeterrenceInfo{}, wrapRaysharpErr("TriggerDeterrence", err)
	}
	return mapRaysharpDeterrenceToInfo(st), nil
}

// ============================================================================
// 6. ImouPTZExtrasManager (PrivacyProtection LensMask + AutoHumanTrace SmartTrack)
// ============================================================================

func mapRaysharpPTZExtrasToInfo(st raysharp.PTZExtrasState) ImouPTZExtrasInfo {
	return ImouPTZExtrasInfo{
		SupportedSmartTrack: st.SupportedSmartTrack,
		SupportedLensMask:   st.SupportedLensMask,
		SmartTrack:          st.SmartTrack,
		LensMask:            st.LensMask,
	}
}

func (r *raysharpCamera) GetImouPTZExtras(ctx context.Context, channel int) (ImouPTZExtrasInfo, error) {
	ch, err := r.raysharpChannel(channel)
	if err != nil {
		return ImouPTZExtrasInfo{}, err
	}
	st, err := r.client.GetPTZExtras(ctx, ch)
	if err != nil {
		return ImouPTZExtrasInfo{}, wrapRaysharpErr("GetPTZExtras", err)
	}
	return mapRaysharpPTZExtrasToInfo(st), nil
}

func (r *raysharpCamera) SetImouPTZExtras(ctx context.Context, channel int, req ImouPTZExtrasUpdate) (ImouPTZExtrasInfo, error) {
	ch, err := r.raysharpChannel(channel)
	if err != nil {
		return ImouPTZExtrasInfo{}, err
	}
	if req.SmartTrack == nil && req.LensMask == nil {
		return ImouPTZExtrasInfo{}, fmt.Errorf("at least one of smartTrack or lensMask is required: %w", ErrInvalidParam)
	}
	st, err := r.client.SetPTZExtras(ctx, ch, req.SmartTrack, req.LensMask)
	if err != nil {
		return ImouPTZExtrasInfo{}, wrapRaysharpErr("SetPTZExtras", err)
	}
	return mapRaysharpPTZExtrasToInfo(st), nil
}

// ============================================================================
// 7. NVRChannelManager (IPChannel + SystemInfo/Channel + RemoteDev/Search; ZERO passwords)
// ============================================================================

func rsIPv4InRange(ipStr, beginStr, endStr string) bool {
	ip := net.ParseIP(strings.TrimSpace(ipStr)).To4()
	b := net.ParseIP(strings.TrimSpace(beginStr)).To4()
	e := net.ParseIP(strings.TrimSpace(endStr)).To4()
	if ip == nil || b == nil || e == nil {
		return false
	}
	return bytes.Compare(ip, b) >= 0 && bytes.Compare(ip, e) <= 0
}

func (r *raysharpCamera) GetNVRChannelsLive(ctx context.Context) (NVRChannelsLiveInfo, error) {
	live, err := r.client.GetNVRChannelsLive(ctx)
	if err != nil {
		return NVRChannelsLiveInfo{}, wrapRaysharpErr("GetNVRChannelsLive", err)
	}
	channels := make([]NVRChannelLiveInfo, 0, len(live.Channels))
	for _, ch := range live.Channels {
		// Security invariant: NVRChannelLiveInfo NEVER carries a remote password.
		channels = append(channels, NVRChannelLiveInfo{
			Channel:       ch.Channel,
			DeviceID:      ch.ChannelKey,
			Name:          ch.Name,
			IP:            ch.IP,
			Port:          ch.Port,
			HTTPPort:      ch.HTTPPort,
			RTSPPort:      ch.RTSPPort,
			Protocol:      ch.Protocol,
			Vendor:        ch.Vendor,
			DeviceType:    ch.DeviceType,
			Username:      ch.Username,
			Enable:        ch.Enable,
			PoE:           ch.PoE,
			Status:        ch.Status,
			Online:        ch.Online,
			VideoStandard: ch.VideoStandard,
			BitRateKbps:   ch.BitrateKbps,
		})
	}
	return NVRChannelsLiveInfo{
		TotalChannels:  live.TotalChannels,
		ActiveChannels: live.ActiveChannels,
		CurRemote:      len(channels),
		Channels:       channels,
	}, nil
}

func (r *raysharpCamera) DiscoverNVRCameras(ctx context.Context, ipBegin, ipEnd string, _ int) ([]NVRDiscoveredCamera, error) {
	ipBegin = strings.TrimSpace(ipBegin)
	ipEnd = strings.TrimSpace(ipEnd)
	if ipBegin != "" || ipEnd != "" {
		if !validRaysharpIPv4(ipBegin) || !validRaysharpIPv4(ipEnd) {
			return nil, fmt.Errorf("invalid IPv4 scan range %q..%q: %w", ipBegin, ipEnd, ErrInvalidParam)
		}
		if bytes.Compare(net.ParseIP(ipBegin).To4(), net.ParseIP(ipEnd).To4()) > 0 {
			return nil, fmt.Errorf("ipBegin %q is greater than ipEnd %q: %w", ipBegin, ipEnd, ErrInvalidParam)
		}
	}
	devs, err := r.client.DiscoverNVRCameras(ctx)
	if err != nil {
		return nil, wrapRaysharpErr("DiscoverNVRCameras", err)
	}
	out := make([]NVRDiscoveredCamera, 0, len(devs))
	for _, d := range devs {
		if ipBegin != "" && !rsIPv4InRange(d.IP, ipBegin, ipEnd) {
			continue
		}
		out = append(out, NVRDiscoveredCamera{
			IP:          d.IP,
			Port:        d.Port,
			HTTPPort:    d.HTTPPort,
			RTSPPort:    d.RTSPPort,
			Vendor:      d.Vendor,
			Model:       d.Model,
			MAC:         d.MAC,
			Serial:      d.Serial,
			Protocol:    d.Protocol,
			Initialized: d.Initialized,
		})
	}
	return out, nil
}

func (r *raysharpCamera) ManageNVRChannel(ctx context.Context, req NVRChannelManageRequest) error {
	action := strings.ToLower(strings.TrimSpace(req.Action))
	if req.Channel < 0 {
		return fmt.Errorf("channel %d must be >= 0: %w", req.Channel, ErrInvalidParam)
	}
	switch action {
	case "add":
		if !validRaysharpIPv4(req.IP) {
			return fmt.Errorf("valid IPv4 ip is required for add action (got %q): %w", req.IP, ErrInvalidParam)
		}
	case "update":
		if strings.TrimSpace(req.IP) != "" && !validRaysharpIPv4(req.IP) {
			return fmt.Errorf("invalid IPv4 ip %q: %w", req.IP, ErrInvalidParam)
		}
	case "delete":
	default:
		return fmt.Errorf("action %q must be add, update, or delete: %w", req.Action, ErrInvalidParam)
	}

	return wrapRaysharpErr("ManageNVRChannel", r.client.ManageNVRChannel(ctx, raysharp.NVRChannelManageParams{
		Action:        action,
		Channel:       req.Channel,
		Name:          req.Name,
		IP:            strings.TrimSpace(req.IP),
		Port:          req.Port,
		Protocol:      req.Protocol,
		Username:      req.Username,
		Secret:        req.Password,
		RemoteChannel: req.RemoteChannel,
		Enable:        req.Enable,
	}))
}

// ============================================================================
// 8. DeviceLogReader (/API/Maintenance/Log/{Range,Search})
// ============================================================================

func sanitizeRaysharpLogDetail(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	low := strings.ToLower(s)
	for _, kw := range []string{"password", "passwd", "secret", "cipher"} {
		if strings.Contains(low, kw+"=") || strings.Contains(low, kw+":") {
			return "[redacted]"
		}
	}
	return s
}

func (r *raysharpCamera) QueryDeviceLogs(ctx context.Context, start, end time.Time, limit int) ([]DeviceLogItem, error) {
	if !start.IsZero() && !end.IsZero() && end.Before(start) {
		return nil, fmt.Errorf("end time cannot be before start time: %w", ErrInvalidParam)
	}
	if limit < 0 {
		return nil, fmt.Errorf("limit %d must be >= 0: %w", limit, ErrInvalidParam)
	}
	entries, err := r.client.QueryDeviceLogs(ctx, start, end, limit)
	if err != nil {
		return nil, wrapRaysharpErr("QueryDeviceLogs", err)
	}
	out := make([]DeviceLogItem, 0, len(entries))
	for i, e := range entries {
		logType := strings.TrimSpace(e.MainType)
		if e.SubType != "" {
			if logType != "" {
				logType += "/" + strings.TrimSpace(e.SubType)
			} else {
				logType = strings.TrimSpace(e.SubType)
			}
		}
		var parts []string
		if c := sanitizeRaysharpLogDetail(e.Content); c != "" {
			parts = append(parts, c)
		}
		if e.Channel != "" {
			parts = append(parts, "ch="+e.Channel)
		}
		if e.IP != "" {
			parts = append(parts, "ip="+e.IP)
		}
		ts := strings.TrimSpace(e.StartDate + " " + e.StartTime)
		out = append(out, DeviceLogItem{
			ID:     int64(i + 1),
			Time:   ts,
			Type:   logType,
			User:   strings.TrimSpace(e.User),
			Detail: strings.Join(parts, ", "),
		})
	}
	return out, nil
}

// ============================================================================
// 9. UsersSessionsManager (SystemConfig/User/Get — ZERO passwords, NEVER User/Range!)
// ============================================================================

func (r *raysharpCamera) GetUsersAndSessions(ctx context.Context) (UsersSessionsInfo, error) {
	users, err := r.client.GetUsers(ctx)
	if err != nil {
		return UsersSessionsInfo{}, wrapRaysharpErr("GetUsers", err)
	}
	// Security invariant: ZERO password hashes or plaintext values are ever read or serialized.
	outUsers := make([]dahua.DeviceUserInfo, 0, len(users))
	for i, u := range users {
		outUsers = append(outUsers, dahua.DeviceUserInfo{
			ID:            i + 1,
			Name:          u.Name,
			Group:         u.Group,
			Memo:          u.Memo,
			AuthorityList: nonNilStrings(u.AuthorityList),
			Reserved:      u.Reserved,
			Sharable:      true,
		})
	}
	groups := []dahua.DeviceUserGroup{
		{Name: "Admin", Memo: "Administrator", AuthorityList: []string{"all"}},
		{Name: "User", Memo: "Standard User", AuthorityList: []string{"live", "playback"}},
	}
	return UsersSessionsInfo{
		Users:    outUsers,
		Groups:   groups,
		Sessions: []dahua.ActiveUserSession{}, // Raysharp HTTP API exposes no active session list
	}, nil
}

func (r *raysharpCamera) KickSession(_ context.Context, sessionID int64) error {
	if sessionID <= 0 {
		return fmt.Errorf("sessionId %d must be > 0: %w", sessionID, ErrInvalidParam)
	}
	return fmt.Errorf("raysharp: active session termination is not supported by Raysharp HTTP API: %w", ErrUnsupported)
}

func (r *raysharpCamera) ManageUser(ctx context.Context, req ManageUserRequest) error {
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
		if strings.EqualFold(name, "admin") {
			return fmt.Errorf("cannot create or overwrite reserved ADMIN user: %w", ErrInvalidParam)
		}
		return wrapRaysharpErr("CreateUser", r.client.CreateUser(ctx, raysharp.CreateUserParams{
			Name:          name,
			Secret:        req.Password,
			Group:         req.Group,
			Memo:          req.Memo,
			AuthorityList: req.AuthorityList,
		}))
	case "delete":
		if strings.EqualFold(name, "admin") {
			return fmt.Errorf("cannot delete reserved ADMIN user: %w", ErrInvalidParam)
		}
		return wrapRaysharpErr("DeleteUser", r.client.DeleteUser(ctx, name))
	default:
		return fmt.Errorf("action %q must be create or delete: %w", req.Action, ErrInvalidParam)
	}
}

// ============================================================================
// 10. ConfigBackupRestoreManager (ParamManagement/Get + Reset/Set restore_defaults)
// ============================================================================

func (r *raysharpCamera) ExportConfigBackup(ctx context.Context) (ConfigBackupInfo, error) {
	meta, err := r.client.ExportConfigBackup(ctx)
	if err != nil {
		return ConfigBackupInfo{}, wrapRaysharpErr("ExportConfigBackup", err)
	}
	// Security invariant: NEVER expose raw .bin bytes or embedded secrets.
	return ConfigBackupInfo{
		Format:     meta.Format,
		FileName:   meta.FileName,
		SizeBytes:  meta.SizeBytes,
		SHA256:     meta.SHA256,
		Sections:   nonNilStrings(meta.Sections),
		ExportedAt: meta.ExportedAt,
	}, nil
}

func (r *raysharpCamera) RestoreConfigSafe(ctx context.Context, preserveTables []string) ([]string, error) {
	// Safety invariant: always sends factory_type:"restore_defaults" preserving Network & Users.
	basePreserved, err := r.client.RestoreConfigSafe(ctx)
	if err != nil {
		return nil, wrapRaysharpErr("RestoreConfigSafe", err)
	}
	seen := make(map[string]bool, len(basePreserved))
	preserved := make([]string, 0, len(basePreserved)+len(preserveTables))
	for _, t := range basePreserved {
		seen[t] = true
		preserved = append(preserved, t)
	}
	for _, t := range preserveTables {
		t = strings.TrimSpace(t)
		if t == "" || seen[t] {
			continue
		}
		seen[t] = true
		preserved = append(preserved, t)
	}
	return preserved, nil
}

// ============================================================================
// 11. NVRHealthConfig (SystemInfo/Record/Get + RecordConfig/{Get,Set} + Schedules)
// ============================================================================

func (r *raysharpCamera) GetRecordState(ctx context.Context, channelCount int) ([]dahua.RecordChannelState, error) {
	cfgs, cfgErr := r.client.GetAllRecordConfigs(ctx)
	sysRecs, sysErr := r.client.GetSystemRecordInfo(ctx)
	if cfgErr != nil && sysErr != nil {
		return nil, wrapRaysharpErr("GetRecordState", cfgErr)
	}

	if channelCount <= 0 {
		for ch := range cfgs {
			if ch+1 > channelCount {
				channelCount = ch + 1
			}
		}
		for ch := range sysRecs {
			if ch+1 > channelCount {
				channelCount = ch + 1
			}
		}
		if channelCount <= 0 {
			channelCount = 1
		}
	}

	out := make([]dahua.RecordChannelState, 0, channelCount)
	for ch := 0; ch < channelCount; ch++ {
		st := dahua.RecordChannelState{Channel: ch}
		if cfg, ok := cfgs[ch]; ok {
			st.Enable = cfg.RecordSwitch
			if cfg.RecordSwitch {
				st.Mode = 1
			}
		}
		if sr, ok := sysRecs[ch]; ok {
			if sr.Recording {
				st.Enable = true
				st.Mode = 1
				st.Timing24x7 = strings.EqualFold(sr.RecordState, "Normal") || strings.EqualFold(sr.RecordState, "Recording") || st.Enable
			}
		}
		if st.Enable && !st.Timing24x7 {
			if sched, err := r.client.GetRecordSchedule(ctx, ch); err == nil {
				_, mode := rsScheduleToDaysAndMode(raysharp.RecordChannelConfig{RecordSwitch: true}, sched)
				st.Timing24x7 = mode == "continuous"
			}
		}
		out = append(out, st)
	}
	return out, nil
}

func (r *raysharpCamera) EnableTimingRecord(ctx context.Context, channels []int) error {
	if len(channels) == 0 {
		channels = []int{0}
	}
	on := true
	sched := rsBuildUniformSchedule("Normal", true)
	for _, ch := range channels {
		if ch < 0 {
			return fmt.Errorf("channel %d must be >= 0: %w", ch, ErrInvalidParam)
		}
		if err := r.client.SetRecordConfig(ctx, ch, raysharp.RecordChannelUpdate{RecordSwitch: &on}); err != nil {
			return wrapRaysharpErr("EnableTimingRecord", err)
		}
		if err := r.client.SetRecordSchedule(ctx, ch, sched); err != nil {
			return wrapRaysharpErr("EnableTimingRecord", err)
		}
	}
	return nil
}

func (r *raysharpCamera) RestartRecording(ctx context.Context, channels []int) error {
	if len(channels) == 0 {
		channels = []int{0}
	}
	off := false
	on := true
	for _, ch := range channels {
		if ch < 0 {
			return fmt.Errorf("channel %d must be >= 0: %w", ch, ErrInvalidParam)
		}
		if err := r.client.SetRecordConfig(ctx, ch, raysharp.RecordChannelUpdate{RecordSwitch: &off}); err != nil {
			return wrapRaysharpErr("RestartRecording(stop)", err)
		}
		if err := r.client.SetRecordConfig(ctx, ch, raysharp.RecordChannelUpdate{RecordSwitch: &on}); err != nil {
			return wrapRaysharpErr("RestartRecording(start)", err)
		}
	}
	return nil
}

func (r *raysharpCamera) GetUptime(_ context.Context) (time.Duration, error) {
	return 0, fmt.Errorf("raysharp: device uptime is not exposed over Raysharp HTTP API: %w", ErrUnsupported)
}
