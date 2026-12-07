package camera

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/tiandy"
)

// Compile-time OOP interface conformance assertions for ALL 10 SmartPSS / NVR
// interfaces + NVRHealthConfig on *tiandyAdapter.
var (
	_ PTZPresetManager           = (*tiandyAdapter)(nil)
	_ HDDHealthDevice            = (*tiandyAdapter)(nil)
	_ SystemTelemetryDevice      = (*tiandyAdapter)(nil)
	_ SMDManager                 = (*tiandyAdapter)(nil)
	_ DeterrenceManager          = (*tiandyAdapter)(nil)
	_ ImouPTZExtrasManager       = (*tiandyAdapter)(nil)
	_ NVRChannelManager          = (*tiandyAdapter)(nil)
	_ DeviceLogReader            = (*tiandyAdapter)(nil)
	_ UsersSessionsManager       = (*tiandyAdapter)(nil)
	_ ConfigBackupRestoreManager = (*tiandyAdapter)(nil)
	_ NVRHealthConfig            = (*tiandyAdapter)(nil)
)

// ============================================================================
// 1. PTZPresetManager (ISAPI /presets + ONVIF /onvif/ptz GetPresets Fallback)
// ============================================================================

func (t *tiandyAdapter) GetPTZPresets(ctx context.Context, channel int) ([]PTZPresetInfo, error) {
	ch1, err := t.channel1(channel)
	if err != nil {
		return nil, err
	}
	presets, err := t.client.GetPTZPresets(ctx, ch1)
	if err != nil {
		return nil, wrapTiandyErr("GetPTZPresets", err)
	}
	out := make([]PTZPresetInfo, 0, len(presets))
	for _, p := range presets {
		out = append(out, PTZPresetInfo{
			Index:   p.ID,
			Name:    p.Name,
			Pan:     p.Pan,
			Tilt:    p.Tilt,
			Zoom:    p.Zoom,
			Enabled: true,
		})
	}
	return out, nil
}

// ============================================================================
// 2. HDDHealthDevice (Storage/hdd/ + SMARTTest/status)
// ============================================================================

func (t *tiandyAdapter) GetHDDHealth(ctx context.Context) ([]HDDHealthInfo, error) {
	hdds, err := t.client.GetHDDList(ctx)
	if err != nil {
		return nil, wrapTiandyErr("GetHDDList", err)
	}
	out := make([]HDDHealthInfo, 0, len(hdds))
	for _, h := range hdds {
		name := h.Name
		if name == "" {
			name = "hdd" + h.ID
		}
		usedMB := h.CapacityMB - h.FreeSpaceMB
		if usedMB < 0 {
			usedMB = 0
		}
		lowType := strings.ToLower(strings.TrimSpace(h.Type))
		lowName := strings.ToLower(strings.TrimSpace(name))
		isSD := lowType == "sd" || lowType == "mmc" || strings.Contains(lowName, "sd") || strings.Contains(lowName, "mmc")

		item := HDDHealthInfo{
			Name:         name,
			Model:        h.Model,
			Serial:       h.Serial,
			Firmware:     h.Firmware,
			Bus:          h.Type,
			WorkGroup:    h.Group,
			CapacityMB:   h.CapacityMB,
			UsedMB:       usedMB,
			TemperatureC: h.TemperatureC,
			Health:       dahua.HDDHealthHealthy,
			IsSD:         isSD,
			Attributes:   []dahua.SMARTAttribute{},
		}
		if sm, serr := t.client.GetHDDSmartStatus(ctx, h.ID); serr == nil && sm.Supported {
			item.SmartSupported = true
			if sm.TemperatureC > 0 {
				item.TemperatureC = sm.TemperatureC
			}
			item.PowerOnHours = sm.PowerOnHours
			item.ReallocatedSectors = sm.ReallocatedSectors
			item.PendingSectors = sm.PendingSectors
			item.UncorrectableSectors = sm.UncorrectableSectors
			item.CRCErrors = sm.CRCErrors
			if sm.Health != "" {
				item.Health = sm.Health
			}
			attrs := make([]dahua.SMARTAttribute, 0, len(sm.Attributes))
			for _, a := range sm.Attributes {
				attrs = append(attrs, dahua.SMARTAttribute{
					ID: a.ID, Name: a.Name, Value: a.Value, Worst: a.Worst, Threshold: a.Threshold, Raw: a.Raw, Status: a.Status,
				})
			}
			item.Attributes = attrs
		}
		if item.TemperatureC >= 60 {
			item.Health = dahua.HDDHealthCritical
			item.HealthReason = fmt.Sprintf("critical_temperature:%dC", item.TemperatureC)
		} else if item.TemperatureC >= 55 && item.Health == dahua.HDDHealthHealthy {
			item.Health = dahua.HDDHealthWarning
			item.HealthReason = fmt.Sprintf("high_temperature:%dC", item.TemperatureC)
		}
		out = append(out, item)
	}
	return out, nil
}

// ============================================================================
// 3. SystemTelemetryDevice (Live CPU% + Memory% from /CGI/System/deviceInfo)
// ============================================================================

func (t *tiandyAdapter) GetSystemTelemetry(ctx context.Context) (SystemTelemetryInfo, error) {
	di, err := t.client.GetDeviceInfo(ctx)
	if err != nil {
		return SystemTelemetryInfo{}, wrapTiandyErr("GetDeviceInfo", err)
	}
	return SystemTelemetryInfo{
		CPUUsagePercent:   di.CPU,
		MemoryUsedPercent: float64(di.Memory),
		UptimeSeconds:     di.UptimeSeconds,
		SerialNumber:      di.SerialNumber,
		DeviceType:        di.Model,
		FirmwareVersion:   di.FirmwareVersion,
		Processor:         di.HardwareVersion,
		HasRTC:            true,
		AuthorityLimited:  false,
	}, nil
}

// ============================================================================
// 4. SMDManager (Smart/capabilities + HumanDetect / LineDetection / FieldDetection)
// ============================================================================

func tiandySMDSensToLabel(v int) string {
	switch {
	case v <= 33:
		return "Low"
	case v >= 67:
		return "High"
	default:
		return "Middle"
	}
}

func tiandySMDLabelToSens(label string) (int, bool) {
	switch strings.ToLower(strings.TrimSpace(label)) {
	case "low":
		return 25, true
	case "middle", "medium":
		return 50, true
	case "high":
		return 85, true
	default:
		return 0, false
	}
}

func (t *tiandyAdapter) pickSmartRule(ctx context.Context, ch1 int) (string, bool, error) {
	caps, err := t.client.GetSmartCapabilities(ctx, ch1)
	if err != nil {
		return "", false, err
	}
	switch {
	case caps.HumanDetect:
		return "HumanDetect", true, nil
	case caps.LineDetection:
		return "LineDetection", true, nil
	case caps.FieldDetection:
		return "FieldDetection", true, nil
	default:
		return "", false, nil
	}
}

func (t *tiandyAdapter) GetSMD(ctx context.Context, channel int) (SMDConfigInfo, error) {
	ch1, err := t.channel1(channel)
	if err != nil {
		return SMDConfigInfo{}, err
	}
	ruleType, supported, err := t.pickSmartRule(ctx, ch1)
	if err != nil {
		if errors.Is(err, tiandy.ErrUnsupported) {
			return SMDConfigInfo{Supported: false, Sensitivity: "Middle"}, nil
		}
		return SMDConfigInfo{}, wrapTiandyErr("GetSmartCapabilities", err)
	}
	if !supported {
		return SMDConfigInfo{
			Enabled:     false,
			Sensitivity: "Middle",
			Supported:   false,
			TableName:   "SmartCap",
		}, nil
	}
	rule, rerr := t.client.GetSmartRule(ctx, ruleType, ch1)
	if rerr != nil {
		if errors.Is(rerr, tiandy.ErrUnsupported) {
			return SMDConfigInfo{Supported: false, Sensitivity: "Middle", TableName: ruleType}, nil
		}
		return SMDConfigInfo{}, wrapTiandyErr("GetSmartRule("+ruleType+")", rerr)
	}
	return SMDConfigInfo{
		Enabled:     rule.Enabled,
		Sensitivity: tiandySMDSensToLabel(rule.Sensitivity),
		Human:       rule.Human,
		Vehicle:     rule.Vehicle,
		Animal:      false,
		Supported:   true,
		TableName:   ruleType,
	}, nil
}

func (t *tiandyAdapter) SetSMD(ctx context.Context, channel int, req SMDConfigUpdate) (SMDConfigInfo, error) {
	ch1, err := t.channel1(channel)
	if err != nil {
		return SMDConfigInfo{}, err
	}
	if req.Sensitivity != nil {
		if _, ok := tiandySMDLabelToSens(*req.Sensitivity); !ok {
			return SMDConfigInfo{}, fmt.Errorf("sensitivity %q must be Low, Middle, or High: %w", *req.Sensitivity, ErrInvalidParam)
		}
	}
	ruleType, supported, err := t.pickSmartRule(ctx, ch1)
	if err != nil {
		return SMDConfigInfo{}, wrapTiandyErr("GetSmartCapabilities", err)
	}
	if !supported {
		return SMDConfigInfo{}, fmt.Errorf("tiandy channel %d does not support AI SMD: %w", ch1, ErrUnsupported)
	}
	cur, err := t.client.GetSmartRule(ctx, ruleType, ch1)
	if err != nil {
		return SMDConfigInfo{}, wrapTiandyErr("GetSmartRule("+ruleType+")", err)
	}
	if req.Enabled != nil {
		cur.Enabled = *req.Enabled
	}
	if req.Sensitivity != nil {
		cur.Sensitivity, _ = tiandySMDLabelToSens(*req.Sensitivity)
	}
	if req.Human != nil {
		cur.Human = *req.Human
	}
	if req.Vehicle != nil {
		cur.Vehicle = *req.Vehicle
	}
	if err := t.client.SetSmartRule(ctx, ruleType, ch1, cur); err != nil {
		return SMDConfigInfo{}, wrapTiandyErr("SetSmartRule("+ruleType+")", err)
	}
	return t.GetSMD(ctx, channel)
}

// ============================================================================
// 5. DeterrenceManager (WhiteLight + PlayAudio, Gated by AllCapabilities)
// ============================================================================

func (t *tiandyAdapter) GetDeterrence(ctx context.Context, channel int) (DeterrenceInfo, error) {
	ch1, err := t.channel1(channel)
	if err != nil {
		return DeterrenceInfo{}, err
	}
	allCaps, capErr := t.client.GetAllCapabilities(ctx)
	if capErr != nil && (errors.Is(capErr, tiandy.ErrAuthFailed) || errors.Is(capErr, tiandy.ErrAccountLocked)) {
		return DeterrenceInfo{}, wrapTiandyErr("GetAllCapabilities", capErr)
	}
	hasLight := allCaps.HasWhiteLight()
	hasSpeaker := allCaps.HasLoudSpeaker()
	lightOn := false

	wl, wlErr := t.client.GetWhiteLight(ctx, ch1)
	if wlErr == nil {
		if len(allCaps.Flags) == 0 {
			hasLight = true
		}
		lightOn = wl.Enabled
	} else if errors.Is(wlErr, tiandy.ErrAuthorityDenied) || errors.Is(wlErr, tiandy.ErrAuthFailed) {
		return DeterrenceInfo{}, wrapTiandyErr("GetWhiteLight", wlErr)
	}

	return DeterrenceInfo{
		Supported:        hasLight || hasSpeaker,
		SupportedLight:   hasLight,
		SupportedSpeaker: hasSpeaker,
		LightOn:          lightOn,
		SpeakerOn:        false,
	}, nil
}

func (t *tiandyAdapter) TriggerDeterrence(ctx context.Context, channel int, target string, enable bool) (DeterrenceInfo, error) {
	ch1, err := t.channel1(channel)
	if err != nil {
		return DeterrenceInfo{}, err
	}
	switch strings.ToLower(strings.TrimSpace(target)) {
	case "white_light", "whitelight", "light", "spotlight":
		cfg, _ := t.client.GetWhiteLight(ctx, ch1)
		cfg.Enabled = enable
		if enable {
			cfg.ControlType = "manual"
			cfg.Power = 100
		} else {
			cfg.ControlType = "close"
			cfg.Power = 0
		}
		if err := t.client.SetWhiteLight(ctx, ch1, cfg); err != nil {
			return DeterrenceInfo{}, wrapTiandyErr("SetWhiteLight", err)
		}
	case "speaker", "siren", "alarm":
		action := -1
		if enable {
			action = 1
		}
		if err := t.client.PlayAudio(ctx, ch1, 1, action); err != nil {
			return DeterrenceInfo{}, wrapTiandyErr("PlayAudio", err)
		}
	default:
		return DeterrenceInfo{}, fmt.Errorf("deterrence target %q must be white_light or speaker: %w", target, ErrInvalidParam)
	}
	info, err := t.GetDeterrence(ctx, channel)
	if err == nil && (strings.EqualFold(target, "speaker") || strings.EqualFold(target, "siren") || strings.EqualFold(target, "alarm")) {
		info.SpeakerOn = enable
	}
	return info, err
}

// ============================================================================
// 6. ImouPTZExtrasManager (AllCapabilities oVCA.bNoIntelliTrace)
// ============================================================================

func (t *tiandyAdapter) GetImouPTZExtras(ctx context.Context, channel int) (ImouPTZExtrasInfo, error) {
	if _, err := t.channel1(channel); err != nil {
		return ImouPTZExtrasInfo{}, err
	}
	caps, err := t.client.GetAllCapabilities(ctx)
	if err != nil {
		if errors.Is(err, tiandy.ErrAuthFailed) || errors.Is(err, tiandy.ErrAccountLocked) {
			return ImouPTZExtrasInfo{}, wrapTiandyErr("GetAllCapabilities", err)
		}
		return ImouPTZExtrasInfo{SupportedSmartTrack: false, SupportedLensMask: false}, nil
	}
	return ImouPTZExtrasInfo{
		SupportedSmartTrack: caps.HasSmartTrack(),
		SupportedLensMask:   false,
	}, nil
}

func (t *tiandyAdapter) SetImouPTZExtras(_ context.Context, channel int, req ImouPTZExtrasUpdate) (ImouPTZExtrasInfo, error) {
	if _, err := t.channel1(channel); err != nil {
		return ImouPTZExtrasInfo{}, err
	}
	if req.SmartTrack == nil && req.LensMask == nil {
		return ImouPTZExtrasInfo{}, fmt.Errorf("at least one of smartTrack or lensMask is required: %w", ErrInvalidParam)
	}
	return ImouPTZExtrasInfo{}, fmt.Errorf("tiandy: SmartTrack/LensMask write is not supported via CGI: %w", ErrUnsupported)
}

// ============================================================================
// 7. NVRChannelManager (InputProxy Roster + Status + PoE PSE + Search + CRUD)
// ============================================================================

func (t *tiandyAdapter) ensureDigitalNVR(ctx context.Context) error {
	if t.device.IsNVR {
		return nil
	}
	if caps, err := t.client.GetAllCapabilities(ctx); err == nil && len(caps.Flags) > 0 && !caps.IsDigitalNVR() {
		return fmt.Errorf("tiandy: standalone IPC does not support NVR InputProxy channels (bDigital=false): %w", ErrUnsupported)
	}
	return nil
}

func (t *tiandyAdapter) GetNVRChannelsLive(ctx context.Context) (NVRChannelsLiveInfo, error) {
	if err := t.ensureDigitalNVR(ctx); err != nil {
		return NVRChannelsLiveInfo{}, err
	}
	chs, err := t.client.GetInputProxyChannels(ctx)
	if err != nil {
		return NVRChannelsLiveInfo{}, wrapTiandyErr("GetInputProxyChannels", err)
	}
	statusByCh, _ := t.client.GetInputProxyStatus(ctx)
	pseByCh, _ := t.client.GetInputProxyPSEStatus(ctx)

	out := NVRChannelsLiveInfo{
		TotalChannels: len(chs),
		CurRemote:     len(chs),
		Channels:      make([]NVRChannelLiveInfo, 0, len(chs)),
	}
	for _, ch := range chs {
		online := false
		if ol, ok := statusByCh[ch.ID]; ok {
			online = ol
		} else {
			online = ch.Enabled && ch.IP != ""
		}
		statusStr := "Disconnected"
		switch {
		case online:
			statusStr = "Connected"
			out.ActiveChannels++
		case ch.IP == "" && !ch.Enabled:
			statusStr = "Unconfigured"
		}
		out.Channels = append(out.Channels, NVRChannelLiveInfo{
			Channel:       ch.ID - 1,
			DeviceID:      strconv.Itoa(ch.ID),
			Name:          ch.Name,
			IP:            ch.IP,
			Port:          ch.Port,
			Protocol:      ch.Protocol,
			Vendor:        "Tiandy",
			DeviceType:    ch.DeviceModel,
			Username:      ch.Username,
			Enable:        ch.Enabled,
			PoE:           pseByCh[ch.ID],
			Status:        statusStr,
			Online:        online,
			VideoStandard: ch.VideoStandard,
		})
	}
	return out, nil
}

func (t *tiandyAdapter) DiscoverNVRCameras(ctx context.Context, ipBegin, ipEnd string, _ int) ([]NVRDiscoveredCamera, error) {
	ipBegin = strings.TrimSpace(ipBegin)
	ipEnd = strings.TrimSpace(ipEnd)
	if (ipBegin != "" || ipEnd != "") && (!validTiandyIPv4(ipBegin) || !validTiandyIPv4(ipEnd)) {
		return nil, fmt.Errorf("invalid IPv4 scan range %q..%q: %w", ipBegin, ipEnd, ErrInvalidParam)
	}
	if err := t.ensureDigitalNVR(ctx); err != nil {
		return nil, err
	}
	devs, err := t.client.SearchInputProxyDevices(ctx)
	if err != nil {
		return nil, wrapTiandyErr("SearchInputProxyDevices", err)
	}
	out := make([]NVRDiscoveredCamera, 0, len(devs))
	for _, d := range devs {
		if ipBegin != "" && ipEnd != "" && !ipv4InRange(d.IP, ipBegin, ipEnd) {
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

func (t *tiandyAdapter) ManageNVRChannel(ctx context.Context, req NVRChannelManageRequest) error {
	action := strings.ToLower(strings.TrimSpace(req.Action))
	if req.Channel < 0 {
		return fmt.Errorf("channel %d must be >= 0: %w", req.Channel, ErrInvalidParam)
	}
	if err := t.ensureDigitalNVR(ctx); err != nil {
		return err
	}
	ch1 := req.Channel + 1
	enabled := true
	if req.Enable != nil {
		enabled = *req.Enable
	}
	switch action {
	case "add":
		if !validTiandyIPv4(req.IP) {
			return fmt.Errorf("valid IPv4 ip is required for add action (got %q): %w", req.IP, ErrInvalidParam)
		}
		return wrapTiandyErr("AddInputProxyChannel", t.client.AddInputProxyChannel(ctx, tiandy.InputProxyManageItem{
			Channel:       ch1,
			Name:          req.Name,
			IP:            strings.TrimSpace(req.IP),
			Port:          req.Port,
			Protocol:      req.Protocol,
			Username:      req.Username,
			Secret:        req.Password,
			RemoteChannel: req.RemoteChannel,
			Enabled:       enabled,
		}))
	case "update":
		if req.IP != "" && !validTiandyIPv4(req.IP) {
			return fmt.Errorf("invalid IPv4 ip %q: %w", req.IP, ErrInvalidParam)
		}
		return wrapTiandyErr("UpdateInputProxyChannel", t.client.UpdateInputProxyChannel(ctx, tiandy.InputProxyManageItem{
			Channel:       ch1,
			Name:          req.Name,
			IP:            strings.TrimSpace(req.IP),
			Port:          req.Port,
			Protocol:      req.Protocol,
			Username:      req.Username,
			Secret:        req.Password,
			RemoteChannel: req.RemoteChannel,
			Enabled:       enabled,
		}))
	case "delete":
		return wrapTiandyErr("DeleteInputProxyChannel", t.client.DeleteInputProxyChannel(ctx, ch1))
	default:
		return fmt.Errorf("action %q must be add, update, or delete: %w", req.Action, ErrInvalidParam)
	}
}

// ============================================================================
// 8. DeviceLogReader (POST /ISAPI/ContentMgmt/logSearch)
// ============================================================================

func (t *tiandyAdapter) QueryDeviceLogs(ctx context.Context, start, end time.Time, limit int) ([]DeviceLogItem, error) {
	if !start.IsZero() && !end.IsZero() && end.Before(start) {
		return nil, fmt.Errorf("end time cannot be before start time: %w", ErrInvalidParam)
	}
	if limit <= 0 {
		limit = 50
	}
	if limit > 500 {
		limit = 500
	}
	entries, err := t.client.SearchLogs(ctx, start, end, "ALL", 1, limit)
	if err != nil {
		return nil, wrapTiandyErr("SearchLogs", err)
	}
	out := make([]DeviceLogItem, 0, len(entries))
	for _, e := range entries {
		var parts []string
		if e.SubType != "" {
			parts = append(parts, e.SubType)
		}
		if e.Detail != "" {
			parts = append(parts, e.Detail)
		}
		if e.IP != "" {
			parts = append(parts, "ip="+e.IP)
		}
		out = append(out, DeviceLogItem{
			ID:     e.ID,
			Time:   e.Time,
			Type:   e.Type,
			User:   e.User,
			Detail: strings.Join(parts, ", "),
		})
	}
	return out, nil
}

// ============================================================================
// 9. UsersSessionsManager (ONVIF GetUsers + /CGI/System/Network/ConnectInfo)
// ============================================================================

func (t *tiandyAdapter) GetUsersAndSessions(ctx context.Context) (UsersSessionsInfo, error) {
	users, err := t.client.GetUsers(ctx)
	if err != nil {
		return UsersSessionsInfo{}, wrapTiandyErr("GetUsers", err)
	}
	outUsers := make([]dahua.DeviceUserInfo, 0, len(users))
	for i, u := range users {
		idNum, _ := strconv.Atoi(u.ID)
		if idNum <= 0 {
			idNum = i + 1
		}
		outUsers = append(outUsers, dahua.DeviceUserInfo{
			ID:       idNum,
			Name:     u.Name,
			Group:    u.Level,
			Reserved: strings.EqualFold(u.Name, "admin") || strings.EqualFold(u.Level, "Administrator"),
			Sharable: true,
		})
	}
	outSessions := []dahua.ActiveUserSession{}
	if conns, cerr := t.client.GetConnectInfo(ctx); cerr == nil {
		for i, c := range conns {
			clientType := c.ChannelType
			if c.NetMode != "" {
				if clientType != "" {
					clientType += "/" + c.NetMode
				} else {
					clientType = c.NetMode
				}
			}
			outSessions = append(outSessions, dahua.ActiveUserSession{
				ID:            int64(i + 1),
				Name:          c.UserName,
				ClientAddress: c.UserIP,
				ClientType:    clientType,
				LoginTime:     c.LoginTime,
			})
		}
	}
	return UsersSessionsInfo{
		Users:    outUsers,
		Groups:   []dahua.DeviceUserGroup{{Name: "Administrator"}, {Name: "Operator"}, {Name: "User"}},
		Sessions: outSessions,
	}, nil
}

func (t *tiandyAdapter) KickSession(_ context.Context, sessionID int64) error {
	if sessionID <= 0 {
		return fmt.Errorf("sessionId %d must be > 0: %w", sessionID, ErrInvalidParam)
	}
	return fmt.Errorf("tiandy: kicking active client sessions is not supported: %w", ErrUnsupported)
}

func (t *tiandyAdapter) ManageUser(ctx context.Context, req ManageUserRequest) error {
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
		return wrapTiandyErr("CreateUser", t.client.CreateUser(ctx, name, req.Password, req.Group))
	case "delete":
		return wrapTiandyErr("DeleteUser", t.client.DeleteUser(ctx, name))
	default:
		return fmt.Errorf("action %q must be create or delete: %w", req.Action, ErrInvalidParam)
	}
}

// ============================================================================
// 10. ConfigBackupRestoreManager (Export Metadata + Network-Preserving Reset)
// ============================================================================

func (t *tiandyAdapter) ExportConfigBackup(ctx context.Context) (ConfigBackupInfo, error) {
	res, err := t.client.ExportConfigBackup(ctx)
	if err != nil {
		return ConfigBackupInfo{}, wrapTiandyErr("ExportConfigBackup", err)
	}
	return ConfigBackupInfo{
		Format:     res.Format,
		FileName:   res.FileName,
		SizeBytes:  res.SizeBytes,
		SHA256:     res.SHA256,
		Sections:   res.Sections,
		ExportedAt: res.ExportedAt,
	}, nil
}

func (t *tiandyAdapter) RestoreConfigSafe(ctx context.Context, preserveTables []string) ([]string, error) {
	if err := t.client.RestoreConfigSafe(ctx); err != nil {
		return nil, wrapTiandyErr("RestoreConfigSafe", err)
	}
	seen := map[string]bool{"Network": true}
	preserved := []string{"Network"}
	for _, tbl := range preserveTables {
		tbl = strings.TrimSpace(tbl)
		if tbl == "" || seen[tbl] {
			continue
		}
		seen[tbl] = true
		preserved = append(preserved, tbl)
	}
	return preserved, nil
}

// ============================================================================
// 11. NVRHealthConfig (Record Track State + Timing Record + Uptime)
// ============================================================================

func (t *tiandyAdapter) GetRecordState(ctx context.Context, channelCount int) ([]dahua.RecordChannelState, error) {
	if channelCount <= 0 {
		channelCount = 1
	}
	out := make([]dahua.RecordChannelState, 0, channelCount)
	var firstErr error
	for ch := 0; ch < channelCount; ch++ {
		tr, err := t.client.GetRecordTrack(ctx, ch+1)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			if errors.Is(err, tiandy.ErrAuthFailed) || errors.Is(err, tiandy.ErrAccountLocked) {
				return nil, wrapTiandyErr("GetRecordState", err)
			}
			continue
		}
		fullDays := 0
		for _, s := range tr.Slots {
			if strings.HasPrefix(s.BeginTime, "00:00") && (strings.HasPrefix(s.EndTime, "24:00") || strings.HasPrefix(s.EndTime, "23:59")) {
				fullDays++
			}
		}
		mode := 2 // off
		if tr.Enabled {
			mode = 0 // schedule
			if fullDays >= 7 {
				mode = 1 // 24x7
			}
		}
		out = append(out, dahua.RecordChannelState{
			Channel:    ch,
			Enable:     tr.Enabled,
			Mode:       mode,
			Timing24x7: tr.Enabled && fullDays >= 7,
		})
	}
	if len(out) == 0 && firstErr != nil {
		return nil, wrapTiandyErr("GetRecordState", firstErr)
	}
	return out, nil
}

func (t *tiandyAdapter) EnableTimingRecord(ctx context.Context, channels []int) error {
	if len(channels) == 0 {
		channels = []int{0}
	}
	for _, ch := range channels {
		if ch < 0 {
			return fmt.Errorf("channel %d must be >= 0: %w", ch, ErrInvalidParam)
		}
		cfg := tiandy.RecordTrackConfig{
			Channel: ch + 1,
			Enabled: true,
			Slots:   buildTiandyFullWeekSlots("CMR"),
		}
		if err := t.client.SetRecordTrack(ctx, ch+1, cfg); err != nil {
			return wrapTiandyErr("EnableTimingRecord", err)
		}
	}
	return nil
}

func (t *tiandyAdapter) RestartRecording(ctx context.Context, channels []int) error {
	return t.EnableTimingRecord(ctx, channels)
}

func (t *tiandyAdapter) GetUptime(ctx context.Context) (time.Duration, error) {
	di, err := t.client.GetDeviceInfo(ctx)
	if err != nil {
		return 0, wrapTiandyErr("GetUptime", err)
	}
	if di.UptimeSeconds <= 0 {
		return 0, fmt.Errorf("tiandy: deviceInfo did not report uptime: %w", ErrUnsupported)
	}
	return time.Duration(di.UptimeSeconds) * time.Second, nil
}
