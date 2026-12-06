package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/fmp4"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/shinobi"
)

func TestBuildDahuaRTSPURLCustomAndDefaultPort(t *testing.T) {
	start := time.Date(2026, 12, 3, 18, 0, 0, 0, time.Local)
	end := start.Add(5 * time.Minute)

	cases := []struct {
		name     string
		port     int
		pass     string
		wantHost string
	}{
		{name: "custom_12345", port: 12345, pass: "secret", wantHost: "rtsp://admin:secret@192.168.1.250:12345/cam/playback?channel=1&subtype=0&starttime=2026_12_03_18_00_00&endtime=2026_12_03_18_05_00"},
		{name: "zero_defaults_554", port: 0, pass: "secret", wantHost: "rtsp://admin:secret@192.168.1.250:554/cam/playback?channel=1&subtype=0&starttime=2026_12_03_18_00_00&endtime=2026_12_03_18_05_00"},
		{name: "negative_defaults_554", port: -1, pass: "secret", wantHost: "rtsp://admin:secret@192.168.1.250:554/cam/playback?channel=1&subtype=0&starttime=2026_12_03_18_00_00&endtime=2026_12_03_18_05_00"},
		{name: "overflow_defaults_554", port: 70000, pass: "p@ss/w", wantHost: "rtsp://admin:p%40ss%2Fw@192.168.1.250:554/cam/playback?channel=1&subtype=0&starttime=2026_12_03_18_00_00&endtime=2026_12_03_18_05_00"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := buildDahuaRTSPURL("192.168.1.250", tc.port, "admin", tc.pass, 0, start, end)
			if got != tc.wantHost {
				t.Fatalf("buildDahuaRTSPURL(port=%d) = %q, want %q", tc.port, got, tc.wantHost)
			}
		})
	}
}

// startFakeDahuaRTSPConfigDVRIP listens on 127.0.0.1:0 speaking just enough
// Dahua DVRIP login + configManager.getConfig("RTSP") to test auto-discovery.
func startFakeDahuaRTSPConfigDVRIP(t *testing.T, rtspPort int) (int, *atomic.Int32) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen fake DVRIP: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	var calls atomic.Int32
	go func() {
		const headerLen = 32
		const sessID = uint32(0x11223344)
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				hdr := make([]byte, headerLen)
				for {
					if _, err := io.ReadFull(conn, hdr); err != nil {
						return
					}
					magic := binary.BigEndian.Uint32(hdr[0:4])
					chunkLen := binary.LittleEndian.Uint32(hdr[4:8])
					payload := make([]byte, chunkLen)
					if chunkLen > 0 {
						if _, err := io.ReadFull(conn, payload); err != nil {
							return
						}
					}
					switch magic {
					case 0xa0010000:
						body := []byte("Realm:Login to CAM10\r\nRandom:12345678\r\n\r\n")
						rh := make([]byte, headerLen)
						binary.BigEndian.PutUint32(rh[0:4], 0xb0000000)
						binary.LittleEndian.PutUint32(rh[4:8], uint32(len(body)))
						_, _ = conn.Write(append(rh, body...))
					case 0xa0050000:
						rh := make([]byte, headerLen)
						binary.BigEndian.PutUint32(rh[0:4], 0xb0000000)
						rh[9] = 0x08
						binary.LittleEndian.PutUint32(rh[16:20], sessID)
						_, _ = conn.Write(rh)
					case 0xf6000000:
						var req struct {
							ID     int             `json:"id"`
							Method string          `json:"method"`
							Params json.RawMessage `json:"params"`
						}
						_ = json.Unmarshal(bytes.TrimRight(payload, "\x00 \r\n"), &req)
						calls.Add(1)
						resp := map[string]any{
							"id":      req.ID,
							"session": sessID,
							"result":  true,
							"params": map[string]any{
								"table": map[string]any{
									"Enable": true,
									"Port":   rtspPort,
								},
							},
						}
						out, _ := json.Marshal(resp)
						rh := make([]byte, headerLen)
						binary.BigEndian.PutUint32(rh[0:4], 0xf6000000)
						binary.LittleEndian.PutUint32(rh[4:8], uint32(len(out)))
						binary.LittleEndian.PutUint32(rh[8:12], uint32(req.ID))
						binary.LittleEndian.PutUint32(rh[16:20], uint32(len(out)))
						binary.LittleEndian.PutUint32(rh[24:28], sessID)
						_, _ = conn.Write(append(rh, out...))
					}
				}
			}(c)
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port, &calls
}

func startFakeCustomPortDahuaRTSPServer(t *testing.T) (port int, describeHits *atomic.Int32) {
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
		"a=control:trackID=0",
		"",
	}, "\r\n")

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen fake RTSP: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	var hits atomic.Int32
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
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
						hits.Add(1)
						_, _ = fmt.Fprintf(conn, "RTSP/1.0 200 OK\r\nCSeq: %s\r\nContent-Type: application/sdp\r\nContent-Length: %d\r\n\r\n%s",
							cseq, len(sdp), sdp)
					case "SETUP":
						_, _ = fmt.Fprintf(conn, "RTSP/1.0 200 OK\r\nCSeq: %s\r\nSession: CAM10SESS\r\nTransport: RTP/AVP/TCP;unicast;interleaved=0-1\r\n\r\n", cseq)
					case "PLAY":
						_, _ = fmt.Fprintf(conn, "RTSP/1.0 200 OK\r\nCSeq: %s\r\nSession: CAM10SESS\r\nScale: 4.000\r\n\r\n", cseq)
						var seq uint16 = 1
						var ts uint32 = 0
						// Emit 2 GOPs (25fps, 1.0s each) fast so cadence probe succeeds as rtsp-4x!
						for g := 0; g < 2; g++ {
							_, _ = conn.Write(wrapTestInterleaved(0, buildTestRTPPkt(96, true, seq, ts, idr)))
							seq++
							ts += 3600 // 40ms @ 90kHz
							for p := 0; p < 24; p++ {
								_, _ = conn.Write(wrapTestInterleaved(0, buildTestRTPPkt(96, true, seq, ts, pSlice)))
								seq++
								ts += 3600
							}
						}
						return
					case "TEARDOWN":
						_, _ = fmt.Fprintf(conn, "RTSP/1.0 200 OK\r\nCSeq: %s\r\n\r\n", cseq)
						return
					}
				}
			}(c)
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port, &hits
}

func TestBridgeDahuaCustomRTSPPortResolutionPrecedenceAndDiscovery(t *testing.T) {
	ctx := context.Background()

	// 1. Mock Shinobi server announcing camera10 on custom port 12345 (plus a stopped
	//    stale monitor on 554 for the same IP, plus an HTTP bridge monitor on 2028).
	var shinobiHits atomic.Int32
	shinobiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		shinobiHits.Add(1)
		mons := []map[string]any{
			{
				"mid":      "camera10_old",
				"mode":     "stop",
				"host":     "192.168.1.250",
				"port":     "554",
				"protocol": "rtsp",
				"details":  `{"auto_host":"rtsp://admin:pw@192.168.1.250:554/cam/realmonitor?channel=1&subtype=0"}`,
			},
			{
				"mid":      "camera10",
				"mode":     "record",
				"host":     "192.168.1.250",
				"port":     "12345",
				"protocol": "rtsp",
				"details":  `{"auto_host":"rtsp://admin:pw@192.168.1.250:12345/cam/realmonitor?channel=1&subtype=0"}`,
			},
			{
				"mid":      "camera_http",
				"mode":     "idle",
				"host":     "192.168.1.251",
				"port":     "2028",
				"protocol": "http",
				"details":  `{"auto_host":"http://192.168.1.251:2028/api/v1/bridge/stream?id=x"}`,
			},
		}
		_ = json.NewEncoder(w).Encode(mons)
	}))
	defer shinobiSrv.Close()

	srv, _, _ := newTestBridgeServer(t, config.Device{}, config.Device{}, 2)
	srv.shinobi = shinobi.NewClient(shinobiSrv.URL, "testkey", "testgroup")

	// A. Explicit device.RTSPPort wins over everything (0 network calls).
	devExplicit := config.Device{Host: "192.168.1.250", Port: 37777, RTSPPort: 15544, Vendor: config.VendorDahua}
	if got := srv.bridge.resolveDahuaRTSPPort(ctx, devExplicit); got != 15544 {
		t.Fatalf("explicit RTSPPort = %d, want 15544", got)
	}
	if shinobiHits.Load() != 0 {
		t.Fatalf("explicit RTSPPort should not query Shinobi, got %d hits", shinobiHits.Load())
	}

	// B. Pre-populated b.rtspPorts[host] wins without network calls.
	srv.bridge.rtspPortMu.Lock()
	srv.bridge.rtspPorts["192.168.1.249"] = 18554
	srv.bridge.rtspPortMu.Unlock()
	devCachedMap := config.Device{Host: "192.168.1.249", Port: 37777, Vendor: config.VendorDahua}
	if got := srv.bridge.resolveDahuaRTSPPort(ctx, devCachedMap); got != 18554 {
		t.Fatalf("b.rtspPorts[host] = %d, want 18554", got)
	}

	// C. Shinobi monitor URL discovery learns active :12345 (preferring active over stopped :554)
	//    and caches it so subsequent lookups make 0 additional Shinobi HTTP calls.
	devCam10 := config.Device{Host: "192.168.1.250", Port: 37777, Vendor: config.VendorDahua}
	if got := srv.bridge.resolveDahuaRTSPPort(ctx, devCam10); got != 12345 {
		t.Fatalf("Shinobi discovery for camera10 = %d, want 12345", got)
	}
	if got := srv.bridge.resolveDahuaRTSPPort(ctx, devCam10); got != 12345 {
		t.Fatalf("cached camera10 port = %d, want 12345", got)
	}
	if shinobiHits.Load() != 1 {
		t.Fatalf("Shinobi should be queried once and cached, got %d hits", shinobiHits.Load())
	}

	// D. HTTP monitor (port 2028) MUST NOT be mistaken for an RTSP port!
	//    Using a closed loopback port so DVRIP fallback returns immediately without 3s timeout.
	devHTTPOnly := config.Device{Host: "192.168.1.251", Port: 37777, Vendor: config.VendorDahua}
	if got := srv.bridge.resolveConfiguredRTSPPort(ctx, devHTTPOnly); got != 0 {
		t.Fatalf("HTTP monitor port leaked into RTSP resolution: got %d, want 0", got)
	}

	// E. DVRIP configManager.getConfig("RTSP") auto-discovery when Shinobi is nil!
	dvripPort, dvripCalls := startFakeDahuaRTSPConfigDVRIP(t, 12345)
	srv2, _, _ := newTestBridgeServer(t, config.Device{}, config.Device{}, 2)
	devDVRIP := config.Device{
		Host: "127.0.0.1", Port: dvripPort, Vendor: config.VendorDahua, Username: "admin", Password: "pw",
	}
	if got := srv2.bridge.resolveDahuaRTSPPort(ctx, devDVRIP); got != 12345 {
		t.Fatalf("DVRIP RTSP port discovery = %d, want 12345", got)
	}
	if got := srv2.bridge.resolveDahuaRTSPPort(ctx, devDVRIP); got != 12345 {
		t.Fatalf("cached DVRIP RTSP port = %d, want 12345", got)
	}
	if dvripCalls.Load() != 1 {
		t.Fatalf("DVRIP RTSP config should be queried once and cached, got %d calls", dvripCalls.Load())
	}

	// F. Default fallback 554 when neither config, b.rtspPorts, Shinobi, nor DVRIP provides a port.
	closedLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closedPort := closedLn.Addr().(*net.TCPAddr).Port
	_ = closedLn.Close()

	srv3, _, _ := newTestBridgeServer(t, config.Device{}, config.Device{}, 2)
	devDefault := config.Device{Host: "127.0.0.1", Port: closedPort, Vendor: config.VendorDahua}
	if got := srv3.bridge.resolveDahuaRTSPPort(ctx, devDefault); got != 554 {
		t.Fatalf("default fallback RTSP port = %d, want 554", got)
	}
}

func TestBridgeHLSDahuaCustomRTSPPortEndToEnd(t *testing.T) {
	customRTSPPort, rtspHits := startFakeCustomPortDahuaRTSPServer(t)

	// Closed DVRIP port so we prove HLS connects via Shinobi-discovered custom RTSP port (NOT 554!).
	closedLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closedPort := closedLn.Addr().(*net.TCPAddr).Port
	_ = closedLn.Close()

	shinobiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mons := []map[string]any{{
			"mid":      "camera10",
			"mode":     "record",
			"host":     "127.0.0.1",
			"port":     strconv.Itoa(customRTSPPort),
			"protocol": "rtsp",
			"details":  fmt.Sprintf(`{"auto_host":"rtsp://admin:pw@127.0.0.1:%d/cam/realmonitor?channel=1&subtype=0"}`, customRTSPPort),
		}}
		_ = json.NewEncoder(w).Encode(mons)
	}))
	defer shinobiSrv.Close()

	// 1. Reproduce ASAP camera10: cameras.yaml has NO rtspPort; Shinobi has custom RTSP port.
	cam10 := config.Device{
		ID: "127.0.0.1:" + strconv.Itoa(closedPort), Name: "Camera10", Host: "127.0.0.1",
		Port: closedPort, Vendor: config.VendorDahua, Username: "admin", Password: "pw",
	}
	srv, key, _ := newTestBridgeServer(t, config.Device{}, cam10, 2)
	srv.shinobi = shinobi.NewClient(shinobiSrv.URL, "testkey", "testgroup")

	plRec := doBridgeReq(srv, key, http.MethodGet,
		"/api/v1/bridge/hls/playlist.m3u8?mid=camera10&start=2026-12-03T18:00:00&end=2026-12-03T18:00:02", "")
	if plRec.Code != http.StatusOK {
		t.Fatalf("camera10 HLS playlist over custom RTSP port %d failed: status=%d body=%s",
			customRTSPPort, plRec.Code, plRec.Body.String())
	}
	if codec := plRec.Header().Get("X-Clip-Codec"); codec != "hvc1" {
		t.Fatalf("camera10 X-Clip-Codec = %q, want hvc1", codec)
	}
	if rtspHits.Load() < 1 {
		t.Fatalf("expected custom RTSP server on port %d to receive DESCRIBE, got %d hits", customRTSPPort, rtspHits.Load())
	}

	// 2. Verify explicit config.Device.RTSPPort works identically WITHOUT Shinobi!
	rtspBefore := rtspHits.Load()
	camExplicit := config.Device{
		ID: "127.0.0.1:37777", Name: "Camera10", Host: "127.0.0.1",
		Port: closedPort, RTSPPort: customRTSPPort, Vendor: config.VendorDahua, Username: "admin", Password: "pw",
	}
	srvExplicit, keyExplicit, _ := newTestBridgeServer(t, config.Device{}, camExplicit, 2)
	plRec2 := doBridgeReq(srvExplicit, keyExplicit, http.MethodGet,
		"/api/v1/bridge/hls/playlist.m3u8?mid=camera10&start=2026-12-03T18:05:00&end=2026-12-03T18:05:02", "")
	if plRec2.Code != http.StatusOK {
		t.Fatalf("explicit RTSPPort=%d HLS playlist failed: status=%d body=%s",
			customRTSPPort, plRec2.Code, plRec2.Body.String())
	}
	if rtspHits.Load() <= rtspBefore {
		t.Fatalf("expected explicit RTSPPort to hit custom RTSP server (before=%d after=%d)", rtspBefore, rtspHits.Load())
	}

	// 3. Verify ECONNREFUSED on a stale cached RTSP port invalidates the cache for re-discovery.
	tmp := t.TempDir()
	inv, err := config.LoadInventory(filepath.Join(tmp, "cameras.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	_ = inv.Upsert(cam10)
	cfg := config.Default()
	cfg.Bridge.SpoolDir = filepath.Join(tmp, "spool")
	cfg.Events.Enabled = false
	srvStale, err := New(cfg, inv)
	if err != nil {
		t.Fatal(err)
	}
	defer srvStale.Close()
	srvStale.bridge.rtspPortMu.Lock()
	srvStale.bridge.rtspPorts["127.0.0.1"] = closedPort
	srvStale.bridge.rtspPortMu.Unlock()
	srvStale.bridge.hostCaps.setRTSPPort("127.0.0.1", closedPort)

	_, openErr := srvStale.bridge.openChainedDahuaRTSPLane(context.Background(), cam10, 0,
		time.Date(2026, 12, 3, 18, 0, 0, 0, time.Local),
		time.Date(2026, 12, 3, 18, 0, 5, 0, time.Local), 5.0, true)
	if openErr == nil {
		t.Fatal("expected ECONNREFUSED against closed port")
	}
	srvStale.bridge.rtspPortMu.Lock()
	_, stillInMap := srvStale.bridge.rtspPorts["127.0.0.1"]
	srvStale.bridge.rtspPortMu.Unlock()
	_, _, stillInCaps := srvStale.bridge.hostCaps.getPorts("127.0.0.1")
	if stillInMap || stillInCaps {
		t.Fatalf("expected stale RTSP port to be invalidated on ECONNREFUSED (inMap=%v inCaps=%v)", stillInMap, stillInCaps)
	}
}
