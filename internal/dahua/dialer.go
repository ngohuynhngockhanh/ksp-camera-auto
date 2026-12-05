package dahua

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/proxy"
)

// DialFunc establishes a stream connection (TCP or tunnelled transport such as
// Yamux/FRPC/partner P2P proxy) to addr.
type DialFunc func(ctx context.Context, network, addr string) (net.Conn, error)

// DialOptions configures how DialWithOptions connects and authenticates over DVRIP.
type DialOptions struct {
	// Dial overrides the underlying network dialer when non-nil.
	// If nil, a standard net.Dialer is used.
	Dial DialFunc
	// P2PMode sets DVRIP login header byte hdr[0x1a] = 0x09 (matching NetSDK
	// EM_LOGIN_SPEC_CAP_P2P=19, build_login_packet 0x14c91df). LAN TCP keeps 0x00.
	P2PMode bool
	// Proxied indicates the connection traverses an outbound WAN proxy (HTTP
	// CONNECT / SOCKS5), so private/loopback/0.0.0.0 IP addresses returned by
	// AddObject must fall back to the control host:port.
	Proxied bool
	// ProxyKey uniquely hashes the effective proxy URL so RealPlayPool never
	// reuses a stale control connection across proxy changes.
	ProxyKey [32]byte
	// Timeout sets the per-operation read/write timeout on the resulting Client.
	// Defaults to 8s when <= 0.
	Timeout time.Duration
}

// DialWithOptions connects to a Dahua/KBVision device on host:port using opts
// and completes the DVRIP login handshake.
//
// When port <= 0, the stock DVRIP port 37777 is used. TCP-level connect failures
// are wrapped with ErrDialUnreachable so callers can distinguish unreachable
// ports (e.g. KBVision 37777 -> 8888 fallback) from authentication failures.
func DialWithOptions(ctx context.Context, host string, port int, user, pass string, opts DialOptions) (*Client, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	host = strings.TrimSpace(host)
	if host == "" {
		return nil, fmt.Errorf("dial: %w: empty host", ErrDialUnreachable)
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 8 * time.Second
	}
	if port <= 0 {
		port = 37777
	}
	addr := net.JoinHostPort(host, strconv.Itoa(port))

	dialFn := opts.Dial
	proxied := opts.Proxied
	if dialFn == nil {
		if _, useProxy, _ := proxy.EffectiveProxyForContext(ctx, host); useProxy {
			proxied = true
		}
		dialFn = proxy.DialContextWithTimeoutFunc(timeout)
	}

	dialCtx := ctx
	var cancel context.CancelFunc
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		dialCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}

	conn, err := dialFn(dialCtx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("dial %s: %w: %w", addr, ErrDialUnreachable, err)
	}
	if tc, ok := conn.(*net.TCPConn); ok {
		_ = tc.SetNoDelay(true)
	}

	c := &Client{
		conn:    conn,
		timeout: timeout,
		user:    user,
		pass:    pass,
		host:    host,
		port:    port,
		dial:    dialFn,
		p2pMode: opts.P2PMode,
		proxied: proxied,
	}

	stopCancel := bindContextCancel(ctx, func() {
		_ = conn.SetDeadline(time.Now())
	})
	loginErr := c.login(user, pass)
	stopCancel()
	if loginErr != nil {
		_ = conn.Close()
		if ctx.Err() != nil {
			return nil, fmt.Errorf("login %s: %w", addr, ctx.Err())
		}
		return nil, loginErr
	}
	// Clear any deadline that might have been raced at cancellation boundary.
	_ = conn.SetDeadline(time.Time{})
	return c, nil
}
