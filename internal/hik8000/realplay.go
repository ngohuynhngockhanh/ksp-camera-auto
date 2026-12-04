package hik8000

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
)

const (
	defaultRealPlayHeartbeat = 15 * time.Second
	defaultRealPlayReadIdle  = 10 * time.Second
	realPlayReadChunkSize    = 32 * 1024
)

// RealPlayOptions configures a Hikvision/EZVIZ TCP/TLS RealPlay stream session.
type RealPlayOptions struct {
	// StreamKey explicitly provides the 16-byte AES-128 media decryption key.
	// Takes precedence over StreamSecret when non-nil.
	StreamKey *[16]byte
	// StreamSecret provides a password or EZVIZ 6-character verification code
	// derived into a 16-byte AES key via KeyDerivation (default: raw zero-pad).
	StreamSecret string
	// KeyDerivation selects how StreamSecret is turned into a 16-byte AES key.
	KeyDerivation StreamKeyDerivation
	// HeartbeatInterval controls how often 0x30006 keepalive frames are sent
	// on the stream socket. Defaults to 15s when <= 0.
	HeartbeatInterval time.Duration
	// ReadIdleTimeout bounds a single socket Read waiting for media bytes.
	// Defaults to 10s when <= 0.
	ReadIdleTimeout time.Duration
	// AllowEncryptedRaw, when true, lets ReadFrame return raw encrypted
	// payloads when no key is set (used by diagnostic key-probing tools).
	AllowEncryptedRaw bool
}

// RealPlaySession is an active pure-Go Hikvision/EZVIZ Port 8000 / TLS 8443
// live MPEG-PS stream session delivering demuxed dahua.MediaFrame units.
// It satisfies livehub.StreamSource (ReadFrame, MakeKeyFrame, Close).
type RealPlaySession struct {
	client     *Client
	ownsClient bool
	conn       net.Conn
	channel    int // 1-based Hikvision channel
	stream     int // 0=Main, 1=Sub, 2+=Multi

	header     IMKHHeader
	devPort    uint16
	replyFlags [2]byte
	demux      streamDemuxer
	readIdle   time.Duration
	readBuf    []byte
	pending    []dahua.MediaFrame
	stickyErr  error

	writeMu    sync.Mutex
	deadlineMu sync.Mutex // guards closed + conn deadline updates (never held across I/O)
	hbStop     chan struct{}
	hbDone     chan struct{}
	hbRunning  bool

	bytesReceived atomic.Uint64
	closed        atomic.Bool
	closeOnce     sync.Once
}

// OpenRealPlay dials a Hikvision/EZVIZ device, logs in, and starts a dedicated
// TCP/TLS RealPlay stream on the 1-based channel and 0-based stream index
// (0=Main, 1=Sub). Closing the returned session also closes the underlying Client.
func OpenRealPlay(ctx context.Context, opts Options, channel, stream int, rpOpts ...RealPlayOptions) (*RealPlaySession, error) {
	c, err := Dial(ctx, opts)
	if err != nil {
		return nil, err
	}
	sess, err := c.OpenRealPlay(ctx, channel, stream, rpOpts...)
	if err != nil {
		_ = c.Close()
		return nil, err
	}
	sess.ownsClient = true
	return sess, nil
}

// OpenRealPlay opens a dedicated TCP/TLS RealPlay MPEG-PS stream using an
// existing authenticated Client. channel is 1-based (>= 1); stream is 0-based
// (0 = Main 0x30000, 1 = Sub 0x130000, >= 2 = Multi 0x111273).
func (c *Client) OpenRealPlay(ctx context.Context, channel, stream int, rpOpts ...RealPlayOptions) (*RealPlaySession, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if channel <= 0 {
		return nil, fmt.Errorf("hik8000: OpenRealPlay invalid channel %d (must be >= 1)", channel)
	}
	if stream < 0 || stream > 255 {
		return nil, fmt.Errorf("hik8000: OpenRealPlay invalid stream %d (must be 0..255)", stream)
	}

	var ro RealPlayOptions
	if len(rpOpts) > 0 {
		ro = rpOpts[0]
	}
	if ro.HeartbeatInterval <= 0 {
		ro.HeartbeatInterval = defaultRealPlayHeartbeat
	}
	if ro.ReadIdleTimeout <= 0 {
		ro.ReadIdleTimeout = defaultRealPlayReadIdle
	}

	snap, err := c.snapshotSession()
	if err != nil {
		return nil, err
	}

	c.mu.Lock()
	pktFlags := c.devInfo.StreamPacketFlags
	c.mu.Unlock()

	// Build ordered handshake attempts to support both modern EZVIZ/Hikvision
	// cameras (12-byte 0x30000 with stream index at offset 0x04..0x07 and
	// pktType at 0x0A, verified on EZVIZ CS-H6c V5.3.8) and older Hikvision
	// NVRs/IPCs (0x130000 sub-stream and/or 16-byte payloads).
	type rpAttempt struct {
		cmd     uint32
		payload []byte
	}
	var attempts []rpAttempt
	switch stream {
	case 0:
		attempts = []rpAttempt{
			{CmdRealPlayMain, buildRealPlayPayload(channel, 0, pktFlags, 12)},
			{CmdRealPlayMain, buildRealPlayPayload(channel, 0, pktFlags, 16)},
		}
	case 1:
		attempts = []rpAttempt{
			{CmdRealPlayMain, buildRealPlayPayload(channel, 1, pktFlags, 12)},
			{CmdRealPlaySub, buildRealPlayPayload(channel, 0, pktFlags, 12)},
			{CmdRealPlaySub, buildRealPlayPayload(channel, 0, pktFlags, 16)},
		}
	default:
		attempts = []rpAttempt{
			{CmdRealPlayMulti, buildRealPlayMultiPayload(channel, stream)},
			{CmdRealPlayMain, buildRealPlayPayload(channel, uint32(stream), pktFlags, 12)},
		}
	}

	var (
		conn    net.Conn
		hdr     IMKHHeader
		flags   [2]byte
		devPort uint16
	)
	for i, att := range attempts {
		if ctx.Err() != nil {
			err = ctx.Err()
			break
		}
		conn, hdr, flags, devPort, err = c.dialRealPlayAttempt(ctx, snap, att.cmd, att.payload)
		if err == nil {
			break
		}
		if i+1 < len(attempts) && !shouldRetryRealPlayAttempt(err) {
			break
		}
	}
	if err != nil {
		return nil, fmt.Errorf("hik8000: realplay ch=%d stream=%d: %w", channel, stream, err)
	}

	var demux streamDemuxer
	if hdr.SysFormat == 4 {
		demux = NewHikRTPDemuxer(&hdr, uint8(channel))
	} else {
		demux = NewMPEGPSDemuxer(&hdr, uint8(channel))
	}
	demux.SetAllowEncryptedRaw(ro.AllowEncryptedRaw)
	if ro.StreamKey != nil {
		demux.SetStreamKey(*ro.StreamKey)
	} else if ro.StreamSecret != "" {
		demux.SetStreamKey(DeriveStreamKey(ro.StreamSecret, ro.KeyDerivation))
	}

	s := &RealPlaySession{
		client:     c,
		conn:       conn,
		channel:    channel,
		stream:     stream,
		header:     hdr,
		devPort:    devPort,
		replyFlags: flags,
		demux:      demux,
		readIdle:   ro.ReadIdleTimeout,
		readBuf:    make([]byte, realPlayReadChunkSize),
	}
	s.startHeartbeat(ro.HeartbeatInterval)
	return s, nil
}

func shouldRetryRealPlayAttempt(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrDialUnreachable) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var se *StatusError
	if errors.As(err, &se) {
		// Retry on version mismatch (6), unsupported opcode (13), or payload size error (14).
		// Never retry on auth/permission/channel/max-link errors.
		return se.Status == 6 || se.Status == 13 || se.Status == 14
	}
	return true
}

func (c *Client) dialRealPlayAttempt(ctx context.Context, snap sessionSnapshot, cmd uint32, payload []byte) (net.Conn, IMKHHeader, [2]byte, uint16, error) {
	dl := c.effectiveDeadline(ctx)
	dialCtx, dialCancel := context.WithDeadline(ctx, dl)
	conn, err := c.dialAddr(dialCtx, snap.port, snap.useTLS)
	dialCancel()
	if err != nil {
		return nil, IMKHHeader{}, [2]byte{}, 0, err
	}

	frame := buildStdFrame(snap, cmd, payload, localIPFromConn(conn), false)
	if err := writeAllContext(ctx, conn, frame, dl); err != nil {
		_ = conn.Close()
		return nil, IMKHHeader{}, [2]byte{}, 0, fmt.Errorf("write: %w", err)
	}

	rf, err := readRespFrame(ctx, conn, dl, 64<<10)
	if err != nil {
		_ = conn.Close()
		return nil, IMKHHeader{}, [2]byte{}, 0, fmt.Errorf("read: %w", err)
	}
	if (rf.Flags&0x01000000) != 0 && len(rf.Payload) > 0 {
		decryptMessageECBInPlace(rf.Payload, snap.sessionKey)
	}
	if rf.Status != 1 {
		_ = conn.Close()
		return nil, IMKHHeader{}, [2]byte{}, 0, newStatusError(cmd, rf)
	}

	hdr, flags, devPort, err := parseRealPlayReply(rf.Payload)
	if err != nil {
		_ = conn.Close()
		return nil, IMKHHeader{}, [2]byte{}, 0, fmt.Errorf("parse reply: %w", err)
	}
	return conn, hdr, flags, devPort, nil
}

func streamPacketType(pktFlags uint8) byte {
	switch {
	case pktFlags&0x04 != 0:
		return 4
	case pktFlags&0x01 != 0:
		return 2
	case pktFlags&0x02 != 0:
		return 3
	default:
		return 0
	}
}

// buildRealPlayPayload constructs the 12-byte (or 16-byte) RealPlay request
// payload for 0x30000 / 0x130000:
//
//	0x00..0x03: uint32 BE lChannel (1-based)
//	0x04..0x07: uint32 BE dwStreamType (0=Main, 1=Sub for 0x30000)
//	0x08..0x09: previewMode=0, passback=0
//	0x0A:       streamPacketType (4=Hik-RTP when wire[0x4A]&0x04, 2=PS, 3=alt, 0=default)
//	0x0B:       0x01 (required flag per ConvertHostToNet)
func buildRealPlayPayload(channel int, streamType uint32, pktFlags uint8, payloadSize int) []byte {
	if payloadSize < 12 {
		payloadSize = 12
	}
	payload := make([]byte, payloadSize)
	binary.BigEndian.PutUint32(payload[0x00:0x04], uint32(channel))
	binary.BigEndian.PutUint32(payload[0x04:0x08], streamType)
	payload[0x0A] = streamPacketType(pktFlags)
	payload[0x0B] = 0x01
	return payload
}

func buildRealPlayMultiPayload(channel, stream int) []byte {
	payload := make([]byte, 72)
	binary.BigEndian.PutUint32(payload[0x00:0x04], 0x48)
	binary.BigEndian.PutUint32(payload[0x04:0x08], uint32(channel))
	payload[0x08] = 0 // TCP
	payload[0x09] = byte(stream)
	return payload
}

// parseRealPlayReply parses the 52-byte RealPlay response payload per
// libHCPreview.so ConvertNetToHost (dwHeadLen BE32 + 40B IMKH + flags + wDevPort).
func parseRealPlayReply(payload []byte) (IMKHHeader, [2]byte, uint16, error) {
	if len(payload) < 4+imkhHeaderSize {
		return IMKHHeader{}, [2]byte{}, 0, fmt.Errorf("reply too short (%dB < 44B)", len(payload))
	}
	headLen := binary.BigEndian.Uint32(payload[0:4])
	if headLen > imkhHeaderSize {
		headLen = imkhHeaderSize
	}
	if headLen < imkhHeaderSize {
		return IMKHHeader{}, [2]byte{}, 0, fmt.Errorf("unexpected IMKH headLen %d", headLen)
	}
	hdr, err := ParseIMKHHeader(payload[4 : 4+imkhHeaderSize])
	if err != nil {
		return IMKHHeader{}, [2]byte{}, 0, err
	}
	var flags [2]byte
	var devPort uint16
	if len(payload) >= 48 {
		flags[0] = payload[44]
		flags[1] = payload[45]
		devPort = binary.BigEndian.Uint16(payload[46:48])
	}
	return hdr, flags, devPort, nil
}

// Header returns the parsed 40-byte IMKH system header received at stream start.
func (s *RealPlaySession) Header() IMKHHeader { return s.header }

// BytesReceived returns the total raw MPEG-PS bytes read from the stream socket.
func (s *RealPlaySession) BytesReceived() uint64 { return s.bytesReceived.Load() }

// EncryptMode returns the last non-zero PES encryption mode seen on this stream
// (0 = clear, 1 = AES-128 3-round, 2 = AES-128 10-round).
func (s *RealPlaySession) EncryptMode() uint8 { return s.demux.LastEncryptMode() }

// DemuxerStats returns the number of resync bytes skipped by the MPEG-PS demuxer.
func (s *RealPlaySession) DemuxerStats() uint64 { return s.demux.ResyncBytes() }

// MakeKeyFrame requests an immediate IDR I-frame for this session's channel/stream.
func (s *RealPlaySession) MakeKeyFrame() error {
	if s == nil || s.closed.Load() || s.client == nil {
		return ErrClientClosed
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	return s.client.MakeKeyFrame(ctx, s.channel, s.stream)
}

// ReadFrame blocks until the next demuxed video or audio MediaFrame is ready,
// ctx is cancelled, or the stream closes.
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
		s.deadlineMu.Lock()
		if s.closed.Load() {
			s.deadlineMu.Unlock()
			return dahua.MediaFrame{}, io.EOF
		}
		_ = s.conn.SetReadDeadline(dl)
		s.deadlineMu.Unlock()
		stopCancel := bindContextCancel(ctx, func() {
			s.deadlineMu.Lock()
			if s.conn != nil {
				_ = s.conn.SetReadDeadline(time.Now())
			}
			s.deadlineMu.Unlock()
		})
		n, err := s.conn.Read(s.readBuf)
		stopCancel()
		s.deadlineMu.Lock()
		if !s.closed.Load() {
			_ = s.conn.SetReadDeadline(time.Time{})
		}
		s.deadlineMu.Unlock()

		if n > 0 {
			s.bytesReceived.Add(uint64(n))
			frames, derr := s.demux.Feed(s.readBuf[:n])
			if len(frames) > 0 {
				if derr != nil {
					s.stickyErr = derr
				} else if err != nil {
					s.stickyErr = err
				}
				s.pending = frames[1:]
				return frames[0], nil
			}
			if derr != nil {
				return dahua.MediaFrame{}, derr
			}
		}

		if err != nil {
			if s.closed.Load() {
				return dahua.MediaFrame{}, io.EOF
			}
			if ctx.Err() != nil {
				return dahua.MediaFrame{}, ctx.Err()
			}
			// On EOF, flush any final buffered video access unit.
			if err == io.EOF {
				if tail, ferr := s.demux.Flush(); len(tail) > 0 {
					s.stickyErr = io.EOF
					if ferr != nil {
						s.stickyErr = ferr
					}
					s.pending = tail[1:]
					return tail[0], nil
				} else if ferr != nil {
					return dahua.MediaFrame{}, ferr
				}
				return dahua.MediaFrame{}, io.EOF
			}
			return dahua.MediaFrame{}, fmt.Errorf("hik8000: realplay read: %w", err)
		}
	}
}

func (s *RealPlaySession) startHeartbeat(interval time.Duration) {
	if interval <= 0 {
		return
	}
	s.hbStop = make(chan struct{})
	s.hbDone = make(chan struct{})
	s.hbRunning = true

	stopCh := s.hbStop
	doneCh := s.hbDone

	go func() {
		defer close(doneCh)
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-stopCh:
				return
			case <-t.C:
				if err := s.sendHeartbeat(); err != nil {
					return
				}
			}
		}
	}()
}

func (s *RealPlaySession) sendHeartbeat() error {
	if s.closed.Load() || s.client == nil {
		return ErrClientClosed
	}
	snap, err := s.client.snapshotSession()
	if err != nil {
		return err
	}
	frame := buildStdFrame(snap, CmdRealPlayHeartbeat, nil, localIPFromConn(s.conn), false)

	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	s.deadlineMu.Lock()
	if s.closed.Load() {
		s.deadlineMu.Unlock()
		return ErrClientClosed
	}
	_ = s.conn.SetWriteDeadline(time.Now().Add(3 * time.Second))
	s.deadlineMu.Unlock()

	_, err = s.conn.Write(frame)

	s.deadlineMu.Lock()
	if !s.closed.Load() {
		_ = s.conn.SetWriteDeadline(time.Time{})
	}
	s.deadlineMu.Unlock()
	return err
}

// Close stops the RealPlay heartbeat goroutine, closes the stream socket, and
// (when created via top-level OpenRealPlay) logs out and closes the Client.
func (s *RealPlaySession) Close() error {
	if s == nil {
		return nil
	}
	var closeErr error
	s.closeOnce.Do(func() {
		// Atomically mark closed and expire socket deadlines under deadlineMu so
		// neither sendHeartbeat nor ReadFrame can overwrite the close deadline.
		s.deadlineMu.Lock()
		s.closed.Store(true)
		if s.conn != nil {
			_ = s.conn.SetDeadline(time.Now())
		}
		s.deadlineMu.Unlock()

		if s.hbRunning {
			close(s.hbStop)
			<-s.hbDone
			s.hbRunning = false
		}

		if s.conn != nil {
			_ = s.conn.Close()
		}

		if s.ownsClient && s.client != nil {
			closeErr = s.client.Close()
		}
	})
	return closeErr
}
