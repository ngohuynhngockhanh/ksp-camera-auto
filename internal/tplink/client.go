package tplink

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
	DefaultHTTPSPort = 443
	DefaultHTTPPort  = 80
	DefaultONVIFPort = 2020
	DefaultRTSPPort  = 554
	DiscoveryUDPPort = 20002
)

// Sentinel errors returned by Client methods and mapped onto package camera errors.
var (
	ErrAuthFailed      = errors.New("tplink: authentication failed")
	ErrAccountLocked   = errors.New("tplink: account temporarily locked")
	ErrAuthorityDenied = errors.New("tplink: authority denied")
	ErrInvalidParam    = errors.New("tplink: invalid parameter")
	ErrSessionExpired  = errors.New("tplink: session expired")
	ErrUnsupported     = errors.New("tplink: operation unsupported")
)

// ControlPlane identifies which protocol plane the client negotiated.
type ControlPlane int

const (
	PlaneUnknown ControlPlane = iota
	PlaneStok
	PlaneONVIF
)

// AuthGen identifies which stok authentication generation was negotiated.
type AuthGen int

const (
	AuthGenUnknown AuthGen = iota
	AuthGenV3
	AuthGenLegacyMD5
)

// DeviceInfo holds normalized hardware identity returned by TP-Link VIGI or Tapo.
type DeviceInfo struct {
	Name            string
	Alias           string
	Manufacturer    string
	Model           string
	DeviceType      string
	FirmwareVersion string
	HardwareVersion string
	SerialNumber    string
	DeviceID        string
	MAC             string
	OEMID           string
	Region          string
	IsNVR           bool
}

// StreamInfo mirrors camera.StreamInfo in vendor-neutral fields.
type StreamInfo struct {
	Channel        int // 1-based channel
	Stream         int // 0=main, 1=sub
	Width          int
	Height         int
	FPS            int
	Compression    string
	Profile        string
	AudioCodec     string
	AudioEnable    bool
	SmartCodec     bool
	GOP            int
	BitRate        int
	BitRateControl string
	Name           string
	OSDLines       []string
}

// DSRequest represents one sub-request inside a `multipleRequest` batch.
type DSRequest struct {
	Method string         `json:"method"`
	Params map[string]any `json:"params,omitempty"`
}

// DSResponseItem represents one sub-response from a `multipleRequest` batch.
type DSResponseItem struct {
	Method    string          `json:"method"`
	Result    json.RawMessage `json:"result,omitempty"`
	ErrorCode int             `json:"error_code"`
}

// mapStokError maps TP-Link stok numeric error_code values onto typed sentinels.
func mapStokError(op string, code int) error {
	switch code {
	case 0:
		return nil
	case -40401, -40413:
		return fmt.Errorf("tplink %s: %w (code %d)", op, ErrSessionExpired, code)
	case -40404, -40407:
		return fmt.Errorf("tplink %s: %w (code %d)", op, ErrAccountLocked, code)
	case -40402, -40403:
		return fmt.Errorf("tplink %s: %w (code %d)", op, ErrAuthorityDenied, code)
	case -40101, -40201:
		return fmt.Errorf("tplink %s: %w (code %d)", op, ErrInvalidParam, code)
	case -40210, -40209, -40106:
		return fmt.Errorf("tplink %s: %w (code %d)", op, ErrUnsupported, code)
	default:
		return fmt.Errorf("tplink %s failed (error_code=%d)", op, code)
	}
}

// newTPLinkTLSConfig returns a TLS 1.2 compatible client configuration including
// legacy RSA/AES-CBC/GCM cipher suites required by older Tapo C200/C310 OpenSSL stacks.
func newTPLinkTLSConfig() *tls.Config {
	suites := make([]uint16, 0, len(tls.CipherSuites())+8)
	for _, cs := range tls.CipherSuites() {
		suites = append(suites, cs.ID)
	}
	legacy := []uint16{
		tls.TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256,
		tls.TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384,
		tls.TLS_ECDHE_RSA_WITH_AES_128_CBC_SHA,
		tls.TLS_ECDHE_RSA_WITH_AES_256_CBC_SHA,
		tls.TLS_RSA_WITH_AES_128_GCM_SHA256,
		tls.TLS_RSA_WITH_AES_256_GCM_SHA384,
		tls.TLS_RSA_WITH_AES_128_CBC_SHA,
		tls.TLS_RSA_WITH_AES_256_CBC_SHA,
	}
	seen := make(map[uint16]bool, len(suites))
	for _, id := range suites {
		seen[id] = true
	}
	for _, id := range legacy {
		if !seen[id] {
			suites = append(suites, id)
			seen[id] = true
		}
	}
	return &tls.Config{
		InsecureSkipVerify: true, //nolint:gosec // TP-Link cameras use device-local self-signed certs
		MinVersion:         tls.VersionTLS12,
		CipherSuites:       suites,
	}
}

// Client manages a dual-plane session (Plane 1: `stok` HTTPS/HTTP JSON-RPC,
// Plane 2: ONVIF fallback) against one TP-Link VIGI or Tapo camera/NVR.
type Client struct {
	host       string
	port       int
	rtspPort   int
	onvifPort  int
	scheme     string
	username   string
	password   string
	timeout    time.Duration
	dialFn     func(ctx context.Context, network, addr string) (net.Conn, error)
	httpClient *http.Client

	authMu sync.Mutex // serializes login / re-login negotiation
	mu     sync.Mutex // guards mutable session fields below

	plane     ControlPlane
	authGen   AuthGen
	stok      string
	seq       int64
	cnonce    string
	hashedPwd string
	lsk       []byte
	ivb       []byte
	isNVR     bool
	onvif     ONVIFBackend
	devInfo   *DeviceInfo
}

// New constructs a TP-Link VIGI/Tapo Client. No network I/O is performed until
// the first method call.
func New(host string, port int, username, password string, timeout time.Duration) *Client {
	if port <= 0 || port == DefaultRTSPPort {
		port = DefaultHTTPSPort
	}
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	scheme := "https"
	if port == DefaultHTTPPort || port == DefaultONVIFPort {
		scheme = "http"
	}
	tr := proxy.HTTPTransportWithTimeout(nil, timeout)
	tr.TLSClientConfig = newTPLinkTLSConfig()
	return &Client{
		host:      strings.TrimSpace(host),
		port:      port,
		rtspPort:  DefaultRTSPPort,
		onvifPort: 0, // auto-probe 2020 -> 80 unless explicitly set
		scheme:    scheme,
		username:  strings.TrimSpace(username),
		password:  password,
		timeout:   timeout,
		httpClient: &http.Client{
			Timeout:   timeout,
			Transport: tr,
		},
	}
}

// SetDialContext configures a custom TCP dialer (such as proxy.RouterDialer) on
// both the Plane 1 HTTPS/HTTP client and any Plane 2 ONVIF backend.
func (c *Client) SetDialContext(dialFn func(ctx context.Context, network, addr string) (net.Conn, error)) {
	if c == nil || dialFn == nil {
		return
	}
	tr := proxy.HTTPTransportWithTimeout(nil, c.timeout)
	tr.DialContext = dialFn
	tr.TLSClientConfig = newTPLinkTLSConfig()
	c.mu.Lock()
	c.dialFn = dialFn
	c.httpClient = &http.Client{
		Timeout:   c.timeout,
		Transport: tr,
	}
	c.mu.Unlock()
}

// SetScheme overrides "https" or "http" for Plane 1 stok calls (useful for HTTP-only
// devices or test servers).
func (c *Client) SetScheme(scheme string) {
	s := strings.ToLower(strings.TrimSpace(scheme))
	if s != "http" && s != "https" {
		return
	}
	c.mu.Lock()
	c.scheme = s
	c.mu.Unlock()
}

// SetRTSPPort configures a custom RTSP port (default 554).
func (c *Client) SetRTSPPort(p int) {
	if p <= 0 || p > 65535 {
		return
	}
	c.mu.Lock()
	c.rtspPort = p
	c.mu.Unlock()
}

// RTSPPort returns the active RTSP port.
func (c *Client) RTSPPort() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.rtspPort <= 0 {
		return DefaultRTSPPort
	}
	return c.rtspPort
}

// SetONVIFPort overrides the Plane 2 ONVIF fallback port (e.g. 2020 or 80).
func (c *Client) SetONVIFPort(p int) {
	if p <= 0 || p > 65535 {
		return
	}
	c.mu.Lock()
	c.onvifPort = p
	c.mu.Unlock()
}

// SetIsNVR hints whether the target device is a multi-channel VIGI NVR.
func (c *Client) SetIsNVR(v bool) {
	c.mu.Lock()
	c.isNVR = v
	c.mu.Unlock()
}

// IsNVR reports whether the target device is known to be a multi-channel VIGI NVR.
func (c *Client) IsNVR() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.isNVR
}

// SetONVIFBackend injects a specific ONVIFBackend for Plane 2 fallback (primarily
// for per-client testing without mutating the global factory).
func (c *Client) SetONVIFBackend(b ONVIFBackend) {
	c.mu.Lock()
	c.onvif = b
	c.mu.Unlock()
}

// Plane returns the currently negotiated control plane.
func (c *Client) Plane() ControlPlane {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.plane
}

// AuthGeneration returns the negotiated stok auth generation (v3 or legacy MD5).
func (c *Client) AuthGeneration() AuthGen {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.authGen
}

// IsStokAuthed reports whether Plane 1 (`stok` JSON-RPC) is authenticated.
func (c *Client) IsStokAuthed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.plane == PlaneStok && c.stok != ""
}

// IsONVIFOnly reports whether the client fell back to Plane 2 (ONVIF-only).
func (c *Client) IsONVIFOnly() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.plane == PlaneONVIF
}

// Close wipes session cryptographic keys and closes idle HTTP/ONVIF resources.
func (c *Client) Close() error {
	c.mu.Lock()
	ZeroBytes(c.lsk)
	ZeroBytes(c.ivb)
	c.lsk = nil
	c.ivb = nil
	c.stok = ""
	c.hashedPwd = ""
	c.cnonce = ""
	c.password = ""
	c.plane = PlaneUnknown
	c.authGen = AuthGenUnknown
	hc := c.httpClient
	ob := c.onvif
	c.onvif = nil
	c.mu.Unlock()

	if hc != nil {
		hc.CloseIdleConnections()
	}
	if ob != nil {
		return ob.Close()
	}
	return nil
}

func (c *Client) baseURL() string {
	c.mu.Lock()
	scheme := c.scheme
	host := c.host
	port := c.port
	c.mu.Unlock()
	if scheme == "" {
		scheme = "https"
	}
	return scheme + "://" + net.JoinHostPort(host, strconv.Itoa(port))
}

func (c *Client) httpDoer() *http.Client {
	c.mu.Lock()
	hc := c.httpClient
	c.mu.Unlock()
	return hc
}

func (c *Client) loginUsername() string {
	c.mu.Lock()
	u := c.username
	c.mu.Unlock()
	if u == "" {
		return "admin"
	}
	return u
}

func (c *Client) currentCred() string {
	c.mu.Lock()
	p := c.password
	c.mu.Unlock()
	return p
}

// postRootJSON posts a login JSON payload to POST / and returns the HTTP status
// and raw body. If HTTPS receives a plain-HTTP response from a non-TLS endpoint,
// it switches scheme to HTTP once and retries.
func (c *Client) postRootJSON(ctx context.Context, body []byte) (int, []byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	attempt := func() (int, []byte, error) {
		endpoint := c.baseURL() + "/"
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
		if err != nil {
			return 0, nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")
		resp, err := c.httpDoer().Do(req)
		if err != nil {
			return 0, nil, err
		}
		defer resp.Body.Close()
		data, rerr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		if rerr != nil {
			return resp.StatusCode, nil, rerr
		}
		return resp.StatusCode, data, nil
	}

	status, data, err := attempt()
	if err != nil && strings.Contains(strings.ToLower(err.Error()), "http response to https client") {
		c.SetScheme("http")
		return attempt()
	}
	return status, data, err
}

// ensureAuth negotiates Plane 1 (stok v3 -> legacy MD5) or falls back to Plane 2
// (ONVIF :2020 / :80) when Plane 1 is unavailable or rejected (except lockout).
func (c *Client) ensureAuth(ctx context.Context) error {
	c.mu.Lock()
	already := (c.plane == PlaneStok && c.stok != "") || (c.plane == PlaneONVIF && c.onvif != nil)
	c.mu.Unlock()
	if already {
		return nil
	}

	c.authMu.Lock()
	defer c.authMu.Unlock()

	c.mu.Lock()
	already = (c.plane == PlaneStok && c.stok != "") || (c.plane == PlaneONVIF && c.onvif != nil)
	port := c.port
	c.mu.Unlock()
	if already {
		return nil
	}

	// Explicit ONVIF port (2020) goes straight to Plane 2 ONVIF.
	if port == DefaultONVIFPort {
		return c.activateONVIFPlane(ctx, nil)
	}

	stokErr := c.loginStok(ctx)
	if stokErr == nil {
		return nil
	}
	// Never bypass account lockout or context cancellation with fallback probes.
	if errors.Is(stokErr, ErrAccountLocked) || (ctx != nil && ctx.Err() != nil) {
		return stokErr
	}

	// Attempt automatic Plane 2 ONVIF fallback (:2020 / :80).
	if onvifErr := c.activateONVIFPlane(ctx, stokErr); onvifErr == nil {
		return nil
	}
	return stokErr
}

// reloginOnce refreshes a stale/expired stok session once. If another concurrent
// goroutine already rotated the token away from failedStok, it returns nil.
func (c *Client) reloginOnce(ctx context.Context, failedStok string) error {
	c.authMu.Lock()
	defer c.authMu.Unlock()

	c.mu.Lock()
	if c.plane == PlaneStok && c.stok != "" && c.stok != failedStok {
		c.mu.Unlock()
		return nil
	}
	ZeroBytes(c.lsk)
	ZeroBytes(c.ivb)
	c.lsk = nil
	c.ivb = nil
	c.stok = ""
	c.mu.Unlock()

	return c.loginStok(ctx)
}

type stokLoginResponse struct {
	ErrorCode int `json:"error_code"`
	Result    struct {
		Stok     string `json:"stok"`
		StartSeq int64  `json:"start_seq"`
		Data     struct {
			Nonce       string   `json:"nonce"`
			EncryptType []string `json:"encrypt_type"`
			Time        int      `json:"time"`
			Attempts    int      `json:"attempts"`
		} `json:"data"`
	} `json:"result"`
}

func containsStringFold(list []string, target string) bool {
	for _, s := range list {
		if strings.EqualFold(strings.TrimSpace(s), target) {
			return true
		}
	}
	return false
}

// loginStok executes Plane 1 login negotiation: Generation v3 SHA-256 challenge
// + AES-128-CBC first, falling back to Legacy MD5 `hashed: true` when firmware
// advertises legacy encrypt_type or rejects v3 negotiation.
func (c *Client) loginStok(ctx context.Context) error {
	user := c.loginUsername()
	cred := c.currentCred()

	cnonce, err := GenerateCNonce()
	if err != nil {
		return err
	}

	// Step 1: v3 challenge request.
	step1Payload := map[string]any{
		"method": "login",
		"params": map[string]any{
			"cnonce":       cnonce,
			"encrypt_type": "3",
			"username":     user,
		},
	}
	step1Body, err := json.Marshal(step1Payload)
	if err != nil {
		return err
	}
	status, respBytes, err := c.postRootJSON(ctx, step1Body)
	if err != nil {
		return fmt.Errorf("tplink stok login connect: %w", err)
	}
	if status == http.StatusNotFound || status == http.StatusForbidden {
		return fmt.Errorf("tplink stok endpoint rejected (HTTP %d): %w", status, ErrUnsupported)
	}
	if status < 200 || status >= 300 {
		return fmt.Errorf("tplink stok login HTTP %d", status)
	}

	var r1 stokLoginResponse
	if err := json.Unmarshal(respBytes, &r1); err != nil {
		return fmt.Errorf("tplink stok login decode: %w", err)
	}

	// Immediate account lock check — never retry or probe further.
	if r1.ErrorCode == -40404 || r1.ErrorCode == -40407 {
		return fmt.Errorf("tplink login: %w (code %d)", ErrAccountLocked, r1.ErrorCode)
	}

	// Case 1: Firmware returned v3 challenge nonce (error_code == -40413).
	if r1.ErrorCode == -40413 && r1.Result.Data.Nonce != "" {
		encTypes := r1.Result.Data.EncryptType
		supportsV3 := len(encTypes) == 0 || containsStringFold(encTypes, "3")
		if supportsV3 {
			nonce := r1.Result.Data.Nonce
			hashedPwd := HashPasswordSHA256(cred)
			digestPasswd := ComputeDigestPasswdV3(hashedPwd, cnonce, nonce)

			step2Payload := map[string]any{
				"method": "login",
				"params": map[string]any{
					"cnonce":        cnonce,
					"digest_passwd": digestPasswd,
					"encrypt_type":  "3",
					"username":      user,
				},
			}
			step2Body, err := json.Marshal(step2Payload)
			if err != nil {
				return err
			}
			status2, resp2Bytes, err := c.postRootJSON(ctx, step2Body)
			if err != nil {
				return fmt.Errorf("tplink stok v3 login step2: %w", err)
			}
			if status2 < 200 || status2 >= 300 {
				return fmt.Errorf("tplink stok v3 login step2 HTTP %d", status2)
			}
			var r2 stokLoginResponse
			if err := json.Unmarshal(resp2Bytes, &r2); err != nil {
				return fmt.Errorf("tplink stok v3 login step2 decode: %w", err)
			}
			if r2.ErrorCode == -40404 || r2.ErrorCode == -40407 {
				return fmt.Errorf("tplink login: %w (code %d)", ErrAccountLocked, r2.ErrorCode)
			}
			if r2.ErrorCode == 0 && r2.Result.Stok != "" {
				lsk, ivb := DeriveSessionKeysV3(hashedPwd, cnonce, nonce)
				startSeq := r2.Result.StartSeq
				if startSeq <= 0 {
					startSeq = 1
				}
				c.mu.Lock()
				ZeroBytes(c.lsk)
				ZeroBytes(c.ivb)
				c.plane = PlaneStok
				c.authGen = AuthGenV3
				c.stok = r2.Result.Stok
				c.seq = startSeq
				c.cnonce = cnonce
				c.hashedPwd = hashedPwd
				c.lsk = lsk
				c.ivb = ivb
				c.mu.Unlock()
				return nil
			}
			if r2.ErrorCode == -40401 || r2.ErrorCode == -40413 {
				return fmt.Errorf("tplink v3 login rejected (code %d): %w", r2.ErrorCode, ErrAuthFailed)
			}
			return mapStokError("login", r2.ErrorCode)
		}
		// If device explicitly advertises only unfamiliar/cloud-locked encrypt_type
		// (not 1, 2, or 3), fail auth so Plane 2 ONVIF fallback can engage.
		if !containsStringFold(encTypes, "1") && !containsStringFold(encTypes, "2") {
			return fmt.Errorf("tplink unsupported encrypt_type %v: %w", encTypes, ErrAuthFailed)
		}
	}

	// Case 2: Legacy MD5 login (`hashed: true`, uppercase MD5 hex).
	return c.loginLegacyMD5(ctx, user, cred)
}

func (c *Client) loginLegacyMD5(ctx context.Context, user, cred string) error {
	payload := map[string]any{
		"method": "login",
		"params": map[string]any{
			"hashed":   true,
			"username": user,
			"password": HashPasswordMD5(cred),
		},
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	status, respBytes, err := c.postRootJSON(ctx, body)
	if err != nil {
		return fmt.Errorf("tplink legacy login: %w", err)
	}
	if status < 200 || status >= 300 {
		return fmt.Errorf("tplink legacy login HTTP %d", status)
	}
	var r stokLoginResponse
	if err := json.Unmarshal(respBytes, &r); err != nil {
		return fmt.Errorf("tplink legacy login decode: %w", err)
	}
	if r.ErrorCode == -40404 || r.ErrorCode == -40407 {
		return fmt.Errorf("tplink login: %w (code %d)", ErrAccountLocked, r.ErrorCode)
	}
	if r.ErrorCode == 0 && r.Result.Stok != "" {
		c.mu.Lock()
		ZeroBytes(c.lsk)
		ZeroBytes(c.ivb)
		c.lsk = nil
		c.ivb = nil
		c.plane = PlaneStok
		c.authGen = AuthGenLegacyMD5
		c.stok = r.Result.Stok
		c.mu.Unlock()
		return nil
	}
	if r.ErrorCode == -40401 || r.ErrorCode == -40413 {
		return fmt.Errorf("tplink legacy login rejected (code %d): %w", r.ErrorCode, ErrAuthFailed)
	}
	return mapStokError("legacyLogin", r.ErrorCode)
}

// activateONVIFPlane probes candidate ONVIF ports (custom onvifPort, or :2020 -> :80)
// and verifies connectivity via GetDeviceInfo.
func (c *Client) activateONVIFPlane(ctx context.Context, priorErr error) error {
	c.mu.Lock()
	existing := c.onvif
	host := c.host
	port := c.port
	onvifPort := c.onvifPort
	user := c.username
	cred := c.password
	timeout := c.timeout
	dialFn := c.dialFn
	c.mu.Unlock()

	if existing != nil {
		info, err := existing.GetDeviceInfo(ctx)
		if err != nil {
			if priorErr != nil {
				return priorErr
			}
			return err
		}
		c.mu.Lock()
		c.plane = PlaneONVIF
		c.devInfo = &info
		if info.IsNVR {
			c.isNVR = true
		}
		c.mu.Unlock()
		return nil
	}

	ports := make([]int, 0, 3)
	addPort := func(p int) {
		if p <= 0 || p > 65535 {
			return
		}
		for _, ex := range ports {
			if ex == p {
				return
			}
		}
		ports = append(ports, p)
	}
	if onvifPort > 0 {
		addPort(onvifPort)
	} else {
		if port == DefaultONVIFPort {
			addPort(DefaultONVIFPort)
			addPort(DefaultHTTPPort)
		} else {
			addPort(DefaultONVIFPort)
			addPort(DefaultHTTPPort)
			if port != DefaultHTTPSPort {
				addPort(port)
			}
		}
	}

	factory := currentONVIFBackendFactory()
	var lastErr error
	for _, p := range ports {
		if ctx != nil && ctx.Err() != nil {
			return ctx.Err()
		}
		b, err := factory(ONVIFBackendConfig{
			Host:        host,
			Port:        p,
			Username:    user,
			Password:    cred,
			Timeout:     timeout,
			DialContext: dialFn,
		})
		if err != nil {
			lastErr = err
			continue
		}
		info, err := b.GetDeviceInfo(ctx)
		if err == nil {
			c.mu.Lock()
			c.plane = PlaneONVIF
			c.onvif = b
			c.onvifPort = p
			c.devInfo = &info
			if info.IsNVR {
				c.isNVR = true
			}
			c.mu.Unlock()
			return nil
		}
		_ = b.Close()
		lastErr = err
	}
	if priorErr != nil {
		return priorErr
	}
	if lastErr != nil {
		return lastErr
	}
	return ErrAuthFailed
}

// ONVIF returns the active Plane 2 ONVIFBackend (initializing it on demand when
// possible). Used by package camera adapters for Plane 2 fallback operations.
func (c *Client) ONVIF(ctx context.Context) (ONVIFBackend, error) {
	return c.getONVIF(ctx)
}

// getONVIF returns the active Plane 2 backend, initializing it on demand if possible.
func (c *Client) getONVIF(ctx context.Context) (ONVIFBackend, error) {
	c.mu.Lock()
	b := c.onvif
	c.mu.Unlock()
	if b != nil {
		return b, nil
	}
	if err := c.ensureAuth(ctx); err != nil {
		return nil, err
	}
	c.mu.Lock()
	b = c.onvif
	c.mu.Unlock()
	if b != nil {
		return b, nil
	}
	// Best-effort secondary ONVIF probe (e.g. SnapshotUri fallback while on PlaneStok).
	c.mu.Lock()
	host, onvifPort, user, cred, timeout, dialFn := c.host, c.onvifPort, c.username, c.password, c.timeout, c.dialFn
	c.mu.Unlock()
	if onvifPort <= 0 {
		onvifPort = DefaultONVIFPort
	}
	factory := currentONVIFBackendFactory()
	nb, err := factory(ONVIFBackendConfig{
		Host:        host,
		Port:        onvifPort,
		Username:    user,
		Password:    cred,
		Timeout:     timeout,
		DialContext: dialFn,
	})
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	if c.onvif == nil {
		c.onvif = nb
	} else {
		_ = nb.Close()
		nb = c.onvif
	}
	c.mu.Unlock()
	return nb, nil
}

// CallDS sends one JSON-RPC request to `/stok=<token>/ds`, wrapping it in
// AES-128-CBC `securePassthrough` + `Seq`/`Tapo_tag` when on Gen v3, or sending
// plaintext JSON on Legacy MD5. Auto re-logins once on `-40401` / `-40413`.
func (c *Client) CallDS(ctx context.Context, payload any) (json.RawMessage, error) {
	if err := c.ensureAuth(ctx); err != nil {
		return nil, err
	}
	if c.IsONVIFOnly() {
		return nil, fmt.Errorf("tplink stok RPC unavailable on ONVIF-only plane: %w", ErrAuthorityDenied)
	}

	plainBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("tplink marshal ds request: %w", err)
	}

	for attempt := 0; attempt < 2; attempt++ {
		raw, code, usedStok, err := c.sendDSOnce(ctx, plainBytes)
		if err != nil {
			if (code == -40401 || code == -40413) && attempt == 0 {
				if rerr := c.reloginOnce(ctx, usedStok); rerr != nil {
					return nil, rerr
				}
				continue
			}
			return nil, err
		}
		return raw, nil
	}
	return nil, ErrSessionExpired
}

func (c *Client) sendDSOnce(ctx context.Context, plainBytes []byte) (json.RawMessage, int, string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	c.mu.Lock()
	authGen := c.authGen
	stok := c.stok
	cnonce := c.cnonce
	hashedPwd := c.hashedPwd
	var lsk, ivb []byte
	var seq int64
	if authGen == AuthGenV3 {
		lsk = append([]byte(nil), c.lsk...)
		ivb = append([]byte(nil), c.ivb...)
		seq = c.seq
		c.seq++
	}
	c.mu.Unlock()

	if stok == "" {
		return nil, -40401, "", ErrSessionExpired
	}

	endpoint := c.baseURL() + "/stok=" + stok + "/ds"
	var wireBody []byte
	var tapoTag string
	if authGen == AuthGenV3 {
		encReq, err := EncryptAES128CBCBase64(lsk, ivb, plainBytes)
		if err != nil {
			ZeroBytes(lsk)
			ZeroBytes(ivb)
			return nil, 0, stok, err
		}
		wireBody, err = json.Marshal(map[string]any{
			"method": "securePassthrough",
			"params": map[string]any{
				"request": encReq,
			},
		})
		if err != nil {
			ZeroBytes(lsk)
			ZeroBytes(ivb)
			return nil, 0, stok, err
		}
		tapoTag = ComputeTapoTag(hashedPwd, cnonce, wireBody, seq)
	} else {
		wireBody = plainBytes
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(wireBody))
	if err != nil {
		ZeroBytes(lsk)
		ZeroBytes(ivb)
		return nil, 0, stok, fmt.Errorf("tplink ds request build: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if authGen == AuthGenV3 {
		req.Header.Set("Seq", strconv.FormatInt(seq, 10))
		req.Header.Set("Tapo_tag", tapoTag)
	}

	resp, err := c.httpDoer().Do(req)
	if err != nil {
		ZeroBytes(lsk)
		ZeroBytes(ivb)
		// Never leak raw stok URL in error messages.
		return nil, 0, stok, fmt.Errorf("tplink POST /stok=***/ds failed: %s", sanitizeStokText(err.Error(), stok))
	}
	defer resp.Body.Close()

	respBytes, rerr := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if rerr != nil {
		ZeroBytes(lsk)
		ZeroBytes(ivb)
		return nil, 0, stok, fmt.Errorf("tplink read /stok=***/ds response: %w", rerr)
	}
	if resp.StatusCode == http.StatusUnauthorized {
		ZeroBytes(lsk)
		ZeroBytes(ivb)
		return nil, -40401, stok, mapStokError("ds", -40401)
	}
	if resp.StatusCode == http.StatusForbidden {
		ZeroBytes(lsk)
		ZeroBytes(ivb)
		return nil, -40402, stok, mapStokError("ds", -40402)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		ZeroBytes(lsk)
		ZeroBytes(ivb)
		return nil, 0, stok, fmt.Errorf("tplink POST /stok=***/ds HTTP %d", resp.StatusCode)
	}

	innerBytes := respBytes
	if authGen == AuthGenV3 {
		var outer struct {
			ErrorCode int `json:"error_code"`
			Result    struct {
				Response string `json:"response"`
			} `json:"result"`
		}
		if err := json.Unmarshal(respBytes, &outer); err != nil {
			ZeroBytes(lsk)
			ZeroBytes(ivb)
			return nil, 0, stok, fmt.Errorf("tplink decode securePassthrough envelope: %w", err)
		}
		if outer.ErrorCode != 0 {
			ZeroBytes(lsk)
			ZeroBytes(ivb)
			return nil, outer.ErrorCode, stok, mapStokError("securePassthrough", outer.ErrorCode)
		}
		if outer.Result.Response != "" {
			dec, derr := DecryptAES128CBCBase64(lsk, ivb, outer.Result.Response)
			ZeroBytes(lsk)
			ZeroBytes(ivb)
			if derr != nil {
				return nil, 0, stok, derr
			}
			innerBytes = dec
		} else {
			ZeroBytes(lsk)
			ZeroBytes(ivb)
		}
	}

	var codeCheck struct {
		ErrorCode int `json:"error_code"`
	}
	if err := json.Unmarshal(innerBytes, &codeCheck); err != nil {
		return nil, 0, stok, fmt.Errorf("tplink decode ds response: %w", err)
	}
	if codeCheck.ErrorCode != 0 {
		return innerBytes, codeCheck.ErrorCode, stok, mapStokError("ds", codeCheck.ErrorCode)
	}
	return json.RawMessage(innerBytes), 0, stok, nil
}

func sanitizeStokText(msg, stok string) string {
	if stok == "" {
		return msg
	}
	return strings.ReplaceAll(msg, stok, "***")
}

// DSGet executes `{"method":"get", module: spec}` against `/stok=<token>/ds`.
func (c *Client) DSGet(ctx context.Context, module string, spec any) (json.RawMessage, error) {
	return c.CallDS(ctx, map[string]any{
		"method": "get",
		module:   spec,
	})
}

// DSSet executes `{"method":"set", module: spec}` against `/stok=<token>/ds`.
func (c *Client) DSSet(ctx context.Context, module string, spec any) (json.RawMessage, error) {
	return c.CallDS(ctx, map[string]any{
		"method": "set",
		module:   spec,
	})
}

// DSDo executes `{"method":"do", module: spec}` against `/stok=<token>/ds`.
func (c *Client) DSDo(ctx context.Context, module string, spec any) (json.RawMessage, error) {
	return c.CallDS(ctx, map[string]any{
		"method": "do",
		module:   spec,
	})
}

// DSMultiple executes a batched `multipleRequest` over `/stok=<token>/ds`.
func (c *Client) DSMultiple(ctx context.Context, requests []DSRequest) ([]DSResponseItem, error) {
	raw, err := c.CallDS(ctx, map[string]any{
		"method": "multipleRequest",
		"params": map[string]any{
			"requests": requests,
		},
	})
	if err != nil {
		return nil, err
	}
	var env struct {
		ErrorCode int `json:"error_code"`
		Result    struct {
			Responses []DSResponseItem `json:"responses"`
		} `json:"result"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, fmt.Errorf("tplink decode multipleRequest: %w", err)
	}
	if env.ErrorCode != 0 {
		return nil, mapStokError("multipleRequest", env.ErrorCode)
	}
	return env.Result.Responses, nil
}

// --- Shared parsing helpers used across stok_media_events.go & stok_system_nvr.go ---

func isNVRModel(model, devType string) bool {
	uModel := strings.ToUpper(strings.TrimSpace(model))
	uType := strings.ToUpper(strings.TrimSpace(devType))
	return strings.Contains(uModel, "NVR") || strings.Contains(uType, "NVR")
}

func parseTPLinkBool(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case string:
		switch strings.ToLower(strings.TrimSpace(x)) {
		case "on", "true", "1", "yes", "enable", "enabled", "open", "start":
			return true
		default:
			return false
		}
	case float64:
		return x != 0
	case int:
		return x != 0
	case int64:
		return x != 0
	case json.Number:
		n, _ := x.Int64()
		return n != 0
	default:
		return false
	}
}

func formatTPLinkOnOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

func anyToInt(v any) int {
	switch x := v.(type) {
	case int:
		return x
	case int64:
		return int(x)
	case float64:
		return int(x)
	case json.Number:
		if n, err := x.Int64(); err == nil {
			return int(n)
		}
		if f, err := x.Float64(); err == nil {
			return int(f)
		}
	case string:
		s := strings.TrimSpace(x)
		if n, err := strconv.Atoi(s); err == nil {
			return n
		}
		if f, err := strconv.ParseFloat(s, 64); err == nil {
			return int(f)
		}
	}
	return 0
}

func anyToInt64(v any) int64 {
	switch x := v.(type) {
	case int64:
		return x
	case int:
		return int64(x)
	case float64:
		return int64(x)
	case json.Number:
		if n, err := x.Int64(); err == nil {
			return n
		}
		if f, err := x.Float64(); err == nil {
			return int64(f)
		}
	case string:
		s := strings.TrimSpace(x)
		if n, err := strconv.ParseInt(s, 10, 64); err == nil {
			return n
		}
		if f, err := strconv.ParseFloat(s, 64); err == nil {
			return int64(f)
		}
	}
	return 0
}

func anyToFloat(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case int:
		return float64(x)
	case int64:
		return float64(x)
	case json.Number:
		f, _ := x.Float64()
		return f
	case string:
		f, _ := strconv.ParseFloat(strings.TrimSpace(x), 64)
		return f
	}
	return 0
}

func anyToString(v any) string {
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x)
	case float64:
		if x == float64(int64(x)) {
			return strconv.FormatInt(int64(x), 10)
		}
		return strconv.FormatFloat(x, 'f', -1, 64)
	case int:
		return strconv.Itoa(x)
	case int64:
		return strconv.FormatInt(x, 10)
	case json.Number:
		return x.String()
	default:
		return ""
	}
}

// parseTPLinkFPS decodes Tapo/VIGI frame_rate values such as "65536/20",
// "20/1", "25", or numeric 25.
func parseTPLinkFPS(v any) int {
	s := anyToString(v)
	if s == "" {
		return 0
	}
	if numStr, denStr, ok := strings.Cut(s, "/"); ok {
		num, e1 := strconv.Atoi(strings.TrimSpace(numStr))
		den, e2 := strconv.Atoi(strings.TrimSpace(denStr))
		if e1 == nil && e2 == nil && den > 0 {
			// Tapo encodes 20 fps as "65536/20" (fixed-point base 65536 / fps)
			// or standard rational "20/1".
			if num == 65536 || num == 65535 {
				return den
			}
			if den == 1 {
				return num
			}
			return num / den
		}
	}
	return anyToInt(v)
}

func normalizeCodec(raw string) string {
	switch strings.ToUpper(strings.TrimSpace(raw)) {
	case "H265", "H.265", "HEVC", "H265+", "H.265+":
		return "H.265"
	case "H264", "H.264", "AVC", "H264+", "H.264+":
		return "H.264"
	case "MJPEG", "MJPG", "JPEG":
		return "MJPEG"
	default:
		return strings.TrimSpace(raw)
	}
}

func denormCodecStok(codec string) string {
	switch strings.ToUpper(strings.TrimSpace(codec)) {
	case "H265", "H.265", "HEVC", "H265+", "H.265+":
		return "H265"
	case "H264", "H.264", "AVC", "H264+", "H.264+":
		return "H264"
	case "MJPEG", "MJPG", "JPEG":
		return "MJPEG"
	default:
		return strings.ToUpper(strings.TrimSpace(codec))
	}
}

func normalizeAudioCodec(raw string) string {
	switch strings.ToUpper(strings.TrimSpace(raw)) {
	case "G711ALAW", "G711A", "G.711A", "PCMA":
		return "G.711A"
	case "G711ULAW", "G711U", "G.711U", "PCMU", "G711", "G.711":
		return "G.711U"
	case "AAC", "MPEG4-GENERIC":
		return "AAC"
	default:
		return strings.TrimSpace(raw)
	}
}

func parseResolutionStr(raw string) (int, int) {
	raw = strings.ToLower(strings.TrimSpace(raw))
	raw = strings.ReplaceAll(raw, "x", "*")
	if wStr, hStr, ok := strings.Cut(raw, "*"); ok {
		w, e1 := strconv.Atoi(strings.TrimSpace(wStr))
		h, e2 := strconv.Atoi(strings.TrimSpace(hStr))
		if e1 == nil && e2 == nil && w > 0 && h > 0 {
			return w, h
		}
	}
	return 0, 0
}

func decodeSectionMap(raw json.RawMessage, module string) (map[string]any, error) {
	var top map[string]any
	if err := json.Unmarshal(raw, &top); err != nil {
		return nil, err
	}
	if mod, ok := top[module].(map[string]any); ok {
		return mod, nil
	}
	// Some firmware nests under "result".
	if res, ok := top["result"].(map[string]any); ok {
		if mod, ok := res[module].(map[string]any); ok {
			return mod, nil
		}
		return res, nil
	}
	return top, nil
}
