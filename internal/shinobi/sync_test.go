package shinobi_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/shinobi"
)

func TestBuildMonitorConfigGoldenSOPDetails(t *testing.T) {
	client := shinobi.NewClient("http://127.0.0.1:8080", "test_api_key", "test_group_key")

	dev := config.Device{
		ID:       "192.168.1.101:37777",
		Name:     "Camera 01",
		Host:     "192.168.1.101",
		Port:     37777,
		Vendor:   config.VendorDahua,
		Username: "admin",
		Password: "secret",
	}

	cfg := client.BuildMonitorConfig(dev)

	wantCustRecord := "-tag:v hvc1 -segment_format_options movflags=+faststart"
	if cfg.Details.CustRecord != wantCustRecord {
		t.Fatalf("CustRecord = %q, want %q", cfg.Details.CustRecord, wantCustRecord)
	}
	if cfg.Details.WallClockTimestampIgnore != "0" {
		t.Fatalf("WallClockTimestampIgnore = %q, want %q", cfg.Details.WallClockTimestampIgnore, "0")
	}

	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("json.Marshal(cfg) failed: %v", err)
	}

	var parsed struct {
		Mid     string         `json:"mid"`
		Details map[string]any `json:"details"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("json.Unmarshal failed: %v", err)
	}

	if parsed.Mid != "camera01" {
		t.Errorf("mid = %q, want %q", parsed.Mid, "camera01")
	}

	if got, ok := parsed.Details["cust_record"].(string); !ok || got != wantCustRecord {
		t.Errorf("details.cust_record = %v, want %q", parsed.Details["cust_record"], wantCustRecord)
	}
	if got, ok := parsed.Details["wall_clock_timestamp_ignore"].(string); !ok || got != "0" {
		t.Errorf("details.wall_clock_timestamp_ignore = %v, want %q", parsed.Details["wall_clock_timestamp_ignore"], "0")
	}
	if got, ok := parsed.Details["snap"].(string); !ok || got != "0" {
		t.Errorf("details.snap = %v, want %q", parsed.Details["snap"], "0")
	}
	if got, exists := parsed.Details["input_maps"]; !exists {
		t.Errorf("details.input_maps missing from JSON")
	} else if gotStr, ok := got.(string); !ok || gotStr != "" {
		t.Errorf("details.input_maps = %#v, want empty string", got)
	}

	choicesRaw, ok := parsed.Details["input_map_choices"].(map[string]any)
	if !ok || choicesRaw == nil {
		t.Fatalf("details.input_map_choices missing or not an object: %#v", parsed.Details["input_map_choices"])
	}

	requiredKeys := []string{
		"stream",
		"snap",
		"record",
		"record_timelapse",
		"detector",
		"detector_object",
		"detector_sip_buffer",
	}
	for _, k := range requiredKeys {
		val, exists := choicesRaw[k]
		if !exists {
			t.Errorf("details.input_map_choices[%q] is missing", k)
			continue
		}
		arr, ok := val.([]any)
		if !ok {
			t.Errorf("details.input_map_choices[%q] is not a JSON array (got %T: %#v)", k, val, val)
			continue
		}
		if len(arr) != 0 {
			t.Errorf("details.input_map_choices[%q] len = %d, want 0", k, len(arr))
		}
	}
}

func TestSyncToShinobiUpdatesLegacyCustRecord(t *testing.T) {
	apiKey := "test_api_key_legacy"
	groupKey := "test_group_legacy"
	mock := NewMockShinobiServer(apiKey, groupKey)
	defer mock.Close()

	client := shinobi.NewClient(mock.Server.URL, apiKey, groupKey)
	ctx := context.Background()

	// Seed a monitor on Shinobi with legacy "-tag:v hvc1" CustRecord
	legacyMon := shinobi.MonitorConfig{
		Mid:      "camera01",
		Ke:       groupKey,
		Name:     "Camera 01",
		Type:     "h264",
		Mode:     "record",
		Host:     "192.168.1.101",
		Port:     "554",
		Protocol: "rtsp",
		Path:     "/cam/realmonitor?channel=1&subtype=0",
		Ext:      "mp4",
		Details: shinobi.MonitorDetails{
			AutoHost:                 "rtsp://admin:secret@192.168.1.101:554/cam/realmonitor?channel=1&subtype=0",
			Muser:                    "admin",
			Mpass:                    "secret",
			CustRecord:               "-tag:v hvc1",
			WallClockTimestampIgnore: "0",
		},
	}
	if err := client.AddMonitor(ctx, legacyMon); err != nil {
		t.Fatalf("AddMonitor legacyMon failed: %v", err)
	}

	inv, err := config.LoadInventory(t.TempDir() + "/cameras.yaml")
	if err != nil {
		t.Fatalf("LoadInventory failed: %v", err)
	}
	_ = inv.Upsert(config.Device{
		ID:       "192.168.1.101:37777",
		Name:     "Camera 01",
		Host:     "192.168.1.101",
		Port:     37777,
		Vendor:   config.VendorDahua,
		Username: "admin",
		Password: "secret",
	})

	report, err := client.SyncToShinobi(ctx, inv)
	if err != nil {
		t.Fatalf("SyncToShinobi failed: %v", err)
	}
	if report.Updated != 1 || report.Unchanged != 0 {
		t.Fatalf("expected 1 updated monitor when upgrading legacy CustRecord, got %+v", report)
	}

	updated, err := client.GetMonitor(ctx, "camera01")
	if err != nil {
		t.Fatalf("GetMonitor failed: %v", err)
	}
	det := updated.ParseDetails()
	if det.CustRecord != shinobi.GoldenCustRecordFlags {
		t.Errorf("updated monitor CustRecord = %q, want %q", det.CustRecord, shinobi.GoldenCustRecordFlags)
	}
}

func TestShinobiCustomRTSPPortExtractAndSyncRoundTrip(t *testing.T) {
	// 1. ExtractMonitorHostAndRTSPPort handles custom port, port-field fallback, and ignores HTTP streams.
	mCustom := shinobi.Monitor{
		Mid:      "camera10",
		Host:     "192.168.1.250",
		Port:     "12345",
		Protocol: "rtsp",
		Details:  json.RawMessage(`{"auto_host":"rtsp://admin:pw@192.168.1.250:12345/cam/realmonitor?channel=1&subtype=0"}`),
	}
	if h, p := shinobi.ExtractMonitorHostAndRTSPPort(mCustom); h != "192.168.1.250" || p != 12345 {
		t.Fatalf("ExtractMonitorHostAndRTSPPort(custom) = (%q, %d), want (192.168.1.250, 12345)", h, p)
	}

	mPortField := shinobi.Monitor{
		Mid:      "camera10b",
		Host:     "192.168.1.250",
		Port:     "12345",
		Protocol: "rtsp",
		Details:  json.RawMessage(`{"auto_host":"rtsp://admin:pw@192.168.1.250/cam/realmonitor?channel=1&subtype=0"}`),
	}
	if h, p := shinobi.ExtractMonitorHostAndRTSPPort(mPortField); h != "192.168.1.250" || p != 12345 {
		t.Fatalf("ExtractMonitorHostAndRTSPPort(port field) = (%q, %d), want (192.168.1.250, 12345)", h, p)
	}

	mHTTP := shinobi.Monitor{
		Mid:      "camera_http",
		Host:     "127.0.0.1",
		Port:     "2028",
		Protocol: "http",
		Details:  json.RawMessage(`{"auto_host":"http://127.0.0.1:2028/api/v1/bridge/stream?id=cam1"}`),
	}
	if h, p := shinobi.ExtractMonitorHostAndRTSPPort(mHTTP); h != "" || p != 0 {
		t.Fatalf("ExtractMonitorHostAndRTSPPort(http) = (%q, %d), want (\"\", 0)", h, p)
	}

	// 2. BuildMonitorConfig respects custom RTSPPort and defaults to 554 when unset.
	apiKey := "test_api_key_rtsp"
	groupKey := "test_group_rtsp"
	mock := NewMockShinobiServer(apiKey, groupKey)
	defer mock.Close()
	client := shinobi.NewClient(mock.Server.URL, apiKey, groupKey)

	cfgCustom := client.BuildMonitorConfig(config.Device{
		ID: "192.168.1.250:37777", Name: "Camera10", Host: "192.168.1.250", Port: 37777,
		RTSPPort: 12345, Vendor: config.VendorDahua, Username: "admin", Password: "pw",
	})
	if cfgCustom.Port != "12345" || cfgCustom.Details.Port != "12345" {
		t.Fatalf("BuildMonitorConfig ports = (%q, %q), want 12345", cfgCustom.Port, cfgCustom.Details.Port)
	}
	wantURL := "rtsp://admin:pw@192.168.1.250:12345/cam/realmonitor?channel=1&subtype=0"
	if cfgCustom.Details.AutoHost != wantURL {
		t.Fatalf("BuildMonitorConfig AutoHost = %q, want %q", cfgCustom.Details.AutoHost, wantURL)
	}

	// 3. SyncFromShinobi imports custom RTSPPort=12345 into inventory and leaves :554 as 0.
	ctx := context.Background()
	if err := client.AddMonitor(ctx, cfgCustom); err != nil {
		t.Fatalf("AddMonitor custom: %v", err)
	}
	cfgDefault := client.BuildMonitorConfig(config.Device{
		ID: "192.168.1.253:37777", Name: "Camera01", Host: "192.168.1.253", Port: 37777,
		Vendor: config.VendorDahua, Username: "admin", Password: "pw",
	})
	if err := client.AddMonitor(ctx, cfgDefault); err != nil {
		t.Fatalf("AddMonitor default: %v", err)
	}

	inv, err := config.LoadInventory(t.TempDir() + "/cameras.yaml")
	if err != nil {
		t.Fatalf("LoadInventory: %v", err)
	}
	if _, err := client.SyncFromShinobi(ctx, inv); err != nil {
		t.Fatalf("SyncFromShinobi: %v", err)
	}
	d10, ok := inv.FindByHost("192.168.1.250", 37777)
	if !ok || d10.RTSPPort != 12345 {
		t.Fatalf("camera10 after SyncFromShinobi = ok=%v dev=%+v, want RTSPPort=12345", ok, d10)
	}
	d01, ok := inv.FindByHost("192.168.1.253", 37777)
	if !ok || d01.RTSPPort != 0 {
		t.Fatalf("camera01 after SyncFromShinobi = ok=%v dev=%+v, want RTSPPort=0", ok, d01)
	}
}

func TestSeetongBuildMonitorAndSyncFromShinobi(t *testing.T) {
	const testFixtureCred = "fixture-seetong-sync-01"
	apiKey := "test_api_key_seetong"
	groupKey := "test_group_seetong"
	mock := NewMockShinobiServer(apiKey, groupKey)
	defer mock.Close()

	client := shinobi.NewClient(mock.Server.URL, apiKey, groupKey)
	dev := config.Device{
		ID:       "192.168.1.181:8091",
		Name:     "Camera05",
		Host:     "192.168.1.181",
		Port:     8091,
		Vendor:   config.VendorSeetong,
		Username: "admin",
		Password: testFixtureCred,
	}

	mon := client.BuildMonitorConfig(dev)
	if mon.Details.Acodec != "no" || mon.Details.StreamAcodec != "no" || mon.Details.RecordAcodec != "no" {
		t.Errorf("Seetong must disable audio copy for G.711 zero-transcoding: acodec=%q stream=%q rec=%q",
			mon.Details.Acodec, mon.Details.StreamAcodec, mon.Details.RecordAcodec)
	}
	if mon.Path == "" || mon.Details.AutoHost == "" {
		t.Fatalf("empty Path/AutoHost: %+v", mon)
	}
	if mon.Path[:len("/mpeg4?username=admin&password=")] != "/mpeg4?username=admin&password=" {
		t.Errorf("unexpected Seetong Path: %q", mon.Path)
	}
	if mon.Details.AutoHost != "rtsp://192.168.1.181:554"+mon.Path {
		t.Errorf("unexpected Seetong AutoHost: %q", mon.Details.AutoHost)
	}

	// Push to mock Shinobi, then pull back via SyncFromShinobi and verify VendorSeetong + port 8091.
	ctx := context.Background()
	if err := client.AddMonitor(ctx, mon); err != nil {
		t.Fatalf("AddMonitor seetong: %v", err)
	}
	inv, err := config.LoadInventory(t.TempDir() + "/cameras.yaml")
	if err != nil {
		t.Fatalf("LoadInventory: %v", err)
	}
	if _, err := client.SyncFromShinobi(ctx, inv); err != nil {
		t.Fatalf("SyncFromShinobi: %v", err)
	}
	got, ok := inv.FindByHost("192.168.1.181", 8091)
	if !ok {
		t.Fatalf("Seetong camera not imported on port 8091; inventory=%+v", inv.List())
	}
	if got.Vendor != config.VendorSeetong || got.Port != 8091 || got.Username != "admin" {
		t.Errorf("unexpected imported Seetong device: %+v", got)
	}
}

func TestVNFleetBuildMonitorZeroCPUAudioAndSyncRoundTrip(t *testing.T) {
	const testFixtureCred = "fixture-vnfleet-sync-01"
	apiKey := "test_api_key_vnfleet"
	groupKey := "test_group_vnfleet"
	mock := NewMockShinobiServer(apiKey, groupKey)
	defer mock.Close()

	client := shinobi.NewClient(mock.Server.URL, apiKey, groupKey)

	cases := []struct {
		name     string
		dev      config.Device
		wantPath string
		wantPort int
	}{
		{
			name:     "tiandy_ipc",
			dev:      config.Device{ID: "192.168.1.30:80", Name: "Camera11", Host: "192.168.1.30", Port: 80, Vendor: config.VendorTiandy, Username: "admin"},
			wantPath: "/1/1?transmode=unicast&profile=vaom",
			wantPort: 80,
		},
		{
			name:     "uniview_ipc",
			dev:      config.Device{ID: "192.168.1.40:80", Name: "Camera12", Host: "192.168.1.40", Port: 80, Vendor: config.VendorUniview, Username: "admin"},
			wantPath: "/media/video1",
			wantPort: 80,
		},
		{
			name:     "uniview_nvr",
			dev:      config.Device{ID: "192.168.1.41:80-c3", Name: "Camera13", Host: "192.168.1.41", Port: 80, Vendor: config.VendorUniview, Username: "admin", IsNVR: true, NVRChannel: 3},
			wantPath: "/unicast/c3/s0/live",
			wantPort: 80,
		},
		{
			name:     "tplink_ipc",
			dev:      config.Device{ID: "192.168.1.50:443", Name: "Camera14", Host: "192.168.1.50", Port: 443, Vendor: config.VendorTPLink, Username: "admin"},
			wantPath: "/stream1",
			wantPort: 443,
		},
		{
			name:     "tplink_nvr",
			dev:      config.Device{ID: "192.168.1.51:443-c2", Name: "Camera15", Host: "192.168.1.51", Port: 443, Vendor: config.VendorTPLink, Username: "admin", IsNVR: true, NVRChannel: 2},
			wantPath: "/live/2/1/avm",
			wantPort: 443,
		},
		{
			name:     "onvif_fallback",
			dev:      config.Device{ID: "192.168.1.60:80", Name: "Camera16", Host: "192.168.1.60", Port: 80, Vendor: config.VendorONVIF, Username: "admin"},
			wantPath: "/0",
			wantPort: 80,
		},
	}

	ctx := context.Background()
	for _, tc := range cases {
		tc.dev.Password = testFixtureCred
		mon := client.BuildMonitorConfig(tc.dev)
		if mon.Path != tc.wantPath {
			t.Errorf("%s Path = %q, want %q", tc.name, mon.Path, tc.wantPath)
		}
		if mon.Details.Acodec != "no" || mon.Details.StreamAcodec != "no" || mon.Details.RecordAcodec != "no" {
			t.Errorf("%s must enforce G.711 zero-CPU acodec=\"no\": got acodec=%q stream=%q rec=%q",
				tc.name, mon.Details.Acodec, mon.Details.StreamAcodec, mon.Details.RecordAcodec)
		}
		if err := client.AddMonitor(ctx, mon); err != nil {
			t.Fatalf("%s AddMonitor: %v", tc.name, err)
		}
	}

	inv, err := config.LoadInventory(t.TempDir() + "/cameras.yaml")
	if err != nil {
		t.Fatalf("LoadInventory: %v", err)
	}
	if _, err := client.SyncFromShinobi(ctx, inv); err != nil {
		t.Fatalf("SyncFromShinobi: %v", err)
	}
	for _, tc := range cases {
		got, ok := inv.FindByHost(tc.dev.Host, tc.wantPort)
		if !ok {
			t.Fatalf("%s not imported from Shinobi on port %d", tc.name, tc.wantPort)
		}
		if got.Vendor != tc.dev.Vendor || got.Port != tc.wantPort {
			t.Errorf("%s imported = (%q, %d), want (%q, %d)", tc.name, got.Vendor, got.Port, tc.dev.Vendor, tc.wantPort)
		}
	}
}
