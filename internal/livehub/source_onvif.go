package livehub

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/onvif"
)

const (
	// ONVIFTransportRTSPSyncPt identifies ONVIF GetStreamUri + TCP-interleaved
	// RTSP enhanced with ONVIF SetSynchronizationPoint keyframe triggering.
	ONVIFTransportRTSPSyncPt = "onvif-rtsp+syncpt"

	defaultONVIFStreamURITimeout = 4 * time.Second
	defaultONVIFSyncTimeout      = 2 * time.Second
)

// Compile-time check that *onvifSource satisfies StreamSource.
var _ StreamSource = (*onvifSource)(nil)

// ONVIFSourceOptions configures NewONVIFSource for generic ONVIF Profile S/T/G
// cameras and NVRs (dynamic GetStreamUri + TCP-interleaved RTSP + Media2/Media1
// SetSynchronizationPoint).
type ONVIFSourceOptions struct {
	Host             string
	Port             int  // ONVIF HTTP/HTTPS port (default 80, or 443 when UseHTTPS=true)
	UseHTTPS         bool // use HTTPS for ONVIF SOAP calls
	RTSPPort         int  // fallback RTSP port when GetStreamUri fails (default 554; NEVER overwrites explicit GetStreamUri port)
	User             string
	Password         string
	Channel          int    // 0-based channel index
	Stream           int    // 0=Main, 1=Sub1, 2=Sub2
	FallbackRTSPPath string // optional RTSP fallback path when ONVIF GetStreamUri fails (defaults to "/0" or "/1")
	Timeout          time.Duration
	DialContext      func(ctx context.Context, network, addr string) (net.Conn, error)
	RTSPClientOpts   RTSPOptions
}

type onvifSource struct {
	inner   *RTSPSource
	cli     *onvif.Client
	channel int
	stream  int

	baseCtx    context.Context
	baseCancel context.CancelFunc

	syncMu          sync.Mutex
	syncUnsupported atomic.Bool
	closed          atomic.Bool
	closeOnce       sync.Once
}

// NewONVIFSource resolves the live RTSP URI via ONVIF GetStreamUri (bounded 4s
// timeout, preserving explicit dual-protocol RTSP ports such as HeroSpeed :80),
// injects credentials if missing, falls back to static RTSP if ONVIF discovery
// fails, opens a pure-Go TCP-interleaved RTSP source, and wires MakeKeyFrame()
// to ONVIF SetSynchronizationPoint (Media2 -> Media1) with unsupported caching.
func NewONVIFSource(ctx context.Context, opts ONVIFSourceOptions) (StreamSource, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	host := strings.TrimSpace(opts.Host)
	if host == "" {
		return nil, fmt.Errorf("livehub: onvif: empty host: %w", onvif.ErrInvalidParam)
	}

	httpPort := opts.Port
	if httpPort <= 0 {
		if opts.UseHTTPS {
			httpPort = 443
		} else {
			httpPort = onvif.DefaultPort
		}
	}
	channel := opts.Channel
	if channel < 0 {
		channel = 0
	}
	stream := opts.Stream
	if stream < 0 {
		stream = 0
	}

	cliTimeout := opts.Timeout
	if cliTimeout <= 0 {
		cliTimeout = defaultONVIFStreamURITimeout
	}
	cli := onvif.New(host, httpPort, opts.User, opts.Password, cliTimeout)
	if opts.UseHTTPS {
		cli.SetScheme("https")
	}
	if opts.DialContext != nil {
		cli.SetDialContext(opts.DialContext)
	}
	// IMPORTANT: Never call cli.SetRTSPPort here so cli.GetStreamUri preserves
	// explicit camera-reported dual-protocol RTSP ports (e.g. HeroSpeed :80).

	uriTimeout := defaultONVIFStreamURITimeout
	if opts.Timeout > 0 && opts.Timeout < uriTimeout {
		uriTimeout = opts.Timeout
	}
	uriCtx, uriCancel := context.WithTimeout(ctx, uriTimeout)
	rawURI, uriErr := cli.GetStreamUri(uriCtx, channel, stream)
	uriCancel()
	if err := ctx.Err(); err != nil {
		_ = cli.Close()
		return nil, err
	}

	var rtspURL string
	if uriErr == nil && strings.TrimSpace(rawURI) != "" {
		rtspURL = injectONVIFRTSPCreds(rawURI, opts.User, opts.Password)
	} else {
		rtspURL = buildONVIFFallbackRTSPURL(host, opts.RTSPPort, opts.User, opts.Password, stream, opts.FallbackRTSPPath)
	}

	rtspOpts := opts.RTSPClientOpts
	if rtspOpts.DialContext == nil && opts.DialContext != nil {
		rtspOpts.DialContext = opts.DialContext
	}
	if rtspOpts.Username == "" && opts.User != "" {
		rtspOpts.Username = opts.User
	}
	if rtspOpts.Password == "" && opts.Password != "" {
		rtspOpts.Password = opts.Password
	}
	if opts.Timeout > 0 {
		if rtspOpts.DialTimeout <= 0 {
			rtspOpts.DialTimeout = opts.Timeout
		}
		if rtspOpts.HandshakeTimeout <= 0 {
			rtspOpts.HandshakeTimeout = opts.Timeout
		}
	}

	rtspSrc, rtspErr := NewRTSPSource(ctx, rtspURL, rtspOpts)
	if rtspErr != nil {
		_ = cli.Close()
		return nil, fmt.Errorf("livehub: onvif %s: rtsp failed: %w", host, rtspErr)
	}

	baseCtx, baseCancel := context.WithCancel(context.Background())
	return &onvifSource{
		inner:      rtspSrc,
		cli:        cli,
		channel:    channel,
		stream:     stream,
		baseCtx:    baseCtx,
		baseCancel: baseCancel,
	}, nil
}

func injectONVIFRTSPCreds(rawURI, user, secret string) string {
	s := strings.TrimSpace(rawURI)
	if s == "" || user == "" {
		return s
	}
	u, err := url.Parse(s)
	if err != nil {
		return s
	}
	if u.User == nil {
		u.User = url.UserPassword(user, secret)
	}
	return u.String()
}

func buildONVIFFallbackRTSPURL(host string, rtspPort int, user, secret string, stream int, fallbackPath string) string {
	if rtspPort <= 0 || rtspPort > 65535 {
		rtspPort = onvif.DefaultRTSPPort
	}
	p := strings.TrimSpace(fallbackPath)
	if p == "" {
		if stream <= 0 {
			p = "/0"
		} else {
			p = fmt.Sprintf("/%d", stream)
		}
	} else if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	var pathPart, queryPart string
	if idx := strings.IndexByte(p, '?'); idx >= 0 {
		pathPart = p[:idx]
		queryPart = p[idx+1:]
	} else {
		pathPart = p
	}
	u := &url.URL{
		Scheme:   "rtsp",
		Host:     net.JoinHostPort(strings.TrimSpace(host), strconv.Itoa(rtspPort)),
		Path:     pathPart,
		RawQuery: queryPart,
	}
	if user != "" {
		u.User = url.UserPassword(user, secret)
	}
	return u.String()
}

// Transport identifies the active streaming transport ("onvif-rtsp+syncpt").
func (s *onvifSource) Transport() string {
	if s == nil {
		return ""
	}
	return ONVIFTransportRTSPSyncPt
}

func (s *onvifSource) ReadFrame(ctx context.Context) (dahua.MediaFrame, error) {
	return s.inner.ReadFrame(ctx)
}

func (s *onvifSource) MakeKeyFrame() error {
	if s == nil || s.closed.Load() || s.syncUnsupported.Load() || s.cli == nil {
		return nil
	}
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	if s.closed.Load() || s.syncUnsupported.Load() {
		return nil
	}
	fctx, cancel := context.WithTimeout(s.baseCtx, defaultONVIFSyncTimeout)
	defer cancel()
	if err := s.cli.SetSynchronizationPoint(fctx, s.channel, s.stream); err != nil {
		if errors.Is(err, onvif.ErrUnsupported) {
			s.syncUnsupported.Store(true)
		}
		// Best-effort ONVIF keyframe hint: never return a fatal error.
		return nil
	}
	return nil
}

func (s *onvifSource) Close() error {
	if s == nil {
		return nil
	}
	var firstErr error
	s.closeOnce.Do(func() {
		s.closed.Store(true)
		if s.baseCancel != nil {
			s.baseCancel()
		}
		if s.inner != nil {
			firstErr = s.inner.Close()
		}
		if s.cli != nil {
			_ = s.cli.Close()
		}
	})
	return firstErr
}
