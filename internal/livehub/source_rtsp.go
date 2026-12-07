package livehub

import (
	"bufio"
	"bytes"
	"context"
	"crypto/md5"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/proxy"
)

const (
	defaultRTSPPort             = 554
	defaultRTSPDialTimeout      = 8 * time.Second
	defaultRTSPHandshakeTimeout = 10 * time.Second
	defaultRTSPReadTimeout      = 15 * time.Second
	defaultRTSPTeardownTimeout  = 1500 * time.Millisecond
	defaultRTSPKeepaliveMin     = 10 * time.Second
	defaultRTSPSessionTimeout   = 60
	defaultRTSPUserAgent        = "kspcam/1.0"
	maxRTSPHeaders              = 64
	maxRTSPLineBytes            = 8192
	maxRTSPBodyBytes            = 256 << 10
	maxRTSPInterleavedSkip      = 64
)

// RTSPOptions configures timeouts and keepalive cadence for NewRTSPSource.
// Zero values receive safe production defaults.
type RTSPOptions struct {
	DialTimeout       time.Duration
	HandshakeTimeout  time.Duration
	ReadTimeout       time.Duration
	TeardownTimeout   time.Duration
	KeepaliveMin      time.Duration
	KeepaliveInterval time.Duration // optional explicit override (primarily for tests)
	UserAgent         string
	Username          string                                                           // optional fallback when URL carries no userinfo
	Password          string                                                           // optional fallback when URL carries no userinfo
	DialContext       func(ctx context.Context, network, addr string) (net.Conn, error) // optional custom TCP dialer (e.g. outbound proxy)

	// Playback / VOD extensions (zero values preserve exact live-stream behavior):
	AudioAACOnly        bool      // when true, ONLY SETUP audio track if codec is AAC (never SETUP PCMU/PCMA)
	PlayScaleLadder     []float64 // ordered Scale candidates for PLAY (e.g. [16, 8, 4, 2, 1]); steps down on 453/455/501/400
	PlaySpeed           float64   // RFC 2326 §12.35 "Speed: X" delivery rate header (e.g. 4.0 for x-Accept-Dynamic-Rate: 1)
	PlayRateControlNo   bool      // send "Rate-Control: no" on PLAY (primary if PlayScaleLadder is empty, or fallback before 1.0)
	PlayNoPlainFallback bool      // when true, do not auto-fallback to plain 1.0 inside NewRTSPSource after accelerated PLAY rejection
}

// Compile-time checks that *RTSPSource satisfies StreamSource and TransportReporter.
var (
	_ StreamSource      = (*RTSPSource)(nil)
	_ TransportReporter = (*RTSPSource)(nil)
)

// RTSPSource is a zero-dependency pure-Go TCP-interleaved RTSP/1.0 StreamSource
// supporting H.264, H.265/HEVC, AAC-hbr, G.711A (PCMA), and G.711U (PCMU).
type RTSPSource struct {
	conn        net.Conn
	br          *bufio.Reader
	displayHost string // host:port only (never contains credentials or sensitive paths)
	playURI     string
	sessionID   string
	userAgent   string
	dialContext func(ctx context.Context, network, addr string) (net.Conn, error)

	readTimeout     time.Duration
	teardownTimeout time.Duration

	audioAACOnly      bool
	negotiatedScale   float64
	negotiatedSpeed   float64
	usedRateControlNo bool
	scaleRejected453  bool
	scaleRejectedPerm bool

	// Interleaved TCP channel assignments echoed by server SETUP responses.
	videoRTPCh  byte
	videoRTCPCh byte
	videoPT     uint8
	hasAudio    bool
	audioRTPCh  byte
	audioRTCPCh byte
	audioPT     uint8

	videoDepacket *rtpVideoDepacketizer
	audioDepacket *rtpAudioDepacketizer

	// Reader state (owned exclusively by ReadFrame caller).
	pktBuf  []byte
	pending []dahua.MediaFrame
	eofSeen bool

	// Synchronized control write state (shared by handshake, keepalive, and Close).
	writeMu sync.Mutex
	cseq    int
	auth    *rtspAuthState

	// Keepalive & shutdown lifecycle.
	stopCh    chan struct{}
	kaWG      sync.WaitGroup
	closed    atomic.Bool
	closeOnce sync.Once
}

// NewRTSPSource dials rawURL (rtsp://[user:pass@]host[:port]/path[?query]),
// negotiates DESCRIBE (with RFC 2617 Digest or Basic auth fallback), SETUP
// (TCP-interleaved RTP/AVP/TCP for video + optional audio), and PLAY, then
// starts a periodic session keepalive goroutine.
func NewRTSPSource(ctx context.Context, rawURL string, opts RTSPOptions) (*RTSPSource, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	parsed, err := parseRTSPTarget(rawURL, opts.Username, opts.Password)
	if err != nil {
		return nil, err
	}

	dialTimeout := opts.DialTimeout
	if dialTimeout <= 0 {
		dialTimeout = defaultRTSPDialTimeout
	}
	handshakeTimeout := opts.HandshakeTimeout
	if handshakeTimeout <= 0 {
		handshakeTimeout = defaultRTSPHandshakeTimeout
	}
	readTimeout := opts.ReadTimeout
	if readTimeout <= 0 {
		readTimeout = defaultRTSPReadTimeout
	}
	teardownTimeout := opts.TeardownTimeout
	if teardownTimeout <= 0 {
		teardownTimeout = defaultRTSPTeardownTimeout
	}
	keepaliveMin := opts.KeepaliveMin
	if keepaliveMin <= 0 {
		keepaliveMin = defaultRTSPKeepaliveMin
	}
	userAgent := strings.TrimSpace(opts.UserAgent)
	if userAgent == "" {
		userAgent = defaultRTSPUserAgent
	}

	dialFn := opts.DialContext
	if dialFn == nil {
		dialFn = proxy.DialContextWithTimeoutFunc(dialTimeout)
	}

	plans := buildRTSPPlayPlans(opts.PlayScaleLadder, opts.PlaySpeed, opts.PlayRateControlNo, opts.PlayNoPlainFallback)
	hsDeadline := time.Now().Add(handshakeTimeout)

	var (
		s                 *RTSPSource
		sessionTimeoutSec int
		lastErr           error
		saw453            bool
		sawPerm           bool
	)

	for planIdx := 0; planIdx < len(plans); {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if time.Now().After(hsDeadline) {
			if lastErr != nil {
				return nil, lastErr
			}
			return nil, context.DeadlineExceeded
		}

		dialCtx, dialCancel := context.WithTimeout(ctx, dialTimeout)
		conn, err := dialFn(dialCtx, "tcp", parsed.hostPort)
		dialCancel()
		if err != nil {
			return nil, fmt.Errorf("rtsp %s: dial failed: %w", parsed.hostPort, err)
		}
		if tc, ok := conn.(*net.TCPConn); ok {
			_ = tc.SetNoDelay(true)
		}

		cand := &RTSPSource{
			conn:            conn,
			br:              bufio.NewReaderSize(conn, 64*1024),
			displayHost:     parsed.hostPort,
			userAgent:       userAgent,
			dialContext:     dialFn,
			readTimeout:     readTimeout,
			teardownTimeout: teardownTimeout,
			audioAACOnly:    opts.AudioAACOnly,
			negotiatedScale: 1.0,
			negotiatedSpeed: 1.0,
			pktBuf:          make([]byte, 65536),
			auth: &rtspAuthState{
				user: parsed.user,
				pass: parsed.pass,
			},
			stopCh: make(chan struct{}),
		}

		// Bound the entire DESCRIBE -> SETUP -> PLAY handshake; bindRTSPContextCancel
		// guarantees the cancel callback has fully finished before clearing deadlines.
		_ = conn.SetDeadline(hsDeadline)
		stopCancel := bindRTSPContextCancel(ctx, func() {
			cand.writeMu.Lock()
			c := cand.conn
			cand.writeMu.Unlock()
			if c != nil {
				_ = c.SetDeadline(time.Now())
			}
		})

		nextPlanIdx, stSec, hsErr := cand.handshake(ctx, parsed.baseURI, dialTimeout, hsDeadline, plans, planIdx)
		stopCancel()
		if cand.scaleRejected453 {
			saw453 = true
		}
		if cand.scaleRejectedPerm && !saw453 {
			sawPerm = true
		}
		if hsErr == nil {
			cand.scaleRejected453 = saw453
			cand.scaleRejectedPerm = sawPerm && !saw453
			s = cand
			sessionTimeoutSec = stSec
			break
		}

		cand.writeMu.Lock()
		c := cand.conn
		cand.writeMu.Unlock()
		if c != nil {
			_ = c.Close()
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		lastErr = hsErr
		if nextPlanIdx > planIdx && nextPlanIdx < len(plans) {
			// Server closed or invalidated the RTSP session after rejecting a
			// fast Scale/Rate-Control PLAY; re-dial cleanly at the next ladder step.
			planIdx = nextPlanIdx
			continue
		}
		return nil, hsErr
	}

	if s == nil {
		if lastErr != nil {
			return nil, lastErr
		}
		return nil, fmt.Errorf("rtsp %s: PLAY negotiation failed", parsed.hostPort)
	}

	// Clear handshake deadline before entering media streaming phase.
	_ = s.conn.SetDeadline(time.Time{})

	kaInterval := opts.KeepaliveInterval
	if kaInterval <= 0 {
		half := time.Duration(sessionTimeoutSec) * time.Second / 2
		if half > keepaliveMin {
			kaInterval = half
		} else {
			kaInterval = keepaliveMin
		}
	}

	s.kaWG.Add(1)
	go s.keepaliveLoop(kaInterval)
	return s, nil
}

// NegotiatedScale returns the Scale multiplier accepted by the RTSP server on PLAY (1.0 for normal speed).
func (s *RTSPSource) NegotiatedScale() float64 {
	if s == nil || s.negotiatedScale <= 0 {
		return 1.0
	}
	return s.negotiatedScale
}

// UsedRateControlNo reports whether PLAY succeeded using "Rate-Control: no".
func (s *RTSPSource) UsedRateControlNo() bool { return s != nil && s.usedRateControlNo }

// ScaleRejected453 reports whether a higher Scale was transiently rejected with 453 Not Enough Bandwidth.
func (s *RTSPSource) ScaleRejected453() bool { return s != nil && s.scaleRejected453 }

// NegotiatedSpeed returns the accepted RFC 2326 Speed delivery rate (1.0 when plain).
func (s *RTSPSource) NegotiatedSpeed() float64 {
	if s == nil || s.negotiatedSpeed <= 0 {
		return 1.0
	}
	return s.negotiatedSpeed
}

// ScaleRejectedPermanent reports whether a higher Scale/Speed was rejected with 455/501/400/451/457.
func (s *RTSPSource) ScaleRejectedPermanent() bool { return s != nil && s.scaleRejectedPerm }

// HasAudio reports whether an audio RTP track was negotiated in SETUP.
func (s *RTSPSource) HasAudio() bool { return s != nil && s.hasAudio }

type rtspPlayPlan struct {
	scale         float64
	speed         float64
	rateControlNo bool
}

func buildRTSPPlayPlans(ladder []float64, speed float64, rateControlNo, noPlainFallback bool) []rtspPlayPlan {
	if len(ladder) == 0 {
		var plans []rtspPlayPlan
		if speed > 1.01 {
			plans = append(plans, rtspPlayPlan{speed: speed})
		}
		if rateControlNo {
			plans = append(plans, rtspPlayPlan{rateControlNo: true})
		}
		if len(plans) == 0 || !noPlainFallback {
			plans = append(plans, rtspPlayPlan{})
		}
		return plans
	}
	plans := make([]rtspPlayPlan, 0, len(ladder)+3)
	addedSpeed := false
	addedRC := false
	addedPlain := false
	for _, sc := range ladder {
		if sc > 1.01 {
			plans = append(plans, rtspPlayPlan{scale: sc})
		} else {
			if speed > 1.01 && !addedSpeed {
				plans = append(plans, rtspPlayPlan{speed: speed})
				addedSpeed = true
			}
			if rateControlNo && !addedRC {
				plans = append(plans, rtspPlayPlan{rateControlNo: true})
				addedRC = true
			}
			if !noPlainFallback && !addedPlain {
				plans = append(plans, rtspPlayPlan{})
				addedPlain = true
			}
		}
	}
	if speed > 1.01 && !addedSpeed {
		plans = append(plans, rtspPlayPlan{speed: speed})
	}
	if rateControlNo && !addedRC {
		plans = append(plans, rtspPlayPlan{rateControlNo: true})
	}
	if len(plans) == 0 || (!noPlainFallback && !addedPlain) {
		plans = append(plans, rtspPlayPlan{})
	}
	return plans
}

type rtspTarget struct {
	hostPort string
	baseURI  string // credential-free rtsp://host:port/path?query
	user     string
	pass     string
}

func parseRTSPTarget(rawURL, fallbackUser, fallbackPass string) (rtspTarget, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return rtspTarget{}, errors.New("rtsp: invalid stream URL")
	}
	if !strings.EqualFold(u.Scheme, "rtsp") {
		return rtspTarget{}, fmt.Errorf("rtsp: unsupported scheme %q", u.Scheme)
	}
	host := strings.TrimSpace(u.Hostname())
	if host == "" {
		return rtspTarget{}, errors.New("rtsp: missing host")
	}
	port := u.Port()
	if port == "" {
		port = strconv.Itoa(defaultRTSPPort)
	}
	hostPort := net.JoinHostPort(host, port)

	user, pass := fallbackUser, fallbackPass
	if u.User != nil {
		user = u.User.Username()
		if p, ok := u.User.Password(); ok {
			pass = p
		} else {
			pass = ""
		}
	}

	reqURI := u.RequestURI()
	if reqURI == "" {
		reqURI = "/"
	}
	baseURI := "rtsp://" + hostPort + reqURI

	return rtspTarget{
		hostPort: hostPort,
		baseURI:  baseURI,
		user:     user,
		pass:     pass,
	}, nil
}

func (s *RTSPSource) handshake(ctx context.Context, baseURI string, dialTimeout time.Duration, hsDeadline time.Time, plans []rtspPlayPlan, startPlanIdx int) (nextPlanIdx int, sessionTimeoutSec int, err error) {
	// 1. DESCRIBE (with automatic 401 Digest/Basic auth challenge retry).
	descResp, err := s.doHandshakeRequest(ctx, "DESCRIBE", baseURI, map[string]string{
		"Accept": "application/sdp",
	}, dialTimeout, hsDeadline)
	if err != nil {
		return startPlanIdx, 0, fmt.Errorf("rtsp %s: DESCRIBE failed: %w", s.displayHost, err)
	}
	if descResp.StatusCode != 200 {
		return startPlanIdx, 0, fmt.Errorf("rtsp %s: DESCRIBE status %d %s", s.displayHost, descResp.StatusCode, descResp.StatusText)
	}

	contentBase := descResp.firstHeader("content-base")
	if contentBase == "" {
		contentBase = descResp.firstHeader("content-location")
	}
	if contentBase == "" {
		contentBase = baseURI
	} else {
		contentBase = stripURLUserInfo(contentBase)
	}

	sdpInfo := parseSDP(descResp.Body)
	if sdpInfo.Video == nil {
		return startPlanIdx, 0, fmt.Errorf("rtsp %s: no supported H.264/H.265 video track in SDP", s.displayHost)
	}

	playURI := resolveRTSPControlURI(contentBase, sdpInfo.Control)
	videoURI := resolveRTSPControlURI(contentBase, sdpInfo.Video.Control)

	// 2. SETUP video track over TCP-interleaved RTP/AVP/TCP.
	vSetupResp, err := s.doHandshakeRequest(ctx, "SETUP", videoURI, map[string]string{
		"Transport": "RTP/AVP/TCP;unicast;interleaved=0-1",
	}, dialTimeout, hsDeadline)
	if err != nil {
		return startPlanIdx, 0, fmt.Errorf("rtsp %s: video SETUP failed: %w", s.displayHost, err)
	}
	if vSetupResp.StatusCode != 200 {
		return startPlanIdx, 0, fmt.Errorf("rtsp %s: video SETUP status %d %s", s.displayHost, vSetupResp.StatusCode, vSetupResp.StatusText)
	}

	sessID, sessTimeout := parseSessionHeader(vSetupResp.firstHeader("session"))
	s.sessionID = sessID
	s.videoRTPCh, s.videoRTCPCh = parseInterleavedChannels(vSetupResp.firstHeader("transport"), 0, 1)
	s.videoPT = sdpInfo.Video.PayloadType
	s.videoDepacket = newRTPVideoDepacketizer(
		sdpInfo.Video.Codec,
		sdpInfo.Video.ClockRate,
		sdpInfo.Video.FPS,
		sdpInfo.Video.VPS,
		sdpInfo.Video.SPS,
		sdpInfo.Video.PPS,
	)

	// 3. Optional audio SETUP (failure is gracefully ignored so video-only works).
	// When AudioAACOnly is set (VOD playback), ONLY SETUP AAC audio (mpeg4-generic);
	// NEVER SETUP PCMU/PCMA audio tracks which Hikvision NVRs advertise even on
	// silent channels and which cannot be muxed into MP4/CMAF.
	if sdpInfo.Audio != nil && (!s.audioAACOnly || sdpInfo.Audio.Codec == dahua.CodecAAC) {
		audioURI := resolveRTSPControlURI(contentBase, sdpInfo.Audio.Control)
		if audioURI != "" && audioURI != videoURI {
			aHeaders := map[string]string{
				"Transport": "RTP/AVP/TCP;unicast;interleaved=2-3",
			}
			if s.sessionID != "" {
				aHeaders["Session"] = s.sessionID
			}
			aSetupResp, aErr := s.doHandshakeRequest(ctx, "SETUP", audioURI, aHeaders, dialTimeout, hsDeadline)
			if aErr == nil && aSetupResp.StatusCode == 200 {
				if aSess, aTimeout := parseSessionHeader(aSetupResp.firstHeader("session")); aSess != "" {
					if s.sessionID == "" {
						s.sessionID = aSess
					}
					if aTimeout > 0 && aTimeout < sessTimeout {
						sessTimeout = aTimeout
					}
				}
				aRTP, aRTCP := parseInterleavedChannels(aSetupResp.firstHeader("transport"), 2, 3)
				if aRTP != s.videoRTPCh {
					s.hasAudio = true
					s.audioRTPCh = aRTP
					s.audioRTCPCh = aRTCP
					s.audioPT = sdpInfo.Audio.PayloadType
					s.audioDepacket = newRTPAudioDepacketizer(
						sdpInfo.Audio.Codec,
						sdpInfo.Audio.ClockRate,
						sdpInfo.Audio.SampleRate,
						sdpInfo.Audio.Channels,
						sdpInfo.Audio.AACSizeLen,
						sdpInfo.Audio.AACIndexLen,
						sdpInfo.Audio.AACIndexDeltaLen,
					)
				}
			}
		}
	}

	// 4. PLAY aggregate presentation URI with adaptive Scale / Rate-Control negotiation.
	for i := startPlanIdx; i < len(plans); i++ {
		plan := plans[i]
		playHeaders := map[string]string{
			"Range": "npt=0.000-",
		}
		if s.sessionID != "" {
			playHeaders["Session"] = s.sessionID
		}
		if plan.scale > 1.01 {
			playHeaders["Scale"] = fmt.Sprintf("%.1f", plan.scale)
		}
		if plan.speed > 1.01 {
			playHeaders["Speed"] = fmt.Sprintf("%.1f", plan.speed)
		}
		if plan.rateControlNo {
			playHeaders["Rate-Control"] = "no"
		}

		playResp, playErr := s.doHandshakeRequest(ctx, "PLAY", playURI, playHeaders, dialTimeout, hsDeadline)
		if playErr != nil {
			if i > startPlanIdx && i < len(plans) {
				// Connection dropped after a previous Scale rejection -> ask caller to re-dial at plan i.
				return i, 0, fmt.Errorf("rtsp %s: PLAY failed: %w", s.displayHost, playErr)
			}
			return startPlanIdx, 0, fmt.Errorf("rtsp %s: PLAY failed: %w", s.displayHost, playErr)
		}
		if playResp.StatusCode == 200 {
			s.playURI = playURI
			if plan.scale > 1.01 {
				s.negotiatedScale = plan.scale
			} else {
				s.negotiatedScale = 1.0
			}
			if plan.speed > 1.01 {
				s.negotiatedSpeed = plan.speed
			} else {
				s.negotiatedSpeed = 1.0
			}
			s.usedRateControlNo = plan.rateControlNo
			if sessTimeout <= 0 {
				sessTimeout = defaultRTSPSessionTimeout
			}
			return i, sessTimeout, nil
		}

		// Step down automatically on bandwidth cap or unsupported fast-play status codes.
		// Hikvision NVRs invalidate the RTSP session state upon rejecting PLAY (e.g.
		// 453 Not Enough Bandwidth causes any subsequent PLAY on the same socket to
		// cascade into 455 Method Not Valid In This State). Always return i+1 so the
		// outer loop closes the invalidated socket and re-dials cleanly at the next
		// ladder step (~25ms on LAN).
		canStepDown := i+1 < len(plans) && (plan.scale > 1.01 || plan.speed > 1.01 || plan.rateControlNo)
		switch playResp.StatusCode {
		case 453:
			if canStepDown {
				s.scaleRejected453 = true
				return i + 1, 0, fmt.Errorf("rtsp %s: PLAY status %d %s", s.displayHost, playResp.StatusCode, playResp.StatusText)
			}
		case 455, 501, 400, 451, 457:
			if canStepDown {
				s.scaleRejectedPerm = true
				return i + 1, 0, fmt.Errorf("rtsp %s: PLAY status %d %s", s.displayHost, playResp.StatusCode, playResp.StatusText)
			}
		case 454:
			if canStepDown {
				return i + 1, 0, fmt.Errorf("rtsp %s: PLAY status %d %s", s.displayHost, playResp.StatusCode, playResp.StatusText)
			}
		}
		return startPlanIdx, 0, fmt.Errorf("rtsp %s: PLAY status %d %s", s.displayHost, playResp.StatusCode, playResp.StatusText)
	}
	return startPlanIdx, 0, fmt.Errorf("rtsp %s: PLAY exhausted all scale plans", s.displayHost)
}

func (s *RTSPSource) doHandshakeRequest(ctx context.Context, method, uri string, extra map[string]string, dialTimeout time.Duration, hsDeadline time.Time) (*rtspResponse, error) {
	for attempt := 0; attempt < 2; attempt++ {
		if err := s.writeRequest(method, uri, extra); err != nil {
			return nil, err
		}
		resp, err := readHandshakeResponse(s.br)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode != 401 || attempt > 0 {
			return resp, nil
		}
		// 401 Unauthorized: parse Digest/Basic WWW-Authenticate challenge and retry once.
		if !s.auth.updateFromHeaders(resp.Headers["www-authenticate"]) {
			return resp, nil
		}
		// Some cameras send Connection: close on 401; reconnect cleanly before retrying DESCRIBE.
		if method == "DESCRIBE" && strings.EqualFold(resp.firstHeader("connection"), "close") {
			s.writeMu.Lock()
			oldConn := s.conn
			s.writeMu.Unlock()
			if oldConn != nil {
				_ = oldConn.Close()
			}
			dialCtx, dialCancel := context.WithTimeout(ctx, dialTimeout)
			dialFn := s.dialContext
			if dialFn == nil {
				dialFn = proxy.DialContextWithTimeoutFunc(dialTimeout)
			}
			newConn, derr := dialFn(dialCtx, "tcp", s.displayHost)
			dialCancel()
			if derr != nil {
				return nil, derr
			}
			if tc, ok := newConn.(*net.TCPConn); ok {
				_ = tc.SetNoDelay(true)
			}
			_ = newConn.SetDeadline(hsDeadline)
			s.writeMu.Lock()
			s.conn = newConn
			s.writeMu.Unlock()
			s.br = bufio.NewReaderSize(newConn, 64*1024)
		}
	}
	return nil, errors.New("authentication failed")
}

func (s *RTSPSource) writeRequest(method, uri string, extra map[string]string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return s.writeRequestLocked(method, uri, extra)
}

func (s *RTSPSource) writeRequestLocked(method, uri string, extra map[string]string) error {
	s.cseq++
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s RTSP/1.0\r\n", method, uri)
	fmt.Fprintf(&b, "CSeq: %d\r\n", s.cseq)
	if s.userAgent != "" {
		fmt.Fprintf(&b, "User-Agent: %s\r\n", s.userAgent)
	}
	for k, v := range extra {
		fmt.Fprintf(&b, "%s: %s\r\n", k, v)
	}
	if hdr := s.auth.headerLocked(method, uri); hdr != "" {
		fmt.Fprintf(&b, "Authorization: %s\r\n", hdr)
	}
	b.WriteString("\r\n")
	_, err := io.WriteString(s.conn, b.String())
	return err
}

func (s *RTSPSource) keepaliveLoop(interval time.Duration) {
	defer s.kaWG.Done()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-s.stopCh:
			return
		case <-ticker.C:
			if s.closed.Load() {
				return
			}
			_ = s.sendKeepalive()
		}
	}
}

func (s *RTSPSource) sendKeepalive() error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if s.closed.Load() || s.conn == nil {
		return nil
	}
	extra := map[string]string{}
	if s.sessionID != "" {
		extra["Session"] = s.sessionID
	}
	_ = s.conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
	err := s.writeRequestLocked("OPTIONS", s.playURI, extra)
	_ = s.conn.SetWriteDeadline(time.Time{})
	return err
}

func (s *RTSPSource) sendTeardown() {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if s.conn == nil || s.playURI == "" {
		return
	}
	extra := map[string]string{}
	if s.sessionID != "" {
		extra["Session"] = s.sessionID
	}
	_ = s.conn.SetWriteDeadline(time.Now().Add(s.teardownTimeout))
	_ = s.writeRequestLocked("TEARDOWN", s.playURI, extra)
}

// ReadFrame reads TCP-interleaved RTP packets from the RTSP connection, safely
// skips RTCP packets and interleaved RTSP/1.0 text responses (such as keepalive
// OPTIONS 200 OK replies), and returns the next depacketized video or audio frame.
func (s *RTSPSource) ReadFrame(ctx context.Context) (dahua.MediaFrame, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if len(s.pending) > 0 {
		f := s.pending[0]
		s.pending = s.pending[1:]
		return f, nil
	}
	if s.eofSeen {
		return dahua.MediaFrame{}, io.EOF
	}
	if s.closed.Load() {
		return dahua.MediaFrame{}, io.EOF
	}
	if err := ctx.Err(); err != nil {
		return dahua.MediaFrame{}, err
	}

	stopCancel := bindRTSPContextCancel(ctx, func() {
		if s.conn != nil {
			_ = s.conn.SetReadDeadline(time.Now())
		}
	})
	defer stopCancel()

	for {
		if s.closed.Load() {
			return dahua.MediaFrame{}, io.EOF
		}
		if err := ctx.Err(); err != nil {
			return dahua.MediaFrame{}, err
		}

		_ = s.conn.SetReadDeadline(time.Now().Add(s.readTimeout))

		b, err := s.br.ReadByte()
		if err != nil {
			if s.closed.Load() {
				return dahua.MediaFrame{}, io.EOF
			}
			if ctx.Err() != nil {
				return dahua.MediaFrame{}, ctx.Err()
			}
			if errors.Is(err, io.EOF) {
				s.eofSeen = true
				if s.videoDepacket != nil {
					if f, ok := s.videoDepacket.Flush(); ok {
						return f, nil
					}
				}
				return dahua.MediaFrame{}, io.EOF
			}
			return dahua.MediaFrame{}, fmt.Errorf("rtsp %s: read failed: %w", s.displayHost, err)
		}

		if b == '$' {
			var hdr [3]byte
			if _, err := io.ReadFull(s.br, hdr[:]); err != nil {
				if s.closed.Load() {
					return dahua.MediaFrame{}, io.EOF
				}
				if ctx.Err() != nil {
					return dahua.MediaFrame{}, ctx.Err()
				}
				if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
					return dahua.MediaFrame{}, io.EOF
				}
				return dahua.MediaFrame{}, fmt.Errorf("rtsp %s: read interleaved header: %w", s.displayHost, err)
			}
			ch := hdr[0]
			length := int(binary.BigEndian.Uint16(hdr[1:3]))
			if length == 0 {
				continue
			}
			raw := s.pktBuf[:length]
			if _, err := io.ReadFull(s.br, raw); err != nil {
				if s.closed.Load() {
					return dahua.MediaFrame{}, io.EOF
				}
				if ctx.Err() != nil {
					return dahua.MediaFrame{}, ctx.Err()
				}
				if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
					return dahua.MediaFrame{}, io.EOF
				}
				return dahua.MediaFrame{}, fmt.Errorf("rtsp %s: read interleaved payload: %w", s.displayHost, err)
			}

			// Dispatch RTP packets by server-negotiated interleaved channel; skip RTCP.
			if ch == s.videoRTPCh {
				if len(raw) >= 2 && raw[1] >= 200 && raw[1] <= 204 {
					continue // RFC 5761 muxed RTCP on RTP channel
				}
				pkt, ok := parseRTPPacket(raw)
				if !ok || pkt.PayloadType != s.videoPT {
					continue
				}
				frames := s.videoDepacket.Feed(pkt)
				if len(frames) > 0 {
					s.pending = append(s.pending, frames[1:]...)
					return frames[0], nil
				}
			} else if s.hasAudio && ch == s.audioRTPCh {
				if len(raw) >= 2 && raw[1] >= 200 && raw[1] <= 204 {
					continue
				}
				pkt, ok := parseRTPPacket(raw)
				if !ok || pkt.PayloadType != s.audioPT {
					continue
				}
				frames := s.audioDepacket.Feed(pkt)
				if len(frames) > 0 {
					s.pending = append(s.pending, frames[1:]...)
					return frames[0], nil
				}
			}
			continue
		}

		// Ignore stray whitespace between interleaved frames.
		if b == '\r' || b == '\n' {
			continue
		}

		// Interleaved RTSP/1.0 text response (e.g. reply to periodic OPTIONS/GET_PARAMETER
		// keepalive) or unsolicited server->client RTSP request on the same TCP socket.
		if b == 'R' || b == 'O' || b == 'A' || b == 'G' || b == 'S' {
			_ = s.br.UnreadByte()
			if isInterleavedRTSPMessage(s.br) {
				if _, err := readRTSPResponse(s.br); err != nil {
					if s.closed.Load() {
						return dahua.MediaFrame{}, io.EOF
					}
					if ctx.Err() != nil {
						return dahua.MediaFrame{}, ctx.Err()
					}
					if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
						return dahua.MediaFrame{}, io.EOF
					}
					return dahua.MediaFrame{}, fmt.Errorf("rtsp %s: read interleaved RTSP response: %w", s.displayHost, err)
				}
				continue
			}
			// Not an RTSP text message; consume the peeked byte and keep resyncing to '$'.
			_, _ = s.br.ReadByte()
		}
	}
}

// Transport identifies the pure-Go TCP-interleaved RTSP streaming transport.
func (s *RTSPSource) Transport() string {
	if s == nil {
		return ""
	}
	return "rtsp"
}

// MakeKeyFrame is a harmless no-op for RTSP sources (RTSP/1.0 has no universal
// out-of-band IDR request command).
func (s *RTSPSource) MakeKeyFrame() error { return nil }

// Close idempotently stops the keepalive loop, sends a bounded TEARDOWN, and
// closes the underlying TCP socket with zero leaked goroutines or FDs.
func (s *RTSPSource) Close() error {
	if s == nil {
		return nil
	}
	var closeErr error
	s.closeOnce.Do(func() {
		s.closed.Store(true)
		close(s.stopCh)
		if s.conn != nil {
			// Interrupt both any blocked ReadFrame and any stalled keepalive write
			// immediately before joining kaWG; sendTeardown sets its own write deadline.
			_ = s.conn.SetDeadline(time.Now())
		}
		s.kaWG.Wait()
		if s.conn != nil {
			s.sendTeardown()
			closeErr = s.conn.Close()
		}
	})
	return closeErr
}

// --- RTSP message parser ---

type rtspResponse struct {
	StatusCode int
	StatusText string
	Headers    map[string][]string
	Body       []byte
}

func (r *rtspResponse) firstHeader(key string) string {
	vals := r.Headers[strings.ToLower(key)]
	if len(vals) == 0 {
		return ""
	}
	return vals[0]
}

func isInterleavedRTSPMessage(br *bufio.Reader) bool {
	p1, err := br.Peek(1)
	if err != nil || len(p1) == 0 {
		return false
	}
	switch p1[0] {
	case 'R':
		p5, _ := br.Peek(5)
		if len(p5) == 5 && bytes.Equal(p5, []byte("RTSP/")) {
			return true
		}
		if len(p5) == 5 && bytes.Equal(p5, []byte("REDIR")) {
			p9, _ := br.Peek(9)
			return len(p9) == 9 && bytes.Equal(p9, []byte("REDIRECT "))
		}
	case 'O':
		p, _ := br.Peek(8)
		return len(p) == 8 && bytes.Equal(p, []byte("OPTIONS "))
	case 'A':
		p, _ := br.Peek(9)
		return len(p) == 9 && bytes.Equal(p, []byte("ANNOUNCE "))
	case 'G':
		p, _ := br.Peek(14)
		return len(p) == 14 && bytes.Equal(p, []byte("GET_PARAMETER "))
	case 'S':
		p, _ := br.Peek(14)
		return len(p) == 14 && bytes.Equal(p, []byte("SET_PARAMETER "))
	}
	return false
}

// readHandshakeResponse skips any early interleaved '$' binary frames (such as
// RTCP packets emitted right after track 1 SETUP) and reads the RTSP response.
func readHandshakeResponse(br *bufio.Reader) (*rtspResponse, error) {
	for skipped := 0; skipped < maxRTSPInterleavedSkip; skipped++ {
		b, err := br.ReadByte()
		if err != nil {
			return nil, err
		}
		if b == '\r' || b == '\n' {
			continue
		}
		if b == '$' {
			var hdr [3]byte
			if _, err := io.ReadFull(br, hdr[:]); err != nil {
				return nil, err
			}
			n := int64(binary.BigEndian.Uint16(hdr[1:3]))
			if _, err := io.CopyN(io.Discard, br, n); err != nil {
				return nil, err
			}
			continue
		}
		_ = br.UnreadByte()
		return readRTSPResponse(br)
	}
	return nil, errors.New("too many interleaved packets while awaiting RTSP response")
}

func readRTSPResponse(br *bufio.Reader) (*rtspResponse, error) {
	firstLine, err := readBoundedLine(br, maxRTSPLineBytes)
	if err != nil {
		return nil, err
	}
	resp := &rtspResponse{
		Headers: make(map[string][]string),
	}
	if strings.HasPrefix(firstLine, "RTSP/") {
		parts := strings.SplitN(firstLine, " ", 3)
		if len(parts) < 2 {
			return nil, fmt.Errorf("malformed RTSP status line")
		}
		code, err := strconv.Atoi(parts[1])
		if err != nil {
			return nil, fmt.Errorf("invalid RTSP status code")
		}
		resp.StatusCode = code
		if len(parts) == 3 {
			resp.StatusText = parts[2]
		}
	}

	contentLen := 0
	for i := 0; i < maxRTSPHeaders; i++ {
		line, err := readBoundedLine(br, maxRTSPLineBytes)
		if err != nil {
			return nil, err
		}
		if line == "" {
			break
		}
		colon := strings.IndexByte(line, ':')
		if colon <= 0 {
			continue
		}
		k := strings.ToLower(strings.TrimSpace(line[:colon]))
		v := strings.TrimSpace(line[colon+1:])
		resp.Headers[k] = append(resp.Headers[k], v)
		if k == "content-length" {
			if n, err := strconv.Atoi(v); err == nil && n >= 0 {
				contentLen = n
			}
		}
	}

	if contentLen > maxRTSPBodyBytes {
		return nil, fmt.Errorf("RTSP body too large (%d bytes)", contentLen)
	}
	if contentLen > 0 {
		body := make([]byte, contentLen)
		if _, err := io.ReadFull(br, body); err != nil {
			return nil, err
		}
		resp.Body = body
	}
	return resp, nil
}

func readBoundedLine(br *bufio.Reader, maxLen int) (string, error) {
	var buf []byte
	for {
		frag, isPrefix, err := br.ReadLine()
		if err != nil {
			return "", err
		}
		if len(buf)+len(frag) > maxLen {
			return "", errors.New("RTSP header line too long")
		}
		buf = append(buf, frag...)
		if !isPrefix {
			return string(buf), nil
		}
	}
}

// --- RFC 2617 HTTP Digest & Basic Auth ---

type rtspAuthMode uint8

const (
	rtspAuthNone rtspAuthMode = iota
	rtspAuthDigest
	rtspAuthBasic
)

type rtspAuthState struct {
	user      string
	pass      string
	mode      rtspAuthMode
	realm     string
	nonce     string
	qop       string
	opaque    string
	algorithm string
	nc        uint32
}

func (a *rtspAuthState) updateFromHeaders(headers []string) bool {
	if len(headers) == 0 {
		return false
	}
	var hasBasic bool
	for _, h := range headers {
		trimmed := strings.TrimSpace(h)
		if len(trimmed) >= 7 && strings.EqualFold(trimmed[:7], "digest ") {
			params := parseDigestChallengeParams(trimmed[7:])
			if params["realm"] != "" && params["nonce"] != "" {
				a.mode = rtspAuthDigest
				a.realm = params["realm"]
				a.nonce = params["nonce"]
				a.qop = params["qop"]
				a.opaque = params["opaque"]
				a.algorithm = params["algorithm"]
				a.nc = 0
				return true
			}
		} else if len(trimmed) >= 5 && strings.EqualFold(trimmed[:5], "basic") {
			hasBasic = true
		}
	}
	if hasBasic {
		a.mode = rtspAuthBasic
		return true
	}
	return false
}

func (a *rtspAuthState) headerLocked(method, uri string) string {
	switch a.mode {
	case rtspAuthBasic:
		cred := base64.StdEncoding.EncodeToString([]byte(a.user + ":" + a.pass))
		return "Basic " + cred

	case rtspAuthDigest:
		ha1 := rtspMD5Hex(a.user + ":" + a.realm + ":" + a.pass)
		ha2 := rtspMD5Hex(method + ":" + uri)

		useQopAuth := hasDigestQopAuth(a.qop)
		var cnonce string
		if strings.EqualFold(a.algorithm, "MD5-sess") || useQopAuth {
			cnonce = rtspRandomHex(8)
		}
		if strings.EqualFold(a.algorithm, "MD5-sess") {
			ha1 = rtspMD5Hex(ha1 + ":" + a.nonce + ":" + cnonce)
		}

		var response string
		var b strings.Builder
		if useQopAuth {
			a.nc++
			ncHex := fmt.Sprintf("%08x", a.nc)
			response = rtspMD5Hex(ha1 + ":" + a.nonce + ":" + ncHex + ":" + cnonce + ":auth:" + ha2)
			fmt.Fprintf(&b, `Digest username="%s", realm="%s", nonce="%s", uri="%s", response="%s", qop=auth, nc=%s, cnonce="%s"`,
				escapeRTSPQuoted(a.user), escapeRTSPQuoted(a.realm), escapeRTSPQuoted(a.nonce),
				escapeRTSPQuoted(uri), response, ncHex, cnonce)
		} else {
			response = rtspMD5Hex(ha1 + ":" + a.nonce + ":" + ha2)
			fmt.Fprintf(&b, `Digest username="%s", realm="%s", nonce="%s", uri="%s", response="%s"`,
				escapeRTSPQuoted(a.user), escapeRTSPQuoted(a.realm), escapeRTSPQuoted(a.nonce),
				escapeRTSPQuoted(uri), response)
		}
		if a.opaque != "" {
			fmt.Fprintf(&b, `, opaque="%s"`, escapeRTSPQuoted(a.opaque))
		}
		if a.algorithm != "" {
			fmt.Fprintf(&b, `, algorithm=%s`, a.algorithm)
		}
		return b.String()

	default:
		return ""
	}
}

func parseDigestChallengeParams(s string) map[string]string {
	out := make(map[string]string)
	i := 0
	n := len(s)
	for i < n {
		for i < n && (s[i] == ' ' || s[i] == '\t' || s[i] == ',') {
			i++
		}
		if i >= n {
			break
		}
		keyStart := i
		for i < n && s[i] != '=' && s[i] != ',' {
			i++
		}
		key := strings.ToLower(strings.TrimSpace(s[keyStart:i]))
		if i >= n || s[i] != '=' {
			continue
		}
		i++ // skip '='
		for i < n && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
		var val strings.Builder
		if i < n && s[i] == '"' {
			i++ // skip opening quote
			for i < n {
				if s[i] == '\\' && i+1 < n {
					val.WriteByte(s[i+1])
					i += 2
					continue
				}
				if s[i] == '"' {
					i++
					break
				}
				val.WriteByte(s[i])
				i++
			}
		} else {
			valStart := i
			for i < n && s[i] != ',' {
				i++
			}
			val.WriteString(strings.TrimSpace(s[valStart:i]))
		}
		if key != "" {
			out[key] = val.String()
		}
	}
	return out
}

func hasDigestQopAuth(qop string) bool {
	for _, part := range strings.Split(qop, ",") {
		if strings.EqualFold(strings.TrimSpace(part), "auth") {
			return true
		}
	}
	return false
}

func escapeRTSPQuoted(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	return strings.ReplaceAll(s, `"`, `\"`)
}

func rtspMD5Hex(s string) string {
	sum := md5.Sum([]byte(s)) // #nosec G401 -- RFC 2617 RTSP Digest auth requires MD5
	return hex.EncodeToString(sum[:])
}

func rtspRandomHex(nBytes int) string {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		return "0a1b2c3d4e5f6a7b"
	}
	return hex.EncodeToString(b)
}

// --- URI & Header Helpers ---

func stripURLUserInfo(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.User == nil {
		return strings.TrimSpace(raw)
	}
	u.User = nil
	return u.String()
}

// resolveRTSPControlURI resolves SDP a=control: against Content-Base / Content-Location
// / DESCRIBE URI following RFC 2326 Appendix C.1.1 and real IP-camera conventions
// (preserving query parameters like ?channel=1&subtype=0 on Dahua/Tiandy/Raysharp).
func resolveRTSPControlURI(base, control string) string {
	base = strings.TrimSpace(base)
	control = strings.TrimSpace(control)
	if control == "" || control == "*" {
		return base
	}
	if len(control) >= 7 && strings.EqualFold(control[:7], "rtsp://") {
		return stripURLUserInfo(control)
	}
	if strings.HasPrefix(control, "/") {
		if u, err := url.Parse(base); err == nil && u.Host != "" {
			return "rtsp://" + u.Host + control
		}
		return control
	}
	if strings.HasPrefix(control, "?") {
		if qIdx := strings.IndexByte(base, '?'); qIdx >= 0 {
			return base[:qIdx] + control
		}
		return base + control
	}
	if strings.HasSuffix(base, "/") {
		return base + control
	}
	if basePart, queryPart, hasQ := strings.Cut(base, "?"); hasQ {
		return strings.TrimRight(basePart, "/") + "/" + control + "?" + queryPart
	}
	return base + "/" + control
}

func parseSessionHeader(hdr string) (sessionID string, timeoutSec int) {
	timeoutSec = defaultRTSPSessionTimeout
	hdr = strings.TrimSpace(hdr)
	if hdr == "" {
		return "", timeoutSec
	}
	parts := strings.Split(hdr, ";")
	sessionID = strings.TrimSpace(parts[0])
	for _, p := range parts[1:] {
		kv := strings.SplitN(strings.TrimSpace(p), "=", 2)
		if len(kv) == 2 && strings.EqualFold(strings.TrimSpace(kv[0]), "timeout") {
			if n, err := strconv.Atoi(strings.TrimSpace(kv[1])); err == nil && n > 0 {
				timeoutSec = n
			}
		}
	}
	return sessionID, timeoutSec
}

func parseInterleavedChannels(transport string, defRTP, defRTCP byte) (byte, byte) {
	for _, part := range strings.Split(transport, ";") {
		kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
		if len(kv) != 2 || !strings.EqualFold(strings.TrimSpace(kv[0]), "interleaved") {
			continue
		}
		val := strings.TrimSpace(kv[1])
		if dash := strings.IndexByte(val, '-'); dash >= 0 {
			a, errA := strconv.Atoi(strings.TrimSpace(val[:dash]))
			b, errB := strconv.Atoi(strings.TrimSpace(val[dash+1:]))
			if errA == nil && errB == nil && a >= 0 && a <= 255 && b >= 0 && b <= 255 {
				return byte(a), byte(b)
			}
		} else if a, errA := strconv.Atoi(val); errA == nil && a >= 0 && a <= 255 {
			b := a + 1
			if b > 255 {
				b = a
			}
			return byte(a), byte(b)
		}
	}
	return defRTP, defRTCP
}

// --- SDP Parser ---

type sdpSession struct {
	Control string
	Video   *sdpTrack
	Audio   *sdpTrack
}

type sdpTrack struct {
	Media            string
	PayloadType      uint8
	Codec            dahua.CodecType
	ClockRate        int
	SampleRate       int
	Channels         int
	FPS              int
	Control          string
	VPS              []byte
	SPS              []byte
	PPS              []byte
	AACSizeLen       int
	AACIndexLen      int
	AACIndexDeltaLen int
}

type sdpRTPMap struct {
	encoding  string
	clockRate int
	channels  int
}

type sdpMediaSection struct {
	media   string
	fmts    []uint8
	control string
	fps     int
	rtpmap  map[uint8]sdpRTPMap
	fmtp    map[uint8]string
}

func parseSDP(body []byte) sdpSession {
	var sess sdpSession
	var cur *sdpMediaSection

	finalize := func(sec *sdpMediaSection) {
		if sec == nil {
			return
		}
		switch sec.media {
		case "video":
			if sess.Video == nil {
				sess.Video = buildSDPVideoTrack(sec)
			}
		case "audio":
			if sess.Audio == nil {
				sess.Audio = buildSDPAudioTrack(sec)
			}
		}
	}

	lines := strings.Split(string(body), "\n")
	for _, rawLine := range lines {
		line := strings.TrimRight(rawLine, "\r")
		if len(line) < 2 || line[1] != '=' {
			continue
		}
		key := line[0]
		val := line[2:]

		switch key {
		case 'm':
			finalize(cur)
			fields := strings.Fields(val)
			if len(fields) < 4 {
				cur = nil
				continue
			}
			sec := &sdpMediaSection{
				media:  strings.ToLower(fields[0]),
				rtpmap: make(map[uint8]sdpRTPMap),
				fmtp:   make(map[uint8]string),
			}
			for _, f := range fields[3:] {
				if n, err := strconv.Atoi(f); err == nil && n >= 0 && n <= 127 {
					sec.fmts = append(sec.fmts, uint8(n))
				}
			}
			cur = sec

		case 'a':
			if cur == nil {
				if strings.HasPrefix(val, "control:") {
					sess.Control = strings.TrimSpace(val[len("control:"):])
				}
				continue
			}
			switch {
			case strings.HasPrefix(val, "control:"):
				cur.control = strings.TrimSpace(val[len("control:"):])

			case strings.HasPrefix(val, "framerate:"):
				if f, err := strconv.ParseFloat(strings.TrimSpace(val[len("framerate:"):]), 64); err == nil && f > 0 && f <= 240 {
					cur.fps = int(math.Round(f))
				}

			case strings.HasPrefix(val, "x-framerate:"):
				if f, err := strconv.ParseFloat(strings.TrimSpace(val[len("x-framerate:"):]), 64); err == nil && f > 0 && f <= 240 {
					cur.fps = int(math.Round(f))
				}

			case strings.HasPrefix(val, "rtpmap:"):
				rest := strings.TrimSpace(val[len("rtpmap:"):])
				sp := strings.IndexByte(rest, ' ')
				if sp <= 0 {
					continue
				}
				pt, err := strconv.Atoi(rest[:sp])
				if err != nil || pt < 0 || pt > 127 {
					continue
				}
				encParts := strings.Split(strings.TrimSpace(rest[sp+1:]), "/")
				if len(encParts) == 0 {
					continue
				}
				entry := sdpRTPMap{
					encoding: strings.ToLower(strings.TrimSpace(encParts[0])),
				}
				if len(encParts) >= 2 {
					entry.clockRate, _ = strconv.Atoi(strings.TrimSpace(encParts[1]))
				}
				if len(encParts) >= 3 {
					entry.channels, _ = strconv.Atoi(strings.TrimSpace(encParts[2]))
				}
				cur.rtpmap[uint8(pt)] = entry

			case strings.HasPrefix(val, "fmtp:"):
				rest := strings.TrimSpace(val[len("fmtp:"):])
				sp := strings.IndexByte(rest, ' ')
				if sp <= 0 {
					continue
				}
				pt, err := strconv.Atoi(rest[:sp])
				if err != nil || pt < 0 || pt > 127 {
					continue
				}
				cur.fmtp[uint8(pt)] = strings.TrimSpace(rest[sp+1:])
			}
		}
	}
	finalize(cur)
	return sess
}

func buildSDPVideoTrack(sec *sdpMediaSection) *sdpTrack {
	for _, pt := range sec.fmts {
		rm, ok := sec.rtpmap[pt]
		if !ok {
			continue
		}
		var codec dahua.CodecType
		switch rm.encoding {
		case "h264":
			codec = dahua.CodecH264
		case "h265", "hevc":
			codec = dahua.CodecH265
		default:
			continue
		}
		clock := rm.clockRate
		if clock <= 0 {
			clock = 90000
		}
		tr := &sdpTrack{
			Media:       "video",
			PayloadType: pt,
			Codec:       codec,
			ClockRate:   clock,
			FPS:         sec.fps,
			Control:     sec.control,
		}
		if fmtp := sec.fmtp[pt]; fmtp != "" {
			params := parseFMTPParams(fmtp)
			if codec == dahua.CodecH264 {
				if sprop := params["sprop-parameter-sets"]; sprop != "" {
					for _, b64 := range strings.Split(sprop, ",") {
						nalu, err := decodeSDPBase64(b64)
						if err != nil {
							continue
						}
						nalu = stripLeadingAnnexBStartCode(nalu)
						if len(nalu) == 0 {
							continue
						}
						switch nalu[0] & 0x1F {
						case 7:
							if tr.SPS == nil {
								tr.SPS = nalu
							}
						case 8:
							if tr.PPS == nil {
								tr.PPS = nalu
							}
						}
					}
				}
			} else if codec == dahua.CodecH265 {
				// RFC 7798 §7.1 allows comma-separated base64 NALUs in sprop-vps/sps/pps.
				if v := decodeFirstSDPNALU(params["sprop-vps"], 2); len(v) >= 2 {
					tr.VPS = v
				}
				if s := decodeFirstSDPNALU(params["sprop-sps"], 2); len(s) >= 2 {
					tr.SPS = s
				}
				if p := decodeFirstSDPNALU(params["sprop-pps"], 2); len(p) >= 2 {
					tr.PPS = p
				}
			}
		}
		return tr
	}
	return nil
}

func buildSDPAudioTrack(sec *sdpMediaSection) *sdpTrack {
	for _, pt := range sec.fmts {
		rm, ok := sec.rtpmap[pt]
		if !ok {
			// RFC 3551 static payload types when a=rtpmap is omitted.
			switch pt {
			case 0:
				rm = sdpRTPMap{encoding: "pcmu", clockRate: 8000, channels: 1}
			case 8:
				rm = sdpRTPMap{encoding: "pcma", clockRate: 8000, channels: 1}
			default:
				continue
			}
		}

		switch rm.encoding {
		case "pcma":
			clock := rm.clockRate
			if clock <= 0 {
				clock = 8000
			}
			ch := rm.channels
			if ch <= 0 {
				ch = 1
			}
			return &sdpTrack{
				Media:       "audio",
				PayloadType: pt,
				Codec:       dahua.CodecG711A,
				ClockRate:   clock,
				SampleRate:  clock,
				Channels:    ch,
				Control:     sec.control,
			}

		case "pcmu":
			clock := rm.clockRate
			if clock <= 0 {
				clock = 8000
			}
			ch := rm.channels
			if ch <= 0 {
				ch = 1
			}
			return &sdpTrack{
				Media:       "audio",
				PayloadType: pt,
				Codec:       dahua.CodecG711U,
				ClockRate:   clock,
				SampleRate:  clock,
				Channels:    ch,
				Control:     sec.control,
			}

		case "mpeg4-generic":
			params := parseFMTPParams(sec.fmtp[pt])
			mode := strings.ToLower(strings.TrimSpace(params["mode"]))
			if mode != "" && mode != "aac-hbr" {
				// Gracefully skip unsupported mpeg4-generic modes (e.g. CELP/AAC-lbr).
				continue
			}
			sizeLen := 13
			if v, err := strconv.Atoi(params["sizelength"]); err == nil && v > 0 {
				sizeLen = v
			}
			idxLen := 3
			if v, err := strconv.Atoi(params["indexlength"]); err == nil && v >= 0 {
				idxLen = v
			}
			idxDeltaLen := idxLen
			if v, err := strconv.Atoi(params["indexdeltalength"]); err == nil && v >= 0 {
				idxDeltaLen = v
			}

			clock := rm.clockRate
			sr := clock
			ch := rm.channels
			if cfgHex := params["config"]; cfgHex != "" {
				if asc, err := hex.DecodeString(strings.TrimSpace(cfgHex)); err == nil {
					if _, ascSR, ascCh, good := parseAudioSpecificConfig(asc); good {
						if ascSR > 0 {
							sr = ascSR
						}
						if ascCh > 0 {
							ch = ascCh
						}
					}
				}
			}
			if sr <= 0 {
				sr = 16000
			}
			if clock <= 0 {
				clock = sr
			}
			if ch <= 0 {
				ch = 1
			}
			return &sdpTrack{
				Media:            "audio",
				PayloadType:      pt,
				Codec:            dahua.CodecAAC,
				ClockRate:        clock,
				SampleRate:       sr,
				Channels:         ch,
				Control:          sec.control,
				AACSizeLen:       sizeLen,
				AACIndexLen:      idxLen,
				AACIndexDeltaLen: idxDeltaLen,
			}
		}
	}
	return nil
}

func parseFMTPParams(fmtp string) map[string]string {
	out := make(map[string]string)
	for _, part := range strings.Split(fmtp, ";") {
		p := strings.TrimSpace(part)
		if p == "" {
			continue
		}
		eq := strings.IndexByte(p, '=')
		if eq <= 0 {
			continue
		}
		k := strings.ToLower(strings.TrimSpace(p[:eq]))
		v := strings.Trim(strings.TrimSpace(p[eq+1:]), `"`)
		out[k] = v
	}
	return out
}

func stripLeadingAnnexBStartCode(b []byte) []byte {
	if len(b) >= 4 && b[0] == 0x00 && b[1] == 0x00 && b[2] == 0x00 && b[3] == 0x01 {
		return b[4:]
	}
	if len(b) >= 3 && b[0] == 0x00 && b[1] == 0x00 && b[2] == 0x01 {
		return b[3:]
	}
	return b
}

func decodeFirstSDPNALU(val string, minLen int) []byte {
	for _, part := range strings.Split(val, ",") {
		b, err := decodeSDPBase64(part)
		if err != nil {
			continue
		}
		b = stripLeadingAnnexBStartCode(b)
		if len(b) >= minLen {
			return b
		}
	}
	return nil
}

func decodeSDPBase64(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, errors.New("empty base64")
	}
	if b, err := base64.StdEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	return base64.RawStdEncoding.DecodeString(s)
}

// bindRTSPContextCancel binds onCancel to ctx cancellation and returns a stop
// function that guarantees any already-started callback goroutine has finished
// before returning, preventing late deadline mutations on subsequent I/O.
func bindRTSPContextCancel(ctx context.Context, onCancel func()) func() {
	if ctx == nil || ctx.Done() == nil {
		return func() {}
	}
	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(done)
		onCancel()
	})
	return func() {
		if !stop() {
			<-done
		}
	}
}
