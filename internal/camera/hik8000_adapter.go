package camera

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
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
	if channel0 == 0 && h.device.NVRChannel > 0 {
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
	if h.device.NVRChannel > 0 {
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

func isValidJPEG(b []byte) bool {
	return len(b) >= 2 && b[0] == 0xFF && b[1] == 0xD8
}
