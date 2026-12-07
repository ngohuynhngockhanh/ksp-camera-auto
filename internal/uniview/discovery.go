package uniview

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var (
	univiewUnicastRe = regexp.MustCompile(`(?i)/unicast/c(\d+)/s(\d+)/live`)
	univiewReplayRe  = regexp.MustCompile(`(?i)/c(\d+)/b(\d+)/e(\d+)/replay`)
	univiewIPCMediaRe = regexp.MustCompile(`(?i)^/media/video([123])(?:$|[/?#])`)
)

// ProbeInfo summarizes an unauthenticated HTTP/HTTPS LAPI V1.0 probe result.
type ProbeInfo struct {
	IsUniview       bool
	Vendor          string
	Model           string
	SerialNumber    string
	FirmwareVersion string
	DeviceName      string
	MAC             string
	AuthRequired    bool
	AuthRealm       string
	AuthAlgorithm   string
	HTTPS           bool
}

// ProbeLAPIHTTP probes http(s)://<host>:<port>/LAPI/V1.0/System/DeviceBasicInfo
// without credentials to detect Uniview / Uniarch devices on the LAN.
//
// Detection criteria:
//   - HTTP 200 containing a valid LAPI Envelope -> confirmed Uniview + identity extracted.
//   - HTTP 401 with WWW-Authenticate: Digest where either the realm/body identifies
//     Uniview/Uniarch/LAPI OR GET / web banner mentions Uniview/Uniarch/EZView/LAPI
//     (and rejects known Hikvision/Dahua/Axis realms).
func ProbeLAPIHTTP(ctx context.Context, host string, port int, timeout time.Duration, dialFns ...func(ctx context.Context, network, addr string) (net.Conn, error)) (ProbeInfo, error) {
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
	scheme := "http"
	if port == DefaultHTTPSPort {
		scheme = "https"
	}
	httpCl := &http.Client{
		Timeout:   timeout,
		Transport: buildHTTPTransport(timeout, dialFn),
	}
	defer httpCl.CloseIdleConnections()

	base := scheme + "://" + net.JoinHostPort(strings.TrimSpace(host), strconv.Itoa(port))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+digestPrefetchPath, nil)
	if err != nil {
		return ProbeInfo{}, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := httpCl.Do(req)
	if err != nil {
		return ProbeInfo{}, err
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 32*1024))
	_ = resp.Body.Close()

	info := ProbeInfo{
		HTTPS: scheme == "https" || (resp.Request != nil && resp.Request.URL != nil && resp.Request.URL.Scheme == "https"),
	}

	// Case 1: Unauthenticated HTTP 200 with LAPI Envelope.
	if resp.StatusCode == http.StatusOK {
		var env Envelope
		trimmed := bytes.TrimSpace(body)
		if len(trimmed) > 0 && trimmed[0] == '{' && json.Unmarshal(trimmed, &env) == nil &&
			(bytes.Contains(trimmed, []byte(`"Response"`)) || len(env.Response.Data) > 0) {
			var dev DeviceBasicInfo
			_ = json.Unmarshal(env.Response.Data, &dev)
			info.IsUniview = true
			info.Vendor = firstNonEmpty(dev.Manufacturer, "Uniview")
			info.Model = dev.DeviceModel
			info.SerialNumber = dev.SerialNumber
			info.FirmwareVersion = dev.FirmwareVersion
			info.DeviceName = dev.DeviceName
			info.MAC = dev.MAC
			return info, nil
		}
		return info, nil
	}

	// Case 2: HTTP 401 with Digest challenge on /LAPI/V1.0/System/DeviceBasicInfo.
	if resp.StatusCode == http.StatusUnauthorized {
		ch, hasDigest := SelectBestChallenge(resp.Header.Values("WWW-Authenticate"))
		if !hasDigest {
			return info, nil
		}
		info.AuthRequired = true
		info.AuthRealm = ch.Realm
		info.AuthAlgorithm = canonicalDigestAlgorithmHeader(ch.Algorithm)

		realmLow := strings.ToLower(ch.Realm)
		srvLow := strings.ToLower(resp.Header.Get("Server"))
		bodyLow := strings.ToLower(string(body))

		// Reject obvious non-Uniview Digest realms immediately.
		for _, foreign := range []string{"hikvision", "ds-", "dahua", "dh-", "axis", "bosch", "vivotek", "hanwha"} {
			if strings.Contains(realmLow, foreign) || strings.Contains(srvLow, foreign) {
				return info, nil
			}
		}

		// Positive signals directly from the 401 response.
		if containsUniviewSignature(realmLow) || containsUniviewSignature(srvLow) ||
			strings.Contains(bodyLow, `"responseurl"`) || strings.Contains(bodyLow, `"/lapi/v1.0/`) ||
			containsUniviewSignature(bodyLow) {
			info.IsUniview = true
			info.Vendor = "Uniview"
			return info, nil
		}

		// Secondary confirmation: inspect GET / HTML banner for Uniview/Uniarch/LAPI markers.
		rootReq, rerr := http.NewRequestWithContext(ctx, http.MethodGet, base+"/", nil)
		if rerr == nil {
			if rootResp, doErr := httpCl.Do(rootReq); doErr == nil {
				rootBody, _ := io.ReadAll(io.LimitReader(rootResp.Body, 32*1024))
				_ = rootResp.Body.Close()
				rootLow := strings.ToLower(string(rootBody) + " " + rootResp.Header.Get("Server"))
				if containsUniviewSignature(rootLow) {
					info.IsUniview = true
					info.Vendor = "Uniview"
					return info, nil
				}
			}
		}
	}
	return info, nil
}

func containsUniviewSignature(lower string) bool {
	for _, sig := range []string{
		"uniview", "uniarch", "ezview", "ezstation", "unv", "lapi",
		"ipc212", "ipc361", "ipc232", "nvr301", "nvr302", "nvr501", "uac-",
	} {
		if strings.Contains(lower, sig) {
			return true
		}
	}
	return false
}

// IsUniviewRTSPPath reports whether rawURL or path matches a Uniview / Uniarch
// RTSP live or playback convention:
//   - Standalone IPC: /media/video1, /media/video2, /media/video3
//   - NVR live:       /unicast/c<N>/s<S>/live
//   - Replay:         /c<N>/b<unixStart>/e<unixEnd>/replay
func IsUniviewRTSPPath(s string) bool {
	p := extractPath(s)
	if p == "" {
		return false
	}
	return univiewUnicastRe.MatchString(p) || univiewReplayRe.MatchString(p) || univiewIPCMediaRe.MatchString(p)
}

// ParseChannelFromRTSP extracts the 1-based channel number from a Uniview RTSP
// URL or path (/unicast/c<N>/s<S>/live, /c<N>/b.../e.../replay, or /media/video[123] -> 1).
func ParseChannelFromRTSP(rawURL, path string) (int, bool) {
	for _, candidate := range []string{path, rawURL} {
		p := extractPath(candidate)
		if p == "" {
			continue
		}
		if m := univiewUnicastRe.FindStringSubmatch(p); len(m) >= 2 {
			if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
				return n, true
			}
		}
		if m := univiewReplayRe.FindStringSubmatch(p); len(m) >= 2 {
			if n, err := strconv.Atoi(m[1]); err == nil {
				if n == 0 {
					return 1, true
				}
				if n > 0 {
					return n, true
				}
			}
		}
		if univiewIPCMediaRe.MatchString(p) {
			return 1, true
		}
	}
	return 0, false
}

func extractPath(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if strings.Contains(s, "://") {
		if u, err := url.Parse(s); err == nil {
			return u.Path
		}
	}
	if idx := strings.IndexAny(s, "?#"); idx >= 0 {
		s = s[:idx]
	}
	if !strings.HasPrefix(s, "/") {
		s = "/" + s
	}
	return s
}

// BuildRTSPLivePath constructs the Uniview RTSP live path:
//   - NVR (isNVR=true): /unicast/c<channel1Based>/s<stream>/live (s0=main, s1=sub, s2=third)
//   - IPC (isNVR=false): /media/video1 (main), /media/video2 (sub), /media/video3 (third)
func BuildRTSPLivePath(isNVR bool, channel1Based, stream int) string {
	if stream < 0 {
		stream = 0
	}
	if stream > 2 {
		stream = 2
	}
	if isNVR {
		if channel1Based <= 0 {
			channel1Based = 1
		}
		return fmt.Sprintf("/unicast/c%d/s%d/live", channel1Based, stream)
	}
	return fmt.Sprintf("/media/video%d", stream+1)
}

// BuildRTSPLiveURL constructs a full Uniview RTSP live URL.
func BuildRTSPLiveURL(host string, rtspPort int, user, secret string, isNVR bool, channel1Based, stream int) string {
	if rtspPort <= 0 {
		rtspPort = DefaultRTSPPort
	}
	u := &url.URL{
		Scheme: "rtsp",
		Host:   net.JoinHostPort(strings.TrimSpace(host), strconv.Itoa(rtspPort)),
		Path:   BuildRTSPLivePath(isNVR, channel1Based, stream),
	}
	if user != "" {
		u.User = url.UserPassword(user, secret)
	}
	return u.String()
}

// BuildRTSPPlaybackURL builds the Uniview RTSP replay URL:
//
//	rtsp://<user>:<pass>@<host>:<port>/c<lapiCh>/b<unixStart>/e<unixEnd>/replay
func BuildRTSPPlaybackURL(host string, rtspPort int, user, secret string, lapiCh int, start, end time.Time) string {
	if rtspPort <= 0 {
		rtspPort = DefaultRTSPPort
	}
	if lapiCh < 0 {
		lapiCh = 0
	}
	u := &url.URL{
		Scheme: "rtsp",
		Host:   net.JoinHostPort(strings.TrimSpace(host), strconv.Itoa(rtspPort)),
		Path:   fmt.Sprintf("/c%d/b%d/e%d/replay", lapiCh, start.Unix(), end.Unix()),
	}
	if user != "" {
		u.User = url.UserPassword(user, secret)
	}
	return u.String()
}
