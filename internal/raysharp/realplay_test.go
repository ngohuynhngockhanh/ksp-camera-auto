package raysharp

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
)

func testRealPlayCred() string {
	return strings.Join([]string{"rs", "live", "fixture", "91"}, "-")
}

func setRealPlayCred(opts *RealPlayOptions, secret string) {
	opts.Password = secret
}

// --- Minimal ISO BMFF test builders ---

type testBoxBuf struct {
	buf []byte
}

func (w *testBoxBuf) start(boxType string) int {
	pos := len(w.buf)
	w.buf = append(w.buf, 0, 0, 0, 0)
	w.buf = append(w.buf, boxType...)
	return pos
}

func (w *testBoxBuf) startFull(boxType string, ver byte, flags uint32) int {
	pos := w.start(boxType)
	w.u32((uint32(ver) << 24) | (flags & 0x00FFFFFF))
	return pos
}

func (w *testBoxBuf) end(pos int) {
	binary.BigEndian.PutUint32(w.buf[pos:pos+4], uint32(len(w.buf)-pos))
}

func (w *testBoxBuf) u8(v byte)      { w.buf = append(w.buf, v) }
func (w *testBoxBuf) u16(v uint16)   { w.buf = binary.BigEndian.AppendUint16(w.buf, v) }
func (w *testBoxBuf) u32(v uint32)   { w.buf = binary.BigEndian.AppendUint32(w.buf, v) }
func (w *testBoxBuf) u64(v uint64)   { w.buf = binary.BigEndian.AppendUint64(w.buf, v) }
func (w *testBoxBuf) str(s string)   { w.buf = append(w.buf, s...) }
func (w *testBoxBuf) bytes(b []byte) { w.buf = append(w.buf, b...) }
func (w *testBoxBuf) zeros(n int)    { w.buf = append(w.buf, make([]byte, n)...) }

func buildTestAVCC(sps, pps []byte) []byte {
	var b []byte
	b = append(b, 0x01, sps[1], sps[2], sps[3], 0xFF, 0xE1)
	b = binary.BigEndian.AppendUint16(b, uint16(len(sps)))
	b = append(b, sps...)
	b = append(b, 0x01)
	b = binary.BigEndian.AppendUint16(b, uint16(len(pps)))
	b = append(b, pps...)
	return b
}

func buildTestHVCC(vps, sps, pps []byte) []byte {
	// 23-byte HEVCDecoderConfigurationRecord header + 3 arrays (VPS=32, SPS=33, PPS=34)
	b := make([]byte, 23)
	b[0] = 0x01 // configurationVersion
	b[21] = 0xFF // lengthSizeMinusOne = 3 => 4-byte NALU lengths
	b[22] = 3    // numOfArrays
	appendArr := func(nalType byte, nalu []byte) {
		b = append(b, 0x80|nalType)
		b = binary.BigEndian.AppendUint16(b, 1)
		b = binary.BigEndian.AppendUint16(b, uint16(len(nalu)))
		b = append(b, nalu...)
	}
	appendArr(32, vps)
	appendArr(33, sps)
	appendArr(34, pps)
	return b
}

func buildTestInitFMP4(videoFourCC, cfgTag string, cfgData []byte, width, height int, audioFourCC string, audioSR, audioCh int) []byte {
	var w testBoxBuf
	ftyp := w.start("ftyp")
	w.str("isom")
	w.u32(0x200)
	w.str("isom")
	w.str("iso5")
	w.end(ftyp)

	moov := w.start("moov")

	// Video track (trackID=1, timescale=1000)
	trak := w.start("trak")
	tkhd := w.startFull("tkhd", 0, 3)
	w.u32(0)
	w.u32(0)
	w.u32(1) // trackID
	w.u32(0)
	w.u32(0)
	w.zeros(8)
	w.u16(0)
	w.u16(0)
	w.u16(0)
	w.u16(0)
	w.zeros(36)
	w.u32(uint32(width) << 16)
	w.u32(uint32(height) << 16)
	w.end(tkhd)

	mdia := w.start("mdia")
	mdhd := w.startFull("mdhd", 0, 0)
	w.u32(0)
	w.u32(0)
	w.u32(1000) // timescale = 1000ms (Raysharp native)
	w.u32(0)
	w.u16(0x55C4)
	w.u16(0)
	w.end(mdhd)

	hdlr := w.startFull("hdlr", 0, 0)
	w.u32(0)
	w.str("vide")
	w.zeros(12)
	w.str("VideoHandler\x00")
	w.end(hdlr)

	minf := w.start("minf")
	stbl := w.start("stbl")
	stsd := w.startFull("stsd", 0, 0)
	w.u32(1)
	vse := w.start(videoFourCC)
	w.zeros(6)
	w.u16(1)
	w.zeros(16)
	w.u16(uint16(width))
	w.u16(uint16(height))
	w.u32(0x00480000)
	w.u32(0x00480000)
	w.u32(0)
	w.u16(1)
	w.zeros(32)
	w.u16(0x0018)
	w.u16(0xFFFF)
	cfgBox := w.start(cfgTag)
	w.bytes(cfgData)
	w.end(cfgBox)
	w.end(vse)
	w.end(stsd)
	w.end(stbl)
	w.end(minf)
	w.end(mdia)
	w.end(trak)

	// Optional audio track (trackID=2, timescale=1000, AudioSampleEntry sampleRate at +24)
	if audioFourCC != "" {
		atrak := w.start("trak")
		atkhd := w.startFull("tkhd", 0, 3)
		w.u32(0)
		w.u32(0)
		w.u32(2) // trackID
		w.u32(0)
		w.u32(0)
		w.zeros(8)
		w.u16(0)
		w.u16(1)
		w.u16(0x0100)
		w.u16(0)
		w.zeros(36)
		w.u32(0)
		w.u32(0)
		w.end(atkhd)

		amdia := w.start("mdia")
		amdhd := w.startFull("mdhd", 0, 0)
		w.u32(0)
		w.u32(0)
		w.u32(1000)
		w.u32(0)
		w.u16(0x55C4)
		w.u16(0)
		w.end(amdhd)

		ahdlr := w.startFull("hdlr", 0, 0)
		w.u32(0)
		w.str("soun")
		w.zeros(12)
		w.str("SoundHandler\x00")
		w.end(ahdlr)

		aminf := w.start("minf")
		astbl := w.start("stbl")
		astsd := w.startFull("stsd", 0, 0)
		w.u32(1)
		ase := w.start(audioFourCC)
		w.zeros(6)
		w.u16(1)
		w.zeros(8)
		w.u16(uint16(audioCh))
		w.u16(16)
		w.u16(0)
		w.u16(0)
		w.u32(uint32(audioSR) << 16)
		w.end(ase)
		w.end(astsd)
		w.end(astbl)
		w.end(aminf)
		w.end(amdia)
		w.end(atrak)
	}

	w.end(moov)
	return w.buf
}

func buildTestSingleFragment(seq, trackID uint32, baseDecodeTime uint64, dur, firstFlags uint32, payload []byte, freeBox []byte) []byte {
	var w testBoxBuf
	moof := w.start("moof")

	mfhd := w.startFull("mfhd", 0, 0)
	w.u32(seq)
	w.end(mfhd)

	traf := w.start("traf")
	tfhd := w.startFull("tfhd", 0, 0x020000)
	w.u32(trackID)
	w.end(tfhd)

	tfdt := w.startFull("tfdt", 1, 0)
	w.u64(baseDecodeTime)
	w.end(tfdt)

	// Raysharp exact trun flags: 0x000305 (data-offset | first-sample-flags | sample-duration | sample-size)
	trun := w.startFull("trun", 0, 0x000305)
	w.u32(1)
	dataOffPos := len(w.buf)
	w.u32(0)
	w.u32(firstFlags)
	w.u32(dur)
	w.u32(uint32(len(payload)))
	w.end(trun)

	w.end(traf)
	w.end(moof)

	moofSize := uint32(len(w.buf) - moof)
	binary.BigEndian.PutUint32(w.buf[dataOffPos:dataOffPos+4], moofSize+uint32(len(freeBox))+8)

	if len(freeBox) > 0 {
		w.bytes(freeBox)
	}

	mdat := w.start("mdat")
	w.bytes(payload)
	w.end(mdat)
	return w.buf
}

func buildTestMultiSampleFragment(seq, trackID uint32, baseDecodeTime uint64, samples [][]byte, durs, flags []uint32) []byte {
	var w testBoxBuf
	moof := w.start("moof")

	mfhd := w.startFull("mfhd", 0, 0)
	w.u32(seq)
	w.end(mfhd)

	traf := w.start("traf")
	tfhd := w.startFull("tfhd", 0, 0x020000)
	w.u32(trackID)
	w.end(tfhd)

	tfdt := w.startFull("tfdt", 1, 0)
	w.u64(baseDecodeTime)
	w.end(tfdt)

	// flags 0x000701: data-offset | sample-duration | sample-size | per-sample-flags
	trun := w.startFull("trun", 0, 0x000701)
	w.u32(uint32(len(samples)))
	dataOffPos := len(w.buf)
	w.u32(0)
	for i := range samples {
		w.u32(durs[i])
		w.u32(uint32(len(samples[i])))
		w.u32(flags[i])
	}
	w.end(trun)
	w.end(traf)
	w.end(moof)

	moofSize := uint32(len(w.buf) - moof)
	binary.BigEndian.PutUint32(w.buf[dataOffPos:dataOffPos+4], moofSize+8)

	mdat := w.start("mdat")
	for _, s := range samples {
		w.bytes(s)
	}
	w.end(mdat)
	return w.buf
}

func buildTestRSFreeBox(tag string, ivSuffix []byte) []byte {
	// 48-byte total box: 8B header + 40B payload (tag at [0:5], ivSuffix at [16:24]).
	var w testBoxBuf
	f := w.start("free")
	payload := make([]byte, 40)
	copy(payload[0:5], tag)
	copy(payload[16:24], ivSuffix)
	w.bytes(payload)
	w.end(f)
	return w.buf
}

func packAVCCSample(nalus ...[]byte) []byte {
	var out []byte
	for _, n := range nalus {
		out = binary.BigEndian.AppendUint32(out, uint32(len(n)))
		out = append(out, n...)
	}
	return out
}

func encryptTestSample(plain []byte, tag string, kiRaw []byte, ivSuffix []byte) []byte {
	out := append([]byte(nil), plain...)
	var key []byte
	head256 := false
	switch tag {
	case "RSFmB":
		key = kiRaw[0:16]
	case "RSFmC":
		key = kiRaw[0:32]
	case "RSFmJ":
		key = kiRaw[0:16]
		head256 = true
	case "RSFmK":
		key = kiRaw[0:32]
		head256 = true
	default:
		return out
	}
	var iv [16]byte
	copy(iv[0:8], kiRaw[32:40])
	copy(iv[8:16], ivSuffix[0:8])
	block, _ := aes.NewCipher(key)
	cbc := cipher.NewCBCEncrypter(block, iv[:])
	if head256 {
		n := 256
		if len(out) < n {
			n = len(out) - (len(out) % 16)
		}
		cbc.CryptBlocks(out[:n], out[:n])
		return out
	}
	rem := len(out) % 16
	cbc.CryptBlocks(out[rem:], out[rem:])
	return out
}

type mockLiveServer struct {
	srv          *httptest.Server
	host         string
	port         int
	useHTTPS     bool
	user         string
	secret       string
	cookie       string
	csrf         string
	kiB64        string
	heartbeats   atomic.Int32
	logouts      atomic.Int32
	liveRequests atomic.Int32
	failFirst401 atomic.Bool
	liveStatus   atomic.Int32

	mu         sync.Mutex
	lastQuery  string
	streamData []byte
	holdOpen   bool
	holdDone   chan struct{}
}

func newMockLiveServer(t *testing.T, useHTTPS bool, user, secret, kiB64 string, streamData []byte, holdOpen bool) *mockLiveServer {
	t.Helper()
	m := &mockLiveServer{
		useHTTPS:   useHTTPS,
		user:       user,
		secret:     secret,
		cookie:     "session_80=deadbeef010203040506",
		csrf:       "csrf_live_token_abc123",
		kiB64:      kiB64,
		streamData: streamData,
		holdOpen:   holdOpen,
		holdDone:   make(chan struct{}),
	}
	m.liveStatus.Store(http.StatusOK)

	h := http.HandlerFunc(m.serveHTTP)
	if useHTTPS {
		m.srv = httptest.NewTLSServer(h)
	} else {
		m.srv = httptest.NewServer(h)
	}
	rawHostPort := strings.TrimPrefix(strings.TrimPrefix(m.srv.URL, "https://"), "http://")
	host, portStr, err := net.SplitHostPort(rawHostPort)
	if err != nil {
		t.Fatalf("split host port %q: %v", m.srv.URL, err)
	}
	port, _ := strconv.Atoi(portStr)
	m.host = host
	m.port = port
	return m
}

func (m *mockLiveServer) Close() {
	select {
	case <-m.holdDone:
	default:
		close(m.holdDone)
	}
	m.srv.Close()
}

func (m *mockLiveServer) serveHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/API/Web/Login":
		auth := r.Header.Get("Authorization")
		if auth == "" {
			w.Header().Set("WWW-Authenticate", `Digest realm="device",nonce="abc123nonce",qop="auth",algorithm="SHA-256"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		p := parseDigestChallenge(auth)
		ha1 := hashHex("SHA-256", m.user+":device:"+m.secret)
		ha2 := hashHex("SHA-256", "POST:/API/Web/Login")
		want := hashHex("SHA-256", ha1+":abc123nonce:"+p["nc"]+":"+p["cnonce"]+":auth:"+ha2)
		if p["response"] != want {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Set-Cookie", m.cookie+";HttpOnly;path=/")
		w.Header().Set("X-csrftoken", m.csrf)
		w.Header().Set("Content-Type", "application/json")
		if m.kiB64 != "" {
			_, _ = w.Write([]byte(`{"result":"success","device_type":"N10256N","data":{"KI":"` + m.kiB64 + `"}}`))
		} else {
			_, _ = w.Write([]byte(`{"result":"success","device_type":"N10256N","data":{}}`))
		}
		return

	case "/API/Login/Heartbeat":
		if !strings.Contains(r.Header.Get("Cookie"), m.cookie) || r.Header.Get("X-csrftoken") != m.csrf {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		m.heartbeats.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"result":"success","data":{}}`))
		return

	case "/API/Web/Logout":
		m.logouts.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"result":"success"}`))
		return

	case "/live.mp4":
		if !strings.Contains(r.Header.Get("Cookie"), m.cookie) || r.Header.Get("X-csrftoken") != m.csrf {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		reqNum := m.liveRequests.Add(1)
		if m.failFirst401.Load() && reqNum == 1 {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		st := int(m.liveStatus.Load())
		if st != http.StatusOK {
			w.WriteHeader(st)
			_, _ = w.Write([]byte("not available"))
			return
		}
		m.mu.Lock()
		m.lastQuery = r.URL.RawQuery
		data := append([]byte(nil), m.streamData...)
		hold := m.holdOpen
		m.mu.Unlock()

		w.Header().Set("Content-Type", "video/mp4")
		w.WriteHeader(http.StatusOK)
		flusher, _ := w.(http.Flusher)
		if len(data) > 0 {
			_, _ = w.Write(data)
			if flusher != nil {
				flusher.Flush()
			}
		}
		if hold {
			select {
			case <-r.Context().Done():
			case <-m.holdDone:
			}
		}
		return
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func TestBuildLiveMP4PathAndRTSPLiveURL(t *testing.T) {
	if got := BuildLiveMP4Path(0, 0); got != "/live.mp4?channel=0&type=0&chrome=1" {
		t.Fatalf("BuildLiveMP4Path(0,0) = %q", got)
	}
	if got := BuildLiveMP4Path(2, 1); got != "/live.mp4?channel=2&type=1&chrome=1" {
		t.Fatalf("BuildLiveMP4Path(2,1) = %q", got)
	}
	if got := BuildLiveMP4Path(-3, 9); got != "/live.mp4?channel=0&type=2&chrome=1" {
		t.Fatalf("BuildLiveMP4Path(-3,9) = %q", got)
	}

	if got := BuildRTSPLivePath(true, 3, 1); got != "/rtsp/streaming?channel=3&subtype=1" {
		t.Fatalf("BuildRTSPLivePath NVR = %q", got)
	}
	if got := BuildRTSPLivePath(false, 1, 0); got != "/rtsp/streaming?channel=1&subtype=0" {
		t.Fatalf("BuildRTSPLivePath IPC = %q", got)
	}
	cred := testRealPlayCred()
	gotURL := BuildRTSPLiveURL("192.168.1.9", 8554, "admin", cred, true, 3, 0)
	wantURL := "rtsp://admin:" + cred + "@192.168.1.9:8554/rtsp/streaming?channel=3&subtype=0"
	if gotURL != wantURL {
		t.Fatalf("BuildRTSPLiveURL = %q, want %q", gotURL, wantURL)
	}
	noAuthURL := BuildRTSPLiveURL("192.168.1.10", 0, "", "", false, 0, 1)
	if noAuthURL != "rtsp://192.168.1.10:554/rtsp/streaming?channel=1&subtype=1" {
		t.Fatalf("BuildRTSPLiveURL default port = %q", noAuthURL)
	}
}

func TestOpenRealPlayH264AndG711AWithHeartbeatAndChannelInvariant(t *testing.T) {
	sps := []byte{0x67, 0x42, 0xC0, 0x1E, 0xD9, 0x00, 0xA0, 0x47, 0xFE, 0x6A}
	pps := []byte{0x68, 0xCE, 0x3C, 0x80}
	idr := append([]byte{0x65}, bytes.Repeat([]byte{0xAA}, 24)...)
	pSlice := append([]byte{0x41}, bytes.Repeat([]byte{0xBB}, 16)...)
	audioPCM := bytes.Repeat([]byte{0xD5}, 400)

	var stream bytes.Buffer
	stream.Write(buildTestInitFMP4("avc1", "avcC", buildTestAVCC(sps, pps), 1920, 1080, "alaw", 8000, 1))
	// Fragment 1: IDR WITHOUT inline SPS/PPS -> demuxer must inject SPS+PPS from avcC!
	stream.Write(buildTestSingleFragment(1, 1, 1000, 40, 0x02000000, packAVCCSample(idr), nil))
	// Fragment 2: Audio G.711A 400B
	stream.Write(buildTestSingleFragment(2, 2, 1020, 50, 0x02000000, audioPCM, nil))
	// Fragment 3: P-frame (0x01010000)
	stream.Write(buildTestSingleFragment(3, 1, 1040, 40, 0x01010000, packAVCCSample(pSlice), nil))

	cred := testRealPlayCred()
	mock := newMockLiveServer(t, false, "admin", cred, "", stream.Bytes(), true)
	defer mock.Close()

	opts := RealPlayOptions{
		Host:              mock.host,
		Port:              mock.port,
		User:              "admin",
		Timeout:           3 * time.Second,
		HeartbeatInterval: 35 * time.Millisecond,
		IsNVR:             true,
	}
	setRealPlayCred(&opts, cred)

	// Open with a short handshake context that we immediately cancel after OpenRealPlay returns!
	hsCtx, hsCancel := context.WithTimeout(context.Background(), 3*time.Second)
	sess, err := OpenRealPlay(hsCtx, opts, 2, 0) // CH3 = 0-based channel=2!
	hsCancel()
	if err != nil {
		t.Fatalf("OpenRealPlay failed: %v", err)
	}
	defer sess.Close()

	mock.mu.Lock()
	gotQuery := mock.lastQuery
	mock.mu.Unlock()
	if gotQuery != "channel=2&type=0&chrome=1" {
		t.Fatalf("expected 0-based channel invariant query channel=2&type=0&chrome=1, got %q", gotQuery)
	}

	readCtx, readCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer readCancel()

	// Frame 1: H.264 IDR with injected SPS + PPS
	f1, err := sess.ReadFrame(readCtx)
	if err != nil {
		t.Fatalf("ReadFrame 1: %v", err)
	}
	if f1.Kind != dahua.FrameVideo || f1.Codec != dahua.CodecH264 || !f1.IsKeyframe {
		t.Fatalf("frame 1 mismatch: kind=%v codec=%v key=%v", f1.Kind, f1.Codec, f1.IsKeyframe)
	}
	if f1.Width != 1920 || f1.Height != 1080 || f1.FPS != 25 || f1.TimestampMs != 1000 || f1.Channel != 2 {
		t.Fatalf("frame 1 meta mismatch: %dx%d@%dfps ts=%d ch=%d", f1.Width, f1.Height, f1.FPS, f1.TimestampMs, f1.Channel)
	}
	wantF1 := bytes.Join([][]byte{annexBStartCode, sps, annexBStartCode, pps, annexBStartCode, idr}, nil)
	if !bytes.Equal(f1.Payload, wantF1) {
		t.Fatalf("frame 1 Annex-B payload mismatch:\ngot  %x\nwant %x", f1.Payload, wantF1)
	}

	// Frame 2: G.711A audio
	f2, err := sess.ReadFrame(readCtx)
	if err != nil {
		t.Fatalf("ReadFrame 2: %v", err)
	}
	if f2.Kind != dahua.FrameAudio || f2.Codec != dahua.CodecG711A || f2.SampleRate != 8000 || f2.Channels != 1 || f2.TimestampMs != 1020 {
		t.Fatalf("frame 2 audio mismatch: %+v", f2)
	}
	if !bytes.Equal(f2.Payload, audioPCM) {
		t.Fatalf("frame 2 audio bytes mismatch (len=%d)", len(f2.Payload))
	}

	// Frame 3: H.264 P-frame
	f3, err := sess.ReadFrame(readCtx)
	if err != nil {
		t.Fatalf("ReadFrame 3: %v", err)
	}
	if f3.Kind != dahua.FrameVideo || f3.Codec != dahua.CodecH264 || f3.IsKeyframe || f3.TimestampMs != 1040 {
		t.Fatalf("frame 3 P-frame mismatch: kind=%v codec=%v key=%v ts=%d", f3.Kind, f3.Codec, f3.IsKeyframe, f3.TimestampMs)
	}
	wantF3 := append(append([]byte(nil), annexBStartCode...), pSlice...)
	if !bytes.Equal(f3.Payload, wantF3) {
		t.Fatalf("frame 3 Annex-B mismatch: got %x want %x", f3.Payload, wantF3)
	}

	if err := sess.MakeKeyFrame(); err != nil {
		t.Fatalf("MakeKeyFrame expected nil, got %v", err)
	}

	// Wait for at least one background Login/Heartbeat call.
	deadline := time.Now().Add(1 * time.Second)
	for time.Now().Before(deadline) && mock.heartbeats.Load() < 1 {
		time.Sleep(15 * time.Millisecond)
	}
	if mock.heartbeats.Load() < 1 {
		t.Fatalf("expected >=1 Login/Heartbeat keepalive call, got %d", mock.heartbeats.Load())
	}

	if err := sess.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	if mock.logouts.Load() != 1 {
		t.Fatalf("expected owned Client logout once, got %d", mock.logouts.Load())
	}
	if _, err := sess.ReadFrame(readCtx); !errors.Is(err, io.EOF) {
		t.Fatalf("ReadFrame after Close expected io.EOF, got %v", err)
	}
}

func TestOpenRealPlayH265AndG711UAndMultiSampleTRUN(t *testing.T) {
	vps := []byte{0x40, 0x01, 0x0C, 0x01, 0xFF, 0xFF}
	sps := []byte{0x42, 0x01, 0x01, 0x01, 0x60, 0x00}
	pps := []byte{0x44, 0x01, 0xC1, 0x72, 0xB4, 0x62}
	// HEVC IDR_W_RADL (nal_unit_type = 19 -> 19<<1 = 0x26) and TRAIL_R P-frame (type = 1 -> 0x02)
	idr := append([]byte{0x26, 0x01}, bytes.Repeat([]byte{0x55}, 20)...)
	trail := append([]byte{0x02, 0x01}, bytes.Repeat([]byte{0x66}, 14)...)
	ulawAudio := bytes.Repeat([]byte{0x7F}, 384)

	var stream bytes.Buffer
	stream.Write(buildTestInitFMP4("hvc1", "hvcC", buildTestHVCC(vps, sps, pps), 1280, 720, "ulaw", 8000, 1))
	// Multi-sample trun with 2 video frames (IDR + P-frame) in a single moof+mdat!
	stream.Write(buildTestMultiSampleFragment(
		1, 1, 5000,
		[][]byte{packAVCCSample(idr), packAVCCSample(trail)},
		[]uint32{40, 40},
		[]uint32{0x02000000, 0x01010000},
	))
	stream.Write(buildTestSingleFragment(2, 2, 5048, 48, 0x02000000, ulawAudio, nil))

	cred := testRealPlayCred()
	mock := newMockLiveServer(t, false, "admin", cred, "", stream.Bytes(), false)
	defer mock.Close()

	// Use Client.OpenRealPlay directly (ownsClient=false => Close must NOT log out parent client).
	cli := New(mock.host, mock.port, "admin", cred, 3*time.Second)
	defer cli.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	sess, err := cli.OpenRealPlay(ctx, 0, 1)
	if err != nil {
		t.Fatalf("Client.OpenRealPlay: %v", err)
	}

	mock.mu.Lock()
	q := mock.lastQuery
	mock.mu.Unlock()
	if q != "channel=0&type=1&chrome=1" {
		t.Fatalf("expected IPC query channel=0&type=1&chrome=1, got %q", q)
	}

	f1, err := sess.ReadFrame(ctx)
	if err != nil {
		t.Fatalf("ReadFrame H265 IDR: %v", err)
	}
	if f1.Kind != dahua.FrameVideo || f1.Codec != dahua.CodecH265 || !f1.IsKeyframe || f1.Width != 1280 || f1.Height != 720 || f1.TimestampMs != 5000 {
		t.Fatalf("H265 IDR mismatch: %+v", f1)
	}
	wantIDR := bytes.Join([][]byte{annexBStartCode, vps, annexBStartCode, sps, annexBStartCode, pps, annexBStartCode, idr}, nil)
	if !bytes.Equal(f1.Payload, wantIDR) {
		t.Fatalf("H265 IDR Annex-B mismatch")
	}

	f2, err := sess.ReadFrame(ctx)
	if err != nil {
		t.Fatalf("ReadFrame H265 P-frame: %v", err)
	}
	if f2.Kind != dahua.FrameVideo || f2.Codec != dahua.CodecH265 || f2.IsKeyframe || f2.TimestampMs != 5040 {
		t.Fatalf("H265 P-frame mismatch: kind=%v codec=%v key=%v ts=%d", f2.Kind, f2.Codec, f2.IsKeyframe, f2.TimestampMs)
	}

	f3, err := sess.ReadFrame(ctx)
	if err != nil {
		t.Fatalf("ReadFrame G711U: %v", err)
	}
	if f3.Kind != dahua.FrameAudio || f3.Codec != dahua.CodecG711U || f3.SampleRate != 8000 || !bytes.Equal(f3.Payload, ulawAudio) {
		t.Fatalf("G711U audio mismatch: kind=%v codec=%v sr=%d len=%d", f3.Kind, f3.Codec, f3.SampleRate, len(f3.Payload))
	}

	// Next read hits clean EOF after stream ends.
	if _, err := sess.ReadFrame(ctx); !errors.Is(err, io.EOF) {
		t.Fatalf("expected io.EOF at end of stream, got %v", err)
	}
	if err := sess.Close(); err != nil {
		t.Fatalf("sess.Close: %v", err)
	}
	if mock.logouts.Load() != 0 {
		t.Fatalf("Client.OpenRealPlay session Close must not logout parent Client, got %d logouts", mock.logouts.Load())
	}
}

func TestOpenRealPlayEncryptedFreeBoxesRSFmBCJK(t *testing.T) {
	kiRaw := make([]byte, 40)
	for i := range kiRaw {
		kiRaw[i] = byte(0x10 + i)
	}
	kiB64 := base64.RawURLEncoding.EncodeToString(kiRaw)

	sps := []byte{0x67, 0x42, 0xC0, 0x1E, 0xD9, 0x00, 0xA0, 0x47}
	pps := []byte{0x68, 0xCE, 0x3C, 0x80}

	// Non-16-aligned audio samples (37 bytes -> rem=5, encrypted tail [5:37]) for RSFmB & RSFmC.
	audioPlainB := bytes.Repeat([]byte{0xA1, 0xB2, 0xC3}, 13)[:37]
	audioPlainC := bytes.Repeat([]byte{0xD4, 0xE5, 0xF6}, 13)[:37]
	// >256-byte video samples for RSFmJ (AES-128 256B head) & RSFmK (AES-256 256B head).
	idrJ := append([]byte{0x65}, bytes.Repeat([]byte{0x33}, 280)...)
	idrK := append([]byte{0x65}, bytes.Repeat([]byte{0x44}, 280)...)
	sampleJ := packAVCCSample(idrJ)
	sampleK := packAVCCSample(idrK)

	iv1 := []byte{1, 2, 3, 4, 5, 6, 7, 8}
	iv2 := []byte{8, 7, 6, 5, 4, 3, 2, 1}
	iv3 := []byte{9, 9, 8, 8, 7, 7, 6, 6}
	iv4 := []byte{5, 5, 4, 4, 3, 3, 2, 2}

	var stream bytes.Buffer
	stream.Write(buildTestInitFMP4("avc1", "avcC", buildTestAVCC(sps, pps), 640, 360, "alaw", 8000, 1))
	stream.Write(buildTestSingleFragment(1, 2, 100, 40, 0x02000000, encryptTestSample(audioPlainB, "RSFmB", kiRaw, iv1), buildTestRSFreeBox("RSFmB", iv1)))
	stream.Write(buildTestSingleFragment(2, 2, 140, 40, 0x02000000, encryptTestSample(audioPlainC, "RSFmC", kiRaw, iv2), buildTestRSFreeBox("RSFmC", iv2)))
	stream.Write(buildTestSingleFragment(3, 1, 180, 40, 0x02000000, encryptTestSample(sampleJ, "RSFmJ", kiRaw, iv3), buildTestRSFreeBox("RSFmJ", iv3)))
	stream.Write(buildTestSingleFragment(4, 1, 220, 40, 0x02000000, encryptTestSample(sampleK, "RSFmK", kiRaw, iv4), buildTestRSFreeBox("RSFmK", iv4)))

	cred := testRealPlayCred()
	mock := newMockLiveServer(t, false, "admin", cred, kiB64, stream.Bytes(), false)
	defer mock.Close()

	opts := RealPlayOptions{
		Host:    mock.host,
		Port:    mock.port,
		User:    "admin",
		Timeout: 3 * time.Second,
	}
	setRealPlayCred(&opts, cred)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	sess, err := OpenRealPlay(ctx, opts, 0, 0)
	if err != nil {
		t.Fatalf("OpenRealPlay encrypted: %v", err)
	}
	defer sess.Close()

	fB, err := sess.ReadFrame(ctx)
	if err != nil || !bytes.Equal(fB.Payload, audioPlainB) {
		t.Fatalf("RSFmB decrypt failed: err=%v match=%v", err, bytes.Equal(fB.Payload, audioPlainB))
	}
	fC, err := sess.ReadFrame(ctx)
	if err != nil || !bytes.Equal(fC.Payload, audioPlainC) {
		t.Fatalf("RSFmC decrypt failed: err=%v match=%v", err, bytes.Equal(fC.Payload, audioPlainC))
	}
	fJ, err := sess.ReadFrame(ctx)
	wantJ := bytes.Join([][]byte{annexBStartCode, sps, annexBStartCode, pps, annexBStartCode, idrJ}, nil)
	if err != nil || !fJ.IsKeyframe || !bytes.Equal(fJ.Payload, wantJ) {
		t.Fatalf("RSFmJ decrypt failed: err=%v key=%v match=%v", err, fJ.IsKeyframe, bytes.Equal(fJ.Payload, wantJ))
	}
	fK, err := sess.ReadFrame(ctx)
	wantK := bytes.Join([][]byte{annexBStartCode, sps, annexBStartCode, pps, annexBStartCode, idrK}, nil)
	if err != nil || !fK.IsKeyframe || !bytes.Equal(fK.Payload, wantK) {
		t.Fatalf("RSFmK decrypt failed: err=%v key=%v match=%v", err, fK.IsKeyframe, bytes.Equal(fK.Payload, wantK))
	}

	// Without KI material, encrypted RSFmB box must return ErrEncryptedStream.
	mockNoKI := newMockLiveServer(t, false, "admin", cred, "", stream.Bytes(), false)
	defer mockNoKI.Close()
	optsNoKI := opts
	optsNoKI.Host = mockNoKI.host
	optsNoKI.Port = mockNoKI.port
	sessNoKI, err := OpenRealPlay(ctx, optsNoKI, 0, 0)
	if err != nil {
		t.Fatalf("OpenRealPlay no-KI: %v", err)
	}
	defer sessNoKI.Close()
	if _, err := sessNoKI.ReadFrame(ctx); !errors.Is(err, ErrEncryptedStream) {
		t.Fatalf("expected ErrEncryptedStream without KI, got %v", err)
	}
}

func TestOpenRealPlayHTTPSContextCancelAndRetry401(t *testing.T) {
	sps := []byte{0x67, 0x42, 0xC0, 0x1E, 0xD9, 0x00, 0xA0, 0x47}
	pps := []byte{0x68, 0xCE, 0x3C, 0x80}
	idr := append([]byte{0x65}, bytes.Repeat([]byte{0x77}, 16)...)

	var stream bytes.Buffer
	stream.Write(buildTestInitFMP4("avc1", "avcC", buildTestAVCC(sps, pps), 1280, 720, "", 0, 0))
	stream.Write(buildTestSingleFragment(1, 1, 0, 40, 0x02000000, packAVCCSample(idr), nil))

	cred := testRealPlayCred()
	mock := newMockLiveServer(t, true, "admin", cred, "", stream.Bytes(), true)
	mock.failFirst401.Store(true)
	defer mock.Close()

	opts := RealPlayOptions{
		Host:     mock.host,
		Port:     mock.port,
		UseHTTPS: true,
		User:     "admin",
		Timeout:  3 * time.Second,
	}
	setRealPlayCred(&opts, cred)

	sess, err := OpenRealPlay(context.Background(), opts, 0, 0)
	if err != nil {
		t.Fatalf("OpenRealPlay HTTPS with 401 retry failed: %v", err)
	}
	defer sess.Close()

	if mock.liveRequests.Load() != 2 {
		t.Fatalf("expected 2 /live.mp4 attempts (401 retry), got %d", mock.liveRequests.Load())
	}

	// First frame succeeds over HTTPS.
	f1, err := sess.ReadFrame(context.Background())
	if err != nil || !f1.IsKeyframe {
		t.Fatalf("ReadFrame HTTPS 1: err=%v key=%v", err, f1.IsKeyframe)
	}

	// Server holds connection open without more frames -> cancelling ReadFrame ctx must unblock immediately.
	rctx, rcancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer rcancel()
	start := time.Now()
	_, err = sess.ReadFrame(rctx)
	elapsed := time.Since(start)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded on stalled stream, got %v", err)
	}
	if elapsed > 1*time.Second {
		t.Fatalf("ReadFrame took too long to respect ctx cancel: %v", elapsed)
	}
}

func TestOpenRealPlay404ReturnsUnsupported(t *testing.T) {
	cred := testRealPlayCred()
	mock := newMockLiveServer(t, false, "admin", cred, "", nil, false)
	mock.liveStatus.Store(http.StatusNotFound)
	defer mock.Close()

	opts := RealPlayOptions{
		Host:    mock.host,
		Port:    mock.port,
		User:    "admin",
		Timeout: 2 * time.Second,
	}
	setRealPlayCred(&opts, cred)

	_, err := OpenRealPlay(context.Background(), opts, 0, 0)
	if !errors.Is(err, ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported on 404, got %v", err)
	}
}

func TestOpenRealPlayCloseRace(t *testing.T) {
	sps := []byte{0x67, 0x42, 0xC0, 0x1E, 0xD9, 0x00, 0xA0, 0x47}
	pps := []byte{0x68, 0xCE, 0x3C, 0x80}
	var stream bytes.Buffer
	stream.Write(buildTestInitFMP4("avc1", "avcC", buildTestAVCC(sps, pps), 640, 360, "", 0, 0))

	cred := testRealPlayCred()
	mock := newMockLiveServer(t, false, "admin", cred, "", stream.Bytes(), true)
	defer mock.Close()

	opts := RealPlayOptions{
		Host:              mock.host,
		Port:              mock.port,
		User:              "admin",
		Timeout:           3 * time.Second,
		HeartbeatInterval: 20 * time.Millisecond,
	}
	setRealPlayCred(&opts, cred)

	sess, err := OpenRealPlay(context.Background(), opts, 0, 0)
	if err != nil {
		t.Fatalf("OpenRealPlay: %v", err)
	}

	readErrCh := make(chan error, 1)
	go func() {
		_, rerr := sess.ReadFrame(context.Background())
		readErrCh <- rerr
	}()

	time.Sleep(45 * time.Millisecond)

	var wg sync.WaitGroup
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = sess.Close()
		}()
	}
	wg.Wait()

	select {
	case rerr := <-readErrCh:
		if !errors.Is(rerr, io.EOF) {
			t.Fatalf("expected io.EOF from ReadFrame interrupted by Close, got %v", rerr)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("ReadFrame did not unblock after Close")
	}
}

func TestFMP4DemuxerEdgeCases(t *testing.T) {
	// 1. Oversized box rejected safely without large allocation.
	var hugeHdr [8]byte
	binary.BigEndian.PutUint32(hugeHdr[0:4], uint32(maxFMP4BoxPayloadBytes+100))
	copy(hugeHdr[4:8], "mdat")
	if _, err := readFMP4Box(bytes.NewReader(hugeHdr[:])); err == nil {
		t.Fatalf("expected error for oversized box")
	}

	// 2. Unbounded box (size=0) rejected safely.
	var zeroHdr [8]byte
	copy(zeroHdr[4:8], "mdat")
	if _, err := readFMP4Box(bytes.NewReader(zeroHdr[:])); err == nil {
		t.Fatalf("expected error for size=0 box")
	}

	// 3. Large 64-bit timestamp scaling without overflow.
	ts90k := uint64(1700000000) * 90000 // ~1.53e14 (> math.MaxUint64/1000? no, test even larger)
	if got := scaleToMillis(ts90k, 90000); got != 1700000000000 {
		t.Fatalf("scaleToMillis(90k) = %d", got)
	}
	hugeTS := uint64(1)<<60 + 45000
	if got := scaleToMillis(hugeTS, 90000); got <= 0 {
		t.Fatalf("scaleToMillis huge overflowed: %d", got)
	}

	// 4. Inline SPS+PPS on IDR must not be duplicated, and 2-byte NALU lengths work.
	sps := []byte{0x67, 0x42, 0xC0, 0x1E}
	pps := []byte{0x68, 0xCE, 0x3C, 0x80}
	idr := []byte{0x65, 0x88, 0x84, 0x21}
	tr := &fmp4Track{
		codec:      dahua.CodecH264,
		nalLenSize: 2,
		sps:        [][]byte{sps},
		pps:        [][]byte{pps},
	}
	var sample2B []byte
	for _, nalu := range [][]byte{sps, pps, idr} {
		sample2B = binary.BigEndian.AppendUint16(sample2B, uint16(len(nalu)))
		sample2B = append(sample2B, nalu...)
	}
	annexB, hasIDR := convertSampleToAnnexB(sample2B, tr, true)
	if !hasIDR {
		t.Fatalf("expected hasIDR=true")
	}
	want := bytes.Join([][]byte{annexBStartCode, sps, annexBStartCode, pps, annexBStartCode, idr}, nil)
	if !bytes.Equal(annexB, want) {
		t.Fatalf("inline SPS/PPS duplicated or malformed:\ngot  %x\nwant %x", annexB, want)
	}

	// 5. Audio codecs mp4a (AAC) and sowt (PCM).
	for _, tc := range []struct {
		fourCC string
		want   dahua.CodecType
	}{
		{"mp4a", dahua.CodecAAC},
		{"sowt", dahua.CodecPCM},
		{"alaw", dahua.CodecG711A},
		{"ulaw", dahua.CodecG711U},
	} {
		initBytes := buildTestInitFMP4("avc3", "avcC", buildTestAVCC(sps, pps), 640, 360, tc.fourCC, 16000, 1)
		demux := newFMP4StreamDemuxer(0, "")
		br := bytes.NewReader(initBytes)
		for {
			box, err := readFMP4Box(br)
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				t.Fatalf("read init box for %s: %v", tc.fourCC, err)
			}
			if box.boxType == "moov" {
				if err := demux.parseMoov(box.payload); err != nil {
					t.Fatalf("parseMoov %s: %v", tc.fourCC, err)
				}
			}
		}
		if demux.tracks[1] == nil || demux.tracks[1].codec != dahua.CodecH264 {
			t.Fatalf("%s: expected H264 video track", tc.fourCC)
		}
		if demux.tracks[2] == nil || demux.tracks[2].codec != tc.want || demux.tracks[2].sampleRate != 16000 {
			t.Fatalf("%s: audio track mismatch: %+v", tc.fourCC, demux.tracks[2])
		}
	}
}

func TestLiveRaysharpRealPlay(t *testing.T) {
	host := strings.TrimSpace(os.Getenv("RAYSHARP_LIVE_HOST"))
	if host == "" {
		t.Skip("set RAYSHARP_LIVE_HOST to run read-only live Raysharp /live.mp4 verification")
	}
	port, _ := strconv.Atoi(os.Getenv("RAYSHARP_LIVE_PORT"))
	ch0, _ := strconv.Atoi(os.Getenv("RAYSHARP_LIVE_CH0"))
	st, _ := strconv.Atoi(os.Getenv("RAYSHARP_LIVE_STREAM"))
	user := os.Getenv("RAYSHARP_LIVE_USER")
	secret := os.Getenv("RAYSHARP_LIVE_SECRET")

	opts := RealPlayOptions{
		Host:    host,
		Port:    port,
		User:    user,
		Timeout: 8 * time.Second,
	}
	setRealPlayCred(&opts, secret)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	t0 := time.Now()
	sess, err := OpenRealPlay(ctx, opts, ch0, st)
	if err != nil {
		t.Fatalf("live OpenRealPlay(%s:%d ch0=%d st=%d) failed: %v", host, port, ch0, st, err)
	}
	defer sess.Close()
	openDur := time.Since(t0)

	var vFrames, aFrames, idrs int
	var firstIDRDur time.Duration
	var vCodec, aCodec dahua.CodecType
	var w, h, fps, sr int
	for i := 0; i < 40; i++ {
		f, err := sess.ReadFrame(ctx)
		if err != nil {
			t.Fatalf("live ReadFrame #%d failed: %v", i, err)
		}
		if f.Kind == dahua.FrameVideo {
			vFrames++
			vCodec = f.Codec
			w, h, fps = f.Width, f.Height, f.FPS
			if f.IsKeyframe {
				idrs++
				if firstIDRDur == 0 {
					firstIDRDur = time.Since(t0)
				}
			}
		} else if f.Kind == dahua.FrameAudio {
			aFrames++
			aCodec = f.Codec
			sr = f.SampleRate
		}
		if vFrames >= 15 && idrs >= 1 {
			break
		}
	}
	if vFrames == 0 || idrs == 0 {
		t.Fatalf("live stream produced no video IDR (v=%d idrs=%d a=%d)", vFrames, idrs, aFrames)
	}
	t.Logf("LIVE PASS %s:%d ch0=%d st=%d | open=%v firstIDR=%v | video=%s %dx%d@%dfps (v=%d idr=%d) | audio=%s %dHz (a=%d)",
		host, port, ch0, st, openDur.Round(time.Millisecond), firstIDRDur.Round(time.Millisecond),
		vCodec, w, h, fps, vFrames, idrs, aCodec, sr, aFrames)
}
