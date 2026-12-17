package eventstore

import (
	"context"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestFoldVietnameseAndFTS5(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"Báo động đỏ tại Đà Nẵng", "bao dong do tai da nang"},
		{"ĐỘNG CƠ ĐANG CHẠY", "dong co dang chay"},
		{"Người lạ vượt hàng rào", "nguoi la vuot hang rao"},
		{"30A-123.45", "30a-123.45"},
	}
	for _, tc := range cases {
		if got := FoldVietnamese(tc.in); got != tc.want {
			t.Errorf("FoldVietnamese(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	st, err := Open(filepath.Join(t.TempDir(), "test.sqlite"), Options{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	ctx := context.Background()
	now := time.Now().UTC().Unix()
	events := []StoredEvent{
		{
			ID:         "ev_1",
			DeviceID:   "cam-gate",
			DeviceName: "Cổng Chính Đà Nẵng",
			EventType:  "fire",
			Summary:    "Phát hiện báo động đỏ khói lửa khu vực kho",
			TSUnix:     now - 120,
		},
		{
			ID:         "ev_2",
			DeviceID:   "cam-lane",
			DeviceName: "Làn Xe Vào",
			EventType:  "lpr_barrier",
			Plate:      "30A-123.45",
			Summary:    "Xe ô tô biển số 30A-123.45 đi vào cổng",
			Direction:  "in",
			TSUnix:     now - 60,
		},
		{
			ID:         "ev_3",
			DeviceID:   "cam-hall",
			DeviceName: "Hành Lang Tầng 2",
			EventType:  "fall",
			Summary:    "Phát hiện người ngã bất động trên sàn",
			TSUnix:     now - 30,
		},
	}
	for _, ev := range events {
		if err := st.InsertEvent(ctx, ev); err != nil {
			t.Fatalf("InsertEvent(%s): %v", ev.ID, err)
		}
	}

	// Critical regression check: ASCII "do" and "dong" MUST match Vietnamese "đỏ" and "động"!
	res, err := st.SearchEvents(ctx, SearchQuery{Query: "bao dong do da nang"})
	if err != nil {
		t.Fatalf("SearchEvents ASCII đ->d: %v", err)
	}
	if res.Total != 1 || len(res.Items) != 1 || res.Items[0].ID != "ev_1" {
		t.Fatalf("expected ev_1 for ASCII 'bao dong do da nang', got total=%d items=%+v", res.Total, res.Items)
	}

	// Accented query also matches cleanly.
	res2, err := st.SearchEvents(ctx, SearchQuery{Query: "bất động"})
	if err != nil {
		t.Fatalf("SearchEvents accented: %v", err)
	}
	if res2.Total != 1 || res2.Items[0].ID != "ev_3" {
		t.Fatalf("expected ev_3 for 'bất động', got %+v", res2)
	}

	// Hyphenated plate query must NOT break FTS5 syntax.
	res3, err := st.SearchEvents(ctx, SearchQuery{Query: "30A-123.45"})
	if err != nil {
		t.Fatalf("SearchEvents hyphenated plate: %v", err)
	}
	if res3.Total != 1 || res3.Items[0].ID != "ev_2" {
		t.Fatalf("expected ev_2 for '30A-123.45', got %+v", res3)
	}

	// Feedback update & filter.
	updated, err := st.UpdateEventFeedback(ctx, "ev_1", "confirmed", "admin")
	if err != nil || updated.Feedback != "confirmed" {
		t.Fatalf("UpdateEventFeedback: err=%v ev=%+v", err, updated)
	}
	res4, err := st.SearchEvents(ctx, SearchQuery{Feedback: "confirmed"})
	if err != nil || res4.Total != 1 || res4.Items[0].ID != "ev_1" {
		t.Fatalf("SearchEvents feedback filter: err=%v res=%+v", err, res4)
	}

	// Cursor replay for SSE Last-Event-ID.
	replayed, err := st.EventsSinceID(ctx, "ev_1", 10)
	if err != nil || len(replayed) != 2 || replayed[0].ID != "ev_2" || replayed[1].ID != "ev_3" {
		t.Fatalf("EventsSinceID: err=%v got=%+v", err, replayed)
	}
}

func TestWALConcurrencyAuditEmapBarrierHeatmap(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "concurrent.sqlite"), Options{
		RetentionDays: 30,
		MaxEvents:     500,
		MaxAuditRows:  500,
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	ctx := context.Background()
	now := time.Now().UTC().Unix()

	// Concurrent writers & readers under -race.
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for j := 0; j < 10; j++ {
				_ = st.InsertEvent(ctx, StoredEvent{
					ID:         fmt.Sprintf("ev_%d_%d", worker, j),
					DeviceID:   fmt.Sprintf("cam-%d", worker%2),
					DeviceName: "Camera Đường Vào",
					EventType:  "human",
					Summary:    "Người đi qua cửa chính",
					TSUnix:     now + int64(j),
				})
				_, _ = st.SearchEvents(ctx, SearchQuery{Query: "duong vao", Limit: 5})
			}
		}(i)
	}
	wg.Wait()

	// Audit logs.
	if err := st.InsertAudit(ctx, AuditEntry{
		Actor:    "admin",
		Role:     "admin",
		ClientIP: "127.0.0.1",
		Action:   "camera.upsert",
		Target:   "cam-0",
		OK:       true,
		Detail:   "updated bitrate",
	}); err != nil {
		t.Fatalf("InsertAudit: %v", err)
	}
	totalAud, logs, err := st.QueryAuditLogs(ctx, AuditQuery{Actor: "admin", Action: "camera."})
	if err != nil || totalAud != 1 || len(logs) != 1 || !logs[0].OK {
		t.Fatalf("QueryAuditLogs: err=%v total=%d logs=%+v", err, totalAud, logs)
	}

	// Barrier plates (snake_case normalization).
	bp, err := st.UpsertPlate(ctx, BarrierPlate{
		PlateRaw:  "30A-123.45",
		ListType:  "whitelist",
		OwnerName: "Nguyễn Văn A",
	})
	if err != nil || bp.PlateNorm != "30A12345" {
		t.Fatalf("UpsertPlate: err=%v bp=%+v", err, bp)
	}
	plates, err := st.ListPlates(ctx, "whitelist")
	if err != nil || len(plates) != 1 {
		t.Fatalf("ListPlates: err=%v got=%+v", err, plates)
	}
	if err := st.DeletePlate(ctx, "30a12345"); err != nil {
		t.Fatalf("DeletePlate: %v", err)
	}

	// E-Map floor + pins + journey + cascade delete.
	if _, err := st.UpsertFloor(ctx, EmapFloor{ID: "f1", Name: "Tầng 1", ImagePath: "emap/f1.png"}); err != nil {
		t.Fatalf("UpsertFloor: %v", err)
	}
	if _, err := st.UpsertPin(ctx, EmapPin{ID: "p1", FloorID: "f1", DeviceID: "cam-0", Channel: 0, XNorm: 0.2, YNorm: 0.3}); err != nil {
		t.Fatalf("UpsertPin p1: %v", err)
	}
	if _, err := st.UpsertPin(ctx, EmapPin{ID: "p2", FloorID: "f1", DeviceID: "cam-1", Channel: 0, XNorm: 0.8, YNorm: 0.7}); err != nil {
		t.Fatalf("UpsertPin p2: %v", err)
	}
	stops, err := st.QueryJourney(ctx, JourneyQuery{EventType: "human", Limit: 10})
	if err != nil || len(stops) == 0 {
		t.Fatalf("QueryJourney: err=%v len=%d", err, len(stops))
	}
	if err := st.DeleteFloor(ctx, "f1"); err != nil {
		t.Fatalf("DeleteFloor: %v", err)
	}
	pinsAfter, err := st.ListPins(ctx, "f1")
	if err != nil || len(pinsAfter) != 0 {
		t.Fatalf("expected cascade delete of emap_pins, got err=%v len=%d", err, len(pinsAfter))
	}

	// 16x9 Heatmap aggregation.
	grid := make([]int, HeatmapCells)
	grid[0] = 3
	grid[143] = 5
	if err := st.UpsertHeatmapBucket(ctx, "cam-0", 0, now, grid, true); err != nil {
		t.Fatalf("UpsertHeatmapBucket 1: %v", err)
	}
	if err := st.UpsertHeatmapBucket(ctx, "cam-0", 0, now, grid, true); err != nil {
		t.Fatalf("UpsertHeatmapBucket 2: %v", err)
	}
	agg, err := st.QueryHeatmap16x9(ctx, "cam-0", 0, now-3600, now+3600)
	if err != nil || agg[0] != 6 || agg[143] != 10 {
		t.Fatalf("QueryHeatmap16x9: err=%v agg[0]=%d agg[143]=%d", err, agg[0], agg[143])
	}
}
