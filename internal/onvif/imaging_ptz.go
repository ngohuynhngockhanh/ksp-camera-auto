package onvif

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

// --- ONVIF Imaging (timg:*) ---

// WhiteBalance describes ONVIF Imaging WhiteBalance20 settings.
type WhiteBalance struct {
	Mode   string  // "AUTO" | "MANUAL"
	CrGain float64
	CbGain float64
}

// BacklightComp describes ONVIF BacklightCompensation20 settings.
type BacklightComp struct {
	Mode  string // "OFF" | "ON"
	Level float64
}

// WideDynamicRange describes ONVIF WideDynamicRange20 settings.
type WideDynamicRange struct {
	Mode  string // "OFF" | "ON"
	Level float64
}

// ExposureSettings describes ONVIF Exposure20 settings.
type ExposureSettings struct {
	Mode            string // "AUTO" | "MANUAL"
	MinExposureTime float64
	MaxExposureTime float64
	MinGain         float64
	MaxGain         float64
	ExposureTime    float64
	Gain            float64
}

// FocusSettings describes ONVIF FocusConfiguration20 settings.
type FocusSettings struct {
	AutoFocusMode string // "AUTO" | "MANUAL"
	DefaultSpeed  float64
}

// ImagingSettings holds picture/ISP settings from Imaging.GetImagingSettings
// (enriched with Media1.GetVideoSources Imaging fields when omitted).
type ImagingSettings struct {
	VideoSourceToken      string
	Brightness            float64
	HasBrightness         bool
	ColorSaturation       float64
	HasColorSaturation    bool
	Contrast              float64
	HasContrast           bool
	Sharpness             float64
	HasSharpness          bool
	IrCutFilter           string // "ON" | "OFF" | "AUTO"
	WhiteBalance          *WhiteBalance
	BacklightCompensation *BacklightComp
	WideDynamicRange      *WideDynamicRange
	Exposure              *ExposureSettings
	Focus                 *FocusSettings
}

// ImagingUpdate carries partial updates for Imaging.SetImagingSettings.
type ImagingUpdate struct {
	Brightness         *float64
	ColorSaturation    *float64
	Contrast           *float64
	Sharpness          *float64
	IrCutFilter        *string
	WhiteBalanceMode   *string
	WhiteBalanceCrGain *float64
	WhiteBalanceCbGain *float64
	BacklightMode      *string
	BacklightLevel     *float64
	WDRMode            *string
	WDRLevel           *float64
	ExposureMode       *string
	AutoFocusMode      *string
}

// ImagingOptions holds native parameter ranges and supported modes from
// Imaging.GetOptions (e.g. 0..255 on HeroSpeed vs 0..100 on Hikvision/TVT).
type ImagingOptions struct {
	VideoSourceToken   string
	Brightness         *FloatRange
	ColorSaturation    *FloatRange
	Contrast           *FloatRange
	Sharpness          *FloatRange
	IrCutFilterModes   []string
	WhiteBalanceModes  []string
	WhiteBalanceCrGain *FloatRange
	WhiteBalanceCbGain *FloatRange
	BacklightModes     []string
	BacklightLevel     *FloatRange
	WDRModes           []string
	WDRLevel           *FloatRange
	ExposureModes      []string
	AutoFocusModes     []string
}

// ImagingStatus holds focus/move status from Imaging.GetStatus.
type ImagingStatus struct {
	FocusPosition float64
	MoveStatus    string // "IDLE" | "MOVING" | "UNKNOWN"
	Error         string
}

type xmlImagingSettings struct {
	Brightness      *float64 `xml:"Brightness"`
	ColorSaturation *float64 `xml:"ColorSaturation"`
	Contrast        *float64 `xml:"Contrast"`
	Sharpness       *float64 `xml:"Sharpness"`
	IrCutFilter     string   `xml:"IrCutFilter"`
	Backlight       *struct {
		Mode  string  `xml:"Mode"`
		Level float64 `xml:"Level"`
	} `xml:"BacklightCompensation"`
	WDR *struct {
		Mode  string  `xml:"Mode"`
		Level float64 `xml:"Level"`
	} `xml:"WideDynamicRange"`
	WhiteBalance *struct {
		Mode   string  `xml:"Mode"`
		CrGain float64 `xml:"CrGain"`
		CbGain float64 `xml:"CbGain"`
	} `xml:"WhiteBalance"`
	Exposure *struct {
		Mode            string  `xml:"Mode"`
		MinExposureTime float64 `xml:"MinExposureTime"`
		MaxExposureTime float64 `xml:"MaxExposureTime"`
		MinGain         float64 `xml:"MinGain"`
		MaxGain         float64 `xml:"MaxGain"`
		ExposureTime    float64 `xml:"ExposureTime"`
		Gain            float64 `xml:"Gain"`
	} `xml:"Exposure"`
	Focus *struct {
		AutoFocusMode string  `xml:"AutoFocusMode"`
		DefaultSpeed  float64 `xml:"DefaultSpeed"`
	} `xml:"Focus"`
}

func (s *xmlImagingSettings) toImagingSettings(token string) ImagingSettings {
	res := ImagingSettings{
		VideoSourceToken: token,
		IrCutFilter:      strings.TrimSpace(s.IrCutFilter),
	}
	if s.Brightness != nil {
		res.Brightness = *s.Brightness
		res.HasBrightness = true
	}
	if s.ColorSaturation != nil {
		res.ColorSaturation = *s.ColorSaturation
		res.HasColorSaturation = true
	}
	if s.Contrast != nil {
		res.Contrast = *s.Contrast
		res.HasContrast = true
	}
	if s.Sharpness != nil {
		res.Sharpness = *s.Sharpness
		res.HasSharpness = true
	}
	if s.Backlight != nil && (strings.TrimSpace(s.Backlight.Mode) != "" || s.Backlight.Level != 0) {
		res.BacklightCompensation = &BacklightComp{
			Mode:  strings.TrimSpace(s.Backlight.Mode),
			Level: s.Backlight.Level,
		}
	}
	if s.WDR != nil && (strings.TrimSpace(s.WDR.Mode) != "" || s.WDR.Level != 0) {
		res.WideDynamicRange = &WideDynamicRange{
			Mode:  strings.TrimSpace(s.WDR.Mode),
			Level: s.WDR.Level,
		}
	}
	if s.WhiteBalance != nil && (strings.TrimSpace(s.WhiteBalance.Mode) != "" || s.WhiteBalance.CrGain != 0 || s.WhiteBalance.CbGain != 0) {
		res.WhiteBalance = &WhiteBalance{
			Mode:   strings.TrimSpace(s.WhiteBalance.Mode),
			CrGain: s.WhiteBalance.CrGain,
			CbGain: s.WhiteBalance.CbGain,
		}
	}
	if s.Exposure != nil && strings.TrimSpace(s.Exposure.Mode) != "" {
		res.Exposure = &ExposureSettings{
			Mode:            strings.TrimSpace(s.Exposure.Mode),
			MinExposureTime: s.Exposure.MinExposureTime,
			MaxExposureTime: s.Exposure.MaxExposureTime,
			MinGain:         s.Exposure.MinGain,
			MaxGain:         s.Exposure.MaxGain,
			ExposureTime:    s.Exposure.ExposureTime,
			Gain:            s.Exposure.Gain,
		}
	}
	if s.Focus != nil && strings.TrimSpace(s.Focus.AutoFocusMode) != "" {
		res.Focus = &FocusSettings{
			AutoFocusMode: strings.TrimSpace(s.Focus.AutoFocusMode),
			DefaultSpeed:  s.Focus.DefaultSpeed,
		}
	}
	return res
}

// ScaleNativeToPercent normalizes a camera-native Imaging value in [r.Min, r.Max]
// (e.g. 0..255 on HeroSpeed where 128 is midpoint) to the canonical 0..100 UI range.
func ScaleNativeToPercent(val float64, r *FloatRange) int {
	if r == nil || r.Max <= r.Min {
		n := int(math.Round(val))
		if n < 0 {
			return 0
		}
		if n > 100 {
			return 100
		}
		return n
	}
	clamped := clampFloat(val, r.Min, r.Max)
	pct := ((clamped - r.Min) / (r.Max - r.Min)) * 100.0
	n := int(math.Round(pct))
	if n < 0 {
		return 0
	}
	if n > 100 {
		return 100
	}
	return n
}

// ScalePercentToNative scales a canonical 0..100 UI value to the camera's native
// [r.Min, r.Max] range (e.g. 50% -> 128 on a 0..255 HeroSpeed camera).
func ScalePercentToNative(pct int, r *FloatRange) float64 {
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	if r == nil || r.Max <= r.Min {
		return float64(pct)
	}
	return math.Round(r.Min + (float64(pct)/100.0)*(r.Max-r.Min))
}

func (c *Client) resolveVideoSourceToken(ctx context.Context, ch0 int) (string, error) {
	ch, err := c.ResolveChannel(ctx, ch0)
	if err != nil {
		return "", err
	}
	if ch.VideoSourceToken != "" {
		return ch.VideoSourceToken, nil
	}
	if ch.VideoSourceConfigToken != "" {
		return ch.VideoSourceConfigToken, nil
	}
	if sources, serr := c.GetVideoSources(ctx); serr == nil && ch0 < len(sources) {
		return sources[ch0].Token, nil
	}
	return "", fmt.Errorf("%w: no video source token for channel %d", ErrUnsupported, ch0)
}

// GetImagingSettings queries Imaging.GetImagingSettings for 0-based channel ch0
// and merges any missing extended fields (WDR/BLC/WhiteBalance/IrCutFilter/
// Exposure) exposed by Media1.GetVideoSources.
func (c *Client) GetImagingSettings(ctx context.Context, ch0 int) (ImagingSettings, error) {
	vsTok, err := c.resolveVideoSourceToken(ctx, ch0)
	if err != nil {
		return ImagingSettings{}, err
	}
	body := fmt.Sprintf(`<timg:GetImagingSettings><timg:VideoSourceToken>%s</timg:VideoSourceToken></timg:GetImagingSettings>`,
		xmlEscapeText(vsTok))
	data, err := c.callService(ctx, NSImaging, body, true, false)
	if err != nil {
		// If Imaging service itself failed (non-auth), try Media1.GetVideoSources fallback.
		if !errors.Is(err, ErrAuthFailed) && !errors.Is(err, ErrAccountLocked) {
			if sources, serr := c.GetVideoSources(ctx); serr == nil {
				for _, s := range sources {
					if (s.Token == vsTok || len(sources) == 1) && s.Imaging != nil {
						return *s.Imaging, nil
					}
				}
			}
		}
		return ImagingSettings{}, err
	}
	var env struct {
		Body struct {
			Resp struct {
				Settings xmlImagingSettings `xml:"ImagingSettings"`
			} `xml:"GetImagingSettingsResponse"`
		} `xml:"Body"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return ImagingSettings{}, fmt.Errorf("onvif Imaging.GetImagingSettings decode: %w", err)
	}
	res := env.Body.Resp.Settings.toImagingSettings(vsTok)

	// Enrich missing extended fields from Media1.GetVideoSources (HeroSpeed quirk #8).
	if res.IrCutFilter == "" || res.WideDynamicRange == nil || res.BacklightCompensation == nil || res.WhiteBalance == nil {
		if sources, serr := c.GetVideoSources(ctx); serr == nil {
			for _, s := range sources {
				if (s.Token == vsTok || len(sources) == 1) && s.Imaging != nil {
					src := s.Imaging
					if !res.HasBrightness && src.HasBrightness {
						res.Brightness, res.HasBrightness = src.Brightness, true
					}
					if !res.HasContrast && src.HasContrast {
						res.Contrast, res.HasContrast = src.Contrast, true
					}
					if !res.HasColorSaturation && src.HasColorSaturation {
						res.ColorSaturation, res.HasColorSaturation = src.ColorSaturation, true
					}
					if !res.HasSharpness && src.HasSharpness {
						res.Sharpness, res.HasSharpness = src.Sharpness, true
					}
					if res.IrCutFilter == "" && src.IrCutFilter != "" {
						res.IrCutFilter = src.IrCutFilter
					}
					if res.WideDynamicRange == nil && src.WideDynamicRange != nil {
						cp := *src.WideDynamicRange
						res.WideDynamicRange = &cp
					}
					if res.BacklightCompensation == nil && src.BacklightCompensation != nil {
						cp := *src.BacklightCompensation
						res.BacklightCompensation = &cp
					}
					if res.WhiteBalance == nil && src.WhiteBalance != nil {
						cp := *src.WhiteBalance
						res.WhiteBalance = &cp
					}
					if res.Exposure == nil && src.Exposure != nil {
						cp := *src.Exposure
						res.Exposure = &cp
					}
					if res.Focus == nil && src.Focus != nil {
						cp := *src.Focus
						res.Focus = &cp
					}
					break
				}
			}
		}
	}
	return res, nil
}

// GetImagingOptions queries Imaging.GetOptions for 0-based channel ch0.
func (c *Client) GetImagingOptions(ctx context.Context, ch0 int) (ImagingOptions, error) {
	vsTok, err := c.resolveVideoSourceToken(ctx, ch0)
	if err != nil {
		return ImagingOptions{}, err
	}
	body := fmt.Sprintf(`<timg:GetOptions><timg:VideoSourceToken>%s</timg:VideoSourceToken></timg:GetOptions>`,
		xmlEscapeText(vsTok))
	data, err := c.callService(ctx, NSImaging, body, true, false)
	if err != nil {
		return ImagingOptions{}, err
	}
	type xmlFloatRange struct {
		Min float64 `xml:"Min"`
		Max float64 `xml:"Max"`
	}
	var env struct {
		Body struct {
			Resp struct {
				Opts struct {
					Brightness      *xmlFloatRange `xml:"Brightness"`
					ColorSaturation *xmlFloatRange `xml:"ColorSaturation"`
					Contrast        *xmlFloatRange `xml:"Contrast"`
					Sharpness       *xmlFloatRange `xml:"Sharpness"`
					IrCutFilter     []string       `xml:"IrCutFilterModes"`
					Backlight       *struct {
						Mode  []string       `xml:"Mode"`
						Level *xmlFloatRange `xml:"Level"`
					} `xml:"BacklightCompensation"`
					WDR *struct {
						Mode  []string       `xml:"Mode"`
						Level *xmlFloatRange `xml:"Level"`
					} `xml:"WideDynamicRange"`
					WhiteBalance *struct {
						Mode   []string       `xml:"Mode"`
						YrGain *xmlFloatRange `xml:"YrGain"`
						YbGain *xmlFloatRange `xml:"YbGain"`
						CrGain *xmlFloatRange `xml:"CrGain"`
						CbGain *xmlFloatRange `xml:"CbGain"`
					} `xml:"WhiteBalance"`
					Exposure *struct {
						Mode []string `xml:"Mode"`
					} `xml:"Exposure"`
					Focus *struct {
						AutoFocusModes []string `xml:"AutoFocusModes"`
					} `xml:"Focus"`
				} `xml:"ImagingOptions"`
			} `xml:"GetOptionsResponse"`
		} `xml:"Body"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return ImagingOptions{}, fmt.Errorf("onvif Imaging.GetOptions decode: %w", err)
	}
	o := env.Body.Resp.Opts
	res := ImagingOptions{
		VideoSourceToken: vsTok,
		IrCutFilterModes: trimStringSlice(o.IrCutFilter),
	}
	if o.Brightness != nil {
		res.Brightness = &FloatRange{Min: o.Brightness.Min, Max: o.Brightness.Max}
	}
	if o.ColorSaturation != nil {
		res.ColorSaturation = &FloatRange{Min: o.ColorSaturation.Min, Max: o.ColorSaturation.Max}
	}
	if o.Contrast != nil {
		res.Contrast = &FloatRange{Min: o.Contrast.Min, Max: o.Contrast.Max}
	}
	if o.Sharpness != nil {
		res.Sharpness = &FloatRange{Min: o.Sharpness.Min, Max: o.Sharpness.Max}
	}
	if o.Backlight != nil {
		res.BacklightModes = trimStringSlice(o.Backlight.Mode)
		if o.Backlight.Level != nil {
			res.BacklightLevel = &FloatRange{Min: o.Backlight.Level.Min, Max: o.Backlight.Level.Max}
		}
	}
	if o.WDR != nil {
		res.WDRModes = trimStringSlice(o.WDR.Mode)
		if o.WDR.Level != nil {
			res.WDRLevel = &FloatRange{Min: o.WDR.Level.Min, Max: o.WDR.Level.Max}
		}
	}
	if o.WhiteBalance != nil {
		res.WhiteBalanceModes = trimStringSlice(o.WhiteBalance.Mode)
		if o.WhiteBalance.YrGain != nil {
			res.WhiteBalanceCrGain = &FloatRange{Min: o.WhiteBalance.YrGain.Min, Max: o.WhiteBalance.YrGain.Max}
		} else if o.WhiteBalance.CrGain != nil {
			res.WhiteBalanceCrGain = &FloatRange{Min: o.WhiteBalance.CrGain.Min, Max: o.WhiteBalance.CrGain.Max}
		}
		if o.WhiteBalance.YbGain != nil {
			res.WhiteBalanceCbGain = &FloatRange{Min: o.WhiteBalance.YbGain.Min, Max: o.WhiteBalance.YbGain.Max}
		} else if o.WhiteBalance.CbGain != nil {
			res.WhiteBalanceCbGain = &FloatRange{Min: o.WhiteBalance.CbGain.Min, Max: o.WhiteBalance.CbGain.Max}
		}
	}
	if o.Exposure != nil {
		res.ExposureModes = trimStringSlice(o.Exposure.Mode)
	}
	if o.Focus != nil {
		res.AutoFocusModes = trimStringSlice(o.Focus.AutoFocusModes)
	}
	return res, nil
}

// SetImagingSettings reads current ImagingSettings for ch0, merges upd in
// strict ONVIF ImagingSettings20 XSD element order, and pushes via
// Imaging.SetImagingSettings with ForcePersistence=true.
func (c *Client) SetImagingSettings(ctx context.Context, ch0 int, upd ImagingUpdate) error {
	cur, err := c.GetImagingSettings(ctx, ch0)
	if err != nil {
		return err
	}
	if upd.Brightness != nil {
		cur.Brightness = *upd.Brightness
		cur.HasBrightness = true
	}
	if upd.ColorSaturation != nil {
		cur.ColorSaturation = *upd.ColorSaturation
		cur.HasColorSaturation = true
	}
	if upd.Contrast != nil {
		cur.Contrast = *upd.Contrast
		cur.HasContrast = true
	}
	if upd.Sharpness != nil {
		cur.Sharpness = *upd.Sharpness
		cur.HasSharpness = true
	}
	if upd.IrCutFilter != nil && strings.TrimSpace(*upd.IrCutFilter) != "" {
		cur.IrCutFilter = strings.ToUpper(strings.TrimSpace(*upd.IrCutFilter))
	}
	if upd.BacklightMode != nil || upd.BacklightLevel != nil {
		if cur.BacklightCompensation == nil {
			cur.BacklightCompensation = &BacklightComp{Mode: "OFF"}
		}
		if upd.BacklightMode != nil {
			cur.BacklightCompensation.Mode = strings.ToUpper(strings.TrimSpace(*upd.BacklightMode))
		}
		if upd.BacklightLevel != nil {
			cur.BacklightCompensation.Level = *upd.BacklightLevel
		}
	}
	if upd.WDRMode != nil || upd.WDRLevel != nil {
		if cur.WideDynamicRange == nil {
			cur.WideDynamicRange = &WideDynamicRange{Mode: "OFF"}
		}
		if upd.WDRMode != nil {
			cur.WideDynamicRange.Mode = strings.ToUpper(strings.TrimSpace(*upd.WDRMode))
		}
		if upd.WDRLevel != nil {
			cur.WideDynamicRange.Level = *upd.WDRLevel
		}
	}
	if upd.WhiteBalanceMode != nil || upd.WhiteBalanceCrGain != nil || upd.WhiteBalanceCbGain != nil {
		if cur.WhiteBalance == nil {
			cur.WhiteBalance = &WhiteBalance{Mode: "AUTO"}
		}
		if upd.WhiteBalanceMode != nil {
			cur.WhiteBalance.Mode = strings.ToUpper(strings.TrimSpace(*upd.WhiteBalanceMode))
		}
		if upd.WhiteBalanceCrGain != nil {
			cur.WhiteBalance.CrGain = *upd.WhiteBalanceCrGain
		}
		if upd.WhiteBalanceCbGain != nil {
			cur.WhiteBalance.CbGain = *upd.WhiteBalanceCbGain
		}
	}
	if upd.ExposureMode != nil && strings.TrimSpace(*upd.ExposureMode) != "" {
		if cur.Exposure == nil {
			cur.Exposure = &ExposureSettings{}
		}
		cur.Exposure.Mode = strings.ToUpper(strings.TrimSpace(*upd.ExposureMode))
	}
	if upd.AutoFocusMode != nil && strings.TrimSpace(*upd.AutoFocusMode) != "" {
		if cur.Focus == nil {
			cur.Focus = &FocusSettings{}
		}
		cur.Focus.AutoFocusMode = strings.ToUpper(strings.TrimSpace(*upd.AutoFocusMode))
	}

	// Strict ONVIF ImagingSettings20 XSD element sequence.
	var inner strings.Builder
	if cur.BacklightCompensation != nil && cur.BacklightCompensation.Mode != "" {
		inner.WriteString(`<tt:BacklightCompensation>`)
		fmt.Fprintf(&inner, `<tt:Mode>%s</tt:Mode>`, xmlEscapeText(cur.BacklightCompensation.Mode))
		if strings.EqualFold(cur.BacklightCompensation.Mode, "ON") || upd.BacklightLevel != nil {
			fmt.Fprintf(&inner, `<tt:Level>%s</tt:Level>`, formatFloat(cur.BacklightCompensation.Level))
		}
		inner.WriteString(`</tt:BacklightCompensation>`)
	}
	if cur.HasBrightness {
		fmt.Fprintf(&inner, `<tt:Brightness>%s</tt:Brightness>`, formatFloat(cur.Brightness))
	}
	if cur.HasColorSaturation {
		fmt.Fprintf(&inner, `<tt:ColorSaturation>%s</tt:ColorSaturation>`, formatFloat(cur.ColorSaturation))
	}
	if cur.HasContrast {
		fmt.Fprintf(&inner, `<tt:Contrast>%s</tt:Contrast>`, formatFloat(cur.Contrast))
	}
	if cur.Exposure != nil && cur.Exposure.Mode != "" && upd.ExposureMode != nil {
		fmt.Fprintf(&inner, `<tt:Exposure><tt:Mode>%s</tt:Mode></tt:Exposure>`, xmlEscapeText(cur.Exposure.Mode))
	}
	if cur.Focus != nil && cur.Focus.AutoFocusMode != "" && upd.AutoFocusMode != nil {
		fmt.Fprintf(&inner, `<tt:Focus><tt:AutoFocusMode>%s</tt:AutoFocusMode></tt:Focus>`, xmlEscapeText(cur.Focus.AutoFocusMode))
	}
	if cur.IrCutFilter != "" {
		fmt.Fprintf(&inner, `<tt:IrCutFilter>%s</tt:IrCutFilter>`, xmlEscapeText(cur.IrCutFilter))
	}
	if cur.HasSharpness {
		fmt.Fprintf(&inner, `<tt:Sharpness>%s</tt:Sharpness>`, formatFloat(cur.Sharpness))
	}
	if cur.WideDynamicRange != nil && cur.WideDynamicRange.Mode != "" {
		inner.WriteString(`<tt:WideDynamicRange>`)
		fmt.Fprintf(&inner, `<tt:Mode>%s</tt:Mode>`, xmlEscapeText(cur.WideDynamicRange.Mode))
		if strings.EqualFold(cur.WideDynamicRange.Mode, "ON") || upd.WDRLevel != nil {
			fmt.Fprintf(&inner, `<tt:Level>%s</tt:Level>`, formatFloat(cur.WideDynamicRange.Level))
		}
		inner.WriteString(`</tt:WideDynamicRange>`)
	}
	if cur.WhiteBalance != nil && cur.WhiteBalance.Mode != "" {
		inner.WriteString(`<tt:WhiteBalance>`)
		fmt.Fprintf(&inner, `<tt:Mode>%s</tt:Mode>`, xmlEscapeText(cur.WhiteBalance.Mode))
		if strings.EqualFold(cur.WhiteBalance.Mode, "MANUAL") {
			fmt.Fprintf(&inner, `<tt:CrGain>%s</tt:CrGain><tt:CbGain>%s</tt:CbGain>`,
				formatFloat(cur.WhiteBalance.CrGain), formatFloat(cur.WhiteBalance.CbGain))
		}
		inner.WriteString(`</tt:WhiteBalance>`)
	}

	body := fmt.Sprintf(`<timg:SetImagingSettings><timg:VideoSourceToken>%s</timg:VideoSourceToken><timg:ImagingSettings>%s</timg:ImagingSettings><timg:ForcePersistence>true</timg:ForcePersistence></timg:SetImagingSettings>`,
		xmlEscapeText(cur.VideoSourceToken), inner.String())
	_, err = c.callService(ctx, NSImaging, body, true, true)
	return err
}

// GetImagingStatus queries Imaging.GetStatus for 0-based channel ch0.
func (c *Client) GetImagingStatus(ctx context.Context, ch0 int) (ImagingStatus, error) {
	vsTok, err := c.resolveVideoSourceToken(ctx, ch0)
	if err != nil {
		return ImagingStatus{}, err
	}
	body := fmt.Sprintf(`<timg:GetStatus><timg:VideoSourceToken>%s</timg:VideoSourceToken></timg:GetStatus>`,
		xmlEscapeText(vsTok))
	data, err := c.callService(ctx, NSImaging, body, true, false)
	if err != nil {
		return ImagingStatus{}, err
	}
	var env struct {
		Body struct {
			Resp struct {
				Status struct {
					FocusStatus20 struct {
						Position   float64 `xml:"Position"`
						MoveStatus string  `xml:"MoveStatus"`
						Error      string  `xml:"Error"`
					} `xml:"FocusStatus20"`
				} `xml:"Status"`
			} `xml:"GetStatusResponse"`
		} `xml:"Body"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return ImagingStatus{}, fmt.Errorf("onvif Imaging.GetStatus decode: %w", err)
	}
	fs := env.Body.Resp.Status.FocusStatus20
	return ImagingStatus{
		FocusPosition: fs.Position,
		MoveStatus:    strings.TrimSpace(fs.MoveStatus),
		Error:         strings.TrimSpace(fs.Error),
	}, nil
}

// --- ONVIF PTZ (tptz:*) ---

// PTZNode describes one hardware PTZ node from PTZ.GetNodes.
type PTZNode struct {
	Token                   string
	Name                    string
	MaximumNumberOfPresets  int
	HomeSupported           bool
	FixedHomePosition       bool
}

// PTZConfiguration describes one PTZ configuration from PTZ.GetConfigurations.
type PTZConfiguration struct {
	Token     string
	Name      string
	NodeToken string
}

// PTZStatus holds live position and movement status from PTZ.GetStatus.
type PTZStatus struct {
	Pan       float64
	Tilt      float64
	Zoom      float64
	PanTiltSt string // "IDLE" | "MOVING" | "UNKNOWN"
	ZoomSt    string // "IDLE" | "MOVING" | "UNKNOWN"
	UTCTime   string
}

// PTZPreset represents one saved PTZ preset from PTZ.GetPresets.
type PTZPreset struct {
	Token string
	Index int
	Name  string
	Pan   float64
	Tilt  float64
	Zoom  float64
}

func (c *Client) ensurePTZService(ctx context.Context) error {
	if !c.HasService(ctx, NSPTZ) {
		return fmt.Errorf("%w: PTZ service not advertised by device", ErrUnsupported)
	}
	return nil
}

// GetPTZNodes lists PTZ hardware nodes via PTZ.GetNodes.
func (c *Client) GetPTZNodes(ctx context.Context) ([]PTZNode, error) {
	if err := c.ensurePTZService(ctx); err != nil {
		return nil, err
	}
	data, err := c.callService(ctx, NSPTZ, `<tptz:GetNodes/>`, true, false)
	if err != nil {
		return nil, err
	}
	var env struct {
		Body struct {
			Resp struct {
				Nodes []struct {
					Token                  string `xml:"token,attr"`
					FixedHomePosition      bool   `xml:"FixedHomePosition,attr"`
					Name                   string `xml:"Name"`
					MaximumNumberOfPresets int    `xml:"MaximumNumberOfPresets"`
					HomeSupported          bool   `xml:"HomeSupported"`
				} `xml:"PTZNode"`
			} `xml:"GetNodesResponse"`
		} `xml:"Body"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("onvif PTZ.GetNodes decode: %w", err)
	}
	out := make([]PTZNode, 0, len(env.Body.Resp.Nodes))
	for _, n := range env.Body.Resp.Nodes {
		out = append(out, PTZNode{
			Token:                  strings.TrimSpace(n.Token),
			Name:                   strings.TrimSpace(n.Name),
			MaximumNumberOfPresets: n.MaximumNumberOfPresets,
			HomeSupported:          n.HomeSupported,
			FixedHomePosition:      n.FixedHomePosition,
		})
	}
	return out, nil
}

// GetPTZConfigurations lists PTZ configurations via PTZ.GetConfigurations.
func (c *Client) GetPTZConfigurations(ctx context.Context) ([]PTZConfiguration, error) {
	if err := c.ensurePTZService(ctx); err != nil {
		return nil, err
	}
	data, err := c.callService(ctx, NSPTZ, `<tptz:GetConfigurations/>`, true, false)
	if err != nil {
		return nil, err
	}
	var env struct {
		Body struct {
			Resp struct {
				Configs []struct {
					Token     string `xml:"token,attr"`
					Name      string `xml:"Name"`
					NodeToken string `xml:"NodeToken"`
				} `xml:"PTZConfiguration"`
			} `xml:"GetConfigurationsResponse"`
		} `xml:"Body"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("onvif PTZ.GetConfigurations decode: %w", err)
	}
	out := make([]PTZConfiguration, 0, len(env.Body.Resp.Configs))
	for _, cfg := range env.Body.Resp.Configs {
		out = append(out, PTZConfiguration{
			Token:     strings.TrimSpace(cfg.Token),
			Name:      strings.TrimSpace(cfg.Name),
			NodeToken: strings.TrimSpace(cfg.NodeToken),
		})
	}
	return out, nil
}

// IsPTZSupported accurately reports whether channel ch0 supports PTZ by
// checking GetServices(NSPTZ) AND either a bound PTZConfiguration on the
// channel's profile or advertised PTZ nodes/configurations. Avoids false
// positives on fixed cameras (e.g. HeroSpeed FW 20.1.33.1 omitting PTZ from
// GetServices while returning placeholder presets on unified /onvif).
func (c *Client) IsPTZSupported(ctx context.Context, ch0 int) bool {
	if !c.HasService(ctx, NSPTZ) {
		return false
	}
	if ch, err := c.ResolveChannel(ctx, ch0); err == nil && ch.PTZConfigToken != "" {
		return true
	}
	if nodes, err := c.GetPTZNodes(ctx); err == nil && len(nodes) > 0 {
		return true
	}
	if cfgs, err := c.GetPTZConfigurations(ctx); err == nil && len(cfgs) > 0 {
		return true
	}
	return false
}

func (c *Client) resolvePTZProfileToken(ctx context.Context, ch0 int) (string, error) {
	if err := c.ensurePTZService(ctx); err != nil {
		return "", err
	}
	_, slot, err := c.ResolveStream(ctx, ch0, 0)
	if err != nil {
		return "", err
	}
	if slot.ProfileToken == "" {
		return "", fmt.Errorf("%w: channel %d has no profile token for PTZ", ErrUnsupported, ch0)
	}
	return slot.ProfileToken, nil
}

// GetPTZStatus queries PTZ.GetStatus for 0-based channel ch0.
func (c *Client) GetPTZStatus(ctx context.Context, ch0 int) (PTZStatus, error) {
	profTok, err := c.resolvePTZProfileToken(ctx, ch0)
	if err != nil {
		return PTZStatus{}, err
	}
	body := fmt.Sprintf(`<tptz:GetStatus><tptz:ProfileToken>%s</tptz:ProfileToken></tptz:GetStatus>`,
		xmlEscapeText(profTok))
	data, err := c.callService(ctx, NSPTZ, body, true, false)
	if err != nil {
		return PTZStatus{}, err
	}
	var env struct {
		Body struct {
			Resp struct {
				Status struct {
					Position struct {
						PanTilt struct {
							X float64 `xml:"x,attr"`
							Y float64 `xml:"y,attr"`
						} `xml:"PanTilt"`
						Zoom struct {
							X float64 `xml:"x,attr"`
						} `xml:"Zoom"`
					} `xml:"Position"`
					MoveStatus struct {
						PanTilt string `xml:"PanTilt"`
						Zoom    string `xml:"Zoom"`
					} `xml:"MoveStatus"`
					UtcTime string `xml:"UtcTime"`
				} `xml:"PTZStatus"`
			} `xml:"GetStatusResponse"`
		} `xml:"Body"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return PTZStatus{}, fmt.Errorf("onvif PTZ.GetStatus decode: %w", err)
	}
	p := env.Body.Resp.Status
	return PTZStatus{
		Pan:       p.Position.PanTilt.X,
		Tilt:      p.Position.PanTilt.Y,
		Zoom:      p.Position.Zoom.X,
		PanTiltSt: strings.TrimSpace(p.MoveStatus.PanTilt),
		ZoomSt:    strings.TrimSpace(p.MoveStatus.Zoom),
		UTCTime:   strings.TrimSpace(p.UtcTime),
	}, nil
}

// PTZContinuousMove issues PTZ.ContinuousMove with pan/tilt/zoom velocities in [-1, 1].
func (c *Client) PTZContinuousMove(ctx context.Context, ch0 int, pan, tilt, zoom float64) error {
	pan = clampFloat(pan, -1, 1)
	tilt = clampFloat(tilt, -1, 1)
	zoom = clampFloat(zoom, -1, 1)
	if pan == 0 && tilt == 0 && zoom == 0 {
		return c.PTZStop(ctx, ch0)
	}
	profTok, err := c.resolvePTZProfileToken(ctx, ch0)
	if err != nil {
		return err
	}
	var vel strings.Builder
	if pan != 0 || tilt != 0 {
		fmt.Fprintf(&vel, `<tt:PanTilt x="%s" y="%s"/>`, formatFloat(pan), formatFloat(tilt))
	}
	if zoom != 0 {
		fmt.Fprintf(&vel, `<tt:Zoom x="%s"/>`, formatFloat(zoom))
	}
	body := fmt.Sprintf(`<tptz:ContinuousMove><tptz:ProfileToken>%s</tptz:ProfileToken><tptz:Velocity>%s</tptz:Velocity></tptz:ContinuousMove>`,
		xmlEscapeText(profTok), vel.String())
	_, err = c.callService(ctx, NSPTZ, body, true, true)
	return err
}

// PTZStop halts pan/tilt and zoom motion via PTZ.Stop.
func (c *Client) PTZStop(ctx context.Context, ch0 int) error {
	profTok, err := c.resolvePTZProfileToken(ctx, ch0)
	if err != nil {
		return err
	}
	body := fmt.Sprintf(`<tptz:Stop><tptz:ProfileToken>%s</tptz:ProfileToken><tptz:PanTilt>true</tptz:PanTilt><tptz:Zoom>true</tptz:Zoom></tptz:Stop>`,
		xmlEscapeText(profTok))
	_, err = c.callService(ctx, NSPTZ, body, true, true)
	return err
}

// IsPlaceholderPreset reports whether an ONVIF preset entry is an unused
// firmware placeholder (e.g. HeroSpeed's 128 unused slots named "Nousd0".."Nousd127"
// with PanTilt x=-1, y=-1).
func IsPlaceholderPreset(name string, pan, tilt float64) bool {
	low := strings.ToLower(strings.TrimSpace(name))
	if strings.HasPrefix(low, "nousd") || strings.HasPrefix(low, "no_used") || strings.HasPrefix(low, "notused") {
		return true
	}
	if pan == -1 && tilt == -1 && (low == "" || strings.HasPrefix(low, "unused") || strings.Contains(low, "nousd")) {
		return true
	}
	return false
}

// GetPTZPresets lists active saved PTZ presets via PTZ.GetPresets,
// automatically filtering out unused firmware placeholders (e.g. HeroSpeed Nousd*).
func (c *Client) GetPTZPresets(ctx context.Context, ch0 int) ([]PTZPreset, error) {
	profTok, err := c.resolvePTZProfileToken(ctx, ch0)
	if err != nil {
		return nil, err
	}
	body := fmt.Sprintf(`<tptz:GetPresets><tptz:ProfileToken>%s</tptz:ProfileToken></tptz:GetPresets>`,
		xmlEscapeText(profTok))
	data, err := c.callService(ctx, NSPTZ, body, true, false)
	if err != nil {
		return nil, err
	}
	var env struct {
		Body struct {
			Resp struct {
				Presets []struct {
					Token string `xml:"token,attr"`
					Name  string `xml:"Name"`
					Pos   struct {
						PanTilt struct {
							X float64 `xml:"x,attr"`
							Y float64 `xml:"y,attr"`
						} `xml:"PanTilt"`
						Zoom struct {
							X float64 `xml:"x,attr"`
						} `xml:"Zoom"`
					} `xml:"PTZPosition"`
				} `xml:"Preset"`
			} `xml:"GetPresetsResponse"`
		} `xml:"Body"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("onvif PTZ.GetPresets decode: %w", err)
	}
	out := make([]PTZPreset, 0, len(env.Body.Resp.Presets))
	for _, p := range env.Body.Resp.Presets {
		name := strings.TrimSpace(p.Name)
		if IsPlaceholderPreset(name, p.Pos.PanTilt.X, p.Pos.PanTilt.Y) {
			continue
		}
		tok := strings.TrimSpace(p.Token)
		idx := 0
		if n, perr := strconv.Atoi(tok); perr == nil && n > 0 {
			idx = n
		} else if n, ok := extractTrailingOrFirstNum(tok); ok && n > 0 {
			idx = n
		}
		out = append(out, PTZPreset{
			Token: tok,
			Index: idx,
			Name:  name,
			Pan:   p.Pos.PanTilt.X,
			Tilt:  p.Pos.PanTilt.Y,
			Zoom:  p.Pos.Zoom.X,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Index != out[j].Index {
			return out[i].Index < out[j].Index
		}
		return out[i].Token < out[j].Token
	})
	return out, nil
}

// GotoPTZPreset moves channel ch0 to preset token via PTZ.GotoPreset.
func (c *Client) GotoPTZPreset(ctx context.Context, ch0 int, token string) error {
	token = strings.TrimSpace(token)
	if token == "" {
		return fmt.Errorf("%w: GotoPreset requires non-empty preset token", ErrInvalidParam)
	}
	profTok, err := c.resolvePTZProfileToken(ctx, ch0)
	if err != nil {
		return err
	}
	body := fmt.Sprintf(`<tptz:GotoPreset><tptz:ProfileToken>%s</tptz:ProfileToken><tptz:PresetToken>%s</tptz:PresetToken></tptz:GotoPreset>`,
		xmlEscapeText(profTok), xmlEscapeText(token))
	_, err = c.callService(ctx, NSPTZ, body, true, true)
	return err
}

// SetPTZPreset creates or updates a PTZ preset and returns its assigned token.
func (c *Client) SetPTZPreset(ctx context.Context, ch0 int, token, name string) (string, error) {
	profTok, err := c.resolvePTZProfileToken(ctx, ch0)
	if err != nil {
		return "", err
	}
	token = strings.TrimSpace(token)
	name = strings.TrimSpace(name)
	var b strings.Builder
	fmt.Fprintf(&b, `<tptz:SetPreset><tptz:ProfileToken>%s</tptz:ProfileToken>`, xmlEscapeText(profTok))
	if name != "" {
		fmt.Fprintf(&b, `<tptz:PresetName>%s</tptz:PresetName>`, xmlEscapeText(name))
	}
	if token != "" {
		fmt.Fprintf(&b, `<tptz:PresetToken>%s</tptz:PresetToken>`, xmlEscapeText(token))
	}
	b.WriteString(`</tptz:SetPreset>`)
	data, err := c.callService(ctx, NSPTZ, b.String(), true, true)
	if err != nil {
		return "", err
	}
	var env struct {
		Body struct {
			Resp struct {
				PresetToken string `xml:"PresetToken"`
			} `xml:"SetPresetResponse"`
		} `xml:"Body"`
	}
	if xml.Unmarshal(data, &env) == nil && strings.TrimSpace(env.Body.Resp.PresetToken) != "" {
		return strings.TrimSpace(env.Body.Resp.PresetToken), nil
	}
	return token, nil
}

// RemovePTZPreset deletes a saved PTZ preset via PTZ.RemovePreset.
func (c *Client) RemovePTZPreset(ctx context.Context, ch0 int, token string) error {
	token = strings.TrimSpace(token)
	if token == "" {
		return fmt.Errorf("%w: RemovePreset requires non-empty preset token", ErrInvalidParam)
	}
	profTok, err := c.resolvePTZProfileToken(ctx, ch0)
	if err != nil {
		return err
	}
	body := fmt.Sprintf(`<tptz:RemovePreset><tptz:ProfileToken>%s</tptz:ProfileToken><tptz:PresetToken>%s</tptz:PresetToken></tptz:RemovePreset>`,
		xmlEscapeText(profTok), xmlEscapeText(token))
	_, err = c.callService(ctx, NSPTZ, body, true, true)
	return err
}
