package xiongmai

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/proxy"
)

// Sofia binary TCP :34567 realtime live monitoring (OPMonitor) message IDs.
const (
	MsgMonitorReq      uint16 = 1410 // OPMonitor Start / Stop / ForceIFrame on control socket
	MsgMonitorRsp      uint16 = 1411
	MsgMonitorData     uint16 = 1412 // Binary XMHead media payload on data socket
	MsgMonitorClaim    uint16 = 1413 // OPMonitor Claim on 2nd data TCP socket (sent before Start)
	MsgMonitorClaimRsp uint16 = 1414
)

// ErrRealPlayClosed is returned when an operation is attempted on a closed
// RealPlaySession.
var ErrRealPlayClosed = errors.New("xiongmai: realplay session closed")

const (
	defaultRealPlayTimeout   = 10 * time.Second
	defaultRealPlayKeepAlive = 15 * time.Second
	defaultRealPlayReadIdle  = 10 * time.Second
	minKeepAliveInterval     = 3 * time.Second
	realPlayStopTimeout      = 1 * time.Second
	realPlayForceTimeout     = 2 * time.Second
	realPlayKeepAliveTimeout = 3 * time.Second
	maxReusablePktBufBytes   = 256 << 10
	maxLiveDemuxBufBytes     = 2 << 20
	maxSkippedControlPackets = 32
)

// DialFunc establishes a TCP connection (compatible with proxy.RouterDialer.DialContext).
type DialFunc func(ctx context.Context, network, addr string) (net.Conn, error)

// RealPlayOptions configures a pure-Go Xiongmai Sofia TCP :34567 RealPlay session.
type RealPlayOptions struct {
	Host              string        // Camera/NVR IP or hostname (required)
	Port              int           // Sofia TCP port (defaults to 34567; HTTP 80/443 map to 34567 unless ForcePort is true)
	ForcePort         bool          // When true, dial Port verbatim even when Port is 80 or 443
	Username          string        // Device username (defaults to "admin" when empty)
	Password          string        // Device password (never logged)
	Timeout           time.Duration // Dial and handshake RPC timeout (defaults to 10s)
	KeepAliveInterval time.Duration // Control-socket MsgID 1006 keepalive period (defaults to 15s, capped by AliveInterval/2)
	ReadIdleTimeout   time.Duration // Per-read idle timeout on the data socket (defaults to 10s)
	DialContext       DialFunc      // Optional custom TCP dialer (e.g. proxy.RouterDialer.DialContext)
}

// RealPlaySession is an active pure-Go Xiongmai Sofia TCP :34567 dual-socket
// live media session delivering demuxed video (Annex-B H.264/H.265) and audio
// (G.711A/G.711U/AAC/PCM) dahua.MediaFrame units.
//
// It satisfies livehub.StreamSource (ReadFrame, MakeKeyFrame, Close).
type RealPlaySession struct {
	ctrlConn   net.Conn
	dataConn   net.Conn
	sessionID  uint32
	sessHex    string
	loginInfo  LoginInfo
	channel    int    // 0-based channel index
	stream     int    // 0=Main, >=1=Extra1
	streamType string // "Main" or "Extra1"

	ctrlMu         sync.Mutex
	ctrlSeq        uint32
	ctrlDeadlineMu sync.Mutex // guards ctrlConn deadline updates (never held across blocking I/O)

	dataDeadlineMu sync.Mutex // guards dataConn deadline updates (never held across blocking I/O)
	readIdle       time.Duration
	pktBuf         []byte
	demux          *XMLiveDemuxer
	pending        []dahua.MediaFrame
	stickyErr      error

	kaStop    chan struct{}
	kaDone    chan struct{}
	kaRunning bool

	bytesReceived atomic.Uint64
	closed        atomic.Bool
	closeOnce     sync.Once
}

// OpenRealPlay dials a Xiongmai/XMEye/iCSee camera or NVR over Sofia TCP :34567
// using dual sockets:
//  1. Control socket: Login (MsgID 1000) + background KeepAlive (MsgID 1006).
//  2. Data socket: OPMonitor Claim (MsgID 1413) FIRST.
//  3. Control socket: OPMonitor Start (MsgID 1410) SECOND.
//
// channel0 is 0-based; stream is 0 (Main) or >=1 (Extra1).
func OpenRealPlay(ctx context.Context, opts RealPlayOptions, channel0, stream int) (*RealPlaySession, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	host := strings.TrimSpace(opts.Host)
	if host == "" {
		return nil, errors.New("xiongmai: OpenRealPlay requires a non-empty Host")
	}
	if channel0 < 0 {
		return nil, fmt.Errorf("xiongmai: OpenRealPlay invalid channel %d (must be >= 0)", channel0)
	}
	if stream < 0 {
		return nil, fmt.Errorf("xiongmai: OpenRealPlay invalid stream %d (must be >= 0)", stream)
	}

	port := opts.Port
	if port <= 0 || (!opts.ForcePort && (port == 80 || port == 443)) {
		port = DefaultSofiaPort
	}
	user := opts.Username
	if user == "" {
		user = "admin"
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = defaultRealPlayTimeout
	}
	readIdle := opts.ReadIdleTimeout
	if readIdle <= 0 {
		readIdle = defaultRealPlayReadIdle
	}
	streamType := "Main"
	if stream >= 1 {
		streamType = "Extra1"
	}

	addr := net.JoinHostPort(host, fmt.Sprintf("%d", port))
	dial := func(dctx context.Context) (net.Conn, error) {
		if opts.DialContext != nil {
			return opts.DialContext(dctx, "tcp", addr)
		}
		return proxy.DialContextWithTimeout(dctx, "tcp", addr, timeout)
	}

	handshakeDL := time.Now().Add(timeout)
	if cdl, ok := ctx.Deadline(); ok && cdl.Before(handshakeDL) {
		handshakeDL = cdl
	}
	dialCtx, dialCancel := context.WithDeadline(ctx, handshakeDL)
	defer dialCancel()

	// 1. Dial control socket & authenticate via Sofia Login (MsgID 1000).
	ctrlConn, err := dial(dialCtx)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDialUnreachable, err)
	}
	stopCtrlCancel := context.AfterFunc(ctx, func() {
		_ = ctrlConn.SetDeadline(time.Now())
	})

	cleanupCtrl := func(loggedIn bool, sessID, seq uint32, sessHex string) {
		stopCtrlCancel()
		if loggedIn {
			_ = ctrlConn.SetDeadline(time.Now().Add(realPlayStopTimeout))
			body, _ := json.Marshal(map[string]any{"Name": "", "SessionID": sessHex})
			_, _ = ctrlConn.Write(encodeSofiaPacket(sessID, seq, MsgLogoutReq, append(body, '\n', 0x00)))
		}
		_ = ctrlConn.Close()
	}

	var ctrlSeq uint32
	loginPayload := map[string]any{
		"EncryptType": "MD5",
		"LoginType":   "DVRIP-Web",
		"PassWord":    MD5_8(opts.Password),
		"UserName":    user,
	}
	loginRsp, loginHdr, err := sofiaJSONRPC(ctrlConn, handshakeDL, 0, ctrlSeq, MsgLoginReq, MsgLoginRsp, loginPayload)
	ctrlSeq++
	if err != nil {
		cleanupCtrl(false, 0, 0, "")
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("xiongmai realplay login: %w", err)
	}
	if ret := extractRet(loginRsp); ret != RetOK {
		cleanupCtrl(false, 0, 0, "")
		return nil, &RetError{Op: "login", Ret: ret}
	}

	sessHex, _ := loginRsp["SessionID"].(string)
	sessID := parseSessionHex(sessHex)
	if sessID == 0 && loginHdr.SessionID != 0 {
		sessID = loginHdr.SessionID
	}
	if sessHex == "" {
		sessHex = fmt.Sprintf("0x%08X", sessID)
	}

	info := LoginInfo{
		SessionIDHex:  sessHex,
		SessionIDNum:  sessID,
		ChannelNum:    intFieldAny(loginRsp, "ChannelNum"),
		ExtraChannel:  intFieldAny(loginRsp, "ExtraChannel"),
		DeviceType:    strings.TrimSpace(stringFieldAny(loginRsp, "DeviceType", "DeviceType ")),
		AliveInterval: intFieldAny(loginRsp, "AliveInterval"),
		DataUseAES:    boolFieldAny(loginRsp, "DataUseAES"),
		TransportName: "sofia-tcp",
	}

	// 2. Dial 2nd TCP data socket & send OPMonitor Claim (MsgID 1413) FIRST.
	dataConn, err := dial(dialCtx)
	if err != nil {
		cleanupCtrl(true, sessID, ctrlSeq, sessHex)
		return nil, fmt.Errorf("%w (data socket): %v", ErrDialUnreachable, err)
	}
	stopDataCancel := context.AfterFunc(ctx, func() {
		_ = dataConn.SetDeadline(time.Now())
	})
	cleanupAll := func() {
		stopDataCancel()
		_ = dataConn.Close()
		cleanupCtrl(true, sessID, ctrlSeq, sessHex)
	}

	claimPayload := buildOPMonitorPayload("Claim", channel0, streamType, sessHex)
	claimRaw, err := json.Marshal(claimPayload)
	if err != nil {
		cleanupAll()
		return nil, err
	}
	_ = dataConn.SetDeadline(handshakeDL)
	if _, err := dataConn.Write(encodeSofiaPacket(sessID, 0, MsgMonitorClaim, append(claimRaw, '\n', 0x00))); err != nil {
		cleanupAll()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("xiongmai realplay write OPMonitor.Claim: %w", err)
	}

	var earlyMedia [][]byte
	claimHdr, claimBody, err := readSofiaPacketAlloc(dataConn)
	if err != nil {
		cleanupAll()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("xiongmai realplay read OPMonitor.Claim: %w", err)
	}
	if claimHdr.MessageID == MsgMonitorData {
		if len(claimBody) > 0 {
			earlyMedia = append(earlyMedia, claimBody)
		}
	} else {
		// Handle multi-packet Claim response if ever fragmented.
		var assembled bytes.Buffer
		assembled.Write(claimBody)
		hdr := claimHdr
		for hdr.TotalPacket > 1 && int(hdr.CurPacket)+1 < int(hdr.TotalPacket) {
			nextHdr, nextBody, rerr := readSofiaPacketAlloc(dataConn)
			if rerr != nil {
				cleanupAll()
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				return nil, fmt.Errorf("xiongmai realplay read OPMonitor.Claim continuation: %w", rerr)
			}
			hdr = nextHdr
			assembled.Write(nextBody)
		}
		trimmed := bytes.TrimRight(assembled.Bytes(), "\x00\r\n ")
		if len(trimmed) > 0 {
			var claimRsp map[string]any
			if json.Unmarshal(trimmed, &claimRsp) == nil {
				if ret := extractRet(claimRsp); ret != 0 && !IsRetSuccess(ret) {
					cleanupAll()
					return nil, &RetError{Op: "OPMonitor.Claim", Ret: ret}
				}
			}
		}
	}

	// 3. Send OPMonitor Start (MsgID 1410) on control socket SECOND.
	startPayload := buildOPMonitorPayload("Start", channel0, streamType, sessHex)
	startRsp, _, err := sofiaJSONRPC(ctrlConn, handshakeDL, sessID, ctrlSeq, MsgMonitorReq, MsgMonitorRsp, startPayload)
	ctrlSeq++
	if err != nil {
		cleanupAll()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("xiongmai realplay OPMonitor.Start: %w", err)
	}
	if ret := extractRet(startRsp); ret != 0 && !IsRetSuccess(ret) {
		cleanupAll()
		return nil, &RetError{Op: "OPMonitor.Start", Ret: ret}
	}

	// Handshake succeeded; detach handshake-scoped cancellation hooks and clear deadlines.
	stopDataCancel()
	stopCtrlCancel()
	_ = ctrlConn.SetDeadline(time.Time{})
	_ = dataConn.SetDeadline(time.Time{})

	keepAlive := opts.KeepAliveInterval
	if keepAlive <= 0 {
		keepAlive = defaultRealPlayKeepAlive
		if info.AliveInterval > 0 {
			half := time.Duration(info.AliveInterval) * time.Second / 2
			if half < minKeepAliveInterval {
				half = minKeepAliveInterval
			}
			if half < keepAlive {
				keepAlive = half
			}
		}
	}

	demux := NewXMLiveDemuxer(uint8(channel0))
	var pending []dahua.MediaFrame
	for _, chunk := range earlyMedia {
		pending = append(pending, demux.Feed(chunk)...)
	}

	sess := &RealPlaySession{
		ctrlConn:   ctrlConn,
		dataConn:   dataConn,
		sessionID:  sessID,
		sessHex:    sessHex,
		loginInfo:  info,
		channel:    channel0,
		stream:     stream,
		streamType: streamType,
		ctrlSeq:    ctrlSeq,
		readIdle:   readIdle,
		demux:      demux,
		pending:    pending,
	}
	sess.startKeepAlive(keepAlive)
	return sess, nil
}

// OpenRealPlay starts a pure-Go Sofia TCP :34567 RealPlay stream using this
// Client's connection parameters (including any configured DialContext proxy).
func (c *Client) OpenRealPlay(ctx context.Context, channel0, stream int) (*RealPlaySession, error) {
	if c == nil {
		return nil, errors.New("xiongmai: nil Client")
	}
	c.mu.Lock()
	dialFn := c.dialContext
	c.mu.Unlock()
	return OpenRealPlay(ctx, RealPlayOptions{
		Host:        c.host,
		Port:        c.port,
		Username:    c.username,
		Password:    c.password,
		Timeout:     c.timeout,
		DialContext: dialFn,
	}, channel0, stream)
}

func buildOPMonitorPayload(action string, channel0 int, streamType, sessHex string) map[string]any {
	return map[string]any{
		"Name": "OPMonitor",
		"OPMonitor": map[string]any{
			"Action": action,
			"Parameter": map[string]any{
				"Channel":    channel0,
				"CombinMode": "NONE",
				"StreamType": streamType,
				"TransMode":  "TCP",
			},
		},
		"SessionID": sessHex,
	}
}

// BytesReceived returns the total raw bytes read from the Sofia media socket.
func (s *RealPlaySession) BytesReceived() uint64 { return s.bytesReceived.Load() }

// LoginInfo returns a copy of the Sofia LoginInfo negotiated for this session.
func (s *RealPlaySession) LoginInfo() LoginInfo { return s.loginInfo }

// Channel returns the 0-based channel index of this session.
func (s *RealPlaySession) Channel() int { return s.channel }

// Stream returns the 0-based stream index (0=Main, >=1=Extra1).
func (s *RealPlaySession) Stream() int { return s.stream }

// StreamType returns the Sofia OPMonitor StreamType string ("Main" or "Extra1").
func (s *RealPlaySession) StreamType() string { return s.streamType }

// ReadFrame blocks until the next demuxed video or audio dahua.MediaFrame is
// ready, ctx is cancelled, or the stream closes.
func (s *RealPlaySession) ReadFrame(ctx context.Context) (dahua.MediaFrame, error) {
	if s == nil {
		return dahua.MediaFrame{}, ErrRealPlayClosed
	}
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
			return dahua.MediaFrame{}, err
		}
		if s.closed.Load() {
			return dahua.MediaFrame{}, io.EOF
		}
		if err := ctx.Err(); err != nil {
			return dahua.MediaFrame{}, err
		}

		dl := time.Now().Add(s.readIdle)
		if cdl, ok := ctx.Deadline(); ok && cdl.Before(dl) {
			dl = cdl
		}
		s.dataDeadlineMu.Lock()
		if s.closed.Load() {
			s.dataDeadlineMu.Unlock()
			return dahua.MediaFrame{}, io.EOF
		}
		_ = s.dataConn.SetReadDeadline(dl)
		s.dataDeadlineMu.Unlock()

		stopCancel := context.AfterFunc(ctx, func() {
			s.dataDeadlineMu.Lock()
			if s.dataConn != nil {
				_ = s.dataConn.SetReadDeadline(time.Now())
			}
			s.dataDeadlineMu.Unlock()
		})

		hdr, payload, err := readSofiaPacketReuse(s.dataConn, &s.pktBuf)
		stopCancel()

		s.dataDeadlineMu.Lock()
		if !s.closed.Load() && s.dataConn != nil {
			_ = s.dataConn.SetReadDeadline(time.Time{})
		}
		s.dataDeadlineMu.Unlock()

		if err != nil {
			if s.closed.Load() {
				return dahua.MediaFrame{}, io.EOF
			}
			if ctx.Err() != nil {
				return dahua.MediaFrame{}, ctx.Err()
			}
			if errors.Is(err, io.EOF) {
				return dahua.MediaFrame{}, io.EOF
			}
			return dahua.MediaFrame{}, fmt.Errorf("xiongmai: realplay read: %w", err)
		}

		s.bytesReceived.Add(uint64(sofiaHeaderLen + len(payload)))

		switch hdr.MessageID {
		case MsgMonitorData:
			if len(payload) == 0 {
				continue
			}
			frames := s.demux.Feed(payload)
			if len(frames) > 0 {
				s.pending = append(s.pending[:0], frames[1:]...)
				return frames[0], nil
			}
		case MsgPlayBackEOF:
			return dahua.MediaFrame{}, io.EOF
		default:
			// Ignore keepalive/status packets on the data socket.
		}
	}
}

// MakeKeyFrame requests an immediate IDR I-frame via Sofia OPMonitor ForceIFrame
// (MsgID 1410) on the control socket. If a device firmware reports ForceIFrame
// unsupported (Ret 101/102/103/107), it degrades harmlessly and returns nil.
func (s *RealPlaySession) MakeKeyFrame() error {
	if s == nil || s.closed.Load() {
		return ErrRealPlayClosed
	}

	s.ctrlMu.Lock()
	defer s.ctrlMu.Unlock()
	if s.closed.Load() || s.ctrlConn == nil {
		return ErrRealPlayClosed
	}

	dl := time.Now().Add(realPlayForceTimeout)
	s.ctrlDeadlineMu.Lock()
	if s.closed.Load() {
		s.ctrlDeadlineMu.Unlock()
		return ErrRealPlayClosed
	}
	_ = s.ctrlConn.SetDeadline(dl)
	s.ctrlDeadlineMu.Unlock()

	payload := buildOPMonitorPayload("ForceIFrame", s.channel, s.streamType, s.sessHex)
	rsp, _, err := sofiaJSONRPC(s.ctrlConn, time.Time{}, s.sessionID, s.ctrlSeq, MsgMonitorReq, MsgMonitorRsp, payload)
	s.ctrlSeq++

	s.ctrlDeadlineMu.Lock()
	if !s.closed.Load() && s.ctrlConn != nil {
		_ = s.ctrlConn.SetDeadline(time.Time{})
	}
	s.ctrlDeadlineMu.Unlock()

	if err != nil {
		if s.closed.Load() {
			return ErrRealPlayClosed
		}
		return fmt.Errorf("xiongmai: realplay ForceIFrame: %w", err)
	}
	if ret := extractRet(rsp); ret != 0 && !IsRetSuccess(ret) {
		// Harmless fallback when firmware does not support OPMonitor ForceIFrame.
		if ret == RetNoSupport || ret == RetInvalidReq || ret == RetUnknownErr || ret == RetNoPower {
			return nil
		}
		return &RetError{Op: "OPMonitor.ForceIFrame", Ret: ret}
	}
	return nil
}

func (s *RealPlaySession) startKeepAlive(interval time.Duration) {
	if interval <= 0 {
		return
	}
	s.kaStop = make(chan struct{})
	s.kaDone = make(chan struct{})
	s.kaRunning = true

	stopCh := s.kaStop
	doneCh := s.kaDone

	go func() {
		defer close(doneCh)
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-stopCh:
				return
			case <-t.C:
				if err := s.sendKeepAlive(); err != nil {
					return
				}
			}
		}
	}()
}

func (s *RealPlaySession) sendKeepAlive() error {
	if s.closed.Load() {
		return ErrRealPlayClosed
	}
	s.ctrlMu.Lock()
	defer s.ctrlMu.Unlock()
	if s.closed.Load() || s.ctrlConn == nil {
		return ErrRealPlayClosed
	}

	dl := time.Now().Add(realPlayKeepAliveTimeout)
	s.ctrlDeadlineMu.Lock()
	if s.closed.Load() {
		s.ctrlDeadlineMu.Unlock()
		return ErrRealPlayClosed
	}
	_ = s.ctrlConn.SetDeadline(dl)
	s.ctrlDeadlineMu.Unlock()

	payload := map[string]any{
		"Name":      "KeepAlive",
		"SessionID": s.sessHex,
	}
	_, _, err := sofiaJSONRPC(s.ctrlConn, time.Time{}, s.sessionID, s.ctrlSeq, MsgKeepAliveReq, MsgKeepAliveRsp, payload)
	s.ctrlSeq++

	s.ctrlDeadlineMu.Lock()
	if !s.closed.Load() && s.ctrlConn != nil {
		_ = s.ctrlConn.SetDeadline(time.Time{})
	}
	s.ctrlDeadlineMu.Unlock()
	return err
}

func (s *RealPlaySession) sendStopAndLogoutLocked() {
	if s.ctrlConn == nil {
		return
	}
	dl := time.Now().Add(realPlayStopTimeout)
	s.ctrlDeadlineMu.Lock()
	_ = s.ctrlConn.SetDeadline(dl)
	s.ctrlDeadlineMu.Unlock()

	stopPayload := buildOPMonitorPayload("Stop", s.channel, s.streamType, s.sessHex)
	if stopRaw, err := json.Marshal(stopPayload); err == nil {
		_, _ = s.ctrlConn.Write(encodeSofiaPacket(s.sessionID, s.ctrlSeq, MsgMonitorReq, append(stopRaw, '\n', 0x00)))
		s.ctrlSeq++
	}

	logoutRaw, _ := json.Marshal(map[string]any{"Name": "", "SessionID": s.sessHex})
	_, _ = s.ctrlConn.Write(encodeSofiaPacket(s.sessionID, s.ctrlSeq, MsgLogoutReq, append(logoutRaw, '\n', 0x00)))
	s.ctrlSeq++
}

// Close stops the keepalive goroutine, sends OPMonitor Stop + Logout on the
// control socket, and closes both TCP sockets cleanly. Safe to call multiple
// times and concurrently with ReadFrame/MakeKeyFrame.
func (s *RealPlaySession) Close() error {
	if s == nil {
		return nil
	}
	var closeErr error
	s.closeOnce.Do(func() {
		s.dataDeadlineMu.Lock()
		s.closed.Store(true)
		if s.dataConn != nil {
			_ = s.dataConn.SetDeadline(time.Now())
		}
		s.dataDeadlineMu.Unlock()

		if s.kaRunning {
			close(s.kaStop)
			// Allow an in-flight keepalive RTT to complete cleanly; if the
			// control socket is wedged, expire its deadline so Close never hangs.
			select {
			case <-s.kaDone:
			case <-time.After(200 * time.Millisecond):
				s.ctrlDeadlineMu.Lock()
				if s.ctrlConn != nil {
					_ = s.ctrlConn.SetDeadline(time.Now())
				}
				s.ctrlDeadlineMu.Unlock()
				<-s.kaDone
			}
			s.kaRunning = false
		}

		s.ctrlMu.Lock()
		if s.ctrlConn != nil {
			s.sendStopAndLogoutLocked()
			if err := s.ctrlConn.Close(); err != nil {
				closeErr = err
			}
		}
		s.ctrlMu.Unlock()

		s.dataDeadlineMu.Lock()
		dc := s.dataConn
		s.dataDeadlineMu.Unlock()
		if dc != nil {
			if err := dc.Close(); err != nil && closeErr == nil {
				closeErr = err
			}
		}
	})
	return closeErr
}

func sofiaJSONRPC(conn net.Conn, dl time.Time, sessID, seq uint32, reqMsgID, expectRspID uint16, payload map[string]any) (map[string]any, sofiaHeader, error) {
	if !dl.IsZero() {
		_ = conn.SetDeadline(dl)
	}
	rawJSON, err := json.Marshal(payload)
	if err != nil {
		return nil, sofiaHeader{}, err
	}
	body := append(rawJSON, '\n', 0x00)
	if _, err := conn.Write(encodeSofiaPacket(sessID, seq, reqMsgID, body)); err != nil {
		return nil, sofiaHeader{}, fmt.Errorf("write msg=%d: %w", reqMsgID, err)
	}

	var assembled bytes.Buffer
	var firstHdr sofiaHeader
	skipped := 0
	for {
		hdr, chunk, err := readSofiaPacketAlloc(conn)
		if err != nil {
			return nil, sofiaHeader{}, fmt.Errorf("read msg=%d: %w", reqMsgID, err)
		}
		// Skip unsolicited keepalive replies or async event pushes while awaiting our RPC response.
		if expectRspID != 0 && hdr.MessageID != expectRspID && assembled.Len() == 0 {
			if hdr.MessageID == MsgKeepAliveRsp || hdr.MessageID == 1504 {
				skipped++
				if skipped <= maxSkippedControlPackets {
					continue
				}
			}
		}
		if assembled.Len() == 0 {
			firstHdr = hdr
		}
		assembled.Write(chunk)
		if hdr.TotalPacket <= 1 || int(hdr.CurPacket)+1 >= int(hdr.TotalPacket) {
			break
		}
	}

	clean := bytes.TrimRight(assembled.Bytes(), "\x00\r\n ")
	if len(clean) == 0 {
		return map[string]any{"Ret": RetOK}, firstHdr, nil
	}
	var out map[string]any
	if err := json.Unmarshal(clean, &out); err != nil {
		return nil, firstHdr, fmt.Errorf("decode msg=%d: %w", reqMsgID, err)
	}
	return out, firstHdr, nil
}

func readSofiaPacketAlloc(r io.Reader) (sofiaHeader, []byte, error) {
	hdr, err := readSofiaHeader(r)
	if err != nil {
		return sofiaHeader{}, nil, err
	}
	if hdr.DataLength > maxSofiaPayloadBytes {
		return hdr, nil, fmt.Errorf("xiongmai sofia payload too large (%d bytes)", hdr.DataLength)
	}
	if hdr.DataLength == 0 {
		return hdr, nil, nil
	}
	buf := make([]byte, hdr.DataLength)
	if _, err := io.ReadFull(r, buf); err != nil {
		return hdr, nil, err
	}
	return hdr, buf, nil
}

func readSofiaPacketReuse(r io.Reader, scratch *[]byte) (sofiaHeader, []byte, error) {
	hdr, err := readSofiaHeader(r)
	if err != nil {
		return sofiaHeader{}, nil, err
	}
	if hdr.DataLength > maxSofiaPayloadBytes {
		return hdr, nil, fmt.Errorf("xiongmai sofia payload too large (%d bytes)", hdr.DataLength)
	}
	if hdr.DataLength == 0 {
		return hdr, nil, nil
	}
	n := int(hdr.DataLength)
	var buf []byte
	if n <= maxReusablePktBufBytes {
		if cap(*scratch) < n {
			*scratch = make([]byte, n)
		}
		buf = (*scratch)[:n]
	} else {
		buf = make([]byte, n)
	}
	if _, err := io.ReadFull(r, buf); err != nil {
		return hdr, nil, err
	}
	return hdr, buf, nil
}

// ---------------------------------------------------------------------------
// Zero-latency realtime XMHead Demuxer (Video H.264/H.265 + Audio G.711/AAC)
// ---------------------------------------------------------------------------

type xmLiveInKind uint8

const (
	xmLiveInNone xmLiveInKind = iota
	xmLiveInVideo
	xmLiveInAudio
	xmLiveInSkip
)

// XMLiveDemuxer incrementally parses Xiongmai XMHead realtime media streams
// delivered inside Sofia MsgMonitorData (1412) packets across arbitrary TCP
// chunk boundaries, emitting dahua.MediaFrame units immediately with zero GOP
// buffering latency.
//
// Supported XMHead frame headers:
//   - 00 00 01 FC / FE: 16-byte video I-frame header (codec, fps, w/8, h/8, ts, len)
//   - 00 00 01 FB:      16-byte extended video P-frame header (len at [12:16])
//   - 00 00 01 FD:      8-byte video P-frame header (len at [4:8])
//   - 00 00 01 FA:      8-byte audio frame header (codec, rate, len16 at [6:8]);
//                       strips optional 4-byte Hisilicon 00 01 <len/2> 00 headers
//   - 00 00 01 F9:      8-byte info/metadata header (skipped)
//
// Not safe for concurrent use without external synchronization.
type XMLiveDemuxer struct {
	channel uint8
	nowFn   func() time.Time

	buf []byte

	inKind          xmLiveInKind
	inIsKey         bool
	inCodecByte     byte
	inAudioRateByte byte
	inEpochSec      uint32
	inRem           int
	inBuf           []byte

	videoCodec dahua.CodecType
	width      int
	height     int
	fps        int
	videoSeq   uint32
	audioSeq   uint32

	startTime   time.Time
	hasVideoTS  bool
	lastVideoTS int64
	hasAudioTS  bool
	lastAudioTS int64

	resyncBytes uint64
}

// NewXMLiveDemuxer creates a zero-latency XMHead realtime demuxer for 0-based channel.
func NewXMLiveDemuxer(channel uint8) *XMLiveDemuxer {
	return &XMLiveDemuxer{
		channel: channel,
		nowFn:   time.Now,
	}
}

// ResyncBytes returns the number of non-XMHead garbage bytes skipped while scanning.
func (d *XMLiveDemuxer) ResyncBytes() uint64 { return d.resyncBytes }

// Reset clears in-flight framing buffers while preserving discovered stream parameters.
func (d *XMLiveDemuxer) Reset() {
	d.buf = d.buf[:0]
	d.inKind = xmLiveInNone
	d.inRem = 0
	d.inBuf = nil
}

// Feed consumes the next raw XMHead media chunk and immediately returns all
// completed video and audio dahua.MediaFrame units in stream order.
func (d *XMLiveDemuxer) Feed(chunk []byte) []dahua.MediaFrame {
	if len(chunk) == 0 {
		return nil
	}
	var out []dahua.MediaFrame
	pos := 0

	consumeInFlight := func(src []byte, p int) int {
		for p < len(src) && d.inRem > 0 {
			take := d.inRem
			if take > len(src)-p {
				take = len(src) - p
			}
			switch d.inKind {
			case xmLiveInVideo, xmLiveInAudio:
				d.inBuf = append(d.inBuf, src[p:p+take]...)
			case xmLiveInSkip:
				// Discard info/metadata payload bytes.
			}
			p += take
			d.inRem -= take
			if d.inRem == 0 {
				if d.inKind == xmLiveInVideo {
					if mf, ok := d.finishVideoFrame(); ok {
						out = append(out, mf)
					}
				} else if d.inKind == xmLiveInAudio {
					if mf, ok := d.finishAudioFrame(); ok {
						out = append(out, mf)
					}
				}
				d.inKind = xmLiveInNone
				d.inBuf = nil
			}
		}
		return p
	}

	pos = consumeInFlight(chunk, pos)
	if pos >= len(chunk) {
		return out
	}

	d.buf = append(d.buf, chunk[pos:]...)
	if len(d.buf) > maxLiveDemuxBufBytes {
		drop := len(d.buf) - 3
		d.resyncBytes += uint64(drop)
		copy(d.buf, d.buf[drop:])
		d.buf = d.buf[:3]
	}

	data := d.buf
	cur := 0
	for cur < len(data) {
		if d.inRem > 0 {
			cur = consumeInFlight(data, cur)
			continue
		}
		if len(data)-cur < 8 {
			break
		}
		if !(data[cur] == 0x00 && data[cur+1] == 0x00 && data[cur+2] == 0x01 && data[cur+3] >= 0xF9 && data[cur+3] <= 0xFE) {
			idx := findXMFrameMarker(data[cur+1:])
			if idx < 0 {
				keepTail := 3
				if len(data)-cur < keepTail {
					keepTail = len(data) - cur
				}
				skipped := (len(data) - keepTail) - cur
				if skipped > 0 {
					d.resyncBytes += uint64(skipped)
				}
				cur = len(data) - keepTail
				break
			}
			d.resyncBytes += uint64(1 + idx)
			cur += 1 + idx
			continue
		}

		marker := data[cur+3]
		switch marker {
		case 0xFC, 0xFE: // 16-byte Video I-frame header
			if len(data)-cur < 16 {
				goto done
			}
			codecByte := data[cur+4]
			fps := int(data[cur+5])
			w := int(data[cur+6]) * 8
			h := int(data[cur+7]) * 8
			xmTS := DecodeXMTimestamp(binary.LittleEndian.Uint32(data[cur+8:cur+12]), time.Local)
			frameLen := int(binary.LittleEndian.Uint32(data[cur+12 : cur+16]))
			if frameLen <= 0 || frameLen > maxSofiaPayloadBytes {
				d.resyncBytes += 4
				cur += 4
				continue
			}
			if fps >= 1 && fps <= 65 {
				d.fps = fps
			}
			if w > 0 && h > 0 {
				d.width = w
				d.height = h
			}
			var epochSec uint32
			if !xmTS.IsZero() && xmTS.Unix() > 0 {
				epochSec = uint32(xmTS.Unix())
			}
			cur += 16
			d.inKind = xmLiveInVideo
			d.inIsKey = true
			d.inCodecByte = codecByte
			d.inEpochSec = epochSec
			d.inRem = frameLen
			d.inBuf = make([]byte, 0, frameLen)

		case 0xFB: // 16-byte extended Video P-frame header
			if len(data)-cur < 16 {
				goto done
			}
			frameLen := int(binary.LittleEndian.Uint32(data[cur+12 : cur+16]))
			if frameLen <= 0 || frameLen > maxSofiaPayloadBytes {
				d.resyncBytes += 4
				cur += 4
				continue
			}
			cur += 16
			d.inKind = xmLiveInVideo
			d.inIsKey = false
			d.inCodecByte = 0
			d.inEpochSec = 0
			d.inRem = frameLen
			d.inBuf = make([]byte, 0, frameLen)

		case 0xFD: // 8-byte Video P-frame header
			frameLen := int(binary.LittleEndian.Uint32(data[cur+4 : cur+8]))
			if frameLen <= 0 || frameLen > maxSofiaPayloadBytes {
				d.resyncBytes += 4
				cur += 4
				continue
			}
			cur += 8
			d.inKind = xmLiveInVideo
			d.inIsKey = false
			d.inCodecByte = 0
			d.inEpochSec = 0
			d.inRem = frameLen
			d.inBuf = make([]byte, 0, frameLen)

		case 0xFA: // 8-byte Audio header
			codecByte := data[cur+4]
			rateByte := data[cur+5]
			frameLen := int(binary.LittleEndian.Uint16(data[cur+6 : cur+8]))
			cur += 8
			if frameLen == 0 {
				continue
			}
			d.inKind = xmLiveInAudio
			d.inCodecByte = codecByte
			d.inAudioRateByte = rateByte
			d.inRem = frameLen
			d.inBuf = make([]byte, 0, frameLen)

		case 0xF9: // 8-byte Info / metadata header (skip)
			frameLen := int(binary.LittleEndian.Uint16(data[cur+6 : cur+8]))
			cur += 8
			if frameLen > 0 {
				d.inKind = xmLiveInSkip
				d.inRem = frameLen
			}

		default:
			d.resyncBytes += 4
			cur += 4
		}
	}

done:
	d.compactBuf(cur)
	return out
}

func (d *XMLiveDemuxer) compactBuf(cur int) {
	if cur <= 0 {
		return
	}
	if cur >= len(d.buf) {
		if cap(d.buf) > 1<<20 {
			d.buf = nil
		} else {
			d.buf = d.buf[:0]
		}
		return
	}
	n := copy(d.buf, d.buf[cur:])
	d.buf = d.buf[:n]
}

func (d *XMLiveDemuxer) elapsedMs() int64 {
	now := d.nowFn()
	if d.startTime.IsZero() {
		d.startTime = now
		return 0
	}
	ms := now.Sub(d.startTime).Milliseconds()
	if ms < 0 {
		return 0
	}
	return ms
}

func (d *XMLiveDemuxer) finishVideoFrame() (dahua.MediaFrame, bool) {
	payload := d.inBuf
	if len(payload) == 0 {
		return dahua.MediaFrame{}, false
	}

	codec := resolveXMVideoCodec(d.inIsKey, d.inCodecByte, payload, d.videoCodec)
	if codec != dahua.CodecUnknown {
		d.videoCodec = codec
	}

	fps := d.fps
	if fps < 1 || fps > 65 {
		fps = 25
	}
	stepMs := int64(math.Round(1000.0 / float64(fps)))
	if stepMs < 10 {
		stepMs = 10
	}
	if stepMs > 250 {
		stepMs = 250
	}

	elapsed := d.elapsedMs()
	var tsMs int64
	if !d.hasVideoTS {
		tsMs = elapsed
		d.hasVideoTS = true
	} else if elapsed > d.lastVideoTS+5 {
		tsMs = elapsed
	} else {
		tsMs = d.lastVideoTS + stepMs
	}
	d.lastVideoTS = tsMs
	d.videoSeq++

	return dahua.MediaFrame{
		Kind:        dahua.FrameVideo,
		Codec:       d.videoCodec,
		IsKeyframe:  d.inIsKey,
		Channel:     d.channel,
		Sequence:    d.videoSeq,
		EpochSec:    d.inEpochSec,
		PTSMs:       uint16(tsMs & 0xFFFF),
		TimestampMs: tsMs,
		Width:       d.width,
		Height:      d.height,
		FPS:         fps,
		Payload:     payload,
	}, true
}

func (d *XMLiveDemuxer) finishAudioFrame() (dahua.MediaFrame, bool) {
	if len(d.inBuf) == 0 {
		return dahua.MediaFrame{}, false
	}
	clean := stripHisiAudioHeaders(d.inBuf)
	if len(clean) == 0 {
		return dahua.MediaFrame{}, false
	}

	codec, sr, ch := resolveXMAudioFormat(d.inCodecByte, d.inAudioRateByte, clean)
	bitsPerSample := 8
	if codec == dahua.CodecAAC || codec == dahua.CodecPCM {
		bitsPerSample = 16
	}

	var durMs int64
	switch codec {
	case dahua.CodecG711A, dahua.CodecG711U:
		if sr > 0 && ch > 0 {
			durMs = (int64(len(clean)) * 1000) / int64(sr*ch)
		}
	case dahua.CodecAAC:
		if sr > 0 {
			durMs = (1024 * 1000) / int64(sr)
		}
	case dahua.CodecPCM:
		if sr > 0 && ch > 0 {
			durMs = (int64(len(clean)) * 1000) / int64(sr*ch*2)
		}
	}
	if durMs < 10 {
		durMs = 20
	}

	elapsed := d.elapsedMs()
	var tsMs int64
	if !d.hasAudioTS {
		tsMs = elapsed
		d.hasAudioTS = true
	} else if elapsed > d.lastAudioTS+5 {
		tsMs = elapsed
	} else {
		tsMs = d.lastAudioTS + durMs
	}
	d.lastAudioTS = tsMs
	d.audioSeq++

	return dahua.MediaFrame{
		Kind:          dahua.FrameAudio,
		Codec:         codec,
		Channel:       d.channel,
		Sequence:      d.audioSeq,
		PTSMs:         uint16(tsMs & 0xFFFF),
		TimestampMs:   tsMs,
		SampleRate:    sr,
		Channels:      ch,
		BitsPerSample: bitsPerSample,
		Payload:       clean,
	}, true
}

func resolveXMVideoCodec(isKey bool, hdrCodecByte byte, payload []byte, prev dahua.CodecType) dahua.CodecType {
	// 1. Explicit Annex-B parameter sets are authoritative (immune to firmware header quirks).
	if vps, sps, pps := dahua.ExtractH265Params(payload); vps != nil && sps != nil && pps != nil {
		return dahua.CodecH265
	}
	if sps, pps := dahua.ExtractH264Params(payload); sps != nil && pps != nil {
		return dahua.CodecH264
	}

	// 2. I-frame header byte [4] (0x02=H.264, 0x03=H.265, 0x01=MPEG4, 0x04=MJPEG).
	if isKey && hdrCodecByte != 0 {
		switch hdrCodecByte {
		case 0x02:
			return dahua.CodecH264
		case 0x03:
			return dahua.CodecH265
		case 0x01:
			return dahua.CodecMPEG4
		case 0x04:
			return dahua.CodecMJPEG
		}
	}

	// 3. Fallback to previous detected codec if already known for P-frames.
	if prev != dahua.CodecUnknown {
		return prev
	}

	// 4. Single-NALU inspection fallback.
	if c := detectXMAnnexBCodecType(payload); c != dahua.CodecUnknown {
		return c
	}
	return dahua.CodecUnknown
}

// stripHisiAudioHeaders removes optional 4-byte HiSilicon audio sub-headers
// (0x00 0x01 <halfWordLen> 0x00) prepended to Xiongmai 0xFA audio payloads,
// supporting both single-block and concatenated multi-block payloads.
func stripHisiAudioHeaders(b []byte) []byte {
	if len(b) <= 4 || b[0] != 0x00 || b[1] != 0x01 || b[3] != 0x00 {
		return b
	}
	chunkLen := int(b[2]) * 2
	if chunkLen <= 0 {
		return b
	}
	// Fast path: one Hisi block covering the full payload.
	if 4+chunkLen == len(b) {
		out := make([]byte, chunkLen)
		copy(out, b[4:])
		return out
	}
	// Multi-block path: strip only if concatenated Hisi blocks sum cleanly to len(b).
	var out []byte
	off := 0
	for off < len(b) {
		if off+4 > len(b) || b[off] != 0x00 || b[off+1] != 0x01 || b[off+3] != 0x00 {
			return b
		}
		n := int(b[off+2]) * 2
		if n <= 0 || off+4+n > len(b) {
			return b
		}
		out = append(out, b[off+4:off+4+n]...)
		off += 4 + n
	}
	if len(out) == 0 {
		return b
	}
	return out
}

var adtsSampleRates = [16]int{
	96000, 88200, 64000, 48000,
	44100, 32000, 24000, 22050,
	16000, 12000, 11025, 8000,
	7350, 0, 0, 0,
}

func sniffADTSHeader(b []byte) (sr int, ch int, ok bool) {
	if len(b) < 7 || b[0] != 0xFF || (b[1]&0xF6) != 0xF0 {
		return 0, 0, false
	}
	frameLen := (int(b[3]&0x03) << 11) | (int(b[4]) << 3) | (int(b[5]) >> 5)
	if frameLen < 7 || frameLen > len(b) {
		return 0, 0, false
	}
	srIdx := (b[2] >> 2) & 0x0F
	sr = adtsSampleRates[srIdx]
	if sr == 0 {
		return 0, 0, false
	}
	ch = int(((b[2] & 0x01) << 2) | (b[3] >> 6))
	if ch == 0 {
		ch = 1
	}
	return sr, ch, true
}

func resolveXMAudioFormat(codecByte, rateByte byte, payload []byte) (dahua.CodecType, int, int) {
	if sr, ch, ok := sniffADTSHeader(payload); ok {
		return dahua.CodecAAC, sr, ch
	}
	sr := parseXMAudioSampleRate(rateByte)
	ch := 1
	switch codecByte {
	case 0x0E:
		return dahua.CodecG711A, sr, ch
	case 0x0A, 0x0F:
		return dahua.CodecG711U, sr, ch
	case 0x16, 0x1A, 0x13:
		return dahua.CodecAAC, sr, ch
	case 0x07, 0x0C:
		return dahua.CodecPCM, sr, ch
	default:
		return dahua.CodecG711A, sr, ch
	}
}

func parseXMAudioSampleRate(rateByte byte) int {
	switch rateByte {
	case 0x00, 0x01, 0x02:
		return 8000
	case 0x03:
		return 11025
	case 0x04:
		return 16000
	case 0x05:
		return 20000
	case 0x06:
		return 22050
	case 0x07:
		return 32000
	case 0x08:
		return 44100
	case 0x09:
		return 48000
	default:
		return 8000
	}
}
