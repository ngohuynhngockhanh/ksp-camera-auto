package camera

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/proxy"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/tiandy"
)

// Compile-time OOP interface conformance assertions for all 12 core interfaces
// on *tiandyAdapter.
var (
	_ Camera             = (*tiandyAdapter)(nil)
	_ FPSSettings        = (*tiandyAdapter)(nil)
	_ DeviceIdentity     = (*tiandyAdapter)(nil)
	_ PictureSettings    = (*tiandyAdapter)(nil)
	_ NetworkSettings    = (*tiandyAdapter)(nil)
	_ Rebooter           = (*tiandyAdapter)(nil)
	_ AutoRebootConfig   = (*tiandyAdapter)(nil)
	_ DeviceTimeConfig   = (*tiandyAdapter)(nil)
	_ PTZControl         = (*tiandyAdapter)(nil)
	_ StorageManager     = (*tiandyAdapter)(nil)
	_ RemoteDeviceLister = (*tiandyAdapter)(nil)
	_ Recorder           = (*tiandyAdapter)(nil)
)

// tiandyAdapter adapts *tiandy.Client (100% pure-Go dual-auth HTTP :80/:8081
// Digest MD5 + SessionCheck/Logon + ONVIF + native HTTP JPEG snapshot + RTSP)
// to kspcam's vendor-agnostic Camera and 34+ capability interfaces.
//
// Named tiandyAdapter during Wave 1 isolation so the legacy inline tiandyCamera
// stub in camera.go continues compiling untouched; Wave 2 replaces the stub and
// wires `case config.VendorTiandy: return openTiandyAdapter(ctx, d, timeout)`.
type tiandyAdapter struct {
	client  *tiandy.Client
	device  config.Device
	timeout time.Duration
}

// openTiandyAdapter constructs a *tiandyAdapter wired to the caller's outbound
// proxy configuration.
func openTiandyAdapter(ctx context.Context, d config.Device, timeout time.Duration) (Camera, error) {
	globalCfg := proxy.EffectiveConfig(ctx)
	rd := proxy.NewRouterDialer(globalCfg, d.Proxy, timeout)
	cl := tiandy.NewWithPort(d.Host, d.Port, d.Username, d.Password, timeout)
	if d.RTSPPort > 0 && d.RTSPPort <= 65535 {
		cl.SetRTSPPort(d.RTSPPort)
	}
	if d.IsNVR || (d.NVRChannel > 0 && d.NVRID == "") {
		cl.SetNVRHint(true)
	}
	cl.SetDialContext(rd.DialContext)
	return &tiandyAdapter{
		client:  cl,
		device:  d,
		timeout: timeout,
	}, nil
}

// wrapTiandyErr maps internal/tiandy sentinel errors onto canonical package
// camera errors so the server layer returns consistent HTTP 400 / 403 / 501.
func wrapTiandyErr(op string, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, ErrInvalidParam) || errors.Is(err, ErrUnsupported) || errors.Is(err, ErrAuthorityDenied) {
		return err
	}
	if errors.Is(err, tiandy.ErrAuthorityDenied) {
		return fmt.Errorf("tiandy %s: %w: %v", op, ErrAuthorityDenied, err)
	}
	if errors.Is(err, tiandy.ErrInvalidParam) {
		return fmt.Errorf("tiandy %s: %w: %v", op, ErrInvalidParam, err)
	}
	if errors.Is(err, tiandy.ErrUnsupported) {
		return fmt.Errorf("tiandy %s: %w: %v", op, ErrUnsupported, err)
	}
	return fmt.Errorf("tiandy %s: %w", op, err)
}

func validTiandyIPv4(s string) bool {
	ip := net.ParseIP(strings.TrimSpace(s))
	return ip != nil && ip.To4() != nil
}

func (t *tiandyAdapter) resolveChannel0(channel int) (int, error) {
	if channel < 0 {
		return 0, fmt.Errorf("channel %d must be >= 0: %w", channel, ErrInvalidParam)
	}
	if channel == 0 && t.device.NVRChannel > 0 && t.device.NVRID == "" {
		return t.device.NVRChannel - 1, nil
	}
	return channel, nil
}

func (t *tiandyAdapter) channel1(channel int) (int, error) {
	ch0, err := t.resolveChannel0(channel)
	if err != nil {
		return 0, err
	}
	return ch0 + 1, nil
}

func (t *tiandyAdapter) Close() error {
	return t.client.Close()
}

// ============================================================================
// DeviceIdentity
// ============================================================================

func (t *tiandyAdapter) GetSerialNumber(ctx context.Context) (string, error) {
	sn, err := t.client.GetSerialNumber(ctx)
	return sn, wrapTiandyErr("GetSerialNumber", err)
}

// ============================================================================
// Camera (Probe, Apply, ChangePassword, Snapshot, ChannelInfo, OSD)
// ============================================================================

func normalizeTiandyCodec(codec string) string {
	switch strings.ToUpper(strings.TrimSpace(codec)) {
	case "H.265", "H265", "HEVC", "S+265":
		return "H.265"
	case "H.264", "H264", "H.264H", "H.264B", "AVC":
		return "H.264"
	case "MJPEG", "MJPG", "JPEG":
		return "MJPEG"
	default:
		return strings.TrimSpace(codec)
	}
}

func tiandyStreamToInfo(sc tiandy.StreamingChannel) StreamInfo {
	return StreamInfo{
		Channel:     sc.Channel,
		Stream:      sc.Stream - 1,
		Width:       sc.Width,
		Height:      sc.Height,
		FPS:         sc.FPS,
		Compression: normalizeTiandyCodec(sc.VideoCodec),
		Profile:     sc.Profile,
		AudioCodec:  sc.AudioCodec,
		AudioEnable: sc.AudioEnabled,
		SmartCodec:  sc.SmartCodec,
		GOP:         sc.GOP,
		BitrateKbps: sc.BitrateKbps,
		BitrateMode: sc.BitrateMode,
		Name:        sc.ChannelName,
	}
}

func (t *tiandyAdapter) Probe(ctx context.Context) ([]StreamInfo, error) {
	// If this is an NVR (or multi-channel InputProxy device) and not pinned to a
	// single sub-channel, enumerate active NVR channels first.
	if t.device.IsNVR || (t.device.NVRChannel == 0 && t.device.NVRID == "") {
		if chs, err := t.client.GetInputProxyChannels(ctx); err == nil && len(chs) > 0 {
			var out []StreamInfo
			for _, ch := range chs {
				if ch.IP == "" {
					continue
				}
				si := StreamInfo{Channel: ch.ID, Stream: StreamMain, Name: ch.Name}
				if sc, serr := t.client.GetStreamingChannel(ctx, ch.ID, 1); serr == nil {
					si = tiandyStreamToInfo(sc)
					if si.Name == "" {
						si.Name = ch.Name
					}
				}
				out = append(out, si)
			}
			if len(out) > 0 {
				return out, nil
			}
		} else if errors.Is(err, tiandy.ErrAuthFailed) || errors.Is(err, tiandy.ErrAccountLocked) {
			return nil, wrapTiandyErr("Probe", err)
		}
	}

	// Standalone IPC (or pinned NVR sub-channel): probe main/sub/third streams.
	ch1 := 1
	if t.device.NVRChannel > 0 && t.device.NVRID == "" {
		ch1 = t.device.NVRChannel
	}
	var out []StreamInfo
	var firstErr error
	var chName string
	var osdLines []string
	if ov, oerr := t.client.GetVideoOverlay(ctx, ch1); oerr == nil {
		chName = ov.ChannelName
		for _, it := range ov.TextOverlays {
			if it.Enabled && strings.TrimSpace(it.DisplayText) != "" {
				osdLines = append(osdLines, it.DisplayText)
			}
		}
	}
	for st1 := 1; st1 <= 3; st1++ {
		sc, err := t.client.GetStreamingChannel(ctx, ch1, st1)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			if errors.Is(err, tiandy.ErrAuthFailed) || errors.Is(err, tiandy.ErrAccountLocked) {
				return nil, wrapTiandyErr("Probe", err)
			}
			continue
		}
		si := tiandyStreamToInfo(sc)
		si.Channel = ch1
		if si.Name == "" {
			si.Name = chName
		}
		if st1 == 1 && len(osdLines) > 0 {
			si.OSDLines = osdLines
		}
		out = append(out, si)
	}
	if len(out) == 0 {
		return nil, wrapTiandyErr("Probe", firstErr)
	}
	return out, nil
}

func (t *tiandyAdapter) GetFPSCapability(ctx context.Context, channel, stream, width, height int, codec string) (FPSCapability, error) {
	ch1, err := t.channel1(channel)
	if err != nil {
		return FPSCapability{}, err
	}
	st1 := stream + 1
	if st1 < 1 {
		st1 = 1
	}
	sc, err := t.client.GetStreamingChannel(ctx, ch1, st1)
	if err != nil {
		return FPSCapability{}, wrapTiandyErr("GetStreamingChannel", err)
	}

	wantW, wantH := width, height
	if wantW <= 0 || wantH <= 0 {
		wantW, wantH = sc.Width, sc.Height
	}

	// Primary source: /ISAPI/Streaming/channels/{ch1}/dynamicCap.
	if caps, cerr := t.client.GetDynamicCap(ctx, ch1); cerr == nil && len(caps) > 0 {
		maxFPS := 0
		for _, capEntry := range caps {
			if wantW > 0 && wantH > 0 && (capEntry.Width != wantW || capEntry.Height != wantH) {
				continue
			}
			for _, f := range capEntry.FrameRates {
				if f > maxFPS {
					maxFPS = f
				}
			}
		}
		if maxFPS == 0 {
			for _, capEntry := range caps {
				for _, f := range capEntry.FrameRates {
					if f > maxFPS {
						maxFPS = f
					}
				}
			}
		}
		if maxFPS > 0 {
			return FPSCapability{
				CurrentFPS: sc.FPS,
				MaxFPS:     maxFPS,
				Source:     "capability",
			}, nil
		}
	}

	// Secondary source: opt="..." attribute on <maxFrameRate> in StreamingChannel.
	if len(sc.FPSOptions) > 0 {
		maxFPS := 0
		for _, f := range sc.FPSOptions {
			if f > maxFPS {
				maxFPS = f
			}
		}
		if maxFPS > 0 {
			return FPSCapability{
				CurrentFPS: sc.FPS,
				MaxFPS:     maxFPS,
				Source:     "capability",
			}, nil
		}
	}

	return safeFPSCapability(sc.FPS, 0, nil), nil
}

func (t *tiandyAdapter) Apply(ctx context.Context, profile Profile, emit func(StepResult)) []StepResult {
	var steps []StepResult
	add := func(step StepResult) {
		steps = append(steps, step)
		if emit != nil {
			emit(step)
		}
	}

	channels := profile.channelsList()
	if len(channels) == 1 && channels[0] == 0 && t.device.NVRChannel > 0 && !t.device.IsNVR && t.device.NVRID == "" {
		channels = []int{t.device.NVRChannel - 1}
	}

	for _, ch := range channels {
		ch1 := ch + 1
		for _, s := range profile.streams() {
			st1 := s + 1
			streamName := fmt.Sprintf("K%d %s", ch1, streamLabel(s))
			if profile.SetCodec {
				add(t.applyCodec(ctx, ch1, st1, streamName, profile.Codec))
			}
			if profile.SetResolution {
				add(t.applyResolution(ctx, ch1, st1, streamName, profile.Width, profile.Height))
			}
			if profile.SetFPS {
				add(t.applyFPS(ctx, ch, ch1, s, st1, streamName, profile.FPS))
			}
			if profile.SetGOP {
				add(t.applyGOP(ctx, ch1, st1, streamName, profile.GOP))
			}
			if profile.SetBitrate {
				add(t.applyBitrate(ctx, ch1, st1, streamName, profile.Bitrate, profile.BitrateMode))
			}
			if s == StreamMain && profile.SetSmartCodec {
				add(t.applySmartCodec(ctx, ch1, st1, profile.SmartCodec))
			}
			if s == StreamMain && profile.SetAudioAAC {
				add(StepResult{
					Step:   fmt.Sprintf("audio %s", streamName),
					OK:     true,
					Detail: "Tiandy giữ nguyên G.711A/U phần cứng (Shinobi acodec=no 0% CPU)",
				})
			}
		}
		if profile.SetOSD && len(profile.OSDLines) > 0 {
			add(t.applyOSD(ctx, ch, profile.OSDLines))
		}
	}
	return steps
}

func (t *tiandyAdapter) applyCodec(ctx context.Context, ch1, st1 int, streamName, codec string) StepResult {
	step := StepResult{Step: fmt.Sprintf("codec %s", streamName)}
	want := normalizeTiandyCodec(codec)
	before, err := t.client.GetStreamingChannel(ctx, ch1, st1)
	if err == nil && strings.EqualFold(normalizeTiandyCodec(before.VideoCodec), want) {
		step.OK = true
		step.Detail = fmt.Sprintf("đã ở %s từ trước, bỏ qua", before.VideoCodec)
		return step
	}
	if err := t.client.SetStreamingChannel(ctx, ch1, st1, tiandy.StreamingChannelUpdate{VideoCodec: &want}); err != nil {
		step.Err = wrapTiandyErr("SetStreamingChannel(codec)", err).Error()
		return step
	}
	after, err := t.client.GetStreamingChannel(ctx, ch1, st1)
	if err != nil {
		step.Err = err.Error()
		return step
	}
	step.OK = true
	step.Detail = fmt.Sprintf("%s → %s", before.VideoCodec, after.VideoCodec)
	return step
}

func (t *tiandyAdapter) applyResolution(ctx context.Context, ch1, st1 int, streamName string, w, h int) StepResult {
	step := StepResult{Step: fmt.Sprintf("độ phân giải %s", streamName)}
	before, err := t.client.GetStreamingChannel(ctx, ch1, st1)
	if err == nil && before.Width == w && before.Height == h {
		step.OK = true
		step.Detail = fmt.Sprintf("đã ở %dx%d từ trước, bỏ qua", w, h)
		return step
	}
	if err := t.client.SetStreamingChannel(ctx, ch1, st1, tiandy.StreamingChannelUpdate{Width: &w, Height: &h}); err != nil {
		step.Err = wrapTiandyErr("SetStreamingChannel(resolution)", err).Error()
		return step
	}
	after, err := t.client.GetStreamingChannel(ctx, ch1, st1)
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

func (t *tiandyAdapter) applyFPS(ctx context.Context, ch0, ch1, s, st1 int, streamName string, requested int) StepResult {
	step := StepResult{Step: fmt.Sprintf("FPS %s", streamName)}
	if requested <= 0 {
		step.Err = "FPS phải lớn hơn 0"
		return step
	}
	before, err := t.client.GetStreamingChannel(ctx, ch1, st1)
	if err != nil {
		step.Err = err.Error()
		return step
	}
	target := requested
	if capInfo, cerr := t.GetFPSCapability(ctx, ch0, s, before.Width, before.Height, before.VideoCodec); cerr == nil && capInfo.Source == "capability" && capInfo.MaxFPS > 0 && target > capInfo.MaxFPS {
		target = capInfo.MaxFPS
	}
	if before.FPS == target {
		step.OK = true
		step.Detail = fmt.Sprintf("đã ở %d fps từ trước, bỏ qua", target)
		return step
	}
	if err := t.client.SetStreamingChannel(ctx, ch1, st1, tiandy.StreamingChannelUpdate{FPS: &target}); err != nil {
		step.Err = wrapTiandyErr("SetStreamingChannel(fps)", err).Error()
		return step
	}
	after, err := t.client.GetStreamingChannel(ctx, ch1, st1)
	if err != nil {
		step.Err = err.Error()
		return step
	}
	step.OK = true
	step.Detail = fmt.Sprintf("%d → %d fps", before.FPS, after.FPS)
	return step
}

func (t *tiandyAdapter) applyGOP(ctx context.Context, ch1, st1 int, streamName string, gop int) StepResult {
	step := StepResult{Step: fmt.Sprintf("GOP %s", streamName)}
	before, err := t.client.GetStreamingChannel(ctx, ch1, st1)
	if err == nil && before.GOP == gop {
		step.OK = true
		step.Detail = fmt.Sprintf("đã ở GOP %d từ trước, bỏ qua", gop)
		return step
	}
	if err := t.client.SetStreamingChannel(ctx, ch1, st1, tiandy.StreamingChannelUpdate{GOP: &gop}); err != nil {
		step.Err = wrapTiandyErr("SetStreamingChannel(gop)", err).Error()
		return step
	}
	after, err := t.client.GetStreamingChannel(ctx, ch1, st1)
	if err != nil {
		step.Err = err.Error()
		return step
	}
	step.OK = true
	step.Detail = fmt.Sprintf("GOP %d → %d", before.GOP, after.GOP)
	return step
}

func (t *tiandyAdapter) applyBitrate(ctx context.Context, ch1, st1 int, streamName string, kbps int, mode string) StepResult {
	step := StepResult{Step: fmt.Sprintf("bitrate %s", streamName)}
	before, err := t.client.GetStreamingChannel(ctx, ch1, st1)
	if err == nil && before.BitrateKbps == kbps && (mode == "" || strings.EqualFold(before.BitrateMode, mode)) {
		step.OK = true
		step.Detail = fmt.Sprintf("đã ở %d kbps (%s) từ trước, bỏ qua", kbps, before.BitrateMode)
		return step
	}
	upd := tiandy.StreamingChannelUpdate{BitrateKbps: &kbps}
	if strings.TrimSpace(mode) != "" {
		m := strings.ToUpper(strings.TrimSpace(mode))
		upd.BitrateMode = &m
	}
	if err := t.client.SetStreamingChannel(ctx, ch1, st1, upd); err != nil {
		step.Err = wrapTiandyErr("SetStreamingChannel(bitrate)", err).Error()
		return step
	}
	after, err := t.client.GetStreamingChannel(ctx, ch1, st1)
	if err != nil {
		step.Err = err.Error()
		return step
	}
	step.OK = true
	step.Detail = fmt.Sprintf("%d → %d kbps (%s)", before.BitrateKbps, after.BitrateKbps, after.BitrateMode)
	return step
}

func (t *tiandyAdapter) applySmartCodec(ctx context.Context, ch1, st1 int, enable bool) StepResult {
	step := StepResult{Step: "smart codec"}
	before, err := t.client.GetStreamingChannel(ctx, ch1, st1)
	if err == nil && before.SmartCodec == enable {
		step.OK = true
		step.Detail = fmt.Sprintf("S+265 đã %v từ trước, bỏ qua", enable)
		return step
	}
	if err := t.client.SetStreamingChannel(ctx, ch1, st1, tiandy.StreamingChannelUpdate{SmartCodec: &enable}); err != nil {
		step.Err = wrapTiandyErr("SetStreamingChannel(SPlus265)", err).Error()
		return step
	}
	after, err := t.client.GetStreamingChannel(ctx, ch1, st1)
	if err != nil {
		step.Err = err.Error()
		return step
	}
	step.OK = true
	step.Detail = fmt.Sprintf("S+265 %v → %v", before.SmartCodec, after.SmartCodec)
	return step
}

func (t *tiandyAdapter) applyOSD(ctx context.Context, ch0 int, lines []string) StepResult {
	step := StepResult{Step: fmt.Sprintf("OSD K%d", ch0+1)}
	camName := t.device.ChannelName
	if camName == "" {
		camName = t.device.Name
	}
	expanded := make([]string, 0, len(lines))
	for _, l := range lines {
		expanded = append(expanded, strings.ReplaceAll(l, "{name}", camName))
	}
	n, err := t.SetOSDLines(ctx, ch0, expanded, nil)
	if err != nil {
		step.Err = err.Error()
		return step
	}
	step.OK = true
	step.Detail = fmt.Sprintf("đã ghi %d dòng OSD", n)
	return step
}

func (t *tiandyAdapter) ChangePassword(ctx context.Context, newUser, newPass string) error {
	if strings.TrimSpace(newPass) == "" {
		return fmt.Errorf("tiandy ChangePassword: new password is required: %w", ErrInvalidParam)
	}
	return wrapTiandyErr("ChangePassword", t.client.ChangePassword(ctx, newUser, newPass))
}

func (t *tiandyAdapter) Snapshot(ctx context.Context, channel, stream int) ([]byte, error) {
	ch0, err := t.resolveChannel0(channel)
	if err != nil {
		return nil, err
	}
	data, err := t.client.Snapshot(ctx, ch0, stream)
	return data, wrapTiandyErr("Snapshot", err)
}

func (t *tiandyAdapter) ChannelInfo(ctx context.Context, channel int) (string, []string, []bool, bool, error) {
	ch1, err := t.channel1(channel)
	if err != nil {
		return "", nil, nil, false, err
	}
	ov, err := t.client.GetVideoOverlay(ctx, ch1)
	if err != nil {
		return "", nil, nil, false, wrapTiandyErr("GetVideoOverlay", err)
	}
	lines := make([]string, 0, len(ov.TextOverlays))
	enabled := make([]bool, 0, len(ov.TextOverlays))
	for _, it := range ov.TextOverlays {
		lines = append(lines, it.DisplayText)
		enabled = append(enabled, it.Enabled)
	}
	return ov.ChannelName, lines, enabled, true, nil
}

func (t *tiandyAdapter) SetChannelName(ctx context.Context, channel int, name string) error {
	ch1, err := t.channel1(channel)
	if err != nil {
		return err
	}
	ov, err := t.client.GetVideoOverlay(ctx, ch1)
	if err != nil {
		return wrapTiandyErr("GetVideoOverlay", err)
	}
	ov.ChannelName = name
	ov.NameEnabled = strings.TrimSpace(name) != ""
	return wrapTiandyErr("SetVideoOverlay", t.client.SetVideoOverlay(ctx, ch1, ov))
}

func (t *tiandyAdapter) SetOSDLines(ctx context.Context, channel int, lines []string, enabled []bool) (int, error) {
	ch1, err := t.channel1(channel)
	if err != nil {
		return 0, err
	}
	ov, err := t.client.GetVideoOverlay(ctx, ch1)
	if err != nil {
		return 0, wrapTiandyErr("GetVideoOverlay", err)
	}
	maxSlots := len(ov.TextOverlays)
	if maxSlots < len(lines) {
		maxSlots = len(lines)
	}
	if maxSlots > 5 {
		maxSlots = 5
	}
	next := make([]tiandy.TextOverlayItem, 0, maxSlots)
	applied := 0
	for i := 0; i < maxSlots; i++ {
		var cur tiandy.TextOverlayItem
		if i < len(ov.TextOverlays) {
			cur = ov.TextOverlays[i]
		} else {
			cur = tiandy.TextOverlayItem{ID: i + 1, PositionX: 16, PositionY: 64 + i*32}
		}
		if cur.ID <= 0 {
			cur.ID = i + 1
		}
		if i < len(lines) {
			cur.DisplayText = lines[i]
			if i < len(enabled) {
				cur.Enabled = enabled[i]
			} else {
				cur.Enabled = strings.TrimSpace(lines[i]) != ""
			}
			applied++
		}
		next = append(next, cur)
	}
	ov.TextOverlays = next
	if err := t.client.SetVideoOverlay(ctx, ch1, ov); err != nil {
		return 0, wrapTiandyErr("SetVideoOverlay", err)
	}
	return applied, nil
}

// ============================================================================
// PictureSettings (All 12+ Modular Tiandy ISP Endpoints)
// ============================================================================

func tiandyIRModeToDayNightCode(mode string) int {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "color", "day", "0":
		return 0
	case "gray", "grey", "bw", "night", "2":
		return 2
	default:
		return 1 // inside / auto / schedule
	}
}

func tiandyDayNightToIRMode(v any) (string, bool) {
	if s, ok := v.(string); ok {
		switch strings.ToLower(strings.TrimSpace(s)) {
		case "day", "color", "0":
			return "color", true
		case "auto", "inside", "1":
			return "inside", true
		case "night", "gray", "grey", "bw", "2":
			return "gray", true
		case "schedule":
			return "schedule", true
		}
	}
	if n, ok := toIntClamped(v, 0, 2); ok {
		switch n {
		case 0:
			return "color", true
		case 2:
			return "gray", true
		default:
			return "inside", true
		}
	}
	return "", false
}

func tiandyVideoTurnToFlipMirror(turn int) (flip, mirror bool, rot int) {
	switch turn {
	case 1:
		return false, true, 0
	case 2:
		return true, false, 0
	case 5:
		return true, true, 180
	default:
		return false, false, 0
	}
}

func tiandyFlipMirrorToVideoTurn(flip, mirror bool) int {
	switch {
	case flip && mirror:
		return 5
	case mirror:
		return 1
	case flip:
		return 2
	default:
		return 4
	}
}

func (t *tiandyAdapter) GetPicture(ctx context.Context, channel int) (map[string]any, map[string]any, error) {
	ch1, err := t.channel1(channel)
	if err != nil {
		return nil, nil, err
	}
	p, err := t.client.GetPictureBundle(ctx, ch1)
	if err != nil {
		return nil, nil, wrapTiandyErr("GetPictureBundle", err)
	}
	flip, mirror, rot := tiandyVideoTurnToFlipMirror(p.VideoTurn)
	wdrEn := 0
	if !strings.EqualFold(p.WDRMode, "close") && !strings.EqualFold(p.WDRMode, "off") && p.WDRMode != "" {
		wdrEn = 1
	}
	blcMode := 0
	switch {
	case wdrEn > 0:
		blcMode = 3
	case p.HLCEnabled:
		blcMode = 2
	case p.BLCEnabled:
		blcMode = 1
	}
	wbCode := 13 // AUTO
	if strings.EqualFold(p.WhiteBalanceStyle, "manual") {
		wbCode = 0
	}
	nrMode := 0
	if !strings.EqualFold(p.NoiseReduceMode, "close") && !strings.EqualFold(p.NoiseReduceMode, "off") && p.NoiseReduceMode != "" {
		nrMode = 1
	}
	smartIR := strings.EqualFold(p.SmartIRMode, "open") || strings.EqualFold(p.SmartIRMode, "true") || strings.EqualFold(p.SmartIRMode, "on") || p.SmartIRMode == "1"

	color := map[string]any{
		"Brightness": p.Brightness,
		"Contrast":   p.Contrast,
		"Saturation": p.Saturation,
		"Sharpness":  p.Sharpness,
		"Hue":        p.Hue,
	}
	options := map[string]any{
		"Flip":               flip,
		"Mirror":             mirror,
		"Rotation":           rot,
		"DayNightColor":      tiandyIRModeToDayNightCode(p.IRLightMode),
		"WDREnable":          wdrEn,
		"WDRLevel":           p.WDRLevel,
		"BacklightMode":      blcMode,
		"HLCLevel":           p.HLCLevel,
		"SmartIR":            smartIR,
		"SmartIRLevel":       p.SmartIRLevel,
		"WhiteBalance":       wbCode,
		"WhiteBalanceRed":    p.WhiteBalanceRed,
		"WhiteBalanceBlue":   p.WhiteBalanceBlue,
		"NoiseReduceMode":    nrMode,
		"NoiseReduceLevel":   p.NoiseReduceLevel,
		"DefogEnable":        p.DefogEnabled,
		"DefogLevel":         p.DefogLevel,
		"ImageStyle":         p.ImageStyle,
		"SceneMode":          p.SceneMode,
		"IRLampMode":         p.IRLampMode,
		"IRLampPower":        p.IRLampPower,
		"WhiteLightMode":     p.WhiteLightType,
		"WhiteLightStrength": p.WhiteLightPower,
	}
	return color, options, nil
}

func (t *tiandyAdapter) SetPicture(ctx context.Context, channel int, colorChanges, optionsChanges map[string]any) (map[string]any, map[string]any, error) {
	ch1, err := t.channel1(channel)
	if err != nil {
		return nil, nil, err
	}
	cur, err := t.client.GetPictureBundle(ctx, ch1)
	if err != nil {
		return nil, nil, wrapTiandyErr("GetPictureBundle", err)
	}

	if colorChanges != nil {
		colorDirty := false
		if v, ok := colorChanges["Brightness"]; ok {
			if n, valid := toIntClamped(v, 0, 100); valid {
				cur.Brightness = n
				colorDirty = true
			}
		}
		if v, ok := colorChanges["Contrast"]; ok {
			if n, valid := toIntClamped(v, 0, 100); valid {
				cur.Contrast = n
				colorDirty = true
			}
		}
		if v, ok := colorChanges["Saturation"]; ok {
			if n, valid := toIntClamped(v, 0, 100); valid {
				cur.Saturation = n
				colorDirty = true
			}
		}
		if v, ok := colorChanges["Hue"]; ok {
			if n, valid := toIntClamped(v, 0, 100); valid {
				cur.Hue = n
				colorDirty = true
			}
		}
		if colorDirty {
			if err := t.client.SetColor(ctx, ch1, cur.Brightness, cur.Contrast, cur.Saturation, cur.Hue); err != nil {
				return nil, nil, wrapTiandyErr("SetColor", err)
			}
		}
		if v, ok := colorChanges["Sharpness"]; ok {
			if n, valid := toIntClamped(v, 0, 100); valid {
				if err := t.client.SetSharpness(ctx, ch1, n); err != nil {
					return nil, nil, wrapTiandyErr("SetSharpness", err)
				}
			}
		}
	}

	if optionsChanges != nil {
		flip, mirror, _ := tiandyVideoTurnToFlipMirror(cur.VideoTurn)
		turnDirty := false
		if v, ok := optionsChanges["Flip"]; ok {
			if b, valid := toBoolValue(v); valid {
				flip = b
				turnDirty = true
			}
		}
		if v, ok := optionsChanges["Mirror"]; ok {
			if b, valid := toBoolValue(v); valid {
				mirror = b
				turnDirty = true
			}
		}
		if turnDirty {
			if err := t.client.SetVideoTurn(ctx, ch1, tiandyFlipMirrorToVideoTurn(flip, mirror)); err != nil {
				return nil, nil, wrapTiandyErr("SetVideoTurn", err)
			}
		}

		if v, ok := optionsChanges["DayNightColor"]; ok {
			if mode, valid := tiandyDayNightToIRMode(v); valid {
				if err := t.client.SetIRLight(ctx, ch1, mode, cur.IRLampMode, cur.IRLampPower); err != nil {
					return nil, nil, wrapTiandyErr("SetIRLight", err)
				}
			}
		}

		wdrDirty := false
		if v, ok := optionsChanges["WDREnable"]; ok {
			if code, valid := parseWDREnableCode(v); valid {
				if code > 0 {
					cur.WDRMode = "open"
				} else {
					cur.WDRMode = "close"
				}
				wdrDirty = true
			}
		}
		if v, ok := optionsChanges["WDRLevel"]; ok {
			if n, valid := toIntClamped(v, 0, 100); valid {
				cur.WDRLevel = n
				wdrDirty = true
			}
		}
		if wdrDirty {
			if err := t.client.SetWDR(ctx, ch1, cur.WDRMode, cur.WDRLevel); err != nil {
				return nil, nil, wrapTiandyErr("SetWDR", err)
			}
		}

		if v, ok := optionsChanges["BacklightMode"]; ok {
			if code, valid := parseBacklightModeCode(v); valid {
				switch code {
				case 1:
					if err := t.client.SetBLC(ctx, ch1, true); err != nil {
						return nil, nil, wrapTiandyErr("SetBLC", err)
					}
				case 2:
					if err := t.client.SetHLC(ctx, ch1, true, cur.HLCLevel); err != nil {
						return nil, nil, wrapTiandyErr("SetHLC", err)
					}
				case 3:
					if err := t.client.SetWDR(ctx, ch1, "open", cur.WDRLevel); err != nil {
						return nil, nil, wrapTiandyErr("SetWDR", err)
					}
				default:
					_ = t.client.SetBLC(ctx, ch1, false)
					_ = t.client.SetHLC(ctx, ch1, false, cur.HLCLevel)
				}
			}
		}

		wbDirty := false
		if v, ok := optionsChanges["WhiteBalance"]; ok {
			if s, okStr := v.(string); okStr && strings.EqualFold(strings.TrimSpace(s), "manual") {
				cur.WhiteBalanceStyle = "manual"
				wbDirty = true
			} else if n, valid := toIntClamped(v, 0, 16); valid {
				if n == 0 {
					cur.WhiteBalanceStyle = "manual"
				} else {
					cur.WhiteBalanceStyle = "auto"
				}
				wbDirty = true
			}
		}
		if v, ok := optionsChanges["WhiteBalanceRed"]; ok {
			if n, valid := toIntClamped(v, 0, 100); valid {
				cur.WhiteBalanceRed = n
				wbDirty = true
			}
		}
		if v, ok := optionsChanges["WhiteBalanceBlue"]; ok {
			if n, valid := toIntClamped(v, 0, 100); valid {
				cur.WhiteBalanceBlue = n
				wbDirty = true
			}
		}
		if wbDirty {
			if err := t.client.SetWhiteBalance(ctx, ch1, cur.WhiteBalanceStyle, cur.WhiteBalanceRed, cur.WhiteBalanceBlue); err != nil {
				return nil, nil, wrapTiandyErr("SetWhiteBalance", err)
			}
		}

		nrDirty := false
		if v, ok := optionsChanges["NoiseReduceMode"]; ok {
			if code, valid := parseNoiseReduceModeCode(v); valid {
				if code > 0 {
					cur.NoiseReduceMode = "general"
				} else {
					cur.NoiseReduceMode = "close"
				}
				nrDirty = true
			}
		}
		if v, ok := optionsChanges["NoiseReduceLevel"]; ok {
			if n, valid := toIntClamped(v, 0, 100); valid {
				cur.NoiseReduceLevel = n
				if n > 0 && strings.EqualFold(cur.NoiseReduceMode, "close") {
					cur.NoiseReduceMode = "general"
				}
				nrDirty = true
			}
		}
		if nrDirty {
			if err := t.client.SetNoiseReduce(ctx, ch1, cur.NoiseReduceMode, cur.NoiseReduceLevel); err != nil {
				return nil, nil, wrapTiandyErr("SetNoiseReduce", err)
			}
		}

		sirDirty := false
		smartIR := strings.EqualFold(cur.SmartIRMode, "open") || strings.EqualFold(cur.SmartIRMode, "true")
		if v, ok := optionsChanges["SmartIR"]; ok {
			if b, valid := toBoolValue(v); valid {
				smartIR = b
				sirDirty = true
			}
		}
		if v, ok := optionsChanges["SmartIRLevel"]; ok {
			if n, valid := toIntClamped(v, 0, 100); valid {
				cur.SmartIRLevel = n
				sirDirty = true
			}
		}
		if sirDirty {
			if err := t.client.SetSmartIR(ctx, ch1, smartIR, cur.SmartIRLevel); err != nil {
				return nil, nil, wrapTiandyErr("SetSmartIR", err)
			}
		}

		defogDirty := false
		if v, ok := optionsChanges["DefogEnable"]; ok {
			if b, valid := toBoolValue(v); valid {
				cur.DefogEnabled = b
				defogDirty = true
			}
		}
		if v, ok := optionsChanges["DefogLevel"]; ok {
			if n, valid := toIntClamped(v, 0, 100); valid {
				cur.DefogLevel = n
				defogDirty = true
			}
		}
		if defogDirty {
			if err := t.client.SetDefog(ctx, ch1, cur.DefogEnabled, cur.DefogLevel); err != nil {
				return nil, nil, wrapTiandyErr("SetDefog", err)
			}
		}
	}

	return t.GetPicture(ctx, channel)
}

func (t *tiandyAdapter) GetPictureCaps(ctx context.Context, channel int) (map[string]any, error) {
	if _, err := t.channel1(channel); err != nil {
		return nil, err
	}
	return map[string]any{
		"colorMax":        100,
		"SetColor":        "true",
		"Sharpness":       "true",
		"Hue":             "true",
		"Flip":            "true",
		"Mirror":          "true",
		"Rotate90":        "false",
		"DayNightColor":   "true",
		"WDREnable":       "true",
		"BacklightMode":   "true",
		"HLC":             "true",
		"SmartIR":         "true",
		"AntiFlicker":     "false",
		"WhiteBalance":    "true",
		"NoiseReduceMode": "true",
		"Defog":           "true",
		"ExposureMode":    "false",
		"NightOptions":    "false",
	}, nil
}

// ============================================================================
// NetworkSettings
// ============================================================================

func (t *tiandyAdapter) GetNetworkConfig(ctx context.Context) (dahua.NetworkConfig, error) {
	nics, err := t.client.GetNetworkInterfaces(ctx)
	if err != nil {
		return dahua.NetworkConfig{}, wrapTiandyErr("GetNetworkInterfaces", err)
	}
	out := dahua.NetworkConfig{
		Interfaces: make(map[string]map[string]any, len(nics)),
	}
	for i, n := range nics {
		name := "eth" + strconv.Itoa(i)
		if n.ID != "" && n.ID != strconv.Itoa(i+1) {
			name = n.ID
		}
		if i == 0 {
			out.DefaultInterface = name
		}
		var dns []string
		if n.PrimaryDNS != "" {
			dns = append(dns, n.PrimaryDNS)
		}
		if n.SecondaryDNS != "" {
			dns = append(dns, n.SecondaryDNS)
		}
		out.Interfaces[name] = map[string]any{
			"DhcpEnable":      strings.EqualFold(n.AddressingType, "dynamic"),
			"IPAddress":       n.IPAddress,
			"SubnetMask":      n.SubnetMask,
			"DefaultGateway":  n.DefaultGateway,
			"DnsServers":      dns,
			"MTU":             n.MTU,
			"PhysicalAddress": n.MACAddress,
		}
	}
	return out, nil
}

func (t *tiandyAdapter) SetStaticIP(ctx context.Context, iface string, dhcpEnable bool, ip, mask, gateway string, dns []string) error {
	ip = strings.TrimSpace(ip)
	mask = strings.TrimSpace(mask)
	gateway = strings.TrimSpace(gateway)

	if !dhcpEnable {
		if !validTiandyIPv4(ip) {
			return fmt.Errorf("tiandy SetStaticIP: invalid IPv4 address %q: %w", ip, ErrInvalidParam)
		}
		if !validTiandyIPv4(mask) {
			return fmt.Errorf("tiandy SetStaticIP: invalid IPv4 subnet mask %q: %w", mask, ErrInvalidParam)
		}
		if gateway != "" && !validTiandyIPv4(gateway) {
			return fmt.Errorf("tiandy SetStaticIP: invalid IPv4 gateway %q: %w", gateway, ErrInvalidParam)
		}
	}
	var cleanDNS []string
	for _, d := range dns {
		d = strings.TrimSpace(d)
		if d == "" {
			continue
		}
		if !validTiandyIPv4(d) {
			return fmt.Errorf("tiandy SetStaticIP: invalid IPv4 DNS %q: %w", d, ErrInvalidParam)
		}
		cleanDNS = append(cleanDNS, d)
	}

	ifaceID := 1
	switch strings.ToLower(strings.TrimSpace(iface)) {
	case "eth1", "2":
		ifaceID = 2
	}

	cur, err := t.client.GetNetworkInterface(ctx, ifaceID)
	if err != nil {
		return wrapTiandyErr("GetNetworkInterface", err)
	}
	if dhcpEnable {
		cur.AddressingType = "dynamic"
	} else {
		cur.AddressingType = "static"
		cur.IPAddress = ip
		cur.SubnetMask = mask
		if gateway != "" {
			cur.DefaultGateway = gateway
		}
	}
	if len(cleanDNS) >= 1 {
		cur.PrimaryDNS = cleanDNS[0]
	}
	if len(cleanDNS) >= 2 {
		cur.SecondaryDNS = cleanDNS[1]
	}
	return wrapTiandyErr("SetNetworkInterface", t.client.SetNetworkInterface(ctx, ifaceID, cur))
}

func (t *tiandyAdapter) GetWiFiConfig(ctx context.Context) (map[string]map[string]any, error) {
	if caps, err := t.client.GetAllCapabilities(ctx); err == nil && len(caps.Flags) > 0 && !caps.HasWireless() {
		return nil, fmt.Errorf("tiandy: device does not support Wi-Fi (bWireless=false): %w", ErrUnsupported)
	}
	w, err := t.client.GetWireless(ctx)
	if err != nil {
		return nil, wrapTiandyErr("GetWireless", err)
	}
	return map[string]map[string]any{
		"wlan0": {
			"Enable":     w.Enabled,
			"SSID":       w.SSID,
			"Encryption": w.Encryption,
		},
	}, nil
}

func (t *tiandyAdapter) SetWiFiConfig(ctx context.Context, _, ssid, secret, encryption string) error {
	if caps, err := t.client.GetAllCapabilities(ctx); err == nil && len(caps.Flags) > 0 && !caps.HasWireless() {
		return fmt.Errorf("tiandy: device does not support Wi-Fi (bWireless=false): %w", ErrUnsupported)
	}
	if strings.TrimSpace(ssid) == "" {
		return fmt.Errorf("tiandy SetWiFiConfig: SSID is required: %w", ErrInvalidParam)
	}
	return wrapTiandyErr("SetWireless", t.client.SetWireless(ctx, tiandy.WirelessConfig{
		Enabled:    true,
		SSID:       strings.TrimSpace(ssid),
		Encryption: strings.TrimSpace(encryption),
		Key:        secret,
	}))
}

func (t *tiandyAdapter) ScanWiFi(ctx context.Context) ([]dahua.WiFiAP, error) {
	if caps, err := t.client.GetAllCapabilities(ctx); err == nil && len(caps.Flags) > 0 && !caps.HasWireless() {
		return nil, fmt.Errorf("tiandy: Wi-Fi scan unsupported on wired device (bWireless=false): %w", ErrUnsupported)
	}
	aps, err := t.client.ScanWirelessAPs(ctx)
	if err != nil {
		return nil, wrapTiandyErr("ScanWirelessAPs", err)
	}
	out := make([]dahua.WiFiAP, 0, len(aps))
	for _, a := range aps {
		out = append(out, dahua.WiFiAP{
			SSID:        a.SSID,
			BSSID:       a.BSSID,
			AuthMode:    a.Security,
			LinkQuality: a.SignalLevel,
		})
	}
	return out, nil
}

// ============================================================================
// Rebooter & AutoRebootConfig
// ============================================================================

func (t *tiandyAdapter) Reboot(ctx context.Context) error {
	return wrapTiandyErr("Reboot", t.client.Reboot(ctx))
}

var tiandyFreqToDahuaDay = map[string]int{
	"everyday":  dahua.AutoRebootEveryday,
	"monday":    1,
	"tuesday":   2,
	"wednesday": 3,
	"thursday":  4,
	"friday":    5,
	"saturday":  6,
	"sunday":    7,
}

var tiandyDahuaDayToFreq = [8]string{
	"everyday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday", "Sunday",
}

func (t *tiandyAdapter) GetAutoReboot(ctx context.Context) (dahua.AutoReboot, error) {
	p, err := t.client.GetAutoReboot(ctx)
	if err != nil {
		return dahua.AutoReboot{}, wrapTiandyErr("GetAutoReboot", err)
	}
	freqLow := strings.ToLower(strings.TrimSpace(p.Frequency))
	enabled := freqLow != "" && freqLow != "never" && freqLow != "close" && freqLow != "off"
	day := dahua.AutoRebootEveryday
	if d, ok := tiandyFreqToDahuaDay[freqLow]; ok {
		day = d
	}
	return dahua.AutoReboot{
		Enable: enabled,
		Day:    day,
		Hour:   p.Hour,
		Minute: p.Minute,
	}, nil
}

func (t *tiandyAdapter) SetAutoReboot(ctx context.Context, ar dahua.AutoReboot) error {
	if ar.Day < 0 || ar.Day > 7 {
		return fmt.Errorf("tiandy SetAutoReboot: invalid day %d (want 0..7): %w", ar.Day, ErrInvalidParam)
	}
	if ar.Hour < 0 || ar.Hour > 23 {
		return fmt.Errorf("tiandy SetAutoReboot: invalid hour %d (want 0..23): %w", ar.Hour, ErrInvalidParam)
	}
	if ar.Minute < 0 || ar.Minute > 59 {
		return fmt.Errorf("tiandy SetAutoReboot: invalid minute %d (want 0..59): %w", ar.Minute, ErrInvalidParam)
	}
	cur, _ := t.client.GetAutoReboot(ctx)
	if !ar.Enable {
		cur.Frequency = "never"
	} else {
		cur.Frequency = tiandyDahuaDayToFreq[ar.Day]
		cur.Hour = ar.Hour
		cur.Minute = ar.Minute
	}
	return wrapTiandyErr("SetAutoReboot", t.client.SetAutoReboot(ctx, cur))
}

// ============================================================================
// DeviceTimeConfig
// ============================================================================

func (t *tiandyAdapter) GetTimeConfig(ctx context.Context) (dahua.TimeConfig, error) {
	tm, err := t.client.GetTime(ctx)
	if err != nil {
		return dahua.TimeConfig{}, wrapTiandyErr("GetTime", err)
	}
	ntpCfg, _ := t.client.GetNTP(ctx)

	offMin, dstEn, dstBias, begSpec, endSpec, _ := tiandy.ParseTiandyTimeZone(tm.TimeZone)
	curTime := strings.ReplaceAll(strings.TrimSpace(tm.LocalTime), "T", " ")
	if idx := strings.IndexAny(curTime, "Z+"); idx > 10 {
		curTime = curTime[:idx]
	}
	begPt := parseTiandyDSTRulePoint(begSpec)
	endPt := parseTiandyDSTRulePoint(endSpec)
	return dahua.TimeConfig{
		CurrentTime:  curTime,
		NTPEnable:    strings.EqualFold(strings.TrimSpace(tm.TimeMode), "NTP"),
		NTPAddress:   ntpCfg.Server,
		NTPPort:      ntpCfg.Port,
		UpdatePeriod: ntpCfg.Interval,
		TimeZone:     offMin / 60,
		TimeZoneDesc: tm.TimeZone,
		ZoneAndDST: &dahua.ZoneAndDST{
			TimeZoneIndex: offMin / 60,
			DSTEnable:     dstEn,
			DSTBiasMin:    dstBias,
			DSTStart:      infoDSTPointToDahua(begPt),
			DSTEnd:        infoDSTPointToDahua(endPt),
		},
	}, nil
}

func (t *tiandyAdapter) SetTimeConfig(ctx context.Context, cfg dahua.TimeConfig) error {
	var parsedTime time.Time
	hasTime := false
	if raw := strings.TrimSpace(cfg.CurrentTime); raw != "" {
		pt, err := parseDeviceDateTime(raw)
		if err != nil {
			return fmt.Errorf("tiandy SetTimeConfig: %v: %w", err, ErrInvalidParam)
		}
		parsedTime = pt
		hasTime = true
	}

	cur, err := t.client.GetTime(ctx)
	if err != nil {
		return wrapTiandyErr("GetTime", err)
	}
	if cfg.NTPEnable {
		cur.TimeMode = "NTP"
	} else {
		cur.TimeMode = "manual"
	}
	if hasTime {
		cur.LocalTime = parsedTime.Format("2006-01-02T15:04:05")
	}
	if strings.TrimSpace(cfg.TimeZoneDesc) != "" {
		cur.TimeZone = strings.TrimSpace(cfg.TimeZoneDesc)
	} else if cfg.TimeZone >= -12 && cfg.TimeZone <= 14 && (cfg.TimeZone != 0 || cur.TimeZone == "") {
		_, dstEn, dstBias, beg, end, _ := tiandy.ParseTiandyTimeZone(cur.TimeZone)
		if cfg.ZoneAndDST != nil {
			dstEn = cfg.ZoneAndDST.DSTEnable
			if cfg.ZoneAndDST.DSTBiasMin > 0 {
				dstBias = cfg.ZoneAndDST.DSTBiasMin
			}
		}
		cur.TimeZone = tiandy.FormatTiandyTimeZone(cfg.TimeZone*60, dstEn, dstBias, beg, end)
	}
	if err := t.client.SetTime(ctx, cur); err != nil {
		return wrapTiandyErr("SetTime", err)
	}

	if cfg.NTPEnable || strings.TrimSpace(cfg.NTPAddress) != "" {
		ntpCur, _ := t.client.GetNTP(ctx)
		if strings.TrimSpace(cfg.NTPAddress) != "" {
			ntpCur.Server = strings.TrimSpace(cfg.NTPAddress)
		}
		if cfg.NTPPort > 0 {
			ntpCur.Port = cfg.NTPPort
		}
		if cfg.UpdatePeriod > 0 {
			ntpCur.Interval = cfg.UpdatePeriod
		}
		if ntpCur.Server != "" {
			if err := t.client.SetNTP(ctx, ntpCur); err != nil {
				return wrapTiandyErr("SetNTP", err)
			}
		}
	}
	return nil
}

// ============================================================================
// PTZControl
// ============================================================================

func (t *tiandyAdapter) PTZMove(ctx context.Context, channel int, code string, speed int, start bool) error {
	ch1, err := t.channel1(channel)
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

	switch lower {
	case "gotopreset", "callpreset", "setpreset", "clearpreset", "deletepreset", "removepreset":
		if !start {
			return nil
		}
		presetIdx := speed
		if presetArg != "" {
			n, perr := strconv.Atoi(presetArg)
			if perr != nil {
				return fmt.Errorf("tiandy PTZMove: invalid preset %q: %w", presetArg, ErrInvalidParam)
			}
			presetIdx = n
		}
		if presetIdx < 1 || presetIdx > 256 {
			return fmt.Errorf("tiandy PTZMove: preset %d out of range [1..256]: %w", presetIdx, ErrInvalidParam)
		}
		switch lower {
		case "gotopreset", "callpreset":
			return wrapTiandyErr("GotoPTZPreset", t.client.GotoPTZPreset(ctx, ch1, presetIdx))
		case "setpreset":
			return wrapTiandyErr("SetPTZPreset", t.client.SetPTZPreset(ctx, ch1, presetIdx, ""))
		default:
			return wrapTiandyErr("DeletePTZPreset", t.client.DeletePTZPreset(ctx, ch1, presetIdx))
		}
	}

	if !start || lower == "stop" || lower == "stopaction" {
		return wrapTiandyErr("PTZContinuous(stop)", t.client.PTZContinuous(ctx, ch1, 0, 0, 0))
	}

	if speed <= 0 {
		speed = 4
	}
	if speed > 8 {
		speed = 8
	}
	vel := (speed * 100) / 8

	var pan, tilt, zoom int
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
	default:
		return fmt.Errorf("tiandy PTZMove: unknown PTZ code %q: %w", code, ErrInvalidParam)
	}
	return wrapTiandyErr("PTZContinuous", t.client.PTZContinuous(ctx, ch1, pan, tilt, zoom))
}

// ============================================================================
// StorageManager, RemoteDeviceLister & Recorder
// ============================================================================

func (t *tiandyAdapter) GetStorageInfo(ctx context.Context) ([]dahua.StorageDevice, error) {
	hdds, err := t.client.GetHDDList(ctx)
	if err != nil {
		return nil, wrapTiandyErr("GetHDDList", err)
	}
	out := make([]dahua.StorageDevice, 0, len(hdds))
	for _, h := range hdds {
		name := h.Name
		if name == "" {
			name = "hdd" + h.ID
		}
		totalBytes := h.CapacityMB * 1024 * 1024
		freeBytes := h.FreeSpaceMB * 1024 * 1024
		usedBytes := totalBytes - freeBytes
		if usedBytes < 0 {
			usedBytes = 0
		}
		lowSt := strings.ToLower(strings.TrimSpace(h.Status))
		isErr := strings.Contains(lowSt, "err") || strings.Contains(lowSt, "bad") || strings.Contains(lowSt, "abnormal")
		needFmt := strings.Contains(lowSt, "unformat")
		prop := "ReadWrite"
		switch strings.ToUpper(strings.TrimSpace(h.Property)) {
		case "RO", "READONLY", "READ":
			prop = "ReadOnly"
		case "REDUNDANCY", "REDUNDANT":
			prop = "Redundant"
		}
		state := h.Status
		if state == "" || strings.EqualFold(state, "ok") || strings.EqualFold(state, "normal") {
			state = "Success"
		}
		path := h.Path
		if path == "" {
			path = h.ID
		}
		out = append(out, dahua.StorageDevice{
			Name:  name,
			State: state,
			Details: []dahua.StorageDetail{{
				Path:         path,
				Type:         prop,
				TotalBytes:   totalBytes,
				UsedBytes:    usedBytes,
				IsError:      isErr,
				IsNeedFormat: needFmt,
			}},
		})
	}
	return out, nil
}

func (t *tiandyAdapter) FormatStorage(ctx context.Context, name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("tiandy FormatStorage: disk name/id is required: %w", ErrInvalidParam)
	}
	diskID := name
	if hdds, err := t.client.GetHDDList(ctx); err == nil {
		for _, h := range hdds {
			if h.ID == name || strings.EqualFold(h.Name, name) || strings.EqualFold("hdd"+h.ID, name) {
				diskID = h.ID
				break
			}
		}
	}
	return wrapTiandyErr("FormatHDD", t.client.FormatHDD(ctx, diskID))
}

func (t *tiandyAdapter) GetRemoteDevices(ctx context.Context) ([]dahua.RemoteChannel, error) {
	chs, err := t.client.GetInputProxyChannels(ctx)
	if err != nil {
		if errors.Is(err, tiandy.ErrUnsupported) {
			return []dahua.RemoteChannel{}, nil
		}
		return nil, wrapTiandyErr("GetInputProxyChannels", err)
	}
	out := make([]dahua.RemoteChannel, 0, len(chs))
	for _, ch := range chs {
		out = append(out, dahua.RemoteChannel{
			Channel: ch.ID - 1,
			Address: ch.IP,
			Port:    ch.Port,
			Name:    ch.Name,
			Enable:  ch.Enabled,
		})
	}
	return out, nil
}

func (t *tiandyAdapter) FindRecordings(ctx context.Context, channel int, start, end time.Time) ([]dahua.Recording, error) {
	ch0, err := t.resolveChannel0(channel)
	if err != nil {
		return nil, err
	}
	recs, err := t.client.SearchRecordings(ctx, ch0, start, end)
	return recs, wrapTiandyErr("SearchRecordings", err)
}

func (t *tiandyAdapter) StreamPlayback(ctx context.Context, w io.Writer, channel int, start, end time.Time) error {
	ch0, err := t.resolveChannel0(channel)
	if err != nil {
		return err
	}
	return wrapTiandyErr("StreamPlayback", t.client.StreamPlayback(ctx, w, ch0, start, end))
}

func (t *tiandyAdapter) StreamPlaybackFast(ctx context.Context, w io.Writer, channel int, start, end time.Time) error {
	ch0, err := t.resolveChannel0(channel)
	if err != nil {
		return err
	}
	return wrapTiandyErr("StreamPlaybackFast", t.client.StreamPlaybackFast(ctx, w, ch0, start, end))
}

func (t *tiandyAdapter) StreamNative(ctx context.Context, w io.Writer, channel int, start, end time.Time) error {
	ch0, err := t.resolveChannel0(channel)
	if err != nil {
		return err
	}
	return wrapTiandyErr("StreamNative", t.client.StreamNative(ctx, w, ch0, start, end))
}
