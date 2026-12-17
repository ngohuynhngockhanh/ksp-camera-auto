package reports

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/eventstore"
)

func openTestEventStore(t *testing.T) *eventstore.Store {
	t.Helper()
	st, err := eventstore.Open(filepath.Join(t.TempDir(), "reports.sqlite"), eventstore.Options{})
	if err != nil {
		t.Fatalf("open eventstore: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestComputeSummaryHeatmapAndExports(t *testing.T) {
	st := openTestEventStore(t)
	ctx := context.Background()

	base := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC).Unix()
	events := []eventstore.StoredEvent{
		{ID: "e1", DeviceID: "cam-1", DeviceName: "Cổng 1", EventType: "person", Feedback: "confirmed", TSUnix: base + 120},
		{ID: "e2", DeviceID: "cam-1", DeviceName: "Cổng 1", EventType: "fire", Feedback: "false_positive", TSUnix: base + 240},
		{ID: "e3", DeviceID: "cam-1", DeviceName: "Cổng 1", EventType: "lpr_barrier", Plate: "30A12345", Feedback: "known_person", TSUnix: base + 3700},
		{ID: "e4", DeviceID: "cam-1", DeviceName: "Cổng 1", EventType: "tripwire_count", Direction: "in", TSUnix: base + 3800},
		{ID: "e5", DeviceID: "cam-1", DeviceName: "Cổng 1", EventType: "tripwire_count", Direction: "out", TSUnix: base + 3900},
		{ID: "e6", DeviceID: "cam-1", DeviceName: "Cổng 1", EventType: "tripwire_count", Metadata: map[string]any{"delta_in": 4, "delta_out": 2}, TSUnix: base + 7400},
		{ID: "e7", DeviceID: "cam-2", DeviceName: "Sân 2", EventType: "motion", TSUnix: base + 7500},
	}
	for _, ev := range events {
		if err := st.InsertEvent(ctx, ev); err != nil {
			t.Fatalf("InsertEvent %s: %v", ev.ID, err)
		}
	}

	// Query summary across all devices (4-hour span).
	sum, err := ComputeSummary(ctx, st, SummaryQuery{
		FromUnix: base,
		ToUnix:   base + 3*3600,
	})
	if err != nil {
		t.Fatalf("ComputeSummary: %v", err)
	}
	if sum.TotalEvents != 7 {
		t.Fatalf("TotalEvents = %d, want 7", sum.TotalEvents)
	}
	if sum.Traffic.In != 5 || sum.Traffic.Out != 3 || sum.Traffic.Net != 2 {
		t.Fatalf("Traffic = %+v, want in=5 out=3 net=2", sum.Traffic)
	}
	// positive = confirmed(1) + known_person(1) = 2; false_positive = 1 -> 66.7%
	if sum.Accuracy.Confirmed != 1 || sum.Accuracy.KnownPerson != 1 || sum.Accuracy.FalsePositive != 1 || sum.Accuracy.AccuracyPct != 66.7 {
		t.Fatalf("Accuracy = %+v, want confirmed=1 known=1 fp=1 pct=66.7", sum.Accuracy)
	}
	if len(sum.Hourly) != 4 {
		t.Fatalf("len(Hourly) = %d, want 4", len(sum.Hourly))
	}

	// Query filtered to cam-1 only (excludes e7).
	sumCam1, err := ComputeSummary(ctx, st, SummaryQuery{
		DeviceID: "cam-1",
		FromUnix: base,
		ToUnix:   base + 3*3600,
	})
	if err != nil || sumCam1.TotalEvents != 6 {
		t.Fatalf("ComputeSummary(cam-1) = %d err=%v, want 6", sumCam1.TotalEvents, err)
	}

	// Heatmap 16x9.
	grid := make([]int, eventstore.HeatmapCells)
	grid[0] = 2
	grid[143] = 10
	if err := st.UpsertHeatmapBucket(ctx, "cam-1", 0, base, grid, true); err != nil {
		t.Fatalf("UpsertHeatmapBucket: %v", err)
	}
	hm, err := ComputeHeatmap(ctx, st, "cam-1", 0, base, base+3600)
	if err != nil {
		t.Fatalf("ComputeHeatmap: %v", err)
	}
	if hm.Cols != 16 || hm.Rows != 9 || len(hm.Cells) != 144 || hm.MaxValue != 10 || hm.TotalHits != 12 {
		t.Fatalf("unexpected heatmap: cols=%d rows=%d len=%d max=%d total=%d", hm.Cols, hm.Rows, len(hm.Cells), hm.MaxValue, hm.TotalHits)
	}
	if hm.Normalized[0] != 0.2 || hm.Normalized[143] != 1.0 {
		t.Fatalf("unexpected normalized cells: [0]=%v [143]=%v", hm.Normalized[0], hm.Normalized[143])
	}

	// CSV & HTML exports.
	csvBytes, err := ExportCSV(sum)
	if err != nil || !strings.Contains(string(csvBytes), "hour_iso,label,total_events,traffic_in,traffic_out") {
		t.Fatalf("ExportCSV failed: err=%v body=%q", err, string(csvBytes))
	}
	htmlBytes, err := ExportHTML(sum)
	if err != nil || !strings.Contains(string(htmlBytes), "BÁO CÁO PHÂN TÍCH AN NINH") {
		t.Fatalf("ExportHTML failed: err=%v", err)
	}
}

func TestBuildAndSendShiftReportTelegram(t *testing.T) {
	var gotPath string
	var gotPayload map[string]any
	tgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		_ = json.NewDecoder(r.Body).Decode(&gotPayload)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":42}}`))
	}))
	defer tgSrv.Close()

	rep := BuildShiftReport(ShiftReportInput{
		BoxID:         "box-hn-01",
		SiteName:      "Kho <Bắc Ninh>",
		PeriodHours:   24,
		GeneratedAt:   time.Date(2026, 12, 17, 11, 0, 0, 0, time.UTC),
		CamerasTotal:  16,
		CamerasOnline: 15,
		DiskTotalGB:   256,
		DiskUsedGB:    128,
		DiskUsedPct:   50,
		Summary: SummaryReport{
			TotalEvents: 42,
			ByType:      map[string]int{"person": 30, "lpr_barrier": 12},
			Traffic:     TrafficStats{In: 18, Out: 15, Net: 3, Total: 33},
			Accuracy:    AIAccuracy{Confirmed: 9, FalsePositive: 1, RatedTotal: 10, AccuracyPct: 90.0},
		},
	})
	if rep.CameraOnlineRatePct != 93.8 {
		t.Fatalf("CameraOnlineRatePct = %v, want 93.8", rep.CameraOnlineRatePct)
	}
	if !strings.Contains(rep.TelegramHTML, "BÁO CÁO CA VẬN HÀNH (24 GIỜ)") || !strings.Contains(rep.TelegramHTML, "Kho &lt;Bắc Ninh&gt;") {
		t.Fatalf("unexpected TelegramHTML: %s", rep.TelegramHTML)
	}
	if !strings.Contains(rep.TelegramHTML, "15/16 (93.8%)") || !strings.Contains(rep.TelegramHTML, "128/256 GB (50%)") {
		t.Fatalf("TelegramHTML missing online rate or disk stats: %s", rep.TelegramHTML)
	}

	err := SendShiftReportTelegram(context.Background(), tgSrv.Client(), tgSrv.URL, "secret-bot-token", "-100123456", rep)
	if err != nil {
		t.Fatalf("SendShiftReportTelegram failed: %v", err)
	}
	if gotPath != "/botsecret-bot-token/sendMessage" {
		t.Fatalf("unexpected telegram path: %s", gotPath)
	}
	if gotPayload["chat_id"] != "-100123456" || gotPayload["parse_mode"] != "HTML" {
		t.Fatalf("unexpected telegram payload: %+v", gotPayload)
	}

	// Ensure bot token is NEVER leaked in error messages.
	err = SendShiftReportTelegram(context.Background(), tgSrv.Client(), "http://127.0.0.1:1", "super-secret-token-xyz", "-1001", rep)
	if err == nil || strings.Contains(err.Error(), "super-secret-token-xyz") {
		t.Fatalf("expected error without leaked bot token, got: %v", err)
	}
}
