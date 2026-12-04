package server

import (
	"compress/gzip"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
)

func newSecurityTestServer(t *testing.T) (*Server, string) {
	t.Helper()
	t.Setenv("KSPCAM_KEY", t.Name()+"-enc")
	bridgeTok := "test-hdr-" + t.Name()
	cfg := config.Default()
	cfg.Server.Username = "admin"
	cfg.Server.Password = "pw-" + t.Name()
	cfg.Bridge.APIKey = bridgeTok
	cfg.CamerasFile = filepath.Join(t.TempDir(), "cameras.yaml")

	inv, err := config.LoadInventory(cfg.CamerasFile)
	if err != nil {
		t.Fatalf("LoadInventory: %v", err)
	}
	camCred := "cam-val-" + t.Name()
	if err := inv.Upsert(config.Device{
		ID:       "cam-routed",
		Name:     "Routed Raysharp Cam",
		Vendor:   "raysharp",
		Host:     "203.0.113.77",
		Port:     80,
		Username: "admin",
		Password: camCred,
	}); err != nil {
		t.Fatalf("Upsert device: %v", err)
	}
	srv, err := New(cfg, inv)
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	t.Cleanup(srv.Close)
	return srv, bridgeTok
}

func TestSystemMetricsAccessControl(t *testing.T) {
	srv, bridgeTok := newSecurityTestServer(t)

	nowTs := strconv.FormatInt(time.Now().Unix(), 10)
	fakeHexSig := strings.Repeat("a1", 32)

	cases := []struct {
		name       string
		remoteAddr string
		host       string
		xff        string
		headers    map[string]string
		wantCode   int
	}{
		{
			name:       "loopback poller allowed",
			remoteAddr: "127.0.0.1:41234",
			host:       "127.0.0.1:2028",
			wantCode:   http.StatusOK,
		},
		{
			name:       "LAN private IP allowed",
			remoteAddr: "192.168.1.50:50000",
			host:       "192.168.1.10:2028",
			wantCode:   http.StatusOK,
		},
		{
			name:       "Tinc VPN 77.88.x.y allowed",
			remoteAddr: "77.88.204.36:51234",
			host:       "77.88.204.157:2028",
			wantCode:   http.StatusOK,
		},
		{
			name:       "unauthenticated public WAN rejected",
			remoteAddr: "198.51.100.22:55555",
			host:       "ksp-cam-inut-204-157.video.io.vn",
			wantCode:   http.StatusUnauthorized,
		},
		{
			name:       "unauthenticated WAN behind local FRPC rejected",
			remoteAddr: "127.0.0.1:41235",
			host:       "ksp-cam-inut-204-157.video.io.vn",
			xff:        "198.51.100.22",
			wantCode:   http.StatusUnauthorized,
		},
		{
			name:       "WAN with valid X-Kspcam-Key allowed",
			remoteAddr: "198.51.100.22:55556",
			host:       "ksp-cam-inut-204-157.video.io.vn",
			headers:    map[string]string{"X-Kspcam-Key": bridgeTok},
			wantCode:   http.StatusOK,
		},
		{
			name:       "Yamux staff proxy on loopback with loopback Host allowed",
			remoteAddr: "127.0.0.1:41236",
			host:       "127.0.0.1:2028",
			xff:        "198.51.100.22",
			headers: map[string]string{
				"X-Inut-Staff-Sig": fakeHexSig,
				"X-Inut-SSO-User":  "admin",
				"X-Inut-SSO-Role":  "admin",
				"X-Inut-SSO-Ts":    nowTs,
				"X-Inut-Box-ID":    "inut_204_157",
			},
			wantCode: http.StatusOK,
		},
		{
			name:       "forged staff header over FRPC public Host rejected",
			remoteAddr: "127.0.0.1:41237",
			host:       "ksp-cam-inut-204-157.video.io.vn",
			xff:        "198.51.100.22",
			headers: map[string]string{
				"X-Inut-Staff-Sig": fakeHexSig,
				"X-Inut-SSO-User":  "admin",
				"X-Inut-SSO-Role":  "admin",
				"X-Inut-SSO-Ts":    nowTs,
				"X-Inut-Box-ID":    "inut_204_157",
			},
			wantCode: http.StatusUnauthorized,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/system/metrics", nil)
			req.RemoteAddr = tc.remoteAddr
			if tc.host != "" {
				req.Host = tc.host
			}
			if tc.xff != "" {
				req.Header.Set("X-Forwarded-For", tc.xff)
			}
			for k, v := range tc.headers {
				req.Header.Set(k, v)
			}
			rec := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rec, req)
			if rec.Code != tc.wantCode {
				t.Fatalf("expected status %d, got %d (body=%s)", tc.wantCode, rec.Code, rec.Body.String())
			}
		})
	}
}

func TestFRPCBypassBlockedOnStaffSSOBridgeAndMCP(t *testing.T) {
	srv, _ := newSecurityTestServer(t)
	nowTs := strconv.FormatInt(time.Now().Unix(), 10)
	fakeHexSig := strings.Repeat("b2", 32)

	// 1. Forged X-Inut-Staff-Sig over FRPC public Host MUST get 401 on /api/cameras
	req := httptest.NewRequest(http.MethodGet, "/api/cameras", nil)
	req.RemoteAddr = "127.0.0.1:41500"
	req.Host = "ksp-cam-inut-204-157.video.io.vn"
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Forwarded-For", "198.51.100.22")
	req.Header.Set("X-Inut-Staff-Sig", fakeHexSig)
	req.Header.Set("X-Inut-SSO-User", "admin")
	req.Header.Set("X-Inut-SSO-Role", "admin")
	req.Header.Set("X-Inut-SSO-Ts", nowTs)
	req.Header.Set("X-Inut-Box-ID", "inut_204_157")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("forged FRPC staff header on /api/cameras expected 401, got %d", rec.Code)
	}

	// 2. Authentic local Yamux staff proxy (Host=127.0.0.1:2028) MUST succeed (200 OK)
	yamuxReq := httptest.NewRequest(http.MethodGet, "/api/cameras", nil)
	yamuxReq.RemoteAddr = "127.0.0.1:41501"
	yamuxReq.Host = "127.0.0.1:2028"
	yamuxReq.Header.Set("X-Inut-Staff-Sig", fakeHexSig)
	yamuxReq.Header.Set("X-Inut-SSO-User", "admin")
	yamuxReq.Header.Set("X-Inut-SSO-Role", "admin")
	yamuxReq.Header.Set("X-Inut-SSO-Ts", nowTs)
	yamuxReq.Header.Set("X-Inut-Box-ID", "inut_204_157")
	yamuxRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(yamuxRec, yamuxReq)
	if yamuxRec.Code != http.StatusOK {
		t.Fatalf("authentic Yamux staff proxy on /api/cameras expected 200, got %d", yamuxRec.Code)
	}

	// 3. Unauthenticated MCP POST /mcp over FRPC (even when mcp.api_key == "" and allow_unauthenticated_loopback == true!) MUST get 401
	mcpFRPC := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	mcpFRPC.RemoteAddr = "127.0.0.1:41502"
	mcpFRPC.Host = "ksp-cam-inut-204-157.video.io.vn"
	mcpFRPC.Header.Set("X-Forwarded-For", "198.51.100.22")
	mcpRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(mcpRec, mcpFRPC)
	if mcpRec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated MCP over FRPC expected 401, got %d", mcpRec.Code)
	}

	// 4. Direct local MCP POST /mcp (127.0.0.1 without XFF) MUST still succeed (200 OK)
	mcpLocal := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	mcpLocal.RemoteAddr = "127.0.0.1:41503"
	mcpLocal.Host = "127.0.0.1:2028"
	mcpLocalRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(mcpLocalRec, mcpLocal)
	if mcpLocalRec.Code != http.StatusOK {
		t.Fatalf("direct local MCP expected 200, got %d", mcpLocalRec.Code)
	}

	// 5. Unauthenticated Bridge over FRPC when bridge.api_key == "" MUST get 401
	srvNoKey := *srv
	srvNoKey.cfg.Bridge.APIKey = ""
	srvNoKey.cfg.Shinobi.APIKey = ""
	srvNoKey.cfg.MCP.APIKey = ""
	brFRPC := httptest.NewRequest(http.MethodGet, "/api/v1/bridge/status", nil)
	brFRPC.RemoteAddr = "127.0.0.1:41504"
	brFRPC.Host = "ksp-cam-inut-204-157.video.io.vn"
	brFRPC.Header.Set("X-Forwarded-For", "198.51.100.22")
	if srvNoKey.authorizeBridge(brFRPC) {
		t.Fatalf("expected authorizeBridge to reject FRPC-proxied WAN request")
	}
}

func TestRaysharpWebhookAccessControl(t *testing.T) {
	srv, bridgeTok := newSecurityTestServer(t)

	cases := []struct {
		name       string
		remoteAddr string
		xff        string
		headers    map[string]string
		wantCode   int
	}{
		{
			name:       "LAN camera webhook allowed",
			remoteAddr: "192.168.1.108:33445",
			wantCode:   http.StatusOK,
		},
		{
			name:       "configured routed camera host allowed",
			remoteAddr: "203.0.113.77:33446",
			wantCode:   http.StatusOK,
		},
		{
			name:       "unknown public WAN spoof rejected",
			remoteAddr: "198.51.100.99:33447",
			wantCode:   http.StatusForbidden,
		},
		{
			name:       "unauthenticated WAN behind local FRPC rejected",
			remoteAddr: "127.0.0.1:33448",
			xff:        "198.51.100.99",
			wantCode:   http.StatusForbidden,
		},
		{
			name:       "authenticated WAN caller with X-Kspcam-Key allowed",
			remoteAddr: "198.51.100.99:33449",
			headers:    map[string]string{"X-Kspcam-Key": bridgeTok},
			wantCode:   http.StatusOK,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/api/events/webhook/raysharp", strings.NewReader(`{"alarm_list":[]}`))
			req.RemoteAddr = tc.remoteAddr
			if tc.xff != "" {
				req.Header.Set("X-Forwarded-For", tc.xff)
			}
			for k, v := range tc.headers {
				req.Header.Set(k, v)
			}
			rec := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rec, req)
			if rec.Code != tc.wantCode {
				t.Fatalf("expected status %d, got %d (body=%s)", tc.wantCode, rec.Code, rec.Body.String())
			}
		})
	}
}

func TestViewerAllowedRoutesAndPasswordRedaction(t *testing.T) {
	srv, _ := newSecurityTestServer(t)

	viewerTok := srv.session.create("viewer")
	adminTok := srv.session.create("admin")

	addCookie := func(req *http.Request, tok string) {
		req.AddCookie(&http.Cookie{Name: sessionCookie, Value: tok})
	}

	// 1. Viewer can reach /api/nvr/channels and /api/export-progress (not 403)
	for _, path := range []string{"/api/nvr/channels?id=missing", "/api/export-progress?job=missing"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		addCookie(req, viewerTok)
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		if rec.Code == http.StatusForbidden || rec.Code == http.StatusUnauthorized {
			t.Fatalf("viewer GET %s returned %d, expected viewer access allowed", path, rec.Code)
		}
	}

	// 2. Viewer is still blocked on admin mutations
	mutReq := httptest.NewRequest(http.MethodPost, "/api/cameras", strings.NewReader(`{}`))
	addCookie(mutReq, viewerTok)
	mutRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(mutRec, mutReq)
	if mutRec.Code != http.StatusForbidden {
		t.Fatalf("viewer POST /api/cameras = %d, want 403", mutRec.Code)
	}

	// 3. GET /api/cameras redacts password for viewer, keeps for admin
	readCams := func(tok string) []deviceView {
		req := httptest.NewRequest(http.MethodGet, "/api/cameras", nil)
		addCookie(req, tok)
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /api/cameras = %d, want 200", rec.Code)
		}
		var out []deviceView
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode /api/cameras: %v", err)
		}
		return out
	}

	viewerCams := readCams(viewerTok)
	if len(viewerCams) != 1 || viewerCams[0].Password != "" {
		t.Fatalf("viewer /api/cameras leaked password: %+v", viewerCams)
	}
	adminCams := readCams(adminTok)
	if len(adminCams) != 1 || adminCams[0].Password != "cam-val-"+t.Name() {
		t.Fatalf("admin /api/cameras unexpected password: %+v", adminCams)
	}
}

func TestStaticAssetETagAndGzip(t *testing.T) {
	srv, _ := newSecurityTestServer(t)
	adminTok := srv.session.create("admin")

	req := httptest.NewRequest(http.MethodGet, "/style.css", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: adminTok})
	req.Header.Set("Accept-Encoding", "gzip, deflate")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /style.css = %d, want 200", rec.Code)
	}
	etag := rec.Header().Get("ETag")
	if etag == "" {
		t.Fatal("expected non-empty ETag on /style.css")
	}
	if rec.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("expected Content-Encoding: gzip, got %q", rec.Header().Get("Content-Encoding"))
	}
	gr, err := gzip.NewReader(rec.Body)
	if err != nil {
		t.Fatalf("gzip.NewReader: %v", err)
	}
	body, err := io.ReadAll(gr)
	_ = gr.Close()
	if err != nil || !strings.Contains(string(body), "--glass-bg:") {
		t.Fatalf("gunzipped /style.css invalid (err=%v, len=%d)", err, len(body))
	}

	// Conditional 304 Not Modified
	req304 := httptest.NewRequest(http.MethodGet, "/style.css", nil)
	req304.AddCookie(&http.Cookie{Name: sessionCookie, Value: adminTok})
	req304.Header.Set("If-None-Match", etag)
	rec304 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec304, req304)
	if rec304.Code != http.StatusNotModified {
		t.Fatalf("expected 304 on matching ETag, got %d", rec304.Code)
	}

	// Non-existent static path still 404 even with If-None-Match
	req404 := httptest.NewRequest(http.MethodGet, "/does-not-exist.css", nil)
	req404.AddCookie(&http.Cookie{Name: sessionCookie, Value: adminTok})
	req404.Header.Set("If-None-Match", "*")
	rec404 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec404, req404)
	if rec404.Code != http.StatusNotFound {
		t.Fatalf("expected 404 on missing path, got %d", rec404.Code)
	}
}

func TestFirmwareApplySSEHeaders(t *testing.T) {
	srv, _ := newSecurityTestServer(t)
	adminTok := srv.session.create("admin")

	fwDir := t.TempDir()
	t.Setenv("TMPDIR", fwDir)
	pkgBytes := makeTestDHFirmwarePkg(t, "DH-H5AE", false)
	inspectBody := `{"fileName":"test.bin","dataBase64":"` + base64.StdEncoding.EncodeToString(pkgBytes) + `"}`
	inReq := httptest.NewRequest(http.MethodPost, "/api/firmware/inspect", strings.NewReader(inspectBody))
	inReq.AddCookie(&http.Cookie{Name: sessionCookie, Value: adminTok})
	inReq.Header.Set("Content-Type", "application/json")
	inRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(inRec, inReq)
	if inRec.Code != http.StatusOK {
		t.Fatalf("inspect = %d: %s", inRec.Code, inRec.Body.String())
	}
	var ins struct {
		FwID string `json:"fwId"`
	}
	if err := json.Unmarshal(inRec.Body.Bytes(), &ins); err != nil || ins.FwID == "" {
		t.Fatalf("unexpected inspect response: %s (%v)", inRec.Body.String(), err)
	}

	applyBody := `{"fwId":"` + ins.FwID + `","deviceIds":["nonexistent"],"dryRun":true}`
	apReq := httptest.NewRequest(http.MethodPost, "/api/firmware/apply", strings.NewReader(applyBody))
	apReq.AddCookie(&http.Cookie{Name: sessionCookie, Value: adminTok})
	apReq.Header.Set("Content-Type", "application/json")
	apRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(apRec, apReq)
	if apRec.Code != http.StatusOK {
		t.Fatalf("apply = %d: %s", apRec.Code, apRec.Body.String())
	}
	if apRec.Header().Get("X-Accel-Buffering") != "no" {
		t.Fatalf("expected X-Accel-Buffering: no, got %q", apRec.Header().Get("X-Accel-Buffering"))
	}
	if !strings.Contains(apRec.Body.String(), `"type":"done"`) {
		t.Fatalf("expected SSE done event, got: %s", apRec.Body.String())
	}
}
