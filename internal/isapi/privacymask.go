package isapi

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
)

const (
	// DefaultPrivacyMaskWidth and DefaultPrivacyMaskHeight are the fallback PAL
	// normalizedScreenSize dimensions used when a device omits <normalizedScreenSize>.
	DefaultPrivacyMaskWidth  = 704
	DefaultPrivacyMaskHeight = 576
	// DefaultPrivacyMaskMaxZones is the standard Hikvision 4-region shelter limit.
	DefaultPrivacyMaskMaxZones = 4
)

var (
	// ErrLowPrivilege is returned (wrapped) when Hikvision ISAPI rejects an
	// operation with HTTP 403 / subStatusCode "lowPrivilege" (or "noPrivilege" /
	// "userNoRight"), indicating the account lacks permission.
	ErrLowPrivilege = errors.New("isapi: insufficient privilege")

	// ErrPrivacyMaskUnsupported is returned (wrapped) when the device/channel
	// does not expose the ISAPI privacyMask resource (404/501/notSupport).
	ErrPrivacyMaskUnsupported = errors.New("isapi: privacy mask unsupported")
)

// PrivacyMaskZone is one rectangular privacy mask in TOP-LEFT origin within
// [0..CanvasW] × [0..CanvasH] (y=0 at top edge, y+h <= CanvasH at bottom edge).
//
// Hikvision ISAPI <PrivacyMask><PrivacyMaskRegionList><PrivacyMaskRegion>
// <RegionCoordinatesList> transmits <positionY> using BOTTOM-LEFT origin
// (0 = bottom edge, normalizedScreenHeight = top edge), verified directly
// against Hikvision firmware (pluginDataMigrate.js and live DS-7632NXI-K2 /
// DS-7616NXI-K1). GetPrivacyMask and SetPrivacyMask convert between ISAPI
// bottom-left wire coordinates and canonical top-left coordinates automatically.
type PrivacyMaskZone struct {
	X int
	Y int
	W int
	H int
}

// PrivacyMask is the parsed state of a channel's ISAPI PrivacyMask resource.
type PrivacyMask struct {
	Enabled  bool
	MaxZones int
	CanvasW  int // normalizedScreenWidth from device (default 704)
	CanvasH  int // normalizedScreenHeight from device (default 576)
	Zones    []PrivacyMaskZone
}

func videoInputPrivacyMaskPath(ch int) string {
	return fmt.Sprintf("/ISAPI/System/Video/inputs/channels/%d/privacyMask", ch)
}

func inputProxyPrivacyMaskPath(ch int) string {
	return fmt.Sprintf("/ISAPI/ContentMgmt/InputProxy/channels/%d/video/privacyMask", ch)
}

// privacyMaskDoc models Hikvision ISAPI <PrivacyMask> XML for clean parsing
// while capturing root/list attributes and normalizedScreenSize for lossless PUTs.
type privacyMaskDoc struct {
	XMLName              xml.Name                    `xml:"PrivacyMask"`
	Version              string                      `xml:"version,attr"`
	Xmlns                string                      `xml:"xmlns,attr"`
	Enabled              bool                        `xml:"enabled"`
	NormalizedScreenSize *privacyMaskScreenSize      `xml:"normalizedScreenSize"`
	RegionList           *privacyMaskRegionListXML   `xml:"PrivacyMaskRegionList"`
}

type privacyMaskScreenSize struct {
	Width  int `xml:"normalizedScreenWidth"`
	Height int `xml:"normalizedScreenHeight"`
}

type privacyMaskRegionListXML struct {
	Version string                 `xml:"version,attr"`
	Xmlns   string                 `xml:"xmlns,attr"`
	Size    string                 `xml:"size,attr"`
	Max     string                 `xml:"max,attr"`
	Regions []privacyMaskRegionXML `xml:"PrivacyMaskRegion"`
}

type privacyMaskRegionXML struct {
	ID          int                         `xml:"id"`
	Enabled     *bool                       `xml:"enabled"`
	MaskType    string                      `xml:"maskType"`
	Coordinates *privacyMaskRegionCoordsXML `xml:"RegionCoordinatesList"`
}

type privacyMaskRegionCoordsXML struct {
	Points []privacyMaskPointXML `xml:"RegionCoordinates"`
}

type privacyMaskPointXML struct {
	X int `xml:"positionX"`
	Y int `xml:"positionY"`
}

type parsedPrivacyMask struct {
	mask        PrivacyMask
	rootVersion string
	rootXmlns   string
	listVersion string
	listXmlns   string
	maskType    string
}

func isLowPrivilegeText(s string) bool {
	low := strings.ToLower(s)
	return strings.Contains(low, "lowprivilege") ||
		strings.Contains(low, "noprivilege") ||
		strings.Contains(low, "usernoright") ||
		strings.Contains(low, "no right")
}

func isNotSupportedText(s string) bool {
	low := strings.ToLower(s)
	return strings.Contains(low, "notsupport") ||
		strings.Contains(low, "not support") ||
		strings.Contains(low, "invalidoperation") ||
		strings.Contains(low, "invalidurl") ||
		strings.Contains(low, "methodnotallowed")
}

// classifyPrivacyMaskErr wraps Hikvision ISAPI HTTP/ResponseStatus failures
// with typed sentinels (ErrLowPrivilege, ErrPrivacyMaskUnsupported) while
// preserving ErrUnauthorized and context errors untouched.
func classifyPrivacyMaskErr(body []byte, err error) error {
	if err == nil {
		if len(body) > 0 && bytes.Contains(body, []byte("<ResponseStatus")) {
			if rsErr := checkResponseStatus(body); rsErr != nil {
				return classifyPrivacyMaskErr(body, rsErr)
			}
		}
		return nil
	}
	if errors.Is(err, ErrUnauthorized) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}

	var combined strings.Builder
	combined.WriteString(err.Error())
	if len(body) > 0 {
		combined.WriteByte(' ')
		combined.Write(body)
	}
	msg := combined.String()

	if isLowPrivilegeText(msg) {
		return fmt.Errorf("%w: %v", ErrLowPrivilege, err)
	}

	var httpErr *HTTPStatusError
	if errors.As(err, &httpErr) {
		switch httpErr.StatusCode {
		case http.StatusUnauthorized:
			return err
		case http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusNotImplemented:
			return fmt.Errorf("%w: %v", ErrPrivacyMaskUnsupported, err)
		case http.StatusForbidden, http.StatusBadRequest:
			if isNotSupportedText(msg) {
				return fmt.Errorf("%w: %v", ErrPrivacyMaskUnsupported, err)
			}
		}
	}

	if isNotSupportedText(msg) {
		return fmt.Errorf("%w: %v", ErrPrivacyMaskUnsupported, err)
	}
	return err
}

func clampIntPM(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func parsePositiveAttr(s string) int {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil || n <= 0 {
		return 0
	}
	return n
}

// parsePrivacyMaskXML parses a Hikvision ISAPI <PrivacyMask> document, flipping
// wire bottom-left <positionY> coordinates into canonical top-left coordinates.
func parsePrivacyMaskXML(raw []byte) (parsedPrivacyMask, error) {
	if bytes.Contains(raw, []byte("<ResponseStatus")) && !bytes.Contains(raw, []byte("<PrivacyMask")) {
		if rsErr := checkResponseStatus(raw); rsErr != nil {
			return parsedPrivacyMask{}, classifyPrivacyMaskErr(raw, rsErr)
		}
		return parsedPrivacyMask{}, fmt.Errorf("%w: unexpected ResponseStatus on GET", ErrPrivacyMaskUnsupported)
	}

	var doc privacyMaskDoc
	if err := xml.Unmarshal(raw, &doc); err != nil {
		return parsedPrivacyMask{}, fmt.Errorf("isapi: decode PrivacyMask: %w (body: %s)", err, truncate(raw, 200))
	}

	normW := DefaultPrivacyMaskWidth
	normH := DefaultPrivacyMaskHeight
	if doc.NormalizedScreenSize != nil {
		if doc.NormalizedScreenSize.Width > 0 {
			normW = doc.NormalizedScreenSize.Width
		}
		if doc.NormalizedScreenSize.Height > 0 {
			normH = doc.NormalizedScreenSize.Height
		}
	}

	maxZones := DefaultPrivacyMaskMaxZones
	var listVersion, listXmlns, maskType string
	zones := []PrivacyMaskZone{}

	if doc.RegionList != nil {
		listVersion = strings.TrimSpace(doc.RegionList.Version)
		listXmlns = strings.TrimSpace(doc.RegionList.Xmlns)
		if m := parsePositiveAttr(doc.RegionList.Max); m > maxZones {
			maxZones = m
		}
		if sz := parsePositiveAttr(doc.RegionList.Size); sz > maxZones {
			maxZones = sz
		}
		if len(doc.RegionList.Regions) > maxZones {
			maxZones = len(doc.RegionList.Regions)
		}

		for _, reg := range doc.RegionList.Regions {
			if maskType == "" && strings.TrimSpace(reg.MaskType) != "" {
				maskType = strings.TrimSpace(reg.MaskType)
			}
			// When master PrivacyMask is enabled, omit explicitly disabled region slots.
			// When master PrivacyMask is disabled, preserve stored regions so UI/API
			// toggling enabled=false -> enabled=true keeps the user's rectangles intact.
			if doc.Enabled && reg.Enabled != nil && !*reg.Enabled {
				continue
			}
			if reg.Coordinates == nil || len(reg.Coordinates.Points) < 2 {
				continue
			}
			minX := clampIntPM(reg.Coordinates.Points[0].X, 0, normW)
			maxX := minX
			minY := clampIntPM(reg.Coordinates.Points[0].Y, 0, normH)
			maxY := minY
			for _, pt := range reg.Coordinates.Points[1:] {
				px := clampIntPM(pt.X, 0, normW)
				py := clampIntPM(pt.Y, 0, normH)
				if px < minX {
					minX = px
				}
				if px > maxX {
					maxX = px
				}
				if py < minY {
					minY = py
				}
				if py > maxY {
					maxY = py
				}
			}
			// Convert bottom-left wire Y (0=bottom, normH=top) to top-left UI Y (0=top, normH=bottom).
			topY := normH - maxY
			botY := normH - minY
			w := maxX - minX
			h := botY - topY
			if w <= 0 || h <= 0 {
				continue
			}
			zones = append(zones, PrivacyMaskZone{
				X: minX,
				Y: topY,
				W: w,
				H: h,
			})
		}
	}

	return parsedPrivacyMask{
		mask: PrivacyMask{
			Enabled:  doc.Enabled,
			MaxZones: maxZones,
			CanvasW:  normW,
			CanvasH:  normH,
			Zones:    zones,
		},
		rootVersion: strings.TrimSpace(doc.Version),
		rootXmlns:   strings.TrimSpace(doc.Xmlns),
		listVersion: listVersion,
		listXmlns:   listXmlns,
		maskType:    maskType,
	}, nil
}

// buildPrivacyMaskXML renders a Hikvision ISAPI <PrivacyMask> PUT document,
// preserving root/list version & xmlns attributes and normalizedScreenSize from
// the prior GET while converting top-left zones into bottom-left 4-corner
// polygons with 1-based <id>1..N</id>.
func buildPrivacyMaskXML(meta parsedPrivacyMask, enabled bool, zones []PrivacyMaskZone) []byte {
	rootVer := meta.rootVersion
	if rootVer == "" {
		rootVer = "2.0"
	}
	rootXmlns := meta.rootXmlns
	if rootXmlns == "" {
		rootXmlns = "http://www.isapi.org/ver20/XMLSchema"
	}
	normW := meta.mask.CanvasW
	if normW <= 0 {
		normW = DefaultPrivacyMaskWidth
	}
	normH := meta.mask.CanvasH
	if normH <= 0 {
		normH = DefaultPrivacyMaskHeight
	}

	var b bytes.Buffer
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	fmt.Fprintf(&b, `<PrivacyMask version="%s" xmlns="%s">`+"\n",
		xmlEscaper.Replace(rootVer), xmlEscaper.Replace(rootXmlns))
	fmt.Fprintf(&b, "<enabled>%s</enabled>\n", boolStr(enabled))
	b.WriteString("<normalizedScreenSize>\n")
	fmt.Fprintf(&b, "<normalizedScreenWidth>%d</normalizedScreenWidth>\n", normW)
	fmt.Fprintf(&b, "<normalizedScreenHeight>%d</normalizedScreenHeight>\n", normH)
	b.WriteString("</normalizedScreenSize>\n")

	if meta.listVersion != "" && meta.listXmlns != "" {
		fmt.Fprintf(&b, `<PrivacyMaskRegionList version="%s" xmlns="%s">`+"\n",
			xmlEscaper.Replace(meta.listVersion), xmlEscaper.Replace(meta.listXmlns))
	} else if meta.listVersion != "" {
		fmt.Fprintf(&b, `<PrivacyMaskRegionList version="%s">`+"\n",
			xmlEscaper.Replace(meta.listVersion))
	} else if meta.listXmlns != "" {
		fmt.Fprintf(&b, `<PrivacyMaskRegionList xmlns="%s">`+"\n",
			xmlEscaper.Replace(meta.listXmlns))
	} else {
		b.WriteString("<PrivacyMaskRegionList>\n")
	}

	id := 1
	for _, z := range zones {
		x1 := clampIntPM(z.X, 0, normW)
		y1 := clampIntPM(z.Y, 0, normH)
		x2 := clampIntPM(z.X+z.W, 0, normW)
		y2 := clampIntPM(z.Y+z.H, 0, normH)
		if x2 <= x1 || y2 <= y1 {
			continue
		}
		// Convert top-left (y1=top, y2=bottom) -> ISAPI bottom-left (yTop=normH-y1, yBot=normH-y2).
		yTop := normH - y1
		yBot := normH - y2

		b.WriteString("<PrivacyMaskRegion>\n")
		fmt.Fprintf(&b, "<id>%d</id>\n", id)
		fmt.Fprintf(&b, "<enabled>%s</enabled>\n", boolStr(enabled))
		b.WriteString("<RegionCoordinatesList>\n")
		// 4-corner sequential perimeter polygon (TL -> TR -> BR -> BL).
		fmt.Fprintf(&b, "<RegionCoordinates><positionX>%d</positionX><positionY>%d</positionY></RegionCoordinates>\n", x1, yTop)
		fmt.Fprintf(&b, "<RegionCoordinates><positionX>%d</positionX><positionY>%d</positionY></RegionCoordinates>\n", x2, yTop)
		fmt.Fprintf(&b, "<RegionCoordinates><positionX>%d</positionX><positionY>%d</positionY></RegionCoordinates>\n", x2, yBot)
		fmt.Fprintf(&b, "<RegionCoordinates><positionX>%d</positionX><positionY>%d</positionY></RegionCoordinates>\n", x1, yBot)
		b.WriteString("</RegionCoordinatesList>\n")
		if meta.maskType != "" {
			fmt.Fprintf(&b, "<maskType>%s</maskType>\n", xmlEscaper.Replace(meta.maskType))
		}
		b.WriteString("</PrivacyMaskRegion>\n")
		id++
	}

	b.WriteString("</PrivacyMaskRegionList>\n")
	b.WriteString("</PrivacyMask>\n")
	return b.Bytes()
}

func (c *Client) getPrivacyMaskWithPath(ctx context.Context, ch int) (path string, parsed parsedPrivacyMask, err error) {
	if ch <= 0 {
		return "", parsedPrivacyMask{}, fmt.Errorf("isapi: invalid privacy mask channel %d", ch)
	}
	primary := videoInputPrivacyMaskPath(ch)
	raw, err := c.do(ctx, http.MethodGet, primary, nil)
	if err == nil {
		p, perr := parsePrivacyMaskXML(raw)
		if perr == nil {
			return primary, p, nil
		}
		err = perr
	} else {
		err = classifyPrivacyMaskErr(raw, err)
	}
	// Never fall back on auth/privilege/context errors.
	if errors.Is(err, ErrUnauthorized) || errors.Is(err, ErrLowPrivilege) || (ctx != nil && ctx.Err() != nil) {
		return "", parsedPrivacyMask{}, err
	}
	if !errors.Is(err, ErrPrivacyMaskUnsupported) {
		return "", parsedPrivacyMask{}, err
	}

	// Fallback for NVRs that only expose digital IP channel privacy masks under InputProxy.
	proxyPath := inputProxyPrivacyMaskPath(ch)
	raw2, err2 := c.do(ctx, http.MethodGet, proxyPath, nil)
	if err2 == nil {
		p2, perr2 := parsePrivacyMaskXML(raw2)
		if perr2 == nil {
			return proxyPath, p2, nil
		}
		err2 = perr2
	} else {
		err2 = classifyPrivacyMaskErr(raw2, err2)
	}
	return "", parsedPrivacyMask{}, err2
}

// GetPrivacyMask reads a 1-based channel's privacy mask configuration via
// /ISAPI/System/Video/inputs/channels/{ch}/privacyMask (falling back to
// /ISAPI/ContentMgmt/InputProxy/channels/{ch}/video/privacyMask on NVRs),
// converting bottom-left wire <positionY> values into canonical top-left zones.
func (c *Client) GetPrivacyMask(ctx context.Context, ch int) (PrivacyMask, error) {
	_, parsed, err := c.getPrivacyMaskWithPath(ctx, ch)
	if err != nil {
		return PrivacyMask{}, err
	}
	return parsed.mask, nil
}

// SetPrivacyMask performs a lossless GET-modify-(DELETE regions)-PUT-GET update
// on a 1-based channel's ISAPI privacyMask resource.
//
// Passing enabled == nil preserves the current master enable flag.
// Passing zones == nil preserves the existing region rectangles.
// Passing zones != nil (including empty slice) replaces all regions; a best-effort
// DELETE {path}/regions is issued before PUT (matching Hikvision's official
// privacyMask.js) so shrinking or clearing regions never leaves stale slots behind.
func (c *Client) SetPrivacyMask(ctx context.Context, ch int, enabled *bool, zones *[]PrivacyMaskZone) (PrivacyMask, error) {
	path, cur, err := c.getPrivacyMaskWithPath(ctx, ch)
	if err != nil {
		return PrivacyMask{}, err
	}

	effEnabled := cur.mask.Enabled
	if enabled != nil {
		effEnabled = *enabled
	}
	effZones := cur.mask.Zones
	if zones != nil {
		in := *zones
		if len(in) > cur.mask.MaxZones {
			return PrivacyMask{}, fmt.Errorf("isapi: too many privacy mask zones (%d > max %d)", len(in), cur.mask.MaxZones)
		}
		for i, z := range in {
			if z.X < 0 || z.Y < 0 || z.W < 0 || z.H < 0 {
				return PrivacyMask{}, fmt.Errorf("isapi: privacy mask zone %d has negative coordinate/size", i)
			}
		}
		effZones = in
	}

	if enabled == nil && zones == nil {
		return cur.mask, nil
	}

	// Best-effort DELETE .../regions before PUT when replacing/shrinking/clearing
	// zones (mirrors Hikvision official privacyMask.js / websdk tamperRegion).
	if zones != nil {
		delBody, delErr := c.do(ctx, http.MethodDelete, path+"/regions", nil)
		if delErr != nil {
			delErr = classifyPrivacyMaskErr(delBody, delErr)
			if errors.Is(delErr, ErrUnauthorized) || errors.Is(delErr, ErrLowPrivilege) || (ctx != nil && ctx.Err() != nil) {
				return PrivacyMask{}, delErr
			}
			// Ignore 404/notSupport on firmware that replaces regions via PUT directly.
		} else if len(delBody) > 0 && bytes.Contains(delBody, []byte("<ResponseStatus")) {
			if rsErr := classifyPrivacyMaskErr(delBody, nil); rsErr != nil {
				if errors.Is(rsErr, ErrUnauthorized) || errors.Is(rsErr, ErrLowPrivilege) {
					return PrivacyMask{}, rsErr
				}
			}
		}
	}

	payload := buildPrivacyMaskXML(cur, effEnabled, effZones)
	putResp, putErr := c.do(ctx, http.MethodPut, path, payload)
	if putErr != nil {
		return PrivacyMask{}, classifyPrivacyMaskErr(putResp, putErr)
	}
	if len(putResp) > 0 {
		if rsErr := classifyPrivacyMaskErr(putResp, nil); rsErr != nil {
			return PrivacyMask{}, fmt.Errorf("isapi: PUT %s: %w", path, rsErr)
		}
	}

	// Read-back verification from the exact same path.
	rbRaw, rbErr := c.do(ctx, http.MethodGet, path, nil)
	if rbErr != nil {
		return PrivacyMask{}, classifyPrivacyMaskErr(rbRaw, rbErr)
	}
	rbParsed, rbParseErr := parsePrivacyMaskXML(rbRaw)
	if rbParseErr != nil {
		return PrivacyMask{}, rbParseErr
	}
	return rbParsed.mask, nil
}
