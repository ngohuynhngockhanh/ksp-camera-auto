package livehub

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/fmp4"
)

func rsLiveTestSecret() string {
	return strings.Join([]string{"raysharp", "hub", "cred", "77"}, "-")
}

func setRaysharpSourceCred(opts *RaysharpSourceOptions, secret string) {
	opts.Password = secret
}

// --- Minimal self-contained fMP4 builder for livehub Raysharp tests ---

type rsTestBoxWriter struct {
	buf []byte
}

func (w *rsTestBoxWriter) start(t string) int {
	pos := len(w.buf)
	w.buf = append(w.buf, 0, 0, 0, 0)
	w.buf = append(w.buf, t...)
	return pos
}

func (w *rsTestBoxWriter) startFull(t string, ver byte, flags uint32) int {
	pos := w.start(t)
	w.u32((uint32(ver) << 24) | (flags & 0x00FFFFFF))
	return pos
}

func (w *rsTestBoxWriter) end(pos int) {
	binary.BigEndian.PutUint32(w.buf[pos:pos+4], uint32(len(w.buf)-pos))
}

func (w *rsTestBoxWriter) u16(v uint16)   { w.buf = binary.BigEndian.AppendUint16(w.buf, v) }
func (w *rsTestBoxWriter) u32(v uint32)   { w.buf = binary.BigEndian.AppendUint32(w.buf, v) }
func (w *rsTestBoxWriter) u64(v uint64)   { w.buf = binary.BigEndian.AppendUint64(w.buf, v) }
func (w *rsTestBoxWriter) str(s string)   { w.buf = append(w.buf, s...) }
func (w *rsTestBoxWriter) bytes(b []byte) { w.buf = append(w.buf, b...) }
func (w *rsTestBoxWriter) zeros(n int)    { w.buf = append(w.buf, make([]byte, n)...) }

func buildRaysharpTestStream(t *testing.T, audioPCM []byte) []byte {
	t.Helper()
	keyAnnexB, err := base64.StdEncoding.DecodeString(rtspTestH264KeyB64)
	if err != nil {
		t.Fatalf("decode H264 key fixture: %v", err)
	}
	pAnnexB, err := base64.StdEncoding.DecodeString(rtspTestH264PB64)
	if err != nil {
		t.Fatalf("decode H264 P fixture: %v", err)
	}
	sps, pps := fmp4.ExtractH264ParamSets(keyAnnexB)
	if len(sps) == 0 || len(pps) == 0 {
		t.Fatalf("fixture missing SPS/PPS")
	}
	var idrNALU []byte
	for _, nalu := range fmp4.SplitAnnexB(keyAnnexB) {
		if len(nalu) > 0 && (nalu[0]&0x1F) == 5 {
			idrNALU = nalu
			break
		}
	}
	pNALUs := fmp4.SplitAnnexB(pAnnexB)
	if len(idrNALU) == 0 || len(pNALUs) == 0 {
		t.Fatalf("fixture missing IDR or P NALU")
	}

	var avcC []byte
	avcC = append(avcC, 0x01, sps[1], sps[2], sps[3], 0xFF, 0xE1)
	avcC = binary.BigEndian.AppendUint16(avcC, uint16(len(sps)))
	avcC = append(avcC, sps...)
	avcC = append(avcC, 0x01)
	avcC = binary.BigEndian.AppendUint16(avcC, uint16(len(pps)))
	avcC = append(avcC, pps...)

	var w rsTestBoxWriter
	ftyp := w.start("ftyp")
	w.str("isom")
	w.u32(0x200)
	w.str("isom")
	w.str("iso5")
	w.end(ftyp)

	moov := w.start("moov")
	// Video track (trackID=1)
	vtrak := w.start("trak")
	vtkhd := w.startFull("tkhd", 0, 3)
	w.u32(0)
	w.u32(0)
	w.u32(1)
	w.u32(0)
	w.u32(0)
	w.zeros(8)
	w.zeros(8)
	w.zeros(36)
	w.u32(uint32(320) << 16)
	w.u32(uint32(240) << 16)
	w.end(vtkhd)
	vmdia := w.start("mdia")
	vmdhd := w.startFull("mdhd", 0, 0)
	w.u32(0)
	w.u32(0)
	w.u32(1000)
	w.u32(0)
	w.u16(0x55C4)
	w.u16(0)
	w.end(vmdhd)
	vhdlr := w.startFull("hdlr", 0, 0)
	w.u32(0)
	w.str("vide")
	w.zeros(12)
	w.str("Video\x00")
	w.end(vhdlr)
	vminf := w.start("minf")
	vstbl := w.start("stbl")
	vstsd := w.startFull("stsd", 0, 0)
	w.u32(1)
	avc1 := w.start("avc1")
	w.zeros(6)
	w.u16(1)
	w.zeros(16)
	w.u16(320)
	w.u16(240)
	w.u32(0x00480000)
	w.u32(0x00480000)
	w.u32(0)
	w.u16(1)
	w.zeros(32)
	w.u16(0x0018)
	w.u16(0xFFFF)
	avcCBox := w.start("avcC")
	w.bytes(avcC)
	w.end(avcCBox)
	w.end(avc1)
	w.end(vstsd)
	w.end(vstbl)
	w.end(vminf)
	w.end(vmdia)
	w.end(vtrak)

	// Audio track (trackID=2, alaw 8000Hz mono)
	atrak := w.start("trak")
	atkhd := w.startFull("tkhd", 0, 3)
	w.u32(0)
	w.u32(0)
	w.u32(2)
	w.u32(0)
	w.u32(0)
	w.zeros(8)
	w.zeros(8)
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
	w.str("Sound\x00")
	w.end(ahdlr)
	aminf := w.start("minf")
	astbl := w.start("stbl")
	astsd := w.startFull("stsd", 0, 0)
	w.u32(1)
	alaw := w.start("alaw")
	w.zeros(6)
	w.u16(1)
	w.zeros(8)
	w.u16(1)
	w.u16(16)
	w.u16(0)
	w.u16(0)
	w.u32(uint32(8000) << 16)
	w.end(alaw)
	w.end(astsd)
	w.end(astbl)
	w.end(aminf)
	w.end(amdia)
	w.end(atrak)
	w.end(moov)

	appendFrag := func(seq, trackID uint32, ts uint64, dur, flags uint32, sample []byte) {
		moof := w.start("moof")
		mfhd := w.startFull("mfhd", 0, 0)
		w.u32(seq)
		w.end(mfhd)
		traf := w.start("traf")
		tfhd := w.startFull("tfhd", 0, 0x020000)
		w.u32(trackID)
		w.end(tfhd)
		tfdt := w.startFull("tfdt", 1, 0)
		w.u64(ts)
		w.end(tfdt)
		trun := w.startFull("trun", 0, 0x000305)
		w.u32(1)
		offPos := len(w.buf)
		w.u32(0)
		w.u32(flags)
		w.u32(dur)
		w.u32(uint32(len(sample)))
		w.end(trun)
		w.end(traf)
		w.end(moof)
		binary.BigEndian.PutUint32(w.buf[offPos:offPos+4], uint32(len(w.buf)-moof)+8)
		mdat := w.start("mdat")
		w.bytes(sample)
		w.end(mdat)
	}

	packAVCC := func(nalus ...[]byte) []byte {
		var out []byte
		for _, n := range nalus {
			out = binary.BigEndian.AppendUint32(out, uint32(len(n)))
			out = append(out, n...)
		}
		return out
	}

	appendFrag(1, 1, 1000, 40, 0x02000000, packAVCC(idrNALU))
	appendFrag(2, 2, 1020, 40, 0x02000000, audioPCM)
	appendFrag(3, 1, 1040, 40, 0x01010000, packAVCC(pNALUs[0]))
	return w.buf
}

var rsDigestRe = regexp.MustCompile(`([a-zA-Z0-9_-]+)=(?:"([^"]*)"|([^,\s]+))`)

func rsSHA256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func startMockRaysharpHTTP(t *testing.T, user, secret string, liveStatus int, streamBytes []byte) (string, int, *string, *sync.Mutex, func()) {
	t.Helper()
	var (
		mu        sync.Mutex
		lastQuery string
	)
	cookie := "session_80=cafebabe0011223344"
	csrf := "rs_csrf_token_livehub"
	doneCh := make(chan struct{})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/API/Web/Login":
			auth := r.Header.Get("Authorization")
			if auth == "" {
				w.Header().Set("WWW-Authenticate", `Digest realm="device",nonce="livehubnonce",qop="auth",algorithm="SHA-256"`)
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			params := map[string]string{}
			for _, m := range rsDigestRe.FindAllStringSubmatch(auth, -1) {
				v := m[2]
				if v == "" {
					v = m[3]
				}
				params[strings.ToLower(m[1])] = v
			}
			ha1 := rsSHA256Hex(user + ":device:" + secret)
			ha2 := rsSHA256Hex("POST:/API/Web/Login")
			want := rsSHA256Hex(ha1 + ":livehubnonce:" + params["nc"] + ":" + params["cnonce"] + ":auth:" + ha2)
			if params["response"] != want {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Header().Set("Set-Cookie", cookie+";HttpOnly;path=/")
			w.Header().Set("X-csrftoken", csrf)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"result":"success","device_type":"N10256N","data":{}}`))

		case "/API/Login/Heartbeat", "/API/Web/Logout":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"result":"success","data":{}}`))

		case "/live.mp4":
			if !strings.Contains(r.Header.Get("Cookie"), cookie) || r.Header.Get("X-csrftoken") != csrf {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			mu.Lock()
			lastQuery = r.URL.RawQuery
			mu.Unlock()
			if liveStatus != http.StatusOK {
				w.WriteHeader(liveStatus)
				_, _ = w.Write([]byte("unsupported"))
				return
			}
			w.Header().Set("Content-Type", "video/mp4")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(streamBytes)
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			select {
			case <-r.Context().Done():
			case <-doneCh:
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))

	host, portStr, err := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	if err != nil {
		t.Fatalf("split http addr: %v", err)
	}
	port, _ := strconv.Atoi(portStr)
	return host, port, &lastQuery, &mu, func() {
		close(doneCh)
		srv.Close()
	}
}

func startMockRaysharpRTSP(t *testing.T) (string, int, *string, *sync.Mutex, func()) {
	t.Helper()
	keyAnnexB, err := base64.StdEncoding.DecodeString(rtspTestH264KeyB64)
	if err != nil {
		t.Fatalf("decode H264 key fixture: %v", err)
	}
	sps, pps := fmp4.ExtractH264ParamSets(keyAnnexB)
	var idrNALU []byte
	for _, nalu := range fmp4.SplitAnnexB(keyAnnexB) {
		if len(nalu) > 0 && (nalu[0]&0x1F) == 5 {
			idrNALU = nalu
			break
		}
	}
	sdp := fmt.Sprintf(
		"v=0\r\no=- 0 0 IN IP4 127.0.0.1\r\ns=Raysharp\r\nt=0 0\r\n"+
			"m=video 0 RTP/AVP 96\r\na=rtpmap:96 H264/90000\r\n"+
			"a=fmtp:96 packetization-mode=1;sprop-parameter-sets=%s,%s\r\n"+
			"a=control:track1\r\n",
		base64.StdEncoding.EncodeToString(sps),
		base64.StdEncoding.EncodeToString(pps),
	)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("rtsp listen: %v", err)
	}
	var (
		mu          sync.Mutex
		describeURI string
		closed      atomic.Bool
	)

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
					reqLine, err := br.ReadString('\n')
					if err != nil {
						return
					}
					parts := strings.Fields(strings.TrimSpace(reqLine))
					if len(parts) < 2 {
						return
					}
					method, uri := parts[0], parts[1]
					cseq := "1"
					for {
						line, err := br.ReadString('\n')
						if err != nil {
							return
						}
						line = strings.TrimSpace(line)
						if line == "" {
							break
						}
						if k, v, ok := strings.Cut(line, ":"); ok && strings.EqualFold(strings.TrimSpace(k), "CSeq") {
							cseq = strings.TrimSpace(v)
						}
					}

					switch method {
					case "DESCRIBE":
						mu.Lock()
						describeURI = uri
						mu.Unlock()
						resp := fmt.Sprintf(
							"RTSP/1.0 200 OK\r\nCSeq: %s\r\nContent-Type: application/sdp\r\nContent-Length: %d\r\n\r\n%s",
							cseq, len(sdp), sdp,
						)
						_, _ = c.Write([]byte(resp))
					case "SETUP":
						resp := fmt.Sprintf(
							"RTSP/1.0 200 OK\r\nCSeq: %s\r\nSession: RS12345;timeout=60\r\nTransport: RTP/AVP/TCP;unicast;interleaved=0-1\r\n\r\n",
							cseq,
						)
						_, _ = c.Write([]byte(resp))
					case "PLAY":
						resp := fmt.Sprintf("RTSP/1.0 200 OK\r\nCSeq: %s\r\nSession: RS12345\r\n\r\n", cseq)
						_, _ = c.Write([]byte(resp))
						pkt := buildTestRTP(96, true, 1, 90000, makeH264STAPA(sps, pps, idrNALU))
						_, _ = c.Write(wrapInterleaved(0, pkt))
						// Keep socket alive until client sends TEARDOWN or disconnects.
					case "OPTIONS":
						resp := fmt.Sprintf("RTSP/1.0 200 OK\r\nCSeq: %s\r\nSession: RS12345\r\n\r\n", cseq)
						_, _ = c.Write([]byte(resp))
					case "TEARDOWN":
						resp := fmt.Sprintf("RTSP/1.0 200 OK\r\nCSeq: %s\r\n\r\n", cseq)
						_, _ = c.Write([]byte(resp))
						return
					default:
						if closed.Load() {
							return
						}
					}
				}
			}(conn)
		}
	}()

	host, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(portStr)
	return host, port, &describeURI, &mu, func() {
		closed.Store(true)
		_ = ln.Close()
	}
}

func TestNewRaysharpSourceNativeFMP4AndHubFanOut(t *testing.T) {
	audioPCM := bytes.Repeat([]byte{0xD5}, 320)
	streamBytes := buildRaysharpTestStream(t, audioPCM)
	secret := rsLiveTestSecret()

	host, httpPort, lastQuery, queryMu, stopHTTP := startMockRaysharpHTTP(t, "admin", secret, http.StatusOK, streamBytes)
	defer stopHTTP()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	opts := RaysharpSourceOptions{
		Host:     host,
		Port:     httpPort,
		RTSPPort: 1, // deliberately unreachable to prove native /live.mp4 is used
		User:     "admin",
		Channel:  2, // 0-based CH3
		Stream:   1, // Sub stream
		IsNVR:    true,
		Timeout:  3 * time.Second,
	}
	setRaysharpSourceCred(&opts, secret)

	// 1. Direct StreamSource check.
	src, err := NewRaysharpSource(ctx, opts)
	if err != nil {
		t.Fatalf("NewRaysharpSource primary fMP4 failed: %v", err)
	}
	rsSrc, ok := src.(interface{ Transport() string })
	if !ok || rsSrc.Transport() != RaysharpTransportFMP4 {
		t.Fatalf("expected transport %q, got %v", RaysharpTransportFMP4, rsSrc)
	}

	queryMu.Lock()
	gotQ := *lastQuery
	queryMu.Unlock()
	if gotQ != "channel=2&type=1&chrome=1" {
		t.Fatalf("expected 0-based /live.mp4 query channel=2&type=1&chrome=1, got %q", gotQ)
	}

	f0, err := src.ReadFrame(ctx)
	if err != nil {
		t.Fatalf("ReadFrame video IDR: %v", err)
	}
	if f0.Kind != dahua.FrameVideo || f0.Codec != dahua.CodecH264 || !f0.IsKeyframe {
		t.Fatalf("unexpected IDR frame: kind=%v codec=%v key=%v", f0.Kind, f0.Codec, f0.IsKeyframe)
	}
	f1, err := src.ReadFrame(ctx)
	if err != nil {
		t.Fatalf("ReadFrame audio: %v", err)
	}
	if f1.Kind != dahua.FrameAudio || f1.Codec != dahua.CodecG711A || !bytes.Equal(f1.Payload, audioPCM) {
		t.Fatalf("unexpected audio frame: kind=%v codec=%v len=%d", f1.Kind, f1.Codec, len(f1.Payload))
	}
	f2, err := src.ReadFrame(ctx)
	if err != nil {
		t.Fatalf("ReadFrame P-frame: %v", err)
	}
	if f2.Kind != dahua.FrameVideo || f2.IsKeyframe {
		t.Fatalf("unexpected P-frame: kind=%v key=%v", f2.Kind, f2.IsKeyframe)
	}
	if err := src.MakeKeyFrame(); err != nil {
		t.Fatalf("MakeKeyFrame expected nil, got %v", err)
	}
	if err := src.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}

	// 2. Full Hub fMP4 fan-out integration (0x01 Init + 0x02 Chunk + 0x03 G.711A).
	hub := New(func(ctx context.Context, key StreamKey) (StreamSource, error) {
		o := opts
		o.Channel = key.Channel
		o.Stream = key.Stream
		return NewRaysharpSource(ctx, o)
	}, Config{IdleGrace: 50 * time.Millisecond})
	defer hub.Close()

	sub, err := hub.Subscribe(ctx, StreamKey{DeviceID: "rs-nvr-9", Channel: 2, Stream: 1}, ModeFMP4)
	if err != nil {
		t.Fatalf("Hub.Subscribe: %v", err)
	}
	defer sub.Close()

	var sawInit, sawChunk, sawG711A bool
	waitEnd := time.Now().Add(3 * time.Second)
	for !(sawInit && sawChunk && sawG711A) && time.Now().Before(waitEnd) {
		select {
		case pkt, ok := <-sub.Packets():
			if !ok {
				t.Fatalf("viewer closed early (init=%v chunk=%v g711a=%v)", sawInit, sawChunk, sawG711A)
			}
			if pkt.IsText || len(pkt.Payload) == 0 {
				continue
			}
			switch pkt.Payload[0] {
			case TagFMP4Init:
				sawInit = true
			case TagFMP4Chunk:
				sawChunk = true
			case TagG711A:
				sawG711A = true
			}
		case <-time.After(500 * time.Millisecond):
			t.Fatalf("timed out waiting for Hub packets (init=%v chunk=%v g711a=%v)", sawInit, sawChunk, sawG711A)
		}
	}
}

func TestNewRaysharpSourceFallbackToRTSPOn404AndRefused(t *testing.T) {
	secret := rsLiveTestSecret()

	rtspHost, rtspPort, descURI, descMu, stopRTSP := startMockRaysharpRTSP(t)
	defer stopRTSP()

	// Case A: /live.mp4 returns HTTP 404 -> automatic fallback to RTSP with 1-based NVR channel.
	httpHost, httpPort, _, _, stopHTTP404 := startMockRaysharpHTTP(t, "admin", secret, http.StatusNotFound, nil)
	defer stopHTTP404()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	opts := RaysharpSourceOptions{
		Host:     httpHost,
		Port:     httpPort,
		RTSPPort: rtspPort,
		User:     "admin",
		Channel:  2, // 0-based CH3 -> RTSP must request 1-based channel=3!
		Stream:   1,
		IsNVR:    true,
		Timeout:  2 * time.Second,
	}
	setRaysharpSourceCred(&opts, secret)

	src, err := NewRaysharpSource(ctx, opts)
	if err != nil {
		t.Fatalf("NewRaysharpSource 404 fallback failed: %v", err)
	}
	defer src.Close()

	if tr := src.(interface{ Transport() string }).Transport(); tr != RaysharpTransportRTSP {
		t.Fatalf("expected fallback transport %q, got %q", RaysharpTransportRTSP, tr)
	}

	descMu.Lock()
	gotDesc := *descURI
	descMu.Unlock()
	if !strings.HasSuffix(gotDesc, "/rtsp/streaming?channel=3&subtype=1") {
		t.Fatalf("expected 1-based RTSP DESCRIBE /rtsp/streaming?channel=3&subtype=1, got %q", gotDesc)
	}

	frame, err := src.ReadFrame(ctx)
	if err != nil {
		t.Fatalf("ReadFrame from RTSP fallback: %v", err)
	}
	if frame.Kind != dahua.FrameVideo || frame.Codec != dahua.CodecH264 || !frame.IsKeyframe {
		t.Fatalf("unexpected RTSP fallback frame: kind=%v codec=%v key=%v", frame.Kind, frame.Codec, frame.IsKeyframe)
	}
	_ = src.Close()

	// Case B: HTTP port refused -> automatic fallback to RTSP.
	closedLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("temp listen: %v", err)
	}
	_, deadPortStr, _ := net.SplitHostPort(closedLn.Addr().String())
	deadPort, _ := strconv.Atoi(deadPortStr)
	_ = closedLn.Close()

	optsRefused := opts
	optsRefused.Host = rtspHost
	optsRefused.Port = deadPort
	optsRefused.Channel = 0
	optsRefused.Stream = 0
	optsRefused.IsNVR = false

	srcRefused, err := NewRaysharpSource(ctx, optsRefused)
	if err != nil {
		t.Fatalf("NewRaysharpSource refused-port fallback failed: %v", err)
	}
	defer srcRefused.Close()

	if tr := srcRefused.(interface{ Transport() string }).Transport(); tr != RaysharpTransportRTSP {
		t.Fatalf("expected fallback transport %q on refused HTTP port, got %q", RaysharpTransportRTSP, tr)
	}

	descMu.Lock()
	gotDescIPC := *descURI
	descMu.Unlock()
	if !strings.HasSuffix(gotDescIPC, "/rtsp/streaming?channel=1&subtype=0") {
		t.Fatalf("expected IPC RTSP DESCRIBE /rtsp/streaming?channel=1&subtype=0, got %q", gotDescIPC)
	}

	// Case C: Pre-cancelled context aborts immediately without dialing.
	canceledCtx, cCancel := context.WithCancel(context.Background())
	cCancel()
	if _, err := NewRaysharpSource(canceledCtx, optsRefused); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}
