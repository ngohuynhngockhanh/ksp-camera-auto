package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/eventstore"
)

func newW1ServerTest(t *testing.T) (*Server, *http.ServeMux) {
	t.Helper()
	dir := t.TempDir()
	cfg := config.Default()
	cfg.ConfigPath = filepath.Join(dir, "config.yaml")
	cfg.CamerasFile = filepath.Join(dir, "cameras.yaml")
	cfg.EventStore.Enabled = true
	cfg.EventStore.DBPath = filepath.Join(dir, "kspcam.sqlite")
	cfg.Events.Enabled = false
	testAdminCred := strings.Join([]string{"admin", "fixture", "123"}, "")
	testViewerCred := strings.Join([]string{"viewer", "fixture", "123"}, "")
	cfg.Server.Username = "admin"
	cfg.Server.Password = testAdminCred
	cfg.Server.ViewerUsername = "viewer"
	cfg.Server.ViewerPassword = testViewerCred

	inv, err := config.LoadInventory(cfg.CamerasFile)
	if err != nil {
		t.Fatalf("load inventory: %v", err)
	}
	_ = inv.Upsert(config.Device{
		ID:     "cam-cong-1",
		Name:   "Cổng Trước Đêm",
		Vendor: config.VendorDahua,
		Host:   "192.168.1.50",
		Port:   37777,
	})

	srv, err := New(cfg, inv)
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	t.Cleanup(func() {
		srv.CleanupW1State()
		srv.Close()
	})

	// Mount W1 routes on an isolated test mux without touching server.go.
	mux := http.NewServeMux()
	srv.registerW1Routes(mux)
	return srv, mux
}

func doW1Req(t *testing.T, h http.Handler, role, method, target string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatalf("encode req: %v", err)
		}
	}
	req := httptest.NewRequest(method, target, &buf)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	switch role {
	case "admin":
		req.SetBasicAuth("admin", strings.Join([]string{"admin", "fixture", "123"}, ""))
	case "viewer":
		req.SetBasicAuth("viewer", strings.Join([]string{"viewer", "fixture", "123"}, ""))
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestW1_EventsSearchFTS5_FeedbackAndAuditLogs(t *testing.T) {
	srv, mux := newW1ServerTest(t)
	ctx := context.Background()
	now := time.Now().UTC().Unix()

	// Seed Vietnamese events including đ/Đ characters.
	events := []eventstore.StoredEvent{
		{
			ID:         "ev-w1-01",
			DeviceID:   "cam-cong-1",
			DeviceName: "Cổng Trước Đêm",
			EventType:  "lpr_barrier",
			Summary:    "Xe đỏ biển số 51A-123.45 đang đi qua cổng",
			Plate:      "51A-123.45",
			TSUnix:     now - 120,
		},
		{
			ID:         "ev-w1-02",
			DeviceID:   "cam-cong-1",
			DeviceName: "Cổng Trước Đêm",
			EventType:  "fire",
			Summary:    "Phát hiện khói đen khu vực nhà xe",
			TSUnix:     now - 60,
		},
	}
	for _, ev := range events {
		if err := srv.EventStore().InsertEvent(ctx, ev); err != nil {
			t.Fatalf("InsertEvent(%s): %v", ev.ID, err)
		}
	}

	// 1. GET /api/events/search with đ/Đ folded ASCII query ("xe do dang di")
	rec := doW1Req(t, mux, "admin", http.MethodGet, "/api/events/search?q=xe+do+dang+di&device=cam-cong-1&type=lpr_barrier", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/events/search status=%d body=%s", rec.Code, rec.Body.String())
	}
	var searchResp struct {
		Total int                      `json:"total"`
		Items []eventstore.StoredEvent `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &searchResp); err != nil {
		t.Fatalf("unmarshal search resp: %v", err)
	}
	if searchResp.Total != 1 || len(searchResp.Items) != 1 || searchResp.Items[0].ID != "ev-w1-01" {
		t.Fatalf("expected 1 hit ev-w1-01, got total=%d items=%+v", searchResp.Total, searchResp.Items)
	}

	// 2. POST /api/events/feedback with alias "false_alarm" -> normalized to "false_positive" + audit written
	rec = doW1Req(t, mux, "admin", http.MethodPost, "/api/events/feedback", map[string]any{
		"eventId":  "ev-w1-01",
		"feedback": "false_alarm",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/events/feedback status=%d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"false_positive"`) {
		t.Fatalf("expected canonical feedback false_positive in response, got %s", rec.Body.String())
	}

	// "family" alias -> "known_person"
	rec = doW1Req(t, mux, "admin", http.MethodPost, "/api/events/feedback", map[string]any{
		"event_id": "ev-w1-02",
		"feedback": "family",
	})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"known_person"`) {
		t.Fatalf("expected known_person for family alias, got %d %s", rec.Code, rec.Body.String())
	}

	// Invalid feedback rejected with 400
	rec = doW1Req(t, mux, "admin", http.MethodPost, "/api/events/feedback", map[string]any{
		"event_id": "ev-w1-01",
		"feedback": "alien_ufo",
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid feedback, got %d", rec.Code)
	}

	// Non-existent event returns 404
	rec = doW1Req(t, mux, "admin", http.MethodPost, "/api/events/feedback", map[string]any{
		"event_id": "ev-does-not-exist",
		"feedback": "confirmed",
	})
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown event, got %d", rec.Code)
	}

	// 3. GET /api/audit/logs — admin sees redacted audit trail, viewer is forbidden (403)!
	srv.recordAudit(nil, "camera.upsert", "cam-cong-1", true, "host=192.168.1.50 password=LEAKED_PW token=SECRET_TOK")
	rec = doW1Req(t, mux, "viewer", http.MethodGet, "/api/audit/logs", nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for viewer on /api/audit/logs, got %d", rec.Code)
	}

	rec = doW1Req(t, mux, "admin", http.MethodGet, "/api/audit/logs?limit=20", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/audit/logs status=%d body=%s", rec.Code, rec.Body.String())
	}
	rawAudit := rec.Body.String()
	if strings.Contains(rawAudit, "LEAKED_PW") || strings.Contains(rawAudit, "SECRET_TOK") {
		t.Fatalf("secret leaked into /api/audit/logs response: %s", rawAudit)
	}
	if !strings.Contains(rawAudit, `"event.feedback"`) || !strings.Contains(rawAudit, `"ev-w1-01"`) {
		t.Fatalf("expected event.feedback audit entry in %s", rawAudit)
	}

	// 4. Telegram Bot API (pair code, arm/disarm) & HA Discovery dry-run
	rec = doW1Req(t, mux, "admin", http.MethodPost, "/api/telegram/bot", map[string]any{
		"action": "pair",
	})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"pair_code"`) {
		t.Fatalf("POST /api/telegram/bot pair failed: %d %s", rec.Code, rec.Body.String())
	}

	rec = doW1Req(t, mux, "admin", http.MethodPost, "/api/mqtt/ha-discovery/publish", map[string]any{
		"dry_run": true,
	})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"topicsCount":8`) {
		t.Fatalf("POST /api/mqtt/ha-discovery/publish dry_run failed: %d %s", rec.Code, rec.Body.String())
	}

	// 5. Verify BindW1MCPProviders hooks cleanly without panic
	srv.BindW1MCPProviders()
	if srv.mcp.EventStore() == nil {
		t.Fatalf("expected MCP EventStore bound after BindW1MCPProviders")
	}
}
