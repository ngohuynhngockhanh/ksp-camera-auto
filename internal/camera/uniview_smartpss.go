package camera

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/uniview"
)

// Compile-time interface conformance checks for all 10 SmartPSS / NVR
// superpower interfaces on *univiewCamera.
var (
	_ PTZPresetManager           = (*univiewCamera)(nil)
	_ HDDHealthDevice            = (*univiewCamera)(nil)
	_ SystemTelemetryDevice      = (*univiewCamera)(nil)
	_ SMDManager                 = (*univiewCamera)(nil)
	_ DeterrenceManager          = (*univiewCamera)(nil)
	_ ImouPTZExtrasManager       = (*univiewCamera)(nil)
	_ NVRChannelManager          = (*univiewCamera)(nil)
	_ DeviceLogReader            = (*univiewCamera)(nil)
	_ UsersSessionsManager       = (*univiewCamera)(nil)
	_ ConfigBackupRestoreManager = (*univiewCamera)(nil)
)

// ============================================================================
// 1. PTZPresetManager (GET /LAPI/V1.0/Channels/<id>/PTZ/Presets)
// ============================================================================

func (u *univiewCamera) GetPTZPresets(ctx context.Context, channel int) ([]PTZPresetInfo, error) {
	ch, err := u.univiewChannel(channel)
	if err != nil {
		return nil, err
	}
	presets, err := u.client.GetPTZPresets(ctx, ch)
	if err != nil {
		return nil, wrapUniviewErr("GetPTZPresets", err)
	}
	out := make([]PTZPresetInfo, 0, len(presets))
	for _, p := range presets {
		out = append(out, PTZPresetInfo{
			Index:   p.ID,
			Name:    p.Name,
			Pan:     p.Pan,
			Tilt:    p.Tilt,
			Zoom:    p.Zoom,
			Enabled: p.Enabled,
		})
	}
	return out, nil
}

// ============================================================================
// 2. HDDHealthDevice (GET /LAPI/V1.0/Storage/SMART)
// ============================================================================

func (u *univiewCamera) GetHDDHealth(ctx context.Context) ([]HDDHealthInfo, error) {
	disks, err := u.client.GetStorageSMART(ctx)
	if err != nil {
		return nil, wrapUniviewErr("GetStorageSMART", err)
	}
	out := make([]HDDHealthInfo, 0, len(disks))
	for _, d := range disks {
		attrs := d.Attributes
		if attrs == nil {
			attrs = []dahua.SMARTAttribute{}
		}
		out = append(out, HDDHealthInfo{
			Name:                 d.Name,
			Model:                d.Model,
			Serial:               d.Serial,
			Firmware:             d.Firmware,
			Bus:                  d.Bus,
			WorkGroup:            d.WorkGroup,
			CapacityMB:           d.CapacityMB,
			UsedMB:               d.UsedMB,
			TemperatureC:         d.TemperatureC,
			PowerOnHours:         d.PowerOnHours,
			ReallocatedSectors:   d.ReallocatedSectors,
			PendingSectors:       d.PendingSectors,
			UncorrectableSectors: d.UncorrectableSectors,
			CRCErrors:            d.CRCErrors,
			Health:               d.Health,
			HealthReason:         d.HealthReason,
			SmartSupported:       d.SmartSupported,
			IsSD:                 d.IsSD,
			Attributes:           attrs,
		})
	}
	return out, nil
}

// ============================================================================
// 3. SystemTelemetryDevice (DeviceBasicInfo + DiagnoseInfo/Status)
// ============================================================================

func (u *univiewCamera) GetSystemTelemetry(ctx context.Context) (SystemTelemetryInfo, error) {
	basic, err := u.client.GetDeviceBasicInfo(ctx)
	if err != nil {
		return SystemTelemetryInfo{}, wrapUniviewErr("GetDeviceBasicInfo", err)
	}
	out := SystemTelemetryInfo{
		SerialNumber:    basic.SerialNumber,
		DeviceType:      basic.DeviceModel,
		FirmwareVersion: basic.FirmwareVersion,
		Processor:       basic.HardwareVersion,
		HasRTC:          true,
	}
	if diag, derr := u.client.GetDiagnoseInfo(ctx); derr == nil {
		out.CPUUsagePercent = diag.CPUUsagePercent
		out.MemoryTotalMB = diag.MemoryTotalMB
		out.MemoryFreeMB = diag.MemoryFreeMB
		out.MemoryUsedMB = diag.MemoryUsedMB
		out.MemoryUsedPercent = diag.MemoryUsedPercent
		out.UptimeSeconds = diag.UptimeSeconds
	} else if errors.Is(derr, uniview.ErrAuthorityDenied) {
		out.AuthorityLimited = true
	}
	return out, nil
}

// ============================================================================
// 4. SMDManager (Uniview Ultra Motion Detection: /Smart/UltraMotionDetection)
// ============================================================================

func univiewUMDSensitivityLabel(raw int) string {
	switch {
	case raw <= 33:
		return "Low"
	case raw >= 67:
		return "High"
	default:
		return "Middle"
	}
}

func univiewUMDSensitivityValue(label string) (int, bool) {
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

func (u *univiewCamera) GetSMD(ctx context.Context, channel int) (SMDConfigInfo, error) {
	ch, err := u.univiewChannel(channel)
	if err != nil {
		return SMDConfigInfo{}, err
	}
	umd, err := u.client.GetUMD(ctx, ch)
	if err != nil {
		if errors.Is(err, uniview.ErrUnsupported) {
			return SMDConfigInfo{
				Enabled:     false,
				Sensitivity: "Middle",
				Supported:   false,
				TableName:   "UltraMotionDetection",
			}, nil
		}
		return SMDConfigInfo{}, wrapUniviewErr("GetUMD", err)
	}
	return SMDConfigInfo{
		Enabled:     umd.Enabled,
		Sensitivity: univiewUMDSensitivityLabel(umd.Sensitivity),
		Human:       umd.HumanEnabled,
		Vehicle:     umd.MotorVehicleEnabled || umd.NonMotorVehicleEnabled,
		Animal:      false,
		Supported:   true,
		TableName:   "UltraMotionDetection",
	}, nil
}

func (u *univiewCamera) SetSMD(ctx context.Context, channel int, req SMDConfigUpdate) (SMDConfigInfo, error) {
	ch, err := u.univiewChannel(channel)
	if err != nil {
		return SMDConfigInfo{}, err
	}
	if req.Sensitivity != nil {
		if _, ok := univiewUMDSensitivityValue(*req.Sensitivity); !ok {
			return SMDConfigInfo{}, fmt.Errorf("sensitivity %q must be Low, Middle, or High: %w", *req.Sensitivity, ErrInvalidParam)
		}
	}
	cur, err := u.client.GetUMD(ctx, ch)
	if err != nil {
		return SMDConfigInfo{}, wrapUniviewErr("GetUMD", err)
	}
	if req.Enabled != nil {
		cur.Enabled = *req.Enabled
	}
	if req.Sensitivity != nil {
		if v, ok := univiewUMDSensitivityValue(*req.Sensitivity); ok {
			cur.Sensitivity = v
		}
	}
	if req.Human != nil {
		cur.HumanEnabled = *req.Human
	}
	if req.Vehicle != nil {
		cur.MotorVehicleEnabled = *req.Vehicle
		cur.NonMotorVehicleEnabled = *req.Vehicle
	}
	if err := u.client.SetUMD(ctx, ch, cur); err != nil {
		return SMDConfigInfo{}, wrapUniviewErr("SetUMD", err)
	}
	return u.GetSMD(ctx, channel)
}

// ============================================================================
// 5. DeterrenceManager (Tri-Guard WhiteLight / SoundLightAlarm; ErrUnsupported otherwise)
// ============================================================================

func (u *univiewCamera) GetDeterrence(ctx context.Context, channel int) (DeterrenceInfo, error) {
	ch, err := u.univiewChannel(channel)
	if err != nil {
		return DeterrenceInfo{}, err
	}
	st, err := u.client.GetDeterrence(ctx, ch)
	if err != nil {
		return DeterrenceInfo{}, wrapUniviewErr("GetDeterrence", err)
	}
	return DeterrenceInfo{
		Supported:        st.SupportedLight || st.SupportedSpeaker,
		SupportedLight:   st.SupportedLight,
		SupportedSpeaker: st.SupportedSpeaker,
		LightOn:          st.LightOn,
		SpeakerOn:        st.SpeakerOn,
	}, nil
}

func (u *univiewCamera) TriggerDeterrence(ctx context.Context, channel int, target string, enable bool) (DeterrenceInfo, error) {
	ch, err := u.univiewChannel(channel)
	if err != nil {
		return DeterrenceInfo{}, err
	}
	if err := u.client.SetDeterrence(ctx, ch, target, enable); err != nil {
		return DeterrenceInfo{}, wrapUniviewErr("SetDeterrence", err)
	}
	return u.GetDeterrence(ctx, channel)
}

// ============================================================================
// 6. ImouPTZExtrasManager (PTZ AutoTracking when supported; LensMask unsupported)
// ============================================================================

func (u *univiewCamera) GetImouPTZExtras(ctx context.Context, channel int) (ImouPTZExtrasInfo, error) {
	ch, err := u.univiewChannel(channel)
	if err != nil {
		return ImouPTZExtrasInfo{}, err
	}
	enabled, err := u.client.GetAutoTracking(ctx, ch)
	if err != nil {
		if errors.Is(err, uniview.ErrUnsupported) {
			return ImouPTZExtrasInfo{
				SupportedSmartTrack: false,
				SupportedLensMask:   false,
			}, nil
		}
		return ImouPTZExtrasInfo{}, wrapUniviewErr("GetAutoTracking", err)
	}
	return ImouPTZExtrasInfo{
		SupportedSmartTrack: true,
		SupportedLensMask:   false,
		SmartTrack:          enabled,
		LensMask:            false,
	}, nil
}

func (u *univiewCamera) SetImouPTZExtras(ctx context.Context, channel int, req ImouPTZExtrasUpdate) (ImouPTZExtrasInfo, error) {
	ch, err := u.univiewChannel(channel)
	if err != nil {
		return ImouPTZExtrasInfo{}, err
	}
	if req.SmartTrack == nil && req.LensMask == nil {
		return ImouPTZExtrasInfo{}, fmt.Errorf("at least one of smartTrack or lensMask is required: %w", ErrInvalidParam)
	}
	if req.LensMask != nil {
		return ImouPTZExtrasInfo{}, fmt.Errorf("uniview: privacy lens mask is not supported: %w", ErrUnsupported)
	}
	if err := u.client.SetAutoTracking(ctx, ch, *req.SmartTrack); err != nil {
		return ImouPTZExtrasInfo{}, wrapUniviewErr("SetAutoTracking", err)
	}
	return u.GetImouPTZExtras(ctx, channel)
}

// ============================================================================
// 7. NVRChannelManager (ChannelDetailInfos CRUD + SearchDevices; ZERO passwords!)
// ============================================================================

func (u *univiewCamera) GetNVRChannelsLive(ctx context.Context) (NVRChannelsLiveInfo, error) {
	chs, err := u.client.GetChannelDetailInfos(ctx)
	if err != nil {
		return NVRChannelsLiveInfo{}, wrapUniviewErr("GetChannelDetailInfos", err)
	}
	out := NVRChannelsLiveInfo{
		TotalChannels: len(chs),
		CurRemote:     len(chs),
		Channels:      make([]NVRChannelLiveInfo, 0, len(chs)),
	}
	for _, c := range chs {
		if c.Online {
			out.ActiveChannels++
		}
		ch0 := c.ID - 1
		if ch0 < 0 {
			ch0 = 0
		}
		out.Channels = append(out.Channels, NVRChannelLiveInfo{
			Channel:     ch0,
			DeviceID:    strconv.Itoa(c.ID),
			Name:        c.Name,
			IP:          c.Address,
			Port:        c.Port,
			HTTPPort:    c.HTTPPort,
			RTSPPort:    c.RTSPPort,
			Protocol:    c.Protocol,
			Vendor:      c.Vendor,
			DeviceType:  c.DeviceModel,
			Username:    c.Username,
			Enable:      c.Enabled,
			PoE:         c.PoE,
			Status:      c.Status,
			Online:      c.Online,
			BitRateKbps: c.BitRateKbps,
		})
	}
	return out, nil
}

func (u *univiewCamera) DiscoverNVRCameras(ctx context.Context, ipBegin, ipEnd string, timeoutSeconds int) ([]NVRDiscoveredCamera, error) {
	ipBegin = strings.TrimSpace(ipBegin)
	ipEnd = strings.TrimSpace(ipEnd)
	if (ipBegin != "" || ipEnd != "") && (!uniview.ValidIPv4(ipBegin) || !uniview.ValidIPv4(ipEnd)) {
		return nil, fmt.Errorf("invalid IPv4 scan range %q..%q: %w", ipBegin, ipEnd, ErrInvalidParam)
	}
	devs, err := u.client.SearchNVRDevices(ctx, ipBegin, ipEnd, timeoutSeconds)
	if err != nil {
		return nil, wrapUniviewErr("SearchNVRDevices", err)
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

func (u *univiewCamera) ManageNVRChannel(ctx context.Context, req NVRChannelManageRequest) error {
	action := strings.ToLower(strings.TrimSpace(req.Action))
	if req.Channel < 0 {
		return fmt.Errorf("channel %d must be >= 0: %w", req.Channel, ErrInvalidParam)
	}
	chID := req.Channel + 1
	switch action {
	case "add":
		if !uniview.ValidIPv4(req.IP) {
			return fmt.Errorf("valid IPv4 ip is required for add action (got %q): %w", req.IP, ErrInvalidParam)
		}
		return wrapUniviewErr("AddNVRChannel", u.client.AddNVRChannel(ctx, uniview.NVRChannelWriteReq{
			ID:            chID,
			Name:          req.Name,
			Address:       req.IP,
			Port:          req.Port,
			HTTPPort:      req.HTTPPort,
			RTSPPort:      req.RTSPPort,
			Protocol:      req.Protocol,
			Vendor:        req.Vendor,
			Username:      req.Username,
			Secret:        req.Password,
			RemoteChannel: req.RemoteChannel,
			Enabled:       req.Enable,
		}))
	case "update":
		if strings.TrimSpace(req.IP) != "" && !uniview.ValidIPv4(req.IP) {
			return fmt.Errorf("invalid IPv4 ip %q: %w", req.IP, ErrInvalidParam)
		}
		return wrapUniviewErr("UpdateNVRChannel", u.client.UpdateNVRChannel(ctx, chID, uniview.NVRChannelWriteReq{
			ID:            chID,
			Name:          req.Name,
			Address:       req.IP,
			Port:          req.Port,
			HTTPPort:      req.HTTPPort,
			RTSPPort:      req.RTSPPort,
			Protocol:      req.Protocol,
			Vendor:        req.Vendor,
			Username:      req.Username,
			Secret:        req.Password,
			RemoteChannel: req.RemoteChannel,
			Enabled:       req.Enable,
		}))
	case "delete":
		return wrapUniviewErr("DeleteNVRChannel", u.client.DeleteNVRChannel(ctx, chID))
	default:
		return fmt.Errorf("action %q must be add, update, or delete: %w", req.Action, ErrInvalidParam)
	}
}

// ============================================================================
// 8. DeviceLogReader (POST /LAPI/V1.0/System/Log/Query)
// ============================================================================

func (u *univiewCamera) QueryDeviceLogs(ctx context.Context, start, end time.Time, limit int) ([]DeviceLogItem, error) {
	if !start.IsZero() && !end.IsZero() && end.Before(start) {
		return nil, fmt.Errorf("end time cannot be before start time: %w", ErrInvalidParam)
	}
	if limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}
	var begUnix, endUnix int64
	if !start.IsZero() {
		begUnix = start.Unix()
	}
	if !end.IsZero() {
		endUnix = end.Unix()
	}
	entries, err := u.client.QueryLogs(ctx, uniview.LogQueryReq{
		BeginTime: begUnix,
		EndTime:   endUnix,
		Limit:     limit,
	})
	if err != nil {
		return nil, wrapUniviewErr("QueryLogs", err)
	}
	out := make([]DeviceLogItem, 0, len(entries))
	for _, it := range entries {
		logType := it.MainType
		if it.SubType != "" {
			if logType != "" {
				logType += "/" + it.SubType
			} else {
				logType = it.SubType
			}
		}
		detail := it.Detail
		if it.RemoteIP != "" {
			if detail != "" {
				detail += ", ip=" + it.RemoteIP
			} else {
				detail = "ip=" + it.RemoteIP
			}
		}
		out = append(out, DeviceLogItem{
			ID:     it.ID,
			Time:   it.Time,
			Type:   logType,
			User:   it.User,
			Detail: detail,
		})
	}
	return out, nil
}

// ============================================================================
// 9. UsersSessionsManager (ZERO password hashes; KickSession -> ErrUnsupported)
// ============================================================================

func (u *univiewCamera) GetUsersAndSessions(ctx context.Context) (UsersSessionsInfo, error) {
	users, err := u.client.GetUsers(ctx)
	if err != nil {
		return UsersSessionsInfo{}, wrapUniviewErr("GetUsers", err)
	}
	outUsers := make([]dahua.DeviceUserInfo, 0, len(users))
	for _, usr := range users {
		role := usr.Role
		if role == "" {
			if usr.Level == 0 {
				role = "Administrator"
			} else if usr.Level == 1 {
				role = "Operator"
			} else {
				role = "User"
			}
		}
		outUsers = append(outUsers, dahua.DeviceUserInfo{
			ID:       usr.ID,
			Name:     usr.Name,
			Group:    role,
			Memo:     usr.Memo,
			Reserved: usr.Level == 0,
			Sharable: true,
		})
	}
	groups := []dahua.DeviceUserGroup{
		{Name: "Administrator"},
		{Name: "Operator"},
		{Name: "User"},
	}
	return UsersSessionsInfo{
		Users:    outUsers,
		Groups:   groups,
		Sessions: []dahua.ActiveUserSession{},
	}, nil
}

func (u *univiewCamera) KickSession(_ context.Context, sessionID int64) error {
	if sessionID <= 0 {
		return fmt.Errorf("sessionId %d must be > 0: %w", sessionID, ErrInvalidParam)
	}
	return fmt.Errorf("uniview: kicking active sessions is not supported by LAPI V1.0: %w", ErrUnsupported)
}

func (u *univiewCamera) ManageUser(ctx context.Context, req ManageUserRequest) error {
	action := strings.ToLower(strings.TrimSpace(req.Action))
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return fmt.Errorf("username is required: %w", ErrInvalidParam)
	}
	switch action {
	case "create":
		if req.Password == "" {
			return fmt.Errorf("credential is required to create a user: %w", ErrInvalidParam)
		}
		lvl := 2
		lowGrp := strings.ToLower(strings.TrimSpace(req.Group))
		switch {
		case strings.Contains(lowGrp, "admin"):
			lvl = 0
		case strings.Contains(lowGrp, "oper"):
			lvl = 1
		}
		return wrapUniviewErr("CreateUser", u.client.CreateUser(ctx, uniview.CreateUserReq{
			Name:    name,
			Secret:  req.Password,
			Level:   lvl,
			Enabled: true,
			Memo:    req.Memo,
		}))
	case "delete":
		users, err := u.client.GetUsers(ctx)
		if err != nil {
			return wrapUniviewErr("GetUsers", err)
		}
		targetID := 0
		for _, usr := range users {
			if strings.EqualFold(usr.Name, name) || strconv.Itoa(usr.ID) == name {
				targetID = usr.ID
				break
			}
		}
		if targetID <= 0 {
			if n, nerr := strconv.Atoi(name); nerr == nil && n > 0 {
				targetID = n
			}
		}
		if targetID <= 0 {
			return fmt.Errorf("uniview ManageUser: user %q not found: %w", name, ErrInvalidParam)
		}
		return wrapUniviewErr("DeleteUser", u.client.DeleteUser(ctx, targetID))
	default:
		return fmt.Errorf("action %q must be create or delete: %w", req.Action, ErrInvalidParam)
	}
}

// ============================================================================
// 10. ConfigBackupRestoreManager (Export metadata only + Safe Mode:1 Reset!)
// ============================================================================

func (u *univiewCamera) ExportConfigBackup(ctx context.Context) (ConfigBackupInfo, error) {
	meta, err := u.client.ExportConfigBackup(ctx)
	if err != nil {
		return ConfigBackupInfo{}, wrapUniviewErr("ExportConfigBackup", err)
	}
	return ConfigBackupInfo{
		Format:     meta.Format,
		FileName:   meta.FileName,
		SizeBytes:  meta.SizeBytes,
		SHA256:     meta.SHA256,
		Sections:   meta.Sections,
		ExportedAt: meta.ExportedAt,
	}, nil
}

// RestoreConfigSafe invokes LAPI FactoryDefault with hardcoded Mode:1 (soft,
// network-preserving reset; NEVER hard-wipe Mode:0).
func (u *univiewCamera) RestoreConfigSafe(ctx context.Context, preserveTables []string) ([]string, error) {
	if err := u.client.FactoryDefaultSafe(ctx); err != nil {
		return nil, wrapUniviewErr("FactoryDefaultSafe", err)
	}
	seen := map[string]bool{"Network": true, "Users": true}
	preserved := []string{"Network", "Users"}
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
