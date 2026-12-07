package tiandy

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/proxy"
)

const (
	// DefaultHTTPPort is the standard HTTP/ISAPI/CGI/ONVIF control port on live
	// Tiandy IPCs (2022-2025 NVSS_V26.x and newer).
	DefaultHTTPPort = 80
	// LegacyHTTPPort is the alternate HTTP/ISAPI control port used by legacy
	// Tiandy NVRs (e.g. TC-R3440).
	LegacyHTTPPort = 8081
	// DefaultRTSPPort is the fixed Tiandy RTSP streaming/playback port.
	DefaultRTSPPort = 554
	// DefaultSDKPort is Tiandy's proprietary binary NetSDK TCP port (used only as
	// a discovery fingerprint; kspcam stays 100% pure Go over HTTP/ONVIF/RTSP).
	DefaultSDKPort = 3001
)

// Typed sentinel errors mapped to canonical package camera errors by the adapter.
var (
	ErrAuthFailed      = errorString("tiandy: authentication failed")
	ErrAccountLocked   = errorString("tiandy: account locked")
	ErrAuthorityDenied = errorString("tiandy: insufficient privileges")
	ErrInvalidParam    = errorString("tiandy: invalid parameter")
	// ErrUnsupported is returned by operations the device/firmware does not expose.
	ErrUnsupported = errorString("tiandy: thao tác này chưa hỗ trợ")
)

type errorString string

func (e errorString) Error() string { return string(e) }

// HTTPStatusError captures a non-2xx HTTP or non-OK XML ResponseStatus failure.
type HTTPStatusError struct {
	Method        string
	Path          string
	StatusCode    int
	XMLStatusCode int
	StatusString  string
	SubStatusCode string
	Detail        string
	Sentinel      error
}

func (e *HTTPStatusError) Error() string {
	if e.XMLStatusCode > 0 && e.XMLStatusCode != 1 {
		return fmt.Sprintf("tiandy: %s %s: HTTP %d (statusCode=%d %s/%s): %s",
			e.Method, e.Path, e.StatusCode, e.XMLStatusCode, e.StatusString, e.SubStatusCode, e.Detail)
	}
	return fmt.Sprintf("tiandy: %s %s: HTTP %d: %s", e.Method, e.Path, e.StatusCode, e.Detail)
}

func (e *HTTPStatusError) Unwrap() error { return e.Sentinel }

type authMode int

const (
	authModeUnknown authMode = iota
	authModeSession
	authModeDigest
)

func (m authMode) String() string {
	switch m {
	case authModeSession:
		return "session"
	case authModeDigest:
		return "digest"
	default:
		return "unknown"
	}
}

type digestChallenge struct {
	Scheme    string // "Digest" or "Basic"
	Realm     string
	Nonce     string
	QOP       string
	Opaque    string
	Algorithm string
	Stale     bool
}

// httpTransport is the unified dual-auth HTTP transport for Tiandy devices:
//   - Auto-resolves HTTP control port: uses configuredPort when valid
//     (1..65535 and not 554/3001), otherwise tries :80 first and falls back to
//     :8081 (legacy TC-R3440 NVR) on TCP dial failure.
//   - Auto-negotiates auth mode by probing /CGI/Security/SessionCheck:
//     * HTTP 200 <SessionCheck> -> SessionCheck + Logon + HttpSession header
//       (2025 Tiandy IPCs on :80 and legacy TC-R3440 NVR on :8081).
//     * HTTP 401 WWW-Authenticate: Digest -> RFC 2617 HTTP Digest MD5 with
//       cached nonce + monotonic nc + automatic single fresh-nonce retry on 401
//       (2022-2024 NVSS_V26.1/V26.2 IPCs on :80).
//   - Automatically strips UTF-8 BOM (0xEF 0xBB 0xBF) from responses.
type httpTransport struct {
	host           string
	configuredPort int
	user           string
	secret         string
	timeout        time.Duration
	http           *http.Client

	initMu       sync.Mutex
	mu           sync.Mutex
	resolvedPort int
	mode         authMode
	session      string
	chal         map[string]digestChallenge
	nc           map[string]int
}

func newHTTPTransport(host string, port int, user, secret string, timeout time.Duration, dialFn func(ctx context.Context, network, addr string) (net.Conn, error)) *httpTransport {
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	tr := proxy.HTTPTransportWithTimeout(nil, timeout)
	if dialFn != nil {
		tr.DialContext = dialFn
	}
	return &httpTransport{
		host:           strings.TrimSpace(host),
		configuredPort: port,
		user:           user,
		secret:         secret,
		timeout:        timeout,
		http:           &http.Client{Timeout: timeout, Transport: tr},
		chal:           make(map[string]digestChallenge),
		nc:             make(map[string]int),
	}
}

func (t *httpTransport) Close() {
	if t.http != nil {
		t.http.CloseIdleConnections()
	}
}

func (t *httpTransport) activePort() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.resolvedPort > 0 {
		return t.resolvedPort
	}
	if isExplicitHTTPPort(t.configuredPort) {
		return t.configuredPort
	}
	return DefaultHTTPPort
}

func (t *httpTransport) activeAuthMode() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.mode.String()
}

func isExplicitHTTPPort(port int) bool {
	return port > 0 && port <= 65535 && port != DefaultRTSPPort && port != DefaultSDKPort
}

func (t *httpTransport) candidatePorts() []int {
	if isExplicitHTTPPort(t.configuredPort) {
		return []int{t.configuredPort}
	}
	return []int{DefaultHTTPPort, LegacyHTTPPort}
}

func (t *httpTransport) baseURLForPort(port int) string {
	return "http://" + net.JoinHostPort(t.host, strconv.Itoa(port))
}

// ensureReady probes port reachability and auth mode once, lazily on first I/O.
func (t *httpTransport) ensureReady(ctx context.Context) error {
	t.mu.Lock()
	if t.mode != authModeUnknown && t.resolvedPort > 0 {
		t.mu.Unlock()
		return nil
	}
	t.mu.Unlock()

	t.initMu.Lock()
	defer t.initMu.Unlock()

	t.mu.Lock()
	if t.mode != authModeUnknown && t.resolvedPort > 0 {
		t.mu.Unlock()
		return nil
	}
	t.mu.Unlock()

	ports := t.candidatePorts()
	var lastErr error
	for idx, port := range ports {
		probePath := "/CGI/Security/SessionCheck?timeStamp=" + ts()
		data, hdr, status, err := t.rawRequest(ctx, port, http.MethodGet, probePath, nil, "", nil)
		if err != nil {
			lastErr = err
			if idx+1 < len(ports) && ctx.Err() == nil {
				continue
			}
			return fmt.Errorf("tiandy: connect %s:%d: %w", t.host, port, err)
		}

		// Case 1: HTTP 200 with valid <SessionCheck> XML -> Session Mode.
		if status == http.StatusOK {
			sess := xmlField(data, "session")
			key := xmlField(data, "key")
			iters, _ := strconv.Atoi(xmlField(data, "iterations"))
			if sess != "" && key != "" && iters > 0 {
				finalSess, lerr := t.completeLogon(ctx, port, sess, key, iters)
				if lerr != nil {
					return lerr
				}
				t.mu.Lock()
				t.resolvedPort = port
				t.mode = authModeSession
				t.session = finalSess
				t.mu.Unlock()
				return nil
			}
		}

		// Case 2: HTTP 401 with WWW-Authenticate Digest/Basic -> HTTP Digest Mode.
		if status == http.StatusUnauthorized {
			if ch, ok := parseBestChallenge(hdr.Values("WWW-Authenticate")); ok {
				t.mu.Lock()
				t.resolvedPort = port
				t.mode = authModeDigest
				t.chal["cgi"] = ch
				t.nc["cgi"] = 0
				t.mu.Unlock()
				return nil
			}
		}

		// Case 3: HTTP 404/400/other on SessionCheck -> probe /ISAPI/Security/userCheck
		// to capture any Digest challenge, then operate in Digest mode on this port.
		_, hdr2, status2, err2 := t.rawRequest(ctx, port, http.MethodGet, "/ISAPI/Security/userCheck?timeStamp="+ts(), nil, "", nil)
		t.mu.Lock()
		t.resolvedPort = port
		t.mode = authModeDigest
		if err2 == nil && status2 == http.StatusUnauthorized {
			if ch, ok := parseBestChallenge(hdr2.Values("WWW-Authenticate")); ok {
				t.chal["cgi"] = ch
				t.nc["cgi"] = 0
			}
		}
		t.mu.Unlock()
		return nil
	}
	if lastErr != nil {
		return lastErr
	}
	return fmt.Errorf("tiandy: unable to reach %s on HTTP control port", t.host)
}

func (t *httpTransport) completeLogon(ctx context.Context, port int, sessionTmp, key string, iterations int) (string, error) {
	digest := sessionDigest(t.user, t.secret, key, iterations)
	body := fmt.Sprintf("<User><username>%s</username><passwd>%s</passwd><sessionTmp>%s</sessionTmp></User>",
		xmlEscape(t.user), digest, xmlEscape(sessionTmp))
	resp, _, status, err := t.rawRequest(ctx, port, http.MethodPost, "/CGI/Security/Logon?timeStamp="+ts(), []byte(body), "application/xml", nil)
	if err != nil {
		return "", fmt.Errorf("tiandy: logon: %w", err)
	}
	if left := xmlField(resp, "passwdLeftValue"); left == "0" {
		return "", fmt.Errorf("tiandy: logon locked (%s): %w", truncate(resp), ErrAccountLocked)
	}
	lowResp := strings.ToLower(string(resp))
	if strings.Contains(lowResp, "account locked") || strings.Contains(lowResp, "userlock") {
		return "", fmt.Errorf("tiandy: logon locked (%s): %w", truncate(resp), ErrAccountLocked)
	}
	if status == http.StatusUnauthorized {
		return "", fmt.Errorf("tiandy: logon HTTP 401 (%s): %w", truncate(resp), ErrAuthFailed)
	}
	if status == http.StatusForbidden {
		return "", fmt.Errorf("tiandy: logon HTTP 403 (%s): %w", truncate(resp), ErrAuthorityDenied)
	}
	if s := xmlField(resp, "statusString"); s != "" && !strings.EqualFold(s, "OK") {
		if strings.EqualFold(s, "Invalid Operation") {
			return "", fmt.Errorf("tiandy: logon rejected (%s): %w", truncate(resp), ErrAuthorityDenied)
		}
		return "", fmt.Errorf("tiandy: logon rejected (%s): %w", truncate(resp), ErrAuthFailed)
	}
	if status >= 300 {
		return "", fmt.Errorf("tiandy: logon HTTP %d (%s): %w", status, truncate(resp), ErrAuthFailed)
	}
	if ns := xmlField(resp, "session"); ns != "" {
		return ns, nil
	}
	return sessionTmp, nil
}

func (t *httpTransport) loginSession(ctx context.Context, port int) (string, error) {
	data, _, status, err := t.rawRequest(ctx, port, http.MethodGet, "/CGI/Security/SessionCheck?timeStamp="+ts(), nil, "", nil)
	if err != nil {
		return "", err
	}
	if status == http.StatusUnauthorized {
		return "", fmt.Errorf("tiandy: SessionCheck HTTP 401: %w", ErrAuthFailed)
	}
	sess := xmlField(data, "session")
	key := xmlField(data, "key")
	iters, _ := strconv.Atoi(xmlField(data, "iterations"))
	if sess == "" || key == "" || iters <= 0 {
		return "", fmt.Errorf("tiandy: bad SessionCheck challenge: %s", truncate(data))
	}
	return t.completeLogon(ctx, port, sess, key, iters)
}

func (t *httpTransport) ensureSession(ctx context.Context, port int) (string, error) {
	t.mu.Lock()
	if t.session != "" {
		s := t.session
		t.mu.Unlock()
		return s, nil
	}
	t.mu.Unlock()

	s, err := t.loginSession(ctx, port)
	if err != nil {
		return "", err
	}
	t.mu.Lock()
	t.session = s
	t.mu.Unlock()
	return s, nil
}

// Do executes an authenticated CGI/ISAPI XML request and validates HTTP status
// and XML <ResponseStatus> error payloads.
func (t *httpTransport) Do(ctx context.Context, method, path string, body []byte) ([]byte, error) {
	ct := ""
	if body != nil {
		ct = "application/xml"
	}
	data, _, status, err := t.doRaw(ctx, method, path, body, ct, nil)
	if err != nil {
		return nil, err
	}
	if err := classifyTiandyResponse(method, path, status, data); err != nil {
		return data, err
	}
	return data, nil
}

// doBinary issues an authenticated HTTP request (e.g. JPEG snapshot or binary
// backup export) and returns raw body + headers without XML ResponseStatus checks
// on HTTP 2xx.
func (t *httpTransport) doBinary(ctx context.Context, method, path string, body []byte, contentType string, extraHeaders map[string]string) ([]byte, http.Header, int, error) {
	data, hdr, status, err := t.doRaw(ctx, method, path, body, contentType, extraHeaders)
	if err != nil {
		return nil, hdr, status, err
	}
	if status >= 300 {
		return data, hdr, status, classifyTiandyResponse(method, path, status, data)
	}
	return data, hdr, status, nil
}

func (t *httpTransport) doRaw(ctx context.Context, method, path string, body []byte, contentType string, extraHeaders map[string]string) ([]byte, http.Header, int, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := t.ensureReady(ctx); err != nil {
		return nil, nil, 0, err
	}

	t.mu.Lock()
	port := t.resolvedPort
	mode := t.mode
	t.mu.Unlock()

	// ONVIF endpoints (/onvif/getsnapshot/, /onvif/device, /onvif/ptz, ...)
	// authenticate via HTTP Digest (realm="gSOAP Web Service") or WS-Security,
	// even when the device's CGI surface uses SessionCheck/HttpSession.
	if strings.HasPrefix(strings.ToLower(path), "/onvif/") || mode == authModeDigest {
		bucket := "cgi"
		if strings.HasPrefix(strings.ToLower(path), "/onvif/") {
			bucket = "onvif"
		}
		return t.doDigest(ctx, port, bucket, method, path, body, contentType, extraHeaders)
	}

	return t.doSession(ctx, port, method, path, body, contentType, extraHeaders)
}

func (t *httpTransport) doSession(ctx context.Context, port int, method, path string, body []byte, contentType string, extraHeaders map[string]string) ([]byte, http.Header, int, error) {
	sess, err := t.ensureSession(ctx, port)
	if err != nil {
		return nil, nil, 0, err
	}
	hdrs := cloneHeaderMap(extraHeaders)
	hdrs["HttpSession"] = sess

	data, hdr, status, err := t.rawRequest(ctx, port, method, path, body, contentType, hdrs)
	if err != nil {
		return nil, hdr, status, err
	}
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		t.mu.Lock()
		t.session = ""
		t.mu.Unlock()
		newSess, lerr := t.ensureSession(ctx, port)
		if lerr != nil {
			// If re-login fails on 403/401, return the explicit auth/permission error.
			if status == http.StatusForbidden {
				return data, hdr, status, nil
			}
			return nil, hdr, status, lerr
		}
		hdrs["HttpSession"] = newSess
		return t.rawRequest(ctx, port, method, path, body, contentType, hdrs)
	}
	return data, hdr, status, nil
}

func (t *httpTransport) doDigest(ctx context.Context, port int, bucket, method, path string, body []byte, contentType string, extraHeaders map[string]string) ([]byte, http.Header, int, error) {
	hdrs := cloneHeaderMap(extraHeaders)

	t.mu.Lock()
	chal, haveChal := t.chal[bucket]
	t.mu.Unlock()

	if haveChal {
		authVal, err := t.buildAuthHeader(bucket, chal, method, path)
		if err == nil {
			hdrs["Authorization"] = authVal
		}
	}

	data, hdr, status, err := t.rawRequest(ctx, port, method, path, body, contentType, hdrs)
	if err != nil {
		return nil, hdr, status, err
	}
	// Live Tiandy CGI_V3.0.0.20220616 quirk: a 400 response or certain POSTs can
	// invalidate the server's cached Digest nonce. Invalidate our cached nonce on
	// 400 so the next call transparently negotiates a fresh challenge if needed,
	// AND always retry once on 401 with the fresh challenge header.
	if status == http.StatusBadRequest {
		t.mu.Lock()
		delete(t.chal, bucket)
		delete(t.nc, bucket)
		t.mu.Unlock()
		return data, hdr, status, nil
	}
	if status != http.StatusUnauthorized {
		return data, hdr, status, nil
	}

	newChal, ok := parseBestChallenge(hdr.Values("WWW-Authenticate"))
	if !ok {
		return data, hdr, status, nil
	}
	t.mu.Lock()
	t.chal[bucket] = newChal
	t.nc[bucket] = 0
	t.mu.Unlock()

	authVal, err := t.buildAuthHeader(bucket, newChal, method, path)
	if err != nil {
		return data, hdr, status, err
	}
	retryHdrs := cloneHeaderMap(extraHeaders)
	retryHdrs["Authorization"] = authVal
	return t.rawRequest(ctx, port, method, path, body, contentType, retryHdrs)
}

func (t *httpTransport) rawRequest(ctx context.Context, port int, method, path string, body []byte, contentType string, headers map[string]string) ([]byte, http.Header, int, error) {
	var r io.Reader
	if body != nil {
		r = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, t.baseURLForPort(port)+path, r)
	if err != nil {
		return nil, nil, 0, fmt.Errorf("tiandy: build %s %s: %w", method, path, err)
	}
	req.Header.Set("If-Modified-Since", "0")
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}

	resp, err := t.http.Do(req)
	if err != nil {
		return nil, nil, 0, fmt.Errorf("tiandy: %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()

	// Allow up to 8 MiB for JPEG snapshots / config backups.
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, resp.Header, resp.StatusCode, fmt.Errorf("tiandy: read %s %s: %w", method, path, err)
	}
	// Strip UTF-8 BOM only for non-JPEG payloads (UTF-8 BOM is 0xEF 0xBB 0xBF,
	// whereas JPEG starts with 0xFF 0xD8, so stripUTF8BOM is always safe!).
	data = stripUTF8BOM(data)
	return data, resp.Header, resp.StatusCode, nil
}

// DoONVIF executes a SOAP 1.2 ONVIF request with WS-UsernameToken (SHA-1 Digest)
// and HTTP Digest auth fallback, stripping UTF-8 BOM and mapping SOAP Faults.
func (t *httpTransport) DoONVIF(ctx context.Context, path, soapAction, innerBody string) ([]byte, error) {
	env := buildONVIFEnvelope(t.user, t.secret, innerBody)
	ct := "application/soap+xml; charset=utf-8"
	if soapAction != "" {
		ct = fmt.Sprintf(`application/soap+xml; charset=utf-8; action="%s"`, soapAction)
	}
	extra := map[string]string{}
	if soapAction != "" {
		extra["SOAPAction"] = `"` + soapAction + `"`
	}
	data, _, status, err := t.doRaw(ctx, http.MethodPost, path, []byte(env), ct, extra)
	if err != nil {
		return nil, err
	}
	if status == http.StatusUnauthorized {
		return data, &HTTPStatusError{
			Method:     http.MethodPost,
			Path:       path,
			StatusCode: status,
			Detail:     truncate(data),
			Sentinel:   ErrAuthFailed,
		}
	}
	if status == http.StatusForbidden {
		return data, &HTTPStatusError{
			Method:     http.MethodPost,
			Path:       path,
			StatusCode: status,
			Detail:     truncate(data),
			Sentinel:   ErrAuthorityDenied,
		}
	}
	// Inspect SOAP Fault even if HTTP 400/500.
	low := strings.ToLower(string(data))
	if status >= 300 || strings.Contains(low, ":fault>") || strings.Contains(low, "<fault>") {
		sentinel := ErrUnsupported
		switch {
		case strings.Contains(low, "notauthorized") || strings.Contains(low, "not authenticated") || strings.Contains(low, "unauthorized"):
			sentinel = ErrAuthFailed
		case strings.Contains(low, "actionnotsupported") || strings.Contains(low, "notsupported") || status == http.StatusNotFound:
			sentinel = ErrUnsupported
		case strings.Contains(low, "invalidarg") || strings.Contains(low, "badparam"):
			sentinel = ErrInvalidParam
		}
		return data, &HTTPStatusError{
			Method:     http.MethodPost,
			Path:       path,
			StatusCode: status,
			Detail:     truncate(data),
			Sentinel:   sentinel,
		}
	}
	return data, nil
}

func buildONVIFEnvelope(user, secret, body string) string {
	var secHeader string
	if user != "" {
		nonceRaw := make([]byte, 16)
		_, _ = rand.Read(nonceRaw)
		created := time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
		h := sha1.New()
		h.Write(nonceRaw)
		h.Write([]byte(created))
		h.Write([]byte(secret))
		digest := base64.StdEncoding.EncodeToString(h.Sum(nil))
		nonceB64 := base64.StdEncoding.EncodeToString(nonceRaw)
		secHeader = fmt.Sprintf(
			`<s:Header><Security s:mustUnderstand="1" xmlns="http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-wssecurity-secext-1.0.xsd">`+
				`<UsernameToken><Username>%s</Username>`+
				`<Password Type="http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-username-token-profile-1.0#PasswordDigest">%s</Password>`+
				`<Nonce EncodingType="http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-soap-message-security-1.0#Base64Binary">%s</Nonce>`+
				`<Created xmlns="http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-wssecurity-utility-1.0.xsd">%s</Created>`+
				`</UsernameToken></Security></s:Header>`,
			xmlEscape(user), digest, nonceB64, created,
		)
	}
	return `<?xml version="1.0" encoding="utf-8"?>` +
		`<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope">` +
		secHeader +
		`<s:Body>` + body + `</s:Body></s:Envelope>`
}

func (t *httpTransport) buildAuthHeader(bucket string, ch digestChallenge, method, uri string) (string, error) {
	if strings.EqualFold(ch.Scheme, "Basic") {
		cred := base64.StdEncoding.EncodeToString([]byte(t.user + ":" + t.secret))
		return "Basic " + cred, nil
	}
	t.mu.Lock()
	t.nc[bucket]++
	nc := t.nc[bucket]
	t.mu.Unlock()

	cnonceBuf := make([]byte, 8)
	if _, err := rand.Read(cnonceBuf); err != nil {
		return "", err
	}
	cnonce := hex.EncodeToString(cnonceBuf)
	ncHex := fmt.Sprintf("%08x", nc)

	hashFn := func(s string) string {
		sum := md5.Sum([]byte(s))
		return hex.EncodeToString(sum[:])
	}
	algUpper := strings.ToUpper(strings.TrimSpace(ch.Algorithm))
	if strings.HasPrefix(algUpper, "SHA-256") || strings.HasPrefix(algUpper, "SHA256") {
		hashFn = func(s string) string {
			sum := sha256.Sum256([]byte(s))
			return hex.EncodeToString(sum[:])
		}
	}

	ha1 := hashFn(fmt.Sprintf("%s:%s:%s", t.user, ch.Realm, t.secret))
	if strings.HasSuffix(algUpper, "-SESS") {
		ha1 = hashFn(fmt.Sprintf("%s:%s:%s", ha1, ch.Nonce, cnonce))
	}
	ha2 := hashFn(fmt.Sprintf("%s:%s", method, uri))

	hasAuthQOP := false
	for _, q := range strings.Split(ch.QOP, ",") {
		if strings.EqualFold(strings.TrimSpace(q), "auth") {
			hasAuthQOP = true
			break
		}
	}

	var response string
	var b strings.Builder
	if hasAuthQOP {
		response = hashFn(fmt.Sprintf("%s:%s:%s:%s:auth:%s", ha1, ch.Nonce, ncHex, cnonce, ha2))
		fmt.Fprintf(&b, `Digest username="%s", realm="%s", nonce="%s", uri="%s", response="%s", qop=auth, nc=%s, cnonce="%s"`,
			t.user, ch.Realm, ch.Nonce, uri, response, ncHex, cnonce)
	} else {
		response = hashFn(fmt.Sprintf("%s:%s:%s", ha1, ch.Nonce, ha2))
		fmt.Fprintf(&b, `Digest username="%s", realm="%s", nonce="%s", uri="%s", response="%s"`,
			t.user, ch.Realm, ch.Nonce, uri, response)
	}
	if ch.Algorithm != "" {
		fmt.Fprintf(&b, `, algorithm=%s`, ch.Algorithm)
	}
	if ch.Opaque != "" {
		fmt.Fprintf(&b, `, opaque="%s"`, ch.Opaque)
	}
	return b.String(), nil
}

func parseBestChallenge(headers []string) (digestChallenge, bool) {
	var basic *digestChallenge
	for _, h := range headers {
		h = strings.TrimSpace(h)
		if h == "" {
			continue
		}
		if len(h) >= 6 && strings.EqualFold(h[:6], "Digest") {
			ch := parseDigestChallenge(h[6:])
			if ch.Realm != "" && ch.Nonce != "" {
				ch.Scheme = "Digest"
				return ch, true
			}
		} else if len(h) >= 5 && strings.EqualFold(h[:5], "Basic") && basic == nil {
			ch := parseDigestChallenge(h[5:])
			ch.Scheme = "Basic"
			basic = &ch
		}
	}
	if basic != nil {
		return *basic, true
	}
	return digestChallenge{}, false
}

func parseDigestChallenge(params string) digestChallenge {
	var ch digestChallenge
	for _, part := range splitCommaQuoted(params) {
		k, v, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		k = strings.ToLower(strings.TrimSpace(k))
		v = strings.Trim(strings.TrimSpace(v), `"`)
		switch k {
		case "realm":
			ch.Realm = v
		case "nonce":
			ch.Nonce = v
		case "qop":
			ch.QOP = v
		case "opaque":
			ch.Opaque = v
		case "algorithm":
			ch.Algorithm = v
		case "stale":
			ch.Stale = strings.EqualFold(v, "true")
		}
	}
	return ch
}

func splitCommaQuoted(s string) []string {
	var out []string
	var cur strings.Builder
	inQuotes := false
	for _, r := range s {
		switch r {
		case '"':
			inQuotes = !inQuotes
			cur.WriteRune(r)
		case ',':
			if inQuotes {
				cur.WriteRune(r)
			} else {
				if p := strings.TrimSpace(cur.String()); p != "" {
					out = append(out, p)
				}
				cur.Reset()
			}
		default:
			cur.WriteRune(r)
		}
	}
	if p := strings.TrimSpace(cur.String()); p != "" {
		out = append(out, p)
	}
	return out
}

func cloneHeaderMap(src map[string]string) map[string]string {
	dst := make(map[string]string, len(src)+2)
	for k, v := range src {
		dst[k] = v
	}
	return dst
}

// stripUTF8BOM removes a leading UTF-8 BOM (0xEF 0xBB 0xBF) if present.
// Live Tiandy endpoints such as /CGI/Device/AllCapabilities/AllCapabilities and
// /conf/conf.js emit a UTF-8 BOM that breaks encoding/xml without stripping.
func stripUTF8BOM(b []byte) []byte {
	if len(b) >= 3 && b[0] == 0xEF && b[1] == 0xBB && b[2] == 0xBF {
		return b[3:]
	}
	return b
}

// classifyTiandyResponse inspects both the HTTP status code and any XML
// <ResponseStatus> document to map Tiandy errors onto typed sentinels:
//   - HTTP 401 -> ErrAuthFailed (or ErrAccountLocked when passwdLeftValue==0)
//   - HTTP 403 or "Invalid Operation" (not notSupport) -> ErrAuthorityDenied
//   - statusCode=6/254 or "Parameter Error" -> ErrInvalidParam
//   - HTTP 400/404/501 or statusCode=3/4 or notSupport/badXmlFormat -> ErrUnsupported
func classifyTiandyResponse(method, path string, status int, data []byte) error {
	statusCodeXML, _ := strconv.Atoi(xmlField(data, "statusCode"))
	statusStr := xmlField(data, "statusString")
	subCode := xmlField(data, "subStatusCode")
	lowSub := strings.ToLower(strings.TrimSpace(subCode))
	lowStr := strings.ToLower(strings.TrimSpace(statusStr))
	lowBody := strings.ToLower(string(data))

	isResponseStatus := strings.Contains(lowBody, "<responsestatus")

	// HTTP 2xx with no error <ResponseStatus> (or statusCode == 1 "OK") is success.
	if status >= 200 && status < 300 {
		if !isResponseStatus || statusCodeXML == 0 || statusCodeXML == 1 || strings.EqualFold(statusStr, "OK") {
			return nil
		}
	}

	var sentinel error
	switch {
	case status == http.StatusUnauthorized:
		if xmlField(data, "passwdLeftValue") == "0" || strings.Contains(lowBody, "locked") || strings.Contains(lowSub, "lock") {
			sentinel = ErrAccountLocked
		} else {
			sentinel = ErrAuthFailed
		}
	case statusCodeXML == 6 || statusCodeXML == 254 || strings.Contains(lowStr, "parameter error") || strings.Contains(lowSub, "badparam") || strings.Contains(lowSub, "invalidparam"):
		sentinel = ErrInvalidParam
	case status == http.StatusForbidden || lowSub == "lowprivilege" || lowSub == "nopermission" || lowSub == "notauthorized":
		sentinel = ErrAuthorityDenied
	case lowSub == "notsupport" || lowSub == "badxmlformat" || statusCodeXML == 4 || statusCodeXML == 3:
		sentinel = ErrUnsupported
	case strings.EqualFold(statusStr, "Invalid Operation"):
		sentinel = ErrAuthorityDenied
	case status == http.StatusNotFound || status == http.StatusNotImplemented || status == http.StatusBadRequest || status == http.StatusMethodNotAllowed:
		sentinel = ErrUnsupported
	}

	return &HTTPStatusError{
		Method:        method,
		Path:          path,
		StatusCode:    status,
		XMLStatusCode: statusCodeXML,
		StatusString:  statusStr,
		SubStatusCode: subCode,
		Detail:        truncate(data),
		Sentinel:      sentinel,
	}
}

// isNotFoundOrUnsupported reports whether err indicates an endpoint or feature
// is absent on the device (as opposed to auth/network failure).
func isNotFoundOrUnsupported(err error) bool {
	return errors.Is(err, ErrUnsupported)
}

// xmlSetTag replaces the text of the first <tag ...>...</tag> occurrence in xmlDoc.
func xmlSetTag(xmlDoc, tag, newVal string) string {
	re := regexp.MustCompile(`(<` + regexp.QuoteMeta(tag) + `\b[^>]*>)[^<]*(</` + regexp.QuoteMeta(tag) + `>)`)
	if re.MatchString(xmlDoc) {
		return re.ReplaceAllString(xmlDoc, `${1}`+xmlEscape(newVal)+`${2}`)
	}
	return xmlDoc
}
