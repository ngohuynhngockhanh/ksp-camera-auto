// Package tiandy is a 100% pure-Go (CGO_ENABLED=0) client for Tiandy IP cameras
// and NVRs (e.g. TC-C130N, TC-C131N, TC-C14XN, 2025 IPCs, and legacy TC-R3440
// NVRs), covering full device configuration, ONVIF supplements, native HTTP JPEG
// snapshots, and RTSP media playback without any cgo or vendor C NetSDK:
//
//   - Unified Dual-Auth HTTP Control Plane (transport.go) — Auto-resolves HTTP
//     port (:80 default, fallback :8081 for legacy TC-R3440 NVR when Port is
//     unset/554/3001) and auto-negotiates auth by probing
//     /CGI/Security/SessionCheck:
//     * 2025 Tiandy IPCs (:80) & legacy TC-R3440 NVR (:8081): SessionCheck ->
//       iterated SHA-256 Logon -> HttpSession header.
//     * 2022-2024 NVSS_V26.1/V26.2 IPCs (:80): RFC 2617 HTTP Digest (MD5,
//       realm="CGI") with cached nonce, monotonic nc, and single fresh-nonce
//       retry on 401.
//   - Native HTTP Snapshot (snapshot.go) — GET /onvif/getsnapshot/?channel={ch}
//     (HTTP Digest realm="gSOAP Web Service") with automatic RTSP/ffmpeg fallback
//     for legacy NVRs.
//   - ONVIF Supplement (transport.go / system_net.go / media_events.go) — SOAP
//     1.2 with WS-UsernameToken SHA-1 Digest + HTTP Digest for GetUsers,
//     CreateUsers/DeleteUsers/SetUser, and PTZ GetPresets fallback.
//   - RTSP Media Plane (:554) — Live (/1/1?transmode=unicast&profile=vaom for
//     IPCs, /cam/realmonitor for NVRs) and Dahua-format playback-by-time
//     (/cam/playback?...starttime/endtime).
package tiandy

import (
	"context"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// rtspPort is the default Tiandy RTSP port (kept for mediafind.go & playback.go).
const rtspPort = DefaultRTSPPort

// Client holds connection parameters and the lazy unified HTTP/ONVIF/RTSP
// transport for one Tiandy device. New / NewWithPort never touch the network,
// so camera.Open always succeeds and any connectivity/credential error surfaces
// on the first real call.
type Client struct {
	host        string
	port        int
	rtspPort    int
	user        string
	pass        string
	timeout     time.Duration
	isNVRHint   bool
	dialContext func(ctx context.Context, network, addr string) (net.Conn, error)

	mu sync.Mutex
	tr *httpTransport
}

// New builds a Client for host with the given credentials using smart HTTP port
// resolution (:80 primary, :8081 legacy fallback) and RTSP :554.
func New(host, user, pass string, timeout time.Duration) *Client {
	return NewWithPort(host, 0, user, pass, timeout)
}

// NewWithPort builds a Client with an explicit HTTP control port. When port is
// 0, 554, or 3001, the HTTP transport automatically tries :80 first and falls
// back to :8081 (legacy TC-R3440 NVR) if :80 is unreachable.
func NewWithPort(host string, port int, user, pass string, timeout time.Duration) *Client {
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	return &Client{
		host:     strings.TrimSpace(host),
		port:     port,
		rtspPort: DefaultRTSPPort,
		user:     user,
		pass:     pass,
		timeout:  timeout,
	}
}

// SetPort sets or updates the HTTP control port before the first request.
func (c *Client) SetPort(port int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.port = port
	if c.tr != nil {
		c.tr.Close()
		c.tr = nil
	}
}

// SetRTSPPort overrides the RTSP port (defaults to 554).
func (c *Client) SetRTSPPort(port int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if port > 0 && port <= 65535 {
		c.rtspPort = port
	}
}

// SetNVRHint hints that the target is a multi-channel NVR (e.g. TC-R3440).
func (c *Client) SetNVRHint(isNVR bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.isNVRHint = isNVR
}

// SetDialContext sets an optional custom TCP dialer (e.g. outbound proxy or test stub).
func (c *Client) SetDialContext(fn func(ctx context.Context, network, addr string) (net.Conn, error)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.dialContext = fn
	if c.tr != nil {
		c.tr.Close()
		c.tr = nil
	}
}

// Host returns the configured host.
func (c *Client) Host() string { return c.host }

// Username returns the configured username.
func (c *Client) Username() string { return c.user }

// HTTPPort returns the active resolved HTTP control port (or configured default).
func (c *Client) HTTPPort() int {
	return c.getTransport().activePort()
}

// AuthMode returns the negotiated HTTP auth mode ("session", "digest", or "unknown").
func (c *Client) AuthMode() string {
	return c.getTransport().activeAuthMode()
}

// effectiveRTSPPort returns the configured RTSP port or DefaultRTSPPort.
func (c *Client) effectiveRTSPPort() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.rtspPort > 0 && c.rtspPort <= 65535 {
		return c.rtspPort
	}
	return DefaultRTSPPort
}

func (c *Client) getTransport() *httpTransport {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.tr == nil {
		c.tr = newHTTPTransport(c.host, c.port, c.user, c.pass, c.timeout, c.dialContext)
	}
	return c.tr
}

// Do executes an authenticated CGI/ISAPI XML request over the dual-auth HTTP transport.
func (c *Client) Do(ctx context.Context, method, path string, body []byte) ([]byte, error) {
	return c.getTransport().Do(ctx, method, path, body)
}

// DoRaw executes an authenticated HTTP request returning raw bytes, headers, and status.
func (c *Client) DoRaw(ctx context.Context, method, path string, body []byte, contentType string) ([]byte, http.Header, int, error) {
	return c.getTransport().doBinary(ctx, method, path, body, contentType, nil)
}

// DoONVIF executes a SOAP 1.2 ONVIF request with WS-UsernameToken SHA-1 Digest
// and HTTP Digest authentication.
func (c *Client) DoONVIF(ctx context.Context, path, soapAction, innerBody string) ([]byte, error) {
	return c.getTransport().DoONVIF(ctx, path, soapAction, innerBody)
}

// Close releases idle HTTP connections held by the client.
func (c *Client) Close() error {
	c.mu.Lock()
	tr := c.tr
	c.mu.Unlock()
	if tr != nil {
		tr.Close()
	}
	return nil
}
