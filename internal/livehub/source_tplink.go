package livehub

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/tplink"
)

const (
	// TPLinkTransportHTTP8800 identifies native TP-Link VIGI/Tapo TCP :8800
	// multipart MPEG-TS live streaming.
	TPLinkTransportHTTP8800 = "tplink-http-8800"

	// TPLinkTransportRTSP identifies automatic pure-Go RTSP fallback streaming
	// (`/stream1`/`/stream2` IPC or `/live/<ch1>/<1|2>/avm` VIGI NVR).
	TPLinkTransportRTSP = "tplink-rtsp"

	defaultTPLinkNativeTimeout = 4 * time.Second
	defaultTPLinkSyncTimeout   = 1500 * time.Millisecond
)

// Compile-time check that *tplinkSource satisfies StreamSource.
var _ StreamSource = (*tplinkSource)(nil)

// TPLinkSourceOptions configures NewTPLinkSource for native TP-Link VIGI & Tapo
// TCP :8800 multipart MPEG-TS live streaming with automatic RTSP fallback and
// optional ONVIF SetSynchronizationPoint keyframe requests.
type TPLinkSourceOptions struct {
	Host           string
	Port           int // Control HTTP/HTTPS/ONVIF port (e.g. 443, 80, 2020)
	StreamPort     int // Native TCP :8800 stream port (default 8800)
	RTSPPort       int // RTSP fallback port (default 554)
	User           string
	Password       string
	Channel        int // 0-based channel (0 for IPC, 0..N-1 for VIGI NVR)
	Stream         int // 0=Main HD, 1=Sub VGA/SD
	IsNVR          bool
	Timeout        time.Duration
	DialContext    func(ctx context.Context, network, addr string) (net.Conn, error)
	RTSPClientOpts RTSPOptions
}

type tplinkSource struct {
	inner     StreamSource
	transport string

	// Optional ONVIF SetSynchronizationPoint support on RTSP fallback.
	useONVIFSync    bool
	onvifOpts       tplink.RealPlayOptions
	channel0        int
	stream          int
	syncMu          sync.Mutex
	syncUnsupported atomic.Bool
	syncCtx         context.Context
	syncCancel      context.CancelFunc

	closed    atomic.Bool
	closeOnce sync.Once
}

// NewTPLinkSource opens a live TP-Link VIGI / Tapo StreamSource:
//  1. When opts.Port != 2020 (not explicit ONVIF-only Tapo), tries native TCP :8800
//     multipart MPEG-TS (tplink.OpenRealPlay) first with a bounded 4s handshake
//     timeout (`Transport() == "tplink-http-8800"`).
//  2. If :8800 fails (except account lockout or caller context cancellation) or
//     opts.Port == 2020, automatically falls back to pure-Go TCP-interleaved RTSP
//     via tplink.BuildRTSPLiveURL -> NewRTSPSource (`Transport() == "tplink-rtsp"`),
//     wiring optional ONVIF SetSynchronizationPoint in MakeKeyFrame.
func NewTPLinkSource(ctx context.Context, opts TPLinkSourceOptions) (StreamSource, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	host := strings.TrimSpace(opts.Host)
	if host == "" {
		return nil, fmt.Errorf("livehub: tplink: empty host: %w", tplink.ErrInvalidParam)
	}

	streamPort := opts.StreamPort
	if streamPort <= 0 {
		streamPort = tplink.DefaultStreamPort
	}
	rtspPort := opts.RTSPPort
	if rtspPort <= 0 {
		rtspPort = tplink.DefaultRTSPPort
	}
	channel := opts.Channel
	if channel < 0 {
		channel = 0
	}
	stream := opts.Stream
	if stream < 0 {
		stream = 0
	}

	nativeTimeout := defaultTPLinkNativeTimeout
	if opts.Timeout > 0 && opts.Timeout < nativeTimeout {
		nativeTimeout = opts.Timeout
	}

	rpOpts := tplink.RealPlayOptions{
		Host:        host,
		Port:        opts.Port,
		StreamPort:  streamPort,
		RTSPPort:    rtspPort,
		User:        opts.User,
		Password:    opts.Password,
		IsNVR:       opts.IsNVR,
		Timeout:     nativeTimeout,
		DialContext: opts.DialContext,
	}

	// 1. Primary path: Native TCP :8800 multipart MPEG-TS (skipped for explicit :2020 ONVIF-only Tapo).
	var nativeErr error
	if opts.Port != tplink.DefaultONVIFPort {
		nativeCtx, nativeCancel := context.WithTimeout(ctx, nativeTimeout)
		sess, err := tplink.OpenRealPlay(nativeCtx, rpOpts, channel, stream)
		nativeCancel()
		if err == nil {
			return &tplinkSource{
				inner:     sess,
				transport: TPLinkTransportHTTP8800,
			}, nil
		}
		nativeErr = err
		// Never bypass account lockout or caller cancellation with fallback probes.
		if errors.Is(nativeErr, tplink.ErrAccountLocked) {
			return nil, nativeErr
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}

	// 2. Automatic fallback: Pure-Go TCP-interleaved RTSP.
	rtspOpts := opts.RTSPClientOpts
	if rtspOpts.DialContext == nil && opts.DialContext != nil {
		rtspOpts.DialContext = opts.DialContext
	}
	if opts.Timeout > 0 {
		if rtspOpts.DialTimeout <= 0 {
			rtspOpts.DialTimeout = opts.Timeout
		}
		if rtspOpts.HandshakeTimeout <= 0 {
			rtspOpts.HandshakeTimeout = opts.Timeout
		}
	}

	// BuildRTSPLiveURL expects 1-based channel index for VIGI NVRs.
	rtspURL := tplink.BuildRTSPLiveURL(host, rtspPort, opts.User, opts.Password, opts.IsNVR, channel+1, stream)
	rtspSrc, rtspErr := NewRTSPSource(ctx, rtspURL, rtspOpts)
	if rtspErr != nil {
		if nativeErr != nil {
			return nil, fmt.Errorf("livehub: tplink %s: native :%d failed (%v); rtsp :%d fallback failed: %w",
				host, streamPort, nativeErr, rtspPort, rtspErr)
		}
		return nil, fmt.Errorf("livehub: tplink %s: rtsp :%d failed: %w", host, rtspPort, rtspErr)
	}

	useSync := shouldEnableONVIFSync(host, opts.Port)
	syncCtx, syncCancel := context.WithCancel(context.Background())
	onvifOpts := rpOpts
	onvifOpts.Timeout = defaultTPLinkSyncTimeout

	return &tplinkSource{
		inner:        rtspSrc,
		transport:    TPLinkTransportRTSP,
		useONVIFSync: useSync,
		onvifOpts:    onvifOpts,
		channel0:     channel,
		stream:       stream,
		syncCtx:      syncCtx,
		syncCancel:   syncCancel,
	}, nil
}

func shouldEnableONVIFSync(host string, port int) bool {
	if port == tplink.DefaultONVIFPort || port == tplink.DefaultHTTPPort {
		return true
	}
	if port > 0 && port != tplink.DefaultHTTPSPort && port != tplink.DefaultRTSPPort && port != tplink.DefaultStreamPort {
		return true
	}
	return !isLoopbackTPLinkHost(host)
}

func isLoopbackTPLinkHost(host string) bool {
	h := strings.TrimSpace(host)
	if strings.EqualFold(h, "localhost") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// Transport identifies the active streaming transport ("tplink-http-8800" or "tplink-rtsp").
func (s *tplinkSource) Transport() string {
	if s == nil {
		return ""
	}
	return s.transport
}

func (s *tplinkSource) ReadFrame(ctx context.Context) (dahua.MediaFrame, error) {
	return s.inner.ReadFrame(ctx)
}

func (s *tplinkSource) MakeKeyFrame() error {
	if s.closed.Load() {
		return tplink.ErrSessionClosed
	}
	if !s.useONVIFSync || s.syncUnsupported.Load() {
		return s.inner.MakeKeyFrame()
	}

	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	if s.closed.Load() {
		return tplink.ErrSessionClosed
	}
	if s.syncUnsupported.Load() {
		return nil
	}

	callCtx, cancel := context.WithTimeout(s.syncCtx, defaultTPLinkSyncTimeout)
	err := tplink.SetSynchronizationPointONVIF(callCtx, s.onvifOpts, s.channel0, s.stream)
	cancel()
	if err != nil {
		// Cache unsupported / unreachable ONVIF endpoints so live streaming is never delayed.
		if errors.Is(err, tplink.ErrUnsupported) || errors.Is(err, tplink.ErrAuthFailed) || s.syncCtx.Err() == nil {
			s.syncUnsupported.Store(true)
		}
		return nil
	}
	return nil
}

func (s *tplinkSource) Close() error {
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
