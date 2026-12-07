package camera

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/proxy"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/uniview"
)

// Compile-time interface conformance assertions for all core univiewCamera capabilities.
var (
	_ Camera             = (*univiewCamera)(nil)
	_ FPSSettings        = (*univiewCamera)(nil)
	_ DeviceIdentity     = (*univiewCamera)(nil)
	_ Rebooter           = (*univiewCamera)(nil)
	_ StorageManager     = (*univiewCamera)(nil)
	_ RemoteDeviceLister = (*univiewCamera)(nil)
	_ Recorder           = (*univiewCamera)(nil)
	_ PictureSettings    = (*univiewCamera)(nil)
	_ NetworkSettings    = (*univiewCamera)(nil)
	_ WiFiDisabler       = (*univiewCamera)(nil)
	_ AutoRebootConfig   = (*univiewCamera)(nil)
	_ DeviceTimeConfig   = (*univiewCamera)(nil)
	_ PTZControl         = (*univiewCamera)(nil)
)

// univiewCamera adapts *uniview.Client (pure-Go LAPI V1.0 JSON/HTTP + Digest
// MD5/SHA-256 + RTSP live/replay) to kspcam's vendor-agnostic Camera interfaces.
type univiewCamera struct {
	client  *uniview.Client
	device  config.Device
	timeout time.Duration
}

// openUniview constructs a *univiewCamera wired to the caller's outbound proxy
// configuration. Wave 2 wires `case config.VendorUniview: return openUniview(ctx, d, timeout)`.
func openUniview(ctx context.Context, d config.Device, timeout time.Duration) (Camera, error) {
	globalCfg := proxy.EffectiveConfig(ctx)
	rd := proxy.NewRouterDialer(globalCfg, d.Proxy, timeout)
	port := d.Port
	if port <= 0 {
		port = uniview.DefaultHTTPPort
	}
	cl := uniview.New(d.Host, port, d.Username, d.Password, timeout)
	if d.RTSPPort > 0 && d.RTSPPort <= 65535 {
		cl.SetRTSPPort(d.RTSPPort)
	}
	if d.IsNVR || (d.NVRChannel > 0 && d.NVRID == "") {
		cl.SetNVRHint(true)
	}
	cl.SetDialContext(rd.DialContext)
	return &univiewCamera{
		client:  cl,
		device:  d,
		timeout: timeout,
	}, nil
}

// wrapUniviewErr maps internal/uniview sentinel errors onto canonical package
// camera sentinels so the server layer returns consistent HTTP 400 / 403 / 501.
func wrapUniviewErr(op string, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, ErrInvalidParam) || errors.Is(err, ErrUnsupported) || errors.Is(err, ErrAuthorityDenied) {
		return err
	}
	if errors.Is(err, uniview.ErrAuthorityDenied) {
		return fmt.Errorf("uniview %s: %w: %v", op, ErrAuthorityDenied, err)
	}
	if errors.Is(err, uniview.ErrInvalidParam) {
		return fmt.Errorf("uniview %s: %w: %v", op, ErrInvalidParam, err)
	}
	if errors.Is(err, uniview.ErrUnsupported) {
		return fmt.Errorf("uniview %s: %w: %v", op, ErrUnsupported, err)
	}
	return fmt.Errorf("uniview %s: %w", op, err)
}

func toUniviewStreamInfo(info uniview.StreamInfo) StreamInfo {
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

func (u *univiewCamera) resolveChannel(channel int) int {
	if channel == 0 && u.device.NVRChannel > 0 && u.device.NVRID == "" {
		return u.device.NVRChannel - 1
	}
	return channel
}

func (u *univiewCamera) univiewChannel(channel int) (int, error) {
	if channel < 0 {
		return 0, fmt.Errorf("channel %d must be >= 0: %w", channel, ErrInvalidParam)
	}
	return u.resolveChannel(channel), nil
}

func (u *univiewCamera) Close() error {
	return u.client.Close()
}

func (u *univiewCamera) GetSerialNumber(ctx context.Context) (string, error) {
	sn, err := u.client.GetSerialNumber(ctx)
	return sn, wrapUniviewErr("GetSerialNumber", err)
}

// Probe reads back stream settings. For a single-channel NVR entry, probes that
// specific NVR channel; otherwise probes all channels on NVR or channel 0 on IPC.
func (u *univiewCamera) Probe(ctx context.Context) ([]StreamInfo, error) {
	if u.device.NVRChannel > 0 && !u.device.IsNVR && u.device.NVRID == "" {
		ch0 := u.device.NVRChannel - 1
		streams, err := u.client.GetVideoStreams(ctx, ch0)
		if err == nil && len(streams) > 0 {
			out := make([]StreamInfo, 0, len(streams))
			for _, s := range streams {
				si := toUniviewStreamInfo(s)
				si.Channel = ch0 + 1
				if si.Stream == StreamMain {
					if name, lines, _, ok, oerr := u.ChannelInfo(ctx, ch0); oerr == nil && ok {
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
			return out, nil
		}
	}
	infos, err := u.client.ProbeAll(ctx)
	if err != nil {
		return nil, wrapUniviewErr("ProbeAll", err)
	}
	out := make([]StreamInfo, 0, len(infos))
	for _, i := range infos {
		out = append(out, toUniviewStreamInfo(i))
	}
	return out, nil
}

func (u *univiewCamera) GetFPSCapability(ctx context.Context, channel, stream, width, height int, _ string) (FPSCapability, error) {
	ch, err := u.univiewChannel(channel)
	if err != nil {
		return FPSCapability{}, err
	}
	info, err := u.client.GetStreamInfo(ctx, ch, stream)
	if err != nil {
		return FPSCapability{}, wrapUniviewErr("GetFPSCapability", err)
	}
	capInfo, capErr := u.client.GetVideoStreamCapability(ctx, ch)
	if capErr == nil && capInfo.MaxFPS > 0 {
		maxFPS := capInfo.MaxFPS
		if width > 0 && height > 0 {
			dim := fmt.Sprintf("%dx%d", width, height)
			if rMax, ok := capInfo.MaxFPSByRes[dim]; ok && rMax > 0 {
				maxFPS = rMax
			}
		}
		resChanged := width > 0 && height > 0 && (width != info.Width || height != info.Height)
		if resChanged || maxFPS >= info.FPS {
			return FPSCapability{
				CurrentFPS: info.FPS,
				MaxFPS:     maxFPS,
				Source:     "capability",
			}, nil
		}
		return safeFPSCapability(info.FPS, maxFPS, nil), nil
	}
	return safeFPSCapability(info.FPS, 0, capErr), nil
}

func (u *univiewCamera) Apply(ctx context.Context, profile Profile, emit func(StepResult)) []StepResult {
	var steps []StepResult
	add := func(step StepResult) {
		steps = append(steps, step)
		if emit != nil {
			emit(step)
		}
	}

	channels := profile.channelsList()
	if len(channels) == 1 && channels[0] == 0 && u.device.NVRChannel > 0 && !u.device.IsNVR && u.device.NVRID == "" {
		channels = []int{u.device.NVRChannel - 1}
	}

	for _, ch := range channels {
		for _, s := range profile.streams() {
			streamName := fmt.Sprintf("K%d %s", ch+1, streamLabel(s))
			if profile.SetCodec {
				add(u.applyCodec(ctx, ch, s, streamName, profile.Codec, profile.CodecProfile))
			}
			if profile.SetResolution {
				add(u.applyResolution(ctx, ch, s, streamName, profile.Width, profile.Height))
			}
			if profile.SetFPS {
				add(u.applyFPS(ctx, ch, s, streamName, profile.FPS))
			}
			if profile.SetGOP {
				add(u.applyGOP(ctx, ch, s, streamName, profile.GOP))
			}
			if profile.SetBitrate {
				add(u.applyBitrate(ctx, ch, s, streamName, profile.Bitrate, profile.BitrateMode))
			}
			if s == StreamMain && profile.SetSmartCodec {
				add(u.applySmartCodec(ctx, ch, s, profile.SmartCodec))
			}
			if s == StreamMain && profile.SetAudioAAC {
				add(u.applyAudioAAC(ctx, ch, streamName))
			}
		}
		if profile.SetOSD && len(profile.OSDLines) > 0 {
			add(u.applyOSD(ctx, ch, profile.OSDLines))
		}
	}
	return steps
}

func (u *univiewCamera) applyCodec(ctx context.Context, ch, stream int, streamName, codec, prof string) StepResult {
	step := StepResult{Step: fmt.Sprintf("codec %s", streamName)}
	wantNorm := uniview.NormalizeVideoCodec(codec)
	before, err := u.client.GetStreamInfo(ctx, ch, stream)
	if err == nil && strings.EqualFold(uniview.NormalizeVideoCodec(before.Compression), wantNorm) &&
		(prof == "" || strings.EqualFold(before.Profile, prof)) {
		step.OK = true
		step.Detail = fmt.Sprintf("đã ở %s từ trước, bỏ qua", before.Compression)
		return step
	}
	if err := u.client.UpdateVideoStream(ctx, ch, stream, func(si *uniview.StreamInfo) {
		si.Compression = wantNorm
		if prof != "" {
			si.Profile = prof
		}
	}); err != nil {
		step.Err = wrapUniviewErr("UpdateVideoStream(codec)", err).Error()
		return step
	}
	after, err := u.client.GetStreamInfo(ctx, ch, stream)
	if err != nil {
		step.Err = err.Error()
		return step
	}
	if !strings.EqualFold(uniview.NormalizeVideoCodec(after.Compression), wantNorm) {
		step.Err = fmt.Sprintf("thiết bị vẫn giữ codec %s", after.Compression)
		return step
	}
	step.OK = true
	step.Detail = fmt.Sprintf("%s → %s", before.Compression, after.Compression)
	return step
}

func (u *univiewCamera) applyResolution(ctx context.Context, ch, stream int, streamName string, w, h int) StepResult {
	step := StepResult{Step: fmt.Sprintf("độ phân giải %s", streamName)}
	before, err := u.client.GetStreamInfo(ctx, ch, stream)
	if err == nil && before.Width == w && before.Height == h {
		step.OK = true
		step.Detail = fmt.Sprintf("đã ở %dx%d từ trước, bỏ qua", w, h)
		return step
	}
	if err := u.client.UpdateVideoStream(ctx, ch, stream, func(si *uniview.StreamInfo) {
		si.Width = w
		si.Height = h
	}); err != nil {
		step.Err = wrapUniviewErr("UpdateVideoStream(resolution)", err).Error()
		return step
	}
	after, err := u.client.GetStreamInfo(ctx, ch, stream)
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

func (u *univiewCamera) applyFPS(ctx context.Context, ch, stream int, streamName string, requested int) StepResult {
	step := StepResult{Step: fmt.Sprintf("FPS %s", streamName)}
	if requested <= 0 {
		step.Err = "FPS phải lớn hơn 0"
		return step
	}
	before, err := u.client.GetStreamInfo(ctx, ch, stream)
	if err != nil {
		step.Err = err.Error()
		return step
	}
	target := requested
	if capInfo, cerr := u.GetFPSCapability(ctx, ch, stream, before.Width, before.Height, before.Compression); cerr == nil &&
		capInfo.Source == "capability" && capInfo.MaxFPS > 0 && target > capInfo.MaxFPS {
		target = capInfo.MaxFPS
	}
	if before.FPS == target {
		step.OK = true
		step.Detail = fmt.Sprintf("đã ở %d fps từ trước, bỏ qua", target)
		return step
	}
	if err := u.client.UpdateVideoStream(ctx, ch, stream, func(si *uniview.StreamInfo) {
		si.FPS = target
	}); err != nil {
		step.Err = wrapUniviewErr("UpdateVideoStream(fps)", err).Error()
		return step
	}
	after, err := u.client.GetStreamInfo(ctx, ch, stream)
	if err != nil {
		step.Err = err.Error()
		return step
	}
	if after.FPS == before.FPS && after.FPS != target {
		step.Err = fmt.Sprintf("thiết bị không đổi FPS (vẫn %d)", after.FPS)
		return step
	}
	step.OK = true
	step.Detail = fmt.Sprintf("%d → %d fps", before.FPS, after.FPS)
	return step
}

func (u *univiewCamera) applyGOP(ctx context.Context, ch, stream int, streamName string, gop int) StepResult {
	step := StepResult{Step: fmt.Sprintf("GOP %s", streamName)}
	before, err := u.client.GetStreamInfo(ctx, ch, stream)
	if err == nil && before.GOP == gop {
		step.OK = true
		step.Detail = fmt.Sprintf("đã ở GOP %d từ trước, bỏ qua", gop)
		return step
	}
	if err := u.client.UpdateVideoStream(ctx, ch, stream, func(si *uniview.StreamInfo) {
		si.GOP = gop
	}); err != nil {
		step.Err = wrapUniviewErr("UpdateVideoStream(gop)", err).Error()
		return step
	}
	after, err := u.client.GetStreamInfo(ctx, ch, stream)
	if err != nil {
		step.Err = err.Error()
		return step
	}
	step.OK = true
	step.Detail = fmt.Sprintf("GOP %d → %d", before.GOP, after.GOP)
	return step
}

func (u *univiewCamera) applyBitrate(ctx context.Context, ch, stream int, streamName string, kbps int, mode string) StepResult {
	step := StepResult{Step: fmt.Sprintf("bitrate %s", streamName)}
	before, err := u.client.GetStreamInfo(ctx, ch, stream)
	if err == nil && before.BitRate == kbps && (mode == "" || strings.EqualFold(before.BitRateControl, mode)) {
		step.OK = true
		step.Detail = fmt.Sprintf("đã ở %d kbps (%s) từ trước, bỏ qua", kbps, before.BitRateControl)
		return step
	}
	if err := u.client.UpdateVideoStream(ctx, ch, stream, func(si *uniview.StreamInfo) {
		si.BitRate = kbps
		if mode != "" {
			si.BitRateControl = mode
		}
	}); err != nil {
		step.Err = wrapUniviewErr("UpdateVideoStream(bitrate)", err).Error()
		return step
	}
	after, err := u.client.GetStreamInfo(ctx, ch, stream)
	if err != nil {
		step.Err = err.Error()
		return step
	}
	step.OK = true
	step.Detail = fmt.Sprintf("%d → %d kbps (%s)", before.BitRate, after.BitRate, after.BitRateControl)
	return step
}

func (u *univiewCamera) applySmartCodec(ctx context.Context, ch, stream int, enable bool) StepResult {
	step := StepResult{Step: "smart codec (UCode)"}
	before, err := u.client.GetStreamInfo(ctx, ch, stream)
	if err == nil && before.SmartCodec == enable {
		step.OK = true
		step.Detail = fmt.Sprintf("UCode đã %s từ trước, bỏ qua", onOff(enable))
		return step
	}
	wantUCode := 0
	if enable {
		wantUCode = 2 // Advanced UCode
	}
	if err := u.client.UpdateVideoStream(ctx, ch, stream, func(si *uniview.StreamInfo) {
		si.SmartCodec = enable
		si.UCode = wantUCode
	}); err != nil {
		step.Err = wrapUniviewErr("UpdateVideoStream(UCode)", err).Error()
		return step
	}
	after, err := u.client.GetStreamInfo(ctx, ch, stream)
	if err != nil {
		step.Err = err.Error()
		return step
	}
	step.OK = true
	step.Detail = fmt.Sprintf("UCode %s → %s (mode=%d)", onOff(before.SmartCodec), onOff(after.SmartCodec), after.UCode)
	return step
}

func (u *univiewCamera) applyAudioAAC(ctx context.Context, ch int, streamName string) StepResult {
	step := StepResult{Step: fmt.Sprintf("audio %s", streamName)}
	cur, err := u.client.GetAudioStream(ctx, ch)
	if err != nil {
		step.OK = true
		step.Detail = "Uniview giữ nguyên audio phần cứng (Shinobi acodec=no 0% CPU)"
		return step
	}
	if cur.Enabled && strings.EqualFold(cur.EncodeFormat, "AAC") {
		step.OK = true
		step.Detail = "audio đã ở AAC từ trước, bỏ qua"
		return step
	}
	cur.Enabled = true
	cur.EncodeFormat = "AAC"
	cur.SampleRate = 16000
	if err := u.client.SetAudioStream(ctx, ch, cur); err != nil {
		if errors.Is(err, uniview.ErrUnsupported) || errors.Is(err, uniview.ErrInvalidParam) {
			step.OK = true
			step.Detail = "thiết bị không hỗ trợ AAC, giữ nguyên G.711 (Shinobi acodec=no 0% CPU)"
			return step
		}
		step.Err = wrapUniviewErr("SetAudioStream(AAC)", err).Error()
		return step
	}
	step.OK = true
	step.Detail = "audio → AAC 16kHz"
	return step
}

func (u *univiewCamera) applyOSD(ctx context.Context, ch int, lines []string) StepResult {
	step := StepResult{Step: fmt.Sprintf("OSD K%d", ch+1)}
	camName := u.device.ChannelName
	if camName == "" {
		camName = u.device.Name
	}
	expanded := make([]string, 0, len(lines))
	for _, l := range lines {
		expanded = append(expanded, strings.ReplaceAll(l, "{name}", camName))
	}
	n, err := u.SetOSDLines(ctx, ch, expanded, nil)
	if err != nil {
		step.Err = err.Error()
		return step
	}
	step.OK = true
	step.Detail = fmt.Sprintf("đã ghi %d dòng OSD", n)
	return step
}

func (u *univiewCamera) ChangePassword(ctx context.Context, newUser, newPass string) error {
	if newPass == "" {
		return fmt.Errorf("uniview ChangePassword: new credential is required: %w", ErrInvalidParam)
	}
	return wrapUniviewErr("ChangePassword", u.client.ChangePassword(ctx, strings.TrimSpace(newUser), newPass))
}

func (u *univiewCamera) Snapshot(ctx context.Context, channel, stream int) ([]byte, error) {
	ch, err := u.univiewChannel(channel)
	if err != nil {
		return nil, err
	}
	data, err := u.client.Snapshot(ctx, ch, stream)
	return data, wrapUniviewErr("Snapshot", err)
}

func (u *univiewCamera) ChannelInfo(ctx context.Context, channel int) (string, []string, []bool, bool, error) {
	ch, err := u.univiewChannel(channel)
	if err != nil {
		return "", nil, nil, false, err
	}
	osd, err := u.client.GetOSD(ctx, ch)
	if err != nil {
		if errors.Is(err, uniview.ErrUnsupported) {
			return fmt.Sprintf("Channel %02d", ch+1), nil, nil, false, nil
		}
		return "", nil, nil, false, wrapUniviewErr("GetOSD", err)
	}
	return osd.ChannelName, osd.CustomLines, osd.CustomEnabled, true, nil
}

func (u *univiewCamera) SetChannelName(ctx context.Context, channel int, name string) error {
	ch, err := u.univiewChannel(channel)
	if err != nil {
		return err
	}
	cur, err := u.client.GetOSD(ctx, ch)
	if err != nil {
		return wrapUniviewErr("GetOSD", err)
	}
	cur.ChannelName = name
	cur.ShowName = strings.TrimSpace(name) != ""
	return wrapUniviewErr("SetOSD(ChannelName)", u.client.SetOSD(ctx, ch, cur))
}

func (u *univiewCamera) SetOSDLines(ctx context.Context, channel int, lines []string, enabled []bool) (int, error) {
	ch, err := u.univiewChannel(channel)
	if err != nil {
		return 0, err
	}
	if len(lines) == 0 {
		return 0, nil
	}
	cur, err := u.client.GetOSD(ctx, ch)
	if err != nil {
		return 0, wrapUniviewErr("GetOSD", err)
	}
	maxSlots := 4
	n := len(lines)
	if n > maxSlots {
		n = maxSlots
	}
	outLines := make([]string, n)
	outEnabled := make([]bool, n)
	for i := 0; i < n; i++ {
		outLines[i] = lines[i]
		if i < len(enabled) {
			outEnabled[i] = enabled[i]
		} else {
			outEnabled[i] = strings.TrimSpace(lines[i]) != ""
		}
	}
	cur.CustomLines = outLines
	cur.CustomEnabled = outEnabled
	if err := u.client.SetOSD(ctx, ch, cur); err != nil {
		return 0, wrapUniviewErr("SetOSD", err)
	}
	return n, nil
}

func (u *univiewCamera) Reboot(ctx context.Context) error {
	return wrapUniviewErr("Reboot", u.client.Reboot(ctx))
}

func (u *univiewCamera) GetStorageInfo(ctx context.Context) ([]dahua.StorageDevice, error) {
	devs, err := u.client.GetStorageInfo(ctx)
	return devs, wrapUniviewErr("GetStorageInfo", err)
}

func (u *univiewCamera) FormatStorage(ctx context.Context, name string) error {
	if strings.TrimSpace(name) == "" {
		return fmt.Errorf("uniview FormatStorage: storage container name or id is required: %w", ErrInvalidParam)
	}
	return wrapUniviewErr("FormatStorage", u.client.FormatStorage(ctx, name))
}

func (u *univiewCamera) GetRemoteDevices(ctx context.Context) ([]dahua.RemoteChannel, error) {
	devs, err := u.client.GetRemoteDevices(ctx)
	return devs, wrapUniviewErr("GetRemoteDevices", err)
}

func (u *univiewCamera) FindRecordings(ctx context.Context, channel int, start, end time.Time) ([]dahua.Recording, error) {
	ch, err := u.univiewChannel(channel)
	if err != nil {
		return nil, err
	}
	recs, err := u.client.FindRecordings(ctx, ch, start, end)
	return recs, wrapUniviewErr("FindRecordings", err)
}

func (u *univiewCamera) StreamPlayback(ctx context.Context, w io.Writer, channel int, start, end time.Time) error {
	ch, err := u.univiewChannel(channel)
	if err != nil {
		return err
	}
	return wrapUniviewErr("StreamPlayback", u.client.StreamPlaybackFast(ctx, w, ch, start, end))
}

func (u *univiewCamera) StreamPlaybackFast(ctx context.Context, w io.Writer, channel int, start, end time.Time) error {
	ch, err := u.univiewChannel(channel)
	if err != nil {
		return err
	}
	return wrapUniviewErr("StreamPlaybackFast", u.client.StreamPlaybackFast(ctx, w, ch, start, end))
}

func (u *univiewCamera) StreamNative(ctx context.Context, w io.Writer, channel int, start, end time.Time) error {
	ch, err := u.univiewChannel(channel)
	if err != nil {
		return err
	}
	return wrapUniviewErr("StreamNative", u.client.StreamNative(ctx, w, ch, start, end))
}

// ============================================================================
// PictureSettings (LAPI Image/{Enhance,Exposure,WhiteBalance,IRCut,Rotation,WDR})
// ============================================================================

func univiewIRCutToDayNightCode(mode string) int {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "day", "color", "0":
		return 0
	case "night", "bw", "b&w", "2":
		return 2
	default:
		return 1
	}
}

func univiewDayNightCodeToString(v any) (string, bool) {
	if s, ok := v.(string); ok {
		switch strings.ToLower(strings.TrimSpace(s)) {
		case "day", "color", "0":
			return "Day", true
		case "auto", "1":
			return "Auto", true
		case "night", "bw", "b&w", "2":
			return "Night", true
		}
	}
	if n, ok := toIntClamped(v, 0, 2); ok {
		switch n {
		case 0:
			return "Day", true
		case 2:
			return "Night", true
		default:
			return "Auto", true
		}
	}
	return "", false
}

func univiewBLCToCode(mode string) int {
	switch strings.ToUpper(strings.TrimSpace(mode)) {
	case "BLC", "1":
		return 1
	case "HLC", "2":
		return 2
	case "WDR", "HWDR", "3":
		return 3
	default:
		return 0
	}
}

func univiewAntiFlickerToCode(s string) int {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "60hz", "60", "1":
		return 1
	case "off", "none", "2":
		return 2
	default:
		return 0
	}
}

func univiewWBToCode(mode string) int {
	if strings.EqualFold(strings.TrimSpace(mode), "manual") {
		return 0
	}
	return 13
}

func univiewWBCodeToString(v any) (string, bool) {
	if s, ok := v.(string); ok {
		switch strings.ToLower(strings.TrimSpace(s)) {
		case "manual", "mwb", "0":
			return "Manual", true
		case "auto", "awb", "13", "1":
			return "Auto", true
		case "outdoor":
			return "Outdoor", true
		case "indoor":
			return "Indoor", true
		}
	}
	if n, ok := toIntClamped(v, 0, 16); ok {
		if n == 0 {
			return "Manual", true
		}
		return "Auto", true
	}
	return "", false
}

func (u *univiewCamera) GetPicture(ctx context.Context, channel int) (map[string]any, map[string]any, error) {
	ch, err := u.univiewChannel(channel)
	if err != nil {
		return nil, nil, err
	}
	b, err := u.client.GetImageBundle(ctx, ch)
	if err != nil {
		return nil, nil, wrapUniviewErr("GetImageBundle", err)
	}
	color := map[string]any{}
	options := map[string]any{}
	if b.Enhance != nil {
		color["Brightness"] = b.Enhance.Brightness
		color["Contrast"] = b.Enhance.Contrast
		color["Saturation"] = b.Enhance.Saturation
		color["Sharpness"] = b.Enhance.Sharpness
		color["Hue"] = b.Enhance.Hue
		nrMode := 0
		if b.Enhance.NoiseReduce2D > 0 || b.Enhance.NoiseReduce3D > 0 {
			nrMode = 1
		}
		options["NoiseReduceMode"] = nrMode
		options["NoiseReduce2D"] = b.Enhance.NoiseReduce2D
		options["NoiseReduceLevel"] = b.Enhance.NoiseReduce3D
		options["DefogEnable"] = b.Enhance.DefogEnabled
		options["DefogLevel"] = b.Enhance.DefogLevel
	}
	if b.Exposure != nil {
		options["ExposureMode"] = b.Exposure.ExposureMode
		options["Shutter"] = b.Exposure.Shutter
		options["Gain"] = b.Exposure.Gain
		options["AntiFlicker"] = univiewAntiFlickerToCode(b.Exposure.AntiFlicker)
		options["BacklightMode"] = univiewBLCToCode(b.Exposure.BacklightMode)
		options["BacklightLevel"] = b.Exposure.BLCLevel
		options["HLCLevel"] = b.Exposure.HLCLevel
	}
	if b.WhiteBalance != nil {
		options["WhiteBalance"] = univiewWBToCode(b.WhiteBalance.Mode)
		options["WhiteBalanceRed"] = b.WhiteBalance.RedGain
		options["WhiteBalanceBlue"] = b.WhiteBalance.BlueGain
	}
	if b.IRCut != nil {
		options["DayNightColor"] = univiewIRCutToDayNightCode(b.IRCut.Mode)
		options["SmartIR"] = b.IRCut.SmartIR
		options["SmartIRLevel"] = b.IRCut.SmartIRLevel
	}
	if b.Rotation != nil {
		options["Flip"] = b.Rotation.Flip
		options["Mirror"] = b.Rotation.Mirror
		options["Rotation"] = b.Rotation.Rotation
	}
	if b.WDR != nil {
		wdrEn := 0
		if b.WDR.Enabled {
			wdrEn = 1
		}
		options["WDREnable"] = wdrEn
		options["WDRLevel"] = b.WDR.Level
	}
	return color, options, nil
}

func (u *univiewCamera) SetPicture(ctx context.Context, channel int, colorChanges, optionsChanges map[string]any) (map[string]any, map[string]any, error) {
	ch, err := u.univiewChannel(channel)
	if err != nil {
		return nil, nil, err
	}

	// 1. Enhance (color + DNR + defog)
	enhanceDirty := false
	if colorChanges != nil {
		for _, k := range []string{"Brightness", "Contrast", "Saturation", "Sharpness", "Hue"} {
			if _, ok := colorChanges[k]; ok {
				enhanceDirty = true
				break
			}
		}
	}
	if optionsChanges != nil {
		for _, k := range []string{"NoiseReduceMode", "NoiseReduce2D", "NoiseReduceLevel", "DefogEnable", "DefogLevel"} {
			if _, ok := optionsChanges[k]; ok {
				enhanceDirty = true
				break
			}
		}
	}
	if enhanceDirty {
		cur, gerr := u.client.GetImageEnhance(ctx, ch)
		if gerr != nil {
			return nil, nil, wrapUniviewErr("GetImageEnhance", gerr)
		}
		if colorChanges != nil {
			if v, ok := colorChanges["Brightness"]; ok {
				if n, valid := toIntClamped(v, 0, 255); valid {
					cur.Brightness = n
				}
			}
			if v, ok := colorChanges["Contrast"]; ok {
				if n, valid := toIntClamped(v, 0, 255); valid {
					cur.Contrast = n
				}
			}
			if v, ok := colorChanges["Saturation"]; ok {
				if n, valid := toIntClamped(v, 0, 255); valid {
					cur.Saturation = n
				}
			}
			if v, ok := colorChanges["Sharpness"]; ok {
				if n, valid := toIntClamped(v, 0, 255); valid {
					cur.Sharpness = n
				}
			}
			if v, ok := colorChanges["Hue"]; ok {
				if n, valid := toIntClamped(v, 0, 255); valid {
					cur.Hue = n
				}
			}
		}
		if optionsChanges != nil {
			if v, ok := optionsChanges["NoiseReduceMode"]; ok {
				if code, valid := parseNoiseReduceModeCode(v); valid {
					if code == 0 {
						cur.NoiseReduce2D = 0
						cur.NoiseReduce3D = 0
					} else if cur.NoiseReduce3D == 0 {
						cur.NoiseReduce3D = 50
					}
				}
			}
			if v, ok := optionsChanges["NoiseReduce2D"]; ok {
				if n, valid := toIntClamped(v, 0, 255); valid {
					cur.NoiseReduce2D = n
				}
			}
			if v, ok := optionsChanges["NoiseReduceLevel"]; ok {
				if n, valid := toIntClamped(v, 0, 255); valid {
					cur.NoiseReduce3D = n
				}
			}
			if v, ok := optionsChanges["DefogEnable"]; ok {
				if b, valid := toBoolValue(v); valid {
					cur.DefogEnabled = b
				}
			}
			if v, ok := optionsChanges["DefogLevel"]; ok {
				if n, valid := toIntClamped(v, 0, 255); valid {
					cur.DefogLevel = n
				}
			}
		}
		if err := u.client.SetImageEnhance(ctx, ch, cur); err != nil {
			return nil, nil, wrapUniviewErr("SetImageEnhance", err)
		}
	}

	if optionsChanges != nil {
		// 2. Exposure / BLC / HLC / AntiFlicker
		expDirty := false
		for _, k := range []string{"ExposureMode", "Shutter", "Gain", "AntiFlicker", "BacklightMode", "BacklightLevel", "HLCLevel"} {
			if _, ok := optionsChanges[k]; ok {
				expDirty = true
				break
			}
		}
		if expDirty {
			cur, gerr := u.client.GetImageExposure(ctx, ch)
			if gerr != nil {
				return nil, nil, wrapUniviewErr("GetImageExposure", gerr)
			}
			if v, ok := optionsChanges["ExposureMode"].(string); ok && strings.TrimSpace(v) != "" {
				cur.ExposureMode = strings.TrimSpace(v)
			}
			if v, ok := optionsChanges["Shutter"].(string); ok {
				cur.Shutter = strings.TrimSpace(v)
			}
			if v, ok := optionsChanges["Gain"]; ok {
				if n, valid := toIntClamped(v, 0, 100); valid {
					cur.Gain = n
				}
			}
			if v, ok := optionsChanges["AntiFlicker"]; ok {
				if code, valid := parseAntiFlickerCode(v); valid {
					switch code {
					case 1:
						cur.AntiFlicker = "60Hz"
					case 2:
						cur.AntiFlicker = "Off"
					default:
						cur.AntiFlicker = "50Hz"
					}
				}
			}
			if v, ok := optionsChanges["BacklightMode"]; ok {
				if code, valid := parseBacklightModeCode(v); valid {
					switch code {
					case 1:
						cur.BacklightMode = "BLC"
					case 2:
						cur.BacklightMode = "HLC"
					case 3:
						cur.BacklightMode = "WDR"
					default:
						cur.BacklightMode = "Off"
					}
				}
			}
			if v, ok := optionsChanges["BacklightLevel"]; ok {
				if n, valid := toIntClamped(v, 0, 100); valid {
					cur.BLCLevel = n
				}
			}
			if v, ok := optionsChanges["HLCLevel"]; ok {
				if n, valid := toIntClamped(v, 0, 100); valid {
					cur.HLCLevel = n
				}
			}
			if err := u.client.SetImageExposure(ctx, ch, cur); err != nil {
				return nil, nil, wrapUniviewErr("SetImageExposure", err)
			}
		}

		// 3. WhiteBalance
		if _, hasWB := optionsChanges["WhiteBalance"]; hasWB || optionsChanges["WhiteBalanceRed"] != nil || optionsChanges["WhiteBalanceBlue"] != nil {
			cur, gerr := u.client.GetImageWhiteBalance(ctx, ch)
			if gerr != nil {
				return nil, nil, wrapUniviewErr("GetImageWhiteBalance", gerr)
			}
			if v, ok := optionsChanges["WhiteBalance"]; ok {
				if mode, valid := univiewWBCodeToString(v); valid {
					cur.Mode = mode
				}
			}
			if v, ok := optionsChanges["WhiteBalanceRed"]; ok {
				if n, valid := toIntClamped(v, 0, 255); valid {
					cur.RedGain = n
				}
			}
			if v, ok := optionsChanges["WhiteBalanceBlue"]; ok {
				if n, valid := toIntClamped(v, 0, 255); valid {
					cur.BlueGain = n
				}
			}
			if err := u.client.SetImageWhiteBalance(ctx, ch, cur); err != nil {
				return nil, nil, wrapUniviewErr("SetImageWhiteBalance", err)
			}
		}

		// 4. IRCut / SmartIR
		if _, hasDN := optionsChanges["DayNightColor"]; hasDN || optionsChanges["SmartIR"] != nil || optionsChanges["SmartIRLevel"] != nil {
			cur, gerr := u.client.GetImageIRCut(ctx, ch)
			if gerr != nil {
				return nil, nil, wrapUniviewErr("GetImageIRCut", gerr)
			}
			if v, ok := optionsChanges["DayNightColor"]; ok {
				if mode, valid := univiewDayNightCodeToString(v); valid {
					cur.Mode = mode
				}
			}
			if v, ok := optionsChanges["SmartIR"]; ok {
				if b, valid := toBoolValue(v); valid {
					cur.SmartIR = b
				}
			}
			if v, ok := optionsChanges["SmartIRLevel"]; ok {
				if n, valid := toIntClamped(v, 0, 100); valid {
					cur.SmartIRLevel = n
				}
			}
			if err := u.client.SetImageIRCut(ctx, ch, cur); err != nil {
				return nil, nil, wrapUniviewErr("SetImageIRCut", err)
			}
		}

		// 5. Rotation / Flip / Mirror
		if _, hasF := optionsChanges["Flip"]; hasF || optionsChanges["Mirror"] != nil || optionsChanges["Rotation"] != nil {
			cur, gerr := u.client.GetImageRotation(ctx, ch)
			if gerr != nil {
				return nil, nil, wrapUniviewErr("GetImageRotation", gerr)
			}
			if v, ok := optionsChanges["Flip"]; ok {
				if b, valid := toBoolValue(v); valid {
					cur.Flip = b
				}
			}
			if v, ok := optionsChanges["Mirror"]; ok {
				if b, valid := toBoolValue(v); valid {
					cur.Mirror = b
				}
			}
			if v, ok := optionsChanges["Rotation"]; ok {
				if n, valid := toIntClamped(v, 0, 270); valid {
					cur.Rotation = n
				}
			}
			if err := u.client.SetImageRotation(ctx, ch, cur); err != nil {
				return nil, nil, wrapUniviewErr("SetImageRotation", err)
			}
		}

		// 6. WDR
		if _, hasW := optionsChanges["WDREnable"]; hasW || optionsChanges["WDRLevel"] != nil {
			cur, gerr := u.client.GetImageWDR(ctx, ch)
			if gerr != nil {
				return nil, nil, wrapUniviewErr("GetImageWDR", gerr)
			}
			if v, ok := optionsChanges["WDREnable"]; ok {
				if code, valid := parseWDREnableCode(v); valid {
					cur.Enabled = code > 0
					if cur.Enabled {
						cur.Mode = "On"
					} else {
						cur.Mode = "Off"
					}
				}
			}
			if v, ok := optionsChanges["WDRLevel"]; ok {
				if n, valid := toIntClamped(v, 0, 100); valid {
					cur.Level = n
				}
			}
			if err := u.client.SetImageWDR(ctx, ch, cur); err != nil {
				return nil, nil, wrapUniviewErr("SetImageWDR", err)
			}
		}
	}

	return u.GetPicture(ctx, channel)
}

func (u *univiewCamera) GetPictureCaps(ctx context.Context, channel int) (map[string]any, error) {
	ch, err := u.univiewChannel(channel)
	if err != nil {
		return nil, err
	}
	b, err := u.client.GetImageBundle(ctx, ch)
	if err != nil {
		return nil, wrapUniviewErr("GetPictureCaps", err)
	}
	boolStr := func(v bool) string {
		if v {
			return "true"
		}
		return "false"
	}
	return map[string]any{
		"colorMax":        255,
		"SetColor":        boolStr(b.Enhance != nil),
		"Sharpness":       boolStr(b.Enhance != nil),
		"Hue":             boolStr(b.Enhance != nil),
		"NoiseReduceMode": boolStr(b.Enhance != nil),
		"Defog":           boolStr(b.Enhance != nil),
		"ExposureMode":    boolStr(b.Exposure != nil),
		"BacklightMode":   boolStr(b.Exposure != nil),
		"HLC":             boolStr(b.Exposure != nil),
		"AntiFlicker":     boolStr(b.Exposure != nil),
		"WhiteBalance":    boolStr(b.WhiteBalance != nil),
		"DayNightColor":   boolStr(b.IRCut != nil),
		"SmartIR":         boolStr(b.IRCut != nil),
		"Flip":            boolStr(b.Rotation != nil),
		"Mirror":          boolStr(b.Rotation != nil),
		"Rotate90":        boolStr(b.Rotation != nil),
		"WDREnable":       boolStr(b.WDR != nil),
		"NightOptions":    "false",
	}, nil
}

// ============================================================================
// NetworkSettings & WiFiDisabler
// ============================================================================

func (u *univiewCamera) GetNetworkConfig(ctx context.Context) (dahua.NetworkConfig, error) {
	ifaces, err := u.client.GetNetworkInterfaces(ctx)
	if err != nil {
		return dahua.NetworkConfig{}, wrapUniviewErr("GetNetworkInterfaces", err)
	}
	out := dahua.NetworkConfig{
		Interfaces: make(map[string]map[string]any, len(ifaces)),
	}
	for i, n := range ifaces {
		id := strings.TrimSpace(n.ID)
		if id == "" {
			id = fmt.Sprintf("eth%d", i)
		}
		if i == 0 {
			out.DefaultInterface = id
		}
		dns := make([]string, 0, 2)
		if n.DNS1 != "" {
			dns = append(dns, n.DNS1)
		}
		if n.DNS2 != "" {
			dns = append(dns, n.DNS2)
		}
		out.Interfaces[id] = map[string]any{
			"DhcpEnable":      n.DHCPEnable,
			"IPAddress":       n.IPAddress,
			"SubnetMask":      n.SubnetMask,
			"DefaultGateway":  n.Gateway,
			"DnsServers":      dns,
			"MTU":             n.MTU,
			"PhysicalAddress": n.MAC,
		}
	}
	return out, nil
}

func (u *univiewCamera) SetStaticIP(ctx context.Context, iface string, dhcpEnable bool, ip, mask, gateway string, dns []string) error {
	ip = strings.TrimSpace(ip)
	mask = strings.TrimSpace(mask)
	gateway = strings.TrimSpace(gateway)

	if !dhcpEnable {
		if !uniview.ValidIPv4(ip) {
			return fmt.Errorf("uniview SetStaticIP: invalid IPv4 address %q: %w", ip, ErrInvalidParam)
		}
		if !uniview.ValidIPv4(mask) {
			return fmt.Errorf("uniview SetStaticIP: invalid IPv4 subnet mask %q: %w", mask, ErrInvalidParam)
		}
		if gateway != "" && !uniview.ValidIPv4(gateway) {
			return fmt.Errorf("uniview SetStaticIP: invalid IPv4 gateway %q: %w", gateway, ErrInvalidParam)
		}
	}
	cleanDNS := make([]string, 0, len(dns))
	for _, d := range dns {
		d = strings.TrimSpace(d)
		if d == "" {
			continue
		}
		if !uniview.ValidIPv4(d) {
			return fmt.Errorf("uniview SetStaticIP: invalid IPv4 DNS %q: %w", d, ErrInvalidParam)
		}
		cleanDNS = append(cleanDNS, d)
	}

	curList, err := u.client.GetNetworkInterfaces(ctx)
	if err != nil {
		return wrapUniviewErr("GetNetworkInterfaces", err)
	}
	target := uniview.NetworkInterface{ID: "eth0", Name: "eth0", MTU: 1500}
	wantIface := strings.TrimSpace(iface)
	if len(curList) > 0 {
		target = curList[0]
		if wantIface != "" {
			for _, it := range curList {
				if strings.EqualFold(it.ID, wantIface) || strings.EqualFold(it.Name, wantIface) {
					target = it
					break
				}
			}
		}
	}
	if wantIface != "" {
		target.ID = wantIface
		if target.Name == "" {
			target.Name = wantIface
		}
	}
	target.DHCPEnable = dhcpEnable
	if !dhcpEnable {
		target.IPAddress = ip
		target.SubnetMask = mask
		if gateway != "" {
			target.Gateway = gateway
		}
	}
	if len(cleanDNS) >= 1 {
		target.DNS1 = cleanDNS[0]
	}
	if len(cleanDNS) >= 2 {
		target.DNS2 = cleanDNS[1]
	}
	return wrapUniviewErr("SetNetworkInterface", u.client.SetNetworkInterface(ctx, target))
}

func (u *univiewCamera) GetWiFiConfig(ctx context.Context) (map[string]map[string]any, error) {
	w, err := u.client.GetWiFi(ctx)
	if err != nil {
		return nil, wrapUniviewErr("GetWiFi", err)
	}
	iface := w.Interface
	if iface == "" {
		iface = "wlan0"
	}
	return map[string]map[string]any{
		iface: {
			"Enable":         w.Enabled,
			"SSID":           w.SSID,
			"Encryption":     w.Encryption,
			"LinkEnable":     w.Connected,
			"IPAddress":      w.IPAddress,
			"SignalStrength": w.SignalStrength,
		},
	}, nil
}

func (u *univiewCamera) SetWiFiConfig(ctx context.Context, iface, ssid, key, encryption string) error {
	if strings.TrimSpace(ssid) == "" {
		return fmt.Errorf("uniview SetWiFiConfig: SSID is required: %w", ErrInvalidParam)
	}
	return wrapUniviewErr("SetWiFi", u.client.SetWiFi(ctx, true, iface, ssid, key, encryption))
}

func (u *univiewCamera) DisableWiFi(ctx context.Context) error {
	return wrapUniviewErr("DisableWiFi", u.client.SetWiFi(ctx, false, "wlan0", "", "", ""))
}

func (u *univiewCamera) ScanWiFi(ctx context.Context) ([]dahua.WiFiAP, error) {
	aps, err := u.client.ScanWiFi(ctx)
	if err != nil {
		return nil, wrapUniviewErr("ScanWiFi", err)
	}
	out := make([]dahua.WiFiAP, 0, len(aps))
	for _, ap := range aps {
		out = append(out, dahua.WiFiAP{
			SSID:        ap.SSID,
			BSSID:       ap.BSSID,
			AuthMode:    ap.AuthMode,
			LinkQuality: ap.LinkQuality,
		})
	}
	return out, nil
}

// ============================================================================
// AutoRebootConfig (GET/PUT /LAPI/V1.0/System/AutoMaintain)
// ============================================================================

func (u *univiewCamera) GetAutoReboot(ctx context.Context) (dahua.AutoReboot, error) {
	m, err := u.client.GetAutoMaintain(ctx)
	if err != nil {
		return dahua.AutoReboot{}, wrapUniviewErr("GetAutoMaintain", err)
	}
	day := int(m.DayOfWeek)
	if int(m.Mode) == 0 && day == 0 {
		day = dahua.AutoRebootEveryday
	}
	hour, minute := 0, 0
	if parts := strings.Split(strings.TrimSpace(m.Time), ":"); len(parts) >= 2 {
		if h, herr := strconv.Atoi(strings.TrimSpace(parts[0])); herr == nil && h >= 0 && h <= 23 {
			hour = h
		}
		if mn, merr := strconv.Atoi(strings.TrimSpace(parts[1])); merr == nil && mn >= 0 && mn <= 59 {
			minute = mn
		}
	}
	return dahua.AutoReboot{
		Enable: bool(m.Enabled),
		Day:    day,
		Hour:   hour,
		Minute: minute,
	}, nil
}

func (u *univiewCamera) SetAutoReboot(ctx context.Context, ar dahua.AutoReboot) error {
	if ar.Day < 0 || ar.Day > 7 {
		return fmt.Errorf("uniview SetAutoReboot: invalid day %d (want 0..7): %w", ar.Day, ErrInvalidParam)
	}
	if ar.Hour < 0 || ar.Hour > 23 {
		return fmt.Errorf("uniview SetAutoReboot: invalid hour %d (want 0..23): %w", ar.Hour, ErrInvalidParam)
	}
	if ar.Minute < 0 || ar.Minute > 59 {
		return fmt.Errorf("uniview SetAutoReboot: invalid minute %d (want 0..59): %w", ar.Minute, ErrInvalidParam)
	}
	mode := 1
	if ar.Day == dahua.AutoRebootEveryday {
		mode = 0
	}
	return wrapUniviewErr("SetAutoMaintain", u.client.SetAutoMaintain(ctx, uniview.AutoMaintainConfig{
		Enabled:   uniview.FlexBool(ar.Enable),
		Mode:      uniview.FlexInt(mode),
		DayOfWeek: uniview.FlexInt(ar.Day),
		Time:      fmt.Sprintf("%02d:%02d", ar.Hour, ar.Minute),
	}))
}

// ============================================================================
// DeviceTimeConfig (GET/PUT /LAPI/V1.0/System/Time, /Time/NTP, /Time/DST)
// ============================================================================

func formatUniviewTZOffset(offsetHours int) string {
	sign := "+"
	absH := offsetHours
	if absH < 0 {
		sign = "-"
		absH = -absH
	}
	return fmt.Sprintf("UTC%s%02d:00", sign, absH)
}

func parseUniviewTZOffsetHours(tz string) int {
	if mins, ok := parseTVTTimezoneOffsetMin(tz); ok {
		return mins / 60
	}
	return 0
}

func univiewDSTToInfo(p *uniview.DSTTimePoint) *DSTTimePointInfo {
	if p == nil || int(p.Month) <= 0 {
		return nil
	}
	wk := int(p.Week)
	if wk > 4 {
		wk = 4
	}
	if wk < 0 {
		wk = 0
	}
	return &DSTTimePointInfo{
		Month:    clampIntRange(int(p.Month)-1, 0, 11),
		WeekNo:   wk,
		WeekDate: clampIntRange(int(p.DayOfWeek), 0, 6),
		Hour:     clampIntRange(int(p.Hour), 0, 23),
		Minute:   clampIntRange(int(p.Minute), 0, 59),
	}
}

func infoDSTToUniview(p *DSTTimePointInfo) *uniview.DSTTimePoint {
	if p == nil {
		return nil
	}
	return &uniview.DSTTimePoint{
		Month:     uniview.FlexInt(clampIntRange(p.Month+1, 1, 12)),
		Week:      uniview.FlexInt(clampIntRange(p.WeekNo, 1, 5)),
		DayOfWeek: uniview.FlexInt(clampIntRange(p.WeekDate, 0, 6)),
		Hour:      uniview.FlexInt(clampIntRange(p.Hour, 0, 23)),
		Minute:    uniview.FlexInt(clampIntRange(p.Minute, 0, 59)),
	}
}

func (u *univiewCamera) GetTimeConfig(ctx context.Context) (dahua.TimeConfig, error) {
	tCfg, err := u.client.GetTime(ctx)
	if err != nil {
		return dahua.TimeConfig{}, wrapUniviewErr("GetTime", err)
	}
	tzH := parseUniviewTZOffsetHours(tCfg.TimeZone)
	tzDesc := tCfg.TimeZone
	if tzDesc == "" {
		tzDesc = formatUniviewTZOffset(tzH)
	}
	out := dahua.TimeConfig{
		CurrentTime:  tCfg.LocalTime,
		NTPEnable:    int(tCfg.TimeMode) == 1,
		TimeZone:     tzH,
		TimeZoneDesc: tzDesc,
		ZoneAndDST: &dahua.ZoneAndDST{
			TimeZoneIndex: tzH,
			TimeFormat:    strings.TrimSpace(tCfg.DateFormat + " " + tCfg.TimeFormat),
		},
	}
	if ntp, nerr := u.client.GetNTP(ctx); nerr == nil {
		out.NTPEnable = bool(ntp.Enabled) || out.NTPEnable
		out.NTPAddress = ntp.Address
		out.NTPPort = int(ntp.Port)
		out.UpdatePeriod = int(ntp.Interval)
	}
	if dst, derr := u.client.GetDST(ctx); derr == nil {
		out.ZoneAndDST.DSTEnable = bool(dst.Enabled)
		out.ZoneAndDST.DSTBiasMin = int(dst.Offset)
		out.ZoneAndDST.DSTStart = infoDSTPointToDahua(univiewDSTToInfo(dst.StartTime))
		out.ZoneAndDST.DSTEnd = infoDSTPointToDahua(univiewDSTToInfo(dst.EndTime))
	}
	return out, nil
}

func (u *univiewCamera) SetTimeConfig(ctx context.Context, cfg dahua.TimeConfig) error {
	var parsedTime time.Time
	hasTime := false
	if raw := strings.TrimSpace(cfg.CurrentTime); raw != "" {
		pt, err := parseDeviceDateTime(raw)
		if err != nil {
			return fmt.Errorf("uniview SetTimeConfig: %v: %w", err, ErrInvalidParam)
		}
		parsedTime = pt
		hasTime = true
	}

	cur, err := u.client.GetTime(ctx)
	if err != nil {
		return wrapUniviewErr("GetTime", err)
	}
	if cfg.NTPEnable {
		cur.TimeMode = 1
	} else {
		cur.TimeMode = 0
	}
	if hasTime {
		cur.LocalTime = parsedTime.Format("2006-01-02 15:04:05")
		cur.UTCTime = parsedTime.Unix()
	}
	if strings.TrimSpace(cfg.TimeZoneDesc) != "" {
		cur.TimeZone = strings.TrimSpace(cfg.TimeZoneDesc)
	} else if cfg.TimeZone >= -12 && cfg.TimeZone <= 14 && (cfg.TimeZone != 0 || cur.TimeZone == "") {
		cur.TimeZone = formatUniviewTZOffset(cfg.TimeZone)
	}
	if err := u.client.SetTime(ctx, cur); err != nil {
		return wrapUniviewErr("SetTime", err)
	}

	if cfg.NTPEnable || strings.TrimSpace(cfg.NTPAddress) != "" {
		ntpPort := cfg.NTPPort
		if ntpPort <= 0 {
			ntpPort = 123
		}
		period := cfg.UpdatePeriod
		if period <= 0 {
			period = 60
		}
		if err := u.client.SetNTP(ctx, uniview.NTPConfig{
			Enabled:  uniview.FlexBool(cfg.NTPEnable),
			Address:  strings.TrimSpace(cfg.NTPAddress),
			Port:     uniview.FlexInt(ntpPort),
			Interval: uniview.FlexInt(period),
		}); err != nil && !errors.Is(err, uniview.ErrUnsupported) {
			return wrapUniviewErr("SetNTP", err)
		}
	}

	if cfg.ZoneAndDST != nil {
		bias := cfg.ZoneAndDST.DSTBiasMin
		if cfg.ZoneAndDST.DSTEnable && bias <= 0 {
			bias = 60
		}
		if err := u.client.SetDST(ctx, uniview.DSTConfig{
			Enabled: uniview.FlexBool(cfg.ZoneAndDST.DSTEnable),
			Offset:  uniview.FlexInt(bias),
		}); err != nil && !errors.Is(err, uniview.ErrUnsupported) {
			return wrapUniviewErr("SetDST", err)
		}
	}
	return nil
}

// ============================================================================
// PTZControl (PUT /LAPI/V1.0/Channels/<id>/PTZ/PTZCtrl & Presets)
// ============================================================================

func (u *univiewCamera) PTZMove(ctx context.Context, channel int, code string, speed int, start bool) error {
	ch, err := u.univiewChannel(channel)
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
				return fmt.Errorf("uniview PTZMove: invalid preset index %q: %w", presetArg, ErrInvalidParam)
			}
			presetIdx = n
		}
		if presetIdx < 1 || presetIdx > 255 {
			return fmt.Errorf("uniview PTZMove: preset index %d out of range [1..255]: %w", presetIdx, ErrInvalidParam)
		}
		switch lower {
		case "gotopreset", "callpreset":
			return wrapUniviewErr("PTZCtrl(GotoPreset)", u.client.PTZCtrl(ctx, ch, uniview.PTZCmdGotoPreset, presetIdx, 0, 0))
		case "setpreset":
			return wrapUniviewErr("SetPTZPreset", u.client.SetPTZPreset(ctx, ch, presetIdx, ""))
		default:
			return wrapUniviewErr("DeletePTZPreset", u.client.DeletePTZPreset(ctx, ch, presetIdx))
		}
	}

	if !start || lower == "stop" || lower == "stopaction" {
		return wrapUniviewErr("PTZCtrl(Stop)", u.client.PTZCtrl(ctx, ch, uniview.PTZCmdStop, 0, 0, 0))
	}

	// Map kspcam speed (1..8) onto LAPI speed (1..9).
	if speed <= 0 {
		speed = 4
	}
	lapiSpeed := clampIntRange(int(math.Round(float64(speed)*9.0/8.0)), 1, 9)

	var cmd int
	switch lower {
	case "up":
		cmd = uniview.PTZCmdUp
	case "down":
		cmd = uniview.PTZCmdDown
	case "left":
		cmd = uniview.PTZCmdLeft
	case "right":
		cmd = uniview.PTZCmdRight
	case "leftup", "upleft":
		cmd = uniview.PTZCmdUpLeft
	case "rightup", "upright":
		cmd = uniview.PTZCmdUpRight
	case "leftdown", "downleft":
		cmd = uniview.PTZCmdDownLeft
	case "rightdown", "downright":
		cmd = uniview.PTZCmdDownRight
	case "zoomtele", "zoomin":
		cmd = uniview.PTZCmdZoomIn
	case "zoomwide", "zoomout":
		cmd = uniview.PTZCmdZoomOut
	case "focusnear", "near":
		cmd = uniview.PTZCmdFocusNear
	case "focusfar", "far":
		cmd = uniview.PTZCmdFocusFar
	case "irislarge", "irisopen":
		cmd = uniview.PTZCmdIrisOpen
	case "irissmall", "irisclose":
		cmd = uniview.PTZCmdIrisClose
	default:
		return fmt.Errorf("uniview PTZMove: unknown PTZ code %q: %w", code, ErrInvalidParam)
	}
	return wrapUniviewErr("PTZCtrl", u.client.PTZCtrl(ctx, ch, cmd, lapiSpeed, lapiSpeed, 0))
}
