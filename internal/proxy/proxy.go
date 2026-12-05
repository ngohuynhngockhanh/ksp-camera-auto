// Package proxy implements pure-Go (stdlib-only, CGO_ENABLED=0) outbound proxy
// dialing for HTTP/HTTPS CONNECT and SOCKS5/SOCKS5H proxies, along with NoProxy
// matching, strict fail-closed routing, URL validation/redaction, and health testing.
package proxy

import (
	"bufio"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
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
)

// DefaultNoProxy bypasses the global proxy for loopback and RFC1918 LAN targets
// unless a device explicitly configures a per-device proxy.
const DefaultNoProxy = "127.0.0.0/8,10.0.0.0/8,172.16.0.0/12,192.168.0.0/16,::1,localhost"

const (
	defaultDialTimeout = 10 * time.Second
	defaultTestTimeout = 10 * time.Second
	maskedPassword     = "***"
)

// Sentinel errors returned by proxy dialing and validation.
var (
	ErrInvalidProxyURL = errors.New("proxy: invalid proxy URL")
	ErrProxyAuthFailed = errors.New("proxy: authentication failed")
	ErrProxyFailed     = errors.New("proxy: connection failed")
)

// Config holds global outbound proxy settings.
type Config struct {
	Enabled bool
	URL     string
	NoProxy string
	Strict  *bool // nil defaults to true (fail-closed)
}

// IsStrict reports whether proxy failures must fail closed without falling back
// to a direct connection. Defaults to true when Strict is nil.
func (c Config) IsStrict() bool {
	return c.Strict == nil || *c.Strict
}

var (
	globalMu  sync.RWMutex
	globalCfg = Config{NoProxy: DefaultNoProxy}
)

// SetGlobal installs the process-wide fallback outbound proxy configuration.
func SetGlobal(cfg Config) {
	cp := cfg
	if cfg.Strict != nil {
		v := *cfg.Strict
		cp.Strict = &v
	}
	globalMu.Lock()
	globalCfg = cp
	globalMu.Unlock()
}

// Global returns a copy of the process-wide fallback outbound proxy configuration.
func Global() Config {
	globalMu.RLock()
	cp := globalCfg
	if globalCfg.Strict != nil {
		v := *globalCfg.Strict
		cp.Strict = &v
	}
	globalMu.RUnlock()
	return cp
}

type ctxConfigKey struct{}
type ctxDeviceProxyKey struct{}

// WithConfig returns a child context carrying cfg as its global proxy configuration,
// overriding the process-wide Global() for calls using this context.
func WithConfig(ctx context.Context, cfg Config) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	cp := cfg
	if cfg.Strict != nil {
		v := *cfg.Strict
		cp.Strict = &v
	}
	return context.WithValue(ctx, ctxConfigKey{}, cp)
}

// ConfigFromContext retrieves a Config attached via WithConfig.
func ConfigFromContext(ctx context.Context) (Config, bool) {
	if ctx == nil {
		return Config{}, false
	}
	cfg, ok := ctx.Value(ctxConfigKey{}).(Config)
	return cfg, ok
}

// WithDeviceProxy returns a child context carrying a per-device proxy override.
func WithDeviceProxy(ctx context.Context, deviceProxy string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, ctxDeviceProxyKey{}, strings.TrimSpace(deviceProxy))
}

// DeviceProxyFromContext retrieves the per-device proxy attached via WithDeviceProxy.
func DeviceProxyFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(ctxDeviceProxyKey{}).(string)
	return v
}

// WithContext attaches both global Config and per-device proxy to ctx.
func WithContext(ctx context.Context, cfg Config, deviceProxy string) context.Context {
	return WithDeviceProxy(WithConfig(ctx, cfg), deviceProxy)
}

// EffectiveConfig returns the Config from ctx if set, otherwise Global().
func EffectiveConfig(ctx context.Context) Config {
	if cfg, ok := ConfigFromContext(ctx); ok {
		return cfg
	}
	return Global()
}

// IsDirect reports whether raw is an explicit direct-bypass token ("direct" or "none").
func IsDirect(raw string) bool {
	s := strings.TrimSpace(raw)
	return strings.EqualFold(s, "direct") || strings.EqualFold(s, "none")
}

func hasControlOrSpace(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c <= 0x20 || c == 0x7f {
			return true
		}
	}
	return false
}

func hasCRLFOrControl(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < 0x20 || c == 0x7f {
			return true
		}
	}
	return false
}

type parsedProxy struct {
	scheme   string
	host     string
	port     int
	hostPort string
	hasUser  bool
	user     string
	pass     string
	hasPass  bool
	redacted string
}

func parseProxyURL(raw string) (*parsedProxy, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, fmt.Errorf("%w: empty proxy URL", ErrInvalidProxyURL)
	}
	if hasControlOrSpace(s) {
		return nil, fmt.Errorf("%w: proxy URL contains whitespace or control characters", ErrInvalidProxyURL)
	}
	u, err := url.Parse(s)
	if err != nil {
		return nil, fmt.Errorf("%w: %s", ErrInvalidProxyURL, RedactURL(s))
	}
	scheme := strings.ToLower(u.Scheme)
	switch scheme {
	case "http", "https", "socks5", "socks5h":
	default:
		return nil, fmt.Errorf("%w: unsupported scheme %q (expected http, https, socks5, or socks5h)", ErrInvalidProxyURL, u.Scheme)
	}
	host := u.Hostname()
	if host == "" || hasControlOrSpace(host) {
		return nil, fmt.Errorf("%w: missing or invalid host in %s", ErrInvalidProxyURL, RedactURL(s))
	}
	if u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return nil, fmt.Errorf("%w: proxy URL must not contain path, query, or fragment", ErrInvalidProxyURL)
	}

	var port int
	if pStr := u.Port(); pStr != "" {
		p, perr := strconv.Atoi(pStr)
		if perr != nil || p < 1 || p > 65535 {
			return nil, fmt.Errorf("%w: invalid port %q", ErrInvalidProxyURL, pStr)
		}
		port = p
	} else {
		switch scheme {
		case "http":
			port = 80
		case "https":
			port = 443
		case "socks5", "socks5h":
			port = 1080
		}
	}

	p := &parsedProxy{
		scheme:   scheme,
		host:     host,
		port:     port,
		hostPort: net.JoinHostPort(host, strconv.Itoa(port)),
		redacted: RedactURL(s),
	}
	if u.User != nil {
		p.hasUser = true
		p.user = u.User.Username()
		p.pass, p.hasPass = u.User.Password()
		if hasCRLFOrControl(p.user) || hasCRLFOrControl(p.pass) {
			return nil, fmt.Errorf("%w: credentials contain control characters", ErrInvalidProxyURL)
		}
		if (scheme == "socks5" || scheme == "socks5h") && (len(p.user) > 255 || len(p.pass) > 255) {
			return nil, fmt.Errorf("%w: SOCKS5 credentials exceed 255 bytes", ErrInvalidProxyURL)
		}
	}
	return p, nil
}

// ValidateURL checks that raw is a valid http://, https://, socks5://, or
// socks5h:// proxy URL.
func ValidateURL(raw string) error {
	_, err := parseProxyURL(raw)
	return err
}

// ValidateDeviceProxy checks a per-device proxy value: empty (inherit global),
// "direct"/"none" (bypass global), or a valid proxy URL.
func ValidateDeviceProxy(raw string) error {
	s := strings.TrimSpace(raw)
	if s == "" || IsDirect(s) {
		return nil
	}
	return ValidateURL(s)
}

// RedactURL masks any password in a proxy URL as "***" so credentials never
// appear in logs, errors, or API responses. Malformed strings containing "@"
// are also scrubbed safely.
func RedactURL(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || IsDirect(s) {
		return s
	}
	u, err := url.Parse(s)
	if err == nil && u.Scheme != "" && u.Host != "" {
		if u.User == nil {
			return s
		}
		user := u.User.Username()
		_, hasPass := u.User.Password()
		if !hasPass {
			return fmt.Sprintf("%s://%s@%s%s", strings.ToLower(u.Scheme), url.User(user).String(), u.Host, u.Path)
		}
		return fmt.Sprintf("%s://%s:%s@%s%s", strings.ToLower(u.Scheme), url.User(user).String(), maskedPassword, u.Host, u.Path)
	}
	// Fallback scrub for malformed URLs that still embed user:pass@host.
	if at := strings.LastIndex(s, "@"); at >= 0 {
		prefix := ""
		creds := s[:at]
		if idx := strings.Index(creds, "://"); idx >= 0 {
			prefix = creds[:idx+3]
			creds = creds[idx+3:]
		}
		if colon := strings.IndexByte(creds, ':'); colon >= 0 {
			return prefix + creds[:colon] + ":" + maskedPassword + s[at:]
		}
		return prefix + maskedPassword + s[at:]
	}
	return s
}

// HasPassword reports whether raw is a proxy URL carrying a non-empty password.
func HasPassword(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" || IsDirect(s) {
		return false
	}
	u, err := url.Parse(s)
	if err != nil || u.User == nil {
		return false
	}
	pass, ok := u.User.Password()
	return ok && pass != ""
}

// IsMaskedPassword reports whether raw is a proxy URL whose password is a
// masked placeholder ("***", "REDACTED", "[REDACTED]").
func IsMaskedPassword(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" || IsDirect(s) {
		return false
	}
	u, err := url.Parse(s)
	if err != nil || u.User == nil {
		return false
	}
	pass, ok := u.User.Password()
	if !ok {
		return false
	}
	return pass == maskedPassword || strings.EqualFold(pass, "REDACTED") || strings.EqualFold(pass, "[REDACTED]")
}

// MergePreservedPassword resolves an edited proxy URL against an existing stored
// proxy URL: if submitted matches RedactURL(existing), or has a masked "***"
// password on the same scheme/hostname/username as existing, the stored password
// is preserved. Changing proxy hostname while leaving a masked password is
// rejected so stored credentials can never be redirected to a different host.
func MergePreservedPassword(submitted, existing string) (string, error) {
	sub := strings.TrimSpace(submitted)
	ex := strings.TrimSpace(existing)
	if sub == "" || IsDirect(sub) {
		return sub, nil
	}
	if ex != "" && sub == RedactURL(ex) {
		return ex, nil
	}
	if !IsMaskedPassword(sub) {
		return sub, nil
	}
	if ex == "" || IsDirect(ex) {
		return "", fmt.Errorf("%w: proxy password is required", ErrInvalidProxyURL)
	}
	subU, err1 := url.Parse(sub)
	exU, err2 := url.Parse(ex)
	if err1 != nil || err2 != nil || exU.User == nil {
		return "", fmt.Errorf("%w: proxy password is required", ErrInvalidProxyURL)
	}
	exPass, hasExPass := exU.User.Password()
	if !hasExPass || exPass == "" {
		return "", fmt.Errorf("%w: proxy password is required", ErrInvalidProxyURL)
	}
	if !strings.EqualFold(subU.Scheme, exU.Scheme) ||
		!strings.EqualFold(subU.Hostname(), exU.Hostname()) ||
		subU.User.Username() != exU.User.Username() {
		return "", fmt.Errorf("%w: proxy password is required when changing proxy host or username", ErrInvalidProxyURL)
	}
	subU.User = url.UserPassword(subU.User.Username(), exPass)
	return subU.String(), nil
}

// KeyHash returns a SHA-256 digest of proxyURL for connection-pool keying
// without storing plaintext credentials in map keys. Empty/direct returns zero.
func KeyHash(proxyURL string) [32]byte {
	s := strings.TrimSpace(proxyURL)
	if s == "" || IsDirect(s) {
		return [32]byte{}
	}
	return sha256.Sum256([]byte(s))
}

// SanitizeString scrubs any raw proxy URLs or their embedded passwords from s.
func SanitizeString(s string, rawProxyURLs ...string) string {
	out := s
	for _, raw := range rawProxyURLs {
		r := strings.TrimSpace(raw)
		if r == "" || IsDirect(r) {
			continue
		}
		redacted := RedactURL(r)
		if redacted != r {
			out = strings.ReplaceAll(out, r, redacted)
		}
		u, err := url.Parse(r)
		if err != nil || u.User == nil {
			continue
		}
		pass, hasPass := u.User.Password()
		if !hasPass || pass == "" {
			continue
		}
		if ui := u.User.String(); ui != "" {
			out = strings.ReplaceAll(out, ui, u.User.Username()+":"+maskedPassword)
		}
		out = strings.ReplaceAll(out, pass, maskedPassword)
		if esc := url.QueryEscape(pass); esc != "" && esc != pass {
			out = strings.ReplaceAll(out, esc, maskedPassword)
		}
	}
	return out
}

// SanitizeError scrubs any proxy secrets from err's message while returning nil
// if err is nil.
func SanitizeError(err error, rawProxyURLs ...string) error {
	if err == nil {
		return nil
	}
	orig := err.Error()
	clean := SanitizeString(orig, rawProxyURLs...)
	if clean == orig {
		return err
	}
	return &sanitizedError{msg: clean, cause: err}
}

type sanitizedError struct {
	msg   string
	cause error
}

func (e *sanitizedError) Error() string { return e.msg }
func (e *sanitizedError) Unwrap() error { return e.cause }

func extractHost(target string) string {
	t := strings.TrimSpace(target)
	if t == "" {
		return ""
	}
	// Strip scheme if a URL was passed accidentally.
	if idx := strings.Index(t, "://"); idx >= 0 {
		if u, err := url.Parse(t); err == nil && u.Hostname() != "" {
			return strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
		}
	}
	if h, _, err := net.SplitHostPort(t); err == nil {
		return strings.ToLower(strings.TrimSuffix(strings.Trim(h, "[]"), "."))
	}
	return strings.ToLower(strings.TrimSuffix(strings.Trim(t, "[]"), "."))
}

// MatchesNoProxy reports whether targetHost (bare host/IP or host:port) matches
// any comma-separated rule in noProxy (exact host, .domain / domain suffix,
// wildcard "*", IP, or CIDR).
func MatchesNoProxy(targetHost, noProxy string) bool {
	host := extractHost(targetHost)
	if host == "" || strings.TrimSpace(noProxy) == "" {
		return false
	}
	targetIP := net.ParseIP(host)

	for _, rawRule := range strings.Split(noProxy, ",") {
		rule := strings.ToLower(strings.TrimSpace(rawRule))
		if rule == "" {
			continue
		}
		if rule == "*" {
			return true
		}
		if strings.Contains(rule, "/") {
			if targetIP != nil {
				if _, ipNet, err := net.ParseCIDR(rule); err == nil && ipNet.Contains(targetIP) {
					return true
				}
			}
			continue
		}
		// Strip optional port on rule (e.g. localhost:8080 -> localhost), unless IPv6 literal.
		ruleHost := rule
		if strings.HasPrefix(ruleHost, "[") {
			if h, _, err := net.SplitHostPort(ruleHost); err == nil {
				ruleHost = h
			} else {
				ruleHost = strings.Trim(ruleHost, "[]")
			}
		} else if strings.Count(ruleHost, ":") == 1 {
			if h, _, err := net.SplitHostPort(ruleHost); err == nil {
				ruleHost = h
			}
		}
		if ruleIP := net.ParseIP(ruleHost); ruleIP != nil {
			if targetIP != nil && ruleIP.Equal(targetIP) {
				return true
			}
			continue
		}
		if targetIP != nil {
			// Domain rules never match literal IP targets.
			continue
		}
		ruleHost = strings.TrimSuffix(ruleHost, ".")
		if ruleHost == "" {
			continue
		}
		if strings.HasPrefix(ruleHost, ".") {
			bare := ruleHost[1:]
			if bare != "" && (host == bare || strings.HasSuffix(host, ruleHost)) {
				return true
			}
			continue
		}
		if host == ruleHost || strings.HasSuffix(host, "."+ruleHost) {
			return true
		}
	}
	return false
}

// ResolveEffectiveProxy determines which proxy URL (if any) applies when
// connecting to targetHost given global settings and a per-device override.
//
// Precedence:
//  1. Device "direct" / "none" -> direct (bypass global proxy).
//  2. Device explicit proxy URL -> use device proxy (ignores global NoProxy).
//  3. Global Enabled && URL != "" && !MatchesNoProxy(targetHost, global.NoProxy) -> use global proxy.
//  4. Otherwise -> direct.
func ResolveEffectiveProxy(global Config, deviceProxy string, targetHost string) (proxyURL string, useProxy bool, err error) {
	dev := strings.TrimSpace(deviceProxy)
	if IsDirect(dev) {
		return "", false, nil
	}
	if dev != "" {
		if verr := ValidateURL(dev); verr != nil {
			return "", true, verr
		}
		return dev, true, nil
	}
	gURL := strings.TrimSpace(global.URL)
	if global.Enabled && gURL != "" {
		if MatchesNoProxy(targetHost, global.NoProxy) {
			return "", false, nil
		}
		if verr := ValidateURL(gURL); verr != nil {
			return "", true, verr
		}
		return gURL, true, nil
	}
	return "", false, nil
}

// DialerOptions configures a concrete proxy Dialer.
type DialerOptions struct {
	Timeout    time.Duration
	TLSConfig  *tls.Config
	BaseDialer *net.Dialer
}

// Dialer dials TCP targets through a single configured proxy URL
// (http://, https://, socks5://, or socks5h://).
type Dialer struct {
	parsed    *parsedProxy
	timeout   time.Duration
	tlsConfig *tls.Config
	base      *net.Dialer
}

// NewDialer constructs a Dialer for proxyURL.
func NewDialer(proxyURL string, opts ...DialerOptions) (*Dialer, error) {
	p, err := parseProxyURL(proxyURL)
	if err != nil {
		return nil, err
	}
	var opt DialerOptions
	if len(opts) > 0 {
		opt = opts[0]
	}
	to := opt.Timeout
	if to <= 0 {
		to = defaultDialTimeout
	}
	base := opt.BaseDialer
	if base == nil {
		base = &net.Dialer{Timeout: to, KeepAlive: 30 * time.Second}
	}
	return &Dialer{
		parsed:    p,
		timeout:   to,
		tlsConfig: opt.TLSConfig,
		base:      base,
	}, nil
}

// RedactedURL returns the proxy URL with any password masked as "***".
func (d *Dialer) RedactedURL() string {
	if d == nil || d.parsed == nil {
		return ""
	}
	return d.parsed.redacted
}

// DialContext opens a TCP tunnel through the proxy to addr (host:port).
func (d *Dialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	switch network {
	case "tcp", "tcp4", "tcp6":
	default:
		return nil, fmt.Errorf("%w: proxy %s: unsupported network %q", ErrProxyFailed, d.parsed.redacted, network)
	}
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil || host == "" || hasControlOrSpace(host) || hasControlOrSpace(portStr) {
		return nil, fmt.Errorf("%w: proxy %s: invalid target address %q", ErrProxyFailed, d.parsed.redacted, addr)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return nil, fmt.Errorf("%w: proxy %s: invalid target port %q", ErrProxyFailed, d.parsed.redacted, portStr)
	}

	dialCtx := ctx
	var cancel context.CancelFunc
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		dialCtx, cancel = context.WithTimeout(ctx, d.timeout)
		defer cancel()
	}

	switch d.parsed.scheme {
	case "http":
		return d.dialHTTPConnect(dialCtx, addr, false)
	case "https":
		return d.dialHTTPConnect(dialCtx, addr, true)
	case "socks5", "socks5h":
		return d.dialSOCKS5(dialCtx, host, port)
	default:
		return nil, fmt.Errorf("%w: unsupported scheme %q", ErrInvalidProxyURL, d.parsed.scheme)
	}
}

func (d *Dialer) dialProxyConn(ctx context.Context, useTLS bool) (net.Conn, error) {
	rawConn, err := d.base.DialContext(ctx, "tcp", d.parsed.hostPort)
	if err != nil {
		return nil, fmt.Errorf("%w: dial proxy %s: %w", ErrProxyFailed, d.parsed.redacted, err)
	}
	if tc, ok := rawConn.(*net.TCPConn); ok {
		_ = tc.SetNoDelay(true)
	}
	if !useTLS {
		return rawConn, nil
	}
	var tlsConf *tls.Config
	if d.tlsConfig != nil {
		tlsConf = d.tlsConfig.Clone()
	} else {
		tlsConf = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	if tlsConf.ServerName == "" {
		tlsConf.ServerName = d.parsed.host
	}
	tlsConn := tls.Client(rawConn, tlsConf)
	if err := tlsConn.HandshakeContext(ctx); err != nil {
		_ = rawConn.Close()
		return nil, fmt.Errorf("%w: TLS handshake proxy %s: %w", ErrProxyFailed, d.parsed.redacted, err)
	}
	return tlsConn, nil
}

func (d *Dialer) dialHTTPConnect(ctx context.Context, targetAddr string, useTLS bool) (net.Conn, error) {
	conn, err := d.dialProxyConn(ctx, useTLS)
	if err != nil {
		return nil, err
	}

	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	} else {
		_ = conn.SetDeadline(time.Now().Add(d.timeout))
	}
	stopCancel := bindContextCancel(ctx, func() {
		_ = conn.SetDeadline(time.Now())
	})

	var reqBuf strings.Builder
	fmt.Fprintf(&reqBuf, "CONNECT %s HTTP/1.1\r\n", targetAddr)
	fmt.Fprintf(&reqBuf, "Host: %s\r\n", targetAddr)
	reqBuf.WriteString("Proxy-Connection: Keep-Alive\r\n")
	if d.parsed.hasUser {
		cred := base64.StdEncoding.EncodeToString([]byte(d.parsed.user + ":" + d.parsed.pass))
		fmt.Fprintf(&reqBuf, "Proxy-Authorization: Basic %s\r\n", cred)
	}
	reqBuf.WriteString("\r\n")

	if _, err := io.WriteString(conn, reqBuf.String()); err != nil {
		stopCancel()
		_ = conn.Close()
		if ctx.Err() != nil {
			return nil, fmt.Errorf("%w: proxy %s: %w", ErrProxyFailed, d.parsed.redacted, ctx.Err())
		}
		return nil, fmt.Errorf("%w: proxy %s: write CONNECT: %w", ErrProxyFailed, d.parsed.redacted, err)
	}

	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
	stopCancel()
	if err != nil {
		_ = conn.Close()
		if ctx.Err() != nil {
			return nil, fmt.Errorf("%w: proxy %s: %w", ErrProxyFailed, d.parsed.redacted, ctx.Err())
		}
		return nil, fmt.Errorf("%w: proxy %s: read CONNECT response: %w", ErrProxyFailed, d.parsed.redacted, err)
	}
	if resp.Body != nil {
		_ = resp.Body.Close()
	}

	// Accept ANY 200 status code regardless of reason phrase (e.g. "HTTP/1.1 200 OK"
	// or "HTTP/1.1 200 Connection Established").
	if resp.StatusCode != http.StatusOK {
		_ = conn.Close()
		if resp.StatusCode == http.StatusProxyAuthRequired {
			return nil, fmt.Errorf("%w: proxy %s: HTTP %s", ErrProxyAuthFailed, d.parsed.redacted, resp.Status)
		}
		return nil, fmt.Errorf("%w: proxy %s: CONNECT %s rejected: HTTP %s", ErrProxyFailed, d.parsed.redacted, targetAddr, resp.Status)
	}

	// Clear handshake deadline cleanly now that the cancel callback has exited.
	_ = conn.SetDeadline(time.Time{})

	if br.Buffered() > 0 {
		return &bufferedConn{Conn: conn, r: br}, nil
	}
	return conn, nil
}

func (d *Dialer) dialSOCKS5(ctx context.Context, targetHost string, targetPort int) (net.Conn, error) {
	conn, err := d.dialProxyConn(ctx, false)
	if err != nil {
		return nil, err
	}

	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	} else {
		_ = conn.SetDeadline(time.Now().Add(d.timeout))
	}
	stopCancel := bindContextCancel(ctx, func() {
		_ = conn.SetDeadline(time.Now())
	})
	fail := func(wrap error, format string, args ...any) (net.Conn, error) {
		stopCancel()
		_ = conn.Close()
		if ctx.Err() != nil {
			return nil, fmt.Errorf("%w: proxy %s: %w", ErrProxyFailed, d.parsed.redacted, ctx.Err())
		}
		return nil, fmt.Errorf("%w: proxy %s: "+format, append([]any{wrap, d.parsed.redacted}, args...)...)
	}

	// 1. RFC 1928 Greeting: offer No-Auth (0x00), plus User/Pass (0x02) if configured.
	var greeting []byte
	if d.parsed.hasUser {
		greeting = []byte{0x05, 0x02, 0x00, 0x02}
	} else {
		greeting = []byte{0x05, 0x01, 0x00}
	}
	if _, err := conn.Write(greeting); err != nil {
		return fail(ErrProxyFailed, "SOCKS5 write greeting: %v", err)
	}

	var methodReply [2]byte
	if _, err := io.ReadFull(conn, methodReply[:]); err != nil {
		return fail(ErrProxyFailed, "SOCKS5 read method: %v", err)
	}
	if methodReply[0] != 0x05 {
		return fail(ErrProxyFailed, "SOCKS5 unexpected version 0x%02x", methodReply[0])
	}
	switch methodReply[1] {
	case 0x00:
		// No authentication required.
	case 0x02:
		// RFC 1929 Username/Password authentication.
		if !d.parsed.hasUser {
			return fail(ErrProxyAuthFailed, "SOCKS5 server requires username/password authentication")
		}
		ulen := len(d.parsed.user)
		plen := len(d.parsed.pass)
		authReq := make([]byte, 0, 3+ulen+plen)
		authReq = append(authReq, 0x01, byte(ulen))
		authReq = append(authReq, d.parsed.user...)
		authReq = append(authReq, byte(plen))
		authReq = append(authReq, d.parsed.pass...)
		if _, err := conn.Write(authReq); err != nil {
			return fail(ErrProxyFailed, "SOCKS5 write auth: %v", err)
		}
		var authReply [2]byte
		if _, err := io.ReadFull(conn, authReply[:]); err != nil {
			return fail(ErrProxyFailed, "SOCKS5 read auth reply: %v", err)
		}
		if authReply[0] != 0x01 || authReply[1] != 0x00 {
			return fail(ErrProxyAuthFailed, "SOCKS5 username/password rejected (status=0x%02x)", authReply[1])
		}
	case 0xFF:
		return fail(ErrProxyAuthFailed, "SOCKS5 no acceptable authentication methods")
	default:
		return fail(ErrProxyFailed, "SOCKS5 unsupported auth method 0x%02x", methodReply[1])
	}

	// 2. RFC 1928 CONNECT request.
	// ALWAYS use ATYP=0x03 (domain) for hostnames so the proxy resolves DDNS remotely.
	req := make([]byte, 0, 7+len(targetHost))
	req = append(req, 0x05, 0x01, 0x00)
	if ip := net.ParseIP(targetHost); ip != nil {
		if v4 := ip.To4(); v4 != nil {
			req = append(req, 0x01)
			req = append(req, v4...)
		} else {
			req = append(req, 0x04)
			req = append(req, ip.To16()...)
		}
	} else {
		if len(targetHost) > 255 {
			return fail(ErrProxyFailed, "SOCKS5 hostname too long (%d bytes)", len(targetHost))
		}
		req = append(req, 0x03, byte(len(targetHost)))
		req = append(req, targetHost...)
	}
	var portBuf [2]byte
	binary.BigEndian.PutUint16(portBuf[:], uint16(targetPort))
	req = append(req, portBuf[:]...)

	if _, err := conn.Write(req); err != nil {
		return fail(ErrProxyFailed, "SOCKS5 write CONNECT: %v", err)
	}

	// 3. Read RFC 1928 reply header + BND.ADDR + BND.PORT.
	var repHdr [4]byte
	if _, err := io.ReadFull(conn, repHdr[:]); err != nil {
		return fail(ErrProxyFailed, "SOCKS5 read CONNECT reply: %v", err)
	}
	if repHdr[0] != 0x05 {
		return fail(ErrProxyFailed, "SOCKS5 unexpected reply version 0x%02x", repHdr[0])
	}
	if repHdr[1] != 0x00 {
		return fail(ErrProxyFailed, "SOCKS5 CONNECT %s:%d failed: %s (0x%02x)", targetHost, targetPort, socks5ReplyText(repHdr[1]), repHdr[1])
	}

	var discardLen int
	switch repHdr[3] {
	case 0x01:
		discardLen = 4 + 2
	case 0x04:
		discardLen = 16 + 2
	case 0x03:
		var dlen [1]byte
		if _, err := io.ReadFull(conn, dlen[:]); err != nil {
			return fail(ErrProxyFailed, "SOCKS5 read bound domain length: %v", err)
		}
		discardLen = int(dlen[0]) + 2
	default:
		return fail(ErrProxyFailed, "SOCKS5 invalid reply ATYP 0x%02x", repHdr[3])
	}
	discard := make([]byte, discardLen)
	if _, err := io.ReadFull(conn, discard); err != nil {
		return fail(ErrProxyFailed, "SOCKS5 read bound address: %v", err)
	}

	stopCancel()
	_ = conn.SetDeadline(time.Time{})
	return conn, nil
}

func socks5ReplyText(code byte) string {
	switch code {
	case 0x01:
		return "general SOCKS server failure"
	case 0x02:
		return "connection not allowed by ruleset"
	case 0x03:
		return "network unreachable"
	case 0x04:
		return "host unreachable"
	case 0x05:
		return "connection refused"
	case 0x06:
		return "TTL expired"
	case 0x07:
		return "command not supported"
	case 0x08:
		return "address type not supported"
	default:
		return "unknown error"
	}
}

// HTTPTransport returns a cloned *http.Transport that routes all HTTP and HTTPS
// requests through d.DialContext (with Proxy: nil) so HTTP/HTTPS/SOCKS5 behave
// identically and Digest Auth headers are never rewritten by an HTTP proxy.
func (d *Dialer) HTTPTransport(base *http.Transport) *http.Transport {
	tr := cloneTransport(base)
	tr.Proxy = nil
	tr.DialContext = d.DialContext
	return tr
}

// RouterDialer routes each target through the effective proxy resolved from
// global Config + per-device override, respecting NoProxy and Strict fail-closed.
type RouterDialer struct {
	global      Config
	deviceProxy string
	timeout     time.Duration
	tlsConfig   *tls.Config
}

// NewRouterDialer creates a RouterDialer for global settings and an optional
// per-device proxy override.
func NewRouterDialer(global Config, deviceProxy string, timeout time.Duration) *RouterDialer {
	if timeout <= 0 {
		timeout = defaultDialTimeout
	}
	return &RouterDialer{
		global:      global,
		deviceProxy: strings.TrimSpace(deviceProxy),
		timeout:     timeout,
	}
}

// Resolve computes the effective proxy URL for targetAddr (host or host:port).
func (r *RouterDialer) Resolve(targetAddr string) (proxyURL string, useProxy bool, err error) {
	return ResolveEffectiveProxy(r.global, r.deviceProxy, extractHost(targetAddr))
}

// ProxyKey returns the SHA-256 pool key for the effective proxy of targetHost
// (zero value when direct).
func (r *RouterDialer) ProxyKey(targetHost string) [32]byte {
	pURL, useProxy, err := r.Resolve(targetHost)
	if !useProxy || err != nil {
		return [32]byte{}
	}
	return KeyHash(pURL)
}

// DialContext connects to addr using the effective proxy for addr, or directly
// if no proxy applies. When Strict is true (default), proxy failures immediately
// return a sanitized error and never fall back to a direct connection.
func (r *RouterDialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	directDial := func() (net.Conn, error) {
		nd := &net.Dialer{Timeout: r.timeout, KeepAlive: 30 * time.Second}
		return nd.DialContext(ctx, network, addr)
	}

	pURL, useProxy, err := r.Resolve(addr)
	if !useProxy {
		return directDial()
	}
	if err != nil {
		if r.global.IsStrict() {
			return nil, SanitizeError(err, r.deviceProxy, r.global.URL)
		}
		return directDial()
	}

	d, derr := NewDialer(pURL, DialerOptions{
		Timeout:   r.timeout,
		TLSConfig: r.tlsConfig,
	})
	if derr != nil {
		if r.global.IsStrict() {
			return nil, SanitizeError(derr, pURL)
		}
		return directDial()
	}

	conn, cerr := d.DialContext(ctx, network, addr)
	if cerr != nil {
		if r.global.IsStrict() || ctx.Err() != nil {
			return nil, SanitizeError(cerr, pURL)
		}
		return directDial()
	}
	return conn, nil
}

// HTTPTransport returns a cloned *http.Transport routed through r.DialContext.
func (r *RouterDialer) HTTPTransport(base *http.Transport) *http.Transport {
	tr := cloneTransport(base)
	tr.Proxy = nil
	tr.DialContext = r.DialContext
	return tr
}

// DialContext dials addr using the proxy Config/device override attached to ctx
// (falling back to Global()).
func DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	return DialContextWithTimeout(ctx, network, addr, defaultDialTimeout)
}

// DialContextWithTimeout dials addr using ctx's effective proxy settings with
// timeout as the base dial timeout.
func DialContextWithTimeout(ctx context.Context, network, addr string, timeout time.Duration) (net.Conn, error) {
	rd := NewRouterDialer(EffectiveConfig(ctx), DeviceProxyFromContext(ctx), timeout)
	return rd.DialContext(ctx, network, addr)
}

// DialContextWithTimeoutFunc returns a DialContext closure with the given base timeout.
func DialContextWithTimeoutFunc(timeout time.Duration) func(ctx context.Context, network, addr string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		return DialContextWithTimeout(ctx, network, addr, timeout)
	}
}

// EffectiveProxyForContext resolves the effective proxy for targetHost using
// ctx's proxy configuration/device override (falling back to Global()).
func EffectiveProxyForContext(ctx context.Context, targetHost string) (proxyURL string, useProxy bool, err error) {
	return ResolveEffectiveProxy(EffectiveConfig(ctx), DeviceProxyFromContext(ctx), extractHost(targetHost))
}

// HTTPTransport returns a cloned *http.Transport that routes requests through
// the context-aware proxy DialContext (with Proxy: nil).
func HTTPTransport(base *http.Transport) *http.Transport {
	return HTTPTransportWithTimeout(base, defaultDialTimeout)
}

// HTTPTransportWithTimeout returns a cloned *http.Transport using DialContextWithTimeout.
func HTTPTransportWithTimeout(base *http.Transport, timeout time.Duration) *http.Transport {
	tr := cloneTransport(base)
	tr.Proxy = nil
	tr.DialContext = DialContextWithTimeoutFunc(timeout)
	return tr
}

func cloneTransport(base *http.Transport) *http.Transport {
	if base != nil {
		return base.Clone()
	}
	if dt, ok := http.DefaultTransport.(*http.Transport); ok && dt != nil {
		return dt.Clone()
	}
	return &http.Transport{}
}

// TestResult is the structured JSON outcome of TestProxy.
type TestResult struct {
	OK        bool   `json:"ok"`
	ElapsedMs int64  `json:"elapsedMs"`
	Target    string `json:"target,omitempty"`
	EgressIP  string `json:"egressIp,omitempty"`
	Proxy     string `json:"proxy,omitempty"`
	Error     string `json:"error,omitempty"`
}

// testEgressEndpoints can be overridden in unit tests for deterministic offline runs.
var testEgressEndpoints = []string{
	"https://api.ipify.org",
	"http://ifconfig.me/ip",
}

// TestProxy verifies proxyURL by either opening a TCP tunnel to targetAddr (when
// non-empty) or querying an egress-IP check endpoint through the proxy.
// Returned fields and errors never contain proxy passwords.
func TestProxy(ctx context.Context, proxyURL string, targetAddr string) TestResult {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, defaultTestTimeout)
		defer cancel()
	}

	start := time.Now()
	pURL := strings.TrimSpace(proxyURL)
	target := strings.TrimSpace(targetAddr)
	redacted := RedactURL(pURL)

	res := TestResult{
		Target: target,
		Proxy:  redacted,
	}

	var dialFn func(ctx context.Context, network, addr string) (net.Conn, error)
	var httpTr *http.Transport

	if IsDirect(pURL) {
		nd := &net.Dialer{Timeout: defaultTestTimeout}
		dialFn = nd.DialContext
		httpTr = cloneTransport(nil)
		httpTr.Proxy = nil
		httpTr.DialContext = dialFn
	} else {
		if err := ValidateURL(pURL); err != nil {
			res.ElapsedMs = time.Since(start).Milliseconds()
			res.Error = SanitizeString(err.Error(), pURL)
			return res
		}
		d, err := NewDialer(pURL, DialerOptions{Timeout: defaultTestTimeout})
		if err != nil {
			res.ElapsedMs = time.Since(start).Milliseconds()
			res.Error = SanitizeString(err.Error(), pURL)
			return res
		}
		dialFn = d.DialContext
		httpTr = d.HTTPTransport(nil)
	}
	defer httpTr.CloseIdleConnections()

	// Mode 1: explicit target TCP connect check through the proxy.
	if target != "" {
		if _, _, err := net.SplitHostPort(target); err != nil {
			res.ElapsedMs = time.Since(start).Milliseconds()
			res.Error = fmt.Sprintf("invalid target %q (expected host:port)", target)
			return res
		}
		conn, err := dialFn(ctx, "tcp", target)
		res.ElapsedMs = time.Since(start).Milliseconds()
		if err != nil {
			res.Error = SanitizeString(err.Error(), pURL)
			return res
		}
		_ = conn.Close()
		res.OK = true
		return res
	}

	// Mode 2: egress IP check through the proxy.
	client := &http.Client{
		Transport: httpTr,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	var lastErr error
	for _, ep := range testEgressEndpoints {
		if err := ctx.Err(); err != nil {
			lastErr = err
			break
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, ep, nil)
		if err != nil {
			lastErr = err
			continue
		}
		req.Header.Set("User-Agent", "kspcam-proxy-test/1.0")
		resp, err := client.Do(req)
		if err != nil {
			lastErr = err
			if errors.Is(err, ErrProxyAuthFailed) {
				break
			}
			continue
		}
		body, rerr := io.ReadAll(io.LimitReader(resp.Body, 256))
		_ = resp.Body.Close()
		if rerr != nil {
			lastErr = rerr
			continue
		}
		if resp.StatusCode != http.StatusOK {
			lastErr = fmt.Errorf("egress check %s: HTTP %d", ep, resp.StatusCode)
			continue
		}
		ip := strings.TrimSpace(string(body))
		if net.ParseIP(ip) == nil {
			lastErr = fmt.Errorf("egress check %s: unexpected response", ep)
			continue
		}
		res.OK = true
		res.EgressIP = ip
		res.Target = ep
		res.ElapsedMs = time.Since(start).Milliseconds()
		return res
	}

	res.ElapsedMs = time.Since(start).Milliseconds()
	if lastErr != nil {
		res.Error = SanitizeString(lastErr.Error(), pURL)
	} else {
		res.Error = "proxy egress check failed"
	}
	return res
}

type bufferedConn struct {
	net.Conn
	r *bufio.Reader
}

func (b *bufferedConn) Read(p []byte) (int, error) {
	return b.r.Read(p)
}

func bindContextCancel(ctx context.Context, fn func()) func() {
	if ctx == nil || ctx.Done() == nil {
		return func() {}
	}
	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(done)
		fn()
	})
	return func() {
		if !stop() {
			<-done
		}
	}
}
