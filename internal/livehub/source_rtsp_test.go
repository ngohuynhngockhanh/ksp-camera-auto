package livehub

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/fmp4"
)

const (
	rtspTestH264KeyB64 = "AAAAAWdkAAyssgKDPz4CIAAAAwAgAAAGQeKFSQAAAAFo68PLIsAAAAABZYiEC//+21vzLKpSiq0ORvowkv1w6svdwqUDRlDO08l6mYAASTNgV/CNInRpWAJoAAA7gvIEVwWUggOz"
	rtspTestH264PB64   = "AAAAAUGaOxCv/jhAAD0g"
	rtspTestH265KeyB64 = "AAAAAUABDAH//wFgAAADAJAAAAMAAAMAPJKAkAAAAAFCAQEBYAAAAwCQAAADAAADADygCggLn3lkqSTK8BaAgAAAAwCAAAAMhAAAAAFEAcFytGJAAAAAASgBrx1lqiD3z4D/8cwfyYR9+La6+s1htePBAi3gqBeWA0xOGp7QkwAAAwAkwAAUwAAAAwAAAwAKCA=="
	rtspTestH265PB64   = "AAAAAQIB0Al+EMY62nD5iTrzkhnLlK0ugA=="
	rtspTestADTS0B64   = "//FgQAOf/N4CAExhdmM2MC4zMS4xMDIAAjBADg=="
	rtspTestADTS1B64   = "//FgQAF//AEYIAc="
)

// --- RTP packet builder helpers for tests ---

func buildTestRTP(pt uint8, marker bool, seq uint16, ts uint32, payload []byte) []byte {
	pkt := make([]byte, 12+len(payload))
	pkt[0] = 0x80 // V=2
	pkt[1] = pt & 0x7F
	if marker {
		pkt[1] |= 0x80
	}
	binary.BigEndian.PutUint16(pkt[2:4], seq)
	binary.BigEndian.PutUint32(pkt[4:8], ts)
	binary.BigEndian.PutUint32(pkt[8:12], 0x11223344)
	copy(pkt[12:], payload)
	return pkt
}

func wrapInterleaved(ch byte, payload []byte) []byte {
	out := make([]byte, 4+len(payload))
	out[0] = '$'
	out[1] = ch
	binary.BigEndian.PutUint16(out[2:4], uint16(len(payload)))
	copy(out[4:], payload)
	return out
}

func makeH264STAPA(nalus ...[]byte) []byte {
	out := []byte{24} // STAP-A
	for _, n := range nalus {
		var sz [2]byte
		binary.BigEndian.PutUint16(sz[:], uint16(len(n)))
		out = append(out, sz[:]...)
		out = append(out, n...)
	}
	return out
}

func makeH264FUAFragments(nalu []byte, chunkSize int) [][]byte {
	hdr := nalu[0]
	nri := hdr & 0xE0
	nt := hdr & 0x1F
	body := nalu[1:]
	var frags [][]byte
	for off := 0; off < len(body); off += chunkSize {
		end := off + chunkSize
		if end > len(body) {
			end = len(body)
		}
		fuHdr := nt
		if off == 0 {
			fuHdr |= 0x80 // Start
		}
		if end == len(body) {
			fuHdr |= 0x40 // End
		}
		frag := make([]byte, 2+(end-off))
		frag[0] = nri | 28 // FU-A
		frag[1] = fuHdr
		copy(frag[2:], body[off:end])
		frags = append(frags, frag)
	}
	return frags
}

func makeH265AP(nalus ...[]byte) []byte {
	out := []byte{48 << 1, 0x01} // AP PayloadHdr (type=48, TID=1)
	for _, n := range nalus {
		var sz [2]byte
		binary.BigEndian.PutUint16(sz[:], uint16(len(n)))
		out = append(out, sz[:]...)
		out = append(out, n...)
	}
	return out
}

func makeH265FUFragments(nalu []byte, chunkSize int) [][]byte {
	origType := (nalu[0] >> 1) & 0x3F
	hdr0 := (nalu[0] & 0x81) | (49 << 1)
	hdr1 := nalu[1]
	body := nalu[2:]
	var frags [][]byte
	for off := 0; off < len(body); off += chunkSize {
		end := off + chunkSize
		if end > len(body) {
			end = len(body)
		}
		fuHdr := origType
		if off == 0 {
			fuHdr |= 0x80 // Start
		}
		if end == len(body) {
			fuHdr |= 0x40 // End
		}
		frag := make([]byte, 3+(end-off))
		frag[0] = hdr0
		frag[1] = hdr1
		frag[2] = fuHdr
		copy(frag[3:], body[off:end])
		frags = append(frags, frag)
	}
	return frags
}

func makeAACHBRPayload(aus ...[]byte) []byte {
	hdrBits := len(aus) * 16 // 13-bit size + 3-bit index/index-delta
	out := make([]byte, 2+len(aus)*2)
	binary.BigEndian.PutUint16(out[0:2], uint16(hdrBits))
	for i, au := range aus {
		val := uint16(len(au) << 3) // 13-bit size, 3-bit index=0
		binary.BigEndian.PutUint16(out[2+i*2:4+i*2], val)
	}
	for _, au := range aus {
		out = append(out, au...)
	}
	return out
}

// --- Mock TCP-Interleaved RTSP Server ---

type mockRTSPConfig struct {
	authMode         string // "", "digest", "digest_qop", "basic"
	username         string
	password         string
	realm            string
	nonce            string
	opaque           string
	contentBase      string
	contentLocation  string
	sdp              string
	sessionID        string
	sessionTimeout   int
	videoChPair      string // echoed interleaved=A-B (e.g. "4-5")
	audioChPair      string // echoed interleaved=C-D (e.g. "6-7")
	rejectAudioSetup bool
	onPlay           func(conn net.Conn, writeMu *sync.Mutex)
}

type mockRTSPServer struct {
	ln       net.Listener
	cfg      mockRTSPConfig
	wg       sync.WaitGroup
	mu       sync.Mutex
	methods  []string
	uris     []string
	keepaliv atomic.Int32
	teardown atomic.Int32
}

func startMockRTSPServer(t *testing.T, cfg mockRTSPConfig) *mockRTSPServer {
	t.Helper()
	if cfg.sessionID == "" {
		cfg.sessionID = "MOCKSESS42"
	}
	if cfg.realm == "" {
		cfg.realm = "CamRealm"
	}
	if cfg.nonce == "" {
		cfg.nonce = "deadbeefcafebabe"
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen mock rtsp: %v", err)
	}
	s := &mockRTSPServer{ln: ln, cfg: cfg}
	s.wg.Add(1)
	go s.acceptLoop()
	t.Cleanup(func() {
		_ = ln.Close()
		s.wg.Wait()
	})
	return s
}

func (s *mockRTSPServer) addr() string { return s.ln.Addr().String() }

func (s *mockRTSPServer) acceptLoop() {
	defer s.wg.Done()
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		s.wg.Add(1)
		go func(c net.Conn) {
			defer s.wg.Done()
			defer c.Close()
			s.serveConn(c)
		}(conn)
	}
}

func (s *mockRTSPServer) checkAuth(method, uri, authHdr string) bool {
	if s.cfg.authMode == "" {
		return true
	}
	if authHdr == "" {
		return false
	}
	switch s.cfg.authMode {
	case "basic":
		want := "Basic " + base64.StdEncoding.EncodeToString([]byte(s.cfg.username+":"+s.cfg.password))
		return authHdr == want

	case "digest", "digest_qop":
		if !strings.HasPrefix(authHdr, "Digest ") {
			return false
		}
		p := parseDigestChallengeParams(authHdr[len("Digest "):])
		if p["username"] != s.cfg.username || p["realm"] != s.cfg.realm || p["nonce"] != s.cfg.nonce || p["uri"] != uri {
			return false
		}
		if s.cfg.opaque != "" && p["opaque"] != s.cfg.opaque {
			return false
		}
		ha1 := rtspMD5Hex(s.cfg.username + ":" + s.cfg.realm + ":" + s.cfg.password)
		ha2 := rtspMD5Hex(method + ":" + uri)
		var want string
		if s.cfg.authMode == "digest_qop" {
			if p["qop"] != "auth" || p["nc"] == "" || p["cnonce"] == "" {
				return false
			}
			want = rtspMD5Hex(ha1 + ":" + s.cfg.nonce + ":" + p["nc"] + ":" + p["cnonce"] + ":auth:" + ha2)
		} else {
			want = rtspMD5Hex(ha1 + ":" + s.cfg.nonce + ":" + ha2)
		}
		return p["response"] == want
	}
	return false
}

func (s *mockRTSPServer) wwwAuthHeader() string {
	switch s.cfg.authMode {
	case "basic":
		return fmt.Sprintf(`WWW-Authenticate: Basic realm="%s"`, s.cfg.realm)
	case "digest_qop":
		h := fmt.Sprintf(`WWW-Authenticate: Digest realm="%s", nonce="%s", qop="auth"`, s.cfg.realm, s.cfg.nonce)
		if s.cfg.opaque != "" {
			h += fmt.Sprintf(`, opaque="%s"`, s.cfg.opaque)
		}
		return h + "\r\n" + fmt.Sprintf(`WWW-Authenticate: Basic realm="%s"`, s.cfg.realm)
	case "digest":
		return fmt.Sprintf(`WWW-Authenticate: Digest realm="%s", nonce="%s"`, s.cfg.realm, s.cfg.nonce)
	default:
		return ""
	}
}

func (s *mockRTSPServer) serveConn(conn net.Conn) {
	br := bufio.NewReader(conn)
	var writeMu sync.Mutex
	var playWG sync.WaitGroup
	defer playWG.Wait()

	setupCount := 0
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, " ", 3)
		if len(parts) < 2 {
			return
		}
		method, uri := parts[0], parts[1]
		headers := make(map[string]string)
		for {
			hl, herr := br.ReadString('\n')
			if herr != nil {
				return
			}
			hl = strings.TrimRight(hl, "\r\n")
			if hl == "" {
				break
			}
			if idx := strings.IndexByte(hl, ':'); idx > 0 {
				headers[strings.ToLower(strings.TrimSpace(hl[:idx]))] = strings.TrimSpace(hl[idx+1:])
			}
		}

		s.mu.Lock()
		s.methods = append(s.methods, method)
		s.uris = append(s.uris, uri)
		s.mu.Unlock()

		cseq := headers["cseq"]
		if !s.checkAuth(method, uri, headers["authorization"]) {
			resp := fmt.Sprintf("RTSP/1.0 401 Unauthorized\r\nCSeq: %s\r\n%s\r\n\r\n", cseq, s.wwwAuthHeader())
			writeMu.Lock()
			_, _ = io.WriteString(conn, resp)
			writeMu.Unlock()
			continue
		}

		switch method {
		case "DESCRIBE":
			var b strings.Builder
			fmt.Fprintf(&b, "RTSP/1.0 200 OK\r\nCSeq: %s\r\nContent-Type: application/sdp\r\n", cseq)
			if s.cfg.contentBase != "" {
				fmt.Fprintf(&b, "Content-Base: %s\r\n", s.cfg.contentBase)
			}
			if s.cfg.contentLocation != "" {
				fmt.Fprintf(&b, "Content-Location: %s\r\n", s.cfg.contentLocation)
			}
			fmt.Fprintf(&b, "Content-Length: %d\r\n\r\n%s", len(s.cfg.sdp), s.cfg.sdp)
			writeMu.Lock()
			_, _ = io.WriteString(conn, b.String())
			writeMu.Unlock()

		case "SETUP":
			setupCount++
			if setupCount == 2 && s.cfg.rejectAudioSetup {
				resp := fmt.Sprintf("RTSP/1.0 461 Unsupported Transport\r\nCSeq: %s\r\n\r\n", cseq)
				writeMu.Lock()
				_, _ = io.WriteString(conn, resp)
				writeMu.Unlock()
				continue
			}
			chPair := "0-1"
			if setupCount == 1 && s.cfg.videoChPair != "" {
				chPair = s.cfg.videoChPair
			} else if setupCount == 2 {
				chPair = "2-3"
				if s.cfg.audioChPair != "" {
					chPair = s.cfg.audioChPair
				}
			}
			sessHdr := s.cfg.sessionID
			if s.cfg.sessionTimeout > 0 {
				sessHdr = fmt.Sprintf("%s;timeout=%d", s.cfg.sessionID, s.cfg.sessionTimeout)
			}
			resp := fmt.Sprintf("RTSP/1.0 200 OK\r\nCSeq: %s\r\nSession: %s\r\nTransport: RTP/AVP/TCP;unicast;interleaved=%s\r\n\r\n",
				cseq, sessHdr, chPair)
			writeMu.Lock()
			_, _ = io.WriteString(conn, resp)
			writeMu.Unlock()

		case "PLAY":
			resp := fmt.Sprintf("RTSP/1.0 200 OK\r\nCSeq: %s\r\nSession: %s\r\nRange: npt=0.000-\r\n\r\n", cseq, s.cfg.sessionID)
			writeMu.Lock()
			_, _ = io.WriteString(conn, resp)
			writeMu.Unlock()
			if s.cfg.onPlay != nil {
				playWG.Add(1)
				go func() {
					defer playWG.Done()
					s.cfg.onPlay(conn, &writeMu)
				}()
			}

		case "OPTIONS", "GET_PARAMETER":
			if headers["session"] == s.cfg.sessionID {
				s.keepaliv.Add(1)
			}
			body := "Public: DESCRIBE, SETUP, PLAY, TEARDOWN, OPTIONS\r\n"
			resp := fmt.Sprintf("RTSP/1.0 200 OK\r\nCSeq: %s\r\nSession: %s\r\nContent-Length: %d\r\n\r\n%s",
				cseq, s.cfg.sessionID, len(body), body)
			writeMu.Lock()
			_, _ = io.WriteString(conn, resp)
			writeMu.Unlock()

		case "TEARDOWN":
			if headers["session"] == s.cfg.sessionID {
				s.teardown.Add(1)
			}
			resp := fmt.Sprintf("RTSP/1.0 200 OK\r\nCSeq: %s\r\nSession: %s\r\n\r\n", cseq, s.cfg.sessionID)
			writeMu.Lock()
			_, _ = io.WriteString(conn, resp)
			writeMu.Unlock()
			return
		}
	}
}

// --- Depacketizer Unit Tests ---

func TestRTPHeaderParsingAndRollover(t *testing.T) {
	// Packet with 1 CSRC (4B), header extension (4B + 4B payload), and 3B padding.
	raw := []byte{
		0x80 | 0x20 | 0x10 | 0x01, // V=2, P=1, X=1, CC=1
		0x80 | 96,                 // M=1, PT=96
		0x00, 0x07,                // Seq=7
		0xFF, 0xFF, 0xF0, 0x00, // TS=0xFFFFF000
		0x11, 0x22, 0x33, 0x44, // SSRC
		0xAA, 0xBB, 0xCC, 0xDD, // CSRC[0]
		0xBE, 0xDE, 0x00, 0x01, // Ext profile + length=1 (4 bytes)
		0xDE, 0xAD, 0xBE, 0xEF, // Ext data
		0x65, 0x88, 0x84, // Payload (3 bytes)
		0x00, 0x00, 0x03, // 3 bytes padding
	}
	pkt, ok := parseRTPPacket(raw)
	if !ok {
		t.Fatal("parseRTPPacket failed on valid RTP packet with CSRC+X+P")
	}
	if !pkt.Marker || pkt.PayloadType != 96 || pkt.Seq != 7 || pkt.Timestamp != 0xFFFFF000 {
		t.Fatalf("unexpected header fields: %+v", pkt)
	}
	if !bytes.Equal(pkt.Payload, []byte{0x65, 0x88, 0x84}) {
		t.Fatalf("unexpected payload: %x", pkt.Payload)
	}

	// Malformed/truncated packets must never panic.
	badInputs := [][]byte{
		nil,
		{0x80, 0x60},                             // < 12B
		{0x40, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0},  // V=1
		{0x8F, 96, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}, // CC=15 overflow
		{0x90, 96, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0x00, 0x10}, // X overflow
		{0xA0, 96, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0x00},             // P=0 invalid
		{0xA0, 96, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0x20},             // P > payload
	}
	for i, b := range badInputs {
		if _, ok := parseRTPPacket(b); ok {
			t.Fatalf("badInput[%d] unexpectedly parsed as valid RTP", i)
		}
	}

	// 32-bit RTP timestamp rollover across 0xFFFFFFFF -> 0x00000000 (90kHz, 40ms steps = 3600 ticks).
	u := newRTPTimestampUnwrapper(90000)
	tsList := []uint32{0xFFFFF000, 0xFFFFFE10, 0x00000C20, 0x00001A30, 0x00002840}
	wantMs := []int64{0, 40, 80, 120, 160}
	for i, ts := range tsList {
		got := u.Update(ts)
		if got != wantMs[i] {
			t.Fatalf("rollover step %d (ts=0x%08x): got %dms, want %dms", i, ts, got, wantMs[i])
		}
	}

	// SD-card file boundary RTP timestamp resets (large backward reset to 0 or huge forward jump):
	// must advance monotonically by 40ms instead of resetting to 0 or jumping hours forward.
	u2 := newRTPTimestampUnwrapper(90000)
	seamTS := []uint32{
		900000,       // 0ms (t=10s)
		903600,       // 40ms
		0,            // backward reset >3s -> synthetic +40ms (80ms)
		3600,         // normal +40ms -> 120ms
		3600 + 20*90000, // huge +20s forward jump (>10s) -> synthetic +40ms (160ms)
		3600 + 20*90000 + 3600, // normal +40ms -> 200ms
	}
	wantSeamMs := []int64{0, 40, 80, 120, 160, 200}
	for i, ts := range seamTS {
		got := u2.Update(ts)
		if got != wantSeamMs[i] {
			t.Fatalf("sd seam step %d (ts=%d): got %dms, want %dms", i, ts, got, wantSeamMs[i])
		}
	}
}

func TestDepacketizerCorruptAndTruncatedFU(t *testing.T) {
	h264Key := mustDecodeB64(t, rtspTestH264KeyB64)
	sps, pps := fmp4.ExtractH264ParamSets(h264Key)
	nalus := fmp4.SplitAnnexB(h264Key)
	idr := nalus[len(nalus)-1]

	// H.264 corrupt FU-A cases: truncated FU, S&E both set, missing start, sequence gap.
	d4 := newRTPVideoDepacketizer(dahua.CodecH264, 90000, 25, nil, sps, pps)
	d4.Feed(rtpPacket{Seq: 1, Timestamp: 1000, Payload: []byte{28}})                             // 1-byte truncated FU-A
	d4.Feed(rtpPacket{Seq: 2, Timestamp: 1000, Payload: []byte{0x7C, 0xC5, 0xAA}})               // S=1 & E=1 illegal
	d4.Feed(rtpPacket{Seq: 3, Timestamp: 1000, Payload: []byte{0x7C, 0x45, 0xBB}, Marker: true}) // End without Start
	frags := makeH264FUAFragments(idr, 12)
	if len(frags) < 3 {
		t.Fatalf("expected >=3 FU-A fragments, got %d", len(frags))
	}
	// Send frag 0 (seq 10), drop frag 1, send frag 2 (seq 12) -> must drop broken NALU cleanly.
	d4.Feed(rtpPacket{Seq: 10, Timestamp: 4600, Payload: frags[0]})
	frames := d4.Feed(rtpPacket{Seq: 12, Timestamp: 4600, Payload: frags[len(frags)-1], Marker: true})
	if len(frames) != 0 {
		t.Fatalf("expected broken FU-A with sequence gap to be dropped, got %d frames", len(frames))
	}
	// Truncated STAP-A must not panic.
	d4.Feed(rtpPacket{Seq: 13, Timestamp: 8200, Payload: []byte{24, 0x00, 0xFF, 0x65}, Marker: true})
	// Next valid single NALU must recover cleanly and prepend SDP SPS+PPS!
	good := d4.Feed(rtpPacket{Seq: 14, Timestamp: 11800, Payload: idr, Marker: true})
	if len(good) != 1 || !good[0].IsKeyframe {
		t.Fatalf("expected clean recovery after corrupt FU-A, got %d frames", len(good))
	}
	gotSPS, gotPPS := fmp4.ExtractH264ParamSets(good[0].Payload)
	if !bytes.Equal(gotSPS, sps) || !bytes.Equal(gotPPS, pps) {
		t.Fatal("recovered H.264 IDR missing prepended SDP SPS/PPS")
	}

	// H.265 corrupt FU & AP cases.
	h265Key := mustDecodeB64(t, rtspTestH265KeyB64)
	vps, sps5, pps5 := fmp4.ExtractH265ParamSets(h265Key)
	nalus5 := fmp4.SplitAnnexB(h265Key)
	irap := nalus5[len(nalus5)-1]

	d5 := newRTPVideoDepacketizer(dahua.CodecH265, 90000, 25, vps, sps5, pps5)
	d5.Feed(rtpPacket{Seq: 1, Timestamp: 1000, Payload: []byte{49 << 1, 1}})                   // 2-byte truncated FU
	d5.Feed(rtpPacket{Seq: 2, Timestamp: 1000, Payload: []byte{49 << 1, 1, 0xD4, 0x01}})       // S=1 & E=1
	d5.Feed(rtpPacket{Seq: 3, Timestamp: 1000, Payload: []byte{48 << 1, 1, 0x00, 0x99, 0x02}}) // truncated AP
	fu5 := makeH265FUFragments(irap, 16)
	d5.Feed(rtpPacket{Seq: 10, Timestamp: 4600, Payload: fu5[0]})
	if out := d5.Feed(rtpPacket{Seq: 15, Timestamp: 4600, Payload: fu5[len(fu5)-1], Marker: true}); len(out) != 0 {
		t.Fatalf("expected H.265 FU with seq gap to be dropped, got %d frames", len(out))
	}
	// Clean H.265 FU recovery.
	var seq uint16 = 20
	var out5 []dahua.MediaFrame
	for i, f := range fu5 {
		out5 = append(out5, d5.Feed(rtpPacket{Seq: seq, Timestamp: 8200, Payload: f, Marker: i == len(fu5)-1})...)
		seq++
	}
	if len(out5) != 1 || !out5[0].IsKeyframe {
		t.Fatalf("expected recovered H.265 FU IRAP keyframe, got %d", len(out5))
	}
	gv, gs, gp := fmp4.ExtractH265ParamSets(out5[0].Payload)
	if !bytes.Equal(gv, vps) || !bytes.Equal(gs, sps5) || !bytes.Equal(gp, pps5) {
		t.Fatal("recovered H.265 IRAP missing prepended SDP VPS/SPS/PPS")
	}

	// Malformed AAC-hbr packets must never panic.
	da := newRTPAudioDepacketizer(dahua.CodecAAC, 16000, 16000, 1, 13, 3, 3)
	for _, bad := range [][]byte{{}, {0x00}, {0x00, 0x00}, {0xFF, 0xFF, 0x01}, {0x00, 0x10, 0xFF, 0xF8, 0xAA}} {
		if out := da.Feed(rtpPacket{Payload: bad}); len(out) != 0 {
			t.Fatalf("expected malformed AAC-hbr %x to return 0 frames", bad)
		}
	}
}

func TestResolveRTSPControlURI(t *testing.T) {
	cases := []struct {
		base, ctrl, want string
	}{
		{"rtsp://192.168.1.10:554/cam/realmonitor?channel=1&subtype=0/", "*", "rtsp://192.168.1.10:554/cam/realmonitor?channel=1&subtype=0/"},
		{"rtsp://192.168.1.10:554/cam/realmonitor?channel=1&subtype=0/", "trackID=0", "rtsp://192.168.1.10:554/cam/realmonitor?channel=1&subtype=0/trackID=0"},
		{"rtsp://192.168.1.10:554/Streaming/Channels/101", "trackID=1", "rtsp://192.168.1.10:554/Streaming/Channels/101/trackID=1"},
		{"rtsp://192.168.1.10:554/Streaming/Channels/101/", "/track1", "rtsp://192.168.1.10:554/track1"},
		{"rtsp://192.168.1.10:554/Streaming/Channels/101/", "rtsp://192.168.1.10:554/abs/track2", "rtsp://192.168.1.10:554/abs/track2"},
		{"rtsp://192.168.1.245:10554/Streaming/tracks/501/?starttime=20261205T215000Z&endtime=20261205T215500Z", "trackID=1", "rtsp://192.168.1.245:10554/Streaming/tracks/501/trackID=1?starttime=20261205T215000Z&endtime=20261205T215500Z"},
	}
	for _, tc := range cases {
		if got := resolveRTSPControlURI(tc.base, tc.ctrl); got != tc.want {
			t.Fatalf("resolveRTSPControlURI(%q, %q) = %q, want %q", tc.base, tc.ctrl, got, tc.want)
		}
	}
}

// --- Full Mock RTSP Server Integration Tests ---

func TestRTSPSourceDigestAuthReassignedChannelsKeepaliveAndTeardown(t *testing.T) {
	h264Key := mustDecodeB64(t, rtspTestH264KeyB64)
	h264P := mustDecodeB64(t, rtspTestH264PB64)
	sps, pps := fmp4.ExtractH264ParamSets(h264Key)
	keyNALUs := fmp4.SplitAnnexB(h264Key)
	idr := keyNALUs[len(keyNALUs)-1]
	pNALUs := fmp4.SplitAnnexB(h264P)
	pSlice := pNALUs[len(pNALUs)-1]
	adts0 := mustDecodeB64(t, rtspTestADTS0B64)
	adts1 := mustDecodeB64(t, rtspTestADTS1B64)
	rawAAC0, _, _ := fmp4.StripADTS(adts0)
	rawAAC1, _, _ := fmp4.StripADTS(adts1)

	sdp := strings.Join([]string{
		"v=0",
		"o=- 1 1 IN IP4 127.0.0.1",
		"s=MockH264AAC",
		"a=control:*",
		"m=video 0 RTP/AVP 96",
		"a=rtpmap:96 H264/90000",
		fmt.Sprintf("a=fmtp:96 packetization-mode=1;sprop-parameter-sets=%s,%s",
			base64.StdEncoding.EncodeToString(sps), base64.StdEncoding.EncodeToString(pps)),
		"a=framerate:25",
		"a=control:trackID=0",
		"m=audio 0 RTP/AVP 97",
		"a=rtpmap:97 mpeg4-generic/16000/1",
		"a=fmtp:97 profile-level-id=1;mode=AAC-hbr;sizelength=13;indexlength=3;indexdeltalength=3;config=1408",
		"a=control:trackID=1",
		"",
	}, "\r\n")

	const testFixtureCred = "test-digest-fixture"
	var srv *mockRTSPServer
	srv = startMockRTSPServer(t, mockRTSPConfig{
		authMode:       "digest_qop",
		username:       "admin",
		password:       testFixtureCred,
		opaque:         "op9988",
		sessionTimeout: 30,
		videoChPair:    "4-5", // Server overrides client's 0-1 -> 4-5!
		audioChPair:    "6-7", // Server overrides client's 2-3 -> 6-7!
		sdp:            sdp,
		onPlay: func(conn net.Conn, writeMu *sync.Mutex) {
			send := func(b []byte) {
				writeMu.Lock()
				_, _ = conn.Write(b)
				writeMu.Unlock()
			}
			// Send decoy RTP on unnegotiated channel 0 + RTCP on channel 5 & 7.
			send(wrapInterleaved(0, buildTestRTP(96, true, 1, 0, pSlice)))
			send(wrapInterleaved(5, []byte{0x80, 200, 0, 1, 0, 0, 0, 0})) // Video RTCP SR
			send(wrapInterleaved(7, []byte{0x80, 200, 0, 1, 0, 0, 0, 0})) // Audio RTCP SR

			// 1. H.264 IDR fragmented via FU-A on channel 4 (starting near 32-bit rollover!).
			frags := makeH264FUAFragments(idr, 16)
			var vseq uint16 = 100
			for i, frag := range frags {
				send(wrapInterleaved(4, buildTestRTP(96, i == len(frags)-1, vseq, 0xFFFFF000, frag)))
				vseq++
			}

			// 2. Multi-AU AAC-hbr packet (2 raw AAC frames) on channel 6.
			send(wrapInterleaved(6, buildTestRTP(97, true, 1, 0xFFFFFC00, makeAACHBRPayload(rawAAC0, rawAAC1))))

			// Wait briefly so client's fast keepalive OPTIONS fires and server interleaves a 200 OK + body!
			time.Sleep(80 * time.Millisecond)

			// Also inject an unsolicited RTSP/1.0 200 OK with Content-Length directly between $ packets.
			interleavedReply := "RTSP/1.0 200 OK\r\nCSeq: 99\r\nContent-Length: 11\r\n\r\nhello-world"
			send([]byte(interleavedReply))

			// 3. H.264 P-frame packed in STAP-A across 32-bit rollover (0xFFFFF000 + 3600 = 0xFFFFFE10, +3600 = 0x00000C20).
			send(wrapInterleaved(4, buildTestRTP(96, true, vseq, 0xFFFFFE10, makeH264STAPA(pSlice))))
			vseq++
			send(wrapInterleaved(4, buildTestRTP(96, true, vseq, 0x00000C20, pSlice)))
		},
	})
	// Dynamically set Content-Base with Dahua-style query string!
	srv.cfg.contentBase = fmt.Sprintf("rtsp://%s/cam/realmonitor?channel=1&subtype=0/", srv.addr())

	baseGoroutines := runtime.NumGoroutine()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Wrong password must fail WITHOUT leaking password in error string!
	badURL := fmt.Sprintf("rtsp://admin:WrongPassXYZ@%s/cam/realmonitor?channel=1&subtype=0", srv.addr())
	_, badErr := NewRTSPSource(ctx, badURL, RTSPOptions{})
	if badErr == nil {
		t.Fatal("expected 401 auth failure with wrong password")
	}
	if strings.Contains(badErr.Error(), "WrongPassXYZ") || strings.Contains(badErr.Error(), "Authorization") {
		t.Fatalf("error leaked sensitive credentials: %v", badErr)
	}

	// Correct Digest qop=auth connection with fast keepalive interval (30ms) for testing.
	goodURL := fmt.Sprintf("rtsp://admin:%s@%s/cam/realmonitor?channel=1&subtype=0", testFixtureCred, srv.addr())
	src, err := NewRTSPSource(ctx, goodURL, RTSPOptions{
		KeepaliveInterval: 30 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewRTSPSource: %v", err)
	}

	if err := src.MakeKeyFrame(); err != nil {
		t.Fatalf("MakeKeyFrame: %v", err)
	}

	// Expect: Video IDR (0ms), AAC0 (0ms), AAC1 (64ms), Video P1 (40ms), Video P2 (80ms across rollover!).
	var videoFrames, audioFrames []dahua.MediaFrame
	for len(videoFrames) < 3 || len(audioFrames) < 2 {
		f, rerr := src.ReadFrame(ctx)
		if rerr != nil {
			t.Fatalf("ReadFrame failed after v=%d a=%d: %v", len(videoFrames), len(audioFrames), rerr)
		}
		if f.Kind == dahua.FrameVideo {
			videoFrames = append(videoFrames, f)
		} else if f.Kind == dahua.FrameAudio {
			audioFrames = append(audioFrames, f)
		}
	}

	if !videoFrames[0].IsKeyframe || videoFrames[0].Codec != dahua.CodecH264 || videoFrames[0].FPS != 25 {
		t.Fatalf("unexpected video[0]: key=%v codec=%v fps=%d", videoFrames[0].IsKeyframe, videoFrames[0].Codec, videoFrames[0].FPS)
	}
	// Verify SDP SPS/PPS were prepended before FU-A IDR.
	gotSPS, gotPPS := fmp4.ExtractH264ParamSets(videoFrames[0].Payload)
	if !bytes.Equal(gotSPS, sps) || !bytes.Equal(gotPPS, pps) {
		t.Fatal("video[0] IDR missing SDP SPS/PPS")
	}
	if videoFrames[0].TimestampMs != 0 || videoFrames[1].TimestampMs != 40 || videoFrames[2].TimestampMs != 80 {
		t.Fatalf("unexpected video timestamps across rollover: [%d, %d, %d], want [0, 40, 80]",
			videoFrames[0].TimestampMs, videoFrames[1].TimestampMs, videoFrames[2].TimestampMs)
	}

	if audioFrames[0].Codec != dahua.CodecAAC || audioFrames[0].SampleRate != 16000 || audioFrames[0].Channels != 1 {
		t.Fatalf("unexpected audio[0]: %+v", audioFrames[0])
	}
	if !bytes.Equal(audioFrames[0].Payload, rawAAC0) || !bytes.Equal(audioFrames[1].Payload, rawAAC1) {
		t.Fatal("AAC-hbr depacketized payloads do not match raw AAC frames")
	}
	if audioFrames[0].TimestampMs != 0 || audioFrames[1].TimestampMs != 64 {
		t.Fatalf("unexpected AAC timestamps: [%d, %d], want [0, 64]", audioFrames[0].TimestampMs, audioFrames[1].TimestampMs)
	}

	if srv.keepaliv.Load() == 0 {
		t.Fatal("expected at least 1 keepalive OPTIONS with Session to be received by server")
	}

	// Verify Content-Base resolution preserved query string in SETUP track URIs.
	srv.mu.Lock()
	urisCopy := append([]string(nil), srv.uris...)
	srv.mu.Unlock()
	foundVideoSetup := false
	for _, u := range urisCopy {
		if strings.HasSuffix(u, "/cam/realmonitor?channel=1&subtype=0/trackID=0") {
			foundVideoSetup = true
			break
		}
	}
	if !foundVideoSetup {
		t.Fatalf("SETUP did not resolve Content-Base + trackID=0 properly: uris=%v", urisCopy)
	}

	// Idempotent Close must send TEARDOWN and leak zero goroutines.
	if err := src.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := src.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	deadline := time.Now().Add(time.Second)
	for srv.teardown.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if srv.teardown.Load() != 1 {
		t.Fatalf("expected exactly 1 TEARDOWN with Session, got %d", srv.teardown.Load())
	}

	// Allow runtime scheduler to settle and verify no goroutine leak.
	for i := 0; i < 20; i++ {
		if runtime.NumGoroutine() <= baseGoroutines+2 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if after := runtime.NumGoroutine(); after > baseGoroutines+2 {
		t.Fatalf("possible goroutine leak: before=%d after=%d", baseGoroutines, after)
	}
}

func TestRTSPSourceBasicAuthH265AndG711AndUnsupportedAudio(t *testing.T) {
	h265Key := mustDecodeB64(t, rtspTestH265KeyB64)
	h265P := mustDecodeB64(t, rtspTestH265PB64)
	vps, sps, pps := fmp4.ExtractH265ParamSets(h265Key)
	keyNALUs := fmp4.SplitAnnexB(h265Key)
	irap := keyNALUs[len(keyNALUs)-1]
	pNALUs := fmp4.SplitAnnexB(h265P)
	pSlice := pNALUs[len(pNALUs)-1]

	// 1. Basic auth + H.265 (FU + AP + SDP VPS/SPS/PPS) + PCMA (PT 8, static without rtpmap).
	sdpPCMA := strings.Join([]string{
		"v=0",
		"s=MockH265PCMA",
		"m=video 0 RTP/AVP 96",
		"a=rtpmap:96 HEVC/90000",
		fmt.Sprintf("a=fmtp:96 sprop-vps=%s; sprop-sps=%s; sprop-pps=%s",
			base64.StdEncoding.EncodeToString(vps),
			base64.StdEncoding.EncodeToString(sps),
			base64.StdEncoding.EncodeToString(pps)),
		"a=control:video",
		"m=audio 0 RTP/AVP 8", // Static PT 8 = PCMA/8000/1 (no rtpmap needed)
		"a=control:audio",
		"",
	}, "\r\n")

	pcmaSample := []byte{0xD5, 0x55, 0xAA, 0x11, 0x22, 0x33, 0x44, 0x55}
	srv1 := startMockRTSPServer(t, mockRTSPConfig{
		authMode: "basic",
		username: "rtsp",
		password: "basic-pass",
		sdp:      sdpPCMA,
		onPlay: func(conn net.Conn, writeMu *sync.Mutex) {
			send := func(b []byte) {
				writeMu.Lock()
				_, _ = conn.Write(b)
				writeMu.Unlock()
			}
			// HEVC IRAP via FU (49)
			frags := makeH265FUFragments(irap, 20)
			var seq uint16 = 1
			for i, frag := range frags {
				send(wrapInterleaved(0, buildTestRTP(96, i == len(frags)-1, seq, 90000, frag)))
				seq++
			}
			// G.711A PCMA packet on audio channel 2
			send(wrapInterleaved(2, buildTestRTP(8, true, 1, 8000, pcmaSample)))
			// HEVC P-frame via AP (48)
			send(wrapInterleaved(0, buildTestRTP(96, true, seq, 93600, makeH265AP(pSlice))))
		},
	})
	srv1.cfg.contentLocation = fmt.Sprintf("rtsp://%s/chID=1&streamType=sub&linkType=tcp/", srv1.addr())

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	src1, err := NewRTSPSource(ctx, fmt.Sprintf("rtsp://rtsp:basic-pass@%s/chID=1&streamType=sub&linkType=tcp", srv1.addr()), RTSPOptions{})
	if err != nil {
		t.Fatalf("NewRTSPSource Basic H265+PCMA: %v", err)
	}
	defer src1.Close()

	f0, err := src1.ReadFrame(ctx)
	if err != nil || f0.Kind != dahua.FrameVideo || f0.Codec != dahua.CodecH265 || !f0.IsKeyframe {
		t.Fatalf("f0 = %+v err=%v", f0, err)
	}
	gv, gs, gp := fmp4.ExtractH265ParamSets(f0.Payload)
	if !bytes.Equal(gv, vps) || !bytes.Equal(gs, sps) || !bytes.Equal(gp, pps) {
		t.Fatal("H.265 IRAP missing prepended SDP VPS/SPS/PPS")
	}

	f1, err := src1.ReadFrame(ctx)
	if err != nil || f1.Kind != dahua.FrameAudio || f1.Codec != dahua.CodecG711A || f1.SampleRate != 8000 || !bytes.Equal(f1.Payload, pcmaSample) {
		t.Fatalf("f1 PCMA = %+v err=%v", f1, err)
	}

	f2, err := src1.ReadFrame(ctx)
	if err != nil || f2.Kind != dahua.FrameVideo || f2.IsKeyframe || f2.TimestampMs != 40 {
		t.Fatalf("f2 H265 AP P-frame = %+v err=%v", f2, err)
	}

	// 2. PCMU (PT 0) + unsupported audio codec gracefully ignored (video-only works!).
	sdpUnsupported := strings.Join([]string{
		"v=0",
		"s=MockUnsupportedAudio",
		"m=video 0 RTP/AVP 96",
		"a=rtpmap:96 H265/90000",
		fmt.Sprintf("a=fmtp:96 sprop-vps=%s;sprop-sps=%s;sprop-pps=%s",
			base64.StdEncoding.EncodeToString(vps),
			base64.StdEncoding.EncodeToString(sps),
			base64.StdEncoding.EncodeToString(pps)),
		"a=control:track1",
		"m=audio 0 RTP/AVP 104",
		"a=rtpmap:104 G726-32/8000",
		"a=control:track2",
		"",
	}, "\r\n")
	srv2 := startMockRTSPServer(t, mockRTSPConfig{
		sdp: sdpUnsupported,
		onPlay: func(conn net.Conn, writeMu *sync.Mutex) {
			writeMu.Lock()
			_, _ = conn.Write(wrapInterleaved(0, buildTestRTP(96, true, 1, 0, irap)))
			writeMu.Unlock()
		},
	})
	src2, err := NewRTSPSource(ctx, fmt.Sprintf("rtsp://%s/live", srv2.addr()), RTSPOptions{})
	if err != nil {
		t.Fatalf("unsupported audio should not fail video-only RTSP open: %v", err)
	}
	defer src2.Close()
	vf, err := src2.ReadFrame(ctx)
	if err != nil || vf.Kind != dahua.FrameVideo || !vf.IsKeyframe {
		t.Fatalf("video-only frame failed: %+v err=%v", vf, err)
	}

	// 3. PCMU (PT 0) verified explicitly.
	sdpPCMU := strings.Join([]string{
		"v=0",
		"m=video 0 RTP/AVP 96",
		"a=rtpmap:96 H265/90000",
		"a=control:track1",
		"m=audio 0 RTP/AVP 0",
		"a=rtpmap:0 PCMU/8000/1",
		"a=control:track2",
		"",
	}, "\r\n")
	pcmuSample := []byte{0xFF, 0x7F, 0x80, 0x01}
	srv3 := startMockRTSPServer(t, mockRTSPConfig{
		sdp: sdpPCMU,
		onPlay: func(conn net.Conn, writeMu *sync.Mutex) {
			writeMu.Lock()
			_, _ = conn.Write(wrapInterleaved(2, buildTestRTP(0, true, 1, 0, pcmuSample)))
			writeMu.Unlock()
		},
	})
	src3, err := NewRTSPSource(ctx, fmt.Sprintf("rtsp://%s/live", srv3.addr()), RTSPOptions{})
	if err != nil {
		t.Fatalf("PCMU open: %v", err)
	}
	defer src3.Close()
	af, err := src3.ReadFrame(ctx)
	if err != nil || af.Kind != dahua.FrameAudio || af.Codec != dahua.CodecG711U || !bytes.Equal(af.Payload, pcmuSample) {
		t.Fatalf("PCMU frame = %+v err=%v", af, err)
	}
}

func TestRTSPSourceEndToEndHubFMP4FFProbeAndFFmpegDecode(t *testing.T) {
	ffprobePath, err := exec.LookPath("ffprobe")
	if err != nil {
		t.Skip("ffprobe not installed; skipping E2E container decode test")
	}
	ffmpegPath, _ := exec.LookPath("ffmpeg")

	h264Key := mustDecodeB64(t, rtspTestH264KeyB64)
	h264P := mustDecodeB64(t, rtspTestH264PB64)
	sps4, pps4 := fmp4.ExtractH264ParamSets(h264Key)
	idr4 := fmp4.SplitAnnexB(h264Key)[len(fmp4.SplitAnnexB(h264Key))-1]
	p4 := fmp4.SplitAnnexB(h264P)[len(fmp4.SplitAnnexB(h264P))-1]

	h265Key := mustDecodeB64(t, rtspTestH265KeyB64)
	h265P := mustDecodeB64(t, rtspTestH265PB64)
	vps5, sps5, pps5 := fmp4.ExtractH265ParamSets(h265Key)
	irap5 := fmp4.SplitAnnexB(h265Key)[len(fmp4.SplitAnnexB(h265Key))-1]
	p5 := fmp4.SplitAnnexB(h265P)[len(fmp4.SplitAnnexB(h265P))-1]

	rawAAC0, _, _ := fmp4.StripADTS(mustDecodeB64(t, rtspTestADTS0B64))
	rawAAC1, _, _ := fmp4.StripADTS(mustDecodeB64(t, rtspTestADTS1B64))

	type probeStream struct {
		CodecType  string `json:"codec_type"`
		CodecName  string `json:"codec_name"`
		CodecTag   string `json:"codec_tag_string"`
		Width      int    `json:"width"`
		Height     int    `json:"height"`
		SampleRate string `json:"sample_rate"`
		Channels   int    `json:"channels"`
	}
	type probeOut struct {
		Streams []probeStream `json:"streams"`
	}

	cases := []struct {
		name         string
		sdp          string
		streamChunks func(conn net.Conn, writeMu *sync.Mutex)
		wantVCodec   string
		wantVTag     string
		wantAudio    bool
		minChunks    int
	}{
		{
			name: "H264_FUA_plus_AAC_hbr",
			sdp: strings.Join([]string{
				"v=0",
				"m=video 0 RTP/AVP 96",
				"a=rtpmap:96 H264/90000",
				fmt.Sprintf("a=fmtp:96 packetization-mode=1;sprop-parameter-sets=%s,%s",
					base64.StdEncoding.EncodeToString(sps4), base64.StdEncoding.EncodeToString(pps4)),
				"a=framerate:25",
				"a=control:trackID=0",
				"m=audio 0 RTP/AVP 97",
				"a=rtpmap:97 mpeg4-generic/16000/1",
				"a=fmtp:97 mode=AAC-hbr;sizelength=13;indexlength=3;indexdeltalength=3;config=1408",
				"a=control:trackID=1",
				"",
			}, "\r\n"),
			streamChunks: func(conn net.Conn, writeMu *sync.Mutex) {
				writeMu.Lock()
				defer writeMu.Unlock()
				// Send AAC first so Hub configures 2-track init segment cleanly on first IDR.
				_, _ = conn.Write(wrapInterleaved(2, buildTestRTP(97, true, 1, 0, makeAACHBRPayload(rawAAC0))))
				frags := makeH264FUAFragments(idr4, 24)
				var seq uint16 = 1
				for i, frag := range frags {
					_, _ = conn.Write(wrapInterleaved(0, buildTestRTP(96, i == len(frags)-1, seq, 0, frag)))
					seq++
				}
				_, _ = conn.Write(wrapInterleaved(0, buildTestRTP(96, true, seq, 3600, p4)))
				_, _ = conn.Write(wrapInterleaved(2, buildTestRTP(97, true, 2, 1024, makeAACHBRPayload(rawAAC1))))
			},
			wantVCodec: "h264", wantVTag: "avc1", wantAudio: true, minChunks: 3,
		},
		{
			name: "H265_FU_video_only",
			sdp: strings.Join([]string{
				"v=0",
				"m=video 0 RTP/AVP 96",
				"a=rtpmap:96 H265/90000",
				fmt.Sprintf("a=fmtp:96 sprop-vps=%s;sprop-sps=%s;sprop-pps=%s",
					base64.StdEncoding.EncodeToString(vps5),
					base64.StdEncoding.EncodeToString(sps5),
					base64.StdEncoding.EncodeToString(pps5)),
				"a=framerate:25",
				"a=control:trackID=1",
				"",
			}, "\r\n"),
			streamChunks: func(conn net.Conn, writeMu *sync.Mutex) {
				writeMu.Lock()
				defer writeMu.Unlock()
				frags := makeH265FUFragments(irap5, 24)
				var seq uint16 = 1
				for i, frag := range frags {
					_, _ = conn.Write(wrapInterleaved(0, buildTestRTP(96, i == len(frags)-1, seq, 0, frag)))
					seq++
				}
				_, _ = conn.Write(wrapInterleaved(0, buildTestRTP(96, true, seq, 3600, p5)))
			},
			wantVCodec: "hevc", wantVTag: "hvc1", wantAudio: false, minChunks: 2,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := startMockRTSPServer(t, mockRTSPConfig{
				authMode: "digest_qop",
				username: "admin",
				password: "pw",
				sdp:      tc.sdp,
				onPlay:   tc.streamChunks,
			})
			rtspURL := fmt.Sprintf("rtsp://admin:pw@%s/Streaming/Channels/101", srv.addr())

			hub := New(func(ctx context.Context, key StreamKey) (StreamSource, error) {
				return NewRTSPSource(ctx, rtspURL, RTSPOptions{})
			}, Config{IdleGrace: 50 * time.Millisecond})
			defer hub.Close()

			sub, err := hub.Subscribe(context.Background(), StreamKey{DeviceID: tc.name, Channel: 0, Stream: 1}, ModeFMP4)
			if err != nil {
				t.Fatalf("hub.Subscribe: %v", err)
			}
			defer sub.Close()

			var initSeg []byte
			var chunks [][]byte
			deadline := time.After(3 * time.Second)
			for initSeg == nil || len(chunks) < tc.minChunks {
				select {
				case pkt, ok := <-sub.Packets():
					if !ok {
						t.Fatalf("packets closed early: init=%v chunks=%d", initSeg != nil, len(chunks))
					}
					if pkt.IsText || len(pkt.Payload) == 0 {
						continue
					}
					switch pkt.Payload[0] {
					case TagFMP4Init:
						initSeg = append([]byte(nil), pkt.Payload[1:]...)
						chunks = nil // reset if upgraded to 2-track init
					case TagFMP4Chunk:
						if initSeg != nil {
							chunks = append(chunks, append([]byte(nil), pkt.Payload[1:]...))
						}
					}
				case <-deadline:
					t.Fatalf("timed out waiting for fMP4 packets: init=%v chunks=%d", initSeg != nil, len(chunks))
				}
			}

			var mp4 bytes.Buffer
			mp4.Write(initSeg)
			for _, c := range chunks {
				mp4.Write(c)
			}
			mp4Path := filepath.Join(t.TempDir(), tc.name+".mp4")
			if err := os.WriteFile(mp4Path, mp4.Bytes(), 0o600); err != nil {
				t.Fatalf("write mp4: %v", err)
			}

			probeCmd := exec.Command(ffprobePath, "-v", "error", "-show_streams", "-of", "json", mp4Path)
			var stdout, stderr bytes.Buffer
			probeCmd.Stdout = &stdout
			probeCmd.Stderr = &stderr
			if err := probeCmd.Run(); err != nil || stderr.Len() > 0 {
				t.Fatalf("ffprobe failed: err=%v stderr=%s stdout=%s", err, stderr.String(), stdout.String())
			}

			var res probeOut
			if err := json.Unmarshal(stdout.Bytes(), &res); err != nil {
				t.Fatalf("unmarshal ffprobe: %v", err)
			}
			wantStreams := 1
			if tc.wantAudio {
				wantStreams = 2
			}
			if len(res.Streams) != wantStreams {
				t.Fatalf("expected %d streams, got %d: %+v", wantStreams, len(res.Streams), res.Streams)
			}
			vs := res.Streams[0]
			if vs.CodecType != "video" || vs.CodecName != tc.wantVCodec || vs.CodecTag != tc.wantVTag || vs.Width != 320 || vs.Height != 180 {
				t.Fatalf("unexpected video stream: %+v", vs)
			}
			if tc.wantAudio {
				as := res.Streams[1]
				if as.CodecType != "audio" || as.CodecName != "aac" || as.SampleRate != "16000" || as.Channels != 1 {
					t.Fatalf("unexpected audio stream: %+v", as)
				}
			}

			if ffmpegPath != "" {
				dec := exec.Command(ffmpegPath, "-v", "error", "-i", mp4Path, "-f", "null", "-")
				var decErr bytes.Buffer
				dec.Stderr = &decErr
				if err := dec.Run(); err != nil || decErr.Len() > 0 {
					t.Fatalf("ffmpeg decode failed: err=%v stderr=%s", err, decErr.String())
				}
			}
		})
	}
}

func TestRTSPSourceContextCancellationDuringRead(t *testing.T) {
	h264Key := mustDecodeB64(t, rtspTestH264KeyB64)
	sps, pps := fmp4.ExtractH264ParamSets(h264Key)
	idr := fmp4.SplitAnnexB(h264Key)[len(fmp4.SplitAnnexB(h264Key))-1]

	sdp := strings.Join([]string{
		"v=0",
		"m=video 0 RTP/AVP 96",
		"a=rtpmap:96 H264/90000",
		fmt.Sprintf("a=fmtp:96 sprop-parameter-sets=%s,%s",
			base64.StdEncoding.EncodeToString(sps), base64.StdEncoding.EncodeToString(pps)),
		"a=control:track1",
		"",
	}, "\r\n")
	srv := startMockRTSPServer(t, mockRTSPConfig{
		sdp: sdp,
		onPlay: func(conn net.Conn, writeMu *sync.Mutex) {
			time.Sleep(110 * time.Millisecond)
			writeMu.Lock()
			_, _ = conn.Write(wrapInterleaved(0, buildTestRTP(96, true, 1, 0, idr)))
			writeMu.Unlock()
		},
	})
	src, err := NewRTSPSource(context.Background(), fmt.Sprintf("rtsp://%s/quiet", srv.addr()), RTSPOptions{
		ReadTimeout: 10 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewRTSPSource: %v", err)
	}
	defer src.Close()

	// First read times out at 40ms via ctx cancellation.
	rctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	_, rerr := src.ReadFrame(rctx)
	if !errors.Is(rerr, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded on cancelled ReadFrame, got %v", rerr)
	}

	// Subsequent ReadFrame with a fresh context MUST NOT be poisoned by a late deadline callback.
	fctx, fcancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer fcancel()
	frame, ferr := src.ReadFrame(fctx)
	if ferr != nil || !frame.IsKeyframe {
		t.Fatalf("subsequent ReadFrame after cancel failed: frame=%+v err=%v", frame, ferr)
	}
}

func TestRTSPSourceTimestampChangeFlushAndAudioSetupReject(t *testing.T) {
	h264Key := mustDecodeB64(t, rtspTestH264KeyB64)
	h264P := mustDecodeB64(t, rtspTestH264PB64)
	sps, pps := fmp4.ExtractH264ParamSets(h264Key)
	idr := fmp4.SplitAnnexB(h264Key)[len(fmp4.SplitAnnexB(h264Key))-1]
	pSlice := fmp4.SplitAnnexB(h264P)[len(fmp4.SplitAnnexB(h264P))-1]

	sdp := strings.Join([]string{
		"v=0",
		"m=video 0 RTP/AVP 96",
		"a=rtpmap:96 H264/90000",
		fmt.Sprintf("a=fmtp:96 sprop-parameter-sets=%s,%s",
			base64.StdEncoding.EncodeToString(sps), base64.StdEncoding.EncodeToString(pps)),
		"a=control:track1",
		"m=audio 0 RTP/AVP 8",
		"a=control:track2",
		"",
	}, "\r\n")

	srv := startMockRTSPServer(t, mockRTSPConfig{
		authMode:         "digest", // RFC 2069 / 2617 classic Digest without qop
		username:         "admin",
		password:         "pass123",
		rejectAudioSetup: true, // Audio SETUP returns 461 -> video-only MUST still work!
		sdp:              sdp,
		onPlay: func(conn net.Conn, writeMu *sync.Mutex) {
			writeMu.Lock()
			// Emit frames with Marker=false so AU flush relies purely on timestamp change & EOF.
			_, _ = conn.Write(wrapInterleaved(0, buildTestRTP(96, false, 1, 1000, idr)))
			_, _ = conn.Write(wrapInterleaved(0, buildTestRTP(96, false, 2, 4600, pSlice)))
			writeMu.Unlock()
			// Close connection after sending so EOF flushes the final frame cleanly.
			time.Sleep(20 * time.Millisecond)
			_ = conn.Close()
		},
	})

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	src, err := NewRTSPSource(ctx, fmt.Sprintf("rtsp://admin:pass123@%s/live", srv.addr()), RTSPOptions{})
	if err != nil {
		t.Fatalf("NewRTSPSource (classic digest + audio setup reject): %v", err)
	}
	defer src.Close()

	f1, err := src.ReadFrame(ctx)
	if err != nil || !f1.IsKeyframe || f1.TimestampMs != 0 {
		t.Fatalf("f1 (flushed on TS change) = %+v err=%v", f1, err)
	}
	f2, err := src.ReadFrame(ctx)
	if err != nil || f2.IsKeyframe || f2.TimestampMs != 40 {
		t.Fatalf("f2 (flushed on EOF) = %+v err=%v", f2, err)
	}
	if _, err := src.ReadFrame(ctx); !errors.Is(err, io.EOF) {
		t.Fatalf("expected io.EOF after final flushed frame, got %v", err)
	}
}

func TestParseSDPH265CommaSeparatedSpropParams(t *testing.T) {
	h265Key := mustDecodeB64(t, rtspTestH265KeyB64)
	vps, sps, pps := fmp4.ExtractH265ParamSets(h265Key)
	vps2 := append(append([]byte(nil), vps...), 0x00)
	sps2 := append(append([]byte(nil), sps...), 0x00)
	pps2 := append(append([]byte(nil), pps...), 0x00)

	sdp := strings.Join([]string{
		"v=0",
		"m=video 0 RTP/AVP 96",
		"a=rtpmap:96 H265/90000",
		fmt.Sprintf("a=fmtp:96 sprop-vps=%s,%s; sprop-sps=%s,%s; sprop-pps=%s,%s",
			base64.StdEncoding.EncodeToString(vps), base64.StdEncoding.EncodeToString(vps2),
			base64.StdEncoding.EncodeToString(sps), base64.StdEncoding.EncodeToString(sps2),
			base64.StdEncoding.EncodeToString(pps), base64.StdEncoding.EncodeToString(pps2)),
		"a=control:track1",
		"",
	}, "\r\n")

	parsed := parseSDP([]byte(sdp))
	if parsed.Video == nil {
		t.Fatal("expected H.265 video track")
	}
	if !bytes.Equal(parsed.Video.VPS, vps) {
		t.Fatalf("comma-separated sprop-vps mismatch: got %x want %x", parsed.Video.VPS, vps)
	}
	if !bytes.Equal(parsed.Video.SPS, sps) {
		t.Fatalf("comma-separated sprop-sps mismatch: got %x want %x", parsed.Video.SPS, sps)
	}
	if !bytes.Equal(parsed.Video.PPS, pps) {
		t.Fatalf("comma-separated sprop-pps mismatch: got %x want %x", parsed.Video.PPS, pps)
	}
}

func TestParseSDPH265StripsLeadingAnnexBStartCodes(t *testing.T) {
	h265Key := mustDecodeB64(t, rtspTestH265KeyB64)
	vps, sps, pps := fmp4.ExtractH265ParamSets(h265Key)
	keyNALUs := fmp4.SplitAnnexB(h265Key)
	irap := keyNALUs[len(keyNALUs)-1]

	// Live Seetong TR38Y22/TR38Y51 LIVE555 SDP embeds 4-byte Annex-B start codes
	// (00 00 00 01) inside base64 sprop-vps/sprop-sps/sprop-pps (some stacks use 3-byte 00 00 01).
	with4B := func(n []byte) string {
		return base64.StdEncoding.EncodeToString(append([]byte{0x00, 0x00, 0x00, 0x01}, n...))
	}
	with3B := func(n []byte) string {
		return base64.StdEncoding.EncodeToString(append([]byte{0x00, 0x00, 0x01}, n...))
	}
	bareStartCode := base64.StdEncoding.EncodeToString([]byte{0x00, 0x00, 0x00, 0x01})

	sdp := strings.Join([]string{
		"v=0",
		"m=video 0 RTP/AVP 96",
		"a=rtpmap:96 H265/90000",
		fmt.Sprintf("a=fmtp:96 sprop-vps=%s,%s; sprop-sps=%s; sprop-pps=%s",
			bareStartCode, with4B(vps), with4B(sps), with3B(pps)),
		"a=control:track1",
		"",
	}, "\r\n")

	parsed := parseSDP([]byte(sdp))
	if parsed.Video == nil {
		t.Fatal("expected H.265 video track")
	}
	if !bytes.Equal(parsed.Video.VPS, vps) {
		t.Fatalf("sprop-vps Annex-B not stripped: got %x want %x", parsed.Video.VPS, vps)
	}
	if !bytes.Equal(parsed.Video.SPS, sps) {
		t.Fatalf("sprop-sps Annex-B not stripped: got %x want %x", parsed.Video.SPS, sps)
	}
	if !bytes.Equal(parsed.Video.PPS, pps) {
		t.Fatalf("sprop-pps Annex-B not stripped: got %x want %x", parsed.Video.PPS, pps)
	}

	// Verify depacketizer prepends exactly ONE 00 00 00 01 start code (never doubled).
	dep := newRTPVideoDepacketizer(dahua.CodecH265, 90000, 25, parsed.Video.VPS, parsed.Video.SPS, parsed.Video.PPS)
	frames := dep.Feed(rtpPacket{Seq: 1, Timestamp: 90000, Payload: irap, Marker: true})
	if len(frames) != 1 || !frames[0].IsKeyframe {
		t.Fatalf("expected 1 H.265 keyframe, got %d", len(frames))
	}
	if bytes.Contains(frames[0].Payload, []byte{0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01}) {
		t.Fatal("depacketized frame contains double-prepended 4-byte Annex-B start code")
	}
	if bytes.Contains(frames[0].Payload, []byte{0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x01}) {
		t.Fatal("depacketized frame contains double-prepended 3-byte Annex-B start code")
	}
	gv, gs, gp := fmp4.ExtractH265ParamSets(frames[0].Payload)
	if !bytes.Equal(gv, vps) || !bytes.Equal(gs, sps) || !bytes.Equal(gp, pps) {
		t.Fatalf("extracted H.265 param sets mismatch after Annex-B strip")
	}

	// Also verify H.264 sprop-parameter-sets strips optional leading Annex-B start codes.
	h264Key := mustDecodeB64(t, rtspTestH264KeyB64)
	sps4, pps4 := fmp4.ExtractH264ParamSets(h264Key)
	sdp264 := strings.Join([]string{
		"v=0",
		"m=video 0 RTP/AVP 96",
		"a=rtpmap:96 H264/90000",
		fmt.Sprintf("a=fmtp:96 packetization-mode=1; sprop-parameter-sets=%s,%s", with4B(sps4), with3B(pps4)),
		"a=control:track1",
		"",
	}, "\r\n")
	parsed264 := parseSDP([]byte(sdp264))
	if parsed264.Video == nil || !bytes.Equal(parsed264.Video.SPS, sps4) || !bytes.Equal(parsed264.Video.PPS, pps4) {
		t.Fatalf("H.264 sprop-parameter-sets Annex-B strip mismatch: track=%+v", parsed264.Video)
	}

	// Verify Transport() reporter values on all newly implemented TransportReporter sources.
	if got := (&RTSPSource{}).Transport(); got != "rtsp" {
		t.Fatalf("RTSPSource.Transport() = %q, want rtsp", got)
	}
	if got := (&tiandySource{}).Transport(); got != "tiandy-3001" {
		t.Fatalf("tiandySource.Transport() = %q, want tiandy-3001", got)
	}
	if got := (&xiongmaiSource{}).Transport(); got != "xm-34567" {
		t.Fatalf("xiongmaiSource.Transport() = %q, want xm-34567", got)
	}
	if got := (&hik8000Source{}).Transport(); got != "hik8000" {
		t.Fatalf("hik8000Source.Transport() = %q, want hik8000", got)
	}
}

func TestStreamMetaTransportResolution(t *testing.T) {
	h264Key := mustDecodeB64(t, rtspTestH264KeyB64)
	sps, pps := fmp4.ExtractH264ParamSets(h264Key)

	cases := []struct {
		name string
		src  StreamSource
		want string
	}{
		{"dahua_dvrip", (*dahua.RealPlaySession)(nil), "dvrip"},
		{"hik8000", &hik8000Source{}, "hik8000"},
		{"tiandy", &tiandySource{}, "tiandy-3001"},
		{"xiongmai", &xiongmaiSource{}, "xm-34567"},
		{"seetong_tps", &seetongSource{transport: SeetongTransportTPS}, "seetong-tps-555"},
		{"seetong_rtsp", &seetongSource{transport: SeetongTransportRTSP}, "seetong-rtsp"},
		{"raysharp_fmp4", &raysharpSource{transport: RaysharpTransportFMP4}, "raysharp-fmp4"},
		{"raysharp_rtsp", &raysharpSource{transport: RaysharpTransportRTSP}, "raysharp-rtsp"},
		{"tvt_ws", &tvtSource{transport: TVTTransportWS}, "tvt-ws"},
		{"tvt_rtsp_onvif", &tvtSource{transport: TVTTransportRTSPONVIF}, "tvt-rtsp+onvif"},
		{"tplink_8800", &tplinkSource{transport: TPLinkTransportHTTP8800}, "tplink-http-8800"},
		{"tplink_rtsp", &tplinkSource{transport: TPLinkTransportRTSP}, "tplink-rtsp"},
		{"uniview", &univiewSource{}, "uniview-rtsp+lapi"},
		{"onvif", &onvifSource{}, "onvif-rtsp+syncpt"},
		{"rtsp", &RTSPSource{}, "rtsp"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ls := &liveStream{
				key:    StreamKey{DeviceID: "cam", Channel: 0, Stream: 1},
				source: tc.src,
				muxer:  fmp4.NewMuxer(),
			}
			if err := ls.muxer.ConfigureVideoH264(sps, pps, 25); err != nil {
				t.Fatalf("ConfigureVideoH264: %v", err)
			}
			metaPkt, _, _ := ls.buildConfigPackets()
			if metaPkt == nil {
				t.Fatal("buildConfigPackets returned nil metaPkt")
			}
			var meta StreamMeta
			if err := json.Unmarshal(metaPkt.Payload, &meta); err != nil {
				t.Fatalf("unmarshal StreamMeta: %v", err)
			}
			if meta.Transport != tc.want {
				t.Fatalf("StreamMeta.Transport = %q, want %q (json=%s)", meta.Transport, tc.want, metaPkt.Payload)
			}
		})
	}
}

func TestRTSPPlaybackAdaptiveScale453AndAudioAACOnly(t *testing.T) {
	h265Key := mustDecodeB64(t, rtspTestH265KeyB64)
	h265P := mustDecodeB64(t, rtspTestH265PB64)
	vps, sps, pps := fmp4.ExtractH265ParamSets(h265Key)
	keyNALUs := fmp4.SplitAnnexB(h265Key)
	idr := keyNALUs[len(keyNALUs)-1]
	pNALUs := fmp4.SplitAnnexB(h265P)
	pSlice := pNALUs[len(pNALUs)-1]

	sdp := strings.Join([]string{
		"v=0",
		"a=control:*",
		"m=video 0 RTP/AVP 96",
		"a=rtpmap:96 H265/90000",
		fmt.Sprintf("a=fmtp:96 sprop-vps=%s; sprop-sps=%s; sprop-pps=%s",
			base64.StdEncoding.EncodeToString(vps),
			base64.StdEncoding.EncodeToString(sps),
			base64.StdEncoding.EncodeToString(pps)),
		"a=control:trackID=1",
		"m=audio 0 RTP/AVP 0",
		"a=rtpmap:0 PCMU/8000",
		"a=control:trackID=2",
		"",
	}, "\r\n")

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	var (
		mu              sync.Mutex
		setupAudioTried bool
		playScalesSeen  []string
		connCount       int
	)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			connCount++
			cNum := connCount
			mu.Unlock()
			go func(c net.Conn, id int) {
				defer c.Close()
				br := bufio.NewReader(c)
				sessionInvalidated := false
				for {
					reqLine, err := br.ReadString('\n')
					if err != nil {
						return
					}
					reqLine = strings.TrimSpace(reqLine)
					parts := strings.Fields(reqLine)
					if len(parts) < 2 {
						return
					}
					method, uri := parts[0], parts[1]
					hdrs := map[string]string{}
					for {
						line, err := br.ReadString('\n')
						if err != nil {
							return
						}
						line = strings.TrimSpace(line)
						if line == "" {
							break
						}
						if k, v, ok := strings.Cut(line, ":"); ok {
							hdrs[strings.ToLower(strings.TrimSpace(k))] = strings.TrimSpace(v)
						}
					}
					cseq := hdrs["cseq"]
					switch method {
					case "DESCRIBE":
						resp := fmt.Sprintf("RTSP/1.0 200 OK\r\nCSeq: %s\r\nContent-Type: application/sdp\r\nContent-Length: %d\r\n\r\n%s",
							cseq, len(sdp), sdp)
						_, _ = io.WriteString(c, resp)
					case "SETUP":
						if strings.Contains(uri, "trackID=2") {
							mu.Lock()
							setupAudioTried = true
							mu.Unlock()
							_, _ = fmt.Fprintf(c, "RTSP/1.0 461 Unsupported Transport\r\nCSeq: %s\r\n\r\n", cseq)
							continue
						}
						_, _ = fmt.Fprintf(c, "RTSP/1.0 200 OK\r\nCSeq: %s\r\nSession: SESS453-%d;timeout=60\r\nTransport: RTP/AVP/TCP;unicast;interleaved=0-1\r\n\r\n", cseq, id)
					case "PLAY":
						sc := hdrs["scale"]
						mu.Lock()
						playScalesSeen = append(playScalesSeen, sc)
						mu.Unlock()
						// Mimic real Hikvision DS-7616NXI-K1: after 453, the session is
						// invalidated so any retry PLAY on the same socket gets 455!
						if sessionInvalidated {
							_, _ = fmt.Fprintf(c, "RTSP/1.0 455 Method Not Valid In This State\r\nCSeq: %s\r\nSession: SESS453-%d\r\n\r\n", cseq, id)
							continue
						}
						if sc == "16.0" {
							sessionInvalidated = true
							_, _ = fmt.Fprintf(c, "RTSP/1.0 453 Not Enough Bandwidth\r\nCSeq: %s\r\nSession: SESS453-%d\r\n\r\n", cseq, id)
							continue
						}
						_, _ = fmt.Fprintf(c, "RTSP/1.0 200 OK\r\nCSeq: %s\r\nSession: SESS453-%d\r\n\r\n", cseq, id)
						_, _ = c.Write(wrapInterleaved(0, buildTestRTP(96, true, 1, 9000, idr)))
						_, _ = c.Write(wrapInterleaved(0, buildTestRTP(96, true, 2, 12600, pSlice)))
						time.Sleep(20 * time.Millisecond)
						return
					case "TEARDOWN":
						_, _ = fmt.Fprintf(c, "RTSP/1.0 200 OK\r\nCSeq: %s\r\n\r\n", cseq)
						return
					}
				}
			}(conn, cNum)
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	u := fmt.Sprintf("rtsp://%s/Streaming/tracks/501/?starttime=20261205T215000Z&endtime=20261205T215500Z", ln.Addr().String())
	src, err := NewRTSPSource(ctx, u, RTSPOptions{
		AudioAACOnly:      true,
		PlayScaleLadder:   []float64{16.0, 8.0, 4.0, 2.0, 1.0},
		PlayRateControlNo: true,
	})
	if err != nil {
		t.Fatalf("NewRTSPSource adaptive playback: %v", err)
	}
	defer src.Close()

	if src.NegotiatedScale() != 8.0 {
		t.Fatalf("expected NegotiatedScale=8.0 after 453 re-dial on 16.0, got %.1f", src.NegotiatedScale())
	}
	if !src.ScaleRejected453() {
		t.Fatal("expected ScaleRejected453=true")
	}
	if src.ScaleRejectedPermanent() {
		t.Fatal("expected ScaleRejectedPermanent=false after transient 453 re-dial")
	}
	if src.HasAudio() {
		t.Fatal("expected HasAudio=false when SDP only advertises PCMU and AudioAACOnly=true")
	}
	mu.Lock()
	if connCount != 2 {
		mu.Unlock()
		t.Fatalf("expected clean re-dial (2 TCP connections) on 453, got %d", connCount)
	}
	if setupAudioTried {
		mu.Unlock()
		t.Fatal("client MUST NOT SETUP PCMU/8000 audio track when AudioAACOnly=true")
	}
	if len(playScalesSeen) != 2 || playScalesSeen[0] != "16.0" || playScalesSeen[1] != "8.0" {
		t.Fatalf("unexpected PLAY scale sequence: %v", playScalesSeen)
	}
	mu.Unlock()

	f1, err := src.ReadFrame(ctx)
	if err != nil || !f1.IsKeyframe || f1.Codec != dahua.CodecH265 {
		t.Fatalf("expected H265 keyframe, got %+v err=%v", f1, err)
	}
	f2, err := src.ReadFrame(ctx)
	if err != nil || f2.IsKeyframe || f2.TimestampMs != 40 {
		t.Fatalf("expected H265 P-frame @ 40ms, got %+v err=%v", f2, err)
	}
}
