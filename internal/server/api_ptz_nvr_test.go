package server

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
)

func TestPTZ_VirtualNVRChannelResolution(t *testing.T) {
	fake := startFakeSrvDVRIP(t)

	cfg := config.Default()
	cfg.Server.Username = "admin"
	cfg.Server.Password = testSmartPSSAdminCred
	cfg.Server.ViewerUsername = "viewer"
	cfg.Server.ViewerPassword = testSmartPSSViewerCred

	inv, err := config.LoadInventory(filepath.Join(t.TempDir(), "cameras.yaml"))
	if err != nil {
		t.Fatalf("LoadInventory: %v", err)
	}
	// Parent NVR + virtual per-channel entry (matches 4.38 192.168.1.73:37777_c23 for DH-H5AE)
	// + virtual linked entry referencing parent NVR on same host.
	for _, d := range []config.Device{
		{
			ID: "nvr-parent", Name: "Dahua NVR", Host: fake.host, Port: fake.port,
			Vendor: config.VendorDahua, Username: "root", Password: testSmartPSSDahuaCred, IsNVR: true,
		},
		{
			ID: "nvr-c23", Name: "Camera30 H5AE", Host: fake.host, Port: fake.port,
			Vendor: config.VendorDahua, Username: "root", Password: testSmartPSSDahuaCred, NVRChannel: 23,
		},
		{
			ID: "nvr-linked-c11", Name: "Camera11 H3AE", Host: fake.host, Port: fake.port,
			Vendor: config.VendorDahua, Username: "root", Password: testSmartPSSDahuaCred, NVRID: "nvr-parent", NVRChannel: 11,
		},
	} {
		if err := inv.Upsert(d); err != nil {
			t.Fatalf("Upsert %s: %v", d.ID, err)
		}
	}

	srv, err := New(cfg, inv)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	h := srv.Handler()

	// 1. Virtual NVR channel entry with channel omitted (0) must target channel 22 (K23).
	rec := doSmartPSSReq(t, h, "admin", http.MethodPost, "/api/ptz", map[string]any{
		"id": "nvr-c23", "code": "Left", "speed": 5, "start": true,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/ptz (nvr-c23 omitted ch) = %d %s", rec.Code, rec.Body.String())
	}
	fake.mu.Lock()
	if fake.lastPTZInstanceCh != 22 || fake.lastPTZChannel != 22 || fake.lastPTZArg1 != 5 || fake.lastPTZArg2 != 5 {
		t.Fatalf("nvr-c23 PTZ got inst=%d ch=%d arg1=%d arg2=%d, want (22, 22, 5, 5)",
			fake.lastPTZInstanceCh, fake.lastPTZChannel, fake.lastPTZArg1, fake.lastPTZArg2)
	}
	fake.mu.Unlock()

	// 2. Virtual NVR channel entry with explicit non-zero channel=10 preserves channel 10.
	rec = doSmartPSSReq(t, h, "admin", http.MethodPost, "/api/ptz", map[string]any{
		"id": "nvr-c23", "channel": 10, "code": "Right", "speed": 4, "start": true,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/ptz (nvr-c23 explicit ch=10) = %d %s", rec.Code, rec.Body.String())
	}
	fake.mu.Lock()
	if fake.lastPTZInstanceCh != 10 || fake.lastPTZChannel != 10 {
		t.Fatalf("nvr-c23 explicit ch=10 got inst=%d ch=%d, want (10, 10)", fake.lastPTZInstanceCh, fake.lastPTZChannel)
	}
	fake.mu.Unlock()

	// 3. GET /api/ptz/presets on nvr-c23 without channel must query channel 22 and report channel 22.
	rec = doSmartPSSReq(t, h, "admin", http.MethodGet, "/api/ptz/presets?id=nvr-c23&channel=0", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/ptz/presets (nvr-c23) = %d %s", rec.Code, rec.Body.String())
	}
	var presResp struct {
		Channel int `json:"channel"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &presResp); err != nil {
		t.Fatalf("decode presets resp: %v", err)
	}
	fake.mu.Lock()
	if fake.lastPTZInstanceCh != 22 || fake.lastPresetsChannel != 22 || presResp.Channel != 22 {
		t.Fatalf("nvr-c23 presets got inst=%d rpcCh=%d respCh=%d, want (22, 22, 22)",
			fake.lastPTZInstanceCh, fake.lastPresetsChannel, presResp.Channel)
	}
	fake.mu.Unlock()

	// 4. Linked same-host NVR entry (nvr-linked-c11) routes via parent NVR on channel 10.
	rec = doSmartPSSReq(t, h, "admin", http.MethodPost, "/api/ptz", map[string]any{
		"id": "nvr-linked-c11", "channel": 0, "code": "Up", "speed": 3, "start": true,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/ptz (nvr-linked-c11) = %d %s", rec.Code, rec.Body.String())
	}
	fake.mu.Lock()
	if fake.lastPTZInstanceCh != 10 || fake.lastPTZChannel != 10 {
		t.Fatalf("nvr-linked-c11 PTZ got inst=%d ch=%d, want (10, 10)", fake.lastPTZInstanceCh, fake.lastPTZChannel)
	}
	fake.mu.Unlock()

	// 5. Parent NVR with IsNVR=true and channel=0 keeps channel 0.
	rec = doSmartPSSReq(t, h, "admin", http.MethodPost, "/api/ptz", map[string]any{
		"id": "nvr-parent", "channel": 0, "code": "Down", "speed": 2, "start": true,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/ptz (nvr-parent ch=0) = %d %s", rec.Code, rec.Body.String())
	}
	fake.mu.Lock()
	if fake.lastPTZInstanceCh != 0 || fake.lastPTZChannel != 0 {
		t.Fatalf("nvr-parent ch=0 PTZ got inst=%d ch=%d, want (0, 0)", fake.lastPTZInstanceCh, fake.lastPTZChannel)
	}
	fake.mu.Unlock()
}
