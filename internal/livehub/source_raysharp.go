package livehub

import (
	"context"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/raysharp"
)

const (
	// RaysharpTransportFMP4 identifies native Raysharp HTTP chunked fMP4 (/live.mp4) streaming.
	RaysharpTransportFMP4 = "raysharp-fmp4"
	// RaysharpTransportRTSP identifies automatic RTSP TCP fallback streaming.
	RaysharpTransportRTSP = "raysharp-rtsp"

	defaultRaysharpFMP4Timeout = 5 * time.Second
)

// Compile-time check that *raysharpSource satisfies StreamSource.
var _ StreamSource = (*raysharpSource)(nil)

// RaysharpSourceOptions configures NewRaysharpSource for native Raysharp HTTP
// chunked low-latency fMP4 (/live.mp4) live streaming with automatic RTSP
// TCP-interleaved fallback.
type RaysharpSourceOptions struct {
	Host           string
	Port           int  // HTTP/HTTPS web API port (default 80, or 443 when UseHTTPS=true)
	UseHTTPS       bool // use HTTPS for /API/Web/Login and /live.mp4
	RTSPPort       int  // TCP RTSP fallback port (default 554)
	User           string
	Password       string
	Channel        int // 0-based channel (0=CH1, 2=CH3)
	Stream         int // 0=Main HD, 1=Sub SD, 2=Mobile
	IsNVR          bool
	Timeout        time.Duration
	DialContext    func(ctx context.Context, network, addr string) (net.Conn, error)
	RTSPClientOpts RTSPOptions
}

type raysharpSource struct {
	inner     StreamSource
	transport string
	closeOnce sync.Once
}

// NewRaysharpSource opens a live Raysharp StreamSource:
//  1. Tries native HTTP chunked fMP4 (/live.mp4 via raysharp.OpenRealPlay)
//     first with a bounded handshake timeout (capped at 5s) so unreachable or
//     legacy firmware fails over quickly. Channel is passed 0-based.
//  2. If native /live.mp4 fails and ctx is still active, automatically falls
//     back to pure-Go TCP-interleaved RTSP (raysharp.BuildRTSPLiveURL with
//     1-based channel -> NewRTSPSource).
func NewRaysharpSource(ctx context.Context, opts RaysharpSourceOptions) (StreamSource, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	host := strings.TrimSpace(opts.Host)
	if host == "" {
		return nil, fmt.Errorf("livehub: raysharp: empty host: %w", raysharp.ErrInvalidParam)
	}

	httpPort := opts.Port
	if httpPort <= 0 {
		if opts.UseHTTPS {
			httpPort = raysharp.DefaultHTTPSPort
		} else {
			httpPort = raysharp.DefaultHTTPPort
		}
	}
	rtspPort := opts.RTSPPort
	if rtspPort <= 0 {
		rtspPort = raysharp.DefaultRTSPPort
	}
	channel := opts.Channel
	if channel < 0 {
		channel = 0
	}
	stream := opts.Stream
	if stream < 0 {
		stream = 0
	}
	if stream > 2 {
		stream = 2
	}

	fmp4Timeout := defaultRaysharpFMP4Timeout
	if opts.Timeout > 0 && opts.Timeout < fmp4Timeout {
		fmp4Timeout = opts.Timeout
	}

	rpOpts := raysharp.RealPlayOptions{
		Host:        host,
		Port:        httpPort,
		UseHTTPS:    opts.UseHTTPS,
		User:        opts.User,
		Password:    opts.Password,
		Timeout:     fmp4Timeout,
		DialContext: opts.DialContext,
		IsNVR:       opts.IsNVR,
		RTSPPort:    rtspPort,
	}

	// 1. Primary path: Native HTTP chunked fMP4 (/live.mp4, 0-based channel).
	fmp4Ctx, fmp4Cancel := context.WithTimeout(ctx, fmp4Timeout)
	sess, fmp4Err := raysharp.OpenRealPlay(fmp4Ctx, rpOpts, channel, stream)
	fmp4Cancel()
	if fmp4Err == nil {
		return &raysharpSource{
			inner:     sess,
			transport: RaysharpTransportFMP4,
		}, nil
	}

	// Abort immediately if the caller's context was cancelled/expired.
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	// 2. Automatic fallback: Pure-Go TCP-interleaved RTSP (1-based channel).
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

	rtspURL := raysharp.BuildRTSPLiveURL(host, rtspPort, opts.User, opts.Password, opts.IsNVR, channel+1, stream)
	rtspSrc, rtspErr := NewRTSPSource(ctx, rtspURL, rtspOpts)
	if rtspErr != nil {
		return nil, fmt.Errorf("livehub: raysharp %s: fmp4:%d failed (%v); rtsp:%d fallback failed: %w",
			host, httpPort, fmp4Err, rtspPort, rtspErr)
	}

	return &raysharpSource{
		inner:     rtspSrc,
		transport: RaysharpTransportRTSP,
	}, nil
}

// Transport identifies the active streaming transport ("raysharp-fmp4" or "raysharp-rtsp").
func (s *raysharpSource) Transport() string {
	if s == nil {
		return ""
	}
	return s.transport
}

func (s *raysharpSource) ReadFrame(ctx context.Context) (dahua.MediaFrame, error) {
	return s.inner.ReadFrame(ctx)
}

func (s *raysharpSource) MakeKeyFrame() error {
	return s.inner.MakeKeyFrame()
}

func (s *raysharpSource) Close() error {
	var firstErr error
	s.closeOnce.Do(func() {
		if s.inner != nil {
			firstErr = s.inner.Close()
		}
	})
	return firstErr
}
