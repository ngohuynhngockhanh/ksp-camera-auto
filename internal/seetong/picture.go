package seetong

import (
	"context"
	"fmt"
	"strings"
)

// LightConfig captures optional <LightConfig .../> exposed on TR38Y22 firmware.
type LightConfig struct {
	Attrs map[string]string `json:"attrs,omitempty"`
}

// AdvancedMediaConfig captures optional <AdvacedMediaConfig> (firmware typo
// preserved on wire) exposed on TR38Y22 firmware (AEConfig, ExposureConfig,
// AWBConfig, DRCConfig, DenoiseConfig, ColorStyle, LDCConfig, StarlightConfig,
// DefogConfig, DoubleLight).
type AdvancedMediaConfig struct {
	TagName  string                       `json:"tagName,omitempty"`
	Attrs    map[string]string            `json:"attrs,omitempty"`
	Sections map[string]map[string]string `json:"sections,omitempty"`
}

// PictureConfig represents <Capture> (plus optional <LightConfig> and
// <AdvacedMediaConfig>) returned by GET 501.
type PictureConfig struct {
	Brightness          int    `json:"brightness"`          // 0..255
	Contrast            int    `json:"contrast"`            // 0..255
	Saturation          int    `json:"saturation"`          // 0..255
	Sharpness           int    `json:"sharpness"`           // 0..255
	BackLight           string `json:"backLight"`           // BLC mode/level
	DayNight            string `json:"dayNight"`            // Day/Night mode
	WhiteBalance        string `json:"whiteBalance"`        // AWB mode
	TVSystem            string `json:"tvSystem"`            // "50Hz" / "60Hz" / "50" / "60"
	HFlip               bool   `json:"hFlip"`               // horizontal mirror
	VFlip               bool   `json:"vFlip"`               // vertical flip
	Rotation            int    `json:"rotation"`            // 0, 90, 180, 270
	TNF                 int    `json:"tnf"`                 // temporal noise filter
	SNF                 int    `json:"snf"`                 // spatial noise filter
	LDC                 int    `json:"ldc"`                 // lens distortion correction
	PreventOverexposure bool   `json:"preventOverexposure"` // smart IR anti-overexposure

	IrcutMode           string `json:"ircutMode,omitempty"`
	IrcutDelayValue     int    `json:"ircutDelayValue"`
	IrcutSensitivity    int    `json:"ircutSensitivity"`
	IrcutNightStartTime string `json:"ircutNightStartTime,omitempty"`
	IrcutNightEndTime   string `json:"ircutNightEndTime,omitempty"`
	IrcutKeepColor      bool   `json:"ircutKeepColor"`

	LightBoardMode  string `json:"lightBoardMode,omitempty"`
	LightBoardBrigh int    `json:"lightBoardBrigh"`

	LightConfig   *LightConfig         `json:"lightConfig,omitempty"`
	AdvancedMedia *AdvancedMediaConfig `json:"advancedMedia,omitempty"`
}

// PictureUpdate carries partial ISP / color / flip / IR-cut updates for SET 524.
type PictureUpdate struct {
	Brightness          *int    `json:"brightness,omitempty"` // 0..255
	Contrast            *int    `json:"contrast,omitempty"`   // 0..255
	Saturation          *int    `json:"saturation,omitempty"` // 0..255
	Sharpness           *int    `json:"sharpness,omitempty"`  // 0..255
	BackLight           *string `json:"backLight,omitempty"`
	DayNight            *string `json:"dayNight,omitempty"`
	WhiteBalance        *string `json:"whiteBalance,omitempty"`
	TVSystem            *string `json:"tvSystem,omitempty"`
	HFlip               *bool   `json:"hFlip,omitempty"`
	VFlip               *bool   `json:"vFlip,omitempty"`
	Rotation            *int    `json:"rotation,omitempty"`
	TNF                 *int    `json:"tnf,omitempty"`
	SNF                 *int    `json:"snf,omitempty"`
	LDC                 *int    `json:"ldc,omitempty"`
	PreventOverexposure *bool   `json:"preventOverexposure,omitempty"`

	IrcutMode           *string `json:"ircutMode,omitempty"`
	IrcutDelayValue     *int    `json:"ircutDelayValue,omitempty"`
	IrcutSensitivity    *int    `json:"ircutSensitivity,omitempty"`
	IrcutNightStartTime *string `json:"ircutNightStartTime,omitempty"`
	IrcutNightEndTime   *string `json:"ircutNightEndTime,omitempty"`
	IrcutKeepColor      *bool   `json:"ircutKeepColor,omitempty"`

	LightBoardMode  *string `json:"lightBoardMode,omitempty"`
	LightBoardBrigh *int    `json:"lightBoardBrigh,omitempty"`

	// Optional TR38Y22 extended updates (merged losslessly when non-empty).
	LightAttrs    map[string]string            `json:"lightAttrs,omitempty"`
	AdvancedAttrs map[string]map[string]string `json:"advancedAttrs,omitempty"`
}

// PictureCaps summarizes picture/ISP feature availability derived from
// CTRL 1020 SystemConfigString and live GET 501 element presence.
type PictureCaps struct {
	BrightnessRange     [2]int          `json:"brightnessRange"`
	ContrastRange       [2]int          `json:"contrastRange"`
	SaturationRange     [2]int          `json:"saturationRange"`
	SharpnessRange      [2]int          `json:"sharpnessRange"`
	HasFlip             bool            `json:"hasFlip"`
	HasRotation         bool            `json:"hasRotation"`
	HasIRCut            bool            `json:"hasIRCut"`
	HasLightBoard       bool            `json:"hasLightBoard"`
	HasLightConfig      bool            `json:"hasLightConfig"`
	HasAdvancedMedia    bool            `json:"hasAdvancedMedia"`
	HasNoiseFilter      bool            `json:"hasNoiseFilter"`
	HasLDC              bool            `json:"hasLDC"`
	HasOverexposureCtrl bool            `json:"hasOverexposureCtrl"`
	HasWDR              bool            `json:"hasWDR"`
	HasDefog            bool            `json:"hasDefog"`
	HasStarlight        bool            `json:"hasStarlight"`
	HasDoubleLight      bool            `json:"hasDoubleLight"`
	Flags               map[string]bool `json:"flags,omitempty"`
}

// GetPicture reads GET 501 and decodes <Capture>, optional <LightConfig>, and
// optional <AdvacedMediaConfig>.
func (c *Client) GetPicture(ctx context.Context) (*PictureConfig, error) {
	videoEl, err := c.getVideoElem(ctx)
	if err != nil {
		return nil, err
	}
	if videoEl.Child("Capture") == nil {
		return nil, fmt.Errorf("seetong: GET 501 response missing <Capture> element")
	}
	return parsePictureFromVideoElem(videoEl), nil
}

func parsePictureFromVideoElem(videoEl *xmlElem) *PictureConfig {
	capEl := videoEl.Child("Capture")
	if capEl == nil {
		return nil
	}
	cfg := &PictureConfig{
		Brightness:          capEl.AttrInt("Brightness", 128),
		Contrast:            capEl.AttrInt("Contrast", 128),
		Saturation:          capEl.AttrInt("Saturation", 128),
		Sharpness:           capEl.AttrInt("Sharpness", 128),
		BackLight:           capEl.AttrOr("BackLight", ""),
		DayNight:            capEl.AttrOr("DayNight", ""),
		WhiteBalance:        capEl.AttrOr("WhiteBalance", ""),
		TVSystem:            capEl.AttrOr("TVSystem", ""),
		HFlip:               capEl.AttrBool("HFlip"),
		VFlip:               capEl.AttrBool("VFlip"),
		Rotation:            capEl.AttrInt("Rotation", 0),
		TNF:                 capEl.AttrInt("TNF", 0),
		SNF:                 capEl.AttrInt("SNF", 0),
		LDC:                 capEl.AttrInt("LDC", 0),
		PreventOverexposure: capEl.AttrBool("PreventOverexposure"),

		IrcutMode:           capEl.AttrOr("IrcutMode", ""),
		IrcutDelayValue:     capEl.AttrInt("IrcutDelayValue", capEl.AttrInt("DelayValue", 0)),
		IrcutSensitivity:    capEl.AttrInt("IrcutSensitivity", capEl.AttrInt("Sensitivity", 0)),
		IrcutNightStartTime: capEl.AttrOr("IrcutNightStartTime", capEl.AttrOr("NightStartTime", "")),
		IrcutNightEndTime:   capEl.AttrOr("IrcutNightEndTime", capEl.AttrOr("NightEndTime", "")),
		IrcutKeepColor:      capEl.AttrBool("IrcutKeepColor") || capEl.AttrBool("KeepColor"),

		LightBoardMode:  capEl.AttrOr("LightBoardMode", ""),
		LightBoardBrigh: capEl.AttrInt("LightBoardBrigh", capEl.AttrInt("LightBoardBright", 0)),
	}

	if lightEl := videoEl.Child("LightConfig"); lightEl != nil {
		cfg.LightConfig = &LightConfig{Attrs: lightEl.AttrMap()}
	}
	if advEl := videoEl.Child("AdvacedMediaConfig", "AdvancedMediaConfig"); advEl != nil {
		adv := &AdvancedMediaConfig{
			TagName:  advEl.Name,
			Attrs:    advEl.AttrMap(),
			Sections: make(map[string]map[string]string, len(advEl.Children)),
		}
		for _, ch := range advEl.Children {
			if m := ch.AttrMap(); len(m) > 0 {
				adv.Sections[ch.Name] = m
			} else if ch.Text != "" {
				adv.Sections[ch.Name] = map[string]string{"value": ch.Text}
			}
		}
		cfg.AdvancedMedia = adv
	}
	return cfg
}

// SetPicture performs a lossless read-modify-write (GET 501 -> SET 524) on
// <Capture> (plus optional <LightConfig> and <AdvacedMediaConfig> when updated).
func (c *Client) SetPicture(ctx context.Context, update PictureUpdate) (*PictureConfig, error) {
	for name, ptr := range map[string]*int{
		"brightness": update.Brightness,
		"contrast":   update.Contrast,
		"saturation": update.Saturation,
		"sharpness":  update.Sharpness,
	} {
		if ptr != nil && (*ptr < 0 || *ptr > 255) {
			return nil, fmt.Errorf("%w: %s must be in 0..255, got %d", ErrInvalidParam, name, *ptr)
		}
	}
	if update.Rotation != nil {
		r := *update.Rotation
		if r != 0 && r != 90 && r != 180 && r != 270 {
			return nil, fmt.Errorf("%w: rotation must be 0, 90, 180, or 270, got %d", ErrInvalidParam, r)
		}
	}
	if update.LightBoardBrigh != nil && (*update.LightBoardBrigh < 0 || *update.LightBoardBrigh > 255) {
		return nil, fmt.Errorf("%w: lightBoardBrigh must be in 0..255, got %d", ErrInvalidParam, *update.LightBoardBrigh)
	}

	videoEl, err := c.getVideoElem(ctx)
	if err != nil {
		return nil, err
	}
	capEl := videoEl.Child("Capture")
	if capEl == nil {
		return nil, fmt.Errorf("seetong: GET 501 response missing <Capture> element")
	}

	if update.Brightness != nil {
		capEl.SetAttrInt("Brightness", *update.Brightness)
	}
	if update.Contrast != nil {
		capEl.SetAttrInt("Contrast", *update.Contrast)
	}
	if update.Saturation != nil {
		capEl.SetAttrInt("Saturation", *update.Saturation)
	}
	if update.Sharpness != nil {
		capEl.SetAttrInt("Sharpness", *update.Sharpness)
	}
	if update.BackLight != nil {
		capEl.SetAttr("BackLight", strings.TrimSpace(*update.BackLight))
	}
	if update.DayNight != nil {
		capEl.SetAttr("DayNight", strings.TrimSpace(*update.DayNight))
	}
	if update.WhiteBalance != nil {
		capEl.SetAttr("WhiteBalance", strings.TrimSpace(*update.WhiteBalance))
	}
	if update.TVSystem != nil {
		capEl.SetAttr("TVSystem", strings.TrimSpace(*update.TVSystem))
	}
	if update.HFlip != nil {
		capEl.SetAttrBool("HFlip", *update.HFlip)
	}
	if update.VFlip != nil {
		capEl.SetAttrBool("VFlip", *update.VFlip)
	}
	if update.Rotation != nil {
		capEl.SetAttrInt("Rotation", *update.Rotation)
	}
	if update.TNF != nil {
		capEl.SetAttrInt("TNF", *update.TNF)
	}
	if update.SNF != nil {
		capEl.SetAttrInt("SNF", *update.SNF)
	}
	if update.LDC != nil {
		capEl.SetAttrInt("LDC", *update.LDC)
	}
	if update.PreventOverexposure != nil {
		capEl.SetAttrBool("PreventOverexposure", *update.PreventOverexposure)
	}

	if update.IrcutMode != nil {
		capEl.SetAttr("IrcutMode", strings.TrimSpace(*update.IrcutMode))
	}
	if update.IrcutDelayValue != nil {
		setExistingOrDefaultAttr(capEl, "IrcutDelayValue", "DelayValue", fmt.Sprintf("%d", *update.IrcutDelayValue))
	}
	if update.IrcutSensitivity != nil {
		setExistingOrDefaultAttr(capEl, "IrcutSensitivity", "Sensitivity", fmt.Sprintf("%d", *update.IrcutSensitivity))
	}
	if update.IrcutNightStartTime != nil {
		setExistingOrDefaultAttr(capEl, "IrcutNightStartTime", "NightStartTime", strings.TrimSpace(*update.IrcutNightStartTime))
	}
	if update.IrcutNightEndTime != nil {
		setExistingOrDefaultAttr(capEl, "IrcutNightEndTime", "NightEndTime", strings.TrimSpace(*update.IrcutNightEndTime))
	}
	if update.IrcutKeepColor != nil {
		v := "0"
		if *update.IrcutKeepColor {
			v = "1"
		}
		setExistingOrDefaultAttr(capEl, "IrcutKeepColor", "KeepColor", v)
	}
	if update.LightBoardMode != nil {
		capEl.SetAttr("LightBoardMode", strings.TrimSpace(*update.LightBoardMode))
	}
	if update.LightBoardBrigh != nil {
		capEl.SetAttrInt("LightBoardBrigh", *update.LightBoardBrigh)
	}

	var payload strings.Builder
	payload.WriteString(capEl.Serialize())

	if len(update.LightAttrs) > 0 {
		lightEl := videoEl.EnsureChild("LightConfig")
		for k, v := range update.LightAttrs {
			lightEl.SetAttr(k, v)
		}
		payload.WriteString(lightEl.Serialize())
	}
	if len(update.AdvancedAttrs) > 0 {
		advEl := videoEl.Child("AdvacedMediaConfig", "AdvancedMediaConfig")
		if advEl == nil {
			advEl = videoEl.EnsureChild("AdvacedMediaConfig")
		}
		for secName, kv := range update.AdvancedAttrs {
			secEl := advEl.EnsureChild(secName)
			for k, v := range kv {
				secEl.SetAttr(k, v)
			}
		}
		payload.WriteString(advEl.Serialize())
	}

	if _, err := c.doOK(ctx, MsgTypeConfigSet, CodeSetVideoCap, 0, payload.String()); err != nil {
		return nil, err
	}
	return parsePictureFromVideoElem(videoEl), nil
}

func setExistingOrDefaultAttr(el *xmlElem, primary, alias, value string) {
	if _, ok := el.Attr(primary); ok {
		el.SetAttr(primary, value)
		return
	}
	if _, ok := el.Attr(alias); ok {
		el.SetAttr(alias, value)
		return
	}
	el.SetAttr(primary, value)
}

// GetPictureCaps inspects CTRL 1020 SystemConfigString flags and GET 501 XML
// presence to report which ISP/picture controls this hardware generation supports.
func (c *Client) GetPictureCaps(ctx context.Context) (*PictureCaps, error) {
	caps := &PictureCaps{
		BrightnessRange: [2]int{0, 255},
		ContrastRange:   [2]int{0, 255},
		SaturationRange: [2]int{0, 255},
		SharpnessRange:  [2]int{0, 255},
	}

	videoEl, err := c.getVideoElem(ctx)
	if err != nil {
		return nil, err
	}
	if capEl := videoEl.Child("Capture"); capEl != nil {
		_, hasHF := capEl.Attr("HFlip")
		_, hasVF := capEl.Attr("VFlip")
		caps.HasFlip = hasHF || hasVF
		_, caps.HasRotation = capEl.Attr("Rotation")
		_, caps.HasIRCut = capEl.Attr("IrcutMode")
		_, caps.HasLightBoard = capEl.Attr("LightBoardMode")
		_, hasTNF := capEl.Attr("TNF")
		_, hasSNF := capEl.Attr("SNF")
		caps.HasNoiseFilter = hasTNF || hasSNF
		_, caps.HasLDC = capEl.Attr("LDC")
		_, caps.HasOverexposureCtrl = capEl.Attr("PreventOverexposure")
	}
	if encEl := videoEl.Child("Encode"); encEl != nil {
		if advEl := encEl.Child("AdvanceEncodeConfig"); advEl != nil {
			_, caps.HasWDR = advEl.Attr("WDRMode")
		}
	}
	if videoEl.Child("LightConfig") != nil {
		caps.HasLightConfig = true
	}
	if advEl := videoEl.Child("AdvacedMediaConfig", "AdvancedMediaConfig"); advEl != nil {
		caps.HasAdvancedMedia = true
		if advEl.Child("DefogConfig") != nil {
			caps.HasDefog = true
		}
		if advEl.Child("StarlightConfig") != nil {
			caps.HasStarlight = true
		}
		if advEl.Child("DoubleLight") != nil {
			caps.HasDoubleLight = true
		}
		if advEl.Child("LDCConfig") != nil {
			caps.HasLDC = true
		}
		if advEl.Child("DRCConfig") != nil {
			caps.HasWDR = true
		}
	}

	// Best-effort CTRL 1020 SystemConfigString enrichment.
	if env, cerr := c.RoundTrip(ctx, MsgTypeControl, CodeCtrlCapabilities, `<REQUEST_PARAM ChannelId=""/>`); cerr == nil && env.FlagInt() >= 0 {
		sysStr := extractSystemConfigString(env.Body.InnerXML)
		flags := parseSystemConfigFlags(sysStr)
		caps.Flags = flags
		if flags["double_light"] || flags["doublelight"] || flags["dual_light"] {
			caps.HasDoubleLight = true
		}
		if flags["no_wdr"] {
			caps.HasWDR = false
		}
		if flags["wdr"] {
			caps.HasWDR = true
		}
	}

	return caps, nil
}
