package livehub

import (
	"context"
	"fmt"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/seetong"
)

const (
	// SeetongTransportTPS identifies native Seetong/Topsee TPS TCP 555 live streaming.
	SeetongTransportTPS = "seetong-tps-555"
	// SeetongTransportRTSP identifies automatic RTSP TCP 554 fallback live streaming.
	SeetongTransportRTSP = "seetong-rtsp"

	defaultSeetongTPSTimeout = 5 * time.Second
)

// Compile-time check that *seetongSource satisfies StreamSource.
var _ StreamSource = (*seetongSource)(nil)

// SeetongSourceOptions configures NewSeetongSource for native Seetong/Topsee
// TPS TCP 555 live streaming with automatic RTSP TCP 554 fallback and TCP 8091
// CTRL 1032 ForceIFrame support.
type SeetongSourceOptions struct {
	Host           string
	Port           int // TCP 8091 control port for CTRL 1032 ForceIFrame (default 8091)
	TPSPort        int // TCP 555 native TPS port (default 555)
	RTSPPort       int // TCP 554 RTSP fallback port (default 554)
	User           string
	Password       string
	Channel        int // 0 for IPC; >0 for multi-channel NVR
	Stream         int // 0=Main, 1=Sub
	Timeout        time.Duration
	DialContext    func(ctx context.Context, network, addr string) (net.Conn, error)
	RTSPClientOpts RTSPOptions
}

type seetongSource struct {
	inner     StreamSource
	transport string

	// Used on the RTSP fallback path so MakeKeyFrame still triggers CTRL 1032 on :8091.
	useCtrlForce bool
	forceOpts    seetong.RealPlayOptions
	channel      int
	stream       int
	forceMu      sync.Mutex
	forceCtx     context.Context
	forceCancel  context.CancelFunc

	closed    atomic.Bool
	closeOnce sync.Once
}

// NewSeetongSource opens a live Seetong/Topsee StreamSource:
//  1. Tries native TPS TCP 555 (seetong.OpenRealPlay) first with a short bounded
//     timeout (capped at 5s) so unreachable/legacy devices fail over fast.
//  2. If native TPS fails and ctx is still active, automatically falls back to
//     pure-Go TCP-interleaved RTSP (seetong.BuildRTSPURL -> NewRTSPSource)
//     wrapped so MakeKeyFrame still invokes ephemeral TCP 8091 CTRL 1032.
func NewSeetongSource(ctx context.Context, opts SeetongSourceOptions) (StreamSource, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	host := strings.TrimSpace(opts.Host)
	if host == "" {
		return nil, fmt.Errorf("livehub: seetong: empty host: %w", seetong.ErrInvalidParam)
	}

	ctrlPort := opts.Port
	if ctrlPort <= 0 || ctrlPort == seetong.DefaultHTTPPort || ctrlPort == 443 || ctrlPort == 8080 {
		ctrlPort = seetong.DefaultPort
	}
	tpsPort := opts.TPSPort
	if tpsPort <= 0 {
		tpsPort = seetong.DefaultTPSPort
	}
	rtspPort := opts.RTSPPort
	if rtspPort <= 0 {
		rtspPort = seetong.DefaultRTSPPort
	}
	channel := opts.Channel
	if channel < 0 {
		channel = 0
	}
	stream := opts.Stream
	if stream < 0 {
		stream = 0
	}

	tpsTimeout := defaultSeetongTPSTimeout
	if opts.Timeout > 0 && opts.Timeout < tpsTimeout {
		tpsTimeout = opts.Timeout
	}

	rpOpts := seetong.RealPlayOptions{
		Host:        host,
		Port:        ctrlPort,
		TPSPort:     tpsPort,
		RTSPPort:    rtspPort,
		User:        opts.User,
		Password:    opts.Password,
		Timeout:     tpsTimeout,
		DialContext: opts.DialContext,
	}

	// 1. Primary path: Native TPS TCP 555.
	tpsCtx, tpsCancel := context.WithTimeout(ctx, tpsTimeout)
	sess, tpsErr := seetong.OpenRealPlay(tpsCtx, rpOpts, channel, stream)
	tpsCancel()
	if tpsErr == nil {
		return &seetongSource{
			inner:     sess,
			transport: SeetongTransportTPS,
		}, nil
	}

	// Abort immediately if the caller's context was cancelled/expired.
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	// 2. Automatic fallback: Pure-Go RTSP TCP 554 (/mpeg4 or /mpeg4cif) + CTRL 1032 ForceIFrame.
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

	rtspURL := seetong.BuildRTSPURL(host, rtspPort, opts.User, opts.Password, stream)
	rtspSrc, rtspErr := NewRTSPSource(ctx, rtspURL, rtspOpts)
	if rtspErr != nil {
		return nil, fmt.Errorf("livehub: seetong %s: tps:%d failed (%v); rtsp:%d fallback failed: %w",
			host, tpsPort, tpsErr, rtspPort, rtspErr)
	}

	forceCtx, forceCancel := context.WithCancel(context.Background())
	return &seetongSource{
		inner:        rtspSrc,
		transport:    SeetongTransportRTSP,
		useCtrlForce: true,
		forceOpts:    rpOpts,
		channel:      channel,
		stream:       stream,
		forceCtx:     forceCtx,
		forceCancel:  forceCancel,
	}, nil
}

// Transport identifies the active streaming transport ("seetong-tps-555" or "seetong-rtsp").
func (s *seetongSource) Transport() string {
	if s == nil {
		return ""
	}
	return s.transport
}

func (s *seetongSource) ReadFrame(ctx context.Context) (dahua.MediaFrame, error) {
	return s.inner.ReadFrame(ctx)
}

func (s *seetongSource) MakeKeyFrame() error {
	if s.closed.Load() {
		return seetong.ErrSessionClosed
	}
	if !s.useCtrlForce {
		return s.inner.MakeKeyFrame()
	}
	s.forceMu.Lock()
	defer s.forceMu.Unlock()
	if s.closed.Load() {
		return seetong.ErrSessionClosed
	}
	return seetong.ForceIFrame(s.forceCtx, s.forceOpts, s.channel, s.stream)
}

func (s *seetongSource) Close() error {
	var firstErr error
	s.closeOnce.Do(func() {
		s.closed.Store(true)
		if s.forceCancel != nil {
			s.forceCancel()
		}
		if s.inner != nil {
			firstErr = s.inner.Close()
		}
	})
	return firstErr
}
