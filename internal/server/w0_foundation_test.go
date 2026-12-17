package server

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/camera"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/eventbus"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/eventstore"
)

type fakeAlarmOutCamera struct {
	camera.Camera
	gotChannel int
	gotEnable  bool
	gotPulseMs int
}

func (f *fakeAlarmOutCamera) Close() error { return nil }
func (f *fakeAlarmOutCamera) TriggerAlarmOut(_ context.Context, channel int, enable bool, pulseMs int) error {
	f.gotChannel = channel
	f.gotEnable = enable
	f.gotPulseMs = pulseMs
	return nil
}

func TestW0DeterrenceAliasesAndAlarmOut(t *testing.T) {
	if got, err := NormalizeDeterrenceTarget("light"); err != nil || got != "white_light" {
		t.Fatalf("NormalizeDeterrenceTarget(light) = (%q, %v), want white_light", got, err)
	}
	if got, err := NormalizeDeterrenceTarget("alarm_out"); err != nil || got != "alarm_out" {
		t.Fatalf("NormalizeDeterrenceTarget(alarm_out) = (%q, %v), want alarm_out", got, err)
	}
	if _, err := NormalizeDeterrenceTarget("laser_cannon"); err == nil {
		t.Fatal("expected error for invalid target")
	}
	if ClampDeterrencePulseMs(0) != 1500 || ClampDeterrencePulseMs(50) != 200 || ClampDeterrencePulseMs(99999) != 10000 || ClampDeterrencePulseMs(2500) != 2500 {
		t.Fatalf("ClampDeterrencePulseMs clamping mismatch")
	}

	fake := startFakeSrvDVRIP(t)
	srv := newSmartPSSTestServer(t, fake)
	h := srv.Handler()

	// 1. "light" alias maps to "white_light" on Dahua fake
	rec := doSmartPSSReq(t, h, "admin", http.MethodPost, "/api/deterrence", map[string]any{
		"id": "dahua-nvr-1", "channel": 0, "target": "light", "enable": true,
	})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"target":"white_light"`) || !strings.Contains(rec.Body.String(), `"lightOn":true`) {
		t.Fatalf("POST /api/deterrence light alias = %d %s", rec.Code, rec.Body.String())
	}

	// 2. Invalid target -> 400 Bad Request
	rec = doSmartPSSReq(t, h, "admin", http.MethodPost, "/api/deterrence", map[string]any{
		"id": "dahua-nvr-1", "channel": 0, "target": "invalid_xyz", "enable": true,
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("POST /api/deterrence invalid target = %d, want 400", rec.Code)
	}

	// 3. alarm_out on non-relay Dahua fake -> 501 Not Implemented (not 400!)
	rec = doSmartPSSReq(t, h, "admin", http.MethodPost, "/api/deterrence", map[string]any{
		"id": "dahua-nvr-1", "channel": 0, "target": "alarm_out", "enable": true, "pulseMs": 1500,
	})
	if rec.Code != http.StatusNotImplemented {
		t.Fatalf("POST /api/deterrence alarm_out unsupported = %d %s, want 501", rec.Code, rec.Body.String())
	}

	// 4. alarm_out on mock alarmOutTriggerer verifies pulseMs clamping + default
	mockCam := &fakeAlarmOutCamera{}
	origOpen := openCamera
	openCamera = func(_ context.Context, _ config.Device, _ time.Duration) (camera.Camera, error) {
		return mockCam, nil
	}
	t.Cleanup(func() { openCamera = origOpen })

	rec = doSmartPSSReq(t, h, "admin", http.MethodPost, "/api/deterrence", map[string]any{
		"id": "dahua-nvr-1", "channel": 2, "target": "alarm_out", "enable": true, "pulseMs": 50000,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/deterrence alarm_out mock = %d %s", rec.Code, rec.Body.String())
	}
	if mockCam.gotChannel != 2 || !mockCam.gotEnable || mockCam.gotPulseMs != 10000 {
		t.Fatalf("alarm_out mock got ch=%d enable=%v pulseMs=%d, want (2, true, 10000)", mockCam.gotChannel, mockCam.gotEnable, mockCam.gotPulseMs)
	}
	var resp struct {
		OK      bool   `json:"ok"`
		Target  string `json:"target"`
		PulseMs int    `json:"pulseMs"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || !resp.OK || resp.Target != "alarm_out" || resp.PulseMs != 10000 {
		t.Fatalf("unexpected alarm_out response: %+v err=%v", resp, err)
	}
}

func TestW0ServerEventStoreWiringAndHeatmap(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Default()
	cfg.ConfigPath = filepath.Join(dir, "config.yaml")
	cfg.CamerasFile = filepath.Join(dir, "cameras.yaml")
	cfg.EventStore.Enabled = true
	cfg.EventStore.DBPath = filepath.Join(dir, "kspcam.sqlite")
	cfg.Events.Enabled = false

	inv, err := config.LoadInventory(cfg.CamerasFile)
	if err != nil {
		t.Fatalf("load inventory: %v", err)
	}
	srv, err := New(cfg, inv)
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	defer srv.Close()

	st := srv.EventStore()
	if st == nil {
		t.Fatal("expected Server.EventStore() != nil when EventStore.Enabled=true")
	}

	// Publish Vietnamese event -> synchronous storeHook commits immediately for FTS5 read-your-writes.
	ok := srv.events.Publish(eventbus.Event{
		DeviceID:   "cam-cong-1",
		DeviceName: "Cổng Trước",
		EventType:  eventbus.EventLPRBarrier,
		State:      eventbus.StatePulse,
		Source:     "ai_edge",
		Summary:    "Xe đỏ biển số 51A-123.45 đang đi qua cổng",
		Metadata: map[string]any{
			"plate":      "51A12345",
			"confidence": 0.96,
			"direction":  "in",
		},
	})
	if !ok {
		t.Fatal("expected Publish lpr_barrier to return true")
	}

	res, err := st.SearchEvents(context.Background(), eventstore.SearchQuery{
		Query: "xe do dang di",
		Limit: 10,
	})
	if err != nil {
		t.Fatalf("SearchEvents: %v", err)
	}
	if res.Total != 1 || len(res.Items) != 1 || res.Items[0].Plate != "51A12345" {
		t.Fatalf("expected 1 FTS5 hit with plate 51A12345, got total=%d items=%+v", res.Total, res.Items)
	}

	// Publish heatmap_snapshot -> populates heatmap_hourly automatically.
	grid := make([]any, eventstore.HeatmapCells)
	for i := range grid {
		grid[i] = float64(0)
	}
	grid[17] = float64(5)
	ts := time.Date(2026, 12, 17, 11, 15, 0, 0, time.UTC)
	if !srv.events.Publish(eventbus.Event{
		DeviceID:  "cam-cong-1",
		Channel:   1,
		EventType: eventbus.EventHeatmapSnapshot,
		State:     eventbus.StatePulse,
		Timestamp: ts.Format(time.RFC3339),
		Metadata:  map[string]any{"grid_16x9": grid},
	}) {
		t.Fatal("expected Publish heatmap_snapshot to succeed")
	}

	agg, err := st.QueryHeatmap16x9(context.Background(), "cam-cong-1", 1, ts.Unix()-60, ts.Unix()+3600)
	if err != nil {
		t.Fatalf("QueryHeatmap16x9: %v", err)
	}
	if len(agg) != eventstore.HeatmapCells || agg[17] != 5 {
		t.Fatalf("expected heatmap cell[17]=5, got len=%d cell[17]=%d", len(agg), agg[17])
	}
}
