package tiandy

import (
	"bufio"
	"bytes"
	"context"
	"crypto/md5"
	"encoding/base64"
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
)

const (
	// FallbackSDKPort is Tiandy's alternate binary NVSS NetSDK TCP port used by
	// some NVRs when DefaultSDKPort (3001) is closed.
	FallbackSDKPort = 3000

	nvssMagicCmd   uint32 = 0xF5EAF5F1
	nvssMagicData  uint32 = 0xF9EAF5F1
	nvssHeaderLen         = 20
	nvssMaxCmdLen         = 1 << 20 // 1 MiB safety cap
	nvssMaxDataLen        = 1 << 20 // 1 MiB safety cap

	sFrameHeaderLen = 32
	sFrameMaxLen    = 8 << 20  // 8 MiB max single video+audio frame
	demuxMaxBufLen  = 16 << 20 // 16 MiB bounded resync buffer

	defaultRealPlayTimeout   = 8 * time.Second
	defaultRealPlayHeartbeat = 5 * time.Second
	defaultRealPlayReadIdle  = 10 * time.Second
)

var (
	// ErrDialUnreachable indicates the Tiandy NVSS TCP port could not be reached.
	ErrDialUnreachable = errorString("tiandy: dial unreachable")
	// ErrSessionClosed is returned when operating on a closed RealPlaySession.
	ErrSessionClosed = errorString("tiandy: realplay session closed")

	nvssFrameMagic = []byte{0x00, 0x00, 0x00, 0x02}
	nvssFEOFMagic  = []byte{'F', 'E', 'O', 'F'}
)

// RealPlayOptions configures a pure-Go Tiandy NVSS binary RealPlay session
// over TCP 3001 (with automatic fallback to TCP 3000 when Port is 0).
type RealPlayOptions struct {
	Host string
	// Port overrides the NVSS TCP port. When 0, OpenRealPlay tries DefaultSDKPort
	// (3001) first and falls back to FallbackSDKPort (3000) on dial failure.
	Port     int
	Username string
	Password string
	// Timeout bounds dial + 2-step login + CONNECT handshake. Defaults to 8s.
	Timeout time.Duration
	// HeartbeatInterval controls how often 20-byte empty NVSS command keepalives
	// are sent on the command socket. Defaults to 5s.
	HeartbeatInterval time.Duration
	// ReadIdleTimeout bounds a single blocking read on the data socket. Defaults to 10s.
	ReadIdleTimeout time.Duration
	// DialContext optionally supplies a custom TCP dialer (e.g. proxy.RouterDialer).
	DialContext func(ctx context.Context, network, addr string) (net.Conn, error)
}

// RealPlaySession is an active pure-Go Tiandy NVSS binary RealPlay stream
// (TCP 3001/3000 command + data dual-socket session) emitting demuxed
// dahua.MediaFrame units. It satisfies livehub.StreamSource.
type RealPlaySession struct {
	host       string
	port       int
	channel0   int
	stream     int
	realChan   int
	chanNum    int
	cmdID      string
	readIdle   time.Duration
	cmdConn    net.Conn
	dataConn   net.Conn
	dataReader *bufio.Reader
	demux      *NVSSDemuxer
	pending    []dahua.MediaFrame

	cmdWriteMu sync.Mutex
	cmdSeq     uint16
	deadlineMu sync.Mutex // guards closed + deadline updates (never held across I/O)

	hbStop chan struct{}
	cmdWG  sync.WaitGroup

	bytesReceived atomic.Uint64
	closed        atomic.Bool
	closeOnce     sync.Once
}

// OpenRealPlay dials a Tiandy IPC/NVR on TCP 3001 (or 3000 fallback), performs
// the 2-step salted MD5 NVSS binary login, opens the secondary data channel via
// IP INNER CONNECT, starts command-channel keepalive/drain goroutines, and
// immediately triggers FORCE_IFRAME for low-latency first keyframe delivery.
//
// channel0 is 0-based; stream is 0=Main, 1=Sub1, 2=Sub2.
func OpenRealPlay(ctx context.Context, opts RealPlayOptions, channel0, stream int) (*RealPlaySession, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	host := strings.TrimSpace(opts.Host)
	if host == "" {
		return nil, fmt.Errorf("tiandy: realplay host is required: %w", ErrInvalidParam)
	}
	if channel0 < 0 || channel0 > 255 {
		return nil, fmt.Errorf("tiandy: realplay invalid channel %d (must be 0..255): %w", channel0, ErrInvalidParam)
	}
	if stream < 0 || stream > 15 {
		return nil, fmt.Errorf("tiandy: realplay invalid stream %d (must be 0..15): %w", stream, ErrInvalidParam)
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
		d := &net.Dialer{Timeout: timeout}
		dialFn = d.DialContext
	}

	ports := candidateRealPlayPorts(opts.Port)
	var (
		cmdConn  net.Conn
		cmdSeq   uint16
		meta     nvssLoginMeta
		usedPort int
		lastErr  error
	)
	for i, port := range ports {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		dl := effectiveDeadline(ctx, timeout)
		cc, seq, m, err := loginNVSS(ctx, dialFn, host, port, opts.Username, opts.Password, dl)
		if err == nil {
			cmdConn = cc
			cmdSeq = seq
			meta = m
			usedPort = port
			lastErr = nil
			break
		}
		lastErr = err
		// Never retry alternate port on authentication, lock, or context cancellation.
		if errors.Is(err, ErrAuthFailed) || errors.Is(err, ErrAccountLocked) || ctx.Err() != nil {
			return nil, err
		}
		if i+1 >= len(ports) {
			return nil, err
		}
	}
	if lastErr != nil {
		return nil, lastErr
	}

	chanNum := meta.chanNum
	if chanNum <= 0 {
		chanNum = 1
	}
	realChan := stream*chanNum + channel0

	// Open 2nd TCP socket to the same host:port for the binary media stream.
	dataDL := effectiveDeadline(ctx, timeout)
	dataConn, err := dialTCPWithDeadline(ctx, dialFn, host, usedPort, dataDL)
	if err != nil {
		_ = cmdConn.Close()
		return nil, fmt.Errorf("tiandy: realplay data connect %s:%d: %w", host, usedPort, err)
	}

	connectFields := []string{
		host, "IP", "INNER", "CONNECT",
		strconv.Itoa(realChan), "1", meta.cmdID,
		"", "0", "", "", "", "", "", "", "0", "0",
	}
	if err := writePacketWithDeadline(ctx, dataConn, encodeNVSSCmd(1, connectFields), dataDL); err != nil {
		_ = dataConn.Close()
		_ = cmdConn.Close()
		return nil, fmt.Errorf("tiandy: realplay send CONNECT ch=%d: %w", realChan, err)
	}
	_ = dataConn.SetDeadline(time.Time{})

	videoHint := meta.videoCodecFor(realChan)
	audioHint := meta.audioCodecFor(realChan)

	sess := &RealPlaySession{
		host:       host,
		port:       usedPort,
		channel0:   channel0,
		stream:     stream,
		realChan:   realChan,
		chanNum:    chanNum,
		cmdID:      meta.cmdID,
		readIdle:   readIdle,
		cmdConn:    cmdConn,
		dataConn:   dataConn,
		dataReader: bufio.NewReaderSize(dataConn, 64*1024),
		demux:      NewNVSSDemuxer(uint8(channel0), videoHint, audioHint),
		cmdSeq:     cmdSeq,
		hbStop:     make(chan struct{}),
	}

	sess.startCmdLoops(hbInterval)
	// Best-effort instant IDR keyframe right after CONNECT (verified live on 10.1.1.219:3001).
	_ = sess.MakeKeyFrame()
	return sess, nil
}

// OpenRealPlay opens a native Tiandy NVSS binary RealPlay session (TCP 3001/3000)
// using this Client's host, credentials, timeout, and DialContext.
func (c *Client) OpenRealPlay(ctx context.Context, channel0, stream int) (*RealPlaySession, error) {
	c.mu.Lock()
	opts := RealPlayOptions{
		Host:        c.host,
		Username:    c.user,
		Password:    c.pass,
		Timeout:     c.timeout,
		DialContext: c.dialContext,
	}
	if c.port == DefaultSDKPort || c.port == FallbackSDKPort {
		opts.Port = c.port
	}
	c.mu.Unlock()
	return OpenRealPlay(ctx, opts, channel0, stream)
}

// Port returns the resolved NVSS TCP port (typically 3001 or 3000).
func (s *RealPlaySession) Port() int { return s.port }

// CmdID returns the session command ID returned by INNER CMDID during login.
func (s *RealPlaySession) CmdID() string { return s.cmdID }

// ChannelCount returns the NVSTYPE channel count reported by the device (default 1).
func (s *RealPlaySession) ChannelCount() int { return s.chanNum }

// RealChannel returns the computed Tiandy channel index (stream*chanNum + channel0).
func (s *RealPlaySession) RealChannel() int { return s.realChan }

// BytesReceived returns the total stripped NVSS media stream bytes received.
func (s *RealPlaySession) BytesReceived() uint64 { return s.bytesReceived.Load() }

// DemuxerStats returns the total non-frame resync bytes skipped by NVSSDemuxer.
func (s *RealPlaySession) DemuxerStats() uint64 { return s.demux.ResyncBytes() }

// MakeKeyFrame sends Tiandy's PROXY CMD FORCE_IFRAME command on the active
// command channel to trigger an immediate IDR keyframe on the stream.
func (s *RealPlaySession) MakeKeyFrame() error {
	if s == nil || s.closed.Load() {
		return ErrSessionClosed
	}
	fields := []string{s.host, "PROXY", "CMD", "FORCE_IFRAME", strconv.Itoa(s.realChan), "0", "\x08"}
	return s.writeCmd(fields)
}

// ReadFrame blocks until the next demuxed video or audio MediaFrame is ready,
// ctx is cancelled, or the stream closes. When an S_FrameHeader carries both
// video and one or more audio blocks, the video frame is returned first and
// accompanying audio frames are queued for subsequent ReadFrame calls without loss.
func (s *RealPlaySession) ReadFrame(ctx context.Context) (dahua.MediaFrame, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	for {
		if len(s.pending) > 0 {
			f := s.pending[0]
			s.pending = s.pending[1:]
			return f, nil
		}
		if s.closed.Load() {
			return dahua.MediaFrame{}, io.EOF
		}
		if err := ctx.Err(); err != nil {
			return dahua.MediaFrame{}, err
		}

		dl := time.Now().Add(s.readIdle)
		if cdl, ok := ctx.Deadline(); ok && cdl.Before(dl) {
			// Give context.AfterFunc a tiny margin so ctx.Err() transitions to
			// DeadlineExceeded before the socket timer wakes epoll.
			dl = cdl.Add(5 * time.Millisecond)
		}
		s.deadlineMu.Lock()
		if s.closed.Load() {
			s.deadlineMu.Unlock()
			return dahua.MediaFrame{}, io.EOF
		}
		_ = s.dataConn.SetReadDeadline(dl)
		s.deadlineMu.Unlock()

		stopCancel := context.AfterFunc(ctx, func() {
			s.deadlineMu.Lock()
			if s.dataConn != nil {
				_ = s.dataConn.SetReadDeadline(time.Now())
			}
			s.deadlineMu.Unlock()
		})
		magic, body, err := readNVSSPacket(s.dataReader)
		stopCancel()

		s.deadlineMu.Lock()
		if !s.closed.Load() && s.dataConn != nil {
			_ = s.dataConn.SetReadDeadline(time.Time{})
		}
		s.deadlineMu.Unlock()

		if err != nil {
			if s.closed.Load() {
				return dahua.MediaFrame{}, io.EOF
			}
			if ctx.Err() != nil {
				return dahua.MediaFrame{}, ctx.Err()
			}
			if cdl, ok := ctx.Deadline(); ok && !time.Now().Before(cdl) {
				var ne net.Error
				if errors.As(err, &ne) && ne.Timeout() {
					return dahua.MediaFrame{}, context.DeadlineExceeded
				}
			}
			if errors.Is(err, io.EOF) {
				return dahua.MediaFrame{}, io.EOF
			}
			return dahua.MediaFrame{}, fmt.Errorf("tiandy: realplay read: %w", err)
		}

		if magic != nvssMagicData || len(body) == 0 {
			continue
		}
		s.bytesReceived.Add(uint64(len(body)))
		frames := s.demux.Feed(body)
		if len(frames) > 0 {
			s.pending = append(s.pending[:0], frames[1:]...)
			return frames[0], nil
		}
	}
}

// Close stops background heartbeat/drain goroutines and closes both TCP sockets
// cleanly and idempotently.
func (s *RealPlaySession) Close() error {
	if s == nil {
		return nil
	}
	var firstErr error
	s.closeOnce.Do(func() {
		now := time.Now()
		s.deadlineMu.Lock()
		s.closed.Store(true)
		if s.dataConn != nil {
			_ = s.dataConn.SetDeadline(now)
		}
		if s.cmdConn != nil {
			_ = s.cmdConn.SetDeadline(now)
		}
		s.deadlineMu.Unlock()

		if s.hbStop != nil {
			close(s.hbStop)
		}
		if s.cmdConn != nil {
			if err := s.cmdConn.Close(); err != nil {
				firstErr = err
			}
		}
		if s.dataConn != nil {
			if err := s.dataConn.Close(); err != nil && firstErr == nil {
				firstErr = err
			}
		}
		s.cmdWG.Wait()
	})
	return firstErr
}

func (s *RealPlaySession) writeCmd(fields []string) error {
	s.cmdWriteMu.Lock()
	defer s.cmdWriteMu.Unlock()

	s.deadlineMu.Lock()
	if s.closed.Load() || s.cmdConn == nil {
		s.deadlineMu.Unlock()
		return ErrSessionClosed
	}
	_ = s.cmdConn.SetWriteDeadline(time.Now().Add(3 * time.Second))
	s.deadlineMu.Unlock()

	s.cmdSeq++
	if s.cmdSeq == 0 {
		s.cmdSeq = 1
	}
	pkt := encodeNVSSCmd(s.cmdSeq, fields)
	err := writeAll(s.cmdConn, pkt)

	s.deadlineMu.Lock()
	if !s.closed.Load() && s.cmdConn != nil {
		_ = s.cmdConn.SetWriteDeadline(time.Time{})
	}
	s.deadlineMu.Unlock()
	return err
}

func (s *RealPlaySession) startCmdLoops(hbInterval time.Duration) {
	// Goroutine 1: periodic 20-byte empty heartbeat on command socket.
	s.cmdWG.Add(1)
	go func() {
		defer s.cmdWG.Done()
		ticker := time.NewTicker(hbInterval)
		defer ticker.Stop()
		for {
			select {
			case <-s.hbStop:
				return
			case <-ticker.C:
				if err := s.writeCmd(nil); err != nil {
					return
				}
			}
		}
	}()

	// Goroutine 2: drain incoming command/alarm replies so camera never blocks on TCP window.
	s.cmdWG.Add(1)
	go func() {
		defer s.cmdWG.Done()
		var discard [4096]byte
		for {
			if s.closed.Load() {
				return
			}
			if _, err := s.cmdConn.Read(discard[:]); err != nil {
				return
			}
		}
	}()
}

// ============================================================================
// NVSS Binary Handshake, Framing & 2-Step Salted MD5 Login
// ============================================================================

type nvssLoginMeta struct {
	cmdID       string
	chanNum     int
	videoCodecs []dahua.CodecType
	audioCodecs []dahua.CodecType
	br          *bufio.Reader
}

func (m nvssLoginMeta) videoCodecFor(realChan int) dahua.CodecType {
	if realChan >= 0 && realChan < len(m.videoCodecs) && m.videoCodecs[realChan] != dahua.CodecUnknown {
		return m.videoCodecs[realChan]
	}
	if len(m.videoCodecs) > 0 {
		return m.videoCodecs[0]
	}
	return dahua.CodecUnknown
}

func (m nvssLoginMeta) audioCodecFor(realChan int) dahua.CodecType {
	if realChan >= 0 && realChan < len(m.audioCodecs) && m.audioCodecs[realChan] != dahua.CodecUnknown {
		return m.audioCodecs[realChan]
	}
	if len(m.audioCodecs) > 0 {
		return m.audioCodecs[0]
	}
	return dahua.CodecG711A
}

func candidateRealPlayPorts(port int) []int {
	if port > 0 && port <= 65535 {
		return []int{port}
	}
	return []int{DefaultSDKPort, FallbackSDKPort}
}

func effectiveDeadline(ctx context.Context, timeout time.Duration) time.Time {
	dl := time.Now().Add(timeout)
	if cdl, ok := ctx.Deadline(); ok && cdl.Before(dl) {
		return cdl
	}
	return dl
}

func dialTCPWithDeadline(ctx context.Context, dialFn func(context.Context, string, string) (net.Conn, error), host string, port int, dl time.Time) (net.Conn, error) {
	dialCtx, cancel := context.WithDeadline(ctx, dl)
	defer cancel()
	addr := net.JoinHostPort(host, strconv.Itoa(port))
	conn, err := dialFn(dialCtx, "tcp", addr)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%w (%s): %v", ErrDialUnreachable, addr, err)
	}
	return conn, nil
}

func loginNVSS(
	ctx context.Context,
	dialFn func(context.Context, string, string) (net.Conn, error),
	host string,
	port int,
	user, secret string,
	dl time.Time,
) (net.Conn, uint16, nvssLoginMeta, error) {
	// Step 1: initial LOGON request (triggers LOGONFAILED code=3 + b64(crypt_key),
	// or direct INNER LOGON FINISHED on older firmware that skips the challenge).
	conn1, err := dialTCPWithDeadline(ctx, dialFn, host, port, dl)
	if err != nil {
		return nil, 0, nvssLoginMeta{}, err
	}

	step1Fields := []string{
		host, "IP", "USER", "LOGON",
		base64.StdEncoding.EncodeToString([]byte(user)),
		base64.StdEncoding.EncodeToString([]byte(secret)),
		"", "1", "UTF-8", "805306367", "1",
	}
	if err := writePacketWithDeadline(ctx, conn1, encodeNVSSCmd(1, step1Fields), dl); err != nil {
		_ = conn1.Close()
		return nil, 0, nvssLoginMeta{}, fmt.Errorf("tiandy: logon step1 write: %w", err)
	}

	meta := nvssLoginMeta{chanNum: 1}
	var cryptKey []byte
	directFinished := false

	br1 := bufio.NewReaderSize(conn1, 16*1024)
	for !directFinished && len(cryptKey) == 0 {
		magic, body, err := readPacketWithDeadline(ctx, conn1, br1, dl)
		if err != nil {
			_ = conn1.Close()
			return nil, 0, nvssLoginMeta{}, fmt.Errorf("tiandy: logon step1 read: %w", err)
		}
		if magic != nvssMagicCmd || len(body) == 0 {
			continue
		}
		for _, rawFields := range parseNVSSCommands(body) {
			if idx := indexOfField(rawFields, "LOGONFAILED"); idx >= 0 {
				code := fieldAt(rawFields, idx+1)
				b64Key := fieldAt(rawFields, idx+4)
				if code == "3" && b64Key != "" {
					keyBytes, derr := base64.StdEncoding.DecodeString(b64Key)
					if derr != nil || len(keyBytes) == 0 {
						_ = conn1.Close()
						return nil, 0, nvssLoginMeta{}, fmt.Errorf("tiandy: logon invalid challenge key: %w", ErrAuthFailed)
					}
					cryptKey = keyBytes
					break
				}
				_ = conn1.Close()
				return nil, 0, nvssLoginMeta{}, classifyNVSSLogonFailed(code, rawFields)
			}
			if meta.ingest(rawFields) {
				directFinished = true
				break
			}
		}
	}

	if directFinished {
		_ = conn1.SetDeadline(time.Time{})
		if meta.cmdID == "" {
			meta.cmdID = "0"
		}
		meta.br = br1
		return conn1, 1, meta, nil
	}

	// Step 1 produced a salted challenge: close socket 1 and reconnect for Step 2.
	_ = conn1.Close()

	uInput := make([]byte, 0, len(user)+len(cryptKey))
	uInput = append(uInput, strings.ToLower(user)...)
	uInput = append(uInput, cryptKey...)
	uSum := md5.Sum(uInput)

	pInput := make([]byte, 0, len(secret)+len(cryptKey))
	pInput = append(pInput, secret...)
	pInput = append(pInput, cryptKey...)
	pSum := md5.Sum(pInput)

	hu := base64.StdEncoding.EncodeToString(uSum[:])
	hp := base64.StdEncoding.EncodeToString(pSum[:])

	conn2, err := dialTCPWithDeadline(ctx, dialFn, host, port, dl)
	if err != nil {
		return nil, 0, nvssLoginMeta{}, err
	}

	step2Fields := []string{
		host, "IP", "USER", "LOGON",
		hu, hp, "", "1", "UTF-8", "1", "1",
	}
	if err := writePacketWithDeadline(ctx, conn2, encodeNVSSCmd(1, step2Fields), dl); err != nil {
		_ = conn2.Close()
		return nil, 0, nvssLoginMeta{}, fmt.Errorf("tiandy: logon step2 write: %w", err)
	}

	meta = nvssLoginMeta{chanNum: 1}
	br2 := bufio.NewReaderSize(conn2, 16*1024)
	for {
		magic, body, err := readPacketWithDeadline(ctx, conn2, br2, dl)
		if err != nil {
			_ = conn2.Close()
			return nil, 0, nvssLoginMeta{}, fmt.Errorf("tiandy: logon step2 read: %w", err)
		}
		if magic != nvssMagicCmd || len(body) == 0 {
			continue
		}
		finished := false
		for _, rawFields := range parseNVSSCommands(body) {
			if idx := indexOfField(rawFields, "LOGONFAILED"); idx >= 0 {
				code := fieldAt(rawFields, idx+1)
				_ = conn2.Close()
				return nil, 0, nvssLoginMeta{}, classifyNVSSLogonFailed(code, rawFields)
			}
			if meta.ingest(rawFields) {
				finished = true
			}
		}
		if finished {
			break
		}
	}

	_ = conn2.SetDeadline(time.Time{})
	if meta.cmdID == "" {
		meta.cmdID = "0"
	}
	meta.br = br2
	return conn2, 1, meta, nil
}

// ingest parses one NVSS command line into m and reports true when
// "INNER LOGON FINISHED" is observed.
func (m *nvssLoginMeta) ingest(rawFields []string) bool {
	parts := stripNVSSIPPrefix(rawFields)
	if len(parts) < 3 || parts[0] != "INNER" {
		return false
	}
	switch parts[1] {
	case "CMDID":
		m.cmdID = strings.TrimSpace(parts[2])
	case "LOGON":
		if parts[2] == "FINISHED" {
			return true
		}
	case "PARAGET":
		if len(parts) < 4 {
			return false
		}
		switch parts[2] {
		case "NVSTYPE":
			if n, err := strconv.Atoi(strings.TrimSpace(parts[3])); err == nil && n > 0 {
				m.chanNum = n
			}
		case "AUDIOCODER":
			m.audioCodecs = m.audioCodecs[:0]
			for _, tok := range parts[3:] {
				m.audioCodecs = append(m.audioCodecs, parseNVSSAudioCoder(tok))
			}
		case "VENCTYPE":
			m.videoCodecs = m.videoCodecs[:0]
			for _, tok := range parts[3:] {
				m.videoCodecs = append(m.videoCodecs, parseNVSSVideoCodec(tok))
			}
		}
	}
	return false
}

func parseNVSSAudioCoder(s string) dahua.CodecType {
	switch strings.TrimSpace(s) {
	case "1":
		return dahua.CodecG711A
	case "2":
		return dahua.CodecG711U
	case "3":
		return dahua.CodecAAC
	default:
		return dahua.CodecUnknown
	}
}

func parseNVSSVideoCodec(s string) dahua.CodecType {
	switch strings.TrimSpace(s) {
	case "1":
		return dahua.CodecH264
	case "3":
		return dahua.CodecH265
	default:
		return dahua.CodecUnknown
	}
}

func stripNVSSIPPrefix(fields []string) []string {
	if len(fields) >= 2 && fields[1] == "IP" {
		return fields[2:]
	}
	return fields
}

func indexOfField(fields []string, target string) int {
	for i, f := range fields {
		if f == target {
			return i
		}
	}
	return -1
}

func fieldAt(fields []string, idx int) string {
	if idx >= 0 && idx < len(fields) {
		return fields[idx]
	}
	return ""
}

func classifyNVSSLogonFailed(code string, fields []string) error {
	low := strings.ToLower(strings.Join(fields, " "))
	if strings.Contains(low, "lock") || code == "4" || code == "11" || code == "12" {
		return fmt.Errorf("tiandy: nvss logon locked (code=%s): %w", code, ErrAccountLocked)
	}
	return fmt.Errorf("tiandy: nvss logon failed (code=%s): %w", code, ErrAuthFailed)
}

func parseNVSSCommands(body []byte) [][]string {
	segments := strings.Split(string(body), "\n\n\n")
	out := make([][]string, 0, len(segments))
	for _, seg := range segments {
		seg = strings.TrimSpace(seg)
		if seg == "" {
			continue
		}
		out = append(out, strings.Split(seg, "\t"))
	}
	return out
}

func encodeNVSSCmd(seq uint16, fields []string) []byte {
	var payload []byte
	if len(fields) > 0 {
		payload = []byte(strings.Join(fields, "\t") + "\n\n\n")
	}
	totalLen := nvssHeaderLen + len(payload)
	pkt := make([]byte, totalLen)
	binary.LittleEndian.PutUint32(pkt[0:4], nvssMagicCmd)
	binary.LittleEndian.PutUint16(pkt[4:6], seq)
	binary.LittleEndian.PutUint16(pkt[6:8], uint16(totalLen))
	binary.LittleEndian.PutUint32(pkt[16:20], uint32(len(payload)))
	copy(pkt[nvssHeaderLen:], payload)
	return pkt
}

func readNVSSPacket(r io.Reader) (uint32, []byte, error) {
	var hdr [nvssHeaderLen]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return 0, nil, err
	}
	magic := binary.LittleEndian.Uint32(hdr[0:4])
	switch magic {
	case nvssMagicCmd:
		totalLen := int(binary.LittleEndian.Uint16(hdr[6:8]))
		var payloadLen int
		if totalLen >= nvssHeaderLen {
			payloadLen = totalLen - nvssHeaderLen
		} else if totalLen == 0 {
			payloadLen = int(binary.LittleEndian.Uint32(hdr[16:20]))
		} else {
			return 0, nil, fmt.Errorf("tiandy: invalid NVSS command totalLen %d", totalLen)
		}
		if payloadLen < 0 || payloadLen > nvssMaxCmdLen {
			return 0, nil, fmt.Errorf("tiandy: NVSS command payload too large (%dB)", payloadLen)
		}
		if payloadLen == 0 {
			return magic, nil, nil
		}
		body := make([]byte, payloadLen)
		if _, err := io.ReadFull(r, body); err != nil {
			return 0, nil, err
		}
		return magic, body, nil

	case nvssMagicData:
		totalLen := int(binary.LittleEndian.Uint16(hdr[14:16]))
		payloadLen := totalLen - nvssHeaderLen
		if payloadLen < 0 || payloadLen > nvssMaxDataLen {
			return 0, nil, fmt.Errorf("tiandy: invalid NVSS data totalLen %d", totalLen)
		}
		if payloadLen == 0 {
			return magic, nil, nil
		}
		body := make([]byte, payloadLen)
		if _, err := io.ReadFull(r, body); err != nil {
			return 0, nil, err
		}
		if len(body) >= 8 && body[0] == 'N' && body[1] == 'V' && body[2] == 'S' && body[3] == 0x00 {
			body = body[8:]
		}
		return magic, body, nil

	default:
		return 0, nil, fmt.Errorf("tiandy: unexpected NVSS packet magic 0x%08x", magic)
	}
}

func writeAll(w io.Writer, buf []byte) error {
	for len(buf) > 0 {
		n, err := w.Write(buf)
		if err != nil {
			return err
		}
		buf = buf[n:]
	}
	return nil
}

func writePacketWithDeadline(ctx context.Context, conn net.Conn, pkt []byte, dl time.Time) error {
	_ = conn.SetWriteDeadline(dl)
	stop := context.AfterFunc(ctx, func() {
		_ = conn.SetWriteDeadline(time.Now())
	})
	err := writeAll(conn, pkt)
	stop()
	if err != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

func readPacketWithDeadline(ctx context.Context, conn net.Conn, r io.Reader, dl time.Time) (uint32, []byte, error) {
	_ = conn.SetReadDeadline(dl)
	stop := context.AfterFunc(ctx, func() {
		_ = conn.SetReadDeadline(time.Now())
	})
	magic, body, err := readNVSSPacket(r)
	stop()
	if err != nil && ctx.Err() != nil {
		return 0, nil, ctx.Err()
	}
	return magic, body, err
}

// ============================================================================
// Tiandy S_FrameHeader Streaming Demuxer (H.265 / H.264 + G.711A/U / AAC)
// ============================================================================

// NVSSDemuxer incrementally reassembles stripped Tiandy NVSS media stream bytes
// into demuxed video and audio dahua.MediaFrame units. Not safe for concurrent
// use without external synchronization.
type NVSSDemuxer struct {
	buf        []byte
	channel    uint8
	videoCodec dahua.CodecType
	audioCodec dahua.CodecType

	tsInit      bool
	lastTS32    uint32
	unwrappedMs int64
	lastStepMs  int64

	resyncBytes atomic.Uint64
}

// NewNVSSDemuxer constructs a streaming Tiandy S_FrameHeader demuxer seeded
// with optional video/audio codec hints from NVSS login PARAGET replies.
func NewNVSSDemuxer(channel uint8, videoHint, audioHint dahua.CodecType) *NVSSDemuxer {
	if audioHint == dahua.CodecUnknown {
		audioHint = dahua.CodecG711A
	}
	return &NVSSDemuxer{
		channel:    channel,
		videoCodec: videoHint,
		audioCodec: audioHint,
	}
}

// ResyncBytes returns the number of unexpected/junk bytes skipped while
// synchronizing to S_FrameHeader boundaries (known FEOF/4B trailers excluded).
func (d *NVSSDemuxer) ResyncBytes() uint64 { return d.resyncBytes.Load() }

// Feed appends stripped NVSS data bytes and returns zero or more complete
// video and audio MediaFrames in stream order (video frame first, followed by
// any embedded audio blocks).
func (d *NVSSDemuxer) Feed(chunk []byte) []dahua.MediaFrame {
	if len(chunk) == 0 {
		return nil
	}
	if len(d.buf)+len(chunk) > demuxMaxBufLen {
		d.resyncBytes.Add(uint64(len(d.buf)))
		d.buf = d.buf[:0]
	}
	d.buf = append(d.buf, chunk...)

	var out []dahua.MediaFrame
	for {
		// Consume optional known inter-frame trailers cleanly without counting as resync noise:
		//  - 8-byte "FEOF" trailer: 46 45 4f 46 00 00 <u16 total>
		//  - 4-byte live trailer observed on NVSS_V26.2: 00 00 <u16 total> followed by 00 00 00 02
		if len(d.buf) >= 8 && bytes.Equal(d.buf[:4], nvssFEOFMagic) {
			d.consume(8)
		} else if len(d.buf) >= 8 && d.buf[0] == 0x00 && d.buf[1] == 0x00 && bytes.Equal(d.buf[4:8], nvssFrameMagic) {
			d.consume(4)
		}

		idx := bytes.Index(d.buf, nvssFrameMagic)
		if idx < 0 {
			// Wait for more bytes if the buffer only holds a partial/pending known trailer
			// (8-byte "FEOF..." or 4-byte "00 00 <u16>") before the next 00 00 00 02 magic.
			if len(d.buf) < 8 && (bytes.HasPrefix(d.buf, nvssFEOFMagic) ||
				bytes.HasPrefix(nvssFEOFMagic, d.buf) ||
				(len(d.buf) >= 2 && d.buf[0] == 0x00 && d.buf[1] == 0x00)) {
				break
			}
			// Keep up to 3 trailing bytes in case the 4-byte magic spans a packet boundary.
			if len(d.buf) > 3 {
				drop := len(d.buf) - 3
				d.resyncBytes.Add(uint64(drop))
				d.consume(drop)
			}
			break
		}
		if idx > 0 {
			// If the gap was exactly an 8-byte FEOF trailer or 4-byte 00 00 <u16> trailer,
			// don't count it as corrupt resync noise.
			isKnownTrailer := (idx == 8 && bytes.Equal(d.buf[:4], nvssFEOFMagic)) ||
				(idx == 4 && d.buf[0] == 0x00 && d.buf[1] == 0x00)
			if !isKnownTrailer {
				d.resyncBytes.Add(uint64(idx))
			}
			d.consume(idx)
		}

		if len(d.buf) < sFrameHeaderLen {
			break
		}

		frameSize := binary.LittleEndian.Uint32(d.buf[4:8])
		frameType := d.buf[8]
		frameNo := binary.LittleEndian.Uint32(d.buf[12:16])
		ts32 := binary.LittleEndian.Uint32(d.buf[16:20])
		videoSize := binary.LittleEndian.Uint32(d.buf[20:24])
		audioCount := binary.LittleEndian.Uint16(d.buf[24:26])
		audioFrameSize := binary.LittleEndian.Uint16(d.buf[26:28])
		audioChannel := binary.LittleEndian.Uint16(d.buf[28:30])

		// Validate header sanity to reject false-positive 00 00 00 02 occurrences in noise.
		audioTotal := uint64(audioCount) * uint64(audioFrameSize)
		if frameSize < sFrameHeaderLen || frameSize > sFrameMaxLen ||
			frameType > 4 ||
			uint64(videoSize) > uint64(frameSize)-sFrameHeaderLen ||
			uint64(sFrameHeaderLen)+uint64(videoSize)+audioTotal > uint64(frameSize) {
			d.resyncBytes.Add(4)
			d.consume(4)
			continue
		}

		if uint64(len(d.buf)) < uint64(frameSize) {
			break
		}

		tsMs := d.unwrapTimestampMs(ts32)

		// 1. Emit video frame first.
		if videoSize > 0 {
			vRaw := d.buf[sFrameHeaderLen : sFrameHeaderLen+videoSize]
			vPayload := make([]byte, len(vRaw))
			copy(vPayload, vRaw)

			codec, hasIDR := d.classifyAnnexB(vPayload)
			isKey := frameType == 0 || hasIDR

			out = append(out, dahua.MediaFrame{
				Kind:        dahua.FrameVideo,
				Codec:       codec,
				IsKeyframe:  isKey,
				Channel:     d.channel,
				Sequence:    frameNo,
				TimestampMs: tsMs,
				Payload:     vPayload,
			})
		}

		// 2. Emit each accompanying audio block in order.
		if audioCount > 0 && audioFrameSize > 0 {
			audioBase := int(sFrameHeaderLen + videoSize)
			chCount := int(audioChannel)
			if chCount <= 0 || chCount > 8 {
				chCount = 1
			}
			for i := 0; i < int(audioCount); i++ {
				off := audioBase + i*int(audioFrameSize)
				end := off + int(audioFrameSize)
				if end > int(frameSize) {
					break
				}
				blk := stripHisiliconAudioHeader(d.buf[off:end])
				if len(blk) == 0 {
					continue
				}
				aPayload := make([]byte, len(blk))
				copy(aPayload, blk)

				aCodec := d.audioCodec
				sr := 8000
				ch := chCount
				if adtsSR, adtsCh, ok := parseADTSHeader(aPayload); ok {
					aCodec = dahua.CodecAAC
					sr = adtsSR
					if adtsCh > 0 {
						ch = adtsCh
					}
				} else if aCodec == dahua.CodecAAC {
					sr = 16000
				}

				aTS := tsMs
				if i > 0 && (aCodec == dahua.CodecG711A || aCodec == dahua.CodecG711U) && sr > 0 && ch > 0 {
					blockDurMs := int64(len(aPayload)) * 1000 / int64(sr*ch)
					if blockDurMs > 0 {
						aTS += int64(i) * blockDurMs
					}
				}

				out = append(out, dahua.MediaFrame{
					Kind:        dahua.FrameAudio,
					Codec:       aCodec,
					Channel:     d.channel,
					Sequence:    frameNo,
					TimestampMs: aTS,
					SampleRate:  sr,
					Channels:    ch,
					Payload:     aPayload,
				})
			}
		}

		d.consume(int(frameSize))
	}

	return out
}

func (d *NVSSDemuxer) consume(n int) {
	if n <= 0 {
		return
	}
	if n >= len(d.buf) {
		if cap(d.buf) > 2<<20 {
			d.buf = nil
		} else {
			d.buf = d.buf[:0]
		}
		return
	}
	rem := copy(d.buf, d.buf[n:])
	d.buf = d.buf[:rem]
}

func (d *NVSSDemuxer) unwrapTimestampMs(ts32 uint32) int64 {
	if !d.tsInit {
		d.tsInit = true
		d.lastTS32 = ts32
		d.unwrappedMs = int64(ts32)
		d.lastStepMs = 40
		return d.unwrappedMs
	}
	delta := int32(ts32 - d.lastTS32)
	if delta > 0 && delta <= 60000 {
		d.unwrappedMs += int64(delta)
		if delta >= 10 && delta <= 500 {
			d.lastStepMs = int64(delta)
		}
	} else {
		// Never allow backwards clock jumps (e.g. NTP sync) or duplicate 0ms
		// deltas to stall or reverse the unwrapped timestamp timeline.
		step := d.lastStepMs
		if step <= 0 {
			step = 40
		}
		d.unwrappedMs += step
	}
	d.lastTS32 = ts32
	return d.unwrappedMs
}

// classifyAnnexB scans all Annex-B NALUs in payload to determine video codec
// (H.265 vs H.264) and IDR presence without being misled by Tiandy's HEVC
// prefix SEI (0x4E 0x01 "TDST") or HEVC IDR_N_LP (0x28 0x01, whose low 5 bits
// equal H.264 PPS=8).
func (d *NVSSDemuxer) classifyAnnexB(payload []byte) (codec dahua.CodecType, hasIDR bool) {
	var (
		hasHEVCVPS bool
		hasHEVCSPS bool
		hasHEVCPPS bool
		hasHEVCIDR bool
		hasHEVCSEI bool
		hasH264SPS bool
		hasH264PPS bool
		hasH264IDR bool
	)

	n := len(payload)
	i := 0
	for i < n-3 {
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
		if nalStart+1 < n {
			b1 = payload[nalStart+1]
		}

		// HEVC 2-byte NALU header: forbidden_zero_bit(1)=0, nal_unit_type(6),
		// nuh_layer_id(6)=0 (single-layer), nuh_temporal_id_plus1(3)!=0.
		if (b0&0x81) == 0 && (b1&0xF8) == 0 && (b1&0x07) != 0 {
			hevcType := (b0 >> 1) & 0x3F
			switch hevcType {
			case 32:
				hasHEVCVPS = true
			case 33:
				hasHEVCSPS = true
			case 34:
				hasHEVCPPS = true
			case 16, 17, 18, 19, 20, 21:
				hasHEVCIDR = true
			case 39:
				// Tiandy prepends HEVC Prefix SEI (0x4E 0x01 ... "TDST") on both I and P frames.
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
				// Exclude HEVC IDR_N_LP (0x28 0x01) / EOS (0x48 0x01) ambiguity unless paired with H.264 SPS.
				hasH264PPS = true
			case 5:
				hasH264IDR = true
			}
		}
		i = nalStart + 1
	}

	switch {
	case hasHEVCVPS && (hasHEVCSPS || hasHEVCPPS || hasHEVCIDR):
		d.videoCodec = dahua.CodecH265
	case hasHEVCVPS || (hasHEVCSPS && hasHEVCPPS):
		d.videoCodec = dahua.CodecH265
	case hasH264SPS && (hasH264PPS || hasH264IDR):
		d.videoCodec = dahua.CodecH264
	case hasH264SPS && !hasHEVCVPS && !hasHEVCSPS:
		d.videoCodec = dahua.CodecH264
	case d.videoCodec != dahua.CodecUnknown:
		// Keep remembered / VENCTYPE-hinted codec.
	case hasHEVCSEI || hasHEVCIDR:
		d.videoCodec = dahua.CodecH265
	case hasH264IDR:
		d.videoCodec = dahua.CodecH264
	}

	codec = d.videoCodec
	if codec == dahua.CodecH265 {
		hasIDR = hasHEVCIDR
	} else if codec == dahua.CodecH264 {
		hasIDR = hasH264IDR
	} else {
		hasIDR = hasHEVCIDR || hasH264IDR
	}
	return codec, hasIDR
}

// stripHisiliconAudioHeader removes the 4-byte Hisilicon audio header
// (0x00 0x01 <u16 LE halfLen>) prepended to G.711 audio blocks on Tiandy IPCs.
func stripHisiliconAudioHeader(blk []byte) []byte {
	if len(blk) > 4 && blk[0] == 0x00 && blk[1] == 0x01 {
		halfLen := int(binary.LittleEndian.Uint16(blk[2:4]))
		if halfLen > 0 && halfLen*2 == len(blk)-4 {
			return blk[4:]
		}
	}
	return blk
}

var adtsSampleRates = [16]int{
	96000, 88200, 64000, 48000, 44100, 32000, 24000, 22050,
	16000, 12000, 11025, 8000, 7350, 0, 0, 0,
}

func parseADTSHeader(data []byte) (sampleRate, channels int, ok bool) {
	if len(data) < 7 || data[0] != 0xFF || (data[1]&0xF0) != 0xF0 {
		return 0, 0, false
	}
	// Validate 13-bit ADTS frame length matches or fits within data.
	frameLen := (int(data[3]&0x03) << 11) | (int(data[4]) << 3) | (int(data[5]) >> 5)
	if frameLen < 7 || frameLen > len(data) {
		return 0, 0, false
	}
	srIdx := (data[2] >> 2) & 0x0F
	sr := adtsSampleRates[srIdx]
	if sr <= 0 {
		sr = 16000
	}
	ch := int(((data[2] & 0x01) << 2) | (data[3] >> 6))
	if ch <= 0 {
		ch = 1
	}
	return sr, ch, true
}
