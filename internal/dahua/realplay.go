package dahua

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// Typed errors mapped from DVRIP 0xbc media frame status byte hdr[16]
// (NetSDK OnSubOtherPacket 0x154d697 / MonitorFunc 0x1363f83).
var (
	ErrNoPermission      = errors.New("dahua: no permission for live stream")
	ErrUnsupportedStream = errors.New("dahua: live stream unsupported by device")
	ErrInsufficientRes   = errors.New("dahua: camera/NVR insufficient resources")
	ErrGetDataFailed     = errors.New("dahua: device failed to read media data")
	ErrPreempted         = errors.New("dahua: live stream preempted by higher-privilege user")
	ErrNetForbidden      = errors.New("dahua: network live stream forbidden")
	ErrChannelOffline    = errors.New("dahua: channel offline")
)

// RealPlayPath identifies which DVRIP live streaming protocol path succeeded.
type RealPlayPath string

const (
	// RealPlayPathA is modern DVRIP v6: 0xf4 AddObject Passive -> 2nd TCP
	// AckSubChannel -> 0xf4 Monitor.General -> 0xbc frames.
	RealPlayPathA RealPlayPath = "path_a_f4"
	// RealPlayPathB is legacy/fallback DVRIP: binary 0x11 live monitor request
	// (optionally with 0xf1 sub-socket) -> 0xbc frames.
	RealPlayPathB RealPlayPath = "path_b_x11"
)

const (
	realPlayPathATimeout       = 3 * time.Second
	realPlayAckWaitTimeout     = 250 * time.Millisecond
	realPlayMonReplyTimeout    = 100 * time.Millisecond
	realPlayKeepalivePeriod    = 1500 * time.Millisecond
	realPlayCtrlKeepaliveDelay = 20 * time.Second
	realPlayReadIdleTimeout    = 10 * time.Second
	realPlayCloseTimeout       = 1500 * time.Millisecond
)

// RealPlayOptions tunes RealPlay negotiation behavior. Zero value uses the
// standard two-stage strategy: Path A (0xf4 Passive + Monitor.General) with
// automatic fallback to Path B (binary 0x11).
type RealPlayOptions struct {
	// PathATimeout overrides the timeout for Path A AddObject/Monitor.General.
	// Defaults to 3s when <= 0.
	PathATimeout time.Duration
	// AckWaitTimeout overrides how long Path A waits for an AckSubChannel reply
	// before proceeding to Monitor.General. Defaults to 250ms when <= 0.
	AckWaitTimeout time.Duration
	// KeepaliveInterval overrides the 0xa1 media keepalive interval.
	// Defaults to 1.5s when <= 0.
	KeepaliveInterval time.Duration
	// ControlKeepaliveInterval overrides the 0xa1 control-socket heartbeat
	// interval on owned Path A sessions. Defaults to 20s when <= 0.
	ControlKeepaliveInterval time.Duration
	// UseF1SubSocket opens a 2nd TCP socket with a 32-byte 0xf1 attach frame
	// (1-based ch+1) when falling back to Path B (DVRIP protoVer == 5).
	UseF1SubSocket bool
}

// RealPlaySession is an active pure-Go DVRIP realtime media session delivering
// demuxed DHAV video (Annex-B H.264/H.265) and audio (AAC/G.711/PCM) frames.
type RealPlaySession struct {
	client     *Client
	ownsClient bool
	sub        *passiveSubChannel // non-nil for Path A
	subConn    net.Conn           // optional 0xf1 sub-socket for Path B
	mediaConn  net.Conn           // socket from which 0xbc frames are read
	path       RealPlayPath
	channel    int // 0-based channel index
	stream     int // 0=Main, 1=Sub1, 2=Sub2, 3=Sub3

	demux     *DHAVDemuxer
	pending   []MediaFrame
	stickyErr error

	// Path B keepalive lifecycle (Path A media uses sub.startKeepalive/stopKeepalive).
	pathBKaStop    chan struct{}
	pathBKaDone    chan struct{}
	pathBKaRunning bool

	// Control-socket keepalive for standalone owned Path A sessions.
	ctrlKaStop    chan struct{}
	ctrlKaDone    chan struct{}
	ctrlKaRunning bool

	bytesReceived atomic.Uint64
	closed        atomic.Bool
	closeOnce     sync.Once
}

// OpenRealPlay dials host:port (using optional DialOptions), logs in via DVRIP,
// and starts a live RealPlay session for the 0-based channel and stream subtype
// (0=Main, 1=Sub1, 2=Sub2, 3=Sub3). Closing the returned session also closes
// the underlying DVRIP Client.
func OpenRealPlay(ctx context.Context, host string, port int, user, pass string, channel int, stream int, opts ...DialOptions) (*RealPlaySession, error) {
	var opt DialOptions
	if len(opts) > 0 {
		opt = opts[0]
	}
	c, err := DialWithOptions(ctx, host, port, user, pass, opt)
	if err != nil {
		return nil, fmt.Errorf("dahua: realplay %s: %w", host, err)
	}
	s, err := c.RealPlay(ctx, channel, stream)
	if err != nil {
		_ = c.Close()
		return nil, err
	}
	if s.client != c {
		// Path B fallback redialed a fresh DVRIP control connection; close the
		// original Client immediately so its TCP FD does not leak.
		_ = c.Close()
	}
	s.ownsClient = true
	if s.path == RealPlayPathA {
		s.startControlKeepalive(realPlayCtrlKeepaliveDelay)
	}
	return s, nil
}

// RealPlay starts a DVRIP realtime media stream for the given 0-based channel
// and stream subtype (0=Main, 1=Sub1, 2=Sub2, 3=Sub3).
//
// It first attempts Path A (modern DVRIP v6 0xf4 AddObject Passive + 2nd media
// TCP + AckSubChannel + Monitor.General). If the device rejects, ignores, or
// drops Path A, it automatically falls back to Path B (legacy binary 0x11 live
// monitor request). Immediately after starting the stream, a 0x80 MakeKeyFrame
// request is sent so cameras with long SmartCodec GOPs emit an IDR promptly.
func (c *Client) RealPlay(ctx context.Context, channel int, stream int) (*RealPlaySession, error) {
	return c.RealPlayWithOptions(ctx, channel, stream, RealPlayOptions{})
}

// RealPlayPathA starts a Path A (0xf4 ControlConnection.Passive + 2nd TCP media
// sub-socket + Monitor.General) live stream without falling back to Path B.
// Safe to invoke concurrently for multiple channels sharing one logged-in *Client.
func (c *Client) RealPlayPathA(ctx context.Context, channel int, stream int, opts ...RealPlayOptions) (*RealPlaySession, error) {
	var opt RealPlayOptions
	if len(opts) > 0 {
		opt = opts[0]
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if channel < 0 {
		return nil, fmt.Errorf("dahua: realplay: invalid channel %d (must be >= 0)", channel)
	}
	if stream < 0 || stream > 255 {
		return nil, fmt.Errorf("dahua: realplay: invalid stream %d (must be 0..255)", stream)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if opt.PathATimeout <= 0 {
		opt.PathATimeout = realPlayPathATimeout
	}
	if opt.AckWaitTimeout <= 0 {
		opt.AckWaitTimeout = realPlayAckWaitTimeout
	}
	if opt.KeepaliveInterval <= 0 {
		opt.KeepaliveInterval = realPlayKeepalivePeriod
	}
	return c.startRealPlayPathA(ctx, channel, stream, opt)
}

// RealPlayWithOptions is like RealPlay with explicit RealPlayOptions.
func (c *Client) RealPlayWithOptions(ctx context.Context, channel int, stream int, opts RealPlayOptions) (*RealPlaySession, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if channel < 0 {
		return nil, fmt.Errorf("dahua: realplay: invalid channel %d (must be >= 0)", channel)
	}
	if stream < 0 || stream > 255 {
		return nil, fmt.Errorf("dahua: realplay: invalid stream %d (must be 0..255)", stream)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	if opts.PathATimeout <= 0 {
		opts.PathATimeout = realPlayPathATimeout
	}
	if opts.AckWaitTimeout <= 0 {
		opts.AckWaitTimeout = realPlayAckWaitTimeout
	}
	if opts.KeepaliveInterval <= 0 {
		opts.KeepaliveInterval = realPlayKeepalivePeriod
	}

	// --- Path A: Modern DVRIP v6 (0xf4 Passive Sub-Channel + Monitor.General) ---
	session, pathAErr := c.startRealPlayPathA(ctx, channel, stream, opts)
	if pathAErr == nil {
		return session, nil
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if isChannelLevelRealPlayErr(pathAErr) || errors.Is(pathAErr, ErrAuthFailed) || errors.Is(pathAErr, ErrAccountLocked) {
		return nil, pathAErr
	}

	// --- Path B: Fallback (Legacy binary 0x11 live monitor) ---
	sessionB, pathBErr := c.startRealPlayPathB(ctx, channel, stream, pathAErr, opts)
	if pathBErr != nil {
		return nil, fmt.Errorf("dahua: realplay ch=%d stream=%d failed (path A: %w; path B: %w)", channel, stream, pathAErr, pathBErr)
	}
	return sessionB, nil
}

func (c *Client) startRealPlayPathA(ctx context.Context, channel, stream int, opts RealPlayOptions) (*RealPlaySession, error) {
	sub, err := openPassiveSubChannel(ctx, c, subChannelOptions{
		CtrlTimeout:    opts.PathATimeout,
		DialTimeout:    opts.PathATimeout,
		WaitAckTimeout: opts.AckWaitTimeout,
	})
	if err != nil {
		return nil, err
	}

	// Start live monitoring on the allocated passive sub-channel.
	// Channel is strictly 0-based here (unlike PlayBack.download's 1-based channel).
	//
	// Per NetSDK sendMonitor_dvr2 (0x152302c) and real-hardware verification on
	// Dahua DH-H5AE (FW 2.860.100Z000.0.R), some cameras reply with a 0xf4 OK on
	// control TCP while others send NO 0xf4 reply and immediately push 0xbc media
	// frames on the 2nd TCP socket. We therefore check control TCP briefly for
	// an explicit OK/error; if no reply arrives, we send MakeKeyFrame and verify
	// that 0xbc media actually arrives on the 2nd TCP socket before committing
	// to Path A (falling back to Path B if the device stays silent).
	tx := c.nextTxID()
	monReq := fmt.Sprintf("TransactionID:%d\r\nMethod:GetParameterNames\r\n"+
		"ParameterName:Dahua.Device.Network.Monitor.General\r\n"+
		"channel:%d\r\nstate:1\r\nConnectionID:%d\r\nstream:%d\r\n\r\n",
		tx, channel, sub.connID, stream)

	monWait := realPlayMonReplyTimeout
	if opts.PathATimeout < monWait {
		monWait = opts.PathATimeout
	}
	c.ctrlMu.Lock()
	_, monResp, err := c.callF4ContextLocked(ctx, monReq, monWait)
	c.ctrlMu.Unlock()

	explicitOK := false
	if err == nil {
		if ferr := f4ResponseError(monResp); ferr != nil {
			sub.closeConn()
			sub.deleteObject(realPlayCloseTimeout)
			return nil, fmt.Errorf("Monitor.General: %w", ferr)
		}
		explicitOK = true
	} else if !isTimeoutErr(err) || ctx.Err() != nil {
		sub.closeConn()
		sub.deleteObject(realPlayCloseTimeout)
		return nil, fmt.Errorf("Monitor.General: %w", err)
	}

	sub.startKeepalive(opts.KeepaliveInterval)

	s := &RealPlaySession{
		client:    c,
		sub:       sub,
		mediaConn: sub.conn,
		path:      RealPlayPathA,
		channel:   channel,
		stream:    stream,
		demux:     NewDHAVDemuxer(),
	}
	// Best-effort instant IDR keyframe request (0x80) for fast first frame.
	_ = s.MakeKeyFrame()

	// If Monitor.General had no control-TCP reply (e.g. DH-H5AE silent-ack
	// firmware), confirm Path A by waiting for the first 0xbc frame on the
	// media sub-socket and buffering it so ReadFrame loses zero bytes.
	if !explicitOK {
		if err := s.probeFirstMediaFrame(ctx, opts.PathATimeout); err != nil {
			sub.stopKeepalive()
			sub.closeConn()
			sub.deleteObject(realPlayCloseTimeout)
			return nil, fmt.Errorf("Monitor.General media confirm: %w", err)
		}
	}

	return s, nil
}

// probeFirstMediaFrame waits up to timeout for a valid 0xbc frame on the Path A
// media sub-socket and pushes it into sub.earlyFrames so ReadFrame consumes it
// verbatim. Returns an error if the sub-socket closes or yields no 0xbc frames
// within timeout, allowing RealPlay to fall back cleanly to Path B.
func (s *RealPlaySession) probeFirstMediaFrame(ctx context.Context, timeout time.Duration) error {
	s.sub.earlyMu.Lock()
	hasEarly := len(s.sub.earlyFrames) > 0
	s.sub.earlyMu.Unlock()
	if hasEarly {
		return nil
	}

	deadline := time.Now().Add(timeout)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	stopCancel := bindContextCancel(ctx, func() {
		_ = s.mediaConn.SetReadDeadline(time.Now())
	})
	defer func() {
		stopCancel()
		_ = s.mediaConn.SetReadDeadline(time.Time{})
	}()

	for {
		hdr, payload, err := readDVRIPFrame(s.mediaConn, deadline)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
		if hdr[0] == 0xb1 {
			continue
		}
		if hdr[0] == 0xbc && hdr[24] != 0x0a {
			s.sub.pushEarlyFrame(hdr, payload)
			return nil
		}
	}
}

func (c *Client) startRealPlayPathB(ctx context.Context, channel, stream int, pathAErr error, opts RealPlayOptions) (*RealPlaySession, error) {
	targetClient := c
	ownsClient := false

	// If Path A caused the device to drop the control TCP socket, transparently
	// re-establish a fresh DVRIP control connection before issuing 0x11.
	if isConnBrokenErr(pathAErr) && c.host != "" {
		fresh, err := DialWithOptions(ctx, c.host, c.port, c.user, c.pass, DialOptions{
			Dial:    c.dial,
			P2PMode: c.p2pMode,
			Proxied: c.proxied,
			Timeout: c.timeout,
		})
		if err != nil {
			return nil, fmt.Errorf("redial for path B: %w", err)
		}
		targetClient = fresh
		ownsClient = true
	}

	var subConn net.Conn
	mediaConn := targetClient.conn
	if opts.UseF1SubSocket && targetClient.host != "" {
		port := targetClient.port
		if port <= 0 {
			port = 37777
		}
		dialCtx, cancel := context.WithTimeout(ctx, opts.PathATimeout)
		sc, err := targetClient.dialFunc()(dialCtx, "tcp", net.JoinHostPort(targetClient.host, dvripPort(port)))
		cancel()
		if err != nil {
			if ownsClient {
				_ = targetClient.Close()
			}
			return nil, fmt.Errorf("dial 0xf1 sub-socket: %w", err)
		}
		if tc, ok := sc.(*net.TCPConn); ok {
			_ = tc.SetNoDelay(true)
		}
		_ = sc.SetWriteDeadline(time.Now().Add(opts.PathATimeout))
		if _, err := sc.Write(buildF1AttachPacket(targetClient.sessionID, channel)); err != nil {
			_ = sc.Close()
			if ownsClient {
				_ = targetClient.Close()
			}
			return nil, fmt.Errorf("write 0xf1 attach: %w", err)
		}
		_ = sc.SetWriteDeadline(time.Time{})
		subConn = sc
		mediaConn = sc
	}

	pkt := buildMonitorX11Packet(channel, stream, true)
	targetClient.ctrlMu.Lock()
	_ = targetClient.conn.SetWriteDeadline(time.Now().Add(opts.PathATimeout))
	_, werr := targetClient.conn.Write(pkt)
	targetClient.ctrlMu.Unlock()
	if werr != nil {
		if subConn != nil {
			_ = subConn.Close()
		}
		if ownsClient {
			_ = targetClient.Close()
		}
		return nil, fmt.Errorf("send 0x11 monitor start: %w", werr)
	}

	s := &RealPlaySession{
		client:     targetClient,
		ownsClient: ownsClient,
		subConn:    subConn,
		mediaConn:  mediaConn,
		path:       RealPlayPathB,
		channel:    channel,
		stream:     stream,
		demux:      NewDHAVDemuxer(),
	}
	s.startPathBKeepalive(opts.KeepaliveInterval)
	_ = s.MakeKeyFrame()
	return s, nil
}

func (s *RealPlaySession) startPathBKeepalive(interval time.Duration) {
	if interval <= 0 {
		interval = realPlayKeepalivePeriod
	}
	s.pathBKaStop = make(chan struct{})
	s.pathBKaDone = make(chan struct{})
	s.pathBKaRunning = true
	stopCh := s.pathBKaStop
	doneCh := s.pathBKaDone
	client := s.client

	go func() {
		defer close(doneCh)
		t := time.NewTicker(interval)
		defer t.Stop()
		ka := make([]byte, headerLen)
		ka[0] = 0xa1
		for {
			select {
			case <-stopCh:
				return
			case <-t.C:
				client.ctrlMu.Lock()
				_ = client.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
				_, err := client.conn.Write(ka)
				client.ctrlMu.Unlock()
				if err != nil {
					return
				}
			}
		}
	}()
}

func (s *RealPlaySession) stopPathBKeepalive() {
	if !s.pathBKaRunning {
		return
	}
	s.pathBKaRunning = false
	close(s.pathBKaStop)
	if s.client != nil && s.client.conn != nil {
		_ = s.client.conn.SetWriteDeadline(time.Now())
	}
	<-s.pathBKaDone
}

func (s *RealPlaySession) startControlKeepalive(interval time.Duration) {
	if interval <= 0 {
		interval = realPlayCtrlKeepaliveDelay
	}
	if s.ctrlKaRunning || s.client == nil {
		return
	}
	s.ctrlKaStop = make(chan struct{})
	s.ctrlKaDone = make(chan struct{})
	s.ctrlKaRunning = true
	stopCh := s.ctrlKaStop
	doneCh := s.ctrlKaDone
	client := s.client

	go func() {
		defer close(doneCh)
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-stopCh:
				return
			case <-t.C:
				if err := client.PingControl(3 * time.Second); err != nil {
					return
				}
			}
		}
	}()
}

func (s *RealPlaySession) stopControlKeepalive() {
	if !s.ctrlKaRunning {
		return
	}
	s.ctrlKaRunning = false
	close(s.ctrlKaStop)
	<-s.ctrlKaDone
}

// Path returns whether this session is running on Path A (0xf4 Passive + 2nd TCP)
// or Path B (legacy binary 0x11).
func (s *RealPlaySession) Path() RealPlayPath {
	return s.path
}

// BytesReceived returns the total number of raw 0xbc media payload bytes
// received on this session.
func (s *RealPlaySession) BytesReceived() uint64 {
	return s.bytesReceived.Load()
}

// DemuxerStats returns resync bytes skipped and non-media data frames skipped
// by the internal DHAV demuxer.
func (s *RealPlaySession) DemuxerStats() (resyncBytes, skippedDataFrames uint64) {
	return s.demux.ResyncBytes(), s.demux.SkippedDataFrames()
}

// MakeKeyFrame sends the 32-byte DVRIP 0x80 Force I-Frame request on the
// control TCP socket for the given 0-based channel and stream subtype.
// Verified against libdhnetsdk.so sendForceIframe_dvr2 (0x152c3b0).
func (c *Client) MakeKeyFrame(channel, stream int) error {
	if c == nil || c.conn == nil {
		return net.ErrClosed
	}
	pkt := buildMakeKeyFramePacket(channel, stream)
	c.ctrlMu.Lock()
	defer c.ctrlMu.Unlock()
	_ = c.conn.SetWriteDeadline(time.Now().Add(realPlayCloseTimeout))
	if _, err := c.conn.Write(pkt); err != nil {
		return fmt.Errorf("dahua: MakeKeyFrame 0x80: %w", err)
	}
	return nil
}

// MakeKeyFrame requests an immediate IDR keyframe on the active RealPlay stream.
// Safe to call concurrently with ReadFrame (e.g. when a new WebSocket viewer joins).
func (s *RealPlaySession) MakeKeyFrame() error {
	if s == nil || s.closed.Load() {
		return net.ErrClosed
	}
	return s.client.MakeKeyFrame(s.channel, s.stream)
}

// ReadFrame blocks until the next demuxed video or audio MediaFrame arrives,
// ctx is cancelled, the session is closed, or a stream/protocol error occurs.
func (s *RealPlaySession) ReadFrame(ctx context.Context) (MediaFrame, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	for {
		if len(s.pending) > 0 {
			f := s.pending[0]
			s.pending = s.pending[1:]
			return f, nil
		}
		if s.stickyErr != nil {
			err := s.stickyErr
			s.stickyErr = nil
			return MediaFrame{}, err
		}
		if s.closed.Load() {
			return MediaFrame{}, io.EOF
		}
		if err := ctx.Err(); err != nil {
			return MediaFrame{}, err
		}

		var hdr [headerLen]byte
		var payload []byte
		var err error
		var gotFrame bool

		if s.sub != nil {
			if early, ok := s.sub.popEarlyFrame(); ok {
				hdr = early.hdr
				payload = early.payload
				gotFrame = true
			}
		}

		if !gotFrame {
			deadline := time.Now().Add(realPlayReadIdleTimeout)
			if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
				deadline = dl
			}
			stopCancel := bindContextCancel(ctx, func() {
				_ = s.mediaConn.SetReadDeadline(time.Now())
			})
			hdr, payload, err = readDVRIPFrame(s.mediaConn, deadline)
			stopCancel()
			if err != nil {
				if s.closed.Load() {
					return MediaFrame{}, io.EOF
				}
				if ctx.Err() != nil {
					return MediaFrame{}, ctx.Err()
				}
				return MediaFrame{}, fmt.Errorf("dahua: realplay read: %w", err)
			}
		}

		// Filter DVRIP framing: live media arrives on 0xbc with hdr[24] != 0x0a
		// (0x0a marks JPEG snapshot frames; 0xb1 is keepalive echo).
		if hdr[0] != 0xbc || hdr[24] == 0x0a {
			continue
		}

		// Check hdr[16] media status/error byte.
		status := hdr[16]
		if status == 0x14 {
			// Non-media status packet; skip payload gracefully.
			continue
		}
		if status != 0x00 {
			return MediaFrame{}, realPlayStatusError(status)
		}
		if len(payload) == 0 {
			continue
		}

		s.bytesReceived.Add(uint64(len(payload)))

		frames, derr := s.demux.Feed(payload)
		if len(frames) > 0 {
			if derr != nil {
				s.stickyErr = derr
			}
			s.pending = frames[1:]
			return frames[0], nil
		}
		if derr != nil {
			return MediaFrame{}, derr
		}
	}
}

// Close cleanly stops the camera's live stream, tears down the sub-channel,
// and releases all background goroutines with short bounded timeouts so
// shutdown never hangs even if the camera is unresponsive.
func (s *RealPlaySession) Close() error {
	if s == nil {
		return nil
	}
	var closeErr error
	s.closeOnce.Do(func() {
		s.closed.Store(true)

		// Unblock any concurrent ReadFrame immediately.
		if s.mediaConn != nil {
			_ = s.mediaConn.SetReadDeadline(time.Now())
		}

		switch s.path {
		case RealPlayPathA:
			s.stopControlKeepalive()
			if s.sub != nil {
				// 1. Control TCP: Monitor.General state:0 (fire-and-forget write per
				// NetSDK sendMonitor_dvr2 so cameras that do not reply to
				// Monitor.General never stall Close).
				if s.client != nil && s.client.conn != nil {
					tx := s.client.nextTxID()
					stopReq := fmt.Sprintf("TransactionID:%d\r\nMethod:GetParameterNames\r\n"+
						"ParameterName:Dahua.Device.Network.Monitor.General\r\n"+
						"channel:%d\r\nstate:0\r\nConnectionID:%d\r\nstream:%d\r\n\r\n",
						tx, s.channel, s.sub.connID, s.stream)
					s.client.ctrlMu.Lock()
					_ = writeF4(s.client.conn, []byte(stopReq), realPlayCloseTimeout)
					s.client.ctrlMu.Unlock()
				}
				// 2. Close 2nd Media TCP socket, then join keepalive goroutine immediately.
				s.sub.closeConn()
				s.sub.stopKeepalive()
				// 3. Control TCP: DeleteObject ControlConnection.Passive
				s.sub.deleteObject(realPlayCloseTimeout)
			}

		case RealPlayPathB:
			s.stopPathBKeepalive()
			if s.client != nil && s.client.conn != nil {
				stopPkt := buildMonitorX11Packet(s.channel, s.stream, false)
				s.client.ctrlMu.Lock()
				_ = s.client.conn.SetWriteDeadline(time.Now().Add(realPlayCloseTimeout))
				_, _ = s.client.conn.Write(stopPkt)
				s.client.ctrlMu.Unlock()
			}
			if s.subConn != nil {
				_ = s.subConn.Close()
			}
		}

		if s.ownsClient && s.client != nil {
			closeErr = s.client.Close()
		}
	})
	return closeErr
}

// buildMakeKeyFramePacket builds the 32-byte DVRIP 0x80 Force I-Frame packet
// per libdhnetsdk.so sendForceIframe_dvr2 (0x152c3b0).
func buildMakeKeyFramePacket(channel, stream int) []byte {
	buf := make([]byte, headerLen)
	buf[0] = 0x80
	buf[2] = byte((channel >> 8) & 0xff)
	if stream == 0 {
		buf[8] = byte(channel & 0xff)
	} else {
		buf[9] = byte(channel & 0xff)
	}
	buf[12] = byte(stream)
	return buf
}

// buildMonitorX11Packet builds the legacy DVRIP 0x11 live monitor start/stop
// packet (Variant B1 48-byte binary for ch 0..15; Variant B2 text body for ch >= 16)
// per libdhnetsdk.so sendMonitor_dvr2 (0x15226d9).
func buildMonitorX11Packet(channel, stream int, start bool) []byte {
	var op byte
	if start {
		op = 1
	}
	if channel >= 0 && channel < 16 {
		buf := make([]byte, headerLen+16)
		buf[0] = 0x11
		buf[3] = 0x01
		binary.LittleEndian.PutUint32(buf[4:8], 16)
		buf[8+channel] = op
		buf[26] = 0x00 // TCP
		buf[32+channel] = byte(stream)
		return buf
	}
	body := fmt.Sprintf("ChannelName:%d\r\nStream:%d\r\nOperate:%d\r\nProtocol:tcp\r\n\r\n", channel, stream, op)
	buf := make([]byte, headerLen+len(body))
	buf[0] = 0x11
	buf[3] = 0x01
	binary.LittleEndian.PutUint32(buf[4:8], uint32(len(body)))
	buf[26] = 0x08
	copy(buf[headerLen:], body)
	return buf
}

// buildF1AttachPacket builds the legacy protoVer==5 32-byte 0xf1 sub-socket
// attach frame (CreateTcpSubConn 0x14eea8e). Note that 0xf1 is the only
// RealPlay frame that uses a 1-based channel (channel+1).
func buildF1AttachPacket(sessionID uint32, channel int) []byte {
	ch1 := channel + 1
	buf := make([]byte, headerLen)
	buf[0] = 0xf1
	buf[2] = byte((ch1 >> 8) & 0xff)
	binary.LittleEndian.PutUint32(buf[8:12], sessionID)
	buf[12] = 0x01
	buf[13] = byte(ch1 & 0xff)
	return buf
}

func realPlayStatusError(status byte) error {
	switch status {
	case 0x00, 0x14:
		return nil
	case 0x01:
		return fmt.Errorf("%w (0x01)", ErrNoPermission)
	case 0x02:
		return fmt.Errorf("%w (0x02)", ErrUnsupportedStream)
	case 0x03:
		return fmt.Errorf("%w (0x03)", ErrInsufficientRes)
	case 0x04:
		return fmt.Errorf("%w (0x04)", ErrGetDataFailed)
	case 0x0b:
		return fmt.Errorf("%w (0x0b)", ErrPreempted)
	case 0x0c:
		return fmt.Errorf("%w (0x0c)", ErrNetForbidden)
	case 0x10:
		return fmt.Errorf("%w (0x10)", ErrChannelOffline)
	default:
		return fmt.Errorf("dahua: realplay media error 0x%02x", status)
	}
}

func isConnBrokenErr(err error) bool {
	if err == nil {
		return false
	}
	return errors.Is(err, io.EOF) ||
		errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, net.ErrClosed) ||
		errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, syscall.EPIPE)
}
