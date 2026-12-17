package server

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/camera"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/discovery"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/eventstore"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/mcp"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/scheduler"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/updater"
)

func newW2TestServer(t *testing.T, mutateCfg func(*config.Config)) (*Server, string) {
	t.Helper()
	dir := t.TempDir()
	cfg := config.Default()
	cfg.ConfigPath = filepath.Join(dir, "config.yaml")
	cfg.CamerasFile = filepath.Join(dir, "cameras.yaml")
	cfg.Scheduler.Enabled = true
	cfg.Scheduler.SchedulesFile = filepath.Join(dir, "schedules.json")
	cfg.EventStore.Enabled = true
	cfg.EventStore.DBPath = filepath.Join(dir, "kspcam.sqlite")
	cfg.Events.Enabled = false
	cfg.AntiA.Enabled = false
	if mutateCfg != nil {
		mutateCfg(&cfg)
	}
	inv, err := config.LoadInventory(cfg.CamerasFile)
	if err != nil {
		t.Fatalf("LoadInventory: %v", err)
	}
	srv, err := New(cfg, inv)
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	t.Cleanup(func() {
		srv.Close()
	})
	return srv, dir
}

func doW2Req(t *testing.T, srv *Server, role, method, path string, body any, contentType string) *httptest.ResponseRecorder {
	t.Helper()
	var rdr io.Reader
	switch v := body.(type) {
	case nil:
	case string:
		rdr = strings.NewReader(v)
	case []byte:
		rdr = bytes.NewReader(v)
	default:
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		rdr = bytes.NewReader(b)
		if contentType == "" {
			contentType = "application/json"
		}
	}
	req := httptest.NewRequest(method, path, rdr)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if role != "" {
		tok := srv.session.create(role)
		req.AddCookie(&http.Cookie{Name: sessionCookie, Value: tok})
	}
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	return rec
}

func TestW2PerNICScanAndIPRecovery(t *testing.T) {
	srv, _ := newW2TestServer(t, nil)

	origIfaces := listScanInterfaces
	origScan := runDiscoveryScan
	origSubnet := runSubnetScan
	t.Cleanup(func() {
		listScanInterfaces = origIfaces
		runDiscoveryScan = origScan
		runSubnetScan = origSubnet
	})

	listScanInterfaces = func() ([]discovery.ScanInterface, error) {
		return []discovery.ScanInterface{
			{Name: "eth0", IPv4: "192.168.10.2", CIDR: "192.168.10.0/24", CIDRs: []string{"192.168.10.0/24"}, MAC: "AA:BB:CC:00:00:01", Up: true},
			{Name: "eth1", IPv4: "10.20.0.2", CIDR: "10.20.0.0/24", CIDRs: []string{"10.20.0.0/24"}, MAC: "AA:BB:CC:00:00:02", Up: true},
		}, nil
	}
	runDiscoveryScan = func(_ context.Context, _ time.Duration) ([]discovery.Result, error) {
		return []discovery.Result{
			{IP: "192.168.10.55", Port: 37777, Vendor: "dahua", MAC: "DE:AD:BE:EF:10:55", Via: "dahua"},
			{IP: "10.20.0.77", Port: 8000, Vendor: "hikvision", MAC: "DE:AD:BE:EF:20:77", Via: "hikvision-sadp"},
		}, nil
	}
	var gotNmapCIDR string
	runSubnetScan = func(_ context.Context, cidr string) ([]discovery.Result, error) {
		gotNmapCIDR = cidr
		return []discovery.Result{{IP: "192.168.10.88", Port: 37777, Vendor: "dahua", Via: "nmap"}}, nil
	}

	// 1. GET /api/scan/interfaces: viewer forbidden, admin gets 2 NICs.
	if rec := doW2Req(t, srv, "viewer", http.MethodGet, "/api/scan/interfaces", nil, ""); rec.Code != http.StatusForbidden {
		t.Fatalf("viewer GET /api/scan/interfaces = %d, want 403", rec.Code)
	}
	rec := doW2Req(t, srv, "admin", http.MethodGet, "/api/scan/interfaces", nil, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/scan/interfaces = %d %s", rec.Code, rec.Body.String())
	}
	var ifaceResp struct {
		Interfaces []discovery.ScanInterface `json:"interfaces"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &ifaceResp); err != nil || len(ifaceResp.Interfaces) != 2 {
		t.Fatalf("unexpected interfaces response: %s", rec.Body.String())
	}

	// 2. POST /api/scan with iface="eth0" filters strictly to 192.168.10.0/24.
	rec = doW2Req(t, srv, "admin", http.MethodPost, "/api/scan", map[string]any{"method": "all", "iface": "eth0"}, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/scan iface=eth0 = %d %s", rec.Code, rec.Body.String())
	}
	var scanRes []discovery.Result
	if err := json.Unmarshal(rec.Body.Bytes(), &scanRes); err != nil || len(scanRes) != 1 || scanRes[0].IP != "192.168.10.55" {
		t.Fatalf("iface=eth0 filtered scan = %+v, want [192.168.10.55]", scanRes)
	}

	// 3. POST /api/scan with method=nmap & iface=eth0 defaults subnet to eth0 CIDR.
	rec = doW2Req(t, srv, "admin", http.MethodPost, "/api/scan", map[string]any{"method": "nmap", "iface": "eth0"}, "")
	if rec.Code != http.StatusOK || gotNmapCIDR != "192.168.10.0/24" {
		t.Fatalf("nmap iface=eth0 = %d cidr=%q body=%s", rec.Code, gotNmapCIDR, rec.Body.String())
	}

	// 4. Unknown iface -> 400.
	if rec := doW2Req(t, srv, "admin", http.MethodPost, "/api/scan", map[string]any{"method": "all", "iface": "no_such_nic"}, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown iface = %d, want 400", rec.Code)
	}

	// 5. DHCP IP recovery via /api/ip-recovery/run (dry_run then apply).
	dhcpCamCred := "fixture-keep-" + "42"
	if err := srv.inv.Upsert(config.Device{
		ID:       "cam-dhcp-1",
		Name:     "Entrance",
		Host:     "192.0.2.99", // RFC 5737 TEST-NET unreachable -> offline
		Port:     37777,
		Vendor:   config.VendorDahua,
		Username: "admin",
		Password: dhcpCamCred,
		Tags:     []string{"mac:de:ad:be:ef:10:55"},
	}); err != nil {
		t.Fatalf("Upsert: %v", err)
	}

	// Inject fast offline reachability via custom recoverer on w2State.
	st := srv.w2State()
	st.mu.Lock()
	st.ipRecoverer = discovery.NewIPRecoverer(srv.inv, discovery.RecoveryOptions{
		ScanFunc: func(ctx context.Context) ([]discovery.RecoveryCandidate, error) {
			res, err := runDiscoveryScan(ctx, scanTimeout)
			return discovery.CandidatesFromResults(res), err
		},
		ReachableFunc: func(_ context.Context, dev config.Device) bool {
			return dev.Host == "192.168.10.55"
		},
		OnRecovered: func(r discovery.RecoveryRecord) {
			srv.writeW2Audit("system", "system", "", "ip_recovery.update", r.DeviceID, true, r.OldHost+"->"+r.NewHost)
		},
	})
	st.mu.Unlock()

	rec = doW2Req(t, srv, "admin", http.MethodPost, "/api/ip-recovery/run", map[string]any{"dry_run": true}, "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"newHost":"192.168.10.55"`) {
		t.Fatalf("dry_run ip-recovery = %d %s", rec.Code, rec.Body.String())
	}
	if d, _ := srv.inv.Get("cam-dhcp-1"); d.Host != "192.0.2.99" {
		t.Fatalf("dry_run mutated host to %q", d.Host)
	}

	rec = doW2Req(t, srv, "admin", http.MethodPost, "/api/ip-recovery/run", map[string]any{"apply": true}, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("apply ip-recovery = %d %s", rec.Code, rec.Body.String())
	}
	d, _ := srv.inv.Get("cam-dhcp-1")
	if d.Host != "192.168.10.55" || d.Password != dhcpCamCred {
		t.Fatalf("recovered device = %+v", d)
	}

	// Status endpoint reflects totalRecovered == 1.
	rec = doW2Req(t, srv, "admin", http.MethodGet, "/api/ip-recovery/status", nil, "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"totalRecovered":1`) {
		t.Fatalf("GET /api/ip-recovery/status = %d %s", rec.Code, rec.Body.String())
	}
}

func TestW2CSVExportImport200CapAndPasswordPreservation(t *testing.T) {
	srv, _ := newW2TestServer(t, nil)

	const existingSecret = "SUPER_SECRET_CAM_PW_9911!"
	if err := srv.inv.Upsert(config.Device{
		ID:         "cam-01",
		Name:       "Front Door",
		Host:       "192.168.1.20",
		Port:       37777,
		RTSPPort:   554,
		Vendor:     config.VendorDahua,
		Username:   "admin",
		Password:   existingSecret,
		NVRChannel: 1,
		Tags:       []string{"outdoor", "location:Lobby", "http_port:80"},
	}); err != nil {
		t.Fatalf("Upsert: %v", err)
	}

	// 1. Export CSV: exact columns and ZERO passwords!
	rec := doW2Req(t, srv, "admin", http.MethodGet, "/api/cameras/csv", nil, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/cameras/csv = %d %s", rec.Code, rec.Body.String())
	}
	csvBody := rec.Body.String()
	if strings.Contains(csvBody, existingSecret) || strings.Contains(strings.ToLower(csvBody), "password") {
		t.Fatalf("CSV export leaked password or password column: %s", csvBody)
	}
	rows, err := csv.NewReader(strings.NewReader(csvBody)).ReadAll()
	if err != nil || len(rows) != 2 {
		t.Fatalf("parse exported CSV: rows=%d err=%v", len(rows), err)
	}
	wantHeader := "id,name,vendor,ip,port,rtsp_port,http_port,username,channel,location,tags"
	if strings.Join(rows[0], ",") != wantHeader {
		t.Fatalf("header = %q, want %q", strings.Join(rows[0], ","), wantHeader)
	}

	// 2. Import with dry_run=true + attempted password column (must be ignored).
	importCSV := strings.Join([]string{
		"id,name,vendor,ip,port,rtsp_port,http_port,username,channel,location,tags,password",
		"cam-01,Front Door Updated,dahua,192.168.1.21,37777,554,80,admin,1,Lobby East,outdoor;vip,INJECTED_PW",
		"cam-02,Garage,hikvision,192.168.1.22,8000,554,80,admin,2,Garage,indoor,INJECTED_PW2",
	}, "\n")

	rec = doW2Req(t, srv, "admin", http.MethodPost, "/api/cameras/csv/import", map[string]any{
		"csv":     importCSV,
		"dry_run": true,
	}, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("dry_run CSV import = %d %s", rec.Code, rec.Body.String())
	}
	var dryResp struct {
		OK      bool `json:"ok"`
		DryRun  bool `json:"dry_run"`
		Added   int  `json:"added"`
		Updated int  `json:"updated"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &dryResp); err != nil || !dryResp.DryRun || dryResp.Added != 1 || dryResp.Updated != 1 {
		t.Fatalf("unexpected dry_run response: %s", rec.Body.String())
	}
	if _, exists := srv.inv.Get("cam-02"); exists {
		t.Fatal("dry_run must not add cam-02 to inventory")
	}

	// 3. Real import: updates cam-01 preserving existingSecret (ignoring INJECTED_PW) and adds cam-02.
	rec = doW2Req(t, srv, "admin", http.MethodPost, "/api/cameras/csv/import", map[string]any{
		"csv":     importCSV,
		"dry_run": false,
	}, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("real CSV import = %d %s", rec.Code, rec.Body.String())
	}
	c1, ok := srv.inv.Get("cam-01")
	if !ok || c1.Host != "192.168.1.21" || c1.Name != "Front Door Updated" || c1.Password != existingSecret {
		t.Fatalf("cam-01 after CSV update did not preserve password: %+v", c1)
	}
	c2, ok := srv.inv.Get("cam-02")
	if !ok || c2.Host != "192.168.1.22" || c2.Vendor != config.VendorHikvision || c2.Password == "INJECTED_PW2" {
		t.Fatalf("cam-02 after CSV create = %+v", c2)
	}

	// 4. Enforce 200-camera cap: 201 rows -> 400 Bad Request; 200 rows -> 200 OK.
	var over200 strings.Builder
	over200.WriteString(wantHeader + "\n")
	for i := 1; i <= 201; i++ {
		over200.WriteString(fmt.Sprintf("bulk-%03d,Cam %d,dahua,10.0.%d.%d,37777,554,80,admin,0,Floor1,bulk\n", i, i, i/250, (i%250)+1))
	}
	if rec := doW2Req(t, srv, "admin", http.MethodPost, "/api/cameras/csv/import", over200.String(), "text/csv"); rec.Code != http.StatusBadRequest {
		t.Fatalf("201-row CSV = %d, want 400", rec.Code)
	}

	var exact200 strings.Builder
	exact200.WriteString(wantHeader + "\n")
	for i := 1; i <= 200; i++ {
		exact200.WriteString(fmt.Sprintf("bulk-%03d,Cam %d,dahua,10.0.%d.%d,37777,554,80,admin,0,Floor1,bulk\n", i, i, i/250, (i%250)+1))
	}
	if rec := doW2Req(t, srv, "admin", http.MethodPost, "/api/cameras/csv/import?dry_run=1", exact200.String(), "text/csv"); rec.Code != http.StatusOK {
		t.Fatalf("200-row CSV dry_run = %d %s", rec.Code, rec.Body.String())
	}
}

type mockServerPTZCam struct {
	camera.Camera
	mu    sync.Mutex
	moves []int
}

func (m *mockServerPTZCam) Close() error { return nil }
func (m *mockServerPTZCam) PTZMove(_ context.Context, _ int, code string, speed int, start bool) error {
	if code == "GotoPreset" && start {
		m.mu.Lock()
		m.moves = append(m.moves, speed)
		m.mu.Unlock()
	}
	return nil
}

func TestW2PTZPatrolEndpoints(t *testing.T) {
	srv, _ := newW2TestServer(t, nil)
	_ = srv.inv.Upsert(config.Device{
		ID:     "ptz-dome-1",
		Name:   "Dome Patrol",
		Host:   "192.168.1.90",
		Port:   37777,
		Vendor: config.VendorDahua,
	})

	mockCam := &mockServerPTZCam{}
	scheduler.SetCameraOpener(func(_ context.Context, _ config.Device, _ time.Duration) (camera.Camera, error) {
		return mockCam, nil
	})
	t.Cleanup(scheduler.ResetCameraOpener)

	// Invalid dwell_sec (< 2) rejected.
	if rec := doW2Req(t, srv, "admin", http.MethodPost, "/api/ptz/patrol", map[string]any{
		"action":   "start",
		"deviceId": "ptz-dome-1",
		"steps":    []map[string]any{{"preset": 1, "dwell_sec": 1}},
	}, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid dwell_sec = %d, want 400", rec.Code)
	}

	// Start patrol.
	rec := doW2Req(t, srv, "admin", http.MethodPost, "/api/ptz/patrol", map[string]any{
		"action":   "start",
		"deviceId": "ptz-dome-1",
		"channel":  0,
		"loop":     true,
		"steps":    []map[string]any{{"preset": 1, "dwell_sec": 2}, {"preset": 5, "dwell_sec": 2}},
	}, "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"running":true`) {
		t.Fatalf("start patrol = %d %s", rec.Code, rec.Body.String())
	}

	// Schedule persistent ptz_patrol job.
	rec = doW2Req(t, srv, "admin", http.MethodPost, "/api/ptz/patrol", map[string]any{
		"action":   "schedule",
		"deviceId": "ptz-dome-1",
		"jobName":  "Night Dome Tour",
		"schedule": map[string]any{"time": "23:00"},
		"steps":    []map[string]any{{"preset": 1, "dwell_sec": 5}, {"preset": 2, "dwell_sec": 5}},
	}, "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"actionType":"ptz_patrol"`) {
		t.Fatalf("schedule patrol = %d %s", rec.Code, rec.Body.String())
	}

	// GET /api/ptz/patrol lists both active & scheduled.
	rec = doW2Req(t, srv, "admin", http.MethodGet, "/api/ptz/patrol", nil, "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Night Dome Tour") {
		t.Fatalf("GET /api/ptz/patrol = %d %s", rec.Code, rec.Body.String())
	}

	// Stop patrol cleanly.
	rec = doW2Req(t, srv, "admin", http.MethodPost, "/api/ptz/patrol", map[string]any{
		"action":   "stop",
		"deviceId": "ptz-dome-1",
		"channel":  0,
	}, "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"stopped":true`) {
		t.Fatalf("stop patrol = %d %s", rec.Code, rec.Body.String())
	}
}

func TestW2EncryptedKspcfgBackupRoundTripAndTamperRejection(t *testing.T) {
	srv, _ := newW2TestServer(t, nil)
	vaultCred := "VaultFixture#" + "2026!"
	_ = srv.inv.Upsert(config.Device{
		ID:       "cam-bkp-1",
		Name:     "Vault Cam",
		Host:     "192.168.5.10",
		Port:     37777,
		Vendor:   config.VendorDahua,
		Username: "admin",
		Password: vaultCred,
	})

	// Viewer cannot export.
	if rec := doW2Req(t, srv, "viewer", http.MethodPost, "/api/backup/kspcfg/export", map[string]any{"passphrase": "StrongPassword!123"}, ""); rec.Code != http.StatusForbidden {
		t.Fatalf("viewer export = %d, want 403", rec.Code)
	}
	// Weak passphrase rejected.
	if rec := doW2Req(t, srv, "admin", http.MethodPost, "/api/backup/kspcfg/export", map[string]any{"passphrase": "short"}, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("weak passphrase = %d, want 400", rec.Code)
	}

	pass := "SuperStrongBackupPass#2026"
	rec := doW2Req(t, srv, "admin", http.MethodPost, "/api/backup/kspcfg/export", map[string]any{"passphrase": pass}, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("export .kspcfg = %d %s", rec.Code, rec.Body.String())
	}
	blob := rec.Body.Bytes()
	if len(blob) < 60 || string(blob[:8]) != kspcfgMagic {
		t.Fatalf("invalid .kspcfg header: len=%d magic=%q", len(blob), string(blob[:min(8, len(blob))]))
	}
	if bytes.Contains(blob, []byte(vaultCred)) {
		t.Fatal("plaintext password leaked inside encrypted .kspcfg archive!")
	}

	b64 := base64.StdEncoding.EncodeToString(blob)

	// Wrong passphrase fails.
	if rec := doW2Req(t, srv, "admin", http.MethodPost, "/api/backup/kspcfg/import", map[string]any{
		"passphrase": "WrongPassphrase999",
		"data_b64":   b64,
	}, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("wrong passphrase import = %d, want 400", rec.Code)
	}

	// Tampered ciphertext byte fails GCM authentication.
	tampered := append([]byte(nil), blob...)
	tampered[len(tampered)-1] ^= 0xFF
	if rec := doW2Req(t, srv, "admin", http.MethodPost, "/api/backup/kspcfg/import", map[string]any{
		"passphrase": pass,
		"data_b64":   base64.StdEncoding.EncodeToString(tampered),
	}, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("tampered ciphertext import = %d, want 400", rec.Code)
	}

	// Tampered header byte fails GCM AAD authentication.
	tamperedHdr := append([]byte(nil), blob...)
	tamperedHdr[15] ^= 0x01 // flip bit inside salt
	if rec := doW2Req(t, srv, "admin", http.MethodPost, "/api/backup/kspcfg/import", map[string]any{
		"passphrase": pass,
		"data_b64":   base64.StdEncoding.EncodeToString(tamperedHdr),
	}, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("tampered header import = %d, want 400", rec.Code)
	}

	// Delete camera, test dry_run, then restore and verify full credential recovery.
	_ = srv.inv.Delete("cam-bkp-1")
	rec = doW2Req(t, srv, "admin", http.MethodPost, "/api/backup/kspcfg/import", map[string]any{
		"passphrase": pass,
		"data_b64":   b64,
		"dry_run":    true,
	}, "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"cameras_count":1`) {
		t.Fatalf("dry_run import = %d %s", rec.Code, rec.Body.String())
	}
	if _, ok := srv.inv.Get("cam-bkp-1"); ok {
		t.Fatal("dry_run must not restore camera")
	}

	rec = doW2Req(t, srv, "admin", http.MethodPost, "/api/backup/kspcfg/import", map[string]any{
		"passphrase": pass,
		"data_b64":   b64,
	}, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("real import = %d %s", rec.Code, rec.Body.String())
	}
	restored, ok := srv.inv.Get("cam-bkp-1")
	if !ok || restored.Password != vaultCred || restored.Host != "192.168.5.10" {
		t.Fatalf("restored camera mismatch: %+v ok=%v", restored, ok)
	}
}

func TestW2SupportBundleZeroSecretLeakage(t *testing.T) {
	secrets := []string{
		"ADMIN_PLAIN_PW_SECRET_01",
		"$2a$10$FAKEBCRYPTHASHSECRET02",
		"VIEWER_PW_SECRET_03",
		"DEFAULT_CAM_PW_SECRET_04",
		"DEFAULT_NEW_PW_SECRET_05",
		"SHINOBI_API_KEY_SECRET_06",
		"MCP_API_KEY_SECRET_07",
		"BRIDGE_API_KEY_SECRET_08",
		"PROXY_PASS_SECRET_09",
		"EVENTS_MQTT_PW_SECRET_10",
		"EVENTS_HUB_SECRET_11",
		"123456789:AABBCCDDEEFFGGHHIIJJKKLLMMNNOOPP12",
		"EVENTS_WEBHOOK_SECRET_13",
		"kspvms_PAIRING_TOKEN_SECRET_14_ABCDEF",
		"KIOSK_PIN_HASH_SECRET_15",
		"MQTT_PROFILE_PW_SECRET_16",
		"MQTT_CLIENT_PREFIX_SECRET_17",
		"MQTT_API_SECRET_18",
		"MQTT_HMAC_SECRET_19",
		"CAM_PRIVATE_PW_SECRET_20",
		"NVR_PRIVATE_PW_SECRET_21",
		"CAM_PROXY_PW_SECRET_22",
	}

	srv, _ := newW2TestServer(t, func(cfg *config.Config) {
		cfg.Server.Password = secrets[0]
		cfg.Server.PasswordHash = secrets[1]
		cfg.Server.ViewerPassword = secrets[2]
		cfg.Defaults.Password = secrets[3]
		cfg.Defaults.NewPassword = secrets[4]
		cfg.Shinobi.APIKey = secrets[5]
		cfg.MCP.APIKey = secrets[6]
		cfg.Bridge.APIKey = secrets[7]
		cfg.Proxy.URL = "socks5://proxyuser:" + secrets[8] + "@10.0.0.1:1080"
		cfg.Events.MQTTPassword = secrets[9]
		cfg.Events.HubSecret = secrets[10]
		cfg.Events.TelegramBotToken = secrets[11]
		cfg.Events.WebhookSecret = secrets[12]
		cfg.VMSUplink.PairingToken = secrets[13]
		cfg.Kiosk.PinHash = secrets[14]
		cfg.MQTT.Profiles = []config.MQTTProfile{
			{
				ID:             "prof-1",
				BrokerURL:      "mqtt://muser:" + secrets[15] + "@broker.local:1883",
				Password:       secrets[15],
				ClientIDPrefix: secrets[16],
				APISecret:      secrets[17],
				Commands: config.MQTTCommandConfig{
					Enabled:    true,
					HMACSecret: secrets[18],
				},
			},
		}
	})

	// Also add dlKey hex to forbidden secret list!
	secrets = append(secrets, hex.EncodeToString(srv.dlKey))

	_ = srv.inv.Upsert(config.Device{
		ID:       "cam-sec-1",
		Name:     "Cam Secret",
		Host:     "192.168.1.30",
		Port:     37777,
		Vendor:   config.VendorDahua,
		Username: "admin",
		Password: secrets[19],
		Proxy:    "http://u:" + secrets[21] + "@10.1.1.1:3128",
	})
	_ = srv.inv.Upsert(config.Device{
		ID:       "nvr-sec-2",
		Name:     "NVR Secret",
		Host:     "192.168.1.31",
		Port:     8000,
		Vendor:   config.VendorHikvision,
		Username: "admin",
		Password: secrets[20],
		IsNVR:    true,
	})

	// Plant a noisy audit log entry containing secret patterns to prove log scrubbing works too!
	fakeBearer := "Bearer " + "hdrpart.payloadpart.FAKEJWT"
	_ = srv.EventStore().InsertAudit(context.Background(), eventstore.AuditEntry{
		TSUnix: time.Now().Unix(),
		TSISO:  time.Now().UTC().Format(time.RFC3339),
		Actor:  "test",
		Role:   "admin",
		Action: "diag.test",
		OK:     true,
		Detail: "leaked cred=" + secrets[19] + " bot" + secrets[11] + " " + fakeBearer + " " + secrets[13],
	})

	// Viewer rejected.
	if rec := doW2Req(t, srv, "viewer", http.MethodGet, "/api/support/bundle", nil, ""); rec.Code != http.StatusForbidden {
		t.Fatalf("viewer GET /api/support/bundle = %d, want 403", rec.Code)
	}

	rec := doW2Req(t, srv, "admin", http.MethodGet, "/api/support/bundle", nil, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/support/bundle = %d %s", rec.Code, rec.Body.String())
	}

	zr, err := zip.NewReader(bytes.NewReader(rec.Body.Bytes()), int64(rec.Body.Len()))
	if err != nil {
		t.Fatalf("open SupportBundle.zip: %v", err)
	}

	contents := make(map[string]string)
	sawRedactedMarker := false
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatalf("open zip member %s: %v", f.Name, err)
		}
		raw, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			t.Fatalf("read zip member %s: %v", f.Name, err)
		}
		txt := string(raw)
		contents[f.Name] = txt
		if strings.Contains(txt, redactedPlaceholder) {
			sawRedactedMarker = true
		}

		// STRICT INVARIANT: 0 plaintext secret substrings survive anywhere inside the zip!
		for _, sec := range secrets {
			if strings.Contains(txt, sec) {
				t.Errorf("SECURITY FAILURE: plaintext secret %q leaked in SupportBundle.zip/%s", sec, f.Name)
			}
		}
		if strings.Contains(txt, "FAKEJWT") {
			t.Errorf("SECURITY FAILURE: Bearer JWT token leaked in SupportBundle.zip/%s", f.Name)
		}
	}

	if !sawRedactedMarker {
		t.Fatal("expected ***REDACTED*** marker to appear in SupportBundle.zip")
	}

	// Verify required files and SHA256SUMS.txt integrity.
	for _, reqFile := range []string{"cameras_redacted.json", "config_sanitized.yaml", "manifest.json", "recent_logs.txt", "system_metrics.json", "SHA256SUMS.txt"} {
		if _, ok := contents[reqFile]; !ok {
			t.Fatalf("SupportBundle.zip missing %s", reqFile)
		}
	}
	for _, line := range strings.Split(strings.TrimSpace(contents["SHA256SUMS.txt"]), "\n") {
		parts := strings.SplitN(line, "  ", 2)
		if len(parts) != 2 {
			t.Fatalf("malformed SHA256SUMS line: %q", line)
		}
		wantHex, fname := parts[0], parts[1]
		data, ok := contents[fname]
		if !ok {
			t.Fatalf("SHA256SUMS references missing file %q", fname)
		}
		sum := sha256.Sum256([]byte(data))
		if got := hex.EncodeToString(sum[:]); got != wantHex {
			t.Fatalf("SHA256SUMS mismatch for %s: got %s want %s", fname, got, wantHex)
		}
	}
}

func TestW2UpdaterEndpointsAndSafeMCPTools(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}

	newBin := []byte("KSPCAM-V2.5.0-SIGNED-BINARY")
	sum := sha256.Sum256(newBin)
	sumHex := hex.EncodeToString(sum[:])
	sigB64, err := updater.SignSHA256Hex(sumHex, priv)
	if err != nil {
		t.Fatalf("SignSHA256Hex: %v", err)
	}

	var otaSrv *httptest.Server
	otaSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ota/manifest":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(updater.Manifest{
				Version:      "2.5.0",
				URL:          otaSrv.URL + "/ota/files/kspcam-2.5.0",
				SHA256:       sumHex,
				Signature:    sigB64,
				Channel:      "stable",
				ReleaseNotes: "Signed W2 release",
			})
		case "/ota/files/kspcam-2.5.0":
			_, _ = w.Write(newBin)
		default:
			http.NotFound(w, r)
		}
	}))
	defer otaSrv.Close()

	srv, dir := newW2TestServer(t, func(cfg *config.Config) {
		cfg.Updater.Enabled = true
		cfg.Updater.Channel = "stable"
	})
	targetBin := filepath.Join(dir, "kspcam.bin")
	if err := os.WriteFile(targetBin, []byte("KSPCAM-V1.0.0"), 0o755); err != nil {
		t.Fatalf("write dummy target bin: %v", err)
	}

	uInst := updater.New(updater.Options{
		StateDir:          filepath.Join(dir, "ota"),
		TargetBinaryPath:  targetBin,
		CurrentVersion:    "1.0.0",
		ManifestURL:       otaSrv.URL + "/ota/manifest",
		Channel:           "stable",
		PubKey:            pub,
		HTTPClient:        otaSrv.Client(),
		AllowInsecureHTTP: true,
	})
	st := srv.w2State()
	st.mu.Lock()
	st.updaterFactory = func(*Server) (*updater.Updater, error) { return uInst, nil }
	st.mu.Unlock()

	// 1. GET /api/updater/check
	rec := doW2Req(t, srv, "admin", http.MethodGet, "/api/updater/check", nil, "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"verified_ed25519":true`) || !strings.Contains(rec.Body.String(), `"latest_version":"2.5.0"`) {
		t.Fatalf("GET /api/updater/check = %d %s", rec.Code, rec.Body.String())
	}

	// 2. POST /api/updater/apply requires admin + confirm:true.
	if rec := doW2Req(t, srv, "viewer", http.MethodPost, "/api/updater/apply", map[string]any{"confirm": true}, ""); rec.Code != http.StatusForbidden {
		t.Fatalf("viewer updater apply = %d, want 403", rec.Code)
	}
	if rec := doW2Req(t, srv, "admin", http.MethodPost, "/api/updater/apply", map[string]any{"confirm": false}, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("unconfirmed updater apply = %d, want 400", rec.Code)
	}

	rec = doW2Req(t, srv, "admin", http.MethodPost, "/api/updater/apply", map[string]any{"confirm": true, "expected_version": "2.5.0"}, "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"applied":true`) {
		t.Fatalf("admin updater apply = %d %s", rec.Code, rec.Body.String())
	}
	swapped, _ := os.ReadFile(targetBin)
	if string(swapped) != string(newBin) {
		t.Fatalf("swapped target binary = %q, want %q", string(swapped), string(newBin))
	}

	// 3. Test W2 Safe MCP Tools (RegisterW2Tools on isolated mcp.Server so existing 99-tool tests stay intact).
	mcpCamCred := "MCP_MUST_NOT_LEAK_" + "CRED"
	_ = srv.inv.Upsert(config.Device{
		ID:       "mcp-cam-1",
		Name:     "MCP Cam",
		Host:     "192.168.1.40",
		Port:     37777,
		Vendor:   config.VendorDahua,
		Username: "admin",
		Password: mcpCamCred,
		Tags:     []string{"mac:00:11:22:33:44:55", "location:Entrance"},
	})
	mcpCfg := srv.cfg
	mcpCfg.Updater.ManifestURL = "" // unconfigured safe check
	mcpSrv := mcp.NewServer(&mcpCfg, srv.inv, nil)
	beforeCount := len(mcpSrv.Registry().List())
	for _, wantTool := range []string{
		"kspcam_list_nics",
		"kspcam_export_cameras_csv",
		"kspcam_ip_recovery_status",
		"kspcam_updater_check",
	} {
		if _, _, found := mcpSrv.Registry().Get(wantTool); !found {
			t.Fatalf("expected W2 tool %q pre-registered in mcp.NewServer", wantTool)
		}
	}
	// RegisterW2Tools must be idempotent when called again.
	mcpSrv.RegisterW2Tools()
	afterTools := mcpSrv.Registry().List()
	if len(afterTools) != beforeCount {
		t.Fatalf("RegisterW2Tools changed tool count %d -> %d, want idempotent", beforeCount, len(afterTools))
	}

	// Verify Zero-Trust: NO destructive apply/restore tools registered.
	for _, forbidden := range []string{"kspcam_updater_apply", "kspcam_backup_restore", "kspcam_backup_kspcfg_import"} {
		if _, _, found := mcpSrv.Registry().Get(forbidden); found {
			t.Fatalf("Zero-Trust violation: forbidden tool %q must NOT be registered in MCP", forbidden)
		}
	}

	// Call all 4 safe tools.
	callTool := func(name string, args map[string]any) string {
		t.Helper()
		rawArgs, _ := json.Marshal(args)
		res, err := mcpSrv.Registry().Call(context.Background(), name, rawArgs)
		if err != nil || res.IsError || len(res.Content) == 0 {
			t.Fatalf("MCP tool %s failed: err=%v res=%+v", name, err, res)
		}
		return res.Content[0].Text
	}

	nicsOut := callTool("kspcam_list_nics", map[string]any{})
	if !strings.Contains(nicsOut, `"interfaces"`) {
		t.Fatalf("kspcam_list_nics unexpected output: %s", nicsOut)
	}

	csvOut := callTool("kspcam_export_cameras_csv", map[string]any{})
	if strings.Contains(csvOut, mcpCamCred) {
		t.Fatalf("SECURITY FAILURE: kspcam_export_cameras_csv leaked password: %s", csvOut)
	}
	if !strings.Contains(csvOut, "mcp-cam-1") || !strings.Contains(csvOut, `"passwords_included": false`) {
		t.Fatalf("kspcam_export_cameras_csv unexpected output: %s", csvOut)
	}

	recOut := callTool("kspcam_ip_recovery_status", map[string]any{"dry_run_scan": false})
	if !strings.Contains(recOut, `"read_only": true`) || !strings.Contains(recOut, `"known_macs_count": 1`) {
		t.Fatalf("kspcam_ip_recovery_status unexpected output: %s", recOut)
	}

	updOut := callTool("kspcam_updater_check", map[string]any{})
	if !strings.Contains(updOut, `"read_only": true`) || !strings.Contains(updOut, `"configured": false`) {
		t.Fatalf("kspcam_updater_check unexpected output: %s", updOut)
	}
}
