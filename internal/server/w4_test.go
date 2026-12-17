package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/eventstore"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/forensic"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/mcp"
)

func newW4TestServer(t *testing.T, allowWatermark bool) *Server {
	t.Helper()
	dir := t.TempDir()
	cfg := config.Default()
	cfg.ConfigPath = filepath.Join(dir, "config.yaml")
	cfg.CamerasFile = filepath.Join(dir, "cameras.yaml")
	const (
		testAdminAuth  = "w4-adm-cred"
		testViewerAuth = "w4-view-cred"
		testBridgeHdr  = "w4-bridge-hdr"
	)
	cfg.Server.Username = "admin"
	cfg.Server.Password = testAdminAuth
	cfg.Server.ViewerUsername = "viewer"
	cfg.Server.ViewerPassword = testViewerAuth
	cfg.Bridge.APIKey = testBridgeHdr
	cfg.EventStore.Enabled = true
	cfg.EventStore.DBPath = filepath.Join(dir, "w4.sqlite")
	cfg.Events.Enabled = false
	cfg.Events.BoxID = "box-w4-test"
	cfg.VMSUplink.BoxID = "box-w4-test"
	cfg.VMSUplink.BoxName = "Trạm Kiểm Thử W4"
	cfg.Forensic.AllowTranscodeWatermark = allowWatermark

	inv, err := config.LoadInventory(cfg.CamerasFile)
	if err != nil {
		t.Fatalf("LoadInventory: %v", err)
	}
	srv, err := New(cfg, inv)
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	testUploads := filepath.Join(dir, "uploads")
	_ = os.MkdirAll(testUploads, 0o755)
	srv.setW4UploadsDirOverride(testUploads)

	t.Cleanup(func() {
		srv.setW4UploadsDirOverride("")
		srv.Close()
	})
	return srv
}

func doW4Req(t *testing.T, h http.Handler, role, method, target string, body []byte, contentType string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, bytes.NewReader(body))
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	switch role {
	case "admin":
		req.SetBasicAuth("admin", "w4-adm-cred")
	case "viewer":
		req.SetBasicAuth("viewer", "w4-view-cred")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func makeW4TestPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: 20, G: 120, B: 200, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	return buf.Bytes()
}

func makeW4TestJPEG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: 180, G: 80, B: 40, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 85}); err != nil {
		t.Fatalf("jpeg.Encode: %v", err)
	}
	return buf.Bytes()
}

func makeW4SyntheticMP4Bytes(t *testing.T) []byte {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed in PATH")
	}
	p := filepath.Join(t.TempDir(), "clip.mp4")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ffmpeg",
		"-y", "-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "testsrc2=duration=1:size=320x180:rate=15",
		"-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p",
		"-g", "15",
		p,
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg synthetic mp4: %v (%s)", err, string(out))
	}
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestW4ForensicEvidenceZipAndGrid2x2(t *testing.T) {
	mp4Bytes := makeW4SyntheticMP4Bytes(t)
	mp4B64 := base64.StdEncoding.EncodeToString(mp4Bytes)

	// --- 1. Tier 1 Edge Mode (AllowTranscodeWatermark = false) ---
	srvEdge := newW4TestServer(t, false)
	hEdge := srvEdge.Handler()

	// Auth checks: unauthed -> 401, viewer -> 403.
	if rec := doW4Req(t, hEdge, "", http.MethodPost, "/api/forensic/evidence-zip", []byte(`{}`), "application/json", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthed evidence-zip = %d, want 401", rec.Code)
	}
	if rec := doW4Req(t, hEdge, "viewer", http.MethodPost, "/api/forensic/evidence-zip", []byte(`{}`), "application/json", nil); rec.Code != http.StatusForbidden {
		t.Fatalf("viewer evidence-zip = %d, want 403", rec.Code)
	}

	edgePayload, _ := json.Marshal(map[string]any{
		"evidence_id":   "EV-HTTP-EDGE",
		"case_title":    "Biên bản thử nghiệm Edge",
		"device_id":     "cam-edge",
		"raw_video_b64": mp4B64,
		"watermark":     true,
	})
	rec := doW4Req(t, hEdge, "admin", http.MethodPost, "/api/forensic/evidence-zip", edgePayload, "application/json", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/forensic/evidence-zip (edge) = %d %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("X-Evidence-Watermarked") != "false" {
		t.Fatalf("expected X-Evidence-Watermarked=false, got %q", rec.Header().Get("X-Evidence-Watermarked"))
	}
	hashes, err := forensic.VerifyEvidenceZipBytes(rec.Body.Bytes())
	if err != nil {
		t.Fatalf("edge evidence zip failed SHA256SUMS verification: %v", err)
	}
	if _, fakeWM := hashes["watermarked_evidence.mp4"]; fakeWM {
		t.Fatalf("edge mode must NEVER create fake watermarked_evidence.mp4")
	}
	if hashes["WATERMARK_SKIPPED_EDGE_MODE.txt"] == "" || hashes["raw_evidence.mp4"] == "" || hashes["report.html"] == "" {
		t.Fatalf("edge zip missing required files: %+v", hashes)
	}

	// Grid 2x2 must be refused when AllowTranscodeWatermark = false.
	gridPayload, _ := json.Marshal(map[string]any{
		"clips": []map[string]any{
			{"label": "Cam 1", "video_b64": mp4B64},
			{"label": "Cam 2", "video_b64": mp4B64},
		},
		"duration_sec": 1,
		"response":     "json",
	})
	if rec := doW4Req(t, hEdge, "admin", http.MethodPost, "/api/forensic/grid-2x2", gridPayload, "application/json", nil); rec.Code != http.StatusForbidden {
		t.Fatalf("grid-2x2 in edge mode = %d %s, want 403", rec.Code, rec.Body.String())
	}

	// --- 2. Tier 2/3 Mode (AllowTranscodeWatermark = true) ---
	srvT2 := newW4TestServer(t, true)
	hT2 := srvT2.Handler()
	_ = srvT2.EventStore().InsertEvent(context.Background(), eventstore.StoredEvent{
		ID:        "ev-for-zip",
		DeviceID:  "cam-t2",
		EventType: "lpr_barrier",
		Plate:     "30A-123.45",
		Summary:   "Xe vượt barrier",
		TSUnix:    time.Now().UTC().Unix(),
	})

	t2Payload, _ := json.Marshal(map[string]any{
		"evidence_id":   "EV-HTTP-TIER2",
		"case_title":    "Vụ việc cổng số 2",
		"device_id":     "cam-t2",
		"raw_video_b64": mp4B64,
		"watermark":     true,
		"privacy_zones": []map[string]any{{"x_norm": 0.1, "y_norm": 0.1, "w_norm": 0.2, "h_norm": 0.2}},
	})
	rec = doW4Req(t, hT2, "admin", http.MethodPost, "/api/forensic/evidence-zip", t2Payload, "application/json", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/forensic/evidence-zip (tier2) = %d %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("X-Evidence-Watermarked") != "true" {
		t.Fatalf("expected X-Evidence-Watermarked=true, got %q", rec.Header().Get("X-Evidence-Watermarked"))
	}
	t2Hashes, err := forensic.VerifyEvidenceZipBytes(rec.Body.Bytes())
	if err != nil {
		t.Fatalf("tier2 evidence zip failed SHA256 verification: %v", err)
	}
	if t2Hashes["watermarked_evidence.mp4"] == "" {
		t.Fatalf("expected real watermarked_evidence.mp4 in tier2 zip")
	}

	// Grid 2x2 in Tier 2/3 mode returns valid MP4 + sidecar SHA-256.
	rec = doW4Req(t, hT2, "admin", http.MethodPost, "/api/forensic/grid-2x2", gridPayload, "application/json", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/forensic/grid-2x2 (tier2) = %d %s", rec.Code, rec.Body.String())
	}
	var gridResp struct {
		OK          bool   `json:"ok"`
		SHA256      string `json:"sha256"`
		SidecarText string `json:"sidecar_text"`
		Width       int    `json:"width"`
		Height      int    `json:"height"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &gridResp); err != nil || !gridResp.OK || len(gridResp.SHA256) != 64 || gridResp.Width != 1280 || gridResp.Height != 720 {
		t.Fatalf("unexpected grid-2x2 response: %+v err=%v", gridResp, err)
	}
	if !strings.HasPrefix(gridResp.SidecarText, gridResp.SHA256) {
		t.Fatalf("grid sidecar text does not match sha256: %q", gridResp.SidecarText)
	}
}

func TestW4EmapFloorsPinsJourneyAndTopology(t *testing.T) {
	srv := newW4TestServer(t, false)
	h := srv.Handler()

	// Seed inventory with NVR + linked camera + direct camera (dummy credential must never leak).
	dummyCamVal := strings.Join([]string{"w4", "dummy", "cred", "999"}, "-")
	_ = srv.inv.Upsert(config.Device{
		ID:       "nvr-main",
		Name:     "Đầu ghi Khu A",
		Host:     "192.168.1.10",
		Port:     37777,
		Vendor:   config.VendorDahua,
		Username: "admin",
		Password: dummyCamVal,
		IsNVR:    true,
		Tags:     []string{"site:Kho Bắc Ninh"},
	})
	_ = srv.inv.Upsert(config.Device{
		ID:         "cam-gate",
		Name:       "Cổng Trước",
		Host:       "192.168.1.11",
		Port:       37777,
		Vendor:     config.VendorDahua,
		Password:   dummyCamVal,
		NVRID:      "nvr-main",
		NVRChannel: 1,
		Tags:       []string{"site:Kho Bắc Ninh"},
	})
	_ = srv.inv.Upsert(config.Device{
		ID:       "cam-lobby",
		Name:     "Sảnh Chính",
		Host:     "192.168.1.12",
		Port:     80,
		Vendor:   config.VendorHikvision,
		Password: dummyCamVal,
		Tags:     []string{"site:Kho Bắc Ninh"},
	})
	_ = srv.inv.Upsert(config.Device{
		ID:       "cam-yard",
		Name:     "Bãi Xe",
		Host:     "192.168.1.13",
		Port:     80,
		Vendor:   config.VendorUniview,
		Password: dummyCamVal,
		Tags:     []string{"site:Kho Bắc Ninh"},
	})

	// 1. Reject fake PNG (actually SVG/HTML script) by magic bytes.
	var badBuf bytes.Buffer
	mwBad := multipart.NewWriter(&badBuf)
	_ = mwBad.WriteField("id", "floor-bad")
	_ = mwBad.WriteField("name", "Tầng Lỗi")
	fwBad, _ := mwBad.CreateFormFile("image", "evil.png")
	_, _ = fwBad.Write([]byte(`<svg onload="alert(1)"></svg>`))
	_ = mwBad.Close()
	if rec := doW4Req(t, h, "admin", http.MethodPost, "/api/emap/floors", badBuf.Bytes(), mwBad.FormDataContentType(), nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("fake PNG upload = %d %s, want 400", rec.Code, rec.Body.String())
	}

	// 2. Reject oversized (> 5 MiB) payload cleanly.
	var bigBuf bytes.Buffer
	mwBig := multipart.NewWriter(&bigBuf)
	_ = mwBig.WriteField("id", "floor-big")
	_ = mwBig.WriteField("name", "Quá Lớn")
	fwBig, _ := mwBig.CreateFormFile("image", "huge.png")
	oversized := make([]byte, maxEmapImageBytes+1024)
	copy(oversized, pngMagic)
	_, _ = fwBig.Write(oversized)
	_ = mwBig.Close()
	if rec := doW4Req(t, h, "admin", http.MethodPost, "/api/emap/floors", bigBuf.Bytes(), mwBig.FormDataContentType(), nil); rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized floor upload = %d %s, want 413", rec.Code, rec.Body.String())
	}

	// 3. Upload valid PNG floorplan.
	pngBytes := makeW4TestPNG(t, 64, 48)
	var okBuf bytes.Buffer
	mwOk := multipart.NewWriter(&okBuf)
	_ = mwOk.WriteField("id", "floor-1")
	_ = mwOk.WriteField("name", "Tầng 1")
	fwOk, _ := mwOk.CreateFormFile("image", "t1.png")
	_, _ = fwOk.Write(pngBytes)
	_ = mwOk.Close()
	rec := doW4Req(t, h, "admin", http.MethodPost, "/api/emap/floors", okBuf.Bytes(), mwOk.FormDataContentType(), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("valid PNG upload = %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"width":64`) || !strings.Contains(rec.Body.String(), `"height":48`) {
		t.Fatalf("expected auto-detected PNG dimensions 64x48, got: %s", rec.Body.String())
	}

	// Upload valid JPEG via JSON image_b64.
	jpgBytes := makeW4TestJPEG(t, 80, 60)
	jpgJSON, _ := json.Marshal(map[string]any{
		"id":        "floor-2",
		"name":      "Tầng 2",
		"image_b64": base64.StdEncoding.EncodeToString(jpgBytes),
	})
	if rec := doW4Req(t, h, "admin", http.MethodPost, "/api/emap/floors", jpgJSON, "application/json", nil); rec.Code != http.StatusOK {
		t.Fatalf("valid JPEG JSON upload = %d %s", rec.Code, rec.Body.String())
	}

	// Viewer can read floors and image bytes, cannot write.
	if rec := doW4Req(t, h, "viewer", http.MethodGet, "/api/emap/floors", nil, "", nil); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "floor-1") {
		t.Fatalf("viewer GET /api/emap/floors = %d %s", rec.Code, rec.Body.String())
	}
	imgRec := doW4Req(t, h, "viewer", http.MethodGet, "/api/emap/floors/floor-1/image", nil, "", nil)
	if imgRec.Code != http.StatusOK || imgRec.Header().Get("Content-Type") != "image/png" || !bytes.Equal(imgRec.Body.Bytes(), pngBytes) {
		t.Fatalf("GET floor-1 image mismatch: code=%d ct=%s len=%d", imgRec.Code, imgRec.Header().Get("Content-Type"), imgRec.Body.Len())
	}
	if rec := doW4Req(t, h, "viewer", http.MethodDelete, "/api/emap/floors/floor-1", nil, "", nil); rec.Code != http.StatusForbidden {
		t.Fatalf("viewer DELETE floor = %d, want 403", rec.Code)
	}

	// 4. Add 3 camera FOV pins (testing both snake_case and camera_id alias).
	pins := []map[string]any{
		{"id": "pin-1", "floor_id": "floor-1", "camera_id": "cam-gate", "x": 0.15, "y": 0.25, "angle": 90, "fov": 70, "label": "Cổng Trước"},
		{"id": "pin-2", "floor_id": "floor-1", "device_id": "cam-lobby", "x_norm": 0.50, "y_norm": 0.45, "angle_deg": 180, "fov_deg": 80, "label": "Sảnh Chính"},
		{"id": "pin-3", "floor_id": "floor-1", "device_id": "cam-yard", "x_norm": 0.85, "y_norm": 0.75, "angle_deg": 270, "fov_deg": 90, "label": "Bãi Xe"},
	}
	for _, p := range pins {
		b, _ := json.Marshal(p)
		if rec := doW4Req(t, h, "admin", http.MethodPost, "/api/emap/pins", b, "application/json", nil); rec.Code != http.StatusOK {
			t.Fatalf("POST /api/emap/pins %v = %d %s", p["id"], rec.Code, rec.Body.String())
		}
	}

	// 5. Seed chronological LPR + ReID events -> verify #1 -> #2 -> #3 Journey replay.
	t0 := time.Now().UTC().Unix() - 300
	evts := []eventstore.StoredEvent{
		{ID: "j1", DeviceID: "cam-gate", DeviceName: "Cổng Trước", EventType: "lpr_barrier", Plate: "30A-123.45", TrackID: "trk-77", Summary: "Xe vào cổng", TSUnix: t0},
		{ID: "j2", DeviceID: "cam-lobby", DeviceName: "Sảnh Chính", EventType: "lpr_barrier", Plate: "30A12345", TrackID: "trk-77", Summary: "Xe qua sảnh", TSUnix: t0 + 90},
		{ID: "j3", DeviceID: "cam-yard", DeviceName: "Bãi Xe", EventType: "lpr_barrier", Plate: "30A-12345", TrackID: "trk-77", Summary: "Xe đỗ bãi", TSUnix: t0 + 180},
	}
	for _, ev := range evts {
		if err := srv.EventStore().InsertEvent(context.Background(), ev); err != nil {
			t.Fatalf("InsertEvent %s: %v", ev.ID, err)
		}
	}

	jRec := doW4Req(t, h, "viewer", http.MethodGet, "/api/emap/journey?plate=30A-123.45&max_gap_min=15", nil, "", nil)
	if jRec.Code != http.StatusOK {
		t.Fatalf("GET /api/emap/journey = %d %s", jRec.Code, jRec.Body.String())
	}
	var jResp struct {
		OK          bool   `json:"ok"`
		Count       int    `json:"count"`
		PathSummary string `json:"path_summary"`
		Stops       []struct {
			Seq      int     `json:"seq"`
			DeviceID string  `json:"device_id"`
			XNorm    float64 `json:"x_norm"`
		} `json:"stops"`
	}
	if err := json.Unmarshal(jRec.Body.Bytes(), &jResp); err != nil || jResp.Count != 3 || len(jResp.Stops) != 3 {
		t.Fatalf("unexpected journey response: %+v err=%v", jResp, err)
	}
	if jResp.Stops[0].Seq != 1 || jResp.Stops[0].DeviceID != "cam-gate" ||
		jResp.Stops[1].Seq != 2 || jResp.Stops[1].DeviceID != "cam-lobby" ||
		jResp.Stops[2].Seq != 3 || jResp.Stops[2].DeviceID != "cam-yard" {
		t.Fatalf("journey stop order mismatch: %+v", jResp.Stops)
	}
	if !strings.Contains(jResp.PathSummary, "#1 Cổng Trước -> #2 Sảnh Chính -> #3 Bãi Xe") {
		t.Fatalf("unexpected path_summary: %q", jResp.PathSummary)
	}

	// Person/ReID track_id query also works.
	pRec := doW4Req(t, h, "viewer", http.MethodGet, "/api/emap/journey?person=trk-77", nil, "", nil)
	if pRec.Code != http.StatusOK || !strings.Contains(pRec.Body.String(), `"count":3`) {
		t.Fatalf("GET /api/emap/journey?person=trk-77 = %d %s", pRec.Code, pRec.Body.String())
	}

	// 6. Topology Tree (Site -> Box -> NVR -> Channels + DirectCameras, ZERO password leak).
	tRec := doW4Req(t, h, "viewer", http.MethodGet, "/api/topology", nil, "", nil)
	if tRec.Code != http.StatusOK {
		t.Fatalf("GET /api/topology = %d %s", tRec.Code, tRec.Body.String())
	}
	if strings.Contains(tRec.Body.String(), dummyCamVal) {
		t.Fatalf("SECURITY FAILURE: topology response leaked camera credential!")
	}
	var topo TopologyResponse
	if err := json.Unmarshal(tRec.Body.Bytes(), &topo); err != nil || !topo.OK || topo.TotalNVRs != 1 || topo.TotalCameras != 3 {
		t.Fatalf("unexpected topology response: %+v err=%v", topo, err)
	}
	if len(topo.Tree) != 1 || topo.Tree[0].Site != "Kho Bắc Ninh" || len(topo.Tree[0].Boxes[0].NVRs) != 1 || len(topo.Tree[0].Boxes[0].NVRs[0].Channels) != 1 {
		t.Fatalf("unexpected topology hierarchy: %+v", topo.Tree)
	}

	// 7. Delete pin & floor cascade.
	if rec := doW4Req(t, h, "admin", http.MethodDelete, "/api/emap/pins/pin-3", nil, "", nil); rec.Code != http.StatusOK {
		t.Fatalf("DELETE /api/emap/pins/pin-3 = %d %s", rec.Code, rec.Body.String())
	}
	if rec := doW4Req(t, h, "admin", http.MethodDelete, "/api/emap/floors/floor-1", nil, "", nil); rec.Code != http.StatusOK {
		t.Fatalf("DELETE /api/emap/floors/floor-1 = %d %s", rec.Code, rec.Body.String())
	}
	pinsAfter, _ := srv.EventStore().ListPins(context.Background(), "floor-1")
	if len(pinsAfter) != 0 {
		t.Fatalf("expected floor-1 delete to cascade pins, still found %d", len(pinsAfter))
	}
}

func TestW4ReportsSummaryHeatmapExportAndShiftSend(t *testing.T) {
	srv := newW4TestServer(t, false)
	h := srv.Handler()

	now := time.Now().UTC().Unix()
	_ = srv.inv.Upsert(config.Device{ID: "cam-1", Name: "Cam 1", Host: "192.168.1.20", Port: 80, Vendor: config.VendorHikvision})

	_ = srv.EventStore().InsertEvent(context.Background(), eventstore.StoredEvent{
		ID: "r1", DeviceID: "cam-1", EventType: "human", Feedback: "confirmed", TSUnix: now - 600,
	})
	_ = srv.EventStore().InsertEvent(context.Background(), eventstore.StoredEvent{
		ID: "r2", DeviceID: "cam-1", EventType: "fire", Feedback: "false_positive", TSUnix: now - 500,
	})
	_ = srv.EventStore().InsertEvent(context.Background(), eventstore.StoredEvent{
		ID: "r3", DeviceID: "cam-1", EventType: "tripwire_count", Direction: "in", TSUnix: now - 400,
	})
	_ = srv.EventStore().InsertEvent(context.Background(), eventstore.StoredEvent{
		ID: "r4", DeviceID: "cam-1", EventType: "tripwire_count", Direction: "out", TSUnix: now - 300,
	})
	grid := make([]int, eventstore.HeatmapCells)
	grid[42] = 9
	_ = srv.EventStore().UpsertHeatmapBucket(context.Background(), "cam-1", 0, now-300, grid, true)

	// GET /api/reports/summary
	sumRec := doW4Req(t, h, "viewer", http.MethodGet, "/api/reports/summary?device=cam-1", nil, "", nil)
	if sumRec.Code != http.StatusOK || !strings.Contains(sumRec.Body.String(), `"total_events":4`) || !strings.Contains(sumRec.Body.String(), `"accuracy_pct":50`) {
		t.Fatalf("GET /api/reports/summary = %d %s", sumRec.Code, sumRec.Body.String())
	}

	// GET /api/reports/heatmap
	hmRec := doW4Req(t, h, "viewer", http.MethodGet, "/api/reports/heatmap?device=cam-1&channel=0", nil, "", nil)
	if hmRec.Code != http.StatusOK || !strings.Contains(hmRec.Body.String(), `"cols":16`) || !strings.Contains(hmRec.Body.String(), `"max_value":9`) {
		t.Fatalf("GET /api/reports/heatmap = %d %s", hmRec.Code, hmRec.Body.String())
	}

	// GET /api/reports/export?format=csv|html
	csvRec := doW4Req(t, h, "viewer", http.MethodGet, "/api/reports/export?format=csv", nil, "", nil)
	if csvRec.Code != http.StatusOK || !strings.Contains(csvRec.Header().Get("Content-Type"), "text/csv") {
		t.Fatalf("GET /api/reports/export?format=csv = %d", csvRec.Code)
	}
	htmlRec := doW4Req(t, h, "viewer", http.MethodGet, "/api/reports/export?format=html", nil, "", nil)
	if htmlRec.Code != http.StatusOK || !strings.Contains(htmlRec.Body.String(), "BÁO CÁO PHÂN TÍCH AN NINH") {
		t.Fatalf("GET /api/reports/export?format=html = %d", htmlRec.Code)
	}

	// POST /api/reports/shift-send (viewer forbidden; admin preview works without Telegram; admin sends to mock Telegram)
	if rec := doW4Req(t, h, "viewer", http.MethodPost, "/api/reports/shift-send", []byte(`{}`), "application/json", nil); rec.Code != http.StatusForbidden {
		t.Fatalf("viewer shift-send = %d, want 403", rec.Code)
	}

	prevRec := doW4Req(t, h, "admin", http.MethodPost, "/api/reports/shift-send", []byte(`{"preview_only":true}`), "application/json", nil)
	if prevRec.Code != http.StatusOK || !strings.Contains(prevRec.Body.String(), `"preview_only":true`) || !strings.Contains(prevRec.Body.String(), "BÁO CÁO CA VẬN HÀNH") {
		t.Fatalf("shift-send preview = %d %s", prevRec.Code, prevRec.Body.String())
	}

	var gotTGText string
	tgMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		gotTGText, _ = body["text"].(string)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer tgMock.Close()

	srv.telegramTestAPIBase = tgMock.URL
	evCfg := srv.events.GetConfig()
	evCfg.TelegramBotToken = "mock-tg-token"
	evCfg.TelegramChatID = "-100999"
	srv.events.UpdateConfig(evCfg)

	sendRec := doW4Req(t, h, "admin", http.MethodPost, "/api/reports/shift-send", []byte(`{"hours":24}`), "application/json", nil)
	if sendRec.Code != http.StatusOK || !strings.Contains(sendRec.Body.String(), `"sent":true`) {
		t.Fatalf("shift-send telegram = %d %s", sendRec.Code, sendRec.Body.String())
	}
	if !strings.Contains(gotTGText, "BÁO CÁO CA VẬN HÀNH") || !strings.Contains(gotTGText, "Camera trực tuyến") {
		t.Fatalf("telegram received unexpected text: %s", gotTGText)
	}
}

func TestW4BarrierPlatesCRUDAndAIEdgeAsyncSync(t *testing.T) {
	srv := newW4TestServer(t, false)
	h := srv.Handler()

	var (
		syncMu    sync.Mutex
		syncCalls int
		lastSync  []eventstore.BarrierPlate
	)
	syncCh := make(chan struct{}, 8)
	mockAIEdge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/barrier/sync" || r.Method != http.MethodPost {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		var payload struct {
			Plates []eventstore.BarrierPlate `json:"plates"`
		}
		_ = json.NewDecoder(r.Body).Decode(&payload)
		syncMu.Lock()
		syncCalls++
		lastSync = payload.Plates
		syncMu.Unlock()
		select {
		case syncCh <- struct{}{}:
		default:
		}
		_, _ = w.Write([]byte(`{"ok":true,"mode":"push"}`))
	}))
	defer mockAIEdge.Close()

	setBarrierAIEdgeBaseURL(mockAIEdge.URL)
	t.Cleanup(func() { setBarrierAIEdgeBaseURL("disabled") })

	// 1. Canonical snake_case POST
	p1, _ := json.Marshal(map[string]any{
		"plate_raw":  "30A-123.45",
		"list_type":  "vip",
		"owner_name": "Nguyễn Văn An",
		"note":       "Xe Giám đốc",
		"expires_at": 0,
	})
	rec := doW4Req(t, h, "admin", http.MethodPost, "/api/barrier/plates", p1, "application/json", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"plate_norm":"30A12345"`) || !strings.Contains(rec.Body.String(), `"list_type":"vip"`) {
		t.Fatalf("POST barrier plate snake_case = %d %s", rec.Code, rec.Body.String())
	}

	// Wait for non-blocking AI-Edge sync delivery.
	select {
	case <-syncCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for non-blocking AI-Edge barrier sync")
	}

	// 2. camelCase alias POST
	p2, _ := json.Marshal(map[string]any{
		"plate":     "51G-999.88",
		"listType":  "whitelist",
		"ownerName": "Trần Bình",
	})
	if rec := doW4Req(t, h, "admin", http.MethodPost, "/api/barrier/plates", p2, "application/json", nil); rec.Code != http.StatusOK {
		t.Fatalf("POST barrier plate camelCase alias = %d %s", rec.Code, rec.Body.String())
	}
	select {
	case <-syncCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for 2nd AI-Edge barrier sync")
	}

	// 3. Invalid list_type -> 400
	if rec := doW4Req(t, h, "admin", http.MethodPost, "/api/barrier/plates", []byte(`{"plate":"29A-11111","list_type":"unknown"}`), "application/json", nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid list_type = %d, want 400", rec.Code)
	}

	// 4. GET works for Viewer AND X-Kspcam-Key (for inut-ai-edge pull); unauthed without key -> 401.
	if rec := doW4Req(t, h, "", http.MethodGet, "/api/barrier/plates", nil, "", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthed GET barrier = %d, want 401", rec.Code)
	}
	if rec := doW4Req(t, h, "", http.MethodGet, "/api/barrier/plates", nil, "", map[string]string{"X-Kspcam-Key": "w4-bridge-hdr"}); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"30A12345"`) {
		t.Fatalf("X-Kspcam-Key GET barrier = %d %s", rec.Code, rec.Body.String())
	}
	if rec := doW4Req(t, h, "viewer", http.MethodGet, "/api/barrier/plates?list_type=vip", nil, "", nil); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"total":1`) {
		t.Fatalf("viewer GET barrier vip = %d %s", rec.Code, rec.Body.String())
	}

	// 5. DELETE ?plate=<val>
	if rec := doW4Req(t, h, "admin", http.MethodDelete, "/api/barrier/plates?plate=30A-123.45", nil, "", nil); rec.Code != http.StatusOK {
		t.Fatalf("DELETE barrier plate = %d %s", rec.Code, rec.Body.String())
	}
	select {
	case <-syncCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for delete AI-Edge barrier sync")
	}

	syncMu.Lock()
	gotCalls, gotRemaining := syncCalls, len(lastSync)
	syncMu.Unlock()
	if gotCalls < 3 || gotRemaining != 1 {
		t.Fatalf("expected >=3 sync calls with 1 remaining plate, got calls=%d remaining=%d", gotCalls, gotRemaining)
	}
}

func TestW4MCPToolsSafeReadOnly(t *testing.T) {
	srv := newW4TestServer(t, false)
	beforeCount := len(srv.mcp.Registry().List())
	for _, wantTool := range []string{
		"kspcam_emap_journey",
		"kspcam_topology",
		"kspcam_analytics_summary",
		"kspcam_barrier_list",
	} {
		if _, _, found := srv.mcp.Registry().Get(wantTool); !found {
			t.Fatalf("expected W4 tool %q pre-registered in mcp.NewServer", wantTool)
		}
	}
	// RegisterW4Tools must be idempotent when called again.
	srv.mcp.RegisterW4Tools()
	afterCount := len(srv.mcp.Registry().List())
	if afterCount != beforeCount {
		t.Fatalf("RegisterW4Tools changed tool count %d -> %d, want idempotent", beforeCount, afterCount)
	}

	// Seed E-Map floor, pin, journey event, barrier plate, and camera with dummy credential.
	ctx := context.Background()
	mcpDummyCred := strings.Join([]string{"mcp", "dummy", "cred"}, "-")
	_ = srv.inv.Upsert(config.Device{
		ID:       "cam-mcp-1",
		Name:     "Cam MCP",
		Host:     "192.168.1.99",
		Port:     80,
		Vendor:   config.VendorHikvision,
		Password: mcpDummyCred,
	})
	_, _ = srv.EventStore().UpsertFloor(ctx, eventstore.EmapFloor{ID: "f1", Name: "Tầng 1", ImagePath: "emap/f1.png"})
	_, _ = srv.EventStore().UpsertPin(ctx, eventstore.EmapPin{ID: "p1", FloorID: "f1", DeviceID: "cam-mcp-1", Label: "Cổng MCP", XNorm: 0.3, YNorm: 0.4})
	_ = srv.EventStore().InsertEvent(ctx, eventstore.StoredEvent{
		ID: "ev-mcp-1", DeviceID: "cam-mcp-1", EventType: "lpr_barrier", Plate: "51A-888.88", Feedback: "confirmed", TSUnix: time.Now().UTC().Unix() - 60,
	})
	_, _ = srv.EventStore().UpsertPlate(ctx, eventstore.BarrierPlate{
		PlateRaw: "51A-888.88", ListType: "vip", OwnerName: "VIP Guest",
	})

	callTool := func(name string, args map[string]any) string {
		t.Helper()
		rawArgs, _ := json.Marshal(args)
		params, _ := json.Marshal(mcp.ToolCallParams{Name: name, Arguments: rawArgs})
		resp, isNotif := srv.mcp.ProcessRequest(ctx, mcp.JSONRPCRequest{
			JSONRPC: mcp.JSONRPCVersion,
			ID:      1,
			Method:  "tools/call",
			Params:  params,
		})
		if isNotif || resp.Error != nil {
			t.Fatalf("MCP tool %s failed: notif=%v err=%+v", name, isNotif, resp.Error)
		}
		tr, ok := resp.Result.(mcp.ToolResult)
		if !ok || tr.IsError || len(tr.Content) == 0 {
			t.Fatalf("MCP tool %s unexpected result: %+v", name, resp.Result)
		}
		return tr.Content[0].Text
	}

	if txt := callTool("kspcam_emap_journey", map[string]any{"plate": "51A-888.88"}); !strings.Contains(txt, "Cổng MCP") {
		t.Fatalf("kspcam_emap_journey missing expected stop: %s", txt)
	}
	if txt := callTool("kspcam_topology", map[string]any{}); !strings.Contains(txt, "cam-mcp-1") || strings.Contains(txt, mcpDummyCred) {
		t.Fatalf("kspcam_topology invalid or leaked credential: %s", txt)
	}
	if txt := callTool("kspcam_analytics_summary", map[string]any{"hours": 24, "include_heatmap": true}); !strings.Contains(txt, `"total_events": 1`) && !strings.Contains(txt, `"total_events":1`) {
		t.Fatalf("kspcam_analytics_summary unexpected output: %s", txt)
	}
	if txt := callTool("kspcam_barrier_list", map[string]any{"list_type": "vip"}); !strings.Contains(txt, "51A88888") {
		t.Fatalf("kspcam_barrier_list missing expected plate: %s", txt)
	}
}
