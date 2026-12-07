package camera

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/onvif"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/tplink"
)

func init() {
	tplink.RegisterONVIFBackendFactory(newSharedTPLinkONVIFBackend)
}

var (
	_ tplink.ONVIFBackend     = (*tplinkONVIFBridge)(nil)
	_ tplink.ONVIFMaskBackend = (*tplinkONVIFBridge)(nil)
)

// tplinkONVIFBridge plugs the full pure-Go *onvif.Client into TP-Link's Plane 2
// ONVIF fallback (RegisterONVIFBackendFactory) with zero package import cycle.
type tplinkONVIFBridge struct {
	client *onvif.Client
}

func newSharedTPLinkONVIFBackend(cfg tplink.ONVIFBackendConfig) (tplink.ONVIFBackend, error) {
	port := cfg.Port
	if port <= 0 {
		port = tplink.DefaultONVIFPort
	}
	cl := onvif.New(cfg.Host, port, cfg.Username, cfg.Password, cfg.Timeout)
	if cfg.DialContext != nil {
		cl.SetDialContext(cfg.DialContext)
	}
	return &tplinkONVIFBridge{client: cl}, nil
}

func mapONVIFToTPLinkErr(err error) error {
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, onvif.ErrAccountLocked):
		return fmt.Errorf("%w: %v", tplink.ErrAccountLocked, err)
	case errors.Is(err, onvif.ErrAuthFailed):
		return fmt.Errorf("%w: %v", tplink.ErrAuthFailed, err)
	case errors.Is(err, onvif.ErrAuthorityDenied):
		return fmt.Errorf("%w: %v", tplink.ErrAuthorityDenied, err)
	case errors.Is(err, onvif.ErrInvalidParam):
		return fmt.Errorf("%w: %v", tplink.ErrInvalidParam, err)
	case errors.Is(err, onvif.ErrUnsupported):
		return fmt.Errorf("%w: %v", tplink.ErrUnsupported, err)
	default:
		return err
	}
}

func (b *tplinkONVIFBridge) Close() error {
	return b.client.Close()
}

func (b *tplinkONVIFBridge) GetDeviceInfo(ctx context.Context) (tplink.DeviceInfo, error) {
	info, err := b.client.GetDeviceInformation(ctx)
	if err != nil {
		return tplink.DeviceInfo{}, mapONVIFToTPLinkErr(err)
	}
	mfr := strings.TrimSpace(info.Manufacturer)
	if mfr == "" {
		mfr = "TP-Link"
	}
	lowModel := strings.ToLower(info.Model)
	isNVR := strings.Contains(lowModel, "nvr") || strings.Contains(lowModel, "dvr")
	return tplink.DeviceInfo{
		Name:            info.Model,
		Manufacturer:    mfr,
		Model:           info.Model,
		FirmwareVersion: info.FirmwareVersion,
		HardwareVersion: info.HardwareID,
		SerialNumber:    info.SerialNumber,
		IsNVR:           isNVR,
	}, nil
}

func (b *tplinkONVIFBridge) GetServices(ctx context.Context) ([]tplink.ONVIFService, error) {
	svcs, err := b.client.GetServices(ctx)
	if err != nil {
		return nil, mapONVIFToTPLinkErr(err)
	}
	out := make([]tplink.ONVIFService, 0, len(svcs))
	for _, s := range svcs {
		out = append(out, tplink.ONVIFService{
			Namespace: s.Namespace,
			XAddr:     s.XAddr,
			Version:   s.Version,
		})
	}
	return out, nil
}

func onvifSlotToTPLinkStream(ch1 int, s onvif.StreamSlot) tplink.StreamInfo {
	brMode := "VBR"
	if s.ConstantBitRate {
		brMode = "CBR"
	}
	return tplink.StreamInfo{
		Channel:        ch1,
		Stream:         s.StreamIndex,
		Width:          s.Width,
		Height:         s.Height,
		FPS:            s.FPS,
		Compression:    s.Encoding,
		Profile:        s.Profile,
		AudioCodec:     s.AudioCodec,
		AudioEnable:    s.AudioEnabled,
		GOP:            s.GOP,
		BitRate:        s.BitrateKbps,
		BitRateControl: brMode,
		Name:           s.ProfileName,
	}
}

func (b *tplinkONVIFBridge) ProbeStreams(ctx context.Context) ([]tplink.StreamInfo, error) {
	topo, err := b.client.DiscoverTopology(ctx)
	if err != nil {
		return nil, mapONVIFToTPLinkErr(err)
	}
	var out []tplink.StreamInfo
	for _, ch := range topo {
		for _, slot := range ch.Streams {
			out = append(out, onvifSlotToTPLinkStream(ch.Channel+1, slot))
		}
	}
	return out, nil
}

func (b *tplinkONVIFBridge) GetStreamInfo(ctx context.Context, channel, stream int) (tplink.StreamInfo, error) {
	chTopo, slot, err := b.client.ResolveStream(ctx, channel, stream)
	if err != nil {
		return tplink.StreamInfo{}, mapONVIFToTPLinkErr(err)
	}
	return onvifSlotToTPLinkStream(chTopo.Channel+1, slot), nil
}

func (b *tplinkONVIFBridge) SetVideoEncoder(ctx context.Context, channel, stream int, upd tplink.ONVIFVideoEncoderUpdate) error {
	oUpd := onvif.VideoEncoderUpdate{
		Encoding:    upd.Encoding,
		Profile:     upd.Profile,
		Width:       upd.Width,
		Height:      upd.Height,
		FPS:         upd.FPS,
		BitrateKbps: upd.BitrateKbps,
		ConstantBR:  upd.ConstantBR,
		GovLength:   upd.GovLength,
	}
	return mapONVIFToTPLinkErr(b.client.SetVideoEncoderConfiguration(ctx, channel, stream, oUpd))
}

func (b *tplinkONVIFBridge) GetVideoEncoderOptions(ctx context.Context, channel, stream int) (tplink.ONVIFVideoEncoderOptions, error) {
	opts, err := b.client.GetVideoEncoderConfigurationOptions(ctx, channel, stream)
	if err != nil {
		return tplink.ONVIFVideoEncoderOptions{}, mapONVIFToTPLinkErr(err)
	}
	out := tplink.ONVIFVideoEncoderOptions{
		MaxFPS: opts.MaxFPS,
		Codecs: append([]string(nil), opts.Codecs...),
	}
	for _, r := range opts.Resolutions {
		out.Resolutions = append(out.Resolutions, tplink.ONVIFResolution{Width: r.Width, Height: r.Height})
	}
	for _, bc := range opts.ByCodec {
		copt := tplink.ONVIFCodecOptions{
			Encoding: bc.Encoding,
			MaxFPS:   bc.MaxFPS,
		}
		for _, r := range bc.Resolutions {
			copt.Resolutions = append(copt.Resolutions, tplink.ONVIFResolution{Width: r.Width, Height: r.Height})
		}
		out.ByCodec = append(out.ByCodec, copt)
	}
	return out, nil
}

func (b *tplinkONVIFBridge) GetSnapshot(ctx context.Context, channel, stream int) ([]byte, error) {
	jpg, err := b.client.Snapshot(ctx, channel, stream)
	return jpg, mapONVIFToTPLinkErr(err)
}

func (b *tplinkONVIFBridge) GetImaging(ctx context.Context, channel int) (tplink.ONVIFImagingSettings, error) {
	img, err := b.client.GetImagingSettings(ctx, channel)
	if err != nil {
		return tplink.ONVIFImagingSettings{}, mapONVIFToTPLinkErr(err)
	}
	out := tplink.ONVIFImagingSettings{
		HasBrightness:      img.HasBrightness,
		Brightness:         img.Brightness,
		HasContrast:        img.HasContrast,
		Contrast:           img.Contrast,
		HasColorSaturation: img.HasColorSaturation,
		ColorSaturation:    img.ColorSaturation,
		HasSharpness:       img.HasSharpness,
		Sharpness:          img.Sharpness,
		IrCutFilter:        img.IrCutFilter,
	}
	if img.WideDynamicRange != nil {
		out.WideDynamicRange = &tplink.ONVIFModeLevel{Mode: img.WideDynamicRange.Mode, Level: img.WideDynamicRange.Level}
	}
	if img.BacklightCompensation != nil {
		out.BacklightCompensation = &tplink.ONVIFModeLevel{Mode: img.BacklightCompensation.Mode, Level: img.BacklightCompensation.Level}
	}
	if img.WhiteBalance != nil {
		out.WhiteBalance = &tplink.ONVIFWhiteBalance{
			Mode:   img.WhiteBalance.Mode,
			CrGain: img.WhiteBalance.CrGain,
			CbGain: img.WhiteBalance.CbGain,
		}
	}
	return out, nil
}

func (b *tplinkONVIFBridge) SetImaging(ctx context.Context, channel int, upd tplink.ONVIFImagingUpdate) error {
	oUpd := onvif.ImagingUpdate{
		Brightness:         upd.Brightness,
		Contrast:           upd.Contrast,
		ColorSaturation:    upd.ColorSaturation,
		Sharpness:          upd.Sharpness,
		IrCutFilter:        upd.IrCutFilter,
		WDRMode:            upd.WDRMode,
		WDRLevel:           upd.WDRLevel,
		BacklightMode:      upd.BacklightMode,
		BacklightLevel:     upd.BacklightLevel,
		WhiteBalanceMode:   upd.WhiteBalanceMode,
		WhiteBalanceCrGain: upd.WhiteBalanceCrGain,
		WhiteBalanceCbGain: upd.WhiteBalanceCbGain,
	}
	return mapONVIFToTPLinkErr(b.client.SetImagingSettings(ctx, channel, oUpd))
}

func (b *tplinkONVIFBridge) GetImagingOptions(ctx context.Context, channel int) (tplink.ONVIFImagingOptions, error) {
	opts, err := b.client.GetImagingOptions(ctx, channel)
	if err != nil {
		return tplink.ONVIFImagingOptions{}, mapONVIFToTPLinkErr(err)
	}
	convRange := func(r *onvif.FloatRange) *tplink.ONVIFFloatRange {
		if r == nil {
			return nil
		}
		return &tplink.ONVIFFloatRange{Min: r.Min, Max: r.Max}
	}
	return tplink.ONVIFImagingOptions{
		Brightness:        convRange(opts.Brightness),
		Contrast:          convRange(opts.Contrast),
		ColorSaturation:   convRange(opts.ColorSaturation),
		Sharpness:         convRange(opts.Sharpness),
		IrCutFilterModes:  append([]string(nil), opts.IrCutFilterModes...),
		WDRModes:          append([]string(nil), opts.WDRModes...),
		BacklightModes:    append([]string(nil), opts.BacklightModes...),
		WhiteBalanceModes: append([]string(nil), opts.WhiteBalanceModes...),
	}, nil
}

func (b *tplinkONVIFBridge) GetAudioEncoder(ctx context.Context, channel int) (tplink.ONVIFAudioEncoder, error) {
	ac, err := b.client.GetChannelAudioEncoder(ctx, channel)
	if err != nil {
		return tplink.ONVIFAudioEncoder{}, mapONVIFToTPLinkErr(err)
	}
	return tplink.ONVIFAudioEncoder{
		Token:      ac.Token,
		Encoding:   ac.Encoding,
		Bitrate:    ac.Bitrate,
		SampleRate: ac.SampleRate,
	}, nil
}

func (b *tplinkONVIFBridge) SetAudioEncoder(ctx context.Context, channel int, upd tplink.ONVIFAudioEncoderUpdate) error {
	return mapONVIFToTPLinkErr(b.client.SetAudioEncoderConfiguration(ctx, channel, onvif.AudioEncoderUpdate{
		Encoding:   upd.Encoding,
		Bitrate:    upd.Bitrate,
		SampleRate: upd.SampleRate,
	}))
}

func (b *tplinkONVIFBridge) GetAudioEncoderOptions(ctx context.Context, channel int) ([]tplink.ONVIFAudioEncoderOption, error) {
	opts, err := b.client.GetAudioEncoderConfigurationOptions(ctx, channel)
	if err != nil {
		return nil, mapONVIFToTPLinkErr(err)
	}
	out := make([]tplink.ONVIFAudioEncoderOption, 0, len(opts))
	for _, o := range opts {
		out = append(out, tplink.ONVIFAudioEncoderOption{
			Encoding:    o.Encoding,
			SampleRates: append([]int(nil), o.SampleRates...),
			Bitrates:    append([]int(nil), o.Bitrates...),
		})
	}
	return out, nil
}

func onvifOSDToTPLink(o onvif.OSD) *tplink.ONVIFOSDItem {
	t := o.TextType
	if t == "" {
		t = o.Type
	}
	return &tplink.ONVIFOSDItem{
		Token:      o.Token,
		Type:       t,
		PlainText:  o.PlainText,
		DateFormat: o.DateFormat,
		TimeFormat: o.TimeFormat,
		PosType:    o.PositionType,
		PosX:       o.PosX,
		PosY:       o.PosY,
		FontSize:   o.FontSize,
	}
}

func (b *tplinkONVIFBridge) GetChannelOSD(ctx context.Context, channel int) (tplink.ONVIFChannelOSD, error) {
	osds, err := b.client.GetChannelOSDs(ctx, channel)
	if err != nil {
		return tplink.ONVIFChannelOSD{}, mapONVIFToTPLinkErr(err)
	}
	var out tplink.ONVIFChannelOSD
	for _, o := range osds {
		lowTT := strings.ToLower(strings.TrimSpace(o.TextType))
		if out.Plain == nil && (lowTT == "plain" || (lowTT != "dateandtime" && lowTT != "date" && lowTT != "time" && o.PlainText != "")) {
			out.Plain = onvifOSDToTPLink(o)
		} else if out.DateTime == nil && (lowTT == "dateandtime" || lowTT == "date" || lowTT == "time") {
			out.DateTime = onvifOSDToTPLink(o)
		}
	}
	return out, nil
}

func (b *tplinkONVIFBridge) SetChannelOSD(ctx context.Context, channel int, upd tplink.ONVIFOSDUpdate) error {
	osds, err := b.client.GetChannelOSDs(ctx, channel)
	if err != nil {
		return mapONVIFToTPLinkErr(err)
	}
	var plainOSD, dtOSD *onvif.OSD
	for i := range osds {
		lowTT := strings.ToLower(strings.TrimSpace(osds[i].TextType))
		if plainOSD == nil && (lowTT == "plain" || (lowTT != "dateandtime" && lowTT != "date" && lowTT != "time" && osds[i].PlainText != "")) {
			cp := osds[i]
			plainOSD = &cp
		} else if dtOSD == nil && (lowTT == "dateandtime" || lowTT == "date" || lowTT == "time") {
			cp := osds[i]
			dtOSD = &cp
		}
	}

	wantsPlain := upd.PlainText != nil || upd.PlainPosType != nil || upd.PlainPosX != nil || upd.PlainPosY != nil || upd.PlainFontSize != nil
	if wantsPlain {
		var o onvif.OSD
		creating := plainOSD == nil
		if !creating {
			o = *plainOSD
		} else {
			chTopo, cerr := b.client.ResolveChannel(ctx, channel)
			if cerr != nil {
				return mapONVIFToTPLinkErr(cerr)
			}
			o = onvif.OSD{
				VideoSourceToken: chTopo.VideoSourceConfigToken,
				Type:             "Text",
				TextType:         "Plain",
				PositionType:     "LowerLeft",
			}
		}
		if upd.PlainText != nil {
			o.PlainText = *upd.PlainText
		}
		if upd.PlainPosType != nil {
			o.PositionType = *upd.PlainPosType
		}
		if upd.PlainPosX != nil {
			o.PosX = *upd.PlainPosX
		}
		if upd.PlainPosY != nil {
			o.PosY = *upd.PlainPosY
		}
		if upd.PlainFontSize != nil {
			o.FontSize = *upd.PlainFontSize
		}
		if creating {
			if _, cerr := b.client.CreateOSD(ctx, o); cerr != nil {
				return mapONVIFToTPLinkErr(cerr)
			}
		} else {
			if serr := b.client.SetOSD(ctx, o); serr != nil {
				return mapONVIFToTPLinkErr(serr)
			}
		}
	}

	wantsDT := upd.DateFormat != nil || upd.TimeFormat != nil || upd.DatePosType != nil || upd.DatePosX != nil || upd.DatePosY != nil || upd.DateFontSize != nil
	if wantsDT && dtOSD != nil {
		o := *dtOSD
		if upd.DateFormat != nil {
			o.DateFormat = *upd.DateFormat
		}
		if upd.TimeFormat != nil {
			o.TimeFormat = *upd.TimeFormat
		}
		if upd.DatePosType != nil {
			o.PositionType = *upd.DatePosType
		}
		if upd.DatePosX != nil {
			o.PosX = *upd.DatePosX
		}
		if upd.DatePosY != nil {
			o.PosY = *upd.DatePosY
		}
		if upd.DateFontSize != nil {
			o.FontSize = *upd.DateFontSize
		}
		if serr := b.client.SetOSD(ctx, o); serr != nil {
			return mapONVIFToTPLinkErr(serr)
		}
	}
	return nil
}

func (b *tplinkONVIFBridge) GetNetworkInterfaces(ctx context.Context) ([]tplink.ONVIFNetworkInterface, error) {
	nifs, err := b.client.GetNetworkInterfaces(ctx)
	if err != nil {
		return nil, mapONVIFToTPLinkErr(err)
	}
	out := make([]tplink.ONVIFNetworkInterface, 0, len(nifs))
	for _, n := range nifs {
		out = append(out, tplink.ONVIFNetworkInterface{
			Token:      n.Token,
			Name:       n.Name,
			HwAddress:  n.HwAddress,
			Enabled:    n.Enabled,
			DHCP:       n.DHCP,
			Address:    n.Address,
			SubnetMask: n.SubnetMask,
			MTU:        n.MTU,
		})
	}
	return out, nil
}

func (b *tplinkONVIFBridge) SetNetworkInterface(ctx context.Context, upd tplink.ONVIFNetworkInterfaceUpdate) (bool, error) {
	reboot, err := b.client.SetNetworkInterfaces(ctx, onvif.NetworkInterfaceUpdate{
		Token:      upd.Token,
		DHCP:       upd.DHCP,
		Address:    upd.Address,
		SubnetMask: upd.SubnetMask,
		MTU:        upd.MTU,
	})
	return reboot, mapONVIFToTPLinkErr(err)
}

func (b *tplinkONVIFBridge) GetDNS(ctx context.Context) ([]string, error) {
	info, err := b.client.GetDNS(ctx)
	if err != nil {
		return nil, mapONVIFToTPLinkErr(err)
	}
	return append([]string(nil), info.Servers...), nil
}

func (b *tplinkONVIFBridge) SetDNS(ctx context.Context, servers []string) error {
	return mapONVIFToTPLinkErr(b.client.SetDNS(ctx, servers))
}

func (b *tplinkONVIFBridge) GetDefaultGateway(ctx context.Context) ([]string, error) {
	gws, err := b.client.GetDefaultGateway(ctx)
	return gws, mapONVIFToTPLinkErr(err)
}

func (b *tplinkONVIFBridge) SetDefaultGateway(ctx context.Context, gateways []string) error {
	gw := ""
	for _, g := range gateways {
		if t := strings.TrimSpace(g); t != "" {
			gw = t
			break
		}
	}
	return mapONVIFToTPLinkErr(b.client.SetDefaultGateway(ctx, gw))
}

func (b *tplinkONVIFBridge) GetNetworkProtocols(ctx context.Context) ([]tplink.ONVIFNetworkProtocol, error) {
	protos, err := b.client.GetNetworkProtocols(ctx)
	if err != nil {
		return nil, mapONVIFToTPLinkErr(err)
	}
	out := make([]tplink.ONVIFNetworkProtocol, 0, len(protos))
	for _, p := range protos {
		out = append(out, tplink.ONVIFNetworkProtocol{
			Name:    p.Name,
			Enabled: p.Enabled,
			Port:    p.Port,
			Ports:   append([]int(nil), p.Ports...),
		})
	}
	return out, nil
}

func (b *tplinkONVIFBridge) SetNetworkProtocols(ctx context.Context, protos []tplink.ONVIFNetworkProtocol) error {
	req := make([]onvif.NetworkProtocol, 0, len(protos))
	for _, p := range protos {
		req = append(req, onvif.NetworkProtocol{
			Name:    p.Name,
			Enabled: p.Enabled,
			Port:    p.Port,
			Ports:   append([]int(nil), p.Ports...),
		})
	}
	return mapONVIFToTPLinkErr(b.client.SetNetworkProtocols(ctx, req))
}

func (b *tplinkONVIFBridge) GetSystemDateAndTime(ctx context.Context) (tplink.ONVIFDateTime, error) {
	dt, err := b.client.GetSystemDateAndTime(ctx)
	if err != nil {
		return tplink.ONVIFDateTime{}, mapONVIFToTPLinkErr(err)
	}
	return tplink.ONVIFDateTime{
		DateTimeType:    dt.DateTimeType,
		DaylightSavings: dt.DaylightSavings,
		POSIXTZ:         dt.POSIXTZ,
		OffsetMinutes:   dt.OffsetMinutes,
		UTCTime:         dt.UTCTime,
		LocalTime:       dt.LocalTime,
	}, nil
}

func (b *tplinkONVIFBridge) SetSystemDateAndTime(ctx context.Context, upd tplink.ONVIFDateTimeUpdate) error {
	return mapONVIFToTPLinkErr(b.client.SetSystemDateAndTime(ctx, onvif.SystemDateTimeUpdate{
		DateTimeType:    upd.DateTimeType,
		DaylightSavings: upd.DaylightSavings,
		POSIXTZ:         upd.POSIXTZ,
		UTCDateTime:     upd.UTCDateTime,
	}))
}

func (b *tplinkONVIFBridge) GetNTP(ctx context.Context) ([]string, error) {
	info, err := b.client.GetNTP(ctx)
	if err != nil {
		return nil, mapONVIFToTPLinkErr(err)
	}
	return append([]string(nil), info.Servers...), nil
}

func (b *tplinkONVIFBridge) SetNTP(ctx context.Context, servers []string) error {
	return mapONVIFToTPLinkErr(b.client.SetNTP(ctx, servers))
}

func (b *tplinkONVIFBridge) Reboot(ctx context.Context) error {
	_, err := b.client.SystemReboot(ctx)
	return mapONVIFToTPLinkErr(err)
}

func (b *tplinkONVIFBridge) PTZContinuousMove(ctx context.Context, channel int, pan, tilt, zoom float64) error {
	return mapONVIFToTPLinkErr(b.client.PTZContinuousMove(ctx, channel, pan, tilt, zoom))
}

func (b *tplinkONVIFBridge) PTZStop(ctx context.Context, channel int) error {
	return mapONVIFToTPLinkErr(b.client.PTZStop(ctx, channel))
}

func (b *tplinkONVIFBridge) GetPTZPresets(ctx context.Context, channel int) ([]tplink.PTZPreset, error) {
	presets, err := b.client.GetPTZPresets(ctx, channel)
	if err != nil {
		return nil, mapONVIFToTPLinkErr(err)
	}
	out := make([]tplink.PTZPreset, 0, len(presets))
	for _, p := range presets {
		out = append(out, tplink.PTZPreset{
			Index: p.Index,
			Token: p.Token,
			Name:  p.Name,
			Pan:   p.Pan,
			Tilt:  p.Tilt,
			Zoom:  p.Zoom,
		})
	}
	return out, nil
}

func (b *tplinkONVIFBridge) GotoPTZPreset(ctx context.Context, channel int, token string) error {
	return mapONVIFToTPLinkErr(b.client.GotoPTZPreset(ctx, channel, token))
}

func (b *tplinkONVIFBridge) SetPTZPreset(ctx context.Context, channel int, token, name string) (string, error) {
	tok, err := b.client.SetPTZPreset(ctx, channel, token, name)
	return tok, mapONVIFToTPLinkErr(err)
}

func (b *tplinkONVIFBridge) RemovePTZPreset(ctx context.Context, channel int, token string) error {
	return mapONVIFToTPLinkErr(b.client.RemovePTZPreset(ctx, channel, token))
}

func (b *tplinkONVIFBridge) GetUsers(ctx context.Context) ([]tplink.ONVIFUser, error) {
	users, err := b.client.GetUsers(ctx)
	if err != nil {
		return nil, mapONVIFToTPLinkErr(err)
	}
	out := make([]tplink.ONVIFUser, 0, len(users))
	for _, u := range users {
		// Security invariant: never populate Password on GET.
		out = append(out, tplink.ONVIFUser{
			Username:  u.Username,
			UserLevel: u.UserLevel,
		})
	}
	return out, nil
}

func (b *tplinkONVIFBridge) CreateUsers(ctx context.Context, users []tplink.ONVIFUser) error {
	for _, u := range users {
		if err := b.client.CreateUsers(ctx, u.Username, u.Password, u.UserLevel); err != nil {
			return mapONVIFToTPLinkErr(err)
		}
	}
	return nil
}

func (b *tplinkONVIFBridge) SetUsers(ctx context.Context, users []tplink.ONVIFUser) error {
	for _, u := range users {
		if err := b.client.SetUser(ctx, u.Username, u.Password, u.UserLevel); err != nil {
			return mapONVIFToTPLinkErr(err)
		}
	}
	return nil
}

func (b *tplinkONVIFBridge) DeleteUsers(ctx context.Context, usernames []string) error {
	for _, name := range usernames {
		if err := b.client.DeleteUsers(ctx, name); err != nil {
			return mapONVIFToTPLinkErr(err)
		}
	}
	return nil
}

func (b *tplinkONVIFBridge) GetHostname(ctx context.Context) (string, error) {
	h, err := b.client.GetHostname(ctx)
	return h, mapONVIFToTPLinkErr(err)
}

func (b *tplinkONVIFBridge) FindRecordings(ctx context.Context, channel int, start, end time.Time) ([]dahua.Recording, error) {
	recs, err := b.client.FindRecordings(ctx, channel, start, end)
	return recs, mapONVIFToTPLinkErr(err)
}

func (b *tplinkONVIFBridge) GetRemoteDevices(ctx context.Context) ([]dahua.RemoteChannel, error) {
	topo, err := b.client.DiscoverTopology(ctx)
	if err != nil {
		return nil, mapONVIFToTPLinkErr(err)
	}
	if len(topo) <= 1 {
		return nil, fmt.Errorf("tplink onvif: single-channel device has no NVR remote channels: %w", tplink.ErrUnsupported)
	}
	out := make([]dahua.RemoteChannel, 0, len(topo))
	for _, ch := range topo {
		name := ch.Name
		if name == "" {
			name = fmt.Sprintf("Channel %d", ch.Channel+1)
		}
		out = append(out, dahua.RemoteChannel{
			Channel: ch.Channel,
			Name:    name,
			Address: b.client.Host(),
			Port:    b.client.Port(),
			Enable:  true,
		})
	}
	return out, nil
}

func (b *tplinkONVIFBridge) GetMaskCapabilities(ctx context.Context, channel int) tplink.ONVIFMaskCapabilities {
	caps := b.client.Media2Caps(ctx)
	out := tplink.ONVIFMaskCapabilities{
		Supported: caps.Supported && caps.Mask,
		MaxMasks:  caps.MaxMasks,
	}
	if out.Supported || (caps.Supported && !caps.MaskKnown) {
		if opts, err := b.client.GetMaskOptions(ctx, channel); err == nil {
			out.Supported = true
			if opts.MaxMasks > 0 {
				out.MaxMasks = opts.MaxMasks
			}
			out.Types = append([]string(nil), opts.Types...)
		}
	}
	return out
}

func (b *tplinkONVIFBridge) ResolveVideoSourceConfigToken(ctx context.Context, channel int) (string, error) {
	ch, err := b.client.ResolveChannel(ctx, channel)
	if err != nil {
		return "", mapONVIFToTPLinkErr(err)
	}
	tok := strings.TrimSpace(ch.VideoSourceConfigToken)
	if tok == "" {
		tok = strings.TrimSpace(ch.VideoSourceToken)
	}
	return tok, nil
}

func (b *tplinkONVIFBridge) GetMasks(ctx context.Context, channel int) ([]tplink.ONVIFMask, error) {
	masks, err := b.client.GetMasks(ctx, channel)
	if err != nil {
		return nil, mapONVIFToTPLinkErr(err)
	}
	out := make([]tplink.ONVIFMask, 0, len(masks))
	for _, m := range masks {
		pts := make([]tplink.ONVIFMaskPoint, 0, len(m.Polygon))
		for _, pt := range m.Polygon {
			pts = append(pts, tplink.ONVIFMaskPoint{X: pt.X, Y: pt.Y})
		}
		out = append(out, tplink.ONVIFMask{
			Token:              m.Token,
			ConfigurationToken: m.ConfigurationToken,
			Polygon:            pts,
			Type:               m.Type,
			Enabled:            m.Enabled,
		})
	}
	return out, nil
}

func tplinkMaskToONVIF(m tplink.ONVIFMask) onvif.Mask {
	pts := make([]onvif.Point, 0, len(m.Polygon))
	for _, pt := range m.Polygon {
		pts = append(pts, onvif.Point{X: pt.X, Y: pt.Y})
	}
	return onvif.Mask{
		Token:              m.Token,
		ConfigurationToken: m.ConfigurationToken,
		Polygon:            pts,
		Type:               m.Type,
		Enabled:            m.Enabled,
	}
}

func (b *tplinkONVIFBridge) CreateMask(ctx context.Context, mask tplink.ONVIFMask) (string, error) {
	tok, err := b.client.CreateMask(ctx, tplinkMaskToONVIF(mask))
	return tok, mapONVIFToTPLinkErr(err)
}

func (b *tplinkONVIFBridge) ModifyMask(ctx context.Context, mask tplink.ONVIFMask) error {
	return mapONVIFToTPLinkErr(b.client.ModifyMask(ctx, tplinkMaskToONVIF(mask)))
}

func (b *tplinkONVIFBridge) DeleteMask(ctx context.Context, token string) error {
	return mapONVIFToTPLinkErr(b.client.DeleteMask(ctx, token))
}
