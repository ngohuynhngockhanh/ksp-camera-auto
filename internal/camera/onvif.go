package camera

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/onvif"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/proxy"
)

// Compile-time OOP interface conformance assertions for core onvifCamera capabilities.
var (
	_ Camera             = (*onvifCamera)(nil)
	_ FPSSettings        = (*onvifCamera)(nil)
	_ DeviceIdentity     = (*onvifCamera)(nil)
	_ PictureSettings    = (*onvifCamera)(nil)
	_ NetworkSettings    = (*onvifCamera)(nil)
	_ Rebooter           = (*onvifCamera)(nil)
	_ DeviceTimeConfig   = (*onvifCamera)(nil)
	_ PTZControl         = (*onvifCamera)(nil)
	_ Recorder           = (*onvifCamera)(nil)
	_ RemoteDeviceLister = (*onvifCamera)(nil)
)

// onvifCamera adapts *onvif.Client (pure-Go generic ONVIF Profile S/T/G) to
// kspcam's vendor-agnostic Camera and capability interfaces.
type onvifCamera struct {
	client  *onvif.Client
	device  config.Device
	timeout time.Duration
}

// openONVIF constructs an *onvifCamera wired to the caller's outbound proxy
// context and device configuration. Wave 2 plugs this into Open() as:
//
//	case config.VendorONVIF:
//	    return openONVIF(ctx, d, timeout)
func openONVIF(ctx context.Context, d config.Device, timeout time.Duration) (*onvifCamera, error) {
	globalCfg := proxy.EffectiveConfig(ctx)
	rd := proxy.NewRouterDialer(globalCfg, d.Proxy, timeout)
	port := d.Port
	if port <= 0 {
		port = onvif.DefaultPort
	}
	cl := onvif.New(d.Host, port, d.Username, d.Password, timeout)
	if d.RTSPPort > 0 && d.RTSPPort <= 65535 {
		cl.SetRTSPPort(d.RTSPPort)
	}
	cl.SetDialContext(rd.DialContext)
	return &onvifCamera{
		client:  cl,
		device:  d,
		timeout: timeout,
	}, nil
}

// Client exposes the underlying *onvif.Client for live RTSP URI queries and
// cross-package reuse.
func (o *onvifCamera) Client() *onvif.Client { return o.client }

// StreamURI returns the sanitized live RTSP URI for (0-based channel, stream).
func (o *onvifCamera) StreamURI(ctx context.Context, channel, stream int) (string, error) {
	ch, err := o.onvifChannel(channel)
	if err != nil {
		return "", err
	}
	u, err := o.client.GetStreamUri(ctx, ch, stream)
	return u, wrapONVIFErr("GetStreamUri", err)
}

// wrapONVIFErr maps internal/onvif sentinel errors onto canonical package
// camera sentinels so the server layer maps them consistently to HTTP 400/403/501.
func wrapONVIFErr(op string, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, ErrInvalidParam) || errors.Is(err, ErrUnsupported) || errors.Is(err, ErrAuthorityDenied) {
		return err
	}
	if errors.Is(err, onvif.ErrAuthorityDenied) {
		return fmt.Errorf("onvif %s: %w: %v", op, ErrAuthorityDenied, err)
	}
	if errors.Is(err, onvif.ErrInvalidParam) {
		return fmt.Errorf("onvif %s: %w: %v", op, ErrInvalidParam, err)
	}
	if errors.Is(err, onvif.ErrUnsupported) {
		return fmt.Errorf("onvif %s: %w: %v", op, ErrUnsupported, err)
	}
	return fmt.Errorf("onvif %s: %w", op, err)
}

func validONVIFIPv4(s string) bool {
	ip := net.ParseIP(strings.TrimSpace(s))
	return ip != nil && ip.To4() != nil
}

func onvifBoolStr(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

func (o *onvifCamera) resolveChannel(channel int) int {
	if channel == 0 && o.device.NVRChannel > 0 && o.device.NVRID == "" {
		return o.device.NVRChannel - 1
	}
	return channel
}

func (o *onvifCamera) onvifChannel(channel int) (int, error) {
	if channel < 0 {
		return 0, fmt.Errorf("onvif: channel %d must be >= 0: %w", channel, ErrInvalidParam)
	}
	return o.resolveChannel(channel), nil
}

func (o *onvifCamera) Close() error {
	return o.client.Close()
}

// GetSerialNumber returns the hardware serial number from Device.GetDeviceInformation,
// falling back to the primary network interface MAC address when firmware omits SerialNumber.
func (o *onvifCamera) GetSerialNumber(ctx context.Context) (string, error) {
	info, err := o.client.GetDeviceInformation(ctx)
	if err != nil {
		return "", wrapONVIFErr("GetDeviceInformation", err)
	}
	if sn := strings.TrimSpace(info.SerialNumber); sn != "" {
		return sn, nil
	}
	if ifaces, ierr := o.client.GetNetworkInterfaces(ctx); ierr == nil {
		for _, nif := range ifaces {
			if mac := strings.TrimSpace(nif.HwAddress); mac != "" {
				return mac, nil
			}
		}
	}
	return "", nil
}

func slotToStreamInfo(ch1 int, slot onvif.StreamSlot, chName string, osdLines []string) StreamInfo {
	brMode := "VBR"
	if slot.ConstantBitRate {
		brMode = "CBR"
	} else if !slot.HasCBRAttr && slot.BitrateKbps > 0 {
		brMode = "VBR"
	}
	return StreamInfo{
		Channel:     ch1,
		Stream:      slot.StreamIndex,
		Width:       slot.Width,
		Height:      slot.Height,
		FPS:         slot.FPS,
		Compression: slot.Encoding,
		Profile:     slot.Profile,
		AudioCodec:  slot.AudioCodec,
		AudioEnable: slot.AudioEnabled,
		GOP:         slot.GOP,
		BitrateKbps: slot.BitrateKbps,
		BitrateMode: brMode,
		Name:        chName,
		OSDLines:    osdLines,
	}
}

// Probe reads back stream settings across discovered ONVIF channels, merging
// PlainText OSD channel labels best-effort.
func (o *onvifCamera) Probe(ctx context.Context) ([]StreamInfo, error) {
	topo, err := o.client.DiscoverTopology(ctx)
	if err != nil {
		return nil, wrapONVIFErr("DiscoverTopology", err)
	}

	// Best-effort single GetOSDs fetch to populate channel names & OSD lines.
	osdByVSC := make(map[string][]string)
	var allPlain []string
	if osds, oerr := o.client.GetOSDs(ctx, ""); oerr == nil {
		for _, osd := range osds {
			if !onvif.IsPlainTextOSD(osd) {
				continue
			}
			txt := strings.TrimSpace(osd.PlainText)
			if txt == "" {
				continue
			}
			allPlain = append(allPlain, txt)
			if osd.VideoSourceToken != "" {
				osdByVSC[osd.VideoSourceToken] = append(osdByVSC[osd.VideoSourceToken], txt)
			}
		}
	}

	targetCh := -1
	if o.device.NVRChannel > 0 && !o.device.IsNVR && o.device.NVRID == "" {
		targetCh = o.device.NVRChannel - 1
	}

	var out []StreamInfo
	for _, ch := range topo {
		if targetCh >= 0 && ch.Channel != targetCh {
			continue
		}
		lines := osdByVSC[ch.VideoSourceConfigToken]
		if len(lines) == 0 && ch.VideoSourceToken != "" {
			lines = osdByVSC[ch.VideoSourceToken]
		}
		if len(lines) == 0 && len(topo) == 1 && len(allPlain) > 0 {
			lines = allPlain
		}
		chName := ""
		if len(lines) > 0 {
			chName = lines[0]
		}
		if chName == "" && ch.Name != "" {
			chName = ch.Name
		}
		if chName == "" && len(topo) > 1 {
			chName = fmt.Sprintf("Channel %02d", ch.Channel+1)
		}
		for _, sl := range ch.Streams {
			if sl.StreamIndex > StreamSub2 {
				continue
			}
			var slLines []string
			if sl.StreamIndex == StreamMain && len(lines) > 0 {
				slLines = append([]string(nil), lines...)
			}
			out = append(out, slotToStreamInfo(ch.Channel+1, sl, chName, slLines))
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("onvif Probe: no streams matched device topology")
	}
	return out, nil
}

// GetFPSCapability queries Media2/Media1 GetVideoEncoderConfigurationOptions
// for the exact per-codec/resolution FPS ceiling, falling back cleanly.
func (o *onvifCamera) GetFPSCapability(ctx context.Context, channel, stream, width, height int, codec string) (FPSCapability, error) {
	ch, err := o.onvifChannel(channel)
	if err != nil {
		return FPSCapability{}, err
	}
	_, slot, err := o.client.ResolveStream(ctx, ch, stream)
	if err != nil {
		return FPSCapability{}, wrapONVIFErr("GetFPSCapability", err)
	}

	opts, optsErr := o.client.GetVideoEncoderConfigurationOptions(ctx, ch, stream)
	if optsErr == nil && opts.MaxFPS > 0 {
		maxFPS := 0
		wantCodec := onvif.NormalizeVideoCodec(codec)
		if wantCodec != "" {
			for _, co := range opts.ByCodec {
				if !strings.EqualFold(onvif.NormalizeVideoCodec(co.Encoding), wantCodec) {
					continue
				}
				if width > 0 && height > 0 && len(co.Resolutions) > 0 {
					matchedRes := false
					for _, r := range co.Resolutions {
						if r.Width == width && r.Height == height {
							matchedRes = true
							break
						}
					}
					if matchedRes && co.MaxFPS > maxFPS {
						maxFPS = co.MaxFPS
						continue
					}
				}
				if maxFPS == 0 && co.MaxFPS > 0 {
					maxFPS = co.MaxFPS
				}
			}
		}
		if maxFPS == 0 {
			maxFPS = opts.MaxFPS
		}
		if maxFPS > 0 {
			resChanged := width > 0 && height > 0 && (width != slot.Width || height != slot.Height)
			if resChanged || maxFPS >= slot.FPS {
				return FPSCapability{
					CurrentFPS: slot.FPS,
					MaxFPS:     maxFPS,
					Source:     "capability",
				}, nil
			}
			return safeFPSCapability(slot.FPS, maxFPS, nil), nil
		}
	}
	return safeFPSCapability(slot.FPS, 0, optsErr), nil
}

// Apply pushes Profile settings to the ONVIF device one step at a time.
func (o *onvifCamera) Apply(ctx context.Context, profile Profile, emit func(StepResult)) []StepResult {
	var steps []StepResult
	add := func(step StepResult) {
		steps = append(steps, step)
		if emit != nil {
			emit(step)
		}
	}

	channels := profile.channelsList()
	if len(channels) == 1 && channels[0] == 0 && o.device.NVRChannel > 0 && !o.device.IsNVR && o.device.NVRID == "" {
		channels = []int{o.device.NVRChannel - 1}
	}

	for _, ch := range channels {
		for _, s := range profile.streams() {
			streamName := fmt.Sprintf("K%d %s", ch+1, streamLabel(s))
			if profile.SetCodec {
				add(o.applyCodec(ctx, ch, s, streamName, profile.Codec, profile.CodecProfile))
			}
			if profile.SetResolution {
				add(o.applyResolution(ctx, ch, s, streamName, profile.Width, profile.Height))
			}
			if profile.SetFPS {
				add(o.applyFPS(ctx, ch, s, streamName, profile.FPS))
			}
			if profile.SetGOP {
				add(o.applyGOP(ctx, ch, s, streamName, profile.GOP))
			}
			if profile.SetBitrate {
				add(o.applyBitrate(ctx, ch, s, streamName, profile.Bitrate, profile.BitrateMode))
			}
			if s == StreamMain && profile.SetSmartCodec {
				add(StepResult{
					Step:   fmt.Sprintf("smart codec %s", streamName),
					OK:     true,
					Detail: "ONVIF chuẩn không có cờ SmartCodec riêng, bỏ qua an toàn",
				})
			}
			if s == StreamMain && profile.SetAudioAAC {
				add(o.applyAudioAAC(ctx, ch, streamName))
			}
		}
		if profile.SetOSD && len(profile.OSDLines) > 0 {
			add(o.applyOSD(ctx, ch, profile.OSDLines))
		}
	}
	return steps
}

func (o *onvifCamera) applyCodec(ctx context.Context, ch, stream int, streamName, codec, prof string) StepResult {
	step := StepResult{Step: fmt.Sprintf("codec %s", streamName)}
	wantNorm := onvif.NormalizeVideoCodec(codec)
	_, before, err := o.client.ResolveStream(ctx, ch, stream)
	if err == nil && strings.EqualFold(onvif.NormalizeVideoCodec(before.Encoding), wantNorm) && (prof == "" || strings.EqualFold(before.Profile, prof)) {
		step.OK = true
		step.Detail = fmt.Sprintf("đã ở %s từ trước, bỏ qua", before.Encoding)
		return step
	}
	upd := onvif.VideoEncoderUpdate{Encoding: &wantNorm}
	if strings.TrimSpace(prof) != "" {
		p := strings.TrimSpace(prof)
		upd.Profile = &p
	}
	if err := o.client.SetVideoEncoderConfiguration(ctx, ch, stream, upd); err != nil {
		step.Err = wrapONVIFErr("SetVideoEncoderConfiguration", err).Error()
		return step
	}
	_, after, err := o.client.ResolveStream(ctx, ch, stream)
	if err != nil {
		step.Err = err.Error()
		return step
	}
	if !strings.EqualFold(onvif.NormalizeVideoCodec(after.Encoding), wantNorm) {
		step.Err = fmt.Sprintf("thiết bị vẫn giữ codec %s", after.Encoding)
		return step
	}
	step.OK = true
	step.Detail = fmt.Sprintf("%s → %s", before.Encoding, after.Encoding)
	return step
}

func (o *onvifCamera) applyResolution(ctx context.Context, ch, stream int, streamName string, w, h int) StepResult {
	step := StepResult{Step: fmt.Sprintf("độ phân giải %s", streamName)}
	_, before, err := o.client.ResolveStream(ctx, ch, stream)
	if err == nil && before.Width == w && before.Height == h {
		step.OK = true
		step.Detail = fmt.Sprintf("đã ở %dx%d từ trước, bỏ qua", w, h)
		return step
	}
	wCopy, hCopy := w, h
	if err := o.client.SetVideoEncoderConfiguration(ctx, ch, stream, onvif.VideoEncoderUpdate{Width: &wCopy, Height: &hCopy}); err != nil {
		step.Err = wrapONVIFErr("SetVideoEncoderConfiguration", err).Error()
		return step
	}
	_, after, err := o.client.ResolveStream(ctx, ch, stream)
	if err != nil {
		step.Err = err.Error()
		return step
	}
	if after.Width != w || after.Height != h {
		step.Err = fmt.Sprintf("thiết bị giữ %dx%d", after.Width, after.Height)
		return step
	}
	step.OK = true
	step.Detail = fmt.Sprintf("%dx%d → %dx%d", before.Width, before.Height, after.Width, after.Height)
	return step
}

func (o *onvifCamera) applyFPS(ctx context.Context, ch, stream int, streamName string, requested int) StepResult {
	step := StepResult{Step: fmt.Sprintf("FPS %s", streamName)}
	if requested <= 0 {
		step.Err = "FPS phải lớn hơn 0"
		return step
	}
	_, before, err := o.client.ResolveStream(ctx, ch, stream)
	if err != nil {
		step.Err = err.Error()
		return step
	}
	target := requested
	if capInfo, cerr := o.GetFPSCapability(ctx, ch, stream, before.Width, before.Height, before.Encoding); cerr == nil && capInfo.Source == "capability" && capInfo.MaxFPS > 0 && target > capInfo.MaxFPS {
		target = capInfo.MaxFPS
	}
	if before.FPS == target {
		step.OK = true
		step.Detail = fmt.Sprintf("đã ở %d fps từ trước, bỏ qua", target)
		return step
	}
	fpsF := float64(target)
	if err := o.client.SetVideoEncoderConfiguration(ctx, ch, stream, onvif.VideoEncoderUpdate{FPS: &fpsF}); err != nil {
		step.Err = wrapONVIFErr("SetVideoEncoderConfiguration", err).Error()
		return step
	}
	_, after, err := o.client.ResolveStream(ctx, ch, stream)
	if err != nil {
		step.Err = err.Error()
		return step
	}
	step.OK = true
	step.Detail = fmt.Sprintf("%d → %d fps", before.FPS, after.FPS)
	return step
}

func (o *onvifCamera) applyGOP(ctx context.Context, ch, stream int, streamName string, gop int) StepResult {
	step := StepResult{Step: fmt.Sprintf("GOP %s", streamName)}
	_, before, err := o.client.ResolveStream(ctx, ch, stream)
	if err == nil && before.GOP == gop {
		step.OK = true
		step.Detail = fmt.Sprintf("đã ở GOP %d từ trước, bỏ qua", gop)
		return step
	}
	gCopy := gop
	if err := o.client.SetVideoEncoderConfiguration(ctx, ch, stream, onvif.VideoEncoderUpdate{GovLength: &gCopy}); err != nil {
		step.Err = wrapONVIFErr("SetVideoEncoderConfiguration", err).Error()
		return step
	}
	_, after, err := o.client.ResolveStream(ctx, ch, stream)
	if err != nil {
		step.Err = err.Error()
		return step
	}
	step.OK = true
	step.Detail = fmt.Sprintf("GOP %d → %d", before.GOP, after.GOP)
	return step
}

func (o *onvifCamera) applyBitrate(ctx context.Context, ch, stream int, streamName string, kbps int, mode string) StepResult {
	step := StepResult{Step: fmt.Sprintf("bitrate %s", streamName)}
	_, before, err := o.client.ResolveStream(ctx, ch, stream)
	curMode := "VBR"
	if before.ConstantBitRate {
		curMode = "CBR"
	}
	if err == nil && before.BitrateKbps == kbps && (mode == "" || strings.EqualFold(curMode, mode)) {
		step.OK = true
		step.Detail = fmt.Sprintf("đã ở %d kbps (%s) từ trước, bỏ qua", kbps, curMode)
		return step
	}
	brCopy := kbps
	upd := onvif.VideoEncoderUpdate{BitrateKbps: &brCopy}
	if strings.TrimSpace(mode) != "" {
		cbr := strings.EqualFold(strings.TrimSpace(mode), "CBR")
		upd.ConstantBR = &cbr
	}
	if err := o.client.SetVideoEncoderConfiguration(ctx, ch, stream, upd); err != nil {
		step.Err = wrapONVIFErr("SetVideoEncoderConfiguration", err).Error()
		return step
	}
	_, after, err := o.client.ResolveStream(ctx, ch, stream)
	if err != nil {
		step.Err = err.Error()
		return step
	}
	afterMode := "VBR"
	if after.ConstantBitRate {
		afterMode = "CBR"
	}
	step.OK = true
	step.Detail = fmt.Sprintf("%d → %d kbps (%s)", before.BitrateKbps, after.BitrateKbps, afterMode)
	return step
}

func (o *onvifCamera) applyAudioAAC(ctx context.Context, ch int, streamName string) StepResult {
	step := StepResult{Step: fmt.Sprintf("audio %s", streamName)}
	cur, err := o.client.GetChannelAudioEncoder(ctx, ch)
	if err != nil {
		if errors.Is(err, onvif.ErrUnsupported) {
			step.OK = true
			step.Detail = "camera không có cấu hình audio encoder ONVIF, bỏ qua"
			return step
		}
		step.Err = wrapONVIFErr("GetChannelAudioEncoder", err).Error()
		return step
	}
	if strings.EqualFold(cur.Encoding, "AAC") {
		step.OK = true
		step.Detail = "đã ở AAC từ trước, bỏ qua"
		return step
	}
	aac := "AAC"
	if err := o.client.SetAudioEncoderConfiguration(ctx, ch, onvif.AudioEncoderUpdate{Encoding: &aac}); err != nil {
		// Many budget ONVIF IPCs only support G.711 (PCMU/PCMA); report cleanly.
		step.Err = wrapONVIFErr("SetAudioEncoderConfiguration", err).Error()
		return step
	}
	step.OK = true
	step.Detail = fmt.Sprintf("%s → AAC", cur.Encoding)
	return step
}

func (o *onvifCamera) applyOSD(ctx context.Context, ch int, lines []string) StepResult {
	step := StepResult{Step: fmt.Sprintf("OSD K%d", ch+1)}
	camName := o.device.ChannelName
	if camName == "" {
		camName = o.device.Name
	}
	expanded := make([]string, 0, len(lines))
	enabled := make([]bool, 0, len(lines))
	for _, l := range lines {
		txt := strings.ReplaceAll(l, "{name}", camName)
		expanded = append(expanded, txt)
		enabled = append(enabled, strings.TrimSpace(txt) != "")
	}
	n, err := o.SetOSDLines(ctx, ch, expanded, enabled)
	if err != nil {
		step.Err = err.Error()
		return step
	}
	step.OK = true
	step.Detail = fmt.Sprintf("đã ghi %d dòng OSD", n)
	return step
}

func (o *onvifCamera) ChangePassword(ctx context.Context, newUser, newPass string) error {
	if newPass == "" {
		return fmt.Errorf("onvif ChangePassword: new credential is required: %w", ErrInvalidParam)
	}
	targetUser := strings.TrimSpace(newUser)
	if targetUser == "" {
		targetUser = o.device.Username
	}
	return wrapONVIFErr("SetUser", o.client.SetUser(ctx, targetUser, newPass, ""))
}

func (o *onvifCamera) Snapshot(ctx context.Context, channel, stream int) ([]byte, error) {
	ch, err := o.onvifChannel(channel)
	if err != nil {
		return nil, err
	}
	data, err := o.client.Snapshot(ctx, ch, stream)
	return data, wrapONVIFErr("Snapshot", err)
}

func (o *onvifCamera) ChannelInfo(ctx context.Context, channel int) (string, []string, []bool, bool, error) {
	ch, err := o.onvifChannel(channel)
	if err != nil {
		return "", nil, nil, false, err
	}
	osds, oerr := o.client.GetChannelOSDs(ctx, ch)
	if oerr != nil {
		if ctx != nil && ctx.Err() != nil {
			return "", nil, nil, false, ctx.Err()
		}
		if errors.Is(oerr, onvif.ErrAuthFailed) || errors.Is(oerr, onvif.ErrAccountLocked) {
			return "", nil, nil, false, wrapONVIFErr("GetChannelOSDs", oerr)
		}
		return fmt.Sprintf("Channel %02d", ch+1), nil, nil, false, nil
	}
	var lines []string
	var enabled []bool
	for _, item := range osds {
		if !onvif.IsPlainTextOSD(item) {
			continue
		}
		lines = append(lines, item.PlainText)
		enabled = append(enabled, strings.TrimSpace(item.PlainText) != "")
	}
	if len(lines) > 0 {
		return lines[0], lines, enabled, true, nil
	}
	// Check if camera supports creating PlainText OSDs via CreateOSD (e.g. HeroSpeed).
	if opts, err := o.client.GetOSDOptions(ctx, ch); err == nil && opts.MaxPlainText > 0 {
		return "", []string{}, []bool{}, true, nil
	}
	return fmt.Sprintf("Channel %02d", ch+1), nil, nil, false, nil
}

func (o *onvifCamera) SetChannelName(ctx context.Context, channel int, name string) error {
	ch, err := o.onvifChannel(channel)
	if err != nil {
		return err
	}
	_, err = o.setPlainTextOSDs(ctx, ch, []string{name}, []bool{true})
	return err
}

func (o *onvifCamera) SetOSDLines(ctx context.Context, channel int, lines []string, enabled []bool) (int, error) {
	ch, err := o.onvifChannel(channel)
	if err != nil {
		return 0, err
	}
	if len(lines) == 0 {
		return 0, nil
	}
	return o.setPlainTextOSDs(ctx, ch, lines, enabled)
}

// setPlainTextOSDs updates existing PlainText OSDs via SetOSD and creates new
// ones via CreateOSD up to the device's MaxPlainText capacity, leaving any
// DateAndTime OSD completely untouched.
func (o *onvifCamera) setPlainTextOSDs(ctx context.Context, ch int, lines []string, enabled []bool) (int, error) {
	topoCh, err := o.client.ResolveChannel(ctx, ch)
	if err != nil {
		return 0, wrapONVIFErr("ResolveChannel", err)
	}
	osds, err := o.client.GetChannelOSDs(ctx, ch)
	if err != nil && !errors.Is(err, onvif.ErrUnsupported) {
		return 0, wrapONVIFErr("GetChannelOSDs", err)
	}
	var existing []onvif.OSD
	for _, item := range osds {
		if onvif.IsPlainTextOSD(item) {
			existing = append(existing, item)
		}
	}

	maxSlots := len(existing)
	if opts, oerr := o.client.GetOSDOptions(ctx, ch); oerr == nil && opts.MaxPlainText > maxSlots {
		maxSlots = opts.MaxPlainText
	}
	if maxSlots == 0 {
		maxSlots = 1
	}
	if maxSlots > 4 {
		maxSlots = 4
	}

	vscTok := topoCh.VideoSourceConfigToken
	if vscTok == "" {
		vscTok = topoCh.VideoSourceToken
	}

	applied := 0
	for i := 0; i < len(lines) && i < maxSlots; i++ {
		txt := strings.TrimSpace(lines[i])
		en := txt != ""
		if i < len(enabled) {
			en = enabled[i]
		}
		if !en {
			txt = ""
		}

		if i < len(existing) {
			next := existing[i]
			next.TextType = "Plain"
			next.PlainText = txt
			if next.VideoSourceToken == "" {
				next.VideoSourceToken = vscTok
			}
			if err := o.client.SetOSD(ctx, next); err != nil {
				return applied, wrapONVIFErr("SetOSD", err)
			}
			applied++
			continue
		}

		if txt == "" {
			continue
		}
		// Create new PlainText OSD positioned cleanly along lower-left stack.
		yPos := -0.75 + float64(i)*0.15
		if yPos > 0.9 {
			yPos = 0.9
		}
		newOSD := onvif.OSD{
			VideoSourceToken: vscTok,
			Type:             "Text",
			TextType:         "Plain",
			PlainText:        txt,
			PositionType:     "Custom",
			PosX:             -0.9,
			PosY:             math.Round(yPos*100) / 100,
		}
		if _, err := o.client.CreateOSD(ctx, newOSD); err != nil {
			return applied, wrapONVIFErr("CreateOSD", err)
		}
		applied++
	}
	return applied, nil
}

func (o *onvifCamera) Reboot(ctx context.Context) error {
	_, err := o.client.SystemReboot(ctx)
	return wrapONVIFErr("SystemReboot", err)
}

// GetRemoteDevices enumerates all discovered ONVIF channels (multi-channel NVRs
// or standalone single-channel IPCs) with OSD channel titles merged best-effort.
func (o *onvifCamera) GetRemoteDevices(ctx context.Context) ([]dahua.RemoteChannel, error) {
	topo, err := o.client.DiscoverTopology(ctx)
	if err != nil {
		return nil, wrapONVIFErr("DiscoverTopology", err)
	}
	osdNames := make(map[string]string)
	if osds, oerr := o.client.GetOSDs(ctx, ""); oerr == nil {
		for _, osd := range osds {
			if onvif.IsPlainTextOSD(osd) && strings.TrimSpace(osd.PlainText) != "" {
				if _, exists := osdNames[osd.VideoSourceToken]; !exists {
					osdNames[osd.VideoSourceToken] = strings.TrimSpace(osd.PlainText)
				}
			}
		}
	}

	out := make([]dahua.RemoteChannel, 0, len(topo))
	for _, ch := range topo {
		name := osdNames[ch.VideoSourceConfigToken]
		if name == "" {
			name = osdNames[ch.VideoSourceToken]
		}
		if name == "" {
			name = ch.Name
		}
		if name == "" {
			name = fmt.Sprintf("Channel %02d", ch.Channel+1)
		}
		out = append(out, dahua.RemoteChannel{
			Channel: ch.Channel,
			Name:    name,
			Address: o.device.Host,
			Port:    o.client.Port(),
			Enable:  true,
		})
	}
	return out, nil
}

// ============================================================================
// Recorder (ONVIF Profile G: Recording / Search / Replay)
// ============================================================================

func (o *onvifCamera) FindRecordings(ctx context.Context, channel int, start, end time.Time) ([]dahua.Recording, error) {
	ch, err := o.onvifChannel(channel)
	if err != nil {
		return nil, err
	}
	recs, err := o.client.FindRecordings(ctx, ch, start, end)
	return recs, wrapONVIFErr("FindRecordings", err)
}

func (o *onvifCamera) StreamPlayback(ctx context.Context, w io.Writer, channel int, start, end time.Time) error {
	ch, err := o.onvifChannel(channel)
	if err != nil {
		return err
	}
	return wrapONVIFErr("StreamPlayback", o.client.StreamPlayback(ctx, w, ch, start, end))
}

func (o *onvifCamera) StreamPlaybackFast(ctx context.Context, w io.Writer, channel int, start, end time.Time) error {
	ch, err := o.onvifChannel(channel)
	if err != nil {
		return err
	}
	return wrapONVIFErr("StreamPlaybackFast", o.client.StreamPlaybackFast(ctx, w, ch, start, end))
}

func (o *onvifCamera) StreamNative(ctx context.Context, w io.Writer, channel int, start, end time.Time) error {
	ch, err := o.onvifChannel(channel)
	if err != nil {
		return err
	}
	return wrapONVIFErr("StreamNative", o.client.StreamNative(ctx, w, ch, start, end))
}

// ============================================================================
// PictureSettings (ONVIF Imaging with 0..255 <-> 0..100 Auto-Scaling)
// ============================================================================

func onvifIRCutToDayNightCode(mode string) int {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "on", "day", "color", "0":
		return 0
	case "off", "night", "bw", "blackwhite", "2":
		return 2
	default:
		return 1 // AUTO
	}
}

func onvifDayNightCodeToIRCut(v any) (string, bool) {
	if s, ok := v.(string); ok {
		switch strings.ToUpper(strings.TrimSpace(s)) {
		case "ON", "DAY", "COLOR", "0":
			return "ON", true
		case "AUTO", "1":
			return "AUTO", true
		case "OFF", "NIGHT", "BW", "2":
			return "OFF", true
		}
	}
	if n, ok := toIntClamped(v, 0, 2); ok {
		switch n {
		case 0:
			return "ON", true
		case 2:
			return "OFF", true
		default:
			return "AUTO", true
		}
	}
	return "", false
}

func onvifWBModeToCode(mode string) int {
	if strings.EqualFold(strings.TrimSpace(mode), "MANUAL") {
		return 0
	}
	return 13 // AUTO
}

func onvifWBCodeToMode(v any) (string, bool) {
	if s, ok := v.(string); ok {
		switch strings.ToLower(strings.TrimSpace(s)) {
		case "manual", "mwb", "0":
			return "MANUAL", true
		case "auto", "awb", "13", "1":
			return "AUTO", true
		}
	}
	if n, ok := toIntClamped(v, 0, 16); ok {
		if n == 0 {
			return "MANUAL", true
		}
		return "AUTO", true
	}
	return "", false
}

func (o *onvifCamera) GetPicture(ctx context.Context, channel int) (map[string]any, map[string]any, error) {
	ch, err := o.onvifChannel(channel)
	if err != nil {
		return nil, nil, err
	}
	img, err := o.client.GetImagingSettings(ctx, ch)
	if err != nil {
		return nil, nil, wrapONVIFErr("GetImagingSettings", err)
	}
	opts, _ := o.client.GetImagingOptions(ctx, ch)

	color := map[string]any{}
	if img.HasBrightness {
		color["Brightness"] = onvif.ScaleNativeToPercent(img.Brightness, opts.Brightness)
	}
	if img.HasContrast {
		color["Contrast"] = onvif.ScaleNativeToPercent(img.Contrast, opts.Contrast)
	}
	if img.HasColorSaturation {
		color["Saturation"] = onvif.ScaleNativeToPercent(img.ColorSaturation, opts.ColorSaturation)
	}
	if img.HasSharpness {
		color["Sharpness"] = onvif.ScaleNativeToPercent(img.Sharpness, opts.Sharpness)
	}

	options := map[string]any{}
	if img.IrCutFilter != "" {
		options["DayNightColor"] = onvifIRCutToDayNightCode(img.IrCutFilter)
	}
	if img.WideDynamicRange != nil {
		wdrEn := 0
		if strings.EqualFold(img.WideDynamicRange.Mode, "ON") {
			wdrEn = 1
		}
		options["WDREnable"] = wdrEn
		options["WDRLevel"] = onvif.ScaleNativeToPercent(img.WideDynamicRange.Level, opts.WDRLevel)
	}
	if img.BacklightCompensation != nil {
		blc := 0
		if strings.EqualFold(img.BacklightCompensation.Mode, "ON") {
			blc = 1
		}
		options["BacklightMode"] = blc
		options["BacklightLevel"] = onvif.ScaleNativeToPercent(img.BacklightCompensation.Level, opts.BacklightLevel)
	}
	if img.WhiteBalance != nil {
		options["WhiteBalance"] = onvifWBModeToCode(img.WhiteBalance.Mode)
		options["WhiteBalanceRed"] = onvif.ScaleNativeToPercent(img.WhiteBalance.CrGain, opts.WhiteBalanceCrGain)
		options["WhiteBalanceBlue"] = onvif.ScaleNativeToPercent(img.WhiteBalance.CbGain, opts.WhiteBalanceCbGain)
	}
	if img.Focus != nil && img.Focus.AutoFocusMode != "" {
		options["AutoFocusMode"] = img.Focus.AutoFocusMode
	}
	if img.Exposure != nil && img.Exposure.Mode != "" {
		options["ExposureMode"] = img.Exposure.Mode
	}
	return color, options, nil
}

func (o *onvifCamera) SetPicture(ctx context.Context, channel int, colorChanges, optionsChanges map[string]any) (map[string]any, map[string]any, error) {
	ch, err := o.onvifChannel(channel)
	if err != nil {
		return nil, nil, err
	}
	opts, _ := o.client.GetImagingOptions(ctx, ch)

	var upd onvif.ImagingUpdate
	if colorChanges != nil {
		if v, ok := colorChanges["Brightness"]; ok {
			if n, valid := toIntClamped(v, 0, 100); valid {
				f := onvif.ScalePercentToNative(n, opts.Brightness)
				upd.Brightness = &f
			}
		}
		if v, ok := colorChanges["Contrast"]; ok {
			if n, valid := toIntClamped(v, 0, 100); valid {
				f := onvif.ScalePercentToNative(n, opts.Contrast)
				upd.Contrast = &f
			}
		}
		if v, ok := colorChanges["Saturation"]; ok {
			if n, valid := toIntClamped(v, 0, 100); valid {
				f := onvif.ScalePercentToNative(n, opts.ColorSaturation)
				upd.ColorSaturation = &f
			}
		}
		if v, ok := colorChanges["Sharpness"]; ok {
			if n, valid := toIntClamped(v, 0, 100); valid {
				f := onvif.ScalePercentToNative(n, opts.Sharpness)
				upd.Sharpness = &f
			}
		}
	}
	if optionsChanges != nil {
		if v, ok := optionsChanges["DayNightColor"]; ok {
			if mode, valid := onvifDayNightCodeToIRCut(v); valid {
				upd.IrCutFilter = &mode
			}
		}
		if v, ok := optionsChanges["WDREnable"]; ok {
			if code, valid := parseWDREnableCode(v); valid {
				m := "OFF"
				if code > 0 {
					m = "ON"
				}
				upd.WDRMode = &m
			}
		}
		if v, ok := optionsChanges["WDRLevel"]; ok {
			if n, valid := toIntClamped(v, 0, 100); valid {
				f := onvif.ScalePercentToNative(n, opts.WDRLevel)
				upd.WDRLevel = &f
			}
		}
		if v, ok := optionsChanges["BacklightMode"]; ok {
			if code, valid := parseBacklightModeCode(v); valid {
				m := "OFF"
				if code > 0 {
					m = "ON"
				}
				upd.BacklightMode = &m
			}
		}
		if v, ok := optionsChanges["BacklightLevel"]; ok {
			if n, valid := toIntClamped(v, 0, 100); valid {
				f := onvif.ScalePercentToNative(n, opts.BacklightLevel)
				upd.BacklightLevel = &f
			}
		}
		if v, ok := optionsChanges["WhiteBalance"]; ok {
			if mode, valid := onvifWBCodeToMode(v); valid {
				upd.WhiteBalanceMode = &mode
			}
		}
		if v, ok := optionsChanges["WhiteBalanceRed"]; ok {
			if n, valid := toIntClamped(v, 0, 100); valid {
				f := onvif.ScalePercentToNative(n, opts.WhiteBalanceCrGain)
				upd.WhiteBalanceCrGain = &f
			}
		}
		if v, ok := optionsChanges["WhiteBalanceBlue"]; ok {
			if n, valid := toIntClamped(v, 0, 100); valid {
				f := onvif.ScalePercentToNative(n, opts.WhiteBalanceCbGain)
				upd.WhiteBalanceCbGain = &f
			}
		}
		if v, ok := optionsChanges["AutoFocusMode"]; ok {
			if s, okStr := v.(string); okStr && strings.TrimSpace(s) != "" {
				m := strings.ToUpper(strings.TrimSpace(s))
				upd.AutoFocusMode = &m
			}
		}
		if v, ok := optionsChanges["ExposureMode"]; ok {
			if s, okStr := v.(string); okStr && strings.TrimSpace(s) != "" {
				m := strings.ToUpper(strings.TrimSpace(s))
				upd.ExposureMode = &m
			}
		}
	}

	if err := o.client.SetImagingSettings(ctx, ch, upd); err != nil {
		return nil, nil, wrapONVIFErr("SetImagingSettings", err)
	}
	return o.GetPicture(ctx, channel)
}

func (o *onvifCamera) GetPictureCaps(ctx context.Context, channel int) (map[string]any, error) {
	ch, err := o.onvifChannel(channel)
	if err != nil {
		return nil, err
	}
	opts, err := o.client.GetImagingOptions(ctx, ch)
	if err != nil {
		return nil, wrapONVIFErr("GetImagingOptions", err)
	}
	caps := map[string]any{
		"colorMax":        100,
		"sharpnessMax":    100,
		"SetColor":        onvifBoolStr(opts.Brightness != nil || opts.Contrast != nil || opts.ColorSaturation != nil),
		"Sharpness":       onvifBoolStr(opts.Sharpness != nil),
		"Hue":             "false",
		"Flip":            "false",
		"Mirror":          "false",
		"Rotate90":        "false",
		"DayNightColor":   onvifBoolStr(len(opts.IrCutFilterModes) > 0),
		"WDREnable":       onvifBoolStr(len(opts.WDRModes) > 0),
		"BacklightMode":   onvifBoolStr(len(opts.BacklightModes) > 0),
		"HLC":             "false",
		"SmartIR":         "false",
		"AntiFlicker":     "false",
		"WhiteBalance":    onvifBoolStr(len(opts.WhiteBalanceModes) > 0),
		"NoiseReduceMode": "false",
		"Defog":           "false",
		"ExposureMode":    onvifBoolStr(len(opts.ExposureModes) > 0),
		"AutoFocus":       onvifBoolStr(len(opts.AutoFocusModes) > 0),
		"NightOptions":    "false",
	}
	if opts.Brightness != nil && opts.Brightness.Max > 0 {
		caps["nativeColorMax"] = int(math.Round(opts.Brightness.Max))
	}
	return caps, nil
}

// ============================================================================
// NetworkSettings (Device.GetNetworkInterfaces / DNS / DefaultGateway)
// ============================================================================

func (o *onvifCamera) GetNetworkConfig(ctx context.Context) (dahua.NetworkConfig, error) {
	ifaces, err := o.client.GetNetworkInterfaces(ctx)
	if err != nil {
		return dahua.NetworkConfig{}, wrapONVIFErr("GetNetworkInterfaces", err)
	}
	var dnsServers []string
	if dnsInfo, derr := o.client.GetDNS(ctx); derr == nil {
		dnsServers = append(dnsServers, dnsInfo.Servers...)
	}
	gw := ""
	if gws, gerr := o.client.GetDefaultGateway(ctx); gerr == nil && len(gws) > 0 {
		gw = gws[0]
	}
	out := dahua.NetworkConfig{
		Interfaces: make(map[string]map[string]any, len(ifaces)),
	}
	for i, nif := range ifaces {
		id := strings.TrimSpace(nif.Token)
		if id == "" {
			id = strings.TrimSpace(nif.Name)
		}
		if id == "" {
			id = fmt.Sprintf("eth%d", i)
		}
		if i == 0 {
			out.DefaultInterface = id
		}
		out.Interfaces[id] = map[string]any{
			"DhcpEnable":      nif.DHCP,
			"IPAddress":       nif.Address,
			"SubnetMask":      nif.SubnetMask,
			"DefaultGateway":  gw,
			"DnsServers":      append([]string(nil), dnsServers...),
			"MTU":             nif.MTU,
			"PhysicalAddress": nif.HwAddress,
		}
	}
	return out, nil
}

func (o *onvifCamera) SetStaticIP(ctx context.Context, iface string, dhcpEnable bool, ip, mask, gateway string, dns []string) error {
	ip = strings.TrimSpace(ip)
	mask = strings.TrimSpace(mask)
	gateway = strings.TrimSpace(gateway)

	if !dhcpEnable {
		if !validONVIFIPv4(ip) {
			return fmt.Errorf("onvif SetStaticIP: invalid IPv4 address %q: %w", ip, ErrInvalidParam)
		}
		if !validONVIFIPv4(mask) {
			return fmt.Errorf("onvif SetStaticIP: invalid IPv4 subnet mask %q: %w", mask, ErrInvalidParam)
		}
		if gateway != "" && !validONVIFIPv4(gateway) {
			return fmt.Errorf("onvif SetStaticIP: invalid IPv4 gateway %q: %w", gateway, ErrInvalidParam)
		}
	}
	cleanDNS := make([]string, 0, len(dns))
	for _, d := range dns {
		d = strings.TrimSpace(d)
		if d == "" {
			continue
		}
		if !validONVIFIPv4(d) {
			return fmt.Errorf("onvif SetStaticIP: invalid IPv4 DNS %q: %w", d, ErrInvalidParam)
		}
		cleanDNS = append(cleanDNS, d)
	}

	dhcp := dhcpEnable
	upd := onvif.NetworkInterfaceUpdate{
		Token: strings.TrimSpace(iface),
		DHCP:  &dhcp,
	}
	if !dhcpEnable {
		upd.Address = ip
		upd.SubnetMask = mask
	}
	if _, err := o.client.SetNetworkInterfaces(ctx, upd); err != nil {
		return wrapONVIFErr("SetNetworkInterfaces", err)
	}
	if !dhcpEnable && gateway != "" {
		if err := o.client.SetDefaultGateway(ctx, gateway); err != nil {
			return wrapONVIFErr("SetDefaultGateway", err)
		}
	}
	if len(cleanDNS) > 0 {
		if err := o.client.SetDNS(ctx, cleanDNS); err != nil {
			return wrapONVIFErr("SetDNS", err)
		}
	} else if dhcpEnable {
		if err := o.client.SetDNS(ctx, nil); err != nil {
			return wrapONVIFErr("SetDNS", err)
		}
	}
	return nil
}

func (o *onvifCamera) GetWiFiConfig(_ context.Context) (map[string]map[string]any, error) {
	return nil, fmt.Errorf("onvif: Wi-Fi management is not supported over generic ONVIF: %w", ErrUnsupported)
}

func (o *onvifCamera) SetWiFiConfig(_ context.Context, _, _, _, _ string) error {
	return fmt.Errorf("onvif: Wi-Fi management is not supported over generic ONVIF: %w", ErrUnsupported)
}

func (o *onvifCamera) ScanWiFi(_ context.Context) ([]dahua.WiFiAP, error) {
	return nil, fmt.Errorf("onvif: Wi-Fi scan is not supported over generic ONVIF: %w", ErrUnsupported)
}

// ============================================================================
// DeviceTimeConfig (Device.GetSystemDateAndTime / SetSystemDateAndTime / NTP)
// ============================================================================

func formatONVIFGMTOffset(offsetMin int) string {
	sign := "+"
	absMin := offsetMin
	if absMin < 0 {
		sign = "-"
		absMin = -absMin
	}
	return fmt.Sprintf("GMT%s%02d:%02d", sign, absMin/60, absMin%60)
}

func formatONVIFPOSIXTZ(offsetHours int, dst bool, begin, end *DSTTimePointInfo) string {
	sign := "-"
	absH := offsetHours
	if absH < 0 {
		sign = "+"
		absH = -absH
	} else if absH == 0 {
		sign = ""
	}
	base := fmt.Sprintf("STD%s%d", sign, absH)
	if !dst {
		return base
	}
	bStr := formatONVIFPOSIXDSTPoint(begin, 3, 2, 0, 2, 0)
	eStr := formatONVIFPOSIXDSTPoint(end, 11, 1, 0, 2, 0)
	return fmt.Sprintf("%sDST,%s,%s", base, bStr, eStr)
}

func formatONVIFPOSIXDSTPoint(p *DSTTimePointInfo, defMonth1, defWeek, defDay, defHour, defMin int) string {
	m, w, d, hr, mn := defMonth1, defWeek, defDay, defHour, defMin
	if p != nil {
		m = clampIntRange(p.Month+1, 1, 12)
		w = clampIntRange(p.WeekNo, 1, 5)
		d = clampIntRange(p.WeekDate, 0, 6)
		hr = clampIntRange(p.Hour, 0, 23)
		mn = clampIntRange(p.Minute, 0, 59)
	}
	if mn > 0 {
		return fmt.Sprintf("M%d.%d.%d/%d:%02d", m, w, d, hr, mn)
	}
	return fmt.Sprintf("M%d.%d.%d/%d", m, w, d, hr)
}

func parseONVIFTimezoneOffsetMin(raw string) (int, bool) {
	return parseTVTTimezoneOffsetMin(raw)
}

func (o *onvifCamera) GetTimeConfig(ctx context.Context) (dahua.TimeConfig, error) {
	dt, err := o.client.GetSystemDateAndTime(ctx)
	if err != nil {
		return dahua.TimeConfig{}, wrapONVIFErr("GetSystemDateAndTime", err)
	}
	offMin := dt.OffsetMinutes
	if offMin == 0 && dt.POSIXTZ != "" {
		if parsed, ok := parseONVIFTimezoneOffsetMin(dt.POSIXTZ); ok {
			offMin = parsed
		}
	}
	curTime := ""
	if !dt.LocalTime.IsZero() {
		curTime = dt.LocalTime.Format("2006-01-02 15:04:05")
	} else if !dt.UTCTime.IsZero() {
		curTime = dt.UTCTime.Format("2006-01-02 15:04:05")
	}
	ntpAddr := ""
	ntpPort := 0
	if ntpInfo, nerr := o.client.GetNTP(ctx); nerr == nil && len(ntpInfo.Servers) > 0 {
		ntpAddr = ntpInfo.Servers[0]
		ntpPort = 123
	}
	tzDesc := dt.POSIXTZ
	if tzDesc == "" {
		tzDesc = formatONVIFGMTOffset(offMin)
	}
	bias := 0
	if dt.DaylightSavings {
		bias = 60
	}
	beg, end := parsePOSIXDSTRule(dt.POSIXTZ)
	return dahua.TimeConfig{
		CurrentTime:  curTime,
		NTPEnable:    strings.EqualFold(dt.DateTimeType, "NTP"),
		NTPAddress:   ntpAddr,
		NTPPort:      ntpPort,
		TimeZone:     offMin / 60,
		TimeZoneDesc: tzDesc,
		ZoneAndDST: &dahua.ZoneAndDST{
			TimeZoneIndex: offMin / 60,
			DSTEnable:     dt.DaylightSavings,
			DSTBiasMin:    bias,
			DSTStart:      infoDSTPointToDahua(beg),
			DSTEnd:        infoDSTPointToDahua(end),
		},
	}, nil
}

func (o *onvifCamera) SetTimeConfig(ctx context.Context, cfg dahua.TimeConfig) error {
	var parsedTime time.Time
	hasTime := false
	if raw := strings.TrimSpace(cfg.CurrentTime); raw != "" {
		pt, err := parseDeviceDateTime(raw)
		if err != nil {
			return fmt.Errorf("onvif SetTimeConfig: %v: %w", err, ErrInvalidParam)
		}
		parsedTime = pt
		hasTime = true
	}

	if cfg.NTPEnable && strings.TrimSpace(cfg.NTPAddress) != "" {
		if err := o.client.SetNTP(ctx, []string{strings.TrimSpace(cfg.NTPAddress)}); err != nil {
			return wrapONVIFErr("SetNTP", err)
		}
	}

	dtType := "Manual"
	if cfg.NTPEnable {
		dtType = "NTP"
	}
	upd := onvif.SystemDateTimeUpdate{
		DateTimeType: dtType,
	}
	if cfg.ZoneAndDST != nil {
		dst := cfg.ZoneAndDST.DSTEnable
		upd.DaylightSavings = &dst
	}
	if strings.TrimSpace(cfg.TimeZoneDesc) != "" {
		desc := strings.TrimSpace(cfg.TimeZoneDesc)
		if strings.Contains(desc, ",") || (!strings.HasPrefix(strings.ToUpper(desc), "GMT") && !strings.HasPrefix(strings.ToUpper(desc), "UTC")) {
			upd.POSIXTZ = &desc
		} else if offMin, ok := parseONVIFTimezoneOffsetMin(desc); ok {
			dst := cfg.ZoneAndDST != nil && cfg.ZoneAndDST.DSTEnable
			tz := formatONVIFPOSIXTZ(offMin/60, dst, nil, nil)
			upd.POSIXTZ = &tz
		}
	} else if cfg.TimeZone >= -12 && cfg.TimeZone <= 14 && cfg.TimeZone != 0 {
		dst := cfg.ZoneAndDST != nil && cfg.ZoneAndDST.DSTEnable
		tz := formatONVIFPOSIXTZ(cfg.TimeZone, dst, nil, nil)
		upd.POSIXTZ = &tz
	}
	if hasTime {
		utc := parsedTime.UTC()
		upd.UTCDateTime = &utc
	}
	return wrapONVIFErr("SetSystemDateAndTime", o.client.SetSystemDateAndTime(ctx, upd))
}

// ============================================================================
// PTZControl (Gated on ONVIF PTZ Service)
// ============================================================================

func (o *onvifCamera) PTZMove(ctx context.Context, channel int, code string, speed int, start bool) error {
	ch, err := o.onvifChannel(channel)
	if err != nil {
		return err
	}
	base := strings.TrimSpace(code)
	presetArg := ""
	if idx := strings.IndexByte(base, ':'); idx >= 0 {
		presetArg = strings.TrimSpace(base[idx+1:])
		base = strings.TrimSpace(base[:idx])
	}
	lower := strings.ToLower(base)

	// One-shot preset commands (1..255).
	switch lower {
	case "gotopreset", "callpreset", "setpreset", "clearpreset", "deletepreset", "removepreset":
		if !start {
			return nil
		}
		presetIdx := speed
		if presetArg != "" {
			n, perr := strconv.Atoi(presetArg)
			if perr != nil {
				return fmt.Errorf("onvif PTZMove: invalid preset index %q: %w", presetArg, ErrInvalidParam)
			}
			presetIdx = n
		}
		if presetIdx < 1 || presetIdx > 255 {
			return fmt.Errorf("onvif PTZMove: preset index %d out of range [1..255]: %w", presetIdx, ErrInvalidParam)
		}
		tok := strconv.Itoa(presetIdx)
		switch lower {
		case "gotopreset", "callpreset":
			return wrapONVIFErr("GotoPTZPreset", o.client.GotoPTZPreset(ctx, ch, tok))
		case "setpreset":
			_, oerr := o.client.SetPTZPreset(ctx, ch, tok, fmt.Sprintf("Preset %d", presetIdx))
			return wrapONVIFErr("SetPTZPreset", oerr)
		default:
			return wrapONVIFErr("RemovePTZPreset", o.client.RemovePTZPreset(ctx, ch, tok))
		}
	}

	if !start || lower == "stop" || lower == "stopaction" {
		return wrapONVIFErr("PTZStop", o.client.PTZStop(ctx, ch))
	}

	if speed <= 0 {
		speed = 4
	}
	if speed > 8 {
		speed = 8
	}
	vel := float64(speed) / 8.0

	var pan, tilt, zoom float64
	switch lower {
	case "up":
		tilt = vel
	case "down":
		tilt = -vel
	case "left":
		pan = -vel
	case "right":
		pan = vel
	case "leftup":
		pan, tilt = -vel, vel
	case "rightup":
		pan, tilt = vel, vel
	case "leftdown":
		pan, tilt = -vel, -vel
	case "rightdown":
		pan, tilt = vel, -vel
	case "zoomtele", "zoomin":
		zoom = vel
	case "zoomwide", "zoomout":
		zoom = -vel
	case "focusnear", "near", "focusfar", "far", "irislarge", "irisopen", "irissmall", "irisclose":
		return fmt.Errorf("onvif PTZMove %q unsupported via generic ONVIF PTZ: %w", code, ErrUnsupported)
	default:
		return fmt.Errorf("onvif PTZMove: unknown PTZ code %q: %w", code, ErrInvalidParam)
	}
	return wrapONVIFErr("PTZContinuousMove", o.client.PTZContinuousMove(ctx, ch, pan, tilt, zoom))
}
