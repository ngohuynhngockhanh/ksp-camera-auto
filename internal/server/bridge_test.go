package server

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/camera"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/hik8000/hik8000test"
)

func TestBridgeAuthAndTargetResolution(t *testing.T) {
	t.Setenv("KSPCAM_KEY", "bridge-test-crypto-key")
	tmp := t.TempDir()
	spoolDir := filepath.Join(tmp, "spool")
	invPath := filepath.Join(tmp, "cameras.yaml")

	inv, err := config.LoadInventory(invPath)
	if err != nil {
		t.Fatalf("LoadInventory: %v", err)
	}
	_ = inv.Upsert(config.Device{
		ID:       "192.168.1.243:37777",
		Name:     "Đầu ghi 243",
		Host:     "192.168.1.243",
		Port:     37777,
		Vendor:   config.VendorDahua,
		Username: "admin",
		Password: "pw",
		IsNVR:    true,
	})
	_ = inv.Upsert(config.Device{
		ID:         "192.168.1.123:37777",
		Name:       "Camera03",
		Host:       "192.168.1.123",
		Port:       37777,
		Vendor:     config.VendorDahua,
		Username:   "admin",
		Password:   "pw",
		NVRID:      "192.168.1.243:37777",
		NVRChannel: 6,
		NoStorage:  true,
	})
	_ = inv.Upsert(config.Device{
		ID:       "192.168.1.150:37777",
		Name:     "Camera04",
		Host:     "192.168.1.150",
		Port:     37777,
		Vendor:   config.VendorHikvision,
		Username: "admin",
		Password: "pw",
	})

	cfg := config.Default()
	cfg.Bridge.Enabled = true
	cfg.Bridge.APIKey = strings.Repeat("b1", 8)
	cfg.Bridge.SpoolDir = spoolDir
	cfg.Bridge.MaxSpoolMB = 30
	cfg.Events.Enabled = false

	srv, err := New(cfg, inv)
	if err != nil {
		t.Fatalf("New server: %v", err)
	}
	defer srv.Close()

	// 1. Missing X-Kspcam-Key must be rejected with 401.
	req := httptest.NewRequest(http.MethodGet, "/api/v1/bridge/status", nil)
	req.RemoteAddr = "10.0.0.5:45678"
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without key, got %d", rec.Code)
	}

	// 2. Valid X-Kspcam-Key returns 200 with accurate mid -> NVR / Cam-SD mappings.
	req2 := httptest.NewRequest(http.MethodGet, "/api/v1/bridge/status", nil)
	req2.RemoteAddr = "127.0.0.1:45678"
	req2.Header.Set("X-Kspcam-Key", strings.Repeat("b1", 8))
	rec2 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("expected 200 with valid key, got %d: %s", rec2.Code, rec2.Body.String())
	}
	var st struct {
		OK       bool `json:"ok"`
		Mappings []struct {
			Mid        string `json:"mid"`
			SourceHost string `json:"sourceHost"`
			Channel    int    `json:"channel"`
			IsCamSD    bool   `json:"isCamSd"`
		} `json:"mappings"`
	}
	if err := json.Unmarshal(rec2.Body.Bytes(), &st); err != nil || !st.OK {
		t.Fatalf("bad status JSON: %v (%s)", err, rec2.Body.String())
	}
	if len(st.Mappings) != 2 {
		t.Fatalf("expected 2 non-NVR camera mappings, got %d", len(st.Mappings))
	}

	// Verify camera03 resolves to NVR 192.168.1.243 channel 5 (0-based for NVRChannel=6) with IsCamSD=false.
	tgt3, ok := srv.resolveBridgeTarget("", "camera03", 0, false)
	if !ok || tgt3.Source.Host != "192.168.1.243" || tgt3.Channel != 5 || tgt3.IsCamSD {
		t.Fatalf("unexpected camera03 target: ok=%v %+v", ok, tgt3)
	}

	// Verify standalone camera04 resolves to itself with IsCamSD=true.
	tgt4, ok := srv.resolveBridgeTarget("", "camera04", 0, false)
	if !ok || tgt4.Source.Host != "192.168.1.150" || !tgt4.IsCamSD {
		t.Fatalf("unexpected camera04 target: ok=%v %+v", ok, tgt4)
	}
}

func TestBridgeVirtualFilenameAndSpoolRangeServing(t *testing.T) {
	st, en, ok := ParseVirtualNVRFilename("v_nvr_2026-11-08T17-35-00_300.mp4")
	if !ok {
		t.Fatal("expected valid virtual NVR filename")
	}
	if en.Sub(st) != 300*time.Second {
		t.Fatalf("expected 300s duration, got %s", en.Sub(st))
	}
	if _, _, ok := ParseVirtualNVRFilename("../etc/passwd"); ok {
		t.Fatal("expected path traversal filename to be rejected")
	}

	t.Setenv("KSPCAM_KEY", "bridge-test-crypto-key")
	tmp := t.TempDir()
	spoolDir := filepath.Join(tmp, "spool")
	inv, err := config.LoadInventory(filepath.Join(tmp, "cameras.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	_ = inv.Upsert(config.Device{
		ID:       "192.168.1.119:37777",
		Name:     "Camera01",
		Host:     "192.168.1.119",
		Port:     37777,
		Vendor:   config.VendorDahua,
		Username: "admin",
		Password: "secret",
	})

	cfg := config.Default()
	cfg.Bridge.SpoolDir = spoolDir
	cfg.Bridge.MaxSpoolMB = 25 // 25 MB cap (min floor 24 MB)
	cfg.Events.Enabled = false

	srv, err := New(cfg, inv)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	// Pre-populate cached MP4 in spool for v_nvr_2026-11-08T17-35-00_300.mp4 and verify HTTP 206 Range!
	cacheName := clipSpoolKey("192.168.1.119:37777", 0, st, en)
	payload := make([]byte, 4096)
	copy(payload, []byte("0000ftypisom0000moov-faststart-header-at-0x1c"))
	if err := os.WriteFile(filepath.Join(spoolDir, cacheName), payload, 0o640); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:2028/api/v1/bridge/clip.mp4?mid=camera01&file=v_nvr_2026-11-08T17-35-00_300.mp4", nil)
	req.RemoteAddr = "127.0.0.1:51234"
	req.Header.Set("Range", "bytes=0-31")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusPartialContent {
		t.Fatalf("expected HTTP 206 PartialContent, got %d: %s", rec.Code, rec.Body.String())
	}
	if rec.Body.Len() != 32 {
		t.Fatalf("expected 32 bytes in Range response, got %d", rec.Body.Len())
	}
	if got := rec.Header().Get("Accept-Ranges"); got != "bytes" {
		t.Fatalf("expected Accept-Ranges: bytes, got %q", got)
	}
}

func TestBridgeMultiChannelHikvisionNVRDetection(t *testing.T) {
	t.Setenv("KSPCAM_KEY", "bridge-test-crypto-key")
	tmp := t.TempDir()
	inv, err := config.LoadInventory(filepath.Join(tmp, "cameras.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	// Simulate imported multi-channel Hikvision NVR entries like 77.88.205.123 (192.168.1.50:82-c31..c42)
	_ = inv.Upsert(config.Device{
		ID:         "192.168.1.50:82-c31",
		Name:       "Camera01",
		Host:       "192.168.1.50",
		Port:       82,
		Vendor:     config.VendorHikvision,
		Username:   "live",
		Password:   "secret",
		NVRChannel: 31,
	})
	_ = inv.Upsert(config.Device{
		ID:         "192.168.1.50:82-c32",
		Name:       "Camera02",
		Host:       "192.168.1.50",
		Port:       82,
		Vendor:     config.VendorHikvision,
		Username:   "live",
		Password:   "secret",
		NVRChannel: 32,
	})

	cfg := config.Default()
	cfg.Bridge.SpoolDir = filepath.Join(tmp, "spool")
	cfg.Events.Enabled = false
	srv, err := New(cfg, inv)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	tgt, ok := srv.resolveBridgeTarget("", "camera01", 0, false)
	if !ok {
		t.Fatal("expected camera01 to resolve")
	}
	if tgt.IsCamSD {
		t.Fatalf("expected multi-channel NVR entry 192.168.1.50:82-c31 to have IsCamSD=false")
	}
	if tgt.Channel != 30 {
		t.Fatalf("expected 0-based channel=30 for nvrChannel=31, got %d", tgt.Channel)
	}
}

func TestHikRTSPChunkPlan(t *testing.T) {
	cases := []struct {
		name         string
		isCamSD      bool
		lowRAMBox    bool
		durSec       float64
		wantParallel int
		wantChunkSec int
	}{
		{name: "camsd", isCamSD: true, lowRAMBox: false, durSec: 60, wantParallel: 1, wantChunkSec: 60},
		{name: "short_22s", isCamSD: false, lowRAMBox: false, durSec: 20, wantParallel: 1, wantChunkSec: 20},
		{name: "60s_4gb", isCamSD: false, lowRAMBox: false, durSec: 60, wantParallel: 6, wantChunkSec: 10},
		{name: "60s_1gb", isCamSD: false, lowRAMBox: true, durSec: 60, wantParallel: 4, wantChunkSec: 15},
		{name: "120s_4gb", isCamSD: false, lowRAMBox: false, durSec: 120, wantParallel: 6, wantChunkSec: 20},
		{name: "180s_1gb", isCamSD: false, lowRAMBox: true, durSec: 180, wantParallel: 4, wantChunkSec: 45},
		{name: "300s_4gb", isCamSD: false, lowRAMBox: false, durSec: 300, wantParallel: 6, wantChunkSec: 50},
		{name: "300s_1gb", isCamSD: false, lowRAMBox: true, durSec: 300, wantParallel: 4, wantChunkSec: 75},
	}
	for _, tc := range cases {
		p, c := hikRTSPChunkPlan(tc.isCamSD, tc.lowRAMBox, tc.durSec)
		if p != tc.wantParallel || c != tc.wantChunkSec {
			t.Fatalf("%s: got (%d, %d), want (%d, %d)", tc.name, p, c, tc.wantParallel, tc.wantChunkSec)
		}
	}
}

// topLevelBoxes lists the ISO-BMFF top-level box types in order.
func topLevelBoxes(t *testing.T, b []byte) []string {
	t.Helper()
	var out []string
	for off := 0; off+8 <= len(b); {
		size := int64(binary.BigEndian.Uint32(b[off : off+4]))
		typ := string(b[off+4 : off+8])
		hdr := int64(8)
		if size == 1 && off+16 <= len(b) {
			size = int64(binary.BigEndian.Uint64(b[off+8 : off+16]))
			hdr = 16
		} else if size == 0 {
			size = int64(len(b) - off)
		}
		if size < hdr || int64(off)+size > int64(len(b)) {
			t.Fatalf("malformed box %q at %d (size %d)", typ, off, size)
		}
		out = append(out, typ)
		off += int(size)
	}
	return out
}

func indexOf(list []string, s string) int {
	for i, v := range list {
		if v == s {
			return i
		}
	}
	return -1
}

func TestBridgeEZVIZPort8000CamSDRecordingsAndFaststartClip(t *testing.T) {
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe unavailable")
	}
	fx, err := hik8000test.GeneratePS(t.TempDir(), hik8000test.VideoH265, 4, 20)
	if err != nil {
		if errors.Is(err, hik8000test.ErrNoFFmpeg) {
			t.Skipf("ffmpeg unavailable: %v", err)
		}
		t.Fatalf("GeneratePS: %v", err)
	}
	dev, err := hik8000test.NewServer()
	if err != nil {
		t.Fatalf("fake EZVIZ: %v", err)
	}
	defer func() { _ = dev.Close() }()
	dev.IMKH = fx.IMKH
	dev.Clip = fx.PS
	day := time.Date(2026, 12, 5, 0, 0, 0, 0, time.Local)
	dev.Files = []hik8000test.FileEntry{
		{Name: "ch01_00000000189000613", Start: day.Add(9*time.Hour + 33*time.Minute + 1*time.Second), End: day.Add(9*time.Hour + 37*time.Minute + 10*time.Second), Size: 50331648},
		{Name: "ch01_00000000190000613", Start: day.Add(9*time.Hour + 37*time.Minute + 11*time.Second), End: day.Add(9*time.Hour + 41*time.Minute + 20*time.Second), Size: 50331648},
	}
	// Redirect the camera's Port 8000 dial (TEST-NET host) to the loopback fake device.
	restore := camera.SetHik8000DialFuncForTest(func(ctx context.Context, addr string, useTLS bool) (net.Conn, error) {
		if useTLS {
			return nil, errors.New("tls disabled in test")
		}
		var d net.Dialer
		return d.DialContext(ctx, "tcp", dev.Addr())
	})
	defer restore()

	t.Setenv("KSPCAM_KEY", "bridge-test-crypto-key")
	tmp := t.TempDir()
	inv, err := config.LoadInventory(filepath.Join(tmp, "cameras.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	_ = inv.Upsert(config.Device{
		ID:       "192.0.2.30:8000",
		Name:     "Camera01",
		Host:     "192.0.2.30",
		Port:     8000,
		Vendor:   config.VendorHikvision,
		Username: dev.Username,
		Password: dev.Password,
	})
	cfg := config.Default()
	cfg.Bridge.Enabled = true
	cfg.Bridge.APIKey = strings.Repeat("e7", 8)
	cfg.Bridge.SpoolDir = filepath.Join(tmp, "spool")
	cfg.Bridge.MaxSpoolMB = 64
	cfg.Events.Enabled = false
	srv, err := New(cfg, inv)
	if err != nil {
		t.Fatalf("New server: %v", err)
	}
	defer srv.Close()

	do := func(path, rng string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:2028"+path, nil)
		req.RemoteAddr = "127.0.0.1:50123"
		req.Header.Set("X-Kspcam-Key", cfg.Bridge.APIKey)
		if rng != "" {
			req.Header.Set("Range", rng)
		}
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		return rec
	}

	// 1. Recording search: standalone EZVIZ resolves as [Cam-SD] and lists SD segments via FindFile_V30.
	rr := do("/api/v1/bridge/recordings?mid=camera01&start=2026-12-05T09:00:00&end=2026-12-05T10:00:00", "")
	if rr.Code != http.StatusOK {
		t.Fatalf("recordings: %d %s", rr.Code, rr.Body.String())
	}
	var recResp struct {
		OK         bool `json:"ok"`
		IsCamSD    bool `json:"isCamSd"`
		Recordings []struct {
			StartTime string `json:"startTime"`
			EndTime   string `json:"endTime"`
			FilePath  string `json:"filePath"`
			Length    int64  `json:"length"`
		} `json:"recordings"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &recResp); err != nil {
		t.Fatalf("recordings JSON: %v", err)
	}
	if !recResp.OK || !recResp.IsCamSD || len(recResp.Recordings) != 2 ||
		recResp.Recordings[0].StartTime != "2026-12-05 09:33:01" || recResp.Recordings[0].FilePath != "ch01_00000000189000613" {
		t.Fatalf("unexpected recordings response: %s", rr.Body.String())
	}

	// 2. Clip extraction: Port 8000 GetFileByTime -> stream-copy faststart MP4 (moov before mdat, hvc1).
	clipPath := "/api/v1/bridge/clip.mp4?mid=camera01&start=2026-12-05T09:33:11&end=2026-12-05T09:33:15"
	full := do(clipPath, "")
	if full.Code != http.StatusOK {
		t.Fatalf("clip: %d %s", full.Code, full.Body.String())
	}
	if ct := full.Header().Get("Content-Type"); ct != "video/mp4" {
		t.Fatalf("clip Content-Type = %q", ct)
	}
	body := full.Body.Bytes()
	boxes := topLevelBoxes(t, body)
	moov, mdat := indexOf(boxes, "moov"), indexOf(boxes, "mdat")
	if boxes[0] != "ftyp" || moov < 0 || mdat < 0 || moov > mdat || indexOf(boxes, "moof") >= 0 {
		t.Fatalf("expected progressive faststart MP4 (ftyp, moov before mdat), got boxes %v", boxes)
	}
	mp4File := filepath.Join(tmp, "clip.mp4")
	if err := os.WriteFile(mp4File, body, 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("ffprobe", "-v", "error", "-show_entries", "stream=codec_type,codec_name,codec_tag_string,width,height", "-of", "json", mp4File).Output()
	if err != nil {
		t.Fatalf("ffprobe clip: %v", err)
	}
	var probe struct {
		Streams []struct {
			CodecType string `json:"codec_type"`
			CodecName string `json:"codec_name"`
			CodecTag  string `json:"codec_tag_string"`
			Width     int    `json:"width"`
		} `json:"streams"`
	}
	_ = json.Unmarshal(out, &probe)
	var vOK, aOK bool
	for _, s := range probe.Streams {
		if s.CodecType == "video" && s.CodecName == "hevc" && s.CodecTag == "hvc1" && s.Width == 320 {
			vOK = true
		}
		if s.CodecType == "audio" && s.CodecName == "aac" {
			aOK = true
		}
	}
	if !vOK || !aOK {
		t.Fatalf("unexpected clip streams: %s", out)
	}
	if dec, err := exec.Command("ffmpeg", "-nostdin", "-v", "error", "-i", mp4File, "-f", "null", "-").CombinedOutput(); err != nil || strings.TrimSpace(string(dec)) != "" {
		t.Fatalf("ffmpeg decode errors: %v %s", err, dec)
	}

	// 3. HTTP 206 Range served from the RAM spool without re-pulling from the camera.
	vodBefore := dev.VODRequests.Load()
	part := do(clipPath, "bytes=0-1023")
	if part.Code != http.StatusPartialContent || part.Body.Len() != 1024 || part.Header().Get("Accept-Ranges") != "bytes" {
		t.Fatalf("expected 206 with 1024 bytes, got %d (%d bytes)", part.Code, part.Body.Len())
	}
	if dev.VODRequests.Load() != vodBefore {
		t.Fatal("Range request must be served from spool cache")
	}
	reqs := dev.TimeRequests()
	var sawVOD bool
	for _, r := range reqs {
		if r.Cmd == 0x00030102 {
			sawVOD = true
			if r.Download != 1 || r.Channel != 1 || r.Start != [6]uint32{2026, 12, 5, 9, 33, 11} || r.End != [6]uint32{2026, 12, 5, 9, 33, 15} {
				t.Fatalf("unexpected GetFileByTime request: %+v", r)
			}
		}
	}
	if !sawVOD {
		t.Fatal("expected the clip to be pulled via Port 8000 GetFileByTime")
	}
}

func TestBridgeHik8000BinaryUnavailableFallsThrough(t *testing.T) {
	// HTTP-configured Cam-SD whose HTTP and Port 8000 are both closed: the binary
	// step must report errNoBinaryPlayback so the bridge falls through to RTSP.
	closed, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := closed.Addr().(*net.TCPAddr).Port
	_ = closed.Close()
	restore := camera.SetHik8000DialFuncForTest(func(ctx context.Context, addr string, useTLS bool) (net.Conn, error) {
		return nil, errors.New("connection refused")
	})
	defer restore()

	t.Setenv("KSPCAM_KEY", "bridge-test-crypto-key")
	tmp := t.TempDir()
	inv, err := config.LoadInventory(filepath.Join(tmp, "cameras.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Bridge.SpoolDir = filepath.Join(tmp, "spool")
	cfg.Events.Enabled = false
	srv, err := New(cfg, inv)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	tgt := resolvedBridgeTarget{
		Mid:     "camera01",
		Source:  config.Device{ID: "127.0.0.1:x", Host: "127.0.0.1", Port: port, Vendor: config.VendorHikvision, Username: "admin", Password: "x"},
		IsCamSD: true,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	start := time.Date(2026, 12, 5, 9, 0, 0, 0, time.Local)
	err = srv.bridge.pullHik8000Binary(ctx, tgt, start, start.Add(10*time.Second), tmp, filepath.Join(tmp, "out.mp4"))
	if !errors.Is(err, errNoBinaryPlayback) {
		t.Fatalf("expected errNoBinaryPlayback, got %v", err)
	}
}

func TestBridgeRecordings_DahuaCGIHTTP400ReturnsEmptyWithoutDVRIPStall(t *testing.T) {
	var findCalls int32
	var cgiMode atomic.Value
	cgiMode.Store("find400")

	// Mock Dahua NVR HTTP CGI on a non-37777 port so FindRecordingsCGI hits ts directly.
	// Note: if the bridge wrongly fell back to DVRIP on this HTTP port, camera.Open would fail/stall.
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/cgi-bin/mediaFileFind.cgi" {
			http.NotFound(w, r)
			return
		}
		if !strings.Contains(r.Header.Get("Authorization"), `Digest username="root"`) {
			w.Header().Set("WWW-Authenticate", `Digest realm="NVR4X", nonce="n1234", qop="auth"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		mode, _ := cgiMode.Load().(string)
		switch r.URL.Query().Get("action") {
		case "factory.create":
			if mode == "create404" {
				http.NotFound(w, r)
				return
			}
			fmt.Fprint(w, "result=777111\r\n")
		case "findFile":
			atomic.AddInt32(&findCalls, 1)
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, "Error\r\nBad Request!\r\n")
		case "close", "destroy":
			fmt.Fprint(w, "OK\r\n")
		}
	}))
	defer ts.Close()

	host, portStr, err := net.SplitHostPort(strings.TrimPrefix(ts.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	port, _ := strconv.Atoi(portStr)

	t.Setenv("KSPCAM_KEY", "bridge-test-crypto-key")
	tmp := t.TempDir()
	inv, err := config.LoadInventory(filepath.Join(tmp, "cameras.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if err := inv.Upsert(config.Device{
		ID:         fmt.Sprintf("%s:%d_c24", host, port),
		Name:       "Camera31",
		Host:       host,
		Port:       port,
		Vendor:     config.VendorDahua,
		Username:   "root",
		Password:   "pw",
		NVRChannel: 24,
	}); err != nil {
		t.Fatal(err)
	}

	cfg := config.Default()
	cfg.Bridge.Enabled = true
	cfg.Bridge.APIKey = strings.Repeat("c4", 8)
	cfg.Bridge.SpoolDir = filepath.Join(tmp, "spool")
	cfg.Events.Enabled = false
	cfg.Defaults.TimeoutSeconds = 3
	srv, err := New(cfg, inv)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	// 1. findFile HTTP 400 -> fast HTTP 200 empty recordings (0 DVRIP fallback stall)
	t0 := time.Now()
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:2028/api/v1/bridge/recordings?mid=camera31&start=2026-12-16T19:55:00&end=2026-12-16T20:15:00", nil)
	req.RemoteAddr = "127.0.0.1:51234"
	req.Header.Set("X-Kspcam-Key", cfg.Bridge.APIKey)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	elapsed := time.Since(t0)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected HTTP 200 on Dahua CGI findFile HTTP 400, got %d: %s", rec.Code, rec.Body.String())
	}
	if elapsed > 2*time.Second {
		t.Fatalf("expected fast empty return (<2s), took %v", elapsed)
	}
	var resp struct {
		OK         bool  `json:"ok"`
		Channel    int   `json:"channel"`
		Recordings []any `json:"recordings"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !resp.OK || resp.Channel != 23 || len(resp.Recordings) != 0 {
		t.Fatalf("unexpected response: %+v", resp)
	}
	if atomic.LoadInt32(&findCalls) != 1 {
		t.Fatalf("expected 1 CGI findFile call, got %d", findCalls)
	}

	// 2. Second request within 15s TTL is served from recCache without re-hitting NVR
	req2 := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:2028/api/v1/bridge/recordings?mid=camera31&start=2026-12-16T19:55:00&end=2026-12-16T20:15:00", nil)
	req2.RemoteAddr = "127.0.0.1:51235"
	req2.Header.Set("X-Kspcam-Key", cfg.Bridge.APIKey)
	rec2 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK || atomic.LoadInt32(&findCalls) != 1 {
		t.Fatalf("expected cached HTTP 200 with findCalls=1, got code=%d calls=%d", rec2.Code, findCalls)
	}

	// 3. factory.create HTTP 404 (CGI unsupported) MUST fall through to DVRIP (not silently return 200 [])
	cgiMode.Store("create404")
	req3 := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:2028/api/v1/bridge/recordings?mid=camera31&start=2026-12-16T19:55:00&end=2026-12-16T20:15:00&fresh=1", nil)
	req3.RemoteAddr = "127.0.0.1:51236"
	req3.Header.Set("X-Kspcam-Key", cfg.Bridge.APIKey)
	rec3 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusBadGateway {
		t.Fatalf("expected HTTP 502 when CGI unsupported (404) and DVRIP fallback fails on HTTP port, got %d: %s", rec3.Code, rec3.Body.String())
	}
}
