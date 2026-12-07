package camera

import (
	"context"
	"errors"
	"fmt"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/hik8000"
)

// Compile-time interface conformance checks for Phase D iVMS-4200 capabilities
// on *hikCamera.
var (
	_ ExceptionManager       = (*hikCamera)(nil)
	_ EzvizCloudManager      = (*hikCamera)(nil)
	_ NetworkAdvancedManager = (*hikCamera)(nil)
	_ WiFiDisabler           = (*hikCamera)(nil)
	_ SecurityManager        = (*hikCamera)(nil)
	_ ZoneDSTManager         = (*hikCamera)(nil)
	_ CapabilitiesManager    = (*hikCamera)(nil)
)

type hikExceptionSlotDef struct {
	slot  int
	key   string
	label string
}

var hikEZVIZExceptionSlots = []hikExceptionSlotDef{
	{slot: hik8000.ExceptionSlotDiskFull, key: "diskFull", label: "Ổ đầy"},
	{slot: hik8000.ExceptionSlotDiskError, key: "diskError", label: "Lỗi thẻ nhớ / ổ cứng"},
	{slot: hik8000.ExceptionSlotNICBroken, key: "nicBroken", label: "Mất kết nối mạng"},
	{slot: hik8000.ExceptionSlotIPConflict, key: "ipConflict", label: "Trùng địa chỉ IP"},
	{slot: hik8000.ExceptionSlotIllegalAccess, key: "illAccess", label: "Đăng nhập trái phép"},
}

// --- Phase D.1: Exception Alarm Linkages ---

// GetExceptions reads the 5 canonical EZVIZ/Hikvision system exception alarm
// linkage rows via INTER_EXCEPTION_V30 (0x00110120).
func (h *hikCamera) GetExceptions(ctx context.Context) (ExceptionsConfig, error) {
	if h.sdk == nil {
		return ExceptionsConfig{}, fmt.Errorf("hik: exceptions config requires Port 8000/8443 session: %w", ErrUnsupported)
	}
	cfg, err := h.sdk.GetExceptionCfgV30(ctx)
	if err != nil {
		return ExceptionsConfig{}, wrapHikIVMSErr("GetExceptionCfgV30", err)
	}

	items := make([]ExceptionItem, 0, len(hikEZVIZExceptionSlots))
	for _, def := range hikEZVIZExceptionSlots {
		ht := cfg.Slots[def.slot].HandleType
		items = append(items, ExceptionItem{
			Key:            def.key,
			Label:          def.label,
			MonitorWarning: (ht & hik8000.ExceptionHandleMonitorWarning) != 0,
			AudibleWarning: (ht & hik8000.ExceptionHandleAudioWarning) != 0,
			NotifyCenter:   (ht & hik8000.ExceptionHandleNotifyCenter) != 0,
			AlarmOut:       (ht & hik8000.ExceptionHandleAlarmOut) != 0,
			Email:          (ht & hik8000.ExceptionHandleEmail) != 0,
		})
	}
	return ExceptionsConfig{Items: items}, nil
}

// SetExceptions applies exception linkage updates via lossless RMW on
// INTER_EXCEPTION_V30 (0x00110120 -> 0x00110121), preserving untouched slots,
// alarm output bitmasks, and upper HandleType flags verbatim.
func (h *hikCamera) SetExceptions(ctx context.Context, req ExceptionsUpdate) (ExceptionsConfig, error) {
	if h.sdk == nil {
		return ExceptionsConfig{}, fmt.Errorf("hik: exceptions config requires Port 8000/8443 session: %w", ErrUnsupported)
	}
	for i, item := range req.Items {
		if _, ok := hik8000.ExceptionSlotByName(item.Key); !ok {
			return ExceptionsConfig{}, fmt.Errorf("exceptions item %d unknown key %q: %w", i, item.Key, ErrInvalidParam)
		}
	}

	if len(req.Items) > 0 {
		cfg, err := h.sdk.GetExceptionCfgV30(ctx)
		if err != nil {
			return ExceptionsConfig{}, wrapHikIVMSErr("GetExceptionCfgV30", err)
		}
		for _, item := range req.Items {
			slot, _ := hik8000.ExceptionSlotByName(item.Key)
			ht := cfg.Slots[slot].HandleType
			ht = setHandleBit(ht, hik8000.ExceptionHandleMonitorWarning, item.MonitorWarning)
			ht = setHandleBit(ht, hik8000.ExceptionHandleAudioWarning, item.AudibleWarning)
			ht = setHandleBit(ht, hik8000.ExceptionHandleNotifyCenter, item.NotifyCenter)
			ht = setHandleBit(ht, hik8000.ExceptionHandleAlarmOut, item.AlarmOut)
			ht = setHandleBit(ht, hik8000.ExceptionHandleEmail, item.Email)
			cfg.Slots[slot].HandleType = ht
		}
		if err := h.sdk.SetExceptionCfgV30(ctx, cfg); err != nil {
			return ExceptionsConfig{}, wrapHikIVMSErr("SetExceptionCfgV30", err)
		}
	}

	return h.GetExceptions(ctx)
}

// --- Phase D.2: EZVIZ / Hik-Connect Cloud Access ---

// GetEzvizCloud reads EZVIZ / Hik-Connect cloud access configuration via
// INTER_EZVIZ_ACCESS_CFG (0x00113420). Raw verification codes are NEVER returned.
func (h *hikCamera) GetEzvizCloud(ctx context.Context) (EzvizCloudInfo, error) {
	if h.sdk == nil {
		return EzvizCloudInfo{}, fmt.Errorf("hik: EZVIZ cloud config requires Port 8000/8443 session: %w", ErrUnsupported)
	}
	ch := h.hikIVMSChannel1(0)
	cfg, err := h.sdk.GetEzvizAccessCfg(ctx, ch)
	if err != nil {
		return EzvizCloudInfo{}, wrapHikIVMSErr("GetEzvizAccessCfg", err)
	}
	return EzvizCloudInfo{
		Enabled:      cfg.Enabled,
		Online:       cfg.DevStatus == hik8000.EzvizStatusOnline,
		DevStatus:    int(cfg.DevStatus),
		Domain:       cfg.Domain,
		NetMode:      int(cfg.NetMode),
		EnableTiming: cfg.EnableTiming,
		HasVerifCode: cfg.HasVerifCode,
	}, nil
}

// SetEzvizCloud applies partial EZVIZ / Hik-Connect cloud updates via lossless
// RMW (0x00113420 -> 0x00113421). VerifCode is strictly write-only and never
// echoed in responses or error messages.
func (h *hikCamera) SetEzvizCloud(ctx context.Context, req EzvizCloudUpdate) (EzvizCloudInfo, error) {
	if h.sdk == nil {
		return EzvizCloudInfo{}, fmt.Errorf("hik: EZVIZ cloud config requires Port 8000/8443 session: %w", ErrUnsupported)
	}
	if req.Domain != nil && len(*req.Domain) > 64 {
		return EzvizCloudInfo{}, fmt.Errorf("domain length %d exceeds 64 bytes: %w", len(*req.Domain), ErrInvalidParam)
	}
	if req.NetMode != nil && (*req.NetMode < 0 || *req.NetMode > int(hik8000.EzvizNetModeWireless)) {
		return EzvizCloudInfo{}, fmt.Errorf("netMode %d out of range [0..4]: %w", *req.NetMode, ErrInvalidParam)
	}
	if req.VerifCode != nil && len(*req.VerifCode) > 32 {
		return EzvizCloudInfo{}, fmt.Errorf("verifCode length %d exceeds 32 bytes: %w", len(*req.VerifCode), ErrInvalidParam)
	}

	needWrite := req.Enabled != nil || req.Domain != nil ||
		req.NetMode != nil || req.EnableTiming != nil ||
		(req.VerifCode != nil && *req.VerifCode != "")
	if needWrite {
		ch := h.hikIVMSChannel1(0)
		cfg, err := h.sdk.GetEzvizAccessCfg(ctx, ch)
		if err != nil {
			return EzvizCloudInfo{}, wrapHikIVMSErr("GetEzvizAccessCfg", err)
		}
		if req.Enabled != nil {
			cfg.Enabled = *req.Enabled
		}
		if req.Domain != nil {
			cfg.Domain = *req.Domain
		}
		if req.NetMode != nil {
			cfg.NetMode = uint8(*req.NetMode)
		}
		if req.EnableTiming != nil {
			cfg.EnableTiming = *req.EnableTiming
		}
		if req.VerifCode != nil && *req.VerifCode != "" {
			cfg.SetVerifCode = *req.VerifCode
		}
		if err := h.sdk.SetEzvizAccessCfg(ctx, ch, cfg); err != nil {
			return EzvizCloudInfo{}, wrapHikIVMSErr("SetEzvizAccessCfg", err)
		}
	}

	return h.GetEzvizCloud(ctx)
}

// --- Phase D.3: Service Ports, MTU & UPnP / NAT ---

// GetNetworkAdvanced reads RTSP/HTTP/SDK ports, NIC0 MTU, and UPnP/NAT state
// over Port 8000/8443, tolerating NET_DVR_NOSUPPORT on optional sub-commands.
func (h *hikCamera) GetNetworkAdvanced(ctx context.Context) (NetworkAdvancedInfo, error) {
	if h.sdk == nil {
		return NetworkAdvancedInfo{}, fmt.Errorf("hik: network advanced config requires Port 8000/8443 session: %w", ErrUnsupported)
	}
	out := NetworkAdvancedInfo{
		RebootRequiredOnPortChange: true,
	}
	anyOK := false
	var firstUnsupported error

	if rtsp, err := h.sdk.GetRTSPCfg(ctx); err == nil {
		anyOK = true
		out.RTSPPort = int(rtsp.Port)
	} else if isHikSoftUnsupported(ctx, err) {
		firstUnsupported = err
	} else {
		return NetworkAdvancedInfo{}, wrapHikIVMSErr("GetRTSPCfg", err)
	}

	if pm, err := h.sdk.GetNetPortsMTU(ctx); err == nil {
		anyOK = true
		out.HTTPPort = int(pm.HTTPPort)
		out.SDKPort = int(pm.SDKPort)
		out.MTU = int(pm.MTU)
	} else if isHikSoftUnsupported(ctx, err) {
		if firstUnsupported == nil {
			firstUnsupported = err
		}
	} else {
		return NetworkAdvancedInfo{}, wrapHikIVMSErr("GetNetPortsMTU", err)
	}

	if nat, err := h.sdk.GetNATCfg(ctx); err == nil {
		anyOK = true
		out.UPnPEnabled = nat.EnableUPnP
		out.NATEnabled = nat.EnableNAT
	} else if isHikSoftUnsupported(ctx, err) {
		if firstUnsupported == nil {
			firstUnsupported = err
		}
	} else {
		return NetworkAdvancedInfo{}, wrapHikIVMSErr("GetNATCfg", err)
	}

	if !anyOK && firstUnsupported != nil {
		return NetworkAdvancedInfo{}, wrapHikIVMSErr("GetNetworkAdvanced", firstUnsupported)
	}
	return out, nil
}

// SetNetworkAdvanced updates service ports (RTSP/HTTP/SDK), MTU, and/or
// UPnP/NAT via lossless RMW, returning rebootRecommended=true whenever any
// service port value actually changed.
func (h *hikCamera) SetNetworkAdvanced(ctx context.Context, req NetworkAdvancedUpdate) (NetworkAdvancedInfo, bool, error) {
	if h.sdk == nil {
		return NetworkAdvancedInfo{}, false, fmt.Errorf("hik: network advanced config requires Port 8000/8443 session: %w", ErrUnsupported)
	}
	if req.RTSPPort != nil && (*req.RTSPPort < 1 || *req.RTSPPort > 65535) {
		return NetworkAdvancedInfo{}, false, fmt.Errorf("rtspPort %d out of range [1..65535]: %w", *req.RTSPPort, ErrInvalidParam)
	}
	if req.HTTPPort != nil && (*req.HTTPPort < 1 || *req.HTTPPort > 65535) {
		return NetworkAdvancedInfo{}, false, fmt.Errorf("httpPort %d out of range [1..65535]: %w", *req.HTTPPort, ErrInvalidParam)
	}
	if req.SDKPort != nil && (*req.SDKPort < 1 || *req.SDKPort > 65535) {
		return NetworkAdvancedInfo{}, false, fmt.Errorf("sdkPort %d out of range [1..65535]: %w", *req.SDKPort, ErrInvalidParam)
	}
	if req.MTU != nil && (*req.MTU < 500 || *req.MTU > 9676) {
		return NetworkAdvancedInfo{}, false, fmt.Errorf("mtu %d out of range [500..9676]: %w", *req.MTU, ErrInvalidParam)
	}

	rebootRecommended := false

	// 1. RTSP Port (0x020C02 -> 0x020C03)
	if req.RTSPPort != nil {
		before, err := h.sdk.GetRTSPCfg(ctx)
		if err != nil {
			return NetworkAdvancedInfo{}, false, wrapHikIVMSErr("GetRTSPCfg", err)
		}
		if int(before.Port) != *req.RTSPPort {
			rebootRecommended = true
		}
		if _, err := h.sdk.SetRTSPPort(ctx, uint16(*req.RTSPPort)); err != nil {
			return NetworkAdvancedInfo{}, rebootRecommended, wrapHikIVMSErr("SetRTSPPort", err)
		}
	}

	// 2. HTTPPort / SDKPort / MTU on INTER_NETCFG_V30 (0x110000 -> 0x110001)
	if req.HTTPPort != nil || req.SDKPort != nil || req.MTU != nil {
		beforePM, err := h.sdk.GetNetPortsMTU(ctx)
		if err != nil {
			return NetworkAdvancedInfo{}, rebootRecommended, wrapHikIVMSErr("GetNetPortsMTU", err)
		}
		var upd hik8000.NetPortsMTUUpdate
		if req.HTTPPort != nil {
			if int(beforePM.HTTPPort) != *req.HTTPPort {
				rebootRecommended = true
			}
			v := uint16(*req.HTTPPort)
			upd.HTTPPort = &v
		}
		if req.SDKPort != nil {
			if int(beforePM.SDKPort) != *req.SDKPort {
				rebootRecommended = true
			}
			v := uint16(*req.SDKPort)
			upd.SDKPort = &v
		}
		if req.MTU != nil {
			v := uint16(*req.MTU)
			upd.MTU = &v
		}
		if _, err := h.sdk.SetNetPortsMTU(ctx, upd); err != nil && !errors.Is(err, hik8000.ErrConnectionDroppedAfterWrite) {
			return NetworkAdvancedInfo{}, rebootRecommended, wrapHikIVMSErr("SetNetPortsMTU", err)
		}
	}

	// 3. UPnP / NAT (0x11610B -> 0x11610C)
	if req.UPnPEnabled != nil || req.NATEnabled != nil {
		nat, err := h.sdk.GetNATCfg(ctx)
		if err != nil {
			return NetworkAdvancedInfo{}, rebootRecommended, wrapHikIVMSErr("GetNATCfg", err)
		}
		if req.UPnPEnabled != nil {
			nat.EnableUPnP = *req.UPnPEnabled
		}
		if req.NATEnabled != nil {
			nat.EnableNAT = *req.NATEnabled
		}
		if err := h.sdk.SetNATCfg(ctx, nat); err != nil {
			return NetworkAdvancedInfo{}, rebootRecommended, wrapHikIVMSErr("SetNATCfg", err)
		}
	}

	info, err := h.GetNetworkAdvanced(ctx)
	if err != nil {
		return NetworkAdvancedInfo{}, rebootRecommended, err
	}
	return info, rebootRecommended, nil
}

// --- Phase D.4: Wi-Fi Disabler (CloseWiFi) ---

// DisableWiFi sets CloseWiFi=true on _INTER_WIFI_CFG (0x020141 -> 0x020142)
// using lossless RMW so existing credentials in Raw remain intact.
func (h *hikCamera) DisableWiFi(ctx context.Context) error {
	if h.sdk == nil {
		return errHikWiFiUnsupported
	}
	wc, err := h.sdk.GetWiFiCfg(ctx)
	if err != nil {
		if errors.Is(err, hik8000.ErrUnsupported) {
			return fmt.Errorf("hik8000: device does not support Wi-Fi: %w", ErrUnsupported)
		}
		return wrapHikIVMSErr("GetWiFiCfg", err)
	}
	wc.CloseWiFi = true
	wc.Key = ""
	if err := h.sdk.SetWiFiCfg(ctx, wc); err != nil {
		if errors.Is(err, hik8000.ErrConnectionDroppedAfterWrite) {
			return nil
		}
		return wrapHikIVMSErr("SetWiFiCfg", err)
	}
	return nil
}

// --- Phase D.5: Security Hardening & Device Name ---

// GetSecurityConfig reads device security hardening flags (0x02000B, ch>=1)
// alongside DeviceName & RecycleRecord from INTER_DEVICECFG_V40 (0x1110C2).
func (h *hikCamera) GetSecurityConfig(ctx context.Context) (SecurityConfigInfo, error) {
	if h.sdk == nil {
		return SecurityConfigInfo{}, fmt.Errorf("hik: security config requires Port 8000/8443 session: %w", ErrUnsupported)
	}
	ch := h.hikIVMSChannel1(0)

	var out SecurityConfigInfo
	anyOK := false
	var firstUnsupported error

	if sec, err := h.sdk.GetSecurityCfg(ctx, ch); err == nil {
		anyOK = true
		out.CommuMode = int(sec.CommuMode)
		out.WebAuth = int(sec.WebAuth)
		out.RTSPAuth = int(sec.RTSPAuth)
		out.TelnetEnabled = sec.TelnetEnabled
		out.SSHEnabled = sec.SSHEnabled
		out.LoginLockEnabled = sec.LoginLockEnabled
		out.StreamEncryptEnabled = sec.StreamEncryptEnabled
		out.AntiAttackEnabled = sec.AntiAttackEnabled
	} else if isHikSoftUnsupported(ctx, err) {
		firstUnsupported = err
	} else {
		return SecurityConfigInfo{}, wrapHikIVMSErr("GetSecurityCfg", err)
	}

	if dev, err := h.sdk.GetDeviceCfgV40Full(ctx); err == nil {
		anyOK = true
		out.DeviceName = dev.DeviceName
		out.RecycleRecord = dev.RecycleRecord != 0
	} else if isHikSoftUnsupported(ctx, err) {
		if firstUnsupported == nil {
			firstUnsupported = err
		}
	} else {
		return SecurityConfigInfo{}, wrapHikIVMSErr("GetDeviceCfgV40Full", err)
	}

	if !anyOK && firstUnsupported != nil {
		return SecurityConfigInfo{}, wrapHikIVMSErr("GetSecurityConfig", firstUnsupported)
	}
	return out, nil
}

// SetSecurityConfig updates device security hardening toggles (0x02000B -> 0x02000C)
// and/or DeviceName + RecycleRecord (0x1110C2 -> 0x1110C3) via lossless RMW and
// returns the live read-back state.
func (h *hikCamera) SetSecurityConfig(ctx context.Context, req SecurityConfigUpdate) (SecurityConfigInfo, error) {
	if h.sdk == nil {
		return SecurityConfigInfo{}, fmt.Errorf("hik: security config requires Port 8000/8443 session: %w", ErrUnsupported)
	}
	if req.DeviceName != nil && len(*req.DeviceName) > 32 {
		return SecurityConfigInfo{}, fmt.Errorf("deviceName length %d exceeds 32 bytes: %w", len(*req.DeviceName), ErrInvalidParam)
	}
	if req.CommuMode != nil && (*req.CommuMode < 0 || *req.CommuMode > int(hik8000.SecurityCommuSecurity)) {
		return SecurityConfigInfo{}, fmt.Errorf("commuMode %d out of range [0..1]: %w", *req.CommuMode, ErrInvalidParam)
	}
	if req.WebAuth != nil && (*req.WebAuth < 0 || *req.WebAuth > int(hik8000.SecurityWebAuthDigestBasic)) {
		return SecurityConfigInfo{}, fmt.Errorf("webAuth %d out of range [0..2]: %w", *req.WebAuth, ErrInvalidParam)
	}
	if req.RTSPAuth != nil && (*req.RTSPAuth < 0 || *req.RTSPAuth > int(hik8000.SecurityRTSPAuthDigestBasic)) {
		return SecurityConfigInfo{}, fmt.Errorf("rtspAuth %d out of range [0..3]: %w", *req.RTSPAuth, ErrInvalidParam)
	}

	if req.DeviceName != nil || req.RecycleRecord != nil {
		if err := h.sdk.SetDeviceCfgV40(ctx, hik8000.DeviceCfgV40Update{
			DeviceName:    req.DeviceName,
			RecycleRecord: req.RecycleRecord,
		}); err != nil {
			return SecurityConfigInfo{}, wrapHikIVMSErr("SetDeviceCfgV40", err)
		}
	}

	needSecWrite := req.CommuMode != nil || req.WebAuth != nil || req.RTSPAuth != nil ||
		req.TelnetEnabled != nil || req.SSHEnabled != nil || req.LoginLockEnabled != nil ||
		req.StreamEncryptEnabled != nil || req.AntiAttackEnabled != nil
	if needSecWrite {
		ch := h.hikIVMSChannel1(0)
		sec, err := h.sdk.GetSecurityCfg(ctx, ch)
		if err != nil {
			return SecurityConfigInfo{}, wrapHikIVMSErr("GetSecurityCfg", err)
		}
		if req.CommuMode != nil {
			sec.CommuMode = uint8(*req.CommuMode)
		}
		if req.WebAuth != nil {
			sec.WebAuth = uint8(*req.WebAuth)
		}
		if req.RTSPAuth != nil {
			sec.RTSPAuth = uint8(*req.RTSPAuth)
		}
		if req.TelnetEnabled != nil {
			sec.TelnetEnabled = *req.TelnetEnabled
		}
		if req.SSHEnabled != nil {
			sec.SSHEnabled = *req.SSHEnabled
		}
		if req.LoginLockEnabled != nil {
			sec.LoginLockEnabled = *req.LoginLockEnabled
		}
		if req.StreamEncryptEnabled != nil {
			sec.StreamEncryptEnabled = *req.StreamEncryptEnabled
		}
		if req.AntiAttackEnabled != nil {
			sec.AntiAttackEnabled = *req.AntiAttackEnabled
		}
		if err := h.sdk.SetSecurityCfg(ctx, ch, sec); err != nil {
			return SecurityConfigInfo{}, wrapHikIVMSErr("SetSecurityCfg", err)
		}
	}

	return h.GetSecurityConfig(ctx)
}

// --- Phase D.6: Timezone & DST ---

func validateDSTPointInfo(name string, p *DSTTimePointInfo) error {
	if p == nil {
		return nil
	}
	if p.Month < 0 || p.Month > 11 {
		return fmt.Errorf("%s.month %d out of range [0..11]: %w", name, p.Month, ErrInvalidParam)
	}
	if p.WeekNo < 0 || p.WeekNo > 4 {
		return fmt.Errorf("%s.weekNo %d out of range [0..4]: %w", name, p.WeekNo, ErrInvalidParam)
	}
	if p.WeekDate < 0 || p.WeekDate > 6 {
		return fmt.Errorf("%s.weekDate %d out of range [0..6]: %w", name, p.WeekDate, ErrInvalidParam)
	}
	if p.Hour < 0 || p.Hour > 23 {
		return fmt.Errorf("%s.hour %d out of range [0..23]: %w", name, p.Hour, ErrInvalidParam)
	}
	if p.Minute < 0 || p.Minute > 59 {
		return fmt.Errorf("%s.minute %d out of range [0..59]: %w", name, p.Minute, ErrInvalidParam)
	}
	return nil
}

// GetZoneAndDST reads timezone index and DST schedule via INTER_ZONEANDDST (0x090009).
func (h *hikCamera) GetZoneAndDST(ctx context.Context) (ZoneAndDSTInfo, error) {
	if h.sdk == nil {
		return ZoneAndDSTInfo{}, fmt.Errorf("hik: timezone/DST config requires Port 8000/8443 session: %w", ErrUnsupported)
	}
	z, err := h.sdk.GetZoneAndDSTCfg(ctx)
	if err != nil {
		return ZoneAndDSTInfo{}, wrapHikIVMSErr("GetZoneAndDSTCfg", err)
	}
	return ZoneAndDSTInfo{
		TimezoneIndex: int(z.TimeZoneIndex),
		DSTEnabled:    z.EnableDST,
		DSTBiasMin:    int(z.DSTBiasMin),
		BeginPoint: &DSTTimePointInfo{
			Month:    int(z.BeginPoint.Month),
			WeekNo:   int(z.BeginPoint.WeekNo),
			WeekDate: int(z.BeginPoint.WeekDate),
			Hour:     int(z.BeginPoint.Hour),
			Minute:   int(z.BeginPoint.Minute),
		},
		EndPoint: &DSTTimePointInfo{
			Month:    int(z.EndPoint.Month),
			WeekNo:   int(z.EndPoint.WeekNo),
			WeekDate: int(z.EndPoint.WeekDate),
			Hour:     int(z.EndPoint.Hour),
			Minute:   int(z.EndPoint.Minute),
		},
	}, nil
}

// SetZoneAndDST updates timezone index and/or DST schedule via lossless RMW
// (0x090009 -> 0x09000A) and returns the live read-back state.
func (h *hikCamera) SetZoneAndDST(ctx context.Context, req ZoneAndDSTUpdate) (ZoneAndDSTInfo, error) {
	if h.sdk == nil {
		return ZoneAndDSTInfo{}, fmt.Errorf("hik: timezone/DST config requires Port 8000/8443 session: %w", ErrUnsupported)
	}
	if req.DSTBiasMin != nil && (*req.DSTBiasMin < 0 || *req.DSTBiasMin > 255) {
		return ZoneAndDSTInfo{}, fmt.Errorf("dstBiasMin %d out of range [0..255]: %w", *req.DSTBiasMin, ErrInvalidParam)
	}
	if err := validateDSTPointInfo("beginPoint", req.BeginPoint); err != nil {
		return ZoneAndDSTInfo{}, err
	}
	if err := validateDSTPointInfo("endPoint", req.EndPoint); err != nil {
		return ZoneAndDSTInfo{}, err
	}

	needWrite := req.TimezoneIndex != nil || req.DSTEnabled != nil ||
		req.DSTBiasMin != nil || req.BeginPoint != nil || req.EndPoint != nil
	if needWrite {
		z, err := h.sdk.GetZoneAndDSTCfg(ctx)
		if err != nil {
			return ZoneAndDSTInfo{}, wrapHikIVMSErr("GetZoneAndDSTCfg", err)
		}
		if req.TimezoneIndex != nil {
			z.TimeZoneIndex = int32(*req.TimezoneIndex)
		}
		if req.DSTEnabled != nil {
			z.EnableDST = *req.DSTEnabled
		}
		if req.DSTBiasMin != nil {
			z.DSTBiasMin = int32(*req.DSTBiasMin)
		}
		if req.BeginPoint != nil {
			z.BeginPoint = hik8000.DSTTimePoint{
				Month:    uint32(req.BeginPoint.Month),
				WeekNo:   uint32(req.BeginPoint.WeekNo),
				WeekDate: uint32(req.BeginPoint.WeekDate),
				Hour:     uint32(req.BeginPoint.Hour),
				Minute:   uint32(req.BeginPoint.Minute),
			}
		}
		if req.EndPoint != nil {
			z.EndPoint = hik8000.DSTTimePoint{
				Month:    uint32(req.EndPoint.Month),
				WeekNo:   uint32(req.EndPoint.WeekNo),
				WeekDate: uint32(req.EndPoint.WeekDate),
				Hour:     uint32(req.EndPoint.Hour),
				Minute:   uint32(req.EndPoint.Minute),
			}
		}
		if err := h.sdk.SetZoneAndDSTCfg(ctx, z); err != nil {
			return ZoneAndDSTInfo{}, wrapHikIVMSErr("SetZoneAndDSTCfg", err)
		}
	}

	return h.GetZoneAndDST(ctx)
}

// --- Phase D.7: Dynamic Per-SKU Device Capabilities ---

func nonNilStrings(in []string) []string {
	if len(in) == 0 {
		return []string{}
	}
	out := make([]string, len(in))
	copy(out, in)
	return out
}

// GetDeviceCapabilities queries safe GetDeviceAbility (0x011000) XML sections
// (never t=7) and maps them onto the canonical DeviceCapabilitiesInfo DTO.
func (h *hikCamera) GetDeviceCapabilities(ctx context.Context) (DeviceCapabilitiesInfo, error) {
	if h.sdk == nil {
		return DeviceCapabilitiesInfo{}, fmt.Errorf("hik: device capabilities require Port 8000/8443 session: %w", ErrUnsupported)
	}
	caps, err := h.sdk.GetEZVIZCapabilities(ctx)
	if err != nil {
		return DeviceCapabilitiesInfo{}, wrapHikIVMSErr("GetEZVIZCapabilities", err)
	}

	resolutions := make([]string, 0, len(caps.Resolutions))
	seenRes := make(map[string]bool, len(caps.Resolutions))
	for _, r := range caps.Resolutions {
		if r.Width <= 0 || r.Height <= 0 {
			continue
		}
		dim := fmt.Sprintf("%dx%d", r.Width, r.Height)
		if !seenRes[dim] {
			seenRes[dim] = true
			resolutions = append(resolutions, dim)
		}
	}

	return DeviceCapabilitiesInfo{
		Resolutions:         resolutions,
		VideoCodecs:         nonNilStrings(caps.VideoCodecs),
		AudioCodecs:         nonNilStrings(caps.AudioCodecs),
		VoiceTalkCodecs:     nonNilStrings(caps.VoiceTalkCodecs),
		HasWDR:              caps.HasWDR,
		HasHLC:              caps.HasHLC,
		HasSmartIR:          caps.HasSmartIR,
		HasPrivacyMask:      caps.HasPrivacyMask,
		HasLogoOverlay:      caps.HasLogoOverlay,
		ShowStringNumber:    caps.ShowStringNumber,
		PTZSupported:        caps.PTZSupported,
		MaxPresets:          caps.MaxPresets,
		EventTypes:             nonNilStrings(caps.EventTypes),
		QuotaRatioSupported:    caps.QuotaRatioSupported,
		SupportsRecordSchedule: true,
		SupportsSecurity:       true,
		SupportsExceptions:     true,
	}, nil
}
