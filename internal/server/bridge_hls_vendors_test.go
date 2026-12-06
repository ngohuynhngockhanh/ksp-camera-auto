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

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/camera"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/fmp4"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/hik8000"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/hik8000/hik8000test"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/livehub"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/xiongmai"
)

func buildTestSofiaPacket(sessID, seq uint32, msgID uint16, body []byte) []byte {
	pkt := make([]byte, 20+len(body))
	pkt[0] = 0xFF
	pkt[1] = 0x01
	binary.LittleEndian.PutUint32(pkt[4:8], sessID)
	binary.LittleEndian.PutUint32(pkt[8:12], seq)
	binary.LittleEndian.PutUint16(pkt[14:16], msgID)
	binary.LittleEndian.PutUint32(pkt[16:20], uint32(len(body)))
	copy(pkt[20:], body)
	return pkt
}

func makeTestXMIFramePkt(tm time.Time, fps byte, nal []byte) []byte {
	hdr := make([]byte, 16)
	copy(hdr[:4], []byte{0x00, 0x00, 0x01, 0xFC})
	hdr[4] = 0x02
	hdr[5] = fps
	binary.LittleEndian.PutUint32(hdr[8:12], xiongmai.EncodeXMTimestamp(tm))
	binary.LittleEndian.PutUint32(hdr[12:16], uint32(len(nal)))
	return append(hdr, nal...)
}

func makeTestXMPFramePkt(nal []byte) []byte {
	hdr := make([]byte, 8)
	copy(hdr[:4], []byte{0x00, 0x00, 0x01, 0xFD})
	binary.LittleEndian.PutUint32(hdr[4:8], uint32(len(nal)))
	return append(hdr, nal...)
}

func TestBridgeHLSXiongmaiPureGoInstantPlayback(t *testing.T) {
	h265Key := hlsMustB64(t, hlsTestH265KeyB64)
	h265P := hlsMustB64(t, hlsTestH265PB64)

	t0 := time.Date(2026, 12, 5, 16, 0, 0, 0, time.Local)
	t1 := t0.Add(2 * time.Second)
	t2 := t0.Add(4 * time.Second)

	var xmWire bytes.Buffer
	xmWire.Write(makeTestXMIFramePkt(t0, 25, h265Key))
	xmWire.Write(makeTestXMPFramePkt(h265P))
	xmWire.Write(makeTestXMIFramePkt(t1, 25, h265Key))
	xmWire.Write(makeTestXMPFramePkt(h265P))
	xmWire.Write(makeTestXMIFramePkt(t2.Add(time.Second), 25, h265Key))

	// Spin up an HTTP CGI + RFC6455 WebSocket mock Xiongmai NVR (matching Dragon Billiards 77.88.204.2 :80).
	var wsHits atomic.Int32
	var wsConnMu sync.Mutex
	var activeWS net.Conn
	httpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/cgi-bin/resetpwd.cgi":
			w.WriteHeader(http.StatusNotFound)
		case "/cgi-bin/login.cgi":
			body, _ := io.ReadAll(r.Body)
			if bytes.Contains(body, []byte(`"GetSalt"`)) {
				_, _ = io.WriteString(w, `{"Ret":100,"Salt":"SALT123","LoginEncryptionType":"MD5_8","DataEncryptionType":"Plain"}`)
				return
			}
			_, _ = io.WriteString(w, `{"Ret":100,"SessionID":"0x00000042","ChannelNum":16}`)
		case "/cgi-bin/opdev.cgi":
			rsp, _ := json.Marshal(map[string]any{
				"Ret": 100,
				"OPFileQuery": []map[string]any{{
					"FileName":   "/idea0/2026-12-05/001/16.00.00-17.00.00[R][@0][0].h264",
					"BeginTime":  t0.Format("2006-01-02 15:04:05"),
					"EndTime":    t0.Add(time.Hour).Format("2006-01-02 15:04:05"),
					"FileLength": "0x00000200",
				}},
			})
			_, _ = w.Write(rsp)
		case "/websocket-bin/Type=HttpPlayBack":
			wsHits.Add(1)
			hj, ok := w.(http.Hijacker)
			if !ok {
				http.Error(w, "no hijack", http.StatusInternalServerError)
				return
			}
			conn, rw, err := hj.Hijack()
			if err != nil {
				return
			}
			_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: dummy\r\n\r\n")
			// Send initial text frame: {"Ret":100,"State":"Begin"}
			beginMsg := []byte(`{"Ret":100,"State":"Begin"}`)
			_, _ = rw.Write(append([]byte{0x81, byte(len(beginMsg))}, beginMsg...))
			_ = rw.Flush()
			wsConnMu.Lock()
			activeWS = conn
			wsConnMu.Unlock()
		case "/cgi-bin/websocket.cgi":
			_, _ = io.WriteString(w, `{"Ret":100}`)
			go func() {
				wsConnMu.Lock()
				c := activeWS
				wsConnMu.Unlock()
				if c == nil {
					return
				}
				raw := xmWire.Bytes()
				writeBin := func(p []byte) {
					var hdr []byte
					if len(p) < 126 {
						hdr = []byte{0x82, byte(len(p))}
					} else {
						hdr = []byte{0x82, 126, byte(len(p) >> 8), byte(len(p))}
					}
					_, _ = c.Write(append(hdr, p...))
				}
				writeBin(raw[:len(raw)/2])
				writeBin(raw[len(raw)/2:])
				endMsg := []byte(`{"Ret":100,"State":"End"}`)
				_, _ = c.Write(append([]byte{0x81, byte(len(endMsg))}, endMsg...))
				_ = c.Close()
			}()
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer httpSrv.Close()

	httpHost, httpPortStr, _ := net.SplitHostPort(strings.TrimPrefix(httpSrv.URL, "http://"))
	httpPort, _ := strconv.Atoi(httpPortStr)

	nvr := config.Device{
		ID:       fmt.Sprintf("%s:%d", httpHost, httpPort),
		Name:     "Dragon Xiongmai NVR",
		Host:     httpHost,
		Port:     httpPort,
		Vendor:   config.VendorXiongmai,
		Username: "admin",
		Password: "pw",
		IsNVR:    true,
	}
	cam := config.Device{
		ID: "xm-cam01", Name: "Camera01", Host: "192.168.1.93", Port: 80,
		Vendor: config.VendorXiongmai, NVRID: nvr.ID, NVRChannel: 1, NoStorage: true,
	}
	srv, key, tmp := newTestBridgeServer(t, nvr, cam, 2)

	plRec := doBridgeReq(srv, key, http.MethodGet,
		"/api/v1/bridge/hls/playlist.m3u8?mid=camera01&start=2026-12-05T16:00:00&end=2026-12-05T16:00:04", "")
	if plRec.Code != http.StatusOK {
		t.Fatalf("Xiongmai HLS playlist status=%d body=%s", plRec.Code, plRec.Body.String())
	}
	if codec := plRec.Header().Get("X-Clip-Codec"); codec != "hvc1" {
		t.Fatalf("Xiongmai X-Clip-Codec = %q, want hvc1", codec)
	}

	// Wait until session finishes cleanly.
	deadline := time.Now().Add(3 * time.Second)
	var st clipSessionStatus
	for time.Now().Before(deadline) {
		stRec := doBridgeReq(srv, key, http.MethodGet,
			"/api/v1/bridge/hls/status?mid=camera01&start=2026-12-05T16:00:00&end=2026-12-05T16:00:04", "")
		_ = json.Unmarshal(stRec.Body.Bytes(), &st)
		if st.State == "ready" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if st.State != "ready" || st.SegmentsReady != 2 || st.Transport != "xiongmai-http-cgi" {
		t.Fatalf("unexpected Xiongmai session status: %+v", st)
	}

	// Verify /clip.mp4 reuses cached Xiongmai CMAF segments with ZERO new WS connections!
	wsBefore := wsHits.Load()
	mp4Rec := doBridgeReq(srv, key, http.MethodGet,
		"/api/v1/bridge/clip.mp4?mid=camera01&start=2026-12-05T16:00:00&end=2026-12-05T16:00:04&download=1", "")
	if mp4Rec.Code != http.StatusOK {
		t.Fatalf("Xiongmai clip.mp4 status=%d body=%s", mp4Rec.Code, mp4Rec.Body.String())
	}
	if wsHits.Load() != wsBefore {
		t.Fatalf("Xiongmai clip.mp4 MUST reuse ClipSession (ws before=%d after=%d)", wsBefore, wsHits.Load())
	}
	if ffmpegPath, err := exec.LookPath("ffmpeg"); err == nil {
		mp4Path := filepath.Join(tmp, "xm_reused.mp4")
		_ = os.WriteFile(mp4Path, mp4Rec.Body.Bytes(), 0o600)
		if out, err := exec.Command(ffmpegPath, "-nostdin", "-v", "error", "-i", mp4Path, "-f", "null", "-").CombinedOutput(); err != nil || strings.TrimSpace(string(out)) != "" {
			t.Fatalf("ffmpeg decode Xiongmai faststart MP4 failed: %v %s", err, out)
		}
	}
}

func TestBridgeHLSTVTTimezoneResolutionAndDynamicTimeout(t *testing.T) {
	// Verify dynamic ingest timeout prevents 4-min timeout on 5-min 1x TVT/Tiandy clips!
	if got := clipIngestTimeout(5 * time.Minute); got != 6*time.Minute+30*time.Second {
		t.Fatalf("clipIngestTimeout(5m) = %s, want 6m30s", got)
	}
	if got := clipIngestTimeout(60 * time.Second); got != 4*time.Minute {
		t.Fatalf("clipIngestTimeout(60s) = %s, want 4m floor", got)
	}
	if got := clipIngestTimeout(30 * time.Minute); got != 22*time.Minute {
		t.Fatalf("clipIngestTimeout(30m) = %s, want 22m cap", got)
	}

	// Verify cold MP4 dispatch policy for fast vs 1x-only RTSP vendors.
	if preferColdHLSSessionForMP4(config.VendorTVT, 5*time.Minute) {
		t.Fatal("cold 5-min TVT MP4 MUST use parallel pullAndRemuxZeroCPU, not 1x ClipSession")
	}
	if preferColdHLSSessionForMP4(config.VendorTiandy, 5*time.Minute) {
		t.Fatal("cold 5-min Tiandy MP4 MUST use parallel pullAndRemuxZeroCPU, not 1x ClipSession")
	}
	if !preferColdHLSSessionForMP4(config.VendorTVT, 30*time.Second) {
		t.Fatal("short 30s TVT clip should allow pure-Go ClipSession")
	}
	if !preferColdHLSSessionForMP4(config.VendorXiongmai, 5*time.Minute) || !preferColdHLSSessionForMP4(config.VendorHikvision, 5*time.Minute) || !preferColdHLSSessionForMP4(config.VendorDahua, 5*time.Minute) {
		t.Fatal("fast vendors (Hikvision/Dahua/Xiongmai) should prefer pure-Go ClipSession on cold 5m MP4")
	}

	// Mock TVT ONVIF /onvif/device_service returning Australia UTC+10:00!
	var onvifHits atomic.Int32
	tvtSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/onvif/device_service" {
			onvifHits.Add(1)
			w.Header().Set("Content-Type", "application/soap+xml")
			_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?>
<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope">
  <s:Body>
    <GetSystemDateAndTimeResponse>
      <SystemDateAndTime>
        <UTCDateTime><Time><Hour>0</Hour><Minute>0</Minute><Second>0</Second></Time><Date><Year>2026</Year><Month>12</Month><Day>5</Day></Date></UTCDateTime>
        <LocalDateTime><Time><Hour>10</Hour><Minute>0</Minute><Second>0</Second></Time><Date><Year>2026</Year><Month>12</Month><Day>5</Day></Date></LocalDateTime>
      </SystemDateAndTime>
    </GetSystemDateAndTimeResponse>
  </s:Body>
</s:Envelope>`)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer tvtSrv.Close()

	host, portStr, _ := net.SplitHostPort(strings.TrimPrefix(tvtSrv.URL, "http://"))
	port, _ := strconv.Atoi(portStr)
	dev := config.Device{ID: "tvt-au", Host: host, Port: port, Vendor: config.VendorTVT, Username: "admin", Password: "pw", IsNVR: true}
	srv, _, _ := newTestBridgeServer(t, dev, config.Device{}, 2)

	loc1 := srv.bridge.resolveTVTTimezone(context.Background(), dev)
	_, off1 := time.Date(2026, 12, 5, 0, 0, 0, 0, loc1).Zone()
	if off1 != 10*3600 {
		t.Fatalf("resolveTVTTimezone offset = %ds, want %ds (+10:00)", off1, 10*3600)
	}
	// Second lookup MUST hit hostCapsCache (0 extra ONVIF calls).
	loc2 := srv.bridge.resolveTVTTimezone(context.Background(), dev)
	_, off2 := time.Date(2026, 12, 5, 0, 0, 0, 0, loc2).Zone()
	if off2 != 10*3600 || onvifHits.Load() != 1 {
		t.Fatalf("expected cached TVT timezone (hits=%d, off=%d)", onvifHits.Load(), off2)
	}
}

func TestBridgeHLSEZVIZAndHikCamSDFastPath(t *testing.T) {
	// 1. Verify resolveHik8000Channel maps NVR StartDChan=33 and standalone IPC StartChan=1 properly.
	nvrInfo := hik8000.DeviceInfo{AnalogChanNum: 0, IPChanNum: 16, StartDChan: 33}
	if ch := resolveHik8000Channel(nvrInfo, 0); ch != 33 {
		t.Fatalf("NVR IP ch0 -> %d, want 33", ch)
	}
	if ch := resolveHik8000Channel(nvrInfo, 4); ch != 37 {
		t.Fatalf("NVR IP ch4 -> %d, want 37", ch)
	}
	ipcInfo := hik8000.DeviceInfo{AnalogChanNum: 1, StartChan: 1}
	if ch := resolveHik8000Channel(ipcInfo, 0); ch != 1 {
		t.Fatalf("IPC ch0 -> %d, want 1", ch)
	}

	// 2. Verify hik8000FrameReader converts ErrPlaybackTruncated after video frames into clean io.EOF.
	truncSrc := &fakeHik8000TruncatedReader{
		frames: []dahua.MediaFrame{{Kind: dahua.FrameVideo, Codec: dahua.CodecH265, IsKeyframe: true, TimestampMs: 100}},
	}
	hr := &hik8000FrameReader{src: truncSrc, clipDurMs: 60000}
	if _, err := hr.ReadFrame(context.Background()); err != nil {
		t.Fatalf("first frame err: %v", err)
	}
	if _, err := hr.ReadFrame(context.Background()); !errors.Is(err, io.EOF) {
		t.Fatalf("expected io.EOF on ErrPlaybackTruncated after video, got %v", err)
	}

	// 3. Verify EZVIZ Cam-SD configured with a closed HTTP port learns preferHik8000 on first attempt
	//    and skips HTTP completely on subsequent clips (0ms wasted on closed port 80!).
	closedLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closedPort := closedLn.Addr().(*net.TCPAddr).Port
	_ = closedLn.Close()

	fx, err := hik8000test.GeneratePS(t.TempDir(), hik8000test.VideoH265, 4, 20)
	if err != nil {
		if errors.Is(err, hik8000test.ErrNoFFmpeg) {
			t.Skip("ffmpeg unavailable")
		}
		t.Fatalf("GeneratePS: %v", err)
	}
	dev, err := hik8000test.NewServer()
	if err != nil {
		t.Fatalf("hik8000test.NewServer: %v", err)
	}
	defer dev.Close()
	dev.Username = "admin"
	dev.Password = "pw"
	dev.Serial = "CS-H6c-TEST-001"
	dev.IMKH = fx.IMKH
	dev.Clip = fx.PS
	restore := camera.SetHik8000DialFuncForTest(func(ctx context.Context, addr string, useTLS bool) (net.Conn, error) {
		if useTLS {
			return nil, errors.New("tls disabled in test")
		}
		var d net.Dialer
		return d.DialContext(ctx, "tcp", dev.Addr())
	})
	defer restore()

	cam := config.Device{
		ID: "ezviz-closed-http", Name: "Camera05", Host: "127.0.0.1", Port: closedPort,
		Vendor: config.VendorHikvision, Username: "admin", Password: "pw",
	}
	srv, key, _ := newTestBridgeServer(t, config.Device{}, cam, 2)

	pl := doBridgeReq(srv, key, http.MethodGet,
		"/api/v1/bridge/hls/playlist.m3u8?mid=camera05&start=2026-12-05T10:00:00&end=2026-12-05T10:00:04", "")
	if pl.Code != http.StatusOK {
		t.Fatalf("EZVIZ closed-HTTP fallback to hik8000 failed: status=%d body=%s", pl.Code, pl.Body.String())
	}
	if !srv.bridge.hostCaps.isPreferHik8000(cam.Host) {
		t.Fatal("expected hostCaps.preferHik8000 to be cached after closed HTTP port refusal")
	}
	// Second clip's lane list MUST skip isapi-download completely!
	tgt, ok := srv.resolveBridgeTarget("", "camera05", 0, false)
	if !ok {
		t.Fatal("resolveBridgeTarget failed")
	}
	lanes := srv.bridge.buildIngestLanes(tgt, time.Now().Add(-time.Minute), time.Now())
	if len(lanes) == 0 || lanes[0].name != "hik8000" {
		t.Fatalf("expected second clip to start directly on hik8000 lane, got %v", laneNames(lanes))
	}
}

type fakeHik8000TruncatedReader struct {
	frames []dahua.MediaFrame
	idx    int
}

func (f *fakeHik8000TruncatedReader) ReadFrame(_ context.Context) (dahua.MediaFrame, error) {
	if f.idx < len(f.frames) {
		out := f.frames[f.idx]
		f.idx++
		return out, nil
	}
	return dahua.MediaFrame{}, hik8000.ErrPlaybackTruncated
}

func laneNames(lanes []ingestLane) []string {
	out := make([]string, len(lanes))
	for i, l := range lanes {
		out[i] = l.name
	}
	return out
}

func TestBridgeHLSDahuaImouContinuationAndKBVisionAndTiandy(t *testing.T) {
	// 1. Verify KBVision HTTP :80 maps to DVRIP 37777 and honors cached 8888.
	srv, _, _ := newTestBridgeServer(t, config.Device{}, config.Device{}, 2)
	kb80 := config.Device{Host: "192.168.1.50", Port: 80, Vendor: config.VendorDahua}
	if p := srv.bridge.resolveDahuaDVRIPPort(kb80); p != 37777 {
		t.Fatalf("resolveDahuaDVRIPPort(:80) = %d, want 37777", p)
	}
	srv.bridge.hostCaps.setDahuaDVRIPPort(kb80.Host, 8888)
	if p := srv.bridge.resolveDahuaDVRIPPort(kb80); p != 8888 {
		t.Fatalf("resolveDahuaDVRIPPort(cached 8888) = %d, want 8888", p)
	}

	// 2. Verify Tiandy RTSP playback skips G.711 PCMA and stops cleanly at clipDur!
	h265Key := hlsMustB64(t, hlsTestH265KeyB64)
	h265P := hlsMustB64(t, hlsTestH265PB64)
	vps, sps, pps := fmp4.ExtractH265ParamSets(h265Key)
	keyNALUs := fmp4.SplitAnnexB(h265Key)
	idr := keyNALUs[len(keyNALUs)-1]
	pNALUs := fmp4.SplitAnnexB(h265P)
	pSlice := pNALUs[len(pNALUs)-1]

	// Start a fake Dahua/Imou Cam-SD RTSP server that terminates each RTSP session
	// after 2.0s of media (simulating 2-min SD files on a 6s clip = 3 chained sessions!).
	var segSessions atomic.Int32
	var startQueriesMu sync.Mutex
	var startQueries []string
	var pcmaTried atomic.Bool

	sdp := strings.Join([]string{
		"v=0",
		"a=control:*",
		"m=video 0 RTP/AVP 96",
		"a=rtpmap:96 H265/90000",
		fmt.Sprintf("a=fmtp:96 sprop-vps=%s; sprop-sps=%s; sprop-pps=%s",
			base64.StdEncoding.EncodeToString(vps),
			base64.StdEncoding.EncodeToString(sps),
			base64.StdEncoding.EncodeToString(pps)),
		"a=control:trackID=0",
		"m=audio 0 RTP/AVP 8",
		"a=rtpmap:8 PCMA/8000",
		"a=control:trackID=1",
		"",
	}, "\r\n")

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	rtspPort := ln.Addr().(*net.TCPAddr).Port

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
					hdrs := map[string]string{}
					for {
						l, err := br.ReadString('\n')
						if err != nil {
							return
						}
						l = strings.TrimSpace(l)
						if l == "" {
							break
						}
						if k, v, ok := strings.Cut(l, ":"); ok {
							hdrs[strings.ToLower(strings.TrimSpace(k))] = strings.TrimSpace(v)
						}
					}
					cseq := hdrs["cseq"]
					switch method {
					case "DESCRIBE":
						startQueriesMu.Lock()
						startQueries = append(startQueries, uri)
						startQueriesMu.Unlock()
						_, _ = fmt.Fprintf(c, "RTSP/1.0 200 OK\r\nCSeq: %s\r\nContent-Type: application/sdp\r\nContent-Length: %d\r\n\r\n%s",
							cseq, len(sdp), sdp)
					case "SETUP":
						if strings.Contains(uri, "trackID=1") {
							pcmaTried.Store(true)
						}
						_, _ = fmt.Fprintf(c, "RTSP/1.0 200 OK\r\nCSeq: %s\r\nSession: IMOU1\r\nTransport: RTP/AVP/TCP;unicast;interleaved=0-1\r\n\r\n", cseq)
					case "PLAY":
						segSessions.Add(1)
						_, _ = fmt.Fprintf(c, "RTSP/1.0 200 OK\r\nCSeq: %s\r\nSession: IMOU1\r\n\r\n", cseq)
						// Emit 2.2s worth of frames starting from RTP TS=0 (simulating per-file RTP TS reset!), then close early!
						var seq uint16 = 1
						var ts uint32 = 0
						for g := 0; g < 3; g++ {
							_, _ = c.Write(wrapTestInterleaved(0, buildTestRTPPkt(96, true, seq, ts, idr)))
							seq++
							ts += 90000 // +1.0s
							if g < 2 {
								_, _ = c.Write(wrapTestInterleaved(0, buildTestRTPPkt(96, true, seq, ts, pSlice)))
								seq++
								ts += 9000 // +100ms
							}
						}
						return
					case "TEARDOWN":
						_, _ = fmt.Fprintf(c, "RTSP/1.0 200 OK\r\nCSeq: %s\r\n\r\n", cseq)
						return
					}
				}
			}(conn)
		}
	}()

	clipStart := time.Date(2026, 12, 5, 19, 0, 0, 0, time.Local)
	clipEnd := clipStart.Add(6 * time.Second)
	openSeg := func(sctx context.Context, segStart, segEnd time.Time) (*rtspPlaybackFrameReader, error) {
		u := fmt.Sprintf("rtsp://admin:pw@127.0.0.1:%d/cam/playback?channel=1&subtype=0&starttime=%s&endtime=%s",
			rtspPort, segStart.Format("2006_01_02_15_04_05"), segEnd.Format("2006_01_02_15_04_05"))
		src, err := livehub.NewRTSPSource(sctx, u, livehub.RTSPOptions{
			AudioAACOnly:      true,
			PlayRateControlNo: true,
		})
		if err != nil {
			return nil, err
		}
		return newRTSPPlaybackFrameReader(src, segEnd.Sub(segStart).Seconds(), "rtsp-fast", 7.0), nil
	}
	first, err := openSeg(context.Background(), clipStart, clipEnd)
	if err != nil {
		t.Fatalf("openSeg first: %v", err)
	}
	chained := newChainedDahuaRTSPReader(first, clipStart, clipEnd, 6.0, openSeg)
	defer chained.Close()

	var frames []dahua.MediaFrame
	for {
		f, err := chained.ReadFrame(context.Background())
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("chained ReadFrame err: %v", err)
		}
		frames = append(frames, f)
	}

	if pcmaTried.Load() {
		t.Fatal("AudioAACOnly MUST NOT SETUP G.711 PCMA audio track")
	}
	if segSessions.Load() < 3 {
		t.Fatalf("expected chained Imou/Dahua RTSP reader to open >=3 continuation sessions for 6s clip, got %d", segSessions.Load())
	}
	if len(frames) < 10 {
		t.Fatalf("expected >=10 frames across chained segments, got %d", len(frames))
	}
	for i := 1; i < len(frames); i++ {
		if frames[i].TimestampMs <= frames[i-1].TimestampMs {
			t.Fatalf("chained timestamps not strictly monotonic at frame %d: %d <= %d", i, frames[i].TimestampMs, frames[i-1].TimestampMs)
		}
	}
	totalSpanMs := frames[len(frames)-1].TimestampMs - frames[0].TimestampMs
	if totalSpanMs < 5500 {
		t.Fatalf("chained span = %d ms, expected >=5500 ms across 6s clip", totalSpanMs)
	}
}

func TestBridgeHLSImouRateControlIFrameOnlyFailover(t *testing.T) {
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
		"a=x-Accept-Dynamic-Rate:1",
		"m=video 0 RTP/AVP 96",
		"a=rtpmap:96 H265/90000",
		fmt.Sprintf("a=fmtp:96 sprop-vps=%s; sprop-sps=%s; sprop-pps=%s",
			base64.StdEncoding.EncodeToString(vps),
			base64.StdEncoding.EncodeToString(sps),
			base64.StdEncoding.EncodeToString(pps)),
		"a=control:trackID=0",
		"",
	}, "\r\n")

	type fakeImouOpts struct {
		maxLosslessScale float64
		rejectScale455   bool
		ignoreScalePace  bool // 200 OK on Scale, but paces at 1.0x realtime!
		speedLossless    bool // 200 OK + fast lossless on Speed: 4.0
		rejectSpeed455   bool
		rcLossless       bool
	}
	startFakeImou := func(t *testing.T, opts fakeImouOpts) (port int, playModes *[]string, mu *sync.Mutex, closeFn func()) {
		t.Helper()
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		var modesMu sync.Mutex
		var modes []string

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
						method := parts[0]
						hdrs := map[string]string{}
						for {
							l, err := br.ReadString('\n')
							if err != nil {
								return
							}
							l = strings.TrimSpace(l)
							if l == "" {
								break
							}
							if k, v, ok := strings.Cut(l, ":"); ok {
								hdrs[strings.ToLower(strings.TrimSpace(k))] = strings.TrimSpace(v)
							}
						}
						cseq := hdrs["cseq"]
						switch method {
						case "DESCRIBE":
							_, _ = fmt.Fprintf(c, "RTSP/1.0 200 OK\r\nCSeq: %s\r\nContent-Type: application/sdp\r\nContent-Length: %d\r\n\r\n%s",
								cseq, len(sdp), sdp)
						case "SETUP":
							_, _ = fmt.Fprintf(c, "RTSP/1.0 200 OK\r\nCSeq: %s\r\nSession: IMOU-CAD\r\nTransport: RTP/AVP/TCP;unicast;interleaved=0-1\r\n\r\n", cseq)
						case "PLAY":
							rc := strings.ToLower(hdrs["rate-control"])
							scStr := hdrs["scale"]
							spStr := hdrs["speed"]
							mode := "plain-1x"
							isSlideshow := false
							pace1x := false
							if rc == "no" {
								mode = "rate-control-no"
								isSlideshow = !opts.rcLossless
							} else if spStr != "" {
								mode = "speed-" + spStr
								if opts.rejectSpeed455 {
									modesMu.Lock()
									modes = append(modes, mode)
									modesMu.Unlock()
									_, _ = fmt.Fprintf(c, "RTSP/1.0 455 Method Not Valid In This State\r\nCSeq: %s\r\nSession: IMOU-CAD\r\n\r\n", cseq)
									continue
								}
								isSlideshow = !opts.speedLossless
							} else if scStr != "" {
								mode = "scale-" + scStr
								if opts.rejectScale455 {
									modesMu.Lock()
									modes = append(modes, mode)
									modesMu.Unlock()
									_, _ = fmt.Fprintf(c, "RTSP/1.0 455 Method Not Valid In This State\r\nCSeq: %s\r\nSession: IMOU-CAD\r\n\r\n", cseq)
									continue
								}
								if opts.ignoreScalePace {
									pace1x = true
								} else {
									var sc float64
									_, _ = fmt.Sscanf(scStr, "%f", &sc)
									if sc > opts.maxLosslessScale+0.01 {
										isSlideshow = true
									}
								}
							}
							modesMu.Lock()
							modes = append(modes, mode)
							modesMu.Unlock()

							respExtra := ""
							if scStr != "" && !opts.ignoreScalePace {
								respExtra = fmt.Sprintf("Scale: %s\r\n", scStr)
							} else if spStr != "" {
								respExtra = fmt.Sprintf("Speed: %s\r\n", spStr)
							}
							_, _ = fmt.Fprintf(c, "RTSP/1.0 200 OK\r\nCSeq: %s\r\nSession: IMOU-CAD\r\n%s\r\n", cseq, respExtra)

							var seq uint16 = 1
							var ts uint32 = 0
							if isSlideshow {
								// Exact Imou 192.168.1.195 wire pattern: 0 P-frames, +6.0s/+5.0s IDR gaps!
								for _, step := range []uint32{0, 540000, 450000, 540000} {
									ts += step
									_, _ = c.Write(wrapTestInterleaved(0, buildTestRTPPkt(96, true, seq, ts, idr)))
									seq++
								}
							} else {
								// Lossless 20fps (50ms = 4500 ticks) for 4.0s (4 GOPs x 20 frames = 80 frames).
								for fIdx := 0; fIdx < 80; fIdx++ {
									if pace1x && fIdx > 0 {
										time.Sleep(50 * time.Millisecond)
									}
									nal := pSlice
									if fIdx%20 == 0 {
										nal = idr
									}
									if _, werr := c.Write(wrapTestInterleaved(0, buildTestRTPPkt(96, true, seq, ts, nal))); werr != nil {
										return
									}
									seq++
									ts += 4500
								}
							}
							return
						case "TEARDOWN":
							_, _ = fmt.Fprintf(c, "RTSP/1.0 200 OK\r\nCSeq: %s\r\n\r\n", cseq)
							return
						}
					}
				}(conn)
			}
		}()

		return ln.Addr().(*net.TCPAddr).Port, &modes, &modesMu, func() { _ = ln.Close() }
	}

	t.Run("camsd_starts_at_lossless_scale_4x_without_8x_or_rc", func(t *testing.T) {
		port, modesPtr, modesMu, closeSrv := startFakeImou(t, fakeImouOpts{maxLosslessScale: 4.0})
		defer closeSrv()

		cam := config.Device{
			ID: "imou-cam1", Name: "Camera01", Host: "192.168.1.195", Port: 37777,
			Vendor: config.VendorDahua, Username: "admin", Password: "pw",
		}
		srv, _, _ := newTestBridgeServer(t, config.Device{}, cam, 2)

		clipStart := time.Date(2026, 12, 6, 0, 50, 0, 0, time.Local)
		clipEnd := clipStart.Add(4 * time.Second)
		urlForSeg := func(s, e time.Time) string {
			return fmt.Sprintf("rtsp://admin:pw@127.0.0.1:%d/cam/playback?channel=1&subtype=0&starttime=%s&endtime=%s",
				port, s.Format("2006_01_02_15_04_05"), e.Format("2006_01_02_15_04_05"))
		}

		reader, err := srv.bridge.openChainedDahuaRTSPWithURL(context.Background(), cam, urlForSeg, clipStart, clipEnd, 4.0, true)
		if err != nil {
			t.Fatalf("openChainedDahuaRTSPWithURL: %v", err)
		}
		defer reader.Close()

		if reader.Transport() != "rtsp-4x" {
			t.Fatalf("expected lossless rtsp-4x, got %q", reader.Transport())
		}
		if cm, ok := srv.bridge.hostCaps.getDahuaRTSPMode(cam.Host); !ok || cm.kind != "scale" || cm.value != 4.0 {
			t.Fatalf("expected cached mode scale 4.0, got ok=%v mode=%+v", ok, cm)
		}

		var frames []dahua.MediaFrame
		for {
			f, rerr := reader.ReadFrame(context.Background())
			if errors.Is(rerr, io.EOF) {
				break
			}
			if rerr != nil {
				t.Fatalf("ReadFrame err: %v", rerr)
			}
			frames = append(frames, f)
		}
		if len(frames) < 70 {
			t.Fatalf("expected lossless full-FPS frames (>=70), got %d", len(frames))
		}
		for i := 1; i < len(frames); i++ {
			if frames[i].TimestampMs-frames[i-1].TimestampMs < 20 {
				t.Fatalf("frame spacing too small at %d: %d -> %d ms", i, frames[i-1].TimestampMs, frames[i].TimestampMs)
			}
		}

		modesMu.Lock()
		firstClipModes := append([]string(nil), (*modesPtr)...)
		*modesPtr = nil
		modesMu.Unlock()
		if len(firstClipModes) != 1 || firstClipModes[0] != "scale-4.0" {
			t.Fatalf("Cam-SD first clip PLAY sequence = %v, want [scale-4.0] only", firstClipModes)
		}

		// Second clip MUST reuse cached scale-4.0 immediately!
		reader2, err := srv.bridge.openChainedDahuaRTSPWithURL(context.Background(), cam, urlForSeg, clipStart, clipEnd, 4.0, true)
		if err != nil {
			t.Fatalf("second clip openChainedDahuaRTSPWithURL: %v", err)
		}
		_ = reader2.Close()

		modesMu.Lock()
		secondClipModes := append([]string(nil), (*modesPtr)...)
		modesMu.Unlock()
		if len(secondClipModes) != 1 || secondClipModes[0] != "scale-4.0" {
			t.Fatalf("second clip PLAY sequence = %v, want [scale-4.0] only", secondClipModes)
		}
	})

	t.Run("silently_ignored_scale_4x_paces_1x_fails_over_to_speed_4x", func(t *testing.T) {
		port, modesPtr, modesMu, closeSrv := startFakeImou(t, fakeImouOpts{
			ignoreScalePace: true,
			speedLossless:   true,
		})
		defer closeSrv()

		cam := config.Device{
			ID: "dahua-26gram", Name: "Camera01", Host: "192.168.1.251", Port: 37777,
			Vendor: config.VendorDahua, Username: "admin", Password: "pw",
		}
		srv, _, _ := newTestBridgeServer(t, config.Device{}, cam, 2)

		clipStart := time.Date(2026, 12, 6, 1, 55, 0, 0, time.Local)
		clipEnd := clipStart.Add(4 * time.Second)
		urlForSeg := func(s, e time.Time) string {
			return fmt.Sprintf("rtsp://admin:pw@127.0.0.1:%d/cam/playback?channel=1&subtype=0&starttime=%s&endtime=%s",
				port, s.Format("2006_01_02_15_04_05"), e.Format("2006_01_02_15_04_05"))
		}

		reader, err := srv.bridge.openChainedDahuaRTSPWithURL(context.Background(), cam, urlForSeg, clipStart, clipEnd, 4.0, true)
		if err != nil {
			t.Fatalf("openChainedDahuaRTSPWithURL speed failover: %v", err)
		}
		_ = reader.Close()
		if reader.Transport() != "rtsp-speed-4x" {
			t.Fatalf("expected failover from ignored Scale: 4.0 -> rtsp-speed-4x, got %q", reader.Transport())
		}
		if cm, ok := srv.bridge.hostCaps.getDahuaRTSPMode(cam.Host); !ok || cm.kind != "speed" || cm.value != 4.0 {
			t.Fatalf("expected cached mode speed 4.0, got ok=%v mode=%+v", ok, cm)
		}

		modesMu.Lock()
		firstModes := append([]string(nil), (*modesPtr)...)
		*modesPtr = nil
		modesMu.Unlock()
		// Must detect ignored Scale: 4.0 (1.0x), skip Scale: 2.0, and win on Speed: 4.0!
		wantFirst := []string{"scale-4.0", "speed-4.0"}
		if strings.Join(firstModes, ",") != strings.Join(wantFirst, ",") {
			t.Fatalf("first clip PLAY sequence = %v, want %v", firstModes, wantFirst)
		}

		// Clip #2 MUST jump directly to Speed: 4.0 (0ms wasted)!
		reader2, err := srv.bridge.openChainedDahuaRTSPWithURL(context.Background(), cam, urlForSeg, clipStart, clipEnd, 4.0, true)
		if err != nil {
			t.Fatalf("second clip speed-4x: %v", err)
		}
		_ = reader2.Close()
		modesMu.Lock()
		secondModes := append([]string(nil), (*modesPtr)...)
		modesMu.Unlock()
		if len(secondModes) != 1 || secondModes[0] != "speed-4.0" {
			t.Fatalf("second clip PLAY sequence = %v, want [speed-4.0] only", secondModes)
		}
	})

	t.Run("scale_and_speed_455_falls_through_to_lossless_rate_control_no", func(t *testing.T) {
		port, modesPtr, modesMu, closeSrv := startFakeImou(t, fakeImouOpts{
			rejectScale455: true,
			rejectSpeed455: true,
			rcLossless:     true,
		})
		defer closeSrv()

		cam := config.Device{
			ID: "dahua-rc-only", Name: "Camera03", Host: "192.168.1.197", Port: 37777,
			Vendor: config.VendorDahua, Username: "admin", Password: "pw",
		}
		srv, _, _ := newTestBridgeServer(t, config.Device{}, cam, 2)

		clipStart := time.Date(2026, 12, 6, 0, 50, 0, 0, time.Local)
		clipEnd := clipStart.Add(4 * time.Second)
		urlForSeg := func(s, e time.Time) string {
			return fmt.Sprintf("rtsp://admin:pw@127.0.0.1:%d/cam/playback?channel=1&subtype=0&starttime=%s&endtime=%s",
				port, s.Format("2006_01_02_15_04_05"), e.Format("2006_01_02_15_04_05"))
		}

		reader, err := srv.bridge.openChainedDahuaRTSPWithURL(context.Background(), cam, urlForSeg, clipStart, clipEnd, 4.0, true)
		if err != nil {
			t.Fatalf("openChainedDahuaRTSPWithURL rc fallback: %v", err)
		}
		_ = reader.Close()
		if reader.Transport() != "rtsp-fast" {
			t.Fatalf("expected fallback to rtsp-fast (Rate-Control: no), got %q", reader.Transport())
		}
		if cm, ok := srv.bridge.hostCaps.getDahuaRTSPMode(cam.Host); !ok || cm.kind != "rc" {
			t.Fatalf("expected cached mode rc, got ok=%v mode=%+v", ok, cm)
		}

		modesMu.Lock()
		*modesPtr = nil
		modesMu.Unlock()

		// Second clip MUST skip Scale/Speed and send Rate-Control: no immediately!
		reader2, err := srv.bridge.openChainedDahuaRTSPWithURL(context.Background(), cam, urlForSeg, clipStart, clipEnd, 4.0, true)
		if err != nil {
			t.Fatalf("second clip rc-only: %v", err)
		}
		_ = reader2.Close()
		modesMu.Lock()
		secondModes := append([]string(nil), (*modesPtr)...)
		modesMu.Unlock()
		if len(secondModes) != 1 || secondModes[0] != "rate-control-no" {
			t.Fatalf("second clip PLAY sequence = %v, want [rate-control-no] only", secondModes)
		}
	})

	t.Run("all_fast_modes_slideshow_falls_back_to_plain_1x", func(t *testing.T) {
		port, modesPtr, modesMu, closeSrv := startFakeImou(t, fakeImouOpts{maxLosslessScale: 1.0})
		defer closeSrv()

		cam := config.Device{
			ID: "imou-cam2", Name: "Camera02", Host: "192.168.1.196", Port: 37777,
			Vendor: config.VendorDahua, Username: "admin", Password: "pw",
		}
		srv, _, _ := newTestBridgeServer(t, config.Device{}, cam, 2)

		clipStart := time.Date(2026, 12, 6, 0, 50, 0, 0, time.Local)
		clipEnd := clipStart.Add(4 * time.Second)
		urlForSeg := func(s, e time.Time) string {
			return fmt.Sprintf("rtsp://admin:pw@127.0.0.1:%d/cam/playback?channel=1&subtype=0&starttime=%s&endtime=%s",
				port, s.Format("2006_01_02_15_04_05"), e.Format("2006_01_02_15_04_05"))
		}

		reader, err := srv.bridge.openChainedDahuaRTSPWithURL(context.Background(), cam, urlForSeg, clipStart, clipEnd, 4.0, false)
		if err != nil {
			t.Fatalf("openChainedDahuaRTSPWithURL 1x fallback: %v", err)
		}
		defer reader.Close()
		if reader.Transport() != "rtsp-1x" {
			t.Fatalf("expected fallback to plain rtsp-1x, got %q", reader.Transport())
		}

		modesMu.Lock()
		gotModes := append([]string(nil), (*modesPtr)...)
		modesMu.Unlock()
		want := []string{"scale-8.0", "scale-4.0", "scale-2.0", "speed-4.0", "rate-control-no", "plain-1x"}
		if strings.Join(gotModes, ",") != strings.Join(want, ",") {
			t.Fatalf("PLAY sequence = %v, want %v", gotModes, want)
		}
	})

	t.Run("chained_reader_duplicate_burst_timestamps_never_emit_1ms", func(t *testing.T) {
		// Simulate Imou 15fps burst (67ms normal step, then 3 frames with identical TS!).
		prefetched := []dahua.MediaFrame{
			{Kind: dahua.FrameVideo, IsKeyframe: true, TimestampMs: 0},
			{Kind: dahua.FrameVideo, TimestampMs: 67},
			{Kind: dahua.FrameVideo, TimestampMs: 134},
			{Kind: dahua.FrameVideo, TimestampMs: 134}, // duplicate #1
			{Kind: dahua.FrameVideo, TimestampMs: 134}, // duplicate #2
			{Kind: dahua.FrameVideo, TimestampMs: 201}, // normal next
			{Kind: dahua.FrameVideo, TimestampMs: 335}, // catches back up
		}
		clipStart := time.Date(2026, 12, 6, 1, 15, 0, 0, time.Local)
		dummy := newRTSPPlaybackFrameReader(nil, 5.0, "rtsp-4x", 4.0)
		chained := newChainedDahuaRTSPReaderWithPrefetch(dummy, prefetched, true, clipStart, clipStart.Add(5*time.Second), 5.0,
			func(context.Context, time.Time, time.Time) (*rtspPlaybackFrameReader, error) {
				return nil, io.EOF
			})
		var out []int64
		for {
			f, err := chained.ReadFrame(context.Background())
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				t.Fatalf("ReadFrame: %v", err)
			}
			out = append(out, f.TimestampMs)
		}
		if len(out) != len(prefetched) {
			t.Fatalf("got %d frames, want %d", len(out), len(prefetched))
		}
		for i := 1; i < len(out); i++ {
			delta := out[i] - out[i-1]
			if delta < 33 {
				t.Fatalf("duplicate burst emitted sub-frame delta %dms at idx %d (ts=%v)", delta, i, out)
			}
		}
	})
}

func TestBridgeHLSDahuaCamSDDVRIPFastTimeoutAndNegativeCache(t *testing.T) {
	// Start a TCP blackhole listener (accepts SYN/ACK then stalls forever, like
	// Imou port :80 or a Dahua IPC that silently drops DVRIP 0xf4).
	blackholeLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer blackholeLn.Close()
	go func() {
		for {
			c, err := blackholeLn.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				buf := make([]byte, 256)
				for {
					if _, err := conn.Read(buf); err != nil {
						return
					}
				}
			}(c)
		}
	}()
	bhPort := blackholeLn.Addr().(*net.TCPAddr).Port

	cam := config.Device{
		ID: "imou-camsd", Name: "Camera01", Host: "127.0.0.1", Port: bhPort,
		Vendor: config.VendorDahua, Username: "admin", Password: "pw",
	}
	srv, _, _ := newTestBridgeServer(t, config.Device{}, cam, 2)

	tgt, ok := srv.resolveBridgeTarget("", "camera01", 0, false)
	if !ok || !tgt.IsCamSD {
		t.Fatalf("expected IsCamSD=true target, got ok=%v isCamSD=%v", ok, tgt.IsCamSD)
	}
	// Use a historical clip (>90s old) since live-tail (<90s) CGI timeouts
	// intentionally skip the 30m host-wide dahua-cgi blacklist.
	start := time.Now().Add(-15 * time.Minute)
	end := time.Now().Add(-10 * time.Minute)

	// 1. Cam-SD cold lane order must skip dahua-dvrip and go straight to dahua-rtsp -> dahua-cgi,
	//    while NVR (!IsCamSD) keeps dahua-cgi -> dahua-dvrip -> dahua-rtsp.
	lanes := srv.bridge.buildIngestLanes(tgt, start, end)
	if got := strings.Join(laneNames(lanes), ","); got != "dahua-rtsp,dahua-cgi" {
		t.Fatalf("Cam-SD cold lane order = %q, want dahua-rtsp,dahua-cgi", got)
	}
	nvrTgt := tgt
	nvrTgt.IsCamSD = false
	nvrLanes := srv.bridge.buildIngestLanes(nvrTgt, start, end)
	if got := strings.Join(laneNames(nvrLanes), ","); got != "dahua-cgi,dahua-dvrip,dahua-rtsp" {
		t.Fatalf("NVR cold lane order = %q, want dahua-cgi,dahua-dvrip,dahua-rtsp", got)
	}

	// 2. DVRIP blackhole must fail within firstFrameTimeout (300ms) and cache dahuaDVRIPFailed!
	t0 := time.Now()
	_, err = srv.bridge.openDahuaDVRIPLane(context.Background(), cam, 0, start, end, 300000, 300*time.Millisecond, true)
	elapsed := time.Since(t0)
	if err == nil {
		t.Fatal("expected DVRIP blackhole to fail")
	}
	if elapsed > 2*time.Second {
		t.Fatalf("DVRIP blackhole took %v, expected <= 2s fast timeout", elapsed)
	}
	if !srv.bridge.hostCaps.isDahuaDVRIPFailed(cam.Host) {
		t.Fatal("expected dahuaDVRIPFailed to be cached after blackhole timeout")
	}
	nvrLanesAfterDVRIP := srv.bridge.buildIngestLanes(nvrTgt, start, end)
	if got := strings.Join(laneNames(nvrLanesAfterDVRIP), ","); got != "dahua-cgi,dahua-rtsp" {
		t.Fatalf("NVR lane order after DVRIP fail = %q, want dahua-cgi,dahua-rtsp", got)
	}

	// 3. "no recording in range" MUST NOT poison the 30m DVRIP negative cache.
	if shouldCacheDahuaDVRIPFailure(errors.New("dahua: dav 192.168.1.195: no recording in range")) {
		t.Fatal("shouldCacheDahuaDVRIPFailure must return false for 'no recording in range'")
	}

	// 4. Blackholed port 80 CGI must fail within ~3s and cache dahuaCGIFailed!
	t1 := time.Now()
	_, err = srv.bridge.openDahuaCGILane(context.Background(), cam, 0, start, end, 300000, true)
	cgiElapsed := time.Since(t1)
	if err == nil {
		t.Fatal("expected blackholed CGI to fail")
	}
	if cgiElapsed > 5*time.Second {
		t.Fatalf("Cam-SD blackholed CGI took %v, expected <= 5s", cgiElapsed)
	}
	if !srv.bridge.hostCaps.isDahuaCGIFailed(cam.Host) {
		t.Fatal("expected dahuaCGIFailed to be cached after Cam-SD blackholed port 80 timeout")
	}
	lanesAfterCGI := srv.bridge.buildIngestLanes(tgt, start, end)
	if got := strings.Join(laneNames(lanesAfterCGI), ","); got != "dahua-rtsp" {
		t.Fatalf("Cam-SD lane order after CGI fail = %q, want dahua-rtsp", got)
	}
}

func TestBridgeHLSWaitForInitialPlaylistEarlyReturnOnLongGOP(t *testing.T) {
	// 1. 2.0s+ GOP segment (e.g. Dahua 2.2s seg_000 / Imou 4.2s seg_000): must
	//    return IMMEDIATELY without waiting 1500ms for seg_001!
	sLong := &clipSession{
		state:       "streaming",
		segments:    []clipSegMeta{{idx: 0, durSec: 2.2}},
		bufferedSec: 2.2,
		firstSegAt:  time.Now(),
	}
	sLong.cond = sync.NewCond(&sLong.mu)

	t0 := time.Now()
	if err := sLong.waitForInitialPlaylist(context.Background()); err != nil {
		t.Fatalf("waitForInitialPlaylist(2.2s seg0): %v", err)
	}
	if elapsed := time.Since(t0); elapsed > 100*time.Millisecond {
		t.Fatalf("expected immediate return for 1 segment >=2.0s, took %v", elapsed)
	}

	// 2. Short-GOP segment (1.0s < 3.0s): must still wait for seg_001 (or grace window)
	//    so 1s-GOP cameras keep 2-segment buffer before returning.
	sShort := &clipSession{
		state:       "streaming",
		segments:    []clipSegMeta{{idx: 0, durSec: 1.0}},
		bufferedSec: 1.0,
		firstSegAt:  time.Now(),
	}
	sShort.cond = sync.NewCond(&sShort.mu)
	go func() {
		time.Sleep(120 * time.Millisecond)
		sShort.mu.Lock()
		sShort.segments = append(sShort.segments, clipSegMeta{idx: 1, durSec: 1.0})
		sShort.bufferedSec = 2.0
		sShort.cond.Broadcast()
		sShort.mu.Unlock()
	}()
	t1 := time.Now()
	if err := sShort.waitForInitialPlaylist(context.Background()); err != nil {
		t.Fatalf("waitForInitialPlaylist(1.0s seg0): %v", err)
	}
	if elapsed := time.Since(t1); elapsed < 100*time.Millisecond {
		t.Fatalf("expected short 1.0s seg0 to wait for seg1, returned too early in %v", elapsed)
	}
}

// TestBridgeCamSDRecordingsNotBlockedByActiveHLSIngest verifies that active
// [Cam-SD] HLS playback holding media hostSem (cap=1) NEVER blocks
// /api/v1/bridge/recordings (metadata uses recHostSems), AND that a transient
// concurrent-login error falls back cleanly to the <15m stale recording cache.
func TestBridgeCamSDRecordingsNotBlockedByActiveHLSIngest(t *testing.T) {
	cam := config.Device{
		ID: "imou-camsd-meta", Name: "Camera01", Host: "192.168.1.195", Port: 37777,
		Vendor: config.VendorDahua, Username: "admin", Password: "pw",
	}
	srv, key, _ := newTestBridgeServer(t, config.Device{}, cam, 2)

	// 1. Acquire the [Cam-SD] media hostSem (cap=1) to simulate an active 100-300s
	//    HLS ingest on camera01.
	releaseMedia, err := srv.bridge.acquireHostSlot(context.Background(), cam.Host, true)
	if err != nil {
		t.Fatalf("acquireHostSlot: %v", err)
	}
	defer releaseMedia()

	var fetchErr atomic.Bool
	var inFlight atomic.Int32
	var maxInFlight atomic.Int32
	srv.bridge.recFetchOverride = func(ctx context.Context, tgt resolvedBridgeTarget, start, end time.Time) ([]dahua.Recording, error) {
		cur := inFlight.Add(1)
		defer inFlight.Add(-1)
		for {
			prev := maxInFlight.Load()
			if cur <= prev || maxInFlight.CompareAndSwap(prev, cur) {
				break
			}
		}
		time.Sleep(25 * time.Millisecond)
		if fetchErr.Load() {
			return nil, errors.New("device busy: single session limit")
		}
		return []dahua.Recording{
			{
				Channel:   tgt.Channel,
				StartTime: "2026-12-06 01:00:00",
				EndTime:   "2026-12-06 01:05:00",
				Duration:  300,
			},
		}, nil
	}

	// 2. While media hostSem is held, /api/v1/bridge/recordings MUST complete
	//    immediately (well under 500ms) instead of deadlocking behind media ingest!
	t0 := time.Now()
	rec := doBridgeReq(srv, key, http.MethodGet,
		"/api/v1/bridge/recordings?mid=camera01&start=2026-12-06T00:00:00&end=2026-12-06T01:30:00", "")
	elapsed := time.Since(t0)
	if rec.Code != http.StatusOK {
		t.Fatalf("recordings while media slot held: status=%d body=%s", rec.Code, rec.Body.String())
	}
	if elapsed > 500*time.Millisecond {
		t.Fatalf("recordings blocked for %v while media slot was held; expected <500ms", elapsed)
	}
	if !strings.Contains(rec.Body.String(), "2026-12-06 01:00:00") {
		t.Fatalf("expected recording in recordings response, got: %s", rec.Body.String())
	}

	// 3. Concurrent metadata fetches on different windows must still serialize
	//    via recHostSems (maxInFlight == 1) without colliding with media hostSem.
	var wg sync.WaitGroup
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			q := fmt.Sprintf("/api/v1/bridge/recordings?mid=camera01&start=2026-12-06T00:%02d:00&end=2026-12-06T01:3%d:00&fresh=1", idx*5, idx)
			r := doBridgeReq(srv, key, http.MethodGet, q, "")
			if r.Code != http.StatusOK {
				t.Errorf("concurrent metadata req %d failed: %d %s", idx, r.Code, r.Body.String())
			}
		}(i)
	}
	wg.Wait()
	if got := maxInFlight.Load(); got != 1 {
		t.Fatalf("recHostSems failed to serialize metadata fetches: maxInFlight=%d, want 1", got)
	}

	// 4. Stale-on-error fallback: when the camera refuses a concurrent login while
	//    streaming (fresh=1 bypasses recCache), return cached <15m list instead of 502!
	fetchErr.Store(true)
	recStale := doBridgeReq(srv, key, http.MethodGet,
		"/api/v1/bridge/recordings?mid=camera01&start=2026-12-06T00:00:00&end=2026-12-06T01:30:00&fresh=1", "")
	if recStale.Code != http.StatusOK {
		t.Fatalf("stale-on-error fallback failed: status=%d body=%s", recStale.Code, recStale.Body.String())
	}
	if !strings.Contains(recStale.Body.String(), "2026-12-06 01:00:00") {
		t.Fatalf("stale-on-error response missing cached recording: %s", recStale.Body.String())
	}
}

// TestBridgeHLSDuplicateBoundaryIDRsPreserveAudioAndFullGOP reproduces the
// 77.88.204.31 Imou IPC-SD .dav boundary bug where an identical IDR keyframe is
// emitted back-to-back at clip start (0.000s/0.040s) and mid-clip seams:
//  1. Must drop duplicate back-to-back IDRs so seg_000 is a full GOP (not 0.04s)
//     and mid-clip boundaries emit zero 40ms micro-segments.
//  2. Must preserve AAC audio track in init.mp4 (not freeze video-only on stub).
//  3. waitForInitialPlaylist must not release a <0.5s stub segment on grace expiry.
func TestBridgeHLSDuplicateBoundaryIDRsPreserveAudioAndFullGOP(t *testing.T) {
	h265Key := hlsMustB64(t, hlsTestH265KeyB64)
	h265P := hlsMustB64(t, hlsTestH265PB64)
	// Valid 16kHz mono AAC-LC ADTS frame (7B header + minimal payload).
	adts := []byte{0xFF, 0xF1, 0x60, 0x40, 0x01, 0x3F, 0xFC, 0x21, 0x10}

	cam := config.Device{
		ID: "imou-asap-dup-idr", Name: "Camera02", Host: "192.168.1.31", Port: 37777,
		Vendor: config.VendorDahua, Username: "admin", Password: "pw",
	}
	srv, key, _ := newTestBridgeServer(t, config.Device{}, cam, 2)

	var stream []dahua.MediaFrame
	// GOP #0: duplicate identical IDR at 0ms and 40ms, followed by AAC + 29 P-frames (2.0s @ 15fps).
	stream = append(stream,
		dahua.MediaFrame{Kind: dahua.FrameVideo, Codec: dahua.CodecH265, IsKeyframe: true, TimestampMs: 0, Payload: append([]byte(nil), h265Key...)},
		dahua.MediaFrame{Kind: dahua.FrameVideo, Codec: dahua.CodecH265, IsKeyframe: true, TimestampMs: 40, Payload: append([]byte(nil), h265Key...)},
		dahua.MediaFrame{Kind: dahua.FrameAudio, Codec: dahua.CodecAAC, TimestampMs: 64, SampleRate: 16000, Channels: 1, Payload: adts},
	)
	for i := 1; i <= 29; i++ {
		ts := int64(40 + i*67)
		stream = append(stream, dahua.MediaFrame{Kind: dahua.FrameVideo, Codec: dahua.CodecH265, IsKeyframe: false, TimestampMs: ts, Payload: h265P})
		if i%2 == 0 {
			stream = append(stream, dahua.MediaFrame{Kind: dahua.FrameAudio, Codec: dahua.CodecAAC, TimestampMs: ts, SampleRate: 16000, Channels: 1, Payload: adts})
		}
	}
	// GOP #1 (mid-clip .dav seam): duplicate identical IDR at 2050ms and 2117ms, then 29 P-frames.
	stream = append(stream,
		dahua.MediaFrame{Kind: dahua.FrameVideo, Codec: dahua.CodecH265, IsKeyframe: true, TimestampMs: 2050, Payload: append([]byte(nil), h265Key...)},
		dahua.MediaFrame{Kind: dahua.FrameVideo, Codec: dahua.CodecH265, IsKeyframe: true, TimestampMs: 2117, Payload: append([]byte(nil), h265Key...)},
		dahua.MediaFrame{Kind: dahua.FrameAudio, Codec: dahua.CodecAAC, TimestampMs: 2130, SampleRate: 16000, Channels: 1, Payload: adts},
	)
	for i := 1; i <= 29; i++ {
		ts := int64(2117 + i*67)
		stream = append(stream, dahua.MediaFrame{Kind: dahua.FrameVideo, Codec: dahua.CodecH265, IsKeyframe: false, TimestampMs: ts, Payload: h265P})
	}

	srv.bridge.hlsIngestOverride = func(ctx context.Context, tgt resolvedBridgeTarget, start, end time.Time) (clipFrameReader, error) {
		return &blockingTestFrameReader{frames: stream, holdAfter: -1}, nil
	}

	pl := doBridgeReq(srv, key, http.MethodGet,
		"/api/v1/bridge/hls/playlist.m3u8?mid=camera02&file=v_nvr_2026-12-06T03-55-00_300.mp4", "")
	if pl.Code != http.StatusOK {
		t.Fatalf("playlist failed: status=%d body=%s", pl.Code, pl.Body.String())
	}
	sid := pl.Header().Get("X-Clip-Session")
	sess := srv.bridge.hls.getBySID(sid)
	if sess == nil {
		t.Fatal("expected active session")
	}
	// Wait briefly for ingest to reach ready.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		sess.mu.Lock()
		st := sess.state
		sess.mu.Unlock()
		if st == "ready" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	sess.mu.Lock()
	segs := append([]clipSegMeta(nil), sess.segments...)
	hasAudio := sess.initCfg.HasAudio
	initBytes := append([]byte(nil), sess.initBytes...)
	sess.mu.Unlock()

	if len(segs) != 2 {
		t.Fatalf("expected exactly 2 full GOP segments (0 stub segments), got %d: %+v", len(segs), segs)
	}
	if segs[0].durSec < 1.5 {
		t.Fatalf("seg_000 duration = %.3fs, expected full ~2.0s GOP (not 0.04s stub)", segs[0].durSec)
	}
	if segs[1].durSec < 1.5 {
		t.Fatalf("seg_001 duration = %.3fs, expected full ~2.0s GOP (not 0.04s mid-clip stub)", segs[1].durSec)
	}
	if !hasAudio || !bytes.Contains(initBytes, []byte("mp4a")) {
		t.Fatalf("expected init.mp4 to preserve AAC audio track (HasAudio=%v, initLen=%d)", hasAudio, len(initBytes))
	}

	// Verify waitForInitialPlaylist refuses to release a sub-0.5s stub segment alone
	// on grace-window expiry while still streaming!
	sStub := &clipSession{
		state:       "streaming",
		segments:    []clipSegMeta{{idx: 0, durSec: 0.04}},
		bufferedSec: 0.04,
		firstSegAt:  time.Now().Add(-5 * time.Second), // already past 1500ms grace!
	}
	sStub.cond = sync.NewCond(&sStub.mu)
	wCtx, wCancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
	defer wCancel()
	if err := sStub.waitForInitialPlaylist(wCtx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("waitForInitialPlaylist must NOT release a 0.04s stub segment alone on grace expiry, got err=%v", err)
	}
}

// TestBridgeHLSZombieSessionSelfHealsAfterSpoolDirRemoved reproduces the
// Wave 3A Node #12 (77.88.201.237) zombie clipSession cache bug where external
// removal of /dev/shm/kspcam-clips/hls-<sid> left byKey/bySID pointing at a
// dead session whose playlist.m3u8 + init.mp4 kept returning HTTP 200 while
// seg_000.m4s returned HTTP 404 forever.
func TestBridgeHLSZombieSessionSelfHealsAfterSpoolDirRemoved(t *testing.T) {
	h265Key := hlsMustB64(t, hlsTestH265KeyB64)
	h265P := hlsMustB64(t, hlsTestH265PB64)

	cam := config.Device{
		ID: "imou-zombie-selfheal", Name: "Camera01", Host: "192.168.1.237", Port: 37777,
		Vendor: config.VendorDahua, Username: "admin", Password: "pw",
	}
	srv, key, _ := newTestBridgeServer(t, config.Device{}, cam, 1)

	makeStream := func() []dahua.MediaFrame {
		var out []dahua.MediaFrame
		// Two clean 2.0s GOPs so seg_000.m4s and seg_001.m4s both exist.
		for g := 0; g < 2; g++ {
			base := int64(g * 2000)
			out = append(out, dahua.MediaFrame{
				Kind: dahua.FrameVideo, Codec: dahua.CodecH265, IsKeyframe: true,
				TimestampMs: base, Payload: append([]byte(nil), h265Key...),
			})
			for i := 1; i < 30; i++ {
				out = append(out, dahua.MediaFrame{
					Kind: dahua.FrameVideo, Codec: dahua.CodecH265, IsKeyframe: false,
					TimestampMs: base + int64(i*67), Payload: h265P,
				})
			}
		}
		return out
	}

	var ingestRuns atomic.Int32
	srv.bridge.hlsIngestOverride = func(ctx context.Context, tgt resolvedBridgeTarget, start, end time.Time) (clipFrameReader, error) {
		ingestRuns.Add(1)
		return &blockingTestFrameReader{frames: makeStream(), holdAfter: -1}, nil
	}

	waitReady := func(sess *clipSession) {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			sess.mu.Lock()
			st := sess.state
			segs := len(sess.segments)
			sess.mu.Unlock()
			if st == "ready" && segs >= 2 {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("session %s did not reach ready with 2 segments in time", sess.sid)
	}

	clipQuery := "mid=camera01&file=v_nvr_2026-12-06T03-55-00_300.mp4"

	// 1. Initial request creates sid1 and reaches ready cleanly.
	pl1 := doBridgeReq(srv, key, http.MethodGet, "/api/v1/bridge/hls/playlist.m3u8?"+clipQuery, "")
	if pl1.Code != http.StatusOK {
		t.Fatalf("initial playlist failed: %d %s", pl1.Code, pl1.Body.String())
	}
	sid1 := pl1.Header().Get("X-Clip-Session")
	sess1 := srv.bridge.hls.getBySID(sid1)
	if sess1 == nil {
		t.Fatalf("expected active session %q", sid1)
	}
	waitReady(sess1)

	if seg := doBridgeReq(srv, key, http.MethodGet, "/api/v1/bridge/hls/seg_000.m4s?sid="+sid1+"&"+clipQuery, ""); seg.Code != http.StatusOK {
		t.Fatalf("initial seg_000 failed: %d %s", seg.Code, seg.Body.String())
	}

	// 2. Simulate external tmpfs cleanup / rm -rf /dev/shm/kspcam-clips/* wiping sess1.dir.
	if err := os.RemoveAll(sess1.dir); err != nil {
		t.Fatalf("remove spool dir: %v", err)
	}

	// getByKey / getBySID must immediately detect the missing spool dir and evict the zombie.
	if got := srv.bridge.hls.getByKey(sess1.key); got != nil {
		t.Fatalf("getByKey returned zombie session %s after spool dir removal", got.sid)
	}
	if got := srv.bridge.hls.getBySID(sid1); got != nil {
		t.Fatalf("getBySID returned zombie session %s after spool dir removal", got.sid)
	}

	// Subsequent playlist.m3u8 must self-heal transparently with a fresh sid2 != sid1.
	pl2 := doBridgeReq(srv, key, http.MethodGet, "/api/v1/bridge/hls/playlist.m3u8?"+clipQuery, "")
	if pl2.Code != http.StatusOK {
		t.Fatalf("self-healed playlist failed: %d %s", pl2.Code, pl2.Body.String())
	}
	sid2 := pl2.Header().Get("X-Clip-Session")
	if sid2 == "" || sid2 == sid1 {
		t.Fatalf("expected fresh sid != %q after spool deletion, got %q", sid1, sid2)
	}
	sess2 := srv.bridge.hls.getBySID(sid2)
	if sess2 == nil {
		t.Fatalf("expected active fresh session %q", sid2)
	}
	waitReady(sess2)

	if initRes := doBridgeReq(srv, key, http.MethodGet, "/api/v1/bridge/hls/init.mp4?sid="+sid2+"&"+clipQuery, ""); initRes.Code != http.StatusOK {
		t.Fatalf("self-healed init.mp4 failed: %d %s", initRes.Code, initRes.Body.String())
	}
	if segRes := doBridgeReq(srv, key, http.MethodGet, "/api/v1/bridge/hls/seg_000.m4s?sid="+sid2+"&"+clipQuery, ""); segRes.Code != http.StatusOK {
		t.Fatalf("self-healed seg_000.m4s failed: %d %s", segRes.Code, segRes.Body.String())
	}

	// 3. Delete sess2.dir and hit seg_000.m4s directly with stale sid2 + mid/file:
	//    resolveOrEnsureHLSSession must evict sid2 and transparently start sid3 -> HTTP 200!
	if err := os.RemoveAll(sess2.dir); err != nil {
		t.Fatalf("remove sess2 spool dir: %v", err)
	}
	segHealed := doBridgeReq(srv, key, http.MethodGet, "/api/v1/bridge/hls/seg_000.m4s?sid="+sid2+"&"+clipQuery, "")
	if segHealed.Code != http.StatusOK {
		t.Fatalf("direct seg_000 with stale sid failed to self-heal: %d %s", segHealed.Code, segHealed.Body.String())
	}
	sid3 := segHealed.Header().Get("X-Clip-Session")
	if sid3 == "" || sid3 == sid2 {
		t.Fatalf("expected direct seg_000 self-heal to mint fresh sid != %q, got %q", sid2, sid3)
	}
	sess3 := srv.bridge.hls.getBySID(sid3)
	if sess3 == nil {
		t.Fatalf("expected active session %q", sid3)
	}
	waitReady(sess3)

	// 4. Delete ONLY seg_001.m4s (leaving dir & seg_000.m4s intact):
	//    serveHLSSegmentByIdx hits os.ErrNotExist on os.Open, returns 404 ONCE,
	//    and MUST evict sess3 so the very next playlist.m3u8 self-heals to sid4!
	if err := os.Remove(filepath.Join(sess3.dir, "seg_001.m4s")); err != nil {
		t.Fatalf("remove seg_001.m4s: %v", err)
	}
	segMissing := doBridgeReq(srv, key, http.MethodGet, "/api/v1/bridge/hls/seg_001.m4s?sid="+sid3, "")
	if segMissing.Code != http.StatusNotFound {
		t.Fatalf("expected 404 when seg_001.m4s deleted directly, got %d", segMissing.Code)
	}
	if got := srv.bridge.hls.getBySID(sid3); got != nil {
		t.Fatalf("serveHLSSegmentByIdx failed to evict session %s after os.ErrNotExist", sid3)
	}

	pl4 := doBridgeReq(srv, key, http.MethodGet, "/api/v1/bridge/hls/playlist.m3u8?"+clipQuery, "")
	if pl4.Code != http.StatusOK {
		t.Fatalf("post-404 self-healed playlist failed: %d %s", pl4.Code, pl4.Body.String())
	}
	sid4 := pl4.Header().Get("X-Clip-Session")
	if sid4 == "" || sid4 == sid3 {
		t.Fatalf("expected fresh sid != %q after seg_001 eviction, got %q", sid3, sid4)
	}
	sess4 := srv.bridge.hls.getBySID(sid4)
	if sess4 == nil {
		t.Fatalf("expected active session %q", sid4)
	}
	waitReady(sess4)

	if seg4 := doBridgeReq(srv, key, http.MethodGet, "/api/v1/bridge/hls/seg_001.m4s?sid="+sid4+"&"+clipQuery, ""); seg4.Code != http.StatusOK {
		t.Fatalf("rebuilt seg_001.m4s failed: %d %s", seg4.Code, seg4.Body.String())
	}

	// 5. findEnclosingSession (used by /clip.mp4 reuse) must also evict zombies cleanly.
	if err := os.RemoveAll(sess4.dir); err != nil {
		t.Fatalf("remove sess4 spool dir: %v", err)
	}
	if got, _, _, _ := srv.bridge.hls.findEnclosingSession(sess4.sourceID, sess4.channel, sess4.start, sess4.end); got != nil {
		t.Fatalf("findEnclosingSession returned zombie session %s after spool dir removal", got.sid)
	}
	if got := srv.bridge.hls.getBySID(sid4); got != nil {
		t.Fatalf("findEnclosingSession did not evict zombie session %s from bySID", sid4)
	}

	if runs := ingestRuns.Load(); runs < 4 {
		t.Fatalf("expected at least 4 fresh ingest runs across self-heals, got %d", runs)
	}
}

// TestBridgeHLSDahuaNVRDVRIPFailureCachedAcrossClips reproduces the Wave 3A
// Node #15 (77.88.205.43 Konoha Premium, camera02) bug where buildIngestLanes
// passed cacheFailOnZeroFrames=false into openDahuaDVRIPLane for !IsCamSD
// targets, making markDahuaDVRIPFailed dead code and causing a 12s DVRIP
// timeout on every clip and every seek.
func TestBridgeHLSDahuaNVRDVRIPFailureCachedAcrossClips(t *testing.T) {
	// Immediate-EOF TCP listener simulating a device whose DVRIP port rejects
	// or closes without returning DHAV frames (fails fast without 6s wait).
	eofLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer eofLn.Close()
	go func() {
		for {
			c, err := eofLn.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()
	eofPort := eofLn.Addr().(*net.TCPAddr).Port

	nvr := config.Device{
		ID: "imou-misflagged-nvr", Name: "Camera02-NVR", Host: "127.0.0.1", Port: eofPort,
		Vendor: config.VendorDahua, Username: "admin", Password: "pw", IsNVR: true,
	}
	srv, _, _ := newTestBridgeServer(t, nvr, config.Device{}, 1)
	// Simulate dahua-cgi already failed & cached on clip #1 (as observed on 205.43).
	srv.bridge.hostCaps.markDahuaCGIFailed(nvr.Host)

	tgt := resolvedBridgeTarget{
		Mid: "camera02", Source: nvr, Channel: 0, IsCamSD: false,
	}
	// Use a historical clip (>90s old) since live-tail (<90s) CGI timeouts
	// intentionally skip the 30m host-wide dahua-cgi blacklist.
	start := time.Now().Add(-15 * time.Minute)
	end := time.Now().Add(-10 * time.Minute)

	// 1. Cold !IsCamSD target tries dahua-dvrip -> dahua-rtsp.
	lanes1 := srv.bridge.buildIngestLanes(tgt, start, end)
	if got := strings.Join(laneNames(lanes1), ","); got != "dahua-dvrip,dahua-rtsp" {
		t.Fatalf("clip #1 lanes = %q, want dahua-dvrip,dahua-rtsp", got)
	}

	// 2. Context cancellation during DVRIP probe must NOT poison the cache.
	if shouldCacheDahuaDVRIPFailure(context.Canceled) {
		t.Fatal("shouldCacheDahuaDVRIPFailure must return false for context.Canceled")
	}
	cancelCtx, cancelFn := context.WithCancel(context.Background())
	cancelFn()
	if _, err := lanes1[0].open(cancelCtx); err == nil {
		t.Fatal("expected canceled DVRIP open to fail")
	}
	if srv.bridge.hostCaps.isDahuaDVRIPFailed(nvr.Host) {
		t.Fatal("canceled context must NOT cache dahuaDVRIPFailed")
	}

	// 3. Real 0-frame DVRIP failure via the actual buildIngestLanes closure MUST
	//    mark hostCaps.isDahuaDVRIPFailed(host) == true so clip #2 / ?seek= skips
	//    dahua-dvrip in 0ms and goes straight to dahua-rtsp!
	if _, err := lanes1[0].open(context.Background()); err == nil {
		t.Fatal("expected EOF DVRIP lane to fail with 0 frames")
	}
	if !srv.bridge.hostCaps.isDahuaDVRIPFailed(nvr.Host) {
		t.Fatal("buildIngestLanes !IsCamSD dahua-dvrip failure did NOT set dahuaDVRIPFailed in hostCaps")
	}

	lanes2 := srv.bridge.buildIngestLanes(tgt, start.Add(150*time.Second), end)
	if got := strings.Join(laneNames(lanes2), ","); got != "dahua-rtsp" {
		t.Fatalf("clip #2 (?seek=150) lanes = %q, want dahua-rtsp (0ms skip of dahua-dvrip)", got)
	}
}

func packTestDHAVTime(year, month, day, hour, min, sec int) uint32 {
	return uint32((year-2000)&0x3F)<<26 |
		uint32(month&0x0F)<<22 |
		uint32(day&0x1F)<<17 |
		uint32(hour&0x1F)<<12 |
		uint32(min&0x3F)<<6 |
		uint32(sec&0x3F)
}

func buildBridgeTestDHAVPacket(frameType byte, seq, packedTime uint32, ptsMs uint16, ext, payload []byte) []byte {
	frameLen := uint32(24 + len(ext) + len(payload) + 8)
	buf := make([]byte, frameLen)
	copy(buf[0:4], "DHAV")
	buf[4] = frameType
	binary.LittleEndian.PutUint32(buf[8:12], seq)
	binary.LittleEndian.PutUint32(buf[12:16], frameLen)
	binary.LittleEndian.PutUint32(buf[16:20], packedTime)
	binary.LittleEndian.PutUint16(buf[20:22], ptsMs)
	buf[22] = byte(len(ext))
	var sum byte
	for i := 0; i < 23; i++ {
		sum += buf[i]
	}
	buf[23] = sum
	copy(buf[24:24+len(ext)], ext)
	copy(buf[24+len(ext):], payload)
	copy(buf[frameLen-8:frameLen-4], "dhav")
	binary.LittleEndian.PutUint32(buf[frameLen-4:frameLen], frameLen)
	return buf
}

// TestBridgeHLSDHAVRecycledClusterDoesNotTruncateTopOfHourOrBoundaryClip
// reproduces the Wave 4B Node #1 (77.88.200.14) DHFS recycled-cluster bug
// end-to-end through newDHAVFrameReader for both top-of-hour (07:00:00) and
// hour-crossing (06:59:50) clips.
func TestBridgeHLSDHAVRecycledClusterDoesNotTruncateTopOfHourOrBoundaryClip(t *testing.T) {
	extH265 := []byte{0x80, 0x00, 240, 135, 0x81, 0x00, 0x0C, 25}
	h265Key := hlsMustB64(t, hlsTestH265KeyB64)
	h265P := hlsMustB64(t, hlsTestH265PB64)
	tz := time.FixedZone("ICT", 7*3600)

	appendFrames := func(dst *bytes.Buffer, base time.Time, count int, startPTS uint16) {
		for i := 0; i < count; i++ {
			ft := byte(0xFC)
			var ext []byte
			payload := h265P
			if i%50 == 0 {
				ft = 0xFD
				ext = extH265
				payload = h265Key
			}
			ts := base.Add(time.Duration(i*40) * time.Millisecond)
			pt := packTestDHAVTime(ts.Year(), int(ts.Month()), ts.Day(), ts.Hour(), ts.Minute(), ts.Second())
			dst.Write(buildBridgeTestDHAVPacket(ft, uint32(i+1), pt, startPTS+uint16(i*40), ext, payload))
		}
	}

	readAll := func(r *dhavFrameReader) []dahua.MediaFrame {
		t.Helper()
		var out []dahua.MediaFrame
		for {
			f, err := r.ReadFrame(context.Background())
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				t.Fatalf("ReadFrame error: %v", err)
			}
			out = append(out, f)
		}
		return out
	}

	staleBase := time.Date(2026, 11, 18, 5, 19, 18, 0, tz)

	// Case A: Top-of-hour 07:00:00..07:05:00 with 128 leading 18-day-old frames
	// followed by 250 real frames (10s @ 25fps). Must drop all 128 stale frames
	// and read all 250 real frames without truncating at ~3s!
	startA := time.Date(2026, 12, 6, 7, 0, 0, 0, tz)
	endA := startA.Add(5 * time.Minute)
	var streamA bytes.Buffer
	appendFrames(&streamA, staleBase, 128, 20410)
	appendFrames(&streamA, startA.Add(-2*time.Second), 250, 65242)

	rA := newDHAVFrameReader(io.NopCloser(bytes.NewReader(streamA.Bytes())), nil, startA, endA, 300_000, "dahua-cgi")
	framesA := readAll(rA)
	if len(framesA) != 250 {
		t.Fatalf("Case A (07:00:00): got %d frames, want 250 real frames (0 stale, no premature EOF)", len(framesA))
	}
	if spanA := framesA[len(framesA)-1].TimestampMs - framesA[0].TimestampMs; spanA < 9500 || spanA > 10500 {
		t.Fatalf("Case A span = %dms, want ~9960ms", spanA)
	}

	// Case B: Hour-crossing 06:59:50..07:05:00 with 200 real frames -> 128 stale
	// 18-day-old frames at the hourly boundary -> 250 real frames. Must deliver
	// all 450 real frames continuously (~18s) without truncating at the seam!
	startB := time.Date(2026, 12, 6, 6, 59, 50, 0, tz)
	endB := startB.Add(5 * time.Minute)
	var streamB bytes.Buffer
	appendFrames(&streamB, startB, 200, 57242)
	appendFrames(&streamB, staleBase, 128, 20410)
	appendFrames(&streamB, startB.Add(8*time.Second), 250, 65242)

	rB := newDHAVFrameReader(io.NopCloser(bytes.NewReader(streamB.Bytes())), nil, startB, endB, 300_000, "dahua-cgi")
	framesB := readAll(rB)
	if len(framesB) != 450 {
		t.Fatalf("Case B (06:59:50): got %d frames, want 450 real frames (0 stale, no boundary truncation)", len(framesB))
	}
	if spanB := framesB[len(framesB)-1].TimestampMs - framesB[0].TimestampMs; spanB < 17000 || spanB > 19000 {
		t.Fatalf("Case B span = %dms, want ~17960ms", spanB)
	}
}

type chanTestFrameReader struct {
	ch <-chan dahua.MediaFrame
}

func (r *chanTestFrameReader) Transport() string { return "mock-chan" }
func (r *chanTestFrameReader) SpeedX() float64   { return 10.0 }
func (r *chanTestFrameReader) Close() error      { return nil }
func (r *chanTestFrameReader) ReadFrame(ctx context.Context) (dahua.MediaFrame, error) {
	select {
	case f, ok := <-r.ch:
		if !ok {
			return dahua.MediaFrame{}, io.EOF
		}
		return f, nil
	case <-ctx.Done():
		return dahua.MediaFrame{}, ctx.Err()
	}
}

// TestBridgeHLSDualPPSAlternatingGOPsDecodesHLSAndFaststartMP4 reproduces the
// Wave 4B Node #22 (77.88.205.82 KBVision 30ch NVR, camera05) alternating
// dual-PPS HEVC stream end-to-end across:
//  1. Streaming viewer observing seg_000 (v0) before seg_001 (v1) arrives:
//     append-only #EXT-X-MAP transition (v0 -> v1), immutable init v0/v1,
//     ?seek= landing on v1, unified v1 map once ready, and 0-error ffmpeg decode
//     on BOTH live HTTP playlist.m3u8 AND +faststart /clip.mp4!
//  2. Fast NVR where seg_000 + seg_001 ingest before any client observes init:
//     v0 promoted in place with [PPS0, PPS1] and 0-error ffmpeg HLS decode!
func TestBridgeHLSDualPPSAlternatingGOPsDecodesHLSAndFaststartMP4(t *testing.T) {
	const testH265KeyPPS1B64 = "AAAAAUABDAH//wFgAAADAJAAAAMAAAMAPJKAkAAAAAFCAQEBYAAAAwCQAAADAAADADygCggLn3lkqSTK8BaAgAAAAwCAAAAMhAAAAAFEAVBcrRiQAAAAASgBk8dZQKog98+A//HMH8mEffi2uvrNYbXjwQIt4KgXlgNMThqe0JMAAAMAJMAAFMAAAAMAAAMACgg="
	key0 := hlsMustB64(t, hlsTestH265KeyB64)
	key1 := hlsMustB64(t, testH265KeyPPS1B64)
	ffmpegPath, _ := exec.LookPath("ffmpeg")

	nvr := config.Device{
		ID: "kbvision-dual-pps", Name: "NVR-HoangTom", Host: "192.168.1.82", Port: 37777,
		Vendor: config.VendorDahua, Username: "admin", Password: "pw", IsNVR: true,
	}
	cam := config.Device{
		ID: "cam01-dual-pps", Name: "Camera01", Host: "192.168.1.83", Port: 37777,
		Vendor: config.VendorDahua, Username: "admin", Password: "pw",
		NVRID: nvr.ID, NVRChannel: 0,
	}
	srv, bridgeKey, _ := newTestBridgeServer(t, nvr, cam, 2)

	// --- Subtest 1: Streaming mid-clip PPS upgrade (viewer fetches playlist + init v0 after seg_000) ---
	frameCh := make(chan dahua.MediaFrame, 8)
	srv.bridge.hlsIngestOverride = func(ctx context.Context, tgt resolvedBridgeTarget, start, end time.Time) (clipFrameReader, error) {
		return &chanTestFrameReader{ch: frameCh}, nil
	}

	// Send GOP #0 (0ms, pps_id=0) + GOP #1 IDR (2000ms, pps_id=1) so GOP #0 flushes
	// as 2.0s seg_000 (v0) while GOP #1 stays buffered awaiting GOP #2!
	frameCh <- dahua.MediaFrame{Kind: dahua.FrameVideo, Codec: dahua.CodecH265, IsKeyframe: true, TimestampMs: 0, Payload: key0}
	frameCh <- dahua.MediaFrame{Kind: dahua.FrameVideo, Codec: dahua.CodecH265, IsKeyframe: true, TimestampMs: 2000, Payload: key1}

	clipQ1 := "mid=camera01&file=v_nvr_2026-12-06T09-05-00_300.mp4"
	plStream1 := doBridgeReq(srv, bridgeKey, http.MethodGet, "/api/v1/bridge/hls/playlist.m3u8?"+clipQ1, "")
	if plStream1.Code != http.StatusOK {
		t.Fatalf("streaming playlist #1 failed: %d %s", plStream1.Code, plStream1.Body.String())
	}
	sid := plStream1.Header().Get("X-Clip-Session")
	map0 := fmt.Sprintf(`#EXT-X-MAP:URI="init.mp4?sid=%s"`, sid)
	map1 := fmt.Sprintf(`#EXT-X-MAP:URI="init.mp4?sid=%s.v1"`, sid)
	if !strings.Contains(plStream1.Body.String(), map0) || strings.Contains(plStream1.Body.String(), map1) {
		t.Fatalf("streaming playlist #1 want v0 only, got:\n%s", plStream1.Body.String())
	}
	in0 := doBridgeReq(srv, bridgeKey, http.MethodGet, "/api/v1/bridge/hls/init.mp4?sid="+sid+"&"+clipQ1, "")
	if in0.Code != http.StatusOK {
		t.Fatalf("init v0 failed: %d", in0.Code)
	}

	// Now send GOP #2 (4000ms, pps_id=0) & GOP #3 (6000ms, pps_id=1) — flushes seg_001 (v1)
	// and seg_002 (v1) while still streaming (not EOF yet)!
	frameCh <- dahua.MediaFrame{Kind: dahua.FrameVideo, Codec: dahua.CodecH265, IsKeyframe: true, TimestampMs: 4000, Payload: key0}
	frameCh <- dahua.MediaFrame{Kind: dahua.FrameVideo, Codec: dahua.CodecH265, IsKeyframe: true, TimestampMs: 6000, Payload: key1}

	sess := srv.bridge.hls.getBySID(sid)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		sess.mu.Lock()
		n := len(sess.segments)
		sess.mu.Unlock()
		if n >= 3 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	plStream2 := doBridgeReq(srv, bridgeKey, http.MethodGet, "/api/v1/bridge/hls/playlist.m3u8?"+clipQ1, "")
	if plStream2.Code != http.StatusOK {
		t.Fatalf("streaming playlist #2 failed: %d %s", plStream2.Code, plStream2.Body.String())
	}
	body2 := plStream2.Body.String()
	if strings.Count(body2, map0) != 1 || strings.Count(body2, map1) != 1 {
		t.Fatalf("streaming playlist #2 expected append-only v0->v1 transition, got:\n%s", body2)
	}
	if strings.Index(body2, map0) > strings.Index(body2, "seg_000.m4s") ||
		strings.Index(body2, "seg_000.m4s") > strings.Index(body2, map1) ||
		strings.Index(body2, map1) > strings.Index(body2, "seg_001.m4s") {
		t.Fatalf("unexpected streaming #EXT-X-MAP ordering:\n%s", body2)
	}

	// Verify init v0 stays immutable while init v1 carries merged [PPS0, PPS1].
	in0Again := doBridgeReq(srv, bridgeKey, http.MethodGet, "/api/v1/bridge/hls/init.mp4?sid="+sid+"&"+clipQ1, "")
	in1 := doBridgeReq(srv, bridgeKey, http.MethodGet, "/api/v1/bridge/hls/init.mp4?sid="+sid+".v1&"+clipQ1, "")
	if !bytes.Equal(in0.Body.Bytes(), in0Again.Body.Bytes()) {
		t.Fatal("init v0 bytes mutated after v1 was published")
	}
	if in1.Code != http.StatusOK || in1.Body.Len() <= in0.Body.Len() {
		t.Fatalf("expected init v1 (%dB) > init v0 (%dB), status=%d", in1.Body.Len(), in0.Body.Len(), in1.Code)
	}
	if got := in1.Header().Get("X-Clip-Session"); got != sid {
		t.Fatalf("init v1 X-Clip-Session=%q, want %q", got, sid)
	}

	// Finish ingest (flushes seg_003, transitions state=ready).
	close(frameCh)
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		sess.mu.Lock()
		st := sess.state
		sess.mu.Unlock()
		if st == "ready" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Ready VOD playlist must emit a single unified superset v1 map covering seg_000..seg_003.
	plReady := doBridgeReq(srv, bridgeKey, http.MethodGet, "/api/v1/bridge/hls/playlist.m3u8?"+clipQ1, "")
	if plReady.Code != http.StatusOK {
		t.Fatalf("ready playlist failed: %d", plReady.Code)
	}
	if strings.Count(plReady.Body.String(), map1) != 1 || strings.Contains(plReady.Body.String(), map0) {
		t.Fatalf("ready playlist must unify on single superset v1 map, got:\n%s", plReady.Body.String())
	}

	// ?seek=4 slicing into seg_002 must also emit v1 map!
	plSeek := doBridgeReq(srv, bridgeKey, http.MethodGet, "/api/v1/bridge/hls/playlist.m3u8?"+clipQ1+"&seek=4", "")
	if plSeek.Code != http.StatusOK || !strings.Contains(plSeek.Body.String(), map1) {
		t.Fatalf("seek playlist did not emit v1 map: status=%d body=%s", plSeek.Code, plSeek.Body.String())
	}

	// Validate BOTH +faststart /clip.mp4 AND live HTTP playlist.m3u8 with ffmpeg!
	mp4Res := doBridgeReq(srv, bridgeKey, http.MethodGet, "/api/v1/bridge/clip.mp4?"+clipQ1+"&download=1", "")
	if mp4Res.Code != http.StatusOK || mp4Res.Body.Len() == 0 {
		t.Fatalf("clip.mp4 download failed: status=%d len=%d", mp4Res.Code, mp4Res.Body.Len())
	}
	if ffmpegPath != "" {
		mp4Path := filepath.Join(t.TempDir(), "dual_pps_faststart.mp4")
		if err := os.WriteFile(mp4Path, mp4Res.Body.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command(ffmpegPath, "-nostdin", "-v", "error", "-i", mp4Path, "-f", "null", "-").CombinedOutput(); err != nil || len(out) > 0 {
			t.Fatalf("ffmpeg decode dual-PPS faststart MP4 failed: err=%v stderr=%s", err, out)
		}

		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			r.Header.Set("X-Kspcam-Key", bridgeKey)
			srv.Handler().ServeHTTP(w, r)
		}))
		defer ts.Close()
		hlsURL := ts.URL + "/api/v1/bridge/hls/playlist.m3u8?" + clipQ1
		if out, err := exec.Command(ffmpegPath, "-nostdin", "-v", "error", "-i", hlsURL, "-f", "null", "-").CombinedOutput(); err != nil || len(out) > 0 {
			t.Fatalf("ffmpeg decode dual-PPS HLS playlist.m3u8 failed: err=%v stderr=%s", err, out)
		}

		// --- Subtest 2: Fast NVR where all 4 alternating GOPs ingest before first client fetch ---
		fastStream := []dahua.MediaFrame{
			{Kind: dahua.FrameVideo, Codec: dahua.CodecH265, IsKeyframe: true, TimestampMs: 0, Payload: key0},
			{Kind: dahua.FrameVideo, Codec: dahua.CodecH265, IsKeyframe: true, TimestampMs: 2000, Payload: key1},
			{Kind: dahua.FrameVideo, Codec: dahua.CodecH265, IsKeyframe: true, TimestampMs: 4000, Payload: key0},
			{Kind: dahua.FrameVideo, Codec: dahua.CodecH265, IsKeyframe: true, TimestampMs: 6000, Payload: key1},
		}
		srv.bridge.hlsIngestOverride = func(ctx context.Context, tgt resolvedBridgeTarget, start, end time.Time) (clipFrameReader, error) {
			return &blockingTestFrameReader{frames: fastStream, holdAfter: -1}, nil
		}
		clipQ2 := "mid=camera01&file=v_nvr_2026-12-06T09-10-00_300.mp4"
		plFast := doBridgeReq(srv, bridgeKey, http.MethodGet, "/api/v1/bridge/hls/playlist.m3u8?"+clipQ2, "")
		if plFast.Code != http.StatusOK {
			t.Fatalf("fast NVR playlist failed: %d", plFast.Code)
		}
		hlsURL2 := ts.URL + "/api/v1/bridge/hls/playlist.m3u8?" + clipQ2
		if out, err := exec.Command(ffmpegPath, "-nostdin", "-v", "error", "-i", hlsURL2, "-f", "null", "-").CombinedOutput(); err != nil || len(out) > 0 {
			t.Fatalf("ffmpeg decode fast-NVR dual-PPS HLS playlist.m3u8 failed: err=%v stderr=%s", err, out)
		}
	}
}
