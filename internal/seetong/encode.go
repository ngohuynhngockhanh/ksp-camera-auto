package seetong

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

// VideoEncodeStream represents one <EncodeConfig Stream="1"|"2" .../> block.
type VideoEncodeStream struct {
	Stream         int    `json:"stream"`         // 0=main (Stream="1"), 1=sub (Stream="2")
	Resolution     string `json:"resolution"`     // e.g. "2560X1440", "1080P", "448P", "D1"
	Width          int    `json:"width"`          // parsed pixel width
	Height         int    `json:"height"`         // parsed pixel height
	EncodeFormat   string `json:"encodeFormat"`   // "H264", "H265", "H265+"
	BitRateControl string `json:"bitRateControl"` // "CBR" or "VBR"
	Initquant      int    `json:"initquant"`      // raw Initquant (GOP in frames on TR38Y22/51)
	GOP            int    `json:"gop"`            // GOP in frames (mirrors Initquant)
	BitRate        int    `json:"bitRate"`        // Kbps
	FrameRate      int    `json:"frameRate"`      // FPS
	SmartCodec     bool   `json:"smartCodec"`     // true when EncodeFormat=="H265+" or H265plus/H265subplus=="1"
}

// AdvanceEncodeConfig represents <AdvanceEncodeConfig .../> inside <Encode>.
type AdvanceEncodeConfig struct {
	EncodeProfile string `json:"encodeProfile,omitempty"`
	WDRMode       int    `json:"wdrMode"`
	H265Plus      bool   `json:"h265Plus"`
	H265SubPlus   bool   `json:"h265SubPlus"`
	IvpAdvanceIsp int    `json:"ivpAdvanceIsp"`
}

// VideoEncodeConfig groups main/sub stream encode configs and advanced options.
type VideoEncodeConfig struct {
	Streams []VideoEncodeStream `json:"streams"`
	Advance AdvanceEncodeConfig `json:"advance"`
}

// StreamByIndex returns the VideoEncodeStream for stream (0=main, 1=sub), if present.
func (v *VideoEncodeConfig) StreamByIndex(stream int) (VideoEncodeStream, bool) {
	if v == nil {
		return VideoEncodeStream{}, false
	}
	for _, s := range v.Streams {
		if s.Stream == stream {
			return s, true
		}
	}
	return VideoEncodeStream{}, false
}

// VideoEncodeUpdate carries partial fields to modify on one stream via SET 523.
type VideoEncodeUpdate struct {
	Resolution     *string `json:"resolution,omitempty"`
	Width          *int    `json:"width,omitempty"`
	Height         *int    `json:"height,omitempty"`
	EncodeFormat   *string `json:"encodeFormat,omitempty"`   // "H264", "H265", "H265+", "H.264", "H.265"
	SmartCodec     *bool   `json:"smartCodec,omitempty"`     // H.265 + SmartCodec=true -> H265+ + H265plus/H265subplus=1
	BitRateControl *string `json:"bitRateControl,omitempty"` // "CBR" or "VBR"
	GOP            *int    `json:"gop,omitempty"`            // mapped to Initquant
	BitRate        *int    `json:"bitRate,omitempty"`        // Kbps
	FrameRate      *int    `json:"frameRate,omitempty"`      // FPS
	EncodeProfile  *string `json:"encodeProfile,omitempty"`
	WDRMode        *int    `json:"wdrMode,omitempty"`
}

// AudioConfig represents GET 502 (<Audio><Capture/><Encode/><Play/></Audio>).
type AudioConfig struct {
	Enable        bool   `json:"enable"`
	EncodeType    string `json:"encodeType"`    // e.g. "G.711"
	SampleRate    int    `json:"sampleRate"`    // e.g. 8000
	BitRate       int    `json:"bitRate"`       // e.g. 64000
	CaptureVolume int    `json:"captureVolume"` // 0..100 mic input gain
	PlayVolume    int    `json:"playVolume"`    // 0..100 speaker output volume
	HasPlay       bool   `json:"hasPlay"`
}

// AudioUpdate carries partial audio changes for SET 522 (encode) & SET 527 (volumes).
type AudioUpdate struct {
	Enable        *bool   `json:"enable,omitempty"`
	EncodeType    *string `json:"encodeType,omitempty"`
	SampleRate    *int    `json:"sampleRate,omitempty"`
	BitRate       *int    `json:"bitRate,omitempty"`
	CaptureVolume *int    `json:"captureVolume,omitempty"`
	PlayVolume    *int    `json:"playVolume,omitempty"`
}

// MediaConfig aggregates the complete media state from GET 500 / 501 / 502.
type MediaConfig struct {
	Encode  VideoEncodeConfig  `json:"encode"`
	Picture *PictureConfig     `json:"picture,omitempty"`
	OSD     *OSDConfig         `json:"osd,omitempty"`
	Mask    *PrivacyMaskConfig `json:"mask,omitempty"`
	Audio   *AudioConfig       `json:"audio,omitempty"`
}

// ResolutionCap describes one supported resolution and its FPS/bitrate limits.
type ResolutionCap struct {
	Name           string `json:"name"`
	Width          int    `json:"width"`
	Height         int    `json:"height"`
	MinFPS         int    `json:"minFps"`
	MaxFPS         int    `json:"maxFps"`
	DefaultFPS     int    `json:"defaultFps,omitempty"`
	MinBitrate     int    `json:"minBitrate,omitempty"`
	MaxBitrate     int    `json:"maxBitrate,omitempty"`
	DefaultBitrate int    `json:"defaultBitrate,omitempty"`
}

// StreamCapability summarizes supported codecs, resolutions, and FPS/bitrate bounds.
type StreamCapability struct {
	Stream         int             `json:"stream"` // 0=main, 1=sub
	Codecs         []string        `json:"codecs"`
	Resolutions    []ResolutionCap `json:"resolutions"`
	MinFPS         int             `json:"minFps"`
	MaxFPS         int             `json:"maxFps"`
	DefaultFPS     int             `json:"defaultFps,omitempty"`
	MinBitrate     int             `json:"minBitrate"`
	MaxBitrate     int             `json:"maxBitrate"`
	DefaultBitrate int             `json:"defaultBitrate,omitempty"`
}

// AudioCapability summarizes <AudioCap> from CTRL 1031.
type AudioCapability struct {
	Codecs      []string `json:"codecs"`
	SampleRates []int    `json:"sampleRates"`
	BitRates    []int    `json:"bitRates"`
	Channels    int      `json:"channels"`
}

// VideoBestParam captures one recommended entry from <VideoBestParameter>.
type VideoBestParam struct {
	Stream         int    `json:"stream"`
	Resolution     string `json:"resolution"`
	Width          int    `json:"width"`
	Height         int    `json:"height"`
	BitRate        int    `json:"bitRate"`
	FrameRate      int    `json:"frameRate"`
	Codec          string `json:"codec,omitempty"`
	BitRateControl string `json:"bitRateControl,omitempty"`
	Initquant      int    `json:"initquant,omitempty"`
}

// MediaCapability holds parsed CTRL 1031 media capability results.
type MediaCapability struct {
	Main       StreamCapability `json:"main"`
	Sub        StreamCapability `json:"sub"`
	Audio      AudioCapability  `json:"audio"`
	BestParams []VideoBestParam `json:"bestParams,omitempty"`
	RawCapList string           `json:"rawCapList,omitempty"`
}

// MaxFPSForResolution returns the maximum supported FPS for the given stream
// (0=main, 1=sub) and pixel dimensions (width x height).
func (mc *MediaCapability) MaxFPSForResolution(stream, width, height int) (int, bool) {
	if mc == nil {
		return 0, false
	}
	sc := mc.Main
	if stream != 0 {
		sc = mc.Sub
	}
	if width > 0 && height > 0 {
		for _, r := range sc.Resolutions {
			if r.Width == width && r.Height == height && r.MaxFPS > 0 {
				return r.MaxFPS, true
			}
		}
	}
	if sc.MaxFPS > 0 {
		return sc.MaxFPS, true
	}
	return 0, false
}

// ParseResolution converts a Seetong resolution label (e.g. "2560X1440", "1080P",
// "960P", "720P", "448P", "D1", "VGA", "CIF", "640X360") into pixel dimensions.
func ParseResolution(res string) (width, height int) {
	s := strings.ToUpper(strings.TrimSpace(res))
	switch s {
	case "4K", "8MP", "2160P":
		return 3840, 2160
	case "5MP":
		return 2592, 1944
	case "4MP", "1440P", "2K":
		return 2560, 1440
	case "3MP", "1296P":
		return 2304, 1296
	case "1080P", "2MP", "FHD":
		return 1920, 1080
	case "960P", "1.3MP":
		return 1280, 960
	case "720P", "1MP", "HD":
		return 1280, 720
	case "448P":
		return 800, 448
	case "D1":
		return 704, 576
	case "VGA":
		return 640, 480
	case "360P":
		return 640, 360
	case "CIF":
		return 352, 288
	case "QVGA":
		return 320, 240
	}
	// Generic WxH / WXH / W*H parsing.
	sep := -1
	for i := 0; i < len(s); i++ {
		if s[i] == 'X' || s[i] == '*' {
			sep = i
			break
		}
	}
	if sep > 0 && sep < len(s)-1 {
		w, errW := strconv.Atoi(s[:sep])
		h, errH := strconv.Atoi(s[sep+1:])
		if errW == nil && errH == nil && w > 0 && h > 0 {
			return w, h
		}
	}
	return 0, 0
}

// FormatResolution picks the matching resolution label from supported (e.g.
// "1080P" vs "1920X1080") or returns canonical "<W>X<H>".
func FormatResolution(width, height int, supported []ResolutionCap) string {
	for _, r := range supported {
		if r.Width == width && r.Height == height && r.Name != "" {
			return r.Name
		}
	}
	switch {
	case width == 1920 && height == 1080:
		return "1080P"
	case width == 1280 && height == 960:
		return "960P"
	case width == 1280 && height == 720:
		return "720P"
	case width == 704 && height == 576:
		return "D1"
	case width == 640 && height == 480:
		return "VGA"
	case width == 352 && height == 288:
		return "CIF"
	default:
		return fmt.Sprintf("%dX%d", width, height)
	}
}

// NormalizeCodec canonicalizes codec strings ("H.264", "H.265", "H.265+") into
// Seetong's native EncodeFormat values ("H264", "H265", "H265+").
func NormalizeCodec(codec string) string {
	up := strings.ToUpper(strings.TrimSpace(codec))
	up = strings.ReplaceAll(up, ".", "")
	up = strings.ReplaceAll(up, " ", "")
	switch up {
	case "H264", "H264H", "H264B", "H264M", "AVC":
		return "H264"
	case "H265", "HEVC":
		return "H265"
	case "H265+", "HEVC+", "H265PLUS":
		return "H265+"
	default:
		return strings.ToUpper(strings.TrimSpace(codec))
	}
}

// GetMediaConfig retrieves the full media configuration (video encode, capture/
// picture, OSD overlay, privacy mask, and audio). Tries GET 500 first and
// seamlessly fills any missing <Video> or <Audio> sections via GET 501 / GET 502.
func (c *Client) GetMediaConfig(ctx context.Context) (*MediaConfig, error) {
	mc := &MediaConfig{}
	var videoEl, audioEl *xmlElem

	if env, err := c.RoundTrip(ctx, MsgTypeConfigGet, CodeGetMediaAll, ""); err == nil && env.FlagInt() >= 0 {
		if nodes, perr := parseXMLFragment(env.Body.InnerXML); perr == nil {
			videoEl = findElem(nodes, "Video")
			audioEl = findElem(nodes, "Audio")
			if videoEl == nil && findElem(nodes, "Encode", "Capture", "Overlay", "Mask") != nil {
				videoEl = &xmlElem{Name: "Video", Children: nodes}
			}
		}
	}

	if videoEl == nil {
		env, err := c.doOK(ctx, MsgTypeConfigGet, CodeGetVideo, 0, "")
		if err != nil {
			return nil, err
		}
		nodes, err := parseXMLFragment(env.Body.InnerXML)
		if err != nil {
			return nil, err
		}
		videoEl = findElem(nodes, "Video")
		if videoEl == nil {
			videoEl = &xmlElem{Name: "Video", Children: nodes}
		}
	}

	if videoEl != nil {
		if encEl := videoEl.Child("Encode"); encEl != nil {
			mc.Encode = parseVideoEncodeElem(encEl)
		}
		if capEl := videoEl.Child("Capture"); capEl != nil {
			mc.Picture = parsePictureFromVideoElem(videoEl)
		}
		if ovlEl := videoEl.Child("Overlay"); ovlEl != nil {
			mc.OSD = parseOSDElem(ovlEl)
		}
		if maskEl := videoEl.Child("Mask"); maskEl != nil {
			mc.Mask = parsePrivacyMaskElem(maskEl)
		}
	}

	if audioEl == nil {
		if env, err := c.RoundTrip(ctx, MsgTypeConfigGet, CodeGetAudio, ""); err == nil && env.FlagInt() >= 0 {
			if nodes, perr := parseXMLFragment(env.Body.InnerXML); perr == nil {
				audioEl = findElem(nodes, "Audio")
				if audioEl == nil && findElem(nodes, "Encode", "Capture", "Play") != nil {
					audioEl = &xmlElem{Name: "Audio", Children: nodes}
				}
			}
		}
	}
	if audioEl != nil {
		mc.Audio = parseAudioElem(audioEl)
	}

	return mc, nil
}

func (c *Client) getVideoElem(ctx context.Context) (*xmlElem, error) {
	env, err := c.doOK(ctx, MsgTypeConfigGet, CodeGetVideo, 0, "")
	if err != nil {
		return nil, err
	}
	nodes, err := parseXMLFragment(env.Body.InnerXML)
	if err != nil {
		return nil, err
	}
	videoEl := findElem(nodes, "Video")
	if videoEl == nil {
		videoEl = &xmlElem{Name: "Video", Children: nodes}
	}
	return videoEl, nil
}

func parseVideoEncodeElem(encEl *xmlElem) VideoEncodeConfig {
	var cfg VideoEncodeConfig
	if advEl := encEl.Child("AdvanceEncodeConfig"); advEl != nil {
		cfg.Advance = AdvanceEncodeConfig{
			EncodeProfile: advEl.AttrOr("EncodeProfile", ""),
			WDRMode:       advEl.AttrInt("WDRMode", 0),
			H265Plus:      advEl.AttrBool("H265plus"),
			H265SubPlus:   advEl.AttrBool("H265subplus"),
			IvpAdvanceIsp: advEl.AttrInt("IvpAdvanceIsp", 0),
		}
	}
	for _, stEl := range encEl.ChildrenNamed("EncodeConfig") {
		streamNum := stEl.AttrInt("Stream", 1)
		idx := streamNum - 1
		if idx < 0 {
			idx = 0
		}
		res := strings.TrimSpace(stEl.AttrOr("Resolution", ""))
		w, h := ParseResolution(res)
		fmtStr := NormalizeCodec(stEl.AttrOr("EncodeFormat", ""))
		initq := stEl.AttrInt("Initquant", 0)
		smart := fmtStr == "H265+"
		if idx == 0 && cfg.Advance.H265Plus {
			smart = true
		}
		if idx == 1 && cfg.Advance.H265SubPlus {
			smart = true
		}
		cfg.Streams = append(cfg.Streams, VideoEncodeStream{
			Stream:         idx,
			Resolution:     res,
			Width:          w,
			Height:         h,
			EncodeFormat:   fmtStr,
			BitRateControl: strings.ToUpper(strings.TrimSpace(stEl.AttrOr("BitRateControl", ""))),
			Initquant:      initq,
			GOP:            GOPFromInitquant(initq),
			BitRate:        stEl.AttrInt("BitRate", 0),
			FrameRate:      stEl.AttrInt("FrameRate", 0),
			SmartCodec:     smart,
		})
	}
	return cfg
}

// SetVideoEncode performs a lossless read-modify-write (GET 501 -> SET 523) on
// stream (0=main Stream="1", 1=sub Stream="2"), preserving the sibling stream,
// all unknown attributes, and <AdvanceEncodeConfig>.
//
// SmartCodec mapping: H.265 + SmartCodec=true writes EncodeFormat="H265+" and
// sets H265plus="1" (main) or H265subplus="1" (sub).
func (c *Client) SetVideoEncode(ctx context.Context, stream int, update VideoEncodeUpdate) (*VideoEncodeConfig, error) {
	if stream < 0 || stream > 1 {
		return nil, fmt.Errorf("%w: stream must be 0 (main) or 1 (sub), got %d", ErrInvalidParam, stream)
	}
	videoEl, err := c.getVideoElem(ctx)
	if err != nil {
		return nil, err
	}
	encEl := videoEl.Child("Encode")
	if encEl == nil {
		return nil, fmt.Errorf("seetong: GET 501 response missing <Encode> element")
	}

	wantStreamAttr := strconv.Itoa(stream + 1)
	var target *xmlElem
	for _, stEl := range encEl.ChildrenNamed("EncodeConfig") {
		if strings.TrimSpace(stEl.AttrOr("Stream", "")) == wantStreamAttr {
			target = stEl
			break
		}
	}
	if target == nil {
		return nil, fmt.Errorf("seetong: stream %d (<EncodeConfig Stream=%q>) not found in device config", stream, wantStreamAttr)
	}

	// Resolution update.
	if update.Resolution != nil && strings.TrimSpace(*update.Resolution) != "" {
		target.SetAttr("Resolution", strings.TrimSpace(*update.Resolution))
	} else if update.Width != nil && update.Height != nil && *update.Width > 0 && *update.Height > 0 {
		target.SetAttr("Resolution", FormatResolution(*update.Width, *update.Height, nil))
	}

	// Codec & SmartCodec (H265+) update.
	advEl := encEl.Child("AdvanceEncodeConfig")
	effCodec := NormalizeCodec(target.AttrOr("EncodeFormat", "H265"))
	if update.EncodeFormat != nil && strings.TrimSpace(*update.EncodeFormat) != "" {
		effCodec = NormalizeCodec(*update.EncodeFormat)
		if effCodec != "H264" && effCodec != "H265" && effCodec != "H265+" {
			return nil, fmt.Errorf("%w: unsupported video codec %q", ErrInvalidParam, *update.EncodeFormat)
		}
	}

	plusAttr := "H265plus"
	if stream == 1 {
		plusAttr = "H265subplus"
	}

	if update.SmartCodec != nil {
		if *update.SmartCodec {
			if effCodec == "H265" || effCodec == "H265+" {
				effCodec = "H265+"
				if advEl == nil {
					advEl = encEl.EnsureChild("AdvanceEncodeConfig")
				}
				advEl.SetAttr(plusAttr, "1")
			}
		} else {
			if effCodec == "H265+" {
				effCodec = "H265"
			}
			if advEl != nil {
				advEl.SetAttr(plusAttr, "0")
			}
		}
	} else if update.EncodeFormat != nil {
		if effCodec == "H265+" {
			if advEl == nil {
				advEl = encEl.EnsureChild("AdvanceEncodeConfig")
			}
			advEl.SetAttr(plusAttr, "1")
		} else if advEl != nil {
			advEl.SetAttr(plusAttr, "0")
		}
	}
	if update.EncodeFormat != nil || update.SmartCodec != nil {
		target.SetAttr("EncodeFormat", effCodec)
	}

	if update.BitRateControl != nil && strings.TrimSpace(*update.BitRateControl) != "" {
		brc := strings.ToUpper(strings.TrimSpace(*update.BitRateControl))
		if brc != "CBR" && brc != "VBR" {
			return nil, fmt.Errorf("%w: bitRateControl must be CBR or VBR, got %q", ErrInvalidParam, *update.BitRateControl)
		}
		target.SetAttr("BitRateControl", brc)
	}
	if update.GOP != nil {
		if *update.GOP <= 0 {
			return nil, fmt.Errorf("%w: gop must be > 0", ErrInvalidParam)
		}
		target.SetAttrInt("Initquant", InitquantFromGOP(*update.GOP))
	}
	if update.BitRate != nil {
		if *update.BitRate <= 0 {
			return nil, fmt.Errorf("%w: bitRate must be > 0", ErrInvalidParam)
		}
		target.SetAttrInt("BitRate", *update.BitRate)
	}
	if update.FrameRate != nil {
		if *update.FrameRate <= 0 || *update.FrameRate > 60 {
			return nil, fmt.Errorf("%w: frameRate must be in 1..60, got %d", ErrInvalidParam, *update.FrameRate)
		}
		target.SetAttrInt("FrameRate", *update.FrameRate)
	}
	if update.EncodeProfile != nil && strings.TrimSpace(*update.EncodeProfile) != "" {
		if advEl == nil {
			advEl = encEl.EnsureChild("AdvanceEncodeConfig")
		}
		advEl.SetAttr("EncodeProfile", strings.TrimSpace(*update.EncodeProfile))
	}
	if update.WDRMode != nil {
		if advEl == nil {
			advEl = encEl.EnsureChild("AdvanceEncodeConfig")
		}
		advEl.SetAttrInt("WDRMode", *update.WDRMode)
	}

	if _, err := c.doOK(ctx, MsgTypeConfigSet, CodeSetVideoEncode, 0, encEl.Serialize()); err != nil {
		return nil, err
	}
	updated := parseVideoEncodeElem(encEl)
	return &updated, nil
}

// GetMediaCapability queries CTRL 1031 and parses <VideoCap CapList/CapListV2>,
// <AudioCap>, and <VideoBestParameter> across TR38Y22 and TR38Y51 firmware.
func (c *Client) GetMediaCapability(ctx context.Context) (*MediaCapability, error) {
	env, err := c.doOK(ctx, MsgTypeControl, CodeCtrlMediaCap, 0, `<REQUEST_PARAM ChannelId=""/>`)
	if err != nil {
		return nil, err
	}
	return ParseMediaCapability(env.Body.InnerXML)
}

// ParseMediaCapability parses a CTRL 1031 response body into MediaCapability.
func ParseMediaCapability(xmlBody []byte) (*MediaCapability, error) {
	nodes, err := parseXMLFragment(xmlBody)
	if err != nil {
		return nil, err
	}
	mc := &MediaCapability{
		Main: StreamCapability{Stream: 0},
		Sub:  StreamCapability{Stream: 1},
	}

	if vcap := findElem(nodes, "VideoCap"); vcap != nil {
		parseVideoCapElem(vcap, mc)
	}
	if acap := findElem(nodes, "AudioCap"); acap != nil {
		parseAudioCapElem(acap, &mc.Audio)
	}
	if best := findElem(nodes, "VideoBestParameter"); best != nil {
		parseVideoBestParamElem(best, mc)
	}

	finalizeStreamCap(&mc.Main)
	finalizeStreamCap(&mc.Sub)
	return mc, nil
}

func parseVideoCapElem(vcap *xmlElem, mc *MediaCapability) {
	// Shared codecs attribute on <VideoCap> if present.
	sharedCodecs := splitCodecs(vcap.AttrOr("EncodeFormat", vcap.AttrOr("VideoEncodeType", "")))
	if len(sharedCodecs) > 0 {
		mc.Main.Codecs = appendUniqueStrings(mc.Main.Codecs, sharedCodecs...)
		mc.Sub.Codecs = appendUniqueStrings(mc.Sub.Codecs, sharedCodecs...)
	}

	// Global bitrate/fps bounds if present on <VideoCap>.
	if mn, mx := parseRange(vcap.AttrOr("MainBitRate", "")); mx > 0 {
		mc.Main.MinBitrate, mc.Main.MaxBitrate = mn, mx
	}
	if mn, mx := parseRange(vcap.AttrOr("SubBitRate", "")); mx > 0 {
		mc.Sub.MinBitrate, mc.Sub.MaxBitrate = mn, mx
	}

	// Structured child elements: <MainStream>, <SubStream>, <Stream>, <Cap>, <CapList>, <CapListV2>.
	for _, ch := range vcap.Children {
		lname := strings.ToLower(ch.Name)
		switch lname {
		case "mainstream":
			parseStructuredStreamCap(ch, &mc.Main)
		case "substream":
			parseStructuredStreamCap(ch, &mc.Sub)
		case "stream", "cap", "capitem":
			st := ch.AttrInt("Stream", 1)
			if st == 2 {
				parseStructuredStreamCap(ch, &mc.Sub)
			} else {
				parseStructuredStreamCap(ch, &mc.Main)
			}
		case "caplistv2":
			txt := ch.AttrOr("Value", ch.Text)
			if txt != "" {
				mc.RawCapList = txt
				parseCapListString(txt, mc)
			}
			for _, sub := range ch.Children {
				parseCapListChild(sub, mc)
			}
		case "caplist":
			txt := ch.AttrOr("Value", ch.Text)
			if txt != "" && mc.RawCapList == "" {
				mc.RawCapList = txt
				parseCapListString(txt, mc)
			}
			for _, sub := range ch.Children {
				parseCapListChild(sub, mc)
			}
		}
	}

	// Compact attributes: prefer CapListV2 over CapList when both exist,
	// falling back to CapList if CapListV2 produced no resolutions.
	if v2 := strings.TrimSpace(vcap.AttrOr("CapListV2", "")); v2 != "" {
		mc.RawCapList = v2
		parseCapListString(v2, mc)
	}
	if len(mc.Main.Resolutions) == 0 && len(mc.Sub.Resolutions) == 0 {
		if v1 := strings.TrimSpace(vcap.AttrOr("CapList", "")); v1 != "" {
			mc.RawCapList = v1
			parseCapListString(v1, mc)
		}
	}
}

func parseCapListChild(ch *xmlElem, mc *MediaCapability) {
	lname := strings.ToLower(ch.Name)
	switch lname {
	case "mainstream":
		parseStructuredStreamCap(ch, &mc.Main)
	case "substream":
		parseStructuredStreamCap(ch, &mc.Sub)
	default:
		// Dual-stream entry like <Cap MainRes="2560X1440" MainMaxFPS="20" SubRes="448P" SubMaxFPS="20"/>
		if mainRes := ch.AttrOr("MainRes", ""); mainRes != "" {
			addResolutionCap(&mc.Main, mainRes, ch.AttrInt("MainMinFPS", 7), ch.AttrInt("MainMaxFPS", ch.AttrInt("MaxFrameRate", 0)),
				ch.AttrInt("MainMinBitRate", 0), ch.AttrInt("MainMaxBitRate", 0))
		}
		if subRes := ch.AttrOr("SubRes", ""); subRes != "" {
			addResolutionCap(&mc.Sub, subRes, ch.AttrInt("SubMinFPS", 7), ch.AttrInt("SubMaxFPS", ch.AttrInt("MaxFrameRate", 0)),
				ch.AttrInt("SubMinBitRate", 0), ch.AttrInt("SubMaxBitRate", 0))
		}
		if res := ch.AttrOr("Resolution", ""); res != "" {
			st := ch.AttrInt("Stream", 1)
			target := &mc.Main
			if st == 2 {
				target = &mc.Sub
			}
			parseStructuredStreamCap(ch, target)
		}
	}
}

func parseStructuredStreamCap(el *xmlElem, dst *StreamCapability) {
	if cs := splitCodecs(el.AttrOr("EncodeFormat", el.AttrOr("Codecs", ""))); len(cs) > 0 {
		dst.Codecs = appendUniqueStrings(dst.Codecs, cs...)
	}
	minFPS := el.AttrInt("MinFrameRate", el.AttrInt("MinFPS", 0))
	maxFPS := el.AttrInt("MaxFrameRate", el.AttrInt("MaxFPS", 0))
	if rng := el.AttrOr("FrameRate", ""); rng != "" {
		rMin, rMax := parseRange(rng)
		if rMin > 0 {
			minFPS = rMin
		}
		if rMax > 0 {
			maxFPS = rMax
		}
	}
	minBR := el.AttrInt("MinBitRate", 0)
	maxBR := el.AttrInt("MaxBitRate", 0)
	if rng := el.AttrOr("BitRate", ""); rng != "" {
		rMin, rMax := parseRange(rng)
		if rMin > 0 {
			minBR = rMin
		}
		if rMax > 0 {
			maxBR = rMax
		}
	}
	if minBR > 0 && (dst.MinBitrate == 0 || minBR < dst.MinBitrate) {
		dst.MinBitrate = minBR
	}
	if maxBR > dst.MaxBitrate {
		dst.MaxBitrate = maxBR
	}

	if resAttr := el.AttrOr("Resolution", el.AttrOr("Resolutions", "")); resAttr != "" {
		for _, tok := range splitTokens(resAttr) {
			name, tMin, tMax := parseResToken(tok)
			if tMin == 0 {
				tMin = minFPS
			}
			if tMax == 0 {
				tMax = maxFPS
			}
			if name != "" {
				addResolutionCap(dst, name, tMin, tMax, minBR, maxBR)
			}
		}
	}

	for _, child := range el.Children {
		name := child.AttrOr("Name", child.AttrOr("Resolution", child.Text))
		if name == "" {
			continue
		}
		cMinFPS := child.AttrInt("MinFrameRate", child.AttrInt("MinFPS", minFPS))
		cMaxFPS := child.AttrInt("MaxFrameRate", child.AttrInt("MaxFPS", maxFPS))
		if rng := child.AttrOr("FrameRate", ""); rng != "" {
			rMin, rMax := parseRange(rng)
			if rMin > 0 {
				cMinFPS = rMin
			}
			if rMax > 0 {
				cMaxFPS = rMax
			}
		}
		cMinBR := child.AttrInt("MinBitRate", minBR)
		cMaxBR := child.AttrInt("MaxBitRate", maxBR)
		if rng := child.AttrOr("BitRate", ""); rng != "" {
			rMin, rMax := parseRange(rng)
			if rMin > 0 {
				cMinBR = rMin
			}
			if rMax > 0 {
				cMaxBR = rMax
			}
		}
		addResolutionCap(dst, name, cMinFPS, cMaxFPS, cMinBR, cMaxBR)
	}
}

// parseCapListString parses Seetong CapList / CapListV2 strings in any of the
// observed firmware encodings:
//  1. Real firmware CapList CSV (11 cols):
//     "2560X1440,H265,0,3000,500,8000,20,7,20,1,1;...;D1,H265,1,500,50,2000,20,7,30,0,0;"
//  2. Real firmware CapListV2 CSV (15 cols):
//     "1,2560X1440,H265,0,3000,500,8000,20,7,20,1,1,VBR,40,+20+21+22+23;...;20,D1,H265,1,500,50,2000,20,7,30,0,0,VBR,40,NULL;"
//  3. Pipe-separated Main|Sub: "2560X1440:7-20,1080P:7-30|D1:7-20,448P:7-20"
//  4. Dual-stream matrix: "2560X1440+448P:20,20;1080P+D1:30,30"
//  5. Stream-prefixed: "1:H264,H265,H265+:2560X1440(7-20),1080P(7-30);2:..."
//  6. Plain resolution@fps list: "2560X1440@20,1080P@30"
func parseCapListString(raw string, mc *MediaCapability) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return
	}

	// Pipe-separated Main|Sub split (when pipe does not represent stream-prefixed entries).
	if strings.Contains(raw, "|") && !strings.HasPrefix(raw, "1:") {
		parts := strings.Split(raw, "|")
		if len(parts) >= 1 {
			parseStreamCapSegment(parts[0], &mc.Main)
		}
		if len(parts) >= 2 {
			parseStreamCapSegment(parts[1], &mc.Sub)
		}
		return
	}

	// Semicolon-separated rows/segments.
	segments := strings.Split(raw, ";")
	for _, seg := range segments {
		seg = strings.TrimSpace(seg)
		if seg == "" {
			continue
		}
		// Real firmware CSV row (CapList 11-col or CapListV2 15-col). Must run
		// before '+' dual-stream detection so "H265+" and "+20+21+22+23" are
		// never misread as dual-stream matrix separators.
		if tryParseVideoCapCSVRow(seg, mc) {
			continue
		}
		// Stream-prefixed "1:..." or "2:..."
		if strings.HasPrefix(seg, "1:") {
			parseStreamCapSegment(seg[2:], &mc.Main)
			continue
		}
		if strings.HasPrefix(seg, "2:") {
			parseStreamCapSegment(seg[2:], &mc.Sub)
			continue
		}
		// Dual-stream pair "<MainRes>+<SubRes>:<MainFPS>,<SubFPS>"
		if plusIdx := strings.IndexByte(seg, '+'); plusIdx > 0 {
			left := strings.TrimSpace(seg[:plusIdx])
			right := strings.TrimSpace(seg[plusIdx+1:])
			if lw, lh := ParseResolution(left); lw > 0 && lh > 0 && strings.Contains(right, ":") {
				subRes := right
				mainFPS, subFPS := 0, 0
				if colonIdx := strings.IndexByte(right, ':'); colonIdx > 0 {
					subRes = strings.TrimSpace(right[:colonIdx])
					fpsPart := right[colonIdx+1:]
					fpsParts := strings.Split(fpsPart, ",")
					if len(fpsParts) >= 1 {
						_, mainFPS = parseRange(fpsParts[0])
					}
					if len(fpsParts) >= 2 {
						_, subFPS = parseRange(fpsParts[1])
					} else {
						subFPS = mainFPS
					}
				}
				addResolutionCap(&mc.Main, left, 7, mainFPS, 0, 0)
				addResolutionCap(&mc.Sub, subRes, 7, subFPS, 0, 0)
				continue
			}
		}
		parseStreamCapSegment(seg, &mc.Main)
	}
}

// tryParseVideoCapCSVRow parses one real Seetong firmware CSV row from either:
//   - CapList   (11 cols): res,codec,streamIdx,defBR,minBR,maxBR,defFPS,minFPS,maxFPS,isMain,isDefault
//   - CapListV2 (15 cols): id,res,codec,streamIdx,defBR,minBR,maxBR,defFPS,minFPS,maxFPS,isMain,isDefault,brc,initquant,compatSubIDs
func tryParseVideoCapCSVRow(seg string, mc *MediaCapability) bool {
	cols := strings.Split(seg, ",")
	if len(cols) < 9 {
		return false
	}
	for i := range cols {
		cols[i] = strings.TrimSpace(cols[i])
	}

	// CapListV2 starts with an integer profile ID followed by the resolution;
	// CapList starts directly with the resolution name.
	offset := -1
	if len(cols) >= 10 {
		if _, err := strconv.Atoi(cols[0]); err == nil {
			if w, h := ParseResolution(cols[1]); w > 0 && h > 0 {
				offset = 1
			}
		}
	}
	if offset < 0 {
		if w, h := ParseResolution(cols[0]); w > 0 && h > 0 {
			offset = 0
		}
	}
	if offset < 0 || len(cols) < offset+9 {
		return false
	}

	resName := cols[offset]
	codec := NormalizeCodec(cols[offset+1])
	streamIdx, errSt := strconv.Atoi(cols[offset+2])
	defBR, errDBR := strconv.Atoi(cols[offset+3])
	minBR, errMinBR := strconv.Atoi(cols[offset+4])
	maxBR, errMaxBR := strconv.Atoi(cols[offset+5])
	defFPS, errDFPS := strconv.Atoi(cols[offset+6])
	minFPS, errMinFPS := strconv.Atoi(cols[offset+7])
	maxFPS, errMaxFPS := strconv.Atoi(cols[offset+8])
	if errSt != nil || errDBR != nil || errMinBR != nil || errMaxBR != nil ||
		errDFPS != nil || errMinFPS != nil || errMaxFPS != nil {
		return false
	}

	isDefault := false
	if len(cols) > offset+10 {
		isDefault = cols[offset+10] == "1"
	}

	var dst *StreamCapability
	switch streamIdx {
	case 0:
		dst = &mc.Main
	case 1:
		dst = &mc.Sub
	default:
		// Ignore additional stream indexes without polluting Main/Sub.
		return true
	}

	if codec != "" {
		dst.Codecs = appendUniqueStrings(dst.Codecs, codec)
	}
	addResolutionCapFull(dst, resName, minFPS, maxFPS, defFPS, minBR, maxBR, defBR, isDefault)
	if isDefault {
		if defFPS > 0 {
			dst.DefaultFPS = defFPS
		}
		if defBR > 0 {
			dst.DefaultBitrate = defBR
		}
	}
	return true
}

func parseStreamCapSegment(seg string, dst *StreamCapability) {
	// Optional codec prefix like "H264,H265,H265+:2560X1440(7-20),1080P(7-30)".
	if idx := strings.IndexByte(seg, ':'); idx > 0 {
		prefix := seg[:idx]
		if looksLikeCodecList(prefix) {
			dst.Codecs = appendUniqueStrings(dst.Codecs, splitCodecs(prefix)...)
			seg = seg[idx+1:]
		}
	}
	for _, tok := range strings.Split(seg, ",") {
		tok = strings.TrimSpace(tok)
		if tok == "" {
			continue
		}
		if looksLikeCodecList(tok) && parseResolutionWidth(tok) == 0 {
			dst.Codecs = appendUniqueStrings(dst.Codecs, splitCodecs(tok)...)
			continue
		}
		name, minFPS, maxFPS := parseResToken(tok)
		if name != "" {
			addResolutionCap(dst, name, minFPS, maxFPS, 0, 0)
		}
	}
}

func parseResolutionWidth(s string) int {
	w, _ := ParseResolution(s)
	return w
}

func looksLikeCodecList(s string) bool {
	up := strings.ToUpper(s)
	return strings.Contains(up, "H264") || strings.Contains(up, "H265") || strings.Contains(up, "H.264") || strings.Contains(up, "H.265")
}

// parseResToken parses "2560X1440:7-20", "2560X1440@20", "1080P(7-30)", or "D1".
func parseResToken(tok string) (name string, minFPS, maxFPS int) {
	tok = strings.TrimSpace(tok)
	if tok == "" {
		return "", 0, 0
	}
	if i := strings.IndexByte(tok, '('); i > 0 {
		name = strings.TrimSpace(tok[:i])
		inner := strings.TrimSuffix(strings.TrimSpace(tok[i+1:]), ")")
		minFPS, maxFPS = parseRange(inner)
		return name, minFPS, maxFPS
	}
	if i := strings.IndexByte(tok, '@'); i > 0 {
		name = strings.TrimSpace(tok[:i])
		minFPS, maxFPS = parseRange(tok[i+1:])
		return name, minFPS, maxFPS
	}
	if i := strings.IndexByte(tok, ':'); i > 0 {
		name = strings.TrimSpace(tok[:i])
		fpsPart := tok[i+1:]
		if j := strings.IndexByte(fpsPart, ':'); j > 0 {
			fpsPart = fpsPart[:j]
		}
		minFPS, maxFPS = parseRange(fpsPart)
		return name, minFPS, maxFPS
	}
	return tok, 0, 0
}

func parseRange(s string) (minVal, maxVal int) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, 0
	}
	for _, sep := range []string{"-", "~", ".."} {
		if idx := strings.Index(s, sep); idx > 0 {
			a, errA := strconv.Atoi(strings.TrimSpace(s[:idx]))
			b, errB := strconv.Atoi(strings.TrimSpace(s[idx+len(sep):]))
			if errA == nil && errB == nil {
				return a, b
			}
		}
	}
	if n, err := strconv.Atoi(s); err == nil {
		return 0, n
	}
	return 0, 0
}

func addResolutionCap(dst *StreamCapability, name string, minFPS, maxFPS, minBR, maxBR int) {
	addResolutionCapFull(dst, name, minFPS, maxFPS, 0, minBR, maxBR, 0, false)
}

func addResolutionCapFull(dst *StreamCapability, name string, minFPS, maxFPS, defFPS, minBR, maxBR, defBR int, isDefault bool) {
	name = strings.ToUpper(strings.TrimSpace(name))
	w, h := ParseResolution(name)
	if w == 0 || h == 0 {
		return
	}
	for i := range dst.Resolutions {
		if dst.Resolutions[i].Width == w && dst.Resolutions[i].Height == h {
			if maxFPS > dst.Resolutions[i].MaxFPS {
				dst.Resolutions[i].MaxFPS = maxFPS
			}
			if minFPS > 0 && (dst.Resolutions[i].MinFPS == 0 || minFPS < dst.Resolutions[i].MinFPS) {
				dst.Resolutions[i].MinFPS = minFPS
			}
			if defFPS > 0 && (dst.Resolutions[i].DefaultFPS == 0 || isDefault) {
				dst.Resolutions[i].DefaultFPS = defFPS
			}
			if maxBR > dst.Resolutions[i].MaxBitrate {
				dst.Resolutions[i].MaxBitrate = maxBR
			}
			if minBR > 0 && (dst.Resolutions[i].MinBitrate == 0 || minBR < dst.Resolutions[i].MinBitrate) {
				dst.Resolutions[i].MinBitrate = minBR
			}
			if defBR > 0 && (dst.Resolutions[i].DefaultBitrate == 0 || isDefault) {
				dst.Resolutions[i].DefaultBitrate = defBR
			}
			return
		}
	}
	dst.Resolutions = append(dst.Resolutions, ResolutionCap{
		Name:           name,
		Width:          w,
		Height:         h,
		MinFPS:         minFPS,
		MaxFPS:         maxFPS,
		DefaultFPS:     defFPS,
		MinBitrate:     minBR,
		MaxBitrate:     maxBR,
		DefaultBitrate: defBR,
	})
}

func finalizeStreamCap(sc *StreamCapability) {
	for _, r := range sc.Resolutions {
		if r.MaxFPS > sc.MaxFPS {
			sc.MaxFPS = r.MaxFPS
		}
		if r.MinFPS > 0 && (sc.MinFPS == 0 || r.MinFPS < sc.MinFPS) {
			sc.MinFPS = r.MinFPS
		}
		if r.MaxBitrate > sc.MaxBitrate {
			sc.MaxBitrate = r.MaxBitrate
		}
		if r.MinBitrate > 0 && (sc.MinBitrate == 0 || r.MinBitrate < sc.MinBitrate) {
			sc.MinBitrate = r.MinBitrate
		}
	}
	if sc.DefaultFPS == 0 && len(sc.Resolutions) > 0 {
		for _, r := range sc.Resolutions {
			if r.DefaultFPS > 0 {
				sc.DefaultFPS = r.DefaultFPS
				break
			}
		}
	}
	if sc.DefaultBitrate == 0 && len(sc.Resolutions) > 0 {
		for _, r := range sc.Resolutions {
			if r.DefaultBitrate > 0 {
				sc.DefaultBitrate = r.DefaultBitrate
				break
			}
		}
	}
	if len(sc.Codecs) == 0 && len(sc.Resolutions) > 0 {
		sc.Codecs = []string{"H264", "H265", "H265+"}
	}
}

func parseAudioCapElem(acap *xmlElem, dst *AudioCapability) {
	// Real firmware CSV format:
	// <AudioCap CapList="G.711,1,16,8,64,1;"/>
	// Columns: codec,channels,bitWidth,sampleRateKHz,bitRateKbps,flag
	if capList := strings.TrimSpace(acap.AttrOr("CapList", "")); capList != "" {
		for _, row := range strings.Split(capList, ";") {
			row = strings.TrimSpace(row)
			if row == "" {
				continue
			}
			cols := strings.Split(row, ",")
			if len(cols) < 5 {
				continue
			}
			codec := strings.TrimSpace(cols[0])
			if codec != "" {
				dst.Codecs = appendUniqueStrings(dst.Codecs, codec)
			}
			if ch, err := strconv.Atoi(strings.TrimSpace(cols[1])); err == nil && ch > 0 {
				dst.Channels = ch
			}
			if sr, err := strconv.Atoi(strings.TrimSpace(cols[3])); err == nil && sr > 0 {
				if sr < 1000 {
					sr *= 1000 // kHz -> Hz
				}
				dst.SampleRates = appendUniqueInts(dst.SampleRates, sr)
			}
			if br, err := strconv.Atoi(strings.TrimSpace(cols[4])); err == nil && br > 0 {
				if br < 1000 {
					br *= 1000 // kbps -> bps
				}
				dst.BitRates = appendUniqueInts(dst.BitRates, br)
			}
		}
	}

	if enc := acap.AttrOr("EncodeType", acap.AttrOr("AudioType", acap.AttrOr("Format", ""))); enc != "" {
		for _, tok := range splitTokens(enc) {
			dst.Codecs = appendUniqueStrings(dst.Codecs, tok)
		}
	}
	if sr := acap.AttrOr("SampleRate", ""); sr != "" {
		for _, tok := range splitTokens(sr) {
			if n, err := strconv.Atoi(tok); err == nil && n > 0 {
				dst.SampleRates = appendUniqueInts(dst.SampleRates, n)
			}
		}
	}
	if br := acap.AttrOr("BitRate", ""); br != "" {
		for _, tok := range splitTokens(br) {
			if n, err := strconv.Atoi(tok); err == nil && n > 0 {
				dst.BitRates = appendUniqueInts(dst.BitRates, n)
			}
		}
	}
	if ch := acap.AttrInt("Channel", acap.AttrInt("Channels", 0)); ch > 0 {
		dst.Channels = ch
	} else if dst.Channels == 0 {
		dst.Channels = 1
	}
	for _, ch := range acap.Children {
		if enc := ch.AttrOr("EncodeType", ch.AttrOr("AudioType", "")); enc != "" {
			dst.Codecs = appendUniqueStrings(dst.Codecs, splitTokens(enc)...)
		}
		if sr := ch.AttrInt("SampleRate", 0); sr > 0 {
			dst.SampleRates = appendUniqueInts(dst.SampleRates, sr)
		}
		if br := ch.AttrInt("BitRate", 0); br > 0 {
			dst.BitRates = appendUniqueInts(dst.BitRates, br)
		}
	}
}

func parseVideoBestParamElem(best *xmlElem, mc *MediaCapability) {
	// Real firmware CSV format:
	// <VideoBestParameter CapList="0,H265+,2560X1440,VBR,80,3000,20;1,H265+,448P,VBR,80,500,20;"/>
	// Columns: streamIdx(0=main|1=sub),codec,res,brc,initquant,bitRateKbps,fps
	if capList := strings.TrimSpace(best.AttrOr("CapList", "")); capList != "" {
		for _, row := range strings.Split(capList, ";") {
			row = strings.TrimSpace(row)
			if row == "" {
				continue
			}
			cols := strings.Split(row, ",")
			if len(cols) < 7 {
				continue
			}
			st, errSt := strconv.Atoi(strings.TrimSpace(cols[0]))
			if errSt != nil || st < 0 {
				continue
			}
			codec := NormalizeCodec(cols[1])
			res := strings.ToUpper(strings.TrimSpace(cols[2]))
			if res == "" {
				continue
			}
			w, h := ParseResolution(res)
			brc := strings.ToUpper(strings.TrimSpace(cols[3]))
			initq, _ := strconv.Atoi(strings.TrimSpace(cols[4]))
			br, _ := strconv.Atoi(strings.TrimSpace(cols[5]))
			fps, _ := strconv.Atoi(strings.TrimSpace(cols[6]))
			mc.BestParams = append(mc.BestParams, VideoBestParam{
				Stream:         st,
				Resolution:     res,
				Width:          w,
				Height:         h,
				BitRate:        br,
				FrameRate:      fps,
				Codec:          codec,
				BitRateControl: brc,
				Initquant:      initq,
			})
		}
	}

	parseItem := func(el *xmlElem) {
		res := strings.TrimSpace(el.AttrOr("Resolution", ""))
		if res == "" {
			return
		}
		w, h := ParseResolution(res)
		st := el.AttrInt("Stream", 1) - 1
		if st < 0 {
			st = 0
		}
		mc.BestParams = append(mc.BestParams, VideoBestParam{
			Stream:         st,
			Resolution:     res,
			Width:          w,
			Height:         h,
			BitRate:        el.AttrInt("BitRate", 0),
			FrameRate:      el.AttrInt("FrameRate", 0),
			Codec:          NormalizeCodec(el.AttrOr("EncodeFormat", "")),
			BitRateControl: strings.ToUpper(strings.TrimSpace(el.AttrOr("BitRateControl", ""))),
			Initquant:      el.AttrInt("Initquant", 0),
		})
	}
	parseItem(best)
	for _, ch := range best.Children {
		parseItem(ch)
	}
}

func splitCodecs(s string) []string {
	var out []string
	for _, tok := range splitTokens(s) {
		out = appendUniqueStrings(out, NormalizeCodec(tok))
	}
	return out
}

func splitTokens(s string) []string {
	fields := strings.FieldsFunc(s, func(r rune) bool {
		return r == ',' || r == ';' || r == '/' || r == '|' || r == ' '
	})
	var out []string
	for _, f := range fields {
		f = strings.TrimSpace(f)
		if f != "" {
			out = append(out, f)
		}
	}
	return out
}

func appendUniqueStrings(dst []string, items ...string) []string {
	for _, item := range items {
		if item == "" {
			continue
		}
		found := false
		for _, cur := range dst {
			if strings.EqualFold(cur, item) {
				found = true
				break
			}
		}
		if !found {
			dst = append(dst, item)
		}
	}
	return dst
}

func appendUniqueInts(dst []int, items ...int) []int {
	for _, item := range items {
		found := false
		for _, cur := range dst {
			if cur == item {
				found = true
				break
			}
		}
		if !found {
			dst = append(dst, item)
		}
	}
	return dst
}

// GetAudio reads GET 502 (<Audio><Capture/><Encode/><Play/></Audio>).
func (c *Client) GetAudio(ctx context.Context) (*AudioConfig, error) {
	env, err := c.doOK(ctx, MsgTypeConfigGet, CodeGetAudio, 0, "")
	if err != nil {
		return nil, err
	}
	nodes, err := parseXMLFragment(env.Body.InnerXML)
	if err != nil {
		return nil, err
	}
	audioEl := findElem(nodes, "Audio")
	if audioEl == nil {
		audioEl = &xmlElem{Name: "Audio", Children: nodes}
	}
	return parseAudioElem(audioEl), nil
}

func parseAudioElem(audioEl *xmlElem) *AudioConfig {
	cfg := &AudioConfig{}
	if capEl := audioEl.Child("Capture"); capEl != nil {
		cfg.CaptureVolume = capEl.AttrInt("Volume", 0)
	}
	if encEl := audioEl.Child("Encode"); encEl != nil {
		cfg.Enable = encEl.AttrBool("Enable")
		cfg.SampleRate = encEl.AttrInt("SampleRate", 8000)
		cfg.EncodeType = strings.TrimSpace(encEl.AttrOr("EncodeType", "G.711"))
		cfg.BitRate = encEl.AttrInt("BitRate", 64000)
	}
	if playEl := audioEl.Child("Play"); playEl != nil {
		cfg.HasPlay = true
		cfg.PlayVolume = playEl.AttrInt("Volume", 0)
	}
	return cfg
}

// SetAudio updates audio encode settings (SET 522) and/or capture/play volumes
// (SET 527) using lossless read-modify-write against GET 502.
func (c *Client) SetAudio(ctx context.Context, update AudioUpdate) (*AudioConfig, error) {
	if update.CaptureVolume != nil && (*update.CaptureVolume < 0 || *update.CaptureVolume > 100) {
		return nil, fmt.Errorf("%w: captureVolume must be in 0..100, got %d", ErrInvalidParam, *update.CaptureVolume)
	}
	if update.PlayVolume != nil && (*update.PlayVolume < 0 || *update.PlayVolume > 100) {
		return nil, fmt.Errorf("%w: playVolume must be in 0..100, got %d", ErrInvalidParam, *update.PlayVolume)
	}
	if update.SampleRate != nil && *update.SampleRate <= 0 {
		return nil, fmt.Errorf("%w: sampleRate must be > 0", ErrInvalidParam)
	}
	if update.BitRate != nil && *update.BitRate <= 0 {
		return nil, fmt.Errorf("%w: bitRate must be > 0", ErrInvalidParam)
	}

	env, err := c.doOK(ctx, MsgTypeConfigGet, CodeGetAudio, 0, "")
	if err != nil {
		return nil, err
	}
	nodes, err := parseXMLFragment(env.Body.InnerXML)
	if err != nil {
		return nil, err
	}
	audioEl := findElem(nodes, "Audio")
	if audioEl == nil {
		audioEl = &xmlElem{Name: "Audio", Children: nodes}
	}

	encodeDirty := update.Enable != nil || update.EncodeType != nil || update.SampleRate != nil || update.BitRate != nil
	if encodeDirty {
		encEl := audioEl.EnsureChild("Encode")
		if update.Enable != nil {
			encEl.SetAttrBool("Enable", *update.Enable)
		}
		if update.EncodeType != nil && strings.TrimSpace(*update.EncodeType) != "" {
			encEl.SetAttr("EncodeType", strings.TrimSpace(*update.EncodeType))
		}
		if update.SampleRate != nil {
			encEl.SetAttrInt("SampleRate", *update.SampleRate)
		}
		if update.BitRate != nil {
			encEl.SetAttrInt("BitRate", *update.BitRate)
		}
		if _, err := c.doOK(ctx, MsgTypeConfigSet, CodeSetAudioEncode, 0, encEl.Serialize()); err != nil {
			return nil, err
		}
	}

	volDirty := update.CaptureVolume != nil || update.PlayVolume != nil
	if volDirty {
		capEl := audioEl.EnsureChild("Capture")
		if update.CaptureVolume != nil {
			capEl.SetAttrInt("Volume", *update.CaptureVolume)
		}
		payload := capEl.Serialize()
		if update.PlayVolume != nil {
			playEl := audioEl.EnsureChild("Play")
			playEl.SetAttrInt("Volume", *update.PlayVolume)
			payload += playEl.Serialize()
		}
		if _, err := c.doOK(ctx, MsgTypeConfigSet, CodeSetAudioCap, 0, payload); err != nil {
			return nil, err
		}
	}

	return parseAudioElem(audioEl), nil
}
