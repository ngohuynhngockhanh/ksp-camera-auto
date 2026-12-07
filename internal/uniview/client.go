// Package uniview implements a 100% pure-Go (CGO_ENABLED=0, stdlib-only) client
// for Uniview (UNV) and Uniarch IP cameras and NVRs over the LAPI V1.0 JSON/HTTP
// protocol (RFC 2617/7616 MD5 + SHA-256 Digest) and RTSP playback/live streams.
//
// Channel Numbering Invariant:
//   - Standalone IPCs (IPC212*, IPC361*, Uniarch IPC-*) expose channel ID 0
//     (/LAPI/V1.0/Channels/0/...).
//   - NVRs (NVR301*, NVR302*, NVR501*, Uniarch NVR-*) expose 1-based channel IDs
//     1..N (/LAPI/V1.0/Channels/1/...).
//
// Client auto-detects and caches the device's channel base (0 vs 1) on first
// access, with a one-shot 0 -> 1 fallback when /Channels/0/... returns HTTP 404.
package uniview

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/proxy"
)

const (
	DefaultHTTPPort  = 80
	DefaultHTTPSPort = 443
	DefaultRTSPPort  = 554
)

// Sentinel errors mapped by internal/camera onto canonical HTTP status codes.
var (
	ErrAuthFailed      = errors.New("uniview: authentication failed")
	ErrAccountLocked   = errors.New("uniview: user account temporarily locked")
	ErrAuthorityDenied = errors.New("uniview: authority denied")
	ErrInvalidParam    = errors.New("uniview: invalid parameter")
	ErrUnsupported     = errors.New("uniview: operation unsupported")
)

// Envelope is the canonical Uniview LAPI V1.0 JSON response wrapper.
type Envelope struct {
	Response ResponseBody `json:"Response"`
}

// ResponseBody holds the LAPI V1.0 status header and payload Data.
type ResponseBody struct {
	ResponseURL     string          `json:"ResponseURL"`
	CreatedID       int             `json:"CreatedID"`
	ResponseCode    int             `json:"ResponseCode"`
	SubResponseCode int             `json:"SubResponseCode"`
	ResponseString  string          `json:"ResponseString"`
	StatusCode      int             `json:"StatusCode"`
	StatusString    string          `json:"StatusString"`
	Data            json.RawMessage `json:"Data"`
}

// FlexInt unmarshals JSON numbers (int or integral float) as well as numeric strings.
type FlexInt int

func (f *FlexInt) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) == 0 || bytes.Equal(b, []byte("null")) {
		*f = 0
		return nil
	}
	if b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		s = strings.TrimSpace(s)
		if s == "" {
			*f = 0
			return nil
		}
		if n, err := strconv.Atoi(s); err == nil {
			*f = FlexInt(n)
			return nil
		}
		if fv, err := strconv.ParseFloat(s, 64); err == nil {
			*f = FlexInt(int(fv))
			return nil
		}
		return fmt.Errorf("uniview: invalid int string %q", s)
	}
	var n int
	if err := json.Unmarshal(b, &n); err == nil {
		*f = FlexInt(n)
		return nil
	}
	var fv float64
	if err := json.Unmarshal(b, &fv); err == nil {
		*f = FlexInt(int(fv))
		return nil
	}
	return fmt.Errorf("uniview: invalid int value %q", string(b))
}

// FlexInt64 unmarshals JSON int64, integral floats, or numeric strings.
type FlexInt64 int64

func (f *FlexInt64) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) == 0 || bytes.Equal(b, []byte("null")) {
		*f = 0
		return nil
	}
	if b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		s = strings.TrimSpace(s)
		if s == "" {
			*f = 0
			return nil
		}
		if n, err := strconv.ParseInt(s, 10, 64); err == nil {
			*f = FlexInt64(n)
			return nil
		}
		if fv, err := strconv.ParseFloat(s, 64); err == nil {
			*f = FlexInt64(int64(fv))
			return nil
		}
		return fmt.Errorf("uniview: invalid int64 string %q", s)
	}
	var n int64
	if err := json.Unmarshal(b, &n); err == nil {
		*f = FlexInt64(n)
		return nil
	}
	var fv float64
	if err := json.Unmarshal(b, &fv); err == nil {
		*f = FlexInt64(int64(fv))
		return nil
	}
	return fmt.Errorf("uniview: invalid int64 value %q", string(b))
}

// FlexBool unmarshals JSON booleans, 0/1 numbers, or "0"/"1"/"true"/"false" strings.
type FlexBool bool

func (f *FlexBool) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) == 0 || bytes.Equal(b, []byte("null")) {
		*f = false
		return nil
	}
	if b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		switch strings.ToLower(strings.TrimSpace(s)) {
		case "1", "true", "yes", "on", "enable", "enabled":
			*f = true
		default:
			*f = false
		}
		return nil
	}
	var bv bool
	if err := json.Unmarshal(b, &bv); err == nil {
		*f = FlexBool(bv)
		return nil
	}
	var n float64
	if err := json.Unmarshal(b, &n); err == nil {
		*f = FlexBool(n != 0)
		return nil
	}
	return fmt.Errorf("uniview: invalid bool value %q", string(b))
}

// FlexString unmarshals either a JSON string or a JSON number into a string.
type FlexString string

func (f *FlexString) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) == 0 || bytes.Equal(b, []byte("null")) {
		*f = ""
		return nil
	}
	if b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		*f = FlexString(s)
		return nil
	}
	*f = FlexString(string(b))
	return nil
}

// Client manages HTTP/HTTPS LAPI V1.0 and RTSP interactions with one Uniview or
// Uniarch IP camera or NVR.
type Client struct {
	host     string
	port     int
	rtspPort int
	timeout  time.Duration

	mu           sync.Mutex
	scheme       string
	username     string
	secret       string
	dialFn       func(ctx context.Context, network, addr string) (net.Conn, error)
	digestRT     *digestTransport
	httpClient   *http.Client
	chBase       int  // -1 unknown, 0 standalone IPC, 1 NVR
	isNVR        bool
	nvrHint      bool
	basicInfo       *DeviceBasicInfo
	recSchedPath    string // cached "/Record/Schedule" or "/Storage/Schedule/Record"
	privacyMaskPath string // cached "/Media/PrivacyMask", "/Media/Video/PrivacyMask", or "/Media/Cover"
}

// New constructs a pure-Go Uniview LAPI V1.0 Client. No network I/O occurs
// until the first method call.
func New(host string, port int, username, secret string, timeout time.Duration) *Client {
	if port <= 0 || port == DefaultRTSPPort {
		port = DefaultHTTPPort
	}
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	scheme := "http"
	if port == DefaultHTTPSPort {
		scheme = "https"
	}
	baseTr := buildHTTPTransport(timeout, nil)
	dt := newDigestTransport(baseTr, strings.TrimSpace(username), secret)
	c := &Client{
		host:       strings.TrimSpace(host),
		port:       port,
		rtspPort:   DefaultRTSPPort,
		timeout:    timeout,
		scheme:     scheme,
		username:   strings.TrimSpace(username),
		secret:     secret,
		digestRT:   dt,
		httpClient: &http.Client{Timeout: timeout, Transport: dt},
		chBase:     -1,
	}
	return c
}

func buildHTTPTransport(timeout time.Duration, dialFn func(ctx context.Context, network, addr string) (net.Conn, error)) *http.Transport {
	tr := proxy.HTTPTransportWithTimeout(nil, timeout)
	if dialFn != nil {
		tr.DialContext = dialFn
	}
	if tr.TLSClientConfig == nil {
		tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec // self-signed camera certs
	} else {
		cp := tr.TLSClientConfig.Clone()
		cp.InsecureSkipVerify = true //nolint:gosec // self-signed camera certs
		tr.TLSClientConfig = cp
	}
	return tr
}

// SetDialContext installs a custom TCP dialer (e.g. outbound SOCKS5/HTTP proxy).
func (c *Client) SetDialContext(dialFn func(ctx context.Context, network, addr string) (net.Conn, error)) {
	if c == nil || dialFn == nil {
		return
	}
	c.mu.Lock()
	c.dialFn = dialFn
	tr := buildHTTPTransport(c.timeout, dialFn)
	c.digestRT.setBase(tr)
	c.httpClient = &http.Client{Timeout: c.timeout, Transport: c.digestRT}
	c.mu.Unlock()
}

// SetRTSPPort overrides the RTSP port used for live and playback URLs.
func (c *Client) SetRTSPPort(port int) {
	if c == nil || port <= 0 || port > 65535 {
		return
	}
	c.mu.Lock()
	c.rtspPort = port
	c.mu.Unlock()
}

// RTSPPort returns the active RTSP port (default 554).
func (c *Client) RTSPPort() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.rtspPort <= 0 {
		return DefaultRTSPPort
	}
	return c.rtspPort
}

// SetNVRHint informs channel auto-detection that this device is an NVR (1-based
// channels 1..N) or an NVR channel entry.
func (c *Client) SetNVRHint(isNVR bool) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.nvrHint = isNVR
	if isNVR {
		c.chBase = 1
		c.isNVR = true
	}
	c.mu.Unlock()
}

// SetUseHTTPS forces HTTP or HTTPS transport scheme.
func (c *Client) SetUseHTTPS(useHTTPS bool) {
	if c == nil {
		return
	}
	c.mu.Lock()
	if useHTTPS {
		c.scheme = "https"
	} else {
		c.scheme = "http"
	}
	c.digestRT.resetChallenges()
	c.mu.Unlock()
}

// IsNVR reports whether the device was detected or hinted to be an NVR.
func (c *Client) IsNVR() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.isNVR || c.chBase == 1
}

// ChannelBase returns the cached channel base (-1 unknown, 0 IPC, 1 NVR).
func (c *Client) ChannelBase() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.chBase
}

// Close releases idle HTTP connections.
func (c *Client) Close() error {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	cl := c.httpClient
	c.mu.Unlock()
	if cl != nil {
		cl.CloseIdleConnections()
	}
	return nil
}

func (c *Client) baseURL() string {
	c.mu.Lock()
	scheme := c.scheme
	c.mu.Unlock()
	return scheme + "://" + net.JoinHostPort(c.host, strconv.Itoa(c.port))
}

func (c *Client) credentials() (string, string) {
	c.mu.Lock()
	u, s := c.username, c.secret
	c.mu.Unlock()
	return u, s
}

func (c *Client) updateCredentials(user, secret string) {
	c.mu.Lock()
	if user != "" {
		c.username = user
	}
	c.secret = secret
	c.digestRT.setCredentials(c.username, c.secret)
	c.mu.Unlock()
}

// ResolveChannelBase determines and caches whether this device uses 0-based
// standalone IPC channels (/LAPI/V1.0/Channels/0/...) or 1-based NVR channels
// (/LAPI/V1.0/Channels/1..N/...).
func (c *Client) ResolveChannelBase(ctx context.Context) int {
	c.mu.Lock()
	if c.chBase >= 0 {
		b := c.chBase
		c.mu.Unlock()
		return b
	}
	if c.nvrHint {
		c.chBase = 1
		c.isNVR = true
		c.mu.Unlock()
		return 1
	}
	c.mu.Unlock()

	// Step 1: Inspect DeviceBasicInfo model/type.
	if info, err := c.GetDeviceBasicInfo(ctx); err == nil {
		if looksLikeNVRModel(info.DeviceModel) || looksLikeNVRModel(info.DeviceType) {
			c.mu.Lock()
			c.chBase = 1
			c.isNVR = true
			c.mu.Unlock()
			return 1
		}
	}

	// Step 2: Check /LAPI/V1.0/Channels/System/ChannelDetailInfos (NVR multi-channel roster).
	if chs, err := c.GetChannelDetailInfos(ctx); err == nil && len(chs) > 0 {
		for _, ch := range chs {
			if ch.ID >= 1 {
				c.mu.Lock()
				c.chBase = 1
				c.isNVR = true
				c.mu.Unlock()
				return 1
			}
		}
	}

	c.mu.Lock()
	if c.chBase < 0 {
		c.chBase = 0
		c.isNVR = false
	}
	b := c.chBase
	c.mu.Unlock()
	return b
}

func looksLikeNVRModel(model string) bool {
	u := strings.ToUpper(strings.TrimSpace(model))
	if u == "" {
		return false
	}
	return strings.HasPrefix(u, "NVR") || strings.Contains(u, "NVR-") ||
		strings.Contains(u, "NVR30") || strings.Contains(u, "NVR50") ||
		strings.Contains(u, "XVR") || strings.Contains(u, "DVR")
}

// LAPIChannel converts a 0-based kspcam channel index into the device's LAPI
// channel ID (0 on standalone IPC, ch0+1 on NVR).
func (c *Client) LAPIChannel(ctx context.Context, ch0 int) int {
	if ch0 < 0 {
		ch0 = 0
	}
	if c.ResolveChannelBase(ctx) == 1 {
		return ch0 + 1
	}
	return ch0
}

// mapLAPIError converts HTTP status + LAPI envelope codes/messages into typed
// sentinel errors.
func mapLAPIError(op string, httpStatus int, env *Envelope, rawBody string) error {
	var code, subCode, statusCode int
	var msg string
	if env != nil {
		code = env.Response.ResponseCode
		subCode = env.Response.SubResponseCode
		statusCode = env.Response.StatusCode
		parts := make([]string, 0, 2)
		if s := strings.TrimSpace(env.Response.ResponseString); s != "" {
			parts = append(parts, s)
		}
		if s := strings.TrimSpace(env.Response.StatusString); s != "" && !strings.EqualFold(s, env.Response.ResponseString) {
			parts = append(parts, s)
		}
		msg = strings.Join(parts, "; ")
	}

	// Success fast-path: HTTP 2xx with zero LAPI ResponseCode & StatusCode is OK.
	if httpStatus >= 200 && httpStatus < 300 && code == 0 && statusCode == 0 {
		return nil
	}

	// Only inspect error message text (or rawBody when no envelope was decoded)
	// so benign Data payload fields like "LoginLockEnabled" never trigger errors.
	errText := msg
	if env == nil || errText == "" {
		errText = rawBody
	}
	low := strings.ToLower(errText)

	// Account lockout detection (never confuse with generic 401 retryable error).
	if strings.Contains(low, "lock") || subCode == 1011 || subCode == 1012 || code == 1011 {
		return fmt.Errorf("uniview %s: %w (http=%d code=%d sub=%d msg=%q)", op, ErrAccountLocked, httpStatus, code, subCode, msg)
	}

	if httpStatus == http.StatusUnauthorized || code == 401 || statusCode == 401 {
		return fmt.Errorf("uniview %s: %w (http=%d code=%d msg=%q)", op, ErrAuthFailed, httpStatus, code, msg)
	}

	if httpStatus == http.StatusForbidden || code == 403 || statusCode == 403 || code == 1020 || statusCode == 1020 ||
		strings.Contains(low, "no permission") || strings.Contains(low, "authority") || strings.Contains(low, "permission denied") || strings.Contains(low, "forbidden") {
		return fmt.Errorf("uniview %s: %w (http=%d code=%d msg=%q)", op, ErrAuthorityDenied, httpStatus, code, msg)
	}

	if httpStatus == http.StatusNotFound || httpStatus == http.StatusMethodNotAllowed || httpStatus == http.StatusNotImplemented ||
		code == 404 || code == 405 || code == 501 || code == 1003 || statusCode == 404 || statusCode == 501 || statusCode == 1003 ||
		strings.Contains(low, "not support") || strings.Contains(low, "unsupported") || strings.Contains(low, "not exist") || strings.Contains(low, "not found") {
		return fmt.Errorf("uniview %s: %w (http=%d code=%d msg=%q)", op, ErrUnsupported, httpStatus, code, msg)
	}

	if httpStatus == http.StatusBadRequest || code == 400 || code == 1002 || code == 1004 || statusCode == 400 || statusCode == 1002 || statusCode == 1004 ||
		strings.Contains(low, "invalid param") || strings.Contains(low, "param error") || strings.Contains(low, "bad request") || strings.Contains(low, "illegal param") {
		return fmt.Errorf("uniview %s: %w (http=%d code=%d msg=%q)", op, ErrInvalidParam, httpStatus, code, msg)
	}

	if httpStatus >= 400 || code != 0 || statusCode != 0 {
		return fmt.Errorf("uniview %s failed (http=%d code=%d status=%d msg=%q)", op, httpStatus, code, statusCode, msg)
	}
	return nil
}

func shouldAutoUpgradeHTTPS(scheme string, httpStatus int, body []byte, reqErr error) bool {
	if scheme != "http" {
		return false
	}
	if reqErr != nil {
		low := strings.ToLower(reqErr.Error())
		if strings.Contains(low, "http response to https") || strings.Contains(low, "malformed http response") {
			return true
		}
		return false
	}
	if httpStatus == http.StatusBadRequest {
		low := strings.ToLower(string(body))
		if strings.Contains(low, "https") && (strings.Contains(low, "plain http") || strings.Contains(low, "sent to https")) {
			return true
		}
	}
	return false
}

// doRaw performs an HTTP/HTTPS LAPI request and returns status, headers, and body.
// Automatically upgrades HTTP -> HTTPS once if the target demands HTTPS.
func (c *Client) doRaw(ctx context.Context, method, path string, reqBody []byte, accept string) (int, http.Header, []byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	for attempt := 0; attempt < 2; attempt++ {
		c.mu.Lock()
		scheme := c.scheme
		cl := c.httpClient
		c.mu.Unlock()

		fullURL := scheme + "://" + net.JoinHostPort(c.host, strconv.Itoa(c.port)) + path
		var bodyReader io.Reader
		if reqBody != nil {
			bodyReader = bytes.NewReader(reqBody)
		}
		req, err := http.NewRequestWithContext(ctx, method, fullURL, bodyReader)
		if err != nil {
			return 0, nil, nil, fmt.Errorf("uniview %s %s: %w", method, path, err)
		}
		req.Header.Set("Content-Type", "application/json")
		if accept != "" {
			req.Header.Set("Accept", accept)
		} else {
			req.Header.Set("Accept", "application/json")
		}

		resp, err := cl.Do(req)
		if err != nil {
			if attempt == 0 && shouldAutoUpgradeHTTPS(scheme, 0, nil, err) {
				c.SetUseHTTPS(true)
				continue
			}
			return 0, nil, nil, fmt.Errorf("uniview %s %s: %w", method, path, err)
		}
		data, readErr := io.ReadAll(io.LimitReader(resp.Body, 16*1024*1024))
		_ = resp.Body.Close()
		if readErr != nil {
			return resp.StatusCode, resp.Header, nil, fmt.Errorf("uniview %s %s read body: %w", method, path, readErr)
		}
		if attempt == 0 && shouldAutoUpgradeHTTPS(scheme, resp.StatusCode, data, nil) {
			c.SetUseHTTPS(true)
			continue
		}
		// Detect HTTP -> HTTPS redirect that http.Client followed or returned.
		if resp.Request != nil && resp.Request.URL != nil && resp.Request.URL.Scheme == "https" && scheme == "http" {
			c.mu.Lock()
			c.scheme = "https"
			c.mu.Unlock()
		}
		return resp.StatusCode, resp.Header, data, nil
	}
	return 0, nil, nil, fmt.Errorf("uniview %s %s: failed after HTTPS upgrade retry", method, path)
}

// doJSON executes a LAPI V1.0 JSON endpoint, parses Envelope, validates status
// and LAPI ResponseCode/StatusCode, and unmarshals Response.Data into dst.
func (c *Client) doJSON(ctx context.Context, method, path string, payload any, dst any) (*ResponseBody, error) {
	var bodyBytes []byte
	if payload != nil {
		var err error
		bodyBytes, err = json.Marshal(payload)
		if err != nil {
			return nil, fmt.Errorf("uniview %s %s marshal: %w", method, path, err)
		}
	}
	status, _, raw, err := c.doRaw(ctx, method, path, bodyBytes, "application/json")
	if err != nil {
		return nil, err
	}

	var env Envelope
	trimmed := bytes.TrimSpace(raw)
	hasEnvelope := false
	if len(trimmed) > 0 && trimmed[0] == '{' {
		if uerr := json.Unmarshal(trimmed, &env); uerr == nil {
			// Distinguish real Envelope from direct non-enveloped JSON objects.
			if env.Response.ResponseURL != "" || env.Response.ResponseString != "" ||
				env.Response.StatusString != "" || env.Response.ResponseCode != 0 ||
				env.Response.StatusCode != 0 || len(env.Response.Data) > 0 ||
				bytes.Contains(trimmed, []byte(`"Response"`)) {
				hasEnvelope = true
			}
		}
	}

	if hasEnvelope {
		if lerr := mapLAPIError(method+" "+path, status, &env, string(trimmed)); lerr != nil {
			return &env.Response, lerr
		}
		if dst != nil && len(env.Response.Data) > 0 && !bytes.Equal(bytes.TrimSpace(env.Response.Data), []byte("null")) {
			if uerr := json.Unmarshal(env.Response.Data, dst); uerr != nil {
				return &env.Response, fmt.Errorf("uniview %s %s decode Data: %w", method, path, uerr)
			}
		}
		return &env.Response, nil
	}

	if status >= 400 {
		return nil, mapLAPIError(method+" "+path, status, nil, string(trimmed))
	}
	if dst != nil && len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
		if uerr := json.Unmarshal(trimmed, dst); uerr != nil {
			return nil, fmt.Errorf("uniview %s %s decode body: %w", method, path, uerr)
		}
	}
	return &ResponseBody{}, nil
}

// doChannelJSON calls /LAPI/V1.0/Channels/<id><suffix>, automatically applying
// the IPC (0) vs NVR (1..N) channel base and performing a one-shot 0 -> 1
// fallback if /Channels/0/... returns ErrUnsupported (HTTP 404).
func (c *Client) doChannelJSON(ctx context.Context, method string, ch0 int, suffix string, payload any, dst any) (*ResponseBody, error) {
	lapiCh := c.LAPIChannel(ctx, ch0)
	path := fmt.Sprintf("/LAPI/V1.0/Channels/%d%s", lapiCh, suffix)
	rb, err := c.doJSON(ctx, method, path, payload, dst)
	if err != nil && lapiCh == 0 && ch0 == 0 && errors.Is(err, ErrUnsupported) {
		altPath := fmt.Sprintf("/LAPI/V1.0/Channels/1%s", suffix)
		rb2, err2 := c.doJSON(ctx, method, altPath, payload, dst)
		if err2 == nil {
			c.mu.Lock()
			c.chBase = 1
			c.isNVR = true
			c.mu.Unlock()
			return rb2, nil
		}
		if !errors.Is(err2, ErrUnsupported) {
			return rb2, err2
		}
	}
	return rb, err
}

// doChannelRaw performs a raw binary request on /LAPI/V1.0/Channels/<id><suffix>
// with the same one-shot 0 -> 1 fallback when /Channels/0/... returns 404.
func (c *Client) doChannelRaw(ctx context.Context, method string, ch0 int, suffix string, accept string) (int, http.Header, []byte, error) {
	lapiCh := c.LAPIChannel(ctx, ch0)
	path := fmt.Sprintf("/LAPI/V1.0/Channels/%d%s", lapiCh, suffix)
	st, hdr, data, err := c.doRaw(ctx, method, path, nil, accept)
	if err == nil && (st == http.StatusNotFound || st == http.StatusNotImplemented) && lapiCh == 0 && ch0 == 0 {
		altPath := fmt.Sprintf("/LAPI/V1.0/Channels/1%s", suffix)
		st2, hdr2, data2, err2 := c.doRaw(ctx, method, altPath, nil, accept)
		if err2 == nil && st2 >= 200 && st2 < 300 {
			c.mu.Lock()
			c.chBase = 1
			c.isNVR = true
			c.mu.Unlock()
			return st2, hdr2, data2, nil
		}
		if err2 == nil && st2 != http.StatusNotFound {
			return st2, hdr2, data2, nil
		}
	}
	return st, hdr, data, err
}
