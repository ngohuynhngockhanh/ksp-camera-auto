package eventbus

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

var (
	// ErrWebhookSSRFBlocked indicates a webhook target URL or resolved IP was rejected by the SSRF guard.
	ErrWebhookSSRFBlocked = errors.New("webhook ssrf blocked")

	// Always-blocked CIDR ranges (never allowed even with AllowPrivateLAN: true).
	alwaysBlockedCIDRs = mustParseCIDRs(
		"0.0.0.0/8",       // "this" network / unspecified IPv4
		"169.254.0.0/16",  // IPv4 link-local & cloud metadata (169.254.169.254)
		"224.0.0.0/4",     // IPv4 multicast
		"240.0.0.0/4",     // IPv4 reserved / broadcast (incl. 255.255.255.255)
		"::/128",          // IPv6 unspecified
		"fe80::/10",       // IPv6 link-local
		"ff00::/8",        // IPv6 multicast
	)

	// Private / loopback CIDR ranges blocked by default unless AllowPrivateLAN is explicitly enabled.
	privateOrLoopbackCIDRs = mustParseCIDRs(
		"127.0.0.0/8",    // IPv4 loopback
		"10.0.0.0/8",     // RFC 1918 private
		"172.16.0.0/12",  // RFC 1918 private
		"192.168.0.0/16", // RFC 1918 private
		"100.64.0.0/10",  // RFC 6598 CGNAT / shared address space
		"::1/128",        // IPv6 loopback
		"fc00::/7",       // IPv6 unique local address (ULA)
	)
)

func mustParseCIDRs(cidrs ...string) []*net.IPNet {
	out := make([]*net.IPNet, 0, len(cidrs))
	for _, c := range cidrs {
		_, ipNet, err := net.ParseCIDR(c)
		if err != nil {
			panic("invalid CIDR " + c + ": " + err.Error())
		}
		out = append(out, ipNet)
	}
	return out
}

// WebhookSSRFOptions configures outbound webhook SSRF validation and DNS resolution.
type WebhookSSRFOptions struct {
	// AllowPrivateLAN explicitly opts into RFC 1918 / loopback / ULA destinations
	// for on-premise LAN receivers. Link-local/cloud metadata (169.254.0.0/16,
	// fe80::/10) and 0.0.0.0/8 remain ALWAYS blocked regardless of this flag.
	AllowPrivateLAN bool

	// Resolver overrides DNS lookup for deterministic hermetic tests.
	// When nil, net.DefaultResolver.LookupIPAddr is used.
	Resolver func(ctx context.Context, host string) ([]net.IP, error)
}

func isBlockedMetadataHost(host string) bool {
	h := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	switch h {
	case "metadata.google.internal",
		"metadata.goog",
		"metadata",
		"instance-data",
		"instance-data.ec2.internal":
		return true
	default:
		return false
	}
}

func normalizeIPForSSRF(ip net.IP) net.IP {
	if ip == nil {
		return nil
	}
	if v4 := ip.To4(); v4 != nil {
		return v4
	}
	return ip.To16()
}

func ipInAnyCIDR(ip net.IP, nets []*net.IPNet) bool {
	for _, n := range nets {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

// ValidateWebhookIP verifies whether a single resolved IP address is permitted
// as an outbound webhook destination.
func ValidateWebhookIP(ip net.IP, allowPrivateLAN bool) error {
	norm := normalizeIPForSSRF(ip)
	if norm == nil {
		return fmt.Errorf("%w: invalid IP address", ErrWebhookSSRFBlocked)
	}
	if norm.IsUnspecified() || norm.IsLinkLocalUnicast() || norm.IsLinkLocalMulticast() || norm.IsMulticast() || ipInAnyCIDR(norm, alwaysBlockedCIDRs) {
		return fmt.Errorf("%w: link-local, metadata, or reserved IP %s is strictly forbidden", ErrWebhookSSRFBlocked, norm.String())
	}
	if !allowPrivateLAN {
		if norm.IsLoopback() || norm.IsPrivate() || ipInAnyCIDR(norm, privateOrLoopbackCIDRs) {
			return fmt.Errorf("%w: private or loopback IP %s requires AllowPrivateLAN opt-in", ErrWebhookSSRFBlocked, norm.String())
		}
	}
	return nil
}

func resolveWebhookHostIPs(ctx context.Context, host string, opts WebhookSSRFOptions) ([]net.IP, error) {
	cleanHost := strings.Trim(strings.TrimSpace(host), "[]")
	if cleanHost == "" {
		return nil, fmt.Errorf("%w: empty webhook host", ErrWebhookSSRFBlocked)
	}
	if isBlockedMetadataHost(cleanHost) {
		return nil, fmt.Errorf("%w: metadata hostname %q is forbidden", ErrWebhookSSRFBlocked, cleanHost)
	}
	if ip := net.ParseIP(cleanHost); ip != nil {
		return []net.IP{ip}, nil
	}
	if opts.Resolver != nil {
		ips, err := opts.Resolver(ctx, cleanHost)
		if err != nil {
			return nil, fmt.Errorf("%w: resolve %q: %v", ErrWebhookSSRFBlocked, cleanHost, err)
		}
		if len(ips) == 0 {
			return nil, fmt.Errorf("%w: host %q resolved to no IP addresses", ErrWebhookSSRFBlocked, cleanHost)
		}
		return ips, nil
	}
	addrs, err := net.DefaultResolver.LookupIPAddr(ctx, cleanHost)
	if err != nil {
		return nil, fmt.Errorf("%w: resolve %q: %v", ErrWebhookSSRFBlocked, cleanHost, err)
	}
	if len(addrs) == 0 {
		return nil, fmt.Errorf("%w: host %q resolved to no IP addresses", ErrWebhookSSRFBlocked, cleanHost)
	}
	ips := make([]net.IP, 0, len(addrs))
	for _, a := range addrs {
		ips = append(ips, a.IP)
	}
	return ips, nil
}

// ValidateWebhookURL validates scheme (strictly http or https), host, and every
// DNS-resolved IP address against SSRF rules.
func ValidateWebhookURL(ctx context.Context, rawURL string, opts WebhookSSRFOptions) error {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return fmt.Errorf("%w: empty webhook URL", ErrWebhookSSRFBlocked)
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return fmt.Errorf("%w: malformed URL: %v", ErrWebhookSSRFBlocked, err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return fmt.Errorf("%w: unsupported URL scheme %q (only http and https allowed)", ErrWebhookSSRFBlocked, u.Scheme)
	}
	host := u.Hostname()
	if host == "" {
		return fmt.Errorf("%w: missing host in URL", ErrWebhookSSRFBlocked)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ips, err := resolveWebhookHostIPs(ctx, host, opts)
	if err != nil {
		return err
	}
	for _, ip := range ips {
		if err := ValidateWebhookIP(ip, opts.AllowPrivateLAN); err != nil {
			return err
		}
	}
	return nil
}

// NewSSRFSafeTransport returns an *http.Transport whose DialContext resolves
// DNS, enforces ValidateWebhookIP on EVERY resolved IP, and pins the TCP dial
// directly to the validated IP to defeat DNS rebinding.
func NewSSRFSafeTransport(opts WebhookSSRFOptions) *http.Transport {
	dialer := &net.Dialer{
		Timeout:   5 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	return &http.Transport{
		Proxy:                 nil, // Never bypass SSRF checks through an ambient proxy
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          16,
		IdleConnTimeout:       30 * time.Second,
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: 10 * time.Second,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, fmt.Errorf("%w: invalid target address %q", ErrWebhookSSRFBlocked, addr)
			}
			ips, err := resolveWebhookHostIPs(ctx, host, opts)
			if err != nil {
				return nil, err
			}
			for _, ip := range ips {
				if err := ValidateWebhookIP(ip, opts.AllowPrivateLAN); err != nil {
					return nil, err
				}
			}
			var lastErr error
			for _, ip := range ips {
				target := net.JoinHostPort(normalizeIPForSSRF(ip).String(), port)
				conn, dialErr := dialer.DialContext(ctx, network, target)
				if dialErr == nil {
					return conn, nil
				}
				lastErr = dialErr
			}
			return nil, lastErr
		},
	}
}

// NewSSRFSafeHTTPClient returns an *http.Client protected against SSRF on both
// initial connections and HTTP redirects (capped at 5 hops).
func NewSSRFSafeHTTPClient(timeout time.Duration, opts WebhookSSRFOptions) *http.Client {
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: NewSSRFSafeTransport(opts),
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return fmt.Errorf("%w: too many redirects", ErrWebhookSSRFBlocked)
			}
			return ValidateWebhookURL(req.Context(), req.URL.String(), opts)
		},
	}
}
