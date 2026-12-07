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
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/tvt"
)

const (
	// TVTTransportWS identifies Plane 1 native NVMS-9000 WebSocket live streaming.
	TVTTransportWS = "tvt-ws"
	// TVTTransportRTSPONVIF identifies Plane 2 RTSP fallback enhanced with ONVIF SetSynchronizationPoint.
	TVTTransportRTSPONVIF = "tvt-rtsp+onvif"

	defaultTVTWSTimeout        = 5 * time.Second
	defaultTVTONVIFSyncTimeout = 2 * time.Second
)

// Compile-time check that *tvtSource satisfies StreamSource.
var _ StreamSource = (*tvtSource)(nil)

// TVTSourceOptions configures NewTVTSource for Dual-Plane TVT/Secuvision live streaming:
//   - Plane 1: Native NVMS-9000 WebSocket (/requestWebsocketConnection + /device/preview/open)
//   - Plane 2: Seamless RTSP (/chID=<ch1>&streamType=main|sub&linkType=tcp) + ONVIF SetSynchronizationPoint
type TVTSourceOptions struct {
	Host           string
	Port           int // HTTP/HTTPS NVMS-9000 & ONVIF port (default 80, or 443 when UseHTTPS)
	UseHTTPS       bool
	RTSPPort       int // RTSP fallback port (default 554)
	User           string
	Password       string
	Channel        int // 0-based channel
	Stream         int // 0=Main, 1=Sub
	Timeout        time.Duration
	DialContext    func(ctx context.Context, network, addr string) (net.Conn, error)
	RTSPClientOpts RTSPOptions
}

type tvtSource struct {
	inner     StreamSource
	transport string

	// Plane 2 (RTSP fallback) ONVIF SetSynchronizationPoint state.
	useONVIFSync     bool
	onvifOpts        tvt.RealPlayOptions
	channel          int
	stream           int
	syncMu           sync.Mutex
	syncCtx          context.Context
	syncCancel       context.CancelFunc
	onvifUnsupported atomic.Bool

	closed    atomic.Bool
	closeOnce sync.Once
}

// NewTVTSource opens a Dual-Plane TVT/Secuvision live StreamSource:
//  1. Tries Plane 1 native NVMS-9000 WebSocket (tvt.OpenRealPlay) first with a
//     bounded 5s timeout (Transport() == "tvt-ws").
//  2. If NVMS-9000 XML login is unavailable (!IsXMLAuthed, e.g. ONVIF/RTSP-only
//     account returning 536870948) or WebSocket setup fails while ctx is still
//     active, seamlessly falls back to Plane 2 NewRTSPSource using
//     tvt.BuildRTSPLivePath(ch1, stream) wrapped so MakeKeyFrame invokes
//     tvt.SetSynchronizationPointONVIF (bounded 2s timeout, caches unsupported
//     flag; Transport() == "tvt-rtsp+onvif").
func NewTVTSource(ctx context.Context, opts TVTSourceOptions) (StreamSource, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	host := strings.TrimSpace(opts.Host)
	if host == "" {
		return nil, fmt.Errorf("livehub: tvt: empty host: %w", tvt.ErrInvalidParam)
	}

	httpPort := opts.Port
	if httpPort <= 0 || httpPort == tvt.DefaultRTSPPort {
		if opts.UseHTTPS {
			httpPort = 443
		} else {
			httpPort = tvt.DefaultHTTPPort
		}
	}
	rtspPort := opts.RTSPPort
	if rtspPort <= 0 {
		rtspPort = tvt.DefaultRTSPPort
	}
	channel := opts.Channel
	if channel < 0 {
		channel = 0
	}
	stream := opts.Stream
	if stream < 0 {
		stream = 0
	}

	wsTimeout := defaultTVTWSTimeout
	if opts.Timeout > 0 && opts.Timeout < wsTimeout {
		wsTimeout = opts.Timeout
	}

	rpOpts := tvt.RealPlayOptions{
		Host:        host,
		Port:        httpPort,
		UseHTTPS:    opts.UseHTTPS,
		RTSPPort:    rtspPort,
		User:        opts.User,
		Password:    opts.Password,
		Timeout:     wsTimeout,
		DialContext: opts.DialContext,
	}

	// Plane 1: Native NVMS-9000 WebSocket RealPlay.
	wsCtx, wsCancel := context.WithTimeout(ctx, wsTimeout)
	sess, wsErr := tvt.OpenRealPlay(wsCtx, rpOpts, channel, stream)
	wsCancel()
	if wsErr == nil {
		return &tvtSource{
			inner:     sess,
			transport: TVTTransportWS,
		}, nil
	}

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if errors.Is(wsErr, tvt.ErrAccountLocked) {
		return nil, wsErr
	}

	// Plane 2: Seamless RTSP + ONVIF SetSynchronizationPoint fallback.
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

	rtspURL := buildTVTLiveRTSPURL(host, rtspPort, opts.User, opts.Password, channel+1, stream)
	rtspSrc, rtspErr := NewRTSPSource(ctx, rtspURL, rtspOpts)
	if rtspErr != nil {
		return nil, fmt.Errorf("livehub: tvt %s: ws:%d failed (%v); rtsp:%d fallback failed: %w",
			host, httpPort, wsErr, rtspPort, rtspErr)
	}

	onvifOpts := rpOpts
	onvifOpts.Timeout = defaultTVTONVIFSyncTimeout
	syncCtx, syncCancel := context.WithCancel(context.Background())

	return &tvtSource{
		inner:        rtspSrc,
		transport:    TVTTransportRTSPONVIF,
		useONVIFSync: true,
		onvifOpts:    onvifOpts,
		channel:      channel,
		stream:       stream,
		syncCtx:      syncCtx,
		syncCancel:   syncCancel,
	}, nil
}

func buildTVTLiveRTSPURL(host string, rtspPort int, user, pass string, channel1Based, stream int) string {
	u := &url.URL{
		Scheme: "rtsp",
		Host:   net.JoinHostPort(host, strconv.Itoa(rtspPort)),
	}
	if user != "" && pass != "" {
		u.User = url.UserPassword(user, pass)
	} else if user != "" {
		u.User = url.User(user)
	}
	return u.String() + tvt.BuildRTSPLivePath(channel1Based, stream)
}

// Transport identifies the active TVT streaming plane ("tvt-ws" or "tvt-rtsp+onvif").
func (s *tvtSource) Transport() string {
	if s == nil {
		return ""
	}
	return s.transport
}

func (s *tvtSource) ReadFrame(ctx context.Context) (dahua.MediaFrame, error) {
	return s.inner.ReadFrame(ctx)
}

func (s *tvtSource) MakeKeyFrame() error {
	if s.closed.Load() {
		return tvt.ErrSessionClosed
	}
	if !s.useONVIFSync {
		return s.inner.MakeKeyFrame()
	}
	if s.onvifUnsupported.Load() {
		return nil
	}
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	if s.closed.Load() {
		return tvt.ErrSessionClosed
	}
	if s.onvifUnsupported.Load() {
		return nil
	}
	reqCtx, cancel := context.WithTimeout(s.syncCtx, defaultTVTONVIFSyncTimeout)
	defer cancel()
	if err := tvt.SetSynchronizationPointONVIF(reqCtx, s.onvifOpts, s.channel, s.stream); err != nil {
		if errors.Is(err, tvt.ErrUnsupported) {
			s.onvifUnsupported.Store(true)
			return nil
		}
		return err
	}
	return nil
}

func (s *tvtSource) Close() error {
	var firstErr error
	s.closeOnce.Do(func() {
		s.closed.Store(true)
		if s.syncCancel != nil {
			s.syncCancel()
		}
		if s.inner != nil {
			firstErr = s.inner.Close()
		}
	})
	return firstErr
}
