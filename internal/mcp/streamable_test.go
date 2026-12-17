package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/eventstore"
)

func newW1MCPTestServer(t *testing.T) (*Server, *eventstore.Store, *config.Inventory) {
	t.Helper()
	dir := t.TempDir()
	cfg := config.Default()
	testAPIKey := strings.Join([]string{"w1", "mcp", "key"}, "_")
	testCamSecret := strings.Join([]string{"cam", "fixture", "redacted"}, "-")
	testBotSecret := strings.Join([]string{"bot", "fixture", "redacted"}, "-")

	cfg.MCP.Enabled = true
	cfg.MCP.APIKey = testAPIKey
	cfg.MCP.AllowUnauthenticatedLoopback = false
	cfg.MCP.AllowedOrigins = []string{"https://console.inut.local:8443"}
	cfg.TelegramBot.Enabled = true
	cfg.TelegramBot.Polling = true
	cfg.TelegramBot.AllowedChatIDs = []string{"123456"}
	cfg.TelegramBot.QuietHoursStart = "22:00"
	cfg.TelegramBot.QuietHoursEnd = "06:00"
	cfg.Events.TelegramBotToken = testBotSecret
	cfg.HAExport.Enabled = true
	cfg.HAExport.DiscoveryPrefix = "homeassistant"
	cfg.HAExport.BaseTopic = "kspcam"

	inv, err := config.LoadInventory(filepath.Join(dir, "cameras.yaml"))
	if err != nil {
		t.Fatalf("load inventory: %v", err)
	}
	if err := inv.Upsert(config.Device{
		ID:       "cam-cong-1",
		Name:     "Cổng Trước Đêm",
		Vendor:   config.VendorDahua,
		Host:     "192.168.1.50",
		Port:     37777,
		Username: "admin",
		Password: testCamSecret,
	}); err != nil {
		t.Fatalf("upsert camera: %v", err)
	}

	st, err := eventstore.Open(filepath.Join(dir, "kspcam.sqlite"), eventstore.Options{})
	if err != nil {
		t.Fatalf("open eventstore: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	srv := NewServer(&cfg, inv, nil)
	srv.SetEventStore(st)
	srv.RegisterW1Tools()
	return srv, st, inv
}

func TestStreamableHTTP_ProtocolNegotiationAndSessionLifecycle(t *testing.T) {
	srv, _, _ := newW1MCPTestServer(t)
	h := srv.HTTPHandler()

	// 1. Initialize with 2025-03-26 -> negotiates 2025-03-26 and mints Mcp-Session-Id.
	initBody := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","clientInfo":{"name":"agent","version":"2.0"}}}`
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(initBody))
	req.RemoteAddr = "10.0.0.10:50000"
	req.Header.Set("X-MCP-Key", srv.cfg.MCP.APIKey)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("initialize 2025-03-26 status=%d body=%s", rec.Code, rec.Body.String())
	}
	sessID := rec.Header().Get(HeaderSessionID)
	if sessID == "" {
		t.Fatalf("expected %s response header on initialize", HeaderSessionID)
	}
	if got := rec.Header().Get(HeaderProtocolVersion); got != ProtocolVersion20250326 {
		t.Fatalf("expected %s=%s, got %q", HeaderProtocolVersion, ProtocolVersion20250326, got)
	}

	var initResp struct {
		Result InitializeResult `json:"result"`
		Error  *JSONRPCError    `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &initResp); err != nil {
		t.Fatalf("unmarshal initialize: %v", err)
	}
	if initResp.Error != nil {
		t.Fatalf("unexpected error: %v", initResp.Error)
	}
	if initResp.Result.ProtocolVersion != ProtocolVersion20250326 {
		t.Fatalf("expected negotiated protocolVersion %s, got %q", ProtocolVersion20250326, initResp.Result.ProtocolVersion)
	}
	if initResp.Result.Capabilities.Resources == nil || initResp.Result.Capabilities.Prompts == nil || initResp.Result.Capabilities.Tools == nil {
		t.Fatalf("expected tools, resources, and prompts capabilities, got %+v", initResp.Result.Capabilities)
	}

	// 2. Initialize with legacy 2024-11-05 -> negotiates 2024-11-05.
	initLegacy := `{"jsonrpc":"2.0","id":2,"method":"initialize","params":{"protocolVersion":"2024-11-05"}}`
	req2 := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(initLegacy))
	req2.RemoteAddr = "10.0.0.10:50001"
	req2.Header.Set("X-MCP-Key", srv.cfg.MCP.APIKey)
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("initialize 2024-11-05 status=%d", rec2.Code)
	}
	if got := rec2.Header().Get(HeaderProtocolVersion); got != ProtocolVersion20241105 {
		t.Fatalf("expected 2024-11-05 header, got %q", got)
	}
	var legacyResp struct {
		Result InitializeResult `json:"result"`
	}
	_ = json.Unmarshal(rec2.Body.Bytes(), &legacyResp)
	if legacyResp.Result.ProtocolVersion != ProtocolVersion20241105 {
		t.Fatalf("expected 2024-11-05 in result, got %q", legacyResp.Result.ProtocolVersion)
	}

	// 3. Notifications return 202 Accepted with completely empty body (never error JSON!).
	for _, method := range []string{"notifications/initialized", "notifications/cancelled", "notifications/progress", "notifications/roots/list_changed"} {
		nBody := `{"jsonrpc":"2.0","method":"` + method + `","params":{"reason":"test"}}`
		nReq := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(nBody))
		nReq.RemoteAddr = "10.0.0.10:50002"
		nReq.Header.Set("X-MCP-Key", srv.cfg.MCP.APIKey)
		nReq.Header.Set(HeaderSessionID, sessID)
		nRec := httptest.NewRecorder()
		h.ServeHTTP(nRec, nReq)
		if nRec.Code != http.StatusAccepted {
			t.Fatalf("%s: expected 202 Accepted, got %d body=%q", method, nRec.Code, nRec.Body.String())
		}
		if nRec.Body.Len() != 0 {
			t.Fatalf("%s: expected empty body on 202 Accepted, got %q", method, nRec.Body.String())
		}
	}

	// 4. Subsequent POST with valid Mcp-Session-Id succeeds and echoes header.
	pingReq := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":3,"method":"ping"}`))
	pingReq.RemoteAddr = "10.0.0.10:50003"
	pingReq.Header.Set("X-MCP-Key", srv.cfg.MCP.APIKey)
	pingReq.Header.Set(HeaderSessionID, sessID)
	pingRec := httptest.NewRecorder()
	h.ServeHTTP(pingRec, pingReq)
	if pingRec.Code != http.StatusOK || pingRec.Header().Get(HeaderSessionID) != sessID {
		t.Fatalf("ping with session failed: code=%d hdr=%q", pingRec.Code, pingRec.Header().Get(HeaderSessionID))
	}

	// 5. DELETE /mcp tears down session cleanly -> 200 OK.
	delReq := httptest.NewRequest(http.MethodDelete, "/mcp", nil)
	delReq.RemoteAddr = "10.0.0.10:50004"
	delReq.Header.Set("X-MCP-Key", srv.cfg.MCP.APIKey)
	delReq.Header.Set(HeaderSessionID, sessID)
	delRec := httptest.NewRecorder()
	h.ServeHTTP(delRec, delReq)
	if delRec.Code != http.StatusOK {
		t.Fatalf("DELETE /mcp status=%d body=%s", delRec.Code, delRec.Body.String())
	}

	// 6. Reusing deleted session returns 404 Not Found; repeating DELETE returns 404.
	postDead := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":4,"method":"ping"}`))
	postDead.RemoteAddr = "10.0.0.10:50005"
	postDead.Header.Set("X-MCP-Key", srv.cfg.MCP.APIKey)
	postDead.Header.Set(HeaderSessionID, sessID)
	postDeadRec := httptest.NewRecorder()
	h.ServeHTTP(postDeadRec, postDead)
	if postDeadRec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 after session DELETE, got %d", postDeadRec.Code)
	}

	delAgain := httptest.NewRequest(http.MethodDelete, "/mcp", nil)
	delAgain.RemoteAddr = "10.0.0.10:50006"
	delAgain.Header.Set("X-MCP-Key", srv.cfg.MCP.APIKey)
	delAgain.Header.Set(HeaderSessionID, sessID)
	delAgainRec := httptest.NewRecorder()
	h.ServeHTTP(delAgainRec, delAgain)
	if delAgainRec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 on second DELETE, got %d", delAgainRec.Code)
	}
}

func TestStreamableHTTP_Hardening_Enabled_BodyLimit_CORS(t *testing.T) {
	// 1. Disabled MCP server returns 404 regardless of valid auth.
	cfgDisabled := config.Default()
	cfgDisabled.MCP.Enabled = false
	cfgDisabled.MCP.APIKey = "k"
	srvDisabled := NewServer(&cfgDisabled, nil, nil)
	hDisabled := srvDisabled.HTTPHandler()

	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	req.Header.Set("X-MCP-Key", "k")
	rec := httptest.NewRecorder()
	hDisabled.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 when MCP.Enabled=false, got %d", rec.Code)
	}

	// 2. Tight CORS: allowed origin echoed (never "*"), disallowed origin rejected with 403!
	srv, _, _ := newW1MCPTestServer(t)
	h := srv.HTTPHandler()

	// Evil origin -> 403 and NO ACAO header.
	evilReq := httptest.NewRequest(http.MethodOptions, "/mcp", nil)
	evilReq.Host = "box.local:2028"
	evilReq.Header.Set("Origin", "https://evil.example.com")
	evilRec := httptest.NewRecorder()
	h.ServeHTTP(evilRec, evilReq)
	if evilRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for disallowed origin, got %d", evilRec.Code)
	}
	if acao := evilRec.Header().Get("Access-Control-Allow-Origin"); acao != "" {
		t.Fatalf("expected empty ACAO on rejected origin, got %q", acao)
	}

	// Allowed origin -> exact echo (never "*").
	goodReq := httptest.NewRequest(http.MethodOptions, "/mcp", nil)
	goodReq.Host = "box.local:2028"
	goodReq.Header.Set("Origin", "https://console.inut.local:8443")
	goodRec := httptest.NewRecorder()
	h.ServeHTTP(goodRec, goodReq)
	if goodRec.Code != http.StatusNoContent {
		t.Fatalf("expected 204 for allowed preflight, got %d", goodRec.Code)
	}
	if acao := goodRec.Header().Get("Access-Control-Allow-Origin"); acao != "https://console.inut.local:8443" {
		t.Fatalf("expected exact origin echo, got %q", acao)
	}
	if acao := goodRec.Header().Get("Access-Control-Allow-Origin"); acao == "*" {
		t.Fatalf("wildcard CORS '*' is forbidden")
	}

	// Even if someone puts "*" in AllowedOrigins, wildcard must NEVER be honored!
	cfgWild := config.Default()
	cfgWild.MCP.Enabled = true
	cfgWild.MCP.APIKey = "k"
	cfgWild.MCP.AllowUnauthenticatedLoopback = false
	cfgWild.MCP.AllowedOrigins = []string{"*"}
	hWild := NewServer(&cfgWild, nil, nil).HTTPHandler()
	wildReq := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	wildReq.Host = "box.local:2028"
	wildReq.Header.Set("Origin", "https://attacker.tld")
	wildReq.Header.Set("X-MCP-Key", "k")
	wildRec := httptest.NewRecorder()
	hWild.ServeHTTP(wildRec, wildReq)
	if wildRec.Code != http.StatusForbidden {
		t.Fatalf("expected wildcard '*' config to be ignored and return 403, got %d", wildRec.Code)
	}

	// 3. Body size cap (> 1 MiB -> 413 Request Entity Too Large).
	oversized := bytes.Repeat([]byte("a"), int(maxMCPRequestBodyBytes)+1024)
	bigReq := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(oversized))
	bigReq.RemoteAddr = "10.0.0.10:50010"
	bigReq.Header.Set("X-MCP-Key", srv.cfg.MCP.APIKey)
	bigRec := httptest.NewRecorder()
	h.ServeHTTP(bigRec, bigReq)
	if bigRec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 for >1MiB body, got %d", bigRec.Code)
	}
}

func TestStreamableHTTP_ErrorCodesAndToolIsError(t *testing.T) {
	srv, _, _ := newW1MCPTestServer(t)
	ctx := context.Background()

	// Register a test tool that returns a raw Go error with empty ToolResult.
	srv.Registry().Register(Tool{
		Name:        "w1_test_failing_tool",
		Description: "test tool returning execution error",
		InputSchema: ToolInputSchema{Type: "object"},
	}, func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
		return ToolResult{}, errors.New("simulated camera timeout")
	})

	// -32700 Parse error
	raw, isNotif, err := srv.ProcessMessage(ctx, []byte(`{bad json`))
	if err != nil || isNotif {
		t.Fatalf("parse error unexpected: isNotif=%v err=%v", isNotif, err)
	}
	var parseResp JSONRPCResponse
	_ = json.Unmarshal(raw, &parseResp)
	if parseResp.Error == nil || parseResp.Error.Code != CodeParseError {
		t.Fatalf("expected -32700, got %+v", parseResp.Error)
	}

	// -32601 Method not found
	resp, _ := srv.ProcessRequest(ctx, JSONRPCRequest{JSONRPC: "2.0", ID: 1, Method: "unknown/method"})
	if resp.Error == nil || resp.Error.Code != CodeMethodNotFound {
		t.Fatalf("expected -32601, got %+v", resp.Error)
	}

	// -32602 Invalid params (empty tool name)
	resp, _ = srv.ProcessRequest(ctx, JSONRPCRequest{JSONRPC: "2.0", ID: 2, Method: "tools/call", Params: json.RawMessage(`{"name":""}`)})
	if resp.Error == nil || resp.Error.Code != CodeInvalidParams {
		t.Fatalf("expected -32602, got %+v", resp.Error)
	}

	// Tool execution error -> result.isError == true (NOT JSON-RPC -32603!)
	resp, _ = srv.ProcessRequest(ctx, JSONRPCRequest{
		JSONRPC: "2.0",
		ID:      3,
		Method:  "tools/call",
		Params:  json.RawMessage(`{"name":"w1_test_failing_tool","arguments":{}}`),
	})
	if resp.Error != nil {
		t.Fatalf("expected MCP tool result with isError=true, not JSON-RPC error: %+v", resp.Error)
	}
	tr, ok := resp.Result.(ToolResult)
	if !ok || !tr.IsError || len(tr.Content) == 0 || !strings.Contains(tr.Content[0].Text, "simulated camera timeout") {
		t.Fatalf("expected ToolResult{IsError:true}, got %+v", resp.Result)
	}
}

func TestMCP_ResourcesAndPrompts(t *testing.T) {
	srv, st, _ := newW1MCPTestServer(t)
	ctx := context.Background()

	// Seed an event in EventStore.
	_ = st.InsertEvent(ctx, eventstore.StoredEvent{
		ID:         "ev-res-1",
		DeviceID:   "cam-cong-1",
		DeviceName: "Cổng Trước Đêm",
		EventType:  "lpr_barrier",
		Summary:    "Xe đỏ đi qua cổng",
		Plate:      "51A-123.45",
		TSUnix:     time.Now().Unix(),
	})

	// 1. resources/list -> exact 4 resources
	listResp, _ := srv.ProcessRequest(ctx, JSONRPCRequest{JSONRPC: "2.0", ID: 1, Method: "resources/list"})
	if listResp.Error != nil {
		t.Fatalf("resources/list error: %v", listResp.Error)
	}
	resList := listResp.Result.(ResourcesListResult)
	if len(resList.Resources) != 4 {
		t.Fatalf("expected 4 resources, got %d", len(resList.Resources))
	}

	// 2. resources/read each URI and assert zero secret leakage
	for _, uri := range []string{ResourceURIStatus, ResourceURICameras, ResourceURIEventsRecent, ResourceURIHealthSummary} {
		p, _ := json.Marshal(ResourceReadParams{URI: uri})
		rResp, _ := srv.ProcessRequest(ctx, JSONRPCRequest{JSONRPC: "2.0", ID: 2, Method: "resources/read", Params: p})
		if rResp.Error != nil {
			t.Fatalf("resources/read %s error: %v", uri, rResp.Error)
		}
		rr := rResp.Result.(ResourceReadResult)
		if len(rr.Contents) != 1 || rr.Contents[0].Text == "" {
			t.Fatalf("resources/read %s returned empty content", uri)
		}
		txt := rr.Contents[0].Text
		if strings.Contains(txt, "cam-fixture-redacted") || strings.Contains(txt, "bot-fixture-redacted") {
			t.Fatalf("secret leaked in resource %s!", uri)
		}
	}

	// Unknown resource -> -32602
	badRes, _ := srv.ProcessRequest(ctx, JSONRPCRequest{JSONRPC: "2.0", ID: 3, Method: "resources/read", Params: json.RawMessage(`{"uri":"kspcam://nonexistent"}`)})
	if badRes.Error == nil || badRes.Error.Code != CodeInvalidParams {
		t.Fatalf("expected -32602 for unknown resource, got %+v", badRes.Error)
	}

	// 3. prompts/list -> exact 3 prompts
	pListResp, _ := srv.ProcessRequest(ctx, JSONRPCRequest{JSONRPC: "2.0", ID: 4, Method: "prompts/list"})
	if pListResp.Error != nil {
		t.Fatalf("prompts/list error: %v", pListResp.Error)
	}
	pList := pListResp.Result.(PromptsListResult)
	if len(pList.Prompts) != 3 {
		t.Fatalf("expected 3 prompts, got %d", len(pList.Prompts))
	}

	// 4. prompts/get each prompt
	for _, tc := range []PromptGetParams{
		{Name: PromptDiagnoseOfflineCamera, Arguments: map[string]string{"device_id": "cam-cong-1", "window_hours": "12"}},
		{Name: PromptInvestigateSecurityEvent, Arguments: map[string]string{"query": "xe do", "plate": "51A12345"}},
		{Name: PromptAuditRecordingHealth, Arguments: map[string]string{}},
	} {
		p, _ := json.Marshal(tc)
		gResp, _ := srv.ProcessRequest(ctx, JSONRPCRequest{JSONRPC: "2.0", ID: 5, Method: "prompts/get", Params: p})
		if gResp.Error != nil {
			t.Fatalf("prompts/get %s error: %v", tc.Name, gResp.Error)
		}
		gr := gResp.Result.(PromptGetResult)
		if len(gr.Messages) == 0 || gr.Messages[0].Content.Text == "" {
			t.Fatalf("prompts/get %s returned empty messages", tc.Name)
		}
	}

	// Missing required device_id on diagnose_offline_camera -> -32602
	missResp, _ := srv.ProcessRequest(ctx, JSONRPCRequest{
		JSONRPC: "2.0", ID: 6, Method: "prompts/get",
		Params: json.RawMessage(`{"name":"diagnose_offline_camera","arguments":{}}`),
	})
	if missResp.Error == nil || missResp.Error.Code != CodeInvalidParams {
		t.Fatalf("expected -32602 for missing required prompt arg, got %+v", missResp.Error)
	}
}

func TestMCP_W1Tools_FTS5FeedbackAuditTelegramHA(t *testing.T) {
	srv, st, _ := newW1MCPTestServer(t)
	ctx := context.Background()

	// Seed Vietnamese event containing đ/Đ to verify đ->d FTS5 folding through MCP tool.
	if err := st.InsertEvent(ctx, eventstore.StoredEvent{
		ID:         "ev-vn-01",
		DeviceID:   "cam-cong-1",
		DeviceName: "Cổng Trước Đêm",
		EventType:  "human",
		Summary:    "Phát hiện người đi bộ đỗ xe trước cửa",
		Plate:      "30A-999.88",
		TSUnix:     time.Now().Unix(),
	}); err != nil {
		t.Fatalf("insert event: %v", err)
	}

	callTool := func(name string, args map[string]any) ToolResult {
		t.Helper()
		argBytes, _ := json.Marshal(args)
		p, _ := json.Marshal(ToolCallParams{Name: name, Arguments: argBytes})
		resp, _ := srv.ProcessRequest(ctx, JSONRPCRequest{JSONRPC: "2.0", ID: 10, Method: "tools/call", Params: p})
		if resp.Error != nil {
			t.Fatalf("tool %s JSON-RPC error: %v", name, resp.Error)
		}
		return resp.Result.(ToolResult)
	}

	// 1. kspcam_search_events (accent-stripped Vietnamese đ->d: "di bo do xe")
	tr := callTool("kspcam_search_events", map[string]any{"q": "di bo do xe", "device": "cam-cong-1"})
	if tr.IsError || !strings.Contains(tr.Content[0].Text, "ev-vn-01") {
		t.Fatalf("kspcam_search_events expected ev-vn-01 hit, got isError=%v text=%s", tr.IsError, tr.Content[0].Text)
	}

	// 2. kspcam_event_feedback with "false_alarm" alias -> stored as "false_positive" + audit row written
	tr = callTool("kspcam_event_feedback", map[string]any{"event_id": "ev-vn-01", "feedback": "false_alarm"})
	if tr.IsError || !strings.Contains(tr.Content[0].Text, `"false_positive"`) {
		t.Fatalf("kspcam_event_feedback failed: isError=%v text=%s", tr.IsError, tr.Content[0].Text)
	}

	// 3. kspcam_audit_logs verifies event.feedback audit entry persisted
	tr = callTool("kspcam_audit_logs", map[string]any{"action": "event.feedback"})
	if tr.IsError || !strings.Contains(tr.Content[0].Text, "ev-vn-01") {
		t.Fatalf("kspcam_audit_logs expected ev-vn-01 audit row, got isError=%v text=%s", tr.IsError, tr.Content[0].Text)
	}

	// 4. kspcam_telegram_bot_status (zero secret leak)
	tr = callTool("kspcam_telegram_bot_status", map[string]any{})
	if tr.IsError || !strings.Contains(tr.Content[0].Text, `"bot_token_set": true`) {
		t.Fatalf("kspcam_telegram_bot_status failed: %s", tr.Content[0].Text)
	}
	if strings.Contains(tr.Content[0].Text, "bot-fixture-redacted") {
		t.Fatalf("bot token leaked in kspcam_telegram_bot_status!")
	}

	// 5. kspcam_ha_discovery_status
	tr = callTool("kspcam_ha_discovery_status", map[string]any{})
	if tr.IsError || !strings.Contains(tr.Content[0].Text, `"discovery_prefix": "homeassistant"`) || !strings.Contains(tr.Content[0].Text, `"eligible_cameras": 1`) {
		t.Fatalf("kspcam_ha_discovery_status unexpected: %s", tr.Content[0].Text)
	}
}
