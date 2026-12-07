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
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/uniview"
)

const (
	// UniviewTransportRTSPLAPI identifies TCP-interleaved RTSP enhanced with
	// LAPI V1.0 ForceIFrame keyframe triggering.
	UniviewTransportRTSPLAPI = "uniview-rtsp+lapi"

	defaultUniviewProbeTimeout      = 2500 * time.Millisecond
	defaultUniviewAsyncForceTimeout = 1500 * time.Millisecond
	defaultUniviewForceTimeout      = 2 * time.Second
)

// Compile-time check that *univiewSource satisfies StreamSource.
var _ StreamSource = (*univiewSource)(nil)

// UniviewSourceOptions configures NewUniviewSource for Uniview / Uniarch
// realtime live streaming over TCP-interleaved RTSP + LAPI V1.0 ForceIFrame.
type UniviewSourceOptions struct {
	Host           string
	Port           int  // HTTP/HTTPS LAPI port (default 80, or 443 when UseHTTPS=true)
	UseHTTPS       bool // use HTTPS for LAPI control requests
	RTSPPort       int  // RTSP port (default 554)
	User           string
	Password       string
	Channel        int  // 0-based channel index (matching StreamKey.Channel)
	Stream         int  // 0=Main, 1=Sub, 2=Third
	IsNVR          bool // hint that target is an NVR (1-based channels)
	Timeout        time.Duration
	DialContext    func(ctx context.Context, network, addr string) (net.Conn, error)
	RTSPClientOpts RTSPOptions
}

type univiewSource struct {
	inner   *RTSPSource
	cli     *uniview.Client
	channel int
	stream  int

	baseCtx    context.Context
	baseCancel context.CancelFunc
	asyncWG    sync.WaitGroup

	forceMu                sync.Mutex
	forceIFrameUnsupported atomic.Bool
	closed                 atomic.Bool
	closeOnce              sync.Once
}

// NewUniviewSource resolves the live RTSP URL for a Uniview/Uniarch camera or
// NVR (fast bounded LAPI LiveStream probe with BuildRTSPLiveURL fallback), opens
// a pure-Go TCP-interleaved RTSP source, triggers a best-effort async LAPI
// ForceIFrame for an instant keyframe, and wires MakeKeyFrame() to LAPI
// ForceIFrame with unsupported caching.
func NewUniviewSource(ctx context.Context, opts UniviewSourceOptions) (StreamSource, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	host := strings.TrimSpace(opts.Host)
	if host == "" {
		return nil, fmt.Errorf("livehub: uniview: empty host: %w", uniview.ErrInvalidParam)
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
	isNVR := opts.IsNVR || channel > 0

	cli, err := uniview.NewRealPlayClient(uniview.RealPlayOptions{
		Host:        host,
		Port:        opts.Port,
		UseHTTPS:    opts.UseHTTPS,
		RTSPPort:    opts.RTSPPort,
		User:        opts.User,
		Password:    opts.Password,
		IsNVR:       isNVR,
		Timeout:     opts.Timeout,
		DialContext: opts.DialContext,
	})
	if err != nil {
		return nil, fmt.Errorf("livehub: uniview %s: %w", host, err)
	}

	probeTimeout := defaultUniviewProbeTimeout
	if opts.Timeout > 0 && opts.Timeout < probeTimeout {
		probeTimeout = opts.Timeout
	}
	probeCtx, probeCancel := context.WithTimeout(ctx, probeTimeout)
	rtspURL, probeErr := cli.GetLiveStreamURL(probeCtx, channel, stream)
	probeCancel()
	if err := ctx.Err(); err != nil {
		_ = cli.Close()
		return nil, err
	}

	fallbackURL := uniview.BuildRTSPLiveURL(host, cli.RTSPPort(), opts.User, opts.Password, cli.IsNVR() || isNVR, channel+1, stream)
	if probeErr != nil || strings.TrimSpace(rtspURL) == "" {
		rtspURL = fallbackURL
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
	if rtspErr != nil && rtspURL != fallbackURL && ctx.Err() == nil {
		if fbSrc, fbErr := NewRTSPSource(ctx, fallbackURL, rtspOpts); fbErr == nil {
			rtspSrc = fbSrc
			rtspErr = nil
		}
	}
	if rtspErr != nil {
		_ = cli.Close()
		return nil, fmt.Errorf("livehub: uniview %s: rtsp failed: %w", host, rtspErr)
	}

	baseCtx, baseCancel := context.WithCancel(context.Background())
	s := &univiewSource{
		inner:      rtspSrc,
		cli:        cli,
		channel:    channel,
		stream:     stream,
		baseCtx:    baseCtx,
		baseCancel: baseCancel,
	}

	// Trigger a best-effort async ForceIFrame right after RTSP open for instant IDR.
	s.asyncWG.Add(1)
	go func() {
		defer s.asyncWG.Done()
		fctx, cancel := context.WithTimeout(s.baseCtx, defaultUniviewAsyncForceTimeout)
		defer cancel()
		_ = s.callForceIFrame(fctx)
	}()

	return s, nil
}

// Transport identifies the active streaming transport ("uniview-rtsp+lapi").
func (s *univiewSource) Transport() string {
	if s == nil {
		return ""
	}
	return UniviewTransportRTSPLAPI
}

func (s *univiewSource) ReadFrame(ctx context.Context) (dahua.MediaFrame, error) {
	return s.inner.ReadFrame(ctx)
}

func (s *univiewSource) callForceIFrame(ctx context.Context) error {
	if s == nil || s.closed.Load() || s.forceIFrameUnsupported.Load() || s.cli == nil {
		return nil
	}
	s.forceMu.Lock()
	defer s.forceMu.Unlock()
	if s.closed.Load() || s.forceIFrameUnsupported.Load() {
		return nil
	}
	if err := s.cli.ForceIFrame(ctx, s.channel, s.stream); err != nil {
		if errors.Is(err, uniview.ErrUnsupported) {
			s.forceIFrameUnsupported.Store(true)
		}
		// Best-effort keyframe hint: never surface transient/unsupported LAPI errors as fatal.
		return nil
	}
	return nil
}

func (s *univiewSource) MakeKeyFrame() error {
	if s == nil || s.closed.Load() || s.forceIFrameUnsupported.Load() {
		return nil
	}
	fctx, cancel := context.WithTimeout(s.baseCtx, defaultUniviewForceTimeout)
	defer cancel()
	return s.callForceIFrame(fctx)
}

func (s *univiewSource) Close() error {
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
		s.asyncWG.Wait()
		if s.cli != nil {
			_ = s.cli.Close()
		}
	})
	return firstErr
}
