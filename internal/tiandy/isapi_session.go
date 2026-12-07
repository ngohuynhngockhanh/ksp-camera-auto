package tiandy

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/isapi"
)

// configPort is retained for backward compatibility with legacy TC-R3440 NVR
// references. NewISAPIClient uses smart port resolution (:80 -> :8081 fallback).
const configPort = LegacyHTTPPort

// NewISAPIClient builds an isapi.Client whose transport speaks Tiandy's dual-auth
// HTTP surface (auto-resolving :80 with :8081 fallback, and auto-negotiating
// SessionCheck/Logon vs HTTP Digest MD5).
func NewISAPIClient(host, user, pass string, timeout time.Duration) *isapi.Client {
	return NewISAPIClientWithDialer(host, user, pass, timeout, nil)
}

// NewISAPIClientWithDialer builds a Tiandy ISAPI client using a custom TCP DialContext.
func NewISAPIClientWithDialer(host, user, pass string, timeout time.Duration, dialFn func(ctx context.Context, network, addr string) (net.Conn, error)) *isapi.Client {
	return NewISAPIClientWithPort(host, 0, user, pass, timeout, dialFn)
}

// NewISAPIClientWithPort builds a Tiandy ISAPI client with an explicit HTTP port
// (pass 0 for automatic :80 -> :8081 fallback) and optional custom TCP DialContext.
func NewISAPIClientWithPort(host string, port int, user, pass string, timeout time.Duration, dialFn func(ctx context.Context, network, addr string) (net.Conn, error)) *isapi.Client {
	tr := newHTTPTransport(host, port, user, pass, timeout, dialFn)
	return isapi.NewWithTransport(&sessionTransport{tr: tr})
}

// sessionTransport adapts the unified dual-auth *httpTransport to isapi.Transport,
// keeping the legacy Hikvision ISAPI path remapping, opt/max attribute stripping,
// full-document merge-PUT, <hddList> wrapping, and synthesized network interface
// collection intact for backward compatibility with internal/hik.
type sessionTransport struct {
	tr *httpTransport
}

const netIfacesPath = "/ISAPI/System/Network/interfaces"

// Tiandy serves the SAME XML documents hik expects, but under /CGI paths (its
// /ISAPI equivalents return statusCode 4 / notSupport). remapPath rewrites each
// so hik's get/set logic reuses unchanged.
var (
	// encode: hik id = ch0*100 + stream0 + 1 (ch0 streams -> 1,2,3; ch1 -> 101..).
	streamChannelRe = regexp.MustCompile(`^/ISAPI/Streaming/channels/(\d+)$`)
	streamCapsRe    = regexp.MustCompile(`^/ISAPI/Streaming/channels/(\d+)/capabilities$`)
	// OSD overlay doc (VideoOverlay/TextOverlayList) — Tiandy wants /type/1.
	overlaysRe = regexp.MustCompile(`^/ISAPI/System/Video/inputs/channels/(\d+)/overlays$`)
	// InputProxy per-channel (logical channel name). Collection (no id) stays /ISAPI.
	inputProxyChRe = regexp.MustCompile(`^/ISAPI/ContentMgmt/InputProxy/channels/(\d+)$`)
)

func remapPath(path string) string {
	if m := streamCapsRe.FindStringSubmatch(path); m != nil {
		if id, _ := strconv.Atoi(m[1]); id >= 1 {
			return fmt.Sprintf("/CGI/Streaming/channels/%d/type/%d/capabilities", (id-1)/100+1, (id-1)%100+1)
		}
	}
	if m := streamChannelRe.FindStringSubmatch(path); m != nil {
		if id, _ := strconv.Atoi(m[1]); id >= 1 {
			return fmt.Sprintf("/CGI/Streaming/channels/%d/type/%d", (id-1)/100+1, (id-1)%100+1)
		}
	}
	if m := overlaysRe.FindStringSubmatch(path); m != nil {
		return "/CGI/System/Video/inputs/channels/" + m[1] + "/overlays/type/1"
	}
	if m := inputProxyChRe.FindStringSubmatch(path); m != nil {
		return "/CGI/ContentMgmt/InputProxy/channels/" + m[1]
	}
	if path == "/ISAPI/ContentMgmt/Storage" {
		return "/ISAPI/ContentMgmt/Storage/hdd/"
	}
	return path
}

// optMaxAttrRe strips the schema-hint attributes Tiandy emits on GET
// (opt="H.264,..." / max="16384"). It rejects its OWN document on PUT unless
// these are removed (statusCode 254 / "Parameter Error") — verified live.
var optMaxAttrRe = regexp.MustCompile(` (?:opt|max)="[^"]*"`)

func stripOptMax(b []byte) []byte { return optMaxAttrRe.ReplaceAll(b, nil) }

// renameElem rewrites <from>…</from> to <to>…</to> (open+close tags only), used
// to bridge hik's <name> vs Tiandy's <channelName> for the InputProxy channel.
func renameElem(b []byte, from, to string) []byte {
	s := string(b)
	s = strings.ReplaceAll(s, "<"+from+">", "<"+to+">")
	s = strings.ReplaceAll(s, "</"+from+">", "</"+to+">")
	return []byte(s)
}

// mergeStreamBody GETs the device's current full StreamingChannel doc and
// overlays the encode fields hik changed (hik PUTs only the fields it models;
// Tiandy needs the whole document), then strips opt/max attributes.
func (t *sessionTransport) mergeStreamBody(ctx context.Context, path string, changes []byte) []byte {
	full, err := t.tr.Do(ctx, http.MethodGet, path, nil)
	if err != nil || len(full) == 0 {
		return stripOptMax(changes)
	}
	s := string(full)
	for _, name := range encodeMergeFields {
		if v := xmlField(changes, name); v != "" {
			re := regexp.MustCompile(`(<` + name + `\b[^>]*>)[^<]*(</` + name + `>)`)
			s = re.ReplaceAllString(s, `${1}`+v+`${2}`)
		}
	}
	return stripOptMax([]byte(s))
}

// encodeMergeFields: unambiguous leaf elements an encode change touches, merged
// by value into the device's current full doc.
var encodeMergeFields = []string{
	"videoCodecType", "videoResolutionWidth", "videoResolutionHeight",
	"maxFrameRate", "videoQualityControlType", "GovLength",
	"constantBitRate", "vbrUpperCap", "vbrAverageCap",
}

// Do implements isapi.Transport.
func (t *sessionTransport) Do(ctx context.Context, method, path string, body []byte) ([]byte, error) {
	if method == http.MethodGet && path == netIfacesPath {
		return t.synthNetworkList(ctx)
	}
	path = remapPath(path)
	if method == http.MethodPut {
		switch {
		case strings.HasPrefix(path, "/CGI/Streaming/channels/"):
			body = t.mergeStreamBody(ctx, path, body)
		case strings.Contains(path, "/overlays/type/"):
			body = stripOptMax(body)
		case strings.HasPrefix(path, "/CGI/ContentMgmt/InputProxy/channels/"):
			body = renameElem(body, "name", "channelName")
		}
	}
	data, err := t.tr.Do(ctx, method, path, body)
	if err != nil {
		// Legacy TC-R3440 served HDD list under /CGI/ContentMgmt/Storage/hdd/.
		if method == http.MethodGet && path == "/ISAPI/ContentMgmt/Storage/hdd/" && isNotFoundOrUnsupported(err) {
			if alt, aerr := t.tr.Do(ctx, method, "/CGI/ContentMgmt/Storage/hdd/", nil); aerr == nil {
				data, err = alt, nil
			}
		}
	}
	if err != nil {
		return data, err
	}
	if method == http.MethodGet && (path == "/ISAPI/ContentMgmt/Storage/hdd/" || path == "/CGI/ContentMgmt/Storage/hdd/") {
		if s := string(data); (strings.Contains(s, "<hddList>") || strings.Contains(s, "<hddList/>")) && !strings.Contains(s, "<storage>") {
			i := strings.Index(s, "<hddList")
			if i >= 0 {
				data = []byte(`<?xml version="1.0" encoding="UTF-8"?><storage>` + s[i:] + `</storage>`)
			}
		}
	}
	if method == http.MethodGet && strings.HasPrefix(path, "/CGI/ContentMgmt/InputProxy/channels/") {
		data = renameElem(data, "channelName", "name")
	}
	return data, nil
}

// synthNetworkList builds the <NetworkInterfaceList> hik expects out of the
// per-interface /ISAPI/System/Network/interfaces/N/ipAddress documents Tiandy
// serves. Probes interfaces 1..2 and includes each that returns a body.
func (t *sessionTransport) synthNetworkList(ctx context.Context) ([]byte, error) {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?><NetworkInterfaceList version="2.0" xmlns="http://www.isapi.org/ver20/XMLSchema">`)
	found := 0
	var lastErr error
	for id := 1; id <= 2; id++ {
		data, err := t.tr.Do(ctx, http.MethodGet, fmt.Sprintf("%s/%d/ipAddress", netIfacesPath, id), nil)
		if err != nil {
			lastErr = err
			continue
		}
		inner := extractElement(data, "NetworkInterface")
		if inner == "" {
			continue
		}
		b.WriteString(inner)
		found++
	}
	b.WriteString(`</NetworkInterfaceList>`)
	if found == 0 {
		if lastErr != nil {
			return nil, lastErr
		}
		return nil, fmt.Errorf("tiandy: no network interfaces readable")
	}
	return []byte(b.String()), nil
}

// sessionDigest = UPPER(sha256(user+pass)) then iterations× UPPER(sha256(prev+key)).
func sessionDigest(user, secret, key string, iterations int) string {
	up := func(sum [32]byte) string { return strings.ToUpper(hex.EncodeToString(sum[:])) }
	a := up(sha256.Sum256([]byte(user + secret)))
	for i := 0; i < iterations; i++ {
		a = up(sha256.Sum256([]byte(a + key)))
	}
	return a
}

func ts() string { return strconv.FormatInt(time.Now().UnixMilli(), 10) }

// xmlField returns the text of the first <tag ...>...</tag> in b (no namespace).
func xmlField(b []byte, tag string) string {
	s := string(b)
	// Fast exact open tag check first.
	open := "<" + tag + ">"
	closeTag := "</" + tag + ">"
	if i := strings.Index(s, open); i >= 0 {
		i += len(open)
		if j := strings.Index(s[i:], closeTag); j >= 0 {
			return strings.TrimSpace(s[i : i+j])
		}
	}
	// Fallback when tag carries attributes (e.g. <maxFrameRate opt="25,20">25</maxFrameRate>).
	prefix := "<" + tag + " "
	if i := strings.Index(s, prefix); i >= 0 {
		gt := strings.IndexByte(s[i:], '>')
		if gt >= 0 && s[i+gt-1] != '/' {
			start := i + gt + 1
			if j := strings.Index(s[start:], closeTag); j >= 0 {
				return strings.TrimSpace(s[start : start+j])
			}
		}
	}
	return ""
}

// extractElement returns the whole <tag ...>...</tag> substring (inclusive),
// used to lift a <NetworkInterface> out of one response into a synthesized list.
func extractElement(b []byte, tag string) string {
	s := string(b)
	start := strings.Index(s, "<"+tag)
	if start < 0 {
		return ""
	}
	end := strings.Index(s[start:], "</"+tag+">")
	if end < 0 {
		return ""
	}
	return s[start : start+end+len("</"+tag+">")]
}

func xmlEscape(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&apos;")
	return r.Replace(s)
}

func truncate(b []byte) string {
	if len(b) > 200 {
		return string(b[:200]) + "..."
	}
	return string(b)
}
