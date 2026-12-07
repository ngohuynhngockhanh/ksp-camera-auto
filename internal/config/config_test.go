package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDefaultConfig(t *testing.T) {
	cfg := Default()
	if cfg.Server.Addr != ":2028" {
		t.Errorf("expected default Server.Addr :2028, got %s", cfg.Server.Addr)
	}
	if cfg.Shinobi.APIURL != "http://127.0.0.1:8080" {
		t.Errorf("expected default Shinobi.APIURL http://127.0.0.1:8080, got %s", cfg.Shinobi.APIURL)
	}
	if cfg.Shinobi.APIKey != "" {
		t.Errorf("expected empty default Shinobi.APIKey, got %s", cfg.Shinobi.APIKey)
	}
	if cfg.Shinobi.GroupKey != "" {
		t.Errorf("expected empty default Shinobi.GroupKey, got %s", cfg.Shinobi.GroupKey)
	}
	if !cfg.MCP.Enabled {
		t.Errorf("expected default MCP.Enabled true, got false")
	}
	if !cfg.MCP.AllowUnauthenticatedLoopback {
		t.Errorf("expected default MCP.AllowUnauthenticatedLoopback true, got false")
	}
	if cfg.Redbida.Enabled || cfg.Redbida.BrokerPort != 12369 || cfg.Redbida.WriteTopic != "/private/i_sets" {
		t.Errorf("unexpected Redbida defaults: %+v", cfg.Redbida)
	}
	if !cfg.Scheduler.Enabled || cfg.Scheduler.SchedulesFile != "schedules.json" {
		t.Errorf("unexpected Scheduler defaults: %+v", cfg.Scheduler)
	}
	if cfg.Defaults.SeetongPort != 8091 {
		t.Errorf("expected default Defaults.SeetongPort 8091, got %d", cfg.Defaults.SeetongPort)
	}
}

func TestLoadMissingFileReturnsDefaults(t *testing.T) {
	cfg, err := Load(filepath.Join(t.TempDir(), "nonexistent.yaml"))
	if err != nil {
		t.Fatalf("unexpected error loading missing file: %v", err)
	}
	if cfg.Server.Addr != ":2028" {
		t.Errorf("expected default Server.Addr :2028, got %s", cfg.Server.Addr)
	}
	if cfg.Shinobi.APIURL != "http://127.0.0.1:8080" {
		t.Errorf("expected default Shinobi.APIURL http://127.0.0.1:8080, got %s", cfg.Shinobi.APIURL)
	}
}

func TestLoadShinobiAndMCPConfig(t *testing.T) {
	yamlContent := `
server:
  addr: ":3000"
  username: "custom_admin"
shinobi:
  api_url: "http://192.168.1.100:8080"
  api_key: "test_api_key_12345678901234567890"
  group_key: "group_xyz"
mcp:
  enabled: true
  api_key: "mcp_secret_key"
  allow_unauthenticated_loopback: false
`
	tmpFile := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(tmpFile, []byte(yamlContent), 0600); err != nil {
		t.Fatalf("failed to write test config: %v", err)
	}

	cfg, err := Load(tmpFile)
	if err != nil {
		t.Fatalf("failed to load config: %v", err)
	}

	if cfg.Server.Addr != ":3000" {
		t.Errorf("expected Server.Addr :3000, got %s", cfg.Server.Addr)
	}
	if cfg.Server.Username != "custom_admin" {
		t.Errorf("expected Server.Username custom_admin, got %s", cfg.Server.Username)
	}
	// Default password should be backfilled
	if cfg.Server.Password != "smarthome12345" {
		t.Errorf("expected backfilled default Server.Password, got %s", cfg.Server.Password)
	}

	// Shinobi fields
	if cfg.Shinobi.APIURL != "http://192.168.1.100:8080" {
		t.Errorf("expected Shinobi.APIURL http://192.168.1.100:8080, got %s", cfg.Shinobi.APIURL)
	}
	if cfg.Shinobi.APIKey != "test_api_key_12345678901234567890" {
		t.Errorf("expected Shinobi.APIKey test_api_key_12345678901234567890, got %s", cfg.Shinobi.APIKey)
	}
	if cfg.Shinobi.GroupKey != "group_xyz" {
		t.Errorf("expected Shinobi.GroupKey group_xyz, got %s", cfg.Shinobi.GroupKey)
	}

	// MCP fields
	if !cfg.MCP.Enabled {
		t.Errorf("expected MCP.Enabled true, got false")
	}
	if cfg.MCP.APIKey != "mcp_secret_key" {
		t.Errorf("expected MCP.APIKey mcp_secret_key, got %s", cfg.MCP.APIKey)
	}
	if cfg.MCP.AllowUnauthenticatedLoopback {
		t.Errorf("expected MCP.AllowUnauthenticatedLoopback false, got true")
	}
}

func TestLoadInvalidYAML(t *testing.T) {
	tmpFile := filepath.Join(t.TempDir(), "invalid.yaml")
	if err := os.WriteFile(tmpFile, []byte("invalid: yaml: content: ["), 0600); err != nil {
		t.Fatalf("failed to write test config: %v", err)
	}

	_, err := Load(tmpFile)
	if err == nil {
		t.Errorf("expected error loading invalid yaml, got nil")
	}
}

func TestLoadConfigAliases(t *testing.T) {
	yamlContent := `
shinobi:
  enabled: true
  url: "http://127.0.0.1:8080"
  apiKey: "YAN3BDMg4mAS4VaFqJ13S0RSIh92wy"
  groupKey: "P6zP1kVhht"
redbida:
  enabled: true
  broker: "127.0.0.1:12369"
  catalog_dir: "/root/ota-mqtt/change_ok"
`
	tmpFile := filepath.Join(t.TempDir(), "config_alias.yaml")
	if err := os.WriteFile(tmpFile, []byte(yamlContent), 0600); err != nil {
		t.Fatalf("failed to write test config: %v", err)
	}

	cfg, err := Load(tmpFile)
	if err != nil {
		t.Fatalf("failed to load config: %v", err)
	}

	if !cfg.Shinobi.Enabled {
		t.Errorf("expected Shinobi.Enabled true")
	}
	if cfg.Shinobi.APIURL != "http://127.0.0.1:8080" {
		t.Errorf("expected Shinobi.APIURL http://127.0.0.1:8080, got %s", cfg.Shinobi.APIURL)
	}
	if cfg.Shinobi.APIKey != "YAN3BDMg4mAS4VaFqJ13S0RSIh92wy" {
		t.Errorf("expected Shinobi.APIKey YAN3BDMg4mAS4VaFqJ13S0RSIh92wy, got %s", cfg.Shinobi.APIKey)
	}
	if cfg.Shinobi.GroupKey != "P6zP1kVhht" {
		t.Errorf("expected Shinobi.GroupKey P6zP1kVhht, got %s", cfg.Shinobi.GroupKey)
	}

	if !cfg.Redbida.Enabled {
		t.Errorf("expected Redbida.Enabled true")
	}
	if cfg.Redbida.BrokerHost != "127.0.0.1" {
		t.Errorf("expected Redbida.BrokerHost 127.0.0.1, got %s", cfg.Redbida.BrokerHost)
	}
	if cfg.Redbida.BrokerPort != 12369 {
		t.Errorf("expected Redbida.BrokerPort 12369, got %d", cfg.Redbida.BrokerPort)
	}
	if cfg.Redbida.KeyDir != "/root/ota-mqtt/change_ok" {
		t.Errorf("expected Redbida.KeyDir /root/ota-mqtt/change_ok, got %s", cfg.Redbida.KeyDir)
	}
}

func TestAllTenVendorsNormalizationAndDefaultPorts(t *testing.T) {
	cfg := Default()
	if len(AllVendors()) != 10 {
		t.Fatalf("AllVendors() len = %d, want 10", len(AllVendors()))
	}
	wantPorts := map[Vendor]int{
		VendorDahua:     37777,
		VendorHikvision: 8000,
		VendorTiandy:    80,
		VendorRaysharp:  80,
		VendorXiongmai:  34567,
		VendorTVT:       80,
		VendorSeetong:   8091,
		VendorUniview:   80,
		VendorTPLink:    443,
		VendorONVIF:     80,
	}
	for _, v := range AllVendors() {
		if !IsValidVendor(v) {
			t.Errorf("IsValidVendor(%q) = false, want true", v)
		}
		if got := cfg.Defaults.DefaultPortForVendor(v); got != wantPorts[v] {
			t.Errorf("DefaultPortForVendor(%q) = %d, want %d", v, got, wantPorts[v])
		}
		if got := DefaultPortForVendor(v); got != wantPorts[v] {
			t.Errorf("pkg DefaultPortForVendor(%q) = %d, want %d", v, got, wantPorts[v])
		}
	}
	if IsValidVendor("unknown") {
		t.Error("IsValidVendor(\"unknown\") = true, want false")
	}

	aliases := map[string]Vendor{
		"tiandy":    VendorTiandy,
		"raysharp":  VendorRaysharp,
		"advantech": VendorRaysharp,
		"lorex":     VendorRaysharp,
		"swann":     VendorRaysharp,
		"uniview":   VendorUniview,
		"UNV":       VendorUniview,
		"uniarch":   VendorUniview,
		"tplink":    VendorTPLink,
		"TP-Link":   VendorTPLink,
		"tapo":      VendorTPLink,
		"vigi":      VendorTPLink,
		"onvif":     VendorONVIF,
		"herospeed": VendorONVIF,
		"longse":    VendorONVIF,
		"vantech":   VendorONVIF,
		"questek":   VendorONVIF,
		"hanwha":    VendorONVIF,
		"wisenet":   VendorONVIF,
		"axis":      VendorONVIF,
		"bosch":     VendorONVIF,
		"yoosee":    VendorONVIF,
		"v380":      VendorONVIF,
	}
	for raw, want := range aliases {
		got, ok := NormalizeVendor(raw)
		if !ok || got != want {
			t.Errorf("NormalizeVendor(%q) = (%q, %v), want (%q, true)", raw, got, ok, want)
		}
	}

	// Custom overrides take precedence; zero fields fall back to built-ins.
	custom := Defaults{TiandyPort: 8081, TPLinkPort: 2020}
	if got := custom.DefaultPortForVendor(VendorTiandy); got != 8081 {
		t.Errorf("override TiandyPort = %d, want 8081", got)
	}
	if got := custom.DefaultPortForVendor(VendorTPLink); got != 2020 {
		t.Errorf("override TPLinkPort = %d, want 2020", got)
	}
	if got := custom.DefaultPortForVendor(VendorUniview); got != 80 {
		t.Errorf("zero UniviewPort fallback = %d, want 80", got)
	}
}
