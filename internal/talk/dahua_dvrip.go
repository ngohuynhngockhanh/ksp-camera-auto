package talk

import (
	"context"
	"crypto/md5"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/proxy"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/xiongmai"
)

const (
	dahuaDVRIPHeaderLen = 32
	dahuaDefaultPort    = 37777
	dahuaAudioEncodePCMA byte = 0x0e
	dahuaAudioEncodePCMU byte = 0x0a
	dahuaAudioRate8kHz   byte = 0x02
)

// DahuaDVRIPTalkOptions configures a pure-Go Dahua/KBVision DVRIP 2-way talk session.
type DahuaDVRIPTalkOptions struct {
	Host        string
	Port        int
	Channel     int // 0-based channel
	Username    string
	Password    string
	Codec       Codec // CodecPCMA (default) or CodecPCMU
	Timeout     time.Duration
	DialContext func(ctx context.Context, network, addr string) (net.Conn, error)
}

// DahuaDVRIPSession streams G.711 audio over a Dahua DVRIP TCP session using
// 32-byte binary framing (0xa0 login, 0x1d talk control, 0xc0 binary talk data).
type DahuaDVRIPSession struct {
	conn       net.Conn
	sessionID  uint32
	channel    int
	codec      Codec
	sampleRate int
	timeout    time.Duration

	mu     sync.Mutex
	closed bool
	seq    uint32
}

// EncodeDahuaAudioFrame wraps raw G.711 bytes with the 8-byte Dahua DHAV talk
// audio header (`00 00 01 F0 <encodeType> <sampleRate> <lenLE uint16>`).
func EncodeDahuaAudioFrame(codec Codec, g711 []byte) []byte {
	enc := dahuaAudioEncodePCMA
	if codec == CodecPCMU {
		enc = dahuaAudioEncodePCMU
	}
	out := make([]byte, 8+len(g711))
	out[0] = 0x00
	out[1] = 0x00
	out[2] = 0x01
	out[3] = 0xf0
	out[4] = enc
	out[5] = dahuaAudioRate8kHz
	binary.LittleEndian.PutUint16(out[6:8], uint16(len(g711)))
	copy(out[8:], g711)
	return out
}

// BuildDahuaTalkDataPacket frames a DHAV audio payload into a 32-byte Dahua DVRIP
// talk audio packet (`0xc0000000`).
func BuildDahuaTalkDataPacket(sessionID, seq uint32, channel int, codec Codec, g711 []byte) []byte {
	payload := EncodeDahuaAudioFrame(codec, g711)
	pkt := make([]byte, dahuaDVRIPHeaderLen+len(payload))
	binary.BigEndian.PutUint32(pkt[0:4], 0xc0000000)
	binary.LittleEndian.PutUint32(pkt[4:8], uint32(len(payload)))
	binary.LittleEndian.PutUint32(pkt[8:12], seq)
	pkt[12] = byte(channel)
	binary.LittleEndian.PutUint32(pkt[16:20], sessionID)
	copy(pkt[dahuaDVRIPHeaderLen:], payload)
	return pkt
}

// OpenDahuaDVRIPTalk connects to a Dahua/KBVision DVRIP TCP port, completes the
// 2-step MD5 digest handshake, and starts a talk channel session (`0x1d`).
func OpenDahuaDVRIPTalk(ctx context.Context, opts DahuaDVRIPTalkOptions) (*DahuaDVRIPSession, error) {
	host := strings.TrimSpace(opts.Host)
	if host == "" {
		return nil, errors.New("talk/dahua_dvrip: host is required")
	}
	port := opts.Port
	if port <= 0 {
		port = dahuaDefaultPort
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 8 * time.Second
	}
	codec := NormalizeCodec(string(opts.Codec))
	if codec == CodecPCM16 {
		codec = CodecPCMA
	}
	dialFn := opts.DialContext
	if dialFn == nil {
		dialFn = proxy.DialContext
	}

	dialCtx, cancel := context.WithTimeout(ctx, timeout)
	conn, err := dialFn(dialCtx, "tcp", net.JoinHostPort(host, fmt.Sprintf("%d", port)))
	cancel()
	if err != nil {
		return nil, fmt.Errorf("talk/dahua_dvrip: dial %s:%d: %w", host, port, err)
	}

	cleanup := true
	defer func() {
		if cleanup {
			_ = conn.Close()
		}
	}()

	s := &DahuaDVRIPSession{
		conn:       conn,
		channel:    opts.Channel,
		codec:      codec,
		sampleRate: DefaultSampleRate,
		timeout:    timeout,
	}
	if err := s.login(ctx, opts.Username, opts.Password); err != nil {
		return nil, err
	}
	if err := s.sendTalkControl(ctx, true); err != nil {
		return nil, err
	}

	cleanup = false
	return s, nil
}

func (s *DahuaDVRIPSession) login(ctx context.Context, user, pass string) error {
	// Step 1: 0xa0010000 realm/random challenge request.
	realmReq := make([]byte, dahuaDVRIPHeaderLen)
	binary.BigEndian.PutUint32(realmReq[0:4], 0xa0010000)
	binary.BigEndian.PutUint64(realmReq[24:32], 0x050201010000a1aa)
	if err := s.writeRaw(ctx, realmReq); err != nil {
		return fmt.Errorf("talk/dahua_dvrip: realm request: %w", err)
	}
	_, body, err := s.readFrame(ctx)
	if err != nil {
		return fmt.Errorf("talk/dahua_dvrip: realm response: %w", err)
	}
	realm, random, err := parseDahuaRealm(string(body))
	if err != nil {
		return err
	}

	// Step 2: 0xa0050000 2-step MD5 login matching internal/dahua/dhip.go.
	hash := dahuaLoginHash(user, pass, realm, random)
	loginReq := make([]byte, dahuaDVRIPHeaderLen+len(hash))
	binary.BigEndian.PutUint32(loginReq[0:4], 0xa0050000)
	binary.LittleEndian.PutUint32(loginReq[4:8], uint32(len(hash)))
	binary.BigEndian.PutUint64(loginReq[24:32], 0x050200080000a1aa)
	copy(loginReq[dahuaDVRIPHeaderLen:], hash)
	if err := s.writeRaw(ctx, loginReq); err != nil {
		return fmt.Errorf("talk/dahua_dvrip: login request: %w", err)
	}
	hdr, _, err := s.readFrame(ctx)
	if err != nil {
		return fmt.Errorf("talk/dahua_dvrip: login response: %w", err)
	}
	if hdr[9] != 0x08 {
		return fmt.Errorf("talk/dahua_dvrip: login rejected (code % x)", hdr[8:12])
	}
	s.sessionID = binary.LittleEndian.Uint32(hdr[16:20])
	return nil
}

func (s *DahuaDVRIPSession) sendTalkControl(ctx context.Context, start bool) error {
	ctrl := make([]byte, dahuaDVRIPHeaderLen)
	binary.BigEndian.PutUint32(ctrl[0:4], 0x1d000000)
	if start {
		ctrl[8] = 0x01 // start talk
	} else {
		ctrl[8] = 0x00 // stop talk
	}
	ctrl[12] = byte(s.channel)
	if s.codec == CodecPCMU {
		ctrl[13] = dahuaAudioEncodePCMU
	} else {
		ctrl[13] = dahuaAudioEncodePCMA
	}
	ctrl[14] = dahuaAudioRate8kHz
	binary.LittleEndian.PutUint32(ctrl[16:20], s.sessionID)
	if err := s.writeRaw(ctx, ctrl); err != nil {
		return fmt.Errorf("talk/dahua_dvrip: talk control start=%v: %w", start, err)
	}
	if !start {
		return nil
	}
	hdr, _, err := s.readFrame(ctx)
	if err != nil {
		return fmt.Errorf("talk/dahua_dvrip: talk control ack: %w", err)
	}
	if hdr[0] == 0xb0 && hdr[8] != 0x00 {
		return fmt.Errorf("talk/dahua_dvrip: talk start rejected (err=0x%02x)", hdr[8])
	}
	return nil
}

func (s *DahuaDVRIPSession) Transport() TransportKind { return TransportDahuaDVRIP }
func (s *DahuaDVRIPSession) Codec() Codec             { return s.codec }
func (s *DahuaDVRIPSession) SampleRate() int          { return s.sampleRate }

// WriteAudio sends G.711 audio framed in 0xc0 DVRIP packets with DHAV audio headers.
func (s *DahuaDVRIPSession) WriteAudio(ctx context.Context, g711 []byte) error {
	if len(g711) == 0 {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrSessionClosed
	}

	const maxChunk = DefaultFrameSamples
	for off := 0; off < len(g711); off += maxChunk {
		end := off + maxChunk
		if end > len(g711) {
			end = len(g711)
		}
		pkt := BuildDahuaTalkDataPacket(s.sessionID, s.seq, s.channel, s.codec, g711[off:end])
		s.seq++
		if err := s.writeRaw(ctx, pkt); err != nil {
			return fmt.Errorf("talk/dahua_dvrip: write audio frame: %w", err)
		}
	}
	return nil
}

// Close sends a stop-talk control frame (best effort) and closes the TCP socket.
func (s *DahuaDVRIPSession) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.mu.Unlock()

	stopCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	_ = s.sendTalkControl(stopCtx, false)
	cancel()
	return s.conn.Close()
}

func (s *DahuaDVRIPSession) writeRaw(ctx context.Context, b []byte) error {
	dl := time.Now().Add(s.timeout)
	if cdl, ok := ctx.Deadline(); ok && cdl.Before(dl) {
		dl = cdl
	}
	_ = s.conn.SetWriteDeadline(dl)
	_, err := s.conn.Write(b)
	return err
}

func (s *DahuaDVRIPSession) readFrame(ctx context.Context) ([]byte, []byte, error) {
	dl := time.Now().Add(s.timeout)
	if cdl, ok := ctx.Deadline(); ok && cdl.Before(dl) {
		dl = cdl
	}
	_ = s.conn.SetReadDeadline(dl)
	hdr := make([]byte, dahuaDVRIPHeaderLen)
	if _, err := io.ReadFull(s.conn, hdr); err != nil {
		return nil, nil, err
	}
	chunk := binary.LittleEndian.Uint32(hdr[4:8])
	if chunk == 0 {
		return hdr, nil, nil
	}
	if chunk > 1<<20 {
		return nil, nil, fmt.Errorf("talk/dahua_dvrip: oversized frame %d", chunk)
	}
	body := make([]byte, chunk)
	if _, err := io.ReadFull(s.conn, body); err != nil {
		return nil, nil, err
	}
	return hdr, body, nil
}

func parseDahuaRealm(body string) (realm, random string, err error) {
	i := strings.Index(body, "Login to")
	if i < 0 {
		return "", "", fmt.Errorf("talk/dahua_dvrip: realm not found")
	}
	j := strings.Index(body[i:], "\r\n")
	if j < 0 {
		return "", "", fmt.Errorf("talk/dahua_dvrip: malformed realm")
	}
	realm = body[i : i+j]

	r := strings.Index(body, "Random:")
	if r < 0 {
		return "", "", fmt.Errorf("talk/dahua_dvrip: random not found")
	}
	rest := body[r+len("Random:"):]
	if k := strings.Index(rest, "\r\n"); k >= 0 {
		rest = rest[:k]
	}
	random = strings.TrimSpace(rest)
	if realm == "" || random == "" {
		return "", "", fmt.Errorf("talk/dahua_dvrip: empty realm/random")
	}
	return realm, random, nil
}

func dahuaMD5Upper(s string) string {
	sum := md5.Sum([]byte(s))
	return strings.ToUpper(fmt.Sprintf("%x", sum))
}

func dahuaLoginHash(user, pass, realm, random string) string {
	h1 := dahuaMD5Upper(user + ":" + random + ":" + dahuaMD5Upper(user+":"+realm+":"+pass))
	h2 := dahuaMD5Upper(user + ":" + random + ":" + xiongmai.MD5_8(pass))
	return user + "&&" + h1 + h2
}
