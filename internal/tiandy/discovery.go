package tiandy

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/proxy"
)

var (
	// shortNumericRTSPRe matches Tiandy IPC short paths like "/1/1", "/1/2", "/2/1".
	shortNumericRTSPRe = regexp.MustCompile(`^/(\d+)/(\d+)$`)
	// camChannelQueryRe matches Dahua/Tiandy NVR "?channel=<N>" query parameters.
	camChannelQueryRe = regexp.MustCompile(`(?i)(?:^|[?&])channel=(\d+)`)
)

// ProbeInfo summarizes an unauthenticated HTTP banner/auth probe against a
// candidate Tiandy IP camera or NVR.
type ProbeInfo struct {
	IsTiandy  bool
	Vendor    string
	AuthMode  string // "session" | "digest" | ""
	AuthRealm string
	Theme     string
	Port      int
}

// ProbeHTTPBanner performs deterministic, unauthenticated Tiandy fingerprinting
// over HTTP (typically port 80, or 8081 for legacy TC-R3440 NVRs):
//  1. Rejects Seetong/Topsee immediately (`Server: TpseeCAM` or gSOAP 500).
//  2. GET /conf/conf.js (UTF-8 BOM stripped) -> checks `"tiandy"` theme marker
//     (verified on both 2022-2024 NVSS_V26.x and 2025 Tiandy firmware).
//  3. GET /CGI/Security/SessionCheck?timeStamp=1 ->
//     * HTTP 200 <SessionCheck> -> IsTiandy=true, AuthMode="session"
//     * HTTP 401 WWW-Authenticate: Digest ... realm="CGI" -> IsTiandy=true, AuthMode="digest"
//  4. Secondary check GET /ISAPI/Security/userCheck?timeStamp=1 for Digest realm="CGI".
func ProbeHTTPBanner(ctx context.Context, host string, port int, timeout time.Duration, dialFns ...func(ctx context.Context, network, addr string) (net.Conn, error)) (ProbeInfo, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if port <= 0 {
		port = DefaultHTTPPort
	}
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	var dialFn func(ctx context.Context, network, addr string) (net.Conn, error)
	if len(dialFns) > 0 {
		dialFn = dialFns[0]
	}

	tr := proxy.HTTPTransportWithTimeout(nil, timeout)
	if dialFn != nil {
		tr.DialContext = dialFn
	}
	httpCl := &http.Client{Timeout: timeout, Transport: tr}
	defer httpCl.CloseIdleConnections()

	base := "http://" + net.JoinHostPort(strings.TrimSpace(host), strconv.Itoa(port))
	info := ProbeInfo{Port: port}

	doGet := func(path string) ([]byte, http.Header, int, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+path, nil)
		if err != nil {
			return nil, nil, 0, err
		}
		req.Header.Set("If-Modified-Since", "0")
		resp, err := httpCl.Do(req)
		if err != nil {
			return nil, nil, 0, err
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 32*1024))
		return stripUTF8BOM(b), resp.Header, resp.StatusCode, nil
	}

	// Step 1: /conf/conf.js (unauthenticated web config carrying theme: "tiandy").
	confBody, confHdr, confStatus, err := doGet("/conf/conf.js")
	if err != nil {
		return info, err
	}
	srvLow := strings.ToLower(confHdr.Get("Server"))
	if strings.Contains(srvLow, "tpseecam") || strings.Contains(srvLow, "gsoap") {
		return info, nil
	}
	if confStatus == http.StatusOK {
		lowConf := strings.ToLower(string(confBody))
		if strings.Contains(lowConf, "tiandy") {
			info.IsTiandy = true
			info.Vendor = "Tiandy"
			info.Theme = "tiandy"
		}
	}

	// Step 2: /CGI/Security/SessionCheck?timeStamp=1 (distinguishes Session vs Digest).
	scBody, scHdr, scStatus, err := doGet("/CGI/Security/SessionCheck?timeStamp=1")
	if err != nil {
		if info.IsTiandy {
			return info, nil
		}
		return info, err
	}
	if scSrv := strings.ToLower(scHdr.Get("Server")); strings.Contains(scSrv, "tpseecam") {
		return ProbeInfo{Port: port}, nil
	}
	if scStatus == http.StatusOK {
		if xmlField(scBody, "session") != "" && xmlField(scBody, "key") != "" {
			info.IsTiandy = true
			info.Vendor = "Tiandy"
			info.AuthMode = "session"
			return info, nil
		}
	}
	if scStatus == http.StatusUnauthorized {
		if ch, ok := parseBestChallenge(scHdr.Values("WWW-Authenticate")); ok {
			info.AuthRealm = ch.Realm
			if strings.EqualFold(ch.Realm, "CGI") {
				info.IsTiandy = true
				info.Vendor = "Tiandy"
				info.AuthMode = "digest"
				return info, nil
			}
		}
	}

	// Step 3: Fallback check /ISAPI/Security/userCheck?timeStamp=1 for realm="CGI".
	_, ucHdr, ucStatus, ucErr := doGet("/ISAPI/Security/userCheck?timeStamp=1")
	if ucErr == nil && ucStatus == http.StatusUnauthorized {
		if ch, ok := parseBestChallenge(ucHdr.Values("WWW-Authenticate")); ok {
			info.AuthRealm = ch.Realm
			if strings.EqualFold(ch.Realm, "CGI") {
				info.IsTiandy = true
				info.Vendor = "Tiandy"
				info.AuthMode = "digest"
				return info, nil
			}
		}
	}

	if info.IsTiandy && info.AuthMode == "" {
		info.AuthMode = "digest"
	}
	return info, nil
}

// IsTiandyRTSPPath reports whether rawURL or path matches Tiandy's RTSP live
// conventions:
//   - /1/1?transmode=unicast&profile=vaom (TC-C130N / TC-C131N)
//   - /1/1?transmode=unicast&profile=vam  (TC-C14XN)
//   - Any path carrying query params profile=vaom, profile=vam, or transmode=unicast
//   - Short numeric channel/stream path ^/\d+/\d+$ (e.g. /1/1, /1/2)
func IsTiandyRTSPPath(s string) bool {
	raw := strings.TrimSpace(s)
	if raw == "" {
		return false
	}
	low := strings.ToLower(raw)
	if strings.Contains(low, "profile=vaom") || strings.Contains(low, "profile=vam") || strings.Contains(low, "transmode=unicast") {
		return true
	}
	cleanPath := extractCleanPath(raw)
	return shortNumericRTSPRe.MatchString(cleanPath)
}

// ParseChannelFromRTSP extracts the 1-based channel number from a Tiandy RTSP
// URL or path:
//   - /<ch>/<stream>?transmode=unicast&profile=vaom|vam -> ch (1-based)
//   - /<ch>/<stream>                                    -> ch (1-based)
//   - /cam/realmonitor?channel=<ch>&subtype=<s>         -> ch (1-based)
//   - /cam/playback?channel=<ch>&...                    -> ch (1-based)
func ParseChannelFromRTSP(rawURL, path string) (int, bool) {
	for _, candidate := range []string{path, rawURL} {
		cand := strings.TrimSpace(candidate)
		if cand == "" {
			continue
		}
		cleanPath := extractCleanPath(cand)
		if m := shortNumericRTSPRe.FindStringSubmatch(cleanPath); len(m) >= 2 {
			if ch, err := strconv.Atoi(m[1]); err == nil && ch > 0 {
				return ch, true
			}
		}
		lowPath := strings.ToLower(cleanPath)
		if strings.HasPrefix(lowPath, "/cam/realmonitor") || strings.HasPrefix(lowPath, "/cam/playback") {
			if m := camChannelQueryRe.FindStringSubmatch(cand); len(m) >= 2 {
				if ch, err := strconv.Atoi(m[1]); err == nil && ch > 0 {
					return ch, true
				}
			}
		}
	}
	return 0, false
}

func extractCleanPath(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if strings.Contains(s, "://") {
		if u, err := url.Parse(s); err == nil {
			s = u.Path
		}
	}
	if idx := strings.IndexAny(s, "?#"); idx >= 0 {
		s = s[:idx]
	}
	if s != "" && !strings.HasPrefix(s, "/") {
		s = "/" + s
	}
	return s
}

// BuildRTSPLivePath builds the Tiandy RTSP live path for a 1-based channel and
// 0-based stream (0=main, 1=sub, 2=third):
//   - Standalone IPC (isNVR=false): /<ch1>/<stream+1>?transmode=unicast&profile=vaom
//   - NVR (isNVR=true):             /cam/realmonitor?channel=<ch1>&subtype=<stream>
func BuildRTSPLivePath(isNVR bool, channel1Based, stream int) string {
	if channel1Based <= 0 {
		channel1Based = 1
	}
	if stream < 0 {
		stream = 0
	}
	if stream > 2 {
		stream = 2
	}
	if isNVR {
		return fmt.Sprintf("/cam/realmonitor?channel=%d&subtype=%d", channel1Based, stream)
	}
	return fmt.Sprintf("/%d/%d?transmode=unicast&profile=vaom", channel1Based, stream+1)
}

// BuildRTSPLiveURL builds a full Tiandy RTSP live stream URL.
func BuildRTSPLiveURL(host string, port int, user, secret string, isNVR bool, channel1Based, stream int) string {
	if port <= 0 {
		port = DefaultRTSPPort
	}
	pathAndQuery := BuildRTSPLivePath(isNVR, channel1Based, stream)
	pathOnly, rawQuery, _ := strings.Cut(pathAndQuery, "?")
	u := &url.URL{
		Scheme:   "rtsp",
		Host:     net.JoinHostPort(strings.TrimSpace(host), strconv.Itoa(port)),
		Path:     pathOnly,
		RawQuery: rawQuery,
	}
	if user != "" {
		u.User = url.UserPassword(user, secret)
	}
	return u.String()
}
