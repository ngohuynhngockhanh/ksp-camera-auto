package talk

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/proxy"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/xiongmai"
)

// Xiongmai Sofia binary TCP OPTalk message IDs (DVRIP / NetIP :34567).
const (
	xmSofiaHeaderLen        = 20
	xmMsgTalkReq     uint16 = 1430
	xmMsgTalkRsp     uint16 = 1431
	xmMsgTalkData    uint16 = 1432
	xmMsgTalkClaim   uint16 = 1434
	xmMsgTalkClaimR  uint16 = 1435
)

// XMeyeOPTalkOptions configures a pure-Go Xiongmai/XMeye Sofia OPTalk session.
type XMeyeOPTalkOptions struct {
	Host        string
	Port        int // defaults to xiongmai.DefaultSofiaPort (34567)
	Username    string
	Password    string
	Codec       Codec // CodecPCMA (default) or CodecPCMU
	Timeout     time.Duration
	DialContext func(ctx context.Context, network, addr string) (net.Conn, error)
}

// XMeyeOPTalkSession streams G.711 audio over Xiongmai Sofia TCP (:34567) using
// OPTalk control JSON (MsgTalkReq 1430) and Sofia binary audio frames (MsgTalkData 1432).
type XMeyeOPTalkSession struct {
	conn       net.Conn
	sessionID  uint32
	sessHex    string
	codec      Codec
	sampleRate int
	timeout    time.Duration

	mu     sync.Mutex
	closed bool
	seq    uint32
}

// EncodeXMeyeAudioFrame prepends the 8-byte Xiongmai Sofia talk audio header
// (`00 00 01 FA <encodeType=0x0E G.711A> <rate=0x02 8kHz> <lenLE uint16>`).
func EncodeXMeyeAudioFrame(codec Codec, g711 []byte) []byte {
	enc := byte(0x0e) // G711_ALAW
	if codec == CodecPCMU {
		enc = 0x0a // G711_ULAW
	}
	out := make([]byte, 8+len(g711))
	out[0] = 0x00
	out[1] = 0x00
	out[2] = 0x01
	out[3] = 0xfa
	out[4] = enc
	out[5] = 0x02 // 8 kHz
	binary.LittleEndian.PutUint16(out[6:8], uint16(len(g711)))
	copy(out[8:], g711)
	return out
}

// BuildXMeyeTalkPacket wraps a Sofia 20-byte header (MsgTalkData=1432) around
// an XMeye audio frame.
func BuildXMeyeTalkPacket(sessID, seq uint32, codec Codec, g711 []byte) []byte {
	body := EncodeXMeyeAudioFrame(codec, g711)
	return encodeXMSofiaPacket(sessID, seq, xmMsgTalkData, body)
}

// OpenXMeyeOPTalk connects to Xiongmai Sofia TCP, logs in using xiongmai.MD5_8,
// and negotiates OPTalk Claim/Start on the control socket.
func OpenXMeyeOPTalk(ctx context.Context, opts XMeyeOPTalkOptions) (*XMeyeOPTalkSession, error) {
	host := strings.TrimSpace(opts.Host)
	if host == "" {
		return nil, errors.New("talk/xmeye_optalk: host is required")
	}
	port := opts.Port
	if port <= 0 || port == 80 || port == 443 || port == 554 {
		port = xiongmai.DefaultSofiaPort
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
	conn, err := dialFn(dialCtx, "tcp", net.JoinHostPort(host, strconv.Itoa(port)))
	cancel()
	if err != nil {
		return nil, fmt.Errorf("talk/xmeye_optalk: dial %s:%d: %w", host, port, err)
	}

	cleanup := true
	defer func() {
		if cleanup {
			_ = conn.Close()
		}
	}()

	s := &XMeyeOPTalkSession{
		conn:       conn,
		codec:      codec,
		sampleRate: DefaultSampleRate,
		timeout:    timeout,
	}

	// 1. Sofia Login (MsgLoginReq = 1000) reusing xiongmai.MD5_8.
	loginResp, loginSessID, err := s.rpc(ctx, xiongmai.MsgLoginReq, map[string]any{
		"EncryptType": "MD5",
		"LoginType":   "DVRIP-Web",
		"PassWord":    xiongmai.MD5_8(opts.Password),
		"UserName":    opts.Username,
	})
	if err != nil {
		return nil, fmt.Errorf("talk/xmeye_optalk: login: %w", err)
	}
	if ret := xmRet(loginResp); ret != 100 {
		return nil, fmt.Errorf("talk/xmeye_optalk: login rejected (Ret=%d)", ret)
	}
	sessHex, _ := loginResp["SessionID"].(string)
	sessNum := parseXMSessionHex(sessHex)
	if sessNum == 0 {
		sessNum = loginSessID
	}
	if sessHex == "" {
		sessHex = fmt.Sprintf("0x%08X", sessNum)
	}
	s.sessionID = sessNum
	s.sessHex = sessHex

	// 2. OPTalk Start (MsgTalkReq = 1430).
	encName := "G711_ALAW"
	if codec == CodecPCMU {
		encName = "G711_ULAW"
	}
	talkResp, _, err := s.rpc(ctx, xmMsgTalkReq, map[string]any{
		"Name":      "OPTalk",
		"SessionID": s.sessHex,
		"OPTalk": map[string]any{
			"Action": "Start",
			"AudioFormat": map[string]any{
				"BitRate":    128,
				"EncodeType": encName,
				"SampleBit":  8,
				"SampleRate": DefaultSampleRate,
			},
		},
	})
	if err != nil {
		return nil, fmt.Errorf("talk/xmeye_optalk: OPTalk Start: %w", err)
	}
	if ret := xmRet(talkResp); ret != 0 && ret != 100 {
		return nil, fmt.Errorf("talk/xmeye_optalk: OPTalk Start rejected (Ret=%d)", ret)
	}

	cleanup = false
	return s, nil
}

func (s *XMeyeOPTalkSession) Transport() TransportKind { return TransportXMeyeOPTalk }
func (s *XMeyeOPTalkSession) Codec() Codec             { return s.codec }
func (s *XMeyeOPTalkSession) SampleRate() int          { return s.sampleRate }

// WriteAudio sends G.711 audio chunks framed as Sofia MsgTalkData (1432) packets.
func (s *XMeyeOPTalkSession) WriteAudio(ctx context.Context, g711 []byte) error {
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
		pkt := BuildXMeyeTalkPacket(s.sessionID, s.seq, s.codec, g711[off:end])
		s.seq++

		dl := time.Now().Add(s.timeout)
		if cdl, ok := ctx.Deadline(); ok && cdl.Before(dl) {
			dl = cdl
		}
		_ = s.conn.SetWriteDeadline(dl)
		if _, err := s.conn.Write(pkt); err != nil {
			return fmt.Errorf("talk/xmeye_optalk: write audio frame: %w", err)
		}
	}
	return nil
}

// Close sends OPTalk Stop (best effort) and closes the Sofia TCP connection.
func (s *XMeyeOPTalkSession) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.mu.Unlock()

	stopCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	_, _, _ = s.rpc(stopCtx, xmMsgTalkReq, map[string]any{
		"Name":      "OPTalk",
		"SessionID": s.sessHex,
		"OPTalk": map[string]any{
			"Action": "Stop",
		},
	})
	cancel()
	return s.conn.Close()
}

func (s *XMeyeOPTalkSession) rpc(ctx context.Context, msgID uint16, payload map[string]any) (map[string]any, uint32, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, 0, err
	}
	body := append(raw, '\n', 0x00)
	seq := s.seq
	s.seq++
	pkt := encodeXMSofiaPacket(s.sessionID, seq, msgID, body)

	dl := time.Now().Add(s.timeout)
	if cdl, ok := ctx.Deadline(); ok && cdl.Before(dl) {
		dl = cdl
	}
	_ = s.conn.SetDeadline(dl)
	if _, err := s.conn.Write(pkt); err != nil {
		return nil, 0, err
	}

	var hdr [xmSofiaHeaderLen]byte
	if _, err := io.ReadFull(s.conn, hdr[:]); err != nil {
		return nil, 0, err
	}
	if hdr[0] != 0xFF {
		return nil, 0, fmt.Errorf("invalid sofia magic 0x%02X", hdr[0])
	}
	respSessID := binary.LittleEndian.Uint32(hdr[4:8])
	dataLen := binary.LittleEndian.Uint32(hdr[16:20])
	if dataLen > 1<<20 {
		return nil, respSessID, fmt.Errorf("oversized sofia payload %d", dataLen)
	}
	respBody := make([]byte, dataLen)
	if dataLen > 0 {
		if _, err := io.ReadFull(s.conn, respBody); err != nil {
			return nil, respSessID, err
		}
	}
	clean := bytes.TrimRight(respBody, "\x00\r\n ")
	if len(clean) == 0 {
		return map[string]any{"Ret": 100}, respSessID, nil
	}
	var out map[string]any
	if err := json.Unmarshal(clean, &out); err != nil {
		return nil, respSessID, err
	}
	return out, respSessID, nil
}

func encodeXMSofiaPacket(sessID, seq uint32, msgID uint16, body []byte) []byte {
	pkt := make([]byte, xmSofiaHeaderLen+len(body))
	pkt[0] = 0xFF
	pkt[1] = 0x01
	binary.LittleEndian.PutUint32(pkt[4:8], sessID)
	binary.LittleEndian.PutUint32(pkt[8:12], seq)
	binary.LittleEndian.PutUint16(pkt[14:16], msgID)
	binary.LittleEndian.PutUint32(pkt[16:20], uint32(len(body)))
	copy(pkt[xmSofiaHeaderLen:], body)
	return pkt
}

func xmRet(m map[string]any) int {
	if m == nil {
		return 0
	}
	switch v := m["Ret"].(type) {
	case float64:
		return int(v)
	case int:
		return v
	case json.Number:
		n, _ := v.Int64()
		return int(n)
	}
	return 0
}

func parseXMSessionHex(s string) uint32 {
	s = strings.TrimSpace(strings.TrimPrefix(strings.ToLower(s), "0x"))
	if s == "" {
		return 0
	}
	v, err := strconv.ParseUint(s, 16, 32)
	if err != nil {
		return 0
	}
	return uint32(v)
}
