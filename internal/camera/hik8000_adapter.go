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

const (
	hikPicModeUnknown     = 0
	hikPicModeCCD         = 1
	hikPicModeISAPI       = 2
	hikPicModeVideoEffect = 3
)

func videoEffectToMap(eff hik8000.VideoEffect) map[string]any {
	return map[string]any{
		"Brightness": int(eff.Brightness),
		"Contrast":   int(eff.Contrast),
		"Saturation": int(eff.Saturation),
		"Hue":        int(eff.Hue),
	}
}

func toIntClamped(v any, minVal, maxVal int) (int, bool) {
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
	case int32:
		f = float64(n)
	case uint8:
		f = float64(n)
	case uint16:
		f = float64(n)
	case uint32:
		f = float64(n)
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
	r := int(math.Round(f))
	if r < minVal {
		return minVal, true
	}
	if r > maxVal {
		return maxVal, true
	}
	return r, true
}

func toByteClamped(v any) (uint8, bool) {
	n, ok := toIntClamped(v, 0, 255)
	if !ok {
		return 0, false
	}
	return uint8(n), true
}

func toBoolValue(v any) (bool, bool) {
	switch b := v.(type) {
	case bool:
		return b, true
	case int:
		return b != 0, true
	case int64:
		return b != 0, true
	case float64:
		if math.IsNaN(b) || math.IsInf(b, 0) {
			return false, false
		}
		return b != 0, true
	case string:
		switch strings.ToLower(strings.TrimSpace(b)) {
		case "true", "1", "yes", "on":
			return true, true
		case "false", "0", "no", "off":
			return false, true
		default:
			return false, false
		}
	default:
		return false, false
	}
}

// ccdFilterTypeToDayNightColor maps Hikvision CCD DayNightFilterType
// (0=Day, 1=Night, 2=Auto, 3=Timing) to canonical DayNightColor matching
// internal/scheduler/action_daynight.go (0=Full Color, 1=Auto, 2=B&W).
func ccdFilterTypeToDayNightColor(filterType uint8) int {
	switch filterType {
	case hik8000.CCDDayNightDay:
		return 0
	case hik8000.CCDDayNightNight:
		return 2
	default:
		return 1
	}
}

func parseDayNightColorToCCD(v any) (uint8, bool) {
	if s, ok := v.(string); ok {
		switch strings.ToLower(strings.TrimSpace(s)) {
		case "day", "color", "fullcolor", "full-color":
			return hik8000.CCDDayNightDay, true
		case "auto", "brightness":
			return hik8000.CCDDayNightAuto, true
		case "night", "bw", "b&w", "blackwhite":
			return hik8000.CCDDayNightNight, true
		}
	}
	n, ok := toIntClamped(v, 0, 2)
	if !ok {
		return 0, false
	}
	switch n {
	case 0:
		return hik8000.CCDDayNightDay, true
	case 1:
		return hik8000.CCDDayNightAuto, true
	case 2:
		return hik8000.CCDDayNightNight, true
	default:
		return 0, false
	}
}

func dayNightColorToISAPI(dnc int) string {
	switch dnc {
	case 0:
		return "day"
	case 2:
		return "night"
	default:
		return "auto"
	}
}

func isapiIrcutToDayNightColor(t string) int {
	switch strings.ToLower(strings.TrimSpace(t)) {
	case "day":
		return 0
	case "night":
		return 2
	default:
		return 1
	}
}

func parseWDREnableCode(v any) (uint8, bool) {
	if b, ok := v.(bool); ok {
		if b {
			return 1, true
		}
		return 0, true
	}
	if s, ok := v.(string); ok {
		switch strings.ToLower(strings.TrimSpace(s)) {
		case "close", "off", "false", "disable":
			return 0, true
		case "open", "on", "true", "enable":
			return 1, true
		case "auto":
			return 2, true
		}
	}
	n, ok := toIntClamped(v, 0, 2)
	if !ok {
		return 0, false
	}
	return uint8(n), true
}

func wdrCodeToISAPI(code uint8) string {
	switch code {
	case 1:
		return "open"
	case 2:
		return "auto"
	default:
		return "close"
	}
}

func isapiWDRToCode(mode string) int {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "open", "on", "true":
		return 1
	case "auto":
		return 2
	default:
		return 0
	}
}

func parseBacklightModeCode(v any) (uint8, bool) {
	if s, ok := v.(string); ok {
		switch strings.ToUpper(strings.TrimSpace(s)) {
		case "OFF", "CLOSE":
			return 0, true
		case "UP":
			return 1, true
		case "DOWN":
			return 2, true
		case "LEFT":
			return 3, true
		case "RIGHT":
			return 4, true
		case "CENTER", "AUTO":
			return 5, true
		case "CUSTOM":
			return 6, true
		}
	}
	n, ok := toIntClamped(v, 0, 6)
	if !ok {
		return 0, false
	}
	return uint8(n), true
}

func backlightCodeToISAPI(code uint8) string {
	switch code {
	case 1:
		return "UP"
	case 2:
		return "DOWN"
	case 3:
		return "LEFT"
	case 4:
		return "RIGHT"
	case 5:
		return "CENTER"
	case 6:
		return "CUSTOM"
	default:
		return "OFF"
	}
}

func isapiBLCToCode(mode string) int {
	switch strings.ToUpper(strings.TrimSpace(mode)) {
	case "UP":
		return 1
	case "DOWN":
		return 2
	case "LEFT":
		return 3
	case "RIGHT":
		return 4
	case "CENTER", "AUTO":
		return 5
	case "CUSTOM":
		return 6
	default:
		return 0
	}
}

func parseAntiFlickerCode(v any) (uint8, bool) {
	if s, ok := v.(string); ok {
		switch strings.ToLower(strings.TrimSpace(s)) {
		case "50hz", "50":
			return 0, true
		case "60hz", "60":
			return 1, true
		}
	}
	n, ok := toIntClamped(v, 0, 1)
	if !ok {
		return 0, false
	}
	return uint8(n), true
}

func antiFlickerCodeToISAPI(code uint8) string {
	if code == 1 {
		return "60hz"
	}
	return "50hz"
}

func isapiPowerLineToCode(freq string) int {
	if strings.Contains(strings.ToLower(freq), "60") {
		return 1
	}
	return 0
}

func parseWhiteBalanceCode(v any) (uint8, bool) {
	if s, ok := v.(string); ok {
		switch strings.ToLower(strings.TrimSpace(s)) {
		case "mwb", "manual":
			return 0, true
		case "awb1", "auto1":
			return 1, true
		case "awb2", "auto2":
			return 2, true
		case "locked", "lock":
			return 3, true
		case "outdoor":
			return 4, true
		case "indoor":
			return 5, true
		case "fluorescent":
			return 6, true
		case "sodium":
			return 7, true
		case "auto":
			return 13, true
		case "incandescent":
			return 14, true
		case "warm", "warmlight":
			return 15, true
		case "natural", "naturallight":
			return 16, true
		}
	}
	n, ok := toIntClamped(v, 0, 16)
	if !ok {
		return 0, false
	}
	return uint8(n), true
}

func whiteBalanceCodeToISAPI(code uint8) string {
	switch code {
	case 0:
		return "manual"
	case 1:
		return "auto1"
	case 2:
		return "auto2"
	case 3:
		return "locked"
	case 4:
		return "outdoor"
	case 5:
		return "indoor"
	case 6:
		return "fluorescent"
	case 7:
		return "sodium"
	case 14:
		return "incandescent"
	case 15:
		return "warm"
	case 16:
		return "natural"
	default:
		return "auto"
	}
}

func isapiWhiteBalanceToCode(style string) int {
	if c, ok := parseWhiteBalanceCode(style); ok {
		return int(c)
	}
	return 13 // Auto
}

func parseNoiseReduceModeCode(v any) (uint8, bool) {
	if s, ok := v.(string); ok {
		switch strings.ToLower(strings.TrimSpace(s)) {
		case "close", "off", "disable":
			return 0, true
		case "general", "normal":
			return 1, true
		case "advanced", "expert":
			return 2, true
		}
	}
	n, ok := toIntClamped(v, 0, 2)
	if !ok {
		return 0, false
	}
	return uint8(n), true
}

func noiseReduceCodeToISAPI(code uint8) string {
	switch code {
	case 1:
		return "general"
	case 2:
		return "advanced"
	default:
		return "close"
	}
}

func isapiNoiseReduceToCode(mode string) int {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "general", "normal":
		return 1
	case "advanced", "expert":
		return 2
	default:
		return 0
	}
}

func parseExposureModeCode(v any) (uint8, bool) {
	if s, ok := v.(string); ok {
		switch strings.ToLower(strings.TrimSpace(s)) {
		case "manual":
			return 0, true
		case "auto":
			return 1, true
		}
	}
	n, ok := toIntClamped(v, 0, 1)
	if !ok {
		return 0, false
	}
	return uint8(n), true
}

func exposureCodeToISAPI(code uint8) string {
	if code == 0 {
		return "manual"
	}
	return "auto"
}

func isapiExposureToCode(t string) int {
	if strings.EqualFold(strings.TrimSpace(t), "manual") {
		return 0
	}
	return 1
}

func isapiFlipToAxes(enabled bool, style string) (flip, mirror bool) {
	if !enabled {
		return false, false
	}
	switch strings.ToUpper(strings.TrimSpace(style)) {
	case "LEFTRIGHT":
		return false, true
	case "UPDOWN":
		return true, false
	case "CENTER":
		return true, true
	default:
		return false, false
	}
}

func axesToISAPIFlip(flip, mirror bool) (enabled bool, style string) {
	switch {
	case flip && mirror:
		return true, "CENTER"
	case flip:
		return true, "UPDOWN"
	case mirror:
		return true, "LEFTRIGHT"
	default:
		return false, "CLOSE"
	}
}

func ccdParamToMaps(cfg *hik8000.CCDParamCfg) (color, options map[string]any) {
	color = map[string]any{
		"Brightness": int(cfg.Brightness),
		"Contrast":   int(cfg.Contrast),
		"Saturation": int(cfg.Saturation),
		"Sharpness":  int(cfg.Sharpness),
		"Hue":        int(cfg.Hue),
	}
	options = map[string]any{
		"Flip":                (cfg.Mirror & 0x02) != 0,
		"Mirror":              (cfg.Mirror & 0x01) != 0,
		"DayNightColor":       ccdFilterTypeToDayNightColor(cfg.DayNightFilterType),
		"DayNightSensitivity": int(cfg.DayNightN2D),
		"DayNightFilterTime":  int(cfg.DayNightFilterTime),
		"WDREnable":           int(cfg.WDREnabled),
		"WideDynamicRange":    int(cfg.WDRLevel1),
		"BacklightMode":       int(cfg.BackLightMode),
		"BacklightLevel":      int(cfg.BackLightLevel),
		"HLC":                 (cfg.EnableFunc & hik8000.CCDEnableFuncLightInhibit) != 0,
		"SmartIR":             (cfg.EnableFunc & hik8000.CCDEnableFuncSmartIR) != 0,
		"AntiFlicker":         int(cfg.PowerLineFreq),
		"WhiteBalance":        int(cfg.WhiteBalanceMode),
		"NoiseReduceMode":     int(cfg.NoiseRemoveEnable),
		"NoiseReduceLevel":    int(cfg.NoiseRemoveLevel),
		"ExposureMode":        int(cfg.ExposureMode),
		"GainLevel":           int(cfg.GainLevel),
	}
	return color, options
}

func applyPictureChangesToCCD(cfg *hik8000.CCDParamCfg, colorChanges, optionsChanges map[string]any) {
	if colorChanges != nil {
		if v, ok := colorChanges["Brightness"]; ok {
			if n, valid := toIntClamped(v, 0, 100); valid {
				cfg.Brightness = uint8(n)
			}
		}
		if v, ok := colorChanges["Contrast"]; ok {
			if n, valid := toIntClamped(v, 0, 100); valid {
				cfg.Contrast = uint8(n)
			}
		}
		if v, ok := colorChanges["Saturation"]; ok {
			if n, valid := toIntClamped(v, 0, 100); valid {
				cfg.Saturation = uint8(n)
			}
		}
		if v, ok := colorChanges["Sharpness"]; ok {
			if n, valid := toIntClamped(v, 0, 100); valid {
				cfg.Sharpness = uint8(n)
			}
		}
		if v, ok := colorChanges["Hue"]; ok {
			if n, valid := toIntClamped(v, 0, 100); valid {
				cfg.Hue = uint8(n)
			}
		}
	}
	if optionsChanges == nil {
		return
	}

	// Orientation (bit0 = Mirror LR, bit1 = Flip UD). Preserve untouched axis!
	if v, ok := optionsChanges["Mirror"]; ok {
		if on, valid := toBoolValue(v); valid {
			if on {
				cfg.Mirror |= 0x01
			} else {
				cfg.Mirror &^= 0x01
			}
		}
	}
	if v, ok := optionsChanges["Flip"]; ok {
		if on, valid := toBoolValue(v); valid {
			if on {
				cfg.Mirror |= 0x02
			} else {
				cfg.Mirror &^= 0x02
			}
		}
	}

	if v, ok := optionsChanges["DayNightColor"]; ok {
		if ft, valid := parseDayNightColorToCCD(v); valid {
			cfg.DayNightFilterType = ft
		}
	}
	if v, ok := optionsChanges["DayNightSensitivity"]; ok {
		if n, valid := toIntClamped(v, 0, 7); valid {
			cfg.DayNightN2D = uint8(n)
			cfg.DayNightD2N = uint8(n)
		}
	}
	if v, ok := optionsChanges["DayNightFilterTime"]; ok {
		if n, valid := toIntClamped(v, 0, 120); valid {
			cfg.DayNightFilterTime = uint8(n)
		}
	}

	if v, ok := optionsChanges["WDREnable"]; ok {
		if code, valid := parseWDREnableCode(v); valid {
			cfg.WDREnabled = code
		}
	}
	if v, ok := optionsChanges["WideDynamicRange"]; ok {
		if n, valid := toIntClamped(v, 0, 100); valid {
			cfg.WDRLevel1 = uint8(n)
		}
	}

	if v, ok := optionsChanges["BacklightMode"]; ok {
		if code, valid := parseBacklightModeCode(v); valid {
			cfg.BackLightMode = code
		}
	}
	if v, ok := optionsChanges["BacklightLevel"]; ok {
		if n, valid := toIntClamped(v, 0, 15); valid {
			cfg.BackLightLevel = uint8(n)
		}
	}

	if v, ok := optionsChanges["HLC"]; ok {
		if on, valid := toBoolValue(v); valid {
			if on {
				cfg.EnableFunc |= hik8000.CCDEnableFuncLightInhibit
			} else {
				cfg.EnableFunc &^= hik8000.CCDEnableFuncLightInhibit
			}
		}
	}
	if v, ok := optionsChanges["SmartIR"]; ok {
		if on, valid := toBoolValue(v); valid {
			if on {
				cfg.EnableFunc |= hik8000.CCDEnableFuncSmartIR
			} else {
				cfg.EnableFunc &^= hik8000.CCDEnableFuncSmartIR
			}
		}
	}

	if v, ok := optionsChanges["AntiFlicker"]; ok {
		if code, valid := parseAntiFlickerCode(v); valid {
			cfg.PowerLineFreq = code
		}
	}
	if v, ok := optionsChanges["WhiteBalance"]; ok {
		if code, valid := parseWhiteBalanceCode(v); valid {
			cfg.WhiteBalanceMode = code
		}
	}

	if v, ok := optionsChanges["NoiseReduceMode"]; ok {
		if code, valid := parseNoiseReduceModeCode(v); valid {
			cfg.NoiseRemoveEnable = code
		}
	}
	if v, ok := optionsChanges["NoiseReduceLevel"]; ok {
		if n, valid := toIntClamped(v, 0, 100); valid {
			cfg.NoiseRemoveLevel = uint8(n)
			if cfg.NoiseRemoveEnable == 2 {
				cfg.NoiseRemoveSpectral = uint8(n)
				cfg.NoiseRemoveTemporal = uint8(n)
			}
		}
	}

	if v, ok := optionsChanges["ExposureMode"]; ok {
		if code, valid := parseExposureModeCode(v); valid {
			cfg.ExposureMode = code
		}
	}
	if v, ok := optionsChanges["GainLevel"]; ok {
		if n, valid := toIntClamped(v, 0, 100); valid {
			cfg.GainLevel = uint8(n)
		}
	}
}

func isapiImageToMaps(img *hik.ImageConfig) (color, options map[string]any) {
	color = map[string]any{}
	options = map[string]any{}
	if img == nil {
		return color, options
	}
	if img.HasColor {
		color["Brightness"] = img.Brightness
		color["Contrast"] = img.Contrast
		color["Saturation"] = img.Saturation
		if img.HasHue {
			color["Hue"] = img.Hue
		}
	}
	if img.HasSharpness {
		color["Sharpness"] = img.Sharpness
	}
	if img.HasImageFlip {
		flip, mirror := isapiFlipToAxes(img.FlipEnabled, img.FlipStyle)
		options["Flip"] = flip
		options["Mirror"] = mirror
	}
	if img.HasIrcutFilter {
		options["DayNightColor"] = isapiIrcutToDayNightColor(img.IrcutFilterType)
		if img.HasFilterLevel {
			options["DayNightSensitivity"] = img.NightToDayLevel
		}
		if img.HasFilterTime {
			options["DayNightFilterTime"] = img.NightToDayFilterTime
		}
	}
	if img.HasWDR {
		options["WDREnable"] = isapiWDRToCode(img.WDRMode)
		options["WideDynamicRange"] = img.WDRLevel
	}
	if img.HasBLC {
		options["BacklightMode"] = isapiBLCToCode(img.BLCMode)
		if img.HasBLCLevel {
			options["BacklightLevel"] = img.BLCLevel
		}
	}
	if img.HasHLC {
		options["HLC"] = img.HLCEnabled
	}
	if img.HasSmartIR {
		options["SmartIR"] = img.SmartIREnabled
	}
	if img.HasPowerLine {
		options["AntiFlicker"] = isapiPowerLineToCode(img.PowerLineFreq)
	}
	if img.HasWhiteBalance {
		options["WhiteBalance"] = isapiWhiteBalanceToCode(img.WhiteBalanceStyle)
	}
	if img.HasNoiseReduce {
		options["NoiseReduceMode"] = isapiNoiseReduceToCode(img.NoiseReduceMode)
		options["NoiseReduceLevel"] = img.NoiseReduceLevel
	}
	if img.HasExposure {
		options["ExposureMode"] = isapiExposureToCode(img.ExposureType)
	}
	if img.HasGain {
		options["GainLevel"] = img.GainLevel
	}
	return color, options
}

func buildISAPIImageUpdate(cur *hik.ImageConfig, colorChanges, optionsChanges map[string]any) hik.ImageUpdate {
	var upd hik.ImageUpdate
	if colorChanges != nil {
		if v, ok := colorChanges["Brightness"]; ok {
			if n, valid := toIntClamped(v, 0, 100); valid {
				upd.Brightness = &n
			}
		}
		if v, ok := colorChanges["Contrast"]; ok {
			if n, valid := toIntClamped(v, 0, 100); valid {
				upd.Contrast = &n
			}
		}
		if v, ok := colorChanges["Saturation"]; ok {
			if n, valid := toIntClamped(v, 0, 100); valid {
				upd.Saturation = &n
			}
		}
		if v, ok := colorChanges["Hue"]; ok {
			if n, valid := toIntClamped(v, 0, 100); valid {
				upd.Hue = &n
			}
		}
		if v, ok := colorChanges["Sharpness"]; ok {
			if n, valid := toIntClamped(v, 0, 100); valid {
				upd.Sharpness = &n
			}
		}
	}
	if optionsChanges == nil {
		return upd
	}

	_, hasFlip := optionsChanges["Flip"]
	_, hasMirror := optionsChanges["Mirror"]
	if hasFlip || hasMirror {
		curFlip, curMirror := false, false
		if cur != nil && cur.HasImageFlip {
			curFlip, curMirror = isapiFlipToAxes(cur.FlipEnabled, cur.FlipStyle)
		}
		if hasFlip {
			if b, valid := toBoolValue(optionsChanges["Flip"]); valid {
				curFlip = b
			}
		}
		if hasMirror {
			if b, valid := toBoolValue(optionsChanges["Mirror"]); valid {
				curMirror = b
			}
		}
		en, style := axesToISAPIFlip(curFlip, curMirror)
		upd.FlipEnabled = &en
		upd.FlipStyle = &style
	}

	if v, ok := optionsChanges["DayNightColor"]; ok {
		if ft, valid := parseDayNightColorToCCD(v); valid {
			s := dayNightColorToISAPI(ccdFilterTypeToDayNightColor(ft))
			upd.IrcutFilterType = &s
		}
	}
	if v, ok := optionsChanges["DayNightSensitivity"]; ok {
		if n, valid := toIntClamped(v, 0, 7); valid {
			upd.NightToDayLevel = &n
		}
	}
	if v, ok := optionsChanges["DayNightFilterTime"]; ok {
		if n, valid := toIntClamped(v, 0, 120); valid {
			upd.NightToDayFilterTime = &n
		}
	}

	if v, ok := optionsChanges["WDREnable"]; ok {
		if code, valid := parseWDREnableCode(v); valid {
			s := wdrCodeToISAPI(code)
			upd.WDRMode = &s
		}
	}
	if v, ok := optionsChanges["WideDynamicRange"]; ok {
		if n, valid := toIntClamped(v, 0, 100); valid {
			upd.WDRLevel = &n
		}
	}

	if v, ok := optionsChanges["BacklightMode"]; ok {
		if code, valid := parseBacklightModeCode(v); valid {
			s := backlightCodeToISAPI(code)
			upd.BLCMode = &s
		}
	}
	if v, ok := optionsChanges["BacklightLevel"]; ok {
		if n, valid := toIntClamped(v, 0, 15); valid {
			upd.BLCLevel = &n
		}
	}

	if v, ok := optionsChanges["HLC"]; ok {
		if on, valid := toBoolValue(v); valid {
			upd.HLCEnabled = &on
		}
	}
	if v, ok := optionsChanges["SmartIR"]; ok {
		if on, valid := toBoolValue(v); valid {
			upd.SmartIREnabled = &on
		}
	}

	if v, ok := optionsChanges["AntiFlicker"]; ok {
		if code, valid := parseAntiFlickerCode(v); valid {
			s := antiFlickerCodeToISAPI(code)
			upd.PowerLineFreq = &s
		}
	}
	if v, ok := optionsChanges["WhiteBalance"]; ok {
		if code, valid := parseWhiteBalanceCode(v); valid {
			s := whiteBalanceCodeToISAPI(code)
			upd.WhiteBalanceStyle = &s
		}
	}

	if v, ok := optionsChanges["NoiseReduceMode"]; ok {
		if code, valid := parseNoiseReduceModeCode(v); valid {
			s := noiseReduceCodeToISAPI(code)
			upd.NoiseReduceMode = &s
		}
	}
	if v, ok := optionsChanges["NoiseReduceLevel"]; ok {
		if n, valid := toIntClamped(v, 0, 100); valid {
			upd.NoiseReduceLevel = &n
		}
	}

	if v, ok := optionsChanges["ExposureMode"]; ok {
		if code, valid := parseExposureModeCode(v); valid {
			s := exposureCodeToISAPI(code)
			upd.ExposureType = &s
		}
	}
	if v, ok := optionsChanges["GainLevel"]; ok {
		if n, valid := toIntClamped(v, 0, 100); valid {
			upd.GainLevel = &n
		}
	}
	return upd
}

func ccdPictureCaps() map[string]any {
	return map[string]any{
		"colorMax":        100,
		"SetColor":        "true",
		"Sharpness":       "true",
		"Flip":            "true",
		"Mirror":          "true",
		"Rotate90":        "false",
		"DayNightColor":   "true",
		"WDREnable":       "true",
		"BacklightMode":   "true",
		"HLC":             "true",
		"SmartIR":         "true",
		"AntiFlicker":     "true",
		"WhiteBalance":    "true",
		"NoiseReduceMode": "true",
		"ExposureMode":    "true",
		"NightOptions":    "false",
	}
}

func isapiPictureCaps(img *hik.ImageConfig) map[string]any {
	boolCap := func(b bool) string {
		if b {
			return "true"
		}
		return "false"
	}
	wb := "0"
	if img != nil && img.HasWhiteBalance {
		wb = "true"
	}
	return map[string]any{
		"colorMax":        100,
		"SetColor":        boolCap(img != nil && img.HasColor),
		"Sharpness":       boolCap(img != nil && img.HasSharpness),
		"Flip":            boolCap(img != nil && img.HasImageFlip),
		"Mirror":          boolCap(img != nil && img.HasImageFlip),
		"Rotate90":        "false",
		"DayNightColor":   boolCap(img != nil && img.HasIrcutFilter),
		"WDREnable":       boolCap(img != nil && img.HasWDR),
		"BacklightMode":   boolCap(img != nil && img.HasBLC),
		"HLC":             boolCap(img != nil && img.HasHLC),
		"SmartIR":         boolCap(img != nil && img.HasSmartIR),
		"AntiFlicker":     boolCap(img != nil && img.HasPowerLine),
		"WhiteBalance":    wb,
		"NoiseReduceMode": boolCap(img != nil && img.HasNoiseReduce),
		"ExposureMode":    boolCap(img != nil && img.HasExposure),
		"NightOptions":    "false",
	}
}

func videoEffectPictureCaps() map[string]any {
	return map[string]any{
		"colorMax":      255,
		"SetColor":      "true",
		"Flip":          "false",
		"Mirror":        "false",
		"Rotate90":      "false",
		"DayNightColor": "false",
		"WhiteBalance":  "0",
		"NightOptions":  "false",
	}
}

func isHikCCDNotSupported(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, hik8000.ErrUnsupported) {
		return true
	}
	var se *hik8000.StatusError
	if errors.As(err, &se) {
		return se.Status == 13 || se.Status == 6 || se.Status == 14
	}
	return false
}

func isISAPIImageUnsupported(err error) bool {
	if err == nil {
		return false
	}
	var httpErr *isapi.HTTPStatusError
	if errors.As(err, &httpErr) {
		switch httpErr.StatusCode {
		case 403, 404, 405, 501:
			return true
		}
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "notsupport") ||
		strings.Contains(msg, "invalidoperation") ||
		strings.Contains(msg, "statuscode=4")
}

func (h *hikCamera) setPicMode(mode int, isapiCaps map[string]any) {
	h.picMu.Lock()
	h.picMode = mode
	if isapiCaps != nil {
		h.picISAPICaps = isapiCaps
	}
	h.picMu.Unlock()
}

func (h *hikCamera) getPicMode() (int, map[string]any) {
	h.picMu.Lock()
	defer h.picMu.Unlock()
	if h.picISAPICaps == nil {
		return h.picMode, nil
	}
	cp := make(map[string]any, len(h.picISAPICaps))
	for k, v := range h.picISAPICaps {
		cp[k] = v
	}
	return h.picMode, cp
}

// GetPicture reads picture/color/ISP parameters with priority:
//  1. Port 8000/8443 binary CCDParamCfg (0x111096 / Ex 0x111098) — native 0..100 + full ISP options
//  2. ISAPI /ISAPI/Image/channels/{ch} (HTTP :80 or Port 8000 STDXMLConfig) — native 0..100 + ISP options
//  3. Legacy Port 8000 GetVideoEffect (0x30007) fallback — 0..255 color only
func (h *hikCamera) GetPicture(ctx context.Context, channel int) (map[string]any, map[string]any, error) {
	ch := h.resolveChannel1(channel)
	var ccdErr error

	// Priority 1: Port 8000 binary CCDParamCfg (works on all EZVIZ & Hikvision IPCs)
	if h.sdk != nil {
		cfg, err := h.sdk.GetCCDParamCfg(ctx, ch)
		if err == nil {
			h.setPicMode(hikPicModeCCD, nil)
			col, opts := ccdParamToMaps(cfg)
			return col, opts, nil
		}
		if ctx != nil && ctx.Err() != nil {
			return nil, nil, err
		}
		ccdErr = err
		if !isHikCCDNotSupported(err) {
			return nil, nil, err
		}
	}

	// Priority 2: ISAPI /ISAPI/Image/channels/{ch} (HTTP :80 or Port 8000 STDXML)
	if h.client != nil && (h.sdk == nil || h.supportsSTDXML(ctx)) {
		img, err := h.client.GetImageChannel(ctx, ch)
		if err == nil {
			h.setPicMode(hikPicModeISAPI, isapiPictureCaps(img))
			col, opts := isapiImageToMaps(img)
			return col, opts, nil
		}
		if ctx != nil && ctx.Err() != nil {
			return nil, nil, err
		}
		if h.sdk == nil {
			if isISAPIImageUnsupported(err) {
				return nil, nil, fmt.Errorf("hik: ISAPI image channel %d unsupported (%v): %w", ch, err, ErrUnsupported)
			}
			return nil, nil, err
		}
	}

	// Priority 3: Legacy Port 8000 GetVideoEffect (0x30007) fallback
	if h.sdk != nil {
		eff, err := h.sdk.GetVideoEffect(ctx, ch)
		if err == nil {
			h.setPicMode(hikPicModeVideoEffect, nil)
			return videoEffectToMap(eff), map[string]any{}, nil
		}
		if ccdErr != nil {
			return nil, nil, fmt.Errorf("hik8000: CCDParamCfg (%v) and VideoEffect (%w) failed", ccdErr, err)
		}
		return nil, nil, err
	}

	return nil, nil, fmt.Errorf("hik: picture settings unavailable: %w", ErrUnsupported)
}

// SetPicture performs a lossless read-modify-write update of picture/color/ISP
// settings using the same Priority 1 (CCDParamCfg) -> 2 (ISAPI Image) -> 3
// (legacy VideoEffect) order, then reads back live device state to verify.
func (h *hikCamera) SetPicture(ctx context.Context, channel int, colorChanges, optionsChanges map[string]any) (map[string]any, map[string]any, error) {
	ch := h.resolveChannel1(channel)
	var ccdErr error

	// Priority 1: Port 8000 binary CCDParamCfg lossless RMW
	if h.sdk != nil {
		cfg, err := h.sdk.GetCCDParamCfg(ctx, ch)
		if err == nil {
			h.setPicMode(hikPicModeCCD, nil)
			applyPictureChangesToCCD(cfg, colorChanges, optionsChanges)
			if err := h.sdk.SetCCDParamCfg(ctx, ch, cfg); err != nil {
				return nil, nil, err
			}
			after, rerr := h.sdk.GetCCDParamCfg(ctx, ch)
			if rerr != nil {
				col, opts := ccdParamToMaps(cfg)
				return col, opts, nil
			}
			col, opts := ccdParamToMaps(after)
			return col, opts, nil
		}
		if ctx != nil && ctx.Err() != nil {
			return nil, nil, err
		}
		ccdErr = err
		if !isHikCCDNotSupported(err) {
			return nil, nil, err
		}
	}

	// Priority 2: ISAPI /ISAPI/Image/channels/{ch} lossless XML RMW
	if h.client != nil && (h.sdk == nil || h.supportsSTDXML(ctx)) {
		cur, err := h.client.GetImageChannel(ctx, ch)
		if err == nil {
			h.setPicMode(hikPicModeISAPI, isapiPictureCaps(cur))
			upd := buildISAPIImageUpdate(cur, colorChanges, optionsChanges)
			if err := h.client.UpdateImageChannel(ctx, ch, upd); err != nil {
				return nil, nil, err
			}
			after, rerr := h.client.GetImageChannel(ctx, ch)
			if rerr != nil {
				col, opts := isapiImageToMaps(cur)
				return col, opts, nil
			}
			h.setPicMode(hikPicModeISAPI, isapiPictureCaps(after))
			col, opts := isapiImageToMaps(after)
			return col, opts, nil
		}
		if ctx != nil && ctx.Err() != nil {
			return nil, nil, err
		}
		if h.sdk == nil {
			if isISAPIImageUnsupported(err) {
				return nil, nil, fmt.Errorf("hik: ISAPI image channel %d unsupported (%v): %w", ch, err, ErrUnsupported)
			}
			return nil, nil, err
		}
	}

	// Priority 3: Legacy Port 8000 SetVideoEffect (0x30008) fallback
	if h.sdk != nil {
		eff, err := h.sdk.GetVideoEffect(ctx, ch)
		if err != nil {
			if ccdErr != nil {
				return nil, nil, fmt.Errorf("hik8000: CCDParamCfg (%v) and VideoEffect (%w) failed", ccdErr, err)
			}
			return nil, nil, err
		}
		h.setPicMode(hikPicModeVideoEffect, nil)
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

	return nil, nil, fmt.Errorf("hik: picture settings unavailable: %w", ErrUnsupported)
}

// GetPictureCaps returns real Hikvision/EZVIZ picture capability flags (including
// colorMax: 100 for CCDParamCfg/ISAPI, or colorMax: 255 on legacy VideoEffect).
func (h *hikCamera) GetPictureCaps(ctx context.Context, channel int) (map[string]any, error) {
	mode, cachedCaps := h.getPicMode()
	if mode == hikPicModeUnknown {
		if _, _, err := h.GetPicture(ctx, channel); err != nil {
			return nil, err
		}
		mode, cachedCaps = h.getPicMode()
	}
	switch mode {
	case hikPicModeCCD:
		return ccdPictureCaps(), nil
	case hikPicModeISAPI:
		if cachedCaps != nil {
			return cachedCaps, nil
		}
		return ccdPictureCaps(), nil
	case hikPicModeVideoEffect:
		return videoEffectPictureCaps(), nil
	default:
		return nil, fmt.Errorf("hik: picture caps unavailable: %w", ErrUnsupported)
	}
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

// applyOSD applies bulk-profile OSD text lines for one 0-based channel on
// Hikvision/EZVIZ, expanding "{name}" to the device's probed channel name
// (falling back to inventory name). Works on both ISAPI TextOverlay and pure-Go
// Port 8000/8443 binary PicCfg (ChanName + ShowChanName).
func (h *hikCamera) applyOSD(ctx context.Context, pc int, lines []string) StepResult {
	step := StepResult{Step: fmt.Sprintf("OSD K%d", pc+1)}
	camName := h.device.ChannelName
	if camName == "" {
		camName = h.device.Name
	}
	expanded := make([]string, len(lines))
	en := make([]bool, len(lines))
	for i, l := range lines {
		expanded[i] = strings.ReplaceAll(l, "{name}", camName)
		en[i] = strings.TrimSpace(expanded[i]) != ""
	}
	if len(expanded) == 0 {
		expanded = []string{""}
		en = []bool{false}
	}
	applied, err := h.SetOSDLines(ctx, pc, expanded, en)
	if err != nil {
		if errors.Is(err, hik.ErrOverlayUnsupported) && strings.TrimSpace(expanded[0]) != "" {
			if nerr := h.SetChannelName(ctx, pc, expanded[0]); nerr == nil {
				step.OK = true
				step.Detail = "firmware không có OSD nhiều dòng; đã ghi dòng 1 vào tên kênh"
				return step
			}
		}
		step.Err = err.Error()
		return step
	}
	if h.useBinary(ctx) {
		ch := h.resolveChannel1(pc)
		if after, rerr := h.sdk.GetPicCfg(ctx, ch); rerr == nil {
			wantOn := en[0]
			gotOn := after.ShowChanName != 0
			if gotOn != wantOn || (wantOn && len(expanded[0]) <= 32 && after.ChanName != expanded[0]) {
				step.Detail = fmt.Sprintf("OSD không đổi được (đọc lại: %q, hiện=%v)", after.ChanName, gotOn)
				return step
			}
		}
	}
	step.OK = true
	step.Detail = fmt.Sprintf("đã ghi %d dòng OSD", applied)
	return step
}
