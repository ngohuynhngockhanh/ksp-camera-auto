// Package onvif implements a pure-Go (CGO_ENABLED=0, zero third-party deps)
// universal ONVIF Profile S / Profile T / Profile G client for IP cameras and
// NVRs. It handles real-world multi-vendor quirks including dynamic XAddr
// discovery and NAT/malformed-URL rewriting, unauthenticated clock-offset
// synchronization prior to WS-UsernameToken PasswordDigest authentication,
// RFC 2617/7616 HTTP Digest (MD5/MD5-sess/SHA-256/SHA-256-sess) and Basic
// fallbacks, Media2-first with Media1 fallback, non-numeric profile topology
// graphs, Imaging native-range scaling, PTZ placeholder filtering, and Profile
// G event search and replay.
package onvif

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/proxy"
)

const (
	// DefaultPort is the default ONVIF HTTP control port.
	DefaultPort = 80
	// DefaultRTSPPort is the default RTSP media port.
	DefaultRTSPPort = 554
)

// Canonical ONVIF service WSDL namespaces.
const (
	NSDevice    = "http://www.onvif.org/ver10/device/wsdl"
	NSMedia1    = "http://www.onvif.org/ver10/media/wsdl"
	NSMedia2    = "http://www.onvif.org/ver20/media/wsdl"
	NSImaging   = "http://www.onvif.org/ver20/imaging/wsdl"
	NSPTZ       = "http://www.onvif.org/ver20/ptz/wsdl"
	NSDeviceIO  = "http://www.onvif.org/ver10/deviceIO/wsdl"
	NSEvents    = "http://www.onvif.org/ver10/events/wsdl"
	NSAnalytics = "http://www.onvif.org/ver20/analytics/wsdl"
	NSRecording = "http://www.onvif.org/ver10/recording/wsdl"
	NSSearch    = "http://www.onvif.org/ver10/search/wsdl"
	NSReplay    = "http://www.onvif.org/ver10/replay/wsdl"
)

// Sentinel errors returned by Client operations.
var (
	ErrAuthFailed      = errors.New("onvif: authentication failed")
	ErrAccountLocked   = errors.New("onvif: user account temporarily locked")
	ErrAuthorityDenied = errors.New("onvif: authority denied")
	ErrInvalidParam    = errors.New("onvif: invalid parameter")
	ErrUnsupported     = errors.New("onvif: operation unsupported")
)

const soapEnvelopePrefix = `<?xml version="1.0" encoding="UTF-8"?><s:Envelope` +
	` xmlns:s="http://www.w3.org/2003/05/soap-envelope"` +
	` xmlns:tds="http://www.onvif.org/ver10/device/wsdl"` +
	` xmlns:trt="http://www.onvif.org/ver10/media/wsdl"` +
	` xmlns:tr2="http://www.onvif.org/ver20/media/wsdl"` +
	` xmlns:timg="http://www.onvif.org/ver20/imaging/wsdl"` +
	` xmlns:tptz="http://www.onvif.org/ver20/ptz/wsdl"` +
	` xmlns:tmd="http://www.onvif.org/ver10/deviceIO/wsdl"` +
	` xmlns:trc="http://www.onvif.org/ver10/recording/wsdl"` +
	` xmlns:tse="http://www.onvif.org/ver10/search/wsdl"` +
	` xmlns:trp="http://www.onvif.org/ver10/replay/wsdl"` +
	` xmlns:tt="http://www.onvif.org/ver10/schema"` +
	` xmlns:tns1="http://www.onvif.org/ver10/topics">`

// SOAPError carries non-200 HTTP or SOAP Fault details for diagnostics without
// ever embedding credentials.
type SOAPError struct {
	Path       string
	StatusCode int
	Subcode    string
	Reason     string
	Body       string
}

func (e *SOAPError) Error() string {
	if e.Subcode != "" || e.Reason != "" {
		return fmt.Sprintf("onvif %s HTTP %d SOAP Fault (%s: %s)", e.Path, e.StatusCode, e.Subcode, e.Reason)
	}
	return fmt.Sprintf("onvif %s HTTP %d: %s", e.Path, e.StatusCode, truncateString(e.Body, 240))
}

func truncateString(s string, max int) string {
	s = strings.TrimSpace(s)
	if len(s) <= max {
		return s
	}
	return s[:max] + "..."
}

func isHTTPNotFound(err error) bool {
	if err == nil {
		return false
	}
	var se *SOAPError
	if errors.As(err, &se) {
		return se.StatusCode == http.StatusNotFound || se.StatusCode == http.StatusMethodNotAllowed
	}
	return false
}

// Client is a concurrency-safe pure-Go ONVIF Profile S/T/G client.
type Client struct {
	host           string
	port           int
	rtspPort       int
	customRTSPPort bool
	scheme         string
	username       string
	secret         string
	baseURL        string
	timeout        time.Duration
	httpClient     *http.Client
	dialFn         func(ctx context.Context, network, addr string) (net.Conn, error)

	mu              sync.Mutex
	clockSynced     bool
	clockOffset     time.Duration
	devLoc          *time.Location
	authSucceeded   bool
	servicesLoaded   bool
	services         map[string]ServiceInfo
	serviceList      []ServiceInfo
	media2Caps       Media2Capabilities
	media2CapsProbed bool
	topologyLoaded   bool
	topology        []ChannelTopology
	devInfo         *DeviceInfo
	digestChallenge *digestChallenge
	digestNC        uint32
	rtspLiveCache   map[string]string
}

// New constructs a new ONVIF Client targeting host:port. No network I/O is
// performed until the first method call. Port 443 automatically selects HTTPS
// with InsecureSkipVerify (self-signed camera certificates).
func New(host string, port int, username, secret string, timeout time.Duration) *Client {
	host = strings.TrimSpace(host)
	if port <= 0 {
		port = DefaultPort
	}
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	scheme := "http"
	var tlsCfg *tls.Config
	if port == 443 {
		scheme = "https"
		tlsCfg = &tls.Config{InsecureSkipVerify: true} //nolint:gosec // self-signed embedded camera certs
	}
	baseURL := fmt.Sprintf("%s://%s", scheme, net.JoinHostPort(host, strconv.Itoa(port)))
	tr := proxy.HTTPTransportWithTimeout(nil, timeout)
	if tlsCfg != nil {
		tr.TLSClientConfig = tlsCfg
	}
	return &Client{
		host:     host,
		port:     port,
		rtspPort: DefaultRTSPPort,
		scheme:   scheme,
		username: strings.TrimSpace(username),
		secret:   secret,
		baseURL:  baseURL,
		timeout:  timeout,
		httpClient: &http.Client{
			Timeout:   timeout,
			Transport: tr,
		},
	}
}

// NewWithBaseURL constructs an ONVIF Client from a full http:// or https://
// base URL (useful for TLS on custom ports or httptest servers).
func NewWithBaseURL(rawBaseURL, username, secret string, timeout time.Duration) (*Client, error) {
	u, err := url.Parse(strings.TrimSpace(rawBaseURL))
	if err != nil || u.Hostname() == "" {
		return nil, fmt.Errorf("%w: invalid base URL %q", ErrInvalidParam, rawBaseURL)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		scheme = "http"
	}
	port := DefaultPort
	if scheme == "https" {
		port = 443
	}
	if ps := u.Port(); ps != "" {
		if p, perr := strconv.Atoi(ps); perr == nil && p > 0 && p <= 65535 {
			port = p
		}
	}
	c := New(u.Hostname(), port, username, secret, timeout)
	c.SetScheme(scheme)
	return c, nil
}

// SetScheme switches the client transport between "http" and "https".
func (c *Client) SetScheme(scheme string) {
	if c == nil {
		return
	}
	scheme = strings.ToLower(strings.TrimSpace(scheme))
	if scheme != "http" && scheme != "https" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.scheme = scheme
	c.baseURL = fmt.Sprintf("%s://%s", scheme, net.JoinHostPort(c.host, strconv.Itoa(c.port)))
	c.rebuildHTTPClientLocked()
}

// SetDialContext installs a custom TCP dialer (e.g. outbound proxy RouterDialer).
func (c *Client) SetDialContext(dialFn func(ctx context.Context, network, addr string) (net.Conn, error)) {
	if c == nil || dialFn == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.dialFn = dialFn
	c.rebuildHTTPClientLocked()
}

func (c *Client) rebuildHTTPClientLocked() {
	var tlsCfg *tls.Config
	if c.scheme == "https" {
		tlsCfg = &tls.Config{InsecureSkipVerify: true} //nolint:gosec // self-signed embedded camera certs
	}
	tr := proxy.HTTPTransportWithTimeout(nil, c.timeout)
	if tlsCfg != nil {
		tr.TLSClientConfig = tlsCfg
	}
	if c.dialFn != nil {
		tr.DialContext = c.dialFn
	}
	c.httpClient = &http.Client{
		Timeout:   c.timeout,
		Transport: tr,
	}
}

// SetRTSPPort overrides the RTSP port used when building live/replay RTSP URLs.
func (c *Client) SetRTSPPort(port int) {
	if c == nil || port <= 0 || port > 65535 {
		return
	}
	c.mu.Lock()
	c.rtspPort = port
	c.customRTSPPort = true
	c.mu.Unlock()
}

// Host returns the configured camera host/IP.
func (c *Client) Host() string { return c.host }

// Port returns the configured ONVIF HTTP/HTTPS control port.
func (c *Client) Port() int { return c.port }

// RTSPPort returns the configured or default RTSP port.
func (c *Client) RTSPPort() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.rtspPort
}

// BaseURL returns the normalized scheme://host:port base URL.
func (c *Client) BaseURL() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.baseURL
}

// Close releases idle HTTP connections and clears cached session state.
func (c *Client) Close() error {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	hc := c.httpClient
	c.digestChallenge = nil
	c.digestNC = 0
	c.topology = nil
	c.topologyLoaded = false
	c.rtspLiveCache = nil
	c.mu.Unlock()
	if hc != nil {
		hc.CloseIdleConnections()
	}
	return nil
}

// InvalidateTopology clears cached profile topology so the next read queries
// live device state (called automatically after encoder configuration writes).
func (c *Client) InvalidateTopology() {
	c.mu.Lock()
	c.topologyLoaded = false
	c.topology = nil
	c.rtspLiveCache = nil
	c.mu.Unlock()
}

func (c *Client) getHTTPClient() *http.Client {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.httpClient
}

// parseSOAPFault inspects a SOAP 1.2 or SOAP 1.1 response body for a Fault element.
func parseSOAPFault(data []byte) (subcode, reason string, isFault bool) {
	if !bytes.Contains(data, []byte(":Fault")) && !bytes.Contains(data, []byte("<Fault")) {
		return "", "", false
	}
	var env struct {
		Body struct {
			Fault *struct {
				Code struct {
					Value   string `xml:"Value"`
					Subcode struct {
						Value   string `xml:"Value"`
						Subcode struct {
							Value string `xml:"Value"`
						} `xml:"Subcode"`
					} `xml:"Subcode"`
				} `xml:"Code"`
				Reason struct {
					Text []string `xml:"Text"`
				} `xml:"Reason"`
				FaultCode   string `xml:"faultcode"`
				FaultString string `xml:"faultstring"`
			} `xml:"Fault"`
		} `xml:"Body"`
	}
	if err := xml.Unmarshal(data, &env); err != nil || env.Body.Fault == nil {
		return "", "", false
	}
	f := env.Body.Fault
	subcode = strings.TrimSpace(f.Code.Subcode.Subcode.Value)
	if subcode == "" {
		subcode = strings.TrimSpace(f.Code.Subcode.Value)
	}
	if subcode == "" {
		subcode = strings.TrimSpace(f.Code.Value)
	}
	if subcode == "" {
		subcode = strings.TrimSpace(f.FaultCode)
	}
	for _, t := range f.Reason.Text {
		if s := strings.TrimSpace(t); s != "" {
			reason = s
			break
		}
	}
	if reason == "" {
		reason = strings.TrimSpace(f.FaultString)
	}
	return subcode, reason, true
}

func isLockoutText(s string) bool {
	low := strings.ToLower(s)
	return strings.Contains(low, "account lock") ||
		strings.Contains(low, "user lock") ||
		strings.Contains(low, "is locked") ||
		strings.Contains(low, "been locked") ||
		strings.Contains(low, "too many") ||
		strings.Contains(low, "0 attempt")
}

func isAuthFault(subcode, reason string) bool {
	sub := strings.ToLower(subcode)
	rsn := strings.ToLower(reason)
	return strings.Contains(sub, "notauthorized") ||
		strings.Contains(sub, "failedauthentication") ||
		strings.Contains(sub, "unauthorized") ||
		strings.Contains(rsn, "not authorized") ||
		strings.Contains(rsn, "notauthorized") ||
		strings.Contains(rsn, "authentication failed") ||
		strings.Contains(rsn, "sender not authorized")
}

func (c *Client) classifySOAPFault(path string, statusCode int, subcode, reason, body string, privilegedOp bool) error {
	baseErr := &SOAPError{
		Path:       path,
		StatusCode: statusCode,
		Subcode:    subcode,
		Reason:     reason,
		Body:       strings.TrimSpace(body),
	}
	combined := strings.ToLower(subcode + " " + reason)
	if isLockoutText(combined) {
		return fmt.Errorf("%w: %w", ErrAccountLocked, baseErr)
	}
	if isAuthFault(subcode, reason) {
		c.mu.Lock()
		alreadyAuthed := c.authSucceeded
		c.mu.Unlock()
		if alreadyAuthed && privilegedOp {
			return fmt.Errorf("%w: %w", ErrAuthorityDenied, baseErr)
		}
		return fmt.Errorf("%w: %w", ErrAuthFailed, baseErr)
	}
	subLow := strings.ToLower(subcode)
	switch {
	case strings.Contains(subLow, "actionnotsupported"),
		strings.Contains(subLow, "methodnotsupported"),
		strings.Contains(subLow, "optionalactionnotimplemented"),
		strings.Contains(subLow, "notimplemented"),
		strings.Contains(subLow, "noptz"),
		strings.Contains(subLow, "noimaging"),
		strings.Contains(subLow, "nomask"),
		strings.Contains(subLow, "masknotsupported"),
		strings.Contains(subLow, "invalidaction"),
		strings.Contains(combined, "action not supported"),
		strings.Contains(combined, "method not supported"),
		strings.Contains(combined, "not implemented"):
		return fmt.Errorf("%w: %w", ErrUnsupported, baseErr)
	case strings.Contains(subLow, "invalidarg"),
		strings.Contains(subLow, "invalidparam"),
		strings.Contains(subLow, "invalidmask"),
		strings.Contains(subLow, "invalidpolygon"),
		strings.Contains(subLow, "maxmasks"),
		strings.Contains(subLow, "settingsinvalid"),
		strings.Contains(subLow, "invalidnetworkinterface"),
		strings.Contains(subLow, "invalidipv4"),
		strings.Contains(subLow, "invalidgateway"),
		strings.Contains(subLow, "invalidtimezone"),
		strings.Contains(subLow, "invalidtime"),
		strings.Contains(subLow, "passwordtoolong"),
		strings.Contains(subLow, "passwordtooweak"),
		strings.Contains(subLow, "usernametoolong"),
		strings.Contains(subLow, "usernameclash"):
		return fmt.Errorf("%w: %w", ErrInvalidParam, baseErr)
	}
	if statusCode == http.StatusNotFound || statusCode == http.StatusNotImplemented || statusCode == http.StatusMethodNotAllowed {
		return fmt.Errorf("%w: %w", ErrUnsupported, baseErr)
	}
	return baseErr
}

// soapCall sends a single SOAP 1.2 POST to targetURL with automatic clock-offset
// sync, WS-UsernameToken SHA-1 PasswordDigest, RFC 2617/7616 HTTP Digest retry,
// and HTTP Basic fallback when challenged by the server.
func (c *Client) soapCall(ctx context.Context, targetURL, bodyXML string, requireAuth, privilegedOp bool) ([]byte, error) {
	if requireAuth && (c.username != "" || c.secret != "") {
		c.ensureClockSynced(ctx)
	}

	u, err := url.Parse(targetURL)
	if err != nil {
		return nil, fmt.Errorf("onvif invalid target URL %q: %w", targetURL, err)
	}
	reqPath := u.RequestURI()

	sendOnce := func(httpAuthHeader string, useBasic bool, withWSSE bool) ([]byte, int, []string, error) {
		hdr := ""
		if withWSSE && (c.username != "" || c.secret != "") {
			var herr error
			hdr, herr = buildWSSEHeader(c.username, c.secret, time.Now().UTC().Add(c.ClockOffset()))
			if herr != nil {
				return nil, 0, nil, herr
			}
		}
		envelope := soapEnvelopePrefix + hdr + "<s:Body>" + bodyXML + "</s:Body></s:Envelope>"
		req, rerr := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, strings.NewReader(envelope))
		if rerr != nil {
			return nil, 0, nil, rerr
		}
		req.Header.Set("Content-Type", "application/soap+xml; charset=utf-8")
		if httpAuthHeader != "" {
			req.Header.Set("Authorization", httpAuthHeader)
		} else if useBasic {
			req.SetBasicAuth(c.username, c.secret)
		}
		resp, derr := c.getHTTPClient().Do(req)
		if derr != nil {
			return nil, 0, nil, fmt.Errorf("onvif POST %s: %w", reqPath, derr)
		}
		defer resp.Body.Close()
		data, rerr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		if rerr != nil {
			return nil, resp.StatusCode, nil, rerr
		}
		return data, resp.StatusCode, resp.Header.Values("WWW-Authenticate"), nil
	}

	// If a prior HTTP Digest challenge was cached on this client, attach it proactively
	// alongside WSSE to halve round-trips on Digest-requiring servers.
	var cachedAuth string
	if requireAuth && (c.username != "" || c.secret != "") {
		cachedAuth = c.nextCachedDigestAuth(http.MethodPost, reqPath)
	}

	data, status, waHeaders, err := sendOnce(cachedAuth, false, requireAuth)
	if err != nil {
		return nil, err
	}

	// Handle HTTP 401 challenge (HTTP Digest MD5/MD5-sess/SHA-256 or HTTP Basic)
	// while keeping a fresh WS-UsernameToken header for dual-auth cameras.
	if status == http.StatusUnauthorized && requireAuth && (c.username != "" || c.secret != "") {
		retried := false
		for _, wa := range waHeaders {
			chal, perr := parseDigestChallenge(wa)
			if perr != nil {
				continue
			}
			cnonce, rerr := randomHex(8)
			if rerr != nil {
				return nil, rerr
			}
			c.cacheDigestChallenge(chal)
			authVal := buildDigestAuth(chal, http.MethodPost, reqPath, c.username, c.secret, cnonce, "00000001")
			data, status, _, err = sendOnce(authVal, false, true)
			if err != nil {
				return nil, err
			}
			retried = true
			break
		}
		if status == http.StatusUnauthorized && !retried {
			// Clear any stale cached Digest and try Basic fallback.
			c.clearDigestChallenge()
			data, status, _, err = sendOnce("", true, true)
			if err != nil {
				return nil, err
			}
		} else if status == http.StatusUnauthorized && retried {
			c.clearDigestChallenge()
			// Some servers reject Digest on SOAP and expect Basic; try Basic if advertised.
			for _, wa := range waHeaders {
				if strings.Contains(strings.ToLower(wa), "basic") {
					data, status, _, err = sendOnce("", true, true)
					if err != nil {
						return nil, err
					}
					break
				}
			}
		}
	}

	// Check SOAP Fault before HTTP status so fault subcodes are preserved.
	if sub, reason, isFault := parseSOAPFault(data); isFault {
		// If auth failed and we haven't synced clock yet (or clock sync hadn't yielded an offset),
		// attempt a forced clock resync ONCE and retry.
		if requireAuth && isAuthFault(sub, reason) && !isLockoutText(sub+" "+reason) && !c.hasClockOffsetSynced() {
			if _, serr := c.SyncClock(ctx); serr == nil {
				data2, status2, _, err2 := sendOnce(c.nextCachedDigestAuth(http.MethodPost, reqPath), false, true)
				if err2 == nil {
					if sub2, reason2, isFault2 := parseSOAPFault(data2); !isFault2 && status2 == http.StatusOK {
						c.markAuthSucceeded()
						return data2, nil
					} else if isFault2 {
						return nil, c.classifySOAPFault(reqPath, status2, sub2, reason2, string(data2), privilegedOp)
					}
					data, status = data2, status2
				}
			}
		}
		return nil, c.classifySOAPFault(reqPath, status, sub, reason, string(data), privilegedOp)
	}

	if status == http.StatusUnauthorized {
		if isLockoutText(string(data)) {
			return nil, fmt.Errorf("%w: HTTP 401 on %s", ErrAccountLocked, reqPath)
		}
		return nil, fmt.Errorf("%w: HTTP 401 on %s", ErrAuthFailed, reqPath)
	}
	if status == http.StatusForbidden {
		c.mu.Lock()
		alreadyAuthed := c.authSucceeded
		c.mu.Unlock()
		if alreadyAuthed || privilegedOp {
			return nil, fmt.Errorf("%w: HTTP 403 on %s", ErrAuthorityDenied, reqPath)
		}
		return nil, fmt.Errorf("%w: HTTP 403 on %s", ErrAuthFailed, reqPath)
	}
	if status == http.StatusNotFound || status == http.StatusMethodNotAllowed || status == http.StatusNotImplemented {
		return nil, fmt.Errorf("%w: %w", ErrUnsupported, &SOAPError{
			Path:       reqPath,
			StatusCode: status,
			Body:       strings.TrimSpace(string(data)),
		})
	}
	if status != http.StatusOK {
		return nil, &SOAPError{
			Path:       reqPath,
			StatusCode: status,
			Body:       strings.TrimSpace(string(data)),
		}
	}

	if requireAuth {
		c.markAuthSucceeded()
	}
	return data, nil
}

func (c *Client) markAuthSucceeded() {
	c.mu.Lock()
	c.authSucceeded = true
	c.mu.Unlock()
}

// callService resolves the dynamically discovered XAddr for namespace and
// executes bodyXML against it. Optional namespaces (Media2, PTZ, Recording,
// Search, Replay) fail fast with ErrUnsupported when GetServices explicitly
// reported the device's service catalog without them.
func (c *Client) callService(ctx context.Context, namespace, bodyXML string, requireAuth, privilegedOp bool) ([]byte, error) {
	if namespace != NSDevice {
		_ = c.EnsureServices(ctx)
	}

	if xaddr, ok := c.cachedServiceXAddr(namespace); ok && xaddr != "" {
		return c.soapCall(ctx, xaddr, bodyXML, requireAuth, privilegedOp)
	}

	// If GetServices/GetCapabilities succeeded and explicitly omitted an optional
	// service, return ErrUnsupported immediately rather than probing dead URLs.
	c.mu.Lock()
	loaded := c.servicesLoaded
	svcCount := len(c.services)
	c.mu.Unlock()
	if loaded && svcCount > 0 && isOptionalServiceNamespace(namespace) {
		return nil, fmt.Errorf("%w: service %s not advertised by device", ErrUnsupported, namespace)
	}

	// Fallback path scan for legacy cameras without GetServices/GetCapabilities
	// or for NSDevice before service discovery has run.
	paths := fallbackPathsForNamespace(namespace)
	base := c.BaseURL()
	var lastErr error
	for _, p := range paths {
		target := base + p
		data, err := c.soapCall(ctx, target, bodyXML, requireAuth, privilegedOp)
		if err == nil {
			return data, nil
		}
		lastErr = err
		if !isHTTPNotFound(err) {
			return nil, err
		}
	}
	return nil, lastErr
}

func isOptionalServiceNamespace(ns string) bool {
	switch normalizeNamespace(ns) {
	case NSMedia2, NSPTZ, NSRecording, NSSearch, NSReplay:
		return true
	default:
		return false
	}
}

func fallbackPathsForNamespace(ns string) []string {
	switch normalizeNamespace(ns) {
	case NSDevice:
		return []string{"/onvif/device_service", "/onvif"}
	case NSMedia1:
		return []string{"/onvif/media_service", "/onvif/Media", "/onvif/Media1", "/onvif"}
	case NSMedia2:
		return []string{"/onvif/Media2", "/onvif/media2", "/onvif/media2_service", "/onvif"}
	case NSImaging:
		return []string{"/onvif/imaging_service", "/onvif/Imaging", "/onvif"}
	case NSPTZ:
		return []string{"/onvif/ptz_service", "/onvif/PTZ", "/onvif"}
	case NSDeviceIO:
		return []string{"/onvif/deviceIO_service", "/onvif/DeviceIO", "/onvif/device_service", "/onvif"}
	case NSRecording:
		return []string{"/onvif/recording_service", "/onvif/Recording", "/onvif"}
	case NSSearch:
		return []string{"/onvif/search_service", "/onvif/SearchRecording", "/onvif/Search", "/onvif"}
	case NSReplay:
		return []string{"/onvif/replay_service", "/onvif/Replay", "/onvif"}
	default:
		return []string{"/onvif/device_service", "/onvif"}
	}
}

func xmlEscapeText(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

func trimStringSlice(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, 0, len(in))
	for _, s := range in {
		if v := strings.TrimSpace(s); v != "" {
			out = append(out, v)
		}
	}
	return out
}

func formatFloat(v float64) string {
	return strconv.FormatFloat(v, 'f', -1, 64)
}

func clampFloat(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
