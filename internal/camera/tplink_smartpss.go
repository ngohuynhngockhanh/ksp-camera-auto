package camera

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/tplink"
)

// Compile-time interface conformance checks for all 10 SmartPSS / NVR
// superpower interfaces on *tplinkCamera (including ImouPTZExtrasManager for
// Tapo/VIGI lens_mask + target_track).
var (
	_ PTZPresetManager           = (*tplinkCamera)(nil)
	_ HDDHealthDevice            = (*tplinkCamera)(nil)
	_ SystemTelemetryDevice      = (*tplinkCamera)(nil)
	_ SMDManager                 = (*tplinkCamera)(nil)
	_ DeterrenceManager          = (*tplinkCamera)(nil)
	_ ImouPTZExtrasManager       = (*tplinkCamera)(nil)
	_ NVRChannelManager          = (*tplinkCamera)(nil)
	_ DeviceLogReader            = (*tplinkCamera)(nil)
	_ UsersSessionsManager       = (*tplinkCamera)(nil)
	_ ConfigBackupRestoreManager = (*tplinkCamera)(nil)
)

// ============================================================================
// 1. PTZPresetManager (Dual-Plane: stok `preset.preset` / ONVIF GetPresets)
// ============================================================================

func (t *tplinkCamera) GetPTZPresets(ctx context.Context, channel int) ([]PTZPresetInfo, error) {
	ch, err := t.tplinkChannel(channel)
	if err != nil {
		return nil, err
	}
	presets, err := t.client.GetPTZPresets(ctx, ch)
	if err != nil {
		return nil, wrapTPLinkErr("GetPTZPresets", err)
	}
	out := make([]PTZPresetInfo, 0, len(presets))
	for _, p := range presets {
		out = append(out, PTZPresetInfo{
			Index:    p.Index,
			Name:     p.Name,
			Pan:      p.Pan,
			Tilt:     p.Tilt,
			Zoom:     p.Zoom,
			Speed:    p.Speed,
			StayTime: p.StayTime,
			Enabled:  true,
		})
	}
	return out, nil
}

// ============================================================================
// 2. HDDHealthDevice (`harddisk_manage` hd_info + smart_info)
// ============================================================================

func (t *tplinkCamera) GetHDDHealth(ctx context.Context) ([]HDDHealthInfo, error) {
	disks, err := t.client.GetHDDHealth(ctx)
	if err != nil {
		return nil, wrapTPLinkErr("GetHDDHealth", err)
	}
	out := make([]HDDHealthInfo, 0, len(disks))
	for _, d := range disks {
		attrs := d.Attributes
		if attrs == nil {
			attrs = []dahua.SMARTAttribute{}
		}
		health := dahua.HDDHealthHealthy
		var warnings []string

		stLow := strings.ToLower(strings.TrimSpace(d.Status))
		if stLow == "error" || stLow == "broken" || stLow == "abnormal" {
			health = dahua.HDDHealthCritical
			warnings = append(warnings, "disk_error:"+d.Status)
		} else if stLow == "unformatted" || stLow == "uninitialized" {
			health = dahua.HDDHealthWarning
			warnings = append(warnings, "disk_needs_format")
		}
		if d.TemperatureC >= 60 {
			health = dahua.HDDHealthCritical
			warnings = append(warnings, fmt.Sprintf("critical_temperature:%dC", d.TemperatureC))
		} else if d.TemperatureC >= 55 && health == dahua.HDDHealthHealthy {
			health = dahua.HDDHealthWarning
			warnings = append(warnings, fmt.Sprintf("high_temperature:%dC", d.TemperatureC))
		}
		if d.UncorrectableSectors > 0 {
			health = dahua.HDDHealthCritical
			warnings = append(warnings, fmt.Sprintf("uncorrectable_sectors:%d", d.UncorrectableSectors))
		}
		if d.ReallocatedSectors > 0 {
			if health == dahua.HDDHealthHealthy {
				health = dahua.HDDHealthWarning
			}
			warnings = append(warnings, fmt.Sprintf("reallocated_sectors:%d", d.ReallocatedSectors))
		}
		if d.PendingSectors > 0 {
			if health == dahua.HDDHealthHealthy {
				health = dahua.HDDHealthWarning
			}
			warnings = append(warnings, fmt.Sprintf("pending_sectors:%d", d.PendingSectors))
		}

		out = append(out, HDDHealthInfo{
			Name:                 d.Name,
			Model:                d.Model,
			Serial:               d.Serial,
			Firmware:             d.Firmware,
			Bus:                  d.Bus,
			CapacityMB:           d.CapacityMB,
			UsedMB:               d.UsedMB,
			TemperatureC:         d.TemperatureC,
			PowerOnHours:         d.PowerOnHours,
			ReallocatedSectors:   d.ReallocatedSectors,
			PendingSectors:       d.PendingSectors,
			UncorrectableSectors: d.UncorrectableSectors,
			CRCErrors:            d.CRCErrors,
			Health:               health,
			HealthReason:         strings.Join(warnings, "; "),
			SmartSupported:       d.SmartSupported,
			IsSD:                 d.IsSD,
			Attributes:           attrs,
		})
	}
	return out, nil
}

// ============================================================================
// 3. SystemTelemetryDevice (Dual-Plane: stok `device_info`+`system.sys` / ONVIF)
// ============================================================================

func (t *tplinkCamera) GetSystemTelemetry(ctx context.Context) (SystemTelemetryInfo, error) {
	tel, err := t.client.GetSystemTelemetry(ctx)
	if err != nil {
		return SystemTelemetryInfo{}, wrapTPLinkErr("GetSystemTelemetry", err)
	}
	usedMB := int64(0)
	usedPct := 0.0
	if tel.MemoryTotalMB > 0 && tel.MemoryTotalMB >= tel.MemoryFreeMB {
		usedMB = tel.MemoryTotalMB - tel.MemoryFreeMB
		usedPct = float64(usedMB) * 100.0 / float64(tel.MemoryTotalMB)
	}
	return SystemTelemetryInfo{
		CPUUsagePercent:   tel.CPUUsagePercent,
		MemoryTotalMB:     tel.MemoryTotalMB,
		MemoryFreeMB:      tel.MemoryFreeMB,
		MemoryUsedMB:      usedMB,
		MemoryUsedPercent: usedPct,
		UptimeSeconds:     tel.UptimeSeconds,
		SerialNumber:      tel.Info.SerialNumber,
		DeviceType:        tel.Info.Model,
		FirmwareVersion:   tel.Info.FirmwareVersion,
		Processor:         tel.Info.HardwareVersion,
		HasRTC:            true,
		AuthorityLimited:  t.client.IsONVIFOnly(),
	}, nil
}

// ============================================================================
// 4. SMDManager (`people_detection`, `vehicle_detection`, `pet_detection`)
// ============================================================================

func tplinkSMDSensitivityToCanon(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "low":
		return "Low"
	case "high":
		return "High"
	default:
		return "Middle"
	}
}

func tplinkCanonToSMDSensitivity(s string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "low":
		return "low", true
	case "middle", "medium":
		return "medium", true
	case "high":
		return "high", true
	default:
		return "", false
	}
}

func (t *tplinkCamera) GetSMD(ctx context.Context, channel int) (SMDConfigInfo, error) {
	ch, err := t.tplinkChannel(channel)
	if err != nil {
		return SMDConfigInfo{}, err
	}
	cfg, err := t.client.GetSMDConfig(ctx, ch)
	if err != nil {
		return SMDConfigInfo{}, wrapTPLinkErr("GetSMDConfig", err)
	}
	return SMDConfigInfo{
		Enabled:     cfg.Enabled,
		Sensitivity: tplinkSMDSensitivityToCanon(cfg.Sensitivity),
		Human:       cfg.Human,
		Vehicle:     cfg.Vehicle,
		Animal:      cfg.Pet,
		Supported:   cfg.Supported,
		TableName:   "people_detection/vehicle_detection/pet_detection",
	}, nil
}

func (t *tplinkCamera) SetSMD(ctx context.Context, channel int, req SMDConfigUpdate) (SMDConfigInfo, error) {
	ch, err := t.tplinkChannel(channel)
	if err != nil {
		return SMDConfigInfo{}, err
	}
	if req.Sensitivity != nil {
		if _, ok := tplinkCanonToSMDSensitivity(*req.Sensitivity); !ok {
			return SMDConfigInfo{}, fmt.Errorf("sensitivity %q must be Low, Middle, or High: %w", *req.Sensitivity, ErrInvalidParam)
		}
	}
	cur, err := t.client.GetSMDConfig(ctx, ch)
	if err != nil {
		return SMDConfigInfo{}, wrapTPLinkErr("GetSMDConfig", err)
	}
	if !cur.Supported {
		return SMDConfigInfo{}, fmt.Errorf("tplink channel %d does not support smart detection: %w", ch+1, ErrUnsupported)
	}
	if req.Sensitivity != nil {
		cur.Sensitivity, _ = tplinkCanonToSMDSensitivity(*req.Sensitivity)
	}
	if req.Enabled != nil {
		if !*req.Enabled {
			cur.Human, cur.Vehicle, cur.Pet = false, false, false
		} else if !cur.Human && !cur.Vehicle && !cur.Pet {
			if cur.HumanSupported {
				cur.Human = true
			}
			if cur.VehicleSupported {
				cur.Vehicle = true
			}
		}
	}
	if req.Human != nil {
		cur.Human = *req.Human
	}
	if req.Vehicle != nil {
		cur.Vehicle = *req.Vehicle
	}
	if req.Animal != nil {
		cur.Pet = *req.Animal
	}
	if err := t.client.SetSMDConfig(ctx, ch, cur); err != nil {
		return SMDConfigInfo{}, wrapTPLinkErr("SetSMDConfig", err)
	}
	return t.GetSMD(ctx, channel)
}

// ============================================================================
// 5. DeterrenceManager (`msg_alarm` siren + `white_lamp_config`/`led` spotlight)
// ============================================================================

func (t *tplinkCamera) GetDeterrence(ctx context.Context, channel int) (DeterrenceInfo, error) {
	ch, err := t.tplinkChannel(channel)
	if err != nil {
		return DeterrenceInfo{}, err
	}
	det, err := t.client.GetDeterrence(ctx, ch)
	if err != nil {
		return DeterrenceInfo{}, wrapTPLinkErr("GetDeterrence", err)
	}
	return DeterrenceInfo{
		Supported:        det.SupportedLight || det.SupportedSpeaker,
		SupportedLight:   det.SupportedLight,
		SupportedSpeaker: det.SupportedSpeaker,
		LightOn:          det.LightOn,
		SpeakerOn:        det.SpeakerOn,
	}, nil
}

func (t *tplinkCamera) TriggerDeterrence(ctx context.Context, channel int, target string, enable bool) (DeterrenceInfo, error) {
	ch, err := t.tplinkChannel(channel)
	if err != nil {
		return DeterrenceInfo{}, err
	}
	switch strings.ToLower(strings.TrimSpace(target)) {
	case "white_light", "whitelight", "light", "spotlight":
		if err := t.client.TriggerSpotlight(ctx, ch, enable); err != nil {
			return DeterrenceInfo{}, wrapTPLinkErr("TriggerSpotlight", err)
		}
	case "speaker", "siren", "alarm":
		if err := t.client.TriggerSiren(ctx, ch, enable); err != nil {
			return DeterrenceInfo{}, wrapTPLinkErr("TriggerSiren", err)
		}
	default:
		return DeterrenceInfo{}, fmt.Errorf("deterrence target %q must be white_light or speaker: %w", target, ErrInvalidParam)
	}
	return t.GetDeterrence(ctx, channel)
}

// ============================================================================
// 6. ImouPTZExtrasManager (Tapo & VIGI `lens_mask` + `target_track`!)
// ============================================================================

func (t *tplinkCamera) GetImouPTZExtras(ctx context.Context, channel int) (ImouPTZExtrasInfo, error) {
	ch, err := t.tplinkChannel(channel)
	if err != nil {
		return ImouPTZExtrasInfo{}, err
	}
	if err := t.ensurePlane(ctx); err != nil {
		return ImouPTZExtrasInfo{}, wrapTPLinkErr("GetImouPTZExtras", err)
	}
	if t.client.IsONVIFOnly() {
		return ImouPTZExtrasInfo{}, fmt.Errorf("tplink lens_mask/target_track require stok session: %w", ErrUnsupported)
	}
	var out ImouPTZExtrasInfo
	if lm, err := t.client.GetLensMask(ctx, ch); err == nil {
		out.SupportedLensMask = true
		out.LensMask = lm
	} else if errors.Is(err, tplink.ErrAuthorityDenied) {
		return ImouPTZExtrasInfo{}, wrapTPLinkErr("GetLensMask", err)
	}
	if tt, err := t.client.GetTargetTrack(ctx, ch); err == nil {
		out.SupportedSmartTrack = true
		out.SmartTrack = tt
	} else if errors.Is(err, tplink.ErrAuthorityDenied) {
		return ImouPTZExtrasInfo{}, wrapTPLinkErr("GetTargetTrack", err)
	}
	return out, nil
}

func (t *tplinkCamera) SetImouPTZExtras(ctx context.Context, channel int, req ImouPTZExtrasUpdate) (ImouPTZExtrasInfo, error) {
	ch, err := t.tplinkChannel(channel)
	if err != nil {
		return ImouPTZExtrasInfo{}, err
	}
	if req.SmartTrack == nil && req.LensMask == nil {
		return ImouPTZExtrasInfo{}, fmt.Errorf("at least one of smartTrack or lensMask is required: %w", ErrInvalidParam)
	}
	if err := t.ensurePlane(ctx); err != nil {
		return ImouPTZExtrasInfo{}, wrapTPLinkErr("SetImouPTZExtras", err)
	}
	if t.client.IsONVIFOnly() {
		return ImouPTZExtrasInfo{}, fmt.Errorf("tplink lens_mask/target_track require stok session: %w", ErrUnsupported)
	}
	if req.LensMask != nil {
		if err := t.client.SetLensMask(ctx, ch, *req.LensMask); err != nil {
			return ImouPTZExtrasInfo{}, wrapTPLinkErr("SetLensMask", err)
		}
	}
	if req.SmartTrack != nil {
		if err := t.client.SetTargetTrack(ctx, ch, *req.SmartTrack); err != nil {
			return ImouPTZExtrasInfo{}, wrapTPLinkErr("SetTargetTrack", err)
		}
	}
	return t.GetImouPTZExtras(ctx, channel)
}

// ============================================================================
// 7. NVRChannelManager (VIGI NVR `chmng` CRUD + LAN discovery; ZERO passwords)
// ============================================================================

func (t *tplinkCamera) GetNVRChannelsLive(ctx context.Context) (NVRChannelsLiveInfo, error) {
	chs, err := t.client.GetNVRChannels(ctx)
	if err != nil {
		return NVRChannelsLiveInfo{}, wrapTPLinkErr("GetNVRChannels", err)
	}
	out := NVRChannelsLiveInfo{
		TotalChannels: len(chs),
		CurRemote:     len(chs),
		Channels:      make([]NVRChannelLiveInfo, 0, len(chs)),
	}
	for _, ch := range chs {
		status := "Disconnected"
		switch {
		case ch.Online:
			status = "Connected"
			out.ActiveChannels++
		case ch.IP == "" && !ch.Enable:
			status = "Unconfigured"
		}
		devID := ch.DeviceID
		if devID == "" {
			devID = strconv.Itoa(ch.Channel + 1)
		}
		out.Channels = append(out.Channels, NVRChannelLiveInfo{
			Channel:     ch.Channel,
			DeviceID:    devID,
			Name:        ch.Name,
			IP:          ch.IP,
			Port:        ch.Port,
			HTTPPort:    ch.HTTPPort,
			RTSPPort:    ch.RTSPPort,
			Protocol:    ch.Protocol,
			Vendor:      ch.Vendor,
			DeviceType:  ch.Model,
			Username:    ch.Username,
			Enable:      ch.Enable,
			PoE:         ch.PoE,
			Status:      status,
			Online:      ch.Online,
			BitRateKbps: ch.BitrateKbps,
		})
	}
	return out, nil
}

func (t *tplinkCamera) DiscoverNVRCameras(ctx context.Context, ipBegin, ipEnd string, _ int) ([]NVRDiscoveredCamera, error) {
	ipBegin = strings.TrimSpace(ipBegin)
	ipEnd = strings.TrimSpace(ipEnd)
	if (ipBegin != "" || ipEnd != "") && (!validTPLinkIPv4(ipBegin) || !validTPLinkIPv4(ipEnd)) {
		return nil, fmt.Errorf("invalid IPv4 scan range %q..%q: %w", ipBegin, ipEnd, ErrInvalidParam)
	}
	devs, err := t.client.DiscoverNVRCameras(ctx)
	if err != nil {
		return nil, wrapTPLinkErr("DiscoverNVRCameras", err)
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

func (t *tplinkCamera) ManageNVRChannel(ctx context.Context, req NVRChannelManageRequest) error {
	action := strings.ToLower(strings.TrimSpace(req.Action))
	if req.Channel < 0 {
		return fmt.Errorf("channel %d must be >= 0: %w", req.Channel, ErrInvalidParam)
	}
	switch action {
	case "add":
		if !validTPLinkIPv4(req.IP) {
			return fmt.Errorf("valid IPv4 ip is required for add action (got %q): %w", req.IP, ErrInvalidParam)
		}
		return wrapTPLinkErr("AddNVRChannel", t.client.AddNVRChannel(ctx, tplink.NVRChannelManage{
			Channel:  req.Channel,
			Name:     req.Name,
			IP:       strings.TrimSpace(req.IP),
			Port:     req.Port,
			HTTPPort: req.HTTPPort,
			RTSPPort: req.RTSPPort,
			Protocol: req.Protocol,
			Username: req.Username,
			Password: req.Password,
			Enable:   req.Enable,
		}))
	case "update":
		if req.IP != "" && !validTPLinkIPv4(req.IP) {
			return fmt.Errorf("invalid IPv4 ip %q: %w", req.IP, ErrInvalidParam)
		}
		return wrapTPLinkErr("EditNVRChannel", t.client.EditNVRChannel(ctx, tplink.NVRChannelManage{
			Channel:  req.Channel,
			Name:     req.Name,
			IP:       strings.TrimSpace(req.IP),
			Port:     req.Port,
			HTTPPort: req.HTTPPort,
			RTSPPort: req.RTSPPort,
			Protocol: req.Protocol,
			Username: req.Username,
			Password: req.Password,
			Enable:   req.Enable,
		}))
	case "delete":
		return wrapTPLinkErr("DeleteNVRChannel", t.client.DeleteNVRChannel(ctx, req.Channel))
	default:
		return fmt.Errorf("action %q must be add, update, or delete: %w", req.Action, ErrInvalidParam)
	}
}

// ============================================================================
// 8. DeviceLogReader (`syslog`)
// ============================================================================

func (t *tplinkCamera) QueryDeviceLogs(ctx context.Context, start, end time.Time, limit int) ([]DeviceLogItem, error) {
	if !start.IsZero() && !end.IsZero() && end.Before(start) {
		return nil, fmt.Errorf("end time cannot be before start time: %w", ErrInvalidParam)
	}
	entries, err := t.client.QueryLogs(ctx, start, end, limit)
	if err != nil {
		return nil, wrapTPLinkErr("QueryLogs", err)
	}
	out := make([]DeviceLogItem, 0, len(entries))
	for _, e := range entries {
		detail := e.Content
		if e.Client != "" {
			if detail != "" {
				detail += ", ip=" + e.Client
			} else {
				detail = "ip=" + e.Client
			}
		}
		out = append(out, DeviceLogItem{
			ID:     e.ID,
			Time:   e.Time,
			Type:   e.Type,
			User:   e.User,
			Detail: detail,
		})
	}
	return out, nil
}

// ============================================================================
// 9. UsersSessionsManager (Dual-Plane; KickSession -> ErrUnsupported; ZERO hashes)
// ============================================================================

func (t *tplinkCamera) GetUsersAndSessions(ctx context.Context) (UsersSessionsInfo, error) {
	users, err := t.client.GetUsers(ctx)
	if err != nil {
		return UsersSessionsInfo{}, wrapTPLinkErr("GetUsers", err)
	}
	outUsers := make([]dahua.DeviceUserInfo, 0, len(users))
	for _, u := range users {
		outUsers = append(outUsers, dahua.DeviceUserInfo{
			ID:       u.ID,
			Name:     u.Username,
			Group:    u.Group,
			Memo:     u.Memo,
			Reserved: u.Reserved,
			Sharable: true,
		})
	}
	return UsersSessionsInfo{
		AuthorityLimited: t.client.IsONVIFOnly(),
		Users:            outUsers,
		Groups: []dahua.DeviceUserGroup{
			{Name: "Administrator"},
			{Name: "User"},
		},
		Sessions: []dahua.ActiveUserSession{},
	}, nil
}

func (t *tplinkCamera) KickSession(_ context.Context, sessionID int64) error {
	if sessionID <= 0 {
		return fmt.Errorf("sessionId %d must be > 0: %w", sessionID, ErrInvalidParam)
	}
	return fmt.Errorf("tplink: kicking active sessions is not supported by stok/ONVIF: %w", ErrUnsupported)
}

func (t *tplinkCamera) ManageUser(ctx context.Context, req ManageUserRequest) error {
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
		return wrapTPLinkErr("CreateUser", t.client.CreateUser(ctx, name, req.Password, req.Group))
	case "delete":
		return wrapTPLinkErr("DeleteUser", t.client.DeleteUser(ctx, name))
	default:
		return fmt.Errorf("action %q must be create or delete: %w", req.Action, ErrInvalidParam)
	}
}

// ============================================================================
// 10. ConfigBackupRestoreManager (SHA-256 metadata only + Safe Soft Reset Only)
// ============================================================================

func (t *tplinkCamera) ExportConfigBackup(ctx context.Context) (ConfigBackupInfo, error) {
	res, err := t.client.ExportConfigBackup(ctx)
	if err != nil {
		return ConfigBackupInfo{}, wrapTPLinkErr("ExportConfigBackup", err)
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

func (t *tplinkCamera) RestoreConfigSafe(ctx context.Context, preserveTables []string) ([]string, error) {
	preserved, err := t.client.RestoreConfigSafe(ctx, preserveTables)
	if err != nil {
		return nil, wrapTPLinkErr("RestoreConfigSafe", err)
	}
	return preserved, nil
}
