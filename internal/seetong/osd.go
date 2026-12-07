package seetong

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Seetong privacy mask coordinate constants (704x576 PAL canvas, up to 4 areas).
const (
	PrivacyMaskCanvasW  = 704
	PrivacyMaskCanvasH  = 576
	MaxPrivacyMaskZones = 4
)

// TimeOverlayConfig represents <TimeOverlay .../> inside <Overlay>.
type TimeOverlayConfig struct {
	Enable        bool   `json:"enable"`
	PosX          int    `json:"posX"`
	PosY          int    `json:"posY"`
	Format        string `json:"format"`
	WeekDisplayEn bool   `json:"weekDisplayEn"`
}

// TitleOverlayConfig represents <TitleOverlay .../> inside <Overlay>.
// Title is the decoded UTF-8 text; TitleHex holds the raw wire hex representation.
type TitleOverlayConfig struct {
	Enable   bool   `json:"enable"`
	PosX     int    `json:"posX"`
	PosY     int    `json:"posY"`
	Title    string `json:"title"`
	TitleHex string `json:"titleHex,omitempty"`
}

// OSDConfig represents GET 501 / SET 525 <Overlay>.
type OSDConfig struct {
	Enable       bool               `json:"enable"`
	Transparency int                `json:"transparency"`
	Time         TimeOverlayConfig  `json:"time"`
	Title        TitleOverlayConfig `json:"title"`
}

// OSDUpdate carries partial updates to <Overlay> for SET 525.
type OSDUpdate struct {
	Enable        *bool   `json:"enable,omitempty"`
	Transparency  *int    `json:"transparency,omitempty"`
	TimeEnable    *bool   `json:"timeEnable,omitempty"`
	TimePosX      *int    `json:"timePosX,omitempty"`
	TimePosY      *int    `json:"timePosY,omitempty"`
	TimeFormat    *string `json:"timeFormat,omitempty"`
	WeekDisplayEn *bool   `json:"weekDisplayEn,omitempty"`
	TitleEnable   *bool   `json:"titleEnable,omitempty"`
	TitlePosX     *int    `json:"titlePosX,omitempty"`
	TitlePosY     *int    `json:"titlePosY,omitempty"`
	Title         *string `json:"title,omitempty"` // Plain text; automatically hex-encoded for wire
}

// PrivacyMaskZone represents one rectangular mask zone on the 704x576 PAL canvas.
type PrivacyMaskZone struct {
	X int `json:"x"`
	Y int `json:"y"`
	W int `json:"w"`
	H int `json:"h"`
}

// PrivacyMaskConfig represents GET 501 / SET 529 <Mask>.
// MainZones and SubZones are normalized onto the canonical 704x576 PAL canvas
// (CanvasW x CanvasH), converted losslessly to/from each stream's native pixel
// resolution (NativeCanvasW x NativeCanvasH from GET 501 <Encode>) on the wire.
type PrivacyMaskConfig struct {
	Enabled       bool              `json:"enabled"`
	CanvasW       int               `json:"canvasW"`
	CanvasH       int               `json:"canvasH"`
	NativeCanvasW int               `json:"nativeCanvasW,omitempty"`
	NativeCanvasH int               `json:"nativeCanvasH,omitempty"`
	MaxZones      int               `json:"maxZones"`
	MainZones     []PrivacyMaskZone `json:"mainZones"`
	SubZones      []PrivacyMaskZone `json:"subZones,omitempty"`
}

// ScaleMaskZone scales a top-left rectangular privacy mask zone from
// (srcW x srcH) coordinates into (dstW x dstH) coordinates using edge-to-edge
// rounding so full-frame and adjacent zones stay flush and positive-area zones
// remain at least 1x1 within bounds.
func ScaleMaskZone(z PrivacyMaskZone, srcW, srcH, dstW, dstH int) PrivacyMaskZone {
	if z.W <= 0 || z.H <= 0 || srcW <= 0 || srcH <= 0 || dstW <= 0 || dstH <= 0 {
		return PrivacyMaskZone{}
	}
	if srcW == dstW && srcH == dstH {
		x := clampInt(z.X, 0, dstW)
		y := clampInt(z.Y, 0, dstH)
		w := clampInt(z.W, 0, dstW-x)
		h := clampInt(z.H, 0, dstH-y)
		return PrivacyMaskZone{X: x, Y: y, W: w, H: h}
	}
	sx1 := clampInt(z.X, 0, srcW)
	sy1 := clampInt(z.Y, 0, srcH)
	sx2 := clampInt(z.X+z.W, sx1, srcW)
	sy2 := clampInt(z.Y+z.H, sy1, srcH)

	x1 := clampInt(int(math.Round(float64(sx1)*float64(dstW)/float64(srcW))), 0, dstW)
	y1 := clampInt(int(math.Round(float64(sy1)*float64(dstH)/float64(srcH))), 0, dstH)
	x2 := clampInt(int(math.Round(float64(sx2)*float64(dstW)/float64(srcW))), x1, dstW)
	y2 := clampInt(int(math.Round(float64(sy2)*float64(dstH)/float64(srcH))), y1, dstH)

	if sx2 > sx1 && x2 <= x1 {
		if x1 < dstW {
			x2 = x1 + 1
		} else {
			x1 = dstW - 1
			x2 = dstW
		}
	}
	if sy2 > sy1 && y2 <= y1 {
		if y1 < dstH {
			y2 = y1 + 1
		} else {
			y1 = dstH - 1
			y2 = dstH
		}
	}
	return PrivacyMaskZone{X: x1, Y: y1, W: x2 - x1, H: y2 - y1}
}

func scaleMaskZones(zones []PrivacyMaskZone, srcW, srcH, dstW, dstH int) []PrivacyMaskZone {
	out := make([]PrivacyMaskZone, 0, len(zones))
	for _, z := range zones {
		if z.W <= 0 || z.H <= 0 {
			continue
		}
		sz := ScaleMaskZone(z, srcW, srcH, dstW, dstH)
		if sz.W > 0 && sz.H > 0 {
			out = append(out, sz)
		}
	}
	return out
}

// parseMaskCanvasDims extracts native MainStream and SubStream pixel dimensions
// from <Video><Encode>. Live TR38Y22 (NT9856x) and TR38Y51 (Hi3516CV610)
// firmwares interpret <Mask><MainStream Area1PosX..Area4Height/> in native
// MainStream pixels (e.g. 2560x1440), top-left origin. Falls back to 704x576
// only when <Encode> is absent or carries no parseable resolution.
func parseMaskCanvasDims(videoEl *xmlElem) (mainW, mainH, subW, subH int) {
	mainW, mainH = PrivacyMaskCanvasW, PrivacyMaskCanvasH
	if videoEl != nil {
		if encEl := videoEl.Child("Encode"); encEl != nil {
			enc := parseVideoEncodeElem(encEl)
			if ms, ok := enc.StreamByIndex(0); ok && ms.Width > 0 && ms.Height > 0 {
				mainW, mainH = ms.Width, ms.Height
			}
			if ss, ok := enc.StreamByIndex(1); ok && ss.Width > 0 && ss.Height > 0 {
				subW, subH = ss.Width, ss.Height
			}
		}
	}
	if subW <= 0 || subH <= 0 {
		subW, subH = mainW, mainH
	}
	return mainW, mainH, subW, subH
}

// NormalizeMaskZone converts a 704x576 PAL PrivacyMaskZone into normalized
// 0..1000 coordinates.
func NormalizeMaskZone(z PrivacyMaskZone) (x, y, w, h int) {
	x = clampInt(int(math.Round(float64(z.X)*1000.0/float64(PrivacyMaskCanvasW))), 0, 1000)
	y = clampInt(int(math.Round(float64(z.Y)*1000.0/float64(PrivacyMaskCanvasH))), 0, 1000)
	w = clampInt(int(math.Round(float64(z.W)*1000.0/float64(PrivacyMaskCanvasW))), 0, 1000-x)
	h = clampInt(int(math.Round(float64(z.H)*1000.0/float64(PrivacyMaskCanvasH))), 0, 1000-y)
	return x, y, w, h
}

// DenormalizeMaskZone converts normalized 0..1000 coordinates into a 704x576
// PAL PrivacyMaskZone.
func DenormalizeMaskZone(x, y, w, h int) PrivacyMaskZone {
	px := clampInt(int(math.Round(float64(x)*float64(PrivacyMaskCanvasW)/1000.0)), 0, PrivacyMaskCanvasW)
	py := clampInt(int(math.Round(float64(y)*float64(PrivacyMaskCanvasH)/1000.0)), 0, PrivacyMaskCanvasH)
	pw := clampInt(int(math.Round(float64(w)*float64(PrivacyMaskCanvasW)/1000.0)), 0, PrivacyMaskCanvasW-px)
	ph := clampInt(int(math.Round(float64(h)*float64(PrivacyMaskCanvasH)/1000.0)), 0, PrivacyMaskCanvasH-py)
	return PrivacyMaskZone{X: px, Y: py, W: pw, H: ph}
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// GetOSD reads GET 501 and parses <Overlay> (decoding the hex TitleOverlay).
func (c *Client) GetOSD(ctx context.Context) (*OSDConfig, error) {
	videoEl, err := c.getVideoElem(ctx)
	if err != nil {
		return nil, err
	}
	ovlEl := videoEl.Child("Overlay")
	if ovlEl == nil {
		return nil, fmt.Errorf("seetong: GET 501 response missing <Overlay> element")
	}
	return parseOSDElem(ovlEl), nil
}

func parseOSDElem(ovlEl *xmlElem) *OSDConfig {
	cfg := &OSDConfig{
		Enable:       ovlEl.AttrBool("Enable"),
		Transparency: ovlEl.AttrInt("Transparency", 0),
	}
	if timeEl := ovlEl.Child("TimeOverlay"); timeEl != nil {
		en := cfg.Enable
		if _, ok := timeEl.Attr("Enable"); ok {
			en = timeEl.AttrBool("Enable")
		}
		cfg.Time = TimeOverlayConfig{
			Enable:        en,
			PosX:          timeEl.AttrInt("PosX", 0),
			PosY:          timeEl.AttrInt("PosY", 0),
			Format:        timeEl.AttrOr("Format", ""),
			WeekDisplayEn: timeEl.AttrBool("WeekDisplayEn"),
		}
	}
	if titleEl := ovlEl.Child("TitleOverlay"); titleEl != nil {
		en := cfg.Enable
		if _, ok := titleEl.Attr("Enable"); ok {
			en = titleEl.AttrBool("Enable")
		}
		rawTitle := titleEl.AttrOr("Title", "")
		cfg.Title = TitleOverlayConfig{
			Enable:   en,
			PosX:     titleEl.AttrInt("PosX", 0),
			PosY:     titleEl.AttrInt("PosY", 0),
			TitleHex: rawTitle,
			Title:    DecodeTitleHex(rawTitle),
		}
	}
	return cfg
}

// SetOSD performs a lossless read-modify-write (GET 501 -> SET 525) on <Overlay>,
// automatically hex-encoding TitleOverlay.Title.
func (c *Client) SetOSD(ctx context.Context, update OSDUpdate) (*OSDConfig, error) {
	videoEl, err := c.getVideoElem(ctx)
	if err != nil {
		return nil, err
	}
	ovlEl := videoEl.Child("Overlay")
	if ovlEl == nil {
		ovlEl = &xmlElem{Name: "Overlay"}
	}

	if update.Enable != nil {
		ovlEl.SetAttrBool("Enable", *update.Enable)
	}
	if update.Transparency != nil {
		if *update.Transparency < 0 || *update.Transparency > 100 {
			return nil, fmt.Errorf("%w: transparency must be in 0..100, got %d", ErrInvalidParam, *update.Transparency)
		}
		ovlEl.SetAttrInt("Transparency", *update.Transparency)
	}

	if update.TimeEnable != nil || update.TimePosX != nil || update.TimePosY != nil || update.TimeFormat != nil || update.WeekDisplayEn != nil {
		timeEl := ovlEl.EnsureChild("TimeOverlay")
		if update.TimeEnable != nil {
			timeEl.SetAttrBool("Enable", *update.TimeEnable)
		}
		if update.TimePosX != nil {
			timeEl.SetAttrInt("PosX", *update.TimePosX)
		}
		if update.TimePosY != nil {
			timeEl.SetAttrInt("PosY", *update.TimePosY)
		}
		if update.TimeFormat != nil {
			timeEl.SetAttr("Format", strings.TrimSpace(*update.TimeFormat))
		}
		if update.WeekDisplayEn != nil {
			timeEl.SetAttrBool("WeekDisplayEn", *update.WeekDisplayEn)
		}
	}

	if update.TitleEnable != nil || update.TitlePosX != nil || update.TitlePosY != nil || update.Title != nil {
		titleEl := ovlEl.EnsureChild("TitleOverlay")
		if update.TitleEnable != nil {
			titleEl.SetAttrBool("Enable", *update.TitleEnable)
		}
		if update.TitlePosX != nil {
			titleEl.SetAttrInt("PosX", *update.TitlePosX)
		}
		if update.TitlePosY != nil {
			titleEl.SetAttrInt("PosY", *update.TitlePosY)
		}
		if update.Title != nil {
			titleEl.SetAttr("Title", EncodeTitleHex(*update.Title))
		}
	}

	if _, err := c.doOK(ctx, MsgTypeConfigSet, CodeSetOverlay, 0, ovlEl.Serialize()); err != nil {
		return nil, err
	}
	return parseOSDElem(ovlEl), nil
}

// GetPrivacyMask reads GET 501 and parses <Mask>, scaling wire pixel
// coordinates (native MainStream/SubStream resolution from <Encode>) onto the
// canonical 704x576 PAL canvas.
func (c *Client) GetPrivacyMask(ctx context.Context) (*PrivacyMaskConfig, error) {
	videoEl, err := c.getVideoElem(ctx)
	if err != nil {
		return nil, err
	}
	return parsePrivacyMaskFromVideoElem(videoEl), nil
}

func parsePrivacyMaskFromVideoElem(videoEl *xmlElem) *PrivacyMaskConfig {
	mainW, mainH, subW, subH := parseMaskCanvasDims(videoEl)
	maskEl := videoEl.Child("Mask")
	if maskEl == nil {
		return &PrivacyMaskConfig{
			CanvasW:       PrivacyMaskCanvasW,
			CanvasH:       PrivacyMaskCanvasH,
			NativeCanvasW: mainW,
			NativeCanvasH: mainH,
			MaxZones:      MaxPrivacyMaskZones,
			MainZones:     []PrivacyMaskZone{},
			SubZones:      []PrivacyMaskZone{},
		}
	}
	return parsePrivacyMaskElemWithDims(maskEl, mainW, mainH, subW, subH)
}

func parsePrivacyMaskElem(maskEl *xmlElem) *PrivacyMaskConfig {
	return parsePrivacyMaskElemWithDims(maskEl, PrivacyMaskCanvasW, PrivacyMaskCanvasH, PrivacyMaskCanvasW, PrivacyMaskCanvasH)
}

func parsePrivacyMaskElemWithDims(maskEl *xmlElem, mainW, mainH, subW, subH int) *PrivacyMaskConfig {
	cfg := &PrivacyMaskConfig{
		CanvasW:       PrivacyMaskCanvasW,
		CanvasH:       PrivacyMaskCanvasH,
		NativeCanvasW: mainW,
		NativeCanvasH: mainH,
		MaxZones:      MaxPrivacyMaskZones,
		MainZones:     []PrivacyMaskZone{},
		SubZones:      []PrivacyMaskZone{},
	}
	if mainEl := maskEl.Child("MainStream"); mainEl != nil {
		rawMain := parseMaskStreamZones(mainEl)
		cfg.MainZones = scaleMaskZones(rawMain, mainW, mainH, PrivacyMaskCanvasW, PrivacyMaskCanvasH)
	}
	if subEl := maskEl.Child("SubStream"); subEl != nil {
		rawSub := parseMaskStreamZones(subEl)
		cfg.SubZones = scaleMaskZones(rawSub, subW, subH, PrivacyMaskCanvasW, PrivacyMaskCanvasH)
	}
	if _, hasEnable := maskEl.Attr("Enable"); hasEnable {
		cfg.Enabled = maskEl.AttrBool("Enable")
	} else {
		cfg.Enabled = anyZoneHasPositiveWH(cfg.MainZones) || anyZoneHasPositiveWH(cfg.SubZones)
	}
	return cfg
}

func anyZoneHasPositiveWH(zones []PrivacyMaskZone) bool {
	for _, z := range zones {
		if z.W > 0 && z.H > 0 {
			return true
		}
	}
	return false
}

func parseMaskStreamZones(streamEl *xmlElem) []PrivacyMaskZone {
	zones := make([]PrivacyMaskZone, 0, MaxPrivacyMaskZones)
	for i := 1; i <= MaxPrivacyMaskZones; i++ {
		prefix := "Area" + strconv.Itoa(i)
		var z PrivacyMaskZone
		_, hasX := streamEl.Attr(prefix + "PosX")
		_, hasY := streamEl.Attr(prefix + "PosY")
		_, hasW := streamEl.Attr(prefix + "Width")
		_, hasH := streamEl.Attr(prefix + "Height")
		if hasX || hasY || hasW || hasH {
			// Real Seetong wire schema: flat attributes Area1PosX..Area4Height
			// directly on <MainStream/> and <SubStream/>.
			z = PrivacyMaskZone{
				X: streamEl.AttrInt(prefix+"PosX", 0),
				Y: streamEl.AttrInt(prefix+"PosY", 0),
				W: streamEl.AttrInt(prefix+"Width", 0),
				H: streamEl.AttrInt(prefix+"Height", 0),
			}
		} else if areaEl := streamEl.Child(prefix); areaEl != nil {
			// Fallback for structured child tags <Area1 PosX="..." .../>.
			z = PrivacyMaskZone{
				X: areaEl.AttrInt("PosX", 0),
				Y: areaEl.AttrInt("PosY", 0),
				W: areaEl.AttrInt("Width", 0),
				H: areaEl.AttrInt("Height", 0),
			}
		} else {
			continue
		}
		if z.W > 0 && z.H > 0 {
			zones = append(zones, z)
		}
	}
	return zones
}

// SetPrivacyMask performs a lossless read-modify-write (GET 501 -> SET 529) on
// <Mask>, converting up to 4 rectangular zones from the canonical 704x576 PAL
// canvas into each stream's native pixel resolution (<Encode> Stream 1/2) and
// writing flat attributes (Area1PosX..Area4Height) on both <MainStream/> and
// <SubStream/>. Passing enabled=false zeroes all 4 areas on both streams.
func (c *Client) SetPrivacyMask(ctx context.Context, enabled bool, zones []PrivacyMaskZone) (*PrivacyMaskConfig, error) {
	if len(zones) > MaxPrivacyMaskZones {
		return nil, fmt.Errorf("%w: at most %d privacy mask zones supported, got %d", ErrInvalidParam, MaxPrivacyMaskZones, len(zones))
	}
	activeZones := make([]PrivacyMaskZone, 0, len(zones))
	for i, z := range zones {
		if z.X < 0 || z.Y < 0 || z.W < 0 || z.H < 0 ||
			z.X+z.W > PrivacyMaskCanvasW || z.Y+z.H > PrivacyMaskCanvasH {
			return nil, fmt.Errorf("%w: zone %d (%d,%d,%dx%d) out of %dx%d bounds",
				ErrInvalidParam, i, z.X, z.Y, z.W, z.H, PrivacyMaskCanvasW, PrivacyMaskCanvasH)
		}
		if z.W > 0 && z.H > 0 {
			activeZones = append(activeZones, z)
		}
	}

	videoEl, err := c.getVideoElem(ctx)
	if err != nil {
		return nil, err
	}
	mainW, mainH, subW, subH := parseMaskCanvasDims(videoEl)
	maskEl := videoEl.Child("Mask")
	if maskEl == nil {
		maskEl = &xmlElem{Name: "Mask"}
	}

	// Preserve <Mask Enable="..."/> if the device emitted it; live TR38Y22/TR38Y51
	// firmware omits Enable and encodes active state purely via non-zero Width/Height.
	if _, hasEnable := maskEl.Attr("Enable"); hasEnable {
		maskEl.SetAttrBool("Enable", enabled && len(activeZones) > 0)
	}
	var mainWireZones, subWireZones []PrivacyMaskZone
	if enabled && len(activeZones) > 0 {
		mainWireZones = scaleMaskZones(activeZones, PrivacyMaskCanvasW, PrivacyMaskCanvasH, mainW, mainH)
		subWireZones = scaleMaskZones(activeZones, PrivacyMaskCanvasW, PrivacyMaskCanvasH, subW, subH)
	}
	writeMaskAreas(maskEl.EnsureChild("MainStream"), mainWireZones)
	writeMaskAreas(maskEl.EnsureChild("SubStream"), subWireZones)

	if _, err := c.doOK(ctx, MsgTypeConfigSet, CodeSetMask, 0, maskEl.Serialize()); err != nil {
		return nil, err
	}
	return parsePrivacyMaskElemWithDims(maskEl, mainW, mainH, subW, subH), nil
}

func writeMaskAreas(streamEl *xmlElem, zones []PrivacyMaskZone) {
	// Drop any legacy <Area1>..<Area4> child nodes so serialized XML cleanly
	// matches the live flat-attribute schema while preserving unknown children.
	if len(streamEl.Children) > 0 {
		kept := streamEl.Children[:0]
		for _, ch := range streamEl.Children {
			isLegacyArea := false
			for i := 1; i <= MaxPrivacyMaskZones; i++ {
				if strings.EqualFold(ch.Name, "Area"+strconv.Itoa(i)) {
					isLegacyArea = true
					break
				}
			}
			if !isLegacyArea {
				kept = append(kept, ch)
			}
		}
		streamEl.Children = kept
	}

	for i := 1; i <= MaxPrivacyMaskZones; i++ {
		prefix := "Area" + strconv.Itoa(i)
		if i-1 < len(zones) {
			z := zones[i-1]
			streamEl.SetAttrInt(prefix+"PosX", z.X)
			streamEl.SetAttrInt(prefix+"PosY", z.Y)
			streamEl.SetAttrInt(prefix+"Width", z.W)
			streamEl.SetAttrInt(prefix+"Height", z.H)
		} else {
			streamEl.SetAttrInt(prefix+"PosX", 0)
			streamEl.SetAttrInt(prefix+"PosY", 0)
			streamEl.SetAttrInt(prefix+"Width", 0)
			streamEl.SetAttrInt(prefix+"Height", 0)
		}
	}
}
