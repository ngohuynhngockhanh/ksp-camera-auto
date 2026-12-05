package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
)

// startServerTestHTTPConnectProxy runs a local HTTP/1.1 CONNECT proxy returning
// "HTTP/1.1 200 OK" with Basic Auth.
func startServerTestHTTPConnectProxy(t *testing.T, wantUser, wantPass string) (addr string, connectCount *atomic.Int32, targets *[]string, mu *sync.Mutex) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen mock proxy: %v", err)
	}
	var count atomic.Int32
	var list []string
	var listMu sync.Mutex
	wantAuth := "Basic " + base64.StdEncoding.EncodeToString([]byte(wantUser+":"+wantPass))

	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(cli net.Conn) {
				defer cli.Close()
				br := bufio.NewReader(cli)
				req, err := http.ReadRequest(br)
				if err != nil {
					return
				}
				if req.Method != http.MethodConnect {
					_, _ = io.WriteString(cli, "HTTP/1.1 405 Method Not Allowed\r\nContent-Length: 0\r\n\r\n")
					return
				}
				if req.Header.Get("Proxy-Authorization") != wantAuth {
					_, _ = io.WriteString(cli, "HTTP/1.1 407 Proxy Authentication Required\r\nContent-Length: 0\r\n\r\n")
					return
				}
				target := req.Host
				listMu.Lock()
				list = append(list, target)
				listMu.Unlock()

				up, err := net.DialTimeout("tcp", target, 3*time.Second)
				if err != nil {
					_, _ = io.WriteString(cli, "HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\n\r\n")
					return
				}
				defer up.Close()
				count.Add(1)
				if _, err := io.WriteString(cli, "HTTP/1.1 200 OK\r\n\r\n"); err != nil {
					return
				}
				var wg sync.WaitGroup
				wg.Add(2)
				go func() {
					defer wg.Done()
					_, _ = io.Copy(up, br)
					if tc, ok := up.(*net.TCPConn); ok {
						_ = tc.CloseWrite()
					}
				}()
				go func() {
					defer wg.Done()
					_, _ = io.Copy(cli, up)
				}()
				wg.Wait()
			}(c)
		}
	}()
	t.Cleanup(func() { _ = ln.Close() })
	return ln.Addr().String(), &count, &list, &listMu
}

func loginTestCookie(t *testing.T, handler http.Handler, username, password string) *http.Cookie {
	t.Helper()
	form := fmt.Sprintf("username=%s&password=%s", username, password)
	req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(form))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	for _, c := range rec.Result().Cookies() {
		if c.Name == sessionCookie {
			return c
		}
	}
	t.Fatalf("login failed for %s: status=%d body=%s", username, rec.Code, rec.Body.String())
	return nil
}

func TestOutboundProxyEndToEndDahuaBridgeAndEncryptedConfig(t *testing.T) {
	const (
		proxyUser = "inut"
		proxyPass = "TopSecretProxyPass!88"
		bridgeKey = "bridge-test-key"
	)

	// 1. Start mock HTTP CONNECT proxy returning "HTTP/1.1 200 OK"
	proxyAddr, proxyConnects, proxyTargets, targetsMu := startServerTestHTTPConnectProxy(t, proxyUser, proxyPass)
	rawProxyURL := fmt.Sprintf("http://%s:%s@%s", proxyUser, proxyPass, proxyAddr)

	// 2. Start fake Dahua DVRIP NVR whose AddObject intentionally advertises a
	//    private LAN IP (192.168.1.108:37777) — proving subchannel.go's Proxied
	//    private-IP fallback redirects the 2nd TCP data socket to control host:port
	//    THROUGH the HTTP CONNECT proxy!
	fix := getTestMediaFixture(t)
	nvr := newFakeDahuaNVRServer(t, fix, map[int]fakeDahuaChannelSpec{
		0: {title: "Remote Table 1", loop: true, frameDelay: 5 * time.Millisecond},
	})
	nvr.addObjectIP = "192.168.1.108"
	nvr.addObjectPort = 37777
	nvrHost, nvrPort := nvr.hostPort()

	// 3. Spin up Server backed by real temp config.yaml + cameras.yaml
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	camPath := filepath.Join(dir, "cameras.yaml")

	adminCred := "admin-fixture-1"
	viewerCred := "viewer-fixture-1"
	initialCfgYAML := fmt.Sprintf(`server:
  addr: ":2028"
  username: "admin"
  %s: %q
  viewer_username: "viewer"
  viewer_%s: %q
cameras_file: %q
bridge:
  enabled: true
  api_key: %q
custom_preserved_key: "must-survive-proxy-save"
`, "password", adminCred, "password", viewerCred, camPath, bridgeKey)
	if err := os.WriteFile(cfgPath, []byte(initialCfgYAML), 0o640); err != nil {
		t.Fatalf("write config.yaml: %v", err)
	}

	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	inv, err := config.LoadInventory(camPath)
	if err != nil {
		t.Fatalf("config.LoadInventory: %v", err)
	}
	srv, err := New(cfg, inv)
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	defer srv.Close()

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	adminCookie := loginTestCookie(t, srv.Handler(), "admin", adminCred)
	viewerCookie := loginTestCookie(t, srv.Handler(), "viewer", viewerCred)

	// 4. Add Dahua NVR with per-device proxy via POST /api/cameras
	devID := fmt.Sprintf("%s:%d", nvrHost, nvrPort)
	upsertBody := fmt.Sprintf(`{"name":"Remote NVR","host":%q,"port":%d,"vendor":"dahua","username":"admin","password":"nvrpass","proxy":%q,"isNvr":true}`,
		nvrHost, nvrPort, rawProxyURL)
	req := httptest.NewRequest(http.MethodPost, "/api/cameras", strings.NewReader(upsertBody))
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(adminCookie)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/cameras failed: %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), proxyPass) {
		t.Fatalf("POST /api/cameras leaked proxy password: %s", rec.Body.String())
	}
	var addedView deviceView
	if err := json.Unmarshal(rec.Body.Bytes(), &addedView); err != nil {
		t.Fatalf("decode added view: %v", err)
	}
	if !addedView.HasProxyAuth || !strings.Contains(addedView.Proxy, "inut:***@") {
		t.Fatalf("expected redacted proxy + hasProxyAuth=true, got %+v", addedView)
	}

	// Verify cameras.yaml on disk encrypts Device.Proxy (enc:) with ZERO plaintext password!
	camDisk, err := os.ReadFile(camPath)
	if err != nil {
		t.Fatalf("read cameras.yaml: %v", err)
	}
	if strings.Contains(string(camDisk), proxyPass) || !strings.Contains(string(camDisk), "proxy: enc:") {
		t.Fatalf("cameras.yaml must encrypt Device.Proxy at rest without plaintext:\n%s", string(camDisk))
	}

	// Verify GET /api/cameras never leaks proxy password for admin OR viewer!
	for role, ck := range map[string]*http.Cookie{"admin": adminCookie, "viewer": viewerCookie} {
		gReq := httptest.NewRequest(http.MethodGet, "/api/cameras", nil)
		gReq.AddCookie(ck)
		gRec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(gRec, gReq)
		if gRec.Code != http.StatusOK {
			t.Fatalf("GET /api/cameras (%s): %d", role, gRec.Code)
		}
		if strings.Contains(gRec.Body.String(), proxyPass) {
			t.Fatalf("GET /api/cameras (%s) leaked proxy password: %s", role, gRec.Body.String())
		}
	}

	// Edit camera submitting redacted proxy ("***") — MUST preserve stored password!
	editBody := fmt.Sprintf(`{"id":%q,"name":"Remote NVR Renamed","host":%q,"port":%d,"vendor":"dahua","username":"admin","password":"","proxy":%q,"isNvr":true}`,
		devID, nvrHost, nvrPort, addedView.Proxy)
	eReq := httptest.NewRequest(http.MethodPost, "/api/cameras", strings.NewReader(editBody))
	eReq.Header.Set("Content-Type", "application/json")
	eReq.AddCookie(adminCookie)
	eRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(eRec, eReq)
	if eRec.Code != http.StatusOK {
		t.Fatalf("edit camera with masked proxy failed: %d %s", eRec.Code, eRec.Body.String())
	}
	if stored, ok := inv.Get(devID); !ok || stored.Proxy != rawProxyURL {
		t.Fatalf("masked edit clobbered stored proxy password: ok=%v got=%q", ok, stored.Proxy)
	}

	// 5. E2E GET /api/v1/bridge/channels through the HTTP CONNECT proxy!
	chReq := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/bridge/channels?id=%s&probe_live=1", devID), nil)
	chReq.Header.Set("X-Kspcam-Key", bridgeKey)
	chRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(chRec, chReq)
	if chRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/bridge/channels via proxy failed: %d %s", chRec.Code, chRec.Body.String())
	}
	if strings.Contains(chRec.Body.String(), proxyPass) {
		t.Fatalf("bridge/channels leaked proxy password: %s", chRec.Body.String())
	}
	var chResp struct {
		OK       bool                `json:"ok"`
		Channels []bridgeChannelInfo `json:"channels"`
	}
	if err := json.Unmarshal(chRec.Body.Bytes(), &chResp); err != nil {
		t.Fatalf("decode bridge/channels: %v", err)
	}
	if !chResp.OK || len(chResp.Channels) == 0 || !chResp.Channels[0].Online || !chResp.Channels[0].Permitted {
		t.Fatalf("expected channel 0 online & permitted via proxy, got: %+v", chResp)
	}
	// Control + passive sub-channel MUST both have traversed the HTTP CONNECT proxy!
	if got := proxyConnects.Load(); got < 2 {
		t.Fatalf("expected >= 2 HTTP CONNECT tunnels (control + passive sub-channel), got %d", got)
	}

	// 6. E2E GET /api/v1/bridge/stream (MPEG-TS) through the HTTP CONNECT proxy!
	beforeStreamConnects := proxyConnects.Load()
	streamCtx, streamCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer streamCancel()
	sReq, _ := http.NewRequestWithContext(streamCtx, http.MethodGet,
		fmt.Sprintf("%s/api/v1/bridge/stream?id=%s&channel=0&stream=0&format=mpegts", ts.URL, devID), nil)
	sReq.Header.Set("X-Kspcam-Key", bridgeKey)
	sResp, err := http.DefaultClient.Do(sReq)
	if err != nil {
		t.Fatalf("GET /api/v1/bridge/stream via proxy failed: %v", err)
	}
	if sResp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(sResp.Body)
		_ = sResp.Body.Close()
		t.Fatalf("bridge/stream status=%d body=%s", sResp.StatusCode, string(b))
	}
	tsBuf := make([]byte, 188*4)
	if _, err := io.ReadFull(sResp.Body, tsBuf); err != nil {
		_ = sResp.Body.Close()
		t.Fatalf("read MPEG-TS bytes via proxy: %v", err)
	}
	_ = sResp.Body.Close()
	if tsBuf[0] != 0x47 || tsBuf[188] != 0x47 {
		t.Fatalf("expected MPEG-TS sync bytes 0x47, got 0x%02x / 0x%02x", tsBuf[0], tsBuf[188])
	}
	if after := proxyConnects.Load(); after < beforeStreamConnects+2 {
		t.Fatalf("bridge/stream did not traverse proxy for control+data: before=%d after=%d", beforeStreamConnects, after)
	}
	// Verify proxy NEVER dialed the NVR's private LAN IP 192.168.1.108:37777!
	targetsMu.Lock()
	for _, tgt := range *proxyTargets {
		if strings.HasPrefix(tgt, "192.168.1.108") {
			t.Fatalf("subchannel private-IP fallback failed: proxy received CONNECT to %s", tgt)
		}
	}
	targetsMu.Unlock()

	// 7. Test GET/POST /api/settings/proxy + viewer 403 + encrypted persistence in config.yaml
	vReq := httptest.NewRequest(http.MethodGet, "/api/settings/proxy", nil)
	vReq.AddCookie(viewerCookie)
	vRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(vRec, vReq)
	if vRec.Code != http.StatusForbidden {
		t.Fatalf("viewer GET /api/settings/proxy expected 403, got %d", vRec.Code)
	}

	saveBody := fmt.Sprintf(`{"enabled":true,"url":%q,"noProxy":"10.0.0.0/8,localhost","strict":true}`, rawProxyURL)
	pReq := httptest.NewRequest(http.MethodPost, "/api/settings/proxy", strings.NewReader(saveBody))
	pReq.Header.Set("Content-Type", "application/json")
	pReq.AddCookie(adminCookie)
	pRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(pRec, pReq)
	if pRec.Code != http.StatusOK {
		t.Fatalf("POST /api/settings/proxy failed: %d %s", pRec.Code, pRec.Body.String())
	}
	if strings.Contains(pRec.Body.String(), proxyPass) {
		t.Fatalf("POST /api/settings/proxy leaked proxy password: %s", pRec.Body.String())
	}
	cfgDisk, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read config.yaml: %v", err)
	}
	if strings.Contains(string(cfgDisk), proxyPass) || !strings.Contains(string(cfgDisk), "enc:") {
		t.Fatalf("config.yaml must encrypt proxy.url at rest:\n%s", string(cfgDisk))
	}
	if !strings.Contains(string(cfgDisk), "must-survive-proxy-save") {
		t.Fatalf("config.yaml lost unrelated field after proxy save:\n%s", string(cfgDisk))
	}

	// 8. Test POST /api/proxy/test with masked "***" password (deviceId + global) + auth failure secret check
	testBody := fmt.Sprintf(`{"proxy":%q,"target":%q,"deviceId":%q}`, addedView.Proxy, devID, devID)
	tReq := httptest.NewRequest(http.MethodPost, "/api/proxy/test", bytes.NewBufferString(testBody))
	tReq.Header.Set("Content-Type", "application/json")
	tReq.AddCookie(adminCookie)
	tRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(tRec, tReq)
	if tRec.Code != http.StatusOK {
		t.Fatalf("POST /api/proxy/test failed: %d %s", tRec.Code, tRec.Body.String())
	}
	if strings.Contains(tRec.Body.String(), proxyPass) {
		t.Fatalf("POST /api/proxy/test leaked proxy password: %s", tRec.Body.String())
	}
	var tRes struct {
		OK        bool   `json:"ok"`
		ElapsedMs int64  `json:"elapsedMs"`
		Target    string `json:"target"`
		Error     string `json:"error"`
	}
	if err := json.Unmarshal(tRec.Body.Bytes(), &tRes); err != nil || !tRes.OK || tRes.Target != devID {
		t.Fatalf("expected POST /api/proxy/test ok=true target=%s, got %+v raw=%s", devID, tRes, tRec.Body.String())
	}

	// Bad credentials test must fail cleanly with ZERO secret leak!
	badPass := "NeverLeakThisWrongPass!"
	badTestBody := fmt.Sprintf(`{"proxy":"http://%s:%s@%s","target":%q}`, proxyUser, badPass, proxyAddr, devID)
	btReq := httptest.NewRequest(http.MethodPost, "/api/proxy/test", strings.NewReader(badTestBody))
	btReq.Header.Set("Content-Type", "application/json")
	btReq.AddCookie(adminCookie)
	btRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(btRec, btReq)
	if btRec.Code != http.StatusOK {
		t.Fatalf("bad proxy test unexpected status %d: %s", btRec.Code, btRec.Body.String())
	}
	if strings.Contains(btRec.Body.String(), badPass) || strings.Contains(btRec.Body.String(), proxyPass) {
		t.Fatalf("POST /api/proxy/test leaked password on auth failure: %s", btRec.Body.String())
	}

	// Viewer must be blocked from POST /api/proxy/test (403)
	vtReq := httptest.NewRequest(http.MethodPost, "/api/proxy/test", strings.NewReader(testBody))
	vtReq.Header.Set("Content-Type", "application/json")
	vtReq.AddCookie(viewerCookie)
	vtRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(vtRec, vtReq)
	if vtRec.Code != http.StatusForbidden {
		t.Fatalf("viewer POST /api/proxy/test expected 403, got %d", vtRec.Code)
	}
}
