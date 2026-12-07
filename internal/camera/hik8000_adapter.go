package camera

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/hik"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/hik8000"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/isapi"
)

// ErrUnsupported indicates a capability is not implemented by the active
// transport/firmware (e.g. PTZ/Picture/Time over HTTP-only Hikvision ISAPI, or
// ISAPI-only operations on EZVIZ firmware that rejects STDXMLConfig).
var ErrUnsupported = errors.New("camera: unsupported capability")

// Compile-time interface conformance checks for hikCamera.
var (
	_ Camera             = (*hikCamera)(nil)
	_ FPSSettings        = (*hikCamera)(nil)
	_ DeviceIdentity     = (*hikCamera)(nil)
	_ PictureSettings    = (*hikCamera)(nil)
	_ NetworkSettings    = (*hikCamera)(nil)
	_ Rebooter           = (*hikCamera)(nil)
	_ StorageManager     = (*hikCamera)(nil)
	_ RemoteDeviceLister = (*hikCamera)(nil)
	_ DeviceTimeConfig   = (*hikCamera)(nil)
	_ Recorder           = (*hikCamera)(nil)
	_ PTZControl         = (*hikCamera)(nil)
	_ BinaryPlayback     = (*hikCamera)(nil)
)

func newHik8000Camera(sdk *hik8000.Client, d config.Device, timeout time.Duration) *hikCamera {
	// Closer is nil on hik.Client because hikCamera.Close owns sdk.Close().
	return &hikCamera{
		client:  hik.NewWithClient(isapi.NewWithTransport(sdk), nil),
		sdk:     sdk,
		device:  d,
		timeout: timeout,
	}
}

func (h *hikCamera) resolveChannel1(channel0 int) int {
	if channel0 == 0 && h.device.NVRChannel > 0 && h.device.NVRID == "" {
		return h.device.NVRChannel
	}
	return isapiChannel(channel0)
}

// supportsSTDXML lazily probes NET_DVR_STDXMLConfig once per hik8000 session
// and caches whether the device accepts XML-over-8000 (true on standard
// Hikvision NVRs/IPCs; false with status=13 NET_DVR_NOSUPPORT on EZVIZ CS-H6c).
func (h *hikCamera) supportsSTDXML(ctx context.Context) bool {
	if h.sdk == nil {
		return false
	}
	h.xmlMu.Lock()
	if h.xmlProbed {
		res := h.xmlSupported
		h.xmlMu.Unlock()
		return res
	}
	h.xmlMu.Unlock()

	body, err := h.sdk.STDXMLConfig(ctx, "GET", "/ISAPI/System/deviceInfo", nil)
	if ctx != nil && ctx.Err() != nil {
		return false
	}

	supported := false
	cacheable := false
	switch {
	case err == nil:
		supported = true
		cacheable = true
	case errors.Is(err, hik8000.ErrUnsupported):
		supported = false
		cacheable = true
	case len(body) > 0 && bytes.Contains(body, []byte("<")):
		// Device returned an XML <ResponseStatus> envelope -> STDXMLConfig works.
		supported = true
		cacheable = true
	default:
		var se *hik8000.StatusError
		if errors.As(err, &se) {
			supported = false
			cacheable = true
		}
	}

	if cacheable {
		h.xmlMu.Lock()
		h.xmlProbed = true
		h.xmlSupported = supported
		h.xmlMu.Unlock()
	}
	return supported
}

// useBinary returns true when this hikCamera is connected via pure-Go Port
// 8000/8443 AND the device does not support STDXMLConfig (e.g. EZVIZ CS-H6c).
func (h *hikCamera) useBinary(ctx context.Context) bool {
	return h.sdk != nil && !h.supportsSTDXML(ctx)
}

func (h *hikCamera) binaryDevMeta(ctx context.Context) (*hik8000.DeviceCfgV40, bool) {
	if h.sdk == nil {
		return nil, false
	}
	h.devCfgMu.Lock()
	if h.devCfgLoaded {
		cfg := h.devCfg
		ez := h.isEZVIZ
		h.devCfgMu.Unlock()
		return cfg, ez
	}
	h.devCfgMu.Unlock()

	devInfo := h.sdk.DeviceInfo()
	cfg, err := h.sdk.GetDeviceCfg(ctx)
	if err != nil {
		ez := hik8000.IsEZVIZModel("", devInfo.SerialNumber)
		return nil, ez
	}
	serial := cfg.SerialNumber
	if serial == "" {
		serial = devInfo.SerialNumber
	}
	ez := hik8000.IsEZVIZModel(cfg.DevTypeName, serial)

	h.devCfgMu.Lock()
	h.devCfg = cfg
	h.isEZVIZ = ez
	h.devCfgLoaded = true
	h.devCfgMu.Unlock()
	return cfg, ez
}

func (h *hikCamera) binaryChannels(ctx context.Context) []int {
	if h.device.NVRChannel > 0 && h.device.NVRID == "" {
		return []int{h.device.NVRChannel}
	}
	devInfo := h.sdk.DeviceInfo()
	cfg, _ := h.binaryDevMeta(ctx)

	var chans []int
	seen := map[int]bool{}
	addRange := func(start, count int) {
		if start <= 0 {
			start = 1
		}
		for i := 0; i < count; i++ {
			ch := start + i
			if !seen[ch] {
				seen[ch] = true
				chans = append(chans, ch)
			}
		}
	}

	analogCount := int(devInfo.AnalogChanNum)
	startChan := int(devInfo.StartChan)
	ipCount := int(devInfo.IPChanNum)
	startDChan := int(devInfo.StartDChan)
	if cfg != nil {
		if cfg.ChanNum > 0 {
			analogCount = int(cfg.ChanNum)
		}
		if cfg.StartChan > 0 {
			startChan = int(cfg.StartChan)
		}
		cfgIP := int(cfg.IPChanNum) + (int(cfg.HighIPChanNum) << 8)
		if cfgIP > ipCount {
			ipCount = cfgIP
		}
	}
	if analogCount > 0 {
		addRange(startChan, analogCount)
	}
	if ipCount > 0 {
		if startDChan == 0 {
			if ipCount < 64 {
				startDChan = 33
			} else {
				startDChan = 1
			}
		}
		addRange(startDChan, ipCount)
	}
	if len(chans) == 0 {
		chans = []int{devInfo.DefaultChannel()}
	}
	return chans
}

func compressionBlockToStreamInfo(ch, stream int, info hik8000.CompressionInfoV30, name string, isEZVIZ bool) hik.StreamInfo {
	w, h, _ := hik8000.ResolutionToWH(info.Resolution, isEZVIZ)
	smartOn := (info.SmartCodec & 0x01) != 0
	kbps := hik8000.BitrateKbpsFromWire(info.VideoBitrate)
	if smartOn && info.AverageVideoBitrate > 0 {
		kbps = int(info.AverageVideoBitrate)
	}
	return hik.StreamInfo{
		Channel:     ch,
		Stream:      stream,
		Width:       w,
		Height:      h,
		FPS:         hik8000.FrameRateFromWire(info.VideoFrameRate),
		Codec:       hik8000.VideoEncTypeToCodec(info.VideoEncType),
		AudioCodec:  hik8000.AudioEncTypeToCodec(info.AudioEncType),
		AudioEnable: (info.StreamType & 0x7F) == 1,
		SmartCodec:  smartOn,
		GOP:         int(info.IntervalFrameI),
		BitrateKbps: kbps,
		BitrateMode: hik8000.BitrateTypeToMode(info.BitrateType),
		Name:        name,
	}
}

func (h *hikCamera) binaryProbe(ctx context.Context) ([]StreamInfo, error) {
	cfgMeta, isEZVIZ := h.binaryDevMeta(ctx)
	channels := h.binaryChannels(ctx)

	var out []StreamInfo
	var firstErr error
	for _, ch := range channels {
		cc, err := h.sdk.GetCompressCfg(ctx, ch)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		chanName := ""
		if pic, perr := h.sdk.GetPicCfg(ctx, ch); perr == nil && pic.ChanName != "" {
			chanName = pic.ChanName
		} else if cfgMeta != nil && cfgMeta.DeviceName != "" {
			chanName = cfgMeta.DeviceName
		}

		out = append(out, hikToStreamInfo(compressionBlockToStreamInfo(ch, StreamMain, cc.Main, chanName, isEZVIZ)))
		if cc.Sub.Resolution != 0 || cc.Sub.VideoEncType != 0 || cc.Sub.VideoBitrate != 0 {
			out = append(out, hikToStreamInfo(compressionBlockToStreamInfo(ch, StreamSub1, cc.Sub, chanName, isEZVIZ)))
		}
	}
	if len(out) == 0 && firstErr != nil {
		return nil, firstErr
	}
	return out, nil
}

func selectCompressBlock(cfg *hik8000.CompressCfgV30, stream int) (*hik8000.CompressionInfoV30, error) {
	switch stream {
	case StreamMain:
		return &cfg.Main, nil
	case StreamSub1:
		return &cfg.Sub, nil
	default:
		return nil, fmt.Errorf("hik8000: binary CompressCfg only supports main(0)/sub(1), got stream %d: %w", stream, ErrUnsupported)
	}
}

func (h *hikCamera) binaryGetStreamInfo(ctx context.Context, ch, stream int) (hik.StreamInfo, error) {
	_, isEZVIZ := h.binaryDevMeta(ctx)
	cc, err := h.sdk.GetCompressCfg(ctx, ch)
	if err != nil {
		return hik.StreamInfo{}, err
	}
	blk, err := selectCompressBlock(cc, stream)
	if err != nil {
		return hik.StreamInfo{}, err
	}
	return compressionBlockToStreamInfo(ch, stream, *blk, "", isEZVIZ), nil
}

func (h *hikCamera) binaryMutateCompress(ctx context.Context, ch, stream int, mutate func(*hik8000.CompressionInfoV30) error) error {
	cc, err := h.sdk.GetCompressCfg(ctx, ch)
	if err != nil {
		return err
	}
	blk, err := selectCompressBlock(cc, stream)
	if err != nil {
		return err
	}
	if err := mutate(blk); err != nil {
		return err
	}
	return h.sdk.SetCompressCfg(ctx, ch, cc)
}

func (h *hikCamera) getStreamInfo(ctx context.Context, ch, stream int) (hik.StreamInfo, error) {
	if h.useBinary(ctx) {
		return h.binaryGetStreamInfo(ctx, ch, stream)
	}
	return h.client.GetStreamInfo(ctx, ch, stream)
}

func (h *hikCamera) setCodec(ctx context.Context, ch, stream int, codec string) error {
	if h.useBinary(ctx) {
		encType, ok := hik8000.CodecToVideoEncType(codec)
		if !ok {
			return fmt.Errorf("hik8000: unsupported codec %q", codec)
		}
		return h.binaryMutateCompress(ctx, ch, stream, func(b *hik8000.CompressionInfoV30) error {
			b.VideoEncType = encType
			return nil
		})
	}
	return h.client.SetCodec(ctx, ch, stream, codec)
}

func (h *hikCamera) setResolution(ctx context.Context, ch, stream, w, height int) error {
	if h.useBinary(ctx) {
		code, ok := hik8000.WHToResolution(w, height)
		if !ok {
			return fmt.Errorf("hik8000: unsupported resolution %dx%d", w, height)
		}
		return h.binaryMutateCompress(ctx, ch, stream, func(b *hik8000.CompressionInfoV30) error {
			b.Resolution = code
			return nil
		})
	}
	return h.client.SetResolution(ctx, ch, stream, w, height, 0)
}

func (h *hikCamera) setFPS(ctx context.Context, ch, stream, fps int) error {
	if h.useBinary(ctx) {
		return h.binaryMutateCompress(ctx, ch, stream, func(b *hik8000.CompressionInfoV30) error {
			b.VideoFrameRate = hik8000.FrameRateToWire(fps)
			return nil
		})
	}
	return h.client.SetFPS(ctx, ch, stream, fps)
}

func (h *hikCamera) getMaxFPS(ctx context.Context, ch, stream, width, height int, codec string) (int, error) {
	if h.useBinary(ctx) {
		return 0, ErrUnsupported
	}
	return h.client.GetMaxFPS(ctx, ch, stream, width, height, codec)
}

func (h *hikCamera) setSmartCodec(ctx context.Context, ch, stream int, on bool) error {
	if h.useBinary(ctx) {
		return h.binaryMutateCompress(ctx, ch, stream, func(b *hik8000.CompressionInfoV30) error {
			if on {
				b.SmartCodec |= 0x01
			} else {
				b.SmartCodec &^= 0x01
			}
			return nil
		})
	}
	return h.client.SetSmartCodec(ctx, ch, stream, on)
}

func (h *hikCamera) setGOP(ctx context.Context, ch, stream, gop int) error {
	if h.useBinary(ctx) {
		if gop < 1 {
			gop = 1
		}
		if gop > 65535 {
			gop = 65535
		}
		return h.binaryMutateCompress(ctx, ch, stream, func(b *hik8000.CompressionInfoV30) error {
			b.IntervalFrameI = uint16(gop)
			return nil
		})
	}
	return h.client.SetGOP(ctx, ch, stream, gop)
}

func (h *hikCamera) setBitrate(ctx context.Context, ch, stream, kbps int, mode string) error {
	if h.useBinary(ctx) {
		return h.binaryMutateCompress(ctx, ch, stream, func(b *hik8000.CompressionInfoV30) error {
			b.VideoBitrate = hik8000.BitrateKbpsToWire(kbps)
			if mode != "" {
				if bt, ok := hik8000.ModeToBitrateType(mode); ok {
					b.BitrateType = bt
				}
			}
			if (b.SmartCodec & 0x01) != 0 {
				if kbps > 0 && kbps <= 65535 {
					b.AverageVideoBitrate = uint16(kbps)
				}
			}
			return nil
		})
	}
	return h.client.SetBitrate(ctx, ch, stream, kbps, mode)
}

func (h *hikCamera) setAudioAAC(ctx context.Context, ch, stream int) error {
	if h.useBinary(ctx) {
		return h.binaryMutateCompress(ctx, ch, stream, func(b *hik8000.CompressionInfoV30) error {
			b.StreamType = 1   // Host 1 = Video+Audio (wire 3)
			b.AudioEncType = 7 // AAC
			return nil
		})
	}
	return h.client.SetAudioAAC(ctx, ch, stream)
}

// GetSerialNumber returns the hardware serial number from the active Hikvision
// session (Port 8000 DeviceInfo/GetDeviceCfg or HTTP ISAPI /System/deviceInfo).
func (h *hikCamera) GetSerialNumber(ctx context.Context) (string, error) {
	if h.sdk != nil {
		if sn := strings.TrimSpace(h.sdk.DeviceInfo().SerialNumber); sn != "" {
			return sn, nil
		}
		if cfg, _ := h.binaryDevMeta(ctx); cfg != nil && strings.TrimSpace(cfg.SerialNumber) != "" {
			return strings.TrimSpace(cfg.SerialNumber), nil
		}
	}
	if h.client != nil {
		info, err := h.client.GetDeviceInfo(ctx)
		if err != nil {
			return "", err
		}
		return strings.TrimSpace(info.SerialNumber), nil
	}
	return "", ErrUnsupported
}

// PTZMove issues one PTZ movement or preset command over Port 8000/8443
// (0x30200 / 0x30203). HTTP-only Hikvision returns ErrUnsupported.
func (h *hikCamera) PTZMove(ctx context.Context, channel int, code string, speed int, start bool) error {
	if h.sdk == nil {
		return fmt.Errorf("hik: PTZ requires Port 8000/8443 session: %w", ErrUnsupported)
	}
	ch := h.resolveChannel1(channel)

	// Handle preset commands ("GotoPreset", "GotoPreset:3", "SetPreset", "ClearPreset").
	baseCode := strings.TrimSpace(code)
	presetArg := ""
	if idx := strings.IndexByte(baseCode, ':'); idx >= 0 {
		presetArg = strings.TrimSpace(baseCode[idx+1:])
		baseCode = strings.TrimSpace(baseCode[:idx])
	}
	switch baseCode {
	case "GotoPreset", "SetPreset", "ClearPreset":
		if !start {
			return nil // preset commands are one-shot; ignore release stop
		}
		presetIdx := uint32(1)
		if presetArg != "" {
			n, err := strconv.Atoi(presetArg)
			if err != nil || n <= 0 {
				return fmt.Errorf("hik8000: invalid preset index %q", presetArg)
			}
			presetIdx = uint32(n)
		} else if speed > 0 {
			presetIdx = uint32(speed)
		}
		var presetCmd uint32
		switch baseCode {
		case "GotoPreset":
			presetCmd = hik8000.PTZGotoPreset
		case "SetPreset":
			presetCmd = hik8000.PTZSetPreset
		case "ClearPreset":
			presetCmd = hik8000.PTZClearPreset
		}
		return h.sdk.PTZPreset(ctx, ch, presetCmd, presetIdx)
	}

	hikCmd, ok := mapPTZCodeToHik8000(baseCode)
	if !ok {
		return fmt.Errorf("hik8000: unknown PTZ code %q", code)
	}

	var hikSpeed uint32
	if speed > 0 {
		if speed > 7 {
			speed = 7
		}
		hikSpeed = uint32(speed)
	}
	return h.sdk.PTZControl(ctx, ch, hikCmd, !start, hikSpeed)
}

func mapPTZCodeToHik8000(code string) (uint32, bool) {
	switch code {
	case "Up":
		return hik8000.PTZTiltUp, true
	case "Down":
		return hik8000.PTZTiltDown, true
	case "Left":
		return hik8000.PTZPanLeft, true
	case "Right":
		return hik8000.PTZPanRight, true
	case "LeftUp":
		return hik8000.PTZUpLeft, true
	case "RightUp":
		return hik8000.PTZUpRight, true
	case "LeftDown":
		return hik8000.PTZDownLeft, true
	case "RightDown":
		return hik8000.PTZDownRight, true
	case "ZoomTele", "ZoomIn":
		return hik8000.PTZZoomIn, true
	case "ZoomWide", "ZoomOut":
		return hik8000.PTZZoomOut, true
	case "FocusNear":
		return hik8000.PTZFocusNear, true
	case "FocusFar":
		return hik8000.PTZFocusFar, true
	case "IrisLarge", "IrisOpen":
		return hik8000.PTZIrisOpen, true
	case "IrisSmall", "IrisClose":
		return hik8000.PTZIrisClose, true
	case "PanAuto":
		return hik8000.PTZPanAuto, true
	default:
		return 0, false
	}
}

func videoEffectToMap(eff hik8000.VideoEffect) map[string]any {
	return map[string]any{
		"Brightness": int(eff.Brightness),
		"Contrast":   int(eff.Contrast),
		"Saturation": int(eff.Saturation),
		"Hue":        int(eff.Hue),
	}
}

func toByteClamped(v any) (uint8, bool) {
	var f float64
	switch n := v.(type) {
	case float64:
		f = n
	case float32:
		f = float64(n)
	case int:
		f = float64(n)
	case int64:
		f = float64(n)
	case uint8:
		return n, true
	case uint:
		f = float64(n)
	case string:
		parsed, err := strconv.ParseFloat(strings.TrimSpace(n), 64)
		if err != nil {
			return 0, false
		}
		f = parsed
	default:
		return 0, false
	}
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}
	r := math.Round(f)
	if r < 0 {
		return 0, true
	}
	if r > 255 {
		return 255, true
	}
	return uint8(r), true
}

// GetPicture reads Brightness/Contrast/Saturation/Hue (0..255) over Port 8000
// (0x30007). HTTP-only Hikvision returns ErrUnsupported.
func (h *hikCamera) GetPicture(ctx context.Context, channel int) (map[string]any, map[string]any, error) {
	if h.sdk == nil {
		return nil, nil, fmt.Errorf("hik: picture settings require Port 8000/8443 session: %w", ErrUnsupported)
	}
	eff, err := h.sdk.GetVideoEffect(ctx, h.resolveChannel1(channel))
	if err != nil {
		return nil, nil, err
	}
	return videoEffectToMap(eff), map[string]any{}, nil
}

// SetPicture merges Brightness/Contrast/Saturation/Hue changes over Port 8000
// (0x30008) and reads back the live values (0x30007).
func (h *hikCamera) SetPicture(ctx context.Context, channel int, colorChanges, _ map[string]any) (map[string]any, map[string]any, error) {
	if h.sdk == nil {
		return nil, nil, fmt.Errorf("hik: picture settings require Port 8000/8443 session: %w", ErrUnsupported)
	}
	ch := h.resolveChannel1(channel)
	eff, err := h.sdk.GetVideoEffect(ctx, ch)
	if err != nil {
		return nil, nil, err
	}
	if v, ok := colorChanges["Brightness"]; ok {
		if b, valid := toByteClamped(v); valid {
			eff.Brightness = b
		}
	}
	if v, ok := colorChanges["Contrast"]; ok {
		if b, valid := toByteClamped(v); valid {
			eff.Contrast = b
		}
	}
	if v, ok := colorChanges["Saturation"]; ok {
		if b, valid := toByteClamped(v); valid {
			eff.Saturation = b
		}
	}
	if v, ok := colorChanges["Hue"]; ok {
		if b, valid := toByteClamped(v); valid {
			eff.Hue = b
		}
	}
	if err := h.sdk.SetVideoEffect(ctx, ch, eff); err != nil {
		return nil, nil, err
	}
	after, err := h.sdk.GetVideoEffect(ctx, ch)
	if err != nil {
		return videoEffectToMap(eff), map[string]any{}, nil
	}
	return videoEffectToMap(after), map[string]any{}, nil
}

// GetPictureCaps reports that Port 8000 VideoEffect supports color sliders only
// (disabling Dahua-specific Flip/Rotate/WhiteBalance controls in the UI).
func (h *hikCamera) GetPictureCaps(_ context.Context, _ int) (map[string]any, error) {
	if h.sdk == nil {
		return nil, fmt.Errorf("hik: picture caps require Port 8000/8443 session: %w", ErrUnsupported)
	}
	return map[string]any{
		"Flip":          "false",
		"Mirror":        "false",
		"Rotate90":      "false",
		"DayNightColor": "false",
		"WhiteBalance":  "0",
		"NightOptions":  "false",
	}, nil
}

// GetTimeConfig reads the device clock (0x20500) and NTP config (0x20112) over
// Port 8000/8443. HTTP-only Hikvision returns ErrUnsupported.
func (h *hikCamera) GetTimeConfig(ctx context.Context) (dahua.TimeConfig, error) {
	if h.sdk == nil {
		return dahua.TimeConfig{}, fmt.Errorf("hik: time config requires Port 8000/8443 session: %w", ErrUnsupported)
	}
	dt, err := h.sdk.GetTime(ctx)
	if err != nil {
		return dahua.TimeConfig{}, err
	}
	out := dahua.TimeConfig{
		CurrentTime: fmt.Sprintf("%04d-%02d-%02d %02d:%02d:%02d",
			dt.Year, dt.Month, dt.Day, dt.Hour, dt.Minute, dt.Second),
	}
	if ntp, nerr := h.sdk.GetNTP(ctx); nerr == nil && ntp != nil {
		out.NTPEnable = ntp.Enable
		out.NTPAddress = ntp.Server
		out.NTPPort = int(ntp.Port)
		out.UpdatePeriod = int(ntp.Interval)
		out.TimeZone = int(ntp.TimeDifferenceH)
		out.TimeZoneDesc = formatUTCOffset(ntp.TimeDifferenceH, ntp.TimeDifferenceM)
	}
	return out, nil
}

func formatUTCOffset(h, m int8) string {
	sign := "+"
	ah := int(h)
	am := int(m)
	if ah < 0 || am < 0 {
		sign = "-"
		if ah < 0 {
			ah = -ah
		}
		if am < 0 {
			am = -am
		}
	}
	return fmt.Sprintf("UTC%s%02d:%02d", sign, ah, am)
}

func parseDeviceDateTime(raw string) (time.Time, error) {
	s := strings.TrimSpace(raw)
	for _, layout := range []string{
		"2006-01-02 15:04:05",
		"2006-01-02T15:04:05",
		"2006-01-02 15:04",
		"2006-01-02T15:04",
		time.RFC3339,
	} {
		if t, err := time.ParseInLocation(layout, s, time.Local); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("invalid device datetime %q", raw)
}

// SetTimeConfig writes the device system clock (0x20501) and NTP parameters
// (0x20113) over Port 8000/8443. HTTP-only Hikvision returns ErrUnsupported.
func (h *hikCamera) SetTimeConfig(ctx context.Context, cfg dahua.TimeConfig) error {
	if h.sdk == nil {
		return fmt.Errorf("hik: time config requires Port 8000/8443 session: %w", ErrUnsupported)
	}
	if strings.TrimSpace(cfg.CurrentTime) != "" {
		t, err := parseDeviceDateTime(cfg.CurrentTime)
		if err != nil {
			return err
		}
		if err := h.sdk.SetTime(ctx, hik8000.DeviceTimeFromTime(t)); err != nil {
			return err
		}
	}

	// Read-modify-write NTP so partial requests (e.g. quick-sync-time sending
	// only currentTime + ntpEnable=true) preserve existing server/port/tz.
	ntp, err := h.sdk.GetNTP(ctx)
	if err != nil || ntp == nil {
		ntp = &hik8000.NTPCfg{
			Server:          "pool.ntp.org",
			Port:            123,
			Interval:        60,
			TimeDifferenceH: 7,
		}
	}
	ntp.Enable = cfg.NTPEnable
	if strings.TrimSpace(cfg.NTPAddress) != "" {
		ntp.Server = strings.TrimSpace(cfg.NTPAddress)
	} else if ntp.Server == "" {
		ntp.Server = "pool.ntp.org"
	}
	if cfg.NTPPort > 0 && cfg.NTPPort <= 65535 {
		ntp.Port = uint16(cfg.NTPPort)
	} else if ntp.Port == 0 {
		ntp.Port = 123
	}
	if cfg.UpdatePeriod > 0 {
		if cfg.UpdatePeriod > 65535 {
			ntp.Interval = 65535
		} else {
			ntp.Interval = uint16(cfg.UpdatePeriod)
		}
	} else if ntp.Interval == 0 {
		ntp.Interval = 60
	}
	if cfg.TimeZone >= -12 && cfg.TimeZone <= 14 && (cfg.TimeZone != 0 || strings.Contains(strings.ToUpper(cfg.TimeZoneDesc), "UTC+00") || strings.Contains(strings.ToUpper(cfg.TimeZoneDesc), "GMT+0")) {
		ntp.TimeDifferenceH = int8(cfg.TimeZone)
	}
	return h.sdk.SetNTP(ctx, ntp)
}

func (h *hikCamera) binaryGetStorageInfo(ctx context.Context) ([]dahua.StorageDevice, error) {
	hdCfg, err := h.sdk.GetHDCfg(ctx)
	if err != nil {
		if errors.Is(err, hik8000.ErrNoDisk) {
			return []dahua.StorageDevice{}, nil
		}
		return nil, err
	}
	_, isEZVIZ := h.binaryDevMeta(ctx)
	out := make([]dahua.StorageDevice, 0, len(hdCfg.Disks))
	for _, d := range hdCfg.Disks {
		if d.CapacityMB == 0 && d.Status == 14 {
			continue // local disk does not exist
		}
		prefix := "HDD"
		if d.Type == 5 || (isEZVIZ && d.Type == 0) {
			prefix = "SD"
		}
		name := fmt.Sprintf("%s-%d", prefix, d.HDNo)

		healthy := d.Status == 0 || d.Status == 5
		needFmt := d.Status == 1 || d.Status == 21
		state := "Success"
		if needFmt {
			state = "Unformatted"
		} else if !healthy {
			state = fmt.Sprintf("Status-%d", d.Status)
		}

		partType := "ReadWrite"
		if d.Attr == 2 || d.Attr == 4 {
			partType = "ReadOnly"
		}
		totalBytes := int64(d.CapacityMB) * (1 << 20)
		usedMB := int64(d.CapacityMB) - int64(d.FreeSpaceMB)
		if usedMB < 0 {
			usedMB = 0
		}
		out = append(out, dahua.StorageDevice{
			Name:  name,
			State: state,
			Details: []dahua.StorageDetail{{
				Path:         name,
				Type:         partType,
				TotalBytes:   totalBytes,
				UsedBytes:    usedMB * (1 << 20),
				IsError:      !healthy,
				IsNeedFormat: needFmt,
			}},
		})
	}
	return out, nil
}

// parseDiskNumberFromName parses a disk number suffix from names like "SD-0",
// "HDD-1", "hdd1", or raw "0". Returns (0, false) if no valid uint32 is found.
func parseDiskNumberFromName(name string) (uint32, bool) {
	s := strings.TrimSpace(name)
	if s == "" {
		return 0, false
	}
	if n, err := strconv.ParseUint(s, 10, 32); err == nil {
		return uint32(n), true
	}
	lower := strings.ToLower(s)
	for _, pfx := range []string{"sd-", "hdd-", "sd", "hdd"} {
		if strings.HasPrefix(lower, pfx) {
			rest := strings.TrimSpace(s[len(pfx):])
			if rest != "" {
				if n, err := strconv.ParseUint(rest, 10, 32); err == nil {
					return uint32(n), true
				}
			}
		}
	}
	return 0, false
}

// resolveBinaryDiskNo maps a storage name (e.g. "SD-0", "HDD-1", "0") to the
// exact HDInfo.HDNo returned by CmdGetHDCfg (0x00111050) without off-by-one drift.
func resolveBinaryDiskNo(name string, hdCfg *hik8000.HDCfg, isEZVIZ bool) (uint32, error) {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return 0, fmt.Errorf("hik8000: storage disk name is required")
	}
	if hdCfg == nil || len(hdCfg.Disks) == 0 {
		if n, ok := parseDiskNumberFromName(trimmed); ok {
			return n, nil
		}
		return 0, fmt.Errorf("hik8000: invalid storage disk name %q", name)
	}

	var avail []string
	// Pass 1: exact match against GetStorageInfo display names (and alternate prefix / raw HDNo).
	for _, d := range hdCfg.Disks {
		if d.CapacityMB == 0 && d.Status == 14 {
			continue
		}
		prefix := "HDD"
		if d.Type == 5 || (isEZVIZ && d.Type == 0) {
			prefix = "SD"
		}
		display := fmt.Sprintf("%s-%d", prefix, d.HDNo)
		avail = append(avail, display)
		if strings.EqualFold(trimmed, display) ||
			strings.EqualFold(trimmed, fmt.Sprintf("SD-%d", d.HDNo)) ||
			strings.EqualFold(trimmed, fmt.Sprintf("HDD-%d", d.HDNo)) ||
			trimmed == strconv.FormatUint(uint64(d.HDNo), 10) {
			return d.HDNo, nil
		}
	}

	// Pass 2: numeric suffix match against an actual present HDNo in GetHDCfg.
	if n, ok := parseDiskNumberFromName(trimmed); ok {
		for _, d := range hdCfg.Disks {
			if d.CapacityMB == 0 && d.Status == 14 {
				continue
			}
			if d.HDNo == n {
				return d.HDNo, nil
			}
		}
	}

	if len(avail) == 0 {
		return 0, fmt.Errorf("hik8000: no storage disks found on device (%w)", hik8000.ErrNoDisk)
	}
	return 0, fmt.Errorf("hik8000: storage disk %q not found (available: %s)", name, strings.Join(avail, ", "))
}

// binaryFormatStorage resolves name against live GetHDCfg (0x00111050) to keep
// the exact HDInfo.HDNo and runs NET_DVR_FormatDisk(_V50) over Port 8000/8443.
func (h *hikCamera) binaryFormatStorage(ctx context.Context, name string) error {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return fmt.Errorf("hik8000: storage disk name is required")
	}
	var diskNo uint32
	hdCfg, err := h.sdk.GetHDCfg(ctx)
	if err == nil {
		_, isEZVIZ := h.binaryDevMeta(ctx)
		diskNo, err = resolveBinaryDiskNo(trimmed, hdCfg, isEZVIZ)
		if err != nil {
			return err
		}
	} else if errors.Is(err, hik8000.ErrUnsupported) {
		n, ok := parseDiskNumberFromName(trimmed)
		if !ok {
			return fmt.Errorf("hik8000: invalid storage disk name %q", name)
		}
		diskNo = n
	} else {
		return err
	}
	return h.sdk.FormatDisk(ctx, diskNo, nil)
}

// binaryRecordingLayout matches hik/dahua deviceTimeLayout so the review UI's
// shared timeline renders binary-mode recordings unchanged.
const binaryRecordingLayout = "2006-01-02 15:04:05"

func isHik8000Port(port int) bool {
	return port == hik8000.DefaultPort || port == hik8000.DefaultTLSPort
}

// isHikSearchUnsupported reports whether an ISAPI-over-STDXML search failure
// means the device lacks ISAPI ContentMgmt search (so binary FindFile should
// be used instead).
func isHikSearchUnsupported(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, hik8000.ErrUnsupported) {
		return true
	}
	var he *isapi.HTTPStatusError
	if errors.As(err, &he) {
		switch he.StatusCode {
		case 403, 404, 405, 501:
			return true
		}
	}
	return false
}

func (h *hikCamera) binaryPlaybackOptions() hik8000.PlaybackOptions {
	return hik8000.PlaybackOptions{
		Download:     true,
		StreamSecret: h.device.Password,
	}
}

func binaryStreamName(st uint8) string {
	switch st {
	case 1:
		return "Extra1"
	case 2:
		return "Extra2"
	default:
		return "Main"
	}
}

// binaryFindRecordings searches SD-card/HDD segments via FindFile_V30
// (0x111040) and maps them onto the shared dahua.Recording shape. Times are
// device-local wall clock (pseudo-Unix wire values decoded without any
// timezone shift).
func (h *hikCamera) binaryFindRecordings(ctx context.Context, channel int, start, end time.Time) ([]dahua.Recording, error) {
	files, err := h.sdk.FindFiles(ctx, h.resolveChannel1(channel), start, end, hik8000.FindFilesOptions{Location: time.Local})
	if err != nil {
		if errors.Is(err, hik8000.ErrNoDisk) {
			return []dahua.Recording{}, nil
		}
		return nil, fmt.Errorf("hik8000: find recordings: %w", err)
	}
	out := make([]dahua.Recording, 0, len(files))
	for _, f := range files {
		if f.Start.Year() < 2000 || f.End.Year() < 2000 {
			continue
		}
		rec := dahua.Recording{
			Channel:     channel,
			StartTime:   f.Start.Format(binaryRecordingLayout),
			EndTime:     f.End.Format(binaryRecordingLayout),
			Duration:    int(f.Duration().Seconds()),
			Type:        "ps",
			VideoStream: binaryStreamName(f.StreamType),
			Length:      f.Size,
			FilePath:    f.FileName,
		}
		if f.FileType >= 0 {
			rec.Events = []string{hik8000.RecordTypeName(f.FileType)}
		}
		out = append(out, rec)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].StartTime < out[j].StartTime })
	return out, nil
}

// binaryStreamFMP4 exports [start,end] over Port 8000 GetFileByTime (~8×
// realtime on EZVIZ CS-H6c) and remuxes it in pure Go into fragmented MP4.
func (h *hikCamera) binaryStreamFMP4(ctx context.Context, w io.Writer, channel int, start, end time.Time) error {
	sess, err := h.sdk.OpenPlaybackByTime(ctx, h.resolveChannel1(channel), start, end, h.binaryPlaybackOptions())
	if err != nil {
		return err
	}
	defer func() { _ = sess.Close() }()
	return hik8000.WriteFMP4(ctx, w, sess)
}

// HasBinaryPlayback reports whether this camera can export recordings over
// the pure-Go Port 8000/8443 VOD protocol (GetFileByTime). The NVR/Cam-SD
// bridge uses it to avoid broken RTSP playback on EZVIZ cameras.
func (h *hikCamera) HasBinaryPlayback() bool { return h.sdk != nil }

// OpenPlaybackFrames opens a streaming pure-Go Port 8000/8443 VOD playback
// session returning normalized video/audio frames directly via hik8000.FrameReader.
func (h *hikCamera) OpenPlaybackFrames(ctx context.Context, channel int, start, end time.Time) (hik8000.FrameReader, io.Closer, error) {
	if h.sdk == nil {
		return nil, nil, errors.New("camera: binary playback unavailable")
	}
	sess, err := h.sdk.OpenPlaybackByTime(ctx, h.resolveChannel1(channel), start, end, h.binaryPlaybackOptions())
	if err != nil {
		return nil, nil, err
	}
	return sess, sess, nil
}

func isValidJPEG(b []byte) bool {
	return len(b) >= 2 && b[0] == 0xFF && b[1] == 0xD8
}

// GetNetworkConfig reads device network interface settings over ISAPI (HTTP or
// Port 8000 STDXMLConfig) with automatic fallback to binary GET_NETCFG_V30
// (0x110000) when connected via pure-Go Port 8000/8443 and STDXMLConfig is
// unsupported (e.g. EZVIZ CS-H6c) or returns NET_DVR_NOSUPPORT.
func (h *hikCamera) GetNetworkConfig(ctx context.Context) (dahua.NetworkConfig, error) {
	if h.sdk != nil {
		if h.supportsSTDXML(ctx) {
			cfg, err := h.isapiGetNetworkConfig(ctx)
			if err == nil {
				return cfg, nil
			}
			if !errors.Is(err, hik8000.ErrUnsupported) {
				return dahua.NetworkConfig{}, err
			}
		}
		return h.binaryGetNetworkConfig(ctx)
	}
	return h.isapiGetNetworkConfig(ctx)
}

func (h *hikCamera) binaryGetNetworkConfig(ctx context.Context) (dahua.NetworkConfig, error) {
	nc, err := h.sdk.GetNetCfgV30(ctx)
	if err != nil {
		return dahua.NetworkConfig{}, err
	}
	buildEntry := func(nic hik8000.EthernetV30) map[string]any {
		dns := make([]any, 0, 2)
		if nc.DNS1 != "" {
			dns = append(dns, nc.DNS1)
		}
		if nc.DNS2 != "" {
			dns = append(dns, nc.DNS2)
		}
		return map[string]any{
			"DhcpEnable":      nc.UseDHCP == hik8000.DHCPEnabled,
			"IPAddress":       nic.IP,
			"SubnetMask":      nic.Mask,
			"DefaultGateway":  nc.Gateway,
			"DnsServers":      dns,
			"PhysicalAddress": hik8000.FormatMAC(nic.MAC),
			"MTU":             int(nic.MTU),
		}
	}
	cfg := dahua.NetworkConfig{
		DefaultInterface: "1",
		Interfaces: map[string]map[string]any{
			"1": buildEntry(nc.NICs[0]),
		},
	}
	if nc.NICs[1].IP != "" || nc.NICs[1].MAC != ([6]byte{}) {
		cfg.Interfaces["2"] = buildEntry(nc.NICs[1])
	}
	return cfg, nil
}

func validateBinaryStaticIP(dhcpEnable bool, ip, mask, gateway string, dns []string) error {
	if dhcpEnable {
		return nil
	}
	trimmedIP := strings.TrimSpace(ip)
	if err := hik8000.ValidateIPv4(trimmedIP); err != nil {
		return fmt.Errorf("hik8000: invalid IP address %q", ip)
	}
	if v4 := net.ParseIP(trimmedIP).To4(); v4 == nil || v4.Equal(net.IPv4zero) {
		return fmt.Errorf("hik8000: invalid IP address %q", ip)
	}
	if err := hik8000.ValidateIPv4Mask(mask); err != nil {
		return fmt.Errorf("hik8000: invalid subnet mask %q", mask)
	}
	if strings.TrimSpace(gateway) != "" {
		if err := hik8000.ValidateIPv4(gateway); err != nil {
			return fmt.Errorf("hik8000: invalid gateway %q", gateway)
		}
	}
	for _, d := range dns {
		if strings.TrimSpace(d) != "" {
			if err := hik8000.ValidateIPv4(d); err != nil {
				return fmt.Errorf("hik8000: invalid DNS server %q", d)
			}
		}
	}
	return nil
}

func resolveBinaryNICIndex(iface string) (int, error) {
	switch strings.ToLower(strings.TrimSpace(iface)) {
	case "1", "eth0":
		return 0, nil
	case "2", "eth1":
		return 1, nil
	default:
		return 0, fmt.Errorf("hik8000: unknown network interface %q", iface)
	}
}

// SetStaticIP writes IPv4/DHCP settings via ISAPI or binary SET_NETCFG_V30
// (0x110001) using strict pre-validation and full 492-byte RMW preservation.
func (h *hikCamera) SetStaticIP(ctx context.Context, iface string, dhcpEnable bool, ip, mask, gateway string, dns []string) error {
	if h.sdk != nil {
		if err := validateBinaryStaticIP(dhcpEnable, ip, mask, gateway, dns); err != nil {
			return err
		}
		if h.supportsSTDXML(ctx) {
			err := h.client.SetStaticIP(ctx, iface, dhcpEnable, ip, mask, gateway, dns)
			if err == nil {
				return nil
			}
			if !errors.Is(err, hik8000.ErrUnsupported) {
				return err
			}
		}
		return h.binarySetStaticIP(ctx, iface, dhcpEnable, ip, mask, gateway, dns)
	}
	return h.client.SetStaticIP(ctx, iface, dhcpEnable, ip, mask, gateway, dns)
}

func (h *hikCamera) binarySetStaticIP(ctx context.Context, iface string, dhcpEnable bool, ip, mask, gateway string, dns []string) error {
	nicIdx, err := resolveBinaryNICIndex(iface)
	if err != nil {
		return err
	}
	if err := validateBinaryStaticIP(dhcpEnable, ip, mask, gateway, dns); err != nil {
		return err
	}
	nc, err := h.sdk.GetNetCfgV30(ctx)
	if err != nil {
		return err
	}
	if dhcpEnable && nc.PPPoEEnable != 0 {
		return fmt.Errorf("hik8000: cannot enable DHCP while PPPoE is active")
	}
	if dhcpEnable {
		nc.UseDHCP = hik8000.DHCPEnabled
	} else {
		nc.UseDHCP = hik8000.DHCPDisabled
		nc.NICs[nicIdx].IP = strings.TrimSpace(ip)
		nc.NICs[nicIdx].Mask = strings.TrimSpace(mask)
		if gw := strings.TrimSpace(gateway); gw != "" {
			nc.Gateway = gw
		}
		if len(dns) > 0 {
			clean := make([]string, 0, 2)
			for _, d := range dns {
				if td := strings.TrimSpace(d); td != "" {
					clean = append(clean, td)
				}
			}
			if len(clean) >= 1 {
				nc.DNS1 = clean[0]
				if len(clean) >= 2 {
					nc.DNS2 = clean[1]
				} else {
					nc.DNS2 = ""
				}
			}
		}
	}
	if err := h.sdk.SetNetCfgV30(ctx, nc); err != nil {
		if errors.Is(err, hik8000.ErrConnectionDroppedAfterWrite) {
			// Camera immediately bounced its NIC to apply the new IP/DHCP config.
			return nil
		}
		return err
	}
	return nil
}

func wifiSecurityName(sec uint32) string {
	switch sec {
	case hik8000.WiFiSecurityOpen:
		return "Open"
	case hik8000.WiFiSecurityWEP:
		return "WEP"
	case hik8000.WiFiSecurityWPAPSK:
		return "WPA-PSK"
	case hik8000.WiFiSecurityWPAEnterprise:
		return "WPA-Enterprise"
	case hik8000.WiFiSecurityWPA2PSK:
		return "WPA2-PSK"
	case hik8000.WiFiSecurityWPA2Enterprise:
		return "WPA2-Enterprise"
	default:
		return fmt.Sprintf("Unknown(%d)", sec)
	}
}

func wifiEncryptTypeName(enc uint8) string {
	switch enc {
	case hik8000.WiFiEncryptAES:
		return "AES"
	case hik8000.WiFiEncryptTKIP:
		return "TKIP"
	default:
		return fmt.Sprintf("Unknown(%d)", enc)
	}
}

func parseWiFiEncryption(raw string) (sec uint32, encType uint8, setEncType bool, specified bool, err error) {
	s := strings.ToUpper(strings.TrimSpace(raw))
	if s == "" {
		return 0, 0, false, false, nil
	}
	switch s {
	case "OFF", "NONE", "OPEN":
		return hik8000.WiFiSecurityOpen, 0, false, true, nil
	case "WEP":
		return hik8000.WiFiSecurityWEP, 0, false, true, nil
	case "WPA", "WPA-PSK", "WPAPSK", "WPA-AES", "WPA-PSK-AES":
		return hik8000.WiFiSecurityWPAPSK, hik8000.WiFiEncryptAES, true, true, nil
	case "WPA-TKIP", "WPA-PSK-TKIP":
		return hik8000.WiFiSecurityWPAPSK, hik8000.WiFiEncryptTKIP, true, true, nil
	case "WPA2", "WPA2-PSK", "WPA2PSK", "WPA/WPA2-PSK", "WPA2-AES", "WPA2-PSK-AES":
		return hik8000.WiFiSecurityWPA2PSK, hik8000.WiFiEncryptAES, true, true, nil
	case "WPA2-TKIP", "WPA2-PSK-TKIP":
		return hik8000.WiFiSecurityWPA2PSK, hik8000.WiFiEncryptTKIP, true, true, nil
	default:
		return 0, 0, false, false, fmt.Errorf("hik8000: unsupported Wi-Fi encryption %q", raw)
	}
}

// GetWiFiConfig reads Wi-Fi configuration (0x20141) and best-effort connection
// status (0x20145) over Port 8000/8443. Never returns raw PSK/password fields.
// HTTP-only Hikvision sessions return errHikWiFiUnsupported.
func (h *hikCamera) GetWiFiConfig(ctx context.Context) (map[string]map[string]any, error) {
	if h.sdk == nil {
		return nil, errHikWiFiUnsupported
	}
	wc, err := h.sdk.GetWiFiCfg(ctx)
	if err != nil {
		if errors.Is(err, hik8000.ErrUnsupported) {
			return nil, fmt.Errorf("hik8000: device does not support Wi-Fi: %w", ErrUnsupported)
		}
		return nil, err
	}

	st, stErr := h.sdk.GetWiFiStatus(ctx, 1)
	if stErr != nil {
		st, stErr = h.sdk.GetWiFiStatus(ctx, 0)
	}

	secName := wifiSecurityName(wc.Security)
	entry := map[string]any{
		"SSID":            wc.SSID,
		"Enable":          !wc.CloseWiFi,
		"Encryption":      secName,
		"EncryptionType":  secName,
		"EncryptType":     wifiEncryptTypeName(wc.EncryptType),
		"IPAddress":       wc.IP,
		"SubnetMask":      wc.Mask,
		"DefaultGateway":  wc.Gateway,
		"DhcpEnable":      wc.EnableDHCP,
		"PhysicalAddress": hik8000.FormatMAC(wc.MAC),
	}
	if stErr == nil && st != nil {
		entry["Connected"] = st.CurStatus == hik8000.WiFiStatusConnected
		entry["Status"] = int(st.CurStatus)
		if st.CurStatus == hik8000.WiFiStatusUnconnected && st.ErrorCode != 0 {
			entry["ErrorCode"] = int(st.ErrorCode)
		}
	}
	return map[string]map[string]any{"wlan0": entry}, nil
}

// SetWiFiConfig updates SSID, security, and optional passphrase over Port
// 8000/8443 using full 236-byte RMW (0x20141 -> 0x20142). Leaving password
// empty preserves the existing PSK bytes from Raw (or clears key for Open).
// HTTP-only Hikvision sessions return errHikWiFiUnsupported.
func (h *hikCamera) SetWiFiConfig(ctx context.Context, iface, ssid, password, encryption string) error {
	if h.sdk == nil {
		return errHikWiFiUnsupported
	}
	ssid = strings.TrimSpace(ssid)
	if ssid == "" {
		return fmt.Errorf("hik8000: Wi-Fi SSID is required")
	}
	if len(ssid) > 32 {
		return fmt.Errorf("hik8000: Wi-Fi SSID length %d exceeds 32 bytes", len(ssid))
	}
	if iface != "" {
		switch strings.ToLower(strings.TrimSpace(iface)) {
		case "wlan0", "1", "2", "wifi":
		default:
			return fmt.Errorf("hik8000: unknown Wi-Fi interface %q", iface)
		}
	}
	sec, encType, setEncType, specified, err := parseWiFiEncryption(encryption)
	if err != nil {
		return err
	}
	if specified && (sec == hik8000.WiFiSecurityWPAPSK || sec == hik8000.WiFiSecurityWPA2PSK) && password != "" {
		if len(password) < 8 || len(password) > 63 {
			return fmt.Errorf("hik8000: WPA/WPA2-PSK passphrase length %d out of range [8, 63]", len(password))
		}
	}

	wc, err := h.sdk.GetWiFiCfg(ctx)
	if err != nil {
		if errors.Is(err, hik8000.ErrUnsupported) {
			return fmt.Errorf("hik8000: device does not support Wi-Fi: %w", ErrUnsupported)
		}
		return err
	}
	wc.SSID = ssid
	wc.CloseWiFi = false
	wc.Mode = hik8000.WiFiModeManaged
	if specified {
		wc.Security = sec
		if setEncType {
			wc.EncryptType = encType
		}
	} else if password != "" {
		if wc.Security != hik8000.WiFiSecurityWPAPSK && wc.Security != hik8000.WiFiSecurityWPA2PSK {
			wc.Security = hik8000.WiFiSecurityWPA2PSK
			wc.EncryptType = hik8000.WiFiEncryptAES
		}
	}
	if password != "" && (wc.Security == hik8000.WiFiSecurityWPAPSK || wc.Security == hik8000.WiFiSecurityWPA2PSK) {
		wc.KeyType = hik8000.WiFiKeyASCII
	}
	wc.Key = password

	if err := h.sdk.SetWiFiCfg(ctx, wc); err != nil {
		if errors.Is(err, hik8000.ErrConnectionDroppedAfterWrite) {
			// Camera immediately dropped Wi-Fi link while switching to new AP.
			return nil
		}
		return err
	}
	return nil
}

// ScanWiFi scans nearby access points via 0x20140 (GET_AP_INFO_LIST) over Port
// 8000/8443, deduplicating by SSID (keeping strongest signal) and sorting
// descending by LinkQuality (0..100).
// HTTP-only Hikvision sessions return errHikWiFiUnsupported.
func (h *hikCamera) ScanWiFi(ctx context.Context) ([]dahua.WiFiAP, error) {
	if h.sdk == nil {
		return nil, errHikWiFiUnsupported
	}
	aps, err := h.sdk.GetAPInfoList(ctx)
	if err != nil {
		if errors.Is(err, hik8000.ErrUnsupported) {
			return nil, fmt.Errorf("hik8000: Wi-Fi scan unsupported: %w", ErrUnsupported)
		}
		return nil, err
	}
	bySSID := make(map[string]dahua.WiFiAP, len(aps))
	for _, ap := range aps {
		if strings.TrimSpace(ap.SSID) == "" {
			continue
		}
		sig := ap.SignalStrength
		if sig > 100 {
			sig = 100
		}
		q := int(sig)
		cand := dahua.WiFiAP{
			SSID:        ap.SSID,
			BSSID:       "",
			AuthMode:    wifiSecurityName(ap.Security),
			LinkQuality: q,
		}
		if prev, ok := bySSID[ap.SSID]; !ok || cand.LinkQuality > prev.LinkQuality {
			bySSID[ap.SSID] = cand
		}
	}
	out := make([]dahua.WiFiAP, 0, len(bySSID))
	for _, ap := range bySSID {
		out = append(out, ap)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].LinkQuality != out[j].LinkQuality {
			return out[i].LinkQuality > out[j].LinkQuality
		}
		return out[i].SSID < out[j].SSID
	})
	return out, nil
}
