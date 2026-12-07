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
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/tvt"
)

// Compile-time OOP interface conformance assertions for core tvtCamera capabilities.
var (
	_ Camera             = (*tvtCamera)(nil)
	_ FPSSettings        = (*tvtCamera)(nil)
	_ DeviceIdentity     = (*tvtCamera)(nil)
	_ Rebooter           = (*tvtCamera)(nil)
	_ StorageManager     = (*tvtCamera)(nil)
	_ RemoteDeviceLister = (*tvtCamera)(nil)
	_ Recorder           = (*tvtCamera)(nil)
	_ PictureSettings    = (*tvtCamera)(nil)
	_ NetworkSettings    = (*tvtCamera)(nil)
	_ AutoRebootConfig   = (*tvtCamera)(nil)
	_ DeviceTimeConfig   = (*tvtCamera)(nil)
	_ PTZControl         = (*tvtCamera)(nil)
)

// tvtCamera adapts *tvt.Client (dual-plane NVMS-9000 HTTP XML + ONVIF 19.6
// Profile S/G + zero-CPU RTSP replay) to kspcam's vendor-agnostic Camera and
// capability interfaces.
type tvtCamera struct {
	client  *tvt.Client
	device  config.Device
	timeout time.Duration
}

// wrapTVTErr maps internal/tvt sentinel errors onto canonical package camera
// errors so the server layer maps them consistently to HTTP 400 / 403 / 501.
func wrapTVTErr(op string, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, ErrInvalidParam) || errors.Is(err, ErrUnsupported) || errors.Is(err, ErrAuthorityDenied) {
		return err
	}
	if errors.Is(err, tvt.ErrAuthorityDenied) {
		return fmt.Errorf("tvt %s: %w: %v", op, ErrAuthorityDenied, err)
	}
	if errors.Is(err, tvt.ErrInvalidParam) {
		return fmt.Errorf("tvt %s: %w: %v", op, ErrInvalidParam, err)
	}
	if errors.Is(err, tvt.ErrUnsupported) {
		return fmt.Errorf("tvt %s: %w: %v", op, ErrUnsupported, err)
	}
	return fmt.Errorf("tvt %s: %w", op, err)
}

func validTVTIPv4(s string) bool {
	ip := net.ParseIP(strings.TrimSpace(s))
	return ip != nil && ip.To4() != nil
}

func tvtBoolStr(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

func toTVTStreamInfo(info tvt.StreamInfo) StreamInfo {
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

func (t *tvtCamera) resolveChannel(channel int) int {
	if channel == 0 && t.device.NVRChannel > 0 && t.device.NVRID == "" {
		return t.device.NVRChannel - 1
	}
	return channel
}

func (t *tvtCamera) tvtChannel(channel int) (int, error) {
	if channel < 0 {
		return 0, fmt.Errorf("channel %d must be >= 0: %w", channel, ErrInvalidParam)
	}
	return t.resolveChannel(channel), nil
}

// ensurePlane ensures the client has negotiated either Plane 1 (NVMS-9000 XML)
// or Plane 2 (ONVIF-only) before branching on IsXMLAuthed() / IsONVIFOnly().
func (t *tvtCamera) ensurePlane(ctx context.Context) error {
	if t.client.IsXMLAuthed() || t.client.IsONVIFOnly() {
		return nil
	}
	_, err := t.client.GetDeviceInfo(ctx)
	if t.client.IsXMLAuthed() || t.client.IsONVIFOnly() {
		return nil
	}
	return err
}

func (t *tvtCamera) Close() error {
	return t.client.Close()
}

func (t *tvtCamera) GetSerialNumber(ctx context.Context) (string, error) {
	sn, err := t.client.GetSerialNumber(ctx)
	return sn, wrapTVTErr("GetSerialNumber", err)
}

func (t *tvtCamera) Probe(ctx context.Context) ([]StreamInfo, error) {
	if t.device.NVRChannel > 0 && !t.device.IsNVR && t.device.NVRID == "" {
		ch := t.device.NVRChannel - 1
		var out []StreamInfo
		for _, s := range []int{StreamMain, StreamSub1} {
			info, err := t.client.GetStreamInfo(ctx, ch, s)
			if err == nil {
				si := toTVTStreamInfo(info)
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
		return nil, wrapTVTErr("ProbeAll", err)
	}
	out := make([]StreamInfo, 0, len(infos))
	for _, i := range infos {
		out = append(out, toTVTStreamInfo(i))
	}
	return out, nil
}

func normalizeTVTCodecLabel(codec string) string {
	switch strings.ToUpper(strings.TrimSpace(codec)) {
	case "H.265", "H265", "H265S", "H265+", "HEVC":
		return "H.265"
	case "H.264", "H264", "H264H", "H264B", "H264S", "H264+", "AVC":
		return "H.264"
	case "MJPEG", "MJPG", "JPEG":
		return "MJPEG"
	default:
		return strings.TrimSpace(codec)
	}
}

func (t *tvtCamera) GetFPSCapability(ctx context.Context, channel, stream, width, height int, codec string) (FPSCapability, error) {
	ch, err := t.tvtChannel(channel)
	if err != nil {
		return FPSCapability{}, err
	}
	info, err := t.client.GetStreamInfo(ctx, ch, stream)
	if err != nil {
		return FPSCapability{}, wrapTVTErr("GetFPSCapability", err)
	}

	// Primary source: real ONVIF Media2 GetVideoEncoderConfigurationOptions
	// (reports exact per-codec / per-resolution frame-rate ceiling instead of hardcoded 30).
	opts, optsErr := t.client.GetVideoEncoderOptionsONVIF(ctx, ch, stream)
	if optsErr == nil && opts.MaxFPS > 0 {
		maxFPS := 0
		wantCodec := normalizeTVTCodecLabel(codec)
		if wantCodec != "" {
			for _, co := range opts.ByCodec {
				if !strings.EqualFold(normalizeTVTCodecLabel(co.Encoding), wantCodec) {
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
	}

	// Secondary source on XML plane: queryBasicCfg VideoType (PAL=25fps, NTSC=30fps).
	if t.client.IsXMLAuthed() {
		if basic, berr := t.client.GetBasicCfg(ctx); berr == nil && basic != nil {
			switch strings.ToUpper(strings.TrimSpace(basic.VideoType)) {
			case "PAL":
				return safeFPSCapability(info.FPS, 25, nil), nil
			case "NTSC":
				return safeFPSCapability(info.FPS, 30, nil), nil
			}
		}
	}

	return safeFPSCapability(info.FPS, 0, optsErr), nil
}

func (t *tvtCamera) setStreamConfigDual(ctx context.Context, ch, stream int, mutate func(*tvt.StreamInfo), onvifUpd tvt.ONVIFVideoEncoderUpdate) error {
	if !t.client.IsONVIFOnly() {
		err := t.client.SetStreamConfig(ctx, ch, stream, mutate)
		if err == nil {
			return nil
		}
		if !t.client.IsONVIFOnly() {
			return wrapTVTErr("SetStreamConfig", err)
		}
	}
	return wrapTVTErr("SetVideoEncoderONVIF", t.client.SetVideoEncoderONVIF(ctx, ch, stream, onvifUpd))
}

func (t *tvtCamera) Apply(ctx context.Context, profile Profile, emit func(StepResult)) []StepResult {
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
					Detail: "TVT NVR giữ nguyên cấu hình audio phần cứng (Shinobi acodec=no 0% CPU)",
				})
			}
		}
		if profile.SetOSD && len(profile.OSDLines) > 0 {
			add(t.applyOSD(ctx, ch, profile.OSDLines))
		}
	}
	return steps
}

func (t *tvtCamera) applyCodec(ctx context.Context, ch, stream int, streamName, codec, prof string) StepResult {
	step := StepResult{Step: fmt.Sprintf("codec %s", streamName)}
	wantNorm := normalizeTVTCodecLabel(codec)
	before, err := t.client.GetStreamInfo(ctx, ch, stream)
	if err == nil && strings.EqualFold(normalizeTVTCodecLabel(before.Compression), wantNorm) && (prof == "" || strings.EqualFold(before.Profile, prof)) {
		step.OK = true
		step.Detail = fmt.Sprintf("đã ở %s từ trước, bỏ qua", before.Compression)
		return step
	}
	upd := tvt.ONVIFVideoEncoderUpdate{Encoding: &wantNorm}
	if strings.TrimSpace(prof) != "" {
		p := strings.TrimSpace(prof)
		upd.Profile = &p
	}
	if err := t.setStreamConfigDual(ctx, ch, stream, func(si *tvt.StreamInfo) {
		si.Compression = wantNorm
		if prof != "" {
			si.Profile = prof
		}
	}, upd); err != nil {
		step.Err = err.Error()
		return step
	}
	after, err := t.client.GetStreamInfo(ctx, ch, stream)
	if err != nil {
		step.Err = err.Error()
		return step
	}
	if !strings.EqualFold(normalizeTVTCodecLabel(after.Compression), wantNorm) {
		step.Err = fmt.Sprintf("thiết bị vẫn giữ codec %s", after.Compression)
		return step
	}
	step.OK = true
	step.Detail = fmt.Sprintf("%s → %s", before.Compression, after.Compression)
	return step
}

func (t *tvtCamera) applyResolution(ctx context.Context, ch, stream int, streamName string, w, h int) StepResult {
	step := StepResult{Step: fmt.Sprintf("độ phân giải %s", streamName)}
	before, err := t.client.GetStreamInfo(ctx, ch, stream)
	if err == nil && before.Width == w && before.Height == h {
		step.OK = true
		step.Detail = fmt.Sprintf("đã ở %dx%d từ trước, bỏ qua", w, h)
		return step
	}
	wCopy, hCopy := w, h
	if err := t.setStreamConfigDual(ctx, ch, stream, func(si *tvt.StreamInfo) {
		si.Width = w
		si.Height = h
	}, tvt.ONVIFVideoEncoderUpdate{Width: &wCopy, Height: &hCopy}); err != nil {
		step.Err = err.Error()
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

func (t *tvtCamera) applyFPS(ctx context.Context, ch, stream int, streamName string, requested int) StepResult {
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
	fpsF := float64(target)
	if err := t.setStreamConfigDual(ctx, ch, stream, func(si *tvt.StreamInfo) {
		si.FPS = target
	}, tvt.ONVIFVideoEncoderUpdate{FPS: &fpsF}); err != nil {
		step.Err = err.Error()
		return step
	}
	after, err := t.client.GetStreamInfo(ctx, ch, stream)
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

func (t *tvtCamera) applyGOP(ctx context.Context, ch, stream int, streamName string, gop int) StepResult {
	step := StepResult{Step: fmt.Sprintf("GOP %s", streamName)}
	before, err := t.client.GetStreamInfo(ctx, ch, stream)
	if err == nil && before.GOP == gop {
		step.OK = true
		step.Detail = fmt.Sprintf("đã ở GOP %d từ trước, bỏ qua", gop)
		return step
	}
	gopCopy := gop
	if err := t.setStreamConfigDual(ctx, ch, stream, func(si *tvt.StreamInfo) {
		si.GOP = gop
	}, tvt.ONVIFVideoEncoderUpdate{GovLength: &gopCopy}); err != nil {
		step.Err = err.Error()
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

func (t *tvtCamera) applyBitrate(ctx context.Context, ch, stream int, streamName string, kbps int, mode string) StepResult {
	step := StepResult{Step: fmt.Sprintf("bitrate %s", streamName)}
	before, err := t.client.GetStreamInfo(ctx, ch, stream)
	if err == nil && before.BitRate == kbps && (mode == "" || strings.EqualFold(before.BitRateControl, mode)) {
		step.OK = true
		step.Detail = fmt.Sprintf("đã ở %d kbps (%s) từ trước, bỏ qua", kbps, before.BitRateControl)
		return step
	}
	brCopy := kbps
	upd := tvt.ONVIFVideoEncoderUpdate{BitrateKbps: &brCopy}
	if strings.TrimSpace(mode) != "" {
		cbr := strings.EqualFold(strings.TrimSpace(mode), "CBR")
		upd.ConstantBR = &cbr
	}
	if err := t.setStreamConfigDual(ctx, ch, stream, func(si *tvt.StreamInfo) {
		si.BitRate = kbps
		if mode != "" {
			si.BitRateControl = mode
		}
	}, upd); err != nil {
		step.Err = err.Error()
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

func (t *tvtCamera) applySmartCodec(ctx context.Context, ch, stream int, enable bool) StepResult {
	step := StepResult{Step: "smart codec"}
	before, err := t.client.GetStreamInfo(ctx, ch, stream)
	if err == nil && before.SmartCodec == enable {
		step.OK = true
		step.Detail = fmt.Sprintf("SmartCodec đã %v từ trước, bỏ qua", enable)
		return step
	}
	if t.client.IsONVIFOnly() {
		step.Err = wrapTVTErr("SmartCodec", tvt.ErrAuthorityDenied).Error()
		return step
	}
	if err := t.client.SetStreamConfig(ctx, ch, stream, func(si *tvt.StreamInfo) {
		si.SmartCodec = enable
	}); err != nil {
		step.Err = wrapTVTErr("SmartCodec", err).Error()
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

func (t *tvtCamera) applyOSD(ctx context.Context, ch int, lines []string) StepResult {
	step := StepResult{Step: fmt.Sprintf("OSD K%d", ch+1)}
	camName := t.device.ChannelName
	if camName == "" {
		camName = t.device.Name
	}
	expanded := make([]string, 0, len(lines))
	for _, l := range lines {
		expanded = append(expanded, strings.ReplaceAll(l, "{name}", camName))
	}
	n, err := t.SetOSDLines(ctx, ch, expanded, []bool{true})
	if err != nil {
		step.Err = err.Error()
		return step
	}
	step.OK = true
	step.Detail = fmt.Sprintf("đã ghi %d dòng OSD", n)
	return step
}

func (t *tvtCamera) ChangePassword(ctx context.Context, newUser, newPass string) error {
	if newPass == "" {
		return fmt.Errorf("tvt ChangePassword: new password is required: %w", ErrInvalidParam)
	}
	return wrapTVTErr("ChangePassword", t.client.EditUserPasswordXML(ctx, strings.TrimSpace(newUser), "", newPass))
}

func (t *tvtCamera) Snapshot(ctx context.Context, channel, stream int) ([]byte, error) {
	ch, err := t.tvtChannel(channel)
	if err != nil {
		return nil, err
	}
	data, err := t.client.Snapshot(ctx, ch, stream)
	return data, wrapTVTErr("Snapshot", err)
}

func (t *tvtCamera) ChannelInfo(ctx context.Context, channel int) (string, []string, []bool, bool, error) {
	ch, err := t.tvtChannel(channel)
	if err != nil {
		return "", nil, nil, false, err
	}
	if !t.client.IsONVIFOnly() {
		name, lines, enabled, ok, err := t.client.GetChannelOSD(ctx, ch)
		if err == nil && ok {
			return name, lines, enabled, true, nil
		}
		if err != nil && !t.client.IsONVIFOnly() {
			return "", nil, nil, false, wrapTVTErr("GetChannelOSD", err)
		}
	}
	// Plane 2: ONVIF Media2 GetChannelOSDONVIF (works for ALL channels 1..N incl. Ch16 & Ch04).
	chOSD, oerr := t.client.GetChannelOSDONVIF(ctx, ch)
	if oerr != nil {
		if ctx != nil && ctx.Err() != nil {
			return "", nil, nil, false, ctx.Err()
		}
		if errors.Is(oerr, tvt.ErrAuthFailed) {
			return "", nil, nil, false, wrapTVTErr("GetChannelOSDONVIF", oerr)
		}
		return fmt.Sprintf("Channel %02d", ch+1), nil, nil, false, nil
	}
	if chOSD.Plain != nil {
		nm := chOSD.Plain.PlainText
		return nm, []string{nm}, []bool{strings.TrimSpace(nm) != ""}, true, nil
	}
	return fmt.Sprintf("Channel %02d", ch+1), nil, nil, false, nil
}

func (t *tvtCamera) SetChannelName(ctx context.Context, channel int, name string) error {
	ch, err := t.tvtChannel(channel)
	if err != nil {
		return err
	}
	if !t.client.IsONVIFOnly() {
		err := t.client.SetChannelName(ctx, ch, name)
		if err == nil {
			return nil
		}
		if !t.client.IsONVIFOnly() {
			return wrapTVTErr("SetChannelName", err)
		}
	}
	txt := name
	return wrapTVTErr("SetChannelName(ONVIF)", t.client.SetOSDONVIF(ctx, ch, tvt.ONVIFOSDUpdate{PlainText: &txt}))
}

func (t *tvtCamera) SetOSDLines(ctx context.Context, channel int, lines []string, enabled []bool) (int, error) {
	ch, err := t.tvtChannel(channel)
	if err != nil {
		return 0, err
	}
	if len(lines) == 0 {
		return 0, nil
	}
	if !t.client.IsONVIFOnly() {
		n, err := t.client.SetOSD(ctx, ch, lines, enabled)
		if err == nil {
			return n, nil
		}
		if !t.client.IsONVIFOnly() {
			return 0, wrapTVTErr("SetOSDLines", err)
		}
	}
	txt := strings.TrimSpace(lines[0])
	if len(enabled) > 0 && !enabled[0] {
		txt = ""
	}
	if err := t.client.SetOSDONVIF(ctx, ch, tvt.ONVIFOSDUpdate{PlainText: &txt}); err != nil {
		return 0, wrapTVTErr("SetOSDLines(ONVIF)", err)
	}
	return 1, nil
}

func (t *tvtCamera) Reboot(ctx context.Context) error {
	return wrapTVTErr("Reboot", t.client.Reboot(ctx))
}

func (t *tvtCamera) GetStorageInfo(ctx context.Context) ([]dahua.StorageDevice, error) {
	devs, err := t.client.GetStorageInfo(ctx)
	return devs, wrapTVTErr("GetStorageInfo", err)
}

func (t *tvtCamera) FormatStorage(ctx context.Context, name string) error {
	if strings.TrimSpace(name) == "" {
		return fmt.Errorf("tvt FormatStorage: disk name/id is required: %w", ErrInvalidParam)
	}
	return wrapTVTErr("FormatStorage", t.client.FormatDisk(ctx, name))
}

func (t *tvtCamera) GetRemoteDevices(ctx context.Context) ([]dahua.RemoteChannel, error) {
	devs, err := t.client.GetRemoteDevices(ctx)
	return devs, wrapTVTErr("GetRemoteDevices", err)
}

func (t *tvtCamera) FindRecordings(ctx context.Context, channel int, start, end time.Time) ([]dahua.Recording, error) {
	ch, err := t.tvtChannel(channel)
	if err != nil {
		return nil, err
	}
	recs, err := t.client.FindRecordings(ctx, ch, start, end)
	return recs, wrapTVTErr("FindRecordings", err)
}

func (t *tvtCamera) StreamPlayback(ctx context.Context, w io.Writer, channel int, start, end time.Time) error {
	ch, err := t.tvtChannel(channel)
	if err != nil {
		return err
	}
	return wrapTVTErr("StreamPlayback", t.client.StreamPlaybackFast(ctx, w, ch, start, end))
}

func (t *tvtCamera) StreamPlaybackFast(ctx context.Context, w io.Writer, channel int, start, end time.Time) error {
	ch, err := t.tvtChannel(channel)
	if err != nil {
		return err
	}
	return wrapTVTErr("StreamPlaybackFast", t.client.StreamPlaybackFast(ctx, w, ch, start, end))
}

func (t *tvtCamera) StreamNative(ctx context.Context, w io.Writer, channel int, start, end time.Time) error {
	ch, err := t.tvtChannel(channel)
	if err != nil {
		return err
	}
	return wrapTVTErr("StreamNative", t.client.StreamNative(ctx, w, ch, start, end))
}

// ============================================================================
// PictureSettings (Dual-Plane: NVMS-9000 ChlVideoParam / ONVIF Imaging)
// ============================================================================

func tvtIRCutToDayNightCode(mode string) int {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "day", "color", "on", "0":
		return 0
	case "night", "bw", "blackwhite", "off", "2":
		return 2
	default:
		return 1 // auto
	}
}

func tvtDayNightCodeToXML(v any) (string, bool) {
	if s, ok := v.(string); ok {
		switch strings.ToLower(strings.TrimSpace(s)) {
		case "day", "color", "0":
			return "day", true
		case "auto", "1":
			return "auto", true
		case "night", "bw", "b&w", "blackwhite", "2":
			return "night", true
		case "schedule":
			return "schedule", true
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

func tvtDayNightCodeToONVIF(v any) (string, bool) {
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
			return "ON", true // IR cut filter inserted -> Day/Color
		case 2:
			return "OFF", true // IR cut filter removed -> Night/B&W
		default:
			return "AUTO", true
		}
	}
	return "", false
}

func tvtBLCModeToCode(mode string) int {
	switch strings.ToUpper(strings.TrimSpace(mode)) {
	case "BLC", "ON", "1":
		return 1
	case "HLC", "2":
		return 2
	case "HWDR", "WDR", "3":
		return 3
	default:
		return 0
	}
}

func tvtAntiflickerToCode(s string) int {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "60hz", "60", "1":
		return 1
	case "off", "close", "none", "2":
		return 2
	default:
		return 0 // 50Hz
	}
}

func tvtWBModeToCode(mode string) int {
	if strings.EqualFold(strings.TrimSpace(mode), "manual") {
		return 0
	}
	return 13 // AUTO
}

func tvtWBCodeToMode(v any) (string, bool) {
	if s, ok := v.(string); ok {
		switch strings.ToLower(strings.TrimSpace(s)) {
		case "manual", "mwb", "0":
			return "manual", true
		case "auto", "awb", "13", "1":
			return "auto", true
		}
	}
	if n, ok := toIntClamped(v, 0, 16); ok {
		if n == 0 {
			return "manual", true
		}
		return "auto", true
	}
	return "", false
}

func tvtXMLPictureToMaps(p *tvt.ChlVideoParam) (color, options map[string]any) {
	color = map[string]any{
		"Brightness": p.Bright,
		"Contrast":   p.Contrast,
		"Saturation": p.Saturation,
		"Sharpness":  p.SharpenValue,
		"Hue":        p.Hue,
	}
	wdrEnable := 0
	if p.WDRSwitch {
		wdrEnable = 1
	}
	nrMode := 0
	if p.DenoiseSwitch {
		nrMode = 1
	}
	rot := 0
	if n, err := strconv.Atoi(strings.TrimSpace(p.ImageRotate)); err == nil {
		rot = n
	}
	options = map[string]any{
		"Flip":               p.FlipSwitch,
		"Mirror":             p.MirrorSwitch,
		"Rotation":           rot,
		"DayNightColor":      tvtIRCutToDayNightCode(p.IRCutMode),
		"WDREnable":          wdrEnable,
		"WDRLevel":           p.WDRValue,
		"BacklightMode":      tvtBLCModeToCode(p.BLCMode),
		"HWDRLevel":          p.HWDRLevel,
		"SmartIR":            p.SmartIRSwitch,
		"SmartIRLevel":       p.SmartIRLevel,
		"AntiFlicker":        tvtAntiflickerToCode(p.Antiflicker),
		"WhiteBalance":       tvtWBModeToCode(p.WhiteBalanceMode),
		"WhiteBalanceRed":    p.WhiteBalanceRed,
		"WhiteBalanceBlue":   p.WhiteBalanceBlue,
		"NoiseReduceMode":    nrMode,
		"NoiseReduceLevel":   p.DenoiseValue,
		"SharpenSwitch":      p.SharpenSwitch,
		"DefogEnable":        p.FogReductionSwitch,
		"DefogMode":          p.FogReductionMode,
		"DefogLevel":         p.FogReductionLevel,
		"WhiteLightMode":     p.WhiteLightMode,
		"WhiteLightStrength": p.WhiteLightStrength,
		"Shutter":            p.Shutter,
		"GainMode":           p.GainMode,
		"Gain":               p.Gain,
	}
	return color, options
}

func tvtONVIFPictureToMaps(img tvt.ONVIFImagingSettings) (color, options map[string]any) {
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
		options["DayNightColor"] = tvtIRCutToDayNightCode(img.IrCutFilter)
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
		options["WhiteBalance"] = tvtWBModeToCode(img.WhiteBalance.Mode)
		options["WhiteBalanceRed"] = int(math.Round(img.WhiteBalance.CrGain))
		options["WhiteBalanceBlue"] = int(math.Round(img.WhiteBalance.CbGain))
	}
	return color, options
}

func (t *tvtCamera) GetPicture(ctx context.Context, channel int) (map[string]any, map[string]any, error) {
	ch, err := t.tvtChannel(channel)
	if err != nil {
		return nil, nil, err
	}
	if !t.client.IsONVIFOnly() {
		p, xerr := t.client.GetChlVideoParam(ctx, ch)
		if xerr == nil {
			col, opts := tvtXMLPictureToMaps(p)
			return col, opts, nil
		}
		if !t.client.IsONVIFOnly() {
			return nil, nil, wrapTVTErr("GetChlVideoParam", xerr)
		}
	}
	img, oerr := t.client.GetImagingSettingsONVIF(ctx, ch)
	if oerr != nil {
		return nil, nil, wrapTVTErr("GetImagingSettingsONVIF", oerr)
	}
	col, opts := tvtONVIFPictureToMaps(img)
	return col, opts, nil
}

func (t *tvtCamera) SetPicture(ctx context.Context, channel int, colorChanges, optionsChanges map[string]any) (map[string]any, map[string]any, error) {
	ch, err := t.tvtChannel(channel)
	if err != nil {
		return nil, nil, err
	}

	if !t.client.IsONVIFOnly() {
		cur, xerr := t.client.GetChlVideoParam(ctx, ch)
		if xerr == nil {
			if colorChanges != nil {
				if v, ok := colorChanges["Brightness"]; ok {
					if n, valid := toIntClamped(v, 0, 255); valid {
						cur.Bright = n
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
				if v, ok := colorChanges["Hue"]; ok {
					if n, valid := toIntClamped(v, 0, 255); valid {
						cur.Hue = n
					}
				}
				if v, ok := colorChanges["Sharpness"]; ok {
					if n, valid := toIntClamped(v, 0, 255); valid {
						cur.SharpenValue = n
						cur.SharpenSwitch = n > 0
					}
				}
			}
			if optionsChanges != nil {
				if v, ok := optionsChanges["Flip"]; ok {
					if b, valid := toBoolValue(v); valid {
						cur.FlipSwitch = b
					}
				}
				if v, ok := optionsChanges["Mirror"]; ok {
					if b, valid := toBoolValue(v); valid {
						cur.MirrorSwitch = b
					}
				}
				if v, ok := optionsChanges["Rotation"]; ok {
					if n, valid := toIntClamped(v, 0, 270); valid {
						cur.ImageRotate = strconv.Itoa(n)
					}
				}
				if v, ok := optionsChanges["DayNightColor"]; ok {
					if mode, valid := tvtDayNightCodeToXML(v); valid {
						cur.IRCutMode = mode
					}
				}
				if v, ok := optionsChanges["WDREnable"]; ok {
					if code, valid := parseWDREnableCode(v); valid {
						cur.WDRSwitch = code > 0
					}
				}
				if v, ok := optionsChanges["WDRLevel"]; ok {
					if n, valid := toIntClamped(v, 0, 100); valid {
						cur.WDRValue = n
					}
				}
				if v, ok := optionsChanges["BacklightMode"]; ok {
					if s, isStr := v.(string); isStr && strings.TrimSpace(s) != "" {
						cur.BLCMode = strings.TrimSpace(s)
					} else if code, valid := parseBacklightModeCode(v); valid {
						switch code {
						case 0:
							cur.BLCMode = "off"
						case 1:
							cur.BLCMode = "BLC"
						case 2:
							cur.BLCMode = "HLC"
						default:
							cur.BLCMode = "HWDR"
						}
					}
				}
				if v, ok := optionsChanges["HWDRLevel"]; ok {
					if n, valid := toIntClamped(v, 0, 100); valid {
						cur.HWDRLevel = n
					}
				}
				if v, ok := optionsChanges["SmartIR"]; ok {
					if b, valid := toBoolValue(v); valid {
						cur.SmartIRSwitch = b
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
					if mode, valid := tvtWBCodeToMode(v); valid {
						cur.WhiteBalanceMode = mode
					}
				}
				if v, ok := optionsChanges["WhiteBalanceRed"]; ok {
					if n, valid := toIntClamped(v, 0, 255); valid {
						cur.WhiteBalanceRed = n
					}
				}
				if v, ok := optionsChanges["WhiteBalanceBlue"]; ok {
					if n, valid := toIntClamped(v, 0, 255); valid {
						cur.WhiteBalanceBlue = n
					}
				}
				if v, ok := optionsChanges["NoiseReduceMode"]; ok {
					if code, valid := parseNoiseReduceModeCode(v); valid {
						cur.DenoiseSwitch = code > 0
					}
				}
				if v, ok := optionsChanges["NoiseReduceLevel"]; ok {
					if n, valid := toIntClamped(v, 0, 100); valid {
						cur.DenoiseValue = n
						if n > 0 {
							cur.DenoiseSwitch = true
						}
					}
				}
				if v, ok := optionsChanges["DefogEnable"]; ok {
					if b, valid := toBoolValue(v); valid {
						cur.FogReductionSwitch = b
					}
				}
				if v, ok := optionsChanges["DefogLevel"]; ok {
					if n, valid := toIntClamped(v, 0, 100); valid {
						cur.FogReductionLevel = n
					}
				}
			}
			if err := t.client.SetChlVideoParam(ctx, ch, *cur); err != nil {
				return nil, nil, wrapTVTErr("SetChlVideoParam", err)
			}
			return t.GetPicture(ctx, channel)
		}
		if !t.client.IsONVIFOnly() {
			return nil, nil, wrapTVTErr("GetChlVideoParam", xerr)
		}
	}

	// Plane 2: ONVIF Imaging SetImagingSettingsONVIF.
	var upd tvt.ONVIFImagingUpdate
	if colorChanges != nil {
		if v, ok := colorChanges["Brightness"]; ok {
			if n, valid := toIntClamped(v, 0, 255); valid {
				f := float64(n)
				upd.Brightness = &f
			}
		}
		if v, ok := colorChanges["Contrast"]; ok {
			if n, valid := toIntClamped(v, 0, 255); valid {
				f := float64(n)
				upd.Contrast = &f
			}
		}
		if v, ok := colorChanges["Saturation"]; ok {
			if n, valid := toIntClamped(v, 0, 255); valid {
				f := float64(n)
				upd.ColorSaturation = &f
			}
		}
		if v, ok := colorChanges["Sharpness"]; ok {
			if n, valid := toIntClamped(v, 0, 255); valid {
				f := float64(n)
				upd.Sharpness = &f
			}
		}
	}
	if optionsChanges != nil {
		if v, ok := optionsChanges["DayNightColor"]; ok {
			if mode, valid := tvtDayNightCodeToONVIF(v); valid {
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
				f := float64(n)
				upd.BacklightLevel = &f
			}
		}
		if v, ok := optionsChanges["WhiteBalance"]; ok {
			if mode, valid := tvtWBCodeToMode(v); valid {
				m := strings.ToUpper(mode)
				upd.WhiteBalanceMode = &m
			}
		}
		if v, ok := optionsChanges["WhiteBalanceRed"]; ok {
			if n, valid := toIntClamped(v, 0, 255); valid {
				f := float64(n)
				upd.WhiteBalanceCrGain = &f
			}
		}
		if v, ok := optionsChanges["WhiteBalanceBlue"]; ok {
			if n, valid := toIntClamped(v, 0, 255); valid {
				f := float64(n)
				upd.WhiteBalanceCbGain = &f
			}
		}
	}
	if err := t.client.SetImagingSettingsONVIF(ctx, ch, upd); err != nil {
		return nil, nil, wrapTVTErr("SetImagingSettingsONVIF", err)
	}
	return t.GetPicture(ctx, channel)
}

func (t *tvtCamera) GetPictureCaps(ctx context.Context, channel int) (map[string]any, error) {
	ch, err := t.tvtChannel(channel)
	if err != nil {
		return nil, err
	}
	if err := t.ensurePlane(ctx); err != nil {
		return nil, wrapTVTErr("GetPictureCaps", err)
	}
	if t.client.IsXMLAuthed() {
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
			"NightOptions":    "false",
		}, nil
	}
	opts, oerr := t.client.GetImagingOptionsONVIF(ctx, ch)
	if oerr != nil {
		return nil, wrapTVTErr("GetImagingOptionsONVIF", oerr)
	}
	colorMax := 100
	if opts.Brightness != nil && opts.Brightness.Max > 0 {
		colorMax = int(math.Round(opts.Brightness.Max))
	}
	caps := map[string]any{
		"colorMax":        colorMax,
		"SetColor":        tvtBoolStr(opts.Brightness != nil || opts.Contrast != nil || opts.ColorSaturation != nil),
		"Sharpness":       tvtBoolStr(opts.Sharpness != nil),
		"Hue":             "false",
		"Flip":            "false",
		"Mirror":          "false",
		"Rotate90":        "false",
		"DayNightColor":   tvtBoolStr(len(opts.IrCutFilterModes) > 0),
		"WDREnable":       tvtBoolStr(len(opts.WDRModes) > 0),
		"BacklightMode":   tvtBoolStr(len(opts.BacklightModes) > 0),
		"HLC":             "false",
		"SmartIR":         "false",
		"AntiFlicker":     "false",
		"WhiteBalance":    tvtBoolStr(len(opts.WhiteBalanceModes) > 0),
		"NoiseReduceMode": "false",
		"Defog":           "false",
		"ExposureMode":    "false",
		"NightOptions":    "false",
	}
	if opts.Sharpness != nil && opts.Sharpness.Max > 0 {
		caps["sharpnessMax"] = int(math.Round(opts.Sharpness.Max))
	}
	return caps, nil
}

// ============================================================================
// NetworkSettings (Dual-Plane: XML NetCfgV2 / ONVIF Network+DNS+Gateway)
// ============================================================================

func (t *tvtCamera) GetNetworkConfig(ctx context.Context) (dahua.NetworkConfig, error) {
	if !t.client.IsONVIFOnly() {
		netCfg, xerr := t.client.GetNetCfgV2(ctx)
		if xerr == nil {
			out := dahua.NetworkConfig{
				DefaultInterface: netCfg.DefaultNIC,
				Interfaces:       make(map[string]map[string]any, len(netCfg.NICs)),
			}
			for i, n := range netCfg.NICs {
				id := strings.TrimSpace(n.ID)
				if id == "" {
					id = fmt.Sprintf("eth%d", i)
				}
				if out.DefaultInterface == "" && i == 0 {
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
					"DhcpEnable":      n.DHCPSwitch,
					"IPAddress":       n.IP,
					"SubnetMask":      n.Mask,
					"DefaultGateway":  n.Gateway,
					"DnsServers":      dns,
					"MTU":             n.MTU,
					"PhysicalAddress": n.MAC,
				}
			}
			return out, nil
		}
		if !t.client.IsONVIFOnly() {
			return dahua.NetworkConfig{}, wrapTVTErr("GetNetCfgV2", xerr)
		}
	}

	// Plane 2: ONVIF GetNetworkInterfaces + GetDNS + GetDefaultGateway.
	ifaces, err := t.client.GetNetworkInterfacesONVIF(ctx)
	if err != nil {
		return dahua.NetworkConfig{}, wrapTVTErr("GetNetworkInterfacesONVIF", err)
	}
	var dnsServers []string
	if dnsInfo, derr := t.client.GetDNSONVIF(ctx); derr == nil {
		dnsServers = append(dnsServers, dnsInfo.Servers...)
	}
	gw := ""
	if gws, gerr := t.client.GetDefaultGatewayONVIF(ctx); gerr == nil && len(gws) > 0 {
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

func (t *tvtCamera) SetStaticIP(ctx context.Context, iface string, dhcpEnable bool, ip, mask, gateway string, dns []string) error {
	ip = strings.TrimSpace(ip)
	mask = strings.TrimSpace(mask)
	gateway = strings.TrimSpace(gateway)

	if !dhcpEnable {
		if !validTVTIPv4(ip) {
			return fmt.Errorf("tvt SetStaticIP: invalid IPv4 address %q: %w", ip, ErrInvalidParam)
		}
		if !validTVTIPv4(mask) {
			return fmt.Errorf("tvt SetStaticIP: invalid IPv4 subnet mask %q: %w", mask, ErrInvalidParam)
		}
		if gateway != "" && !validTVTIPv4(gateway) {
			return fmt.Errorf("tvt SetStaticIP: invalid IPv4 gateway %q: %w", gateway, ErrInvalidParam)
		}
	}
	cleanDNS := make([]string, 0, len(dns))
	for _, d := range dns {
		d = strings.TrimSpace(d)
		if d == "" {
			continue
		}
		if !validTVTIPv4(d) {
			return fmt.Errorf("tvt SetStaticIP: invalid IPv4 DNS %q: %w", d, ErrInvalidParam)
		}
		cleanDNS = append(cleanDNS, d)
	}

	if !t.client.IsONVIFOnly() {
		cur, xerr := t.client.GetNetCfgV2(ctx)
		if xerr == nil {
			targetIdx := -1
			wantIface := strings.TrimSpace(iface)
			if wantIface == "" {
				wantIface = cur.DefaultNIC
			}
			for i := range cur.NICs {
				if wantIface == "" || strings.EqualFold(cur.NICs[i].ID, wantIface) {
					targetIdx = i
					break
				}
			}
			if targetIdx < 0 && len(cur.NICs) > 0 {
				targetIdx = 0
			}
			if targetIdx < 0 {
				id := wantIface
				if id == "" {
					id = "eth0"
				}
				cur.NICs = append(cur.NICs, tvt.NICConfigXML{ID: id})
				targetIdx = 0
			}
			nic := &cur.NICs[targetIdx]
			nic.DHCPSwitch = dhcpEnable
			if !dhcpEnable {
				nic.IP = ip
				nic.Mask = mask
				if gateway != "" {
					nic.Gateway = gateway
				}
				nic.IPv4DNSDHCPSwitch = false
			} else {
				nic.IPv4DNSDHCPSwitch = len(cleanDNS) == 0
			}
			if len(cleanDNS) >= 1 {
				nic.DNS1 = cleanDNS[0]
			}
			if len(cleanDNS) >= 2 {
				nic.DNS2 = cleanDNS[1]
			}
			return wrapTVTErr("SetNetCfgV2", t.client.SetNetCfgV2(ctx, *cur))
		}
		if !t.client.IsONVIFOnly() {
			return wrapTVTErr("GetNetCfgV2", xerr)
		}
	}

	// Plane 2: ONVIF SetNetworkInterfaces + SetDefaultGateway + SetDNS.
	dhcp := dhcpEnable
	upd := tvt.ONVIFNetworkInterfaceUpdate{
		Token: strings.TrimSpace(iface),
		DHCP:  &dhcp,
	}
	if !dhcpEnable {
		upd.Address = ip
		upd.SubnetMask = mask
	}
	if _, err := t.client.SetNetworkInterfacesONVIF(ctx, upd); err != nil {
		return wrapTVTErr("SetNetworkInterfacesONVIF", err)
	}
	if !dhcpEnable && gateway != "" {
		if err := t.client.SetDefaultGatewayONVIF(ctx, gateway); err != nil {
			return wrapTVTErr("SetDefaultGatewayONVIF", err)
		}
	}
	if len(cleanDNS) > 0 {
		d1 := cleanDNS[0]
		d2 := ""
		if len(cleanDNS) >= 2 {
			d2 = cleanDNS[1]
		}
		if err := t.client.SetDNSONVIF(ctx, d1, d2); err != nil {
			return wrapTVTErr("SetDNSONVIF", err)
		}
	} else if dhcpEnable {
		if err := t.client.SetDNSONVIF(ctx, "", ""); err != nil {
			return wrapTVTErr("SetDNSONVIF", err)
		}
	}
	return nil
}

func (t *tvtCamera) GetWiFiConfig(_ context.Context) (map[string]map[string]any, error) {
	return nil, fmt.Errorf("tvt: Wi-Fi is not supported on wired TVT/Secuvision NVR: %w", ErrUnsupported)
}

func (t *tvtCamera) SetWiFiConfig(_ context.Context, _, _, _, _ string) error {
	return fmt.Errorf("tvt: Wi-Fi is not supported on wired TVT/Secuvision NVR: %w", ErrUnsupported)
}

func (t *tvtCamera) ScanWiFi(_ context.Context) ([]dahua.WiFiAP, error) {
	return nil, fmt.Errorf("tvt: Wi-Fi scan is not supported on wired TVT/Secuvision NVR: %w", ErrUnsupported)
}

// ============================================================================
// AutoRebootConfig (XML-only: GetAutoMaintenance / SetAutoMaintenance)
// ============================================================================

func (t *tvtCamera) GetAutoReboot(ctx context.Context) (dahua.AutoReboot, error) {
	m, err := t.client.GetAutoMaintenance(ctx)
	if err != nil {
		return dahua.AutoReboot{}, wrapTVTErr("GetAutoMaintenance", err)
	}
	day := m.Interval
	if day <= 1 {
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
		Enable: m.Switch,
		Day:    day,
		Hour:   hour,
		Minute: minute,
	}, nil
}

func (t *tvtCamera) SetAutoReboot(ctx context.Context, ar dahua.AutoReboot) error {
	if ar.Day < 0 || ar.Day > 365 {
		return fmt.Errorf("tvt SetAutoReboot: invalid day/interval %d (want 0..365): %w", ar.Day, ErrInvalidParam)
	}
	if ar.Hour < 0 || ar.Hour > 23 {
		return fmt.Errorf("tvt SetAutoReboot: invalid hour %d (want 0..23): %w", ar.Hour, ErrInvalidParam)
	}
	if ar.Minute < 0 || ar.Minute > 59 {
		return fmt.Errorf("tvt SetAutoReboot: invalid minute %d (want 0..59): %w", ar.Minute, ErrInvalidParam)
	}
	interval := ar.Day
	if interval == dahua.AutoRebootEveryday {
		interval = 1
	}
	return wrapTVTErr("SetAutoMaintenance", t.client.SetAutoMaintenance(ctx, tvt.AutoMaintenanceCfgXML{
		Switch:   ar.Enable,
		Interval: interval,
		Time:     fmt.Sprintf("%02d:%02d", ar.Hour, ar.Minute),
	}))
}

// ============================================================================
// DeviceTimeConfig (Dual-Plane: XML TimeCfgXML / ONVIF SystemDateAndTime+NTP)
// ============================================================================

func formatTVTGMTOffset(offsetMin int) string {
	sign := "+"
	absMin := offsetMin
	if absMin < 0 {
		sign = "-"
		absMin = -absMin
	}
	return fmt.Sprintf("GMT%s%02d:%02d", sign, absMin/60, absMin%60)
}

func formatTVTPOSIXTZ(offsetHours int, dst bool, begin, end *DSTTimePointInfo) string {
	// POSIX TZ sign is inverted relative to UTC (UTC+10 -> "UTC-10", UTC-5 -> "UTC+5").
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
	bStr := formatPOSIXDSTPoint(begin, 10, 1, 0, 2, 0)
	eStr := formatPOSIXDSTPoint(end, 4, 1, 0, 3, 0)
	return fmt.Sprintf("%sDST,%s,%s", base, bStr, eStr)
}

func formatPOSIXDSTPoint(p *DSTTimePointInfo, defMonth1, defWeek, defDay, defHour, defMin int) string {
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

// parseTVTTimezoneOffsetMin parses either NVMS-9000 "GMT+07:00" / "UTC+10:00" or
// ONVIF POSIX TZ strings (e.g. "EST-10EST,M10.1.0,M4.1.0/3" where -10 means UTC+10).
func parseTVTTimezoneOffsetMin(raw string) (int, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, false
	}
	// Strip DST rule part after comma if present.
	stdPart := s
	hasPOSIXRule := false
	if idx := strings.IndexByte(stdPart, ','); idx >= 0 {
		hasPOSIXRule = true
		stdPart = stdPart[:idx]
	}

	upper := strings.ToUpper(stdPart)
	// Standard GMT+HH:MM / UTC+HH:MM without POSIX DST rule.
	if !hasPOSIXRule && (strings.HasPrefix(upper, "GMT") || strings.HasPrefix(upper, "UTC")) {
		rest := strings.TrimSpace(stdPart[3:])
		if rest == "" {
			return 0, true
		}
		if off, ok := parseHMOffset(rest); ok {
			return off, true
		}
	}

	// Plain numeric offset like "+07:00", "-05:00", "7".
	if first := stdPart[0]; first == '+' || first == '-' || (first >= '0' && first <= '9') {
		if off, ok := parseHMOffset(stdPart); ok {
			return off, true
		}
	}

	// POSIX TZ format: <letters><optional +/->H[:M][<dstLetters>...]
	i := 0
	for i < len(stdPart) && ((stdPart[i] >= 'A' && stdPart[i] <= 'Z') || (stdPart[i] >= 'a' && stdPart[i] <= 'z')) {
		i++
	}
	if i == 0 || i >= len(stdPart) {
		return 0, false
	}
	j := i
	if stdPart[j] == '+' || stdPart[j] == '-' {
		j++
	}
	for j < len(stdPart) && ((stdPart[j] >= '0' && stdPart[j] <= '9') || stdPart[j] == ':') {
		j++
	}
	numStr := stdPart[i:j]
	off, ok := parseHMOffset(numStr)
	if !ok {
		return 0, false
	}
	// POSIX sign is inverted relative to UTC.
	return -off, true
}

func parseHMOffset(s string) (int, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, false
	}
	sign := 1
	if strings.HasPrefix(s, "-") {
		sign = -1
		s = s[1:]
	} else if strings.HasPrefix(s, "+") {
		s = s[1:]
	}
	if hStr, mStr, hasColon := strings.Cut(s, ":"); hasColon {
		h, herr := strconv.Atoi(strings.TrimSpace(hStr))
		m, merr := strconv.Atoi(strings.TrimSpace(mStr))
		if herr == nil && merr == nil && h >= 0 && h <= 14 && m >= 0 && m <= 59 {
			return sign * (h*60 + m), true
		}
		return 0, false
	}
	if h, err := strconv.Atoi(s); err == nil && h >= 0 && h <= 14 {
		return sign * h * 60, true
	}
	return 0, false
}

// parsePOSIXDSTRule extracts Start/End transitions from a POSIX TZ string such as
// "EST-10EST,M10.1.0,M4.1.0/3".
func parsePOSIXDSTRule(tz string) (begin, end *DSTTimePointInfo) {
	parts := strings.Split(strings.TrimSpace(tz), ",")
	if len(parts) < 3 {
		return nil, nil
	}
	parseOne := func(spec string) *DSTTimePointInfo {
		spec = strings.TrimSpace(spec)
		if !strings.HasPrefix(spec, "M") && !strings.HasPrefix(spec, "m") {
			return nil
		}
		datePart, timePart, hasTime := strings.Cut(spec[1:], "/")
		nums := strings.Split(datePart, ".")
		if len(nums) != 3 {
			return nil
		}
		mo, e1 := strconv.Atoi(nums[0])
		wk, e2 := strconv.Atoi(nums[1])
		dy, e3 := strconv.Atoi(nums[2])
		if e1 != nil || e2 != nil || e3 != nil || mo < 1 || mo > 12 || wk < 1 || wk > 5 || dy < 0 || dy > 6 {
			return nil
		}
		hr, mn := 2, 0
		if hasTime {
			tp := strings.Split(strings.TrimSpace(timePart), ":")
			if h, err := strconv.Atoi(tp[0]); err == nil && h >= 0 && h <= 23 {
				hr = h
			}
			if len(tp) >= 2 {
				if m, err := strconv.Atoi(tp[1]); err == nil && m >= 0 && m <= 59 {
					mn = m
				}
			}
		}
		// Canonical DSTTimePointInfo.WeekNo is 0..4 (clamped).
		if wk > 4 {
			wk = 4
		}
		return &DSTTimePointInfo{
			Month:    mo - 1,
			WeekNo:   wk,
			WeekDate: dy,
			Hour:     hr,
			Minute:   mn,
		}
	}
	return parseOne(parts[1]), parseOne(parts[2])
}

func (t *tvtCamera) GetTimeConfig(ctx context.Context) (dahua.TimeConfig, error) {
	if !t.client.IsONVIFOnly() {
		tc, xerr := t.client.GetTimeCfgXML(ctx)
		if xerr == nil {
			offMin, _ := parseTVTTimezoneOffsetMin(tc.TimeZone)
			tzDesc := tc.TimeZone
			if tzDesc == "" {
				tzDesc = formatTVTGMTOffset(offMin)
			}
			ntpPort := 0
			if tc.NTPServer != "" || strings.EqualFold(tc.SyncType, "NTP") {
				ntpPort = 123
			}
			bias := 0
			if tc.DaylightSwitch {
				bias = 60
			}
			beg, end := parsePOSIXDSTRule(tc.TimeZone)
			return dahua.TimeConfig{
				CurrentTime:  tc.CurrentTime,
				NTPEnable:    strings.EqualFold(tc.SyncType, "NTP"),
				NTPAddress:   tc.NTPServer,
				NTPPort:      ntpPort,
				TimeZone:     offMin / 60,
				TimeZoneDesc: tzDesc,
				ZoneAndDST: &dahua.ZoneAndDST{
					TimeZoneIndex: offMin / 60,
					DSTEnable:     tc.DaylightSwitch,
					DSTBiasMin:    bias,
					TimeFormat:    strings.TrimSpace(tc.DateFormat + " " + tc.TimeFormat),
					DSTStart:      infoDSTPointToDahua(beg),
					DSTEnd:        infoDSTPointToDahua(end),
				},
			}, nil
		}
		if !t.client.IsONVIFOnly() {
			return dahua.TimeConfig{}, wrapTVTErr("GetTimeCfgXML", xerr)
		}
	}

	// Plane 2: ONVIF GetSystemDateAndTime + GetNTP.
	dt, err := t.client.GetSystemDateAndTimeONVIF(ctx)
	if err != nil {
		return dahua.TimeConfig{}, wrapTVTErr("GetSystemDateAndTimeONVIF", err)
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
	ntpAddr := ""
	ntpPort := 0
	if ntpInfo, nerr := t.client.GetNTPONVIF(ctx); nerr == nil && len(ntpInfo.Servers) > 0 {
		ntpAddr = ntpInfo.Servers[0]
		ntpPort = 123
	}
	tzDesc := dt.POSIXTZ
	if tzDesc == "" {
		tzDesc = formatTVTGMTOffset(offMin)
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

func (t *tvtCamera) SetTimeConfig(ctx context.Context, cfg dahua.TimeConfig) error {
	var parsedTime time.Time
	hasTime := false
	if raw := strings.TrimSpace(cfg.CurrentTime); raw != "" {
		pt, err := parseDeviceDateTime(raw)
		if err != nil {
			return fmt.Errorf("tvt SetTimeConfig: %v: %w", err, ErrInvalidParam)
		}
		parsedTime = pt
		hasTime = true
	}

	if !t.client.IsONVIFOnly() {
		cur, xerr := t.client.GetTimeCfgXML(ctx)
		if xerr == nil {
			if cfg.NTPEnable {
				cur.SyncType = "NTP"
			} else {
				cur.SyncType = "manually"
			}
			if strings.TrimSpace(cfg.NTPAddress) != "" {
				cur.NTPServer = strings.TrimSpace(cfg.NTPAddress)
			}
			if hasTime {
				cur.CurrentTime = parsedTime.Format("2006-01-02 15:04:05")
			}
			if strings.TrimSpace(cfg.TimeZoneDesc) != "" {
				cur.TimeZone = strings.TrimSpace(cfg.TimeZoneDesc)
			} else if cfg.TimeZone >= -12 && cfg.TimeZone <= 14 && (cfg.TimeZone != 0 || cur.TimeZone == "") {
				cur.TimeZone = formatTVTGMTOffset(cfg.TimeZone * 60)
			}
			if cfg.ZoneAndDST != nil {
				cur.DaylightSwitch = cfg.ZoneAndDST.DSTEnable
			}
			return wrapTVTErr("SetTimeCfgXML", t.client.SetTimeCfgXML(ctx, *cur))
		}
		if !t.client.IsONVIFOnly() {
			return wrapTVTErr("GetTimeCfgXML", xerr)
		}
	}

	// Plane 2: ONVIF SetNTP + SetSystemDateAndTime.
	if cfg.NTPEnable && strings.TrimSpace(cfg.NTPAddress) != "" {
		if err := t.client.SetNTPONVIF(ctx, []string{strings.TrimSpace(cfg.NTPAddress)}); err != nil {
			return wrapTVTErr("SetNTPONVIF", err)
		}
	}
	dtType := "Manual"
	if cfg.NTPEnable {
		dtType = "NTP"
	}
	upd := tvt.ONVIFSystemDateTimeUpdate{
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
		} else if offMin, ok := parseTVTTimezoneOffsetMin(desc); ok {
			dst := cfg.ZoneAndDST != nil && cfg.ZoneAndDST.DSTEnable
			tz := formatTVTPOSIXTZ(offMin/60, dst, nil, nil)
			upd.POSIXTZ = &tz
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
	return wrapTVTErr("SetSystemDateAndTimeONVIF", t.client.SetSystemDateAndTimeONVIF(ctx, upd))
}

// ============================================================================
// PTZControl (Dual-Plane: XML ptzMoveCall/presets / ONVIF PTZ Continuous+Presets)
// ============================================================================

func (t *tvtCamera) PTZMove(ctx context.Context, channel int, code string, speed int, start bool) error {
	ch, err := t.tvtChannel(channel)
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

	// Handle one-shot preset commands (1..255).
	switch lower {
	case "gotopreset", "callpreset", "setpreset", "clearpreset", "deletepreset", "removepreset":
		if !start {
			return nil
		}
		presetIdx := speed
		if presetArg != "" {
			n, perr := strconv.Atoi(presetArg)
			if perr != nil {
				return fmt.Errorf("tvt PTZMove: invalid preset index %q: %w", presetArg, ErrInvalidParam)
			}
			presetIdx = n
		}
		if presetIdx < 1 || presetIdx > 255 {
			return fmt.Errorf("tvt PTZMove: preset index %d out of range [1..255]: %w", presetIdx, ErrInvalidParam)
		}
		if !t.client.IsONVIFOnly() {
			var xerr error
			switch lower {
			case "gotopreset", "callpreset":
				xerr = t.client.GotoPTZPresetXML(ctx, ch, presetIdx)
			case "setpreset":
				xerr = t.client.SetPTZPresetXML(ctx, ch, presetIdx, "")
			default:
				xerr = t.client.DeletePTZPresetXML(ctx, ch, presetIdx)
			}
			if xerr == nil {
				return nil
			}
			if !t.client.IsONVIFOnly() {
				return wrapTVTErr("PTZPreset", xerr)
			}
		}
		tok := strconv.Itoa(presetIdx)
		switch lower {
		case "gotopreset", "callpreset":
			return wrapTVTErr("GotoPTZPresetONVIF", t.client.GotoPTZPresetONVIF(ctx, ch, tok))
		case "setpreset":
			_, oerr := t.client.SetPTZPresetONVIF(ctx, ch, tok, fmt.Sprintf("Preset %d", presetIdx))
			return wrapTVTErr("SetPTZPresetONVIF", oerr)
		default:
			return wrapTVTErr("RemovePTZPresetONVIF", t.client.RemovePTZPresetONVIF(ctx, ch, tok))
		}
	}

	// Stop motion.
	if !start || lower == "stop" || lower == "stopaction" {
		if !t.client.IsONVIFOnly() {
			xerr := t.client.PTZMoveXML(ctx, ch, "StopAction", 0)
			if xerr == nil {
				return nil
			}
			if !t.client.IsONVIFOnly() {
				return wrapTVTErr("PTZMoveXML(Stop)", xerr)
			}
		}
		return wrapTVTErr("PTZStopONVIF", t.client.PTZStopONVIF(ctx, ch))
	}

	if speed <= 0 {
		speed = 4
	}
	if speed > 8 {
		speed = 8
	}
	vel := float64(speed) / 8.0

	var xmlAction string
	var pan, tilt, zoom float64
	onvifSupported := true
	switch lower {
	case "up":
		xmlAction, tilt = "Up", vel
	case "down":
		xmlAction, tilt = "Down", -vel
	case "left":
		xmlAction, pan = "Left", -vel
	case "right":
		xmlAction, pan = "Right", vel
	case "leftup":
		xmlAction, pan, tilt = "LeftUp", -vel, vel
	case "rightup":
		xmlAction, pan, tilt = "RightUp", vel, vel
	case "leftdown":
		xmlAction, pan, tilt = "LeftDown", -vel, -vel
	case "rightdown":
		xmlAction, pan, tilt = "RightDown", vel, -vel
	case "zoomtele", "zoomin":
		xmlAction, zoom = "ZoomIn", vel
	case "zoomwide", "zoomout":
		xmlAction, zoom = "ZoomOut", -vel
	case "focusnear", "near":
		xmlAction, onvifSupported = "Near", false
	case "focusfar", "far":
		xmlAction, onvifSupported = "Far", false
	case "irislarge", "irisopen":
		xmlAction, onvifSupported = "IrisOpen", false
	case "irissmall", "irisclose":
		xmlAction, onvifSupported = "IrisClose", false
	default:
		return fmt.Errorf("tvt PTZMove: unknown PTZ code %q: %w", code, ErrInvalidParam)
	}

	if !t.client.IsONVIFOnly() {
		xerr := t.client.PTZMoveXML(ctx, ch, xmlAction, speed)
		if xerr == nil {
			return nil
		}
		if !t.client.IsONVIFOnly() {
			return wrapTVTErr("PTZMoveXML", xerr)
		}
	}
	if !onvifSupported {
		return fmt.Errorf("tvt PTZMove %q unsupported on ONVIF plane: %w", code, ErrUnsupported)
	}
	return wrapTVTErr("PTZContinuousMoveONVIF", t.client.PTZContinuousMoveONVIF(ctx, ch, pan, tilt, zoom))
}
