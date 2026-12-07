package uniview

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
)

// ============================================================================
// 1. Video Streams, Encoding, Capabilities & UCode (SmartCodec)
// ============================================================================

// StreamInfo is the normalized per-channel/per-stream video & audio summary.
type StreamInfo struct {
	Channel        int
	Stream         int // 0=main, 1=sub, 2=third
	Enabled        bool
	Width          int
	Height         int
	FPS            int
	Compression    string // "H.264" | "H.265" | "MJPEG"
	Profile        string
	AudioCodec     string
	AudioEnable    bool
	SmartCodec     bool // UCode > 0
	UCode          int  // 0=Off, 1=Basic, 2=Advanced
	GOP            int
	BitRate        int    // Kbps
	BitRateControl string // "CBR" | "VBR"
	Name           string
	OSDLines       []string
}

// FlexResolution decodes either "1920x1080" / "1920*1080" or {"Width":1920,"Height":1080}.
type FlexResolution struct {
	Width  int `json:"Width"`
	Height int `json:"Height"`
}

func (r *FlexResolution) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) == 0 || bytes.Equal(b, []byte("null")) {
		return nil
	}
	if b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		w, h := parseResolutionString(s)
		r.Width, r.Height = w, h
		return nil
	}
	var obj struct {
		Width  FlexInt `json:"Width"`
		Height FlexInt `json:"Height"`
	}
	if err := json.Unmarshal(b, &obj); err != nil {
		return err
	}
	r.Width, r.Height = int(obj.Width), int(obj.Height)
	return nil
}

func parseResolutionString(s string) (int, int) {
	s = strings.TrimSpace(strings.ToLower(s))
	sep := "x"
	if strings.Contains(s, "*") {
		sep = "*"
	}
	parts := strings.Split(s, sep)
	if len(parts) != 2 {
		return 0, 0
	}
	w, e1 := strconv.Atoi(strings.TrimSpace(parts[0]))
	h, e2 := strconv.Atoi(strings.TrimSpace(parts[1]))
	if e1 != nil || e2 != nil || w <= 0 || h <= 0 {
		return 0, 0
	}
	return w, h
}

// NormalizeVideoCodec converts Uniview numeric or string codec values into canonical labels.
// Uniview LAPI EncodeFormat codes: 0=H.264, 1=MJPEG (or MPEG4), 2=H.265, 3=MJPEG.
func NormalizeVideoCodec(raw string) string {
	s := strings.ToUpper(strings.TrimSpace(raw))
	switch s {
	case "2", "H.265", "H265", "H265+", "HEVC":
		return "H.265"
	case "0", "H.264", "H264", "H264+", "H.264H", "H.264B", "AVC":
		return "H.264"
	case "1", "3", "MJPEG", "MJPG", "JPEG":
		return "MJPEG"
	default:
		return strings.TrimSpace(raw)
	}
}

// CodecToLAPICode converts a canonical codec label to Uniview's integer EncodeFormat.
func CodecToLAPICode(codec string) int {
	switch NormalizeVideoCodec(codec) {
	case "H.265":
		return 2
	case "MJPEG":
		return 1
	default:
		return 0 // H.264
	}
}

func normalizeBitRateType(raw string) string {
	switch strings.ToUpper(strings.TrimSpace(raw)) {
	case "1", "VBR":
		return "VBR"
	default:
		return "CBR"
	}
}

func bitRateTypeToLAPICode(mode string) int {
	if strings.EqualFold(strings.TrimSpace(mode), "VBR") {
		return 1
	}
	return 0 // CBR
}

// rawVideoStream mirrors one entry inside VideoStreamInfoList with flexible field names.
type rawVideoStream struct {
	ID               *FlexInt       `json:"ID,omitempty"`
	Id               *FlexInt       `json:"Id,omitempty"`
	StreamType       FlexInt        `json:"StreamType,omitempty"` // 1=main, 2=sub, 3=third
	Enabled          *FlexBool      `json:"Enabled,omitempty"`
	EncodeFormat     FlexString     `json:"EncodeFormat,omitempty"`
	VideoCodec       FlexString     `json:"VideoCodec,omitempty"`
	EncodeProfile    string         `json:"EncodeProfile,omitempty"`
	Profile          string         `json:"Profile,omitempty"`
	Resolution       FlexResolution `json:"Resolution,omitempty"`
	ResolutionWidth  FlexInt        `json:"ResolutionWidth,omitempty"`
	ResolutionHeight FlexInt        `json:"ResolutionHeight,omitempty"`
	FrameRate        FlexInt        `json:"FrameRate,omitempty"`
	BitRate          FlexInt        `json:"BitRate,omitempty"`
	BitRateType      FlexString     `json:"BitRateType,omitempty"`
	IFrameInterval   FlexInt        `json:"IFrameInterval,omitempty"`
	GOP              FlexInt        `json:"GOP,omitempty"`
	UCode            FlexInt        `json:"UCode,omitempty"` // 0=Off, 1=Basic, 2=Advanced
	SmartEncode      FlexInt        `json:"SmartEncode,omitempty"`
	AudioEnabled     *FlexBool      `json:"AudioEnabled,omitempty"`
	AudioCodec       string         `json:"AudioCodec,omitempty"`
}

func (r rawVideoStream) streamIndex(fallback int) int {
	if r.ID != nil {
		return int(*r.ID)
	}
	if r.Id != nil {
		return int(*r.Id)
	}
	if r.StreamType >= 1 && r.StreamType <= 3 {
		return int(r.StreamType) - 1
	}
	return fallback
}

func (r rawVideoStream) toStreamInfo(ch1Based, fallbackIdx int) StreamInfo {
	w, h := r.Resolution.Width, r.Resolution.Height
	if w == 0 {
		w = int(r.ResolutionWidth)
	}
	if h == 0 {
		h = int(r.ResolutionHeight)
	}
	ucode := int(r.UCode)
	if ucode == 0 && int(r.SmartEncode) > 0 {
		ucode = int(r.SmartEncode)
	}
	gop := int(r.IFrameInterval)
	if gop == 0 {
		gop = int(r.GOP)
	}
	en := true
	if r.Enabled != nil {
		en = bool(*r.Enabled)
	}
	audEn := false
	if r.AudioEnabled != nil {
		audEn = bool(*r.AudioEnabled)
	}
	return StreamInfo{
		Channel:        ch1Based,
		Stream:         r.streamIndex(fallbackIdx),
		Enabled:        en,
		Width:          w,
		Height:         h,
		FPS:            int(r.FrameRate),
		Compression:    NormalizeVideoCodec(firstNonEmpty(string(r.EncodeFormat), string(r.VideoCodec))),
		Profile:        firstNonEmpty(r.EncodeProfile, r.Profile),
		AudioCodec:     NormalizeAudioCodec(r.AudioCodec),
		AudioEnable:    audEn,
		SmartCodec:     ucode > 0,
		UCode:          ucode,
		GOP:            gop,
		BitRate:        int(r.BitRate),
		BitRateControl: normalizeBitRateType(string(r.BitRateType)),
	}
}

// GetVideoStreams reads GET /LAPI/V1.0/Channels/<id>/Media/Video/Streams/DetailInfos.
func (c *Client) GetVideoStreams(ctx context.Context, ch0 int) ([]StreamInfo, error) {
	var raw struct {
		Num                 FlexInt          `json:"Num"`
		VideoStreamInfoList []rawVideoStream `json:"VideoStreamInfoList"`
	}
	if _, err := c.doChannelJSON(ctx, http.MethodGet, ch0, "/Media/Video/Streams/DetailInfos", nil, &raw); err != nil {
		return nil, err
	}
	out := make([]StreamInfo, 0, len(raw.VideoStreamInfoList))
	for i, item := range raw.VideoStreamInfoList {
		out = append(out, item.toStreamInfo(ch0+1, i))
	}
	return out, nil
}

// GetStreamInfo returns one stream (0=main, 1=sub, 2=third) on 0-based channel.
func (c *Client) GetStreamInfo(ctx context.Context, ch0, stream int) (StreamInfo, error) {
	list, err := c.GetVideoStreams(ctx, ch0)
	if err != nil {
		return StreamInfo{}, err
	}
	for _, s := range list {
		if s.Stream == stream {
			return s, nil
		}
	}
	if stream >= 0 && stream < len(list) {
		return list[stream], nil
	}
	return StreamInfo{}, fmt.Errorf("uniview GetStreamInfo ch=%d stream=%d not found: %w", ch0, stream, ErrUnsupported)
}

// UpdateVideoStream performs a GET-modify-PUT on /Media/Video/Streams/DetailInfos,
// preserving sibling streams untouched.
func (c *Client) UpdateVideoStream(ctx context.Context, ch0, stream int, mutate func(*StreamInfo)) error {
	list, err := c.GetVideoStreams(ctx, ch0)
	if err != nil {
		return err
	}
	idx := -1
	for i := range list {
		if list[i].Stream == stream {
			idx = i
			break
		}
	}
	if idx < 0 && stream >= 0 && stream < len(list) {
		idx = stream
	}
	if idx < 0 {
		return fmt.Errorf("uniview UpdateVideoStream ch=%d stream=%d not found: %w", ch0, stream, ErrUnsupported)
	}
	mutate(&list[idx])

	outList := make([]map[string]any, 0, len(list))
	for _, s := range list {
		item := map[string]any{
			"ID":             s.Stream,
			"StreamType":     s.Stream + 1,
			"Enabled":        s.Enabled,
			"EncodeFormat":   CodecToLAPICode(s.Compression),
			"VideoCodec":     NormalizeVideoCodec(s.Compression),
			"Resolution":     map[string]any{"Width": s.Width, "Height": s.Height},
			"FrameRate":      s.FPS,
			"BitRate":        s.BitRate,
			"BitRateType":    bitRateTypeToLAPICode(s.BitRateControl),
			"IFrameInterval": s.GOP,
			"UCode":          s.UCode,
		}
		if s.Profile != "" {
			item["EncodeProfile"] = s.Profile
		}
		outList = append(outList, item)
	}
	payload := map[string]any{
		"Num":                 len(outList),
		"VideoStreamInfoList": outList,
	}
	_, err = c.doChannelJSON(ctx, http.MethodPut, ch0, "/Media/Video/Streams/DetailInfos", payload, nil)
	return err
}

// VideoStreamCapability summarizes GET /LAPI/V1.0/Channels/<id>/Media/Video/Streams/Capability.
type VideoStreamCapability struct {
	Resolutions []string
	VideoCodecs []string
	MaxFPS      int
	MaxFPSByRes map[string]int
	MinBitRate  int
	MaxBitRate  int
	SupportsUCode bool
}

func (c *Client) GetVideoStreamCapability(ctx context.Context, ch0 int) (VideoStreamCapability, error) {
	var raw struct {
		SupportsUCode  *FlexBool `json:"SupportsUCode"`
		UCodeSupport   *FlexBool `json:"UCodeSupport"`
		StreamCapList  []struct {
			ID          FlexInt        `json:"ID"`
			StreamType  FlexInt        `json:"StreamType"`
			VideoCodecs []FlexString   `json:"EncodeFormatList"`
			CodecsAlt   []FlexString   `json:"VideoCodecList"`
			Resolutions []FlexResolution `json:"ResolutionList"`
			MaxFPS      FlexInt        `json:"MaxFrameRate"`
			FrameRates  []FlexInt      `json:"FrameRateList"`
			MinBitRate  FlexInt        `json:"MinBitRate"`
			MaxBitRate  FlexInt        `json:"MaxBitRate"`
			UCodeList   []FlexInt      `json:"UCodeList"`
		} `json:"StreamCapList"`
		// Flat fallback fields for simpler IPC firmwares.
		ResolutionList   []FlexResolution `json:"ResolutionList"`
		EncodeFormatList []FlexString     `json:"EncodeFormatList"`
		MaxFrameRate     FlexInt          `json:"MaxFrameRate"`
		MinBitRate       FlexInt          `json:"MinBitRate"`
		MaxBitRate       FlexInt          `json:"MaxBitRate"`
	}
	if _, err := c.doChannelJSON(ctx, http.MethodGet, ch0, "/Media/Video/Streams/Capability", nil, &raw); err != nil {
		return VideoStreamCapability{}, err
	}
	cap := VideoStreamCapability{
		MaxFPS:      int(raw.MaxFrameRate),
		MaxFPSByRes: map[string]int{},
		MinBitRate:  int(raw.MinBitRate),
		MaxBitRate:  int(raw.MaxBitRate),
	}
	if raw.SupportsUCode != nil {
		cap.SupportsUCode = bool(*raw.SupportsUCode)
	} else if raw.UCodeSupport != nil {
		cap.SupportsUCode = bool(*raw.UCodeSupport)
	}
	seenRes := map[string]bool{}
	seenCodec := map[string]bool{}
	addRes := func(r FlexResolution, fps int) {
		if r.Width <= 0 || r.Height <= 0 {
			return
		}
		dim := fmt.Sprintf("%dx%d", r.Width, r.Height)
		if !seenRes[dim] {
			seenRes[dim] = true
			cap.Resolutions = append(cap.Resolutions, dim)
		}
		if fps > cap.MaxFPSByRes[dim] {
			cap.MaxFPSByRes[dim] = fps
		}
	}
	addCodec := func(c FlexString) {
		nc := NormalizeVideoCodec(string(c))
		if nc != "" && !seenCodec[nc] {
			seenCodec[nc] = true
			cap.VideoCodecs = append(cap.VideoCodecs, nc)
		}
	}
	for _, r := range raw.ResolutionList {
		addRes(r, int(raw.MaxFrameRate))
	}
	for _, fc := range raw.EncodeFormatList {
		addCodec(fc)
	}
	for _, sc := range raw.StreamCapList {
		scMax := int(sc.MaxFPS)
		for _, f := range sc.FrameRates {
			if int(f) > scMax {
				scMax = int(f)
			}
		}
		if scMax > cap.MaxFPS {
			cap.MaxFPS = scMax
		}
		if int(sc.MaxBitRate) > cap.MaxBitRate {
			cap.MaxBitRate = int(sc.MaxBitRate)
		}
		if cap.MinBitRate == 0 || (int(sc.MinBitRate) > 0 && int(sc.MinBitRate) < cap.MinBitRate) {
			cap.MinBitRate = int(sc.MinBitRate)
		}
		if len(sc.UCodeList) > 1 {
			cap.SupportsUCode = true
		}
		for _, r := range sc.Resolutions {
			addRes(r, scMax)
		}
		for _, fc := range sc.VideoCodecs {
			addCodec(fc)
		}
		for _, fc := range sc.CodecsAlt {
			addCodec(fc)
		}
	}
	return cap, nil
}

// ProbeAll enumerates all streams across all active channels (NVR: 1..N; IPC: ch 0 -> stamped 1).
func (c *Client) ProbeAll(ctx context.Context) ([]StreamInfo, error) {
	base := c.ResolveChannelBase(ctx)
	if base == 1 {
		chs, err := c.GetChannelDetailInfos(ctx)
		if err == nil && len(chs) > 0 {
			var all []StreamInfo
			for _, ch := range chs {
				ch0 := ch.ID - 1
				if ch0 < 0 {
					continue
				}
				streams, serr := c.GetVideoStreams(ctx, ch0)
				if serr != nil {
					if ch.Address != "" || ch.Enabled {
						all = append(all, StreamInfo{
							Channel: ch.ID,
							Stream:  0,
							Enabled: ch.Enabled,
							Name:    ch.Name,
						})
					}
					continue
				}
				for i := range streams {
					streams[i].Channel = ch.ID
					if streams[i].Stream == 0 && ch.Name != "" {
						streams[i].Name = ch.Name
					}
				}
				all = append(all, streams...)
			}
			if len(all) > 0 {
				return all, nil
			}
		}
	}
	// Standalone IPC (or NVR without ChannelDetailInfos).
	streams, err := c.GetVideoStreams(ctx, 0)
	if err != nil {
		return nil, err
	}
	// Best-effort attach channel name & audio info on main stream.
	var chName string
	var osdLines []string
	if osd, oerr := c.GetOSD(ctx, 0); oerr == nil {
		chName = osd.ChannelName
		osdLines = osd.CustomLines
	}
	audCfg, aerr := c.GetAudioStream(ctx, 0)
	for i := range streams {
		streams[i].Channel = 1
		if streams[i].Stream == 0 {
			if chName != "" {
				streams[i].Name = chName
			}
			if len(osdLines) > 0 {
				streams[i].OSDLines = osdLines
			}
		}
		if aerr == nil && streams[i].AudioCodec == "" {
			streams[i].AudioEnable = audCfg.Enabled
			streams[i].AudioCodec = audCfg.EncodeFormat
		}
	}
	return streams, nil
}

// ============================================================================
// 2. Snapshot (JPEG SOI 0xFF 0xD8 Verified + Stream Fallback)
// ============================================================================

// Snapshot fetches a single JPEG frame from /Media/Video/Streams/<stream>/Snapshot.
// Falls back to stream 1 if stream 0 returns 404 (or stream 0 if stream 1 returns 404).
func (c *Client) Snapshot(ctx context.Context, ch0, stream int) ([]byte, error) {
	if stream < 0 || stream > 2 {
		stream = 0
	}
	candidates := []int{stream}
	if stream == 0 {
		candidates = append(candidates, 1)
	} else {
		candidates = append(candidates, 0)
	}
	var lastErr error
	for _, s := range candidates {
		suffix := fmt.Sprintf("/Media/Video/Streams/%d/Snapshot", s)
		status, _, data, err := c.doChannelRaw(ctx, http.MethodGet, ch0, suffix, "image/jpeg, application/json, */*")
		if err != nil {
			lastErr = err
			continue
		}
		if status >= 400 {
			var env Envelope
			trimmed := bytes.TrimSpace(data)
			if len(trimmed) > 0 && trimmed[0] == '{' && json.Unmarshal(trimmed, &env) == nil {
				lastErr = mapLAPIError("Snapshot", status, &env, string(trimmed))
			} else {
				lastErr = mapLAPIError("Snapshot", status, nil, string(trimmed))
			}
			if errors.Is(lastErr, ErrUnsupported) {
				continue
			}
			return nil, lastErr
		}
		if jpg, ok := extractJPEGBytes(data); ok {
			return jpg, nil
		}
		lastErr = fmt.Errorf("uniview Snapshot ch=%d stream=%d returned non-JPEG payload (%d bytes)", ch0, s, len(data))
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, fmt.Errorf("uniview Snapshot ch=%d failed", ch0)
}

func extractJPEGBytes(data []byte) ([]byte, bool) {
	if len(data) >= 4 && data[0] == 0xff && data[1] == 0xd8 {
		return data, true
	}
	// Some LAPI variants wrap base64 JPEG in Response.Data.Picture / ImageData.
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) > 0 && trimmed[0] == '{' {
		var env Envelope
		if json.Unmarshal(trimmed, &env) == nil && len(env.Response.Data) > 0 {
			var pic struct {
				Picture   string `json:"Picture"`
				ImageData string `json:"ImageData"`
				Data      string `json:"Data"`
			}
			if json.Unmarshal(env.Response.Data, &pic) == nil {
				b64 := firstNonEmpty(pic.Picture, pic.ImageData, pic.Data)
				if b64 != "" {
					if raw, err := base64.StdEncoding.DecodeString(b64); err == nil && len(raw) >= 4 && raw[0] == 0xff && raw[1] == 0xd8 {
						return raw, true
					}
				}
			}
		}
	}
	return nil, false
}

// ============================================================================
// 3. Audio (Streams/0, Audio/Input, Audio/Output)
// ============================================================================

// NormalizeAudioCodec converts Uniview numeric or string audio codecs into canonical names.
func NormalizeAudioCodec(raw string) string {
	switch strings.ToUpper(strings.TrimSpace(raw)) {
	case "0", "G.711U", "G711U", "G711_U", "PCMU", "G.711", "G711":
		return "G.711U"
	case "1", "G.711A", "G711A", "G711_A", "PCMA":
		return "G.711A"
	case "2", "AAC", "AAC-LC", "MPEG4-GENERIC":
		return "AAC"
	case "G.726", "G726":
		return "G.726"
	default:
		return strings.TrimSpace(raw)
	}
}

// AudioStreamConfig maps GET/PUT /LAPI/V1.0/Channels/<id>/Media/Audio/Streams/0.
type AudioStreamConfig struct {
	Enabled      bool
	EncodeFormat string // "G.711U" | "G.711A" | "AAC"
	SampleRate   int
	BitRate      int
}

// AudioInputConfig maps GET/PUT /LAPI/V1.0/Channels/<id>/Media/Audio/Input.
type AudioInputConfig struct {
	InputType        string // "Mic" | "LineIn"
	InputGain        int    // 0..100
	NoiseSuppression bool
}

// AudioOutputConfig maps GET/PUT /LAPI/V1.0/Channels/<id>/Media/Audio/Output.
type AudioOutputConfig struct {
	OutputGain int // 0..100
}

func (c *Client) GetAudioStream(ctx context.Context, ch0 int) (AudioStreamConfig, error) {
	var raw struct {
		Enabled      FlexBool   `json:"Enabled"`
		EncodeFormat FlexString `json:"EncodeFormat"`
		AudioCodec   FlexString `json:"AudioCodec"`
		SampleRate   FlexInt    `json:"SampleRate"`
		BitRate      FlexInt    `json:"BitRate"`
	}
	if _, err := c.doChannelJSON(ctx, http.MethodGet, ch0, "/Media/Audio/Streams/0", nil, &raw); err != nil {
		return AudioStreamConfig{}, err
	}
	codec := NormalizeAudioCodec(firstNonEmpty(string(raw.EncodeFormat), string(raw.AudioCodec)))
	if codec == "" {
		codec = "G.711U"
	}
	sr := int(raw.SampleRate)
	if sr <= 0 {
		sr = 8000
	}
	return AudioStreamConfig{
		Enabled:      bool(raw.Enabled),
		EncodeFormat: codec,
		SampleRate:   sr,
		BitRate:      int(raw.BitRate),
	}, nil
}

func (c *Client) SetAudioStream(ctx context.Context, ch0 int, cfg AudioStreamConfig) error {
	sr := cfg.SampleRate
	if sr <= 0 {
		if strings.EqualFold(cfg.EncodeFormat, "AAC") {
			sr = 16000
		} else {
			sr = 8000
		}
	}
	payload := map[string]any{
		"Enabled":      cfg.Enabled,
		"EncodeFormat": NormalizeAudioCodec(cfg.EncodeFormat),
		"SampleRate":   sr,
	}
	if cfg.BitRate > 0 {
		payload["BitRate"] = cfg.BitRate
	}
	_, err := c.doChannelJSON(ctx, http.MethodPut, ch0, "/Media/Audio/Streams/0", payload, nil)
	return err
}

func (c *Client) GetAudioInput(ctx context.Context, ch0 int) (AudioInputConfig, error) {
	var raw struct {
		InputType        FlexString `json:"InputType"`
		InputGain        FlexInt    `json:"InputGain"`
		Volume           FlexInt    `json:"Volume"`
		NoiseSuppression FlexBool   `json:"NoiseSuppression"`
		NoiseFilter      FlexBool   `json:"NoiseFilter"`
	}
	if _, err := c.doChannelJSON(ctx, http.MethodGet, ch0, "/Media/Audio/Input", nil, &raw); err != nil {
		return AudioInputConfig{}, err
	}
	it := "Mic"
	low := strings.ToLower(strings.TrimSpace(string(raw.InputType)))
	if low == "1" || strings.Contains(low, "line") {
		it = "LineIn"
	}
	gain := int(raw.InputGain)
	if gain == 0 && int(raw.Volume) > 0 {
		gain = int(raw.Volume)
	}
	return AudioInputConfig{
		InputType:        it,
		InputGain:        gain,
		NoiseSuppression: bool(raw.NoiseSuppression) || bool(raw.NoiseFilter),
	}, nil
}

func (c *Client) SetAudioInput(ctx context.Context, ch0 int, cfg AudioInputConfig) error {
	it := "Mic"
	if strings.EqualFold(cfg.InputType, "LineIn") || strings.EqualFold(cfg.InputType, "Line") {
		it = "LineIn"
	}
	payload := map[string]any{
		"InputType":        it,
		"InputGain":        cfg.InputGain,
		"NoiseSuppression": cfg.NoiseSuppression,
	}
	_, err := c.doChannelJSON(ctx, http.MethodPut, ch0, "/Media/Audio/Input", payload, nil)
	return err
}

func (c *Client) GetAudioOutput(ctx context.Context, ch0 int) (AudioOutputConfig, error) {
	var raw struct {
		OutputGain FlexInt `json:"OutputGain"`
		Volume     FlexInt `json:"Volume"`
	}
	if _, err := c.doChannelJSON(ctx, http.MethodGet, ch0, "/Media/Audio/Output", nil, &raw); err != nil {
		return AudioOutputConfig{}, err
	}
	gain := int(raw.OutputGain)
	if gain == 0 && int(raw.Volume) > 0 {
		gain = int(raw.Volume)
	}
	return AudioOutputConfig{OutputGain: gain}, nil
}

func (c *Client) SetAudioOutput(ctx context.Context, ch0 int, cfg AudioOutputConfig) error {
	payload := map[string]any{
		"OutputGain": cfg.OutputGain,
	}
	_, err := c.doChannelJSON(ctx, http.MethodPut, ch0, "/Media/Audio/Output", payload, nil)
	return err
}

// ============================================================================
// 4. Image / ISP (Enhance, Exposure, WhiteBalance, IRCut, Rotation, WDR)
// ============================================================================

type ImageEnhance struct {
	Brightness    int
	Contrast      int
	Saturation    int
	Sharpness     int
	Hue           int
	NoiseReduce2D int
	NoiseReduce3D int
	DefogEnabled  bool
	DefogLevel    int
}

type ImageExposure struct {
	ExposureMode  string // "Auto" | "Manual"
	Shutter       string
	Gain          int
	AntiFlicker   string // "50Hz" | "60Hz" | "Off"
	BacklightMode string // "Off" | "BLC" | "HLC" | "WDR"
	BLCLevel      int
	HLCLevel      int
}

type ImageWhiteBalance struct {
	Mode     string // "Auto" | "Manual" | "Outdoor" | "Indoor"
	RedGain  int
	BlueGain int
}

type ImageIRCut struct {
	Mode         string // "Auto" | "Day" | "Night"
	SmartIR      bool
	SmartIRLevel int
	Sensitivity  int
}

type ImageRotation struct {
	Flip     bool
	Mirror   bool
	Rotation int // 0 | 90 | 180 | 270
}

type ImageWDR struct {
	Enabled bool
	Mode    string // "Off" | "On" | "Auto"
	Level   int    // 0..100 (or 1..9)
}

// ImageBundle aggregates all 6 Uniview LAPI Image/* sub-resources.
type ImageBundle struct {
	Enhance      *ImageEnhance
	Exposure     *ImageExposure
	WhiteBalance *ImageWhiteBalance
	IRCut        *ImageIRCut
	Rotation     *ImageRotation
	WDR          *ImageWDR
}

func (c *Client) GetImageEnhance(ctx context.Context, ch0 int) (ImageEnhance, error) {
	var raw struct {
		Brightness    FlexInt  `json:"Brightness"`
		Contrast      FlexInt  `json:"Contrast"`
		Saturation    FlexInt  `json:"Saturation"`
		Sharpness     FlexInt  `json:"Sharpness"`
		Hue           FlexInt  `json:"Hue"`
		NoiseReduce2D FlexInt  `json:"NoiseReduce2D"`
		NoiseReduce3D FlexInt  `json:"NoiseReduce3D"`
		DNR2D         FlexInt  `json:"DNR2D"`
		DNR3D         FlexInt  `json:"DNR3D"`
		DefogEnabled  FlexBool `json:"DefogEnabled"`
		DefogMode     FlexInt  `json:"DefogMode"`
		DefogLevel    FlexInt  `json:"DefogLevel"`
	}
	if _, err := c.doChannelJSON(ctx, http.MethodGet, ch0, "/Media/Video/Image/Enhance", nil, &raw); err != nil {
		return ImageEnhance{}, err
	}
	nr2 := int(raw.NoiseReduce2D)
	if nr2 == 0 {
		nr2 = int(raw.DNR2D)
	}
	nr3 := int(raw.NoiseReduce3D)
	if nr3 == 0 {
		nr3 = int(raw.DNR3D)
	}
	return ImageEnhance{
		Brightness:    int(raw.Brightness),
		Contrast:      int(raw.Contrast),
		Saturation:    int(raw.Saturation),
		Sharpness:     int(raw.Sharpness),
		Hue:           int(raw.Hue),
		NoiseReduce2D: nr2,
		NoiseReduce3D: nr3,
		DefogEnabled:  bool(raw.DefogEnabled) || int(raw.DefogMode) > 0,
		DefogLevel:    int(raw.DefogLevel),
	}, nil
}

func (c *Client) SetImageEnhance(ctx context.Context, ch0 int, cfg ImageEnhance) error {
	payload := map[string]any{
		"Brightness":    cfg.Brightness,
		"Contrast":      cfg.Contrast,
		"Saturation":    cfg.Saturation,
		"Sharpness":     cfg.Sharpness,
		"Hue":           cfg.Hue,
		"NoiseReduce2D": cfg.NoiseReduce2D,
		"NoiseReduce3D": cfg.NoiseReduce3D,
		"DefogEnabled":  cfg.DefogEnabled,
		"DefogLevel":    cfg.DefogLevel,
	}
	_, err := c.doChannelJSON(ctx, http.MethodPut, ch0, "/Media/Video/Image/Enhance", payload, nil)
	return err
}

func (c *Client) GetImageExposure(ctx context.Context, ch0 int) (ImageExposure, error) {
	var raw struct {
		ExposureMode  FlexString `json:"ExposureMode"`
		Mode          FlexString `json:"Mode"`
		Shutter       string     `json:"Shutter"`
		Gain          FlexInt    `json:"Gain"`
		AntiFlicker   FlexString `json:"AntiFlicker"`
		BacklightMode FlexString `json:"BacklightMode"`
		BLCLevel      FlexInt    `json:"BLCLevel"`
		HLCLevel      FlexInt    `json:"HLCLevel"`
	}
	if _, err := c.doChannelJSON(ctx, http.MethodGet, ch0, "/Media/Video/Image/Exposure", nil, &raw); err != nil {
		return ImageExposure{}, err
	}
	return ImageExposure{
		ExposureMode:  firstNonEmpty(string(raw.ExposureMode), string(raw.Mode), "Auto"),
		Shutter:       strings.TrimSpace(raw.Shutter),
		Gain:          int(raw.Gain),
		AntiFlicker:   normalizeUniviewAntiFlicker(string(raw.AntiFlicker)),
		BacklightMode: normalizeUniviewBLC(string(raw.BacklightMode)),
		BLCLevel:      int(raw.BLCLevel),
		HLCLevel:      int(raw.HLCLevel),
	}, nil
}

func (c *Client) SetImageExposure(ctx context.Context, ch0 int, cfg ImageExposure) error {
	payload := map[string]any{
		"ExposureMode":  firstNonEmpty(cfg.ExposureMode, "Auto"),
		"Shutter":       cfg.Shutter,
		"Gain":          cfg.Gain,
		"AntiFlicker":   firstNonEmpty(cfg.AntiFlicker, "50Hz"),
		"BacklightMode": firstNonEmpty(cfg.BacklightMode, "Off"),
		"BLCLevel":      cfg.BLCLevel,
		"HLCLevel":      cfg.HLCLevel,
	}
	_, err := c.doChannelJSON(ctx, http.MethodPut, ch0, "/Media/Video/Image/Exposure", payload, nil)
	return err
}

func (c *Client) GetImageWhiteBalance(ctx context.Context, ch0 int) (ImageWhiteBalance, error) {
	var raw struct {
		Mode     FlexString `json:"Mode"`
		RedGain  FlexInt    `json:"RedGain"`
		BlueGain FlexInt    `json:"BlueGain"`
	}
	if _, err := c.doChannelJSON(ctx, http.MethodGet, ch0, "/Media/Video/Image/WhiteBalance", nil, &raw); err != nil {
		return ImageWhiteBalance{}, err
	}
	return ImageWhiteBalance{
		Mode:     normalizeUniviewWB(string(raw.Mode)),
		RedGain:  int(raw.RedGain),
		BlueGain: int(raw.BlueGain),
	}, nil
}

func (c *Client) SetImageWhiteBalance(ctx context.Context, ch0 int, cfg ImageWhiteBalance) error {
	payload := map[string]any{
		"Mode":     firstNonEmpty(cfg.Mode, "Auto"),
		"RedGain":  cfg.RedGain,
		"BlueGain": cfg.BlueGain,
	}
	_, err := c.doChannelJSON(ctx, http.MethodPut, ch0, "/Media/Video/Image/WhiteBalance", payload, nil)
	return err
}

func (c *Client) GetImageIRCut(ctx context.Context, ch0 int) (ImageIRCut, error) {
	var raw struct {
		Mode         FlexString `json:"Mode"`
		SmartIR      FlexBool   `json:"SmartIR"`
		SmartIRLevel FlexInt    `json:"SmartIRLevel"`
		Sensitivity  FlexInt    `json:"Sensitivity"`
	}
	if _, err := c.doChannelJSON(ctx, http.MethodGet, ch0, "/Media/Video/Image/IRCut", nil, &raw); err != nil {
		return ImageIRCut{}, err
	}
	return ImageIRCut{
		Mode:         normalizeUniviewIRCut(string(raw.Mode)),
		SmartIR:      bool(raw.SmartIR),
		SmartIRLevel: int(raw.SmartIRLevel),
		Sensitivity:  int(raw.Sensitivity),
	}, nil
}

func (c *Client) SetImageIRCut(ctx context.Context, ch0 int, cfg ImageIRCut) error {
	payload := map[string]any{
		"Mode":         firstNonEmpty(cfg.Mode, "Auto"),
		"SmartIR":      cfg.SmartIR,
		"SmartIRLevel": cfg.SmartIRLevel,
		"Sensitivity":  cfg.Sensitivity,
	}
	_, err := c.doChannelJSON(ctx, http.MethodPut, ch0, "/Media/Video/Image/IRCut", payload, nil)
	return err
}

func (c *Client) GetImageRotation(ctx context.Context, ch0 int) (ImageRotation, error) {
	var raw struct {
		Flip         FlexBool `json:"Flip"`
		Mirror       FlexBool `json:"Mirror"`
		Rotation     FlexInt  `json:"Rotation"`
		Rotate       FlexInt  `json:"Rotate"`
		CorridorMode FlexInt  `json:"CorridorMode"`
	}
	if _, err := c.doChannelJSON(ctx, http.MethodGet, ch0, "/Media/Video/Image/Rotation", nil, &raw); err != nil {
		return ImageRotation{}, err
	}
	rot := int(raw.Rotation)
	if rot == 0 {
		rot = int(raw.Rotate)
	}
	if rot == 0 && int(raw.CorridorMode) == 1 {
		rot = 90
	} else if rot == 0 && int(raw.CorridorMode) == 2 {
		rot = 270
	}
	return ImageRotation{
		Flip:     bool(raw.Flip),
		Mirror:   bool(raw.Mirror),
		Rotation: rot,
	}, nil
}

func (c *Client) SetImageRotation(ctx context.Context, ch0 int, cfg ImageRotation) error {
	payload := map[string]any{
		"Flip":     cfg.Flip,
		"Mirror":   cfg.Mirror,
		"Rotation": cfg.Rotation,
	}
	_, err := c.doChannelJSON(ctx, http.MethodPut, ch0, "/Media/Video/Image/Rotation", payload, nil)
	return err
}

func (c *Client) GetImageWDR(ctx context.Context, ch0 int) (ImageWDR, error) {
	var raw struct {
		Enabled *FlexBool  `json:"Enabled"`
		Mode    FlexString `json:"Mode"`
		Level   FlexInt    `json:"Level"`
	}
	if _, err := c.doChannelJSON(ctx, http.MethodGet, ch0, "/Media/Video/Image/WDR", nil, &raw); err != nil {
		return ImageWDR{}, err
	}
	modeStr := strings.TrimSpace(string(raw.Mode))
	en := false
	if raw.Enabled != nil {
		en = bool(*raw.Enabled)
	} else {
		low := strings.ToLower(modeStr)
		en = low == "1" || low == "on" || low == "true" || low == "auto"
	}
	if modeStr == "" {
		if en {
			modeStr = "On"
		} else {
			modeStr = "Off"
		}
	}
	return ImageWDR{
		Enabled: en,
		Mode:    modeStr,
		Level:   int(raw.Level),
	}, nil
}

func (c *Client) SetImageWDR(ctx context.Context, ch0 int, cfg ImageWDR) error {
	mode := cfg.Mode
	if mode == "" {
		if cfg.Enabled {
			mode = "On"
		} else {
			mode = "Off"
		}
	}
	payload := map[string]any{
		"Enabled": cfg.Enabled,
		"Mode":    mode,
		"Level":   cfg.Level,
	}
	_, err := c.doChannelJSON(ctx, http.MethodPut, ch0, "/Media/Video/Image/WDR", payload, nil)
	return err
}

// GetImageBundle reads all 6 Image/* sub-endpoints, gracefully skipping any
// individual sub-endpoint returning ErrUnsupported while surfacing auth/fatal errors.
func (c *Client) GetImageBundle(ctx context.Context, ch0 int) (ImageBundle, error) {
	var b ImageBundle
	okCount := 0
	var firstErr error
	checkErr := func(err error) error {
		if err == nil {
			okCount++
			return nil
		}
		if errors.Is(err, ErrAuthFailed) || errors.Is(err, ErrAccountLocked) || errors.Is(err, ErrAuthorityDenied) {
			return err
		}
		if firstErr == nil {
			firstErr = err
		}
		return nil
	}
	if v, err := c.GetImageEnhance(ctx, ch0); err == nil {
		b.Enhance = &v
		okCount++
	} else if fatal := checkErr(err); fatal != nil {
		return ImageBundle{}, fatal
	}
	if v, err := c.GetImageExposure(ctx, ch0); err == nil {
		b.Exposure = &v
		okCount++
	} else if fatal := checkErr(err); fatal != nil {
		return ImageBundle{}, fatal
	}
	if v, err := c.GetImageWhiteBalance(ctx, ch0); err == nil {
		b.WhiteBalance = &v
		okCount++
	} else if fatal := checkErr(err); fatal != nil {
		return ImageBundle{}, fatal
	}
	if v, err := c.GetImageIRCut(ctx, ch0); err == nil {
		b.IRCut = &v
		okCount++
	} else if fatal := checkErr(err); fatal != nil {
		return ImageBundle{}, fatal
	}
	if v, err := c.GetImageRotation(ctx, ch0); err == nil {
		b.Rotation = &v
		okCount++
	} else if fatal := checkErr(err); fatal != nil {
		return ImageBundle{}, fatal
	}
	if v, err := c.GetImageWDR(ctx, ch0); err == nil {
		b.WDR = &v
		okCount++
	} else if fatal := checkErr(err); fatal != nil {
		return ImageBundle{}, fatal
	}
	if okCount == 0 && firstErr != nil {
		return ImageBundle{}, firstErr
	}
	return b, nil
}

func normalizeUniviewAntiFlicker(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "60hz", "60":
		return "60Hz"
	case "2", "off", "close", "none":
		return "Off"
	default:
		return "50Hz"
	}
}

func normalizeUniviewBLC(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "blc":
		return "BLC"
	case "2", "hlc":
		return "HLC"
	case "3", "wdr", "hwdr":
		return "WDR"
	default:
		return "Off"
	}
}

func normalizeUniviewWB(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "manual", "mwb":
		return "Manual"
	case "outdoor":
		return "Outdoor"
	case "indoor":
		return "Indoor"
	default:
		return "Auto"
	}
}

func normalizeUniviewIRCut(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "0", "day", "color":
		return "Day"
	case "2", "night", "bw", "b&w":
		return "Night"
	default:
		return "Auto"
	}
}

// ============================================================================
// 5. OSD & Privacy Mask (0..10000 Normalized Coordinate Space)
// ============================================================================

// OSDField represents one LAPI OSD overlay field (DateTime, ChannelName, or Custom).
type OSDField struct {
	ID      int
	Type    string // "DateTime" | "ChannelName" | "Custom"
	Enabled bool
	Text    string
	X       int // 0..10000
	Y       int // 0..10000
}

// OSDConfig aggregates GET/PUT /LAPI/V1.0/Channels/<id>/Media/OSD.
type OSDConfig struct {
	ChannelName   string
	ShowName      bool
	NameX         int // 0..10000
	NameY         int // 0..10000
	ShowDateTime  bool
	DateX         int // 0..10000
	DateY         int // 0..10000
	DateFormat    string
	TimeFormat    string
	ShowWeek      bool
	FontSize      int
	CustomLines   []string
	CustomEnabled []bool
	Fields        []OSDField
}

func (c *Client) GetOSD(ctx context.Context, ch0 int) (OSDConfig, error) {
	type rawField struct {
		ID         FlexInt    `json:"ID"`
		Type       FlexString `json:"Type"` // 0/DateTime, 1/ChannelName, 2/Custom
		Enabled    FlexBool   `json:"Enabled"`
		Text       string     `json:"Text"`
		Value      string     `json:"Value"`
		DateFormat string     `json:"DateFormat"`
		TimeFormat string     `json:"TimeFormat"`
		ShowWeek   FlexBool   `json:"ShowWeek"`
		X          FlexInt    `json:"X"`
		Y          FlexInt    `json:"Y"`
		Area       *struct {
			TopLeft *struct {
				X FlexInt `json:"X"`
				Y FlexInt `json:"Y"`
			} `json:"TopLeft"`
			X FlexInt `json:"X"`
			Y FlexInt `json:"Y"`
		} `json:"Area"`
	}
	var raw struct {
		DateFormat   string     `json:"DateFormat"`
		TimeFormat   string     `json:"TimeFormat"`
		ShowWeek     FlexBool   `json:"ShowWeek"`
		FontSize     FlexInt    `json:"FontSize"`
		ContentList  []rawField `json:"ContentList"`
		OSDFieldList []rawField `json:"OSDFieldList"`
	}
	if _, err := c.doChannelJSON(ctx, http.MethodGet, ch0, "/Media/OSD", nil, &raw); err != nil {
		return OSDConfig{}, err
	}
	list := raw.ContentList
	if len(list) == 0 {
		list = raw.OSDFieldList
	}
	out := OSDConfig{
		DateFormat: firstNonEmpty(raw.DateFormat, "YYYY-MM-DD"),
		TimeFormat: firstNonEmpty(raw.TimeFormat, "24H"),
		ShowWeek:   bool(raw.ShowWeek),
		FontSize:   int(raw.FontSize),
	}
	for i, f := range list {
		x, y := int(f.X), int(f.Y)
		if f.Area != nil {
			if f.Area.TopLeft != nil {
				x, y = int(f.Area.TopLeft.X), int(f.Area.TopLeft.Y)
			} else if x == 0 && y == 0 {
				x, y = int(f.Area.X), int(f.Area.Y)
			}
		}
		txt := firstNonEmpty(f.Text, f.Value)
		ftype := normalizeOSDFieldType(string(f.Type), i)
		id := int(f.ID)
		if id == 0 {
			id = i
		}
		out.Fields = append(out.Fields, OSDField{
			ID:      id,
			Type:    ftype,
			Enabled: bool(f.Enabled),
			Text:    txt,
			X:       x,
			Y:       y,
		})
		switch ftype {
		case "DateTime":
			out.ShowDateTime = bool(f.Enabled)
			out.DateX = x
			out.DateY = y
			if f.DateFormat != "" {
				out.DateFormat = f.DateFormat
			}
			if f.TimeFormat != "" {
				out.TimeFormat = f.TimeFormat
			}
			if bool(f.ShowWeek) {
				out.ShowWeek = true
			}
		case "ChannelName":
			out.ChannelName = txt
			out.ShowName = bool(f.Enabled)
			out.NameX = x
			out.NameY = y
		default:
			out.CustomLines = append(out.CustomLines, txt)
			out.CustomEnabled = append(out.CustomEnabled, bool(f.Enabled))
		}
	}
	return out, nil
}

func normalizeOSDFieldType(raw string, idx int) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "0", "date", "time", "datetime", "dateandtime":
		return "DateTime"
	case "1", "name", "channelname", "title":
		return "ChannelName"
	case "2", "3", "4", "custom", "text", "customtext":
		return "Custom"
	default:
		switch idx {
		case 0:
			return "DateTime"
		case 1:
			return "ChannelName"
		default:
			return "Custom"
		}
	}
}

func (c *Client) SetOSD(ctx context.Context, ch0 int, cfg OSDConfig) error {
	content := make([]map[string]any, 0, 2+len(cfg.CustomLines))
	content = append(content, map[string]any{
		"ID":         0,
		"Type":       "DateTime",
		"Enabled":    cfg.ShowDateTime,
		"DateFormat": firstNonEmpty(cfg.DateFormat, "YYYY-MM-DD"),
		"TimeFormat": firstNonEmpty(cfg.TimeFormat, "24H"),
		"ShowWeek":   cfg.ShowWeek,
		"X":          cfg.DateX,
		"Y":          cfg.DateY,
		"Area":       map[string]any{"TopLeft": map[string]any{"X": cfg.DateX, "Y": cfg.DateY}},
	})
	content = append(content, map[string]any{
		"ID":      1,
		"Type":    "ChannelName",
		"Enabled": cfg.ShowName,
		"Text":    cfg.ChannelName,
		"X":       cfg.NameX,
		"Y":       cfg.NameY,
		"Area":    map[string]any{"TopLeft": map[string]any{"X": cfg.NameX, "Y": cfg.NameY}},
	})
	for i, line := range cfg.CustomLines {
		en := strings.TrimSpace(line) != ""
		if i < len(cfg.CustomEnabled) {
			en = cfg.CustomEnabled[i]
		}
		y := 1200 + i*800
		if y > 9500 {
			y = 9500
		}
		content = append(content, map[string]any{
			"ID":      2 + i,
			"Type":    "Custom",
			"Enabled": en,
			"Text":    line,
			"X":       200,
			"Y":       y,
			"Area":    map[string]any{"TopLeft": map[string]any{"X": 200, "Y": y}},
		})
	}
	payload := map[string]any{
		"DateFormat":  firstNonEmpty(cfg.DateFormat, "YYYY-MM-DD"),
		"TimeFormat":  firstNonEmpty(cfg.TimeFormat, "24H"),
		"ShowWeek":    cfg.ShowWeek,
		"FontSize":    cfg.FontSize,
		"Num":         len(content),
		"ContentList": content,
	}
	_, err := c.doChannelJSON(ctx, http.MethodPut, ch0, "/Media/OSD", payload, nil)
	return err
}

// PrivacyMaskArea describes one rectangular mask in Uniview 0..10000 space.
type PrivacyMaskArea struct {
	ID      int
	Enabled bool
	X       int // 0..10000
	Y       int // 0..10000
	Width   int // 0..10000
	Height  int // 0..10000
}

// PrivacyMaskConfig maps GET/PUT /LAPI/V1.0/Channels/<id>/Media/PrivacyMask
// (with automatic fallback to /Media/Video/PrivacyMask and /Media/Cover).
type PrivacyMaskConfig struct {
	Enabled      bool
	MaxZones     int
	Areas        []PrivacyMaskArea
	EndpointPath string // discovered suffix: "/Media/PrivacyMask" | "/Media/Video/PrivacyMask" | "/Media/Cover"
	ListKey      string // detected JSON array key: "MaskAreaList" | "CoverList" | "AreaList"
	NumKey       string // detected count key: "Num" | "Nums"
	CornerKey    string // detected bottom-right key: "BottomRight" | "BotRight"
	Nested       bool   // true when firmware wraps payload inside {"PrivacyMask": {...}}
	FixedSlots   bool   // true when firmware returns fixed slots with disabled/zero placeholders
}

var univiewPrivacyMaskPaths = []string{
	"/Media/PrivacyMask",
	"/Media/Video/PrivacyMask",
	"/Media/Cover",
}

func (c *Client) cachedPrivacyMaskPath() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.privacyMaskPath
}

func (c *Client) setCachedPrivacyMaskPath(p string) {
	c.mu.Lock()
	c.privacyMaskPath = p
	c.mu.Unlock()
}

func (c *Client) GetPrivacyMask(ctx context.Context, ch0 int) (PrivacyMaskConfig, error) {
	var paths []string
	if cached := c.cachedPrivacyMaskPath(); cached != "" {
		paths = []string{cached}
	} else {
		paths = univiewPrivacyMaskPaths
	}
	var rawData json.RawMessage
	var usedPath string
	var lastErr error
	for _, p := range paths {
		var tmp json.RawMessage
		if _, err := c.doChannelJSON(ctx, http.MethodGet, ch0, p, nil, &tmp); err != nil {
			lastErr = err
			if errors.Is(err, ErrUnsupported) {
				continue
			}
			return PrivacyMaskConfig{}, err
		}
		rawData = tmp
		usedPath = p
		c.setCachedPrivacyMaskPath(p)
		break
	}
	if usedPath == "" {
		return PrivacyMaskConfig{}, lastErr
	}

	nested := false
	innerData := rawData
	var topMap map[string]json.RawMessage
	if err := json.Unmarshal(rawData, &topMap); err == nil {
		if sub, ok := topMap["PrivacyMask"]; ok && len(bytes.TrimSpace(sub)) > 0 {
			nested = true
			innerData = sub
			_ = json.Unmarshal(innerData, &topMap)
		}
	}

	type rawCorner struct {
		X FlexInt `json:"X"`
		Y FlexInt `json:"Y"`
	}
	type rawArea struct {
		ID          FlexInt    `json:"ID"`
		Index       FlexInt    `json:"Index"`
		Enabled     *FlexBool  `json:"Enabled"`
		Enable      *FlexBool  `json:"Enable"`
		X           FlexInt    `json:"X"`
		StartX      FlexInt    `json:"StartX"`
		Y           FlexInt    `json:"Y"`
		StartY      FlexInt    `json:"StartY"`
		Width       FlexInt    `json:"Width"`
		Height      FlexInt    `json:"Height"`
		TopLeft     *rawCorner `json:"TopLeft"`
		BottomRight *rawCorner `json:"BottomRight"`
		BotRight    *rawCorner `json:"BotRight"`
	}
	var raw struct {
		Enabled      *FlexBool `json:"Enabled"`
		Enable       *FlexBool `json:"Enable"`
		MaxZones     FlexInt   `json:"MaxZones"`
		MaxNum       FlexInt   `json:"MaxNum"`
		MaxCount     FlexInt   `json:"MaxCount"`
		Num          *FlexInt  `json:"Num"`
		Nums         *FlexInt  `json:"Nums"`
		MaskAreaList []rawArea `json:"MaskAreaList"`
		CoverList    []rawArea `json:"CoverList"`
		AreaList     []rawArea `json:"AreaList"`
		RegionList   []rawArea `json:"RegionList"`
	}
	if len(bytes.TrimSpace(innerData)) > 0 {
		if err := json.Unmarshal(innerData, &raw); err != nil {
			return PrivacyMaskConfig{}, fmt.Errorf("uniview GetPrivacyMask decode: %w", err)
		}
	}

	maxZ := int(raw.MaxZones)
	if maxZ <= 0 {
		maxZ = int(raw.MaxNum)
	}
	if maxZ <= 0 {
		maxZ = int(raw.MaxCount)
	}
	if maxZ <= 0 {
		maxZ = 4
	}

	listKey := "MaskAreaList"
	rawList := raw.MaskAreaList
	switch {
	case len(raw.MaskAreaList) > 0:
		listKey = "MaskAreaList"
		rawList = raw.MaskAreaList
	case len(raw.CoverList) > 0:
		listKey = "CoverList"
		rawList = raw.CoverList
	case len(raw.AreaList) > 0:
		listKey = "AreaList"
		rawList = raw.AreaList
	case len(raw.RegionList) > 0:
		listKey = "RegionList"
		rawList = raw.RegionList
	default:
		if _, ok := topMap["CoverList"]; ok {
			listKey = "CoverList"
		} else if _, ok := topMap["AreaList"]; ok {
			listKey = "AreaList"
		} else if _, ok := topMap["RegionList"]; ok {
			listKey = "RegionList"
		}
	}

	numKey := "Num"
	if raw.Nums != nil && raw.Num == nil {
		numKey = "Nums"
	} else if _, ok := topMap["Nums"]; ok {
		if _, ok2 := topMap["Num"]; !ok2 {
			numKey = "Nums"
		}
	}

	cornerKey := "BottomRight"
	areas := make([]PrivacyMaskArea, 0, len(rawList))
	anyEn := false
	fixedSlots := false
	for i, a := range rawList {
		x, y, w, h := int(a.X), int(a.Y), int(a.Width), int(a.Height)
		if x == 0 && int(a.StartX) != 0 {
			x = int(a.StartX)
		}
		if y == 0 && int(a.StartY) != 0 {
			y = int(a.StartY)
		}
		br := a.BottomRight
		if br == nil && a.BotRight != nil {
			br = a.BotRight
			cornerKey = "BotRight"
		}
		if a.TopLeft != nil && br != nil {
			x = int(a.TopLeft.X)
			y = int(a.TopLeft.Y)
			w = int(br.X) - x
			h = int(br.Y) - y
		}
		en := true
		if a.Enabled != nil {
			en = bool(*a.Enabled)
		} else if a.Enable != nil {
			en = bool(*a.Enable)
		}
		if en && w > 0 && h > 0 {
			anyEn = true
		}
		id := int(a.ID)
		if id == 0 {
			id = int(a.Index)
		}
		if id == 0 {
			id = i + 1
		}
		areas = append(areas, PrivacyMaskArea{
			ID:      id,
			Enabled: en,
			X:       x,
			Y:       y,
			Width:   w,
			Height:  h,
		})
	}

	enabled := anyEn
	if raw.Enabled != nil {
		enabled = bool(*raw.Enabled)
	} else if raw.Enable != nil {
		enabled = bool(*raw.Enable)
	}
	for _, a := range areas {
		if a.Width <= 0 || a.Height <= 0 || (enabled && !a.Enabled) {
			fixedSlots = true
			break
		}
	}
	return PrivacyMaskConfig{
		Enabled:      enabled,
		MaxZones:     maxZ,
		Areas:        areas,
		EndpointPath: usedPath,
		ListKey:      listKey,
		NumKey:       numKey,
		CornerKey:    cornerKey,
		Nested:       nested,
		FixedSlots:   fixedSlots,
	}, nil
}

func (c *Client) SetPrivacyMask(ctx context.Context, ch0 int, cfg PrivacyMaskConfig) error {
	endpoint := strings.TrimSpace(cfg.EndpointPath)
	if endpoint == "" {
		endpoint = c.cachedPrivacyMaskPath()
	}
	if endpoint == "" {
		endpoint = "/Media/PrivacyMask"
	}
	listKey := strings.TrimSpace(cfg.ListKey)
	if listKey == "" {
		listKey = "MaskAreaList"
	}
	numKey := strings.TrimSpace(cfg.NumKey)
	if numKey == "" {
		numKey = "Num"
	}
	cornerKey := strings.TrimSpace(cfg.CornerKey)
	if cornerKey == "" {
		cornerKey = "BottomRight"
	}

	list := make([]map[string]any, 0, len(cfg.Areas))
	for i, a := range cfg.Areas {
		id := a.ID
		if id <= 0 {
			id = i + 1
		}
		item := map[string]any{
			"ID":      id,
			"Enabled": a.Enabled,
			"X":       a.X,
			"Y":       a.Y,
			"Width":   a.Width,
			"Height":  a.Height,
			"TopLeft": map[string]any{
				"X": a.X,
				"Y": a.Y,
			},
			cornerKey: map[string]any{
				"X": a.X + a.Width,
				"Y": a.Y + a.Height,
			},
		}
		list = append(list, item)
	}
	body := map[string]any{
		"Enabled": cfg.Enabled,
		numKey:    len(list),
		listKey:   list,
	}
	var payload any = body
	if cfg.Nested {
		payload = map[string]any{"PrivacyMask": body}
	}
	_, err := c.doChannelJSON(ctx, http.MethodPut, ch0, endpoint, payload, nil)
	return err
}

// ============================================================================
// 6. Motion Detection, UMD (SMD), System Exceptions & Deterrence
// ============================================================================

// EventLinkage captures common LAPI alarm/event linkage toggles.
type EventLinkage struct {
	RecordTrigger  bool `json:"RecordTrigger"`
	NotifyCenter   bool `json:"NotifyCenter"`
	AudibleWarning bool `json:"AudibleWarning"`
	MonitorWarning bool `json:"MonitorWarning"`
	EmailWarning   bool `json:"EmailWarning"`
	AlarmOut       bool `json:"AlarmOut"`
}

// MotionDetectionConfig maps GET/PUT /LAPI/V1.0/Channels/<id>/Event/MotionDetection.
type MotionDetectionConfig struct {
	Enabled      bool
	Sensitivity  int      // 1..100
	DetectGrid   []string // rows of "0"/"1" strings (e.g. 18 rows x 22 cols)
	Schedule24x7 bool
	Linkage      EventLinkage
}

func (c *Client) GetMotionDetection(ctx context.Context, ch0 int) (MotionDetectionConfig, error) {
	var raw struct {
		Enabled     FlexBool `json:"Enabled"`
		Sensitivity FlexInt  `json:"Sensitivity"`
		DetectGrid  []string `json:"DetectGrid"`
		AreaGrid    []string `json:"AreaGrid"`
		Plan        *struct {
			Enabled      *FlexBool `json:"Enabled"`
			Schedule24x7 *FlexBool `json:"Schedule24x7"`
		} `json:"Plan"`
		Linkage *struct {
			RecordTrigger  FlexBool `json:"RecordTrigger"`
			Record         FlexBool `json:"Record"`
			NotifyCenter   FlexBool `json:"NotifyCenter"`
			UploadCenter   FlexBool `json:"UploadCenter"`
			AudibleWarning FlexBool `json:"AudibleWarning"`
			Buzzer         FlexBool `json:"Buzzer"`
			MonitorWarning FlexBool `json:"MonitorWarning"`
			EmailWarning   FlexBool `json:"EmailWarning"`
			SendEmail      FlexBool `json:"SendEmail"`
			AlarmOut       FlexBool `json:"AlarmOut"`
		} `json:"Linkage"`
	}
	if _, err := c.doChannelJSON(ctx, http.MethodGet, ch0, "/Event/MotionDetection", nil, &raw); err != nil {
		return MotionDetectionConfig{}, err
	}
	grid := raw.DetectGrid
	if len(grid) == 0 {
		grid = raw.AreaGrid
	}
	sched := true
	if raw.Plan != nil {
		if raw.Plan.Schedule24x7 != nil {
			sched = bool(*raw.Plan.Schedule24x7)
		} else if raw.Plan.Enabled != nil {
			sched = bool(*raw.Plan.Enabled)
		}
	}
	var link EventLinkage
	if raw.Linkage != nil {
		link = EventLinkage{
			RecordTrigger:  bool(raw.Linkage.RecordTrigger) || bool(raw.Linkage.Record),
			NotifyCenter:   bool(raw.Linkage.NotifyCenter) || bool(raw.Linkage.UploadCenter),
			AudibleWarning: bool(raw.Linkage.AudibleWarning) || bool(raw.Linkage.Buzzer),
			MonitorWarning: bool(raw.Linkage.MonitorWarning),
			EmailWarning:   bool(raw.Linkage.EmailWarning) || bool(raw.Linkage.SendEmail),
			AlarmOut:       bool(raw.Linkage.AlarmOut),
		}
	}
	return MotionDetectionConfig{
		Enabled:      bool(raw.Enabled),
		Sensitivity:  int(raw.Sensitivity),
		DetectGrid:   grid,
		Schedule24x7: sched,
		Linkage:      link,
	}, nil
}

func (c *Client) SetMotionDetection(ctx context.Context, ch0 int, cfg MotionDetectionConfig) error {
	payload := map[string]any{
		"Enabled":     cfg.Enabled,
		"Sensitivity": cfg.Sensitivity,
		"DetectGrid":  cfg.DetectGrid,
		"Plan": map[string]any{
			"Enabled":      cfg.Schedule24x7,
			"Schedule24x7": cfg.Schedule24x7,
		},
		"Linkage": map[string]any{
			"RecordTrigger":  cfg.Linkage.RecordTrigger,
			"NotifyCenter":   cfg.Linkage.NotifyCenter,
			"AudibleWarning": cfg.Linkage.AudibleWarning,
			"MonitorWarning": cfg.Linkage.MonitorWarning,
			"EmailWarning":   cfg.Linkage.EmailWarning,
			"AlarmOut":       cfg.Linkage.AlarmOut,
		},
	}
	_, err := c.doChannelJSON(ctx, http.MethodPut, ch0, "/Event/MotionDetection", payload, nil)
	return err
}

// UMDConfig maps GET/PUT /LAPI/V1.0/Channels/<id>/Smart/UltraMotionDetection (Uniview SMD).
type UMDConfig struct {
	Enabled                bool
	Sensitivity            int // 1..100
	HumanEnabled           bool
	MotorVehicleEnabled    bool
	NonMotorVehicleEnabled bool
}

func (c *Client) GetUMD(ctx context.Context, ch0 int) (UMDConfig, error) {
	var raw struct {
		Enabled                FlexBool `json:"Enabled"`
		Sensitivity            FlexInt  `json:"Sensitivity"`
		HumanEnabled           FlexBool `json:"HumanEnabled"`
		MotorVehicleEnabled    FlexBool `json:"MotorVehicleEnabled"`
		NonMotorVehicleEnabled FlexBool `json:"NonMotorVehicleEnabled"`
	}
	if _, err := c.doChannelJSON(ctx, http.MethodGet, ch0, "/Smart/UltraMotionDetection", nil, &raw); err != nil {
		return UMDConfig{}, err
	}
	return UMDConfig{
		Enabled:                bool(raw.Enabled),
		Sensitivity:            int(raw.Sensitivity),
		HumanEnabled:           bool(raw.HumanEnabled),
		MotorVehicleEnabled:    bool(raw.MotorVehicleEnabled),
		NonMotorVehicleEnabled: bool(raw.NonMotorVehicleEnabled),
	}, nil
}

func (c *Client) SetUMD(ctx context.Context, ch0 int, cfg UMDConfig) error {
	payload := map[string]any{
		"Enabled":                cfg.Enabled,
		"Sensitivity":            cfg.Sensitivity,
		"HumanEnabled":           cfg.HumanEnabled,
		"MotorVehicleEnabled":    cfg.MotorVehicleEnabled,
		"NonMotorVehicleEnabled": cfg.NonMotorVehicleEnabled,
	}
	_, err := c.doChannelJSON(ctx, http.MethodPut, ch0, "/Smart/UltraMotionDetection", payload, nil)
	return err
}

// ExceptionEntry maps one item in GET/PUT /LAPI/V1.0/System/Event/Exception.
type ExceptionEntry struct {
	Type           string // "DiskFull" | "DiskError" | "NICBroken" | "IPConflict" | "IllegalAccess"
	Enabled        bool
	MonitorWarning bool
	AudibleWarning bool
	NotifyCenter   bool
	AlarmOut       bool
	Email          bool
}

func (c *Client) GetExceptions(ctx context.Context) ([]ExceptionEntry, error) {
	var raw struct {
		ExceptionList []struct {
			Type           string   `json:"Type"`
			ExceptionType  string   `json:"ExceptionType"`
			Enabled        FlexBool `json:"Enabled"`
			MonitorWarning FlexBool `json:"MonitorWarning"`
			AudibleWarning FlexBool `json:"AudibleWarning"`
			Buzzer         FlexBool `json:"Buzzer"`
			NotifyCenter   FlexBool `json:"NotifyCenter"`
			AlarmOut       FlexBool `json:"AlarmOut"`
			Email          FlexBool `json:"Email"`
			SendEmail      FlexBool `json:"SendEmail"`
		} `json:"ExceptionList"`
	}
	if _, err := c.doJSON(ctx, http.MethodGet, "/LAPI/V1.0/System/Event/Exception", nil, &raw); err != nil {
		return nil, err
	}
	out := make([]ExceptionEntry, 0, len(raw.ExceptionList))
	for _, it := range raw.ExceptionList {
		out = append(out, ExceptionEntry{
			Type:           firstNonEmpty(it.Type, it.ExceptionType),
			Enabled:        bool(it.Enabled),
			MonitorWarning: bool(it.MonitorWarning),
			AudibleWarning: bool(it.AudibleWarning) || bool(it.Buzzer),
			NotifyCenter:   bool(it.NotifyCenter),
			AlarmOut:       bool(it.AlarmOut),
			Email:          bool(it.Email) || bool(it.SendEmail),
		})
	}
	return out, nil
}

func (c *Client) SetExceptions(ctx context.Context, items []ExceptionEntry) error {
	list := make([]map[string]any, 0, len(items))
	for _, it := range items {
		list = append(list, map[string]any{
			"Type":           it.Type,
			"Enabled":        it.Enabled,
			"MonitorWarning": it.MonitorWarning,
			"AudibleWarning": it.AudibleWarning,
			"NotifyCenter":   it.NotifyCenter,
			"AlarmOut":       it.AlarmOut,
			"Email":          it.Email,
		})
	}
	payload := map[string]any{
		"Num":           len(list),
		"ExceptionList": list,
	}
	_, err := c.doJSON(ctx, http.MethodPut, "/LAPI/V1.0/System/Event/Exception", payload, nil)
	return err
}

// DeterrenceStatus summarizes Uniview Tri-Guard white light & sound/siren alarm state.
type DeterrenceStatus struct {
	SupportedLight   bool
	SupportedSpeaker bool
	LightOn          bool
	SpeakerOn        bool
}

// GetDeterrence probes /Alarm/WhiteLight and /Alarm/SoundLightAlarm (falling back
// to /Alarm/AlarmOutput). Returns ErrUnsupported on non-Tri-Guard SKUs.
func (c *Client) GetDeterrence(ctx context.Context, ch0 int) (DeterrenceStatus, error) {
	var st DeterrenceStatus
	var rawLight struct {
		Enabled FlexBool `json:"Enabled"`
		LightOn FlexBool `json:"LightOn"`
		Status  FlexBool `json:"Status"`
	}
	lightErr := error(nil)
	if _, err := c.doChannelJSON(ctx, http.MethodGet, ch0, "/Alarm/WhiteLight", nil, &rawLight); err == nil {
		st.SupportedLight = true
		st.LightOn = bool(rawLight.Enabled) || bool(rawLight.LightOn) || bool(rawLight.Status)
	} else {
		lightErr = err
		if errors.Is(err, ErrAuthFailed) || errors.Is(err, ErrAccountLocked) || errors.Is(err, ErrAuthorityDenied) {
			return DeterrenceStatus{}, err
		}
	}

	var rawSiren struct {
		Enabled      FlexBool `json:"Enabled"`
		LightEnabled FlexBool `json:"LightEnabled"`
		SoundEnabled FlexBool `json:"SoundEnabled"`
		SpeakerOn    FlexBool `json:"SpeakerOn"`
	}
	sirenErr := error(nil)
	if _, err := c.doChannelJSON(ctx, http.MethodGet, ch0, "/Alarm/SoundLightAlarm", nil, &rawSiren); err == nil {
		st.SupportedSpeaker = true
		st.SpeakerOn = bool(rawSiren.SoundEnabled) || bool(rawSiren.SpeakerOn) || bool(rawSiren.Enabled)
		if !st.SupportedLight {
			st.SupportedLight = true
			st.LightOn = bool(rawSiren.LightEnabled)
		}
	} else {
		sirenErr = err
		if errors.Is(err, ErrAuthFailed) || errors.Is(err, ErrAccountLocked) || errors.Is(err, ErrAuthorityDenied) {
			return DeterrenceStatus{}, err
		}
	}

	if !st.SupportedLight && !st.SupportedSpeaker {
		if lightErr != nil {
			return DeterrenceStatus{}, lightErr
		}
		if sirenErr != nil {
			return DeterrenceStatus{}, sirenErr
		}
		return DeterrenceStatus{}, fmt.Errorf("uniview deterrence unsupported on ch=%d: %w", ch0, ErrUnsupported)
	}
	return st, nil
}

// SetDeterrence toggles white_light or speaker on Tri-Guard SKUs.
func (c *Client) SetDeterrence(ctx context.Context, ch0 int, target string, enable bool) error {
	switch strings.ToLower(strings.TrimSpace(target)) {
	case "white_light", "whitelight", "light", "spotlight":
		payload := map[string]any{"Enabled": enable, "LightOn": enable}
		_, err := c.doChannelJSON(ctx, http.MethodPut, ch0, "/Alarm/WhiteLight", payload, nil)
		if err != nil && errors.Is(err, ErrUnsupported) {
			_, err = c.doChannelJSON(ctx, http.MethodPut, ch0, "/Alarm/SoundLightAlarm", map[string]any{"LightEnabled": enable}, nil)
		}
		return err
	case "speaker", "siren", "alarm":
		payload := map[string]any{"Enabled": enable, "SoundEnabled": enable, "SpeakerOn": enable}
		_, err := c.doChannelJSON(ctx, http.MethodPut, ch0, "/Alarm/SoundLightAlarm", payload, nil)
		if err != nil && errors.Is(err, ErrUnsupported) {
			_, err = c.doChannelJSON(ctx, http.MethodPut, ch0, "/Alarm/AlarmOutput", map[string]any{"Enabled": enable}, nil)
		}
		return err
	default:
		return fmt.Errorf("uniview SetDeterrence: invalid target %q (want white_light or speaker): %w", target, ErrInvalidParam)
	}
}
