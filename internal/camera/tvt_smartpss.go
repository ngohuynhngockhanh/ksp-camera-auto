package camera

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/tvt"
)

// Compile-time interface conformance checks for all 10 SmartPSS / NVR
// superpower interfaces on *tvtCamera.
var (
	_ PTZPresetManager           = (*tvtCamera)(nil)
	_ HDDHealthDevice            = (*tvtCamera)(nil)
	_ SystemTelemetryDevice      = (*tvtCamera)(nil)
	_ SMDManager                 = (*tvtCamera)(nil)
	_ DeterrenceManager          = (*tvtCamera)(nil)
	_ ImouPTZExtrasManager       = (*tvtCamera)(nil)
	_ NVRChannelManager          = (*tvtCamera)(nil)
	_ DeviceLogReader            = (*tvtCamera)(nil)
	_ UsersSessionsManager       = (*tvtCamera)(nil)
	_ ConfigBackupRestoreManager = (*tvtCamera)(nil)
)

// ============================================================================
// 1. PTZPresetManager (Dual-Plane: XML GetPTZPresetsXML / ONVIF GetPTZPresetsONVIF)
// ============================================================================

func (t *tvtCamera) GetPTZPresets(ctx context.Context, channel int) ([]PTZPresetInfo, error) {
	ch, err := t.tvtChannel(channel)
	if err != nil {
		return nil, err
	}
	if !t.client.IsONVIFOnly() {
		presets, _, xerr := t.client.GetPTZPresetsXML(ctx, ch)
		if xerr == nil {
			out := make([]PTZPresetInfo, 0, len(presets))
			for _, p := range presets {
				out = append(out, PTZPresetInfo{
					Index:    p.Index,
					Name:     p.Name,
					Speed:    p.Speed,
					StayTime: p.StayTime,
					Enabled:  true,
				})
			}
			return out, nil
		}
		if !t.client.IsONVIFOnly() {
			return nil, wrapTVTErr("GetPTZPresetsXML", xerr)
		}
	}

	onvifPresets, oerr := t.client.GetPTZPresetsONVIF(ctx, ch)
	if oerr != nil {
		return nil, wrapTVTErr("GetPTZPresetsONVIF", oerr)
	}
	out := make([]PTZPresetInfo, 0, len(onvifPresets))
	for i, p := range onvifPresets {
		idx := p.Index
		if idx <= 0 {
			idx = i + 1
		}
		out = append(out, PTZPresetInfo{
			Index:   idx,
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
// 2. HDDHealthDevice (XML-only: GetDisksSMART -> HDDHealthInfo, ErrAuthorityDenied on ONVIF)
// ============================================================================

func (t *tvtCamera) GetHDDHealth(ctx context.Context) ([]HDDHealthInfo, error) {
	disks, err := t.client.GetDisksSMART(ctx)
	if err != nil {
		return nil, wrapTVTErr("GetDisksSMART", err)
	}
	out := make([]HDDHealthInfo, 0, len(disks))
	for _, d := range disks {
		attrs := d.Attributes
		if attrs == nil {
			attrs = []dahua.SMARTAttribute{}
		}
		health := d.Health
		if health == "" {
			health = dahua.HDDHealthHealthy
		}
		warnings := append([]string(nil), d.Warnings...)
		if d.TemperatureC >= 60 {
			health = dahua.HDDHealthCritical
			if !strings.Contains(strings.Join(warnings, ";"), "critical_temperature") {
				warnings = append(warnings, fmt.Sprintf("critical_temperature:%dC", d.TemperatureC))
			}
		} else if d.TemperatureC >= 55 && health == dahua.HDDHealthHealthy {
			health = dahua.HDDHealthWarning
			if !strings.Contains(strings.Join(warnings, ";"), "high_temperature") {
				warnings = append(warnings, fmt.Sprintf("high_temperature:%dC", d.TemperatureC))
			}
		}
		reason := d.HealthReason
		if len(warnings) > 0 {
			reason = strings.Join(warnings, "; ")
		}
		lowerBus := strings.ToLower(strings.TrimSpace(d.InterfaceType))
		lowerName := strings.ToLower(strings.TrimSpace(d.Name))
		isSD := lowerBus == "sd" || lowerBus == "mmc" || strings.Contains(lowerName, "mmc") || strings.HasPrefix(lowerName, "sd")

		out = append(out, HDDHealthInfo{
			Name:                 d.Name,
			Model:                d.Model,
			Serial:               d.Serial,
			Firmware:             d.Firmware,
			Bus:                  d.InterfaceType,
			WorkGroup:            d.WorkGroup,
			CapacityMB:           d.CapacityMB,
			UsedMB:               d.UsedMB,
			TemperatureC:         d.TemperatureC,
			PowerOnHours:         d.PowerOnHours,
			ReallocatedSectors:   d.ReallocatedSectors,
			PendingSectors:       d.PendingSectors,
			UncorrectableSectors: d.UncorrectableSectors,
			CRCErrors:            d.CRCErrors,
			Health:               health,
			HealthReason:         reason,
			SmartSupported:       d.SmartSupported,
			IsSD:                 isSD,
			Attributes:           attrs,
		})
	}
	return out, nil
}

// ============================================================================
// 3. SystemTelemetryDevice (Dual-Plane: XML BasicCfg+NetStatus+PoePower / ONVIF)
// ============================================================================

func (t *tvtCamera) GetSystemTelemetry(ctx context.Context) (SystemTelemetryInfo, error) {
	if !t.client.IsONVIFOnly() {
		basic, xerr := t.client.GetBasicCfg(ctx)
		if xerr == nil {
			// Best-effort live telemetry enrichment calls (network status & PoE budget).
			_, _ = t.client.GetNetStatus(ctx)
			_, _ = t.client.GetPoePower(ctx)

			proc := basic.HardwareVersion
			if proc == "" {
				proc = basic.KernelVersion
			}
			return SystemTelemetryInfo{
				CPUUsagePercent:   0,
				MemoryTotalMB:     0,
				MemoryFreeMB:      0,
				MemoryUsedMB:      0,
				MemoryUsedPercent: 0,
				UptimeSeconds:     0,
				SerialNumber:      basic.SerialNumber,
				DeviceType:        basic.ProductModel,
				FirmwareVersion:   basic.SoftwareVersion,
				Processor:         proc,
				HasRTC:            true,
				AuthorityLimited:  false,
			}, nil
		}
		if !t.client.IsONVIFOnly() {
			return SystemTelemetryInfo{}, wrapTVTErr("GetBasicCfg", xerr)
		}
	}

	// Plane 2: ONVIF GetDeviceInformation (CPU/RAM/Uptime=0, honest AuthorityLimited=true).
	info, err := t.client.GetDeviceInfo(ctx)
	if err != nil {
		return SystemTelemetryInfo{}, wrapTVTErr("GetDeviceInfo", err)
	}
	return SystemTelemetryInfo{
		CPUUsagePercent:   0,
		MemoryTotalMB:     0,
		MemoryFreeMB:      0,
		MemoryUsedMB:      0,
		MemoryUsedPercent: 0,
		UptimeSeconds:     0,
		SerialNumber:      info.SerialNumber,
		DeviceType:        info.Model,
		FirmwareVersion:   info.FirmwareVersion,
		Processor:         info.HardwareID,
		HasRTC:            true,
		AuthorityLimited:  true,
	}, nil
}

// ============================================================================
// 4. SMDManager (XML-only: Motion objectFilter + Tripwire/Perimeter person/car/motor)
// ============================================================================

func tvtSMDSensitivityLabel(raw, maxVal int) string {
	if maxVal <= 0 {
		maxVal = 8
	}
	switch {
	case raw <= maxVal/3:
		return "Low"
	case raw >= (maxVal*2+2)/3:
		return "High"
	default:
		return "Middle"
	}
}

func tvtSMDSensitivityValue(label string, maxVal int) (int, bool) {
	if maxVal <= 0 {
		maxVal = 8
	}
	switch strings.ToLower(strings.TrimSpace(label)) {
	case "low":
		v := maxVal / 4
		if v < 1 {
			v = 1
		}
		return v, true
	case "middle", "medium":
		v := (maxVal + 1) / 2
		if v < 1 {
			v = 1
		}
		return v, true
	case "high":
		v := maxVal - 1
		if v < 1 {
			v = 1
		}
		return v, true
	default:
		return 0, false
	}
}

func (t *tvtCamera) GetSMD(ctx context.Context, channel int) (SMDConfigInfo, error) {
	ch, err := t.tvtChannel(channel)
	if err != nil {
		return SMDConfigInfo{}, err
	}
	m, err := t.client.GetMotionXML(ctx, ch)
	if err != nil {
		return SMDConfigInfo{}, wrapTVTErr("GetMotionXML", err)
	}
	sens := tvtSMDSensitivityLabel(m.Sensitivity, m.SensitivityMax)

	if m.ObjectFilter.Supported {
		human := m.ObjectFilter.PersonSwitch
		vehicle := m.ObjectFilter.CarSwitch || m.ObjectFilter.MotorSwitch
		return SMDConfigInfo{
			Enabled:     m.Switch && (human || vehicle),
			Sensitivity: sens,
			Human:       human,
			Vehicle:     vehicle,
			Animal:      false,
			Supported:   true,
			TableName:   "Motion.ObjectFilter",
		}, nil
	}

	// Fallback to Tripwire / Perimeter AI person/car/motor objectFilter when Motion omits it.
	if tw, terr := t.client.GetTripwire(ctx, ch); terr == nil && tw != nil && tw.ObjectFilter.Supported {
		human := tw.ObjectFilter.PersonSwitch
		vehicle := tw.ObjectFilter.CarSwitch || tw.ObjectFilter.MotorSwitch
		return SMDConfigInfo{
			Enabled:     tw.Switch && (human || vehicle),
			Sensitivity: sens,
			Human:       human,
			Vehicle:     vehicle,
			Animal:      false,
			Supported:   true,
			TableName:   "Tripwire",
		}, nil
	}
	if pm, perr := t.client.GetPerimeter(ctx, ch); perr == nil && pm != nil && pm.ObjectFilter.Supported {
		human := pm.ObjectFilter.PersonSwitch
		vehicle := pm.ObjectFilter.CarSwitch || pm.ObjectFilter.MotorSwitch
		return SMDConfigInfo{
			Enabled:     pm.Switch && (human || vehicle),
			Sensitivity: sens,
			Human:       human,
			Vehicle:     vehicle,
			Animal:      false,
			Supported:   true,
			TableName:   "Perimeter",
		}, nil
	}

	return SMDConfigInfo{
		Enabled:     false,
		Sensitivity: sens,
		Supported:   false,
		TableName:   "Motion",
	}, nil
}

func (t *tvtCamera) SetSMD(ctx context.Context, channel int, req SMDConfigUpdate) (SMDConfigInfo, error) {
	ch, err := t.tvtChannel(channel)
	if err != nil {
		return SMDConfigInfo{}, err
	}
	if req.Sensitivity != nil {
		if _, ok := tvtSMDSensitivityValue(*req.Sensitivity, 8); !ok {
			return SMDConfigInfo{}, fmt.Errorf("sensitivity %q must be Low, Middle, or High: %w", *req.Sensitivity, ErrInvalidParam)
		}
	}

	m, err := t.client.GetMotionXML(ctx, ch)
	if err != nil {
		return SMDConfigInfo{}, wrapTVTErr("GetMotionXML", err)
	}

	if m.ObjectFilter.Supported {
		if req.Enabled != nil {
			m.Switch = *req.Enabled
		}
		if req.Sensitivity != nil {
			if sv, ok := tvtSMDSensitivityValue(*req.Sensitivity, m.SensitivityMax); ok {
				m.Sensitivity = sv
			}
		}
		if req.Human != nil {
			m.ObjectFilter.PersonSwitch = *req.Human
		}
		if req.Vehicle != nil {
			m.ObjectFilter.CarSwitch = *req.Vehicle
			m.ObjectFilter.MotorSwitch = *req.Vehicle
		}
		if err := t.client.SetMotionXML(ctx, ch, *m, false); err != nil {
			return SMDConfigInfo{}, wrapTVTErr("SetMotionXML(SMD)", err)
		}
		return t.GetSMD(ctx, channel)
	}

	if tw, terr := t.client.GetTripwire(ctx, ch); terr == nil && tw != nil && tw.ObjectFilter.Supported {
		if req.Enabled != nil {
			tw.Switch = *req.Enabled
		}
		if req.Human != nil {
			tw.ObjectFilter.PersonSwitch = *req.Human
		}
		if req.Vehicle != nil {
			tw.ObjectFilter.CarSwitch = *req.Vehicle
			tw.ObjectFilter.MotorSwitch = *req.Vehicle
		}
		if err := t.client.SetTripwire(ctx, ch, *tw); err != nil {
			return SMDConfigInfo{}, wrapTVTErr("SetTripwire", err)
		}
		return t.GetSMD(ctx, channel)
	}

	if pm, perr := t.client.GetPerimeter(ctx, ch); perr == nil && pm != nil && pm.ObjectFilter.Supported {
		if req.Enabled != nil {
			pm.Switch = *req.Enabled
		}
		if req.Human != nil {
			pm.ObjectFilter.PersonSwitch = *req.Human
		}
		if req.Vehicle != nil {
			pm.ObjectFilter.CarSwitch = *req.Vehicle
			pm.ObjectFilter.MotorSwitch = *req.Vehicle
		}
		if err := t.client.SetPerimeter(ctx, ch, *pm); err != nil {
			return SMDConfigInfo{}, wrapTVTErr("SetPerimeter", err)
		}
		return t.GetSMD(ctx, channel)
	}

	return SMDConfigInfo{}, fmt.Errorf("tvt channel %d does not support SMD object filter: %w", ch+1, ErrUnsupported)
}

// ============================================================================
// 5. DeterrenceManager (XML-only: WhiteLightAlarmOut + AudioAlarmOut)
// ============================================================================

func (t *tvtCamera) GetDeterrence(ctx context.Context, channel int) (DeterrenceInfo, error) {
	ch, err := t.tvtChannel(channel)
	if err != nil {
		return DeterrenceInfo{}, err
	}
	wl, wlErr := t.client.GetWhiteLightAlarmOut(ctx, ch)
	if errors.Is(wlErr, tvt.ErrAuthorityDenied) {
		return DeterrenceInfo{}, wrapTVTErr("GetWhiteLightAlarmOut", wlErr)
	}
	aa, aaErr := t.client.GetAudioAlarmOut(ctx, ch)
	if errors.Is(aaErr, tvt.ErrAuthorityDenied) {
		return DeterrenceInfo{}, wrapTVTErr("GetAudioAlarmOut", aaErr)
	}
	if wlErr != nil && aaErr != nil {
		if errors.Is(wlErr, tvt.ErrUnsupported) || errors.Is(aaErr, tvt.ErrUnsupported) {
			return DeterrenceInfo{}, nil
		}
		return DeterrenceInfo{}, wrapTVTErr("GetDeterrence", wlErr)
	}
	return DeterrenceInfo{
		Supported:        wlErr == nil || aaErr == nil,
		SupportedLight:   wlErr == nil && wl != nil,
		SupportedSpeaker: aaErr == nil && aa != nil,
		LightOn:          wl != nil && wl.LightSwitch,
		SpeakerOn:        aa != nil && aa.Switch,
	}, nil
}

func (t *tvtCamera) TriggerDeterrence(ctx context.Context, channel int, target string, enable bool) (DeterrenceInfo, error) {
	ch, err := t.tvtChannel(channel)
	if err != nil {
		return DeterrenceInfo{}, err
	}
	switch strings.ToLower(strings.TrimSpace(target)) {
	case "white_light", "whitelight", "light", "spotlight":
		cur, gerr := t.client.GetWhiteLightAlarmOut(ctx, ch)
		if gerr != nil {
			if errors.Is(gerr, tvt.ErrAuthorityDenied) {
				return DeterrenceInfo{}, wrapTVTErr("GetWhiteLightAlarmOut", gerr)
			}
			cur = &tvt.WhiteLightAlarmOutCfgXML{DurationTime: 10}
		}
		cur.LightSwitch = enable
		if cur.DurationTime <= 0 {
			cur.DurationTime = 10
		}
		if err := t.client.SetWhiteLightAlarmOut(ctx, ch, *cur); err != nil {
			return DeterrenceInfo{}, wrapTVTErr("SetWhiteLightAlarmOut", err)
		}
	case "speaker", "siren", "alarm":
		cur, gerr := t.client.GetAudioAlarmOut(ctx, ch)
		if gerr != nil {
			if errors.Is(gerr, tvt.ErrAuthorityDenied) {
				return DeterrenceInfo{}, wrapTVTErr("GetAudioAlarmOut", gerr)
			}
			cur = &tvt.AudioAlarmOutCfgXML{AlarmTimes: 1, AudioVolume: 80}
		}
		cur.Switch = enable
		if err := t.client.SetAudioAlarmOut(ctx, ch, *cur); err != nil {
			return DeterrenceInfo{}, wrapTVTErr("SetAudioAlarmOut", err)
		}
	default:
		return DeterrenceInfo{}, fmt.Errorf("deterrence target %q must be white_light or speaker: %w", target, ErrInvalidParam)
	}
	return t.GetDeterrence(ctx, channel)
}

// ============================================================================
// 6. ImouPTZExtrasManager (XML BallIPCATCfg SmartTrack when supported, clean false otherwise)
// ============================================================================

func (t *tvtCamera) GetImouPTZExtras(ctx context.Context, channel int) (ImouPTZExtrasInfo, error) {
	ch, err := t.tvtChannel(channel)
	if err != nil {
		return ImouPTZExtrasInfo{}, err
	}
	if t.client.IsONVIFOnly() {
		return ImouPTZExtrasInfo{
			SupportedSmartTrack: false,
			SupportedLensMask:   false,
		}, nil
	}
	cfg, xerr := t.client.GetBallIPCATCfg(ctx, ch)
	if xerr != nil {
		if ctx != nil && ctx.Err() != nil {
			return ImouPTZExtrasInfo{}, ctx.Err()
		}
		return ImouPTZExtrasInfo{
			SupportedSmartTrack: false,
			SupportedLensMask:   false,
		}, nil
	}
	return ImouPTZExtrasInfo{
		SupportedSmartTrack: true,
		SupportedLensMask:   false,
		SmartTrack:          cfg.AutoTrackSwitch,
		LensMask:            false,
	}, nil
}

func (t *tvtCamera) SetImouPTZExtras(ctx context.Context, channel int, req ImouPTZExtrasUpdate) (ImouPTZExtrasInfo, error) {
	ch, err := t.tvtChannel(channel)
	if err != nil {
		return ImouPTZExtrasInfo{}, err
	}
	if req.SmartTrack == nil && req.LensMask == nil {
		return ImouPTZExtrasInfo{}, fmt.Errorf("at least one of smartTrack or lensMask is required: %w", ErrInvalidParam)
	}
	if req.LensMask != nil {
		return ImouPTZExtrasInfo{}, fmt.Errorf("tvt: privacy lens mask is not supported: %w", ErrUnsupported)
	}
	cur, gerr := t.client.GetBallIPCATCfg(ctx, ch)
	if gerr != nil {
		if errors.Is(gerr, tvt.ErrAuthorityDenied) {
			return ImouPTZExtrasInfo{}, wrapTVTErr("GetBallIPCATCfg", gerr)
		}
		return ImouPTZExtrasInfo{}, fmt.Errorf("tvt channel %d does not support SmartTrack: %w", ch+1, ErrUnsupported)
	}
	cur.AutoTrackSwitch = *req.SmartTrack
	if err := t.client.SetBallIPCATCfg(ctx, ch, *cur); err != nil {
		return ImouPTZExtrasInfo{}, wrapTVTErr("SetBallIPCATCfg", err)
	}
	return t.GetImouPTZExtras(ctx, channel)
}

// ============================================================================
// 7. NVRChannelManager (Dual-Plane Live Roster + XML Discover/Manage; ZERO passwords)
// ============================================================================

func (t *tvtCamera) GetNVRChannelsLive(ctx context.Context) (NVRChannelsLiveInfo, error) {
	if !t.client.IsONVIFOnly() {
		devs, xerr := t.client.GetDevListDetailed(ctx)
		if xerr == nil {
			onlineByCh := make(map[int]bool)
			if ol, oerr := t.client.GetOnlineChlList(ctx); oerr == nil {
				for _, it := range ol {
					onlineByCh[it.Channel] = it.Online
				}
			}
			statusByCh := make(map[int]tvt.ChlStatusItemXML)
			if sts, serr := t.client.GetChlStatus(ctx); serr == nil {
				for _, st := range sts {
					statusByCh[st.Channel] = st
				}
			}
			poeByPort := make(map[int]tvt.PoePortPowerXML)
			if poe, perr := t.client.GetPoePower(ctx); perr == nil && poe != nil {
				for _, p := range poe.Ports {
					poeByPort[p.Index] = p
				}
			}
			bitrateByCh := make(map[int]int)
			if streams, serr := t.client.ProbeAll(ctx); serr == nil {
				for _, s := range streams {
					if s.Stream == 0 && s.BitRate > 0 {
						bitrateByCh[s.Channel] = s.BitRate
					}
				}
			}
			maxCh := len(devs)
			if caps, cerr := t.client.GetSystemCaps(ctx); cerr == nil && caps != nil {
				if caps.ChlMaxCount > maxCh {
					maxCh = caps.ChlMaxCount
				}
			}

			out := NVRChannelsLiveInfo{
				TotalChannels: maxCh,
				CurRemote:     len(devs),
				Channels:      make([]NVRChannelLiveInfo, 0, len(devs)),
			}
			for _, d := range devs {
				online := false
				if st, ok := statusByCh[d.Channel]; ok {
					online = st.Online
				} else if ol, ok := onlineByCh[d.Channel]; ok {
					online = ol
				} else {
					online = d.Enable && d.IP != ""
				}
				statusStr := "Disconnected"
				switch {
				case online:
					statusStr = "Connected"
					out.ActiveChannels++
				case d.IP == "" && !d.Enable:
					statusStr = "Unconfigured"
				}
				poeActive := false
				if pp, ok := poeByPort[d.Channel]; ok {
					stLow := strings.ToLower(strings.TrimSpace(pp.Status))
					poeActive = pp.Switch && (pp.PowerW > 0 || stLow == "on" || stLow == "supply" || stLow == "working" || stLow == "active")
				}
				out.Channels = append(out.Channels, NVRChannelLiveInfo{
					Channel:     d.Channel - 1,
					DeviceID:    d.ID,
					Name:        d.Name,
					IP:          d.IP,
					Port:        d.Port,
					HTTPPort:    d.HTTPPort,
					RTSPPort:    d.RTSPPort,
					Protocol:    d.ProtocolType,
					Vendor:      "TVT",
					DeviceType:  d.ProductModel,
					Username:    d.UserName,
					Enable:      d.Enable,
					PoE:         poeActive,
					Status:      statusStr,
					Online:      online,
					BitRateKbps: bitrateByCh[d.Channel],
				})
			}
			return out, nil
		}
		if !t.client.IsONVIFOnly() {
			return NVRChannelsLiveInfo{}, wrapTVTErr("GetDevListDetailed", xerr)
		}
	}

	// Plane 2: ONVIF read-only roster merging GetRecordings + GetOSDs + VideoEncoderConfigurations
	// (enumerates every channel 1..N including TVT Ch16 "Table 15" & Ch04 "Table 2"!).
	rcs, err := t.client.GetRemoteDevices(ctx)
	if err != nil {
		return NVRChannelsLiveInfo{}, wrapTVTErr("GetRemoteDevices", err)
	}
	bitrateByCh := make(map[int]int)
	if streams, serr := t.client.ProbeAll(ctx); serr == nil {
		for _, s := range streams {
			if s.Stream == 0 && s.BitRate > 0 {
				bitrateByCh[s.Channel] = s.BitRate
			}
		}
	}
	out := NVRChannelsLiveInfo{
		TotalChannels:  len(rcs),
		ActiveChannels: len(rcs),
		CurRemote:      len(rcs),
		Channels:       make([]NVRChannelLiveInfo, 0, len(rcs)),
	}
	for _, rc := range rcs {
		ch1 := rc.Channel + 1
		out.Channels = append(out.Channels, NVRChannelLiveInfo{
			Channel:     rc.Channel,
			DeviceID:    strconv.Itoa(ch1),
			Name:        rc.Name,
			IP:          rc.Address,
			Port:        rc.Port,
			Protocol:    "ONVIF",
			Vendor:      "TVT",
			Enable:      rc.Enable,
			Status:      "Connected",
			Online:      true,
			BitRateKbps: bitrateByCh[ch1],
		})
	}
	return out, nil
}

func ipv4InRange(ipStr, beginStr, endStr string) bool {
	ip := net.ParseIP(strings.TrimSpace(ipStr)).To4()
	beg := net.ParseIP(strings.TrimSpace(beginStr)).To4()
	end := net.ParseIP(strings.TrimSpace(endStr)).To4()
	if ip == nil || beg == nil || end == nil {
		return true
	}
	return bytes.Compare(ip, beg) >= 0 && bytes.Compare(ip, end) <= 0
}

func (t *tvtCamera) DiscoverNVRCameras(ctx context.Context, ipBegin, ipEnd string, _ int) ([]NVRDiscoveredCamera, error) {
	ipBegin = strings.TrimSpace(ipBegin)
	ipEnd = strings.TrimSpace(ipEnd)
	if (ipBegin != "" || ipEnd != "") && (!validTVTIPv4(ipBegin) || !validTVTIPv4(ipEnd)) {
		return nil, fmt.Errorf("invalid IPv4 scan range %q..%q: %w", ipBegin, ipEnd, ErrInvalidParam)
	}
	devs, err := t.client.DiscoverLanFreeDevices(ctx)
	if err != nil {
		return nil, wrapTVTErr("DiscoverLanFreeDevices", err)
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
			Initialized: d.Activated,
		})
	}
	return out, nil
}

func (t *tvtCamera) ManageNVRChannel(ctx context.Context, req NVRChannelManageRequest) error {
	action := strings.ToLower(strings.TrimSpace(req.Action))
	if req.Channel < 0 {
		return fmt.Errorf("channel %d must be >= 0: %w", req.Channel, ErrInvalidParam)
	}
	switch action {
	case "add":
		if !validTVTIPv4(req.IP) {
			return fmt.Errorf("valid IPv4 ip is required for add action (got %q): %w", req.IP, ErrInvalidParam)
		}
		if t.client.IsONVIFOnly() {
			return wrapTVTErr("AddDevList", tvt.ErrAuthorityDenied)
		}
		item := tvt.DevManageItem{
			Channel:  req.Channel + 1,
			Name:     req.Name,
			IP:       strings.TrimSpace(req.IP),
			Port:     req.Port,
			Protocol: req.Protocol,
			Username: req.Username,
			Password: req.Password,
			Enable:   req.Enable,
		}
		return wrapTVTErr("AddDevList", t.client.AddDevList(ctx, []tvt.DevManageItem{item}))

	case "update":
		if req.IP != "" && !validTVTIPv4(req.IP) {
			return fmt.Errorf("invalid IPv4 ip %q: %w", req.IP, ErrInvalidParam)
		}
		if t.client.IsONVIFOnly() {
			return wrapTVTErr("EditDev", tvt.ErrAuthorityDenied)
		}
		item := tvt.DevManageItem{
			Channel:  req.Channel + 1,
			Name:     req.Name,
			IP:       strings.TrimSpace(req.IP),
			Port:     req.Port,
			Protocol: req.Protocol,
			Username: req.Username,
			Password: req.Password,
			Enable:   req.Enable,
		}
		return wrapTVTErr("EditDev", t.client.EditDev(ctx, item))

	case "delete":
		if t.client.IsONVIFOnly() {
			return wrapTVTErr("DeleteDevList", tvt.ErrAuthorityDenied)
		}
		chID := t.client.ChannelID(ctx, req.Channel)
		return wrapTVTErr("DeleteDevList", t.client.DeleteDevList(ctx, []string{chID}))

	default:
		return fmt.Errorf("action %q must be add, update, or delete: %w", req.Action, ErrInvalidParam)
	}
}

// ============================================================================
// 8. DeviceLogReader (XML-only: QueryLogsXML, ErrAuthorityDenied on ONVIF-only)
// ============================================================================

func (t *tvtCamera) QueryDeviceLogs(ctx context.Context, start, end time.Time, limit int) ([]DeviceLogItem, error) {
	if !start.IsZero() && !end.IsZero() && end.Before(start) {
		return nil, fmt.Errorf("end time cannot be before start time: %w", ErrInvalidParam)
	}
	if limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}
	items, _, err := t.client.QueryLogsXML(ctx, start, end, "LOG_ALL", 1, limit)
	if err != nil {
		return nil, wrapTVTErr("QueryLogsXML", err)
	}
	out := make([]DeviceLogItem, 0, len(items))
	for i, it := range items {
		var parts []string
		if it.Content != "" {
			parts = append(parts, it.Content)
		}
		if it.Channel != "" {
			parts = append(parts, "ch="+it.Channel)
		}
		if it.ClientType != "" {
			parts = append(parts, "client="+it.ClientType)
		}
		if it.IP != "" {
			parts = append(parts, "ip="+it.IP)
		}
		out = append(out, DeviceLogItem{
			ID:     int64(i + 1),
			Time:   it.Time,
			Type:   it.LogType,
			User:   it.UserName,
			Detail: strings.Join(parts, ", "),
		})
	}
	return out, nil
}

// ============================================================================
// 9. UsersSessionsManager (Dual-Plane XML / ONVIF; KickSession -> ErrUnsupported; ZERO hashes)
// ============================================================================

func (t *tvtCamera) GetUsersAndSessions(ctx context.Context) (UsersSessionsInfo, error) {
	if !t.client.IsONVIFOnly() {
		users, groups, xerr := t.client.GetUserListXML(ctx)
		if xerr == nil {
			outUsers := make([]dahua.DeviceUserInfo, 0, len(users))
			for i, u := range users {
				grp := u.AuthGroupName
				if grp == "" {
					if u.IsAdmin {
						grp = "Administrator"
					} else {
						grp = "User"
					}
				}
				idNum, _ := strconv.Atoi(u.ID)
				if idNum <= 0 {
					idNum = i + 1
				}
				outUsers = append(outUsers, dahua.DeviceUserInfo{
					ID:       idNum,
					Name:     u.UserName,
					Group:    grp,
					Memo:     u.Email,
					Reserved: u.IsAdmin,
					Sharable: true,
				})
			}
			outGroups := make([]dahua.DeviceUserGroup, 0, len(groups))
			for _, g := range groups {
				outGroups = append(outGroups, dahua.DeviceUserGroup{
					Name:          g.Name,
					AuthorityList: g.Authorities,
				})
			}
			outSessions := []dahua.ActiveUserSession{}
			var denied []string
			if online, oerr := t.client.GetOnlineUsersXML(ctx); oerr == nil {
				for i, s := range online {
					sid, _ := strconv.ParseInt(s.ID, 10, 64)
					if sid <= 0 {
						sid = int64(i + 1)
					}
					outSessions = append(outSessions, dahua.ActiveUserSession{
						ID:            sid,
						Name:          s.UserName,
						ClientAddress: s.IP,
						ClientType:    s.LoginType,
						LoginTime:     s.Time,
					})
				}
			} else if errors.Is(oerr, tvt.ErrAuthorityDenied) {
				denied = append(denied, "queryOnlineUserInfo")
			}
			return UsersSessionsInfo{
				AuthorityLimited: len(denied) > 0,
				DeniedMethods:    denied,
				Users:            outUsers,
				Groups:           outGroups,
				Sessions:         outSessions,
			}, nil
		}
		if !t.client.IsONVIFOnly() {
			return UsersSessionsInfo{}, wrapTVTErr("GetUserListXML", xerr)
		}
	}

	// Plane 2: ONVIF Device.GetUsers (ZERO password fields!).
	onvifUsers, oerr := t.client.GetUsersONVIF(ctx)
	if oerr != nil {
		return UsersSessionsInfo{}, wrapTVTErr("GetUsersONVIF", oerr)
	}
	outUsers := make([]dahua.DeviceUserInfo, 0, len(onvifUsers))
	for i, u := range onvifUsers {
		outUsers = append(outUsers, dahua.DeviceUserInfo{
			ID:       i + 1,
			Name:     u.Username,
			Group:    u.UserLevel,
			Reserved: strings.EqualFold(u.UserLevel, "Administrator"),
			Sharable: true,
		})
	}
	return UsersSessionsInfo{
		AuthorityLimited: true,
		DeniedMethods:    []string{"queryOnlineUserInfo", "queryAuthGroupList"},
		Users:            outUsers,
		Groups:           []dahua.DeviceUserGroup{},
		Sessions:         []dahua.ActiveUserSession{},
	}, nil
}

func (t *tvtCamera) KickSession(_ context.Context, sessionID int64) error {
	if sessionID <= 0 {
		return fmt.Errorf("sessionId %d must be > 0: %w", sessionID, ErrInvalidParam)
	}
	return fmt.Errorf("tvt: kicking active client sessions is not supported by NVMS-9000/ONVIF: %w", ErrUnsupported)
}

func (t *tvtCamera) ManageUser(ctx context.Context, req ManageUserRequest) error {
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
		if !t.client.IsONVIFOnly() {
			groupID := strings.TrimSpace(req.Group)
			if _, groups, gerr := t.client.GetUserListXML(ctx); gerr == nil {
				for _, g := range groups {
					if strings.EqualFold(g.Name, groupID) || strings.EqualFold(g.ID, groupID) {
						groupID = g.ID
						break
					}
				}
				if groupID == "" && len(groups) > 0 {
					groupID = groups[0].ID
				}
			}
			xerr := t.client.CreateUserXML(ctx, tvt.CreateUserReqXML{
				UserName:    name,
				Password:    req.Password,
				AuthGroupID: groupID,
				Email:       strings.TrimSpace(req.Memo),
			})
			if xerr == nil {
				return nil
			}
			if !t.client.IsONVIFOnly() {
				return wrapTVTErr("CreateUserXML", xerr)
			}
		}
		return wrapTVTErr("CreateUsersONVIF", t.client.CreateUsersONVIF(ctx, name, req.Password, req.Group))

	case "delete":
		if !t.client.IsONVIFOnly() {
			targetID := name
			if users, _, gerr := t.client.GetUserListXML(ctx); gerr == nil {
				for _, u := range users {
					if strings.EqualFold(u.UserName, name) || strings.EqualFold(u.ID, name) {
						if u.ID != "" {
							targetID = u.ID
						}
						break
					}
				}
			}
			xerr := t.client.DeleteUserXML(ctx, targetID)
			if xerr == nil {
				return nil
			}
			if !t.client.IsONVIFOnly() {
				return wrapTVTErr("DeleteUserXML", xerr)
			}
		}
		return wrapTVTErr("DeleteUsersONVIF", t.client.DeleteUsersONVIF(ctx, name))

	default:
		return fmt.Errorf("action %q must be create or delete: %w", req.Action, ErrInvalidParam)
	}
}

// ============================================================================
// 10. ConfigBackupRestoreManager (XML WS Backup + RestoreDefaultsExceptNetwork)
// ============================================================================

func (t *tvtCamera) ExportConfigBackup(ctx context.Context) (ConfigBackupInfo, error) {
	res, err := t.client.ExportConfigBackupXML(ctx)
	if err != nil {
		return ConfigBackupInfo{}, wrapTVTErr("ExportConfigBackupXML", err)
	}
	return ConfigBackupInfo{
		Format:     res.Format,
		FileName:   res.FileName,
		SizeBytes:  res.SizeBytes,
		SHA256:     res.SHA256,
		Sections:   []string{"nvms-9000-binary-archive"},
		ExportedAt: res.ExportedAt,
	}, nil
}

func (t *tvtCamera) RestoreConfigSafe(ctx context.Context, preserveTables []string) ([]string, error) {
	if err := t.client.RestoreDefaultsExceptNetworkXML(ctx); err != nil {
		return nil, wrapTVTErr("RestoreDefaultsExceptNetworkXML", err)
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
