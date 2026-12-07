package tplink

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const (
	clientTestUser      = "admin"
	clientTestCred      = "FixtureTapoAuth!2026"
	clientTestWrongCred = "WrongFixtureAuth!000"
	clientTestTokenV3   = "TOK-V3-SESSION-0001"
	clientTestTokenV3R2 = "TOK-V3-SESSION-0002"
	clientTestTokenMD5  = "TOK-MD5-LEGACY-0001"
)

func parseServerHostPort(t *testing.T, srv *httptest.Server) (string, int) {
	t.Helper()
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatalf("parse url: %v", err)
	}
	h, pStr, err := net.SplitHostPort(u.Host)
	if err != nil {
		t.Fatalf("split host:port: %v", err)
	}
	p, err := strconv.Atoi(pStr)
	if err != nil {
		t.Fatalf("atoi port: %v", err)
	}
	return h, p
}

// mockTapoV3Server implements an authentic TP-Link Generation v3 HTTPS server
// enforcing SHA-256 challenge/response, AES-128-CBC securePassthrough, Seq, and Tapo_tag.
type mockTapoV3Server struct {
	mu           sync.Mutex
	expectedUser string
	expectedCred string
	nonce        string
	cnonce       string
	stok         string
	lsk          []byte
	ivb          []byte
	hashedPwd    string
	loginCount   int
	expireOnce   bool
	lockAccount  bool
	handler      func(req map[string]any) map[string]any
}

func newMockTapoV3Server(t *testing.T, handler func(req map[string]any) map[string]any) (*httptest.Server, *mockTapoV3Server) {
	t.Helper()
	m := &mockTapoV3Server{
		expectedUser: clientTestUser,
		expectedCred: clientTestCred,
		nonce:        "ABCDEF0123456789",
		handler:      handler,
	}
	srv := httptest.NewTLSServer(http.HandlerFunc(m.serveHTTP))
	t.Cleanup(srv.Close)
	return srv, m
}

func (m *mockTapoV3Server) serveHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	var body map[string]any
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}

	if r.URL.Path == "/" {
		m.handleLogin(w, body)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/stok=") && strings.HasSuffix(r.URL.Path, "/ds") {
		m.handleDS(w, r, body)
		return
	}
	http.NotFound(w, r)
}

func (m *mockTapoV3Server) handleLogin(w http.ResponseWriter, body map[string]any) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.lockAccount {
		_ = json.NewEncoder(w).Encode(map[string]any{"error_code": -40404})
		return
	}
	params, _ := body["params"].(map[string]any)
	cnonce := anyToString(params["cnonce"])
	digest := anyToString(params["digest_passwd"])
	user := anyToString(params["username"])

	if digest == "" {
		m.cnonce = cnonce
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error_code": -40413,
			"result": map[string]any{
				"data": map[string]any{
					"nonce":        m.nonce,
					"encrypt_type": []string{"3"},
				},
			},
		})
		return
	}

	hp := HashPasswordSHA256(m.expectedCred)
	wantDigest := ComputeDigestPasswdV3(hp, cnonce, m.nonce)
	if user != m.expectedUser || digest != wantDigest {
		_ = json.NewEncoder(w).Encode(map[string]any{"error_code": -40401})
		return
	}

	m.loginCount++
	m.cnonce = cnonce
	m.hashedPwd = hp
	m.lsk, m.ivb = DeriveSessionKeysV3(hp, cnonce, m.nonce)
	if m.loginCount == 1 {
		m.stok = clientTestTokenV3
	} else {
		m.stok = clientTestTokenV3R2
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error_code": 0,
		"result": map[string]any{
			"stok":      m.stok,
			"start_seq": 500,
		},
	})
}

func (m *mockTapoV3Server) handleDS(w http.ResponseWriter, r *http.Request, body map[string]any) {
	m.mu.Lock()
	stok := m.stok
	lsk := append([]byte(nil), m.lsk...)
	ivb := append([]byte(nil), m.ivb...)
	cnonce := m.cnonce
	hp := m.hashedPwd
	shouldExpire := m.expireOnce
	if shouldExpire {
		m.expireOnce = false
	}
	m.mu.Unlock()

	gotStok := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/stok="), "/ds")
	if gotStok != stok || shouldExpire {
		_ = json.NewEncoder(w).Encode(map[string]any{"error_code": -40401})
		return
	}

	// Verify Seq and Tapo_tag headers strictly.
	seqStr := r.Header.Get("Seq")
	seqVal, err := strconv.ParseInt(seqStr, 10, 64)
	if err != nil || seqVal < 500 {
		_ = json.NewEncoder(w).Encode(map[string]any{"error_code": -40101})
		return
	}
	wireBytes, _ := json.Marshal(body)
	wantTag := ComputeTapoTag(hp, cnonce, wireBytes, seqVal)
	if gotTag := r.Header.Get("Tapo_tag"); gotTag != wantTag {
		// Note: json.Marshal map key ordering matches Go's alphabetical marshal in client.go.
		_ = json.NewEncoder(w).Encode(map[string]any{"error_code": -40401})
		return
	}

	params, _ := body["params"].(map[string]any)
	encReq := anyToString(params["request"])
	plainBytes, err := DecryptAES128CBCBase64(lsk, ivb, encReq)
	if err != nil {
		_ = json.NewEncoder(w).Encode(map[string]any{"error_code": -40101})
		return
	}
	var inner map[string]any
	if err := json.Unmarshal(plainBytes, &inner); err != nil {
		_ = json.NewEncoder(w).Encode(map[string]any{"error_code": -40101})
		return
	}

	respObj := map[string]any{"error_code": 0}
	if m.handler != nil {
		respObj = m.handler(inner)
	}
	respPlain, _ := json.Marshal(respObj)
	encResp, _ := EncryptAES128CBCBase64(lsk, ivb, respPlain)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error_code": 0,
		"result": map[string]any{
			"response": encResp,
		},
	})
}

func TestTapoV3AuthSecurePassthroughAndRelogin(t *testing.T) {
	srv, mock := newMockTapoV3Server(t, func(req map[string]any) map[string]any {
		if _, ok := req["device_info"]; ok {
			return map[string]any{
				"error_code": 0,
				"device_info": map[string]any{
					"basic_info": map[string]any{
						"device_model":  "Tapo C210",
						"device_alias":  "Living Room",
						"sw_version":    "1.3.10 Build 240115",
						"hw_version":    "2.0",
						"mac":           "AA:BB:CC:11:22:33",
						"serial_number": "TAPO-SN-C210-99",
					},
				},
			}
		}
		if req["method"] == "multipleRequest" {
			return map[string]any{
				"error_code": 0,
				"result": map[string]any{
					"responses": []map[string]any{
						{"method": "getDeviceInfo", "error_code": 0, "result": map[string]any{"ok": true}},
					},
				},
			}
		}
		return map[string]any{"error_code": -40210}
	})

	host, port := parseServerHostPort(t, srv)
	cl := New(host, port, clientTestUser, clientTestCred, 5*time.Second)
	t.Cleanup(func() { _ = cl.Close() })

	info, err := cl.GetDeviceInfo(context.Background())
	if err != nil {
		t.Fatalf("GetDeviceInfo v3 failed: %v", err)
	}
	if info.Model != "Tapo C210" || info.SerialNumber != "TAPO-SN-C210-99" || info.Alias != "Living Room" {
		t.Fatalf("unexpected DeviceInfo: %+v", info)
	}
	if cl.Plane() != PlaneStok || cl.AuthGeneration() != AuthGenV3 {
		t.Fatalf("expected PlaneStok + AuthGenV3, got plane=%v gen=%v", cl.Plane(), cl.AuthGeneration())
	}

	// Simulate expired stok (-40401) -> verify automatic single re-login succeeds seamlessly!
	mock.mu.Lock()
	mock.expireOnce = true
	mock.mu.Unlock()

	sn, err := cl.GetSerialNumber(context.Background())
	if err != nil {
		t.Fatalf("GetSerialNumber after -40401 re-login failed: %v", err)
	}
	if sn != "TAPO-SN-C210-99" {
		t.Fatalf("got serial %q, want TAPO-SN-C210-99", sn)
	}
	mock.mu.Lock()
	logins := mock.loginCount
	mock.mu.Unlock()
	if logins != 2 {
		t.Fatalf("expected exactly 2 logins (initial + 1 auto re-login), got %d", logins)
	}

	// Verify batched multipleRequest.
	resps, err := cl.DSMultiple(context.Background(), []DSRequest{
		{Method: "getDeviceInfo", Params: map[string]any{"device_info": map[string]any{"name": []string{"basic_info"}}}},
	})
	if err != nil || len(resps) != 1 || resps[0].ErrorCode != 0 {
		t.Fatalf("DSMultiple failed: resps=%+v err=%v", resps, err)
	}

	// Verify unsupported module error mapping (-40210 -> ErrUnsupported).
	if _, err := cl.DSGet(context.Background(), "nonexistent_mod", map[string]any{"name": []string{"x"}}); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported for -40210, got %v", err)
	}
}

func TestTapoV3ConcurrentCallsRaceSafe(t *testing.T) {
	var hits atomic.Int32
	srv, _ := newMockTapoV3Server(t, func(req map[string]any) map[string]any {
		hits.Add(1)
		return map[string]any{
			"error_code": 0,
			"lens_mask": map[string]any{
				"lens_mask_info": map[string]any{"enabled": "off"},
			},
		}
	})
	host, port := parseServerHostPort(t, srv)
	cl := New(host, port, clientTestUser, clientTestCred, 5*time.Second)
	t.Cleanup(func() { _ = cl.Close() })

	var wg sync.WaitGroup
	errCh := make(chan error, 12)
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := cl.GetLensMask(context.Background(), 0); err != nil {
				errCh <- err
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent GetLensMask error: %v", err)
	}
	if hits.Load() != 12 {
		t.Fatalf("expected 12 calls, got %d", hits.Load())
	}
}

func TestStokErrorCodeMappingsAndAccountLockout(t *testing.T) {
	srv, mock := newMockTapoV3Server(t, func(req map[string]any) map[string]any {
		if _, ok := req["perm_test"]; ok {
			return map[string]any{"error_code": -40402}
		}
		if _, ok := req["param_test"]; ok {
			return map[string]any{"error_code": -40101}
		}
		if _, ok := req["unsup_test"]; ok {
			return map[string]any{"error_code": -40106}
		}
		return map[string]any{"error_code": 0}
	})
	host, port := parseServerHostPort(t, srv)
	cl := New(host, port, clientTestUser, clientTestCred, 5*time.Second)
	t.Cleanup(func() { _ = cl.Close() })

	if _, err := cl.DSGet(context.Background(), "perm_test", map[string]any{}); !errors.Is(err, ErrAuthorityDenied) {
		t.Fatalf("expected ErrAuthorityDenied for -40402, got %v", err)
	}
	if _, err := cl.DSGet(context.Background(), "param_test", map[string]any{}); !errors.Is(err, ErrInvalidParam) {
		t.Fatalf("expected ErrInvalidParam for -40101, got %v", err)
	}
	if _, err := cl.DSGet(context.Background(), "unsup_test", map[string]any{}); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported for -40106, got %v", err)
	}

	// Lockout must fail immediately without falling back to ONVIF!
	mock.mu.Lock()
	mock.lockAccount = true
	mock.mu.Unlock()

	clLocked := New(host, port, clientTestUser, clientTestCred, 5*time.Second)
	t.Cleanup(func() { _ = clLocked.Close() })
	onvifCalled := false
	clLocked.SetONVIFBackend(&stubONVIFBackend{
		onGetDeviceInfo: func() (DeviceInfo, error) {
			onvifCalled = true
			return DeviceInfo{Model: "ShouldNotReach"}, nil
		},
	})
	if _, err := clLocked.GetDeviceInfo(context.Background()); !errors.Is(err, ErrAccountLocked) {
		t.Fatalf("expected ErrAccountLocked on -40404, got %v", err)
	}
	if onvifCalled {
		t.Fatal("Plane 2 ONVIF fallback MUST NOT trigger on ErrAccountLocked (-40404)")
	}
}

func TestLegacyMD5StokFallbackAndPlaintextDS(t *testing.T) {
	wantMD5 := HashPasswordMD5(clientTestCred)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if r.URL.Path == "/" {
			params, _ := body["params"].(map[string]any)
			// Reject v3 probe as unsupported on legacy firmware.
			if anyToString(params["encrypt_type"]) == "3" {
				_ = json.NewEncoder(w).Encode(map[string]any{"error_code": -40106})
				return
			}
			if parseTPLinkBool(params["hashed"]) && anyToString(params["password"]) == wantMD5 {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"error_code": 0,
					"result":     map[string]any{"stok": clientTestTokenMD5},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"error_code": -40401})
			return
		}
		if r.URL.Path == "/stok="+clientTestTokenMD5+"/ds" {
			if _, ok := body["device_info"]; ok {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"error_code": 0,
					"device_info": map[string]any{
						"basic_info": map[string]any{
							"device_model":  "VIGI C340",
							"serial_number": "VIGI-LEGACY-42",
						},
					},
				})
				return
			}
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)

	host, port := parseServerHostPort(t, srv)
	// Do NOT call SetScheme("http"): verify auto-fallback from HTTPS -> HTTP on plain HTTP test server!
	cl := New(host, port, clientTestUser, clientTestCred, 5*time.Second)
	t.Cleanup(func() { _ = cl.Close() })

	info, err := cl.GetDeviceInfo(context.Background())
	if err != nil {
		t.Fatalf("Legacy MD5 GetDeviceInfo failed: %v", err)
	}
	if info.Model != "VIGI C340" || info.SerialNumber != "VIGI-LEGACY-42" {
		t.Fatalf("unexpected info: %+v", info)
	}
	if cl.AuthGeneration() != AuthGenLegacyMD5 {
		t.Fatalf("expected AuthGenLegacyMD5, got %v", cl.AuthGeneration())
	}
}

func TestVIGINVRChmngAndSafetyInvariants(t *testing.T) {
	var softResetPayload map[string]any
	srv, _ := newMockTapoV3Server(t, func(req map[string]any) map[string]any {
		if _, ok := req["device_info"]; ok {
			return map[string]any{
				"error_code": 0,
				"device_info": map[string]any{
					"basic_info": map[string]any{
						"device_model":  "VIGI NVR1008H",
						"device_type":   "NVR",
						"serial_number": "VIGI-NVR-08",
					},
				},
			}
		}
		if chmng, ok := req["chmng"].(map[string]any); ok {
			if req["method"] == "get" {
				return map[string]any{
					"error_code": 0,
					"chmng": map[string]any{
						"channel_list": []map[string]any{
							{"channel": 1, "name": "Gate Cam", "ip": "192.168.1.51", "port": 443, "protocol": "VIGI", "vendor": "TP-Link", "model": "VIGI C340", "username": "admin", "status": "online", "enabled": "on", "poe": "on", "bitrate": 2048},
							{"channel": 2, "name": "Backyard", "ip": "192.168.1.52", "port": 443, "protocol": "ONVIF", "vendor": "TP-Link", "model": "Tapo C310", "username": "camuser", "status": "offline", "enabled": "on", "bitrate": 1024},
						},
					},
				}
			}
			if _, ok := chmng["discover_device"]; ok {
				return map[string]any{
					"error_code": 0,
					"chmng": map[string]any{
						"discover_device": map[string]any{
							"device_list": []map[string]any{
								{"ip": "192.168.1.77", "port": 443, "vendor": "TP-Link", "model": "VIGI C440", "mac": "11:22:33:44:55:66", "initialized": "on"},
							},
						},
					},
				}
			}
			return map[string]any{"error_code": 0}
		}
		if sys, ok := req["system"].(map[string]any); ok {
			if sr, ok := sys["soft_reset"].(map[string]any); ok {
				softResetPayload = sr
				return map[string]any{"error_code": 0}
			}
			if _, ok := sys["backup"]; ok {
				return map[string]any{"error_code": 0, "system": map[string]any{"data": "cfg"}}
			}
		}
		return map[string]any{"error_code": 0}
	})

	host, port := parseServerHostPort(t, srv)
	cl := New(host, port, clientTestUser, clientTestCred, 5*time.Second)
	t.Cleanup(func() { _ = cl.Close() })

	info, err := cl.GetDeviceInfo(context.Background())
	if err != nil {
		t.Fatalf("GetDeviceInfo NVR: %v", err)
	}
	if !info.IsNVR || !cl.IsNVR() {
		t.Fatal("expected VIGI NVR1008H to auto-detect IsNVR=true")
	}

	chs, err := cl.GetNVRChannels(context.Background())
	if err != nil || len(chs) != 2 {
		t.Fatalf("GetNVRChannels: len=%d err=%v", len(chs), err)
	}
	if chs[0].Channel != 0 || chs[0].Name != "Gate Cam" || !chs[0].Online || !chs[0].PoE {
		t.Fatalf("unexpected ch0: %+v", chs[0])
	}

	found, err := cl.DiscoverNVRCameras(context.Background())
	if err != nil || len(found) != 1 || found[0].Model != "VIGI C440" {
		t.Fatalf("DiscoverNVRCameras: %+v err=%v", found, err)
	}

	// Verify RestoreConfigSafe sends preserve_network=true soft reset.
	preserved, err := cl.RestoreConfigSafe(context.Background(), []string{"Users"})
	if err != nil {
		t.Fatalf("RestoreConfigSafe: %v", err)
	}
	if len(preserved) != 2 || softResetPayload == nil || softResetPayload["preserve_network"] != true || softResetPayload["mode"] != "soft" {
		t.Fatalf("unexpected soft reset behavior: preserved=%v payload=%v", preserved, softResetPayload)
	}

	// Verify FormatStorage rejects empty diskID.
	if err := cl.FormatStorage(context.Background(), ""); !errors.Is(err, ErrInvalidParam) {
		t.Fatalf("expected ErrInvalidParam on empty FormatStorage, got %v", err)
	}

	// Verify error messages NEVER leak raw stok token.
	if sanitized := sanitizeStokText("POST https://1.2.3.4/stok="+clientTestTokenV3+"/ds: EOF", clientTestTokenV3); strings.Contains(sanitized, clientTestTokenV3) {
		t.Fatalf("stok leaked in sanitized error: %s", sanitized)
	}
}

func TestTPLinkPrivacyMask_DelAddRegionsFallback_And_MapTable(t *testing.T) {
	var (
		mu             sync.Mutex
		enabled        = "on"
		regions        = map[string]map[string]any{"region_info_1": {"x_coor": "1000", "y_coor": "2000", "width": "3000", "height": "2500"}}
		delCalls       int
		addCalls       int
		lastDelIDs     []string
		toggleOnlySets int
	)

	srv, _ := newMockTapoV3Server(t, func(req map[string]any) map[string]any {
		method, _ := req["method"].(string)
		cov, _ := req["cover"].(map[string]any)
		if cov == nil {
			return map[string]any{"error_code": 0}
		}
		mu.Lock()
		defer mu.Unlock()
		switch method {
		case "get":
			// Return map-style region_info table and max_regions=4.
			copyMap := make(map[string]any, len(regions))
			for k, v := range regions {
				copyMap[k] = v
			}
			return map[string]any{
				"error_code": 0,
				"cover": map[string]any{
					"cover":       map[string]any{"enabled": enabled, "max_regions": "4"},
					"region_info": copyMap,
				},
			}
		case "set":
			// Reject inline region_info in set (like Tapo/VIGI firmwares requiring do del_regions/add_regions).
			if _, hasRegs := cov["region_info"]; hasRegs {
				return map[string]any{"error_code": -40209}
			}
			if c, ok := cov["cover"].(map[string]any); ok {
				if en, ok := c["enabled"].(string); ok {
					enabled = en
					toggleOnlySets++
				}
			}
			return map[string]any{"error_code": 0}
		case "do":
			if dr, ok := cov["del_regions"].(map[string]any); ok {
				delCalls++
				if ids, ok := dr["region_info"].([]any); ok {
					lastDelIDs = nil
					for _, rawID := range ids {
						s := anyToString(rawID)
						lastDelIDs = append(lastDelIDs, s)
						delete(regions, s)
					}
				}
				return map[string]any{"error_code": 0}
			}
			if ar, ok := cov["add_regions"].(map[string]any); ok {
				addCalls++
				if list, ok := ar["region_info"].([]any); ok {
					for i, raw := range list {
						if rm, ok := raw.(map[string]any); ok {
							id := anyToString(rm["id"])
							if id == "" {
								id = fmt.Sprintf("region_info_%d", i+1)
							}
							regions[id] = rm
						}
					}
				}
				return map[string]any{"error_code": 0}
			}
		}
		return map[string]any{"error_code": 0}
	})

	host, port := parseServerHostPort(t, srv)
	cl := New(host, port, clientTestUser, clientTestCred, 5*time.Second)
	t.Cleanup(func() { _ = cl.Close() })
	ctx := context.Background()

	// 1. GET decodes map-style region_info table.
	pm, err := cl.GetPrivacyMask(ctx, 0)
	if err != nil || !pm.Enabled || pm.MaxRegions != 4 || len(pm.Regions) != 1 || pm.Regions[0].ID != "region_info_1" || pm.Regions[0].Width != 3000 {
		t.Fatalf("GetPrivacyMask(map) = (%+v, %v)", pm, err)
	}

	// 2. Toggle-only SkipRegions writes cover.enabled without touching regions.
	if err := cl.SetPrivacyMask(ctx, 0, PrivacyMaskConfig{Enabled: false, SkipRegions: true}); err != nil {
		t.Fatalf("SetPrivacyMask(SkipRegions): %v", err)
	}
	pmOff, err := cl.GetPrivacyMask(ctx, 0)
	if err != nil || pmOff.Enabled || len(pmOff.Regions) != 1 {
		t.Fatalf("expected disabled with 1 preserved region, got %+v err=%v", pmOff, err)
	}

	// 3. Full region update falls back to set(enabled) + do(del_regions) + do(add_regions).
	err = cl.SetPrivacyMask(ctx, 0, PrivacyMaskConfig{
		Enabled:       true,
		PrevRegionIDs: []string{"region_info_1"},
		Regions: []PrivacyRegion{
			{ID: "1", X: 500, Y: 600, Width: 2000, Height: 1500},
			{ID: "2", X: 5000, Y: 5000, Width: 2500, Height: 2000},
		},
	})
	if err != nil {
		t.Fatalf("SetPrivacyMask(fallback del/add): %v", err)
	}
	pm2, err := cl.GetPrivacyMask(ctx, 0)
	if err != nil || !pm2.Enabled || len(pm2.Regions) != 2 {
		t.Fatalf("GetPrivacyMask after del/add = (%+v, %v)", pm2, err)
	}
	mu.Lock()
	dc, ac, delIDs, tog := delCalls, addCalls, append([]string(nil), lastDelIDs...), toggleOnlySets
	mu.Unlock()
	if dc != 1 || ac != 1 || len(delIDs) != 1 || delIDs[0] != "region_info_1" || tog < 2 {
		t.Fatalf("unexpected fallback counters: del=%d add=%d delIDs=%v tog=%d", dc, ac, delIDs, tog)
	}

	// 4. Clearing all regions runs del_regions with 0 add_regions.
	if err := cl.SetPrivacyMask(ctx, 0, PrivacyMaskConfig{Enabled: false, PrevRegionIDs: []string{"1", "2"}, Regions: nil}); err != nil {
		t.Fatalf("SetPrivacyMask(clear): %v", err)
	}
	pmCleared, err := cl.GetPrivacyMask(ctx, 0)
	if err != nil || pmCleared.Enabled || len(pmCleared.Regions) != 0 {
		t.Fatalf("GetPrivacyMask after clear = (%+v, %v)", pmCleared, err)
	}
}
