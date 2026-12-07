package camera

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/onvif"
)

// Compile-time interface conformance checks for all 7 ONVIF-supported iVMS
// interfaces from camera_ivms_types.go on *onvifCamera.
var (
	_ HikAudioManager        = (*onvifCamera)(nil)
	_ OSDConfigManager       = (*onvifCamera)(nil)
	_ PrivacyMaskManager     = (*onvifCamera)(nil)
	_ NetworkAdvancedManager = (*onvifCamera)(nil)
	_ SecurityManager        = (*onvifCamera)(nil)
	_ ZoneDSTManager         = (*onvifCamera)(nil)
	_ CapabilitiesManager    = (*onvifCamera)(nil)
)

const (
	onvifCanonCanvasW    = 704
	onvifCanonCanvasH    = 576
	onvifMaxPrivacyZones = 4
)

var onvifDefaultAudioCodecs = []string{"G.711U", "G.711A", "AAC"}

// ============================================================================
// 1. HikAudioManager (Media2/Media1 AudioEncoderConfiguration)
// ============================================================================

func (o *onvifCamera) GetHikAudio(ctx context.Context, channel int) (HikAudioConfig, error) {
	ch, err := o.onvifChannel(channel)
	if err != nil {
		return HikAudioConfig{}, err
	}
	acfg, err := o.client.GetChannelAudioEncoder(ctx, ch)
	if err != nil {
		return HikAudioConfig{}, wrapONVIFErr("GetChannelAudioEncoder", err)
	}
	codec := onvif.NormalizeAudioCodec(acfg.Encoding)
	if codec == "" {
		codec = "G.711U"
	}
	supported := make([]string, 0, 3)
	seen := make(map[string]bool)
	if opts, oerr := o.client.GetAudioEncoderConfigurationOptions(ctx, ch); oerr == nil {
		for _, opt := range opts {
			c := onvif.NormalizeAudioCodec(opt.Encoding)
			if c != "" && !seen[c] {
				seen[c] = true
				supported = append(supported, c)
			}
		}
	}
	if len(supported) == 0 {
		supported = append([]string(nil), onvifDefaultAudioCodecs...)
	}
	return HikAudioConfig{
		Vendor:               "onvif",
		MainAudioEnabled:     acfg.Encoding != "",
		MainAudioCodec:       codec,
		SubAudioEnabled:      acfg.Encoding != "",
		SubAudioCodec:        codec,
		MicInputType:         0,
		MicVolume:            0,
		SpeakerVolume:        0,
		TalkCodec:            codec,
		AlarmSoundMode:       -1,
		SupportedAudioCodecs: supported,
	}, nil
}

func (o *onvifCamera) SetHikAudio(ctx context.Context, channel int, req HikAudioUpdate) (HikAudioConfig, error) {
	ch, err := o.onvifChannel(channel)
	if err != nil {
		return HikAudioConfig{}, err
	}
	if req.MicVolume != nil && (*req.MicVolume < 0 || *req.MicVolume > 100) {
		return HikAudioConfig{}, fmt.Errorf("onvif SetHikAudio: micVolume %d out of range [0..100]: %w", *req.MicVolume, ErrInvalidParam)
	}
	if req.SpeakerVolume != nil && (*req.SpeakerVolume < 0 || *req.SpeakerVolume > 100) {
		return HikAudioConfig{}, fmt.Errorf("onvif SetHikAudio: speakerVolume %d out of range [0..100]: %w", *req.SpeakerVolume, ErrInvalidParam)
	}
	var wantCodec string
	if req.MainAudioCodec != nil && strings.TrimSpace(*req.MainAudioCodec) != "" {
		wantCodec = onvif.NormalizeAudioCodec(*req.MainAudioCodec)
	} else if req.SubAudioCodec != nil && strings.TrimSpace(*req.SubAudioCodec) != "" {
		wantCodec = onvif.NormalizeAudioCodec(*req.SubAudioCodec)
	} else if req.TalkCodec != nil && strings.TrimSpace(*req.TalkCodec) != "" {
		wantCodec = onvif.NormalizeAudioCodec(*req.TalkCodec)
	}
	if wantCodec == "" {
		return HikAudioConfig{}, fmt.Errorf("onvif SetHikAudio: mic/speaker/volume controls are not exposed by generic ONVIF: %w", ErrUnsupported)
	}
	switch wantCodec {
	case "G.711U", "G.711A", "AAC", "G.726":
	default:
		return HikAudioConfig{}, fmt.Errorf("onvif SetHikAudio: unsupported audio codec %q: %w", wantCodec, ErrInvalidParam)
	}
	if err := o.client.SetAudioEncoderConfiguration(ctx, ch, onvif.AudioEncoderUpdate{
		Encoding: &wantCodec,
	}); err != nil {
		return HikAudioConfig{}, wrapONVIFErr("SetAudioEncoderConfiguration", err)
	}
	return o.GetHikAudio(ctx, channel)
}

// ============================================================================
// 2. OSDConfigManager (Media2/Media1 GetOSDs / SetOSD / CreateOSD)
// ============================================================================

func onvifCoordToCanon704(x, y float64) (int, int) {
	cx := int(math.Round((x + 1.0) * 0.5 * float64(onvifCanonCanvasW)))
	cy := int(math.Round((1.0 - y) * 0.5 * float64(onvifCanonCanvasH)))
	return clampIntRange(cx, 0, onvifCanonCanvasW), clampIntRange(cy, 0, onvifCanonCanvasH)
}

func canon704ToONVIFCoord(x, y int) (float64, float64) {
	ox := (float64(clampIntRange(x, 0, onvifCanonCanvasW))/float64(onvifCanonCanvasW))*2.0 - 1.0
	oy := 1.0 - (float64(clampIntRange(y, 0, onvifCanonCanvasH))/float64(onvifCanonCanvasH))*2.0
	return math.Round(ox*1000) / 1000, math.Round(oy*1000) / 1000
}

func parseONVIFDateFormatCode(df string) int {
	low := strings.ToLower(strings.TrimSpace(df))
	switch {
	case strings.HasPrefix(low, "mm-dd-yyyy"):
		return 1
	case strings.HasPrefix(low, "dd-mm-yyyy"):
		return 4
	case strings.HasPrefix(low, "dd/mm/yyyy"):
		return 5
	case strings.HasPrefix(low, "mm/dd/yyyy"):
		return 6
	case strings.HasPrefix(low, "yyyy/mm/dd"):
		return 7
	default:
		return 0
	}
}

func formatONVIFDateFormatString(osdType int) string {
	switch osdType {
	case 1:
		return "MM-dd-yyyy"
	case 4:
		return "dd-MM-yyyy"
	case 5:
		return "dd/MM/yyyy"
	case 6:
		return "MM/dd/yyyy"
	case 7:
		return "yyyy/MM/dd"
	default:
		return "yyyy-MM-dd"
	}
}

func (o *onvifCamera) GetOSDConfig(ctx context.Context, channel int) (OSDConfigInfo, error) {
	ch, err := o.onvifChannel(channel)
	if err != nil {
		return OSDConfigInfo{}, err
	}
	osds, err := o.client.GetChannelOSDs(ctx, ch)
	if err != nil {
		return OSDConfigInfo{}, wrapONVIFErr("GetChannelOSDs", err)
	}
	info := OSDConfigInfo{
		OSDAttrib:          4,
		LogoOverlay:        LogoOverlayInfo{Supported: false},
		WatermarkSupported: false,
	}
	var plain *onvif.OSD
	var dt *onvif.OSD
	for i := range osds {
		item := osds[i]
		if plain == nil && onvif.IsPlainTextOSD(item) {
			cp := item
			plain = &cp
		} else if dt == nil && onvif.IsDateTimeOSD(item) {
			cp := item
			dt = &cp
		}
	}
	if plain != nil {
		info.ChannelName = plain.PlainText
		info.ShowName = strings.TrimSpace(plain.PlainText) != ""
		info.NameX, info.NameY = onvifCoordToCanon704(plain.PosX, plain.PosY)
		info.FontSize = plain.FontSize
	}
	if dt != nil {
		info.ShowDateTime = true
		info.OSDX, info.OSDY = onvifCoordToCanon704(dt.PosX, dt.PosY)
		info.OSDType = parseONVIFDateFormatCode(dt.DateFormat)
		info.Hour12 = strings.Contains(dt.TimeFormat, "hh:") || strings.Contains(strings.ToLower(dt.TimeFormat), "tt")
		info.TimeFormat = strings.TrimSpace(dt.DateFormat + " " + dt.TimeFormat)
		if info.FontSize == 0 {
			info.FontSize = dt.FontSize
		}
	}
	return info, nil
}

func (o *onvifCamera) SetOSDConfig(ctx context.Context, channel int, req OSDConfigUpdate) (OSDConfigInfo, error) {
	ch, err := o.onvifChannel(channel)
	if err != nil {
		return OSDConfigInfo{}, err
	}
	for _, pair := range []struct {
		name string
		val  *int
	}{
		{"nameX", req.NameX}, {"nameY", req.NameY}, {"osdX", req.OSDX}, {"osdY", req.OSDY},
	} {
		if pair.val != nil && *pair.val < 0 {
			return OSDConfigInfo{}, fmt.Errorf("%s %d must be >= 0: %w", pair.name, *pair.val, ErrInvalidParam)
		}
	}
	if req.OSDType != nil && (*req.OSDType < 0 || *req.OSDType > 7) {
		return OSDConfigInfo{}, fmt.Errorf("osdType %d out of range [0..7]: %w", *req.OSDType, ErrInvalidParam)
	}
	if req.OSDAttrib != nil && (*req.OSDAttrib < 1 || *req.OSDAttrib > 4) {
		return OSDConfigInfo{}, fmt.Errorf("osdAttrib %d out of range [1..4]: %w", *req.OSDAttrib, ErrInvalidParam)
	}

	wantPlain := req.ChannelName != nil || req.ShowName != nil || req.NameX != nil || req.NameY != nil
	wantDate := req.ShowDateTime != nil || req.OSDX != nil || req.OSDY != nil || req.OSDType != nil || req.Hour12 != nil || req.TimeFormat != nil
	if !wantPlain && !wantDate && req.FontSize == nil {
		if req.WatermarkEnabled != nil || req.WatermarkText != nil || req.LogoOverlayEnabled != nil {
			return OSDConfigInfo{}, fmt.Errorf("onvif SetOSDConfig: watermark/logo overlay unsupported over generic ONVIF: %w", ErrUnsupported)
		}
		return o.GetOSDConfig(ctx, channel)
	}

	topoCh, err := o.client.ResolveChannel(ctx, ch)
	if err != nil {
		return OSDConfigInfo{}, wrapONVIFErr("ResolveChannel", err)
	}
	osds, err := o.client.GetChannelOSDs(ctx, ch)
	if err != nil {
		return OSDConfigInfo{}, wrapONVIFErr("GetChannelOSDs", err)
	}
	var plain *onvif.OSD
	var dt *onvif.OSD
	for i := range osds {
		item := osds[i]
		if plain == nil && onvif.IsPlainTextOSD(item) {
			cp := item
			plain = &cp
		} else if dt == nil && onvif.IsDateTimeOSD(item) {
			cp := item
			dt = &cp
		}
	}
	vscTok := topoCh.VideoSourceConfigToken
	if vscTok == "" {
		vscTok = topoCh.VideoSourceToken
	}

	if wantPlain || (req.FontSize != nil && plain != nil) {
		if plain != nil {
			next := *plain
			if req.ChannelName != nil {
				next.PlainText = *req.ChannelName
			}
			if req.ShowName != nil && !*req.ShowName {
				next.PlainText = ""
			}
			if req.NameX != nil || req.NameY != nil {
				next.PositionType = "Custom"
				if req.NameX != nil {
					ox, _ := canon704ToONVIFCoord(*req.NameX, 0)
					next.PosX = ox
				}
				if req.NameY != nil {
					_, oy := canon704ToONVIFCoord(0, *req.NameY)
					next.PosY = oy
				}
			}
			if req.FontSize != nil && *req.FontSize > 0 {
				next.FontSize = *req.FontSize
			}
			if err := o.client.SetOSD(ctx, next); err != nil {
				return OSDConfigInfo{}, wrapONVIFErr("SetOSD", err)
			}
		} else if wantPlain {
			txt := ""
			if req.ChannelName != nil {
				txt = *req.ChannelName
			}
			if req.ShowName != nil && !*req.ShowName {
				txt = ""
			}
			if txt != "" {
				ox, oy := -0.9, -0.75
				if req.NameX != nil {
					ox, _ = canon704ToONVIFCoord(*req.NameX, 0)
				}
				if req.NameY != nil {
					_, oy = canon704ToONVIFCoord(0, *req.NameY)
				}
				fs := 0
				if req.FontSize != nil && *req.FontSize > 0 {
					fs = *req.FontSize
				}
				if _, err := o.client.CreateOSD(ctx, onvif.OSD{
					VideoSourceToken: vscTok,
					Type:             "Text",
					TextType:         "Plain",
					PlainText:        txt,
					FontSize:         fs,
					PositionType:     "Custom",
					PosX:             ox,
					PosY:             oy,
				}); err != nil {
					return OSDConfigInfo{}, wrapONVIFErr("CreateOSD", err)
				}
			}
		}
	}

	if wantDate || (req.FontSize != nil && dt != nil) {
		if dt != nil {
			if req.ShowDateTime != nil && !*req.ShowDateTime {
				if err := o.client.DeleteOSD(ctx, dt.Token); err != nil {
					return OSDConfigInfo{}, wrapONVIFErr("DeleteOSD", err)
				}
			} else {
				next := *dt
				if req.OSDType != nil {
					next.DateFormat = formatONVIFDateFormatString(*req.OSDType)
				}
				if req.Hour12 != nil {
					if *req.Hour12 {
						next.TimeFormat = "hh:mm:ss tt"
					} else {
						next.TimeFormat = "HH:mm:ss"
					}
				}
				if req.TimeFormat != nil && strings.TrimSpace(*req.TimeFormat) != "" {
					parts := strings.Fields(strings.TrimSpace(*req.TimeFormat))
					if len(parts) >= 1 {
						next.DateFormat = parts[0]
					}
					if len(parts) >= 2 {
						next.TimeFormat = strings.Join(parts[1:], " ")
					}
				}
				if req.OSDX != nil || req.OSDY != nil {
					next.PositionType = "Custom"
					if req.OSDX != nil {
						ox, _ := canon704ToONVIFCoord(*req.OSDX, 0)
						next.PosX = ox
					}
					if req.OSDY != nil {
						_, oy := canon704ToONVIFCoord(0, *req.OSDY)
						next.PosY = oy
					}
				}
				if req.FontSize != nil && *req.FontSize > 0 {
					next.FontSize = *req.FontSize
				}
				if err := o.client.SetOSD(ctx, next); err != nil {
					return OSDConfigInfo{}, wrapONVIFErr("SetOSD", err)
				}
			}
		} else if req.ShowDateTime != nil && *req.ShowDateTime {
			df := "yyyy-MM-dd"
			if req.OSDType != nil {
				df = formatONVIFDateFormatString(*req.OSDType)
			}
			tf := "HH:mm:ss"
			if req.Hour12 != nil && *req.Hour12 {
				tf = "hh:mm:ss tt"
			}
			ox, oy := -0.9, 0.85
			if req.OSDX != nil {
				ox, _ = canon704ToONVIFCoord(*req.OSDX, 0)
			}
			if req.OSDY != nil {
				_, oy = canon704ToONVIFCoord(0, *req.OSDY)
			}
			if _, err := o.client.CreateOSD(ctx, onvif.OSD{
				VideoSourceToken: vscTok,
				Type:             "Text",
				TextType:         "DateAndTime",
				DateFormat:       df,
				TimeFormat:       tf,
				PositionType:     "Custom",
				PosX:             ox,
				PosY:             oy,
			}); err != nil {
				return OSDConfigInfo{}, wrapONVIFErr("CreateOSD", err)
			}
		}
	}

	return o.GetOSDConfig(ctx, channel)
}

// ============================================================================
// 3. PrivacyMaskManager (Media2 GetMasks / CreateMask / ModifyMask / DeleteMask)
// ============================================================================

func onvifPolygonToZone(poly []onvif.Point) (PrivacyMaskZone, bool) {
	if len(poly) < 3 {
		return PrivacyMaskZone{}, false
	}
	minX, maxX := poly[0].X, poly[0].X
	minY, maxY := poly[0].Y, poly[0].Y
	for _, pt := range poly[1:] {
		if pt.X < minX {
			minX = pt.X
		}
		if pt.X > maxX {
			maxX = pt.X
		}
		if pt.Y < minY {
			minY = pt.Y
		}
		if pt.Y > maxY {
			maxY = pt.Y
		}
	}
	if maxX <= minX || maxY <= minY {
		return PrivacyMaskZone{}, false
	}
	// ONVIF Media2 coordinate plane: X runs -1.0 (left) -> +1.0 (right),
	// whereas Y runs +1.0 (TOP) -> -1.0 (BOTTOM).
	x1, y1 := onvifCoordToCanon704(minX, maxY) // top-left
	x2, y2 := onvifCoordToCanon704(maxX, minY) // bottom-right
	w := x2 - x1
	h := y2 - y1
	if w <= 0 {
		w = 1
		if x1+w > onvifCanonCanvasW {
			x1 = onvifCanonCanvasW - 1
		}
	}
	if h <= 0 {
		h = 1
		if y1+h > onvifCanonCanvasH {
			y1 = onvifCanonCanvasH - 1
		}
	}
	return PrivacyMaskZone{X: x1, Y: y1, W: w, H: h}, true
}

func zoneToONVIFPolygon(z PrivacyMaskZone) []onvif.Point {
	x1, yTop := canon704ToONVIFCoord(z.X, z.Y)
	x2, yBot := canon704ToONVIFCoord(z.X+z.W, z.Y+z.H)
	return []onvif.Point{
		{X: x1, Y: yTop},
		{X: x2, Y: yTop},
		{X: x2, Y: yBot},
		{X: x1, Y: yBot},
	}
}

func onvifMasksToPrivacyConfig(masks []onvif.Mask, maxZones int) PrivacyMaskConfig {
	if maxZones <= 0 {
		maxZones = onvifMaxPrivacyZones
	}
	enabled := false
	for _, m := range masks {
		if m.Enabled {
			enabled = true
			break
		}
	}
	zones := make([]PrivacyMaskZone, 0, len(masks))
	for _, m := range masks {
		// When privacy masks are active, surface enabled zones; when all masks are
		// toggled off (!enabled), preserve stored mask geometry on read-back so a
		// disable -> re-enable round-trip never discards saved rectangles.
		if enabled && !m.Enabled {
			continue
		}
		if z, ok := onvifPolygonToZone(m.Polygon); ok {
			zones = append(zones, z)
		}
	}
	return PrivacyMaskConfig{
		Enabled:  enabled,
		MaxZones: maxZones,
		CanvasW:  onvifCanonCanvasW,
		CanvasH:  onvifCanonCanvasH,
		Zones:    zones,
	}
}

func (o *onvifCamera) resolveONVIFMaskLimits(ctx context.Context, ch int, cur []onvif.Mask) (maxZones int, defaultType string) {
	maxZones = onvifMaxPrivacyZones
	defaultType = "Color"
	caps := o.client.Media2Caps(ctx)
	if caps.MaxMasks > 0 {
		maxZones = caps.MaxMasks
	}
	for _, m := range cur {
		if t := strings.TrimSpace(m.Type); t != "" {
			defaultType = t
			break
		}
	}
	if caps.MaxMasks == 0 || len(cur) == 0 {
		if opts, oerr := o.client.GetMaskOptions(ctx, ch); oerr == nil {
			if opts.MaxMasks > 0 {
				maxZones = opts.MaxMasks
			}
			if len(cur) == 0 && len(opts.Types) > 0 {
				defaultType = opts.Types[0]
			}
		}
	}
	return maxZones, defaultType
}

func (o *onvifCamera) GetPrivacyMask(ctx context.Context, channel int) (PrivacyMaskConfig, error) {
	ch, err := o.onvifChannel(channel)
	if err != nil {
		return PrivacyMaskConfig{}, err
	}
	masks, err := o.client.GetMasks(ctx, ch)
	if err != nil {
		return PrivacyMaskConfig{}, wrapONVIFErr("GetMasks", err)
	}
	maxZones, _ := o.resolveONVIFMaskLimits(ctx, ch, masks)
	return onvifMasksToPrivacyConfig(masks, maxZones), nil
}

func (o *onvifCamera) SetPrivacyMask(ctx context.Context, channel int, req PrivacyMaskUpdate) (PrivacyMaskConfig, error) {
	ch, err := o.onvifChannel(channel)
	if err != nil {
		return PrivacyMaskConfig{}, err
	}
	cur, err := o.client.GetMasks(ctx, ch)
	if err != nil {
		return PrivacyMaskConfig{}, wrapONVIFErr("GetMasks", err)
	}
	maxZones, defaultType := o.resolveONVIFMaskLimits(ctx, ch, cur)
	if req.Zones != nil {
		if len(*req.Zones) > maxZones {
			return PrivacyMaskConfig{}, fmt.Errorf("too many privacy mask zones (%d > max %d): %w", len(*req.Zones), maxZones, ErrInvalidParam)
		}
		for i, z := range *req.Zones {
			if z.X < 0 || z.Y < 0 || z.W <= 0 || z.H <= 0 || z.X+z.W > onvifCanonCanvasW || z.Y+z.H > onvifCanonCanvasH {
				return PrivacyMaskConfig{}, fmt.Errorf("invalid privacy mask zone %d (%+v): %w", i, z, ErrInvalidParam)
			}
		}
	}

	topoCh, err := o.client.ResolveChannel(ctx, ch)
	if err != nil {
		return PrivacyMaskConfig{}, wrapONVIFErr("ResolveChannel", err)
	}
	vscTok := strings.TrimSpace(topoCh.VideoSourceConfigToken)
	if vscTok == "" {
		vscTok = strings.TrimSpace(topoCh.VideoSourceToken)
	}

	enabled := false
	for _, m := range cur {
		if m.Enabled {
			enabled = true
			break
		}
	}
	if req.Enabled != nil {
		enabled = *req.Enabled
	}

	if req.Zones != nil {
		target := *req.Zones
		for i, z := range target {
			mType := defaultType
			if i < len(cur) && strings.TrimSpace(cur[i].Type) != "" {
				mType = strings.TrimSpace(cur[i].Type)
			}
			mask := onvif.Mask{
				ConfigurationToken: vscTok,
				Polygon:            zoneToONVIFPolygon(z),
				Type:               mType,
				Enabled:            enabled,
			}
			if i < len(cur) {
				mask.Token = cur[i].Token
				if err := o.client.ModifyMask(ctx, mask); err != nil {
					return PrivacyMaskConfig{}, wrapONVIFErr("ModifyMask", err)
				}
			} else {
				if _, err := o.client.CreateMask(ctx, mask); err != nil {
					return PrivacyMaskConfig{}, wrapONVIFErr("CreateMask", err)
				}
			}
		}
		for i := len(target); i < len(cur); i++ {
			if err := o.client.DeleteMask(ctx, cur[i].Token); err != nil {
				return PrivacyMaskConfig{}, wrapONVIFErr("DeleteMask", err)
			}
		}
	} else {
		for _, m := range cur {
			m.Enabled = enabled
			if strings.TrimSpace(m.ConfigurationToken) == "" {
				m.ConfigurationToken = vscTok
			}
			if strings.TrimSpace(m.Type) == "" {
				m.Type = defaultType
			}
			if err := o.client.ModifyMask(ctx, m); err != nil {
				return PrivacyMaskConfig{}, wrapONVIFErr("ModifyMask", err)
			}
		}
	}

	return o.GetPrivacyMask(ctx, channel)
}

// ============================================================================
// 4. NetworkAdvancedManager (Device.GetNetworkProtocols + MTU)
// ============================================================================

func (o *onvifCamera) GetNetworkAdvanced(ctx context.Context) (NetworkAdvancedInfo, error) {
	protos, err := o.client.GetNetworkProtocols(ctx)
	if err != nil {
		return NetworkAdvancedInfo{}, wrapONVIFErr("GetNetworkProtocols", err)
	}
	info := NetworkAdvancedInfo{
		HTTPPort:                   onvif.DefaultPort,
		RTSPPort:                   onvif.DefaultRTSPPort,
		MTU:                        1500,
		RebootRequiredOnPortChange: true,
	}
	for _, p := range protos {
		en := p.Enabled
		switch strings.ToUpper(strings.TrimSpace(p.Name)) {
		case "HTTP":
			if p.Port > 0 {
				info.HTTPPort = p.Port
			}
			info.WebEnabled = &en
		case "HTTPS":
			if p.Port > 0 {
				info.HTTPSPort = p.Port
			}
			info.HTTPSEnabled = &en
		case "RTSP":
			if p.Port > 0 {
				info.RTSPPort = p.Port
			}
			info.RTSPEnabled = &en
		}
	}
	if ifaces, ierr := o.client.GetNetworkInterfaces(ctx); ierr == nil && len(ifaces) > 0 {
		info.DefaultInterface = ifaces[0].Token
		if ifaces[0].MTU > 0 {
			info.MTU = ifaces[0].MTU
		}
	}
	return info, nil
}

func (o *onvifCamera) SetNetworkAdvanced(ctx context.Context, req NetworkAdvancedUpdate) (NetworkAdvancedInfo, bool, error) {
	checkPort := func(name string, p *int) error {
		if p != nil && (*p < 1 || *p > 65535) {
			return fmt.Errorf("%s %d must be 1..65535: %w", name, *p, ErrInvalidParam)
		}
		return nil
	}
	if err := checkPort("rtspPort", req.RTSPPort); err != nil {
		return NetworkAdvancedInfo{}, false, err
	}
	if err := checkPort("httpPort", req.HTTPPort); err != nil {
		return NetworkAdvancedInfo{}, false, err
	}
	if err := checkPort("httpsPort", req.HTTPSPort); err != nil {
		return NetworkAdvancedInfo{}, false, err
	}
	if req.MTU != nil && (*req.MTU < 576 || *req.MTU > 9000) {
		return NetworkAdvancedInfo{}, false, fmt.Errorf("mtu %d must be 576..9000: %w", *req.MTU, ErrInvalidParam)
	}

	hasONVIF := req.HTTPPort != nil || req.WebEnabled != nil || req.HTTPSPort != nil ||
		req.HTTPSEnabled != nil || req.RTSPPort != nil || req.RTSPEnabled != nil || req.MTU != nil
	hasUnsupportedOnly := (req.SDKPort != nil || req.DVRIPPort != nil || req.UPnPEnabled != nil || req.NATEnabled != nil) && !hasONVIF
	if hasUnsupportedOnly {
		return NetworkAdvancedInfo{}, false, fmt.Errorf("onvif SetNetworkAdvanced: SDK/UPnP settings unsupported over generic ONVIF: %w", ErrUnsupported)
	}

	rebootRecommended := false
	if req.HTTPPort != nil || req.WebEnabled != nil || req.HTTPSPort != nil || req.HTTPSEnabled != nil || req.RTSPPort != nil || req.RTSPEnabled != nil {
		curProtos, err := o.client.GetNetworkProtocols(ctx)
		if err != nil {
			return NetworkAdvancedInfo{}, false, wrapONVIFErr("GetNetworkProtocols", err)
		}
		byName := make(map[string]onvif.NetworkProtocol, len(curProtos))
		for _, p := range curProtos {
			byName[strings.ToUpper(strings.TrimSpace(p.Name))] = p
		}
		var upd []onvif.NetworkProtocol
		applyProto := func(name string, port *int, en *bool, defPort int) {
			if port == nil && en == nil {
				return
			}
			p, ok := byName[name]
			if !ok {
				p = onvif.NetworkProtocol{Name: name, Enabled: true, Port: defPort}
			}
			if port != nil {
				if *port != p.Port {
					rebootRecommended = true
				}
				p.Port = *port
				p.Ports = []int{*port}
			}
			if en != nil {
				p.Enabled = *en
			}
			upd = append(upd, p)
		}
		applyProto("HTTP", req.HTTPPort, req.WebEnabled, onvif.DefaultPort)
		applyProto("HTTPS", req.HTTPSPort, req.HTTPSEnabled, 443)
		applyProto("RTSP", req.RTSPPort, req.RTSPEnabled, onvif.DefaultRTSPPort)
		if len(upd) > 0 {
			if err := o.client.SetNetworkProtocols(ctx, upd); err != nil {
				return NetworkAdvancedInfo{}, rebootRecommended, wrapONVIFErr("SetNetworkProtocols", err)
			}
		}
	}
	if req.MTU != nil {
		rb, err := o.client.SetNetworkInterfaces(ctx, onvif.NetworkInterfaceUpdate{MTU: req.MTU})
		if err != nil {
			return NetworkAdvancedInfo{}, rebootRecommended, wrapONVIFErr("SetNetworkInterfaces(MTU)", err)
		}
		if rb {
			rebootRecommended = true
		}
	}
	info, err := o.GetNetworkAdvanced(ctx)
	return info, rebootRecommended, err
}

// ============================================================================
// 5. SecurityManager (Hostname, DiscoveryMode, NetworkProtocols, ONVIFEnabled)
// ============================================================================

func (o *onvifCamera) GetSecurityConfig(ctx context.Context) (SecurityConfigInfo, error) {
	devInfo, err := o.client.GetDeviceInformation(ctx)
	if err != nil {
		return SecurityConfigInfo{}, wrapONVIFErr("GetDeviceInformation", err)
	}
	name := ""
	if hn, herr := o.client.GetHostname(ctx); herr == nil && strings.TrimSpace(hn) != "" {
		name = strings.TrimSpace(hn)
	}
	if name == "" {
		name = strings.TrimSpace(devInfo.Model)
	}
	onvifEn := true
	return SecurityConfigInfo{
		DeviceName:       name,
		ONVIFEnabled:     &onvifEn,
		WebAuth:          1, // Digest/WSSE
		RTSPAuth:         2, // Digest
		AuthorityLimited: true,
		DeniedTables:     []string{"SSH", "Telnet", "LoginLock", "AccessFilter"},
	}, nil
}

func (o *onvifCamera) SetSecurityConfig(ctx context.Context, req SecurityConfigUpdate) (SecurityConfigInfo, error) {
	if req.LockLoginTimes != nil && (*req.LockLoginTimes < 1 || *req.LockLoginTimes > 100) {
		return SecurityConfigInfo{}, fmt.Errorf("lockLoginTimes %d out of range [1..100]: %w", *req.LockLoginTimes, ErrInvalidParam)
	}
	if req.LoginFailLockTime != nil && (*req.LoginFailLockTime < 10 || *req.LoginFailLockTime > 86400) {
		return SecurityConfigInfo{}, fmt.Errorf("loginFailLockTime %d out of range [10..86400]: %w", *req.LoginFailLockTime, ErrInvalidParam)
	}
	didSupported := false
	if req.DeviceName != nil && strings.TrimSpace(*req.DeviceName) != "" {
		if err := o.client.SetHostname(ctx, strings.TrimSpace(*req.DeviceName)); err != nil {
			return SecurityConfigInfo{}, wrapONVIFErr("SetHostname", err)
		}
		didSupported = true
	}
	if !didSupported {
		if req.SSHEnabled != nil || req.TelnetEnabled != nil || req.LoginLockEnabled != nil ||
			req.StreamEncryptEnabled != nil || req.AccessFilterEnabled != nil || req.WebAuth != nil || req.RTSPAuth != nil ||
			req.AntiAttackEnabled != nil || req.CGIEnabled != nil || req.RecycleRecord != nil || req.ONVIFEnabled != nil {
			return SecurityConfigInfo{}, fmt.Errorf("onvif SetSecurityConfig: requested security controls are not exposed by generic ONVIF: %w", ErrUnsupported)
		}
	}
	return o.GetSecurityConfig(ctx)
}

// ============================================================================
// 6. ZoneDSTManager (Device.GetSystemDateAndTime / SetSystemDateAndTime POSIX TZ)
// ============================================================================

func (o *onvifCamera) GetZoneAndDST(ctx context.Context) (ZoneAndDSTInfo, error) {
	dt, err := o.client.GetSystemDateAndTime(ctx)
	if err != nil {
		return ZoneAndDSTInfo{}, wrapONVIFErr("GetSystemDateAndTime", err)
	}
	offMin := dt.OffsetMinutes
	if parsed, ok := parseONVIFTimezoneOffsetMin(dt.POSIXTZ); ok {
		offMin = parsed
	}
	bias := 0
	if dt.DaylightSavings {
		bias = 60
	}
	beg, end := parsePOSIXDSTRule(dt.POSIXTZ)
	return ZoneAndDSTInfo{
		TimezoneIndex: offMin / 60,
		DSTEnabled:    dt.DaylightSavings,
		DSTBiasMin:    bias,
		BeginPoint:    beg,
		EndPoint:      end,
	}, nil
}

func (o *onvifCamera) SetZoneAndDST(ctx context.Context, req ZoneAndDSTUpdate) (ZoneAndDSTInfo, error) {
	if req.TimezoneIndex != nil && (*req.TimezoneIndex < -12 || *req.TimezoneIndex > 14) {
		return ZoneAndDSTInfo{}, fmt.Errorf("timezoneIndex %d out of range [-12..14]: %w", *req.TimezoneIndex, ErrInvalidParam)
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

	cur, err := o.client.GetSystemDateAndTime(ctx)
	if err != nil {
		return ZoneAndDSTInfo{}, wrapONVIFErr("GetSystemDateAndTime", err)
	}
	offH := cur.OffsetMinutes / 60
	if parsed, ok := parseONVIFTimezoneOffsetMin(cur.POSIXTZ); ok {
		offH = parsed / 60
	}
	if req.TimezoneIndex != nil {
		offH = *req.TimezoneIndex
	}
	dst := cur.DaylightSavings
	if req.DSTEnabled != nil {
		dst = *req.DSTEnabled
	}
	curBeg, curEnd := parsePOSIXDSTRule(cur.POSIXTZ)
	if req.BeginPoint != nil {
		curBeg = req.BeginPoint
	}
	if req.EndPoint != nil {
		curEnd = req.EndPoint
	}
	posixTZ := formatONVIFPOSIXTZ(offH, dst, curBeg, curEnd)
	if err := o.client.SetSystemDateAndTime(ctx, onvif.SystemDateTimeUpdate{
		DateTimeType:    cur.DateTimeType,
		DaylightSavings: &dst,
		POSIXTZ:         &posixTZ,
	}); err != nil {
		return ZoneAndDSTInfo{}, wrapONVIFErr("SetSystemDateAndTime", err)
	}
	return o.GetZoneAndDST(ctx)
}

// ============================================================================
// 7. CapabilitiesManager (Dynamic ONVIF Services + Media2 + Imaging + OSD + PTZ)
// ============================================================================

func (o *onvifCamera) GetDeviceCapabilities(ctx context.Context) (DeviceCapabilitiesInfo, error) {
	if err := o.client.EnsureServices(ctx); err != nil {
		if errors.Is(err, onvif.ErrAuthFailed) || errors.Is(err, onvif.ErrAccountLocked) {
			return DeviceCapabilitiesInfo{}, wrapONVIFErr("EnsureServices", err)
		}
	}

	info := DeviceCapabilitiesInfo{
		Resolutions:            []string{},
		VideoCodecs:            []string{},
		AudioCodecs:            []string{},
		VoiceTalkCodecs:        []string{},
		EventTypes:             []string{},
		Vendor:                 "onvif",
		MaxPTZSpeed:            8,
		SupportsUsersSessions:  true,
		SupportsSecurity:       true,
		SupportsNVRChannels:    o.device.IsNVR,
		SupportsRecordSchedule: false,
		SupportsExceptions:     false,
		SupportsSMART:          false,
	}

	m2Caps := o.client.Media2Caps(ctx)
	info.HasPrivacyMask = m2Caps.Supported && m2Caps.Mask

	if topo, err := o.client.DiscoverTopology(ctx); err == nil {
		if len(topo) > 1 {
			info.SupportsNVRChannels = true
		}
	}

	if vOpts, verr := o.client.GetVideoEncoderConfigurationOptions(ctx, 0, 0); verr == nil {
		seenRes := make(map[string]bool)
		for _, r := range vOpts.Resolutions {
			if r.Width <= 0 || r.Height <= 0 {
				continue
			}
			dim := fmt.Sprintf("%dx%d", r.Width, r.Height)
			if !seenRes[dim] {
				seenRes[dim] = true
				info.Resolutions = append(info.Resolutions, dim)
			}
		}
		seenCodec := make(map[string]bool)
		for _, c := range vOpts.Codecs {
			nc := onvif.NormalizeVideoCodec(c)
			if nc != "" && !seenCodec[nc] {
				seenCodec[nc] = true
				info.VideoCodecs = append(info.VideoCodecs, nc)
			}
		}
	}

	if imgOpts, ierr := o.client.GetImagingOptions(ctx, 0); ierr == nil {
		info.HasWDR = len(imgOpts.WDRModes) > 0
	}

	if osdOpts, oerr := o.client.GetOSDOptions(ctx, 0); oerr == nil && osdOpts.MaxPlainText > 0 {
		info.ShowStringNumber = osdOpts.MaxPlainText
	} else if m2Caps.OSD {
		info.ShowStringNumber = 1
	}

	if o.client.IsPTZSupported(ctx, 0) {
		info.PTZSupported = true
		info.MaxPresets = 255
		if nodes, nerr := o.client.GetPTZNodes(ctx); nerr == nil && len(nodes) > 0 && nodes[0].MaximumNumberOfPresets > 0 {
			info.MaxPresets = nodes[0].MaximumNumberOfPresets
		}
	}

	if o.client.HasProfileG(ctx) {
		info.EventTypes = append(info.EventTypes, "RecordingHistory")
	}

	if aOpts, aerr := o.client.GetAudioEncoderConfigurationOptions(ctx, 0); aerr == nil {
		seenAud := make(map[string]bool)
		for _, ao := range aOpts {
			c := onvif.NormalizeAudioCodec(ao.Encoding)
			if c != "" && !seenAud[c] {
				seenAud[c] = true
				info.AudioCodecs = append(info.AudioCodecs, c)
			}
		}
	}
	if len(info.VideoCodecs) == 0 {
		info.VideoCodecs = []string{"H.264"}
	}
	if len(info.AudioCodecs) == 0 {
		info.AudioCodecs = append([]string(nil), onvifDefaultAudioCodecs...)
	}
	info.VoiceTalkCodecs = append([]string(nil), info.AudioCodecs...)
	return info, nil
}
