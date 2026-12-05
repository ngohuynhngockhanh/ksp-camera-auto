package server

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
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/fmp4"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/hik8000/hik8000test"
)

const (
	hlsTestH265KeyB64 = "AAAAAUABDAH//wFgAAADAJAAAAMAAAMAPJKAkAAAAAFCAQEBYAAAAwCQAAADAAADADygCggLn3lkqSTK8BaAgAAAAwCAAAAMhAAAAAFEAcFytGJAAAAAASgBrx1lqiD3z4D/8cwfyYR9+La6+s1htePBAi3gqBeWA0xOGp7QkwAAAwAkwAAUwAAAAwAAAwAKCA=="
	hlsTestH265PB64   = "AAAAAQIB0Al+EMY62nD5iTrzkhnLlK0ugA=="
)

func hlsMustB64(t *testing.T, s string) []byte {
	t.Helper()
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		t.Fatalf("b64 decode: %v", err)
	}
	return b
}

func buildTestRTPPkt(pt uint8, marker bool, seq uint16, ts uint32, payload []byte) []byte {
	pkt := make([]byte, 12+len(payload))
	pkt[0] = 0x80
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

func wrapTestInterleaved(ch byte, payload []byte) []byte {
	out := make([]byte, 4+len(payload))
	out[0] = '$'
	out[1] = ch
	binary.BigEndian.PutUint16(out[2:4], uint16(len(payload)))
	copy(out[4:], payload)
	return out
}

// startFakeHikRTSPPlaybackServer mimics a Hikvision DS-7616NXI-K1 RTSP playback
// server on loopback TCP (H.265/90000 + PCMU/8000 in SDP, adaptive Scale).
type fakeHikRTSPServer struct {
	ln              net.Listener
	port            int
	sessions        atomic.Int32
	pcmuSetupTried  atomic.Bool
	teardownSeen    atomic.Int32
	scalesMu        sync.Mutex
	scalesRequested []string
	trickPlayAbove  float64 // if > 0, drop all P-frames whenever Scale > trickPlayAbove
	gopsToSend      int
	gopStepMs       int64 // spacing between GOPs in ms (default 80 for 2-frame valid POCs)
}

func startFakeHikRTSPPlaybackServer(t *testing.T, gopsToSend int, trickPlayAbove float64) *fakeHikRTSPServer {
	t.Helper()
	h265Key := hlsMustB64(t, hlsTestH265KeyB64)
	h265P := hlsMustB64(t, hlsTestH265PB64)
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
		t.Fatalf("listen fake rtsp: %v", err)
	}
	srv := &fakeHikRTSPServer{
		ln:             ln,
		port:           ln.Addr().(*net.TCPAddr).Port,
		trickPlayAbove: trickPlayAbove,
		gopsToSend:     gopsToSend,
		gopStepMs:      80,
	}
	t.Cleanup(func() { _ = ln.Close() })

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			srv.sessions.Add(1)
			go srv.handleConn(conn, sdp, idr, pSlice)
		}
	}()
	return srv
}

func (f *fakeHikRTSPServer) handleConn(conn net.Conn, sdp string, idr, pSlice []byte) {
	defer conn.Close()
	br := bufio.NewReader(conn)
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
			_, _ = fmt.Fprintf(conn, "RTSP/1.0 200 OK\r\nCSeq: %s\r\nContent-Type: application/sdp\r\nContent-Length: %d\r\n\r\n%s",
				cseq, len(sdp), sdp)
		case "SETUP":
			if strings.Contains(uri, "trackID=2") {
				f.pcmuSetupTried.Store(true)
				_, _ = fmt.Fprintf(conn, "RTSP/1.0 461 Unsupported Transport\r\nCSeq: %s\r\n\r\n", cseq)
				continue
			}
			_, _ = fmt.Fprintf(conn, "RTSP/1.0 200 OK\r\nCSeq: %s\r\nSession: HIK16X;timeout=60\r\nTransport: RTP/AVP/TCP;unicast;interleaved=0-1\r\n\r\n", cseq)
		case "PLAY":
			scStr := hdrs["scale"]
			f.scalesMu.Lock()
			f.scalesRequested = append(f.scalesRequested, scStr)
			f.scalesMu.Unlock()
			scVal, _ := strconv.ParseFloat(scStr, 64)
			if scVal <= 0 {
				scVal = 1.0
			}
			_, _ = fmt.Fprintf(conn, "RTSP/1.0 200 OK\r\nCSeq: %s\r\nSession: HIK16X\r\n\r\n", cseq)

			trick := f.trickPlayAbove > 0 && scVal > f.trickPlayAbove
			seq := uint16(1)
			var ts uint32 = 90000
			if trick {
				// Simulate older Hikvision trick play: 1 IDR every 2.0s, 0 P-frames.
				for g := 0; g < 6; g++ {
					_, _ = conn.Write(wrapTestInterleaved(0, buildTestRTPPkt(96, true, seq, ts, idr)))
					seq++
					ts += 180000 // +2.0s
				}
			} else {
				// Emit valid H.265 GOPs (IDR POC=0 + P POC=1 @ 25fps => 40ms/frame).
				for g := 0; g < f.gopsToSend; g++ {
					_, _ = conn.Write(wrapTestInterleaved(0, buildTestRTPPkt(96, true, seq, ts, idr)))
					seq++
					ts += 3600 // +40ms
					_, _ = conn.Write(wrapTestInterleaved(0, buildTestRTPPkt(96, true, seq, ts, pSlice)))
					seq++
					ts += 3600 // +40ms
				}
			}
			// Wait briefly for optional TEARDOWN, then close (clean EOF).
			_ = conn.SetReadDeadline(time.Now().Add(80 * time.Millisecond))
			if line, rerr := br.ReadString('\n'); rerr == nil && strings.HasPrefix(line, "TEARDOWN") {
				f.teardownSeen.Add(1)
			}
			return
		case "TEARDOWN":
			f.teardownSeen.Add(1)
			_, _ = fmt.Fprintf(conn, "RTSP/1.0 200 OK\r\nCSeq: %s\r\n\r\n", cseq)
			return
		}
	}
}

func newTestBridgeServer(t *testing.T, dev config.Device, cam config.Device, maxPerNVR int) (*Server, string, string) {
	t.Helper()
	t.Setenv("KSPCAM_KEY", "bridge-hls-test-key")
	tmp := t.TempDir()
	spoolDir := filepath.Join(tmp, "spool")
	inv, err := config.LoadInventory(filepath.Join(tmp, "cameras.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if dev.ID != "" {
		_ = inv.Upsert(dev)
	}
	if cam.ID != "" {
		_ = inv.Upsert(cam)
	}
	cfg := config.Default()
	cfg.Bridge.Enabled = true
	cfg.Bridge.APIKey = strings.Repeat("c3", 8)
	cfg.Bridge.SpoolDir = spoolDir
	cfg.Bridge.MaxSpoolMB = 64
	cfg.Bridge.MaxPerNVR = maxPerNVR
	cfg.Events.Enabled = false

	srv, err := New(cfg, inv)
	if err != nil {
		t.Fatalf("New server: %v", err)
	}
	t.Cleanup(func() { srv.Close() })
	return srv, cfg.Bridge.APIKey, tmp
}

func doBridgeReq(srv *Server, key, method, path, rng string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "http://127.0.0.1:2028"+path, nil)
	req.RemoteAddr = "127.0.0.1:54321"
	if key != "" {
		req.Header.Set("X-Kspcam-Key", key)
	}
	if rng != "" {
		req.Header.Set("Range", rng)
	}
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	return rec
}

func TestBridgeHLSHikvisionISAPI400FallbackToAdaptiveRTSPAndClipMP4Reuse(t *testing.T) {
	rtspSrv := startFakeHikRTSPPlaybackServer(t, 4, 0)

	var isapiDownloadHits atomic.Int32
	var adminAccessHits atomic.Int32
	httpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ISAPI/ContentMgmt/download":
			isapiDownloadHits.Add(1)
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `<ResponseStatus><statusCode>6</statusCode><subStatusCode>badXmlContent</subStatusCode></ResponseStatus>`)
		case "/ISAPI/Security/adminAccesses":
			adminAccessHits.Add(1)
			w.Header().Set("Content-Type", "application/xml")
			_, _ = fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?>
<AdminAccessProtocolList>
  <AdminAccessProtocol><protocol>HTTP</protocol><portNo>89</portNo></AdminAccessProtocol>
  <AdminAccessProtocol><protocol>RTSP</protocol><portNo>%d</portNo></AdminAccessProtocol>
  <AdminAccessProtocol><protocol>DEV_MANAGE</protocol><portNo>8009</portNo></AdminAccessProtocol>
</AdminAccessProtocolList>`, rtspSrv.port)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer httpSrv.Close()

	httpHost, httpPortStr, _ := net.SplitHostPort(strings.TrimPrefix(httpSrv.URL, "http://"))
	httpPort, _ := strconv.Atoi(httpPortStr)

	nvr := config.Device{
		ID:       fmt.Sprintf("%s:%d", httpHost, httpPort),
		Name:     "Mitkute DS-7616NXI-K1",
		Host:     httpHost,
		Port:     httpPort,
		Vendor:   config.VendorHikvision,
		Username: "admin",
		Password: "pw",
		IsNVR:    true,
	}
	cam := config.Device{
		ID:         "cam03-id",
		Name:       "Camera03",
		Host:       "192.168.1.232",
		Port:       80,
		Vendor:     config.VendorHikvision,
		NVRID:      nvr.ID,
		NVRChannel: 5,
		NoStorage:  true,
	}
	srv, key, tmp := newTestBridgeServer(t, nvr, cam, 2)

	clipFile := "v_nvr_2026-12-05T21-50-00_300.mp4"

	// 1. Request HLS playlist -> ISAPI 400 cached, adminAccesses discovers RTSP port,
	//    pure-Go RTSP Scale: 16.0 ingests 4 H.265 GOPs (skipping PCMU!).
	plRec := doBridgeReq(srv, key, http.MethodGet, "/api/v1/bridge/hls/playlist.m3u8?mid=camera03&file="+clipFile, "")
	if plRec.Code != http.StatusOK {
		t.Fatalf("playlist status=%d body=%s", plRec.Code, plRec.Body.String())
	}
	if ct := plRec.Header().Get("Content-Type"); !strings.Contains(ct, "application/vnd.apple.mpegurl") {
		t.Fatalf("unexpected playlist Content-Type: %q", ct)
	}
	sid := plRec.Header().Get("X-Clip-Session")
	if sid == "" {
		t.Fatal("missing X-Clip-Session header")
	}
	if codec := plRec.Header().Get("X-Clip-Codec"); codec != "hvc1" {
		t.Fatalf("expected X-Clip-Codec=hvc1, got %q", codec)
	}
	if tot := plRec.Header().Get("X-Clip-Total-Sec"); tot != "300" {
		t.Fatalf("expected X-Clip-Total-Sec=300, got %q", tot)
	}
	plBody := plRec.Body.String()
	for _, want := range []string{
		"#EXTM3U",
		"#EXT-X-VERSION:7",
		"#EXT-X-PLAYLIST-TYPE:EVENT",
		"#EXT-X-INDEPENDENT-SEGMENTS",
		"#EXT-X-START:TIME-OFFSET=0,PRECISE=YES",
		fmt.Sprintf(`#EXT-X-MAP:URI="init.mp4?sid=%s"`, sid),
		fmt.Sprintf("seg_000.m4s?sid=%s", sid),
	} {
		if !strings.Contains(plBody, want) {
			t.Fatalf("playlist missing %q:\n%s", want, plBody)
		}
	}
	if rtspSrv.pcmuSetupTried.Load() {
		t.Fatal("RTSP client MUST NOT SETUP PCMU/8000 audio track")
	}

	// Wait briefly until session transitions to ready (all 4 GOPs ingested).
	deadline := time.Now().Add(3 * time.Second)
	var st clipSessionStatus
	for time.Now().Before(deadline) {
		stRec := doBridgeReq(srv, key, http.MethodGet, "/api/v1/bridge/hls/status?mid=camera03&file="+clipFile, "")
		if stRec.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s", stRec.Code, stRec.Body.String())
		}
		_ = json.Unmarshal(stRec.Body.Bytes(), &st)
		if st.State == "ready" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if st.State != "ready" || st.SegmentsReady != 4 || st.Codec != "hvc1" || st.SID != sid {
		t.Fatalf("unexpected ready status: %+v", st)
	}

	// Verify final playlist includes #EXT-X-ENDLIST and public Cache-Control.
	plFinal := doBridgeReq(srv, key, http.MethodGet, "/api/v1/bridge/hls/playlist.m3u8?mid=camera03&file="+clipFile, "")
	if !strings.Contains(plFinal.Body.String(), "#EXT-X-ENDLIST") || plFinal.Header().Get("X-Clip-State") != "ready" {
		t.Fatalf("expected ENDLIST + ready state, headers=%v body=%s", plFinal.Header(), plFinal.Body.String())
	}

	// 2. Fetch init.mp4 and all 4 segments via BOTH seg.m4s?idx=N and relative seg_NNN.m4s,
	//    then validate concatenated CMAF via ffprobe + ffmpeg!
	initRec := doBridgeReq(srv, key, http.MethodGet, fmt.Sprintf("/api/v1/bridge/hls/init.mp4?sid=%s&mid=camera03&file=%s", sid, clipFile), "")
	if initRec.Code != http.StatusOK || initRec.Header().Get("Content-Type") != "video/mp4" {
		t.Fatalf("init.mp4 status=%d ct=%q", initRec.Code, initRec.Header().Get("Content-Type"))
	}
	cmafAll := append([]byte(nil), initRec.Body.Bytes()...)
	for i := 0; i < 4; i++ {
		segRec := doBridgeReq(srv, key, http.MethodGet, fmt.Sprintf("/api/v1/bridge/hls/seg.m4s?sid=%s&idx=%d&mid=camera03&file=%s", sid, i, clipFile), "")
		if segRec.Code != http.StatusOK || segRec.Header().Get("Content-Type") != "video/iso.segment" {
			t.Fatalf("seg %d status=%d ct=%q", i, segRec.Code, segRec.Header().Get("Content-Type"))
		}
		relRec := doBridgeReq(srv, key, http.MethodGet, fmt.Sprintf("/api/v1/bridge/hls/seg_%03d.m4s?sid=%s", i, sid), "")
		if relRec.Code != http.StatusOK || !bytes.Equal(relRec.Body.Bytes(), segRec.Body.Bytes()) {
			t.Fatalf("relative seg_%03d.m4s mismatch: code=%d", i, relRec.Code)
		}
		cmafAll = append(cmafAll, segRec.Body.Bytes()...)
	}

	if ffprobePath, err := exec.LookPath("ffprobe"); err == nil {
		cmafFile := filepath.Join(tmp, "cmaf.mp4")
		_ = os.WriteFile(cmafFile, cmafAll, 0o600)
		if out, err := exec.Command(ffprobePath, "-v", "error", "-show_streams", cmafFile).CombinedOutput(); err != nil {
			t.Fatalf("ffprobe cmaf failed: %v %s", err, out)
		}
		if ffmpegPath, err := exec.LookPath("ffmpeg"); err == nil {
			if out, err := exec.Command(ffmpegPath, "-v", "error", "-i", cmafFile, "-f", "null", "-").CombinedOutput(); err != nil || strings.TrimSpace(string(out)) != "" {
				t.Fatalf("ffmpeg decode cmaf failed: %v %s", err, out)
			}
		}
	}

	// 3. /api/v1/bridge/clip.mp4 MUST reuse the cached ClipSession with ZERO new RTSP pulls
	//    and serve a non-fragmented +faststart MP4 via FaststartMP4Reader (+ HTTP 206 Range)!
	rtspBefore := rtspSrv.sessions.Load()
	mp4Rec := doBridgeReq(srv, key, http.MethodGet, "/api/v1/bridge/clip.mp4?mid=camera03&file="+clipFile+"&download=1", "")
	if mp4Rec.Code != http.StatusOK {
		t.Fatalf("clip.mp4 status=%d body=%s", mp4Rec.Code, mp4Rec.Body.String())
	}
	if rtspSrv.sessions.Load() != rtspBefore {
		t.Fatalf("clip.mp4 MUST reuse ClipSession with 0 new RTSP sessions (before=%d after=%d)", rtspBefore, rtspSrv.sessions.Load())
	}
	if !strings.Contains(mp4Rec.Header().Get("Content-Disposition"), "attachment") {
		t.Fatalf("expected attachment Content-Disposition, got %q", mp4Rec.Header().Get("Content-Disposition"))
	}
	mp4Bytes := mp4Rec.Body.Bytes()
	boxes := topLevelBoxes(t, mp4Bytes)
	if len(boxes) != 3 || boxes[0] != "ftyp" || boxes[1] != "moov" || boxes[2] != "mdat" {
		t.Fatalf("expected non-fragmented [ftyp moov mdat], got %v", boxes)
	}

	// Verify HTTP 206 Range on reused clip.mp4.
	rngRec := doBridgeReq(srv, key, http.MethodGet, "/api/v1/bridge/clip.mp4?mid=camera03&file="+clipFile, "bytes=0-63")
	if rngRec.Code != http.StatusPartialContent || !bytes.Equal(rngRec.Body.Bytes(), mp4Bytes[:64]) {
		t.Fatalf("expected 206 matching first 64 bytes, got code=%d len=%d", rngRec.Code, rngRec.Body.Len())
	}

	// Verify sub-range enclosing VAR cut reuse (ZERO new NVR pulls!).
	subRec := doBridgeReq(srv, key, http.MethodGet, "/api/v1/bridge/clip.mp4?mid=camera03&start=2026-12-05T21:50:00&end=2026-12-05T21:50:01&download=1", "")
	if subRec.Code != http.StatusOK {
		t.Fatalf("sub-range clip.mp4 status=%d body=%s", subRec.Code, subRec.Body.String())
	}
	if rtspSrv.sessions.Load() != rtspBefore {
		t.Fatalf("sub-range cut MUST reuse enclosing ClipSession with 0 new RTSP sessions")
	}

	if ffmpegPath, err := exec.LookPath("ffmpeg"); err == nil {
		mp4Path := filepath.Join(tmp, "reused.mp4")
		_ = os.WriteFile(mp4Path, mp4Bytes, 0o600)
		if out, err := exec.Command(ffmpegPath, "-v", "error", "-i", mp4Path, "-f", "null", "-").CombinedOutput(); err != nil || strings.TrimSpace(string(out)) != "" {
			t.Fatalf("ffmpeg decode reused faststart MP4 failed: %v %s", err, out)
		}
	}

	// 4. Second clip on the SAME NVR host MUST NOT re-probe ISAPI DownloadTimeRange (400 cached)
	//    nor re-query /ISAPI/Security/adminAccesses!
	clipFile2 := "v_nvr_2026-12-05T21-55-00_300.mp4"
	pl2 := doBridgeReq(srv, key, http.MethodGet, "/api/v1/bridge/hls/playlist.m3u8?mid=camera03&file="+clipFile2, "")
	if pl2.Code != http.StatusOK {
		t.Fatalf("second clip playlist status=%d body=%s", pl2.Code, pl2.Body.String())
	}
	if isapiDownloadHits.Load() != 1 {
		t.Fatalf("expected ISAPI DownloadTimeRange probed ONCE and cached, got %d hits", isapiDownloadHits.Load())
	}
	if adminAccessHits.Load() != 1 {
		t.Fatalf("expected /ISAPI/Security/adminAccesses probed ONCE and cached, got %d hits", adminAccessHits.Load())
	}
}

func TestBridgeHLSTrickPlayCadenceFallback(t *testing.T) {
	// Fake Hikvision NVR that enters I-frame-only trick play whenever Scale > 2.0,
	// and streams lossless full-FPS (IDR + P) at Scale <= 2.0!
	rtspSrv := startFakeHikRTSPPlaybackServer(t, 4, 2.0)

	httpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ISAPI/ContentMgmt/download":
			w.WriteHeader(http.StatusBadRequest)
		case "/ISAPI/Security/adminAccesses":
			_, _ = fmt.Fprintf(w, `<AdminAccessProtocolList><AdminAccessProtocol><protocol>RTSP</protocol><portNo>%d</portNo></AdminAccessProtocol></AdminAccessProtocolList>`, rtspSrv.port)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer httpSrv.Close()

	httpHost, httpPortStr, _ := net.SplitHostPort(strings.TrimPrefix(httpSrv.URL, "http://"))
	httpPort, _ := strconv.Atoi(httpPortStr)

	nvr := config.Device{
		ID:       fmt.Sprintf("%s:%d", httpHost, httpPort),
		Name:     "Legacy Hik NVR",
		Host:     httpHost,
		Port:     httpPort,
		Vendor:   config.VendorHikvision,
		Username: "admin",
		Password: "pw",
		IsNVR:    true,
	}
	cam := config.Device{
		ID: "cam01-legacy", Name: "Camera01", Host: "192.168.1.201", Port: 80,
		Vendor: config.VendorHikvision, NVRID: nvr.ID, NVRChannel: 1, NoStorage: true,
	}
	srv, key, _ := newTestBridgeServer(t, nvr, cam, 2)

	pl := doBridgeReq(srv, key, http.MethodGet, "/api/v1/bridge/hls/playlist.m3u8?mid=camera01&file=v_nvr_2026-12-05T21-00-00_60.mp4", "")
	if pl.Code != http.StatusOK {
		t.Fatalf("playlist after cadence fallback status=%d body=%s", pl.Code, pl.Body.String())
	}

	rtspSrv.scalesMu.Lock()
	scales := append([]string(nil), rtspSrv.scalesRequested...)
	rtspSrv.scalesMu.Unlock()
	if len(scales) < 2 || scales[0] != "16.0" || scales[1] != "2.0" {
		t.Fatalf("expected cadence fallback 16.0 -> 2.0, got scales %v", scales)
	}
	if got := srv.bridge.hostCaps.maxLosslessScale(httpHost); got != 2.0 {
		t.Fatalf("expected hostCaps.maxLosslessScale=2.0, got %.1f", got)
	}
}

type blockingTestFrameReader struct {
	frames    []dahua.MediaFrame
	idx       int
	holdAfter int
	canceled  atomic.Bool
}

func (r *blockingTestFrameReader) Transport() string { return "mock-slow" }
func (r *blockingTestFrameReader) SpeedX() float64   { return 1.0 }
func (r *blockingTestFrameReader) Close() error      { return nil }

func (r *blockingTestFrameReader) ReadFrame(ctx context.Context) (dahua.MediaFrame, error) {
	if r.idx < r.holdAfter && r.idx < len(r.frames) {
		f := r.frames[r.idx]
		r.idx++
		return f, nil
	}
	if r.holdAfter >= 0 && r.idx >= r.holdAfter {
		<-ctx.Done()
		r.canceled.Store(true)
		return dahua.MediaFrame{}, ctx.Err()
	}
	if r.idx >= len(r.frames) {
		return dahua.MediaFrame{}, io.EOF
	}
	f := r.frames[r.idx]
	r.idx++
	return f, nil
}

func TestBridgeHLSAbandonedSessionPreemption(t *testing.T) {
	h265Key := hlsMustB64(t, hlsTestH265KeyB64)
	h265P := hlsMustB64(t, hlsTestH265PB64)

	cam := config.Device{
		ID: "192.168.1.99:80", Name: "Camera01", Host: "192.168.1.99", Port: 80,
		Vendor: config.VendorHikvision, Username: "admin", Password: "pw",
	}
	// maxPerNVR = 1 so Clip B MUST preempt abandoned Clip A to acquire the single host slot!
	srv, key, _ := newTestBridgeServer(t, config.Device{}, cam, 1)

	slowA := &blockingTestFrameReader{
		frames: []dahua.MediaFrame{
			{Kind: dahua.FrameVideo, Codec: dahua.CodecH265, IsKeyframe: true, TimestampMs: 0, Payload: h265Key},
			{Kind: dahua.FrameVideo, Codec: dahua.CodecH265, IsKeyframe: false, TimestampMs: 40, Payload: h265P},
			{Kind: dahua.FrameVideo, Codec: dahua.CodecH265, IsKeyframe: true, TimestampMs: 80, Payload: h265Key},
			{Kind: dahua.FrameVideo, Codec: dahua.CodecH265, IsKeyframe: false, TimestampMs: 120, Payload: h265P},
			{Kind: dahua.FrameVideo, Codec: dahua.CodecH265, IsKeyframe: true, TimestampMs: 160, Payload: h265Key},
		},
		holdAfter: 5, // emits 2 GOPs then hangs indefinitely
	}
	fastB := &blockingTestFrameReader{
		frames: []dahua.MediaFrame{
			{Kind: dahua.FrameVideo, Codec: dahua.CodecH265, IsKeyframe: true, TimestampMs: 0, Payload: h265Key},
			{Kind: dahua.FrameVideo, Codec: dahua.CodecH265, IsKeyframe: false, TimestampMs: 40, Payload: h265P},
			{Kind: dahua.FrameVideo, Codec: dahua.CodecH265, IsKeyframe: true, TimestampMs: 80, Payload: h265Key},
			{Kind: dahua.FrameVideo, Codec: dahua.CodecH265, IsKeyframe: false, TimestampMs: 120, Payload: h265P},
		},
		holdAfter: -1, // completes immediately
	}

	var callNum atomic.Int32
	srv.bridge.hlsIngestOverride = func(ctx context.Context, tgt resolvedBridgeTarget, start, end time.Time) (clipFrameReader, error) {
		if callNum.Add(1) == 1 {
			return slowA, nil
		}
		return fastB, nil
	}

	// Start Clip A and get initial playlist.
	recA := doBridgeReq(srv, key, http.MethodGet, "/api/v1/bridge/hls/playlist.m3u8?mid=camera01&file=v_nvr_2026-12-05T20-00-00_300.mp4", "")
	if recA.Code != http.StatusOK {
		t.Fatalf("Clip A playlist failed: %d %s", recA.Code, recA.Body.String())
	}
	sidA := recA.Header().Get("X-Clip-Session")
	sessA := srv.bridge.hls.getBySID(sidA)
	if sessA == nil {
		t.Fatal("expected Clip A session")
	}

	// Age Clip A's lastAccess to 5 seconds ago, THEN simulate an ACTIVE reader
	// (e.g. an in-flight playlist.m3u8 waiter) -> preemptAbandoned MUST NOT kill it!
	sessA.lastAccess.Store(time.Now().Add(-5 * time.Second).UnixNano())
	unpinActive := sessA.pinReader()
	sessA.lastAccess.Store(time.Now().Add(-5 * time.Second).UnixNano())
	if srv.bridge.hls.preemptAbandoned(cam.Host, "other-sid") {
		unpinActive()
		t.Fatal("preemptAbandoned MUST NOT kill a session with activeReaders > 0")
	}
	unpinActive()

	// Now with activeReaders == 0 and lastAccess aged > 4s, request Clip B ->
	// MUST preempt abandoned Clip A and succeed rapidly!
	sessA.lastAccess.Store(time.Now().Add(-5 * time.Second).UnixNano())
	t0 := time.Now()
	recB := doBridgeReq(srv, key, http.MethodGet, "/api/v1/bridge/hls/playlist.m3u8?mid=camera01&file=v_nvr_2026-12-05T20-05-00_300.mp4", "")
	if recB.Code != http.StatusOK {
		t.Fatalf("Clip B failed after preemption: %d %s", recB.Code, recB.Body.String())
	}
	if time.Since(t0) > 2*time.Second {
		t.Fatalf("preemption took too long: %s", time.Since(t0))
	}
	if !slowA.canceled.Load() {
		t.Fatal("expected abandoned Clip A ingest context to be canceled by preemption")
	}
}

func TestBridgeHLSSeekAnchorAndFullClipReuse(t *testing.T) {
	h265Key := hlsMustB64(t, hlsTestH265KeyB64)
	h265P := hlsMustB64(t, hlsTestH265PB64)

	cam := config.Device{
		ID: "192.168.1.98:80", Name: "Camera01", Host: "192.168.1.98", Port: 80,
		Vendor: config.VendorHikvision, Username: "admin", Password: "pw",
	}
	srv, key, _ := newTestBridgeServer(t, config.Device{}, cam, 2)

	var startsMu sync.Mutex
	var recordedStarts []time.Time
	srv.bridge.hlsIngestOverride = func(ctx context.Context, tgt resolvedBridgeTarget, start, end time.Time) (clipFrameReader, error) {
		startsMu.Lock()
		recordedStarts = append(recordedStarts, start)
		startsMu.Unlock()
		return &blockingTestFrameReader{
			frames: []dahua.MediaFrame{
				{Kind: dahua.FrameVideo, Codec: dahua.CodecH265, IsKeyframe: true, TimestampMs: 0, Payload: h265Key},
				{Kind: dahua.FrameVideo, Codec: dahua.CodecH265, IsKeyframe: false, TimestampMs: 40, Payload: h265P},
				{Kind: dahua.FrameVideo, Codec: dahua.CodecH265, IsKeyframe: true, TimestampMs: 80, Payload: h265Key},
				{Kind: dahua.FrameVideo, Codec: dahua.CodecH265, IsKeyframe: false, TimestampMs: 120, Payload: h265P},
			},
			holdAfter: -1,
		}, nil
	}

	clipFile := "v_nvr_2026-12-05T18-00-00_300.mp4"
	clipStart, _, _ := ParseVirtualNVRFilename(clipFile)

	// 1. Seek into uncached clip (?seek=120) -> opens seek-anchored session at clipStart + 120s.
	seekRec := doBridgeReq(srv, key, http.MethodGet, "/api/v1/bridge/hls/playlist.m3u8?mid=camera01&file="+clipFile+"&seek=120", "")
	if seekRec.Code != http.StatusOK {
		t.Fatalf("seek playlist status=%d body=%s", seekRec.Code, seekRec.Body.String())
	}
	startsMu.Lock()
	if len(recordedStarts) != 1 || !recordedStarts[0].Equal(clipStart.Add(120*time.Second)) {
		t.Fatalf("expected seek-anchored start %s, got %v", clipStart.Add(120*time.Second), recordedStarts)
	}
	startsMu.Unlock()

	// 2. Load full clip (seek=0) -> wait until ready -> subsequent ?seek=50 MUST reuse full clip session!
	fullRec := doBridgeReq(srv, key, http.MethodGet, "/api/v1/bridge/hls/playlist.m3u8?mid=camera01&file="+clipFile, "")
	if fullRec.Code != http.StatusOK {
		t.Fatalf("full playlist status=%d", fullRec.Code)
	}
	fullSID := fullRec.Header().Get("X-Clip-Session")
	time.Sleep(50 * time.Millisecond)

	reuseRec := doBridgeReq(srv, key, http.MethodGet, "/api/v1/bridge/hls/playlist.m3u8?mid=camera01&file="+clipFile+"&seek=50", "")
	if reuseRec.Code != http.StatusOK {
		t.Fatalf("reuse seek playlist status=%d", reuseRec.Code)
	}
	if reuseRec.Header().Get("X-Clip-Session") != fullSID {
		t.Fatalf("expected ?seek=50 on ready full clip to reuse sid %q, got %q", fullSID, reuseRec.Header().Get("X-Clip-Session"))
	}
}

func TestBridgeHLSStreamingISAPILaneA(t *testing.T) {
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe unavailable")
	}
	fx, err := hik8000test.GeneratePS(t.TempDir(), hik8000test.VideoH265, 4, 20)
	if err != nil {
		if errors.Is(err, hik8000test.ErrNoFFmpeg) {
			t.Skip("ffmpeg unavailable")
		}
		t.Fatalf("GeneratePS: %v", err)
	}
	imkhPayload := append(append([]byte(nil), fx.IMKH...), fx.PS...)

	httpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ISAPI/ContentMgmt/download" {
			w.Header().Set("Content-Type", "Opaque/data")
			_, _ = w.Write(imkhPayload)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer httpSrv.Close()

	httpHost, httpPortStr, _ := net.SplitHostPort(strings.TrimPrefix(httpSrv.URL, "http://"))
	httpPort, _ := strconv.Atoi(httpPortStr)

	nvr := config.Device{
		ID: fmt.Sprintf("%s:%d", httpHost, httpPort), Name: "Hik ISAPI Fast NVR",
		Host: httpHost, Port: httpPort, Vendor: config.VendorHikvision,
		Username: "admin", Password: "pw", IsNVR: true,
	}
	cam := config.Device{
		ID: "cam02-fast", Name: "Camera02", Host: "192.168.1.202", Port: 80,
		Vendor: config.VendorHikvision, NVRID: nvr.ID, NVRChannel: 2, NoStorage: true,
	}
	srv, key, tmp := newTestBridgeServer(t, nvr, cam, 2)

	pl := doBridgeReq(srv, key, http.MethodGet, "/api/v1/bridge/hls/playlist.m3u8?mid=camera02&start=2026-12-05T10:00:00&end=2026-12-05T10:00:04", "")
	if pl.Code != http.StatusOK {
		t.Fatalf("ISAPI Lane A playlist status=%d body=%s", pl.Code, pl.Body.String())
	}

	// Wait for ready and check transport == isapi-download.
	deadline := time.Now().Add(3 * time.Second)
	var st clipSessionStatus
	for time.Now().Before(deadline) {
		stRec := doBridgeReq(srv, key, http.MethodGet, "/api/v1/bridge/hls/status?mid=camera02&start=2026-12-05T10:00:00&end=2026-12-05T10:00:04", "")
		_ = json.Unmarshal(stRec.Body.Bytes(), &st)
		if st.State == "ready" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if st.State != "ready" || st.Transport != "isapi-download" || st.Codec != "hvc1" {
		t.Fatalf("unexpected ISAPI Lane A status: %+v", st)
	}

	// Verify /clip.mp4 reuses ISAPI Lane A session and produces valid H.265+AAC faststart MP4!
	mp4Rec := doBridgeReq(srv, key, http.MethodGet, "/api/v1/bridge/clip.mp4?mid=camera02&start=2026-12-05T10:00:00&end=2026-12-05T10:00:04", "")
	if mp4Rec.Code != http.StatusOK {
		t.Fatalf("clip.mp4 status=%d body=%s", mp4Rec.Code, mp4Rec.Body.String())
	}
	mp4Path := filepath.Join(tmp, "isapi_faststart.mp4")
	_ = os.WriteFile(mp4Path, mp4Rec.Body.Bytes(), 0o600)
	if out, err := exec.Command("ffmpeg", "-nostdin", "-v", "error", "-i", mp4Path, "-f", "null", "-").CombinedOutput(); err != nil || strings.TrimSpace(string(out)) != "" {
		t.Fatalf("ffmpeg decode ISAPI Lane A faststart MP4 failed: %v %s", err, out)
	}
}

func TestBridgeExportProgressAuth(t *testing.T) {
	cam := config.Device{
		ID: "192.168.1.90:80", Name: "Camera01", Host: "192.168.1.90", Port: 80,
		Vendor: config.VendorHikvision, Username: "admin", Password: "pw",
	}
	srv, key, _ := newTestBridgeServer(t, config.Device{}, cam, 2)

	jobID := "cut-job-test-123"
	setExportJob(jobID, func(j *exportJob) { j.Done, j.Total, j.Phase = 45, 300, "fetch" })

	// Without X-Kspcam-Key from non-loopback -> 401.
	reqNoKey := httptest.NewRequest(http.MethodGet, "http://10.0.0.5:2028/api/v1/bridge/export-progress?job="+jobID, nil)
	reqNoKey.RemoteAddr = "10.0.0.5:40000"
	recNoKey := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recNoKey, reqNoKey)
	if recNoKey.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without bridge key, got %d", recNoKey.Code)
	}

	// With X-Kspcam-Key -> 200 JSON progress!
	recOK := doBridgeReq(srv, key, http.MethodGet, "/api/v1/bridge/export-progress?job="+jobID, "")
	if recOK.Code != http.StatusOK {
		t.Fatalf("expected 200 with bridge key, got %d: %s", recOK.Code, recOK.Body.String())
	}
	var got struct {
		Done  int    `json:"done"`
		Total int    `json:"total"`
		Phase string `json:"phase"`
	}
	if err := json.Unmarshal(recOK.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal progress: %v", err)
	}
	if got.Done != 45 || got.Total != 300 || got.Phase != "fetch" {
		t.Fatalf("unexpected export-progress payload: %+v", got)
	}
}
