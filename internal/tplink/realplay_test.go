package tplink

import (
	"bufio"
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
)

const (
	rpTestUser      = "admin"
	rpTestCred      = "FixtureTPLink8800!2026"
	rpTestWrongCred = "WrongFixture8800!000"
	rpTestRealm     = "TP-LINK IP-Camera"
	rpTestNonce     = "a1b2c3d4e5f60708"
	rpTestKeyNonce  = "9988776655443322"
	rpTestSessionID = "sess-8800-01"

	// Valid minimal H.264 / H.265 / ADTS AAC elementary fixtures.
	rpTestH264KeyB64 = "AAAAAWdkAAyssgKDPz4CIAAAAwAgAAAGQeKFSQAAAAFo68PLIsAAAAABZYiEC//+21vzLKpSiq0ORvowkv1w6svdwqUDRlDO08l6mYAASTNgV/CNInRpWAJoAAA7gvIEVwWUggOz"
	rpTestH264PB64   = "AAAAAUGaOxCv/jhAAD0g"
	rpTestH265KeyB64 = "AAAAAUABDAH//wFgAAADAJAAAAMAAAMAPJKAkAAAAAFCAQEBYAAAAwCQAAADAAADADygCggLn3lkqSTK8BaAgAAAAwCAAAAMhAAAAAFEAcFytGJAAAAAASgBrx1lqiD3z4D/8cwfyYR9+La6+s1htePBAi3gqBeWA0xOGp7QkwAAAwAkwAAUwAAAAwAAAwAKCA=="
	rpTestH265PB64   = "AAAAAQIB0Al+EMY62nD5iTrzkhnLlK0ugA=="
	rpTestADTS0B64   = "//FgQAOf/N4CAExhdmM2MC4zMS4xMDIAAjBADg=="
	rpTestADTS1B64   = "//FgQAF//AEYIAc="
)

func setRealPlayTestCred(o *RealPlayOptions, cred string) {
	o.Password = cred
}

func mustDecodeB64(t *testing.T, s string) []byte {
	t.Helper()
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		t.Fatalf("base64 decode: %v", err)
	}
	return b
}

// --- ISO/IEC 13818-1 MPEG-TS Test Packet Builders ---

func buildTestPAT(pmtPID uint16) []byte {
	pkt := bytes.Repeat([]byte{0xFF}, mpegTSPacketSize)
	pkt[0] = mpegTSSyncByte
	pkt[1] = 0x40 // PUSI=1, PID=0x0000
	pkt[2] = 0x00
	pkt[3] = 0x10 // payload only, CC=0
	pkt[4] = 0x00 // pointer_field

	sec := pkt[5:]
	sec[0] = 0x00 // table_id PAT
	sec[1] = 0xB0
	sec[2] = 0x0D // section_length = 13 (5 hdr + 4 entry + 4 CRC)
	sec[3] = 0x00
	sec[4] = 0x01 // transport_stream_id
	sec[5] = 0xC1 // version 0, current=1
	sec[6] = 0x00
	sec[7] = 0x00
	sec[8] = 0x00
	sec[9] = 0x01 // program_number = 1
	sec[10] = byte(0xE0 | ((pmtPID >> 8) & 0x1F))
	sec[11] = byte(pmtPID & 0xFF)
	// CRC32 placeholder (4 bytes)
	sec[12], sec[13], sec[14], sec[15] = 0x00, 0x00, 0x00, 0x00
	return pkt
}

type testPMTES struct {
	streamType byte
	pid        uint16
	desc       []byte
}

func buildTestPMT(pmtPID, pcrPID uint16, entries []testPMTES) []byte {
	pkt := bytes.Repeat([]byte{0xFF}, mpegTSPacketSize)
	pkt[0] = mpegTSSyncByte
	pkt[1] = byte(0x40 | ((pmtPID >> 8) & 0x1F))
	pkt[2] = byte(pmtPID & 0xFF)
	pkt[3] = 0x10
	pkt[4] = 0x00 // pointer_field

	var esBuf bytes.Buffer
	for _, e := range entries {
		esBuf.WriteByte(e.streamType)
		esBuf.WriteByte(byte(0xE0 | ((e.pid >> 8) & 0x1F)))
		esBuf.WriteByte(byte(e.pid & 0xFF))
		esBuf.WriteByte(byte(0xF0 | ((len(e.desc) >> 8) & 0x0F)))
		esBuf.WriteByte(byte(len(e.desc) & 0xFF))
		esBuf.Write(e.desc)
	}

	secLen := 9 + esBuf.Len() + 4
	sec := pkt[5:]
	sec[0] = 0x02 // table_id PMT
	sec[1] = byte(0xB0 | ((secLen >> 8) & 0x0F))
	sec[2] = byte(secLen & 0xFF)
	sec[3] = 0x00
	sec[4] = 0x01 // program_number
	sec[5] = 0xC1
	sec[6] = 0x00
	sec[7] = 0x00
	sec[8] = byte(0xE0 | ((pcrPID >> 8) & 0x1F))
	sec[9] = byte(pcrPID & 0xFF)
	sec[10] = 0xF0
	sec[11] = 0x00 // program_info_length = 0
	copy(sec[12:], esBuf.Bytes())
	return pkt
}

func encodeTestPES(streamID byte, pts90k uint64, bounded bool, payload []byte) []byte {
	hdr := make([]byte, 14)
	hdr[0], hdr[1], hdr[2] = 0x00, 0x00, 0x01
	hdr[3] = streamID
	if bounded && len(payload)+8 <= 0xFFFF {
		binary.BigEndian.PutUint16(hdr[4:6], uint16(8+len(payload)))
	} else {
		binary.BigEndian.PutUint16(hdr[4:6], 0)
	}
	hdr[6] = 0x80 // marker '10'
	hdr[7] = 0x80 // PTS only
	hdr[8] = 0x05 // PTS length = 5
	pts := pts90k & ((1 << 33) - 1)
	hdr[9] = byte(0x21 | (((pts >> 30) & 0x07) << 1))
	hdr[10] = byte((pts >> 22) & 0xFF)
	hdr[11] = byte(0x01 | (((pts >> 15) & 0x7F) << 1))
	hdr[12] = byte((pts >> 7) & 0xFF)
	hdr[13] = byte(0x01 | ((pts & 0x7F) << 1))

	out := make([]byte, len(hdr)+len(payload))
	copy(out, hdr)
	copy(out[len(hdr):], payload)
	return out
}

func packetizeTestPES(pid uint16, pes []byte) []byte {
	var out bytes.Buffer
	cc := byte(0)
	first := true
	for off := 0; off < len(pes); {
		pkt := make([]byte, mpegTSPacketSize)
		pkt[0] = mpegTSSyncByte
		pkt[1] = byte((pid >> 8) & 0x1F)
		if first {
			pkt[1] |= 0x40 // PUSI
			first = false
		}
		pkt[2] = byte(pid & 0xFF)

		rem := len(pes) - off
		if rem >= 184 {
			pkt[3] = 0x10 | (cc & 0x0F)
			copy(pkt[4:], pes[off:off+184])
			off += 184
		} else {
			// Insert adaptation field stuffing to pad packet cleanly to 188B.
			pkt[3] = 0x30 | (cc & 0x0F)
			stuffLen := 184 - rem
			afLen := stuffLen - 1 // 1 byte for afLen itself
			pkt[4] = byte(afLen)
			if afLen > 0 {
				pkt[5] = 0x00 // flags
				for i := 6; i < 5+afLen; i++ {
					pkt[i] = 0xFF
				}
			}
			copy(pkt[5+afLen:], pes[off:])
			off = len(pes)
		}
		cc++
		out.Write(pkt)
	}
	return out.Bytes()
}

func encryptTestAES128CBC(t *testing.T, key, iv, plain []byte) []byte {
	t.Helper()
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatalf("aes.NewCipher: %v", err)
	}
	padded := PKCS7Pad(plain, aes.BlockSize)
	ct := make([]byte, len(padded))
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(ct, padded)
	return ct
}

// --- Mock TP-Link :8800 Multipart Streaming Server ---

type mockPartSpec struct {
	contentType  string
	body         []byte
	encrypt      bool
	encryptRaw   bool // if true, encrypt without PKCS#7 padding (must be 16B aligned)
	omitLength   bool
	extraHeaders map[string]string
	delayBefore  time.Duration
}

type mock8800Config struct {
	encryptType       string // e.g. "3" or ""
	qop               string // e.g. "auth" or ""
	expectedAuthMode  string // "sha256", "md5", "raw", "none"
	closeOn401        bool
	lockoutOn401      bool
	keyExchangeNonce  string
	useHexPrefixAES   bool
	sessionID         string
	boundary          string
	rawBoundaryPrefix bool // emit boundary without leading "--"
	parts             []mockPartSpec
	holdOpen          bool
}

type mock8800Server struct {
	host        string
	port        int
	closeFn     func()
	authTries   atomic.Int32
	mu          sync.Mutex
	previewReq  []byte
	previewDone chan struct{}
	previewOnce sync.Once
}

func startMock8800Server(t *testing.T, cfg mock8800Config) *mock8800Server {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	host, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(portStr)

	boundary := cfg.boundary
	if boundary == "" {
		boundary = DeviceStreamBoundary
	}

	srv := &mock8800Server{
		host:        host,
		port:        port,
		closeFn:     func() { _ = ln.Close() },
		previewDone: make(chan struct{}),
	}

	var expectedPwd string
	switch cfg.expectedAuthMode {
	case "sha256":
		expectedPwd = HashPasswordSHA256(rpTestCred)
	case "md5":
		expectedPwd = HashPasswordMD5(rpTestCred)
	case "raw":
		expectedPwd = rpTestCred
	}

	verifyDigest := func(authHdr string) bool {
		if cfg.expectedAuthMode == "none" {
			return true
		}
		trimmed := strings.TrimSpace(authHdr)
		if len(trimmed) < 7 || !strings.EqualFold(trimmed[:6], "digest") {
			return false
		}
		params := parseKeyValueParams(trimmed[7:])
		if params["username"] != rpTestUser || params["nonce"] != rpTestNonce || params["uri"] != "/stream" {
			return false
		}
		ha1 := digestHashHex("", rpTestUser+":"+rpTestRealm+":"+expectedPwd)
		ha2 := digestHashHex("", "POST:/stream")
		var want string
		if params["qop"] != "" {
			want = digestHashHex("", ha1+":"+rpTestNonce+":"+params["nc"]+":"+params["cnonce"]+":"+params["qop"]+":"+ha2)
		} else {
			want = digestHashHex("", ha1+":"+rpTestNonce+":"+ha2)
		}
		return strings.EqualFold(params["response"], want)
	}

	readHTTPReq := func(br *bufio.Reader) (string, map[string]string, error) {
		reqLine, err := readLineBounded(br, 4096)
		if err != nil {
			return "", nil, err
		}
		hdrs := make(map[string]string)
		for {
			line, err := readLineBounded(br, 4096)
			if err != nil {
				return "", nil, err
			}
			if line == "" {
				break
			}
			if k, v, ok := strings.Cut(line, ":"); ok {
				hdrs[strings.ToLower(strings.TrimSpace(k))] = strings.TrimSpace(v)
			}
		}
		return reqLine, hdrs, nil
	}

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				br := bufio.NewReader(c)

				for {
					reqLine, hdrs, err := readHTTPReq(br)
					if err != nil {
						return
					}
					if !strings.HasPrefix(reqLine, "POST /stream ") {
						_, _ = io.WriteString(c, "HTTP/1.1 404 Not Found\r\nContent-Length: 0\r\n\r\n")
						return
					}
					authHdr := hdrs["authorization"]
					if authHdr != "" {
						srv.authTries.Add(1)
					}
					if cfg.expectedAuthMode != "none" && !verifyDigest(authHdr) {
						if cfg.lockoutOn401 && authHdr != "" {
							body := `{"error_code":-40404,"lock_time":1800}`
							_, _ = fmt.Fprintf(c, "HTTP/1.1 401 Unauthorized\r\nContent-Type: application/json\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s", len(body), body)
							return
						}
						www := fmt.Sprintf(`Digest realm="%s", nonce="%s"`, rpTestRealm, rpTestNonce)
						if cfg.encryptType != "" {
							www += fmt.Sprintf(`, encrypt_type="%s"`, cfg.encryptType)
						}
						if cfg.qop != "" {
							www += fmt.Sprintf(`, qop="%s"`, cfg.qop)
						}
						connHdr := "keep-alive"
						if cfg.closeOn401 {
							connHdr = "close"
						}
						_, _ = fmt.Fprintf(c, "HTTP/1.1 401 Unauthorized\r\nWWW-Authenticate: %s\r\nConnection: %s\r\nContent-Length: 0\r\n\r\n", www, connHdr)
						if cfg.closeOn401 {
							return
						}
						continue
					}

					// Send 200 OK headers immediately.
					var okResp strings.Builder
					okResp.WriteString("HTTP/1.1 200 OK\r\n")
					fmt.Fprintf(&okResp, "Content-Type: multipart/mixed; boundary=%s\r\n", boundary)
					if cfg.keyExchangeNonce != "" {
						fmt.Fprintf(&okResp, "Key-Exchange: nonce=\"%s\"\r\n", cfg.keyExchangeNonce)
					}
					if cfg.sessionID != "" {
						fmt.Fprintf(&okResp, "X-Session-Id: %s\r\n", cfg.sessionID)
					}
					okResp.WriteString("\r\n")
					if _, err := io.WriteString(c, okResp.String()); err != nil {
						return
					}

					// Read client's JSON preview request multipart part.
					for {
						line, err := readLineBounded(br, 4096)
						if err != nil {
							return
						}
						if line == "--"+ClientStreamBoundary || line == ClientStreamBoundary {
							break
						}
					}
					cl := 0
					for {
						line, err := readLineBounded(br, 4096)
						if err != nil {
							return
						}
						if line == "" {
							break
						}
						if k, v, ok := strings.Cut(line, ":"); ok && strings.EqualFold(strings.TrimSpace(k), "content-length") {
							cl, _ = strconv.Atoi(strings.TrimSpace(v))
						}
					}
					if cl > 0 {
						reqBody := make([]byte, cl)
						if _, err := io.ReadFull(br, reqBody); err != nil {
							return
						}
						srv.mu.Lock()
						srv.previewReq = reqBody
						srv.mu.Unlock()
						srv.previewOnce.Do(func() { close(srv.previewDone) })
					}

					// Derive AES keys if configured.
					var aesKey, aesIV []byte
					if cfg.keyExchangeNonce != "" {
						if cfg.useHexPrefixAES {
							aesKey, aesIV = deriveStreamAESKeysHexPrefix(rpTestUser, cfg.keyExchangeNonce, expectedPwd, false)
						} else {
							aesKey, aesIV = DeriveStreamAESKeys(rpTestUser, cfg.keyExchangeNonce, expectedPwd)
						}
					}

					delim := "--" + boundary
					if cfg.rawBoundaryPrefix {
						delim = boundary
					}

					for _, p := range cfg.parts {
						if p.delayBefore > 0 {
							time.Sleep(p.delayBefore)
						}
						body := p.body
						if p.encrypt {
							if p.encryptRaw {
								block, _ := aes.NewCipher(aesKey)
								ct := make([]byte, len(body))
								cipher.NewCBCEncrypter(block, aesIV).CryptBlocks(ct, body)
								body = ct
							} else {
								body = encryptTestAES128CBC(t, aesKey, aesIV, body)
							}
						}

						var pb bytes.Buffer
						pb.WriteString(delim)
						pb.WriteString("\r\n")
						fmt.Fprintf(&pb, "Content-Type: %s\r\n", p.contentType)
						if !p.omitLength {
							fmt.Fprintf(&pb, "Content-Length: %d\r\n", len(body))
						}
						if p.encrypt {
							pb.WriteString("X-If-Encrypt: 1\r\n")
						}
						for ek, ev := range p.extraHeaders {
							fmt.Fprintf(&pb, "%s: %s\r\n", ek, ev)
						}
						pb.WriteString("\r\n")
						pb.Write(body)
						pb.WriteString("\r\n")
						if _, err := c.Write(pb.Bytes()); err != nil {
							return
						}
					}

					if cfg.holdOpen {
						_, _ = io.Copy(io.Discard, br)
					} else {
						_, _ = io.WriteString(c, delim+"--\r\n")
					}
					return
				}
			}(conn)
		}
	}()

	return srv
}

func (s *mock8800Server) waitPreviewReq(t *testing.T) []byte {
	t.Helper()
	select {
	case <-s.previewDone:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for server to receive preview request")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]byte(nil), s.previewReq...)
}

func TestOpenRealPlayGen3DigestEncryptedH264AAC(t *testing.T) {
	h264Key := mustDecodeB64(t, rpTestH264KeyB64)
	h264P := mustDecodeB64(t, rpTestH264PB64)
	adts0 := mustDecodeB64(t, rpTestADTS0B64)
	adts1 := mustDecodeB64(t, rpTestADTS1B64)

	// Extract just the IDR NALU (type 5) from h264Key to test cached SPS/PPS injection on a later IDR!
	var bareIDR []byte
	for _, nalu := range splitAnnexBNALUs(h264Key) {
		if len(nalu) > 0 && (nalu[0]&0x1F) == 5 {
			bareIDR = append([]byte{0x00, 0x00, 0x00, 0x01}, nalu...)
			break
		}
	}
	if len(bareIDR) == 0 {
		t.Fatal("fixture missing H.264 IDR NALU")
	}

	const (
		pmtPID   = 0x1000
		videoPID = 0x0100
		audioPID = 0x0101
	)
	patPMT := append(buildTestPAT(pmtPID), buildTestPMT(pmtPID, videoPID, []testPMTES{
		{streamType: 0x1B, pid: videoPID},
		{streamType: 0x0F, pid: audioPID},
	})...)

	// Part 1: PAT/PMT + H.264 IDR (unbounded PES) + 2 concatenated ADTS AAC frames (bounded PES).
	ts1 := append([]byte(nil), patPMT...)
	ts1 = append(ts1, packetizeTestPES(videoPID, encodeTestPES(0xE0, 90000, false, h264Key))...)
	ts1 = append(ts1, packetizeTestPES(audioPID, encodeTestPES(0xC0, 90000, true, append(append([]byte(nil), adts0...), adts1...)))...)

	// Part 2: P-frame + bare IDR (without inline SPS/PPS; demuxer must inject cached SPS+PPS!).
	ts2 := append(
		packetizeTestPES(videoPID, encodeTestPES(0xE0, 93600, false, h264P)),
		packetizeTestPES(videoPID, encodeTestPES(0xE0, 97200, false, bareIDR))...,
	)

	srv := startMock8800Server(t, mock8800Config{
		encryptType:      "3",
		qop:              "auth",
		expectedAuthMode: "sha256",
		keyExchangeNonce: rpTestKeyNonce,
		sessionID:        rpTestSessionID,
		parts: []mockPartSpec{
			{
				contentType: "application/json",
				body:        []byte(`{"type":"response","seq":1,"params":{"error_code":0}}`),
				encrypt:     true,
			},
			{
				contentType: "video/mp2t",
				body:        ts1,
				encrypt:     true,
			},
			{
				contentType: "video/mp2t",
				body:        ts2,
				encrypt:     true,
			},
		},
	})
	defer srv.closeFn()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var customDialCount atomic.Int32
	opts := RealPlayOptions{
		Host:       srv.host,
		StreamPort: srv.port,
		User:       rpTestUser,
		Timeout:    3 * time.Second,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			customDialCount.Add(1)
			var d net.Dialer
			return d.DialContext(ctx, network, addr)
		},
	}
	setRealPlayTestCred(&opts, rpTestCred)

	sess, err := OpenRealPlay(ctx, opts, 2, 0)
	if err != nil {
		t.Fatalf("OpenRealPlay: %v", err)
	}
	defer sess.Close()

	if customDialCount.Load() == 0 {
		t.Fatal("expected custom DialContext to be invoked")
	}
	if sess.SessionID() != rpTestSessionID {
		t.Fatalf("SessionID = %q, want %q", sess.SessionID(), rpTestSessionID)
	}
	if !sess.Encrypted() {
		t.Fatal("expected Encrypted() == true when Key-Exchange header is present")
	}
	if err := sess.MakeKeyFrame(); err != nil {
		t.Fatalf("MakeKeyFrame default should return nil, got %v", err)
	}

	// Verify exact JSON preview request sent to device.
	var preview map[string]any
	if err := json.Unmarshal(srv.waitPreviewReq(t), &preview); err != nil {
		t.Fatalf("unmarshal preview request: %v", err)
	}
	params := preview["params"].(map[string]any)
	prev := params["preview"].(map[string]any)
	chans := prev["channels"].([]any)
	resols := prev["resolutions"].([]any)
	if int(chans[0].(float64)) != 2 || resols[0].(string) != "HD" {
		t.Fatalf("unexpected preview params: %+v", prev)
	}

	var videos, audios []dahua.MediaFrame
	for {
		f, rerr := sess.ReadFrame(ctx)
		if errors.Is(rerr, io.EOF) {
			break
		}
		if rerr != nil {
			t.Fatalf("ReadFrame: %v", rerr)
		}
		switch f.Kind {
		case dahua.FrameVideo:
			videos = append(videos, f)
		case dahua.FrameAudio:
			audios = append(audios, f)
		}
	}

	if len(videos) != 3 {
		t.Fatalf("got %d video frames, want 3 (IDR, P, bare-IDR)", len(videos))
	}
	if videos[0].Codec != dahua.CodecH264 || !videos[0].IsKeyframe || videos[0].TimestampMs != 1000 || videos[0].Channel != 2 {
		t.Fatalf("video[0] mismatch: %+v", videos[0])
	}
	if videos[1].IsKeyframe || videos[1].TimestampMs != 1040 {
		t.Fatalf("video[1] should be P-frame @1040ms, got %+v", videos[1])
	}
	if !videos[2].IsKeyframe || videos[2].TimestampMs != 1080 {
		t.Fatalf("video[2] should be IDR @1080ms, got %+v", videos[2])
	}
	// Confirm cached SPS (type 7) and PPS (type 8) were injected into video[2]!
	var sawSPS, sawPPS, sawIDR bool
	for _, nalu := range splitAnnexBNALUs(videos[2].Payload) {
		switch nalu[0] & 0x1F {
		case 7:
			sawSPS = true
		case 8:
			sawPPS = true
		case 5:
			sawIDR = true
		}
	}
	if !sawSPS || !sawPPS || !sawIDR {
		t.Fatalf("video[2] missing injected parameter sets: sps=%v pps=%v idr=%v", sawSPS, sawPPS, sawIDR)
	}

	if len(audios) != 2 {
		t.Fatalf("got %d AAC frames, want 2 split ADTS frames", len(audios))
	}
	if audios[0].Codec != dahua.CodecAAC || audios[0].TimestampMs != 1000 || audios[0].SampleRate <= 0 {
		t.Fatalf("audio[0] mismatch: %+v", audios[0])
	}
}

func TestOpenRealPlayLegacyMD5CleartextH265G711AndDirectAudio(t *testing.T) {
	h265Key := mustDecodeB64(t, rpTestH265KeyB64)
	h265P := mustDecodeB64(t, rpTestH265PB64)

	// Extract just the HEVC IDR NALU (type 19/20) to verify VPS/SPS/PPS injection.
	var bareHEVCIDR []byte
	for _, nalu := range splitAnnexBNALUs(h265Key) {
		if len(nalu) >= 2 {
			nt := (nalu[0] >> 1) & 0x3F
			if nt == 19 || nt == 20 {
				bareHEVCIDR = append([]byte{0x00, 0x00, 0x00, 0x01}, nalu...)
				break
			}
		}
	}
	if len(bareHEVCIDR) == 0 {
		t.Fatal("fixture missing H.265 IDR NALU")
	}

	const (
		pmtPID   = 0x0100
		videoPID = 0x0101
		g711aPID = 0x0102
		g711uPID = 0x0103
	)
	ts := append(buildTestPAT(pmtPID), buildTestPMT(pmtPID, videoPID, []testPMTES{
		{streamType: 0x24, pid: videoPID},
		{streamType: 0x90, pid: g711aPID},
		{streamType: 0x06, pid: g711uPID, desc: []byte{0x05, 0x04, 'P', 'C', 'M', 'U'}},
	})...)
	// Prepend junk bytes before PAT to exercise TS resync!
	junkPrefixed := append([]byte{0xDE, 0xAD, 0xBE, 0xEF, 0x01, 0x02}, ts...)
	junkPrefixed = append(junkPrefixed, packetizeTestPES(videoPID, encodeTestPES(0xE0, 180000, false, h265Key))...)
	junkPrefixed = append(junkPrefixed, packetizeTestPES(g711aPID, encodeTestPES(0xBD, 180000, true, bytes.Repeat([]byte{0xD5}, 160)))...)
	junkPrefixed = append(junkPrefixed, packetizeTestPES(g711uPID, encodeTestPES(0xBD, 181800, true, bytes.Repeat([]byte{0xFF}, 160)))...)
	junkPrefixed = append(junkPrefixed, packetizeTestPES(videoPID, encodeTestPES(0xE0, 183600, false, h265P))...)
	junkPrefixed = append(junkPrefixed, packetizeTestPES(videoPID, encodeTestPES(0xE0, 187200, false, bareHEVCIDR))...)

	directPCMA := bytes.Repeat([]byte{0x55}, 320)
	directPCMU := bytes.Repeat([]byte{0xAA}, 320)

	srv := startMock8800Server(t, mock8800Config{
		encryptType:       "", // legacy MD5 Digest
		expectedAuthMode:  "md5",
		closeOn401:        true,
		keyExchangeNonce:  rpTestKeyNonce,
		rawBoundaryPrefix: true, // test --device-stream-boundary-- without extra "--"
		parts: []mockPartSpec{
			{contentType: "video/mp2t", body: junkPrefixed},
			{
				contentType:  "audio/pcma",
				body:         directPCMA,
				encrypt:      true, // encrypted direct audio/pcma!
				extraHeaders: map[string]string{"X-Timestamp": "2100"},
			},
			{
				contentType:  "audio/pcmu",
				body:         directPCMU,
				extraHeaders: map[string]string{"X-Timestamp": "2140"},
			},
			{
				contentType: "audio/G711",
				body:        directPCMA,
			},
		},
	})
	defer srv.closeFn()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	opts := RealPlayOptions{
		Host:       srv.host,
		StreamPort: srv.port,
		User:       rpTestUser,
		Timeout:    3 * time.Second,
	}
	setRealPlayTestCred(&opts, rpTestCred)

	// stream=1 -> VGA sub-stream
	sess, err := OpenRealPlay(ctx, opts, 0, 1)
	if err != nil {
		t.Fatalf("OpenRealPlay: %v", err)
	}
	defer sess.Close()

	// Verify VGA resolution requested for stream=1.
	if !strings.Contains(string(srv.waitPreviewReq(t)), `"VGA"`) {
		t.Fatalf("expected VGA in preview request, got %s", string(srv.waitPreviewReq(t)))
	}

	var videos, audios []dahua.MediaFrame
	for {
		f, rerr := sess.ReadFrame(ctx)
		if errors.Is(rerr, io.EOF) {
			break
		}
		if rerr != nil {
			t.Fatalf("ReadFrame: %v", rerr)
		}
		if f.Kind == dahua.FrameVideo {
			videos = append(videos, f)
		} else if f.Kind == dahua.FrameAudio {
			audios = append(audios, f)
		}
	}

	if len(videos) != 3 {
		t.Fatalf("got %d H.265 video frames, want 3", len(videos))
	}
	if videos[0].Codec != dahua.CodecH265 || !videos[0].IsKeyframe || videos[0].TimestampMs != 2000 {
		t.Fatalf("video[0] mismatch: %+v", videos[0])
	}
	if videos[1].IsKeyframe || videos[1].TimestampMs != 2040 {
		t.Fatalf("video[1] should be P-frame @2040ms, got %+v", videos[1])
	}
	if !videos[2].IsKeyframe || videos[2].TimestampMs != 2080 {
		t.Fatalf("video[2] should be HEVC IDR @2080ms, got %+v", videos[2])
	}
	var sawVPS, sawSPS, sawPPS bool
	for _, nalu := range splitAnnexBNALUs(videos[2].Payload) {
		switch (nalu[0] >> 1) & 0x3F {
		case 32:
			sawVPS = true
		case 33:
			sawSPS = true
		case 34:
			sawPPS = true
		}
	}
	if !sawVPS || !sawSPS || !sawPPS {
		t.Fatalf("video[2] missing injected HEVC param sets: vps=%v sps=%v pps=%v", sawVPS, sawSPS, sawPPS)
	}

	// Expected 5 audio frames: TS G711A, TS G711U, encrypted direct PCMA, cleartext direct PCMU, direct G711.
	if len(audios) != 5 {
		t.Fatalf("got %d audio frames, want 5", len(audios))
	}
	if audios[0].Codec != dahua.CodecG711A || audios[1].Codec != dahua.CodecG711U {
		t.Fatalf("TS audio codecs = (%v, %v), want (G.711A, G.711U)", audios[0].Codec, audios[1].Codec)
	}
	if audios[2].Codec != dahua.CodecG711A || !bytes.Equal(audios[2].Payload, directPCMA) || audios[2].TimestampMs != 2100 {
		t.Fatalf("direct encrypted PCMA mismatch: codec=%v len=%d ts=%d", audios[2].Codec, len(audios[2].Payload), audios[2].TimestampMs)
	}
	if audios[3].Codec != dahua.CodecG711U || !bytes.Equal(audios[3].Payload, directPCMU) || audios[3].TimestampMs != 2140 {
		t.Fatalf("direct PCMU mismatch: codec=%v len=%d ts=%d", audios[3].Codec, len(audios[3].Payload), audios[3].TimestampMs)
	}
	if audios[4].Codec != dahua.CodecG711A || !bytes.Equal(audios[4].Payload, directPCMA) {
		t.Fatalf("direct G711 mismatch: codec=%v len=%d", audios[4].Codec, len(audios[4].Payload))
	}
}

func TestMPEGTS33BitPTSRolloverMonotonic(t *testing.T) {
	h264Key := mustDecodeB64(t, rpTestH264KeyB64)
	h264P := mustDecodeB64(t, rpTestH264PB64)

	const (
		pmtPID   = 0x1000
		videoPID = 0x0100
		ptsWrap  = uint64(1) << 33
	)
	ts := append(buildTestPAT(pmtPID), buildTestPMT(pmtPID, videoPID, []testPMTES{
		{streamType: 0x1B, pid: videoPID},
	})...)

	// PTS just before 33-bit rollover, across rollover, and continuing forward.
	pts1 := ptsWrap - 9000 // -100ms before wrap
	pts2 := uint64(9000)   // +100ms after wrap -> +200ms delta
	pts3 := uint64(12600)  // +40ms after pts2

	ts = append(ts, packetizeTestPES(videoPID, encodeTestPES(0xE0, pts1, false, h264Key))...)
	ts = append(ts, packetizeTestPES(videoPID, encodeTestPES(0xE0, pts2, false, h264P))...)
	ts = append(ts, packetizeTestPES(videoPID, encodeTestPES(0xE0, pts3, false, h264P))...)

	d := newMPEGTSDemuxer(0)
	frames := d.Push(ts)
	frames = append(frames, d.Flush()...)

	if len(frames) != 3 {
		t.Fatalf("got %d frames, want 3", len(frames))
	}
	delta12 := frames[1].TimestampMs - frames[0].TimestampMs
	delta23 := frames[2].TimestampMs - frames[1].TimestampMs
	if delta12 != 200 {
		t.Fatalf("PTS rollover delta12 = %dms, want 200ms (t0=%d, t1=%d)", delta12, frames[0].TimestampMs, frames[1].TimestampMs)
	}
	if delta23 != 40 {
		t.Fatalf("post-rollover delta23 = %dms, want 40ms (t1=%d, t2=%d)", delta23, frames[1].TimestampMs, frames[2].TimestampMs)
	}
}

func TestOpenRealPlayDigestFallbackAndLockoutProtection(t *testing.T) {
	h264Key := mustDecodeB64(t, rpTestH264KeyB64)
	ts := append(buildTestPAT(0x1000), buildTestPMT(0x1000, 0x0100, []testPMTES{{streamType: 0x1B, pid: 0x0100}})...)
	ts = append(ts, packetizeTestPES(0x0100, encodeTestPES(0xE0, 9000, true, h264Key))...)

	// 1. Server advertises encrypt_type="3" but actually validates MD5 -> 1-shot fallback succeeds.
	srvFallback := startMock8800Server(t, mock8800Config{
		encryptType:      "3",
		expectedAuthMode: "md5",
		keyExchangeNonce: rpTestKeyNonce,
		useHexPrefixAES:  true, // also exercises hex-prefix AES fallback latch!
		parts: []mockPartSpec{
			{contentType: "video/mp2t", body: ts, encrypt: true},
		},
	})
	defer srvFallback.closeFn()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	opts := RealPlayOptions{
		Host:       srvFallback.host,
		StreamPort: srvFallback.port,
		User:       rpTestUser,
		Timeout:    3 * time.Second,
	}
	setRealPlayTestCred(&opts, rpTestCred)

	sess, err := OpenRealPlay(ctx, opts, 0, 0)
	if err != nil {
		t.Fatalf("OpenRealPlay fallback failed: %v", err)
	}
	f, err := sess.ReadFrame(ctx)
	_ = sess.Close()
	if err != nil || f.Kind != dahua.FrameVideo || !f.IsKeyframe {
		t.Fatalf("fallback ReadFrame = (%+v, %v), want H.264 keyframe", f, err)
	}
	if srvFallback.authTries.Load() != 2 {
		t.Fatalf("expected exactly 2 auth attempts (sha256 -> md5), got %d", srvFallback.authTries.Load())
	}

	// 2. Server signals account lockout (-40404) -> abort immediately with ErrAccountLocked, NO retry!
	srvLocked := startMock8800Server(t, mock8800Config{
		encryptType:      "3",
		expectedAuthMode: "sha256",
		lockoutOn401:     true,
	})
	defer srvLocked.closeFn()

	lockOpts := RealPlayOptions{
		Host:       srvLocked.host,
		StreamPort: srvLocked.port,
		User:       rpTestUser,
		Timeout:    3 * time.Second,
	}
	setRealPlayTestCred(&lockOpts, rpTestWrongCred)

	_, err = OpenRealPlay(ctx, lockOpts, 0, 0)
	if !errors.Is(err, ErrAccountLocked) {
		t.Fatalf("expected ErrAccountLocked, got %v", err)
	}
	if srvLocked.authTries.Load() != 1 {
		t.Fatalf("expected 1 auth attempt before stopping on lockout, got %d", srvLocked.authTries.Load())
	}
}

func TestOpenRealPlayJSONErrorCodeReturnsTypedError(t *testing.T) {
	cases := []struct {
		name    string
		body    string
		wantErr error
	}{
		{"session_expired", `{"type":"response","seq":1,"error_code":-40401}`, ErrSessionExpired},
		{"authority_denied", `{"type":"response","seq":1,"params":{"error_code":-40402}}`, ErrAuthorityDenied},
		{"account_locked", `{"type":"response","seq":1,"params":{"error_code":-40404}}`, ErrAccountLocked},
		{"invalid_param", `{"type":"response","seq":1,"error_code":-40101}`, ErrInvalidParam},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := startMock8800Server(t, mock8800Config{
				expectedAuthMode: "none",
				parts: []mockPartSpec{
					{contentType: "application/json", body: []byte(tc.body)},
				},
			})
			defer srv.closeFn()

			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()

			sess, err := OpenRealPlay(ctx, RealPlayOptions{
				Host:       srv.host,
				StreamPort: srv.port,
				User:       rpTestUser,
				Timeout:    2 * time.Second,
			}, 0, 0)
			if err != nil {
				t.Fatalf("OpenRealPlay: %v", err)
			}
			defer sess.Close()

			_, rerr := sess.ReadFrame(ctx)
			if !errors.Is(rerr, tc.wantErr) {
				t.Fatalf("ReadFrame err = %v, want %v", rerr, tc.wantErr)
			}
		})
	}
}

func TestOpenRealPlayCloseAndContextCancelUnblockReadFrame(t *testing.T) {
	srv := startMock8800Server(t, mock8800Config{
		expectedAuthMode: "none",
		holdOpen:         true,
	})
	defer srv.closeFn()

	// 1. Context cancellation unblocks ReadFrame cleanly.
	opts := RealPlayOptions{
		Host:       srv.host,
		StreamPort: srv.port,
		User:       rpTestUser,
		Timeout:    2 * time.Second,
	}
	sess1, err := OpenRealPlay(context.Background(), opts, 0, 0)
	if err != nil {
		t.Fatalf("OpenRealPlay 1: %v", err)
	}
	defer sess1.Close()

	rCtx, rCancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
	defer rCancel()
	_, err = sess1.ReadFrame(rCtx)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded, got %v", err)
	}

	// 2. Concurrent Close() unblocks ReadFrame with io.EOF and is idempotent.
	sess2, err := OpenRealPlay(context.Background(), opts, 0, 0)
	if err != nil {
		t.Fatalf("OpenRealPlay 2: %v", err)
	}
	done := make(chan error, 1)
	go func() {
		_, rerr := sess2.ReadFrame(context.Background())
		done <- rerr
	}()
	time.Sleep(60 * time.Millisecond)
	if err := sess2.Close(); err != nil {
		t.Fatalf("Close 1: %v", err)
	}
	if err := sess2.Close(); err != nil {
		t.Fatalf("Close 2 (idempotent): %v", err)
	}
	select {
	case rerr := <-done:
		if !errors.Is(rerr, io.EOF) {
			t.Fatalf("expected io.EOF after Close, got %v", rerr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ReadFrame did not unblock after Close()")
	}
	if !errors.Is(sess2.MakeKeyFrame(), ErrSessionClosed) {
		t.Fatal("expected ErrSessionClosed from MakeKeyFrame after Close")
	}
}

func TestSetSynchronizationPointONVIF(t *testing.T) {
	var syncCalls atomic.Int32
	var lastProfileToken atomic.Value

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bodyBytes, _ := io.ReadAll(r.Body)
		body := string(bodyBytes)
		w.Header().Set("Content-Type", "application/soap+xml; charset=utf-8")
		switch {
		case strings.Contains(body, "GetSystemDateAndTime"):
			_, _ = w.Write([]byte(`<s:Envelope><s:Body><tds:GetSystemDateAndTimeResponse><tds:SystemDateAndTime><tt:UTCDateTime><tt:Time><tt:Hour>12</tt:Hour><tt:Minute>0</tt:Minute><tt:Second>0</tt:Second></tt:Time><tt:Date><tt:Year>2026</tt:Year><tt:Month>12</tt:Month><tt:Day>7</tt:Day></tt:Date></tt:UTCDateTime></tds:SystemDateAndTime></tds:GetSystemDateAndTimeResponse></s:Body></s:Envelope>`))
		case strings.Contains(body, "GetServices"):
			_, _ = w.Write([]byte(`<s:Envelope><s:Body><tds:GetServicesResponse><tds:Service><tds:Namespace>http://www.onvif.org/ver10/media/wsdl</tds:Namespace><tds:XAddr>http://127.0.0.1/onvif/media_service</tds:XAddr></tds:Service></tds:GetServicesResponse></s:Body></s:Envelope>`))
		case strings.Contains(body, "GetProfiles"):
			_, _ = w.Write([]byte(`<s:Envelope><s:Body><trt:GetProfilesResponse><trt:Profiles token="profile_1"><tt:Name>mainStream</tt:Name></trt:Profiles><trt:Profiles token="profile_2"><tt:Name>minorStream</tt:Name></trt:Profiles></trt:GetProfilesResponse></s:Body></s:Envelope>`))
		case strings.Contains(body, "SetSynchronizationPoint"):
			syncCalls.Add(1)
			lastProfileToken.Store(extractXMLTag(bodyBytes, "ProfileToken"))
			_, _ = w.Write([]byte(`<s:Envelope><s:Body><trt:SetSynchronizationPointResponse/></s:Body></s:Envelope>`))
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer srv.Close()

	host, port := parseServerHostPort(t, srv)
	opts := RealPlayOptions{
		Host:    host,
		Port:    port,
		User:    rpTestUser,
		Timeout: 2 * time.Second,
	}
	setRealPlayTestCred(&opts, rpTestCred)

	if err := SetSynchronizationPointONVIF(context.Background(), opts, 0, 1); err != nil {
		t.Fatalf("SetSynchronizationPointONVIF: %v", err)
	}
	if syncCalls.Load() != 1 {
		t.Fatalf("syncCalls = %d, want 1", syncCalls.Load())
	}
	if got := lastProfileToken.Load(); got != "profile_2" {
		t.Fatalf("ProfileToken = %v, want profile_2", got)
	}

	// Verify SOAP ActionNotSupported maps cleanly to ErrUnsupported.
	unsupSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bodyBytes, _ := io.ReadAll(r.Body)
		body := string(bodyBytes)
		w.Header().Set("Content-Type", "application/soap+xml; charset=utf-8")
		switch {
		case strings.Contains(body, "GetSystemDateAndTime"):
			_, _ = w.Write([]byte(`<s:Envelope><s:Body><tds:GetSystemDateAndTimeResponse/></s:Body></s:Envelope>`))
		case strings.Contains(body, "GetServices"):
			_, _ = w.Write([]byte(`<s:Envelope><s:Body><tds:GetServicesResponse><tds:Service><tds:Namespace>http://www.onvif.org/ver10/media/wsdl</tds:Namespace><tds:XAddr>http://127.0.0.1/onvif/media_service</tds:XAddr></tds:Service></tds:GetServicesResponse></s:Body></s:Envelope>`))
		case strings.Contains(body, "GetProfiles"):
			_, _ = w.Write([]byte(`<s:Envelope><s:Body><trt:GetProfilesResponse><trt:Profiles token="profile_1"><tt:Name>mainStream</tt:Name></trt:Profiles></trt:GetProfilesResponse></s:Body></s:Envelope>`))
		default:
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`<s:Envelope><s:Body><s:Fault><s:Code><s:Subcode><s:Value>ter:ActionNotSupported</s:Value></s:Subcode></s:Code></s:Fault></s:Body></s:Envelope>`))
		}
	}))
	defer unsupSrv.Close()

	uHost, uPort := parseServerHostPort(t, unsupSrv)
	uOpts := RealPlayOptions{Host: uHost, Port: uPort, User: rpTestUser, Timeout: 2 * time.Second}
	setRealPlayTestCred(&uOpts, rpTestCred)
	if err := SetSynchronizationPointONVIF(context.Background(), uOpts, 0, 0); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported on ActionNotSupported, got %v", err)
	}
}

func TestOpenRealPlayUnpaddedAlignedTSOmittedLengthAndRawDigestFallback(t *testing.T) {
	h264Key := mustDecodeB64(t, rpTestH264KeyB64)
	// Build an exact 4-packet (752-byte = lcm(16, 188)) TS blob: PAT + PMT + 2-packet large H.264 IDR.
	largeKey := append(append([]byte(nil), h264Key...), bytes.Repeat([]byte{0x77}, 120)...)
	ts4 := append(buildTestPAT(0x1000), buildTestPMT(0x1000, 0x0100, []testPMTES{{streamType: 0x1B, pid: 0x0100}})...)
	ts4 = append(ts4, packetizeTestPES(0x0100, encodeTestPES(0xE0, 45000, true, largeKey))...)
	if len(ts4) != 752 {
		t.Fatalf("expected 752B (4 TS packets), got %d", len(ts4))
	}

	srv := startMock8800Server(t, mock8800Config{
		encryptType:      "",
		expectedAuthMode: "raw", // forces MD5 -> SHA256 -> raw Digest fallback
		keyExchangeNonce: rpTestKeyNonce,
		parts: []mockPartSpec{
			{
				contentType: "video/mp2t",
				body:        ts4,
				encrypt:     true,
				encryptRaw:  true, // 16-byte aligned without PKCS#7 trailer
			},
			{
				contentType: "audio/pcma",
				body:        bytes.Repeat([]byte{0xCC}, 160),
				omitLength:  true, // boundary-delimited part without Content-Length
			},
		},
	})
	defer srv.closeFn()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	opts := RealPlayOptions{
		Host:       srv.host,
		StreamPort: srv.port,
		User:       rpTestUser,
		Timeout:    3 * time.Second,
	}
	setRealPlayTestCred(&opts, rpTestCred)

	sess, err := OpenRealPlay(ctx, opts, 0, 0)
	if err != nil {
		t.Fatalf("OpenRealPlay raw fallback: %v", err)
	}
	defer sess.Close()

	f1, err := sess.ReadFrame(ctx)
	if err != nil || f1.Kind != dahua.FrameVideo || !f1.IsKeyframe || f1.TimestampMs != 500 {
		t.Fatalf("frame 1 = (%+v, %v), want H.264 IDR @500ms", f1, err)
	}
	f2, err := sess.ReadFrame(ctx)
	if err != nil || f2.Kind != dahua.FrameAudio || f2.Codec != dahua.CodecG711A || len(f2.Payload) != 160 {
		t.Fatalf("frame 2 = (%+v, %v), want 160B G.711A audio", f2, err)
	}
}
