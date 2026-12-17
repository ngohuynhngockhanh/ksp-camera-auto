package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
)

func TestW6FullIntegrationRoutesAndMCP115(t *testing.T) {
	dir := t.TempDir()
	adminCred := strings.Join([]string{"w6", "admin", "fixture"}, "-")
	viewerCred := strings.Join([]string{"w6", "viewer", "fixture"}, "-")
	camCred := strings.Join([]string{"w6", "cam", "fixture"}, "-")

	cfg := config.Default()
	cfg.ConfigPath = filepath.Join(dir, "config.yaml")
	cfg.CamerasFile = filepath.Join(dir, "cameras.yaml")
	cfg.Server.Username = "admin"
	cfg.Server.Password = adminCred
	cfg.Server.ViewerUsername = "viewer"
	cfg.Server.ViewerPassword = viewerCred
	cfg.Events.Enabled = false
	cfg.AntiA.Enabled = false
	cfg.EventStore.Enabled = true
	cfg.EventStore.DBPath = filepath.Join(dir, "kspcam.sqlite")
	cfg.VMSUplink.Enabled = true
	cfg.Talk.Enabled = true
	cfg.MCP.Enabled = true
	cfg.MCP.AllowUnauthenticatedLoopback = true

	inv, err := config.LoadInventory(cfg.CamerasFile)
	if err != nil {
		t.Fatalf("LoadInventory: %v", err)
	}
	if err := inv.Upsert(config.Device{
		ID:       "cam-w6-1",
		Name:     "Cam W6",
		Host:     "192.168.1.55",
		Port:     37777,
		Vendor:   config.VendorDahua,
		Username: "admin",
		Password: camCred,
	}); err != nil {
		t.Fatalf("inv.Upsert: %v", err)
	}
	srv, err := New(cfg, inv)
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	defer srv.Close()

	// 1. Exact 115 MCP tools (114 in internal/mcp + 1 kspcam_rescue_box) & Zero-Trust exclusions.
	tools := srv.mcp.Registry().List()
	if len(tools) != 115 {
		t.Fatalf("expected exactly 115 MCP tools on live Server, got %d", len(tools))
	}
	for _, forbidden := range []string{
		"kspcam_updater_apply",
		"kspcam_vms_pair_token",
		"kspcam_backup_restore",
		"kspcam_backup_kspcfg_import",
	} {
		if _, _, found := srv.mcp.Registry().Get(forbidden); found {
			t.Fatalf("Zero-Trust violation: forbidden tool %q registered in MCP", forbidden)
		}
	}

	h := srv.Handler()

	// 2. Public PWA routes (/manifest.webmanifest, /sw.js) work unauthenticated.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/manifest.webmanifest", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Content-Type"), "application/manifest+json") {
		t.Fatalf("GET /manifest.webmanifest = %d ct=%q", rec.Code, rec.Header().Get("Content-Type"))
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/sw.js", nil))
	if rec.Code != http.StatusOK || rec.Header().Get("Service-Worker-Allowed") != "/" {
		t.Fatalf("GET /sw.js = %d sw-allowed=%q", rec.Code, rec.Header().Get("Service-Worker-Allowed"))
	}

	// 3. Smoke-check live wiring of W1, W2, W3, W4 endpoints via server.New().
	adminGet := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.SetBasicAuth("admin", adminCred)
		r := httptest.NewRecorder()
		h.ServeHTTP(r, req)
		return r
	}
	for _, ep := range []string{
		"/api/events/search?q=test",
		"/api/audit/logs",
		"/api/kiosk/config",
		"/api/scan/interfaces",
		"/api/ip-recovery/status",
		"/api/cameras/csv",
		"/api/talk/capabilities?id=cam-w6-1",
		"/api/vms/pair-token",
		"/api/emap/floors",
		"/api/topology",
		"/api/reports/summary",
		"/api/barrier/plates",
	} {
		r := adminGet(ep)
		if r.Code != http.StatusOK {
			t.Fatalf("admin GET %s = %d body=%s", ep, r.Code, r.Body.String())
		}
	}

	// 4. MCP 2025-03-26 Streamable HTTP initialize + resources/list (4) + prompts/list (3) + DELETE /mcp.
	postMCP := func(body any, sessID string) *httptest.ResponseRecorder {
		b, _ := json.Marshal(body)
		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:2028/mcp", bytes.NewReader(b))
		req.RemoteAddr = "127.0.0.1:42424"
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("MCP-Protocol-Version", "2025-03-26")
		if sessID != "" {
			req.Header.Set("Mcp-Session-Id", sessID)
		}
		r := httptest.NewRecorder()
		h.ServeHTTP(r, req)
		return r
	}
	initRec := postMCP(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
		"params": map[string]any{
			"protocolVersion": "2025-03-26",
			"clientInfo":      map[string]any{"name": "w6-qa", "version": "1.0"},
		},
	}, "")
	if initRec.Code != http.StatusOK {
		t.Fatalf("MCP initialize = %d %s", initRec.Code, initRec.Body.String())
	}
	sessID := initRec.Header().Get("Mcp-Session-Id")
	if sessID == "" {
		t.Fatalf("expected Mcp-Session-Id header on 2025-03-26 initialize")
	}

	resRec := postMCP(map[string]any{"jsonrpc": "2.0", "id": 2, "method": "resources/list"}, sessID)
	if resRec.Code != http.StatusOK || !strings.Contains(resRec.Body.String(), "kspcam://status") || !strings.Contains(resRec.Body.String(), "kspcam://health/summary") {
		t.Fatalf("MCP resources/list = %d %s", resRec.Code, resRec.Body.String())
	}
	prRec := postMCP(map[string]any{"jsonrpc": "2.0", "id": 3, "method": "prompts/list"}, sessID)
	if prRec.Code != http.StatusOK || !strings.Contains(prRec.Body.String(), "diagnose_offline_camera") || !strings.Contains(prRec.Body.String(), "audit_recording_health") {
		t.Fatalf("MCP prompts/list = %d %s", prRec.Code, prRec.Body.String())
	}
	delReq := httptest.NewRequest(http.MethodDelete, "http://127.0.0.1:2028/mcp", nil)
	delReq.RemoteAddr = "127.0.0.1:42424"
	delReq.Header.Set("Mcp-Session-Id", sessID)
	delRec := httptest.NewRecorder()
	h.ServeHTTP(delRec, delReq)
	if delRec.Code != http.StatusOK && delRec.Code != http.StatusNoContent {
		t.Fatalf("DELETE /mcp = %d %s", delRec.Code, delRec.Body.String())
	}
}
