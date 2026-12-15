package bidahub

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func doMCPRawRequest(t *testing.T, h http.Handler, method, target string, body any, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var reader io.Reader
	if body != nil {
		switch v := body.(type) {
		case string:
			reader = strings.NewReader(v)
		case []byte:
			reader = bytes.NewReader(v)
		default:
			raw, err := json.Marshal(v)
			if err != nil {
				t.Fatalf("marshal body: %v", err)
			}
			reader = bytes.NewReader(raw)
		}
	}
	req := httptest.NewRequest(method, target, reader)
	req.RemoteAddr = "198.51.100.77:41234"
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func decodeRPCMap(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("unmarshal RPC response failed (%v): body=%s", err, rec.Body.String())
	}
	return out
}

func callMCPTool(t *testing.T, h http.Handler, endpoint, toolName string, args map[string]any, headers map[string]string) (*httptest.ResponseRecorder, map[string]any, bool) {
	t.Helper()
	payload := map[string]any{
		"jsonrpc": "2.0",
		"id":      42,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      toolName,
			"arguments": args,
		},
	}
	rec := doMCPRawRequest(t, h, http.MethodPost, endpoint, payload, headers)
	if rec.Code != http.StatusOK {
		return rec, nil, true
	}
	resp := decodeRPCMap(t, rec)
	res, _ := resp["result"].(map[string]any)
	isErr, _ := res["isError"].(bool)
	return rec, res, isErr
}

func TestWellKnownOAuthDiscoveryReturns404JSON(t *testing.T) {
	srv, _ := newTestHubServer(t)

	paths := []string{
		"/.well-known/oauth-protected-resource",
		"/.well-known/oauth-protected-resource/mcp/bmcp_test",
		"/.well-known/oauth-authorization-server",
		"/.well-known/oauth-authorization-server/mcp",
		"/.well-known/openid-configuration",
		"/.well-known/openid-configuration/subpath",
	}

	for _, p := range paths {
		recOpt := doMCPRawRequest(t, srv, http.MethodOptions, p, nil, nil)
		if recOpt.Code != http.StatusNoContent {
			t.Fatalf("OPTIONS %s expected 204, got %d", p, recOpt.Code)
		}
		if recOpt.Header().Get("Access-Control-Allow-Origin") != "*" {
			t.Fatalf("OPTIONS %s missing CORS header", p)
		}

		recHead := doMCPRawRequest(t, srv, http.MethodHead, p, nil, nil)
		if recHead.Code != http.StatusNotFound || recHead.Body.Len() != 0 {
			t.Fatalf("HEAD %s expected 404 empty body, got %d len=%d", p, recHead.Code, recHead.Body.Len())
		}
		if cc := recHead.Header().Get("Cache-Control"); cc != "no-store" {
			t.Fatalf("HEAD %s expected Cache-Control=no-store, got %q", p, cc)
		}

		recGet := doMCPRawRequest(t, srv, http.MethodGet, p, nil, nil)
		if recGet.Code != http.StatusNotFound {
			t.Fatalf("GET %s expected 404, got %d", p, recGet.Code)
		}
		if cc := recGet.Header().Get("Cache-Control"); cc != "no-store" {
			t.Fatalf("GET %s expected Cache-Control=no-store, got %q", p, cc)
		}
		if ct := recGet.Header().Get("Content-Type"); !strings.Contains(ct, "application/json") {
			t.Fatalf("GET %s expected JSON content-type, got %q", p, ct)
		}
		body := decodeRPCMap(t, recGet)
		if body["error"] != "not_found" {
			t.Fatalf("GET %s expected {\"error\":\"not_found\"}, got %s", p, recGet.Body.String())
		}
	}
}

func TestMCPKeysCRUD_SQLitePersistenceAndToggleRevoke(t *testing.T) {
	tmpDir := t.TempDir()
	sqlitePath := filepath.Join(tmpDir, "hub.sqlite")

	srv1, err := NewServer(Config{
		DataPath:     sqlitePath,
		AdminUser:    testAdminUser,
		AdminPass:    testAdminPass,
		ViewerUser:   testViewerUser,
		ViewerPass:   testViewerPass,
		APIKey:       testAPIKey,
		StaffSecret:  testStaffSecret,
		PollInterval: 0,
	})
	if err != nil {
		t.Fatalf("NewServer #1: %v", err)
	}

	// Verify migration 202612150001 applied
	var migName string
	if err := srv1.Store().SQLiteDB().QueryRow("SELECT name FROM schema_migrations WHERE version = 202612150001").Scan(&migName); err != nil {
		t.Fatalf("expected migration 202612150001 in schema_migrations: %v", err)
	}
	if migName != "add_bidahub_mcp_keys_table" {
		t.Fatalf("unexpected migration name %q", migName)
	}

	// Admin GET /fleet/api/mcp/keys (initial empty)
	recList0, bodyList0 := doHubRequest(t, srv1, http.MethodGet, "/fleet/api/mcp/keys", nil, nil)
	if recList0.Code != http.StatusOK || bodyList0["server_name"] != "inut-bida-hub-mcp" {
		t.Fatalf("GET /fleet/api/mcp/keys failed: %d %s", recList0.Code, recList0.Body.String())
	}
	secPol, _ := bodyList0["security_policy"].(map[string]any)
	if secPol["shell_execution"] != false || secPol["disk_format"] != false || secPol["secret_redaction"] != true || secPol["pii_redaction"] != true {
		t.Fatalf("unexpected security_policy: %#v", secPol)
	}
	if tc, _ := bodyList0["tools_compact"].([]any); len(tc) != 2 {
		t.Fatalf("expected 2 tools_compact, got %d", len(tc))
	}
	if tf, _ := bodyList0["tools_full"].([]any); len(tf) != 12 {
		t.Fatalf("expected 12 tools_full, got %d", len(tf))
	}

	// Invalid key creation rejected
	recBad, _ := doHubRequest(t, srv1, http.MethodPost, "/fleet/api/mcp/keys", map[string]any{"name": "   "}, nil)
	if recBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on empty name, got %d", recBad.Code)
	}
	recBadScope, _ := doHubRequest(t, srv1, http.MethodPost, "/api/mcp/keys", map[string]any{"name": "x", "scope": "root"}, nil)
	if recBadScope.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on invalid scope, got %d", recBadScope.Code)
	}

	// Create valid named key via POST /fleet/api/mcp/keys
	recCreate, bodyCreate := doHubRequest(t, srv1, http.MethodPost, "/fleet/api/mcp/keys", map[string]any{
		"name":         "gemini-ops@inut.vn",
		"scope":        "operator",
		"default_mode": "compact",
	}, nil)
	if recCreate.Code != http.StatusCreated {
		t.Fatalf("expected 201 Created, got %d body=%s", recCreate.Code, recCreate.Body.String())
	}
	rawToken, _ := bodyCreate["token"].(string)
	if !strings.HasPrefix(rawToken, "bmcp_") || len(rawToken) != 5+48 {
		t.Fatalf("unexpected token format: %q", rawToken)
	}
	keyObj, _ := bodyCreate["key"].(map[string]any)
	keyID, _ := keyObj["id"].(string)
	if !strings.HasPrefix(keyID, "mcpk_") || len(keyID) != 5+16 {
		t.Fatalf("unexpected key id: %q", keyID)
	}
	if _, hasHash := keyObj["token_hash"]; hasHash {
		t.Fatalf("token_hash MUST NOT be serialized in JSON!")
	}
	if hint, _ := keyObj["token_hint"].(string); !strings.HasPrefix(hint, "bmcp_") || !strings.Contains(hint, "...") {
		t.Fatalf("unexpected token_hint: %q", hint)
	}
	for _, field := range []string{"mcp_url", "mcp_compact_url", "mcp_full_url", "sse_url"} {
		if u, _ := bodyCreate[field].(string); !strings.Contains(u, rawToken) {
			t.Fatalf("expected %s to contain token, got %q", field, u)
		}
	}

	// Execute one MCP tool call so calls_count, last_used_at, last_used_ip are recorded in SQLite
	recCall, resCall, isErr := callMCPTool(t, srv1, "/mcp/"+rawToken, "bidahub_snapshot", map[string]any{"sections": []string{"kpi"}}, nil)
	if recCall.Code != http.StatusOK || isErr || resCall == nil {
		t.Fatalf("MCP tool call failed: %d body=%s", recCall.Code, recCall.Body.String())
	}

	// Ensure GET /api/mcp/keys never exposes token_hash or plaintext token
	recList1, bodyList1 := doHubRequest(t, srv1, http.MethodGet, "/api/mcp/keys", nil, nil)
	if recList1.Code != http.StatusOK {
		t.Fatalf("GET /api/mcp/keys failed: %d", recList1.Code)
	}
	if strings.Contains(recList1.Body.String(), rawToken) || strings.Contains(recList1.Body.String(), "token_hash") {
		t.Fatalf("GET /api/mcp/keys leaked token or token_hash: %s", recList1.Body.String())
	}
	keysList, _ := bodyList1["keys"].([]any)
	if len(keysList) != 1 {
		t.Fatalf("expected 1 key, got %d", len(keysList))
	}
	kMap := keysList[0].(map[string]any)
	if kMap["calls_count"] != float64(1) || kMap["last_used_ip"] == "" || kMap["last_used_at"] == nil {
		t.Fatalf("expected calls_count=1 and usage metadata, got %#v", kMap)
	}

	// Close & Reopen Store from SQLite -> TokenHash and usage columns MUST survive reopen!
	if err := srv1.Close(); err != nil {
		t.Fatalf("srv1.Close: %v", err)
	}

	srv2, err := NewServer(Config{
		DataPath:     sqlitePath,
		AdminUser:    testAdminUser,
		AdminPass:    testAdminPass,
		ViewerUser:   testViewerUser,
		ViewerPass:   testViewerPass,
		APIKey:       testAPIKey,
		StaffSecret:  testStaffSecret,
		PollInterval: 0,
	})
	if err != nil {
		t.Fatalf("NewServer #2: %v", err)
	}
	defer srv2.Close()

	// Authenticate after reopen via Header, X-MCP-Key, ?token=
	for _, tc := range []struct {
		url     string
		headers map[string]string
	}{
		{"/mcp/" + rawToken, nil},
		{"/mcp", map[string]string{"Authorization": "Bearer " + rawToken}},
		{"/mcp", map[string]string{"X-MCP-Key": rawToken}},
		{"/mcp?token=" + rawToken, nil},
	} {
		rec := doMCPRawRequest(t, srv2, http.MethodPost, tc.url, `{"jsonrpc":"2.0","id":1,"method":"ping"}`, tc.headers)
		if rec.Code != http.StatusOK {
			t.Fatalf("auth after reopen failed for %s (%v): %d %s", tc.url, tc.headers, rec.Code, rec.Body.String())
		}
	}

	// Verify calls_count/last_used_ip survived reopen
	_, bodyList2 := doHubRequest(t, srv2, http.MethodGet, "/fleet/api/mcp/keys", nil, nil)
	k2 := bodyList2["keys"].([]any)[0].(map[string]any)
	if k2["calls_count"] != float64(1) || k2["last_used_ip"] != "198.51.100.77" || k2["last_used_at"] == nil {
		t.Fatalf("usage metadata did not survive SQLite reopen: %#v", k2)
	}

	// Toggle enabled=false via PATCH /fleet/api/mcp/keys/{id}
	recDisable, _ := doHubRequest(t, srv2, http.MethodPatch, "/fleet/api/mcp/keys/"+keyID, map[string]any{
		"enabled": false,
	}, nil)
	if recDisable.Code != http.StatusOK {
		t.Fatalf("PATCH disable failed: %d %s", recDisable.Code, recDisable.Body.String())
	}
	recBlocked := doMCPRawRequest(t, srv2, http.MethodPost, "/mcp/"+rawToken, `{"jsonrpc":"2.0","id":2,"method":"ping"}`, nil)
	if recBlocked.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for disabled key, got %d", recBlocked.Code)
	}

	// Re-enable, rename, switch scope & mode via POST /api/mcp/keys/update
	recEnable, bodyEnable := doHubRequest(t, srv2, http.MethodPost, "/api/mcp/keys/update", map[string]any{
		"id":           keyID,
		"enabled":      true,
		"name":         "renamed-ro-key",
		"scope":        "read_only",
		"default_mode": "full",
	}, nil)
	if recEnable.Code != http.StatusOK {
		t.Fatalf("POST update failed: %d %s", recEnable.Code, recEnable.Body.String())
	}
	updKey := bodyEnable["key"].(map[string]any)
	if updKey["name"] != "renamed-ro-key" || updKey["scope"] != "read_only" || updKey["default_mode"] != "full" || updKey["enabled"] != true {
		t.Fatalf("unexpected updated key: %#v", updKey)
	}

	// Delete/revoke via DELETE /fleet/api/mcp/keys/{id} and verify POST /delete on second key
	recDel, _ := doHubRequest(t, srv2, http.MethodDelete, "/fleet/api/mcp/keys/"+keyID, nil, nil)
	if recDel.Code != http.StatusOK {
		t.Fatalf("DELETE failed: %d %s", recDel.Code, recDel.Body.String())
	}
	recAfterDel := doMCPRawRequest(t, srv2, http.MethodPost, "/mcp/"+rawToken, `{"jsonrpc":"2.0","id":3,"method":"ping"}`, nil)
	if recAfterDel.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 after delete, got %d", recAfterDel.Code)
	}

	// Create another key and delete via POST /fleet/api/mcp/keys/delete
	_, bodyC2 := doHubRequest(t, srv2, http.MethodPost, "/fleet/api/mcp/keys", map[string]any{"name": "temp-key"}, nil)
	id2 := bodyC2["key"].(map[string]any)["id"].(string)
	recDelPost, _ := doHubRequest(t, srv2, http.MethodPost, "/fleet/api/mcp/keys/delete", map[string]any{"id": id2}, nil)
	if recDelPost.Code != http.StatusOK {
		t.Fatalf("POST /delete failed: %d %s", recDelPost.Code, recDelPost.Body.String())
	}
}

func TestMCPDomainSeparationAndRoleChecks(t *testing.T) {
	srv, _ := newTestHubServer(t)

	_, rawToken, err := srv.Store().CreateMCPKey("ops-domain-test", "operator", "compact", "admin")
	if err != nil {
		t.Fatal(err)
	}

	// 1. MCP key MUST be rejected on all Hub REST / Proxy / Admin / Root routes
	for _, route := range []string{
		"/fleet/api/summary",
		"/fleet/api/boxes",
		"/fleet/proxy/inut_204_38/kspcam/",
		"/fleet/api/mcp/keys",
		"/api/mcp/keys",
	} {
		for _, hdr := range []map[string]string{
			{"Authorization": "Bearer " + rawToken, "Accept": "application/json"},
			{"X-Hub-Key": rawToken, "Accept": "application/json"},
			{"Cookie": SessionCookieName + "=" + rawToken, "Accept": "application/json"},
		} {
			rec := doMCPRawRequest(t, srv, http.MethodGet, route, nil, hdr)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("MCP key accepted on %s (%v): got %d body=%s", route, hdr, rec.Code, rec.Body.String())
			}
		}
	}
	// Browser GET on /fleet/proxy/* with MCP key must redirect to /login (never 200)
	recProxyBrowser := doMCPRawRequest(t, srv, http.MethodGet, "/fleet/proxy/inut_204_38/kspcam/", nil, map[string]string{"Authorization": "Bearer " + rawToken})
	if recProxyBrowser.Code != http.StatusSeeOther || recProxyBrowser.Header().Get("Location") != "/login" {
		t.Fatalf("expected 303 /login on /fleet/proxy with MCP key, got %d loc=%q", recProxyBrowser.Code, recProxyBrowser.Header().Get("Location"))
	}
	// Root "/" with MCP key must NOT serve dashboard (redirects to /login)
	recRoot := doMCPRawRequest(t, srv, http.MethodGet, "/", nil, map[string]string{"Authorization": "Bearer " + rawToken})
	if recRoot.Code != http.StatusSeeOther || recRoot.Header().Get("Location") != "/login" {
		t.Fatalf("expected 303 /login on / with MCP key, got %d loc=%q", recRoot.Code, recRoot.Header().Get("Location"))
	}

	// 2. INUT_BIDA_API_KEY and web session cookies MUST be rejected on /mcp* routes with 401 JSON (never 303 /login)
	adminCookie := loginAndGetSessionCookie(t, srv, testAdminUser, testAdminPass, "198.51.100.10:1111")
	for _, tc := range []struct {
		target  string
		headers map[string]string
	}{
		{"/mcp", nil},
		{"/mcp/" + testAPIKey, nil},
		{"/mcp-compact/" + testAPIKey, nil},
		{"/sse/" + testAPIKey, nil},
		{"/messages/" + testAPIKey, nil},
		{"/mcp", map[string]string{"Authorization": "Bearer " + testAPIKey}},
		{"/mcp", map[string]string{"X-MCP-Key": testAPIKey}},
		{"/mcp?token=" + testAPIKey, nil},
		{"/mcp", map[string]string{"Cookie": adminCookie.String()}},
	} {
		rec := doMCPRawRequest(t, srv, http.MethodPost, tc.target, `{"jsonrpc":"2.0","id":1,"method":"initialize"}`, tc.headers)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 JSON on %s (%v), got %d body=%s", tc.target, tc.headers, rec.Code, rec.Body.String())
		}
		if loc := rec.Header().Get("Location"); loc != "" {
			t.Fatalf("MCP route %s redirected to %q instead of 401 JSON", tc.target, loc)
		}
		body := decodeRPCMap(t, rec)
		if body["error"] != "unauthorized" {
			t.Fatalf("expected error=unauthorized on %s, got %#v", tc.target, body)
		}
	}

	// 3. Viewer role MUST get 403 Forbidden on /fleet/api/mcp/keys*
	viewerCookie := loginAndGetSessionCookie(t, srv, testViewerUser, testViewerPass, "198.51.100.11:2222")
	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/fleet/api/mcp/keys"},
		{http.MethodGet, "/api/mcp/keys"},
		{http.MethodPost, "/fleet/api/mcp/keys"},
	} {
		rec, _ := doHubRequest(t, srv, tc.method, tc.path, nil, map[string]string{"Cookie": viewerCookie.String()})
		if rec.Code != http.StatusForbidden {
			t.Fatalf("viewer %s %s expected 403, got %d", tc.method, tc.path, rec.Code)
		}
	}
}

func TestMCPModesAnnotationsNotificationsBatchAndLegacySSE(t *testing.T) {
	srv, _ := newTestHubServer(t)

	_, opTok, err := srv.Store().CreateMCPKey("op-compact", "operator", "compact", "admin")
	if err != nil {
		t.Fatal(err)
	}
	_, roTok, err := srv.Store().CreateMCPKey("ro-full", "read_only", "full", "admin")
	if err != nil {
		t.Fatal(err)
	}

	// 1. Compact vs Full tool counts (2 vs 1, 12 vs 11) + explicit false booleans in raw JSON
	cases := []struct {
		name      string
		endpoint  string
		wantCount int
		wantNames []string
	}{
		{"op compact default", "/mcp/" + opTok, 2, []string{"bidahub_snapshot", "bidahub_operate"}},
		{"op full override", "/mcp/" + opTok + "?mode=full", 12, nil},
		{"ro compact override", "/mcp-compact/" + roTok, 1, []string{"bidahub_snapshot"}},
		{"ro full default", "/mcp/" + roTok, 11, nil},
	}

	for _, tc := range cases {
		rec := doMCPRawRequest(t, srv, http.MethodPost, tc.endpoint, `{"jsonrpc":"2.0","id":10,"method":"tools/list"}`, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s failed: %d %s", tc.name, rec.Code, rec.Body.String())
		}
		rawStr := rec.Body.String()
		// Explicit false booleans must NEVER be omitted from raw JSON
		if !strings.Contains(rawStr, `"destructiveHint":false`) || !strings.Contains(rawStr, `"openWorldHint":false`) {
			t.Fatalf("%s missing explicit false booleans in raw tools/list JSON: %s", tc.name, rawStr)
		}
		resp := decodeRPCMap(t, rec)
		toolsList := resp["result"].(map[string]any)["tools"].([]any)
		if len(toolsList) != tc.wantCount {
			t.Fatalf("%s: expected %d tools, got %d", tc.name, tc.wantCount, len(toolsList))
		}
		for i, wantName := range tc.wantNames {
			gotName := toolsList[i].(map[string]any)["name"]
			if gotName != wantName {
				t.Fatalf("%s: tool[%d] expected %q, got %v", tc.name, i, wantName, gotName)
			}
		}
		if strings.HasPrefix(tc.name, "ro ") {
			for _, item := range toolsList {
				if item.(map[string]any)["name"] == "bidahub_operate" {
					t.Fatalf("%s exposed bidahub_operate to read_only key!", tc.name)
				}
			}
		}
	}

	// Read-only key calling bidahub_operate directly is blocked
	_, errRes, isErr := callMCPTool(t, srv, "/mcp/"+roTok, "bidahub_operate", map[string]any{"action": "poll_fleet"}, nil)
	if !isErr || !strings.Contains(errRes["content"].([]any)[0].(map[string]any)["text"].(string), "read_only") {
		t.Fatalf("expected read_only block on bidahub_operate, got %#v", errRes)
	}

	// 2. Streamable HTTP initialize, 202 empty body on notifications, GET 405 vs SSE, DELETE 204, Batch RPC
	recInit := doMCPRawRequest(t, srv, http.MethodPost, "/mcp/"+opTok,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`, nil)
	if recInit.Code != http.StatusOK {
		t.Fatalf("initialize failed: %d", recInit.Code)
	}
	sid := recInit.Header().Get("Mcp-Session-Id")
	if sid == "" {
		t.Fatalf("missing Mcp-Session-Id header")
	}
	if recInit.Header().Get("X-Accel-Buffering") != "no" {
		t.Fatalf("expected X-Accel-Buffering: no")
	}
	initRes := decodeRPCMap(t, recInit)["result"].(map[string]any)
	srvInfo := initRes["serverInfo"].(map[string]any)
	if srvInfo["name"] != "inut-bida-hub" || srvInfo["version"] != "1.1.0" || initRes["protocolVersion"] != "2025-06-18" {
		t.Fatalf("unexpected initialize serverInfo: %#v", initRes)
	}

	// notifications/initialized -> 202 empty body
	recNotif := doMCPRawRequest(t, srv, http.MethodPost, "/mcp/"+opTok, `{"jsonrpc":"2.0","method":"notifications/initialized"}`, map[string]string{
		"Mcp-Session-Id": sid,
	})
	if recNotif.Code != http.StatusAccepted || recNotif.Body.Len() != 0 {
		t.Fatalf("notification expected 202 empty body, got %d len=%d", recNotif.Code, recNotif.Body.Len())
	}

	// Batch RPC (mix of ping + notification + tools/list)
	recBatch := doMCPRawRequest(t, srv, http.MethodPost, "/mcp/"+opTok,
		`[{"jsonrpc":"2.0","id":1,"method":"ping"},{"jsonrpc":"2.0","method":"notifications/cancelled"},{"jsonrpc":"2.0","id":2,"method":"tools/list"}]`, nil)
	if recBatch.Code != http.StatusOK {
		t.Fatalf("batch RPC failed: %d %s", recBatch.Code, recBatch.Body.String())
	}
	var batchResp []map[string]any
	if err := json.Unmarshal(recBatch.Body.Bytes(), &batchResp); err != nil || len(batchResp) != 2 {
		t.Fatalf("expected 2 responses from batch, got err=%v body=%s", err, recBatch.Body.String())
	}

	// Batch of only notifications -> 202 empty body
	recBatchNotif := doMCPRawRequest(t, srv, http.MethodPost, "/mcp/"+opTok,
		`[{"jsonrpc":"2.0","method":"notifications/initialized"},{"jsonrpc":"2.0","id":null,"method":"ping"}]`, nil)
	if recBatchNotif.Code != http.StatusAccepted || recBatchNotif.Body.Len() != 0 {
		t.Fatalf("batch notification expected 202 empty body, got %d len=%d", recBatchNotif.Code, recBatchNotif.Body.Len())
	}

	// GET without Accept: text/event-stream -> 405 with Allow header
	recGetBad := doMCPRawRequest(t, srv, http.MethodGet, "/mcp/"+opTok, nil, map[string]string{"Accept": "application/json"})
	if recGetBad.Code != http.StatusMethodNotAllowed || recGetBad.Header().Get("Allow") == "" {
		t.Fatalf("GET without SSE accept expected 405+Allow, got %d Allow=%q", recGetBad.Code, recGetBad.Header().Get("Allow"))
	}

	// DELETE cleans session -> 204
	recDel := doMCPRawRequest(t, srv, http.MethodDelete, "/mcp/"+opTok, nil, map[string]string{"Mcp-Session-Id": sid})
	if recDel.Code != http.StatusNoContent {
		t.Fatalf("DELETE expected 204, got %d", recDel.Code)
	}

	// 3. structuredContent + 50-entry activity ring buffer
	_, callRes, isErr := callMCPTool(t, srv, "/mcp/"+opTok, "bidahub_snapshot", map[string]any{"sections": []string{"kpi"}}, nil)
	if isErr {
		t.Fatalf("snapshot failed: %#v", callRes)
	}
	if _, hasStructured := callRes["structuredContent"].(map[string]any); !hasStructured {
		t.Fatalf("expected structuredContent map in tools/call result: %#v", callRes)
	}
	for i := 0; i < 55; i++ {
		_, _, _ = callMCPTool(t, srv, "/mcp/"+opTok, "bidahub_snapshot", map[string]any{"sections": []string{"kpi"}}, nil)
	}
	if act := srv.mcp.RecentActivity(); len(act) != 50 {
		t.Fatalf("expected 50-entry activity ring buffer, got %d", len(act))
	}

	// 4. Legacy SSE (/sse/<token> + X-Forwarded-Prefix sanitization + /messages/<token>?sessionId=)
	ts := httptest.NewServer(srv)
	defer ts.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sseReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/sse/"+opTok, nil)
	sseReq.Header.Set("X-Forwarded-Prefix", " /bida-hub/ ")
	sseResp, err := http.DefaultClient.Do(sseReq)
	if err != nil {
		t.Fatalf("GET /sse failed: %v", err)
	}
	defer sseResp.Body.Close()
	if sseResp.StatusCode != http.StatusOK || sseResp.Header.Get("X-Accel-Buffering") != "no" {
		t.Fatalf("unexpected SSE headers/status: %d %v", sseResp.StatusCode, sseResp.Header)
	}

	reader := bufio.NewReader(sseResp.Body)
	var endpointLine string
	for i := 0; i < 6; i++ {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("read SSE endpoint failed: %v", err)
		}
		if strings.HasPrefix(line, "data: ") {
			endpointLine = strings.TrimSpace(strings.TrimPrefix(line, "data: "))
			break
		}
	}
	if !strings.HasPrefix(endpointLine, "/bida-hub/messages/"+opTok+"?sessionId=") {
		t.Fatalf("unexpected legacy SSE endpoint advertisement: %q", endpointLine)
	}

	// Verify adversarial X-Forwarded-Prefix values are sanitized
	if got := sanitizeForwardedPrefix("//evil.com"); got != "" {
		t.Fatalf("expected //evil.com sanitized to empty, got %q", got)
	}
	if got := sanitizeForwardedPrefix("/a/../b"); got != "" {
		t.Fatalf("expected traversal sanitized to empty, got %q", got)
	}

	// Strip simulated reverse-proxy prefix when posting back to backend
	postPath := strings.TrimPrefix(endpointLine, "/bida-hub")
	msgResp, err := http.Post(ts.URL+postPath, "application/json", strings.NewReader(`{"jsonrpc":"2.0","id":99,"method":"tools/list"}`))
	if err != nil {
		t.Fatalf("POST legacy /messages failed: %v", err)
	}
	_ = msgResp.Body.Close()
	if msgResp.StatusCode != http.StatusAccepted {
		t.Fatalf("expected 202 from /messages, got %d", msgResp.StatusCode)
	}

	var msgData string
	for i := 0; i < 10; i++ {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("read SSE message failed: %v", err)
		}
		if strings.HasPrefix(line, "data: ") {
			msgData = strings.TrimSpace(strings.TrimPrefix(line, "data: "))
			break
		}
	}
	if !strings.Contains(msgData, "bidahub_snapshot") || !strings.Contains(msgData, `"id":99`) {
		t.Fatalf("unexpected legacy SSE message payload: %q", msgData)
	}
}

func TestMCPSecretPIIRedactionShorthandARAndZeroShellGuards(t *testing.T) {
	// 1. Mock AR server returning PII to test 0-PII scrubbing & fallback from 127.0.0.1:2095 -> ARBaseURL
	mockAR := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/marketing/overview":
			writeJSON(w, http.StatusOK, map[string]any{
				"ok":    true,
				"sport": r.URL.Query().Get("sport"),
				"phone": "0912345678",
				"note":  "Khách 0987654321 email test@example.com",
			})
		case "/api/v1/admin/proshop-analytics":
			if r.Header.Get("X-Admin-Token") != "ar-secret-2026" {
				writeJSON(w, http.StatusUnauthorized, map[string]any{"ok": false})
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"ok": true,
				"recent_orders": []any{
					map[string]any{
						"order_code":    "ORD-1",
						"customer_name": "Nguyen Van Secret",
						"phone":         "0909111222",
						"cod_total_vnd": 450000,
					},
				},
				"recent_ai_questions": []any{
					map[string]any{
						"question": "Goi so 0911222333 hoac mail a@b.vn",
					},
				},
			})
		default:
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "not_found"})
		}
	}))
	defer mockAR.Close()

	// 2. Mock Edge Box :2028 HTTP server to test strict GET-only allowlist & response secret redaction
	var edgeHits []string
	mockEdge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		edgeHits = append(edgeHits, r.Method+" "+r.URL.Path)
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":            true,
			"path":          r.URL.Path,
			"shinobi_token": "EDGE_SECRET_TOKEN_XYZ",
			"camera_pass":   "EDGE_CAM_PASS_123",
			"rtsp_url":      "rtsp://admin:EDGE_RTSP_PASS@192.168.1.101:554/stream",
			"cameras_count": 6,
		})
	}))
	defer mockEdge.Close()

	srv, _ := newTestHubServer(t, func(cfg *Config) {
		cfg.ARBaseURL = mockAR.URL
		cfg.ARAdminToken = "ar-secret-2026"
	})
	// Force arLocalBaseURL to an unreachable loopback port so AR fallback to s.cfg.ARBaseURL is deterministically exercised
	srv.mcp.registry.arLocalBaseURL = "http://127.0.0.1:1"

	// Pick a seeded box (inut_204_38 or first available) and inject secrets into it + its club
	boxes := srv.Store().Boxes()
	if len(boxes) == 0 {
		t.Fatal("expected seeded boxes")
	}
	targetBox := boxes[0]
	for _, b := range boxes {
		if b.ID == "inut_204_38" {
			targetBox = b
			break
		}
	}
	targetClub, _ := srv.Store().GetClub(targetBox.ClubID)
	if targetClub == nil {
		t.Fatal("expected targetClub")
	}

	const (
		secretShinobiAPI  = "SHINOBI_API_SECRET_999"
		secretFRPCToken   = "FRPC_TOKEN_SECRET_888"
		secretMetaToken   = "META_TOKEN_SECRET_777"
		secretAuthToken   = "AUTH_TOKEN_SECRET_666"
		secretPassword    = "ADMIN_PASS_SECRET_555"
		secretPass        = "SHORT_PASS_SECRET_444"
		secretUserPass    = "USER_PASS_SECRET_333"
		secretPrivToken   = "PRIV_TOKEN_SECRET_222"
		secretKeyVal      = "SECRET_KEY_VAL_111"
		secretSKVal       = "SK_VAL_000"
		secretRedBidaPass = "REDBIDA_PASS_SECRET_ABC"
	)

	_ = srv.Store().UpdateBox(targetBox.ID, func(b *Box) error {
		b.ShinobiAPIKey = secretShinobiAPI
		b.FRPCConfig = strings.Join([]string{
			"[common]",
			"server_addr = video.io.vn",
			"token = " + secretFRPCToken,
			"meta_token = " + secretMetaToken,
			"auth.token = " + secretAuthToken,
			"password = " + secretPassword,
			"pass = " + secretPass,
			"user_pass = " + secretUserPass,
			"privilege_token = " + secretPrivToken,
			"secret_key = " + secretKeyVal,
			"sk = " + secretSKVal,
			"[store-test]",
			"type = http",
			"subdomain = store-test",
		}, "\n")
		if b.RedBidaKeys == nil {
			b.RedBidaKeys = make(map[string]string)
		}
		b.RedBidaKeys["frpc_config"] = b.FRPCConfig
		b.RedBidaKeys["password"] = secretRedBidaPass
		b.RedBidaKeys["token"] = secretFRPCToken
		b.RedBidaKeys["sk"] = secretSKVal
		b.HardeningScore = 3
		b.ZRAMMemLimit = 1024
		b.SysrqEnabled = 1
		return nil
	})

	srv.RegisterTunnelTarget(targetBox.ID, "kspcam", mockEdge.URL)

	_, opTok, err := srv.Store().CreateMCPKey("ops-full", "operator", "full", "admin")
	if err != nil {
		t.Fatal(err)
	}

	// 1. Secret Redaction across snapshot, box_inspect, redbida_audit, handover_pack
	allSecrets := []string{
		targetClub.DLHMACKey,
		secretShinobiAPI,
		secretFRPCToken,
		secretMetaToken,
		secretAuthToken,
		secretPassword,
		secretPass,
		secretUserPass,
		secretPrivToken,
		secretKeyVal,
		secretSKVal,
		secretRedBidaPass,
	}

	recSnap, snapRes, isErr := callMCPTool(t, srv, "/mcp/"+opTok, "bidahub_snapshot", map[string]any{
		"sections": []string{"kpi", "clubs", "boxes", "box_detail", "cameras", "audit", "ar_bxh"},
		"box_id":   targetBox.ID,
		"branding": "all",
	}, nil)
	if isErr {
		t.Fatalf("snapshot failed: %#v", snapRes)
	}
	snapJSON := recSnap.Body.String()
	for _, sec := range allSecrets {
		if sec != "" && strings.Contains(snapJSON, sec) {
			t.Fatalf("SECRET LEAKED in bidahub_snapshot: %q", sec)
		}
	}
	if strings.Contains(snapJSON, "dl_hmac_key") || strings.Contains(snapJSON, "shinobi_api_key") {
		t.Fatalf("secret JSON key names leaked in bidahub_snapshot")
	}
	// Verify AR PII scrubbed
	for _, pii := range []string{"0912345678", "0987654321", "test@example.com", "0909111222", "Nguyen Van Secret", "0911222333", "a@b.vn"} {
		if strings.Contains(snapJSON, pii) {
			t.Fatalf("PII LEAKED in AR BXH section: %q", pii)
		}
	}

	// Shorthand box resolution ("204.38" and "77.88.204.38" when inut_204_38 is present, or derived from targetBox.ID)
	parts := strings.Split(strings.TrimPrefix(targetBox.ID, "inut_"), "_")
	if len(parts) == 2 {
		dotShorthand := parts[0] + "." + parts[1]
		vpnShorthand := "77.88." + parts[0] + "." + parts[1]
		for _, shortID := range []string{dotShorthand, vpnShorthand} {
			_, inspRes, errInsp := callMCPTool(t, srv, "/mcp/"+opTok, "bidahub_box_inspect", map[string]any{"box_id": shortID}, nil)
			if errInsp {
				t.Fatalf("shorthand %q failed: %#v", shortID, inspRes)
			}
			sc := inspRes["structuredContent"].(map[string]any)
			if sc["box"].(map[string]any)["id"] != targetBox.ID {
				t.Fatalf("shorthand %q resolved to %v instead of %s", shortID, sc["box"].(map[string]any)["id"], targetBox.ID)
			}
		}
	}

	// Handover pack: omits heavy QR SVGs by default, includes when include_qr_svg=true, never exposes dl_hmac_key
	recHoDefault, hoDefault, errHo := callMCPTool(t, srv, "/mcp/"+opTok, "bidahub_handover_pack", map[string]any{"box_id": targetBox.ID}, nil)
	if errHo {
		t.Fatalf("handover failed: %#v", hoDefault)
	}
	if strings.Contains(recHoDefault.Body.String(), "qr_store_svg") || strings.Contains(recHoDefault.Body.String(), targetClub.DLHMACKey) {
		t.Fatalf("handover default leaked QR SVG or dl_hmac_key")
	}
	recHoQR, _, errHoQR := callMCPTool(t, srv, "/mcp/"+opTok, "bidahub_handover_pack", map[string]any{"box_id": targetBox.ID, "include_qr_svg": true}, nil)
	if errHoQR || !strings.Contains(recHoQR.Body.String(), "qr_store_svg") {
		t.Fatalf("handover with include_qr_svg=true missing qr_store_svg")
	}

	// 2. AR graceful degradation when completely unreachable
	srvNoAR, _ := newTestHubServer(t, func(cfg *Config) {
		cfg.ARBaseURL = "http://127.0.0.1:1"
		cfg.ARAdminToken = ""
		cfg.ARAdminTokenFile = filepath.Join(t.TempDir(), "missing.token")
	})
	srvNoAR.mcp.registry.arLocalBaseURL = "http://127.0.0.1:1"
	_, noARTok, _ := srvNoAR.Store().CreateMCPKey("no-ar", "read_only", "full", "admin")
	_, arRes, arErr := callMCPTool(t, srvNoAR, "/mcp/"+noARTok, "bidahub_ar_bxh_proshop", map[string]any{"range": "30d"}, nil)
	if arErr {
		t.Fatalf("expected graceful AR degradation, got error: %#v", arRes)
	}
	if arRes["structuredContent"].(map[string]any)["reachable"] != false {
		t.Fatalf("expected reachable=false when AR down: %#v", arRes)
	}

	// 3. Zero-Shell / Disk-Format / FRPC Secret Mutation / Edge Allowlist Guards
	for _, badArgs := range []map[string]any{
		{"action": "remediate_hardening", "box_id": targetBox.ID, "note": "mkfs.f2fs /dev/mmcblk0p1"},
		{"action": "remediate_hardening", "box_id": targetBox.ID, "command": "fdisk /dev/mmcblk0"},
		{"action": "remediate_hardening", "box_id": targetBox.ID, "raw_command": "dd if=/dev/zero of=/dev/mmcblk0"},
		{"action": "remediate_hardening", "box_id": targetBox.ID, "format": true},
		{"action": "update_redbida_config", "box_id": targetBox.ID, "frpc_config": "[common]\ntoken=evil"},
		{"action": "update_redbida_config", "box_id": targetBox.ID, "keys": map[string]any{"frpc_config": "x"}},
		{"action": "update_redbida_config", "box_id": targetBox.ID, "keys": map[string]any{"token": "evil"}},
		{"action": "update_redbida_config", "box_id": targetBox.ID, "keys": map[string]any{"password": "evil"}},
		{"action": "probe_edge_box_readonly", "box_id": targetBox.ID, "path": "/api/storage/format"},
		{"action": "probe_edge_box_readonly", "box_id": targetBox.ID, "path": "/api/reboot"},
		{"action": "probe_edge_box_readonly", "box_id": targetBox.ID, "path": "/api/apply"},
		{"action": "probe_edge_box_readonly", "box_id": targetBox.ID, "path": "/../etc/passwd"},
		{"action": "probe_edge_box_readonly", "box_id": targetBox.ID, "path": "/api/cameras?format=1"},
	} {
		_, _, isErr := callMCPTool(t, srv, "/mcp/"+opTok, "bidahub_operate", badArgs, nil)
		if !isErr {
			t.Fatalf("expected adversarial bidahub_operate rejection for %#v", badArgs)
		}
	}

	// Also reject disallowed path on standalone bidahub_edge_readonly_probe
	_, _, isProbeErr := callMCPTool(t, srv, "/mcp/"+opTok, "bidahub_edge_readonly_probe", map[string]any{
		"box_id": targetBox.ID,
		"path":   "/api/reboot",
	}, nil)
	if !isProbeErr {
		t.Fatalf("expected bidahub_edge_readonly_probe to reject /api/reboot")
	}
	if len(edgeHits) != 0 {
		t.Fatalf("disallowed probe paths hit mock edge server: %v", edgeHits)
	}

	// Allowed edge readonly probe succeeds via GET and redacts secrets in response
	recProbeOK, probeOK, isProbeOKErr := callMCPTool(t, srv, "/mcp/"+opTok, "bidahub_edge_readonly_probe", map[string]any{
		"box_id": targetBox.ID,
		"path":   "/api/cameras",
	}, nil)
	if isProbeOKErr {
		t.Fatalf("allowed edge probe failed: %#v", probeOK)
	}
	probeJSON := recProbeOK.Body.String()
	for _, edgeSec := range []string{"EDGE_SECRET_TOKEN_XYZ", "EDGE_CAM_PASS_123", "EDGE_RTSP_PASS"} {
		if strings.Contains(probeJSON, edgeSec) {
			t.Fatalf("edge probe leaked secret %q: %s", edgeSec, probeJSON)
		}
	}
	if len(edgeHits) != 1 || edgeHits[0] != "GET /api/cameras" {
		t.Fatalf("unexpected edge hits: %v", edgeHits)
	}

	// 4. Safe Operations: remediate_hardening, update_redbida_config (branding preservation), standardize_cameras_h265, sign_clip_token, approve_enrollment
	_, remRes, remErr := callMCPTool(t, srv, "/mcp/"+opTok, "bidahub_operate", map[string]any{
		"action": "remediate_hardening",
		"box_id": targetBox.ID,
	}, nil)
	if remErr || remRes["structuredContent"].(map[string]any)["score"] != float64(8) {
		t.Fatalf("remediate_hardening failed: %#v", remRes)
	}

	// Branding preservation check on a Pickleball box
	var pickleBox *Box
	for _, b := range srv.Store().Boxes() {
		if b.Branding == "pickleball" {
			pickleBox = b
			break
		}
	}
	if pickleBox != nil {
		origTitle := pickleBox.RedBidaKeys["ui_title"]
		_, rbRes, rbErr := callMCPTool(t, srv, "/mcp/"+opTok, "bidahub_operate", map[string]any{
			"action":   "update_redbida_config",
			"box_id":   pickleBox.ID,
			"branding": "billiards",
			"keys": map[string]any{
				"ui_title":         "Hijacked Bida Name",
				"company_name":     "Billiard Live",
				"cut_duration_sec": "300",
			},
		}, nil)
		if rbErr {
			t.Fatalf("update_redbida_config failed: %#v", rbRes)
		}
		afterBox, _ := srv.Store().GetBox(pickleBox.ID)
		if afterBox.Branding != "pickleball" || afterBox.RedBidaKeys["ui_title"] != origTitle {
			t.Fatalf("branding preservation violated! got branding=%q title=%q", afterBox.Branding, afterBox.RedBidaKeys["ui_title"])
		}
	}

	// standardize_cameras_h265
	_, h265Res, h265Err := callMCPTool(t, srv, "/mcp/"+opTok, "bidahub_operate", map[string]any{
		"action": "standardize_cameras_h265",
		"box_id": targetBox.ID,
	}, nil)
	if h265Err || h265Res["structuredContent"].(map[string]any)["ok"] != true {
		t.Fatalf("standardize_cameras_h265 failed: %#v", h265Res)
	}

	// sign_clip_token
	_, signRes, signErr := callMCPTool(t, srv, "/mcp/"+opTok, "bidahub_operate", map[string]any{
		"action":    "sign_clip_token",
		"box_id":    targetBox.ID,
		"camera_id": "camera01",
	}, nil)
	if signErr {
		t.Fatalf("sign_clip_token failed: %#v", signRes)
	}
	clipTok := signRes["structuredContent"].(map[string]any)["clip_token"].(string)
	if _, err := srv.VerifyClipToken(clipTok); err != nil {
		t.Fatalf("VerifyClipToken failed for MCP-signed token: %v", err)
	}

	// approve_enrollment
	srv.Store().RecordEnrollment("inut_209_99", "wrong-secret", "77.88.209.99", "H616")
	_, enrRes, enrErr := callMCPTool(t, srv, "/mcp/"+opTok, "bidahub_operate", map[string]any{
		"action":        "approve_enrollment",
		"enrollment_id": "inut_209_99",
		"club_id":       targetClub.ID,
	}, nil)
	if enrErr || !srv.Store().HasBox("inut_209_99") {
		t.Fatalf("approve_enrollment failed: %#v", enrRes)
	}
}
