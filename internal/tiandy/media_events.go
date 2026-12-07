package tiandy

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
)

// ============================================================================
// Streaming Channels & Dynamic Capabilities
// ============================================================================

// StreamingChannel holds one parsed /CGI/Streaming/channels/{ch1}/type/{st1} doc.
type StreamingChannel struct {
	Channel        int
	Stream         int // 1=main, 2=sub, 3=third
	ID             string
	ChannelName    string
	Enabled        bool
	VideoCodec     string
	Width          int
	Height         int
	FPS            int
	FrameRateScale int // 100 if device uses centi-fps (e.g. 2500), else 1
	GOP            int
	BitrateMode    string // "CBR" | "VBR"
	BitrateKbps    int
	VBRUpperCap    int
	ConstantBR     int
	SmartCodec     bool
	CorridorMode   bool
	Profile        string
	AudioEnabled   bool
	AudioCodec     string
	FPSOptions     []int
	CodecOptions   []string
	RawXML         string
}

var optAttrExtractRe = regexp.MustCompile(`<([A-Za-z0-9_]+)\b[^>]*\bopt="([^"]*)"`)

func extractTagOpt(data []byte, tag string) string {
	for _, m := range optAttrExtractRe.FindAllSubmatch(data, -1) {
		if strings.EqualFold(string(m[1]), tag) {
			return string(m[2])
		}
	}
	return ""
}

// GetStreamingChannel reads /CGI/Streaming/channels/{ch1}/type/{stream1}
// (both ch1 and stream1 are 1-based).
func (c *Client) GetStreamingChannel(ctx context.Context, ch1, stream1 int) (StreamingChannel, error) {
	if ch1 <= 0 {
		ch1 = 1
	}
	if stream1 <= 0 {
		stream1 = 1
	}
	path := fmt.Sprintf("/CGI/Streaming/channels/%d/type/%d", ch1, stream1)
	data, err := c.Do(ctx, http.MethodGet, path, nil)
	if err != nil {
		return StreamingChannel{}, err
	}
	return parseStreamingChannelXML(data, ch1, stream1), nil
}

func parseStreamingChannelXML(data []byte, ch1, stream1 int) StreamingChannel {
	var doc struct {
		ID          string `xml:"id"`
		ChannelName string `xml:"channelName"`
		Enabled     string `xml:"enabled"`
		Video       struct {
			Enabled                 string `xml:"enabled"`
			VideoCodecType          string `xml:"videoCodecType"`
			Width                   int    `xml:"videoResolutionWidth"`
			Height                  int    `xml:"videoResolutionHeight"`
			VideoQualityControlType string `xml:"videoQualityControlType"`
			ConstantBitRate         int    `xml:"constantBitRate"`
			VBRUpperCap             int    `xml:"vbrUpperCap"`
			VBRAverageCap           int    `xml:"vbrAverageCap"`
			MaxFrameRate            int    `xml:"maxFrameRate"`
			GovLength               int    `xml:"GovLength"`
			SPlus265                string `xml:"SPlus265"`
			SmartCodec              string `xml:"smartCodec"`
			CorridorMode            string `xml:"corridorMode"`
			H264Profile             string `xml:"H264Profile"`
			H265Profile             string `xml:"H265Profile"`
		} `xml:"Video"`
		Audio struct {
			Enabled              string `xml:"enabled"`
			AudioCompressionType string `xml:"audioCompressionType"`
		} `xml:"Audio"`
	}
	_ = xml.Unmarshal(data, &doc)

	fps := doc.Video.MaxFrameRate
	scale := 1
	if fps > 100 {
		scale = 100
		fps = fps / 100
	}
	brMode := strings.ToUpper(strings.TrimSpace(doc.Video.VideoQualityControlType))
	if brMode == "" {
		brMode = "CBR"
	}
	brKbps := doc.Video.ConstantBitRate
	if strings.EqualFold(brMode, "VBR") && doc.Video.VBRUpperCap > 0 {
		brKbps = doc.Video.VBRUpperCap
	}
	if brKbps == 0 {
		if doc.Video.VBRUpperCap > 0 {
			brKbps = doc.Video.VBRUpperCap
		} else {
			brKbps = doc.Video.VBRAverageCap
		}
	}
	smart := parseBoolLoose(firstNonEmpty(doc.Video.SPlus265, doc.Video.SmartCodec))
	prof := firstNonEmpty(doc.Video.H265Profile, doc.Video.H264Profile)

	var fpsOpts []int
	if optStr := extractTagOpt(data, "maxFrameRate"); optStr != "" {
		for _, tok := range strings.Split(optStr, ",") {
			if n := parseIntLoose(tok); n > 0 {
				if n > 100 {
					n /= 100
				}
				fpsOpts = append(fpsOpts, n)
			}
		}
	}
	var codecOpts []string
	if optStr := extractTagOpt(data, "videoCodecType"); optStr != "" {
		for _, tok := range strings.Split(optStr, ",") {
			if s := strings.TrimSpace(tok); s != "" {
				codecOpts = append(codecOpts, s)
			}
		}
	}

	return StreamingChannel{
		Channel:        ch1,
		Stream:         stream1,
		ID:             doc.ID,
		ChannelName:    doc.ChannelName,
		Enabled:        doc.Enabled == "" || parseBoolLoose(doc.Enabled),
		VideoCodec:     strings.TrimSpace(doc.Video.VideoCodecType),
		Width:          doc.Video.Width,
		Height:         doc.Video.Height,
		FPS:            fps,
		FrameRateScale: scale,
		GOP:            doc.Video.GovLength,
		BitrateMode:    brMode,
		BitrateKbps:    brKbps,
		VBRUpperCap:    doc.Video.VBRUpperCap,
		ConstantBR:     doc.Video.ConstantBitRate,
		SmartCodec:     smart,
		CorridorMode:   parseBoolLoose(doc.Video.CorridorMode),
		Profile:        prof,
		AudioEnabled:   parseBoolLoose(doc.Audio.Enabled),
		AudioCodec:     strings.TrimSpace(doc.Audio.AudioCompressionType),
		FPSOptions:     fpsOpts,
		CodecOptions:   codecOpts,
		RawXML:         string(data),
	}
}

// StreamingChannelUpdate specifies optional fields to merge into a
// /CGI/Streaming/channels/{ch1}/type/{stream1} XML document.
type StreamingChannelUpdate struct {
	VideoCodec   *string
	Width        *int
	Height       *int
	FPS          *int
	GOP          *int
	BitrateMode  *string
	BitrateKbps  *int
	SmartCodec   *bool
	CorridorMode *bool
	AudioEnabled *bool
	AudioCodec   *string
}

// SetStreamingChannel performs GET -> merge -> strip opt/max -> PUT on
// /CGI/Streaming/channels/{ch1}/type/{stream1}.
func (c *Client) SetStreamingChannel(ctx context.Context, ch1, stream1 int, upd StreamingChannelUpdate) error {
	if ch1 <= 0 {
		ch1 = 1
	}
	if stream1 <= 0 {
		stream1 = 1
	}
	cur, err := c.GetStreamingChannel(ctx, ch1, stream1)
	if err != nil {
		return err
	}
	doc := cur.RawXML
	if doc == "" {
		return fmt.Errorf("tiandy: empty StreamingChannel XML for ch%d/type%d", ch1, stream1)
	}
	if upd.VideoCodec != nil {
		doc = xmlSetTag(doc, "videoCodecType", *upd.VideoCodec)
	}
	if upd.Width != nil {
		doc = xmlSetTag(doc, "videoResolutionWidth", strconv.Itoa(*upd.Width))
	}
	if upd.Height != nil {
		doc = xmlSetTag(doc, "videoResolutionHeight", strconv.Itoa(*upd.Height))
	}
	if upd.FPS != nil {
		scale := cur.FrameRateScale
		if scale <= 0 {
			scale = 1
		}
		doc = xmlSetTag(doc, "maxFrameRate", strconv.Itoa(*upd.FPS*scale))
	}
	if upd.GOP != nil {
		doc = xmlSetTag(doc, "GovLength", strconv.Itoa(*upd.GOP))
	}
	if upd.BitrateMode != nil && *upd.BitrateMode != "" {
		doc = xmlSetTag(doc, "videoQualityControlType", strings.ToUpper(strings.TrimSpace(*upd.BitrateMode)))
	}
	if upd.BitrateKbps != nil && *upd.BitrateKbps > 0 {
		br := strconv.Itoa(*upd.BitrateKbps)
		mode := cur.BitrateMode
		if upd.BitrateMode != nil && *upd.BitrateMode != "" {
			mode = *upd.BitrateMode
		}
		if strings.EqualFold(mode, "VBR") {
			doc = xmlSetTag(doc, "vbrUpperCap", br)
		} else {
			doc = xmlSetTag(doc, "constantBitRate", br)
		}
	}
	if upd.SmartCodec != nil {
		val := "false"
		if *upd.SmartCodec {
			val = "true"
		}
		if strings.Contains(doc, "<SPlus265") {
			doc = xmlSetTag(doc, "SPlus265", val)
		} else if strings.Contains(doc, "<smartCodec") {
			doc = xmlSetTag(doc, "smartCodec", val)
		}
	}
	if upd.CorridorMode != nil {
		val := "false"
		if *upd.CorridorMode {
			val = "true"
		}
		doc = xmlSetTag(doc, "corridorMode", val)
	}
	if upd.AudioEnabled != nil || upd.AudioCodec != nil {
		doc = updateScopedSection(doc, "Audio", func(sec string) string {
			if upd.AudioEnabled != nil {
				sec = xmlSetTag(sec, "enabled", strconv.FormatBool(*upd.AudioEnabled))
			}
			if upd.AudioCodec != nil && *upd.AudioCodec != "" {
				sec = xmlSetTag(sec, "audioCompressionType", *upd.AudioCodec)
			}
			return sec
		})
	}
	path := fmt.Sprintf("/CGI/Streaming/channels/%d/type/%d", ch1, stream1)
	_, err = c.Do(ctx, http.MethodPut, path, stripOptMax([]byte(doc)))
	return err
}

func updateScopedSection(doc, tag string, fn func(string) string) string {
	re := regexp.MustCompile(`(?s)(<` + regexp.QuoteMeta(tag) + `\b[^>]*>.*?</` + regexp.QuoteMeta(tag) + `>)`)
	return re.ReplaceAllStringFunc(doc, fn)
}

// DynamicResolutionCap describes one supported resolution and its exact
// allowed FPS values from GET /ISAPI/Streaming/channels/{ch1}/dynamicCap.
type DynamicResolutionCap struct {
	Width      int
	Height     int
	FrameRates []int
	Codecs     []string
}

// GetDynamicCap reads /ISAPI/Streaming/channels/{ch1}/dynamicCap (handling
// Tiandy's "<ResolutionAvailableDscriptorList>" spelling).
func (c *Client) GetDynamicCap(ctx context.Context, ch1 int) ([]DynamicResolutionCap, error) {
	if ch1 <= 0 {
		ch1 = 1
	}
	data, err := c.Do(ctx, http.MethodGet, fmt.Sprintf("/ISAPI/Streaming/channels/%d/dynamicCap", ch1), nil)
	if err != nil {
		return nil, err
	}
	var out []DynamicResolutionCap
	dec := xml.NewDecoder(bytes.NewReader(data))
	var cur *DynamicResolutionCap
	var curTag string
	for {
		tok, derr := dec.Token()
		if derr != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			low := strings.ToLower(t.Name.Local)
			if low == "resolutionavailabledscriptor" || low == "resolutionavailabledescriptor" || low == "resolutiondescriptor" {
				cur = &DynamicResolutionCap{}
			}
			curTag = low
		case xml.CharData:
			if cur == nil {
				continue
			}
			val := strings.TrimSpace(string(t))
			if val == "" {
				continue
			}
			switch curTag {
			case "videoresolutionwidth", "width":
				cur.Width = parseIntLoose(val)
			case "videoresolutionheight", "height":
				cur.Height = parseIntLoose(val)
			case "resolution", "resolutionname":
				if w, h, ok := parseWxH(val); ok {
					cur.Width, cur.Height = w, h
				}
			case "supportedframerate", "framerate", "maxframerate":
				for _, tok := range strings.Split(val, ",") {
					if n := parseIntLoose(tok); n > 0 {
						if n > 100 {
							n /= 100
						}
						cur.FrameRates = append(cur.FrameRates, n)
					}
				}
			case "videocodectype", "codec":
				for _, tok := range strings.Split(val, ",") {
					if s := strings.TrimSpace(tok); s != "" {
						cur.Codecs = append(cur.Codecs, s)
					}
				}
			}
		case xml.EndElement:
			low := strings.ToLower(t.Name.Local)
			if cur != nil && (low == "resolutionavailabledscriptor" || low == "resolutionavailabledescriptor" || low == "resolutiondescriptor") {
				if cur.Width > 0 && cur.Height > 0 {
					out = append(out, *cur)
				}
				cur = nil
			}
			curTag = ""
		}
	}
	return out, nil
}

func parseWxH(s string) (int, int, bool) {
	s = strings.TrimSpace(strings.ToLower(s))
	sep := "x"
	if strings.Contains(s, "*") {
		sep = "*"
	}
	a, b, ok := strings.Cut(s, sep)
	if !ok {
		return 0, 0, false
	}
	w, e1 := strconv.Atoi(strings.TrimSpace(a))
	h, e2 := strconv.Atoi(strings.TrimSpace(b))
	if e1 != nil || e2 != nil || w <= 0 || h <= 0 {
		return 0, 0, false
	}
	return w, h, true
}

// ============================================================================
// Two-Way Audio (/ISAPI/System/TwoWayAudio/channels/{ch1})
// ============================================================================

// TwoWayAudioConfig mirrors GET/PUT /ISAPI/System/TwoWayAudio/channels/{ch1}.
type TwoWayAudioConfig struct {
	Enabled         bool
	Codec           string
	SupportedCodecs []string
	BitRate         int
	InputType       string // "MicIn" | "LineIn"
	MicVolume       int
	SpeakerVolume   int
	NoiseReduce     bool
	RawXML          string
}

// GetTwoWayAudio reads /ISAPI/System/TwoWayAudio/channels/{ch1}.
func (c *Client) GetTwoWayAudio(ctx context.Context, ch1 int) (TwoWayAudioConfig, error) {
	if ch1 <= 0 {
		ch1 = 1
	}
	data, err := c.Do(ctx, http.MethodGet, fmt.Sprintf("/ISAPI/System/TwoWayAudio/channels/%d", ch1), nil)
	if err != nil {
		return TwoWayAudioConfig{}, err
	}
	var supported []string
	if opt := extractTagOpt(data, "audioCompressionType"); opt != "" {
		for _, tok := range strings.Split(opt, ",") {
			if s := strings.TrimSpace(tok); s != "" {
				supported = append(supported, s)
			}
		}
	}
	micVol := parseIntLoose(firstNonEmpty(xmlField(data, "inputVolume"), xmlField(data, "micVolume"), xmlField(data, "audioInputVolume")))
	return TwoWayAudioConfig{
		Enabled:         parseBoolLoose(xmlField(data, "enabled")),
		Codec:           xmlField(data, "audioCompressionType"),
		SupportedCodecs: supported,
		BitRate:         parseIntLoose(xmlField(data, "audioBitRate")),
		InputType:       firstNonEmpty(xmlField(data, "audioInputType"), "MicIn"),
		MicVolume:       micVol,
		SpeakerVolume:   parseIntLoose(xmlField(data, "speakerVolume")),
		NoiseReduce:     parseBoolLoose(firstNonEmpty(xmlField(data, "noisereduce"), xmlField(data, "noiseReduce"))),
		RawXML:          string(data),
	}, nil
}

// SetTwoWayAudio writes /ISAPI/System/TwoWayAudio/channels/{ch1}.
func (c *Client) SetTwoWayAudio(ctx context.Context, ch1 int, cfg TwoWayAudioConfig) error {
	if ch1 <= 0 {
		ch1 = 1
	}
	var body string
	if strings.TrimSpace(cfg.RawXML) != "" {
		body = cfg.RawXML
		body = xmlSetTag(body, "enabled", strconv.FormatBool(cfg.Enabled))
		if cfg.Codec != "" {
			body = xmlSetTag(body, "audioCompressionType", cfg.Codec)
		}
		if cfg.BitRate > 0 {
			body = xmlSetTag(body, "audioBitRate", strconv.Itoa(cfg.BitRate))
		}
		if cfg.InputType != "" {
			body = xmlSetTag(body, "audioInputType", cfg.InputType)
		}
		body = xmlSetTag(body, "speakerVolume", strconv.Itoa(cfg.SpeakerVolume))
		if strings.Contains(body, "<inputVolume") {
			body = xmlSetTag(body, "inputVolume", strconv.Itoa(cfg.MicVolume))
		} else if strings.Contains(body, "<micVolume") {
			body = xmlSetTag(body, "micVolume", strconv.Itoa(cfg.MicVolume))
		}
		nrVal := "0"
		if cfg.NoiseReduce {
			nrVal = "1"
		}
		if strings.Contains(body, "<noisereduce") {
			body = xmlSetTag(body, "noisereduce", nrVal)
		} else if strings.Contains(body, "<noiseReduce") {
			body = xmlSetTag(body, "noiseReduce", nrVal)
		}
	} else {
		nrVal := 0
		if cfg.NoiseReduce {
			nrVal = 1
		}
		codec := firstNonEmpty(cfg.Codec, "G.711A")
		inType := firstNonEmpty(cfg.InputType, "MicIn")
		body = fmt.Sprintf(
			`<?xml version="1.0" encoding="UTF-8"?><TwoWayAudioChannel><id>%d</id><enabled>%t</enabled><audioCompressionType>%s</audioCompressionType><audioBitRate>%d</audioBitRate><audioInputType>%s</audioInputType><inputVolume>%d</inputVolume><speakerVolume>%d</speakerVolume><noisereduce>%d</noisereduce></TwoWayAudioChannel>`,
			ch1, cfg.Enabled, xmlEscape(codec), maxInt(cfg.BitRate, 8), xmlEscape(inType), cfg.MicVolume, cfg.SpeakerVolume, nrVal,
		)
	}
	_, err := c.Do(ctx, http.MethodPut, fmt.Sprintf("/ISAPI/System/TwoWayAudio/channels/%d", ch1), stripOptMax([]byte(body)))
	return err
}

// ============================================================================
// Video Overlay (OSD) & Logo (/overlays/type/1, /Logo)
// ============================================================================

// TextOverlayItem represents one free-text OSD overlay line.
type TextOverlayItem struct {
	ID          int    `xml:"id"`
	Enabled     bool   `xml:"enabled"`
	PositionX   int    `xml:"positionX"`
	PositionY   int    `xml:"positionY"`
	DisplayText string `xml:"displayText"`
}

// VideoOverlay mirrors GET/PUT /CGI/System/Video/inputs/channels/{ch1}/overlays/type/1.
type VideoOverlay struct {
	NameEnabled  bool
	NameX        int
	NameY        int
	ChannelName  string
	TimeEnabled  bool
	TimeX        int
	TimeY        int
	DateStyle    string
	TimeStyle    string
	DisplayWeek  bool
	FontSize     int
	TextOverlays []TextOverlayItem
	RawXML       string
}

// LogoOverlay mirrors GET/PUT /CGI/System/Video/inputs/channels/{ch1}/Logo.
type LogoOverlay struct {
	Enabled bool
	X       int
	Y       int
	Width   int
	Height  int
	RawXML  string
}

// GetVideoOverlay reads /CGI/System/Video/inputs/channels/{ch1}/overlays/type/1.
func (c *Client) GetVideoOverlay(ctx context.Context, ch1 int) (VideoOverlay, error) {
	if ch1 <= 0 {
		ch1 = 1
	}
	data, err := c.Do(ctx, http.MethodGet, fmt.Sprintf("/CGI/System/Video/inputs/channels/%d/overlays/type/1", ch1), nil)
	if err != nil {
		return VideoOverlay{}, err
	}
	var doc struct {
		FontSize           int `xml:"fontSize"`
		ChannelNameOverlay struct {
			Enabled     string `xml:"enabled"`
			PositionX   int    `xml:"positionX"`
			PositionY   int    `xml:"positionY"`
			ChannelName string `xml:"channelName"`
			DisplayText string `xml:"displayText"`
		} `xml:"channelNameOverlay"`
		DateTimeOverlay struct {
			Enabled     string `xml:"enabled"`
			PositionX   int    `xml:"positionX"`
			PositionY   int    `xml:"positionY"`
			DateStyle   string `xml:"dateStyle"`
			TimeStyle   string `xml:"timeStyle"`
			DisplayWeek string `xml:"displayWeek"`
		} `xml:"DateTimeOverlay"`
		TextOverlayList struct {
			Items []struct {
				ID          int    `xml:"id"`
				Enabled     string `xml:"enabled"`
				PositionX   int    `xml:"positionX"`
				PositionY   int    `xml:"positionY"`
				DisplayText string `xml:"displayText"`
			} `xml:"TextOverlay"`
		} `xml:"TextOverlayList"`
	}
	_ = xml.Unmarshal(data, &doc)

	items := make([]TextOverlayItem, 0, len(doc.TextOverlayList.Items))
	for i, it := range doc.TextOverlayList.Items {
		id := it.ID
		if id <= 0 {
			id = i + 1
		}
		items = append(items, TextOverlayItem{
			ID:          id,
			Enabled:     parseBoolLoose(it.Enabled),
			PositionX:   it.PositionX,
			PositionY:   it.PositionY,
			DisplayText: it.DisplayText,
		})
	}
	return VideoOverlay{
		NameEnabled:  parseBoolLoose(doc.ChannelNameOverlay.Enabled),
		NameX:        doc.ChannelNameOverlay.PositionX,
		NameY:        doc.ChannelNameOverlay.PositionY,
		ChannelName:  firstNonEmpty(doc.ChannelNameOverlay.ChannelName, doc.ChannelNameOverlay.DisplayText),
		TimeEnabled:  parseBoolLoose(doc.DateTimeOverlay.Enabled),
		TimeX:        doc.DateTimeOverlay.PositionX,
		TimeY:        doc.DateTimeOverlay.PositionY,
		DateStyle:    doc.DateTimeOverlay.DateStyle,
		TimeStyle:    doc.DateTimeOverlay.TimeStyle,
		DisplayWeek:  parseBoolLoose(doc.DateTimeOverlay.DisplayWeek),
		FontSize:     doc.FontSize,
		TextOverlays: items,
		RawXML:       string(data),
	}, nil
}

// SetVideoOverlay writes /CGI/System/Video/inputs/channels/{ch1}/overlays/type/1.
func (c *Client) SetVideoOverlay(ctx context.Context, ch1 int, ov VideoOverlay) error {
	if ch1 <= 0 {
		ch1 = 1
	}
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?><VideoOverlay>`)
	if ov.FontSize > 0 {
		fmt.Fprintf(&b, `<fontSize>%d</fontSize>`, ov.FontSize)
	}
	fmt.Fprintf(&b, `<channelNameOverlay><enabled>%t</enabled><positionX>%d</positionX><positionY>%d</positionY><channelName>%s</channelName></channelNameOverlay>`,
		ov.NameEnabled, ov.NameX, ov.NameY, xmlEscape(ov.ChannelName))
	dateStyle := firstNonEmpty(ov.DateStyle, "YYYY-MM-DD")
	timeStyle := firstNonEmpty(ov.TimeStyle, "24hour")
	fmt.Fprintf(&b, `<DateTimeOverlay><enabled>%t</enabled><positionX>%d</positionX><positionY>%d</positionY><dateStyle>%s</dateStyle><timeStyle>%s</timeStyle><displayWeek>%t</displayWeek></DateTimeOverlay>`,
		ov.TimeEnabled, ov.TimeX, ov.TimeY, xmlEscape(dateStyle), xmlEscape(timeStyle), ov.DisplayWeek)
	b.WriteString(`<TextOverlayList>`)
	for i, it := range ov.TextOverlays {
		id := it.ID
		if id <= 0 {
			id = i + 1
		}
		fmt.Fprintf(&b, `<TextOverlay><id>%d</id><enabled>%t</enabled><positionX>%d</positionX><positionY>%d</positionY><displayText>%s</displayText></TextOverlay>`,
			id, it.Enabled, it.PositionX, it.PositionY, xmlEscape(it.DisplayText))
	}
	b.WriteString(`</TextOverlayList></VideoOverlay>`)
	_, err := c.Do(ctx, http.MethodPut, fmt.Sprintf("/CGI/System/Video/inputs/channels/%d/overlays/type/1", ch1), stripOptMax([]byte(b.String())))
	return err
}

// GetLogoOverlay reads /CGI/System/Video/inputs/channels/{ch1}/Logo.
// Supports both live Tiandy NVSS_V26.1/V26.2 XML (<enable>, <LogoPosition><LeftUpX>/<LeftUpY>)
// and alternate ISAPI-style XML (<enabled>, <positionX>/<positionY>).
func (c *Client) GetLogoOverlay(ctx context.Context, ch1 int) (LogoOverlay, error) {
	if ch1 <= 0 {
		ch1 = 1
	}
	data, err := c.Do(ctx, http.MethodGet, fmt.Sprintf("/CGI/System/Video/inputs/channels/%d/Logo", ch1), nil)
	if err != nil {
		return LogoOverlay{}, err
	}
	return LogoOverlay{
		Enabled: parseBoolLoose(firstNonEmpty(xmlField(data, "enable"), xmlField(data, "enabled"))),
		X:       parseIntLoose(firstNonEmpty(xmlField(data, "LeftUpX"), xmlField(data, "positionX"))),
		Y:       parseIntLoose(firstNonEmpty(xmlField(data, "LeftUpY"), xmlField(data, "positionY"))),
		Width:   parseIntLoose(xmlField(data, "width")),
		Height:  parseIntLoose(xmlField(data, "height")),
		RawXML:  string(data),
	}, nil
}

func hasXMLTag(doc, tag string) bool {
	re := regexp.MustCompile(`<` + regexp.QuoteMeta(tag) + `(?:\s|>|/)`)
	return re.MatchString(doc)
}

// SetLogoOverlay writes /CGI/System/Video/inputs/channels/{ch1}/Logo using a
// clean GET-modify-PUT workflow that preserves the camera's exact XML root,
// namespace/attributes, and element naming (e.g. live V26.1/V26.2
// <TextOverlayLogo><channelID>1</channelID><enable>...</enable><LogoPosition><LeftUpX>...</LeftUpX><LeftUpY>...</LeftUpY></LogoPosition></TextOverlayLogo>).
func (c *Client) SetLogoOverlay(ctx context.Context, ch1 int, logo LogoOverlay) error {
	if ch1 <= 0 {
		ch1 = 1
	}
	rawDoc := strings.TrimSpace(logo.RawXML)
	fetchedCurrent := false
	if rawDoc == "" {
		if cur, err := c.GetLogoOverlay(ctx, ch1); err == nil && strings.TrimSpace(cur.RawXML) != "" {
			rawDoc = cur.RawXML
			fetchedCurrent = true
		}
	}
	var body string
	if rawDoc != "" {
		body = rawDoc
		enStr := strconv.FormatBool(logo.Enabled)
		switch {
		case hasXMLTag(body, "enable"):
			body = xmlSetTag(body, "enable", enStr)
		case hasXMLTag(body, "enabled"):
			body = xmlSetTag(body, "enabled", enStr)
		}
		if logo.X > 0 || (!fetchedCurrent && logo.X >= 0) {
			xStr := strconv.Itoa(logo.X)
			switch {
			case hasXMLTag(body, "LeftUpX"):
				body = xmlSetTag(body, "LeftUpX", xStr)
			case hasXMLTag(body, "positionX"):
				body = xmlSetTag(body, "positionX", xStr)
			}
		}
		if logo.Y > 0 || (!fetchedCurrent && logo.Y >= 0) {
			yStr := strconv.Itoa(logo.Y)
			switch {
			case hasXMLTag(body, "LeftUpY"):
				body = xmlSetTag(body, "LeftUpY", yStr)
			case hasXMLTag(body, "positionY"):
				body = xmlSetTag(body, "positionY", yStr)
			}
		}
		if logo.Width > 0 && hasXMLTag(body, "width") {
			body = xmlSetTag(body, "width", strconv.Itoa(logo.Width))
		}
		if logo.Height > 0 && hasXMLTag(body, "height") {
			body = xmlSetTag(body, "height", strconv.Itoa(logo.Height))
		}
	} else {
		body = fmt.Sprintf(
			`<?xml version="1.0" encoding="UTF-8"?><TextOverlayLogo><channelID>%d</channelID><enable>%t</enable><LogoPosition><LeftUpX>%d</LeftUpX><LeftUpY>%d</LeftUpY></LogoPosition></TextOverlayLogo>`,
			ch1, logo.Enabled, logo.X, logo.Y,
		)
	}
	_, err := c.Do(ctx, http.MethodPut, fmt.Sprintf("/CGI/System/Video/inputs/channels/%d/Logo", ch1), stripOptMax([]byte(body)))
	return err
}

// ============================================================================
// Privacy Mask (/ISAPI/System/Video/inputs/channels/{ch1}/PrivacyMask)
// ============================================================================

const (
	// PrivacyMaskCoordScale is Tiandy's native normalized coordinate canvas
	// (0..10000 × 0..10000, top-left origin) for PrivacyMask rectangles.
	PrivacyMaskCoordScale = 10000
	// DefaultMaxPrivacyMaskRegions is the default number of static privacy mask
	// slots on Tiandy NVSS V26.1/V26.2 IPCs when PrivacyMaskRegionList omits size.
	DefaultMaxPrivacyMaskRegions = 4
)

var (
	privacyMaskRegionListRe = regexp.MustCompile(`(?s)<PrivacyMaskRegionList\b[^>]*>.*?</PrivacyMaskRegionList>|<PrivacyMaskRegionList\b[^>]*/>`)
	privacyMaskEnabledRe    = regexp.MustCompile(`(<enabled\b[^>]*>)[^<]*(</enabled>)`)
	privacyMaskRootOpenRe   = regexp.MustCompile(`<PrivacyMask\b[^>]*>`)
)

func clampTiandyCoord(v, minV, maxV int) int {
	if v < minV {
		return minV
	}
	if v > maxV {
		return maxV
	}
	return v
}

// PrivacyMaskRect represents one rectangular privacy mask region in Tiandy's
// native 0..10000 coordinate space (top-left origin).
type PrivacyMaskRect struct {
	ID      int
	Enabled bool
	X       int
	Y       int
	W       int
	H       int
}

// PrivacyMask mirrors GET/PUT /ISAPI/System/Video/inputs/channels/{ch1}/PrivacyMask.
type PrivacyMask struct {
	Enabled    bool
	MaxRegions int // parsed from <PrivacyMaskRegionList size="N"> (default 4)
	Regions    []PrivacyMaskRect
	RawXML     string
}

// GetPrivacyMask reads /ISAPI/System/Video/inputs/channels/{ch1}/PrivacyMask.
func (c *Client) GetPrivacyMask(ctx context.Context, ch1 int) (PrivacyMask, error) {
	if ch1 <= 0 {
		ch1 = 1
	}
	data, err := c.Do(ctx, http.MethodGet, fmt.Sprintf("/ISAPI/System/Video/inputs/channels/%d/PrivacyMask", ch1), nil)
	if err != nil {
		return PrivacyMask{}, err
	}
	type coordXML struct {
		X int `xml:"positionX"`
		Y int `xml:"positionY"`
	}
	type regionXML struct {
		ID      *int       `xml:"id"`
		Enabled string     `xml:"enabled"`
		Coords  []coordXML `xml:"RegionCoordinatesList>RegionCoordinates"`
	}
	type regionListXML struct {
		Size    int         `xml:"size,attr"`
		Regions []regionXML `xml:"PrivacyMaskRegion"`
	}
	var doc struct {
		Enabled    string        `xml:"enabled"`
		RegionList regionListXML `xml:"PrivacyMaskRegionList"`
	}
	_ = xml.Unmarshal(data, &doc)

	maxRegions := doc.RegionList.Size
	if maxRegions <= 0 {
		maxRegions = DefaultMaxPrivacyMaskRegions
	}

	out := PrivacyMask{
		Enabled:    parseBoolLoose(doc.Enabled),
		MaxRegions: maxRegions,
		Regions:    make([]PrivacyMaskRect, 0, len(doc.RegionList.Regions)),
		RawXML:     string(data),
	}
	for i, r := range doc.RegionList.Regions {
		if len(r.Coords) < 2 {
			continue
		}
		minX, maxX := r.Coords[0].X, r.Coords[0].X
		minY, maxY := r.Coords[0].Y, r.Coords[0].Y
		for _, pt := range r.Coords[1:] {
			if pt.X < minX {
				minX = pt.X
			}
			if pt.X > maxX {
				maxX = pt.X
			}
			if pt.Y < minY {
				minY = pt.Y
			}
			if pt.Y > maxY {
				maxY = pt.Y
			}
		}
		w := maxX - minX
		h := maxY - minY
		if w <= 0 || h <= 0 {
			continue
		}
		id := i
		if r.ID != nil {
			id = *r.ID
		}
		en := r.Enabled == "" || parseBoolLoose(r.Enabled)
		out.Regions = append(out.Regions, PrivacyMaskRect{
			ID: id, Enabled: en, X: minX, Y: minY, W: w, H: h,
		})
	}
	return out, nil
}

// SetPrivacyMask writes /ISAPI/System/Video/inputs/channels/{ch1}/PrivacyMask
// using GET-modify-PUT in Tiandy Web6 NVSS V26.1/V26.2 schema:
//   - 0-based <id>0..maxRegions-1</id>
//   - NO <enabled> child inside <PrivacyMaskRegion>
//   - Exactly 2 <RegionCoordinates> points per region: top-left (x1,y1) and
//     bottom-right (x2,y2) in 0..10000 space (sending 4 corners causes Tiandy
//     firmware to read pt[0] and pt[1] with y1==y1 -> zero height -> silent drop)
//   - Unused slots padded to maxRegions (default 4) with (0,0)-(0,0) so deleted
//     zones are explicitly cleared on the device.
func (c *Client) SetPrivacyMask(ctx context.Context, ch1 int, pm PrivacyMask) error {
	if ch1 <= 0 {
		ch1 = 1
	}
	rawXML := strings.TrimSpace(pm.RawXML)
	maxRegions := pm.MaxRegions
	if rawXML == "" {
		if cur, err := c.GetPrivacyMask(ctx, ch1); err == nil {
			rawXML = strings.TrimSpace(cur.RawXML)
			if maxRegions <= 0 && cur.MaxRegions > 0 {
				maxRegions = cur.MaxRegions
			}
		}
	}
	if maxRegions <= 0 {
		maxRegions = DefaultMaxPrivacyMaskRegions
	}

	active := make([]PrivacyMaskRect, 0, len(pm.Regions))
	if pm.Enabled {
		for _, r := range pm.Regions {
			if !r.Enabled || r.W <= 0 || r.H <= 0 {
				continue
			}
			active = append(active, r)
		}
	}
	if len(active) > maxRegions {
		maxRegions = len(active)
	}

	var listBuf strings.Builder
	listBuf.WriteString(`<PrivacyMaskRegionList>`)
	for m := 0; m < maxRegions; m++ {
		x1, y1, x2, y2 := 0, 0, 0, 0
		if pm.Enabled && m < len(active) {
			r := active[m]
			x1 = clampTiandyCoord(r.X, 0, PrivacyMaskCoordScale)
			y1 = clampTiandyCoord(r.Y, 0, PrivacyMaskCoordScale)
			x2 = clampTiandyCoord(r.X+r.W, x1, PrivacyMaskCoordScale)
			y2 = clampTiandyCoord(r.Y+r.H, y1, PrivacyMaskCoordScale)
			if x2 <= x1 || y2 <= y1 {
				x1, y1, x2, y2 = 0, 0, 0, 0
			}
		}
		fmt.Fprintf(&listBuf,
			`<PrivacyMaskRegion><id>%d</id><RegionCoordinatesList>`+
				`<RegionCoordinates><positionX>%d</positionX><positionY>%d</positionY></RegionCoordinates>`+
				`<RegionCoordinates><positionX>%d</positionX><positionY>%d</positionY></RegionCoordinates>`+
				`</RegionCoordinatesList></PrivacyMaskRegion>`,
			m, x1, y1, x2, y2,
		)
	}
	listBuf.WriteString(`</PrivacyMaskRegionList>`)
	regionListXML := listBuf.String()

	var body string
	if rawXML != "" && strings.Contains(rawXML, "<PrivacyMask") && strings.Contains(rawXML, "</PrivacyMask>") {
		body = rawXML
		// Replace PrivacyMaskRegionList FIRST so no legacy inner <enabled> tags
		// can interfere with root <PrivacyMask><enabled> replacement.
		if privacyMaskRegionListRe.MatchString(body) {
			body = privacyMaskRegionListRe.ReplaceAllString(body, regionListXML)
		} else {
			body = strings.Replace(body, "</PrivacyMask>", regionListXML+"</PrivacyMask>", 1)
		}
		enStr := strconv.FormatBool(pm.Enabled)
		if loc := privacyMaskEnabledRe.FindStringSubmatchIndex(body); loc != nil {
			body = body[:loc[3]] + enStr + body[loc[4]:]
		} else if loc := privacyMaskRootOpenRe.FindStringIndex(body); loc != nil {
			body = body[:loc[1]] + `<enabled>` + enStr + `</enabled>` + body[loc[1]:]
		}
	} else {
		body = fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?><PrivacyMask><enabled>%t</enabled>%s</PrivacyMask>`, pm.Enabled, regionListXML)
	}

	_, err := c.Do(ctx, http.MethodPut, fmt.Sprintf("/ISAPI/System/Video/inputs/channels/%d/PrivacyMask", ch1), stripOptMax([]byte(body)))
	return err
}

// ============================================================================
// Motion Detection (18x22 Grid, Schedule & VMD Trigger) + 5 System Exceptions
// ============================================================================

// MotionDetection mirrors GET/PUT /ISAPI/System/Video/inputs/channels/{ch1}/motionDetection.
type MotionDetection struct {
	Enabled          bool
	SensitivityLevel int // 0..100
	RowGranularity   int
	ColGranularity   int
	GridMapHex       string
	Grid             [][]bool // 18 rows x 22 cols
	RawXML           string
}

// MotionTimeBlock represents one scheduled guard window on a weekday (1=Mon..7=Sun).
type MotionTimeBlock struct {
	DayOfWeek int
	BeginTime string // "00:00:00"
	EndTime   string // "24:00:00"
}

// EventTriggerInfo mirrors <EventTrigger> for VMD and the 5 system exceptions.
type EventTriggerInfo struct {
	Key            string
	Enabled        bool
	Record         bool
	NotifyCenter   bool
	AudibleWarning bool
	MonitorWarning bool
	Email          bool
	AlarmOut       bool
	Snapshot       bool
	ExposureBright bool
	RawXML         string
}

// DecodeGridMapHex decodes an ISAPI/Tiandy hex gridMap into a rows×cols boolean matrix.
func DecodeGridMapHex(hexStr string, rows, cols int) [][]bool {
	if rows <= 0 {
		rows = 18
	}
	if cols <= 0 {
		cols = 22
	}
	clean := strings.Map(func(r rune) rune {
		if (r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F') {
			return r
		}
		return -1
	}, hexStr)
	bytesPerRow := (cols + 7) / 8
	hexPerRow := bytesPerRow * 2

	grid := make([][]bool, rows)
	for r := 0; r < rows; r++ {
		grid[r] = make([]bool, cols)
		off := r * hexPerRow
		if off+hexPerRow > len(clean) {
			continue
		}
		rowBytes, err := hex.DecodeString(clean[off : off+hexPerRow])
		if err != nil {
			continue
		}
		for c := 0; c < cols; c++ {
			bIdx := c / 8
			bit := 7 - uint(c%8)
			if bIdx < len(rowBytes) && (rowBytes[bIdx]&(1<<bit)) != 0 {
				grid[r][c] = true
			}
		}
	}
	return grid
}

// EncodeGridMapHex encodes a boolean grid into Tiandy's MSB-first hex gridMap string.
func EncodeGridMapHex(grid [][]bool) string {
	var b strings.Builder
	for _, row := range grid {
		cols := len(row)
		bytesPerRow := (cols + 7) / 8
		buf := make([]byte, bytesPerRow)
		for c, on := range row {
			if on {
				buf[c/8] |= 1 << (7 - uint(c%8))
			}
		}
		b.WriteString(strings.ToLower(hex.EncodeToString(buf)))
	}
	return b.String()
}

// GetMotionDetection reads /ISAPI/System/Video/inputs/channels/{ch1}/motionDetection.
func (c *Client) GetMotionDetection(ctx context.Context, ch1 int) (MotionDetection, error) {
	if ch1 <= 0 {
		ch1 = 1
	}
	data, err := c.Do(ctx, http.MethodGet, fmt.Sprintf("/ISAPI/System/Video/inputs/channels/%d/motionDetection", ch1), nil)
	if err != nil {
		return MotionDetection{}, err
	}
	rows := parseIntLoose(xmlField(data, "rowGranularity"))
	if rows <= 0 {
		rows = 18
	}
	cols := parseIntLoose(xmlField(data, "columnGranularity"))
	if cols <= 0 {
		cols = 22
	}
	sens := parseIntLoose(xmlField(data, "sensitivityLevel"))
	gridHex := xmlField(data, "gridMap")
	grid := DecodeGridMapHex(gridHex, rows, cols)
	return MotionDetection{
		Enabled:          parseBoolLoose(xmlField(data, "enabled")),
		SensitivityLevel: sens,
		RowGranularity:   rows,
		ColGranularity:   cols,
		GridMapHex:       gridHex,
		Grid:             grid,
		RawXML:           string(data),
	}, nil
}

// SetMotionDetection writes /ISAPI/System/Video/inputs/channels/{ch1}/motionDetection.
func (c *Client) SetMotionDetection(ctx context.Context, ch1 int, md MotionDetection) error {
	if ch1 <= 0 {
		ch1 = 1
	}
	rows := md.RowGranularity
	if rows <= 0 {
		rows = 18
	}
	cols := md.ColGranularity
	if cols <= 0 {
		cols = 22
	}
	gridHex := md.GridMapHex
	if len(md.Grid) > 0 {
		gridHex = EncodeGridMapHex(md.Grid)
	}
	var body string
	if strings.TrimSpace(md.RawXML) != "" {
		body = md.RawXML
		body = xmlSetTag(body, "enabled", strconv.FormatBool(md.Enabled))
		body = xmlSetTag(body, "sensitivityLevel", strconv.Itoa(md.SensitivityLevel))
		if gridHex != "" {
			body = xmlSetTag(body, "gridMap", gridHex)
		}
	} else {
		body = fmt.Sprintf(
			`<?xml version="1.0" encoding="UTF-8"?><MotionDetection><enabled>%t</enabled>`+
				`<Grid><rowGranularity>%d</rowGranularity><columnGranularity>%d</columnGranularity></Grid>`+
				`<MotionDetectionLayout><sensitivityLevel>%d</sensitivityLevel><layout><gridMap>%s</gridMap></layout></MotionDetectionLayout>`+
				`</MotionDetection>`,
			md.Enabled, rows, cols, md.SensitivityLevel, gridHex,
		)
	}
	_, err := c.Do(ctx, http.MethodPut, fmt.Sprintf("/ISAPI/System/Video/inputs/channels/%d/motionDetection", ch1), stripOptMax([]byte(body)))
	return err
}

// GetMotionSchedule reads /ISAPI/Event/schedules/motionDetections/{ch1}.
func (c *Client) GetMotionSchedule(ctx context.Context, ch1 int) ([]MotionTimeBlock, error) {
	if ch1 <= 0 {
		ch1 = 1
	}
	data, err := c.Do(ctx, http.MethodGet, fmt.Sprintf("/ISAPI/Event/schedules/motionDetections/%d", ch1), nil)
	if err != nil {
		return nil, err
	}
	type tbXML struct {
		DayOfWeek int `xml:"dayOfWeek"`
		TimeRange struct {
			Begin string `xml:"beginTime"`
			End   string `xml:"endTime"`
		} `xml:"TimeRange"`
	}
	var doc struct {
		Blocks []tbXML `xml:"TimeBlockList>TimeBlock"`
	}
	_ = xml.Unmarshal(data, &doc)
	out := make([]MotionTimeBlock, 0, len(doc.Blocks))
	for _, b := range doc.Blocks {
		if b.DayOfWeek < 1 || b.DayOfWeek > 7 {
			continue
		}
		out = append(out, MotionTimeBlock{
			DayOfWeek: b.DayOfWeek,
			BeginTime: b.TimeRange.Begin,
			EndTime:   b.TimeRange.End,
		})
	}
	return out, nil
}

// SetMotionSchedule writes /ISAPI/Event/schedules/motionDetections/{ch1}.
func (c *Client) SetMotionSchedule(ctx context.Context, ch1 int, blocks []MotionTimeBlock) error {
	if ch1 <= 0 {
		ch1 = 1
	}
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?><Schedule><TimeBlockList>`)
	for _, tb := range blocks {
		fmt.Fprintf(&b, `<TimeBlock><dayOfWeek>%d</dayOfWeek><TimeRange><beginTime>%s</beginTime><endTime>%s</endTime></TimeRange></TimeBlock>`,
			tb.DayOfWeek, xmlEscape(tb.BeginTime), xmlEscape(tb.EndTime))
	}
	b.WriteString(`</TimeBlockList></Schedule>`)
	_, err := c.Do(ctx, http.MethodPut, fmt.Sprintf("/ISAPI/Event/schedules/motionDetections/%d", ch1), []byte(b.String()))
	return err
}

// GetMotionTrigger reads /ISAPI/Event/triggers/VMD/channels/{ch1}.
func (c *Client) GetMotionTrigger(ctx context.Context, ch1 int) (EventTriggerInfo, error) {
	if ch1 <= 0 {
		ch1 = 1
	}
	return c.getEventTrigger(ctx, fmt.Sprintf("/ISAPI/Event/triggers/VMD/channels/%d", ch1), "VMD")
}

// SetMotionTrigger writes /ISAPI/Event/triggers/VMD/channels/{ch1}.
func (c *Client) SetMotionTrigger(ctx context.Context, ch1 int, trig EventTriggerInfo) error {
	if ch1 <= 0 {
		ch1 = 1
	}
	return c.setEventTrigger(ctx, fmt.Sprintf("/ISAPI/Event/triggers/VMD/channels/%d", ch1), "VMD", ch1, trig)
}

// Canonical Tiandy exception trigger route suffixes (all 5 verified live on .219 & .188).
var TiandyExceptionRoutes = []string{"diskfull", "diskerror", "nicbroken", "ipconflict", "illaccess"}

// GetExceptionTrigger reads /ISAPI/Event/triggers/{excType}.
func (c *Client) GetExceptionTrigger(ctx context.Context, excType string) (EventTriggerInfo, error) {
	key := strings.ToLower(strings.TrimSpace(excType))
	return c.getEventTrigger(ctx, "/ISAPI/Event/triggers/"+key, key)
}

// SetExceptionTrigger writes /ISAPI/Event/triggers/{excType}.
func (c *Client) SetExceptionTrigger(ctx context.Context, excType string, trig EventTriggerInfo) error {
	key := strings.ToLower(strings.TrimSpace(excType))
	return c.setEventTrigger(ctx, "/ISAPI/Event/triggers/"+key, key, 0, trig)
}

// GetAllExceptionTriggers reads all 5 live Tiandy exception triggers.
func (c *Client) GetAllExceptionTriggers(ctx context.Context) ([]EventTriggerInfo, error) {
	out := make([]EventTriggerInfo, 0, len(TiandyExceptionRoutes))
	var firstErr error
	for _, key := range TiandyExceptionRoutes {
		it, err := c.GetExceptionTrigger(ctx, key)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			if errors.Is(err, ErrAuthFailed) || errors.Is(err, ErrAccountLocked) || errors.Is(err, ErrAuthorityDenied) {
				return nil, err
			}
			continue
		}
		out = append(out, it)
	}
	if len(out) == 0 && firstErr != nil {
		return nil, firstErr
	}
	return out, nil
}

func (c *Client) getEventTrigger(ctx context.Context, path, key string) (EventTriggerInfo, error) {
	data, err := c.Do(ctx, http.MethodGet, path, nil)
	if err != nil {
		return EventTriggerInfo{}, err
	}
	type notifXML struct {
		Method string `xml:"notificationMethod"`
	}
	var doc struct {
		Enabled string     `xml:"enabled"`
		Notifs  []notifXML `xml:"EventTriggerNotificationList>EventTriggerNotification"`
	}
	_ = xml.Unmarshal(data, &doc)
	info := EventTriggerInfo{
		Key:     key,
		Enabled: doc.Enabled == "" || parseBoolLoose(doc.Enabled),
		RawXML:  string(data),
	}
	for _, n := range doc.Notifs {
		switch strings.ToLower(strings.TrimSpace(n.Method)) {
		case "record", "rec":
			info.Record = true
		case "center", "upload", "uploadcenter", "notify":
			info.NotifyCenter = true
		case "beep", "audible", "buzzer", "sound":
			info.AudibleWarning = true
		case "monitor", "monitorwarning", "screen":
			info.MonitorWarning = true
		case "email", "mail":
			info.Email = true
		case "io", "alarmout", "output":
			info.AlarmOut = true
		case "snapshot", "capture":
			info.Snapshot = true
		case "exposurebright", "whitelight":
			info.ExposureBright = true
		}
	}
	return info, nil
}

func (c *Client) setEventTrigger(ctx context.Context, path, eventType string, ch1 int, trig EventTriggerInfo) error {
	var methods []string
	if trig.Record {
		methods = append(methods, "record")
	}
	if trig.NotifyCenter {
		methods = append(methods, "upload")
	}
	if trig.AudibleWarning {
		methods = append(methods, "beep")
	}
	if trig.MonitorWarning {
		methods = append(methods, "monitor")
	}
	if trig.Email {
		methods = append(methods, "email")
	}
	if trig.AlarmOut {
		methods = append(methods, "IO")
	}
	if trig.Snapshot {
		methods = append(methods, "snapshot")
	}
	if trig.ExposureBright {
		methods = append(methods, "exposureBright")
	}
	enabled := trig.Enabled || len(methods) > 0
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?><EventTrigger>`)
	fmt.Fprintf(&b, `<id>%s</id><eventType>%s</eventType><enabled>%t</enabled>`, xmlEscape(eventType), xmlEscape(eventType), enabled)
	if ch1 > 0 {
		fmt.Fprintf(&b, `<videoInputChannelID>%d</videoInputChannelID>`, ch1)
	}
	b.WriteString(`<EventTriggerNotificationList>`)
	for i, m := range methods {
		fmt.Fprintf(&b, `<EventTriggerNotification><id>%d</id><notificationMethod>%s</notificationMethod></EventTriggerNotification>`, i+1, xmlEscape(m))
	}
	b.WriteString(`</EventTriggerNotificationList></EventTrigger>`)
	_, err := c.Do(ctx, http.MethodPut, path, []byte(b.String()))
	return err
}

// ============================================================================
// Picture / ISP Suite (All 12+ Live-Verified Sub-Endpoints)
// ============================================================================

// PictureBundle aggregates Tiandy's modular /CGI/Image/channels/{ch1}/* endpoints.
type PictureBundle struct {
	Brightness        int
	Contrast          int
	Saturation        int
	Hue               int
	Sharpness         int
	WDRMode           string // "close" | "open" | "auto"
	WDRLevel          int
	BLCEnabled        bool
	HLCEnabled        bool
	HLCLevel          int
	WhiteBalanceStyle string
	WhiteBalanceRed   int
	WhiteBalanceBlue  int
	NoiseReduceMode   string
	NoiseReduceLevel  int
	SmartIRMode       string
	SmartIRLevel      int
	DefogEnabled      bool // Tiandy XML tag: <enbaled>
	DefogLevel        int
	ImageStyle        string
	SceneMode         string
	IRLightMode       string // "inside" | "gray" | "color" | "schedule"
	IRLampMode        string
	IRLampPower       int
	WhiteLightType    string
	WhiteLightPower   int
	WhiteLightOn      bool
	VideoTurn         int // 1=MirrorH, 2=FlipV, 4=Normal, 5=180deg
}

// GetPictureBundle reads Tiandy's modular ISP endpoints (template/0 + irLight +
// WhiteLight + VideoTurn). Individual absent sub-endpoints are gracefully
// skipped so all Tiandy SKUs work cleanly.
func (c *Client) GetPictureBundle(ctx context.Context, ch1 int) (PictureBundle, error) {
	if ch1 <= 0 {
		ch1 = 1
	}
	p := PictureBundle{
		Brightness: 50, Contrast: 50, Saturation: 50, Hue: 50, Sharpness: 50,
		VideoTurn: 4,
	}
	base := fmt.Sprintf("/CGI/Image/channels/%d", ch1)

	// color is the mandatory baseline endpoint; surface auth/network errors here.
	colData, err := c.Do(ctx, http.MethodGet, base+"/color/template/0", nil)
	if err != nil {
		return PictureBundle{}, err
	}
	p.Brightness = parseIntLoose(xmlField(colData, "brightnessLevel"))
	p.Contrast = parseIntLoose(xmlField(colData, "contrastLevel"))
	p.Saturation = parseIntLoose(xmlField(colData, "saturationLevel"))
	p.Hue = parseIntLoose(xmlField(colData, "hueLevel"))

	if d, e := c.Do(ctx, http.MethodGet, base+"/sharpness/template/0", nil); e == nil {
		p.Sharpness = parseIntLoose(firstNonEmpty(xmlField(d, "SharpnessLevel"), xmlField(d, "sharpnessLevel")))
	}
	if d, e := c.Do(ctx, http.MethodGet, base+"/WDREX/template/0", nil); e == nil {
		p.WDRMode = firstNonEmpty(xmlField(d, "mode"), "close")
		p.WDRLevel = parseIntLoose(firstNonEmpty(xmlField(d, "WDRLevel"), xmlField(d, "level")))
	}
	if d, e := c.Do(ctx, http.MethodGet, base+"/BLC/template/0", nil); e == nil {
		p.BLCEnabled = parseBoolLoose(firstNonEmpty(xmlField(d, "enabled"), xmlField(d, "mode")))
	}
	if d, e := c.Do(ctx, http.MethodGet, base+"/lightSuppression/template/0", nil); e == nil {
		p.HLCEnabled = parseBoolLoose(firstNonEmpty(xmlField(d, "enabled"), xmlField(d, "mode")))
		p.HLCLevel = parseIntLoose(xmlField(d, "level"))
	}
	if d, e := c.Do(ctx, http.MethodGet, base+"/whiteBalance/template/0", nil); e == nil {
		p.WhiteBalanceStyle = firstNonEmpty(xmlField(d, "WhiteBalanceStyle"), xmlField(d, "mode"), "auto")
		p.WhiteBalanceRed = parseIntLoose(firstNonEmpty(xmlField(d, "WhiteBalanceRed"), xmlField(d, "Red")))
		p.WhiteBalanceBlue = parseIntLoose(firstNonEmpty(xmlField(d, "WhiteBalanceBlue"), xmlField(d, "Blue")))
	}
	if d, e := c.Do(ctx, http.MethodGet, base+"/noiseReduce/template/0", nil); e == nil {
		p.NoiseReduceMode = firstNonEmpty(xmlField(d, "mode"), "close")
		p.NoiseReduceLevel = parseIntLoose(firstNonEmpty(xmlField(d, "generalLevel"), xmlField(d, "InterFrame"), xmlField(d, "Frame")))
	}
	if d, e := c.Do(ctx, http.MethodGet, base+"/smartIR/template/0/type/0", nil); e == nil {
		p.SmartIRMode = firstNonEmpty(xmlField(d, "mode"), xmlField(d, "enabled"))
		p.SmartIRLevel = parseIntLoose(xmlField(d, "level"))
	}
	if d, e := c.Do(ctx, http.MethodGet, base+"/Defog/template/0", nil); e == nil {
		// Note live-verified Tiandy typo: <enbaled>!
		p.DefogEnabled = parseBoolLoose(firstNonEmpty(xmlField(d, "enbaled"), xmlField(d, "enabled"), xmlField(d, "mode")))
		p.DefogLevel = parseIntLoose(xmlField(d, "level"))
	}
	if d, e := c.Do(ctx, http.MethodGet, base+"/ImageStyle/template/0", nil); e == nil {
		p.ImageStyle = firstNonEmpty(xmlField(d, "style"), xmlField(d, "ImageStyle"))
	}
	if d, e := c.Do(ctx, http.MethodGet, base+"/SceneMode/template/0", nil); e == nil {
		p.SceneMode = firstNonEmpty(xmlField(d, "DoorMode"), xmlField(d, "sceneMode"))
	}
	if d, e := c.Do(ctx, http.MethodGet, base+"/irLight", nil); e == nil {
		p.IRLightMode = firstNonEmpty(xmlField(d, "mode"), "inside")
		p.IRLampMode = xmlField(d, "infraredLampMode")
		p.IRLampPower = parseIntLoose(xmlField(d, "infraredLampPower"))
	}
	if wl, e := c.GetWhiteLight(ctx, ch1); e == nil {
		p.WhiteLightType = wl.ControlType
		p.WhiteLightPower = wl.Power
		p.WhiteLightOn = wl.Enabled
	}
	if d, e := c.Do(ctx, http.MethodGet, fmt.Sprintf("/CGI/Image/Channels/%d/VideoTurn", ch1), nil); e == nil {
		if n := parseIntLoose(firstNonEmpty(xmlField(d, "VideoTurn"), xmlField(d, "mode"), xmlField(d, "type"))); n > 0 {
			p.VideoTurn = n
		}
	}
	return p, nil
}

// SetColor writes /CGI/Image/channels/{ch1}/color/template/0.
func (c *Client) SetColor(ctx context.Context, ch1, brightness, contrast, saturation, hue int) error {
	body := fmt.Sprintf(
		`<?xml version="1.0" encoding="UTF-8"?><Color><brightnessLevel>%d</brightnessLevel><contrastLevel>%d</contrastLevel><saturationLevel>%d</saturationLevel><hueLevel>%d</hueLevel></Color>`,
		brightness, contrast, saturation, hue,
	)
	_, err := c.Do(ctx, http.MethodPut, fmt.Sprintf("/CGI/Image/channels/%d/color/template/0", maxInt(ch1, 1)), []byte(body))
	return err
}

// SetSharpness writes /CGI/Image/channels/{ch1}/sharpness/template/0.
func (c *Client) SetSharpness(ctx context.Context, ch1, level int) error {
	body := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?><Sharpness><SharpnessLevel>%d</SharpnessLevel></Sharpness>`, level)
	_, err := c.Do(ctx, http.MethodPut, fmt.Sprintf("/CGI/Image/channels/%d/sharpness/template/0", maxInt(ch1, 1)), []byte(body))
	return err
}

// SetWDR writes /CGI/Image/channels/{ch1}/WDREX/template/0.
func (c *Client) SetWDR(ctx context.Context, ch1 int, mode string, level int) error {
	body := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?><WDREX><mode>%s</mode><WDRLevel>%d</WDRLevel></WDREX>`, xmlEscape(mode), level)
	_, err := c.Do(ctx, http.MethodPut, fmt.Sprintf("/CGI/Image/channels/%d/WDREX/template/0", maxInt(ch1, 1)), []byte(body))
	return err
}

// SetBLC writes /CGI/Image/channels/{ch1}/BLC/template/0.
func (c *Client) SetBLC(ctx context.Context, ch1 int, enabled bool) error {
	body := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?><BLC><enabled>%t</enabled></BLC>`, enabled)
	_, err := c.Do(ctx, http.MethodPut, fmt.Sprintf("/CGI/Image/channels/%d/BLC/template/0", maxInt(ch1, 1)), []byte(body))
	return err
}

// SetHLC writes /CGI/Image/channels/{ch1}/lightSuppression/template/0.
func (c *Client) SetHLC(ctx context.Context, ch1 int, enabled bool, level int) error {
	body := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?><LightSuppression><enabled>%t</enabled><level>%d</level></LightSuppression>`, enabled, level)
	_, err := c.Do(ctx, http.MethodPut, fmt.Sprintf("/CGI/Image/channels/%d/lightSuppression/template/0", maxInt(ch1, 1)), []byte(body))
	return err
}

// SetWhiteBalance writes /CGI/Image/channels/{ch1}/whiteBalance/template/0.
func (c *Client) SetWhiteBalance(ctx context.Context, ch1 int, style string, red, blue int) error {
	body := fmt.Sprintf(
		`<?xml version="1.0" encoding="UTF-8"?><WhiteBalance><WhiteBalanceStyle>%s</WhiteBalanceStyle><WhiteBalanceRed>%d</WhiteBalanceRed><WhiteBalanceBlue>%d</WhiteBalanceBlue></WhiteBalance>`,
		xmlEscape(style), red, blue,
	)
	_, err := c.Do(ctx, http.MethodPut, fmt.Sprintf("/CGI/Image/channels/%d/whiteBalance/template/0", maxInt(ch1, 1)), []byte(body))
	return err
}

// SetNoiseReduce writes /CGI/Image/channels/{ch1}/noiseReduce/template/0.
func (c *Client) SetNoiseReduce(ctx context.Context, ch1 int, mode string, level int) error {
	body := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?><NoiseReduce><mode>%s</mode><generalLevel>%d</generalLevel></NoiseReduce>`, xmlEscape(mode), level)
	_, err := c.Do(ctx, http.MethodPut, fmt.Sprintf("/CGI/Image/channels/%d/noiseReduce/template/0", maxInt(ch1, 1)), []byte(body))
	return err
}

// SetSmartIR writes /CGI/Image/channels/{ch1}/smartIR/template/0/type/0.
func (c *Client) SetSmartIR(ctx context.Context, ch1 int, enabled bool, level int) error {
	mode := "close"
	if enabled {
		mode = "open"
	}
	body := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?><SmartIR><mode>%s</mode><enabled>%t</enabled><level>%d</level></SmartIR>`, mode, enabled, level)
	_, err := c.Do(ctx, http.MethodPut, fmt.Sprintf("/CGI/Image/channels/%d/smartIR/template/0/type/0", maxInt(ch1, 1)), []byte(body))
	return err
}

// SetDefog writes /CGI/Image/channels/{ch1}/Defog/template/0 using Tiandy's
// live-verified `<enbaled>` spelling.
func (c *Client) SetDefog(ctx context.Context, ch1 int, enabled bool, level int) error {
	body := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?><Defog><enbaled>%t</enbaled><level>%d</level></Defog>`, enabled, level)
	_, err := c.Do(ctx, http.MethodPut, fmt.Sprintf("/CGI/Image/channels/%d/Defog/template/0", maxInt(ch1, 1)), []byte(body))
	return err
}

// SetIRLight writes /CGI/Image/channels/{ch1}/irLight.
func (c *Client) SetIRLight(ctx context.Context, ch1 int, mode, lampMode string, power int) error {
	if lampMode == "" {
		lampMode = "auto"
	}
	body := fmt.Sprintf(
		`<?xml version="1.0" encoding="UTF-8"?><IrLight><mode>%s</mode><infraredLampMode>%s</infraredLampMode><infraredLampPower>%d</infraredLampPower></IrLight>`,
		xmlEscape(mode), xmlEscape(lampMode), power,
	)
	_, err := c.Do(ctx, http.MethodPut, fmt.Sprintf("/CGI/Image/channels/%d/irLight", maxInt(ch1, 1)), []byte(body))
	return err
}

// SetVideoTurn writes /CGI/Image/Channels/{ch1}/VideoTurn/{mode}
// (1=MirrorH, 2=FlipV, 4=Normal, 5=180°).
func (c *Client) SetVideoTurn(ctx context.Context, ch1, mode int) error {
	_, err := c.Do(ctx, http.MethodPut, fmt.Sprintf("/CGI/Image/Channels/%d/VideoTurn/%d", maxInt(ch1, 1), mode), nil)
	return err
}

// WhiteLightConfig mirrors GET/PUT /ISAPI/Image/channels/{ch1}/WhiteLight.
type WhiteLightConfig struct {
	ControlType string // Tiandy tag: <contrltype> (e.g. "auto" | "manual" | "close" | "open")
	Power       int    // <infraredLampPower> 0..100
	Enabled     bool
	RawXML      string
}

// GetWhiteLight reads /ISAPI/Image/channels/{ch1}/WhiteLight.
func (c *Client) GetWhiteLight(ctx context.Context, ch1 int) (WhiteLightConfig, error) {
	if ch1 <= 0 {
		ch1 = 1
	}
	data, err := c.Do(ctx, http.MethodGet, fmt.Sprintf("/ISAPI/Image/channels/%d/WhiteLight", ch1), nil)
	if err != nil {
		return WhiteLightConfig{}, err
	}
	ct := firstNonEmpty(xmlField(data, "contrltype"), xmlField(data, "controlType"), xmlField(data, "mode"))
	pwr := parseIntLoose(firstNonEmpty(xmlField(data, "infraredLampPower"), xmlField(data, "power")))
	en := parseBoolLoose(xmlField(data, "enabled"))
	if !en {
		low := strings.ToLower(strings.TrimSpace(ct))
		en = low == "open" || low == "on" || low == "manual" && pwr > 0
	}
	return WhiteLightConfig{
		ControlType: ct,
		Power:       pwr,
		Enabled:     en,
		RawXML:      string(data),
	}, nil
}

// SetWhiteLight writes /ISAPI/Image/channels/{ch1}/WhiteLight (preserving
// Tiandy's `<contrltype>` spelling).
func (c *Client) SetWhiteLight(ctx context.Context, ch1 int, cfg WhiteLightConfig) error {
	if ch1 <= 0 {
		ch1 = 1
	}
	ct := cfg.ControlType
	if ct == "" {
		if cfg.Enabled {
			ct = "manual"
		} else {
			ct = "close"
		}
	}
	pwr := cfg.Power
	if cfg.Enabled && pwr <= 0 {
		pwr = 100
	}
	if !cfg.Enabled {
		pwr = 0
	}
	body := fmt.Sprintf(
		`<?xml version="1.0" encoding="UTF-8"?><WhiteLight><contrltype>%s</contrltype><infraredLampPower>%d</infraredLampPower><enabled>%t</enabled></WhiteLight>`,
		xmlEscape(ct), pwr, cfg.Enabled,
	)
	_, err := c.Do(ctx, http.MethodPut, fmt.Sprintf("/ISAPI/Image/channels/%d/WhiteLight", ch1), []byte(body))
	return err
}

// ============================================================================
// Smart AI / SMD & Active Deterrence Audio
// ============================================================================

// SmartCapabilities summarizes GET /ISAPI/Smart/channels/{ch1}/capabilities.
type SmartCapabilities struct {
	HumanDetect    bool
	LineDetection  bool
	FieldDetection bool
	RawSupport     map[string]bool
}

// GetSmartCapabilities reads /ISAPI/Smart/channels/{ch1}/capabilities.
func (c *Client) GetSmartCapabilities(ctx context.Context, ch1 int) (SmartCapabilities, error) {
	if ch1 <= 0 {
		ch1 = 1
	}
	data, err := c.Do(ctx, http.MethodGet, fmt.Sprintf("/ISAPI/Smart/channels/%d/capabilities", ch1), nil)
	if err != nil {
		return SmartCapabilities{}, err
	}
	out := SmartCapabilities{RawSupport: make(map[string]bool)}
	dec := xml.NewDecoder(bytes.NewReader(data))
	var curName string
	var inSupport bool
	for {
		tok, derr := dec.Token()
		if derr != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			low := strings.ToLower(t.Name.Local)
			if low == "issupport" || low == "support" {
				inSupport = true
			} else if low != "smartcaplist" && low != "smartcap" && low != "smartcapabilities" && low != "capabilities" && low != "eventtype" && low != "name" {
				curName = t.Name.Local
			}
			for _, attr := range t.Attr {
				if strings.EqualFold(attr.Name.Local, "type") || strings.EqualFold(attr.Name.Local, "name") {
					curName = attr.Value
				}
			}
		case xml.CharData:
			val := strings.TrimSpace(string(t))
			if val == "" {
				continue
			}
			if inSupport && curName != "" {
				sup := parseBoolLoose(val)
				out.RawSupport[curName] = sup
				switch strings.ToLower(curName) {
				case "humandetect", "human", "persondetect":
					out.HumanDetect = sup
				case "linedetection", "tripwire":
					out.LineDetection = sup
				case "fielddetection", "perimeter", "intrusion":
					out.FieldDetection = sup
				}
			}
		case xml.EndElement:
			low := strings.ToLower(t.Name.Local)
			if low == "issupport" || low == "support" {
				inSupport = false
			}
		}
	}
	return out, nil
}

// SmartRuleConfig mirrors HumanDetect / LineDetection / FieldDetection XML.
type SmartRuleConfig struct {
	RuleType    string // "HumanDetect" | "LineDetection" | "FieldDetection"
	Enabled     bool
	Sensitivity int // 0..100
	Human       bool
	Vehicle     bool
	RawXML      string
}

func smartRulePath(ruleType string, ch1 int) string {
	return fmt.Sprintf("/CGI/Smart/%s/1/channels/%d/Scene/0/Model/1", ruleType, maxInt(ch1, 1))
}

// GetSmartRule reads HumanDetect, LineDetection, or FieldDetection rule config.
func (c *Client) GetSmartRule(ctx context.Context, ruleType string, ch1 int) (SmartRuleConfig, error) {
	data, err := c.Do(ctx, http.MethodGet, smartRulePath(ruleType, ch1), nil)
	if err != nil {
		return SmartRuleConfig{}, err
	}
	en := parseBoolLoose(firstNonEmpty(xmlField(data, "enabled"), xmlField(data, "enable")))
	sens := parseIntLoose(firstNonEmpty(xmlField(data, "sensitivityLevel"), xmlField(data, "sensitivity")))
	if sens <= 0 {
		sens = 50
	}
	human := true
	if v := firstNonEmpty(xmlField(data, "humanDetect"), xmlField(data, "personEnable"), xmlField(data, "human")); v != "" {
		human = parseBoolLoose(v)
	}
	veh := false
	if v := firstNonEmpty(xmlField(data, "vehicleDetect"), xmlField(data, "carEnable"), xmlField(data, "vehicle")); v != "" {
		veh = parseBoolLoose(v)
	}
	return SmartRuleConfig{
		RuleType:    ruleType,
		Enabled:     en,
		Sensitivity: sens,
		Human:       human,
		Vehicle:     veh,
		RawXML:      string(data),
	}, nil
}

// SetSmartRule writes HumanDetect, LineDetection, or FieldDetection rule config.
func (c *Client) SetSmartRule(ctx context.Context, ruleType string, ch1 int, cfg SmartRuleConfig) error {
	var body string
	if strings.TrimSpace(cfg.RawXML) != "" {
		body = cfg.RawXML
		if strings.Contains(body, "<enabled") {
			body = xmlSetTag(body, "enabled", strconv.FormatBool(cfg.Enabled))
		} else if strings.Contains(body, "<enable") {
			body = xmlSetTag(body, "enable", strconv.FormatBool(cfg.Enabled))
		}
		if strings.Contains(body, "<sensitivityLevel") {
			body = xmlSetTag(body, "sensitivityLevel", strconv.Itoa(cfg.Sensitivity))
		} else if strings.Contains(body, "<sensitivity") {
			body = xmlSetTag(body, "sensitivity", strconv.Itoa(cfg.Sensitivity))
		}
		if strings.Contains(body, "<humanDetect") {
			body = xmlSetTag(body, "humanDetect", strconv.FormatBool(cfg.Human))
		}
		if strings.Contains(body, "<vehicleDetect") {
			body = xmlSetTag(body, "vehicleDetect", strconv.FormatBool(cfg.Vehicle))
		}
	} else {
		body = fmt.Sprintf(
			`<?xml version="1.0" encoding="UTF-8"?><%s><enabled>%t</enabled><sensitivityLevel>%d</sensitivityLevel><humanDetect>%t</humanDetect><vehicleDetect>%t</vehicleDetect></%s>`,
			ruleType, cfg.Enabled, cfg.Sensitivity, cfg.Human, cfg.Vehicle, ruleType,
		)
	}
	_, err := c.Do(ctx, http.MethodPut, smartRulePath(ruleType, ch1), stripOptMax([]byte(body)))
	return err
}

// PlayAudio triggers or stops speaker deterrence audio via PUT /CGI/Event/PlayAudio.
// action: 1 = start playing sampleNo, -1 / -2 = stop.
func (c *Client) PlayAudio(ctx context.Context, ch1, sampleNo, action int) error {
	if ch1 <= 0 {
		ch1 = 1
	}
	if sampleNo <= 0 {
		sampleNo = 1
	}
	body := fmt.Sprintf(
		`<?xml version="1.0" encoding="UTF-8"?><PlayAudioInfo><channelID>%d</channelID><type>0</type><sampleNo>%d</sampleNo><action>%d</action></PlayAudioInfo>`,
		ch1, sampleNo, action,
	)
	_, err := c.Do(ctx, http.MethodPut, "/CGI/Event/PlayAudio", []byte(body))
	return err
}

// ============================================================================
// PTZ Control & Presets (ISAPI + ONVIF /onvif/ptz GetPresets Fallback)
// ============================================================================

// PTZPreset holds one saved PTZ preset point (1..256).
type PTZPreset struct {
	ID   int
	Name string
	Pan  float64
	Tilt float64
	Zoom float64
}

// PTZContinuous sends PUT /ISAPI/PTZCtrl/channels/{ch1}/continuous with pan,
// tilt, zoom velocities in [-100..100] (0,0,0 stops motion).
func (c *Client) PTZContinuous(ctx context.Context, ch1, pan, tilt, zoom int) error {
	if ch1 <= 0 {
		ch1 = 1
	}
	body := fmt.Sprintf(
		`<?xml version="1.0" encoding="UTF-8"?><PTZData><pan>%d</pan><tilt>%d</tilt><zoom>%d</zoom></PTZData>`,
		pan, tilt, zoom,
	)
	_, err := c.Do(ctx, http.MethodPut, fmt.Sprintf("/ISAPI/PTZCtrl/channels/%d/continuous", ch1), []byte(body))
	return err
}

// GetPTZPresets reads saved PTZ presets from GET /ISAPI/PTZCtrl/channels/{ch1}/presets,
// falling back to ONVIF /onvif/ptz GetPresets (verified 200 OK on TC-C130N).
func (c *Client) GetPTZPresets(ctx context.Context, ch1 int) ([]PTZPreset, error) {
	if ch1 <= 0 {
		ch1 = 1
	}
	data, err := c.Do(ctx, http.MethodGet, fmt.Sprintf("/ISAPI/PTZCtrl/channels/%d/presets", ch1), nil)
	if err == nil {
		type pXML struct {
			ID   int    `xml:"id"`
			Name string `xml:"presetName"`
		}
		var doc struct {
			Presets []pXML `xml:"PTZPreset"`
		}
		_ = xml.Unmarshal(data, &doc)
		out := make([]PTZPreset, 0, len(doc.Presets))
		for _, p := range doc.Presets {
			if p.ID <= 0 {
				continue
			}
			out = append(out, PTZPreset{ID: p.ID, Name: p.Name})
		}
		return out, nil
	}
	if errors.Is(err, ErrAuthFailed) || errors.Is(err, ErrAccountLocked) || errors.Is(err, ErrAuthorityDenied) {
		return nil, err
	}
	presets, oerr := c.GetPTZPresetsONVIF(ctx, ch1)
	if oerr == nil {
		return presets, nil
	}
	if errors.Is(oerr, ErrAuthFailed) || errors.Is(oerr, ErrAccountLocked) || errors.Is(oerr, ErrAuthorityDenied) {
		return nil, oerr
	}
	// On fixed non-PTZ Tiandy cameras (e.g. TC-C130N V26.2), /onvif/ptz returns
	// HTTP 400 SOAP fault (ErrInvalidParam) when the profile has no PTZ support.
	// Confirm against capabilities and map to calm ErrUnsupported (HTTP 501).
	var httpErr *HTTPStatusError
	if errors.Is(oerr, ErrInvalidParam) || (errors.As(oerr, &httpErr) && httpErr.StatusCode == http.StatusBadRequest) {
		if caps, cerr := c.GetAllCapabilities(ctx); cerr == nil {
			if !caps.HasPTZ() {
				return nil, fmt.Errorf("tiandy: PTZ presets unsupported on non-PTZ device: %w", ErrUnsupported)
			}
		} else if errors.Is(err, ErrUnsupported) || ch1 == 1 {
			return nil, fmt.Errorf("tiandy: PTZ presets unsupported: %w", ErrUnsupported)
		}
	}
	return nil, oerr
}

// GetPTZPresetsONVIF queries ONVIF PTZ GetPresets on /onvif/ptz.
func (c *Client) GetPTZPresetsONVIF(ctx context.Context, ch1 int) ([]PTZPreset, error) {
	if ch1 <= 0 {
		ch1 = 1
	}
	token := fmt.Sprintf("Profile_%d", ch1)
	body := fmt.Sprintf(`<tptz:GetPresets xmlns:tptz="http://www.onvif.org/ver20/ptz/wsdl"><tptz:ProfileToken>%s</tptz:ProfileToken></tptz:GetPresets>`, token)
	data, err := c.DoONVIF(ctx, "/onvif/ptz", "http://www.onvif.org/ver20/ptz/wsdl/GetPresets", body)
	if err != nil {
		return nil, err
	}
	var out []PTZPreset
	dec := xml.NewDecoder(bytes.NewReader(data))
	var cur *PTZPreset
	var curTag string
	seq := 0
	for {
		tok, derr := dec.Token()
		if derr != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			low := strings.ToLower(t.Name.Local)
			if low == "preset" {
				seq++
				p := PTZPreset{ID: seq}
				for _, attr := range t.Attr {
					if strings.EqualFold(attr.Name.Local, "token") {
						if n := parseIntLoose(attr.Value); n > 0 {
							p.ID = n
						}
					}
				}
				cur = &p
			} else if cur != nil {
				if low == "pantilt" {
					for _, attr := range t.Attr {
						if strings.EqualFold(attr.Name.Local, "x") {
							cur.Pan, _ = strconv.ParseFloat(attr.Value, 64)
						} else if strings.EqualFold(attr.Name.Local, "y") {
							cur.Tilt, _ = strconv.ParseFloat(attr.Value, 64)
						}
					}
				} else if low == "zoom" {
					for _, attr := range t.Attr {
						if strings.EqualFold(attr.Name.Local, "x") {
							cur.Zoom, _ = strconv.ParseFloat(attr.Value, 64)
						}
					}
				}
			}
			curTag = low
		case xml.CharData:
			if cur != nil && curTag == "name" {
				if val := strings.TrimSpace(string(t)); val != "" {
					cur.Name = val
				}
			}
		case xml.EndElement:
			if cur != nil && strings.EqualFold(t.Name.Local, "preset") {
				out = append(out, *cur)
				cur = nil
			}
			curTag = ""
		}
	}
	return out, nil
}

// SetPTZPreset saves preset id (1..256) via PUT /ISAPI/PTZCtrl/channels/{ch1}/presets/{id}.
func (c *Client) SetPTZPreset(ctx context.Context, ch1, presetID int, name string) error {
	if presetID < 1 || presetID > 256 {
		return fmt.Errorf("tiandy: preset id %d out of range [1..256]: %w", presetID, ErrInvalidParam)
	}
	if name == "" {
		name = fmt.Sprintf("Preset %d", presetID)
	}
	body := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?><PTZPreset><id>%d</id><presetName>%s</presetName></PTZPreset>`, presetID, xmlEscape(name))
	_, err := c.Do(ctx, http.MethodPut, fmt.Sprintf("/ISAPI/PTZCtrl/channels/%d/presets/%d", maxInt(ch1, 1), presetID), []byte(body))
	return err
}

// GotoPTZPreset invokes preset id via PUT /ISAPI/PTZCtrl/channels/{ch1}/presets/{id}/goto.
func (c *Client) GotoPTZPreset(ctx context.Context, ch1, presetID int) error {
	if presetID < 1 || presetID > 256 {
		return fmt.Errorf("tiandy: preset id %d out of range [1..256]: %w", presetID, ErrInvalidParam)
	}
	_, err := c.Do(ctx, http.MethodPut, fmt.Sprintf("/ISAPI/PTZCtrl/channels/%d/presets/%d/goto", maxInt(ch1, 1), presetID), nil)
	return err
}

// DeletePTZPreset deletes preset id via DELETE /ISAPI/PTZCtrl/channels/{ch1}/presets/{id}.
func (c *Client) DeletePTZPreset(ctx context.Context, ch1, presetID int) error {
	if presetID < 1 || presetID > 256 {
		return fmt.Errorf("tiandy: preset id %d out of range [1..256]: %w", presetID, ErrInvalidParam)
	}
	_, err := c.Do(ctx, http.MethodDelete, fmt.Sprintf("/ISAPI/PTZCtrl/channels/%d/presets/%d", maxInt(ch1, 1), presetID), nil)
	return err
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
