package camera

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/seetong"
)

// Compile-time interface conformance checks for seetongCamera.
// Intentionally omits RecordScheduleManager, StorageWorkModeManager,
// ExceptionManager, and SecurityManager because TR38Y22/TR38Y51 firmware
// returns -1/unsupported for those subsystems.
var (
	_ Camera                 = (*seetongCamera)(nil)
	_ FPSSettings            = (*seetongCamera)(nil)
	_ DeviceIdentity         = (*seetongCamera)(nil)
	_ PictureSettings        = (*seetongCamera)(nil)
	_ NetworkSettings        = (*seetongCamera)(nil)
	_ Rebooter               = (*seetongCamera)(nil)
	_ AutoRebootConfig       = (*seetongCamera)(nil)
	_ DeviceTimeConfig       = (*seetongCamera)(nil)
	_ PTZControl             = (*seetongCamera)(nil)
	_ StorageManager         = (*seetongCamera)(nil)
	_ HikAudioManager        = (*seetongCamera)(nil)
	_ OSDConfigManager       = (*seetongCamera)(nil)
	_ PrivacyMaskManager     = (*seetongCamera)(nil)
	_ MotionManager          = (*seetongCamera)(nil)
	_ EzvizCloudManager      = (*seetongCamera)(nil)
	_ NetworkAdvancedManager = (*seetongCamera)(nil)
	_ ZoneDSTManager         = (*seetongCamera)(nil)
	_ CapabilitiesManager    = (*seetongCamera)(nil)
)

const (
	seetongCanonMotionRows = 18
	seetongCanonMotionCols = 22
)

// seetongCamera adapts *seetong.Client (pure-Go TCP 8091 binary-framed XML +
// RTSP 554 snapshot/live) to kspcam's vendor-agnostic Camera and capability
// interfaces.
type seetongCamera struct {
	mu      sync.Mutex
	client  *seetong.Client
	device  config.Device
	timeout time.Duration

	model     string
	mediaCaps *seetong.MediaCapability
}

func wrapSeetongErr(op string, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, ErrInvalidParam) || errors.Is(err, ErrUnsupported) || errors.Is(err, ErrAuthorityDenied) {
		return err
	}
	if errors.Is(err, seetong.ErrInvalidParam) {
		return fmt.Errorf("seetong %s: %w: %v", op, ErrInvalidParam, err)
	}
	if errors.Is(err, seetong.ErrUnsupported) {
		return fmt.Errorf("seetong %s: %w: %v", op, ErrUnsupported, err)
	}
	return fmt.Errorf("seetong %s: %w", op, err)
}

func (s *seetongCamera) Close() error {
	return s.client.Close()
}

func (s *seetongCamera) Model() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.model
}

func seetongExtractModel(v *seetong.VersionInfo) string {
	if v == nil {
		return ""
	}
	raw := strings.TrimSpace(v.DeviceIdentify)
	if raw == "" {
		raw = strings.TrimSpace(v.FileSystemIdentify)
	}
	if raw == "" {
		return ""
	}
	if idx := strings.IndexByte(raw, '-'); idx > 0 {
		return strings.TrimSpace(raw[:idx])
	}
	return raw
}

// seetongStreamDisplayCodec converts Seetong's native EncodeFormat ("H264",
// "H265", "H265+") into kspcam's canonical StreamInfo.Compression value
// ("H.264", "H.265") where H265+ is reflected in StreamInfo.SmartCodec=true.
func seetongStreamDisplayCodec(raw string) string {
	switch seetong.NormalizeCodec(raw) {
	case "H264":
		return "H.264"
	case "H265", "H265+":
		return "H.265"
	default:
		return strings.TrimSpace(raw)
	}
}

// seetongCapDisplayCodec preserves the "+" suffix for DeviceCapabilitiesInfo
// codec badges ("H.264", "H.265", "H.265+").
func seetongCapDisplayCodec(raw string) string {
	switch seetong.NormalizeCodec(raw) {
	case "H264":
		return "H.264"
	case "H265":
		return "H.265"
	case "H265+":
		return "H.265+"
	default:
		return strings.TrimSpace(raw)
	}
}

func seetong255To100(v int) int {
	v = clampIntRange(v, 0, 255)
	return clampIntRange(int(math.Round(float64(v)*100.0/255.0)), 0, 100)
}

func seetong100To255(v int) int {
	v = clampIntRange(v, 0, 100)
	return clampIntRange(int(math.Round(float64(v)*255.0/100.0)), 0, 255)
}

func seetongBoolStr(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

// ============================================================================
// Core Camera Interface
// ============================================================================

func (s *seetongCamera) Probe(ctx context.Context) ([]StreamInfo, error) {
	mc, err := s.client.GetMediaConfig(ctx)
	if err != nil {
		return nil, wrapSeetongErr("GetMediaConfig", err)
	}

	// Best-effort capability & version enrichment (cached on session).
	if mcap, cerr := s.client.GetMediaCapability(ctx); cerr == nil && mcap != nil {
		s.mu.Lock()
		s.mediaCaps = mcap
		s.mu.Unlock()
	}
	if ver, verr := s.client.GetVersionInfo(ctx); verr == nil && ver != nil {
		if model := seetongExtractModel(ver); model != "" {
			s.mu.Lock()
			s.model = model
			s.mu.Unlock()
		}
	}

	audioCodec := "G.711"
	audioEnable := false
	if mc.Audio != nil {
		audioEnable = mc.Audio.Enable
		if strings.TrimSpace(mc.Audio.EncodeType) != "" {
			audioCodec = strings.TrimSpace(mc.Audio.EncodeType)
		}
	}

	title := ""
	var osdLines []string
	if mc.OSD != nil && mc.OSD.Title.Title != "" {
		title = mc.OSD.Title.Title
		osdLines = []string{title}
	}

	out := make([]StreamInfo, 0, len(mc.Encode.Streams))
	for _, st := range mc.Encode.Streams {
		si := StreamInfo{
			Channel:     1,
			Stream:      st.Stream,
			Width:       st.Width,
			Height:      st.Height,
			FPS:         st.FrameRate,
			Compression: seetongStreamDisplayCodec(st.EncodeFormat),
			Profile:     mc.Encode.Advance.EncodeProfile,
			AudioCodec:  audioCodec,
			AudioEnable: audioEnable,
			SmartCodec:  st.SmartCodec,
			GOP:         st.GOP,
			BitrateKbps: st.BitRate,
			BitrateMode: st.BitRateControl,
		}
		if st.Stream == StreamMain {
			si.Name = title
			si.OSDLines = osdLines
		}
		out = append(out, si)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("seetong: GetMediaConfig returned no video streams")
	}
	return out, nil
}

func (s *seetongCamera) getStreamCaps(ctx context.Context, stream int) []seetong.ResolutionCap {
	s.mu.Lock()
	mcap := s.mediaCaps
	s.mu.Unlock()
	if mcap == nil {
		if fetched, err := s.client.GetMediaCapability(ctx); err == nil && fetched != nil {
			s.mu.Lock()
			s.mediaCaps = fetched
			s.mu.Unlock()
			mcap = fetched
		}
	}
	if mcap == nil {
		return nil
	}
	if stream != 0 {
		return mcap.Sub.Resolutions
	}
	return mcap.Main.Resolutions
}

func (s *seetongCamera) getEncodeStream(ctx context.Context, stream int) (seetong.VideoEncodeStream, error) {
	mc, err := s.client.GetMediaConfig(ctx)
	if err != nil {
		return seetong.VideoEncodeStream{}, err
	}
	st, ok := mc.Encode.StreamByIndex(stream)
	if !ok {
		return seetong.VideoEncodeStream{}, fmt.Errorf("seetong: stream %d not found", stream)
	}
	return st, nil
}

func (s *seetongCamera) GetFPSCapability(ctx context.Context, channel, stream, width, height int, codec string) (FPSCapability, error) {
	if stream < 0 || stream > 1 {
		stream = 0
	}
	cur, err := s.getEncodeStream(ctx, stream)
	if err != nil {
		return FPSCapability{}, wrapSeetongErr("GetFPSCapability", err)
	}
	w, h := width, height
	if w <= 0 || h <= 0 {
		w, h = cur.Width, cur.Height
	}
	mcap, capErr := s.client.GetMediaCapability(ctx)
	if capErr == nil && mcap != nil {
		s.mu.Lock()
		s.mediaCaps = mcap
		s.mu.Unlock()
		if maxFPS, ok := mcap.MaxFPSForResolution(stream, w, h); ok && maxFPS > 0 {
			resChanged := width > 0 && height > 0 && (width != cur.Width || height != cur.Height)
			if resChanged || maxFPS >= cur.FrameRate {
				return FPSCapability{
					CurrentFPS: cur.FrameRate,
					MaxFPS:     maxFPS,
					Source:     "capability",
				}, nil
			}
			return safeFPSCapability(cur.FrameRate, maxFPS, nil), nil
		}
	}
	return safeFPSCapability(cur.FrameRate, 0, capErr), nil
}

func (s *seetongCamera) Apply(ctx context.Context, profile Profile, emit func(StepResult)) []StepResult {
	var steps []StepResult
	add := func(step StepResult) {
		steps = append(steps, step)
		if emit != nil {
			emit(step)
		}
	}

	for _, ch := range profile.channelsList() {
		for _, st := range profile.streams() {
			streamName := fmt.Sprintf("K%d %s", ch+1, streamLabel(st))
			if st < 0 || st > 1 {
				add(StepResult{
					Step:   fmt.Sprintf("stream %s", streamName),
					OK:     true,
					Detail: "Seetong IPC chỉ hỗ trợ luồng chính (main) và luồng phụ 1 (sub1), bỏ qua",
				})
				continue
			}

			if profile.SetCodec {
				add(s.applyCodec(ctx, st, streamName, profile.Codec, profile.CodecProfile))
			}
			if profile.SetResolution {
				add(s.applyResolution(ctx, st, streamName, profile.Width, profile.Height))
			}
			if profile.SetFPS {
				add(s.applyFPS(ctx, st, streamName, profile.FPS))
			}
			if profile.SetGOP {
				add(s.applyGOP(ctx, st, streamName, profile.GOP))
			}
			if profile.SetBitrate {
				add(s.applyBitrate(ctx, st, streamName, profile.Bitrate, profile.BitrateMode))
			}
			if profile.SetAudioAAC {
				add(StepResult{
					Step:   fmt.Sprintf("audio %s", streamName),
					OK:     true,
					Detail: "phần cứng Seetong chỉ hỗ trợ G.711 8kHz (giữ nguyên, Shinobi dùng acodec=no)",
				})
			}
			if profile.SetSmartCodec {
				step := s.applySmartCodec(ctx, st, profile.SmartCodec)
				step.Step = fmt.Sprintf("smart codec %s", streamName)
				add(step)
			}
		}

		if profile.SetOSD {
			add(s.applyOSD(ctx, ch, profile.OSDLines))
		}
	}
	return steps
}

func (s *seetongCamera) applyCodec(ctx context.Context, stream int, streamName, codec, prof string) StepResult {
	step := StepResult{Step: fmt.Sprintf("codec %s", streamName)}
	wantNorm := seetong.NormalizeCodec(codec)
	if wantNorm != "H264" && wantNorm != "H265" && wantNorm != "H265+" {
		step.Err = fmt.Sprintf("Seetong không hỗ trợ codec %q (chỉ hỗ trợ H.264 / H.265 / H.265+)", codec)
		return step
	}
	before, err := s.getEncodeStream(ctx, stream)
	wantDisp := seetongStreamDisplayCodec(wantNorm)
	if err == nil && strings.EqualFold(seetongStreamDisplayCodec(before.EncodeFormat), wantDisp) &&
		(wantNorm != "H265+" || before.SmartCodec) && prof == "" {
		step.OK = true
		step.Detail = fmt.Sprintf("đã ở %s từ trước, bỏ qua", wantDisp)
		return step
	}
	upd := seetong.VideoEncodeUpdate{EncodeFormat: &wantNorm}
	if prof != "" {
		p := strings.TrimSpace(prof)
		upd.EncodeProfile = &p
	}
	if _, err := s.client.SetVideoEncode(ctx, stream, upd); err != nil {
		step.Err = err.Error()
		return step
	}
	after, err := s.getEncodeStream(ctx, stream)
	if err != nil {
		step.Err = fmt.Sprintf("đã ghi nhưng đọc lại lỗi: %v", err)
		return step
	}
	if !strings.EqualFold(seetongStreamDisplayCodec(after.EncodeFormat), wantDisp) {
		step.Err = fmt.Sprintf("camera không đổi sang %s (đọc lại: %s)", wantDisp, seetongStreamDisplayCodec(after.EncodeFormat))
		return step
	}
	step.OK = true
	step.Detail = fmt.Sprintf("%s → %s", seetongStreamDisplayCodec(before.EncodeFormat), seetongStreamDisplayCodec(after.EncodeFormat))
	return step
}

func (s *seetongCamera) applyResolution(ctx context.Context, stream int, streamName string, w, h int) StepResult {
	step := StepResult{Step: fmt.Sprintf("độ phân giải %s", streamName)}
	if w <= 0 || h <= 0 {
		step.Err = fmt.Sprintf("độ phân giải không hợp lệ %dx%d", w, h)
		return step
	}
	before, err := s.getEncodeStream(ctx, stream)
	if err == nil && before.Width == w && before.Height == h {
		step.OK = true
		step.Detail = fmt.Sprintf("đã ở %dx%d từ trước, bỏ qua", w, h)
		return step
	}
	resName := seetong.FormatResolution(w, h, s.getStreamCaps(ctx, stream))
	if _, err := s.client.SetVideoEncode(ctx, stream, seetong.VideoEncodeUpdate{Resolution: &resName}); err != nil {
		step.Err = err.Error()
		return step
	}
	after, err := s.getEncodeStream(ctx, stream)
	if err != nil {
		step.Err = fmt.Sprintf("đã ghi nhưng đọc lại lỗi: %v", err)
		return step
	}
	if after.Width != w || after.Height != h {
		step.Err = fmt.Sprintf("camera không đổi sang %dx%d (đọc lại: %dx%d)", w, h, after.Width, after.Height)
		return step
	}
	step.OK = true
	step.Detail = fmt.Sprintf("%dx%d → %dx%d (%s)", before.Width, before.Height, after.Width, after.Height, after.Resolution)
	return step
}

func (s *seetongCamera) applyFPS(ctx context.Context, stream int, streamName string, requested int) StepResult {
	step := StepResult{Step: fmt.Sprintf("FPS %s", streamName)}
	if requested <= 0 {
		step.Err = "FPS phải lớn hơn 0"
		return step
	}
	before, err := s.getEncodeStream(ctx, stream)
	if err != nil {
		step.Err = err.Error()
		return step
	}
	capInfo, _ := s.GetFPSCapability(ctx, 0, stream, before.Width, before.Height, seetongStreamDisplayCodec(before.EncodeFormat))
	target := requested
	if capInfo.MaxFPS > 0 && target > capInfo.MaxFPS {
		target = capInfo.MaxFPS
	}
	if before.FrameRate == target {
		step.OK = true
		step.Detail = fmt.Sprintf("đã ở %d fps từ trước, bỏ qua (max %d)", target, capInfo.MaxFPS)
		return step
	}
	if _, err := s.client.SetVideoEncode(ctx, stream, seetong.VideoEncodeUpdate{FrameRate: &target}); err != nil {
		step.Err = err.Error()
		return step
	}
	after, err := s.getEncodeStream(ctx, stream)
	if err != nil {
		step.Err = fmt.Sprintf("đã ghi nhưng đọc lại lỗi: %v", err)
		return step
	}
	if after.FrameRate != target && after.FrameRate == before.FrameRate {
		step.Err = fmt.Sprintf("camera không đổi FPS (vẫn %d fps)", after.FrameRate)
		return step
	}
	step.OK = true
	step.Detail = fmt.Sprintf("%d → %d fps", before.FrameRate, after.FrameRate)
	return step
}

func (s *seetongCamera) applyGOP(ctx context.Context, stream int, streamName string, gop int) StepResult {
	step := StepResult{Step: fmt.Sprintf("GOP %s", streamName)}
	if gop <= 0 {
		step.Err = "GOP phải lớn hơn 0"
		return step
	}
	before, err := s.getEncodeStream(ctx, stream)
	if err == nil && before.GOP == gop {
		step.OK = true
		step.Detail = fmt.Sprintf("đã ở GOP %d từ trước, bỏ qua", gop)
		return step
	}
	if _, err := s.client.SetVideoEncode(ctx, stream, seetong.VideoEncodeUpdate{GOP: &gop}); err != nil {
		step.Err = err.Error()
		return step
	}
	after, err := s.getEncodeStream(ctx, stream)
	if err != nil {
		step.Err = fmt.Sprintf("đã ghi nhưng đọc lại lỗi: %v", err)
		return step
	}
	step.OK = true
	step.Detail = fmt.Sprintf("GOP %d → %d", before.GOP, after.GOP)
	return step
}

func (s *seetongCamera) applyBitrate(ctx context.Context, stream int, streamName string, kbps int, mode string) StepResult {
	step := StepResult{Step: fmt.Sprintf("bitrate %s", streamName)}
	if kbps <= 0 {
		step.Err = "bitrate phải lớn hơn 0"
		return step
	}
	before, err := s.getEncodeStream(ctx, stream)
	if err == nil && before.BitRate == kbps && (mode == "" || strings.EqualFold(before.BitRateControl, mode)) {
		step.OK = true
		step.Detail = fmt.Sprintf("đã ở %d Kbps (%s) từ trước, bỏ qua", kbps, before.BitRateControl)
		return step
	}
	upd := seetong.VideoEncodeUpdate{BitRate: &kbps}
	if strings.TrimSpace(mode) != "" {
		m := strings.ToUpper(strings.TrimSpace(mode))
		upd.BitRateControl = &m
	}
	if _, err := s.client.SetVideoEncode(ctx, stream, upd); err != nil {
		step.Err = err.Error()
		return step
	}
	after, err := s.getEncodeStream(ctx, stream)
	if err != nil {
		step.Err = fmt.Sprintf("đã ghi nhưng đọc lại lỗi: %v", err)
		return step
	}
	step.OK = true
	step.Detail = fmt.Sprintf("%d → %d Kbps (%s)", before.BitRate, after.BitRate, after.BitRateControl)
	return step
}

func (s *seetongCamera) applySmartCodec(ctx context.Context, stream int, enable bool) StepResult {
	step := StepResult{Step: "smart codec"}
	before, err := s.getEncodeStream(ctx, stream)
	if err == nil && before.SmartCodec == enable {
		step.OK = true
		step.Detail = fmt.Sprintf("SmartCodec đã %s từ trước, bỏ qua", onOff(enable))
		return step
	}
	upd := seetong.VideoEncodeUpdate{SmartCodec: &enable}
	if enable && err == nil && before.EncodeFormat == "H264" {
		// Seetong SmartCodec (H265+) requires H.265 base format.
		h265p := "H265+"
		upd.EncodeFormat = &h265p
	}
	if _, err := s.client.SetVideoEncode(ctx, stream, upd); err != nil {
		step.Err = err.Error()
		return step
	}
	after, err := s.getEncodeStream(ctx, stream)
	if err != nil {
		step.Err = fmt.Sprintf("đã ghi nhưng đọc lại lỗi: %v", err)
		return step
	}
	step.OK = true
	step.Detail = fmt.Sprintf("SmartCodec %s → %s (%s)", onOff(before.SmartCodec), onOff(after.SmartCodec), seetongCapDisplayCodec(after.EncodeFormat))
	return step
}

func (s *seetongCamera) applyOSD(ctx context.Context, ch int, lines []string) StepResult {
	step := StepResult{Step: fmt.Sprintf("OSD K%d", ch+1)}
	camName := s.device.ChannelName
	if camName == "" {
		camName = s.device.Name
	}
	var nonEmpty []string
	for _, l := range lines {
		expanded := strings.TrimSpace(strings.ReplaceAll(l, "{name}", camName))
		if expanded != "" {
			nonEmpty = append(nonEmpty, expanded)
		}
	}
	title := strings.Join(nonEmpty, " ")
	en := title != ""
	if _, err := s.client.SetOSD(ctx, seetong.OSDUpdate{
		Title:       &title,
		TitleEnable: &en,
	}); err != nil {
		step.Err = err.Error()
		return step
	}
	after, err := s.client.GetOSD(ctx)
	if err != nil {
		step.Err = fmt.Sprintf("đã ghi nhưng đọc lại lỗi: %v", err)
		return step
	}
	step.OK = true
	step.Detail = fmt.Sprintf("OSD %q OK", after.Title.Title)
	return step
}

func (s *seetongCamera) ChangePassword(ctx context.Context, newUser, newPass string) error {
	targetUser := strings.TrimSpace(newUser)
	if targetUser == "" {
		targetUser = s.client.Username()
	}
	if targetUser == "" {
		targetUser = "admin"
	}
	return wrapSeetongErr("ChangePassword", s.client.ChangePassword(ctx, targetUser, newPass))
}

func (s *seetongCamera) Snapshot(ctx context.Context, channel, stream int) ([]byte, error) {
	return s.client.Snapshot(ctx, channel, stream)
}

func (s *seetongCamera) ChannelInfo(ctx context.Context, channel int) (string, []string, []bool, bool, error) {
	osd, err := s.client.GetOSD(ctx)
	if err != nil {
		return "", nil, nil, false, wrapSeetongErr("GetOSD", err)
	}
	return osd.Title.Title, []string{osd.Title.Title}, []bool{osd.Title.Enable}, true, nil
}

func (s *seetongCamera) SetChannelName(ctx context.Context, channel int, name string) error {
	title := name
	_, err := s.client.SetOSD(ctx, seetong.OSDUpdate{Title: &title})
	return wrapSeetongErr("SetChannelName", err)
}

func (s *seetongCamera) SetOSDLines(ctx context.Context, channel int, lines []string, enabled []bool) (int, error) {
	if len(lines) == 0 {
		return 0, nil
	}
	title := lines[0]
	on := strings.TrimSpace(title) != ""
	if len(enabled) > 0 {
		on = enabled[0]
	}
	if _, err := s.client.SetOSD(ctx, seetong.OSDUpdate{
		Title:       &title,
		TitleEnable: &on,
	}); err != nil {
		return 0, wrapSeetongErr("SetOSDLines", err)
	}
	return 1, nil
}

func (s *seetongCamera) GetSerialNumber(ctx context.Context) (string, error) {
	sn, err := s.client.GetSerialNumber(ctx)
	return sn, wrapSeetongErr("GetSerialNumber", err)
}

// ============================================================================
// PictureSettings (0..255 <-> 0..100 + Flip/Mirror/DayNight/WDR/BLC/LDC/DNR)
// ============================================================================

func seetongDayNightToCode(dayNight, ircutMode string) int {
	v := strings.ToUpper(strings.TrimSpace(dayNight))
	if v == "" {
		v = strings.ToUpper(strings.TrimSpace(ircutMode))
	}
	switch v {
	case "DAY", "COLOR", "0":
		return 0
	case "NIGHT", "BW", "BLACKWHITE", "2":
		return 2
	default:
		return 1 // AUTO
	}
}

func seetongCodeToDayNight(v any) (string, bool) {
	if str, ok := v.(string); ok {
		switch strings.ToUpper(strings.TrimSpace(str)) {
		case "DAY", "COLOR", "FULLCOLOR", "0":
			return "DAY", true
		case "AUTO", "1":
			return "AUTO", true
		case "NIGHT", "BW", "B&W", "BLACKWHITE", "2":
			return "NIGHT", true
		}
	}
	if n, ok := toIntClamped(v, 0, 2); ok {
		switch n {
		case 0:
			return "DAY", true
		case 2:
			return "NIGHT", true
		default:
			return "AUTO", true
		}
	}
	return "", false
}

func seetongBackLightToCode(raw string) int {
	up := strings.ToUpper(strings.TrimSpace(raw))
	switch up {
	case "", "0", "OFF", "CLOSE", "FALSE":
		return 0
	case "1", "ON", "OPEN", "UP", "TRUE":
		return 1
	case "2", "DOWN":
		return 2
	case "3", "LEFT":
		return 3
	case "4", "RIGHT":
		return 4
	case "5", "CENTER", "AUTO":
		return 5
	default:
		if n, err := strconv.Atoi(up); err == nil {
			return clampIntRange(n, 0, 6)
		}
		return 0
	}
}

func seetongTVSystemToAntiFlicker(tv string) int {
	if strings.Contains(strings.ToLower(tv), "60") {
		return 1
	}
	return 0
}

func seetongWBToCode(wb string) int {
	switch strings.ToUpper(strings.TrimSpace(wb)) {
	case "MANUAL", "MWB", "0":
		return 0
	case "OUTDOOR", "4":
		return 4
	case "INDOOR", "5":
		return 5
	case "FLUORESCENT", "6":
		return 6
	case "INCANDESCENT", "14":
		return 14
	default:
		return 13 // AUTO
	}
}

func seetongCodeToWB(v any) (string, bool) {
	if str, ok := v.(string); ok {
		up := strings.ToUpper(strings.TrimSpace(str))
		switch up {
		case "AUTO", "AWB", "AWB1", "13", "1":
			return "AUTO", true
		case "MANUAL", "MWB", "0":
			return "MANUAL", true
		case "OUTDOOR", "4":
			return "OUTDOOR", true
		case "INDOOR", "5":
			return "INDOOR", true
		case "FLUORESCENT", "6":
			return "FLUORESCENT", true
		case "INCANDESCENT", "14":
			return "INCANDESCENT", true
		}
	}
	if n, ok := toIntClamped(v, 0, 16); ok {
		switch n {
		case 0:
			return "MANUAL", true
		case 4:
			return "OUTDOOR", true
		case 5:
			return "INDOOR", true
		case 6:
			return "FLUORESCENT", true
		case 14:
			return "INCANDESCENT", true
		default:
			return "AUTO", true
		}
	}
	return "", false
}

func seetongPictureToMaps(pic *seetong.PictureConfig, wdrMode int) (color, options map[string]any) {
	color = map[string]any{
		"Brightness": seetong255To100(pic.Brightness),
		"Contrast":   seetong255To100(pic.Contrast),
		"Saturation": seetong255To100(pic.Saturation),
		"Sharpness":  seetong255To100(pic.Sharpness),
	}
	nrMode := 0
	nrLevel := pic.TNF
	if pic.SNF > nrLevel {
		nrLevel = pic.SNF
	}
	if nrLevel > 0 {
		nrMode = 1
	}
	options = map[string]any{
		"Flip":                pic.VFlip,
		"Mirror":              pic.HFlip,
		"Rotation":            pic.Rotation,
		"DayNightColor":       seetongDayNightToCode(pic.DayNight, pic.IrcutMode),
		"DayNightFilterTime":  pic.IrcutDelayValue,
		"DayNightSensitivity": pic.IrcutSensitivity,
		"WDREnable":           clampIntRange(wdrMode, 0, 2),
		"BacklightMode":       seetongBackLightToCode(pic.BackLight),
		"SmartIR":             pic.PreventOverexposure,
		"AntiFlicker":         seetongTVSystemToAntiFlicker(pic.TVSystem),
		"WhiteBalance":        seetongWBToCode(pic.WhiteBalance),
		"NoiseReduceMode":     nrMode,
		"NoiseReduceLevel":    clampIntRange(nrLevel, 0, 100),
		"TNF":                 pic.TNF,
		"SNF":                 pic.SNF,
		"LDC":                 pic.LDC,
	}
	if pic.LightBoardMode != "" {
		options["LightBoardMode"] = pic.LightBoardMode
		options["LightBoardBrigh"] = pic.LightBoardBrigh
	}
	return color, options
}

func (s *seetongCamera) GetPicture(ctx context.Context, channel int) (map[string]any, map[string]any, error) {
	mc, err := s.client.GetMediaConfig(ctx)
	if err != nil {
		return nil, nil, wrapSeetongErr("GetPicture", err)
	}
	pic := mc.Picture
	if pic == nil {
		pic, err = s.client.GetPicture(ctx)
		if err != nil {
			return nil, nil, wrapSeetongErr("GetPicture", err)
		}
	}
	col, opts := seetongPictureToMaps(pic, mc.Encode.Advance.WDRMode)
	return col, opts, nil
}

func (s *seetongCamera) SetPicture(ctx context.Context, channel int, colorChanges, optionsChanges map[string]any) (map[string]any, map[string]any, error) {
	var upd seetong.PictureUpdate
	picDirty := false

	if colorChanges != nil {
		if v, ok := colorChanges["Brightness"]; ok {
			if n, valid := toIntClamped(v, 0, 100); valid {
				val := seetong100To255(n)
				upd.Brightness = &val
				picDirty = true
			}
		}
		if v, ok := colorChanges["Contrast"]; ok {
			if n, valid := toIntClamped(v, 0, 100); valid {
				val := seetong100To255(n)
				upd.Contrast = &val
				picDirty = true
			}
		}
		if v, ok := colorChanges["Saturation"]; ok {
			if n, valid := toIntClamped(v, 0, 100); valid {
				val := seetong100To255(n)
				upd.Saturation = &val
				picDirty = true
			}
		}
		if v, ok := colorChanges["Sharpness"]; ok {
			if n, valid := toIntClamped(v, 0, 100); valid {
				val := seetong100To255(n)
				upd.Sharpness = &val
				picDirty = true
			}
		}
	}

	var wdrPtr *int
	if optionsChanges != nil {
		if v, ok := optionsChanges["Flip"]; ok {
			if b, valid := toBoolValue(v); valid {
				upd.VFlip = &b
				picDirty = true
			}
		}
		if v, ok := optionsChanges["VFlip"]; ok {
			if b, valid := toBoolValue(v); valid {
				upd.VFlip = &b
				picDirty = true
			}
		}
		if v, ok := optionsChanges["Mirror"]; ok {
			if b, valid := toBoolValue(v); valid {
				upd.HFlip = &b
				picDirty = true
			}
		}
		if v, ok := optionsChanges["HFlip"]; ok {
			if b, valid := toBoolValue(v); valid {
				upd.HFlip = &b
				picDirty = true
			}
		}
		if v, ok := optionsChanges["Rotation"]; ok {
			if n, valid := toIntClamped(v, 0, 270); valid {
				upd.Rotation = &n
				picDirty = true
			}
		}
		if v, ok := optionsChanges["DayNightColor"]; ok {
			if dn, valid := seetongCodeToDayNight(v); valid {
				upd.DayNight = &dn
				upd.IrcutMode = &dn
				picDirty = true
			}
		} else if v, ok := optionsChanges["DayNight"]; ok {
			if dn, valid := seetongCodeToDayNight(v); valid {
				upd.DayNight = &dn
				picDirty = true
			}
		}
		if v, ok := optionsChanges["IrcutMode"]; ok {
			if str, isStr := v.(string); isStr && strings.TrimSpace(str) != "" {
				sVal := strings.TrimSpace(str)
				upd.IrcutMode = &sVal
				picDirty = true
			}
		}
		if v, ok := optionsChanges["DayNightFilterTime"]; ok {
			if n, valid := toIntClamped(v, 0, 120); valid {
				upd.IrcutDelayValue = &n
				picDirty = true
			}
		}
		if v, ok := optionsChanges["DayNightSensitivity"]; ok {
			if n, valid := toIntClamped(v, 0, 7); valid {
				upd.IrcutSensitivity = &n
				picDirty = true
			}
		}
		if v, ok := optionsChanges["BacklightMode"]; ok {
			if code, valid := parseBacklightModeCode(v); valid {
				blc := strconv.Itoa(int(code))
				upd.BackLight = &blc
				picDirty = true
			}
		} else if v, ok := optionsChanges["BackLight"]; ok {
			blc := strings.TrimSpace(fmt.Sprint(v))
			upd.BackLight = &blc
			picDirty = true
		}
		if v, ok := optionsChanges["SmartIR"]; ok {
			if b, valid := toBoolValue(v); valid {
				upd.PreventOverexposure = &b
				picDirty = true
			}
		} else if v, ok := optionsChanges["PreventOverexposure"]; ok {
			if b, valid := toBoolValue(v); valid {
				upd.PreventOverexposure = &b
				picDirty = true
			}
		}
		if v, ok := optionsChanges["AntiFlicker"]; ok {
			if code, valid := parseAntiFlickerCode(v); valid {
				tv := "50Hz"
				if code == 1 {
					tv = "60Hz"
				}
				upd.TVSystem = &tv
				picDirty = true
			}
		} else if v, ok := optionsChanges["TVSystem"]; ok {
			if str, isStr := v.(string); isStr && strings.TrimSpace(str) != "" {
				sVal := strings.TrimSpace(str)
				upd.TVSystem = &sVal
				picDirty = true
			}
		}
		if v, ok := optionsChanges["WhiteBalance"]; ok {
			if wb, valid := seetongCodeToWB(v); valid {
				upd.WhiteBalance = &wb
				picDirty = true
			}
		}
		if v, ok := optionsChanges["NoiseReduceMode"]; ok {
			if code, valid := parseNoiseReduceModeCode(v); valid {
				if code == 0 {
					zero := 0
					upd.TNF = &zero
					upd.SNF = &zero
					picDirty = true
				} else if _, hasLevel := optionsChanges["NoiseReduceLevel"]; !hasLevel {
					def := 50
					upd.TNF = &def
					upd.SNF = &def
					picDirty = true
				}
			}
		}
		if v, ok := optionsChanges["NoiseReduceLevel"]; ok {
			if n, valid := toIntClamped(v, 0, 100); valid {
				tnf, snf := n, n
				upd.TNF = &tnf
				upd.SNF = &snf
				picDirty = true
			}
		}
		if v, ok := optionsChanges["TNF"]; ok {
			if n, valid := toIntClamped(v, 0, 100); valid {
				upd.TNF = &n
				picDirty = true
			}
		}
		if v, ok := optionsChanges["SNF"]; ok {
			if n, valid := toIntClamped(v, 0, 100); valid {
				upd.SNF = &n
				picDirty = true
			}
		}
		if v, ok := optionsChanges["LDC"]; ok {
			if n, valid := toIntClamped(v, 0, 100); valid {
				upd.LDC = &n
				picDirty = true
			}
		}
		if v, ok := optionsChanges["LightBoardMode"]; ok {
			if str, isStr := v.(string); isStr && strings.TrimSpace(str) != "" {
				sVal := strings.TrimSpace(str)
				upd.LightBoardMode = &sVal
				picDirty = true
			}
		}
		if v, ok := optionsChanges["LightBoardBrigh"]; ok {
			if n, valid := toIntClamped(v, 0, 255); valid {
				upd.LightBoardBrigh = &n
				picDirty = true
			}
		}
		if v, ok := optionsChanges["WDREnable"]; ok {
			if code, valid := parseWDREnableCode(v); valid {
				w := int(code)
				wdrPtr = &w
			}
		} else if v, ok := optionsChanges["WDRMode"]; ok {
			if n, valid := toIntClamped(v, 0, 2); valid {
				wdrPtr = &n
			}
		}
	}

	if picDirty {
		if _, err := s.client.SetPicture(ctx, upd); err != nil {
			return nil, nil, wrapSeetongErr("SetPicture", err)
		}
	}
	if wdrPtr != nil {
		if _, err := s.client.SetVideoEncode(ctx, 0, seetong.VideoEncodeUpdate{WDRMode: wdrPtr}); err != nil {
			return nil, nil, wrapSeetongErr("SetPicture(WDRMode)", err)
		}
	}
	return s.GetPicture(ctx, channel)
}

func (s *seetongCamera) GetPictureCaps(ctx context.Context, channel int) (map[string]any, error) {
	caps, err := s.client.GetPictureCaps(ctx)
	if err != nil {
		return nil, wrapSeetongErr("GetPictureCaps", err)
	}
	return map[string]any{
		"colorMax":        100,
		"SetColor":        "true",
		"Sharpness":       "true",
		"Flip":            seetongBoolStr(caps.HasFlip),
		"Mirror":          seetongBoolStr(caps.HasFlip),
		"Rotate90":        seetongBoolStr(caps.HasRotation),
		"DayNightColor":   seetongBoolStr(caps.HasIRCut || true),
		"WDREnable":       seetongBoolStr(caps.HasWDR),
		"BacklightMode":   "true",
		"HLC":             "false",
		"SmartIR":         seetongBoolStr(caps.HasOverexposureCtrl),
		"AntiFlicker":     "true",
		"WhiteBalance":    "true",
		"NoiseReduceMode": seetongBoolStr(caps.HasNoiseFilter),
		"LDC":             seetongBoolStr(caps.HasLDC),
		"ExposureMode":    seetongBoolStr(caps.HasAdvancedMedia),
		"Defog":           seetongBoolStr(caps.HasDefog),
		"Starlight":       seetongBoolStr(caps.HasStarlight),
		"DoubleLight":     seetongBoolStr(caps.HasDoubleLight),
		"NightOptions":    "false",
	}, nil
}

// ============================================================================
// NetworkSettings (LAN IP/DHCP via GET 305 / SET 325)
// ============================================================================

func (s *seetongCamera) GetNetworkConfig(ctx context.Context) (dahua.NetworkConfig, error) {
	lan, err := s.client.GetNetworkConfig(ctx)
	if err != nil {
		return dahua.NetworkConfig{}, wrapSeetongErr("GetNetworkConfig", err)
	}
	dns := make([]string, 0, 2)
	if lan.DNS1 != "" {
		dns = append(dns, lan.DNS1)
	}
	if lan.DNS2 != "" {
		dns = append(dns, lan.DNS2)
	}
	return dahua.NetworkConfig{
		DefaultInterface: "eth0",
		Interfaces: map[string]map[string]any{
			"eth0": {
				"DhcpEnable":      lan.DHCP,
				"IPAddress":       lan.IPAddress,
				"SubnetMask":      lan.Netmask,
				"DefaultGateway":  lan.Gateway,
				"DnsServers":      dns,
				"MTU":             lan.MTU,
				"PhysicalAddress": lan.MacAddress,
			},
		},
	}, nil
}

func (s *seetongCamera) SetStaticIP(ctx context.Context, iface string, dhcpEnable bool, ip, mask, gateway string, dns []string) error {
	upd := seetong.LANUpdate{
		DHCP: &dhcpEnable,
	}
	if !dhcpEnable {
		ipTrim := strings.TrimSpace(ip)
		maskTrim := strings.TrimSpace(mask)
		upd.IPAddress = &ipTrim
		upd.Netmask = &maskTrim
		if gw := strings.TrimSpace(gateway); gw != "" {
			upd.Gateway = &gw
		}
		if len(dns) >= 1 && strings.TrimSpace(dns[0]) != "" {
			d1 := strings.TrimSpace(dns[0])
			upd.DNS1 = &d1
		}
		if len(dns) >= 2 && strings.TrimSpace(dns[1]) != "" {
			d2 := strings.TrimSpace(dns[1])
			upd.DNS2 = &d2
		}
	}
	_, err := s.client.SetLANConfig(ctx, upd)
	return wrapSeetongErr("SetStaticIP", err)
}

func (s *seetongCamera) GetWiFiConfig(ctx context.Context) (map[string]map[string]any, error) {
	return map[string]map[string]any{}, nil
}

func (s *seetongCamera) SetWiFiConfig(ctx context.Context, iface, ssid, password, encryption string) error {
	return fmt.Errorf("seetong: Wi-Fi config unsupported on wired IPC: %w", ErrUnsupported)
}

func (s *seetongCamera) ScanWiFi(ctx context.Context) ([]dahua.WiFiAP, error) {
	return []dahua.WiFiAP{}, nil
}

// ============================================================================
// Rebooter & AutoRebootConfig (CTRL 1007, GET 206 / SET 228)
// ============================================================================

func (s *seetongCamera) Reboot(ctx context.Context) error {
	return wrapSeetongErr("Reboot", s.client.Reboot(ctx))
}

func (s *seetongCamera) GetAutoReboot(ctx context.Context) (dahua.AutoReboot, error) {
	m, err := s.client.GetMaintain(ctx)
	if err != nil {
		return dahua.AutoReboot{}, wrapSeetongErr("GetMaintain", err)
	}
	day := m.Day
	if day == 7 {
		day = dahua.AutoRebootEveryday
	}
	hour, minute := 0, 0
	if parts := strings.Split(strings.TrimSpace(m.Time), ":"); len(parts) >= 2 {
		if h, errH := strconv.Atoi(strings.TrimSpace(parts[0])); errH == nil && h >= 0 && h <= 23 {
			hour = h
		}
		if min, errM := strconv.Atoi(strings.TrimSpace(parts[1])); errM == nil && min >= 0 && min <= 59 {
			minute = min
		}
	}
	return dahua.AutoReboot{
		Enable: m.Enable,
		Day:    day,
		Hour:   hour,
		Minute: minute,
	}, nil
}

func (s *seetongCamera) SetAutoReboot(ctx context.Context, ar dahua.AutoReboot) error {
	if ar.Day < 0 || ar.Day > 7 {
		return fmt.Errorf("seetong: invalid auto-reboot day %d (want 0..7): %w", ar.Day, ErrInvalidParam)
	}
	if ar.Hour < 0 || ar.Hour > 23 {
		return fmt.Errorf("seetong: invalid auto-reboot hour %d (want 0..23): %w", ar.Hour, ErrInvalidParam)
	}
	if ar.Minute < 0 || ar.Minute > 59 {
		return fmt.Errorf("seetong: invalid auto-reboot minute %d (want 0..59): %w", ar.Minute, ErrInvalidParam)
	}
	seetongDay := ar.Day
	if seetongDay == dahua.AutoRebootEveryday {
		seetongDay = 7 // Seetong: 7 = daily
	}
	_, err := s.client.SetMaintain(ctx, seetong.MaintainConfig{
		Enable: ar.Enable,
		Day:    seetongDay,
		Time:   fmt.Sprintf("%02d:%02d:00", ar.Hour, ar.Minute),
	})
	return wrapSeetongErr("SetMaintain", err)
}

// ============================================================================
// DeviceTimeConfig & ZoneDSTManager (GET 202 / SET 222 / CTRL 1005 / 1048)
// ============================================================================

func formatSeetongUTCOffset(offsetMin int) string {
	sign := "+"
	absMin := offsetMin
	if absMin < 0 {
		sign = "-"
		absMin = -absMin
	}
	return fmt.Sprintf("UTC%s%02d:%02d", sign, absMin/60, absMin%60)
}

func parseSeetongUTCOffsetDesc(desc string) (int, bool) {
	s := strings.ToUpper(strings.TrimSpace(desc))
	s = strings.TrimPrefix(s, "UTC")
	s = strings.TrimPrefix(s, "GMT")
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
	if hStr, mStr, ok := strings.Cut(s, ":"); ok {
		h, errH := strconv.Atoi(strings.TrimSpace(hStr))
		m, errM := strconv.Atoi(strings.TrimSpace(mStr))
		if errH == nil && errM == nil && h >= 0 && h <= 14 && m >= 0 && m <= 59 {
			return sign * (h*60 + m), true
		}
		return 0, false
	}
	if h, err := strconv.Atoi(s); err == nil && h >= 0 && h <= 14 {
		return sign * h * 60, true
	}
	return 0, false
}

func (s *seetongCamera) GetTimeConfig(ctx context.Context) (dahua.TimeConfig, error) {
	tc, err := s.client.GetTimeConfig(ctx)
	if err != nil {
		return dahua.TimeConfig{}, wrapSeetongErr("GetTimeConfig", err)
	}
	updateMin := 0
	if tc.NTPRefreshInterval > 0 {
		updateMin = tc.NTPRefreshInterval / 60
		if updateMin == 0 {
			updateMin = 1
		}
	}
	return dahua.TimeConfig{
		CurrentTime:  tc.Time,
		NTPEnable:    strings.EqualFold(tc.TimeMode, "NTP"),
		NTPAddress:   tc.NTPServer,
		NTPPort:      tc.NTPPort,
		UpdatePeriod: updateMin,
		TimeZone:     tc.OffsetMinutes / 60,
		TimeZoneDesc: formatSeetongUTCOffset(tc.OffsetMinutes),
	}, nil
}

func (s *seetongCamera) SetTimeConfig(ctx context.Context, cfg dahua.TimeConfig) error {
	mode := "MANUAL"
	if cfg.NTPEnable {
		mode = "NTP"
	}
	upd := seetong.TimeUpdate{
		TimeMode: &mode,
	}
	if raw := strings.TrimSpace(cfg.CurrentTime); raw != "" {
		t, err := parseDeviceDateTime(raw)
		if err != nil {
			return fmt.Errorf("seetong: %v: %w", err, ErrInvalidParam)
		}
		formatted := t.Format("2006-01-02 15:04:05")
		upd.Time = &formatted
	}
	if cfg.NTPAddress != "" {
		srv := strings.TrimSpace(cfg.NTPAddress)
		upd.NTPServer = &srv
	}
	if cfg.NTPPort > 0 {
		p := cfg.NTPPort
		upd.NTPPort = &p
	}
	if cfg.UpdatePeriod > 0 {
		sec := cfg.UpdatePeriod * 60
		upd.NTPRefreshInterval = &sec
	}
	switch {
	case cfg.TimeZone > 14 && cfg.TimeZone <= 1560:
		// Raw Seetong timezone (720 + offsetMin).
		tz := cfg.TimeZone
		upd.TimeZone = &tz
	case cfg.TimeZone != 0 && cfg.TimeZone >= -12 && cfg.TimeZone <= 14:
		off := cfg.TimeZone * 60
		upd.OffsetMinutes = &off
	case cfg.TimeZone == 0 && strings.TrimSpace(cfg.TimeZoneDesc) != "":
		if off, ok := parseSeetongUTCOffsetDesc(cfg.TimeZoneDesc); ok {
			upd.OffsetMinutes = &off
		}
	}
	_, err := s.client.SetTimeConfig(ctx, upd)
	return wrapSeetongErr("SetTimeConfig", err)
}

func parseSeetongDSTPoint(raw string) *DSTTimePointInfo {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, "-")
	if len(parts) < 2 {
		return nil
	}
	month, errM := strconv.Atoi(strings.TrimSpace(parts[0]))
	day, errD := strconv.Atoi(strings.TrimSpace(parts[1]))
	if errM != nil || errD != nil || month < 1 || month > 12 {
		return nil
	}
	return &DSTTimePointInfo{
		Month:    month - 1, // 0-based canonical month matching hik8000/dahua
		WeekNo:   0,
		WeekDate: clampIntRange(day, 0, 6),
		Hour:     0,
		Minute:   0,
	}
}

func formatSeetongDSTPoint(p *DSTTimePointInfo) string {
	if p == nil {
		return ""
	}
	return fmt.Sprintf("%02d-%02d", clampIntRange(p.Month+1, 1, 12), clampIntRange(p.WeekDate+1, 1, 31))
}

func (s *seetongCamera) GetZoneAndDST(ctx context.Context) (ZoneAndDSTInfo, error) {
	tc, err := s.client.GetTimeConfig(ctx)
	if err != nil {
		return ZoneAndDSTInfo{}, wrapSeetongErr("GetZoneAndDST", err)
	}
	return ZoneAndDSTInfo{
		TimezoneIndex: tc.TimeZone,
		DSTEnabled:    tc.DSTEnable,
		DSTBiasMin:    tc.DSTDelta,
		BeginPoint:    parseSeetongDSTPoint(tc.DSTStartTime),
		EndPoint:      parseSeetongDSTPoint(tc.DSTEndTime),
	}, nil
}

func (s *seetongCamera) SetZoneAndDST(ctx context.Context, req ZoneAndDSTUpdate) (ZoneAndDSTInfo, error) {
	if req.DSTBiasMin != nil && (*req.DSTBiasMin < 0 || *req.DSTBiasMin > 255) {
		return ZoneAndDSTInfo{}, fmt.Errorf("dstBiasMin %d out of range [0..255]: %w", *req.DSTBiasMin, ErrInvalidParam)
	}
	if err := validateDSTPointInfo("beginPoint", req.BeginPoint); err != nil {
		return ZoneAndDSTInfo{}, err
	}
	if err := validateDSTPointInfo("endPoint", req.EndPoint); err != nil {
		return ZoneAndDSTInfo{}, err
	}

	var upd seetong.TimeUpdate
	dirty := false
	if req.TimezoneIndex != nil {
		idx := *req.TimezoneIndex
		switch {
		case idx >= -12 && idx <= 14:
			off := idx * 60
			upd.OffsetMinutes = &off
			dirty = true
		case idx >= 0 && idx <= 1560:
			tz := idx
			upd.TimeZone = &tz
			dirty = true
		default:
			return ZoneAndDSTInfo{}, fmt.Errorf("timezoneIndex %d out of range [-12..14 or 0..1560]: %w", idx, ErrInvalidParam)
		}
	}
	if req.DSTEnabled != nil {
		upd.DSTEnable = req.DSTEnabled
		dirty = true
	}
	if req.DSTBiasMin != nil {
		upd.DSTDelta = req.DSTBiasMin
		dirty = true
	}
	if req.BeginPoint != nil {
		st := formatSeetongDSTPoint(req.BeginPoint)
		upd.DSTStartTime = &st
		dirty = true
	}
	if req.EndPoint != nil {
		et := formatSeetongDSTPoint(req.EndPoint)
		upd.DSTEndTime = &et
		dirty = true
	}
	if dirty {
		if _, err := s.client.SetTimeConfig(ctx, upd); err != nil {
			return ZoneAndDSTInfo{}, wrapSeetongErr("SetZoneAndDST", err)
		}
	}
	return s.GetZoneAndDST(ctx)
}

// ============================================================================
// PTZControl (PTZ_CONTROL_MESSAGE / PTZ_CMD)
// ============================================================================

func (s *seetongCamera) PTZMove(ctx context.Context, channel int, code string, speed int, start bool) error {
	base := strings.TrimSpace(code)
	presetArg := ""
	if idx := strings.IndexByte(base, ':'); idx >= 0 {
		presetArg = strings.TrimSpace(base[idx+1:])
		base = strings.TrimSpace(base[:idx])
	}

	switch strings.ToLower(base) {
	case "gotopreset", "callpreset", "setpreset", "clearpreset":
		if !start {
			return nil
		}
		presetIdx := speed
		if presetArg != "" {
			n, err := strconv.Atoi(presetArg)
			if err != nil || n < 1 || n > 255 {
				return fmt.Errorf("seetong: invalid PTZ preset index %q: %w", presetArg, ErrInvalidParam)
			}
			presetIdx = n
		}
		if presetIdx <= 0 {
			presetIdx = 1
		}
		return wrapSeetongErr("PTZMove", s.client.PTZMove(ctx, base, presetIdx, 0))
	}

	if !start {
		return wrapSeetongErr("PTZMove(stop)", s.client.PTZMove(ctx, "stop", 0, 0))
	}

	mapped := base
	switch strings.ToLower(base) {
	case "zoomin":
		mapped = "zoomtele"
	case "zoomout":
		mapped = "zoomwide"
	}
	return wrapSeetongErr("PTZMove", s.client.PTZMove(ctx, mapped, speed, speed))
}

// ============================================================================
// StorageManager (CTRL 1014; clean empty slice on NO_LOCAL_STOARGE)
// ============================================================================

func (s *seetongCamera) GetStorageInfo(ctx context.Context) ([]dahua.StorageDevice, error) {
	list, err := s.client.GetStorageInfo(ctx)
	if err != nil {
		return nil, wrapSeetongErr("GetStorageInfo", err)
	}
	if len(list) == 0 {
		return []dahua.StorageDevice{}, nil
	}
	out := make([]dahua.StorageDevice, 0, len(list))
	for _, st := range list {
		state := "Offline"
		if st.Mounted {
			state = "Success"
		}
		name := st.DevName
		if name == "" {
			name = "SD"
		}
		out = append(out, dahua.StorageDevice{
			Name:  name,
			State: state,
			Details: []dahua.StorageDetail{
				{
					Path:       name,
					Type:       "ReadWrite",
					TotalBytes: st.Total,
					UsedBytes:  st.Used,
				},
			},
		})
	}
	return out, nil
}

func (s *seetongCamera) FormatStorage(ctx context.Context, name string) error {
	return fmt.Errorf("seetong: storage format is unsupported/disabled on this hardware: %w", ErrUnsupported)
}

// ============================================================================
// Shared iVMS Interfaces (8/12 supported natively)
// ============================================================================

// 1. HikAudioManager (/api/audio — G.711 8kHz + mic/speaker volume SET 522/527)

func (s *seetongCamera) GetHikAudio(ctx context.Context, channel int) (HikAudioConfig, error) {
	aud, err := s.client.GetAudio(ctx)
	if err != nil {
		return HikAudioConfig{}, wrapSeetongErr("GetAudio", err)
	}
	codec := strings.TrimSpace(aud.EncodeType)
	if codec == "" {
		codec = "G.711"
	}
	supported := []string{"G.711"}
	s.mu.Lock()
	mcap := s.mediaCaps
	s.mu.Unlock()
	if mcap != nil && len(mcap.Audio.Codecs) > 0 {
		supported = append([]string(nil), mcap.Audio.Codecs...)
	}
	return HikAudioConfig{
		Vendor:               "seetong",
		MainAudioEnabled:     aud.Enable,
		MainAudioCodec:       codec,
		SubAudioEnabled:      aud.Enable,
		SubAudioCodec:        codec,
		MicInputType:         0,
		MicVolume:            aud.CaptureVolume,
		NoiseFilter:          false,
		SpeakerVolume:        aud.PlayVolume,
		TalkCodec:            codec,
		AlarmSoundMode:       -1,
		SupportedAudioCodecs: supported,
	}, nil
}

func normalizeSeetongAudioCodec(raw string) (string, bool) {
	up := strings.ToUpper(strings.TrimSpace(raw))
	switch up {
	case "G.711", "G711", "G.711A", "G.711U", "G711A", "G711U", "PCMA", "PCMU":
		return "G.711", true
	default:
		return "", false
	}
}

func (s *seetongCamera) SetHikAudio(ctx context.Context, channel int, req HikAudioUpdate) (HikAudioConfig, error) {
	if req.MicVolume != nil && (*req.MicVolume < 0 || *req.MicVolume > 100) {
		return HikAudioConfig{}, fmt.Errorf("micVolume %d out of range [0..100]: %w", *req.MicVolume, ErrInvalidParam)
	}
	if req.SpeakerVolume != nil && (*req.SpeakerVolume < 0 || *req.SpeakerVolume > 100) {
		return HikAudioConfig{}, fmt.Errorf("speakerVolume %d out of range [0..100]: %w", *req.SpeakerVolume, ErrInvalidParam)
	}

	var upd seetong.AudioUpdate
	dirty := false

	if req.MainAudioEnabled != nil {
		upd.Enable = req.MainAudioEnabled
		dirty = true
	} else if req.SubAudioEnabled != nil {
		upd.Enable = req.SubAudioEnabled
		dirty = true
	}
	if req.MainAudioCodec != nil && strings.TrimSpace(*req.MainAudioCodec) != "" {
		c, ok := normalizeSeetongAudioCodec(*req.MainAudioCodec)
		if !ok {
			return HikAudioConfig{}, fmt.Errorf("seetong: unsupported audio codec %q (hardware supports G.711): %w", *req.MainAudioCodec, ErrInvalidParam)
		}
		upd.EncodeType = &c
		dirty = true
	} else if req.SubAudioCodec != nil && strings.TrimSpace(*req.SubAudioCodec) != "" {
		c, ok := normalizeSeetongAudioCodec(*req.SubAudioCodec)
		if !ok {
			return HikAudioConfig{}, fmt.Errorf("seetong: unsupported audio codec %q (hardware supports G.711): %w", *req.SubAudioCodec, ErrInvalidParam)
		}
		upd.EncodeType = &c
		dirty = true
	}
	if req.MicVolume != nil {
		upd.CaptureVolume = req.MicVolume
		dirty = true
	}
	if req.SpeakerVolume != nil {
		upd.PlayVolume = req.SpeakerVolume
		dirty = true
	}

	if dirty {
		if _, err := s.client.SetAudio(ctx, upd); err != nil {
			return HikAudioConfig{}, wrapSeetongErr("SetAudio", err)
		}
	}
	return s.GetHikAudio(ctx, channel)
}

// 2. OSDConfigManager (/api/osd-config — GET 501 / SET 525)

func parseSeetongOSDFormat(format string) (osdType int, hour12 bool) {
	s := strings.TrimSpace(format)
	low := strings.ToLower(s)
	if strings.Contains(s, "hh:") || strings.Contains(low, "12") || strings.Contains(low, "am") {
		hour12 = true
	}
	switch {
	case strings.HasPrefix(low, "mm-dd-yyyy"):
		osdType = 1
	case strings.HasPrefix(low, "dd-mm-yyyy"):
		osdType = 4
	case strings.HasPrefix(low, "dd/mm/yyyy"):
		osdType = 5
	case strings.HasPrefix(low, "mm/dd/yyyy"):
		osdType = 6
	case strings.HasPrefix(low, "yyyy/mm/dd"):
		osdType = 7
	default:
		osdType = 0 // YYYY-MM-DD
	}
	return osdType, hour12
}

func formatSeetongOSDType(osdType int) string {
	switch osdType {
	case 1:
		return "MM-DD-YYYY"
	case 4:
		return "DD-MM-YYYY"
	case 5:
		return "DD/MM/YYYY"
	case 6:
		return "MM/DD/YYYY"
	case 7:
		return "YYYY/MM/DD"
	default:
		return "YYYY-MM-DD"
	}
}

func (s *seetongCamera) GetOSDConfig(ctx context.Context, channel int) (OSDConfigInfo, error) {
	osd, err := s.client.GetOSD(ctx)
	if err != nil {
		return OSDConfigInfo{}, wrapSeetongErr("GetOSD", err)
	}
	osdType, hour12 := parseSeetongOSDFormat(osd.Time.Format)
	return OSDConfigInfo{
		ChannelName:        osd.Title.Title,
		ShowName:           osd.Title.Enable,
		NameX:              osd.Title.PosX,
		NameY:              osd.Title.PosY,
		ShowDateTime:       osd.Time.Enable,
		OSDX:               osd.Time.PosX,
		OSDY:               osd.Time.PosY,
		OSDType:            osdType,
		ShowWeek:           osd.Time.WeekDisplayEn,
		Hour12:             hour12,
		OSDAttrib:          4,
		LogoOverlay:        LogoOverlayInfo{Supported: false},
		WatermarkSupported: false,
		TimeFormat:         osd.Time.Format,
	}, nil
}

func (s *seetongCamera) SetOSDConfig(ctx context.Context, channel int, req OSDConfigUpdate) (OSDConfigInfo, error) {
	if req.LogoOverlayEnabled != nil {
		return OSDConfigInfo{}, fmt.Errorf("seetong: logo overlay unsupported: %w", ErrUnsupported)
	}
	if req.NameX != nil && *req.NameX < 0 {
		return OSDConfigInfo{}, fmt.Errorf("nameX %d must be >= 0: %w", *req.NameX, ErrInvalidParam)
	}
	if req.NameY != nil && *req.NameY < 0 {
		return OSDConfigInfo{}, fmt.Errorf("nameY %d must be >= 0: %w", *req.NameY, ErrInvalidParam)
	}
	if req.OSDX != nil && *req.OSDX < 0 {
		return OSDConfigInfo{}, fmt.Errorf("osdX %d must be >= 0: %w", *req.OSDX, ErrInvalidParam)
	}
	if req.OSDY != nil && *req.OSDY < 0 {
		return OSDConfigInfo{}, fmt.Errorf("osdY %d must be >= 0: %w", *req.OSDY, ErrInvalidParam)
	}
	if req.OSDType != nil && (*req.OSDType < 0 || *req.OSDType > 7) {
		return OSDConfigInfo{}, fmt.Errorf("osdType %d out of range [0..7]: %w", *req.OSDType, ErrInvalidParam)
	}
	if req.OSDAttrib != nil && (*req.OSDAttrib < 1 || *req.OSDAttrib > 4) {
		return OSDConfigInfo{}, fmt.Errorf("osdAttrib %d out of range [1..4]: %w", *req.OSDAttrib, ErrInvalidParam)
	}

	upd := seetong.OSDUpdate{
		Title:         req.ChannelName,
		TitleEnable:   req.ShowName,
		TitlePosX:     req.NameX,
		TitlePosY:     req.NameY,
		TimeEnable:    req.ShowDateTime,
		TimePosX:      req.OSDX,
		TimePosY:      req.OSDY,
		WeekDisplayEn: req.ShowWeek,
	}
	if req.TimeFormat != nil && strings.TrimSpace(*req.TimeFormat) != "" {
		tf := strings.TrimSpace(*req.TimeFormat)
		upd.TimeFormat = &tf
	} else if req.OSDType != nil {
		tf := formatSeetongOSDType(*req.OSDType)
		upd.TimeFormat = &tf
	}

	dirty := upd.Title != nil || upd.TitleEnable != nil || upd.TitlePosX != nil || upd.TitlePosY != nil ||
		upd.TimeEnable != nil || upd.TimePosX != nil || upd.TimePosY != nil || upd.TimeFormat != nil || upd.WeekDisplayEn != nil
	if dirty {
		if _, err := s.client.SetOSD(ctx, upd); err != nil {
			return OSDConfigInfo{}, wrapSeetongErr("SetOSD", err)
		}
	}
	return s.GetOSDConfig(ctx, channel)
}

// 3. PrivacyMaskManager (/api/privacy-mask — 704x576 PAL 4 zones, GET 501 / SET 529)

func mapSeetongPrivacyMask(pm *seetong.PrivacyMaskConfig) PrivacyMaskConfig {
	srcZones := pm.MainZones
	if len(srcZones) == 0 && len(pm.SubZones) > 0 {
		srcZones = pm.SubZones
	}
	zones := make([]PrivacyMaskZone, 0, len(srcZones))
	for _, z := range srcZones {
		zones = append(zones, PrivacyMaskZone{X: z.X, Y: z.Y, W: z.W, H: z.H})
	}
	return PrivacyMaskConfig{
		Enabled:  pm.Enabled,
		MaxZones: seetong.MaxPrivacyMaskZones,
		CanvasW:  seetong.PrivacyMaskCanvasW,
		CanvasH:  seetong.PrivacyMaskCanvasH,
		Zones:    zones,
	}
}

func (s *seetongCamera) GetPrivacyMask(ctx context.Context, channel int) (PrivacyMaskConfig, error) {
	pm, err := s.client.GetPrivacyMask(ctx)
	if err != nil {
		return PrivacyMaskConfig{}, wrapSeetongErr("GetPrivacyMask", err)
	}
	return mapSeetongPrivacyMask(pm), nil
}

func (s *seetongCamera) SetPrivacyMask(ctx context.Context, channel int, req PrivacyMaskUpdate) (PrivacyMaskConfig, error) {
	if req.Zones != nil {
		if len(*req.Zones) > seetong.MaxPrivacyMaskZones {
			return PrivacyMaskConfig{}, fmt.Errorf("too many privacy mask zones (%d > max %d): %w", len(*req.Zones), seetong.MaxPrivacyMaskZones, ErrInvalidParam)
		}
		for i, z := range *req.Zones {
			if z.X < 0 || z.Y < 0 || z.W < 0 || z.H < 0 ||
				z.X+z.W > seetong.PrivacyMaskCanvasW || z.Y+z.H > seetong.PrivacyMaskCanvasH {
				return PrivacyMaskConfig{}, fmt.Errorf("privacy mask zone %d (%d,%d,%dx%d) out of %dx%d bounds: %w",
					i, z.X, z.Y, z.W, z.H, seetong.PrivacyMaskCanvasW, seetong.PrivacyMaskCanvasH, ErrInvalidParam)
			}
		}
	}

	cur, err := s.client.GetPrivacyMask(ctx)
	if err != nil {
		return PrivacyMaskConfig{}, wrapSeetongErr("GetPrivacyMask", err)
	}
	if req.Enabled == nil && req.Zones == nil {
		return mapSeetongPrivacyMask(cur), nil
	}

	zones := cur.MainZones
	if len(zones) == 0 && len(cur.SubZones) > 0 {
		zones = cur.SubZones
	}
	if req.Zones != nil {
		zones = make([]seetong.PrivacyMaskZone, 0, len(*req.Zones))
		for _, z := range *req.Zones {
			if z.W > 0 && z.H > 0 {
				zones = append(zones, seetong.PrivacyMaskZone{X: z.X, Y: z.Y, W: z.W, H: z.H})
			}
		}
	}

	enabled := cur.Enabled
	if req.Enabled != nil {
		enabled = *req.Enabled
	} else if req.Zones != nil {
		// Live Seetong TR38Y22/TR38Y51 firmware has no separate <Mask Enable/>
		// switch: passing non-empty zones without an explicit Enabled flag must
		// activate them rather than inheriting disabled=false and zeroing them.
		enabled = len(zones) > 0
	}

	if _, err := s.client.SetPrivacyMask(ctx, enabled, zones); err != nil {
		return PrivacyMaskConfig{}, wrapSeetongErr("SetPrivacyMask", err)
	}
	return s.GetPrivacyMask(ctx, channel)
}

// 4. MotionManager (/api/motion — 4x3 or 22x18 grid RMW, GET 802 / SET 822)

func mapSeetongMotionToInfo(mc *seetong.MotionConfig) MotionConfigInfo {
	grid := mc.Grid
	if len(grid) != seetongCanonMotionRows || (len(grid) > 0 && len(grid[0]) != seetongCanonMotionCols) {
		grid = seetong.ScaleMotionGrid(grid, seetongCanonMotionCols, seetongCanonMotionRows)
	}
	cellCount := 0
	for _, row := range grid {
		for _, cell := range row {
			if cell {
				cellCount++
			}
		}
	}
	sens := clampIntRange(int(math.Round(float64(mc.Sensitivity)/20.0)), 0, 5)
	supported := true
	return MotionConfigInfo{
		Enabled:        mc.Enable,
		Sensitivity:    sens,
		FullScreen:     cellCount == seetongCanonMotionRows*seetongCanonMotionCols,
		Grid:           grid,
		CellCount:      cellCount,
		RecordTrigger:  false,
		NotifyCenter:   mc.Enable,
		AudibleWarning: mc.SoundAlarm,
		MonitorWarning: mc.LightAlarm,
		EmailWarning:   false,
		Schedule24x7:   true,
		Supported:      &supported,
	}
}

func makeUniformMotionGrid(rows, cols int, val bool) [][]bool {
	g := make([][]bool, rows)
	for r := 0; r < rows; r++ {
		row := make([]bool, cols)
		for c := 0; c < cols; c++ {
			row[c] = val
		}
		g[r] = row
	}
	return g
}

func (s *seetongCamera) GetMotionConfig(ctx context.Context, channel int) (MotionConfigInfo, error) {
	mc, err := s.client.GetMotionConfig(ctx)
	if err != nil {
		return MotionConfigInfo{}, wrapSeetongErr("GetMotionConfig", err)
	}
	return mapSeetongMotionToInfo(mc), nil
}

func (s *seetongCamera) SetMotionConfig(ctx context.Context, channel int, req MotionConfigUpdate) (MotionConfigInfo, error) {
	if req.Sensitivity != nil && (*req.Sensitivity < 0 || *req.Sensitivity > 5) {
		return MotionConfigInfo{}, fmt.Errorf("sensitivity %d out of range [0..5]: %w", *req.Sensitivity, ErrInvalidParam)
	}

	cur, err := s.client.GetMotionConfig(ctx)
	if err != nil {
		return MotionConfigInfo{}, wrapSeetongErr("GetMotionConfig", err)
	}
	nativeCols, nativeRows := cur.GridCols, cur.GridRows
	if nativeCols <= 0 || nativeRows <= 0 {
		nativeCols, nativeRows = 4, 3
	}

	upd := seetong.MotionUpdate{
		Enable:     req.Enabled,
		SoundAlarm: req.AudibleWarning,
		LightAlarm: req.MonitorWarning,
	}
	if req.Sensitivity != nil {
		rawSens := clampIntRange(*req.Sensitivity*20, 0, 100)
		upd.Sensitivity = &rawSens
	}
	switch {
	case req.FullScreen != nil && *req.FullScreen:
		upd.Grid = makeUniformMotionGrid(nativeRows, nativeCols, true)
	case req.Grid != nil:
		rows := len(req.Grid)
		if rows == 0 || len(req.Grid[0]) == 0 {
			return MotionConfigInfo{}, fmt.Errorf("motion grid must be non-empty: %w", ErrInvalidParam)
		}
		cols := len(req.Grid[0])
		for r, row := range req.Grid {
			if len(row) != cols {
				return MotionConfigInfo{}, fmt.Errorf("motion grid row %d has %d cols (want %d): %w", r, len(row), cols, ErrInvalidParam)
			}
		}
		if rows == nativeRows && cols == nativeCols {
			upd.Grid = req.Grid
		} else if rows == seetongCanonMotionRows && cols == seetongCanonMotionCols {
			upd.Grid = seetong.ScaleMotionGrid(req.Grid, nativeCols, nativeRows)
		} else {
			return MotionConfigInfo{}, fmt.Errorf("motion grid dimensions %dx%d invalid (want %dx%d or %dx%d): %w",
				rows, cols, seetongCanonMotionRows, seetongCanonMotionCols, nativeRows, nativeCols, ErrInvalidParam)
		}
	case req.FullScreen != nil && !*req.FullScreen:
		upd.Grid = makeUniformMotionGrid(nativeRows, nativeCols, false)
	}

	dirty := upd.Enable != nil || upd.Sensitivity != nil || upd.Grid != nil || upd.SoundAlarm != nil || upd.LightAlarm != nil
	if dirty {
		if _, err := s.client.SetMotionConfig(ctx, upd); err != nil {
			return MotionConfigInfo{}, wrapSeetongErr("SetMotionConfig", err)
		}
	}
	return s.GetMotionConfig(ctx, channel)
}

// 5. EzvizCloudManager (/api/ezviz-cloud & /api/cloud-p2p — GET 315 / SET 335, ZERO Passwd)

func mapSeetongP2PToCloud(p2p *seetong.P2PConfig) EzvizCloudInfo {
	status := 0
	if p2p.Enable {
		status = 1
	}
	return EzvizCloudInfo{
		Enabled:      p2p.Enable,
		Online:       p2p.Enable && p2p.User != "",
		DevStatus:    status,
		Domain:       p2p.User,
		NetMode:      1,
		EnableTiming: p2p.SyncTime,
		HasVerifCode: p2p.HasPassword,
		CloudType:    "seetong",
	}
}

func (s *seetongCamera) GetEzvizCloud(ctx context.Context) (EzvizCloudInfo, error) {
	p2p, err := s.client.GetP2PConfig(ctx)
	if err != nil {
		return EzvizCloudInfo{}, wrapSeetongErr("GetP2PConfig", err)
	}
	return mapSeetongP2PToCloud(p2p), nil
}

func (s *seetongCamera) SetEzvizCloud(ctx context.Context, req EzvizCloudUpdate) (EzvizCloudInfo, error) {
	if req.Domain != nil && len(*req.Domain) > 64 {
		return EzvizCloudInfo{}, fmt.Errorf("domain/user length %d exceeds 64 bytes: %w", len(*req.Domain), ErrInvalidParam)
	}
	if req.VerifCode != nil && len(*req.VerifCode) > 64 {
		return EzvizCloudInfo{}, fmt.Errorf("verifCode length %d exceeds 64 bytes: %w", len(*req.VerifCode), ErrInvalidParam)
	}
	upd := seetong.P2PUpdate{
		Enable:   req.Enabled,
		SyncTime: req.EnableTiming,
		User:     req.Domain,
	}
	if req.VerifCode != nil && *req.VerifCode != "" {
		upd.Passwd = req.VerifCode
	}
	if upd.Enable != nil || upd.SyncTime != nil || upd.User != nil || upd.Passwd != nil {
		if _, err := s.client.SetP2PConfig(ctx, upd); err != nil {
			return EzvizCloudInfo{}, wrapSeetongErr("SetP2PConfig", err)
		}
	}
	return s.GetEzvizCloud(ctx)
}

// 6. NetworkAdvancedManager (/api/network-advanced — StreamAccess 600/620 + LAN MTU 305/325)

func (s *seetongCamera) GetNetworkAdvanced(ctx context.Context) (NetworkAdvancedInfo, error) {
	sa, err := s.client.GetStreamAccess(ctx)
	if err != nil {
		return NetworkAdvancedInfo{}, wrapSeetongErr("GetStreamAccess", err)
	}
	mtu := 1470
	if lan, lerr := s.client.GetNetworkConfig(ctx); lerr == nil && lan != nil && lan.MTU > 0 {
		mtu = lan.MTU
	}
	rtspEn := true
	webEn := true
	return NetworkAdvancedInfo{
		RTSPPort:                   sa.VideoPort,
		HTTPPort:                   sa.WEBPort,
		SDKPort:                    sa.PTZPort,
		MTU:                        mtu,
		UPnPEnabled:                false,
		NATEnabled:                 false,
		RebootRequiredOnPortChange: true,
		WebEnabled:                 &webEn,
		RTSPEnabled:                &rtspEn,
		DefaultInterface:           "eth0",
	}, nil
}

func (s *seetongCamera) SetNetworkAdvanced(ctx context.Context, req NetworkAdvancedUpdate) (NetworkAdvancedInfo, bool, error) {
	checkPort := func(name string, p *int) error {
		if p != nil && (*p < 1 || *p > 65535) {
			return fmt.Errorf("%s %d out of range [1..65535]: %w", name, *p, ErrInvalidParam)
		}
		return nil
	}
	if err := checkPort("rtspPort", req.RTSPPort); err != nil {
		return NetworkAdvancedInfo{}, false, err
	}
	if err := checkPort("httpPort", req.HTTPPort); err != nil {
		return NetworkAdvancedInfo{}, false, err
	}
	if err := checkPort("sdkPort", req.SDKPort); err != nil {
		return NetworkAdvancedInfo{}, false, err
	}
	if err := checkPort("dvripPort", req.DVRIPPort); err != nil {
		return NetworkAdvancedInfo{}, false, err
	}
	if req.MTU != nil && (*req.MTU < 576 || *req.MTU > 1500) {
		return NetworkAdvancedInfo{}, false, fmt.Errorf("mtu %d out of range [576..1500]: %w", *req.MTU, ErrInvalidParam)
	}

	ptzPort := req.SDKPort
	if ptzPort == nil {
		ptzPort = req.DVRIPPort
	}

	rebootRecommended := false
	if req.RTSPPort != nil || req.HTTPPort != nil || ptzPort != nil {
		before, err := s.client.GetStreamAccess(ctx)
		if err != nil {
			return NetworkAdvancedInfo{}, false, wrapSeetongErr("GetStreamAccess", err)
		}
		if req.RTSPPort != nil && *req.RTSPPort != before.VideoPort {
			rebootRecommended = true
		}
		if req.HTTPPort != nil && *req.HTTPPort != before.WEBPort {
			rebootRecommended = true
		}
		if ptzPort != nil && *ptzPort != before.PTZPort {
			rebootRecommended = true
		}
		if _, err := s.client.SetStreamAccess(ctx, seetong.StreamAccessUpdate{
			VideoPort: req.RTSPPort,
			WEBPort:   req.HTTPPort,
			PTZPort:   ptzPort,
		}); err != nil {
			return NetworkAdvancedInfo{}, rebootRecommended, wrapSeetongErr("SetStreamAccess", err)
		}
	}

	if req.MTU != nil {
		if _, err := s.client.SetLANConfig(ctx, seetong.LANUpdate{MTU: req.MTU}); err != nil {
			return NetworkAdvancedInfo{}, rebootRecommended, wrapSeetongErr("SetLANConfig(MTU)", err)
		}
	}

	info, err := s.GetNetworkAdvanced(ctx)
	if err != nil {
		return NetworkAdvancedInfo{}, rebootRecommended, err
	}
	return info, rebootRecommended, nil
}

// 7. CapabilitiesManager (/api/capabilities — CTRL 1020 + 1030 + 1031 + PictureCaps)

func (s *seetongCamera) GetDeviceCapabilities(ctx context.Context) (DeviceCapabilitiesInfo, error) {
	caps, err := s.client.GetCapabilities(ctx)
	if err != nil {
		return DeviceCapabilitiesInfo{}, wrapSeetongErr("GetCapabilities", err)
	}

	resolutions := make([]string, 0)
	seenRes := make(map[string]bool)
	videoCodecs := make([]string, 0, 3)
	seenCodec := make(map[string]bool)
	audioCodecs := make([]string, 0, 2)

	if caps.Media != nil {
		s.mu.Lock()
		s.mediaCaps = caps.Media
		s.mu.Unlock()
		for _, list := range [][]seetong.ResolutionCap{caps.Media.Main.Resolutions, caps.Media.Sub.Resolutions} {
			for _, r := range list {
				if r.Width <= 0 || r.Height <= 0 {
					continue
				}
				dim := fmt.Sprintf("%dx%d", r.Width, r.Height)
				if !seenRes[dim] {
					seenRes[dim] = true
					resolutions = append(resolutions, dim)
				}
			}
		}
		for _, c := range caps.Media.Main.Codecs {
			disp := seetongCapDisplayCodec(c)
			if disp != "" && !seenCodec[disp] {
				seenCodec[disp] = true
				videoCodecs = append(videoCodecs, disp)
			}
		}
		for _, ac := range caps.Media.Audio.Codecs {
			if strings.TrimSpace(ac) != "" {
				audioCodecs = append(audioCodecs, strings.TrimSpace(ac))
			}
		}
	}
	if len(videoCodecs) == 0 {
		videoCodecs = []string{"H.264", "H.265", "H.265+"}
	}
	if len(audioCodecs) == 0 {
		audioCodecs = []string{"G.711"}
	}

	hasWDR := !caps.HasFlag("no_wdr")
	hasSmartIR := false
	if picCaps, perr := s.client.GetPictureCaps(ctx); perr == nil && picCaps != nil {
		hasWDR = picCaps.HasWDR
		hasSmartIR = picCaps.HasOverexposureCtrl
	}

	// Dynamically probe live Local AI, Active Deterrence, and Auto-Tracking
	// capabilities (TR38Y22 vs TR38Y51 feature asymmetry). Every probe is
	// best-effort so older firmware or minimal mocks never fail GetDeviceCapabilities.
	supportsSMD := false
	hasVehicleDetect := false
	hasSmartPerimeter := false
	hasVehiclePerimeter := false
	supportsSmartTrack := false
	supportsDetLight := false
	supportsDetSpeaker := false

	if hf, herr := s.client.GetHumanFormDetection(ctx); herr == nil && hf != nil {
		supportsSMD = true
	}
	if vd, verr := s.client.GetVehicleDetection(ctx); verr == nil && vd != nil {
		hasVehicleDetect = true
	}
	if sp, serr := s.client.GetSmartPerimeter(ctx); serr == nil && sp != nil {
		hasSmartPerimeter = true
		if sp.Region.HasTrackEnable || sp.CrossBoundary.HasTrackEnable {
			supportsSmartTrack = true
		}
	}
	if vp, vperr := s.client.GetVehiclePerimeter(ctx); vperr == nil && vp != nil {
		hasVehiclePerimeter = true
	}
	if lc, lerr := s.client.GetLightConfig(ctx); lerr == nil && lc != nil {
		supportsDetLight = true
	}
	if la, laerr := s.client.GetLightAudioAlarm(ctx); laerr == nil && la != nil {
		supportsDetSpeaker = true
	}
	if ac, aerr := s.client.GetAlarmConfig(ctx); aerr == nil && ac != nil && ac.HasDriveAway {
		supportsDetLight = true
		supportsDetSpeaker = true
	}

	eventTypes := []string{"MotionDetect", "HumanForm"}
	if hasSmartPerimeter {
		eventTypes = append(eventTypes, "RegionDetection", "CrossBoundary")
	}
	if hasVehicleDetect {
		eventTypes = append(eventTypes, "VehicleDetect")
	}
	if hasVehiclePerimeter {
		eventTypes = append(eventTypes, "VehicleRegion", "VehicleCrossBoundary")
	}

	return DeviceCapabilitiesInfo{
		Resolutions:               resolutions,
		VideoCodecs:               videoCodecs,
		AudioCodecs:               audioCodecs,
		VoiceTalkCodecs:           append([]string(nil), audioCodecs...),
		HasWDR:                    hasWDR,
		HasHLC:                    false,
		HasSmartIR:                hasSmartIR,
		HasPrivacyMask:            true,
		HasLogoOverlay:            false,
		ShowStringNumber:          1,
		PTZSupported:              true,
		MaxPresets:                255,
		EventTypes:                eventTypes,
		QuotaRatioSupported:       false,
		Vendor:                    "seetong",
		MaxPTZSpeed:               8,
		SupportsDeterrenceLight:   supportsDetLight,
		SupportsDeterrenceSpeaker: supportsDetSpeaker,
		SupportsSMD:               supportsSMD,
		SupportsImouSmartTrack:    supportsSmartTrack,
		SupportsImouLensMask:      false,
		SupportsSMART:             false,
		SupportsNVRChannels:       false,
		SupportsAuditLogs:         false,
		SupportsUsersSessions:     false,
		SupportsRecordSchedule:    false,
		SupportsSecurity:          false,
		SupportsExceptions:        false,
	}, nil
}
