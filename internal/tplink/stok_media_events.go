package tplink

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"time"
)

// VideoCapability describes supported resolutions, FPS, bitrates, and codecs
// reported by TP-Link's `video_capability` module.
type VideoCapability struct {
	Resolutions         []string
	FrameRates          []int
	Bitrates            []int
	EncodeTypes         []string
	MaxFPS              int
	SmartCodecSupported bool
}

// ImageConfig holds TP-Link `image` (`common` + `switch`) ISP parameters.
type ImageConfig struct {
	Luma            int
	Contrast        int
	Chroma          int
	Sharpness       int
	Hue             int
	FlipType        string // "off" | "center" | "on"
	MirrorType      string // "off" | "on"
	RotateType      string // "off" | "90" | "180" | "270"
	WDR             string // "on" | "off"
	WDRLevel        int
	HLC             string // "on" | "off"
	BLC             string // "on" | "off"
	DayNightMode    string // "auto" | "day" | "night"
	NightVisionMode string // "inf_night_vision" | "wtl_night_vision" | "md_night_vision"
	WBType          string // "auto" | "manual"
	WBRed           int
	WBBlue          int
	ExpType         string // "auto" | "manual"
	SmartIR         string // "on" | "off"
	SmartIRLevel    int
	Antiflicker     string // "50Hz" | "60Hz" | "off"
	DNRType         string // "on" | "off" | "auto"
	DNRLevel        int
	Defog           string // "on" | "off"
	DefogLevel      int
}

// OSDLabel represents one custom text overlay slot (`label_info_1..3`) in 0..10000 coords.
type OSDLabel struct {
	Key     string
	Enabled bool
	Text    string
	X       int
	Y       int
}

// OSDConfig represents TP-Link's `osd` module configuration (`0..10000` coords).
type OSDConfig struct {
	LogoEnabled bool
	LogoX       int
	LogoY       int
	DateEnabled bool
	DateX       int
	DateY       int
	DateFormat  string
	Hour12      bool
	WeekEnabled bool
	FontSize    string
	Labels      []OSDLabel
}

// PrivacyRegion represents one privacy mask rectangle in TP-Link's `0..10000` coordinate space.
type PrivacyRegion struct {
	ID     string
	X      int
	Y      int
	Width  int
	Height int
}

// PrivacyMaskConfig holds TP-Link `cover` module privacy mask settings.
type PrivacyMaskConfig struct {
	Enabled       bool
	MaxRegions    int
	Regions       []PrivacyRegion
	PrevRegionIDs []string // existing region IDs to remove when falling back to del_regions/add_regions
	SkipRegions   bool     // when true, SetPrivacyMask toggles cover.cover.enabled only
}

// AudioConfig holds TP-Link `audio_config` (`microphone` + `speaker`) settings.
type AudioConfig struct {
	MicEnabled      bool
	MicVolume       int
	MicMute         bool
	NoiseCancelling bool
	EncodeType      string // "G711alaw" | "G711ulaw" | "AAC"
	SampleRate      int
	Bitrate         int
	InputType       string // "Mic" | "LineIn"
	SpeakerVolume   int
	SpeakerMute     bool
}

// MotionRegion represents one motion detection zone in TP-Link's `0..10000` space.
type MotionRegion struct {
	X      int
	Y      int
	Width  int
	Height int
}

// MotionConfig holds TP-Link `motion_detection` settings.
type MotionConfig struct {
	Enabled            bool
	Sensitivity        string // "low" | "medium" | "high"
	DigitalSensitivity int    // 0..100
	Regions            []MotionRegion
	RecordTrigger      bool
	PushNotify         bool
	SoundAlarm         bool
	EmailNotify        bool
}

// SMDConfig aggregates Tapo/VIGI smart detection modules (`people_detection`,
// `vehicle_detection`, `pet_detection`).
type SMDConfig struct {
	Supported        bool
	HumanSupported   bool
	VehicleSupported bool
	PetSupported     bool
	Enabled          bool
	Human            bool
	Vehicle          bool
	Pet              bool
	Sensitivity      string // "low" | "medium" | "high"
}

// DeterrenceConfig aggregates active deterrence siren (`msg_alarm`) and spotlight
// (`white_lamp_config` / `led`).
type DeterrenceConfig struct {
	SupportedLight   bool
	SupportedSpeaker bool
	LightOn          bool
	SpeakerOn        bool
	AlarmMode        []string
	AlarmType        string
	LightDuration    int
}

// ExceptionItem represents one system exception alarm rule.
type ExceptionItem struct {
	Type           string
	Enabled        bool
	AudibleWarning bool
	NotifyCenter   bool
	MonitorWarning bool
	AlarmOut       bool
	Email          bool
}

func (c *Client) streamSectionName(ch0, stream int) string {
	base := "main"
	if stream > 0 {
		base = "minor"
	}
	if c.IsNVR() && ch0 > 0 {
		return fmt.Sprintf("chn%d_%s", ch0+1, base)
	}
	return base
}

func (c *Client) channelParamSpec(ch0 int, spec map[string]any) map[string]any {
	if c.IsNVR() && ch0 >= 0 {
		out := make(map[string]any, len(spec)+1)
		for k, v := range spec {
			out[k] = v
		}
		out["channel"] = ch0 + 1
		return out
	}
	return spec
}

// GetVideoCapability reads encoder ceilings from `video_capability`.
func (c *Client) GetVideoCapability(ctx context.Context, ch0, stream int) (VideoCapability, error) {
	if err := c.ensureAuth(ctx); err != nil {
		return VideoCapability{}, err
	}
	if c.IsONVIFOnly() {
		ob, err := c.getONVIF(ctx)
		if err != nil {
			return VideoCapability{}, err
		}
		opts, err := ob.GetVideoEncoderOptions(ctx, ch0, stream)
		if err != nil {
			return VideoCapability{}, err
		}
		capOut := VideoCapability{
			MaxFPS:      opts.MaxFPS,
			EncodeTypes: append([]string(nil), opts.Codecs...),
		}
		for _, r := range opts.Resolutions {
			if r.Width > 0 && r.Height > 0 {
				capOut.Resolutions = append(capOut.Resolutions, fmt.Sprintf("%dx%d", r.Width, r.Height))
			}
		}
		return capOut, nil
	}

	sec := "main"
	if stream > 0 {
		sec = "minor"
	}
	raw, err := c.DSGet(ctx, "video_capability", c.channelParamSpec(ch0, map[string]any{
		"name": []string{sec},
	}))
	if err != nil {
		return VideoCapability{}, err
	}
	mod, err := decodeSectionMap(raw, "video_capability")
	if err != nil {
		return VideoCapability{}, err
	}
	sub, _ := mod[sec].(map[string]any)
	if sub == nil {
		// Try channel-prefixed section name if NVR returned one.
		sub, _ = mod[c.streamSectionName(ch0, stream)].(map[string]any)
	}
	if sub == nil {
		return VideoCapability{}, fmt.Errorf("tplink video_capability.%s missing: %w", sec, ErrUnsupported)
	}

	out := VideoCapability{}
	if arr, ok := sub["resolutions"].([]any); ok {
		for _, item := range arr {
			if s := anyToString(item); s != "" {
				w, h := parseResolutionStr(s)
				if w > 0 && h > 0 {
					out.Resolutions = append(out.Resolutions, fmt.Sprintf("%dx%d", w, h))
				}
			}
		}
	}
	if arr, ok := sub["frame_rates"].([]any); ok {
		for _, item := range arr {
			if fps := parseTPLinkFPS(item); fps > 0 {
				out.FrameRates = append(out.FrameRates, fps)
				if fps > out.MaxFPS {
					out.MaxFPS = fps
				}
			}
		}
	}
	if arr, ok := sub["bitrates"].([]any); ok {
		for _, item := range arr {
			if br := anyToInt(item); br > 0 {
				out.Bitrates = append(out.Bitrates, br)
			}
		}
	}
	if arr, ok := sub["encode_types"].([]any); ok {
		for _, item := range arr {
			if enc := normalizeCodec(anyToString(item)); enc != "" {
				out.EncodeTypes = append(out.EncodeTypes, enc)
			}
		}
	}
	if _, hasSmart := sub["smart_codec"]; hasSmart {
		out.SmartCodecSupported = true
	}
	return out, nil
}

func parseStreamSection(ch0, stream int, sec map[string]any) StreamInfo {
	w, h := parseResolutionStr(anyToString(sec["resolution"]))
	if w == 0 {
		w = anyToInt(sec["width"])
	}
	if h == 0 {
		h = anyToInt(sec["height"])
	}
	brType := strings.ToUpper(anyToString(sec["bitrate_type"]))
	if brType != "CBR" && brType != "VBR" {
		if brType == "" {
			brType = "CBR"
		}
	}
	comp := normalizeCodec(anyToString(sec["encode_type"]))
	if comp == "" {
		comp = normalizeCodec(anyToString(sec["codec"]))
	}
	if comp == "" {
		comp = "H.264"
	}
	gop := anyToInt(sec["gop"])
	if gop == 0 {
		gop = anyToInt(sec["iframe_interval"])
	}
	return StreamInfo{
		Channel:        ch0 + 1,
		Stream:         stream,
		Width:          w,
		Height:         h,
		FPS:            parseTPLinkFPS(sec["frame_rate"]),
		Compression:    comp,
		Profile:        anyToString(sec["quality"]),
		SmartCodec:     parseTPLinkBool(sec["smart_codec"]),
		GOP:            gop,
		BitRate:        anyToInt(sec["bitrate"]),
		BitRateControl: brType,
	}
}

// GetStreamInfo reads video stream settings for 0-based channel and stream (0=main, 1=sub).
func (c *Client) GetStreamInfo(ctx context.Context, ch0, stream int) (StreamInfo, error) {
	if err := c.ensureAuth(ctx); err != nil {
		return StreamInfo{}, err
	}
	if c.IsONVIFOnly() {
		ob, err := c.getONVIF(ctx)
		if err != nil {
			return StreamInfo{}, err
		}
		return ob.GetStreamInfo(ctx, ch0, stream)
	}

	secName := "main"
	if stream > 0 {
		secName = "minor"
	}
	raw, err := c.DSGet(ctx, "video", c.channelParamSpec(ch0, map[string]any{
		"name": []string{secName},
	}))
	if err != nil {
		return StreamInfo{}, err
	}
	mod, err := decodeSectionMap(raw, "video")
	if err != nil {
		return StreamInfo{}, err
	}
	sub, _ := mod[secName].(map[string]any)
	if sub == nil {
		sub, _ = mod[c.streamSectionName(ch0, stream)].(map[string]any)
	}
	if sub == nil {
		return StreamInfo{}, fmt.Errorf("tplink video.%s missing: %w", secName, ErrUnsupported)
	}
	info := parseStreamSection(ch0, stream, sub)

	// Best-effort enrich audio codec on main stream.
	if aud, aerr := c.GetAudioConfig(ctx, ch0); aerr == nil {
		info.AudioEnable = aud.MicEnabled && !aud.MicMute
		info.AudioCodec = normalizeAudioCodec(aud.EncodeType)
	}
	return info, nil
}

// ProbeAll enumerates all active video streams across the device (standalone IPC
// main+minor or VIGI NVR multi-channel roster).
func (c *Client) ProbeAll(ctx context.Context) ([]StreamInfo, error) {
	if err := c.ensureAuth(ctx); err != nil {
		return nil, err
	}
	if c.IsONVIFOnly() {
		ob, err := c.getONVIF(ctx)
		if err != nil {
			return nil, err
		}
		return ob.ProbeStreams(ctx)
	}

	// Best-effort detect NVR via GetDeviceInfo if not already cached.
	if _, err := c.GetDeviceInfo(ctx); err == nil && c.IsNVR() {
		if chs, cerr := c.GetNVRChannels(ctx); cerr == nil && len(chs) > 0 {
			out := make([]StreamInfo, 0, len(chs)*2)
			for _, ch := range chs {
				if !ch.Enable && ch.IP == "" {
					continue
				}
				foundAny := false
				for _, s := range []int{0, 1} {
					si, serr := c.GetStreamInfo(ctx, ch.Channel, s)
					if serr == nil {
						if si.Name == "" {
							si.Name = ch.Name
						}
						out = append(out, si)
						foundAny = true
					}
				}
				if !foundAny {
					out = append(out, StreamInfo{
						Channel:     ch.Channel + 1,
						Stream:      0,
						BitRate:     ch.BitrateKbps,
						Name:        ch.Name,
						Compression: "H.265",
					})
				}
			}
			if len(out) > 0 {
				return out, nil
			}
		}
	}

	raw, err := c.DSGet(ctx, "video", map[string]any{
		"name": []string{"main", "minor"},
	})
	if err != nil {
		return nil, err
	}
	mod, err := decodeSectionMap(raw, "video")
	if err != nil {
		return nil, err
	}

	var audEnabled bool
	var audCodec string
	if aud, aerr := c.GetAudioConfig(ctx, 0); aerr == nil {
		audEnabled = aud.MicEnabled && !aud.MicMute
		audCodec = normalizeAudioCodec(aud.EncodeType)
	}
	chName, osdLines, _, _, _ := c.GetChannelOSD(ctx, 0)

	out := make([]StreamInfo, 0, 2)
	for s, key := range []string{"main", "minor"} {
		if sub, ok := mod[key].(map[string]any); ok {
			si := parseStreamSection(0, s, sub)
			si.AudioEnable = audEnabled
			si.AudioCodec = audCodec
			if s == 0 {
				si.Name = chName
				si.OSDLines = osdLines
			}
			out = append(out, si)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("tplink ProbeAll: no video streams returned: %w", ErrUnsupported)
	}
	return out, nil
}

// SetStreamConfig applies mutations to `video.main` or `video.minor` via GET-modify-SET.
func (c *Client) SetStreamConfig(ctx context.Context, ch0, stream int, mutate func(*StreamInfo)) error {
	if err := c.ensureAuth(ctx); err != nil {
		return err
	}
	if c.IsONVIFOnly() {
		cur, err := c.GetStreamInfo(ctx, ch0, stream)
		if err != nil {
			return err
		}
		if mutate != nil {
			mutate(&cur)
		}
		ob, err := c.getONVIF(ctx)
		if err != nil {
			return err
		}
		fps := float64(cur.FPS)
		cbr := strings.EqualFold(cur.BitRateControl, "CBR")
		return ob.SetVideoEncoder(ctx, ch0, stream, ONVIFVideoEncoderUpdate{
			Encoding:    &cur.Compression,
			Width:       &cur.Width,
			Height:      &cur.Height,
			FPS:         &fps,
			BitrateKbps: &cur.BitRate,
			ConstantBR:  &cbr,
			GovLength:   &cur.GOP,
		})
	}

	cur, err := c.GetStreamInfo(ctx, ch0, stream)
	if err != nil {
		return err
	}
	if mutate != nil {
		mutate(&cur)
	}

	secName := "main"
	if stream > 0 {
		secName = "minor"
	}
	fields := map[string]any{}
	if cur.Width > 0 && cur.Height > 0 {
		fields["resolution"] = fmt.Sprintf("%d*%d", cur.Width, cur.Height)
	}
	if cur.FPS > 0 {
		fields["frame_rate"] = strconv.Itoa(cur.FPS)
	}
	if cur.BitRate > 0 {
		fields["bitrate"] = strconv.Itoa(cur.BitRate)
	}
	if cur.BitRateControl != "" {
		fields["bitrate_type"] = strings.ToLower(cur.BitRateControl)
	}
	if cur.Compression != "" {
		fields["encode_type"] = denormCodecStok(cur.Compression)
	}
	fields["smart_codec"] = formatTPLinkOnOff(cur.SmartCodec)
	if cur.GOP > 0 {
		fields["gop"] = strconv.Itoa(cur.GOP)
	}

	spec := map[string]any{
		secName: fields,
	}
	_, err = c.DSSet(ctx, "video", c.channelParamSpec(ch0, spec))
	return err
}

// Snapshot captures a JPEG frame via Plane 1 `do` snapshot (if supported), Plane 2
// ONVIF GetSnapshotUri, or a 1-frame RTSP capture fallback.
func (c *Client) Snapshot(ctx context.Context, ch0, stream int) ([]byte, error) {
	_ = c.ensureAuth(ctx)

	if c.IsStokAuthed() {
		if jpg, err := c.snapshotStok(ctx, ch0, stream); err == nil && len(jpg) > 100 {
			return jpg, nil
		}
	}
	if ob, err := c.getONVIF(ctx); err == nil && ob != nil {
		if jpg, oerr := ob.GetSnapshot(ctx, ch0, stream); oerr == nil && len(jpg) > 100 {
			return jpg, nil
		}
	}
	return c.snapshotRTSP(ctx, ch0, stream)
}

func (c *Client) snapshotStok(ctx context.Context, ch0, stream int) ([]byte, error) {
	raw, err := c.DSDo(ctx, "system", c.channelParamSpec(ch0, map[string]any{
		"get_snapshot": map[string]any{
			"stream": stream + 1,
		},
	}))
	if err != nil {
		return nil, err
	}
	mod, err := decodeSectionMap(raw, "system")
	if err != nil {
		return nil, err
	}
	var b64 string
	if sub, ok := mod["get_snapshot"].(map[string]any); ok {
		b64 = anyToString(sub["image"])
		if b64 == "" {
			b64 = anyToString(sub["data"])
		}
		if b64 == "" {
			b64 = anyToString(sub["snapshot"])
		}
	}
	if b64 == "" {
		b64 = anyToString(mod["image"])
	}
	if b64 == "" {
		return nil, ErrUnsupported
	}
	jpg, err := base64.StdEncoding.DecodeString(strings.TrimSpace(b64))
	if err != nil || len(jpg) < 4 || jpg[0] != 0xff || jpg[1] != 0xd8 {
		return nil, ErrUnsupported
	}
	return jpg, nil
}

func (c *Client) snapshotRTSP(ctx context.Context, ch0, stream int) ([]byte, error) {
	ffmpegBin, err := exec.LookPath("ffmpeg")
	if err != nil {
		return nil, fmt.Errorf("tplink snapshot: ffmpeg not found: %w", err)
	}
	c.mu.Lock()
	host, rtspPort, user, cred, isNVR := c.host, c.rtspPort, c.username, c.password, c.isNVR
	c.mu.Unlock()
	if rtspPort <= 0 {
		rtspPort = DefaultRTSPPort
	}
	rtspURL := BuildRTSPLiveURL(host, rtspPort, user, cred, isNVR, ch0+1, stream)
	sctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(sctx, ffmpegBin,
		"-nostdin", "-loglevel", "error",
		"-rtsp_transport", "tcp",
		"-i", rtspURL,
		"-frames:v", "1",
		"-f", "image2",
		"-c:v", "mjpeg",
		"-q:v", "4",
		"pipe:1",
	).Output()
	if err != nil {
		return nil, fmt.Errorf("tplink RTSP snapshot ch=%d: %w", ch0+1, err)
	}
	if len(out) < 100 || out[0] != 0xff || out[1] != 0xd8 {
		return nil, fmt.Errorf("tplink RTSP snapshot ch=%d returned invalid JPEG", ch0+1)
	}
	return out, nil
}

// GetImageConfig reads ISP parameters from `image` (`common` + `switch`).
func (c *Client) GetImageConfig(ctx context.Context, ch0 int) (ImageConfig, error) {
	raw, err := c.DSGet(ctx, "image", c.channelParamSpec(ch0, map[string]any{
		"name": []string{"common", "switch"},
	}))
	if err != nil {
		return ImageConfig{}, err
	}
	mod, err := decodeSectionMap(raw, "image")
	if err != nil {
		return ImageConfig{}, err
	}
	out := ImageConfig{
		Luma:         50,
		Contrast:     50,
		Chroma:       50,
		Sharpness:    50,
		Hue:          50,
		DayNightMode: "auto",
		WBType:       "auto",
		ExpType:      "auto",
		Antiflicker:  "50Hz",
	}
	if cm, ok := mod["common"].(map[string]any); ok {
		if _, ok := cm["luma"]; ok {
			out.Luma = anyToInt(cm["luma"])
		}
		if _, ok := cm["contrast"]; ok {
			out.Contrast = anyToInt(cm["contrast"])
		}
		if _, ok := cm["chroma"]; ok {
			out.Chroma = anyToInt(cm["chroma"])
		}
		if _, ok := cm["sharpness"]; ok {
			out.Sharpness = anyToInt(cm["sharpness"])
		}
		if _, ok := cm["hue"]; ok {
			out.Hue = anyToInt(cm["hue"])
		}
		if s := anyToString(cm["inf_type"]); s != "" {
			out.DayNightMode = s
		}
		if s := anyToString(cm["wb_type"]); s != "" {
			out.WBType = s
		}
		if _, ok := cm["wb_r_gain"]; ok {
			out.WBRed = anyToInt(cm["wb_r_gain"])
		}
		if _, ok := cm["wb_b_gain"]; ok {
			out.WBBlue = anyToInt(cm["wb_b_gain"])
		}
		if s := anyToString(cm["exp_type"]); s != "" {
			out.ExpType = s
		}
		if s := anyToString(cm["antiflicker"]); s != "" {
			out.Antiflicker = s
		}
		if s := anyToString(cm["dnr_type"]); s != "" {
			out.DNRType = s
		}
		if _, ok := cm["dnr_level"]; ok {
			out.DNRLevel = anyToInt(cm["dnr_level"])
		}
	}
	if sw, ok := mod["switch"].(map[string]any); ok {
		if s := anyToString(sw["flip_type"]); s != "" {
			out.FlipType = s
		}
		if s := anyToString(sw["mirror_type"]); s != "" {
			out.MirrorType = s
		}
		if s := anyToString(sw["rotate_type"]); s != "" {
			out.RotateType = s
		}
		if s := anyToString(sw["wdr"]); s != "" {
			out.WDR = s
		}
		if _, ok := sw["wdr_level"]; ok {
			out.WDRLevel = anyToInt(sw["wdr_level"])
		}
		if s := anyToString(sw["hlc"]); s != "" {
			out.HLC = s
		}
		if s := anyToString(sw["blc"]); s != "" {
			out.BLC = s
		}
		if s := anyToString(sw["day_night_mode"]); s != "" {
			out.DayNightMode = s
		}
		if s := anyToString(sw["night_vision_mode"]); s != "" {
			out.NightVisionMode = s
		}
		if s := anyToString(sw["wb_type"]); s != "" {
			out.WBType = s
		}
		if s := anyToString(sw["exp_type"]); s != "" {
			out.ExpType = s
		}
		if s := anyToString(sw["smart_ir"]); s != "" {
			out.SmartIR = s
		}
		if _, ok := sw["smart_ir_level"]; ok {
			out.SmartIRLevel = anyToInt(sw["smart_ir_level"])
		}
		if s := anyToString(sw["antiflicker"]); s != "" {
			out.Antiflicker = s
		}
		if s := anyToString(sw["defog"]); s != "" {
			out.Defog = s
		}
		if _, ok := sw["defog_level"]; ok {
			out.DefogLevel = anyToInt(sw["defog_level"])
		}
	}
	return out, nil
}

// SetImageConfig writes ISP settings to `image` (`common` + `switch`).
func (c *Client) SetImageConfig(ctx context.Context, ch0 int, cfg ImageConfig) error {
	common := map[string]any{
		"luma":      strconv.Itoa(cfg.Luma),
		"contrast":  strconv.Itoa(cfg.Contrast),
		"chroma":    strconv.Itoa(cfg.Chroma),
		"sharpness": strconv.Itoa(cfg.Sharpness),
	}
	if cfg.Hue > 0 {
		common["hue"] = strconv.Itoa(cfg.Hue)
	}
	if cfg.WBType != "" {
		common["wb_type"] = cfg.WBType
	}
	if cfg.WBRed > 0 {
		common["wb_r_gain"] = strconv.Itoa(cfg.WBRed)
	}
	if cfg.WBBlue > 0 {
		common["wb_b_gain"] = strconv.Itoa(cfg.WBBlue)
	}
	if cfg.ExpType != "" {
		common["exp_type"] = cfg.ExpType
	}
	if cfg.Antiflicker != "" {
		common["antiflicker"] = cfg.Antiflicker
	}
	if cfg.DNRType != "" {
		common["dnr_type"] = cfg.DNRType
		common["dnr_level"] = strconv.Itoa(cfg.DNRLevel)
	}

	sw := map[string]any{}
	if cfg.FlipType != "" {
		sw["flip_type"] = cfg.FlipType
	}
	if cfg.MirrorType != "" {
		sw["mirror_type"] = cfg.MirrorType
	}
	if cfg.RotateType != "" {
		sw["rotate_type"] = cfg.RotateType
	}
	if cfg.WDR != "" {
		sw["wdr"] = cfg.WDR
		if cfg.WDRLevel > 0 {
			sw["wdr_level"] = strconv.Itoa(cfg.WDRLevel)
		}
	}
	if cfg.HLC != "" {
		sw["hlc"] = cfg.HLC
	}
	if cfg.BLC != "" {
		sw["blc"] = cfg.BLC
	}
	if cfg.DayNightMode != "" {
		sw["day_night_mode"] = cfg.DayNightMode
	}
	if cfg.NightVisionMode != "" {
		sw["night_vision_mode"] = cfg.NightVisionMode
	}
	if cfg.SmartIR != "" {
		sw["smart_ir"] = cfg.SmartIR
		if cfg.SmartIRLevel > 0 {
			sw["smart_ir_level"] = strconv.Itoa(cfg.SmartIRLevel)
		}
	}
	if cfg.Defog != "" {
		sw["defog"] = cfg.Defog
		if cfg.DefogLevel > 0 {
			sw["defog_level"] = strconv.Itoa(cfg.DefogLevel)
		}
	}

	_, err := c.DSSet(ctx, "image", c.channelParamSpec(ch0, map[string]any{
		"common": common,
		"switch": sw,
	}))
	return err
}

// GetOSDConfig reads TP-Link `osd` configuration (`logo`, `date`, `week`, `font`, `label_info_1..3`).
func (c *Client) GetOSDConfig(ctx context.Context, ch0 int) (OSDConfig, error) {
	raw, err := c.DSGet(ctx, "osd", c.channelParamSpec(ch0, map[string]any{
		"name":  []string{"logo", "date", "week", "font"},
		"table": []string{"label_info"},
	}))
	if err != nil {
		return OSDConfig{}, err
	}
	mod, err := decodeSectionMap(raw, "osd")
	if err != nil {
		return OSDConfig{}, err
	}
	out := OSDConfig{
		DateFormat: "YYYY-MM-DD",
		FontSize:   "auto",
	}
	if logo, ok := mod["logo"].(map[string]any); ok {
		out.LogoEnabled = parseTPLinkBool(logo["enabled"])
		out.LogoX = anyToInt(logo["x_coor"])
		out.LogoY = anyToInt(logo["y_coor"])
	}
	if date, ok := mod["date"].(map[string]any); ok {
		out.DateEnabled = parseTPLinkBool(date["enabled"])
		out.DateX = anyToInt(date["x_coor"])
		out.DateY = anyToInt(date["y_coor"])
		if df := anyToString(date["date_format"]); df != "" {
			out.DateFormat = df
		}
		if tf := strings.ToLower(anyToString(date["time_format"])); strings.Contains(tf, "12") {
			out.Hour12 = true
		}
	}
	if wk, ok := mod["week"].(map[string]any); ok {
		out.WeekEnabled = parseTPLinkBool(wk["enabled"])
	}
	if fnt, ok := mod["font"].(map[string]any); ok {
		if sz := anyToString(fnt["size"]); sz != "" {
			out.FontSize = sz
		}
	}

	addLabel := func(key string, m map[string]any) {
		out.Labels = append(out.Labels, OSDLabel{
			Key:     key,
			Enabled: parseTPLinkBool(m["enabled"]),
			Text:    anyToString(m["text"]),
			X:       anyToInt(m["x_coor"]),
			Y:       anyToInt(m["y_coor"]),
		})
	}
	if tbl, ok := mod["label_info"].([]any); ok {
		for idx, entry := range tbl {
			if em, ok := entry.(map[string]any); ok {
				if _, hasText := em["text"]; hasText {
					addLabel(fmt.Sprintf("label_info_%d", idx+1), em)
					continue
				}
				// Tapo wraps entries as [{"label_info_1": {...}}, ...]
				keys := make([]string, 0, len(em))
				for k := range em {
					keys = append(keys, k)
				}
				sort.Strings(keys)
				for _, k := range keys {
					if inner, ok := em[k].(map[string]any); ok {
						addLabel(k, inner)
					}
				}
			}
		}
	}
	// Also pick up direct keys label_info_1..3 if firmware flattens them.
	if len(out.Labels) == 0 {
		for _, key := range []string{"label_info_1", "label_info_2", "label_info_3"} {
			if lm, ok := mod[key].(map[string]any); ok {
				addLabel(key, lm)
			}
		}
	}
	return out, nil
}

// SetOSDConfig writes TP-Link `osd` configuration.
func (c *Client) SetOSDConfig(ctx context.Context, ch0 int, cfg OSDConfig) error {
	spec := map[string]any{
		"logo": map[string]any{
			"enabled": formatTPLinkOnOff(cfg.LogoEnabled),
			"x_coor":  strconv.Itoa(cfg.LogoX),
			"y_coor":  strconv.Itoa(cfg.LogoY),
		},
		"date": map[string]any{
			"enabled":     formatTPLinkOnOff(cfg.DateEnabled),
			"x_coor":      strconv.Itoa(cfg.DateX),
			"y_coor":      strconv.Itoa(cfg.DateY),
			"date_format": cfg.DateFormat,
			"time_format": func() string {
				if cfg.Hour12 {
					return "12"
				}
				return "24"
			}(),
		},
		"week": map[string]any{
			"enabled": formatTPLinkOnOff(cfg.WeekEnabled),
		},
	}
	if cfg.FontSize != "" {
		spec["font"] = map[string]any{"size": cfg.FontSize}
	}
	for i, lbl := range cfg.Labels {
		key := lbl.Key
		if key == "" {
			key = fmt.Sprintf("label_info_%d", i+1)
		}
		spec[key] = map[string]any{
			"enabled": formatTPLinkOnOff(lbl.Enabled),
			"text":    lbl.Text,
			"x_coor":  strconv.Itoa(lbl.X),
			"y_coor":  strconv.Itoa(lbl.Y),
		}
	}
	_, err := c.DSSet(ctx, "osd", c.channelParamSpec(ch0, spec))
	return err
}

// GetChannelOSD returns channel name, OSD text lines, per-line enable state, and support flag.
func (c *Client) GetChannelOSD(ctx context.Context, ch0 int) (name string, lines []string, enabled []bool, supported bool, err error) {
	osd, err := c.GetOSDConfig(ctx, ch0)
	if err != nil {
		return "", nil, nil, false, err
	}
	for _, l := range osd.Labels {
		lines = append(lines, l.Text)
		enabled = append(enabled, l.Enabled)
		if name == "" && l.Text != "" {
			name = l.Text
		}
	}
	if name == "" {
		if info, ierr := c.GetDeviceInfo(ctx); ierr == nil {
			if info.Alias != "" {
				name = info.Alias
			} else {
				name = info.Name
			}
		}
	}
	return name, lines, enabled, true, nil
}

// SetChannelName updates the first OSD label (and device alias on IPC ch=0).
func (c *Client) SetChannelName(ctx context.Context, ch0 int, name string) error {
	osd, err := c.GetOSDConfig(ctx, ch0)
	if err != nil {
		return err
	}
	if len(osd.Labels) == 0 {
		osd.Labels = []OSDLabel{{Key: "label_info_1", Enabled: strings.TrimSpace(name) != "", Text: name, X: 0, Y: 500}}
	} else {
		osd.Labels[0].Text = name
		osd.Labels[0].Enabled = strings.TrimSpace(name) != ""
	}
	if err := c.SetOSDConfig(ctx, ch0, osd); err != nil {
		return err
	}
	if ch0 == 0 && !c.IsNVR() {
		_, _ = c.DSSet(ctx, "system", map[string]any{
			"sys": map[string]any{
				"dev_alias": name,
			},
		})
	}
	return nil
}

// SetOSDLines updates up to 3 OSD custom text slots (`label_info_1..3`).
func (c *Client) SetOSDLines(ctx context.Context, ch0 int, lines []string, enabled []bool) (int, error) {
	osd, err := c.GetOSDConfig(ctx, ch0)
	if err != nil {
		return 0, err
	}
	maxSlots := 3
	if len(osd.Labels) > maxSlots {
		maxSlots = len(osd.Labels)
	}
	for len(osd.Labels) < maxSlots {
		idx := len(osd.Labels) + 1
		osd.Labels = append(osd.Labels, OSDLabel{
			Key: fmt.Sprintf("label_info_%d", idx),
			X:   0,
			Y:   idx * 500,
		})
	}
	applied := 0
	for i := 0; i < len(lines) && i < maxSlots; i++ {
		en := strings.TrimSpace(lines[i]) != ""
		if i < len(enabled) {
			en = enabled[i]
		}
		osd.Labels[i].Text = lines[i]
		osd.Labels[i].Enabled = en
		applied++
	}
	if err := c.SetOSDConfig(ctx, ch0, osd); err != nil {
		return 0, err
	}
	return applied, nil
}

// GetPrivacyMask reads TP-Link `cover` module privacy mask settings.
func (c *Client) GetPrivacyMask(ctx context.Context, ch0 int) (PrivacyMaskConfig, error) {
	raw, err := c.DSGet(ctx, "cover", c.channelParamSpec(ch0, map[string]any{
		"name":  []string{"cover"},
		"table": []string{"region_info"},
	}))
	if err != nil {
		return PrivacyMaskConfig{}, err
	}
	mod, err := decodeSectionMap(raw, "cover")
	if err != nil {
		return PrivacyMaskConfig{}, err
	}
	out := PrivacyMaskConfig{MaxRegions: 4}
	if cov, ok := mod["cover"].(map[string]any); ok {
		out.Enabled = parseTPLinkBool(cov["enabled"])
		if mx := anyToInt(cov["max_regions"]); mx > 0 {
			out.MaxRegions = mx
		} else if mx := anyToInt(cov["max_num"]); mx > 0 {
			out.MaxRegions = mx
		}
	}
	parseReg := func(id string, m map[string]any) {
		if id == "" {
			id = anyToString(m["id"])
		}
		r := PrivacyRegion{
			ID:     id,
			X:      anyToInt(m["x_coor"]),
			Y:      anyToInt(m["y_coor"]),
			Width:  anyToInt(m["width"]),
			Height: anyToInt(m["height"]),
		}
		if r.Width > 0 && r.Height > 0 {
			out.Regions = append(out.Regions, r)
		}
	}
	switch tbl := mod["region_info"].(type) {
	case []any:
		for i, entry := range tbl {
			if em, ok := entry.(map[string]any); ok {
				if _, hasW := em["width"]; hasW {
					id := anyToString(em["id"])
					if id == "" {
						id = fmt.Sprintf("region_info_%d", i+1)
					}
					parseReg(id, em)
					continue
				}
				keys := make([]string, 0, len(em))
				for k := range em {
					keys = append(keys, k)
				}
				sort.Strings(keys)
				for _, k := range keys {
					if inner, ok := em[k].(map[string]any); ok {
						parseReg(k, inner)
					}
				}
			}
		}
	case map[string]any:
		keys := make([]string, 0, len(tbl))
		for k := range tbl {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if inner, ok := tbl[k].(map[string]any); ok {
				parseReg(k, inner)
			}
		}
	}
	return out, nil
}

func formatTPLinkPrivacyRegions(regions []PrivacyRegion) []map[string]any {
	out := make([]map[string]any, 0, len(regions))
	for i, r := range regions {
		id := strings.TrimSpace(r.ID)
		if id == "" {
			id = strconv.Itoa(i + 1)
		}
		out = append(out, map[string]any{
			"id":     id,
			"x_coor": strconv.Itoa(r.X),
			"y_coor": strconv.Itoa(r.Y),
			"width":  strconv.Itoa(r.Width),
			"height": strconv.Itoa(r.Height),
		})
	}
	return out
}

// DeletePrivacyRegions removes privacy mask regions by ID via `method: "do"`
// (`cover.del_regions.region_info`), used on Tapo/VIGI firmwares that manage
// `region_info` table rows via action RPCs rather than inline `set`.
func (c *Client) DeletePrivacyRegions(ctx context.Context, ch0 int, ids []string) error {
	clean := make([]string, 0, len(ids))
	for _, id := range ids {
		if s := strings.TrimSpace(id); s != "" {
			clean = append(clean, s)
		}
	}
	if len(clean) == 0 {
		return nil
	}
	_, err := c.DSDo(ctx, "cover", c.channelParamSpec(ch0, map[string]any{
		"del_regions": map[string]any{
			"region_info": clean,
		},
	}))
	return err
}

// AddPrivacyRegions adds privacy mask regions via `method: "do"`
// (`cover.add_regions.region_info`) in TP-Link's 0..10000 top-left coordinate space.
func (c *Client) AddPrivacyRegions(ctx context.Context, ch0 int, regions []PrivacyRegion) error {
	if len(regions) == 0 {
		return nil
	}
	_, err := c.DSDo(ctx, "cover", c.channelParamSpec(ch0, map[string]any{
		"add_regions": map[string]any{
			"region_info": formatTPLinkPrivacyRegions(regions),
		},
	}))
	return err
}

// SetPrivacyMask updates TP-Link `cover` enabled toggle and mask regions (0..10000).
// When SkipRegions is true, only `cover.cover.enabled` is written. Otherwise it
// first attempts full-list replacement via `method: "set"` and automatically falls
// back to `set(cover.enabled)` + `do(del_regions)` + `do(add_regions)` when
// firmware rejects inline `region_info` writes inside `set`.
func (c *Client) SetPrivacyMask(ctx context.Context, ch0 int, cfg PrivacyMaskConfig) error {
	if cfg.SkipRegions {
		_, err := c.DSSet(ctx, "cover", c.channelParamSpec(ch0, map[string]any{
			"cover": map[string]any{
				"enabled": formatTPLinkOnOff(cfg.Enabled),
			},
		}))
		return err
	}
	regions := formatTPLinkPrivacyRegions(cfg.Regions)
	_, err := c.DSSet(ctx, "cover", c.channelParamSpec(ch0, map[string]any{
		"cover": map[string]any{
			"enabled": formatTPLinkOnOff(cfg.Enabled),
		},
		"region_info": regions,
	}))
	if err == nil {
		return nil
	}
	if errors.Is(err, ErrAuthFailed) || errors.Is(err, ErrAccountLocked) || errors.Is(err, ErrAuthorityDenied) {
		return err
	}
	// Fallback for Tapo/VIGI firmwares that require `do` del_regions / add_regions.
	if _, serr := c.DSSet(ctx, "cover", c.channelParamSpec(ch0, map[string]any{
		"cover": map[string]any{
			"enabled": formatTPLinkOnOff(cfg.Enabled),
		},
	})); serr != nil {
		return err
	}
	delIDs := cfg.PrevRegionIDs
	if len(delIDs) == 0 {
		if cur, gerr := c.GetPrivacyMask(ctx, ch0); gerr == nil {
			for _, r := range cur.Regions {
				if r.ID != "" {
					delIDs = append(delIDs, r.ID)
				}
			}
		}
	}
	if len(delIDs) > 0 {
		if derr := c.DeletePrivacyRegions(ctx, ch0, delIDs); derr != nil {
			return derr
		}
	}
	if len(cfg.Regions) > 0 {
		if aerr := c.AddPrivacyRegions(ctx, ch0, cfg.Regions); aerr != nil {
			return aerr
		}
	}
	return nil
}

// GetLensMask reads Tapo/VIGI privacy shutter state (`lens_mask.lens_mask_info`).
func (c *Client) GetLensMask(ctx context.Context, ch0 int) (bool, error) {
	raw, err := c.DSGet(ctx, "lens_mask", c.channelParamSpec(ch0, map[string]any{
		"name": []string{"lens_mask_info"},
	}))
	if err != nil {
		return false, err
	}
	mod, err := decodeSectionMap(raw, "lens_mask")
	if err != nil {
		return false, err
	}
	if info, ok := mod["lens_mask_info"].(map[string]any); ok {
		return parseTPLinkBool(info["enabled"]), nil
	}
	return false, fmt.Errorf("tplink lens_mask_info missing: %w", ErrUnsupported)
}

// SetLensMask toggles Tapo/VIGI physical/software privacy lens mask.
func (c *Client) SetLensMask(ctx context.Context, ch0 int, enabled bool) error {
	_, err := c.DSSet(ctx, "lens_mask", c.channelParamSpec(ch0, map[string]any{
		"lens_mask_info": map[string]any{
			"enabled": formatTPLinkOnOff(enabled),
		},
	}))
	return err
}

// GetTargetTrack reads Tapo/VIGI PTZ auto-tracking state (`target_track.target_track_info`).
func (c *Client) GetTargetTrack(ctx context.Context, ch0 int) (bool, error) {
	raw, err := c.DSGet(ctx, "target_track", c.channelParamSpec(ch0, map[string]any{
		"name": []string{"target_track_info"},
	}))
	if err != nil {
		return false, err
	}
	mod, err := decodeSectionMap(raw, "target_track")
	if err != nil {
		return false, err
	}
	if info, ok := mod["target_track_info"].(map[string]any); ok {
		return parseTPLinkBool(info["enabled"]), nil
	}
	return false, fmt.Errorf("tplink target_track_info missing: %w", ErrUnsupported)
}

// SetTargetTrack toggles Tapo/VIGI PTZ auto-tracking (`target_track.target_track_info`).
func (c *Client) SetTargetTrack(ctx context.Context, ch0 int, enabled bool) error {
	_, err := c.DSSet(ctx, "target_track", c.channelParamSpec(ch0, map[string]any{
		"target_track_info": map[string]any{
			"enabled": formatTPLinkOnOff(enabled),
		},
	}))
	return err
}

// GetAudioConfig reads `audio_config` (`microphone` + `speaker`).
func (c *Client) GetAudioConfig(ctx context.Context, ch0 int) (AudioConfig, error) {
	raw, err := c.DSGet(ctx, "audio_config", c.channelParamSpec(ch0, map[string]any{
		"name": []string{"microphone", "speaker"},
	}))
	if err != nil {
		return AudioConfig{}, err
	}
	mod, err := decodeSectionMap(raw, "audio_config")
	if err != nil {
		return AudioConfig{}, err
	}
	out := AudioConfig{
		MicEnabled: true,
		EncodeType: "G711alaw",
		SampleRate: 8,
		InputType:  "Mic",
	}
	if mic, ok := mod["microphone"].(map[string]any); ok {
		if _, ok := mic["volume"]; ok {
			out.MicVolume = anyToInt(mic["volume"])
		}
		if _, ok := mic["mute"]; ok {
			out.MicMute = parseTPLinkBool(mic["mute"])
			out.MicEnabled = !out.MicMute
		}
		if _, ok := mic["enabled"]; ok {
			out.MicEnabled = parseTPLinkBool(mic["enabled"])
		}
		out.NoiseCancelling = parseTPLinkBool(mic["noise_cancelling"])
		if enc := anyToString(mic["encode_type"]); enc != "" {
			out.EncodeType = enc
		}
		if sr := anyToInt(mic["sampling_rate"]); sr > 0 {
			out.SampleRate = sr
		}
		if br := anyToInt(mic["bitrate"]); br > 0 {
			out.Bitrate = br
		}
		if inType := anyToString(mic["input_type"]); inType != "" {
			out.InputType = inType
		}
	}
	if spk, ok := mod["speaker"].(map[string]any); ok {
		if _, ok := spk["volume"]; ok {
			out.SpeakerVolume = anyToInt(spk["volume"])
		}
		if _, ok := spk["mute"]; ok {
			out.SpeakerMute = parseTPLinkBool(spk["mute"])
		}
	}
	return out, nil
}

// SetAudioConfig writes `audio_config` (`microphone` + `speaker`).
func (c *Client) SetAudioConfig(ctx context.Context, ch0 int, cfg AudioConfig) error {
	mic := map[string]any{
		"volume":           strconv.Itoa(cfg.MicVolume),
		"mute":             formatTPLinkOnOff(cfg.MicMute || !cfg.MicEnabled),
		"noise_cancelling": formatTPLinkOnOff(cfg.NoiseCancelling),
	}
	if cfg.EncodeType != "" {
		mic["encode_type"] = cfg.EncodeType
	}
	if cfg.SampleRate > 0 {
		mic["sampling_rate"] = strconv.Itoa(cfg.SampleRate)
	}
	if cfg.InputType != "" {
		mic["input_type"] = cfg.InputType
	}
	spk := map[string]any{
		"volume": strconv.Itoa(cfg.SpeakerVolume),
		"mute":   formatTPLinkOnOff(cfg.SpeakerMute),
	}
	_, err := c.DSSet(ctx, "audio_config", c.channelParamSpec(ch0, map[string]any{
		"microphone": mic,
		"speaker":    spk,
	}))
	return err
}

// GetMotionDetection reads `motion_detection` (`motion_det` + `region_info`).
func (c *Client) GetMotionDetection(ctx context.Context, ch0 int) (MotionConfig, error) {
	raw, err := c.DSGet(ctx, "motion_detection", c.channelParamSpec(ch0, map[string]any{
		"name":  []string{"motion_det"},
		"table": []string{"region_info"},
	}))
	if err != nil {
		return MotionConfig{}, err
	}
	mod, err := decodeSectionMap(raw, "motion_detection")
	if err != nil {
		return MotionConfig{}, err
	}
	out := MotionConfig{
		Sensitivity:        "medium",
		DigitalSensitivity: 50,
	}
	if md, ok := mod["motion_det"].(map[string]any); ok {
		out.Enabled = parseTPLinkBool(md["enabled"])
		if s := strings.ToLower(anyToString(md["sensitivity"])); s != "" {
			out.Sensitivity = s
		}
		if _, ok := md["digital_sensitivity"]; ok {
			out.DigitalSensitivity = anyToInt(md["digital_sensitivity"])
		} else {
			switch out.Sensitivity {
			case "low":
				out.DigitalSensitivity = 20
			case "high":
				out.DigitalSensitivity = 80
			default:
				out.DigitalSensitivity = 50
			}
		}
		out.RecordTrigger = parseTPLinkBool(md["record_trigger"])
		out.PushNotify = parseTPLinkBool(md["push_notify"])
		out.SoundAlarm = parseTPLinkBool(md["sound_alarm"])
		out.EmailNotify = parseTPLinkBool(md["email_notify"])
	}
	parseReg := func(m map[string]any) {
		r := MotionRegion{
			X:      anyToInt(m["x_coor"]),
			Y:      anyToInt(m["y_coor"]),
			Width:  anyToInt(m["width"]),
			Height: anyToInt(m["height"]),
		}
		if r.Width > 0 && r.Height > 0 {
			out.Regions = append(out.Regions, r)
		}
	}
	if tbl, ok := mod["region_info"].([]any); ok {
		for _, entry := range tbl {
			if em, ok := entry.(map[string]any); ok {
				if _, hasW := em["width"]; hasW {
					parseReg(em)
					continue
				}
				for _, v := range em {
					if inner, ok := v.(map[string]any); ok {
						parseReg(inner)
					}
				}
			}
		}
	}
	return out, nil
}

// SetMotionDetection writes `motion_detection` (`motion_det` + `region_info`).
func (c *Client) SetMotionDetection(ctx context.Context, ch0 int, cfg MotionConfig) error {
	md := map[string]any{
		"enabled":             formatTPLinkOnOff(cfg.Enabled),
		"sensitivity":         cfg.Sensitivity,
		"digital_sensitivity": strconv.Itoa(cfg.DigitalSensitivity),
		"record_trigger":      formatTPLinkOnOff(cfg.RecordTrigger),
		"push_notify":         formatTPLinkOnOff(cfg.PushNotify),
		"sound_alarm":         formatTPLinkOnOff(cfg.SoundAlarm),
		"email_notify":        formatTPLinkOnOff(cfg.EmailNotify),
	}
	regions := make([]map[string]any, 0, len(cfg.Regions))
	for _, r := range cfg.Regions {
		regions = append(regions, map[string]any{
			"x_coor": strconv.Itoa(r.X),
			"y_coor": strconv.Itoa(r.Y),
			"width":  strconv.Itoa(r.Width),
			"height": strconv.Itoa(r.Height),
		})
	}
	_, err := c.DSSet(ctx, "motion_detection", c.channelParamSpec(ch0, map[string]any{
		"motion_det":  md,
		"region_info": regions,
	}))
	return err
}

func (c *Client) getSmartDetectModule(ctx context.Context, ch0 int, module string) (enabled bool, sens string, supported bool, err error) {
	raw, err := c.DSGet(ctx, module, c.channelParamSpec(ch0, map[string]any{
		"name": []string{"detection"},
	}))
	if err != nil {
		if errors.Is(err, ErrUnsupported) {
			return false, "", false, nil
		}
		return false, "", false, err
	}
	mod, err := decodeSectionMap(raw, module)
	if err != nil {
		return false, "", false, nil
	}
	det, _ := mod["detection"].(map[string]any)
	if det == nil {
		return false, "", false, nil
	}
	return parseTPLinkBool(det["enabled"]), strings.ToLower(anyToString(det["sensitivity"])), true, nil
}

// GetSMDConfig queries Tapo/VIGI AI detection modules (`people_detection`,
// `vehicle_detection`, `pet_detection`).
func (c *Client) GetSMDConfig(ctx context.Context, ch0 int) (SMDConfig, error) {
	if err := c.ensureAuth(ctx); err != nil {
		return SMDConfig{}, err
	}
	if c.IsONVIFOnly() {
		return SMDConfig{}, fmt.Errorf("tplink SMD requires stok session: %w", ErrUnsupported)
	}
	out := SMDConfig{Sensitivity: "medium"}
	var firstHardErr error

	if en, s, sup, err := c.getSmartDetectModule(ctx, ch0, "people_detection"); err != nil {
		firstHardErr = err
	} else if sup {
		out.HumanSupported = true
		out.Human = en
		if s != "" {
			out.Sensitivity = s
		}
	}
	if en, s, sup, err := c.getSmartDetectModule(ctx, ch0, "vehicle_detection"); err != nil && firstHardErr == nil {
		firstHardErr = err
	} else if sup {
		out.VehicleSupported = true
		out.Vehicle = en
		if out.Sensitivity == "" && s != "" {
			out.Sensitivity = s
		}
	}
	if en, s, sup, err := c.getSmartDetectModule(ctx, ch0, "pet_detection"); err != nil && firstHardErr == nil {
		firstHardErr = err
	} else if sup {
		out.PetSupported = true
		out.Pet = en
		if out.Sensitivity == "" && s != "" {
			out.Sensitivity = s
		}
	}

	out.Supported = out.HumanSupported || out.VehicleSupported || out.PetSupported
	out.Enabled = out.Human || out.Vehicle || out.Pet
	if !out.Supported && firstHardErr != nil {
		return SMDConfig{}, firstHardErr
	}
	return out, nil
}

// SetSMDConfig updates `people_detection`, `vehicle_detection`, and `pet_detection`.
func (c *Client) SetSMDConfig(ctx context.Context, ch0 int, cfg SMDConfig) error {
	if err := c.ensureAuth(ctx); err != nil {
		return err
	}
	if c.IsONVIFOnly() {
		return fmt.Errorf("tplink SetSMD requires stok session: %w", ErrUnsupported)
	}
	sens := strings.ToLower(strings.TrimSpace(cfg.Sensitivity))
	if sens == "" {
		sens = "medium"
	}
	writeMod := func(module string, en bool) error {
		_, err := c.DSSet(ctx, module, c.channelParamSpec(ch0, map[string]any{
			"detection": map[string]any{
				"enabled":     formatTPLinkOnOff(en),
				"sensitivity": sens,
			},
		}))
		return err
	}
	updated := 0
	if cfg.HumanSupported {
		if err := writeMod("people_detection", cfg.Human); err != nil && !errors.Is(err, ErrUnsupported) {
			return err
		}
		updated++
	}
	if cfg.VehicleSupported {
		if err := writeMod("vehicle_detection", cfg.Vehicle); err != nil && !errors.Is(err, ErrUnsupported) {
			return err
		}
		updated++
	}
	if cfg.PetSupported {
		if err := writeMod("pet_detection", cfg.Pet); err != nil && !errors.Is(err, ErrUnsupported) {
			return err
		}
		updated++
	}
	if updated == 0 {
		return fmt.Errorf("tplink channel %d does not support people/vehicle/pet detection: %w", ch0+1, ErrUnsupported)
	}
	return nil
}

// GetDeterrence reads siren (`msg_alarm`) and spotlight (`white_lamp_config`/`led`) state.
func (c *Client) GetDeterrence(ctx context.Context, ch0 int) (DeterrenceConfig, error) {
	if err := c.ensureAuth(ctx); err != nil {
		return DeterrenceConfig{}, err
	}
	if c.IsONVIFOnly() {
		return DeterrenceConfig{}, fmt.Errorf("tplink deterrence requires stok session: %w", ErrUnsupported)
	}
	var out DeterrenceConfig
	secAlarm := fmt.Sprintf("chn%d_msg_alarm_info", ch0+1)

	if raw, err := c.DSGet(ctx, "msg_alarm", c.channelParamSpec(ch0, map[string]any{
		"name": []string{secAlarm},
	})); err == nil {
		if mod, derr := decodeSectionMap(raw, "msg_alarm"); derr == nil {
			sub, _ := mod[secAlarm].(map[string]any)
			if sub == nil {
				sub, _ = mod["chn1_msg_alarm_info"].(map[string]any)
			}
			if sub != nil {
				out.SupportedSpeaker = true
				out.SpeakerOn = parseTPLinkBool(sub["enabled"]) || parseTPLinkBool(sub["manual_alarm_status"])
				out.AlarmType = anyToString(sub["alarm_type"])
				if modes, ok := sub["alarm_mode"].([]any); ok {
					for _, m := range modes {
						if s := anyToString(m); s != "" {
							out.AlarmMode = append(out.AlarmMode, s)
							if strings.EqualFold(s, "light") {
								out.SupportedLight = true
							}
						}
					}
				}
			}
		}
	} else if errors.Is(err, ErrAuthorityDenied) {
		return DeterrenceConfig{}, err
	}

	if raw, err := c.DSGet(ctx, "white_lamp_config", c.channelParamSpec(ch0, map[string]any{
		"name": []string{"white_lamp_config"},
	})); err == nil {
		if mod, derr := decodeSectionMap(raw, "white_lamp_config"); derr == nil {
			if sub, ok := mod["white_lamp_config"].(map[string]any); ok {
				out.SupportedLight = true
				out.LightOn = parseTPLinkBool(sub["status"]) || parseTPLinkBool(sub["enabled"])
				out.LightDuration = anyToInt(sub["duration"])
			}
		}
	} else if rawLed, lerr := c.DSGet(ctx, "led", map[string]any{"name": []string{"config"}}); lerr == nil {
		if mod, derr := decodeSectionMap(rawLed, "led"); derr == nil {
			if sub, ok := mod["config"].(map[string]any); ok {
				out.SupportedLight = true
				out.LightOn = parseTPLinkBool(sub["enabled"])
			}
		}
	}

	return out, nil
}

// TriggerSiren starts or stops the Tapo/VIGI active deterrence siren (`msg_alarm.manual_msg_alarm`).
func (c *Client) TriggerSiren(ctx context.Context, ch0 int, enable bool) error {
	action := "stop"
	if enable {
		action = "start"
	}
	_, err := c.DSDo(ctx, "msg_alarm", c.channelParamSpec(ch0, map[string]any{
		"manual_msg_alarm": map[string]any{
			"action": action,
		},
	}))
	return err
}

// TriggerSpotlight enables or disables the active deterrence white light / spotlight.
func (c *Client) TriggerSpotlight(ctx context.Context, ch0 int, enable bool) error {
	_, err := c.DSSet(ctx, "white_lamp_config", c.channelParamSpec(ch0, map[string]any{
		"white_lamp_config": map[string]any{
			"status": formatTPLinkOnOff(enable),
		},
	}))
	if err == nil {
		return nil
	}
	if !errors.Is(err, ErrUnsupported) {
		return err
	}
	// Fallback to `led.config` on Tapo models without `white_lamp_config`.
	_, err = c.DSSet(ctx, "led", map[string]any{
		"config": map[string]any{
			"enabled": formatTPLinkOnOff(enable),
		},
	})
	return err
}

// GetExceptions reads system exception alarm linkages (`exception_detection`).
func (c *Client) GetExceptions(ctx context.Context) ([]ExceptionItem, error) {
	if err := c.ensureAuth(ctx); err != nil {
		return nil, err
	}
	if c.IsONVIFOnly() {
		return nil, fmt.Errorf("tplink exceptions require stok session: %w", ErrAuthorityDenied)
	}
	raw, err := c.DSGet(ctx, "exception_detection", map[string]any{
		"table": []string{"exception_list"},
	})
	if err != nil {
		return nil, err
	}
	mod, err := decodeSectionMap(raw, "exception_detection")
	if err != nil {
		return nil, err
	}
	tbl, _ := mod["exception_list"].([]any)
	out := make([]ExceptionItem, 0, len(tbl))
	for _, entry := range tbl {
		em, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		out = append(out, ExceptionItem{
			Type:           anyToString(em["type"]),
			Enabled:        parseTPLinkBool(em["enabled"]),
			AudibleWarning: parseTPLinkBool(em["audible_warning"]),
			NotifyCenter:   parseTPLinkBool(em["notify_center"]),
			MonitorWarning: parseTPLinkBool(em["monitor_warning"]),
			AlarmOut:       parseTPLinkBool(em["alarm_out"]),
			Email:          parseTPLinkBool(em["email"]),
		})
	}
	return out, nil
}

// SetExceptions writes system exception alarm linkages (`exception_detection`).
func (c *Client) SetExceptions(ctx context.Context, items []ExceptionItem) error {
	if err := c.ensureAuth(ctx); err != nil {
		return err
	}
	if c.IsONVIFOnly() {
		return fmt.Errorf("tplink exceptions require stok session: %w", ErrAuthorityDenied)
	}
	list := make([]map[string]any, 0, len(items))
	for _, it := range items {
		list = append(list, map[string]any{
			"type":            it.Type,
			"enabled":         formatTPLinkOnOff(it.Enabled),
			"audible_warning": formatTPLinkOnOff(it.AudibleWarning),
			"notify_center":   formatTPLinkOnOff(it.NotifyCenter),
			"monitor_warning": formatTPLinkOnOff(it.MonitorWarning),
			"alarm_out":       formatTPLinkOnOff(it.AlarmOut),
			"email":           formatTPLinkOnOff(it.Email),
		})
	}
	_, err := c.DSSet(ctx, "exception_detection", map[string]any{
		"exception_list": list,
	})
	return err
}
