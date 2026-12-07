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
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/proxy"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/tplink"
)

// Compile-time OOP interface conformance assertions for core tplinkCamera capabilities.
var (
	_ Camera             = (*tplinkCamera)(nil)
	_ FPSSettings        = (*tplinkCamera)(nil)
	_ DeviceIdentity     = (*tplinkCamera)(nil)
	_ Rebooter           = (*tplinkCamera)(nil)
	_ StorageManager     = (*tplinkCamera)(nil)
	_ RemoteDeviceLister = (*tplinkCamera)(nil)
	_ Recorder           = (*tplinkCamera)(nil)
	_ PictureSettings    = (*tplinkCamera)(nil)
	_ NetworkSettings    = (*tplinkCamera)(nil)
	_ AutoRebootConfig   = (*tplinkCamera)(nil)
	_ DeviceTimeConfig   = (*tplinkCamera)(nil)
	_ PTZControl         = (*tplinkCamera)(nil)
)

// tplinkCamera adapts *tplink.Client (dual-plane stok JSON-RPC + ONVIF fallback
// + zero-CPU VIGI RTSP replay) to kspcam's vendor-agnostic Camera and capability
// interfaces.
type tplinkCamera struct {
	client  *tplink.Client
	device  config.Device
	timeout time.Duration
}

// openTPLink constructs a tplinkCamera for d with outbound proxy routing from ctx.
// Wave 2 wires `case config.VendorTPLink: return openTPLink(ctx, d, timeout)` in Open().
func openTPLink(ctx context.Context, d config.Device, timeout time.Duration) (Camera, error) {
	globalCfg := proxy.EffectiveConfig(ctx)
	rd := proxy.NewRouterDialer(globalCfg, d.Proxy, timeout)
	port := d.Port
	if port <= 0 {
		port = tplink.DefaultHTTPSPort
	}
	cl := tplink.New(d.Host, port, d.Username, d.Password, timeout)
	if d.RTSPPort > 0 && d.RTSPPort <= 65535 {
		cl.SetRTSPPort(d.RTSPPort)
	}
	if d.IsNVR || (d.NVRChannel > 0 && d.NVRID == "") {
		cl.SetIsNVR(true)
	}
	cl.SetDialContext(rd.DialContext)
	return &tplinkCamera{
		client:  cl,
		device:  d,
		timeout: timeout,
	}, nil
}

// wrapTPLinkErr maps internal/tplink sentinel errors onto canonical package camera
// errors so the server layer returns consistent HTTP 400 / 403 / 501 responses.
func wrapTPLinkErr(op string, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, ErrInvalidParam) || errors.Is(err, ErrUnsupported) || errors.Is(err, ErrAuthorityDenied) {
		return err
	}
	if errors.Is(err, tplink.ErrAuthorityDenied) {
		return fmt.Errorf("tplink %s: %w: %v", op, ErrAuthorityDenied, err)
	}
	if errors.Is(err, tplink.ErrInvalidParam) {
		return fmt.Errorf("tplink %s: %w: %v", op, ErrInvalidParam, err)
	}
	if errors.Is(err, tplink.ErrUnsupported) {
		return fmt.Errorf("tplink %s: %w: %v", op, ErrUnsupported, err)
	}
	return fmt.Errorf("tplink %s: %w", op, err)
}

func validTPLinkIPv4(s string) bool {
	ip := net.ParseIP(strings.TrimSpace(s))
	return ip != nil && ip.To4() != nil
}

func tplinkBoolStr(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

func toTPLinkStreamInfo(info tplink.StreamInfo) StreamInfo {
	return StreamInfo{
		Channel:     info.Channel,
		Stream:      info.Stream,
		Width:       info.Width,
		Height:      info.Height,
		FPS:         info.FPS,
		Compression: info.Compression,
		Profile:     info.Profile,
		AudioCodec:  info.AudioCodec,
		AudioEnable: info.AudioEnable,
		SmartCodec:  info.SmartCodec,
		GOP:         info.GOP,
		BitrateKbps: info.BitRate,
		BitrateMode: info.BitRateControl,
		Name:        info.Name,
		OSDLines:    info.OSDLines,
	}
}

func (t *tplinkCamera) resolveChannel(channel int) int {
	if channel == 0 && t.device.NVRChannel > 0 && t.device.NVRID == "" {
		return t.device.NVRChannel - 1
	}
	return channel
}

func (t *tplinkCamera) tplinkChannel(channel int) (int, error) {
	if channel < 0 {
		return 0, fmt.Errorf("channel %d must be >= 0: %w", channel, ErrInvalidParam)
	}
	return t.resolveChannel(channel), nil
}

func (t *tplinkCamera) ensurePlane(ctx context.Context) error {
	if t.client.IsStokAuthed() || t.client.IsONVIFOnly() {
		return nil
	}
	_, err := t.client.GetDeviceInfo(ctx)
	if t.client.IsStokAuthed() || t.client.IsONVIFOnly() {
		return nil
	}
	return err
}

func (t *tplinkCamera) Close() error {
	return t.client.Close()
}

func (t *tplinkCamera) GetSerialNumber(ctx context.Context) (string, error) {
	sn, err := t.client.GetSerialNumber(ctx)
	return sn, wrapTPLinkErr("GetSerialNumber", err)
}

func normalizeTPLinkCodecLabel(codec string) string {
	switch strings.ToUpper(strings.TrimSpace(codec)) {
	case "H.265", "H265", "H265+", "H.265+", "HEVC":
		return "H.265"
	case "H.264", "H264", "H264+", "H.264+", "H264H", "H264B", "AVC":
		return "H.264"
	case "MJPEG", "MJPG", "JPEG":
		return "MJPEG"
	default:
		return strings.TrimSpace(codec)
	}
}

func (t *tplinkCamera) Probe(ctx context.Context) ([]StreamInfo, error) {
	if t.device.NVRChannel > 0 && !t.device.IsNVR && t.device.NVRID == "" {
		ch := t.device.NVRChannel - 1
		var out []StreamInfo
		for _, s := range []int{StreamMain, StreamSub1} {
			info, err := t.client.GetStreamInfo(ctx, ch, s)
			if err == nil {
				si := toTPLinkStreamInfo(info)
				si.Channel = ch + 1
				if s == StreamMain {
					if name, lines, _, ok, oerr := t.ChannelInfo(ctx, ch); oerr == nil && ok {
						if name != "" {
							si.Name = name
						}
						if len(lines) > 0 {
							si.OSDLines = lines
						}
					}
				}
				out = append(out, si)
			}
		}
		if len(out) > 0 {
			return out, nil
		}
	}
	infos, err := t.client.ProbeAll(ctx)
	if err != nil {
		return nil, wrapTPLinkErr("ProbeAll", err)
	}
	out := make([]StreamInfo, 0, len(infos))
	for _, i := range infos {
		out = append(out, toTPLinkStreamInfo(i))
	}
	return out, nil
}

func (t *tplinkCamera) GetFPSCapability(ctx context.Context, channel, stream, width, height int, codec string) (FPSCapability, error) {
	ch, err := t.tplinkChannel(channel)
	if err != nil {
		return FPSCapability{}, err
	}
	info, err := t.client.GetStreamInfo(ctx, ch, stream)
	if err != nil {
		return FPSCapability{}, wrapTPLinkErr("GetFPSCapability", err)
	}
	vcap, capErr := t.client.GetVideoCapability(ctx, ch, stream)
	if capErr == nil && vcap.MaxFPS > 0 {
		resChanged := width > 0 && height > 0 && (width != info.Width || height != info.Height)
		if resChanged || vcap.MaxFPS >= info.FPS {
			return FPSCapability{
				CurrentFPS: info.FPS,
				MaxFPS:     vcap.MaxFPS,
				Source:     "capability",
			}, nil
		}
		return safeFPSCapability(info.FPS, vcap.MaxFPS, nil), nil
	}
	return safeFPSCapability(info.FPS, 0, capErr), nil
}

func (t *tplinkCamera) Apply(ctx context.Context, profile Profile, emit func(StepResult)) []StepResult {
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
		for _, s := range profile.streams() {
			streamName := fmt.Sprintf("K%d %s", ch+1, streamLabel(s))
			if profile.SetCodec {
				add(t.applyCodec(ctx, ch, s, streamName, profile.Codec, profile.CodecProfile))
			}
			if profile.SetResolution {
				add(t.applyResolution(ctx, ch, s, streamName, profile.Width, profile.Height))
			}
			if profile.SetFPS {
				add(t.applyFPS(ctx, ch, s, streamName, profile.FPS))
			}
			if profile.SetGOP {
				add(t.applyGOP(ctx, ch, s, streamName, profile.GOP))
			}
			if profile.SetBitrate {
				add(t.applyBitrate(ctx, ch, s, streamName, profile.Bitrate, profile.BitrateMode))
			}
			if s == StreamMain && profile.SetSmartCodec {
				add(t.applySmartCodec(ctx, ch, s, profile.SmartCodec))
			}
			if s == StreamMain && profile.SetAudioAAC {
				add(StepResult{
					Step:   fmt.Sprintf("audio %s", streamName),
					OK:     true,
					Detail: "TP-Link Tapo/VIGI giữ nguyên audio G.711 gốc (Shinobi acodec=no 0% CPU)",
				})
			}
		}
		if profile.SetOSD && len(profile.OSDLines) > 0 {
			add(t.applyOSD(ctx, ch, profile.OSDLines))
		}
	}
	return steps
}

func (t *tplinkCamera) applyCodec(ctx context.Context, ch, stream int, streamName, codec, prof string) StepResult {
	step := StepResult{Step: fmt.Sprintf("codec %s", streamName)}
	want := normalizeTPLinkCodecLabel(codec)
	before, err := t.client.GetStreamInfo(ctx, ch, stream)
	if err == nil && strings.EqualFold(normalizeTPLinkCodecLabel(before.Compression), want) {
		step.OK = true
		step.Detail = fmt.Sprintf("đã ở %s từ trước, bỏ qua", before.Compression)
		return step
	}
	if err := t.client.SetStreamConfig(ctx, ch, stream, func(si *tplink.StreamInfo) {
		si.Compression = want
		if prof != "" {
			si.Profile = prof
		}
	}); err != nil {
		step.Err = wrapTPLinkErr("SetStreamConfig(codec)", err).Error()
		return step
	}
	after, err := t.client.GetStreamInfo(ctx, ch, stream)
	if err != nil {
		step.Err = err.Error()
		return step
	}
	if !strings.EqualFold(normalizeTPLinkCodecLabel(after.Compression), want) {
		step.Err = fmt.Sprintf("thiết bị vẫn giữ codec %s", after.Compression)
		return step
	}
	step.OK = true
	step.Detail = fmt.Sprintf("%s → %s", before.Compression, after.Compression)
	return step
}

func (t *tplinkCamera) applyResolution(ctx context.Context, ch, stream int, streamName string, w, h int) StepResult {
	step := StepResult{Step: fmt.Sprintf("độ phân giải %s", streamName)}
	before, err := t.client.GetStreamInfo(ctx, ch, stream)
	if err == nil && before.Width == w && before.Height == h {
		step.OK = true
		step.Detail = fmt.Sprintf("đã ở %dx%d từ trước, bỏ qua", w, h)
		return step
	}
	if err := t.client.SetStreamConfig(ctx, ch, stream, func(si *tplink.StreamInfo) {
		si.Width = w
		si.Height = h
	}); err != nil {
		step.Err = wrapTPLinkErr("SetStreamConfig(resolution)", err).Error()
		return step
	}
	after, err := t.client.GetStreamInfo(ctx, ch, stream)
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

func (t *tplinkCamera) applyFPS(ctx context.Context, ch, stream int, streamName string, requested int) StepResult {
	step := StepResult{Step: fmt.Sprintf("FPS %s", streamName)}
	if requested <= 0 {
		step.Err = "FPS phải lớn hơn 0"
		return step
	}
	before, err := t.client.GetStreamInfo(ctx, ch, stream)
	if err != nil {
		step.Err = err.Error()
		return step
	}
	target := requested
	if capInfo, cerr := t.GetFPSCapability(ctx, ch, stream, before.Width, before.Height, before.Compression); cerr == nil && capInfo.Source == "capability" && capInfo.MaxFPS > 0 && target > capInfo.MaxFPS {
		target = capInfo.MaxFPS
	}
	if before.FPS == target {
		step.OK = true
		step.Detail = fmt.Sprintf("đã ở %d fps từ trước, bỏ qua", target)
		return step
	}
	if err := t.client.SetStreamConfig(ctx, ch, stream, func(si *tplink.StreamInfo) {
		si.FPS = target
	}); err != nil {
		step.Err = wrapTPLinkErr("SetStreamConfig(fps)", err).Error()
		return step
	}
	after, err := t.client.GetStreamInfo(ctx, ch, stream)
	if err != nil {
		step.Err = err.Error()
		return step
	}
	step.OK = true
	step.Detail = fmt.Sprintf("%d → %d fps", before.FPS, after.FPS)
	return step
}

func (t *tplinkCamera) applyGOP(ctx context.Context, ch, stream int, streamName string, gop int) StepResult {
	step := StepResult{Step: fmt.Sprintf("GOP %s", streamName)}
	before, err := t.client.GetStreamInfo(ctx, ch, stream)
	if err == nil && before.GOP == gop {
		step.OK = true
		step.Detail = fmt.Sprintf("đã ở GOP %d từ trước, bỏ qua", gop)
		return step
	}
	if err := t.client.SetStreamConfig(ctx, ch, stream, func(si *tplink.StreamInfo) {
		si.GOP = gop
	}); err != nil {
		step.Err = wrapTPLinkErr("SetStreamConfig(gop)", err).Error()
		return step
	}
	after, err := t.client.GetStreamInfo(ctx, ch, stream)
	if err != nil {
		step.Err = err.Error()
		return step
	}
	step.OK = true
	step.Detail = fmt.Sprintf("GOP %d → %d", before.GOP, after.GOP)
	return step
}

func (t *tplinkCamera) applyBitrate(ctx context.Context, ch, stream int, streamName string, kbps int, mode string) StepResult {
	step := StepResult{Step: fmt.Sprintf("bitrate %s", streamName)}
	before, err := t.client.GetStreamInfo(ctx, ch, stream)
	if err == nil && before.BitRate == kbps && (mode == "" || strings.EqualFold(before.BitRateControl, mode)) {
		step.OK = true
		step.Detail = fmt.Sprintf("đã ở %d kbps (%s) từ trước, bỏ qua", kbps, before.BitRateControl)
		return step
	}
	if err := t.client.SetStreamConfig(ctx, ch, stream, func(si *tplink.StreamInfo) {
		si.BitRate = kbps
		if mode != "" {
			si.BitRateControl = strings.ToUpper(strings.TrimSpace(mode))
		}
	}); err != nil {
		step.Err = wrapTPLinkErr("SetStreamConfig(bitrate)", err).Error()
		return step
	}
	after, err := t.client.GetStreamInfo(ctx, ch, stream)
	if err != nil {
		step.Err = err.Error()
		return step
	}
	step.OK = true
	step.Detail = fmt.Sprintf("%d → %d kbps (%s)", before.BitRate, after.BitRate, after.BitRateControl)
	return step
}

func (t *tplinkCamera) applySmartCodec(ctx context.Context, ch, stream int, enable bool) StepResult {
	step := StepResult{Step: "smart codec"}
	before, err := t.client.GetStreamInfo(ctx, ch, stream)
	if err == nil && before.SmartCodec == enable {
		step.OK = true
		step.Detail = fmt.Sprintf("SmartCodec đã %v từ trước, bỏ qua", enable)
		return step
	}
	if t.client.IsONVIFOnly() {
		step.Err = wrapTPLinkErr("SmartCodec", tplink.ErrAuthorityDenied).Error()
		return step
	}
	if err := t.client.SetStreamConfig(ctx, ch, stream, func(si *tplink.StreamInfo) {
		si.SmartCodec = enable
	}); err != nil {
		step.Err = wrapTPLinkErr("SmartCodec", err).Error()
		return step
	}
	after, err := t.client.GetStreamInfo(ctx, ch, stream)
	if err != nil {
		step.Err = err.Error()
		return step
	}
	step.OK = true
	step.Detail = fmt.Sprintf("SmartCodec %v → %v", before.SmartCodec, after.SmartCodec)
	return step
}

func (t *tplinkCamera) applyOSD(ctx context.Context, ch int, lines []string) StepResult {
	step := StepResult{Step: fmt.Sprintf("OSD K%d", ch+1)}
	camName := t.device.ChannelName
	if camName == "" {
		camName = t.device.Name
	}
	expanded := make([]string, 0, len(lines))
	for _, l := range lines {
		expanded = append(expanded, strings.ReplaceAll(l, "{name}", camName))
	}
	n, err := t.SetOSDLines(ctx, ch, expanded, nil)
	if err != nil {
		step.Err = err.Error()
		return step
	}
	step.OK = true
	step.Detail = fmt.Sprintf("đã ghi %d dòng OSD", n)
	return step
}

func (t *tplinkCamera) ChangePassword(ctx context.Context, newUser, newPass string) error {
	if newPass == "" {
		return fmt.Errorf("tplink ChangePassword: new credential is required: %w", ErrInvalidParam)
	}
	return wrapTPLinkErr("ChangePassword", t.client.ChangeAdminPassword(ctx, strings.TrimSpace(newUser), newPass))
}

func (t *tplinkCamera) Snapshot(ctx context.Context, channel, stream int) ([]byte, error) {
	ch, err := t.tplinkChannel(channel)
	if err != nil {
		return nil, err
	}
	data, err := t.client.Snapshot(ctx, ch, stream)
	return data, wrapTPLinkErr("Snapshot", err)
}

func (t *tplinkCamera) ChannelInfo(ctx context.Context, channel int) (string, []string, []bool, bool, error) {
	ch, err := t.tplinkChannel(channel)
	if err != nil {
		return "", nil, nil, false, err
	}
	if err := t.ensurePlane(ctx); err != nil {
		return "", nil, nil, false, wrapTPLinkErr("ChannelInfo", err)
	}
	if !t.client.IsONVIFOnly() {
		name, lines, enabled, ok, serr := t.client.GetChannelOSD(ctx, ch)
		if serr == nil && ok {
			return name, lines, enabled, true, nil
		}
		if serr != nil && !errors.Is(serr, tplink.ErrUnsupported) {
			return "", nil, nil, false, wrapTPLinkErr("GetChannelOSD", serr)
		}
		return fmt.Sprintf("Channel %02d", ch+1), nil, nil, false, nil
	}
	ob, err := t.client.ONVIF(ctx)
	if err != nil {
		return "", nil, nil, false, wrapTPLinkErr("ONVIF", err)
	}
	chOSD, oerr := ob.GetChannelOSD(ctx, ch)
	if oerr != nil {
		if errors.Is(oerr, tplink.ErrUnsupported) {
			return fmt.Sprintf("Channel %02d", ch+1), nil, nil, false, nil
		}
		return "", nil, nil, false, wrapTPLinkErr("GetChannelOSD(ONVIF)", oerr)
	}
	if chOSD.Plain != nil {
		nm := chOSD.Plain.PlainText
		return nm, []string{nm}, []bool{strings.TrimSpace(nm) != ""}, true, nil
	}
	return fmt.Sprintf("Channel %02d", ch+1), nil, nil, false, nil
}

func (t *tplinkCamera) SetChannelName(ctx context.Context, channel int, name string) error {
	ch, err := t.tplinkChannel(channel)
	if err != nil {
		return err
	}
	if err := t.ensurePlane(ctx); err != nil {
		return wrapTPLinkErr("SetChannelName", err)
	}
	if !t.client.IsONVIFOnly() {
		return wrapTPLinkErr("SetChannelName", t.client.SetChannelName(ctx, ch, name))
	}
	ob, err := t.client.ONVIF(ctx)
	if err != nil {
		return wrapTPLinkErr("ONVIF", err)
	}
	txt := name
	return wrapTPLinkErr("SetChannelName(ONVIF)", ob.SetChannelOSD(ctx, ch, tplink.ONVIFOSDUpdate{PlainText: &txt}))
}

func (t *tplinkCamera) SetOSDLines(ctx context.Context, channel int, lines []string, enabled []bool) (int, error) {
	ch, err := t.tplinkChannel(channel)
	if err != nil {
		return 0, err
	}
	if len(lines) == 0 {
		return 0, nil
	}
	if err := t.ensurePlane(ctx); err != nil {
		return 0, wrapTPLinkErr("SetOSDLines", err)
	}
	if !t.client.IsONVIFOnly() {
		n, serr := t.client.SetOSDLines(ctx, ch, lines, enabled)
		return n, wrapTPLinkErr("SetOSDLines", serr)
	}
	ob, err := t.client.ONVIF(ctx)
	if err != nil {
		return 0, wrapTPLinkErr("ONVIF", err)
	}
	txt := strings.TrimSpace(lines[0])
	if len(enabled) > 0 && !enabled[0] {
		txt = ""
	}
	if err := ob.SetChannelOSD(ctx, ch, tplink.ONVIFOSDUpdate{PlainText: &txt}); err != nil {
		return 0, wrapTPLinkErr("SetOSDLines(ONVIF)", err)
	}
	return 1, nil
}

func (t *tplinkCamera) Reboot(ctx context.Context) error {
	return wrapTPLinkErr("Reboot", t.client.Reboot(ctx))
}

func (t *tplinkCamera) GetStorageInfo(ctx context.Context) ([]dahua.StorageDevice, error) {
	devs, err := t.client.GetStorageInfo(ctx)
	return devs, wrapTPLinkErr("GetStorageInfo", err)
}

func (t *tplinkCamera) FormatStorage(ctx context.Context, name string) error {
	if strings.TrimSpace(name) == "" {
		return fmt.Errorf("tplink FormatStorage: disk id/name is required: %w", ErrInvalidParam)
	}
	return wrapTPLinkErr("FormatStorage", t.client.FormatStorage(ctx, name))
}

func (t *tplinkCamera) GetRemoteDevices(ctx context.Context) ([]dahua.RemoteChannel, error) {
	devs, err := t.client.GetRemoteDevices(ctx)
	return devs, wrapTPLinkErr("GetRemoteDevices", err)
}

func (t *tplinkCamera) FindRecordings(ctx context.Context, channel int, start, end time.Time) ([]dahua.Recording, error) {
	ch, err := t.tplinkChannel(channel)
	if err != nil {
		return nil, err
	}
	recs, err := t.client.FindRecordings(ctx, ch, start, end)
	return recs, wrapTPLinkErr("FindRecordings", err)
}

func (t *tplinkCamera) StreamPlayback(ctx context.Context, w io.Writer, channel int, start, end time.Time) error {
	ch, err := t.tplinkChannel(channel)
	if err != nil {
		return err
	}
	return wrapTPLinkErr("StreamPlayback", t.client.StreamPlaybackFast(ctx, w, ch, start, end))
}

func (t *tplinkCamera) StreamPlaybackFast(ctx context.Context, w io.Writer, channel int, start, end time.Time) error {
	ch, err := t.tplinkChannel(channel)
	if err != nil {
		return err
	}
	return wrapTPLinkErr("StreamPlaybackFast", t.client.StreamPlaybackFast(ctx, w, ch, start, end))
}

func (t *tplinkCamera) StreamNative(ctx context.Context, w io.Writer, channel int, start, end time.Time) error {
	ch, err := t.tplinkChannel(channel)
	if err != nil {
		return err
	}
	return wrapTPLinkErr("StreamNative", t.client.StreamNative(ctx, w, ch, start, end))
}

// ============================================================================
// PictureSettings (Dual-Plane: stok `image` / ONVIF Imaging)
// ============================================================================

func tplinkDayNightToCode(mode string) int {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "day", "color", "on", "0":
		return 0
	case "night", "bw", "blackwhite", "off", "2":
		return 2
	default:
		return 1 // auto
	}
}

func tplinkCodeToDayNightStok(v any) (string, bool) {
	if s, ok := v.(string); ok {
		switch strings.ToLower(strings.TrimSpace(s)) {
		case "day", "color", "0":
			return "day", true
		case "auto", "1":
			return "auto", true
		case "night", "bw", "b&w", "blackwhite", "2":
			return "night", true
		}
	}
	if n, ok := toIntClamped(v, 0, 2); ok {
		switch n {
		case 0:
			return "day", true
		case 2:
			return "night", true
		default:
			return "auto", true
		}
	}
	return "", false
}

func tplinkCodeToDayNightONVIF(v any) (string, bool) {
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

func tplinkStokOn(s string) bool {
	low := strings.ToLower(strings.TrimSpace(s))
	return low == "on" || low == "center" || low == "true" || low == "1" || low == "auto"
}

func tplinkStokPictureToMaps(p tplink.ImageConfig) (color, options map[string]any) {
	color = map[string]any{
		"Brightness": p.Luma,
		"Contrast":   p.Contrast,
		"Saturation": p.Chroma,
		"Sharpness":  p.Sharpness,
		"Hue":        p.Hue,
	}
	wdrEn := 0
	if tplinkStokOn(p.WDR) {
		wdrEn = 1
	}
	blcMode := 0
	switch {
	case tplinkStokOn(p.WDR):
		blcMode = 3
	case tplinkStokOn(p.HLC):
		blcMode = 2
	case tplinkStokOn(p.BLC):
		blcMode = 1
	}
	afCode := 0
	switch strings.ToLower(strings.TrimSpace(p.Antiflicker)) {
	case "60hz", "60":
		afCode = 1
	case "off", "none":
		afCode = 2
	}
	wbCode := 13
	if strings.EqualFold(p.WBType, "manual") {
		wbCode = 0
	}
	nrMode := 0
	if tplinkStokOn(p.DNRType) {
		nrMode = 1
	}
	rot, _ := strconv.Atoi(strings.TrimSpace(p.RotateType))
	options = map[string]any{
		"Flip":             tplinkStokOn(p.FlipType),
		"Mirror":           tplinkStokOn(p.MirrorType),
		"Rotation":         rot,
		"DayNightColor":    tplinkDayNightToCode(p.DayNightMode),
		"NightVisionMode":  p.NightVisionMode,
		"WDREnable":        wdrEn,
		"WDRLevel":         p.WDRLevel,
		"BacklightMode":    blcMode,
		"SmartIR":          tplinkStokOn(p.SmartIR),
		"SmartIRLevel":     p.SmartIRLevel,
		"AntiFlicker":      afCode,
		"WhiteBalance":     wbCode,
		"WhiteBalanceRed":  p.WBRed,
		"WhiteBalanceBlue": p.WBBlue,
		"NoiseReduceMode":  nrMode,
		"NoiseReduceLevel": p.DNRLevel,
		"DefogEnable":      tplinkStokOn(p.Defog),
		"DefogLevel":       p.DefogLevel,
		"ExposureMode":     p.ExpType,
	}
	return color, options
}

func tplinkONVIFPictureToMaps(img tplink.ONVIFImagingSettings) (color, options map[string]any) {
	color = map[string]any{}
	if img.HasBrightness {
		color["Brightness"] = int(math.Round(img.Brightness))
	}
	if img.HasContrast {
		color["Contrast"] = int(math.Round(img.Contrast))
	}
	if img.HasColorSaturation {
		color["Saturation"] = int(math.Round(img.ColorSaturation))
	}
	if img.HasSharpness {
		color["Sharpness"] = int(math.Round(img.Sharpness))
	}
	options = map[string]any{}
	if img.IrCutFilter != "" {
		options["DayNightColor"] = tplinkDayNightToCode(img.IrCutFilter)
	}
	if img.WideDynamicRange != nil {
		wdrEn := 0
		if strings.EqualFold(img.WideDynamicRange.Mode, "ON") {
			wdrEn = 1
		}
		options["WDREnable"] = wdrEn
		options["WDRLevel"] = int(math.Round(img.WideDynamicRange.Level))
	}
	if img.BacklightCompensation != nil {
		blc := 0
		if strings.EqualFold(img.BacklightCompensation.Mode, "ON") {
			blc = 1
		}
		options["BacklightMode"] = blc
		options["BacklightLevel"] = int(math.Round(img.BacklightCompensation.Level))
	}
	if img.WhiteBalance != nil {
		wbCode := 13
		if strings.EqualFold(img.WhiteBalance.Mode, "MANUAL") {
			wbCode = 0
		}
		options["WhiteBalance"] = wbCode
		options["WhiteBalanceRed"] = int(math.Round(img.WhiteBalance.CrGain))
		options["WhiteBalanceBlue"] = int(math.Round(img.WhiteBalance.CbGain))
	}
	return color, options
}

func (t *tplinkCamera) GetPicture(ctx context.Context, channel int) (map[string]any, map[string]any, error) {
	ch, err := t.tplinkChannel(channel)
	if err != nil {
		return nil, nil, err
	}
	if err := t.ensurePlane(ctx); err != nil {
		return nil, nil, wrapTPLinkErr("GetPicture", err)
	}
	if !t.client.IsONVIFOnly() {
		cfg, serr := t.client.GetImageConfig(ctx, ch)
		if serr != nil {
			return nil, nil, wrapTPLinkErr("GetImageConfig", serr)
		}
		col, opts := tplinkStokPictureToMaps(cfg)
		return col, opts, nil
	}
	ob, err := t.client.ONVIF(ctx)
	if err != nil {
		return nil, nil, wrapTPLinkErr("ONVIF", err)
	}
	img, oerr := ob.GetImaging(ctx, ch)
	if oerr != nil {
		return nil, nil, wrapTPLinkErr("GetImaging(ONVIF)", oerr)
	}
	col, opts := tplinkONVIFPictureToMaps(img)
	return col, opts, nil
}

func (t *tplinkCamera) SetPicture(ctx context.Context, channel int, colorChanges, optionsChanges map[string]any) (map[string]any, map[string]any, error) {
	ch, err := t.tplinkChannel(channel)
	if err != nil {
		return nil, nil, err
	}
	if err := t.ensurePlane(ctx); err != nil {
		return nil, nil, wrapTPLinkErr("SetPicture", err)
	}
	if !t.client.IsONVIFOnly() {
		cur, serr := t.client.GetImageConfig(ctx, ch)
		if serr != nil {
			return nil, nil, wrapTPLinkErr("GetImageConfig", serr)
		}
		if colorChanges != nil {
			if v, ok := colorChanges["Brightness"]; ok {
				if n, valid := toIntClamped(v, 0, 100); valid {
					cur.Luma = n
				}
			}
			if v, ok := colorChanges["Contrast"]; ok {
				if n, valid := toIntClamped(v, 0, 100); valid {
					cur.Contrast = n
				}
			}
			if v, ok := colorChanges["Saturation"]; ok {
				if n, valid := toIntClamped(v, 0, 100); valid {
					cur.Chroma = n
				}
			}
			if v, ok := colorChanges["Sharpness"]; ok {
				if n, valid := toIntClamped(v, 0, 100); valid {
					cur.Sharpness = n
				}
			}
			if v, ok := colorChanges["Hue"]; ok {
				if n, valid := toIntClamped(v, 0, 100); valid {
					cur.Hue = n
				}
			}
		}
		if optionsChanges != nil {
			if v, ok := optionsChanges["Flip"]; ok {
				if b, valid := toBoolValue(v); valid {
					if b {
						cur.FlipType = "center"
					} else {
						cur.FlipType = "off"
					}
				}
			}
			if v, ok := optionsChanges["Mirror"]; ok {
				if b, valid := toBoolValue(v); valid {
					if b {
						cur.MirrorType = "on"
					} else {
						cur.MirrorType = "off"
					}
				}
			}
			if v, ok := optionsChanges["Rotation"]; ok {
				if n, valid := toIntClamped(v, 0, 270); valid {
					if n == 0 {
						cur.RotateType = "off"
					} else {
						cur.RotateType = strconv.Itoa(n)
					}
				}
			}
			if v, ok := optionsChanges["DayNightColor"]; ok {
				if mode, valid := tplinkCodeToDayNightStok(v); valid {
					cur.DayNightMode = mode
				}
			}
			if v, ok := optionsChanges["WDREnable"]; ok {
				if code, valid := parseWDREnableCode(v); valid {
					if code > 0 {
						cur.WDR = "on"
					} else {
						cur.WDR = "off"
					}
				}
			}
			if v, ok := optionsChanges["WDRLevel"]; ok {
				if n, valid := toIntClamped(v, 0, 100); valid {
					cur.WDRLevel = n
				}
			}
			if v, ok := optionsChanges["BacklightMode"]; ok {
				if code, valid := parseBacklightModeCode(v); valid {
					cur.BLC, cur.HLC, cur.WDR = "off", "off", "off"
					switch code {
					case 1:
						cur.BLC = "on"
					case 2:
						cur.HLC = "on"
					case 3:
						cur.WDR = "on"
					}
				}
			}
			if v, ok := optionsChanges["SmartIR"]; ok {
				if b, valid := toBoolValue(v); valid {
					if b {
						cur.SmartIR = "on"
					} else {
						cur.SmartIR = "off"
					}
				}
			}
			if v, ok := optionsChanges["SmartIRLevel"]; ok {
				if n, valid := toIntClamped(v, 0, 100); valid {
					cur.SmartIRLevel = n
				}
			}
			if v, ok := optionsChanges["AntiFlicker"]; ok {
				if code, valid := parseAntiFlickerCode(v); valid {
					switch code {
					case 1:
						cur.Antiflicker = "60Hz"
					case 2:
						cur.Antiflicker = "off"
					default:
						cur.Antiflicker = "50Hz"
					}
				}
			}
			if v, ok := optionsChanges["WhiteBalance"]; ok {
				if s, isStr := v.(string); isStr && strings.EqualFold(strings.TrimSpace(s), "manual") {
					cur.WBType = "manual"
				} else if n, valid := toIntClamped(v, 0, 16); valid && n == 0 {
					cur.WBType = "manual"
				} else {
					cur.WBType = "auto"
				}
			}
			if v, ok := optionsChanges["WhiteBalanceRed"]; ok {
				if n, valid := toIntClamped(v, 0, 100); valid {
					cur.WBRed = n
				}
			}
			if v, ok := optionsChanges["WhiteBalanceBlue"]; ok {
				if n, valid := toIntClamped(v, 0, 100); valid {
					cur.WBBlue = n
				}
			}
			if v, ok := optionsChanges["NoiseReduceMode"]; ok {
				if code, valid := parseNoiseReduceModeCode(v); valid {
					if code > 0 {
						cur.DNRType = "on"
					} else {
						cur.DNRType = "off"
					}
				}
			}
			if v, ok := optionsChanges["NoiseReduceLevel"]; ok {
				if n, valid := toIntClamped(v, 0, 100); valid {
					cur.DNRLevel = n
					if n > 0 {
						cur.DNRType = "on"
					}
				}
			}
			if v, ok := optionsChanges["DefogEnable"]; ok {
				if b, valid := toBoolValue(v); valid {
					if b {
						cur.Defog = "on"
					} else {
						cur.Defog = "off"
					}
				}
			}
			if v, ok := optionsChanges["DefogLevel"]; ok {
				if n, valid := toIntClamped(v, 0, 100); valid {
					cur.DefogLevel = n
				}
			}
		}
		if err := t.client.SetImageConfig(ctx, ch, cur); err != nil {
			return nil, nil, wrapTPLinkErr("SetImageConfig", err)
		}
		return t.GetPicture(ctx, channel)
	}

	// Plane 2: ONVIF Imaging.
	ob, err := t.client.ONVIF(ctx)
	if err != nil {
		return nil, nil, wrapTPLinkErr("ONVIF", err)
	}
	var upd tplink.ONVIFImagingUpdate
	if colorChanges != nil {
		if v, ok := colorChanges["Brightness"]; ok {
			if n, valid := toIntClamped(v, 0, 100); valid {
				f := float64(n)
				upd.Brightness = &f
			}
		}
		if v, ok := colorChanges["Contrast"]; ok {
			if n, valid := toIntClamped(v, 0, 100); valid {
				f := float64(n)
				upd.Contrast = &f
			}
		}
		if v, ok := colorChanges["Saturation"]; ok {
			if n, valid := toIntClamped(v, 0, 100); valid {
				f := float64(n)
				upd.ColorSaturation = &f
			}
		}
		if v, ok := colorChanges["Sharpness"]; ok {
			if n, valid := toIntClamped(v, 0, 100); valid {
				f := float64(n)
				upd.Sharpness = &f
			}
		}
	}
	if optionsChanges != nil {
		if v, ok := optionsChanges["DayNightColor"]; ok {
			if mode, valid := tplinkCodeToDayNightONVIF(v); valid {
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
				f := float64(n)
				upd.WDRLevel = &f
			}
		}
	}
	if err := ob.SetImaging(ctx, ch, upd); err != nil {
		return nil, nil, wrapTPLinkErr("SetImaging(ONVIF)", err)
	}
	return t.GetPicture(ctx, channel)
}

func (t *tplinkCamera) GetPictureCaps(ctx context.Context, channel int) (map[string]any, error) {
	ch, err := t.tplinkChannel(channel)
	if err != nil {
		return nil, err
	}
	if err := t.ensurePlane(ctx); err != nil {
		return nil, wrapTPLinkErr("GetPictureCaps", err)
	}
	if t.client.IsStokAuthed() {
		return map[string]any{
			"colorMax":        100,
			"SetColor":        "true",
			"Sharpness":       "true",
			"Hue":             "true",
			"Flip":            "true",
			"Mirror":          "true",
			"Rotate90":        "true",
			"DayNightColor":   "true",
			"WDREnable":       "true",
			"BacklightMode":   "true",
			"HLC":             "true",
			"SmartIR":         "true",
			"AntiFlicker":     "true",
			"WhiteBalance":    "true",
			"NoiseReduceMode": "true",
			"Defog":           "true",
			"ExposureMode":    "true",
			"NightOptions":    "true",
		}, nil
	}
	ob, err := t.client.ONVIF(ctx)
	if err != nil {
		return nil, wrapTPLinkErr("ONVIF", err)
	}
	opts, oerr := ob.GetImagingOptions(ctx, ch)
	if oerr != nil {
		return nil, wrapTPLinkErr("GetImagingOptions(ONVIF)", oerr)
	}
	colorMax := 100
	if opts.Brightness != nil && opts.Brightness.Max > 0 {
		colorMax = int(math.Round(opts.Brightness.Max))
	}
	return map[string]any{
		"colorMax":        colorMax,
		"SetColor":        tplinkBoolStr(opts.Brightness != nil || opts.Contrast != nil || opts.ColorSaturation != nil),
		"Sharpness":       tplinkBoolStr(opts.Sharpness != nil),
		"Hue":             "false",
		"Flip":            "false",
		"Mirror":          "false",
		"Rotate90":        "false",
		"DayNightColor":   tplinkBoolStr(len(opts.IrCutFilterModes) > 0),
		"WDREnable":       tplinkBoolStr(len(opts.WDRModes) > 0),
		"BacklightMode":   tplinkBoolStr(len(opts.BacklightModes) > 0),
		"HLC":             "false",
		"SmartIR":         "false",
		"AntiFlicker":     "false",
		"WhiteBalance":    tplinkBoolStr(len(opts.WhiteBalanceModes) > 0),
		"NoiseReduceMode": "false",
		"Defog":           "false",
		"ExposureMode":    "false",
		"NightOptions":    "false",
	}, nil
}

// ============================================================================
// NetworkSettings (Dual-Plane: stok `network`/`wlan` / ONVIF Network)
// ============================================================================

func (t *tplinkCamera) GetNetworkConfig(ctx context.Context) (dahua.NetworkConfig, error) {
	if err := t.ensurePlane(ctx); err != nil {
		return dahua.NetworkConfig{}, wrapTPLinkErr("GetNetworkConfig", err)
	}
	if !t.client.IsONVIFOnly() {
		wan, _, err := t.client.GetNetwork(ctx)
		if err != nil {
			return dahua.NetworkConfig{}, wrapTPLinkErr("GetNetwork", err)
		}
		ifName := wan.Interface
		if ifName == "" {
			ifName = "eth0"
		}
		dns := make([]string, 0, 2)
		if wan.DNS1 != "" {
			dns = append(dns, wan.DNS1)
		}
		if wan.DNS2 != "" {
			dns = append(dns, wan.DNS2)
		}
		out := dahua.NetworkConfig{
			DefaultInterface: ifName,
			Interfaces: map[string]map[string]any{
				ifName: {
					"DhcpEnable":      wan.DHCP,
					"IPAddress":       wan.IP,
					"SubnetMask":      wan.Mask,
					"DefaultGateway":  wan.Gateway,
					"DnsServers":      dns,
					"MTU":             wan.MTU,
					"PhysicalAddress": wan.MAC,
				},
			},
		}
		if wifi, werr := t.client.GetWiFi(ctx); werr == nil && wifi.IP != "" {
			out.Interfaces["wlan0"] = map[string]any{
				"DhcpEnable":      wan.DHCP,
				"IPAddress":       wifi.IP,
				"SubnetMask":      wan.Mask,
				"DefaultGateway":  wan.Gateway,
				"DnsServers":      dns,
				"PhysicalAddress": wifi.BSSID,
			}
		}
		return out, nil
	}

	ob, err := t.client.ONVIF(ctx)
	if err != nil {
		return dahua.NetworkConfig{}, wrapTPLinkErr("ONVIF", err)
	}
	ifaces, err := ob.GetNetworkInterfaces(ctx)
	if err != nil {
		return dahua.NetworkConfig{}, wrapTPLinkErr("GetNetworkInterfaces(ONVIF)", err)
	}
	dnsServers, _ := ob.GetDNS(ctx)
	gws, _ := ob.GetDefaultGateway(ctx)
	gw := ""
	if len(gws) > 0 {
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

func (t *tplinkCamera) SetStaticIP(ctx context.Context, iface string, dhcpEnable bool, ip, mask, gateway string, dns []string) error {
	ip = strings.TrimSpace(ip)
	mask = strings.TrimSpace(mask)
	gateway = strings.TrimSpace(gateway)

	if !dhcpEnable {
		if !validTPLinkIPv4(ip) {
			return fmt.Errorf("tplink SetStaticIP: invalid IPv4 address %q: %w", ip, ErrInvalidParam)
		}
		if !validTPLinkIPv4(mask) {
			return fmt.Errorf("tplink SetStaticIP: invalid IPv4 subnet mask %q: %w", mask, ErrInvalidParam)
		}
		if gateway != "" && !validTPLinkIPv4(gateway) {
			return fmt.Errorf("tplink SetStaticIP: invalid IPv4 gateway %q: %w", gateway, ErrInvalidParam)
		}
	}
	cleanDNS := make([]string, 0, len(dns))
	for _, d := range dns {
		d = strings.TrimSpace(d)
		if d == "" {
			continue
		}
		if !validTPLinkIPv4(d) {
			return fmt.Errorf("tplink SetStaticIP: invalid IPv4 DNS %q: %w", d, ErrInvalidParam)
		}
		cleanDNS = append(cleanDNS, d)
	}

	if err := t.ensurePlane(ctx); err != nil {
		return wrapTPLinkErr("SetStaticIP", err)
	}
	if !t.client.IsONVIFOnly() {
		cur, _, err := t.client.GetNetwork(ctx)
		if err != nil {
			return wrapTPLinkErr("GetNetwork", err)
		}
		cur.DHCP = dhcpEnable
		if !dhcpEnable {
			cur.IP = ip
			cur.Mask = mask
			if gateway != "" {
				cur.Gateway = gateway
			}
		}
		if len(cleanDNS) >= 1 {
			cur.DNS1 = cleanDNS[0]
		}
		if len(cleanDNS) >= 2 {
			cur.DNS2 = cleanDNS[1]
		}
		return wrapTPLinkErr("SetNetworkWAN", t.client.SetNetworkWAN(ctx, cur))
	}

	ob, err := t.client.ONVIF(ctx)
	if err != nil {
		return wrapTPLinkErr("ONVIF", err)
	}
	dhcp := dhcpEnable
	upd := tplink.ONVIFNetworkInterfaceUpdate{
		Token: strings.TrimSpace(iface),
		DHCP:  &dhcp,
	}
	if !dhcpEnable {
		upd.Address = ip
		upd.SubnetMask = mask
	}
	if _, err := ob.SetNetworkInterface(ctx, upd); err != nil {
		return wrapTPLinkErr("SetNetworkInterface(ONVIF)", err)
	}
	if !dhcpEnable && gateway != "" {
		if err := ob.SetDefaultGateway(ctx, []string{gateway}); err != nil {
			return wrapTPLinkErr("SetDefaultGateway(ONVIF)", err)
		}
	}
	if len(cleanDNS) > 0 {
		if err := ob.SetDNS(ctx, cleanDNS); err != nil {
			return wrapTPLinkErr("SetDNS(ONVIF)", err)
		}
	}
	return nil
}

func (t *tplinkCamera) GetWiFiConfig(ctx context.Context) (map[string]map[string]any, error) {
	st, err := t.client.GetWiFi(ctx)
	if err != nil {
		return nil, wrapTPLinkErr("GetWiFi", err)
	}
	iface := st.Interface
	if iface == "" {
		iface = "wlan0"
	}
	// Security invariant: NEVER include Wi-Fi PSK/password in GetWiFiConfig output.
	return map[string]map[string]any{
		iface: {
			"Enable":      st.Enabled,
			"Connected":   st.Connected,
			"SSID":        st.SSID,
			"BSSID":       st.BSSID,
			"AuthMode":    st.AuthMode,
			"Encryption":  st.Encryption,
			"LinkQuality": st.LinkQuality,
			"SignalRSSI":  st.SignalRSSI,
			"IPAddress":   st.IP,
		},
	}, nil
}

func (t *tplinkCamera) SetWiFiConfig(ctx context.Context, _, ssid, cred, encryption string) error {
	if strings.TrimSpace(ssid) == "" {
		return fmt.Errorf("tplink SetWiFiConfig: SSID is required: %w", ErrInvalidParam)
	}
	return wrapTPLinkErr("SetWiFi", t.client.SetWiFi(ctx, ssid, cred, encryption))
}

func (t *tplinkCamera) ScanWiFi(ctx context.Context) ([]dahua.WiFiAP, error) {
	aps, err := t.client.ScanWiFi(ctx)
	return aps, wrapTPLinkErr("ScanWiFi", err)
}

// ============================================================================
// AutoRebootConfig (`auto_reboot.common`)
// ============================================================================

var tplinkWeekdayToDahua = map[string]int{
	"everyday":  0,
	"daily":     0,
	"sun":       0,
	"sunday":    0,
	"mon":       1,
	"monday":    1,
	"tue":       2,
	"tuesday":   2,
	"wed":       3,
	"wednesday": 3,
	"thu":       4,
	"thursday":  4,
	"fri":       5,
	"friday":    5,
	"sat":       6,
	"saturday":  6,
}

var tplinkDahuaDayToName = [7]string{
	"Everyday", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat",
}

func (t *tplinkCamera) GetAutoReboot(ctx context.Context) (dahua.AutoReboot, error) {
	cfg, err := t.client.GetAutoReboot(ctx)
	if err != nil {
		return dahua.AutoReboot{}, wrapTPLinkErr("GetAutoReboot", err)
	}
	day := dahua.AutoRebootEveryday
	if d, ok := tplinkWeekdayToDahua[strings.ToLower(strings.TrimSpace(cfg.Day))]; ok {
		day = d
	}
	hour, minute := 3, 0
	if parts := strings.Split(strings.TrimSpace(cfg.Time), ":"); len(parts) >= 2 {
		if h, herr := strconv.Atoi(strings.TrimSpace(parts[0])); herr == nil && h >= 0 && h <= 23 {
			hour = h
		}
		if m, merr := strconv.Atoi(strings.TrimSpace(parts[1])); merr == nil && m >= 0 && m <= 59 {
			minute = m
		}
	}
	return dahua.AutoReboot{
		Enable: cfg.Enabled,
		Day:    day,
		Hour:   hour,
		Minute: minute,
	}, nil
}

func (t *tplinkCamera) SetAutoReboot(ctx context.Context, ar dahua.AutoReboot) error {
	if ar.Day < 0 || ar.Day > 6 {
		return fmt.Errorf("tplink SetAutoReboot: day %d out of range [0..6]: %w", ar.Day, ErrInvalidParam)
	}
	if ar.Hour < 0 || ar.Hour > 23 {
		return fmt.Errorf("tplink SetAutoReboot: hour %d out of range [0..23]: %w", ar.Hour, ErrInvalidParam)
	}
	if ar.Minute < 0 || ar.Minute > 59 {
		return fmt.Errorf("tplink SetAutoReboot: minute %d out of range [0..59]: %w", ar.Minute, ErrInvalidParam)
	}
	return wrapTPLinkErr("SetAutoReboot", t.client.SetAutoReboot(ctx, tplink.AutoRebootConfig{
		Enabled: ar.Enable,
		Day:     tplinkDahuaDayToName[ar.Day],
		Time:    fmt.Sprintf("%02d:%02d", ar.Hour, ar.Minute),
	}))
}

// ============================================================================
// DeviceTimeConfig (Dual-Plane: stok `system` / ONVIF DateTime+NTP)
// ============================================================================

func formatTPLinkUTCOffset(offsetMin int) string {
	sign := "+"
	absMin := offsetMin
	if absMin < 0 {
		sign = "-"
		absMin = -absMin
	}
	return fmt.Sprintf("UTC%s%02d:%02d", sign, absMin/60, absMin%60)
}

func (t *tplinkCamera) GetTimeConfig(ctx context.Context) (dahua.TimeConfig, error) {
	if err := t.ensurePlane(ctx); err != nil {
		return dahua.TimeConfig{}, wrapTPLinkErr("GetTimeConfig", err)
	}
	if !t.client.IsONVIFOnly() {
		tc, err := t.client.GetClockAndTime(ctx)
		if err != nil {
			return dahua.TimeConfig{}, wrapTPLinkErr("GetClockAndTime", err)
		}
		offMin, _ := parseTVTTimezoneOffsetMin(tc.Timezone)
		tzDesc := tc.Timezone
		if tzDesc == "" {
			tzDesc = formatTPLinkUTCOffset(offMin)
		}
		var beg, end *DSTTimePointInfo
		if tc.DSTStartMonth > 0 {
			beg = &DSTTimePointInfo{
				Month:    tc.DSTStartMonth - 1,
				WeekNo:   tc.DSTStartWeek,
				WeekDate: tc.DSTStartDay,
				Hour:     tc.DSTStartHour,
			}
		}
		if tc.DSTEndMonth > 0 {
			end = &DSTTimePointInfo{
				Month:    tc.DSTEndMonth - 1,
				WeekNo:   tc.DSTEndWeek,
				WeekDate: tc.DSTEndDay,
				Hour:     tc.DSTEndHour,
			}
		}
		return dahua.TimeConfig{
			CurrentTime:  tc.CurrentTime,
			NTPEnable:    strings.EqualFold(tc.TimingMode, "ntp"),
			NTPAddress:   tc.NTPServer,
			NTPPort:      tc.NTPPort,
			TimeZone:     offMin / 60,
			TimeZoneDesc: tzDesc,
			ZoneAndDST: &dahua.ZoneAndDST{
				TimeZoneIndex: offMin / 60,
				DSTEnable:     tc.DSTEnabled,
				DSTBiasMin:    tc.DSTOffsetMin,
				DSTStart:      infoDSTPointToDahua(beg),
				DSTEnd:        infoDSTPointToDahua(end),
			},
		}, nil
	}

	ob, err := t.client.ONVIF(ctx)
	if err != nil {
		return dahua.TimeConfig{}, wrapTPLinkErr("ONVIF", err)
	}
	dt, err := ob.GetSystemDateAndTime(ctx)
	if err != nil {
		return dahua.TimeConfig{}, wrapTPLinkErr("GetSystemDateAndTime(ONVIF)", err)
	}
	offMin := dt.OffsetMinutes
	if offMin == 0 && dt.POSIXTZ != "" {
		if parsed, ok := parseTVTTimezoneOffsetMin(dt.POSIXTZ); ok {
			offMin = parsed
		}
	}
	curTime := ""
	if !dt.LocalTime.IsZero() {
		curTime = dt.LocalTime.Format("2006-01-02 15:04:05")
	} else if !dt.UTCTime.IsZero() {
		curTime = dt.UTCTime.Format("2006-01-02 15:04:05")
	}
	ntpAddr, ntpPort := "", 0
	if servers, nerr := ob.GetNTP(ctx); nerr == nil && len(servers) > 0 {
		ntpAddr, ntpPort = servers[0], 123
	}
	tzDesc := dt.POSIXTZ
	if tzDesc == "" {
		tzDesc = formatTPLinkUTCOffset(offMin)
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

func (t *tplinkCamera) SetTimeConfig(ctx context.Context, cfg dahua.TimeConfig) error {
	var parsedTime time.Time
	hasTime := false
	if raw := strings.TrimSpace(cfg.CurrentTime); raw != "" {
		pt, err := parseDeviceDateTime(raw)
		if err != nil {
			return fmt.Errorf("tplink SetTimeConfig: %v: %w", err, ErrInvalidParam)
		}
		parsedTime = pt
		hasTime = true
	}

	if err := t.ensurePlane(ctx); err != nil {
		return wrapTPLinkErr("SetTimeConfig", err)
	}
	if !t.client.IsONVIFOnly() {
		cur, err := t.client.GetClockAndTime(ctx)
		if err != nil {
			return wrapTPLinkErr("GetClockAndTime", err)
		}
		if cfg.NTPEnable {
			cur.TimingMode = "ntp"
		} else {
			cur.TimingMode = "manual"
		}
		if strings.TrimSpace(cfg.NTPAddress) != "" {
			cur.NTPServer = strings.TrimSpace(cfg.NTPAddress)
		}
		if cfg.NTPPort > 0 {
			cur.NTPPort = cfg.NTPPort
		}
		if hasTime {
			cur.UnixTime = parsedTime.UTC().Unix()
			cur.CurrentTime = parsedTime.Format("2006-01-02 15:04:05")
		}
		if strings.TrimSpace(cfg.TimeZoneDesc) != "" {
			cur.Timezone = strings.TrimSpace(cfg.TimeZoneDesc)
		} else if cfg.TimeZone >= -12 && cfg.TimeZone <= 14 && (cfg.TimeZone != 0 || cur.Timezone == "") {
			cur.Timezone = formatTPLinkUTCOffset(cfg.TimeZone * 60)
		}
		if cfg.ZoneAndDST != nil {
			cur.DSTEnabled = cfg.ZoneAndDST.DSTEnable
			if cfg.ZoneAndDST.DSTBiasMin > 0 {
				cur.DSTOffsetMin = cfg.ZoneAndDST.DSTBiasMin
			}
		}
		return wrapTPLinkErr("SetClockAndTime", t.client.SetClockAndTime(ctx, cur))
	}

	ob, err := t.client.ONVIF(ctx)
	if err != nil {
		return wrapTPLinkErr("ONVIF", err)
	}
	if cfg.NTPEnable && strings.TrimSpace(cfg.NTPAddress) != "" {
		if err := ob.SetNTP(ctx, []string{strings.TrimSpace(cfg.NTPAddress)}); err != nil {
			return wrapTPLinkErr("SetNTP(ONVIF)", err)
		}
	}
	dtType := "Manual"
	if cfg.NTPEnable {
		dtType = "NTP"
	}
	upd := tplink.ONVIFDateTimeUpdate{DateTimeType: dtType}
	if cfg.ZoneAndDST != nil {
		dst := cfg.ZoneAndDST.DSTEnable
		upd.DaylightSavings = &dst
	}
	if strings.TrimSpace(cfg.TimeZoneDesc) != "" {
		desc := strings.TrimSpace(cfg.TimeZoneDesc)
		if offMin, ok := parseTVTTimezoneOffsetMin(desc); ok {
			dst := cfg.ZoneAndDST != nil && cfg.ZoneAndDST.DSTEnable
			tz := formatTVTPOSIXTZ(offMin/60, dst, nil, nil)
			upd.POSIXTZ = &tz
		} else {
			upd.POSIXTZ = &desc
		}
	} else if cfg.TimeZone >= -12 && cfg.TimeZone <= 14 && cfg.TimeZone != 0 {
		dst := cfg.ZoneAndDST != nil && cfg.ZoneAndDST.DSTEnable
		tz := formatTVTPOSIXTZ(cfg.TimeZone, dst, nil, nil)
		upd.POSIXTZ = &tz
	}
	if hasTime {
		utc := parsedTime.UTC()
		upd.UTCDateTime = &utc
	}
	return wrapTPLinkErr("SetSystemDateAndTime(ONVIF)", ob.SetSystemDateAndTime(ctx, upd))
}

// ============================================================================
// PTZControl (Dual-Plane: stok `motor`+`preset` / ONVIF PTZ)
// ============================================================================

func (t *tplinkCamera) PTZMove(ctx context.Context, channel int, code string, speed int, start bool) error {
	ch, err := t.tplinkChannel(channel)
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
				return fmt.Errorf("tplink PTZMove: invalid preset index %q: %w", presetArg, ErrInvalidParam)
			}
			presetIdx = n
		}
		if presetIdx < 1 || presetIdx > 255 {
			return fmt.Errorf("tplink PTZMove: preset index %d out of range [1..255]: %w", presetIdx, ErrInvalidParam)
		}
		idStr := strconv.Itoa(presetIdx)
		switch lower {
		case "gotopreset", "callpreset":
			return wrapTPLinkErr("GotoPTZPreset", t.client.GotoPTZPreset(ctx, ch, idStr))
		case "setpreset":
			return wrapTPLinkErr("SetPTZPreset", t.client.SetPTZPreset(ctx, ch, idStr, fmt.Sprintf("Preset %d", presetIdx)))
		default:
			return wrapTPLinkErr("RemovePTZPreset", t.client.RemovePTZPreset(ctx, ch, idStr))
		}
	}

	if !start || lower == "stop" || lower == "stopaction" {
		return wrapTPLinkErr("PTZStop", t.client.PTZStop(ctx, ch))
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
		return fmt.Errorf("tplink PTZMove %q is unsupported on Tapo/VIGI motor API: %w", code, ErrUnsupported)
	default:
		return fmt.Errorf("tplink PTZMove: unknown PTZ code %q: %w", code, ErrInvalidParam)
	}
	return wrapTPLinkErr("PTZMove", t.client.PTZMove(ctx, ch, pan, tilt, zoom))
}
