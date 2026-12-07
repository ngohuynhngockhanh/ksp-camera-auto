package seetong

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/proxy"
)

// Native Seetong / Topsee TPS TCP 555 realtime streaming and CTRL 1032 constants.
const (
	// DefaultTPSPort is the multi-session native Topsee TPS TCP media port.
	DefaultTPSPort = 555

	// MediaFrameMagic identifies an in-band binary media frame inside a TPS
	// outer 58 91 58 51 packet (wire bytes: 4D 3C 2B 1A, little-endian).
	MediaFrameMagic uint32 = 0x1A2B3C4D

	// TPS XML message types and codes.
	MsgTypeLiveStream   = "LIVE_STREAM_MESSAGE"
	MsgTypeTPSHeartbeat = "TPS_HEARTBEAT_MESSAGE"

	CodeTPSUserAuth     = "CMD_USER_AUTH"
	CodeStreamStart     = "CMD_STREAM_START"
	CodeStreamStop      = "CMD_STREAM_STOP"
	CodeHeartbeat       = "CMD_HEARTBEAT"
	CodeCtrlForceIFrame = "1032"

	tpsMediaHeaderSize        = 16
	tpsVideoTrailerSize       = 16
	defaultRealPlayTimeout    = 8 * time.Second
	defaultRealPlayHeartbeat  = 10 * time.Second
	defaultRealPlayReadIdle   = 12 * time.Second
	defaultForceIFrameTimeout = 3 * time.Second
	defaultStreamStopTimeout  = 500 * time.Millisecond
	maxTPSHandshakeSkip       = 256
)

// ErrSessionClosed is returned when operating on a closed RealPlaySession.
var ErrSessionClosed = errors.New("seetong: realplay session closed")

// RealPlayOptions configures a pure-Go Seetong/Topsee native TPS TCP 555 live
// stream session and ephemeral TCP 8091 CTRL 1032 ForceIFrame requests.
type RealPlayOptions struct {
	Host     string
	Port     int // TCP control port for ForceIFrame (default DefaultPort = 8091)
	TPSPort  int // TCP native TPS media port (default DefaultTPSPort = 555)
	RTSPPort int // RTSP port hint (default DefaultRTSPPort = 554)
	User     string
	Password string
	Timeout  time.Duration // Dial + handshake timeout (default 8s)

	// Optional tunables (zero values receive production defaults).
	HeartbeatInterval  time.Duration // TPS_HEARTBEAT_MESSAGE interval (default 10s)
	ReadIdleTimeout    time.Duration // Per-read idle timeout on TPS socket (default 12s)
	ForceIFrameTimeout time.Duration // Ephemeral :8091 CTRL 1032 timeout (default 3s)

	// DialContext optionally supplies a custom TCP dialer (e.g. proxy or test stub).
	DialContext func(ctx context.Context, network, addr string) (net.Conn, error)

	// ForceIFrameFunc optionally overrides MakeKeyFrame behavior.
	ForceIFrameFunc func(ctx context.Context, channel, stream int) error
}

// ForceIFrame requests an immediate IDR keyframe over the camera's TCP 8091
// control plane (SYSTEM_CONTROL_MESSAGE / Msg_code="1032").
//
// For single-channel IPCs (channel <= 0), it sends:
//
//	<REQUEST_PARAM Camera="0" Stream="%d"/>
//
// (TR38Y51 IPC firmware rejects StreamIndex/ChannelId with Msg_flag="-1".)
//
// For multi-channel NVRs (channel > 0), it sends:
//
//	<REQUEST_PARAM Camera="0" StreamIndex="%d" ChannelId="%d"/>
func (c *Client) ForceIFrame(ctx context.Context, channel, stream int) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if stream < 0 {
		stream = 0
	}
	msgCh := 0
	var body string
	if channel <= 0 {
		body = fmt.Sprintf(`<REQUEST_PARAM Camera="0" Stream="%d"/>`, stream)
	} else {
		msgCh = channel
		body = fmt.Sprintf(`<REQUEST_PARAM Camera="0" StreamIndex="%d" ChannelId="%d"/>`, stream, channel)
	}
	_, err := c.doOK(ctx, MsgTypeControl, CodeCtrlForceIFrame, msgCh, body)
	return err
}

func resolveCtrlPort(port int) int {
	if port <= 0 || port == DefaultHTTPPort || port == 443 || port == 8080 {
		return DefaultPort
	}
	return port
}

// ForceIFrame dials an ephemeral TCP 8091 control connection with a short 3s
// timeout, authenticates, sends CTRL 1032 ForceIFrame, and immediately closes
// the socket so Seetong's single-session comm_server slot is never held.
func ForceIFrame(ctx context.Context, opts RealPlayOptions, channel, stream int) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	host := strings.TrimSpace(opts.Host)
	if host == "" {
		return fmt.Errorf("seetong: force iframe: empty host: %w", ErrInvalidParam)
	}
	if stream < 0 {
		stream = 0
	}
	to := opts.ForceIFrameTimeout
	if to <= 0 {
		to = defaultForceIFrameTimeout
	}
	reqCtx := ctx
	var cancel context.CancelFunc
	if dl, ok := ctx.Deadline(); !ok || time.Until(dl) > to {
		reqCtx, cancel = context.WithTimeout(ctx, to)
		defer cancel()
	}

	port := resolveCtrlPort(opts.Port)
	cli := New(host, port, opts.User, opts.Password, to)
	if opts.DialContext != nil {
		cli.SetDialContext(opts.DialContext)
	}
	defer cli.Close()

	return cli.ForceIFrame(reqCtx, channel, stream)
}

// RealPlaySession is an active pure-Go Seetong/Topsee native TPS TCP 555
// realtime media stream delivering video (Annex-B H.264/H.265) and audio
// (raw G.711U/G.711A/AAC) dahua.MediaFrame units.
//
// It satisfies livehub.StreamSource (ReadFrame, MakeKeyFrame, Close).
type RealPlaySession struct {
	host       string
	tpsPort    int
	channel    int
	stream     int
	streamID   string
	opts       RealPlayOptions
	conn       net.Conn
	br         *bufio.Reader
	readIdle   time.Duration

	videoCodec         dahua.CodecType
	width              int
	height             int
	fps                int
	bitrate            int
	audioCodec         dahua.CodecType
	audioSampleRate    int
	audioChannels      int
	audioBitsPerSample int

	// Owned exclusively by ReadFrame caller.
	videoTS  ts32Unwrapper
	audioTS  ts32Unwrapper
	videoSeq uint32
	audioSeq uint32

	writeMu    sync.Mutex // serializes TPS TCP 555 outbound XML (keepalive + CMD_STREAM_STOP)
	deadlineMu sync.Mutex // guards closed check + conn.SetReadDeadline
	forceMu    sync.Mutex // serializes ephemeral :8091 CTRL 1032 calls

	sessionCtx    context.Context
	sessionCancel context.CancelFunc
	kaStop        chan struct{}
	kaWG          sync.WaitGroup

	bytesReceived atomic.Uint64
	closed        atomic.Bool
	closeOnce     sync.Once
}

// OpenRealPlay dials a Seetong/Topsee device on its native TPS TCP port
// (default 555), authenticates with USER_AUTH_MESSAGE / CMD_USER_AUTH, starts
// streaming via LIVE_STREAM_MESSAGE / CMD_STREAM_START, and launches a 10s
// background TPS_HEARTBEAT_MESSAGE keepalive loop.
//
// channel <= 0 targets single-channel IPCs (omitting ChannelId); channel > 0
// targets multi-channel NVRs. stream is 0 (Main) or 1 (Sub).
func OpenRealPlay(ctx context.Context, opts RealPlayOptions, channel, stream int) (*RealPlaySession, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	host := strings.TrimSpace(opts.Host)
	if host == "" {
		return nil, fmt.Errorf("seetong: realplay: empty host: %w", ErrInvalidParam)
	}
	if stream < 0 {
		return nil, fmt.Errorf("seetong: realplay: invalid stream %d: %w", stream, ErrInvalidParam)
	}
	if channel < 0 {
		channel = 0
	}

	tpsPort := opts.TPSPort
	if tpsPort <= 0 {
		tpsPort = DefaultTPSPort
	}
	ctrlPort := resolveCtrlPort(opts.Port)
	rtspPort := opts.RTSPPort
	if rtspPort <= 0 {
		rtspPort = DefaultRTSPPort
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = defaultRealPlayTimeout
	}
	hbInterval := opts.HeartbeatInterval
	if hbInterval <= 0 {
		hbInterval = defaultRealPlayHeartbeat
	}
	readIdle := opts.ReadIdleTimeout
	if readIdle <= 0 {
		readIdle = defaultRealPlayReadIdle
	}

	dialFn := opts.DialContext
	if dialFn == nil {
		dialFn = proxy.DialContextWithTimeoutFunc(timeout)
	}

	hsDeadline := time.Now().Add(timeout)
	if cdl, ok := ctx.Deadline(); ok && cdl.Before(hsDeadline) {
		hsDeadline = cdl
	}

	dialCtx, dialCancel := context.WithDeadline(ctx, hsDeadline)
	addr := net.JoinHostPort(host, strconv.Itoa(tpsPort))
	conn, err := dialFn(dialCtx, "tcp", addr)
	dialCancel()
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("seetong: dial tps %s: %w", addr, err)
	}
	if tc, ok := conn.(*net.TCPConn); ok {
		_ = tc.SetNoDelay(true)
	}

	br := bufio.NewReaderSize(conn, 64*1024)

	var hsMu sync.Mutex
	hsDone := false
	_ = conn.SetDeadline(hsDeadline)
	stopCancel := bindContextCancel(ctx, func() {
		hsMu.Lock()
		if !hsDone {
			_ = conn.SetDeadline(time.Now())
		}
		hsMu.Unlock()
	})
	abort := func(cause error) (*RealPlaySession, error) {
		hsMu.Lock()
		hsDone = true
		hsMu.Unlock()
		stopCancel()
		_ = conn.Close()
		if ctx.Err() != nil && !errors.Is(cause, ErrAuthFailed) {
			return nil, ctx.Err()
		}
		return nil, cause
	}

	// Step 1: USER_AUTH_MESSAGE / CMD_USER_AUTH (AuthMethod="1").
	authBody := fmt.Sprintf(`<USER_AUTH_PARAM Username="%s" Password="%s" AuthMethod="1"/>`,
		EscapeXMLAttr(opts.User), EscapeXMLAttr(opts.Password))
	if err := WriteFrame(conn, buildTPSEnvelope(MsgTypeUserAuth, CodeTPSUserAuth, authBody)); err != nil {
		return abort(fmt.Errorf("seetong: tps auth write %s: %w", addr, err))
	}

	authEnv, err := readTPSHandshakeEnvelope(br, MsgTypeUserAuth, "")
	if err != nil {
		return abort(fmt.Errorf("seetong: tps auth %s: %w", addr, err))
	}
	if authEnv.FlagInt() < 0 {
		return abort(fmt.Errorf("%w: flag=%d", ErrAuthFailed, authEnv.FlagInt()))
	}
	authElems, err := parseXMLFragment(authEnv.Body.InnerXML)
	if err != nil {
		return abort(fmt.Errorf("%w: malformed auth response: %v", ErrAuthFailed, err))
	}
	authResp := findElem(authElems, "USER_AUTH_RESPONSE")
	if authResp == nil {
		return abort(fmt.Errorf("%w: missing USER_AUTH_RESPONSE", ErrAuthFailed))
	}
	if res := strings.ToLower(strings.TrimSpace(authResp.AttrOr("Result", ""))); res == "fail" || res == "failed" || res == "error" || res == "false" {
		return abort(fmt.Errorf("%w: result=%s", ErrAuthFailed, res))
	}

	// Step 2: LIVE_STREAM_MESSAGE / CMD_STREAM_START.
	var startBody string
	if channel > 0 {
		startBody = fmt.Sprintf(`<STREAM_START_PARAM VideoStream="%d" AudioEnable="1" UseTcp="1" ChannelId="%d"/>`, stream, channel)
	} else {
		startBody = fmt.Sprintf(`<STREAM_START_PARAM VideoStream="%d" AudioEnable="1" UseTcp="1"/>`, stream)
	}
	if err := WriteFrame(conn, buildTPSEnvelope(MsgTypeLiveStream, CodeStreamStart, startBody)); err != nil {
		return abort(fmt.Errorf("seetong: tps stream start write %s: %w", addr, err))
	}

	startEnv, err := readTPSHandshakeEnvelope(br, MsgTypeLiveStream, CodeStreamStart)
	if err != nil {
		return abort(fmt.Errorf("seetong: tps stream start %s: %w", addr, err))
	}
	if flag := startEnv.FlagInt(); flag < 0 {
		return abort(&ProtocolError{
			MsgType: MsgTypeLiveStream,
			MsgCode: CodeStreamStart,
			MsgFlag: flag,
			Detail:  strings.TrimSpace(string(sanitizeXMLBytes(startEnv.Body.InnerXML))),
		})
	}

	startElems, err := parseXMLFragment(startEnv.Body.InnerXML)
	if err != nil {
		return abort(fmt.Errorf("seetong: tps stream start parse %s: %w", addr, err))
	}

	var (
		streamID           string
		videoCodec         = dahua.CodecUnknown
		width, height, fps int
		bitrate            int
		audioCodec         = dahua.CodecUnknown
		audioSR            = 8000
		audioCh            = 1
		audioBPS           = 0
	)
	if transEl := findElem(startElems, "TRANS_PARAM"); transEl != nil {
		streamID = strings.TrimSpace(transEl.AttrOr("StreamID", ""))
	}
	if videoEl := findElem(startElems, "VIDEO_PARAM"); videoEl != nil {
		videoCodec = normalizeTPSVideoEncoder(videoEl.AttrOr("Encoder", ""))
		width = videoEl.AttrInt("Width", 0)
		height = videoEl.AttrInt("Height", 0)
		fps = videoEl.AttrInt("Framerate", 0)
		bitrate = videoEl.AttrInt("Bitrate", 0)
	}
	if audioEl := findElem(startElems, "AUDIO_PARAM"); audioEl != nil {
		audioCodec = normalizeTPSAudioEncoder(audioEl.AttrOr("Encoder", ""))
		if sr := audioEl.AttrInt("SampleRate", 0); sr > 0 {
			audioSR = sr
		}
		if ch := audioEl.AttrInt("Channels", 0); ch > 0 {
			audioCh = ch
		}
		if sw := audioEl.AttrInt("SampleWidth", 0); sw > 0 {
			audioBPS = sw
		}
	}

	// Finish handshake deadline management cleanly before entering streaming mode.
	hsMu.Lock()
	hsDone = true
	hsMu.Unlock()
	stopCancel()
	if ctx.Err() != nil {
		_ = conn.Close()
		return nil, ctx.Err()
	}
	_ = conn.SetDeadline(time.Time{})

	normOpts := opts
	normOpts.Host = host
	normOpts.Port = ctrlPort
	normOpts.TPSPort = tpsPort
	normOpts.RTSPPort = rtspPort

	sessCtx, sessCancel := context.WithCancel(context.Background())
	sess := &RealPlaySession{
		host:               host,
		tpsPort:            tpsPort,
		channel:            channel,
		stream:             stream,
		streamID:           streamID,
		opts:               normOpts,
		conn:               conn,
		br:                 br,
		readIdle:           readIdle,
		videoCodec:         videoCodec,
		width:              width,
		height:             height,
		fps:                fps,
		bitrate:            bitrate,
		audioCodec:         audioCodec,
		audioSampleRate:    audioSR,
		audioChannels:      audioCh,
		audioBitsPerSample: audioBPS,
		sessionCtx:         sessCtx,
		sessionCancel:      sessCancel,
		kaStop:             make(chan struct{}),
	}

	// Step 3: Start 10s TPS_HEARTBEAT_MESSAGE keepalive loop.
	sess.kaWG.Add(1)
	go sess.keepaliveLoop(hbInterval)

	return sess, nil
}

// OpenRealPlay opens a native TPS TCP 555 RealPlay session using this Client's
// host, ports, credentials, timeout, and custom DialContext.
func (c *Client) OpenRealPlay(ctx context.Context, channel, stream int) (*RealPlaySession, error) {
	c.mu.Lock()
	opts := RealPlayOptions{
		Host:        c.host,
		Port:        c.port,
		TPSPort:     DefaultTPSPort,
		RTSPPort:    c.rtspPort,
		User:        c.username,
		Password:    c.password,
		Timeout:     c.timeout,
		DialContext: c.dialContext,
	}
	c.mu.Unlock()
	return OpenRealPlay(ctx, opts, channel, stream)
}

// StreamID returns the StreamID negotiated in <TRANS_PARAM>.
func (s *RealPlaySession) StreamID() string { return s.streamID }

// VideoCodec returns the negotiated or detected video codec.
func (s *RealPlaySession) VideoCodec() dahua.CodecType { return s.videoCodec }

// AudioCodec returns the negotiated audio codec (or CodecUnknown if omitted).
func (s *RealPlaySession) AudioCodec() dahua.CodecType { return s.audioCodec }

// Width returns the video width advertised in <VIDEO_PARAM>.
func (s *RealPlaySession) Width() int { return s.width }

// Height returns the video height advertised in <VIDEO_PARAM>.
func (s *RealPlaySession) Height() int { return s.height }

// FPS returns the video framerate advertised in <VIDEO_PARAM>.
func (s *RealPlaySession) FPS() int { return s.fps }

// BytesReceived returns the total wire bytes read on the TPS TCP 555 stream.
func (s *RealPlaySession) BytesReceived() uint64 { return s.bytesReceived.Load() }

// ReadFrame reads the next in-band binary 0x1A2B3C4D media frame from the TPS
// TCP 555 connection, skipping XML heartbeat/notification packets cleanly.
func (s *RealPlaySession) ReadFrame(ctx context.Context) (dahua.MediaFrame, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if s.closed.Load() {
		return dahua.MediaFrame{}, io.EOF
	}
	if err := ctx.Err(); err != nil {
		return dahua.MediaFrame{}, err
	}

	stopCancel := bindContextCancel(ctx, func() {
		s.deadlineMu.Lock()
		if !s.closed.Load() {
			_ = s.conn.SetReadDeadline(time.Now())
		}
		s.deadlineMu.Unlock()
	})
	defer stopCancel()

	for {
		if s.closed.Load() {
			return dahua.MediaFrame{}, io.EOF
		}
		if err := ctx.Err(); err != nil {
			return dahua.MediaFrame{}, err
		}

		dl := time.Now().Add(s.readIdle)
		usingCtxDeadline := false
		if cdl, ok := ctx.Deadline(); ok && cdl.Before(dl) {
			dl = cdl
			usingCtxDeadline = true
		}
		s.deadlineMu.Lock()
		if s.closed.Load() {
			s.deadlineMu.Unlock()
			return dahua.MediaFrame{}, io.EOF
		}
		_ = s.conn.SetReadDeadline(dl)
		s.deadlineMu.Unlock()

		raw, err := ReadFrame(s.br)
		if err != nil {
			if s.closed.Load() {
				return dahua.MediaFrame{}, io.EOF
			}
			if ctx.Err() != nil {
				return dahua.MediaFrame{}, ctx.Err()
			}
			if usingCtxDeadline {
				var ne net.Error
				if errors.As(err, &ne) && ne.Timeout() {
					return dahua.MediaFrame{}, context.DeadlineExceeded
				}
			}
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return dahua.MediaFrame{}, io.EOF
			}
			return dahua.MediaFrame{}, fmt.Errorf("seetong: tps read %s:%d: %w", s.host, s.tpsPort, err)
		}
		s.bytesReceived.Add(uint64(FrameHeaderSize + len(raw)))

		// Skip non-0x1A2B3C4D XML frames (heartbeat ACKs, notifications, stop ACKs).
		if !isTPSMediaFrame(raw) {
			continue
		}
		if len(raw) < tpsMediaHeaderSize {
			continue
		}

		trackID := raw[4]
		frameType := raw[5]
		dataLen := binary.LittleEndian.Uint32(raw[8:12])
		ts32 := binary.LittleEndian.Uint32(raw[12:16])

		avail := len(raw) - tpsMediaHeaderSize
		payLen := avail
		if uint64(dataLen) < uint64(avail) {
			payLen = int(dataLen)
		}
		if payLen <= 0 {
			continue
		}

		isAudio := frameType == 2 || trackID == 2 || trackID == 3
		paySlice := raw[tpsMediaHeaderSize : tpsMediaHeaderSize+payLen]
		if !isAudio {
			paySlice = stripTPSVideoTrailer(paySlice)
			if len(paySlice) == 0 {
				continue
			}
		}

		payload := make([]byte, len(paySlice))
		copy(payload, paySlice)

		if isAudio {
			return s.buildAudioFrame(ts32, payload), nil
		}
		return s.buildVideoFrame(frameType, ts32, payload), nil
	}
}

func (s *RealPlaySession) buildVideoFrame(frameType byte, ts32 uint32, payload []byte) dahua.MediaFrame {
	tsMs := s.videoTS.Unwrap(ts32)
	s.videoSeq++

	codec, hasIDR := classifyTPSAnnexB(payload, s.videoCodec)
	if codec != dahua.CodecUnknown {
		s.videoCodec = codec
	}
	isKey := frameType == 1 || hasIDR

	return dahua.MediaFrame{
		Kind:        dahua.FrameVideo,
		Codec:       codec,
		IsKeyframe:  isKey,
		Channel:     uint8(s.channel),
		Sequence:    s.videoSeq,
		PTSMs:       uint16(tsMs & 0xFFFF),
		TimestampMs: tsMs,
		Width:       s.width,
		Height:      s.height,
		FPS:         s.fps,
		Payload:     payload,
	}
}

func (s *RealPlaySession) buildAudioFrame(ts32 uint32, payload []byte) dahua.MediaFrame {
	tsMs := s.audioTS.Unwrap(ts32)
	s.audioSeq++

	aCodec := s.audioCodec
	if aCodec == dahua.CodecUnknown {
		aCodec = dahua.CodecG711U
	}
	sr := s.audioSampleRate
	ch := s.audioChannels
	if aCodec == dahua.CodecAAC {
		if adtsSR, adtsCh, ok := parseTPSADTSHeader(payload); ok {
			if sr <= 0 {
				sr = adtsSR
			}
			if ch <= 0 {
				ch = adtsCh
			}
		}
	}
	if sr <= 0 {
		sr = 8000
	}
	if ch <= 0 {
		ch = 1
	}
	bps := s.audioBitsPerSample
	if bps <= 0 {
		if aCodec == dahua.CodecAAC {
			bps = 16
		} else {
			bps = 8
		}
	}

	return dahua.MediaFrame{
		Kind:          dahua.FrameAudio,
		Codec:         aCodec,
		Channel:       uint8(s.channel),
		Sequence:      s.audioSeq,
		PTSMs:         uint16(tsMs & 0xFFFF),
		TimestampMs:   tsMs,
		SampleRate:    sr,
		Channels:      ch,
		BitsPerSample: bps,
		Payload:       payload,
	}
}

// MakeKeyFrame requests an immediate IDR keyframe via an ephemeral TCP 8091
// CTRL 1032 call (3s bounded timeout, serialized across concurrent callers so
// Seetong's single-session comm_server slot is never contended).
func (s *RealPlaySession) MakeKeyFrame() error {
	if s.closed.Load() {
		return ErrSessionClosed
	}
	s.forceMu.Lock()
	defer s.forceMu.Unlock()
	if s.closed.Load() {
		return ErrSessionClosed
	}

	to := s.opts.ForceIFrameTimeout
	if to <= 0 {
		to = defaultForceIFrameTimeout
	}
	ctx, cancel := context.WithTimeout(s.sessionCtx, to)
	defer cancel()

	if s.opts.ForceIFrameFunc != nil {
		return s.opts.ForceIFrameFunc(ctx, s.channel, s.stream)
	}
	return ForceIFrame(ctx, s.opts, s.channel, s.stream)
}

// Close stops the background keepalive goroutine, sends a best-effort
// CMD_STREAM_STOP frame (500ms write deadline), and closes the TCP 555 socket.
// Safe to call multiple times and concurrently with ReadFrame/MakeKeyFrame.
func (s *RealPlaySession) Close() error {
	var firstErr error
	s.closeOnce.Do(func() {
		s.closed.Store(true)
		s.sessionCancel()
		close(s.kaStop)

		// Unblock any ReadFrame blocked on socket I/O immediately.
		s.deadlineMu.Lock()
		_ = s.conn.SetReadDeadline(time.Now())
		s.deadlineMu.Unlock()

		// Wait for keepalive goroutine to exit before sending CMD_STREAM_STOP.
		s.kaWG.Wait()

		// Send best-effort LIVE_STREAM_MESSAGE / CMD_STREAM_STOP with 500ms deadline.
		s.writeMu.Lock()
		stopBody := fmt.Sprintf(`<STREAM_STOP_PARAM StreamID="%s" UseTcp="1"/>`, EscapeXMLAttr(s.streamID))
		_ = s.conn.SetWriteDeadline(time.Now().Add(defaultStreamStopTimeout))
		_ = WriteFrame(s.conn, buildTPSEnvelope(MsgTypeLiveStream, CodeStreamStop, stopBody))
		s.writeMu.Unlock()

		firstErr = s.conn.Close()
	})
	return firstErr
}

func (s *RealPlaySession) keepaliveLoop(interval time.Duration) {
	defer s.kaWG.Done()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	hbFrame := buildTPSEnvelope(MsgTypeTPSHeartbeat, CodeHeartbeat, "")
	for {
		select {
		case <-s.kaStop:
			return
		case <-ticker.C:
			if s.closed.Load() {
				return
			}
			s.writeMu.Lock()
			if s.closed.Load() {
				s.writeMu.Unlock()
				return
			}
			_ = s.conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
			_ = WriteFrame(s.conn, hbFrame)
			_ = s.conn.SetWriteDeadline(time.Time{})
			s.writeMu.Unlock()
		}
	}
}

// --- TPS Wire & Media Helpers ---

func buildTPSEnvelope(msgType, msgCode, bodyXML string) []byte {
	var b strings.Builder
	b.Grow(192 + len(bodyXML))
	b.WriteString("<?xml version=\"1.0\" encoding=\"GB2312\" ?>\n<XML_TOPSEE>\n<MESSAGE_HEADER Msg_type=\"")
	b.WriteString(EscapeXMLAttr(msgType))
	b.WriteString("\" Msg_code=\"")
	b.WriteString(EscapeXMLAttr(msgCode))
	b.WriteString("\" Msg_flag=\"0\"/>\n")
	if bodyXML == "" {
		b.WriteString("<MESSAGE_BODY/>\n")
	} else {
		b.WriteString("<MESSAGE_BODY>\n")
		b.WriteString(bodyXML)
		b.WriteString("\n</MESSAGE_BODY>\n")
	}
	b.WriteString("</XML_TOPSEE>")
	return []byte(b.String())
}

func isTPSMediaFrame(payload []byte) bool {
	return len(payload) >= 4 && binary.LittleEndian.Uint32(payload[0:4]) == MediaFrameMagic
}

// stripTPSVideoTrailer removes the 16-byte Topsee TPS video frame footer that
// Seetong/Topsee cameras (verified across TR38Y22 Novatek NT9856x and TR38Y51
// HiSilicon Hi3516CV610, H.264/H.265/H.265+, Main & Sub) append inside dataLen
// on every video frame:
//
//	[0:4]   MediaFrameMagic (4D 3C 2B 1A == 0x1A2B3C4D little-endian)
//	[4]     fps / marker byte (e.g. 0x14 = 20fps)
//	[5:7]   0x00 0x00 reserved
//	[7]     keyframe flag (0x01 on I-frames, 0x00 on P-frames)
//	[8:12]  uint32-LE monotonic frame counter (frameSeq)
//	[12:16] uint32-LE last IDR keyframe counter (keySeq; == frameSeq on I-frames)
//
// Leaving this footer intact appends garbage bytes to every video slice NALU
// and — because bytes [5:8] on every I-frame are 00 00 01 (and on P-frames
// whenever frameSeq&0xFF == 0x01) — causes Annex-B splitters to synthesize a
// bogus 7- or 8-byte NALU (<frameSeq><keySeq>) with forbidden_zero_bit=1 or
// invalid/random NALU types, breaking strict MSE and hardware HEVC/H.264 decoders.
func stripTPSVideoTrailer(data []byte) []byte {
	if len(data) < tpsVideoTrailerSize {
		return data
	}
	tail := data[len(data)-tpsVideoTrailerSize:]
	if binary.LittleEndian.Uint32(tail[0:4]) != MediaFrameMagic {
		return data
	}
	if tail[5] != 0 || tail[6] != 0 || tail[7] > 1 {
		return data
	}
	frameSeq := binary.LittleEndian.Uint32(tail[8:12])
	keySeq := binary.LittleEndian.Uint32(tail[12:16])
	if tail[7] == 1 {
		if frameSeq != keySeq {
			return data
		}
	} else if (frameSeq - keySeq) >= 0x80000000 {
		return data
	}
	return data[:len(data)-tpsVideoTrailerSize]
}

// readTPSHandshakeEnvelope reads outer TPS frames until an XML envelope
// matching wantType (and optional wantCode) arrives, skipping pre-auth/stale
// 0x1A2B3C4D binary media frames as well as heartbeat and alarm XML pushes.
func readTPSHandshakeEnvelope(r io.Reader, wantType, wantCode string) (*Envelope, error) {
	for i := 0; i < maxTPSHandshakeSkip; i++ {
		raw, err := ReadFrame(r)
		if err != nil {
			return nil, err
		}
		if isTPSMediaFrame(raw) {
			continue
		}
		env, err := DecodeEnvelope(raw)
		if err != nil {
			return nil, err
		}
		if isUnsolicitedTPSXML(env) {
			continue
		}
		typeMatch := wantType == "" || strings.EqualFold(env.Header.MsgType, wantType)
		codeMatch := wantCode == "" || env.Header.MsgCode == "" || strings.EqualFold(env.Header.MsgCode, wantCode)
		if typeMatch && codeMatch {
			return env, nil
		}
	}
	return nil, fmt.Errorf("seetong: exceeded %d skipped TPS frames waiting for %s/%s", maxTPSHandshakeSkip, wantType, wantCode)
}

func isUnsolicitedTPSXML(env *Envelope) bool {
	if env == nil {
		return false
	}
	return strings.EqualFold(env.Header.MsgType, MsgTypeTPSHeartbeat) ||
		strings.EqualFold(env.Header.MsgType, MsgTypeHeartbeat) ||
		isUnsolicitedAlarm(env)
}

func normalizeTPSVideoEncoder(enc string) dahua.CodecType {
	u := strings.ToUpper(strings.TrimSpace(enc))
	switch {
	case strings.Contains(u, "265"), strings.Contains(u, "HEVC"):
		return dahua.CodecH265
	case strings.Contains(u, "264"), strings.Contains(u, "AVC"):
		return dahua.CodecH264
	default:
		return dahua.CodecUnknown
	}
}

func normalizeTPSAudioEncoder(enc string) dahua.CodecType {
	u := strings.ToUpper(strings.TrimSpace(enc))
	switch {
	case strings.Contains(u, "PCMA"), strings.Contains(u, "G711A"), strings.Contains(u, "G.711A"), strings.Contains(u, "ALAW"), strings.Contains(u, "A-LAW"):
		return dahua.CodecG711A
	case strings.Contains(u, "PCMU"), strings.Contains(u, "G711U"), strings.Contains(u, "G.711U"), strings.Contains(u, "G711"), strings.Contains(u, "G.711"), strings.Contains(u, "ULAW"), strings.Contains(u, "MU-LAW"):
		return dahua.CodecG711U
	case strings.Contains(u, "AAC"):
		return dahua.CodecAAC
	default:
		return dahua.CodecUnknown
	}
}

// ts32Unwrapper converts unsigned 32-bit millisecond counters (wrapping every
// ~49.7 days at 0xFFFFFFFF -> 0) into a monotonically non-decreasing int64
// millisecond timeline. Video and audio tracks maintain separate instances.
type ts32Unwrapper struct {
	init      bool
	lastTS    uint32
	unwrapped int64
}

func (u *ts32Unwrapper) Unwrap(ts32 uint32) int64 {
	if !u.init {
		u.init = true
		u.lastTS = ts32
		u.unwrapped = int64(ts32)
		return u.unwrapped
	}
	diff := ts32 - u.lastTS
	if diff == 0 {
		return u.unwrapped
	}
	if diff < 0x80000000 {
		// Normal forward advance or clean 32-bit wraparound.
		u.unwrapped += int64(diff)
		u.lastTS = ts32
		return u.unwrapped
	}
	// Minor backward jitter keeps unwrapped monotonic; large backward resets
	// (e.g. encoder counter reset to 0) re-anchor lastTS without stepping back.
	const maxMinorBackwardMs = uint32(5000)
	back := uint32(0) - diff
	if back > maxMinorBackwardMs {
		u.lastTS = ts32
	}
	return u.unwrapped
}

// classifyTPSAnnexB inspects Annex-B start-code NALUs to resolve H.265 vs H.264
// and detect IDR keyframes without misclassifying H.265 PREFIX_SEI (0x4E 0x01)
// or H.265 IDR_N_LP (0x28 0x01, whose low 5 bits equal H.264 PPS=8).
func classifyTPSAnnexB(payload []byte, hint dahua.CodecType) (codec dahua.CodecType, hasIDR bool) {
	var (
		hasHEVCVPS    bool
		hasHEVCSPS    bool
		hasHEVCPPS    bool
		hasHEVCIDR    bool
		hasHEVCSEI    bool
		hasH264SPS    bool
		hasH264PPS    bool
		hasH264IDR    bool
		hasH264NonIDR bool
	)

	n := len(payload)
	for i := 0; i <= n-4; {
		scLen := 0
		if payload[i] == 0x00 && payload[i+1] == 0x00 {
			if payload[i+2] == 0x01 {
				scLen = 3
			} else if i+3 < n && payload[i+2] == 0x00 && payload[i+3] == 0x01 {
				scLen = 4
			}
		}
		if scLen == 0 {
			i++
			continue
		}
		nalStart := i + scLen
		if nalStart >= n {
			break
		}
		b0 := payload[nalStart]
		var b1 byte
		hasB1 := nalStart+1 < n
		if hasB1 {
			b1 = payload[nalStart+1]
		}

		// HEVC 2-byte NALU header: forbidden_zero_bit(1)=0, nal_unit_type(6),
		// nuh_layer_id(6)=0 (single-layer), nuh_temporal_id_plus1(3)!=0.
		if hasB1 && (b0&0x81) == 0 && (b1&0xF8) == 0 && (b1&0x07) != 0 {
			hevcType := (b0 >> 1) & 0x3F
			switch hevcType {
			case 32:
				hasHEVCVPS = true
			case 33:
				hasHEVCSPS = true
			case 34:
				hasHEVCPPS = true
			case 19, 20, 21:
				hasHEVCIDR = true
			case 39, 40:
				// HEVC Prefix/Suffix SEI (0x4E 0x01 / 0x50 0x01) — never H.264!
				hasHEVCSEI = true
			}
		}

		// H.264 1-byte NALU header: forbidden_zero_bit(1)=0, nal_ref_idc(2), nal_unit_type(5).
		if (b0 & 0x80) == 0 {
			h264Type := b0 & 0x1F
			switch h264Type {
			case 7:
				hasH264SPS = true
			case 8:
				hasH264PPS = true
			case 5:
				hasH264IDR = true
			case 1:
				if (b0 & 0x60) != 0 {
					hasH264NonIDR = true
				}
			}
		}

		i = nalStart + 1
	}

	codec = hint
	switch {
	case hasHEVCVPS && (hasHEVCSPS || hasHEVCPPS || hasHEVCIDR):
		codec = dahua.CodecH265
	case hasHEVCVPS || (hasHEVCSPS && hasHEVCPPS):
		codec = dahua.CodecH265
	case hasH264SPS && (hasH264PPS || hasH264IDR):
		codec = dahua.CodecH264
	case hasH264SPS && !hasHEVCVPS && !hasHEVCSPS:
		codec = dahua.CodecH264
	case codec != dahua.CodecUnknown:
		// Keep negotiated VIDEO_PARAM / previously detected codec.
	case hasHEVCSEI || hasHEVCIDR:
		codec = dahua.CodecH265
	case hasH264IDR || hasH264NonIDR:
		codec = dahua.CodecH264
	}

	switch codec {
	case dahua.CodecH265:
		hasIDR = hasHEVCIDR
	case dahua.CodecH264:
		hasIDR = hasH264IDR
	default:
		hasIDR = hasHEVCIDR || hasH264IDR
	}
	return codec, hasIDR
}

var tpsADTSSampleRates = [16]int{
	96000, 88200, 64000, 48000, 44100, 32000, 24000, 22050,
	16000, 12000, 11025, 8000, 7350, 0, 0, 0,
}

func parseTPSADTSHeader(data []byte) (sampleRate, channels int, ok bool) {
	if len(data) < 7 || data[0] != 0xFF || (data[1]&0xF0) != 0xF0 {
		return 0, 0, false
	}
	frameLen := (int(data[3]&0x03) << 11) | (int(data[4]) << 3) | (int(data[5]) >> 5)
	if frameLen < 7 || frameLen > len(data) {
		return 0, 0, false
	}
	srIdx := (data[2] >> 2) & 0x0F
	sr := tpsADTSSampleRates[srIdx]
	ch := int(((data[2] & 0x01) << 2) | (data[3] >> 6))
	return sr, ch, true
}

// bindContextCancel binds onCancel to ctx cancellation and returns a stop
// function that waits for any already-started callback to finish before
// returning, preventing late deadline mutations on subsequent socket I/O.
func bindContextCancel(ctx context.Context, onCancel func()) func() {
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
