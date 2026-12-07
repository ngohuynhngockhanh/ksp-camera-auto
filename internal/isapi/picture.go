package isapi

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
)

// ImageConfig holds parsed picture/color/ISP parameters from Hikvision ISAPI
// /ISAPI/Image/channels/{ch} (and its sub-resources). Each Has* flag indicates
// whether the device's XML document exposed that section so callers only
// advertise supported controls.
type ImageConfig struct {
	HasColor   bool
	Brightness int // 0..100
	Contrast   int // 0..100
	Saturation int // 0..100
	HasHue     bool
	Hue        int // 0..100

	HasSharpness bool
	Sharpness    int // 0..100

	HasWDR   bool
	WDRMode  string // "close", "open", "auto"
	WDRLevel int    // 0..100

	HasIrcutFilter       bool
	IrcutFilterType      string // "day", "night", "auto", "schedule"
	HasFilterLevel       bool
	NightToDayLevel      int // 0..7
	HasFilterTime        bool
	NightToDayFilterTime int // seconds

	HasImageFlip bool
	FlipEnabled  bool
	FlipStyle    string // "LEFTRIGHT", "UPDOWN", "CENTER", "CLOSE"

	HasPowerLine  bool
	PowerLineFreq string // "50hz", "60hz"

	HasWhiteBalance   bool
	WhiteBalanceStyle string // "auto", "auto1", "auto2", "locked", "outdoor", "indoor", "fluorescent", "sodium", "incandescent", "warm", "natural", "manual"

	HasBLC      bool
	BLCMode     string // "OFF", "UP", "DOWN", "LEFT", "RIGHT", "CENTER", "CUSTOM"
	HasBLCLevel bool
	BLCLevel    int // 0..15

	HasHLC     bool
	HLCEnabled bool

	HasSmartIR     bool
	SmartIREnabled bool

	HasNoiseReduce   bool
	NoiseReduceMode  string // "close", "general", "advanced"
	NoiseReduceLevel int    // 0..100

	HasExposure  bool
	ExposureType string // "auto", "manual"

	HasGain   bool
	GainLevel int // 0..100
}

// ImageUpdate describes a partial read-modify-write update against
// /ISAPI/Image/channels/{ch} (or its individual sub-resources). Nil pointers
// leave the corresponding device settings untouched.
type ImageUpdate struct {
	Brightness           *int
	Contrast             *int
	Saturation           *int
	Hue                  *int
	Sharpness            *int
	WDRMode              *string // "close", "open", "auto"
	WDRLevel             *int
	IrcutFilterType      *string // "day", "night", "auto"
	NightToDayLevel      *int
	NightToDayFilterTime *int
	FlipEnabled          *bool
	FlipStyle            *string // "LEFTRIGHT", "UPDOWN", "CENTER", "CLOSE"
	PowerLineFreq        *string // "50hz", "60hz"
	WhiteBalanceStyle    *string
	BLCMode              *string
	BLCLevel             *int
	HLCEnabled           *bool
	SmartIREnabled       *bool
	NoiseReduceMode      *string // "close", "general", "advanced"
	NoiseReduceLevel     *int
	ExposureType         *string // "auto", "manual"
	GainLevel            *int
}

func (u ImageUpdate) isEmpty() bool {
	return !u.hasColor() && !u.hasSharpness() && !u.hasWDR() && !u.hasIrcutFilter() &&
		!u.hasImageFlip() && !u.hasPowerLine() && !u.hasWhiteBalance() && !u.hasBLC() &&
		!u.hasHLC() && !u.hasNoiseReduce() && !u.hasExposure() && !u.hasGain()
}

func (u ImageUpdate) hasColor() bool {
	return u.Brightness != nil || u.Contrast != nil || u.Saturation != nil || u.Hue != nil
}
func (u ImageUpdate) hasSharpness() bool { return u.Sharpness != nil }
func (u ImageUpdate) hasWDR() bool       { return u.WDRMode != nil || u.WDRLevel != nil }
func (u ImageUpdate) hasIrcutFilter() bool {
	return u.IrcutFilterType != nil || u.NightToDayLevel != nil || u.NightToDayFilterTime != nil
}
func (u ImageUpdate) hasImageFlip() bool    { return u.FlipEnabled != nil || u.FlipStyle != nil }
func (u ImageUpdate) hasPowerLine() bool    { return u.PowerLineFreq != nil }
func (u ImageUpdate) hasWhiteBalance() bool { return u.WhiteBalanceStyle != nil }
func (u ImageUpdate) hasBLC() bool          { return u.BLCMode != nil || u.BLCLevel != nil }
func (u ImageUpdate) hasHLC() bool          { return u.HLCEnabled != nil }
func (u ImageUpdate) hasNoiseReduce() bool {
	return u.NoiseReduceMode != nil || u.NoiseReduceLevel != nil
}
func (u ImageUpdate) hasExposure() bool { return u.ExposureType != nil || u.SmartIREnabled != nil }
func (u ImageUpdate) hasGain() bool     { return u.GainLevel != nil }

func imageChannelPath(ch int) string {
	return fmt.Sprintf("/ISAPI/Image/channels/%d", ch)
}

func imageSubPath(ch int, sub string) string {
	return fmt.Sprintf("/ISAPI/Image/channels/%d/%s", ch, sub)
}

// GetImageChannel fetches /ISAPI/Image/channels/{ch}. If the monolithic image
// resource is rejected, it falls back to reading /color plus individual
// sub-resources (/sharpness, /WDR, /IrcutFilter, /imageFlip, /powerLineFrequency,
// /whiteBalance, /BLC, /HLC, /noiseReduce, /exposure, /gain).
func (c *Client) GetImageChannel(ctx context.Context, ch int) (*ImageConfig, error) {
	if ch <= 0 {
		return nil, fmt.Errorf("isapi: invalid image channel %d", ch)
	}
	raw, err := c.do(ctx, http.MethodGet, imageChannelPath(ch), nil)
	if err == nil {
		cfg := parseImageChannelXML(raw)
		return cfg, nil
	}
	if ctx != nil && ctx.Err() != nil {
		return nil, err
	}

	// Fallback: firmware that exposes only individual sub-resources.
	colorRaw, cerr := c.do(ctx, http.MethodGet, imageSubPath(ch, "color"), nil)
	if cerr != nil {
		return nil, err
	}
	cfg := &ImageConfig{}
	parseImageColorBlock(colorRaw, cfg)

	subParsers := []struct {
		sub   string
		parse func([]byte, *ImageConfig)
	}{
		{"sharpness", parseImageSharpnessBlock},
		{"WDR", parseImageWDRBlock},
		{"IrcutFilter", parseImageIrcutBlock},
		{"imageFlip", parseImageFlipBlock},
		{"powerLineFrequency", parseImagePowerLineBlock},
		{"whiteBalance", parseImageWhiteBalanceBlock},
		{"BLC", parseImageBLCBlock},
		{"HLC", parseImageHLCBlock},
		{"noiseReduce", parseImageNoiseReduceBlock},
		{"exposure", parseImageExposureBlock},
		{"gain", parseImageGainBlock},
	}
	for _, sp := range subParsers {
		if ctx != nil && ctx.Err() != nil {
			break
		}
		if b, serr := c.do(ctx, http.MethodGet, imageSubPath(ch, sp.sub), nil); serr == nil {
			sp.parse(b, cfg)
		}
	}
	return cfg, nil
}

// UpdateImageChannel applies upd via lossless raw-XML read-modify-write.
// It tries monolithic GET+PUT /ISAPI/Image/channels/{ch} first (fast and atomic
// when supported), and falls back cleanly to per-sub-resource GET+PUT
// (/color, /sharpness, /WDR, /IrcutFilter, /imageFlip, /powerLineFrequency,
// /whiteBalance, /BLC, /HLC, /noiseReduce, /exposure, /gain) whenever the
// monolithic resource is missing, rejects PUT, or omits a requested block.
func (c *Client) UpdateImageChannel(ctx context.Context, ch int, upd ImageUpdate) error {
	if ch <= 0 {
		return fmt.Errorf("isapi: invalid image channel %d", ch)
	}
	if upd.isEmpty() {
		return nil
	}

	path := imageChannelPath(ch)
	raw, getErr := c.do(ctx, http.MethodGet, path, nil)
	if getErr == nil {
		mutated, appliedCount, missingSubs := applyImageUpdateToDoc(raw, upd)
		if appliedCount > 0 {
			resp, putErr := c.do(ctx, http.MethodPut, path, mutated)
			if putErr == nil {
				if err := checkResponseStatus(resp); err == nil {
					// Monolithic PUT succeeded; apply any blocks not present in the
					// monolithic document via their standalone sub-resources.
					if len(missingSubs) == 0 {
						return nil
					}
					return c.updateImageSubResources(ctx, ch, upd, missingSubs)
				}
			}
		}
	}
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}

	// Fallback: update each modified group via its dedicated sub-resource.
	subs := requestedImageSubResources(upd)
	if err := c.updateImageSubResources(ctx, ch, upd, subs); err != nil {
		if getErr != nil {
			return fmt.Errorf("%w (sub-resource fallback: %v)", getErr, err)
		}
		return err
	}
	return nil
}

func requestedImageSubResources(upd ImageUpdate) []string {
	var subs []string
	if upd.hasColor() {
		subs = append(subs, "color")
	}
	if upd.hasSharpness() {
		subs = append(subs, "sharpness")
	}
	if upd.hasWDR() {
		subs = append(subs, "WDR")
	}
	if upd.hasIrcutFilter() {
		subs = append(subs, "IrcutFilter")
	}
	if upd.hasImageFlip() {
		subs = append(subs, "imageFlip")
	}
	if upd.hasPowerLine() {
		subs = append(subs, "powerLineFrequency")
	}
	if upd.hasWhiteBalance() {
		subs = append(subs, "whiteBalance")
	}
	if upd.hasBLC() {
		subs = append(subs, "BLC")
	}
	if upd.hasHLC() {
		subs = append(subs, "HLC")
	}
	if upd.hasNoiseReduce() {
		subs = append(subs, "noiseReduce")
	}
	if upd.hasExposure() {
		subs = append(subs, "exposure")
	}
	if upd.hasGain() {
		subs = append(subs, "gain")
	}
	return subs
}

func (c *Client) updateImageSubResources(ctx context.Context, ch int, upd ImageUpdate, subs []string) error {
	var firstErr error
	appliedAny := false
	for _, sub := range subs {
		if ctx != nil && ctx.Err() != nil {
			return ctx.Err()
		}
		subPath := imageSubPath(ch, sub)
		raw, err := c.do(ctx, http.MethodGet, subPath, nil)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		mutated, ok := mutateImageSubDoc(sub, raw, upd)
		if !ok {
			continue
		}
		resp, err := c.do(ctx, http.MethodPut, subPath, mutated)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if err := checkResponseStatus(resp); err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("isapi: PUT %s: %w", subPath, err)
			}
			continue
		}
		appliedAny = true
	}
	if firstErr != nil && !appliedAny {
		return firstErr
	}
	return firstErr
}

// --- XML parsing helpers (attribute-aware) ---

func isXMLTagDelim(c byte) bool {
	return c == '>' || c == ' ' || c == '\t' || c == '\r' || c == '\n' || c == '/'
}

// findXMLBlockRange locates the first <block ...>...</block> in doc and returns
// the inclusive start offset of '<' and exclusive end offset after '</block>'.
func findXMLBlockRange(doc []byte, block string) (start, end int, ok bool) {
	prefix := []byte("<" + block)
	closeTag := []byte("</" + block + ">")
	search := 0
	for search < len(doc) {
		rel := bytes.Index(doc[search:], prefix)
		if rel < 0 {
			return 0, 0, false
		}
		i := search + rel
		afterName := i + len(prefix)
		if afterName >= len(doc) || !isXMLTagDelim(doc[afterName]) {
			search = i + 1
			continue
		}
		gtRel := bytes.IndexByte(doc[afterName:], '>')
		if gtRel < 0 {
			return 0, 0, false
		}
		gt := afterName + gtRel
		if gt > i && doc[gt-1] == '/' {
			// Self-closing <block/>: skip
			search = gt + 1
			continue
		}
		cRel := bytes.Index(doc[gt+1:], closeTag)
		if cRel < 0 {
			return 0, 0, false
		}
		return i, gt + 1 + cRel + len(closeTag), true
	}
	return 0, 0, false
}

// extractXMLTagFlex returns the trimmed text content of the first matching
// <tag ...>...</tag> element in doc.
func extractXMLTagFlex(doc []byte, tags ...string) (string, bool) {
	for _, tag := range tags {
		prefix := []byte("<" + tag)
		closeTag := []byte("</" + tag + ">")
		search := 0
		for search < len(doc) {
			rel := bytes.Index(doc[search:], prefix)
			if rel < 0 {
				break
			}
			i := search + rel
			afterName := i + len(prefix)
			if afterName >= len(doc) || !isXMLTagDelim(doc[afterName]) {
				search = i + 1
				continue
			}
			gtRel := bytes.IndexByte(doc[afterName:], '>')
			if gtRel < 0 {
				break
			}
			gt := afterName + gtRel
			if gt > i && doc[gt-1] == '/' {
				search = gt + 1
				continue
			}
			cRel := bytes.Index(doc[gt+1:], closeTag)
			if cRel < 0 {
				break
			}
			return strings.TrimSpace(string(doc[gt+1 : gt+1+cRel])), true
		}
	}
	return "", false
}

func extractXMLIntFlex(doc []byte, tags ...string) (int, bool) {
	s, ok := extractXMLTagFlex(doc, tags...)
	if !ok || s == "" {
		return 0, false
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0, false
	}
	return n, true
}

func extractXMLBoolFlex(doc []byte, tags ...string) (bool, bool) {
	s, ok := extractXMLTagFlex(doc, tags...)
	if !ok {
		return false, false
	}
	switch strings.ToLower(s) {
	case "true", "1", "yes", "on":
		return true, true
	case "false", "0", "no", "off":
		return false, true
	default:
		return false, false
	}
}

// replaceXMLTagFlex replaces the content of the first matching <tag ...>...</tag>
// element in doc, preserving any attributes on the opening tag verbatim.
func replaceXMLTagFlex(doc []byte, value string, tags ...string) ([]byte, bool) {
	for _, tag := range tags {
		prefix := []byte("<" + tag)
		closeTag := []byte("</" + tag + ">")
		search := 0
		for search < len(doc) {
			rel := bytes.Index(doc[search:], prefix)
			if rel < 0 {
				break
			}
			i := search + rel
			afterName := i + len(prefix)
			if afterName >= len(doc) || !isXMLTagDelim(doc[afterName]) {
				search = i + 1
				continue
			}
			gtRel := bytes.IndexByte(doc[afterName:], '>')
			if gtRel < 0 {
				break
			}
			gt := afterName + gtRel
			if gt > i && doc[gt-1] == '/' {
				search = gt + 1
				continue
			}
			cRel := bytes.Index(doc[gt+1:], closeTag)
			if cRel < 0 {
				break
			}
			valStart := gt + 1
			valEnd := valStart + cRel
			out := make([]byte, 0, len(doc)-(valEnd-valStart)+len(value))
			out = append(out, doc[:valStart]...)
			out = append(out, value...)
			out = append(out, doc[valEnd:]...)
			return out, true
		}
	}
	return doc, false
}

// insertXMLTagBeforeClose inserts <tag>value</tag> immediately before </block>.
func insertXMLTagBeforeClose(doc []byte, block, tag, value string) ([]byte, bool) {
	closeTag := []byte("</" + block + ">")
	idx := bytes.LastIndex(doc, closeTag)
	if idx < 0 {
		return doc, false
	}
	ins := fmt.Sprintf("<%s>%s</%s>", tag, value, tag)
	out := make([]byte, 0, len(doc)+len(ins))
	out = append(out, doc[:idx]...)
	out = append(out, ins...)
	out = append(out, doc[idx:]...)
	return out, true
}

// --- ImageChannel XML parsers ---

func parseImageChannelXML(raw []byte) *ImageConfig {
	cfg := &ImageConfig{}
	if s, e, ok := findXMLBlockRange(raw, "Color"); ok {
		parseImageColorBlock(raw[s:e], cfg)
	}
	if s, e, ok := findXMLBlockRange(raw, "Sharpness"); ok {
		parseImageSharpnessBlock(raw[s:e], cfg)
	}
	if s, e, ok := findXMLBlockRange(raw, "WDR"); ok {
		parseImageWDRBlock(raw[s:e], cfg)
	}
	if s, e, ok := findXMLBlockRange(raw, "IrcutFilter"); ok {
		parseImageIrcutBlock(raw[s:e], cfg)
	}
	if s, e, ok := findXMLBlockRange(raw, "ImageFlip"); ok {
		parseImageFlipBlock(raw[s:e], cfg)
	}
	if s, e, ok := findXMLBlockRange(raw, "PowerLineFrequency"); ok {
		parseImagePowerLineBlock(raw[s:e], cfg)
	}
	if s, e, ok := findXMLBlockRange(raw, "WhiteBalance"); ok {
		parseImageWhiteBalanceBlock(raw[s:e], cfg)
	}
	if s, e, ok := findXMLBlockRange(raw, "BLC"); ok {
		parseImageBLCBlock(raw[s:e], cfg)
	}
	if s, e, ok := findXMLBlockRange(raw, "HLC"); ok {
		parseImageHLCBlock(raw[s:e], cfg)
	}
	if s, e, ok := findXMLBlockRange(raw, "NoiseReduce"); ok {
		parseImageNoiseReduceBlock(raw[s:e], cfg)
	}
	if s, e, ok := findXMLBlockRange(raw, "Exposure"); ok {
		parseImageExposureBlock(raw[s:e], cfg)
	}
	if !cfg.HasSmartIR {
		if s, e, ok := findXMLBlockRange(raw, "OverexposeSuppress"); ok {
			if b, ok := extractXMLBoolFlex(raw[s:e], "enabled"); ok {
				cfg.HasSmartIR = true
				cfg.SmartIREnabled = b
			}
		} else if s, e, ok := findXMLBlockRange(raw, "SmartIR"); ok {
			if b, ok := extractXMLBoolFlex(raw[s:e], "enabled"); ok {
				cfg.HasSmartIR = true
				cfg.SmartIREnabled = b
			}
		}
	}
	if s, e, ok := findXMLBlockRange(raw, "Gain"); ok {
		parseImageGainBlock(raw[s:e], cfg)
	}
	return cfg
}

func parseImageColorBlock(blk []byte, cfg *ImageConfig) {
	if v, ok := extractXMLIntFlex(blk, "brightnessLevel", "BrightnessLevel"); ok {
		cfg.HasColor = true
		cfg.Brightness = v
	}
	if v, ok := extractXMLIntFlex(blk, "contrastLevel", "ContrastLevel"); ok {
		cfg.HasColor = true
		cfg.Contrast = v
	}
	if v, ok := extractXMLIntFlex(blk, "saturationLevel", "SaturationLevel"); ok {
		cfg.HasColor = true
		cfg.Saturation = v
	}
	if v, ok := extractXMLIntFlex(blk, "hueLevel", "HueLevel"); ok {
		cfg.HasColor = true
		cfg.HasHue = true
		cfg.Hue = v
	}
}

func parseImageSharpnessBlock(blk []byte, cfg *ImageConfig) {
	if v, ok := extractXMLIntFlex(blk, "SharpnessLevel", "sharpnessLevel"); ok {
		cfg.HasSharpness = true
		cfg.Sharpness = v
	}
}

func parseImageWDRBlock(blk []byte, cfg *ImageConfig) {
	if m, ok := extractXMLTagFlex(blk, "mode", "Mode"); ok {
		cfg.HasWDR = true
		cfg.WDRMode = strings.ToLower(m)
	} else if b, ok := extractXMLBoolFlex(blk, "WDREnabled", "enabled"); ok {
		cfg.HasWDR = true
		if b {
			cfg.WDRMode = "open"
		} else {
			cfg.WDRMode = "close"
		}
	}
	if v, ok := extractXMLIntFlex(blk, "WDRLevel", "wdrLevel", "WDRContrastLevel"); ok {
		cfg.HasWDR = true
		cfg.WDRLevel = v
	}
}

func parseImageIrcutBlock(blk []byte, cfg *ImageConfig) {
	if t, ok := extractXMLTagFlex(blk, "IrcutFilterType", "ircutFilterType"); ok {
		cfg.HasIrcutFilter = true
		cfg.IrcutFilterType = strings.ToLower(t)
	}
	if v, ok := extractXMLIntFlex(blk, "nightToDayFilterLevel"); ok {
		cfg.HasIrcutFilter = true
		cfg.HasFilterLevel = true
		cfg.NightToDayLevel = v
	}
	if v, ok := extractXMLIntFlex(blk, "nightToDayFilterTime"); ok {
		cfg.HasIrcutFilter = true
		cfg.HasFilterTime = true
		cfg.NightToDayFilterTime = v
	}
}

func parseImageFlipBlock(blk []byte, cfg *ImageConfig) {
	if b, ok := extractXMLBoolFlex(blk, "enabled"); ok {
		cfg.HasImageFlip = true
		cfg.FlipEnabled = b
	}
	if st, ok := extractXMLTagFlex(blk, "ImageFlipStyle", "imageFlipStyle"); ok {
		cfg.HasImageFlip = true
		cfg.FlipStyle = strings.ToUpper(st)
	}
}

func parseImagePowerLineBlock(blk []byte, cfg *ImageConfig) {
	if f, ok := extractXMLTagFlex(blk, "powerLineFrequencyMode", "PowerLineFrequencyMode"); ok {
		cfg.HasPowerLine = true
		cfg.PowerLineFreq = strings.ToLower(f)
	}
}

func parseImageWhiteBalanceBlock(blk []byte, cfg *ImageConfig) {
	if st, ok := extractXMLTagFlex(blk, "WhiteBalanceStyle", "whiteBalanceStyle"); ok {
		cfg.HasWhiteBalance = true
		cfg.WhiteBalanceStyle = strings.ToLower(st)
	}
}

func parseImageBLCBlock(blk []byte, cfg *ImageConfig) {
	en, hasEn := extractXMLBoolFlex(blk, "enabled")
	mode, hasMode := extractXMLTagFlex(blk, "BLCMode", "blcMode")
	if hasEn || hasMode {
		cfg.HasBLC = true
		if hasEn && !en {
			cfg.BLCMode = "OFF"
		} else if hasMode {
			cfg.BLCMode = strings.ToUpper(mode)
		} else if en {
			cfg.BLCMode = "CENTER"
		}
	}
	if v, ok := extractXMLIntFlex(blk, "BLCLevel", "blcLevel"); ok {
		cfg.HasBLC = true
		cfg.HasBLCLevel = true
		cfg.BLCLevel = v
	}
}

func parseImageHLCBlock(blk []byte, cfg *ImageConfig) {
	if b, ok := extractXMLBoolFlex(blk, "enabled"); ok {
		cfg.HasHLC = true
		cfg.HLCEnabled = b
	}
}

func parseImageNoiseReduceBlock(blk []byte, cfg *ImageConfig) {
	if m, ok := extractXMLTagFlex(blk, "mode", "Mode"); ok {
		cfg.HasNoiseReduce = true
		cfg.NoiseReduceMode = strings.ToLower(m)
	}
	if v, ok := extractXMLIntFlex(blk, "generalLevel", "GeneralLevel", "FrameNoiseReduce"); ok {
		cfg.HasNoiseReduce = true
		cfg.NoiseReduceLevel = v
	}
}

func parseImageExposureBlock(blk []byte, cfg *ImageConfig) {
	if t, ok := extractXMLTagFlex(blk, "ExposureType", "exposureType"); ok {
		cfg.HasExposure = true
		cfg.ExposureType = strings.ToLower(t)
	}
	if s, e, ok := findXMLBlockRange(blk, "OverexposeSuppress"); ok {
		if b, ok := extractXMLBoolFlex(blk[s:e], "enabled"); ok {
			cfg.HasSmartIR = true
			cfg.SmartIREnabled = b
		}
	}
}

func parseImageGainBlock(blk []byte, cfg *ImageConfig) {
	if v, ok := extractXMLIntFlex(blk, "GainLevel", "gainLevel"); ok {
		cfg.HasGain = true
		cfg.GainLevel = v
	}
}

// --- Lossless raw-XML mutators ---

func mutateBlockInDoc(doc []byte, block string, fn func([]byte) ([]byte, bool)) ([]byte, bool) {
	s, e, ok := findXMLBlockRange(doc, block)
	if !ok {
		return doc, false
	}
	seg, changed := fn(doc[s:e])
	if !changed {
		return doc, false
	}
	out := make([]byte, 0, len(doc)-(e-s)+len(seg))
	out = append(out, doc[:s]...)
	out = append(out, seg...)
	out = append(out, doc[e:]...)
	return out, true
}

func applyImageUpdateToDoc(raw []byte, upd ImageUpdate) (mutated []byte, appliedCount int, missingSubs []string) {
	mutated = raw
	tryBlock := func(sub, block string, wanted bool, fn func([]byte) ([]byte, bool)) {
		if !wanted {
			return
		}
		next, ok := mutateBlockInDoc(mutated, block, fn)
		if ok {
			mutated = next
			appliedCount++
		} else {
			missingSubs = append(missingSubs, sub)
		}
	}
	tryBlock("color", "Color", upd.hasColor(), func(b []byte) ([]byte, bool) { return mutateImageColorXML(b, upd) })
	tryBlock("sharpness", "Sharpness", upd.hasSharpness(), func(b []byte) ([]byte, bool) { return mutateImageSharpnessXML(b, upd) })
	tryBlock("WDR", "WDR", upd.hasWDR(), func(b []byte) ([]byte, bool) { return mutateImageWDRXML(b, upd) })
	tryBlock("IrcutFilter", "IrcutFilter", upd.hasIrcutFilter(), func(b []byte) ([]byte, bool) { return mutateImageIrcutXML(b, upd) })
	tryBlock("imageFlip", "ImageFlip", upd.hasImageFlip(), func(b []byte) ([]byte, bool) { return mutateImageFlipXML(b, upd) })
	tryBlock("powerLineFrequency", "PowerLineFrequency", upd.hasPowerLine(), func(b []byte) ([]byte, bool) { return mutateImagePowerLineXML(b, upd) })
	tryBlock("whiteBalance", "WhiteBalance", upd.hasWhiteBalance(), func(b []byte) ([]byte, bool) { return mutateImageWhiteBalanceXML(b, upd) })
	tryBlock("BLC", "BLC", upd.hasBLC(), func(b []byte) ([]byte, bool) { return mutateImageBLCXML(b, upd) })
	tryBlock("HLC", "HLC", upd.hasHLC(), func(b []byte) ([]byte, bool) { return mutateImageHLCXML(b, upd) })
	tryBlock("noiseReduce", "NoiseReduce", upd.hasNoiseReduce(), func(b []byte) ([]byte, bool) { return mutateImageNoiseReduceXML(b, upd) })
	if upd.hasExposure() {
		expApplied := false
		if next, ok := mutateBlockInDoc(mutated, "Exposure", func(b []byte) ([]byte, bool) { return mutateImageExposureXML(b, upd) }); ok {
			mutated = next
			expApplied = true
		}
		if upd.SmartIREnabled != nil {
			// Also check top-level <OverexposeSuppress> / <SmartIR> if not nested under <Exposure>.
			if next, ok := mutateBlockInDoc(mutated, "OverexposeSuppress", func(b []byte) ([]byte, bool) {
				return replaceXMLTagFlex(b, boolStr(*upd.SmartIREnabled), "enabled")
			}); ok {
				mutated = next
				expApplied = true
			} else if next, ok := mutateBlockInDoc(mutated, "SmartIR", func(b []byte) ([]byte, bool) {
				return replaceXMLTagFlex(b, boolStr(*upd.SmartIREnabled), "enabled")
			}); ok {
				mutated = next
				expApplied = true
			}
		}
		if expApplied {
			appliedCount++
		} else {
			missingSubs = append(missingSubs, "exposure")
		}
	}
	tryBlock("gain", "Gain", upd.hasGain(), func(b []byte) ([]byte, bool) { return mutateImageGainXML(b, upd) })
	return mutated, appliedCount, missingSubs
}

func mutateImageSubDoc(sub string, raw []byte, upd ImageUpdate) ([]byte, bool) {
	switch sub {
	case "color":
		return mutateImageColorXML(raw, upd)
	case "sharpness":
		return mutateImageSharpnessXML(raw, upd)
	case "WDR":
		return mutateImageWDRXML(raw, upd)
	case "IrcutFilter":
		return mutateImageIrcutXML(raw, upd)
	case "imageFlip":
		return mutateImageFlipXML(raw, upd)
	case "powerLineFrequency":
		return mutateImagePowerLineXML(raw, upd)
	case "whiteBalance":
		return mutateImageWhiteBalanceXML(raw, upd)
	case "BLC":
		return mutateImageBLCXML(raw, upd)
	case "HLC":
		return mutateImageHLCXML(raw, upd)
	case "noiseReduce":
		return mutateImageNoiseReduceXML(raw, upd)
	case "exposure":
		return mutateImageExposureXML(raw, upd)
	case "gain":
		return mutateImageGainXML(raw, upd)
	default:
		return raw, false
	}
}

func mutateImageColorXML(blk []byte, upd ImageUpdate) ([]byte, bool) {
	out := blk
	changed := false
	if upd.Brightness != nil {
		if next, ok := replaceXMLTagFlex(out, strconv.Itoa(*upd.Brightness), "brightnessLevel", "BrightnessLevel"); ok {
			out, changed = next, true
		}
	}
	if upd.Contrast != nil {
		if next, ok := replaceXMLTagFlex(out, strconv.Itoa(*upd.Contrast), "contrastLevel", "ContrastLevel"); ok {
			out, changed = next, true
		}
	}
	if upd.Saturation != nil {
		if next, ok := replaceXMLTagFlex(out, strconv.Itoa(*upd.Saturation), "saturationLevel", "SaturationLevel"); ok {
			out, changed = next, true
		}
	}
	if upd.Hue != nil {
		if next, ok := replaceXMLTagFlex(out, strconv.Itoa(*upd.Hue), "hueLevel", "HueLevel"); ok {
			out, changed = next, true
		}
	}
	return out, changed
}

func mutateImageSharpnessXML(blk []byte, upd ImageUpdate) ([]byte, bool) {
	if upd.Sharpness == nil {
		return blk, false
	}
	return replaceXMLTagFlex(blk, strconv.Itoa(*upd.Sharpness), "SharpnessLevel", "sharpnessLevel")
}

func mutateImageWDRXML(blk []byte, upd ImageUpdate) ([]byte, bool) {
	out := blk
	changed := false
	if upd.WDRMode != nil {
		mode := strings.ToLower(strings.TrimSpace(*upd.WDRMode))
		if next, ok := replaceXMLTagFlex(out, mode, "mode", "Mode"); ok {
			out, changed = next, true
		} else {
			enabled := mode != "close" && mode != "off" && mode != "false"
			if next, ok := replaceXMLTagFlex(out, boolStr(enabled), "WDREnabled", "enabled"); ok {
				out, changed = next, true
			}
		}
	}
	if upd.WDRLevel != nil {
		if next, ok := replaceXMLTagFlex(out, strconv.Itoa(*upd.WDRLevel), "WDRLevel", "wdrLevel"); ok {
			out, changed = next, true
		}
	}
	return out, changed
}

func mutateImageIrcutXML(blk []byte, upd ImageUpdate) ([]byte, bool) {
	out := blk
	changed := false
	if upd.IrcutFilterType != nil {
		if next, ok := replaceXMLTagFlex(out, strings.ToLower(strings.TrimSpace(*upd.IrcutFilterType)), "IrcutFilterType", "ircutFilterType"); ok {
			out, changed = next, true
		}
	}
	if upd.NightToDayLevel != nil {
		if next, ok := replaceXMLTagFlex(out, strconv.Itoa(*upd.NightToDayLevel), "nightToDayFilterLevel"); ok {
			out, changed = next, true
		}
	}
	if upd.NightToDayFilterTime != nil {
		if next, ok := replaceXMLTagFlex(out, strconv.Itoa(*upd.NightToDayFilterTime), "nightToDayFilterTime"); ok {
			out, changed = next, true
		}
	}
	return out, changed
}

func mutateImageFlipXML(blk []byte, upd ImageUpdate) ([]byte, bool) {
	out := blk
	changed := false
	if upd.FlipEnabled != nil {
		if next, ok := replaceXMLTagFlex(out, boolStr(*upd.FlipEnabled), "enabled"); ok {
			out, changed = next, true
		}
	}
	if upd.FlipStyle != nil {
		style := strings.ToUpper(strings.TrimSpace(*upd.FlipStyle))
		if next, ok := replaceXMLTagFlex(out, style, "ImageFlipStyle", "imageFlipStyle"); ok {
			out, changed = next, true
		} else if style != "" && style != "CLOSE" {
			if next, ok := insertXMLTagBeforeClose(out, "ImageFlip", "ImageFlipStyle", style); ok {
				out, changed = next, true
			}
		}
	}
	return out, changed
}

func mutateImagePowerLineXML(blk []byte, upd ImageUpdate) ([]byte, bool) {
	if upd.PowerLineFreq == nil {
		return blk, false
	}
	val := strings.ToLower(strings.TrimSpace(*upd.PowerLineFreq))
	if cur, ok := extractXMLTagFlex(blk, "powerLineFrequencyMode", "PowerLineFrequencyMode"); ok && strings.Contains(cur, "Hz") {
		val = strings.ReplaceAll(val, "hz", "Hz")
	}
	return replaceXMLTagFlex(blk, val, "powerLineFrequencyMode", "PowerLineFrequencyMode")
}

func mutateImageWhiteBalanceXML(blk []byte, upd ImageUpdate) ([]byte, bool) {
	if upd.WhiteBalanceStyle == nil {
		return blk, false
	}
	return replaceXMLTagFlex(blk, strings.TrimSpace(*upd.WhiteBalanceStyle), "WhiteBalanceStyle", "whiteBalanceStyle")
}

func mutateImageBLCXML(blk []byte, upd ImageUpdate) ([]byte, bool) {
	out := blk
	changed := false
	if upd.BLCMode != nil {
		mode := strings.ToUpper(strings.TrimSpace(*upd.BLCMode))
		en := mode != "" && mode != "OFF" && mode != "CLOSE"
		if next, ok := replaceXMLTagFlex(out, boolStr(en), "enabled"); ok {
			out, changed = next, true
		}
		if next, ok := replaceXMLTagFlex(out, mode, "BLCMode", "blcMode"); ok {
			out, changed = next, true
		} else if en {
			if next, ok := insertXMLTagBeforeClose(out, "BLC", "BLCMode", mode); ok {
				out, changed = next, true
			}
		}
	}
	if upd.BLCLevel != nil {
		if next, ok := replaceXMLTagFlex(out, strconv.Itoa(*upd.BLCLevel), "BLCLevel", "blcLevel"); ok {
			out, changed = next, true
		}
	}
	return out, changed
}

func mutateImageHLCXML(blk []byte, upd ImageUpdate) ([]byte, bool) {
	if upd.HLCEnabled == nil {
		return blk, false
	}
	return replaceXMLTagFlex(blk, boolStr(*upd.HLCEnabled), "enabled")
}

func mutateImageNoiseReduceXML(blk []byte, upd ImageUpdate) ([]byte, bool) {
	out := blk
	changed := false
	if upd.NoiseReduceMode != nil {
		if next, ok := replaceXMLTagFlex(out, strings.ToLower(strings.TrimSpace(*upd.NoiseReduceMode)), "mode", "Mode"); ok {
			out, changed = next, true
		}
	}
	if upd.NoiseReduceLevel != nil {
		if next, ok := replaceXMLTagFlex(out, strconv.Itoa(*upd.NoiseReduceLevel), "generalLevel", "GeneralLevel"); ok {
			out, changed = next, true
		}
	}
	return out, changed
}

func mutateImageExposureXML(blk []byte, upd ImageUpdate) ([]byte, bool) {
	out := blk
	changed := false
	if upd.ExposureType != nil {
		if next, ok := replaceXMLTagFlex(out, strings.ToLower(strings.TrimSpace(*upd.ExposureType)), "ExposureType", "exposureType"); ok {
			out, changed = next, true
		}
	}
	if upd.SmartIREnabled != nil {
		if next, ok := mutateBlockInDoc(out, "OverexposeSuppress", func(b []byte) ([]byte, bool) {
			return replaceXMLTagFlex(b, boolStr(*upd.SmartIREnabled), "enabled")
		}); ok {
			out, changed = next, true
		}
	}
	return out, changed
}

func mutateImageGainXML(blk []byte, upd ImageUpdate) ([]byte, bool) {
	if upd.GainLevel == nil {
		return blk, false
	}
	return replaceXMLTagFlex(blk, strconv.Itoa(*upd.GainLevel), "GainLevel", "gainLevel")
}
