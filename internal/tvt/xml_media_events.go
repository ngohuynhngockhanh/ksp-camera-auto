package tvt

import (
	"context"
	"encoding/xml"
	"fmt"
	"strings"
)

// ============================================================================
// 1. Picture / ISP Settings (queryChlVideoParam / editChlVideoParam)
// ============================================================================

// ChlVideoParam represents NVMS-9000 channel picture/ISP tuning parameters.
type ChlVideoParam struct {
	ChannelID           string `json:"channelId,omitempty"`
	Bright              int    `json:"bright"`
	Contrast            int    `json:"contrast"`
	Hue                 int    `json:"hue"`
	Saturation          int    `json:"saturation"`
	SharpenSwitch       bool   `json:"sharpenSwitch"`
	SharpenValue        int    `json:"sharpenValue"`
	DenoiseSwitch       bool   `json:"denoiseSwitch"`
	DenoiseValue        int    `json:"denoiseValue"`
	FlipSwitch          bool   `json:"flipSwitch"`
	MirrorSwitch        bool   `json:"mirrorSwitch"`
	ImageRotate         string `json:"imageRotate,omitempty"`
	WDRSwitch           bool   `json:"wdrSwitch"`
	WDRValue            int    `json:"wdrValue"`
	BLCMode             string `json:"blcMode,omitempty"` // off | BLC | HLC | HWDR
	HWDRLevel           int    `json:"hwdrLevel,omitempty"`
	IRCutMode           string `json:"irCutMode,omitempty"` // auto | day | night | schedule
	SmartIRSwitch       bool   `json:"smartIRSwitch"`
	SmartIRLevel        int    `json:"smartIRLevel,omitempty"`
	WhiteLightMode      string `json:"whiteLightMode,omitempty"`
	WhiteLightStrength  int    `json:"whiteLightStrength,omitempty"`
	WhiteBalanceMode    string `json:"whiteBalanceMode,omitempty"` // auto | manual
	WhiteBalanceRed     int    `json:"whiteBalanceRed,omitempty"`
	WhiteBalanceBlue    int    `json:"whiteBalanceBlue,omitempty"`
	Antiflicker         string `json:"antiflicker,omitempty"` // 50Hz | 60Hz | off
	FogReductionSwitch  bool   `json:"fogReductionSwitch"`
	FogReductionMode    string `json:"fogReductionMode,omitempty"`
	FogReductionLevel   int    `json:"fogReductionLevel,omitempty"`
	Shutter             string `json:"shutter,omitempty"`
	GainMode            string `json:"gainMode,omitempty"`
	Gain                int    `json:"gain,omitempty"`
}

// GetChlVideoParam queries ISP/picture parameters for 0-based channel ch0 via POST /queryChlVideoParam.
func (c *Client) GetChlVideoParam(ctx context.Context, ch0 int) (*ChlVideoParam, error) {
	chID := c.ChannelID(ctx, ch0)
	data, err := c.CallXML(ctx, "queryChlVideoParam", fmt.Sprintf(`<condition><chlId>%s</chlId></condition>`, xmlEscapeText(chID)))
	if err != nil {
		return nil, err
	}
	type videoParamNode struct {
		ID         string `xml:"id,attr"`
		Bright     string `xml:"bright"`
		Contrast   string `xml:"contrast"`
		Hue        string `xml:"hue"`
		Saturation string `xml:"saturation"`
		Sharpen    struct {
			Switch string `xml:"switch"`
			Value  string `xml:"value"`
		} `xml:"sharpen"`
		Denoise struct {
			Switch string `xml:"switch"`
			Value  string `xml:"value"`
		} `xml:"denoise"`
		FlipSwitch   string `xml:"flipSwitch"`
		MirrorSwitch string `xml:"mirrorSwitch"`
		ImageRotate  string `xml:"imageRotate"`
		WDR          struct {
			Switch string `xml:"switch"`
			Value  string `xml:"value"`
		} `xml:"WDR"`
		BLC struct {
			Mode      string `xml:"mode"`
			HWDRLevel string `xml:"HWDRLevel"`
		} `xml:"backlightCompensation"`
		IRCutMode string `xml:"IRCutMode"`
		SmartIR   struct {
			Switch string `xml:"switch"`
			Level  string `xml:"level"`
		} `xml:"smartIR"`
		Whitelight struct {
			Mode     string `xml:"WhitelightMode"`
			Strength string `xml:"WhitelightStrength"`
		} `xml:"Whitelight"`
		WhiteBalance struct {
			Mode string `xml:"mode"`
			Red  string `xml:"red"`
			Blue string `xml:"blue"`
		} `xml:"whiteBalance"`
		Antiflicker  string `xml:"antiflicker"`
		FogReduction struct {
			Switch string `xml:"switch"`
			Mode   string `xml:"mode"`
			Level  string `xml:"level"`
			Text   string `xml:",chardata"`
		} `xml:"fogReduction"`
		Shutter string `xml:"shutter"`
		Gain    struct {
			Mode  string `xml:"mode"`
			Value string `xml:"value"`
			Text  string `xml:",chardata"`
		} `xml:"gain"`
	}
	var env struct {
		Status    string `xml:"status"`
		ErrorCode string `xml:"errorCode"`
		Content   struct {
			Chl videoParamNode `xml:"chl"`
			videoParamNode
		} `xml:"content"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("tvt queryChlVideoParam decode: %w", err)
	}
	if err := xmlStatusErr("queryChlVideoParam", env.Status, env.ErrorCode); err != nil {
		return nil, err
	}
	n := env.Content.Chl
	if n.ID == "" && n.Bright == "" && n.Contrast == "" && n.IRCutMode == "" && n.BLC.Mode == "" {
		n = env.Content.videoParamNode
	}
	id := strings.TrimSpace(n.ID)
	if id == "" {
		id = chID
	}
	fogMode := strings.TrimSpace(n.FogReduction.Mode)
	fogSwitch := xmlBool(n.FogReduction.Switch)
	if fogMode == "" && !fogSwitch {
		txt := strings.TrimSpace(n.FogReduction.Text)
		if txt != "" {
			fogMode = txt
			fogSwitch = xmlBool(txt) || (!strings.EqualFold(txt, "off") && !strings.EqualFold(txt, "close") && !strings.EqualFold(txt, "false"))
		}
	}
	gainVal := parseFlexibleInt(n.Gain.Value)
	if gainVal == 0 {
		gainVal = parseFlexibleInt(n.Gain.Text)
	}
	return &ChlVideoParam{
		ChannelID:          id,
		Bright:             parseFlexibleInt(n.Bright),
		Contrast:           parseFlexibleInt(n.Contrast),
		Hue:                parseFlexibleInt(n.Hue),
		Saturation:         parseFlexibleInt(n.Saturation),
		SharpenSwitch:      xmlBool(n.Sharpen.Switch),
		SharpenValue:       parseFlexibleInt(n.Sharpen.Value),
		DenoiseSwitch:      xmlBool(n.Denoise.Switch),
		DenoiseValue:       parseFlexibleInt(n.Denoise.Value),
		FlipSwitch:         xmlBool(n.FlipSwitch),
		MirrorSwitch:       xmlBool(n.MirrorSwitch),
		ImageRotate:        strings.TrimSpace(n.ImageRotate),
		WDRSwitch:          xmlBool(n.WDR.Switch),
		WDRValue:           parseFlexibleInt(n.WDR.Value),
		BLCMode:            strings.TrimSpace(n.BLC.Mode),
		HWDRLevel:          parseFlexibleInt(n.BLC.HWDRLevel),
		IRCutMode:          strings.TrimSpace(n.IRCutMode),
		SmartIRSwitch:      xmlBool(n.SmartIR.Switch),
		SmartIRLevel:       parseFlexibleInt(n.SmartIR.Level),
		WhiteLightMode:     strings.TrimSpace(n.Whitelight.Mode),
		WhiteLightStrength: parseFlexibleInt(n.Whitelight.Strength),
		WhiteBalanceMode:   strings.TrimSpace(n.WhiteBalance.Mode),
		WhiteBalanceRed:    parseFlexibleInt(n.WhiteBalance.Red),
		WhiteBalanceBlue:   parseFlexibleInt(n.WhiteBalance.Blue),
		Antiflicker:        strings.TrimSpace(n.Antiflicker),
		FogReductionSwitch: fogSwitch,
		FogReductionMode:   fogMode,
		FogReductionLevel:  parseFlexibleInt(n.FogReduction.Level),
		Shutter:            strings.TrimSpace(n.Shutter),
		GainMode:           strings.TrimSpace(n.Gain.Mode),
		Gain:               gainVal,
	}, nil
}

// SetChlVideoParam writes ISP/picture parameters for 0-based channel ch0 via POST /editChlVideoParam.
func (c *Client) SetChlVideoParam(ctx context.Context, ch0 int, p ChlVideoParam) error {
	chID := strings.TrimSpace(p.ChannelID)
	if chID == "" {
		chID = c.ChannelID(ctx, ch0)
	}
	var b strings.Builder
	fmt.Fprintf(&b, `<content><chl id="%s">`, xmlEscapeText(chID))
	fmt.Fprintf(&b, `<bright>%d</bright><contrast>%d</contrast><hue>%d</hue><saturation>%d</saturation>`,
		p.Bright, p.Contrast, p.Hue, p.Saturation)
	fmt.Fprintf(&b, `<sharpen><switch>%s</switch><value>%d</value></sharpen>`, boolToXML(p.SharpenSwitch), p.SharpenValue)
	fmt.Fprintf(&b, `<denoise><switch>%s</switch><value>%d</value></denoise>`, boolToXML(p.DenoiseSwitch), p.DenoiseValue)
	fmt.Fprintf(&b, `<flipSwitch>%s</flipSwitch><mirrorSwitch>%s</mirrorSwitch>`, boolToXML(p.FlipSwitch), boolToXML(p.MirrorSwitch))
	if p.ImageRotate != "" {
		fmt.Fprintf(&b, `<imageRotate>%s</imageRotate>`, xmlEscapeText(p.ImageRotate))
	}
	fmt.Fprintf(&b, `<WDR><switch>%s</switch><value>%d</value></WDR>`, boolToXML(p.WDRSwitch), p.WDRValue)
	if p.BLCMode != "" || p.HWDRLevel > 0 {
		fmt.Fprintf(&b, `<backlightCompensation><mode>%s</mode><HWDRLevel>%d</HWDRLevel></backlightCompensation>`,
			xmlEscapeText(p.BLCMode), p.HWDRLevel)
	}
	if p.IRCutMode != "" {
		fmt.Fprintf(&b, `<IRCutMode>%s</IRCutMode>`, xmlEscapeText(p.IRCutMode))
	}
	fmt.Fprintf(&b, `<smartIR><switch>%s</switch><level>%d</level></smartIR>`, boolToXML(p.SmartIRSwitch), p.SmartIRLevel)
	if p.WhiteLightMode != "" || p.WhiteLightStrength > 0 {
		fmt.Fprintf(&b, `<Whitelight><WhitelightMode>%s</WhitelightMode><WhitelightStrength>%d</WhitelightStrength></Whitelight>`,
			xmlEscapeText(p.WhiteLightMode), p.WhiteLightStrength)
	}
	if p.WhiteBalanceMode != "" || p.WhiteBalanceRed > 0 || p.WhiteBalanceBlue > 0 {
		fmt.Fprintf(&b, `<whiteBalance><mode>%s</mode><red>%d</red><blue>%d</blue></whiteBalance>`,
			xmlEscapeText(p.WhiteBalanceMode), p.WhiteBalanceRed, p.WhiteBalanceBlue)
	}
	if p.Antiflicker != "" {
		fmt.Fprintf(&b, `<antiflicker>%s</antiflicker>`, xmlEscapeText(p.Antiflicker))
	}
	if p.FogReductionMode != "" || p.FogReductionSwitch || p.FogReductionLevel > 0 {
		fmt.Fprintf(&b, `<fogReduction><switch>%s</switch><mode>%s</mode><level>%d</level></fogReduction>`,
			boolToXML(p.FogReductionSwitch), xmlEscapeText(p.FogReductionMode), p.FogReductionLevel)
	}
	if p.Shutter != "" {
		fmt.Fprintf(&b, `<shutter>%s</shutter>`, xmlEscapeText(p.Shutter))
	}
	if p.GainMode != "" || p.Gain > 0 {
		fmt.Fprintf(&b, `<gain><mode>%s</mode><value>%d</value></gain>`, xmlEscapeText(p.GainMode), p.Gain)
	}
	b.WriteString(`</chl></content>`)
	resp, err := c.CallXML(ctx, "editChlVideoParam", b.String())
	if err != nil {
		return err
	}
	return checkXMLSuccess("editChlVideoParam", resp)
}

// ============================================================================
// 2. OSD, Watermark & Logo (query/edit IPChlORChlOSD, ChlWaterMark, IPChlORChlLogo)
// ============================================================================

// ChlOSDConfig holds channel name + date/time OSD overlay parameters.
type ChlOSDConfig struct {
	ChannelID       string `json:"channelId,omitempty"`
	NameSwitch      bool   `json:"nameSwitch"`
	Name            string `json:"name"`
	NameX           int    `json:"nameX"`
	NameY           int    `json:"nameY"`
	TimeSwitch      bool   `json:"timeSwitch"`
	TimeX           int    `json:"timeX"`
	TimeY           int    `json:"timeY"`
	DateFormat      string `json:"dateFormat,omitempty"` // e.g. "year-month-day" | "day/month/year"
	TimeFormat      string `json:"timeFormat,omitempty"` // "24" | "12"
	WatermarkSwitch bool   `json:"watermarkSwitch,omitempty"`
	WatermarkText   string `json:"watermarkText,omitempty"`
}

// GetChlOSD queries full OSD settings for 0-based channel ch0 via POST /queryIPChlORChlOSD.
func (c *Client) GetChlOSD(ctx context.Context, ch0 int) (*ChlOSDConfig, error) {
	chID := c.ChannelID(ctx, ch0)
	data, err := c.CallXML(ctx, "queryIPChlORChlOSD", fmt.Sprintf(`<condition><chlId>%s</chlId></condition>`, xmlEscapeText(chID)))
	if err != nil {
		return nil, err
	}
	var env struct {
		Status    string `xml:"status"`
		ErrorCode string `xml:"errorCode"`
		Content   struct {
			Chl struct {
				ID      string `xml:"id,attr"`
				ChlName struct {
					Switch string `xml:"switch"`
					X      string `xml:"X"`
					Y      string `xml:"Y"`
					Name   string `xml:"name"`
				} `xml:"chlName"`
				Time struct {
					Switch     string `xml:"switch"`
					X          string `xml:"X"`
					Y          string `xml:"Y"`
					DateFormat string `xml:"dateFormat"`
					TimeFormat string `xml:"timeFormat"`
				} `xml:"time"`
				Watermark struct {
					Switch string `xml:"switch"`
					Value  string `xml:"value"`
				} `xml:"watermark"`
				WaterMark struct {
					Switch     string `xml:"switch"`
					CustomText string `xml:"customText"`
					Value      string `xml:"value"`
				} `xml:"waterMark"`
			} `xml:"chl"`
		} `xml:"content"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("tvt queryIPChlORChlOSD decode: %w", err)
	}
	if err := xmlStatusErr("queryIPChlORChlOSD", env.Status, env.ErrorCode); err != nil {
		return nil, err
	}
	chl := env.Content.Chl
	id := strings.TrimSpace(chl.ID)
	if id == "" {
		id = chID
	}
	wmText, wmSwitch, _ := parseDualWatermark(chl.Watermark, chl.WaterMark)
	return &ChlOSDConfig{
		ChannelID:       id,
		NameSwitch:      xmlBool(chl.ChlName.Switch),
		Name:            strings.TrimSpace(chl.ChlName.Name),
		NameX:           parseFlexibleInt(chl.ChlName.X),
		NameY:           parseFlexibleInt(chl.ChlName.Y),
		TimeSwitch:      xmlBool(chl.Time.Switch),
		TimeX:           parseFlexibleInt(chl.Time.X),
		TimeY:           parseFlexibleInt(chl.Time.Y),
		DateFormat:      strings.TrimSpace(chl.Time.DateFormat),
		TimeFormat:      strings.TrimSpace(chl.Time.TimeFormat),
		WatermarkSwitch: wmSwitch,
		WatermarkText:   wmText,
	}, nil
}

// SetChlOSD writes channel name & time OSD settings via POST /editIPChlORChlOSD.
func (c *Client) SetChlOSD(ctx context.Context, ch0 int, cfg ChlOSDConfig) error {
	chID := strings.TrimSpace(cfg.ChannelID)
	if chID == "" {
		chID = c.ChannelID(ctx, ch0)
	}
	var b strings.Builder
	fmt.Fprintf(&b, `<content><chl id="%s">`, xmlEscapeText(chID))
	fmt.Fprintf(&b, `<chlName><switch>%s</switch><X>%d</X><Y>%d</Y><name><![CDATA[%s]]></name></chlName>`,
		boolToXML(cfg.NameSwitch), cfg.NameX, cfg.NameY, xmlEscapeCDATA(cfg.Name))
	fmt.Fprintf(&b, `<time><switch>%s</switch><X>%d</X><Y>%d</Y>`,
		boolToXML(cfg.TimeSwitch), cfg.TimeX, cfg.TimeY)
	if cfg.DateFormat != "" {
		fmt.Fprintf(&b, `<dateFormat>%s</dateFormat>`, xmlEscapeText(cfg.DateFormat))
	}
	if cfg.TimeFormat != "" {
		fmt.Fprintf(&b, `<timeFormat>%s</timeFormat>`, xmlEscapeText(cfg.TimeFormat))
	}
	b.WriteString(`</time></chl></content>`)
	resp, err := c.CallXML(ctx, "editIPChlORChlOSD", b.String())
	if err != nil {
		return err
	}
	return checkXMLSuccess("editIPChlORChlOSD", resp)
}

// ChlWaterMarkConfig represents channel watermark settings (dual tag compatible).
type ChlWaterMarkConfig struct {
	ChannelID string `json:"channelId,omitempty"`
	Switch    bool   `json:"switch"`
	Text      string `json:"text"`
}

// GetChlWaterMark reads watermark settings via POST /queryChlWaterMark,
// supporting both <watermark><value>/<switch> and <waterMark><switch>/<customText>.
func (c *Client) GetChlWaterMark(ctx context.Context, ch0 int) (*ChlWaterMarkConfig, error) {
	chID := c.ChannelID(ctx, ch0)
	data, err := c.CallXML(ctx, "queryChlWaterMark", fmt.Sprintf(`<condition><chlId>%s</chlId></condition>`, xmlEscapeText(chID)))
	if err != nil {
		return nil, err
	}
	type wmLower struct {
		Switch string `xml:"switch"`
		Value  string `xml:"value"`
	}
	type wmCamel struct {
		Switch     string `xml:"switch"`
		CustomText string `xml:"customText"`
		Value      string `xml:"value"`
	}
	var env struct {
		Status    string `xml:"status"`
		ErrorCode string `xml:"errorCode"`
		Content   struct {
			Chl struct {
				ID        string  `xml:"id,attr"`
				Watermark wmLower `xml:"watermark"`
				WaterMark wmCamel `xml:"waterMark"`
			} `xml:"chl"`
			Watermark wmLower `xml:"watermark"`
			WaterMark wmCamel `xml:"waterMark"`
		} `xml:"content"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("tvt queryChlWaterMark decode: %w", err)
	}
	if err := xmlStatusErr("queryChlWaterMark", env.Status, env.ErrorCode); err != nil {
		return nil, err
	}
	txt, sw, ok := parseDualWatermark(env.Content.Chl.Watermark, env.Content.Chl.WaterMark)
	if !ok {
		txt, sw, _ = parseDualWatermark(env.Content.Watermark, env.Content.WaterMark)
	}
	id := strings.TrimSpace(env.Content.Chl.ID)
	if id == "" {
		id = chID
	}
	return &ChlWaterMarkConfig{
		ChannelID: id,
		Switch:    sw,
		Text:      txt,
	}, nil
}

// SetChlWaterMark writes watermark settings via POST /editChlWaterMark,
// emitting both <watermark> and <waterMark> elements for cross-firmware compatibility.
func (c *Client) SetChlWaterMark(ctx context.Context, ch0 int, cfg ChlWaterMarkConfig) error {
	chID := strings.TrimSpace(cfg.ChannelID)
	if chID == "" {
		chID = c.ChannelID(ctx, ch0)
	}
	sw := boolToXML(cfg.Switch)
	escaped := xmlEscapeText(cfg.Text)
	inner := fmt.Sprintf(
		`<content><chl id="%s"><watermark><value>%s</value><switch>%s</switch></watermark><waterMark><switch>%s</switch><customText>%s</customText></waterMark></chl></content>`,
		xmlEscapeText(chID), escaped, sw, sw, escaped,
	)
	resp, err := c.CallXML(ctx, "editChlWaterMark", inner)
	if err != nil {
		return err
	}
	return checkXMLSuccess("editChlWaterMark", resp)
}

// ChlLogoConfig represents channel logo overlay settings.
type ChlLogoConfig struct {
	ChannelID string `json:"channelId,omitempty"`
	Switch    bool   `json:"switch"`
	Opacity   int    `json:"opacity"`
	X         int    `json:"x"`
	Y         int    `json:"y"`
}

// GetChlLogo reads channel logo overlay settings via POST /queryIPChlORChlLogo.
func (c *Client) GetChlLogo(ctx context.Context, ch0 int) (*ChlLogoConfig, error) {
	chID := c.ChannelID(ctx, ch0)
	data, err := c.CallXML(ctx, "queryIPChlORChlLogo", fmt.Sprintf(`<condition><chlId>%s</chlId></condition>`, xmlEscapeText(chID)))
	if err != nil {
		return nil, err
	}
	type logoNode struct {
		ID      string `xml:"id,attr"`
		Switch  string `xml:"switch"`
		Opacity string `xml:"opacity"`
		X       string `xml:"X"`
		Y       string `xml:"Y"`
	}
	var env struct {
		Status    string `xml:"status"`
		ErrorCode string `xml:"errorCode"`
		Content   struct {
			Chl  logoNode `xml:"chl"`
			Logo logoNode `xml:"logo"`
			logoNode
		} `xml:"content"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("tvt queryIPChlORChlLogo decode: %w", err)
	}
	if err := xmlStatusErr("queryIPChlORChlLogo", env.Status, env.ErrorCode); err != nil {
		return nil, err
	}
	n := env.Content.Chl
	if n.Switch == "" && n.Opacity == "" && n.X == "" {
		n = env.Content.Logo
	}
	if n.Switch == "" && n.Opacity == "" && n.X == "" {
		n = env.Content.logoNode
	}
	id := strings.TrimSpace(n.ID)
	if id == "" {
		id = chID
	}
	return &ChlLogoConfig{
		ChannelID: id,
		Switch:    xmlBool(n.Switch),
		Opacity:   parseFlexibleInt(n.Opacity),
		X:         parseFlexibleInt(n.X),
		Y:         parseFlexibleInt(n.Y),
	}, nil
}

// SetChlLogo updates channel logo overlay settings via POST /editIPChlORChlLogo.
func (c *Client) SetChlLogo(ctx context.Context, ch0 int, cfg ChlLogoConfig) error {
	chID := strings.TrimSpace(cfg.ChannelID)
	if chID == "" {
		chID = c.ChannelID(ctx, ch0)
	}
	inner := fmt.Sprintf(`<content><chl id="%s"><switch>%s</switch><opacity>%d</opacity><X>%d</X><Y>%d</Y></chl></content>`,
		xmlEscapeText(chID), boolToXML(cfg.Switch), cfg.Opacity, cfg.X, cfg.Y)
	resp, err := c.CallXML(ctx, "editIPChlORChlLogo", inner)
	if err != nil {
		return err
	}
	return checkXMLSuccess("editIPChlORChlLogo", resp)
}

// ============================================================================
// 3. Privacy Mask (queryPrivacyMask / editPrivacyMask)
// ============================================================================

// PrivacyMaskZoneXML describes one rectangular privacy mask zone.
type PrivacyMaskZoneXML struct {
	Index  int    `json:"index"`
	Switch bool   `json:"switch"`
	X      int    `json:"x"`
	Y      int    `json:"y"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
	Color  string `json:"color,omitempty"` // black | white | gray
}

// PrivacyMaskXML holds all privacy mask zones for one channel (typically 4).
// CanvasW and CanvasH carry explicit device coordinate bounds when advertised
// by firmware via XML max="..." attributes (e.g. 10000x10000 or 640x480); zero
// means firmware omitted explicit bounds.
type PrivacyMaskXML struct {
	ChannelID string               `json:"channelId,omitempty"`
	MaxCount  int                  `json:"maxCount"`
	CanvasW   int                  `json:"canvasW,omitempty"`
	CanvasH   int                  `json:"canvasH,omitempty"`
	Zones     []PrivacyMaskZoneXML `json:"zones"`
}

// GetPrivacyMask reads 4-zone privacy masks for 0-based channel ch0 via POST /queryPrivacyMask.
func (c *Client) GetPrivacyMask(ctx context.Context, ch0 int) (*PrivacyMaskXML, error) {
	chID := c.ChannelID(ctx, ch0)
	data, err := c.CallXML(ctx, "queryPrivacyMask", fmt.Sprintf(`<condition><chlId>%s</chlId></condition>`, xmlEscapeText(chID)))
	if err != nil {
		return nil, err
	}
	type coordField struct {
		Max   string `xml:"max,attr"`
		Value string `xml:",chardata"`
	}
	type rectNode struct {
		X      coordField `xml:"X"`
		XLow   coordField `xml:"x"`
		Y      coordField `xml:"Y"`
		YLow   coordField `xml:"y"`
		Width  coordField `xml:"width"`
		WCap   coordField `xml:"Width"`
		Height coordField `xml:"height"`
		HCap   coordField `xml:"Height"`
	}
	type maskList struct {
		Count    int `xml:"count,attr"`
		MaxCount int `xml:"maxCount,attr"`
		ItemType struct {
			Rectangle rectNode `xml:"rectangle"`
			MaskArea  rectNode `xml:"maskArea"`
		} `xml:"itemType"`
		Items []struct {
			ID        string   `xml:"id,attr"`
			Switch    string   `xml:"switch"`
			Enabled   string   `xml:"enabled"`
			Color     string   `xml:"color"`
			Rectangle rectNode `xml:"rectangle"`
			MaskArea  rectNode `xml:"maskArea"`
		} `xml:"item"`
	}
	var env struct {
		Status    string `xml:"status"`
		ErrorCode string `xml:"errorCode"`
		Content   struct {
			Chl struct {
				ID          string   `xml:"id,attr"`
				PrivacyMask maskList `xml:"privacyMask"`
				VideoMask   maskList `xml:"videoMask"`
			} `xml:"chl"`
			PrivacyMask maskList `xml:"privacyMask"`
			VideoMask   maskList `xml:"videoMask"`
		} `xml:"content"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("tvt queryPrivacyMask decode: %w", err)
	}
	if err := xmlStatusErr("queryPrivacyMask", env.Status, env.ErrorCode); err != nil {
		return nil, err
	}
	hasList := func(m maskList) bool {
		return len(m.Items) > 0 || m.Count > 0 || m.MaxCount > 0
	}
	ml := env.Content.Chl.PrivacyMask
	if !hasList(ml) && hasList(env.Content.Chl.VideoMask) {
		ml = env.Content.Chl.VideoMask
	}
	if !hasList(ml) && hasList(env.Content.PrivacyMask) {
		ml = env.Content.PrivacyMask
	}
	if !hasList(ml) && hasList(env.Content.VideoMask) {
		ml = env.Content.VideoMask
	}
	maxCnt := ml.MaxCount
	if maxCnt <= 0 {
		maxCnt = ml.Count
	}
	if maxCnt <= 0 {
		maxCnt = 4
	}
	id := strings.TrimSpace(env.Content.Chl.ID)
	if id == "" {
		id = chID
	}

	pickCoord := func(a, b coordField) (int, int) {
		val := strings.TrimSpace(a.Value)
		if val == "" {
			val = strings.TrimSpace(b.Value)
		}
		mx := parseFlexibleInt(a.Max)
		if mx <= 0 {
			mx = parseFlexibleInt(b.Max)
		}
		return parseFlexibleInt(val), mx
	}
	extractRect := func(r, alt rectNode) (x, y, w, h, maxW, maxH int) {
		hasR := strings.TrimSpace(r.X.Value) != "" || strings.TrimSpace(r.XLow.Value) != "" ||
			strings.TrimSpace(r.Width.Value) != "" || strings.TrimSpace(r.WCap.Value) != "" ||
			strings.TrimSpace(r.X.Max) != "" || strings.TrimSpace(r.Width.Max) != ""
		node := r
		if !hasR {
			node = alt
		}
		var mx1, mx2, my1, my2 int
		x, mx1 = pickCoord(node.X, node.XLow)
		y, my1 = pickCoord(node.Y, node.YLow)
		w, mx2 = pickCoord(node.Width, node.WCap)
		h, my2 = pickCoord(node.Height, node.HCap)
		maxW = mx2
		if mx1 > maxW {
			maxW = mx1
		}
		maxH = my2
		if my1 > maxH {
			maxH = my1
		}
		return x, y, w, h, maxW, maxH
	}

	_, _, _, _, canvasW, canvasH := extractRect(ml.ItemType.Rectangle, ml.ItemType.MaskArea)
	res := &PrivacyMaskXML{
		ChannelID: id,
		MaxCount:  maxCnt,
		CanvasW:   canvasW,
		CanvasH:   canvasH,
		Zones:     make([]PrivacyMaskZoneXML, 0, len(ml.Items)),
	}
	for i, it := range ml.Items {
		idx := parseFlexibleInt(it.ID)
		if idx <= 0 {
			idx = i + 1
		}
		color := strings.TrimSpace(it.Color)
		if color == "" {
			color = "black"
		}
		swStr := strings.TrimSpace(it.Switch)
		if swStr == "" {
			swStr = strings.TrimSpace(it.Enabled)
		}
		x, y, w, h, mw, mh := extractRect(it.Rectangle, it.MaskArea)
		if res.CanvasW == 0 && mw > 0 {
			res.CanvasW = mw
		}
		if res.CanvasH == 0 && mh > 0 {
			res.CanvasH = mh
		}
		res.Zones = append(res.Zones, PrivacyMaskZoneXML{
			Index:  idx,
			Switch: xmlBool(swStr),
			X:      x,
			Y:      y,
			Width:  w,
			Height: h,
			Color:  color,
		})
	}
	return res, nil
}

// SetPrivacyMask writes privacy mask zones (up to 4) via POST /editPrivacyMask.
func (c *Client) SetPrivacyMask(ctx context.Context, ch0 int, cfg PrivacyMaskXML) error {
	chID := strings.TrimSpace(cfg.ChannelID)
	if chID == "" {
		chID = c.ChannelID(ctx, ch0)
	}
	maxCnt := cfg.MaxCount
	if maxCnt <= 0 {
		maxCnt = 4
	}
	zones := cfg.Zones
	if len(zones) > maxCnt {
		zones = zones[:maxCnt]
	}
	var b strings.Builder
	fmt.Fprintf(&b, `<content><chl id="%s"><privacyMask type="list" count="%d">`, xmlEscapeText(chID), len(zones))
	for i, z := range zones {
		idx := z.Index
		if idx <= 0 {
			idx = i + 1
		}
		color := strings.TrimSpace(z.Color)
		if color == "" {
			color = "black"
		}
		fmt.Fprintf(&b, `<item id="%d"><switch>%s</switch><rectangle><X>%d</X><Y>%d</Y><width>%d</width><height>%d</height></rectangle><color>%s</color></item>`,
			idx, boolToXML(z.Switch), z.X, z.Y, z.Width, z.Height, xmlEscapeText(color))
	}
	b.WriteString(`</privacyMask></chl></content>`)
	resp, err := c.CallXML(ctx, "editPrivacyMask", b.String())
	if err != nil {
		return err
	}
	return checkXMLSuccess("editPrivacyMask", resp)
}

// ============================================================================
// 4. Motion Detection, SMD ObjectFilter, Tripwire & Perimeter
// ============================================================================

// MotionObjectFilterXML represents FW 1.4.10+ AI target filters (person/car/motor).
type MotionObjectFilterXML struct {
	Supported    bool `json:"supported"`
	PersonSwitch bool `json:"personSwitch"`
	CarSwitch    bool `json:"carSwitch"`
	MotorSwitch  bool `json:"motorSwitch"`
}

// MotionTriggerXML represents motion alarm linkages (<requireField><trigger/></requireField>).
type MotionTriggerXML struct {
	SysRec         []string `json:"sysRec,omitempty"`
	AlarmOut       []string `json:"alarmOut,omitempty"`
	Preset         []string `json:"preset,omitempty"`
	SysSnap        []string `json:"sysSnap,omitempty"`
	BuzzerSwitch   bool     `json:"buzzerSwitch"`
	PopVideoSwitch bool     `json:"popVideoSwitch"`
	EmailSwitch    bool     `json:"emailSwitch"`
	SysAudioSwitch bool     `json:"sysAudioSwitch"`
	PushSwitch     bool     `json:"pushSwitch"`
}

// MotionConfigXML combines NVMS-9000 motion param + objectFilter + trigger linkages.
type MotionConfigXML struct {
	ChannelID      string                `json:"channelId,omitempty"`
	Switch         bool                  `json:"switch"`
	Sensitivity    int                   `json:"sensitivity"`
	SensitivityMin int                   `json:"sensitivityMin,omitempty"`
	SensitivityMax int                   `json:"sensitivityMax,omitempty"`
	HoldTime       int                   `json:"holdTime,omitempty"`
	AreaRows       []string              `json:"areaRows,omitempty"`
	ObjectFilter   MotionObjectFilterXML `json:"objectFilter"`
	Trigger        MotionTriggerXML      `json:"trigger"`
}

type xmlIDItem struct {
	ID   string `xml:"id,attr"`
	Text string `xml:",chardata"`
}

func extractIDList(items []xmlIDItem) []string {
	var out []string
	for _, it := range items {
		v := strings.TrimSpace(it.ID)
		if v == "" {
			v = strings.TrimSpace(it.Text)
		}
		if v != "" {
			out = append(out, v)
		}
	}
	return out
}

// GetMotionXML queries motion parameters (including FW 1.4.10+ objectFilter) AND
// alarm triggers for 0-based channel ch0 via POST /queryMotion.
func (c *Client) GetMotionXML(ctx context.Context, ch0 int) (*MotionConfigXML, error) {
	chID := c.ChannelID(ctx, ch0)
	paramBody := fmt.Sprintf(`<requireField><param/></requireField><condition><chlId>%s</chlId></condition>`, xmlEscapeText(chID))
	paramData, err := c.CallXML(ctx, "queryMotion", paramBody)
	if err != nil {
		return nil, err
	}
	var paramEnv struct {
		Status    string `xml:"status"`
		ErrorCode string `xml:"errorCode"`
		Content   struct {
			Param struct {
				Switch      string `xml:"switch"`
				Sensitivity struct {
					Min  string `xml:"min,attr"`
					Max  string `xml:"max,attr"`
					Text string `xml:",chardata"`
				} `xml:"sensitivity"`
				HoldTime string `xml:"holdTime"`
				Area     struct {
					Items []string `xml:"item"`
				} `xml:"area"`
				ObjectFilter *struct {
					Person struct {
						Switch string `xml:"switch"`
					} `xml:"person"`
					Car struct {
						Switch string `xml:"switch"`
					} `xml:"car"`
					Motor struct {
						Switch string `xml:"switch"`
					} `xml:"motor"`
				} `xml:"objectFilter"`
			} `xml:"param"`
		} `xml:"content"`
	}
	if err := xml.Unmarshal(paramData, &paramEnv); err != nil {
		return nil, fmt.Errorf("tvt queryMotion param decode: %w", err)
	}
	if err := xmlStatusErr("queryMotion", paramEnv.Status, paramEnv.ErrorCode); err != nil {
		return nil, err
	}
	p := paramEnv.Content.Param
	cfg := &MotionConfigXML{
		ChannelID:      chID,
		Switch:         xmlBool(p.Switch),
		Sensitivity:    parseFlexibleInt(p.Sensitivity.Text),
		SensitivityMin: parseFlexibleInt(p.Sensitivity.Min),
		SensitivityMax: parseFlexibleInt(p.Sensitivity.Max),
		HoldTime:       parseFlexibleInt(p.HoldTime),
		AreaRows:       p.Area.Items,
	}
	if p.ObjectFilter != nil {
		cfg.ObjectFilter = MotionObjectFilterXML{
			Supported:    true,
			PersonSwitch: xmlBool(p.ObjectFilter.Person.Switch),
			CarSwitch:    xmlBool(p.ObjectFilter.Car.Switch),
			MotorSwitch:  xmlBool(p.ObjectFilter.Motor.Switch),
		}
	}

	// Best-effort trigger linkages query (<requireField><trigger/></requireField>).
	trigBody := fmt.Sprintf(`<requireField><trigger/></requireField><condition><chlId>%s</chlId></condition>`, xmlEscapeText(chID))
	if trigData, terr := c.CallXML(ctx, "queryMotion", trigBody); terr == nil {
		var trigEnv struct {
			Status  string `xml:"status"`
			Content struct {
				Trigger struct {
					SysRec struct {
						Items []xmlIDItem `xml:"item"`
					} `xml:"sysRec"`
					AlarmOut struct {
						Items []xmlIDItem `xml:"item"`
					} `xml:"alarmOut"`
					Preset struct {
						Items []xmlIDItem `xml:"item"`
					} `xml:"preset"`
					SysSnap struct {
						Items []xmlIDItem `xml:"item"`
					} `xml:"sysSnap"`
					BuzzerSwitch   string `xml:"buzzerSwitch"`
					PopVideoSwitch string `xml:"popVideoSwitch"`
					EmailSwitch    string `xml:"emailSwitch"`
					SysAudio       struct {
						Switch string `xml:"switch"`
						Text   string `xml:",chardata"`
					} `xml:"sysAudio"`
					PushSwitch string `xml:"pushSwitch"`
				} `xml:"trigger"`
			} `xml:"content"`
		}
		if xml.Unmarshal(trigData, &trigEnv) == nil && strings.EqualFold(trigEnv.Status, "success") {
			tr := trigEnv.Content.Trigger
			sysAudio := xmlBool(tr.SysAudio.Switch)
			if !sysAudio && strings.TrimSpace(tr.SysAudio.Text) != "" {
				sysAudio = xmlBool(tr.SysAudio.Text)
			}
			cfg.Trigger = MotionTriggerXML{
				SysRec:         extractIDList(tr.SysRec.Items),
				AlarmOut:       extractIDList(tr.AlarmOut.Items),
				Preset:         extractIDList(tr.Preset.Items),
				SysSnap:        extractIDList(tr.SysSnap.Items),
				BuzzerSwitch:   xmlBool(tr.BuzzerSwitch),
				PopVideoSwitch: xmlBool(tr.PopVideoSwitch),
				EmailSwitch:    xmlBool(tr.EmailSwitch),
				SysAudioSwitch: sysAudio,
				PushSwitch:     xmlBool(tr.PushSwitch),
			}
		}
	}
	return cfg, nil
}

// SetMotionXML writes motion detection params (incl. objectFilter) and optionally
// trigger linkages for 0-based channel ch0 via POST /editMotion.
func (c *Client) SetMotionXML(ctx context.Context, ch0 int, cfg MotionConfigXML, updateTrigger bool) error {
	chID := strings.TrimSpace(cfg.ChannelID)
	if chID == "" {
		chID = c.ChannelID(ctx, ch0)
	}
	var pb strings.Builder
	fmt.Fprintf(&pb, `<condition><chlId>%s</chlId></condition><content><param>`, xmlEscapeText(chID))
	fmt.Fprintf(&pb, `<switch>%s</switch><sensitivity>%d</sensitivity>`, boolToXML(cfg.Switch), cfg.Sensitivity)
	if cfg.HoldTime > 0 {
		fmt.Fprintf(&pb, `<holdTime>%d</holdTime>`, cfg.HoldTime)
	}
	if len(cfg.AreaRows) > 0 {
		fmt.Fprintf(&pb, `<area type="list" count="%d">`, len(cfg.AreaRows))
		for _, row := range cfg.AreaRows {
			fmt.Fprintf(&pb, `<item>%s</item>`, xmlEscapeText(row))
		}
		pb.WriteString(`</area>`)
	}
	if cfg.ObjectFilter.Supported || cfg.ObjectFilter.PersonSwitch || cfg.ObjectFilter.CarSwitch || cfg.ObjectFilter.MotorSwitch {
		fmt.Fprintf(&pb, `<objectFilter><person><switch>%s</switch></person><car><switch>%s</switch></car><motor><switch>%s</switch></motor></objectFilter>`,
			boolToXML(cfg.ObjectFilter.PersonSwitch), boolToXML(cfg.ObjectFilter.CarSwitch), boolToXML(cfg.ObjectFilter.MotorSwitch))
	}
	pb.WriteString(`</param></content>`)
	resp, err := c.CallXML(ctx, "editMotion", pb.String())
	if err != nil {
		return err
	}
	if err := checkXMLSuccess("editMotion", resp); err != nil {
		return err
	}

	if updateTrigger {
		var tb strings.Builder
		fmt.Fprintf(&tb, `<condition><chlId>%s</chlId></condition><content><trigger>`, xmlEscapeText(chID))
		writeIDList := func(tag string, ids []string) {
			fmt.Fprintf(&tb, `<%s type="list" count="%d">`, tag, len(ids))
			for _, id := range ids {
				fmt.Fprintf(&tb, `<item id="%s"/>`, xmlEscapeText(id))
			}
			fmt.Fprintf(&tb, `</%s>`, tag)
		}
		writeIDList("sysRec", cfg.Trigger.SysRec)
		writeIDList("alarmOut", cfg.Trigger.AlarmOut)
		writeIDList("preset", cfg.Trigger.Preset)
		writeIDList("sysSnap", cfg.Trigger.SysSnap)
		fmt.Fprintf(&tb, `<buzzerSwitch>%s</buzzerSwitch><popVideoSwitch>%s</popVideoSwitch><emailSwitch>%s</emailSwitch><sysAudio><switch>%s</switch></sysAudio><pushSwitch>%s</pushSwitch>`,
			boolToXML(cfg.Trigger.BuzzerSwitch),
			boolToXML(cfg.Trigger.PopVideoSwitch),
			boolToXML(cfg.Trigger.EmailSwitch),
			boolToXML(cfg.Trigger.SysAudioSwitch),
			boolToXML(cfg.Trigger.PushSwitch),
		)
		tb.WriteString(`</trigger></content>`)
		tresp, err := c.CallXML(ctx, "editMotion", tb.String())
		if err != nil {
			return err
		}
		return checkXMLSuccess("editMotion", tresp)
	}
	return nil
}

// PointXML represents a 2D point in NVMS-9000 smart-event coordinates.
type PointXML struct {
	X int `json:"x"`
	Y int `json:"y"`
}

// TripwireRuleXML describes one line-crossing rule.
type TripwireRuleXML struct {
	ID           string     `json:"id,omitempty"`
	Direction    string     `json:"direction,omitempty"` // none | leftortop | rightorbottom | both
	StartPoint   PointXML   `json:"startPoint"`
	EndPoint     PointXML   `json:"endPoint"`
	ObjectFilter *MotionObjectFilterXML `json:"objectFilter,omitempty"`
}

// TripwireConfigXML holds NVMS-9000 line-crossing AI config (/queryTripwire & /editTripwire).
type TripwireConfigXML struct {
	ChannelID    string                `json:"channelId,omitempty"`
	Switch       bool                  `json:"switch"`
	HoldTime     int                   `json:"holdTime,omitempty"`
	ObjectFilter MotionObjectFilterXML `json:"objectFilter"`
	Lines        []TripwireRuleXML     `json:"lines,omitempty"`
}

// GetTripwire reads tripwire / line-crossing AI settings via POST /queryTripwire.
func (c *Client) GetTripwire(ctx context.Context, ch0 int) (*TripwireConfigXML, error) {
	chID := c.ChannelID(ctx, ch0)
	data, err := c.CallXML(ctx, "queryTripwire", fmt.Sprintf(`<condition><chlId>%s</chlId></condition>`, xmlEscapeText(chID)))
	if err != nil {
		return nil, err
	}
	type rawObjFilter struct {
		Person struct{ Switch string `xml:"switch"` } `xml:"person"`
		Car    struct{ Switch string `xml:"switch"` } `xml:"car"`
		Motor  struct{ Switch string `xml:"switch"` } `xml:"motor"`
	}
	var env struct {
		Status    string `xml:"status"`
		ErrorCode string `xml:"errorCode"`
		Content   struct {
			Param struct {
				Switch       string        `xml:"switch"`
				HoldTime     string        `xml:"holdTime"`
				ObjectFilter *rawObjFilter `xml:"objectFilter"`
				Line         struct {
					Items []struct {
						ID         string `xml:"id,attr"`
						Direction  string `xml:"direction"`
						StartPoint struct {
							X string `xml:"X"`
							Y string `xml:"Y"`
						} `xml:"startPoint"`
						EndPoint struct {
							X string `xml:"X"`
							Y string `xml:"Y"`
						} `xml:"endPoint"`
						ObjectFilter *rawObjFilter `xml:"objectFilter"`
					} `xml:"item"`
				} `xml:"line"`
			} `xml:"param"`
		} `xml:"content"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("tvt queryTripwire decode: %w", err)
	}
	if err := xmlStatusErr("queryTripwire", env.Status, env.ErrorCode); err != nil {
		return nil, err
	}
	p := env.Content.Param
	cfg := &TripwireConfigXML{
		ChannelID: chID,
		Switch:    xmlBool(p.Switch),
		HoldTime:  parseFlexibleInt(p.HoldTime),
	}
	if p.ObjectFilter != nil {
		cfg.ObjectFilter = MotionObjectFilterXML{
			Supported:    true,
			PersonSwitch: xmlBool(p.ObjectFilter.Person.Switch),
			CarSwitch:    xmlBool(p.ObjectFilter.Car.Switch),
			MotorSwitch:  xmlBool(p.ObjectFilter.Motor.Switch),
		}
	}
	for i, ln := range p.Line.Items {
		id := strings.TrimSpace(ln.ID)
		if id == "" {
			id = fmt.Sprintf("%d", i+1)
		}
		rule := TripwireRuleXML{
			ID:         id,
			Direction:  strings.TrimSpace(ln.Direction),
			StartPoint: PointXML{X: parseFlexibleInt(ln.StartPoint.X), Y: parseFlexibleInt(ln.StartPoint.Y)},
			EndPoint:   PointXML{X: parseFlexibleInt(ln.EndPoint.X), Y: parseFlexibleInt(ln.EndPoint.Y)},
		}
		if ln.ObjectFilter != nil {
			of := MotionObjectFilterXML{
				Supported:    true,
				PersonSwitch: xmlBool(ln.ObjectFilter.Person.Switch),
				CarSwitch:    xmlBool(ln.ObjectFilter.Car.Switch),
				MotorSwitch:  xmlBool(ln.ObjectFilter.Motor.Switch),
			}
			rule.ObjectFilter = &of
			if !cfg.ObjectFilter.Supported {
				cfg.ObjectFilter = of
			}
		}
		cfg.Lines = append(cfg.Lines, rule)
	}
	return cfg, nil
}

// SetTripwire updates tripwire / line-crossing AI settings via POST /editTripwire.
func (c *Client) SetTripwire(ctx context.Context, ch0 int, cfg TripwireConfigXML) error {
	chID := strings.TrimSpace(cfg.ChannelID)
	if chID == "" {
		chID = c.ChannelID(ctx, ch0)
	}
	var b strings.Builder
	fmt.Fprintf(&b, `<condition><chlId>%s</chlId></condition><content><param>`, xmlEscapeText(chID))
	fmt.Fprintf(&b, `<switch>%s</switch>`, boolToXML(cfg.Switch))
	if cfg.HoldTime > 0 {
		fmt.Fprintf(&b, `<holdTime>%d</holdTime>`, cfg.HoldTime)
	}
	if cfg.ObjectFilter.Supported || cfg.ObjectFilter.PersonSwitch || cfg.ObjectFilter.CarSwitch || cfg.ObjectFilter.MotorSwitch {
		fmt.Fprintf(&b, `<objectFilter><person><switch>%s</switch></person><car><switch>%s</switch></car><motor><switch>%s</switch></motor></objectFilter>`,
			boolToXML(cfg.ObjectFilter.PersonSwitch), boolToXML(cfg.ObjectFilter.CarSwitch), boolToXML(cfg.ObjectFilter.MotorSwitch))
	}
	if len(cfg.Lines) > 0 {
		fmt.Fprintf(&b, `<line type="list" count="%d">`, len(cfg.Lines))
		for i, ln := range cfg.Lines {
			id := strings.TrimSpace(ln.ID)
			if id == "" {
				id = fmt.Sprintf("%d", i+1)
			}
			dir := strings.TrimSpace(ln.Direction)
			if dir == "" {
				dir = "both"
			}
			fmt.Fprintf(&b, `<item id="%s"><direction>%s</direction><startPoint><X>%d</X><Y>%d</Y></startPoint><endPoint><X>%d</X><Y>%d</Y></endPoint>`,
				xmlEscapeText(id), xmlEscapeText(dir), ln.StartPoint.X, ln.StartPoint.Y, ln.EndPoint.X, ln.EndPoint.Y)
			if ln.ObjectFilter != nil {
				fmt.Fprintf(&b, `<objectFilter><person><switch>%s</switch></person><car><switch>%s</switch></car><motor><switch>%s</switch></motor></objectFilter>`,
					boolToXML(ln.ObjectFilter.PersonSwitch), boolToXML(ln.ObjectFilter.CarSwitch), boolToXML(ln.ObjectFilter.MotorSwitch))
			}
			b.WriteString(`</item>`)
		}
		b.WriteString(`</line>`)
	}
	b.WriteString(`</param></content>`)
	resp, err := c.CallXML(ctx, "editTripwire", b.String())
	if err != nil {
		return err
	}
	return checkXMLSuccess("editTripwire", resp)
}

// PerimeterRuleXML describes one intrusion / perimeter polygon rule.
type PerimeterRuleXML struct {
	ID           string                 `json:"id,omitempty"`
	Points       []PointXML             `json:"points,omitempty"`
	ObjectFilter *MotionObjectFilterXML `json:"objectFilter,omitempty"`
}

// PerimeterConfigXML holds NVMS-9000 perimeter / intrusion AI config (/queryPerimeter & /editPerimeter).
type PerimeterConfigXML struct {
	ChannelID    string                `json:"channelId,omitempty"`
	Switch       bool                  `json:"switch"`
	HoldTime     int                   `json:"holdTime,omitempty"`
	ObjectFilter MotionObjectFilterXML `json:"objectFilter"`
	Zones        []PerimeterRuleXML    `json:"zones,omitempty"`
}

// GetPerimeter reads perimeter / intrusion AI settings via POST /queryPerimeter.
func (c *Client) GetPerimeter(ctx context.Context, ch0 int) (*PerimeterConfigXML, error) {
	chID := c.ChannelID(ctx, ch0)
	data, err := c.CallXML(ctx, "queryPerimeter", fmt.Sprintf(`<condition><chlId>%s</chlId></condition>`, xmlEscapeText(chID)))
	if err != nil {
		return nil, err
	}
	type rawObjFilter struct {
		Person struct{ Switch string `xml:"switch"` } `xml:"person"`
		Car    struct{ Switch string `xml:"switch"` } `xml:"car"`
		Motor  struct{ Switch string `xml:"switch"` } `xml:"motor"`
	}
	var env struct {
		Status    string `xml:"status"`
		ErrorCode string `xml:"errorCode"`
		Content   struct {
			Param struct {
				Switch       string        `xml:"switch"`
				HoldTime     string        `xml:"holdTime"`
				ObjectFilter *rawObjFilter `xml:"objectFilter"`
				Perimeter    struct {
					Items []struct {
						ID    string `xml:"id,attr"`
						Point struct {
							Items []struct {
								X string `xml:"X"`
								Y string `xml:"Y"`
							} `xml:"item"`
						} `xml:"point"`
						ObjectFilter *rawObjFilter `xml:"objectFilter"`
					} `xml:"item"`
				} `xml:"perimeter"`
			} `xml:"param"`
		} `xml:"content"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("tvt queryPerimeter decode: %w", err)
	}
	if err := xmlStatusErr("queryPerimeter", env.Status, env.ErrorCode); err != nil {
		return nil, err
	}
	p := env.Content.Param
	cfg := &PerimeterConfigXML{
		ChannelID: chID,
		Switch:    xmlBool(p.Switch),
		HoldTime:  parseFlexibleInt(p.HoldTime),
	}
	if p.ObjectFilter != nil {
		cfg.ObjectFilter = MotionObjectFilterXML{
			Supported:    true,
			PersonSwitch: xmlBool(p.ObjectFilter.Person.Switch),
			CarSwitch:    xmlBool(p.ObjectFilter.Car.Switch),
			MotorSwitch:  xmlBool(p.ObjectFilter.Motor.Switch),
		}
	}
	for i, z := range p.Perimeter.Items {
		id := strings.TrimSpace(z.ID)
		if id == "" {
			id = fmt.Sprintf("%d", i+1)
		}
		rule := PerimeterRuleXML{ID: id}
		for _, pt := range z.Point.Items {
			rule.Points = append(rule.Points, PointXML{X: parseFlexibleInt(pt.X), Y: parseFlexibleInt(pt.Y)})
		}
		if z.ObjectFilter != nil {
			of := MotionObjectFilterXML{
				Supported:    true,
				PersonSwitch: xmlBool(z.ObjectFilter.Person.Switch),
				CarSwitch:    xmlBool(z.ObjectFilter.Car.Switch),
				MotorSwitch:  xmlBool(z.ObjectFilter.Motor.Switch),
			}
			rule.ObjectFilter = &of
			if !cfg.ObjectFilter.Supported {
				cfg.ObjectFilter = of
			}
		}
		cfg.Zones = append(cfg.Zones, rule)
	}
	return cfg, nil
}

// SetPerimeter updates perimeter / intrusion AI settings via POST /editPerimeter.
func (c *Client) SetPerimeter(ctx context.Context, ch0 int, cfg PerimeterConfigXML) error {
	chID := strings.TrimSpace(cfg.ChannelID)
	if chID == "" {
		chID = c.ChannelID(ctx, ch0)
	}
	var b strings.Builder
	fmt.Fprintf(&b, `<condition><chlId>%s</chlId></condition><content><param>`, xmlEscapeText(chID))
	fmt.Fprintf(&b, `<switch>%s</switch>`, boolToXML(cfg.Switch))
	if cfg.HoldTime > 0 {
		fmt.Fprintf(&b, `<holdTime>%d</holdTime>`, cfg.HoldTime)
	}
	if cfg.ObjectFilter.Supported || cfg.ObjectFilter.PersonSwitch || cfg.ObjectFilter.CarSwitch || cfg.ObjectFilter.MotorSwitch {
		fmt.Fprintf(&b, `<objectFilter><person><switch>%s</switch></person><car><switch>%s</switch></car><motor><switch>%s</switch></motor></objectFilter>`,
			boolToXML(cfg.ObjectFilter.PersonSwitch), boolToXML(cfg.ObjectFilter.CarSwitch), boolToXML(cfg.ObjectFilter.MotorSwitch))
	}
	if len(cfg.Zones) > 0 {
		fmt.Fprintf(&b, `<perimeter type="list" count="%d">`, len(cfg.Zones))
		for i, z := range cfg.Zones {
			id := strings.TrimSpace(z.ID)
			if id == "" {
				id = fmt.Sprintf("%d", i+1)
			}
			fmt.Fprintf(&b, `<item id="%s"><point type="list" count="%d">`, xmlEscapeText(id), len(z.Points))
			for _, pt := range z.Points {
				fmt.Fprintf(&b, `<item><X>%d</X><Y>%d</Y></item>`, pt.X, pt.Y)
			}
			b.WriteString(`</point>`)
			if z.ObjectFilter != nil {
				fmt.Fprintf(&b, `<objectFilter><person><switch>%s</switch></person><car><switch>%s</switch></car><motor><switch>%s</switch></motor></objectFilter>`,
					boolToXML(z.ObjectFilter.PersonSwitch), boolToXML(z.ObjectFilter.CarSwitch), boolToXML(z.ObjectFilter.MotorSwitch))
			}
			b.WriteString(`</item>`)
		}
		b.WriteString(`</perimeter>`)
	}
	b.WriteString(`</param></content>`)
	resp, err := c.CallXML(ctx, "editPerimeter", b.String())
	if err != nil {
		return err
	}
	return checkXMLSuccess("editPerimeter", resp)
}

// ============================================================================
// 5. Audio & Active Deterrence & AlarmOut
// ============================================================================

// AudioStreamConfigXML represents NVMS-9000 audio input/output & codec configuration.
type AudioStreamConfigXML struct {
	ChannelID      string `json:"channelId,omitempty"`
	AudioInSwitch  bool   `json:"audioInSwitch"`
	AudioEncode    string `json:"audioEncode,omitempty"` // G711A | G711U | AAC
	AudioInput     string `json:"audioInput,omitempty"`  // MIC | LIN
	AudioOutput    string `json:"audioOutput,omitempty"`
	LoudSpeaker    bool   `json:"loudSpeaker"`
	MicInVolume    int    `json:"micInVolume"`
	LinInVolume    int    `json:"linInVolume"`
	AudioOutVolume int    `json:"audioOutVolume"`
	DenoiseSwitch  bool   `json:"denoiseSwitch,omitempty"`
}

// GetAudioStreamConfig reads audio stream settings via POST /queryAudioStreamConfig.
func (c *Client) GetAudioStreamConfig(ctx context.Context, ch0 int) (*AudioStreamConfigXML, error) {
	chID := c.ChannelID(ctx, ch0)
	data, err := c.CallXML(ctx, "queryAudioStreamConfig", fmt.Sprintf(`<condition><chlId>%s</chlId></condition>`, xmlEscapeText(chID)))
	if err != nil {
		return nil, err
	}
	type audioNode struct {
		ID            string `xml:"id,attr"`
		AudioInSwitch string `xml:"audioInSwitch"`
		AudioEncode   string `xml:"audioEncode"`
		AudioInput    string `xml:"audioInput"`
		AudioOutput   string `xml:"audioOutput"`
		LoudSpeaker   string `xml:"loudSpeaker"`
		DenoiseSwitch string `xml:"denoiseSwitch"`
		Volume        struct {
			MicInVolume    string `xml:"micInVolume"`
			LinInVolume    string `xml:"linInVolume"`
			AudioOutVolume string `xml:"audioOutVolume"`
		} `xml:"volume"`
	}
	var env struct {
		Status    string `xml:"status"`
		ErrorCode string `xml:"errorCode"`
		Content   struct {
			Chl audioNode `xml:"chl"`
			audioNode
		} `xml:"content"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("tvt queryAudioStreamConfig decode: %w", err)
	}
	if err := xmlStatusErr("queryAudioStreamConfig", env.Status, env.ErrorCode); err != nil {
		return nil, err
	}
	n := env.Content.Chl
	if n.AudioEncode == "" && n.AudioInSwitch == "" && n.AudioInput == "" {
		n = env.Content.audioNode
	}
	id := strings.TrimSpace(n.ID)
	if id == "" {
		id = chID
	}
	return &AudioStreamConfigXML{
		ChannelID:      id,
		AudioInSwitch:  xmlBool(n.AudioInSwitch),
		AudioEncode:    strings.TrimSpace(n.AudioEncode),
		AudioInput:     strings.TrimSpace(n.AudioInput),
		AudioOutput:    strings.TrimSpace(n.AudioOutput),
		LoudSpeaker:    xmlBool(n.LoudSpeaker),
		MicInVolume:    parseFlexibleInt(n.Volume.MicInVolume),
		LinInVolume:    parseFlexibleInt(n.Volume.LinInVolume),
		AudioOutVolume: parseFlexibleInt(n.Volume.AudioOutVolume),
		DenoiseSwitch:  xmlBool(n.DenoiseSwitch),
	}, nil
}

// SetAudioStreamConfig writes audio stream settings via POST /editAudioStreamConfig.
func (c *Client) SetAudioStreamConfig(ctx context.Context, ch0 int, cfg AudioStreamConfigXML) error {
	chID := strings.TrimSpace(cfg.ChannelID)
	if chID == "" {
		chID = c.ChannelID(ctx, ch0)
	}
	var b strings.Builder
	fmt.Fprintf(&b, `<content><chl id="%s">`, xmlEscapeText(chID))
	fmt.Fprintf(&b, `<audioInSwitch>%s</audioInSwitch>`, boolToXML(cfg.AudioInSwitch))
	if cfg.AudioEncode != "" {
		fmt.Fprintf(&b, `<audioEncode>%s</audioEncode>`, xmlEscapeText(cfg.AudioEncode))
	}
	if cfg.AudioInput != "" {
		fmt.Fprintf(&b, `<audioInput>%s</audioInput>`, xmlEscapeText(cfg.AudioInput))
	}
	if cfg.AudioOutput != "" {
		fmt.Fprintf(&b, `<audioOutput>%s</audioOutput>`, xmlEscapeText(cfg.AudioOutput))
	}
	fmt.Fprintf(&b, `<loudSpeaker>%s</loudSpeaker>`, boolToXML(cfg.LoudSpeaker))
	fmt.Fprintf(&b, `<volume><micInVolume>%d</micInVolume><linInVolume>%d</linInVolume><audioOutVolume>%d</audioOutVolume></volume>`,
		cfg.MicInVolume, cfg.LinInVolume, cfg.AudioOutVolume)
	fmt.Fprintf(&b, `<denoiseSwitch>%s</denoiseSwitch>`, boolToXML(cfg.DenoiseSwitch))
	b.WriteString(`</chl></content>`)
	resp, err := c.CallXML(ctx, "editAudioStreamConfig", b.String())
	if err != nil {
		return err
	}
	return checkXMLSuccess("editAudioStreamConfig", resp)
}

// AudioAlarmOutCfgXML represents active-deterrence speaker/siren configuration.
type AudioAlarmOutCfgXML struct {
	ChannelID   string `json:"channelId,omitempty"`
	Switch      bool   `json:"switch"`
	AudioType   string `json:"audioType,omitempty"`
	AlarmTimes  int    `json:"alarmTimes,omitempty"`
	AudioVolume int    `json:"audioVolume,omitempty"`
}

// GetAudioAlarmOut queries audio alarm deterrence settings via POST /queryAudioAlarmOutCfg.
func (c *Client) GetAudioAlarmOut(ctx context.Context, ch0 int) (*AudioAlarmOutCfgXML, error) {
	chID := c.ChannelID(ctx, ch0)
	data, err := c.CallXML(ctx, "queryAudioAlarmOutCfg", fmt.Sprintf(`<condition><chlId>%s</chlId></condition>`, xmlEscapeText(chID)))
	if err != nil {
		return nil, err
	}
	type node struct {
		ID          string `xml:"id,attr"`
		Switch      string `xml:"switch"`
		AudioType   string `xml:"audioType"`
		AlarmTimes  string `xml:"alarmTimes"`
		AudioVolume string `xml:"audioVolume"`
	}
	var env struct {
		Status    string `xml:"status"`
		ErrorCode string `xml:"errorCode"`
		Content   struct {
			Chl node `xml:"chl"`
			node
		} `xml:"content"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("tvt queryAudioAlarmOutCfg decode: %w", err)
	}
	if err := xmlStatusErr("queryAudioAlarmOutCfg", env.Status, env.ErrorCode); err != nil {
		return nil, err
	}
	n := env.Content.Chl
	if n.Switch == "" && n.AudioType == "" && n.AudioVolume == "" {
		n = env.Content.node
	}
	id := strings.TrimSpace(n.ID)
	if id == "" {
		id = chID
	}
	return &AudioAlarmOutCfgXML{
		ChannelID:   id,
		Switch:      xmlBool(n.Switch),
		AudioType:   strings.TrimSpace(n.AudioType),
		AlarmTimes:  parseFlexibleInt(n.AlarmTimes),
		AudioVolume: parseFlexibleInt(n.AudioVolume),
	}, nil
}

// SetAudioAlarmOut writes audio alarm deterrence settings via POST /editAudioAlarmOutCfg.
func (c *Client) SetAudioAlarmOut(ctx context.Context, ch0 int, cfg AudioAlarmOutCfgXML) error {
	chID := strings.TrimSpace(cfg.ChannelID)
	if chID == "" {
		chID = c.ChannelID(ctx, ch0)
	}
	var b strings.Builder
	fmt.Fprintf(&b, `<content><chl id="%s"><switch>%s</switch>`, xmlEscapeText(chID), boolToXML(cfg.Switch))
	if cfg.AudioType != "" {
		fmt.Fprintf(&b, `<audioType>%s</audioType>`, xmlEscapeText(cfg.AudioType))
	}
	if cfg.AlarmTimes > 0 {
		fmt.Fprintf(&b, `<alarmTimes>%d</alarmTimes>`, cfg.AlarmTimes)
	}
	if cfg.AudioVolume > 0 {
		fmt.Fprintf(&b, `<audioVolume>%d</audioVolume>`, cfg.AudioVolume)
	}
	b.WriteString(`</chl></content>`)
	resp, err := c.CallXML(ctx, "editAudioAlarmOutCfg", b.String())
	if err != nil {
		return err
	}
	return checkXMLSuccess("editAudioAlarmOutCfg", resp)
}

// WhiteLightAlarmOutCfgXML represents active-deterrence white-light strobe configuration.
type WhiteLightAlarmOutCfgXML struct {
	ChannelID    string `json:"channelId,omitempty"`
	LightSwitch  bool   `json:"lightSwitch"`
	DurationTime int    `json:"durationTime"` // 1..60 seconds
	Frequency    string `json:"frequency,omitempty"`
}

// GetWhiteLightAlarmOut queries white-light deterrence settings via POST /queryWhiteLightAlarmOutCfg.
func (c *Client) GetWhiteLightAlarmOut(ctx context.Context, ch0 int) (*WhiteLightAlarmOutCfgXML, error) {
	chID := c.ChannelID(ctx, ch0)
	data, err := c.CallXML(ctx, "queryWhiteLightAlarmOutCfg", fmt.Sprintf(`<condition><chlId>%s</chlId></condition>`, xmlEscapeText(chID)))
	if err != nil {
		return nil, err
	}
	type node struct {
		ID           string `xml:"id,attr"`
		LightSwitch  string `xml:"lightSwitch"`
		Switch       string `xml:"switch"`
		DurationTime string `xml:"durationTime"`
		Frequency    string `xml:"frequency"`
	}
	var env struct {
		Status    string `xml:"status"`
		ErrorCode string `xml:"errorCode"`
		Content   struct {
			Chl node `xml:"chl"`
			node
		} `xml:"content"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("tvt queryWhiteLightAlarmOutCfg decode: %w", err)
	}
	if err := xmlStatusErr("queryWhiteLightAlarmOutCfg", env.Status, env.ErrorCode); err != nil {
		return nil, err
	}
	n := env.Content.Chl
	if n.LightSwitch == "" && n.Switch == "" && n.DurationTime == "" {
		n = env.Content.node
	}
	id := strings.TrimSpace(n.ID)
	if id == "" {
		id = chID
	}
	sw := xmlBool(n.LightSwitch)
	if n.LightSwitch == "" {
		sw = xmlBool(n.Switch)
	}
	return &WhiteLightAlarmOutCfgXML{
		ChannelID:    id,
		LightSwitch:  sw,
		DurationTime: parseFlexibleInt(n.DurationTime),
		Frequency:    strings.TrimSpace(n.Frequency),
	}, nil
}

// SetWhiteLightAlarmOut writes white-light deterrence settings via POST /editWhiteLightAlarmOutCfg.
func (c *Client) SetWhiteLightAlarmOut(ctx context.Context, ch0 int, cfg WhiteLightAlarmOutCfgXML) error {
	chID := strings.TrimSpace(cfg.ChannelID)
	if chID == "" {
		chID = c.ChannelID(ctx, ch0)
	}
	dur := cfg.DurationTime
	if dur < 1 {
		dur = 10
	} else if dur > 60 {
		dur = 60
	}
	var b strings.Builder
	fmt.Fprintf(&b, `<content><chl id="%s"><lightSwitch>%s</lightSwitch><durationTime>%d</durationTime>`,
		xmlEscapeText(chID), boolToXML(cfg.LightSwitch), dur)
	if cfg.Frequency != "" {
		fmt.Fprintf(&b, `<frequency>%s</frequency>`, xmlEscapeText(cfg.Frequency))
	}
	b.WriteString(`</chl></content>`)
	resp, err := c.CallXML(ctx, "editWhiteLightAlarmOutCfg", b.String())
	if err != nil {
		return err
	}
	return checkXMLSuccess("editWhiteLightAlarmOutCfg", resp)
}

// AlarmOutStatusItem describes one alarm output relay's live state.
type AlarmOutStatusItem struct {
	ID     string `json:"id"`
	Name   string `json:"name,omitempty"`
	Status bool   `json:"status"`
}

// GetAlarmOutStatus queries live alarm-out relay states via POST /getAlarmOutStatus.
func (c *Client) GetAlarmOutStatus(ctx context.Context) ([]AlarmOutStatusItem, error) {
	data, err := c.CallXML(ctx, "getAlarmOutStatus", "")
	if err != nil {
		return nil, err
	}
	type rawAO struct {
		ID     string `xml:"id,attr"`
		Name   string `xml:"name"`
		Status string `xml:"status"`
		Switch string `xml:"switch"`
	}
	var env struct {
		Status    string `xml:"status"`
		ErrorCode string `xml:"errorCode"`
		Content   struct {
			Items    []rawAO `xml:"item"`
			AlarmOut struct {
				Items []rawAO `xml:"item"`
			} `xml:"alarmOut"`
		} `xml:"content"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("tvt getAlarmOutStatus decode: %w", err)
	}
	if err := xmlStatusErr("getAlarmOutStatus", env.Status, env.ErrorCode); err != nil {
		return nil, err
	}
	items := env.Content.Items
	if len(items) == 0 {
		items = env.Content.AlarmOut.Items
	}
	out := make([]AlarmOutStatusItem, 0, len(items))
	for _, it := range items {
		st := xmlBool(it.Status)
		if it.Status == "" {
			st = xmlBool(it.Switch)
		}
		out = append(out, AlarmOutStatusItem{
			ID:     strings.TrimSpace(it.ID),
			Name:   strings.TrimSpace(it.Name),
			Status: st,
		})
	}
	return out, nil
}

// SetAlarmOutStatus manually triggers or clears one alarm output via POST /setAlarmOutStatus.
func (c *Client) SetAlarmOutStatus(ctx context.Context, alarmOutID string, enable bool) error {
	alarmOutID = strings.TrimSpace(alarmOutID)
	if alarmOutID == "" {
		return fmt.Errorf("tvt setAlarmOutStatus: %w: empty alarmOutID", ErrInvalidParam)
	}
	inner := fmt.Sprintf(`<content><item id="%s"><switch>%s</switch><status>%s</status></item></content>`,
		xmlEscapeText(alarmOutID), boolToXML(enable), boolToXML(enable))
	resp, err := c.CallXML(ctx, "setAlarmOutStatus", inner)
	if err != nil {
		return err
	}
	return checkXMLSuccess("setAlarmOutStatus", resp)
}

// ============================================================================
// 6. Exceptions (queryAbnormalTrigger / editAbnormalTrigger)
// ============================================================================

// AbnormalTriggerItem holds system exception alarm linkages for one abnormalType:
// diskFull, diskRWError, networkBreak, ipConflict, illegalAccess, noDisk, raidException.
type AbnormalTriggerItem struct {
	AbnormalType    string   `json:"abnormalType"`
	TriggerAlarmOut []string `json:"triggerAlarmOut,omitempty"`
	BuzzerSwitch    bool     `json:"buzzerSwitch"`
	EmailSwitch     bool     `json:"emailSwitch"`
	PopVideoSwitch  bool     `json:"popVideoSwitch"`
	SysAudioSwitch  bool     `json:"sysAudioSwitch"`
	PushSwitch      bool     `json:"pushSwitch,omitempty"`
}

// GetAbnormalTrigger queries system exception linkages via POST /queryAbnormalTrigger.
func (c *Client) GetAbnormalTrigger(ctx context.Context) ([]AbnormalTriggerItem, error) {
	data, err := c.CallXML(ctx, "queryAbnormalTrigger", "")
	if err != nil {
		return nil, err
	}
	type rawAbnormal struct {
		ID              string `xml:"id,attr"`
		AbnormalType    string `xml:"abnormalType"`
		Type            string `xml:"type"`
		TriggerAlarmOut struct {
			Items []xmlIDItem `xml:"item"`
		} `xml:"triggerAlarmOut"`
		AlarmOut struct {
			Items []xmlIDItem `xml:"item"`
		} `xml:"alarmOut"`
		BuzzerSwitch   string `xml:"buzzerSwitch"`
		EmailSwitch    string `xml:"emailSwitch"`
		PopVideoSwitch string `xml:"popVideoSwitch"`
		SysAudio       struct {
			Switch string `xml:"switch"`
			Text   string `xml:",chardata"`
		} `xml:"sysAudio"`
		PushSwitch string `xml:"pushSwitch"`
	}
	var env struct {
		Status    string `xml:"status"`
		ErrorCode string `xml:"errorCode"`
		Content   struct {
			Items []rawAbnormal `xml:"item"`
			List  struct {
				Items []rawAbnormal `xml:"item"`
			} `xml:"abnormalList"`
		} `xml:"content"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("tvt queryAbnormalTrigger decode: %w", err)
	}
	if err := xmlStatusErr("queryAbnormalTrigger", env.Status, env.ErrorCode); err != nil {
		return nil, err
	}
	raws := env.Content.Items
	if len(raws) == 0 {
		raws = env.Content.List.Items
	}
	out := make([]AbnormalTriggerItem, 0, len(raws))
	for _, it := range raws {
		abType := strings.TrimSpace(it.AbnormalType)
		if abType == "" {
			abType = strings.TrimSpace(it.Type)
		}
		if abType == "" {
			abType = strings.TrimSpace(it.ID)
		}
		if abType == "" {
			continue
		}
		ao := extractIDList(it.TriggerAlarmOut.Items)
		if len(ao) == 0 {
			ao = extractIDList(it.AlarmOut.Items)
		}
		sysAudio := xmlBool(it.SysAudio.Switch)
		if !sysAudio && strings.TrimSpace(it.SysAudio.Text) != "" {
			sysAudio = xmlBool(it.SysAudio.Text)
		}
		out = append(out, AbnormalTriggerItem{
			AbnormalType:    abType,
			TriggerAlarmOut: ao,
			BuzzerSwitch:    xmlBool(it.BuzzerSwitch),
			EmailSwitch:     xmlBool(it.EmailSwitch),
			PopVideoSwitch:  xmlBool(it.PopVideoSwitch),
			SysAudioSwitch:  sysAudio,
			PushSwitch:      xmlBool(it.PushSwitch),
		})
	}
	return out, nil
}

// SetAbnormalTrigger updates system exception linkages via POST /editAbnormalTrigger.
func (c *Client) SetAbnormalTrigger(ctx context.Context, items []AbnormalTriggerItem) error {
	var b strings.Builder
	fmt.Fprintf(&b, `<content type="list" count="%d">`, len(items))
	for _, it := range items {
		abType := strings.TrimSpace(it.AbnormalType)
		if abType == "" {
			return fmt.Errorf("tvt editAbnormalTrigger: %w: empty abnormalType", ErrInvalidParam)
		}
		fmt.Fprintf(&b, `<item><abnormalType>%s</abnormalType>`, xmlEscapeText(abType))
		fmt.Fprintf(&b, `<triggerAlarmOut type="list" count="%d">`, len(it.TriggerAlarmOut))
		for _, id := range it.TriggerAlarmOut {
			fmt.Fprintf(&b, `<item id="%s"/>`, xmlEscapeText(id))
		}
		b.WriteString(`</triggerAlarmOut>`)
		fmt.Fprintf(&b, `<buzzerSwitch>%s</buzzerSwitch><emailSwitch>%s</emailSwitch><popVideoSwitch>%s</popVideoSwitch><sysAudio><switch>%s</switch></sysAudio><pushSwitch>%s</pushSwitch></item>`,
			boolToXML(it.BuzzerSwitch),
			boolToXML(it.EmailSwitch),
			boolToXML(it.PopVideoSwitch),
			boolToXML(it.SysAudioSwitch),
			boolToXML(it.PushSwitch),
		)
	}
	b.WriteString(`</content>`)
	resp, err := c.CallXML(ctx, "editAbnormalTrigger", b.String())
	if err != nil {
		return err
	}
	return checkXMLSuccess("editAbnormalTrigger", resp)
}

// ============================================================================
// 7. PTZ, Presets & SmartTrack (ptzMoveCall, goToPtzPreset, presets, BallIPCATCfg)
// ============================================================================

var validNVMSPTZActions = map[string]string{
	"up":         "Up",
	"down":       "Down",
	"left":       "Left",
	"right":      "Right",
	"leftup":     "LeftUp",
	"rightup":    "RightUp",
	"leftdown":   "LeftDown",
	"rightdown":  "RightDown",
	"zoomin":     "ZoomIn",
	"zoomout":    "ZoomOut",
	"near":       "Near",
	"far":        "Far",
	"irisopen":   "IrisOpen",
	"irisclose":  "IrisClose",
	"stopaction": "StopAction",
	"stop":       "StopAction",
}

// PTZMoveXML executes one PTZ directional/zoom/focus/iris/stop command via POST /ptzMoveCall.
func (c *Client) PTZMoveXML(ctx context.Context, ch0 int, actionType string, speed int) error {
	canonical, ok := validNVMSPTZActions[strings.ToLower(strings.TrimSpace(actionType))]
	if !ok {
		return fmt.Errorf("tvt ptzMoveCall: %w: unknown actionType %q", ErrInvalidParam, actionType)
	}
	if speed <= 0 {
		speed = 4
	}
	if speed > 8 {
		speed = 8
	}
	chID := c.ChannelID(ctx, ch0)
	inner := fmt.Sprintf(`<content><chlId>%s</chlId><actionType>%s</actionType><speed>%d</speed></content>`,
		xmlEscapeText(chID), canonical, speed)
	resp, err := c.CallXML(ctx, "ptzMoveCall", inner)
	if err != nil {
		return err
	}
	return checkXMLSuccess("ptzMoveCall", resp)
}

// GotoPTZPresetXML moves channel ch0 to saved preset index (1..255) via POST /goToPtzPreset.
func (c *Client) GotoPTZPresetXML(ctx context.Context, ch0 int, index int) error {
	if index < 1 || index > 255 {
		return fmt.Errorf("tvt goToPtzPreset: %w: preset index %d out of range [1,255]", ErrInvalidParam, index)
	}
	chID := c.ChannelID(ctx, ch0)
	inner := fmt.Sprintf(`<content><chlId>%s</chlId><index>%d</index></content>`, xmlEscapeText(chID), index)
	resp, err := c.CallXML(ctx, "goToPtzPreset", inner)
	if err != nil {
		return err
	}
	return checkXMLSuccess("goToPtzPreset", resp)
}

// PTZPresetXML represents one saved PTZ preset from /queryChlPresetList.
type PTZPresetXML struct {
	Index    int    `json:"index"`
	Name     string `json:"name,omitempty"`
	Speed    int    `json:"speed,omitempty"`
	StayTime int    `json:"stayTime,omitempty"`
}

// GetPTZPresetsXML lists saved PTZ presets and max preset capacity via POST /queryChlPresetList.
func (c *Client) GetPTZPresetsXML(ctx context.Context, ch0 int) ([]PTZPresetXML, int, error) {
	chID := c.ChannelID(ctx, ch0)
	data, err := c.CallXML(ctx, "queryChlPresetList", fmt.Sprintf(`<condition><chlId>%s</chlId></condition>`, xmlEscapeText(chID)))
	if err != nil {
		return nil, 0, err
	}
	type rawPreset struct {
		IndexAttr string `xml:"index,attr"`
		IDAttr    string `xml:"id,attr"`
		IndexTag  string `xml:"index"`
		Name      string `xml:"name"`
		Speed     string `xml:"speed"`
		StayTime  string `xml:"stayTime"`
		Text      string `xml:",chardata"`
	}
	var env struct {
		Status    string `xml:"status"`
		ErrorCode string `xml:"errorCode"`
		Content   struct {
			Presets struct {
				MaxCount int         `xml:"maxCount,attr"`
				Items    []rawPreset `xml:"item"`
			} `xml:"presets"`
			Items []rawPreset `xml:"item"`
		} `xml:"content"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, 0, fmt.Errorf("tvt queryChlPresetList decode: %w", err)
	}
	if err := xmlStatusErr("queryChlPresetList", env.Status, env.ErrorCode); err != nil {
		return nil, 0, err
	}
	maxCount := env.Content.Presets.MaxCount
	if maxCount <= 0 {
		maxCount = 255
	}
	items := env.Content.Presets.Items
	if len(items) == 0 {
		items = env.Content.Items
	}
	out := make([]PTZPresetXML, 0, len(items))
	for _, it := range items {
		idx := parseFlexibleInt(it.IndexAttr)
		if idx <= 0 {
			idx = parseFlexibleInt(it.IDAttr)
		}
		if idx <= 0 {
			idx = parseFlexibleInt(it.IndexTag)
		}
		if idx <= 0 {
			continue
		}
		nm := strings.TrimSpace(it.Name)
		if nm == "" {
			nm = strings.TrimSpace(it.Text)
		}
		out = append(out, PTZPresetXML{
			Index:    idx,
			Name:     nm,
			Speed:    parseFlexibleInt(it.Speed),
			StayTime: parseFlexibleInt(it.StayTime),
		})
	}
	return out, maxCount, nil
}

// SetPTZPresetXML saves current PTZ position at preset index via /editChlPresetPosition
// and (when name != "") updates its label via /editChlPreset.
func (c *Client) SetPTZPresetXML(ctx context.Context, ch0 int, index int, name string) error {
	if index < 1 || index > 255 {
		return fmt.Errorf("tvt SetPTZPresetXML: %w: preset index %d out of range [1,255]", ErrInvalidParam, index)
	}
	chID := c.ChannelID(ctx, ch0)
	posInner := fmt.Sprintf(`<content><chlId>%s</chlId><index>%d</index></content>`, xmlEscapeText(chID), index)
	resp, err := c.CallXML(ctx, "editChlPresetPosition", posInner)
	if err != nil {
		return err
	}
	if err := checkXMLSuccess("editChlPresetPosition", resp); err != nil {
		return err
	}
	if strings.TrimSpace(name) != "" {
		nameInner := fmt.Sprintf(`<content><chlId>%s</chlId><index>%d</index><name><![CDATA[%s]]></name></content>`,
			xmlEscapeText(chID), index, xmlEscapeCDATA(strings.TrimSpace(name)))
		nresp, err := c.CallXML(ctx, "editChlPreset", nameInner)
		if err != nil {
			return err
		}
		return checkXMLSuccess("editChlPreset", nresp)
	}
	return nil
}

// DeletePTZPresetXML removes saved preset index on channel ch0 via POST /delChlPreset.
func (c *Client) DeletePTZPresetXML(ctx context.Context, ch0 int, index int) error {
	if index < 1 || index > 255 {
		return fmt.Errorf("tvt delChlPreset: %w: preset index %d out of range [1,255]", ErrInvalidParam, index)
	}
	chID := c.ChannelID(ctx, ch0)
	inner := fmt.Sprintf(`<content><chlId>%s</chlId><index>%d</index></content>`, xmlEscapeText(chID), index)
	resp, err := c.CallXML(ctx, "delChlPreset", inner)
	if err != nil {
		return err
	}
	return checkXMLSuccess("delChlPreset", resp)
}

// BallIPCATCfgXML represents TVT PTZ SmartTrack auto-tracking config (/queryBallIPCATCfg & /editBallIPCATCfg).
type BallIPCATCfgXML struct {
	ChannelID        string `json:"channelId,omitempty"`
	AutoTrackSwitch  bool   `json:"autoTrackSwitch"`
	TrackDuration    int    `json:"trackDuration,omitempty"`
	ReturnHomeSwitch bool   `json:"returnHomeSwitch,omitempty"`
	ReturnHomeTime   int    `json:"returnHomeTime,omitempty"`
	Sensitivity      int    `json:"sensitivity,omitempty"`
}

// GetBallIPCATCfg reads PTZ SmartTrack auto-tracking settings via POST /queryBallIPCATCfg.
func (c *Client) GetBallIPCATCfg(ctx context.Context, ch0 int) (*BallIPCATCfgXML, error) {
	chID := c.ChannelID(ctx, ch0)
	data, err := c.CallXML(ctx, "queryBallIPCATCfg", fmt.Sprintf(`<condition><chlId>%s</chlId></condition>`, xmlEscapeText(chID)))
	if err != nil {
		return nil, err
	}
	type node struct {
		ID               string `xml:"id,attr"`
		Switch           string `xml:"switch"`
		AutoTrackSwitch  string `xml:"autoTrackSwitch"`
		TrackDuration    string `xml:"trackDuration"`
		Duration         string `xml:"duration"`
		ReturnHomeSwitch string `xml:"returnHomeSwitch"`
		ReturnHomeTime   string `xml:"returnHomeTime"`
		Sensitivity      string `xml:"sensitivity"`
	}
	var env struct {
		Status    string `xml:"status"`
		ErrorCode string `xml:"errorCode"`
		Content   struct {
			Chl node `xml:"chl"`
			node
		} `xml:"content"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("tvt queryBallIPCATCfg decode: %w", err)
	}
	if err := xmlStatusErr("queryBallIPCATCfg", env.Status, env.ErrorCode); err != nil {
		return nil, err
	}
	n := env.Content.Chl
	if n.Switch == "" && n.AutoTrackSwitch == "" && n.TrackDuration == "" {
		n = env.Content.node
	}
	sw := xmlBool(n.AutoTrackSwitch)
	if n.AutoTrackSwitch == "" {
		sw = xmlBool(n.Switch)
	}
	dur := parseFlexibleInt(n.TrackDuration)
	if dur == 0 {
		dur = parseFlexibleInt(n.Duration)
	}
	id := strings.TrimSpace(n.ID)
	if id == "" {
		id = chID
	}
	return &BallIPCATCfgXML{
		ChannelID:        id,
		AutoTrackSwitch:  sw,
		TrackDuration:    dur,
		ReturnHomeSwitch: xmlBool(n.ReturnHomeSwitch),
		ReturnHomeTime:   parseFlexibleInt(n.ReturnHomeTime),
		Sensitivity:      parseFlexibleInt(n.Sensitivity),
	}, nil
}

// SetBallIPCATCfg updates PTZ SmartTrack auto-tracking settings via POST /editBallIPCATCfg.
func (c *Client) SetBallIPCATCfg(ctx context.Context, ch0 int, cfg BallIPCATCfgXML) error {
	chID := strings.TrimSpace(cfg.ChannelID)
	if chID == "" {
		chID = c.ChannelID(ctx, ch0)
	}
	var b strings.Builder
	fmt.Fprintf(&b, `<content><chl id="%s"><switch>%s</switch><autoTrackSwitch>%s</autoTrackSwitch>`,
		xmlEscapeText(chID), boolToXML(cfg.AutoTrackSwitch), boolToXML(cfg.AutoTrackSwitch))
	if cfg.TrackDuration > 0 {
		fmt.Fprintf(&b, `<trackDuration>%d</trackDuration>`, cfg.TrackDuration)
	}
	fmt.Fprintf(&b, `<returnHomeSwitch>%s</returnHomeSwitch>`, boolToXML(cfg.ReturnHomeSwitch))
	if cfg.ReturnHomeTime > 0 {
		fmt.Fprintf(&b, `<returnHomeTime>%d</returnHomeTime>`, cfg.ReturnHomeTime)
	}
	if cfg.Sensitivity > 0 {
		fmt.Fprintf(&b, `<sensitivity>%d</sensitivity>`, cfg.Sensitivity)
	}
	b.WriteString(`</chl></content>`)
	resp, err := c.CallXML(ctx, "editBallIPCATCfg", b.String())
	if err != nil {
		return err
	}
	return checkXMLSuccess("editBallIPCATCfg", resp)
}
