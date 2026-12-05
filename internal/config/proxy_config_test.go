package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/proxy"
)

func TestInventoryEncryptsDeviceProxyAtRest(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "cameras.yaml")

	inv, err := LoadInventory(path)
	if err != nil {
		t.Fatalf("LoadInventory: %v", err)
	}
	secretProxy := "http://inut:UltraSecretProxyPass99@proxy.example:50011"
	fixtureCred := "cam-fixture-1"
	err = inv.Upsert(Device{
		ID:       "remote-nvr:37779",
		Name:     "Remote NVR",
		Host:     "remote-nvr.ddns.example",
		Port:     37779,
		Vendor:   VendorDahua,
		Username: "admin",
		Password: fixtureCred,
		Proxy:    secretProxy,
	})
	if err != nil {
		t.Fatalf("Upsert proxied device: %v", err)
	}
	err = inv.Upsert(Device{
		ID:       "lan-cam:37777",
		Name:     "LAN Cam",
		Host:     "192.168.1.20",
		Port:     37777,
		Vendor:   VendorDahua,
		Username: "admin",
		Password: fixtureCred,
		Proxy:    "direct",
	})
	if err != nil {
		t.Fatalf("Upsert direct device: %v", err)
	}

	rawBytes, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read cameras.yaml: %v", err)
	}
	raw := string(rawBytes)
	if strings.Contains(raw, "UltraSecretProxyPass99") || strings.Contains(raw, "proxy.example:50011") {
		t.Fatalf("cameras.yaml leaked plaintext proxy URL:\n%s", raw)
	}
	if !strings.Contains(raw, "proxy: enc:") {
		t.Fatalf("expected encrypted proxy (enc:) in cameras.yaml:\n%s", raw)
	}
	if !strings.Contains(raw, "proxy: direct") {
		t.Fatalf("expected direct bypass token preserved in cameras.yaml:\n%s", raw)
	}

	// Reload and verify plaintext decryption in memory.
	inv2, err := LoadInventory(path)
	if err != nil {
		t.Fatalf("reload inventory: %v", err)
	}
	d, ok := inv2.Get("remote-nvr:37779")
	if !ok || d.Proxy != secretProxy {
		t.Fatalf("reloaded device proxy mismatch: ok=%v got=%q want=%q", ok, d.Proxy, secretProxy)
	}
	dLan, ok := inv2.Get("lan-cam:37777")
	if !ok || dLan.Proxy != "direct" {
		t.Fatalf("reloaded direct device proxy mismatch: ok=%v got=%q", ok, dLan.Proxy)
	}
}

func TestConfigProxyEncryptionAndAtomicPatch(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")

	initial := `# custom header comment
server:
  addr: ":2099"
  username: "opsadmin"
shinobi:
  enabled: true
  api_url: "http://127.0.0.1:8080"
  group_key: "shinobi-grp-xyz"
custom_extra_field: "keep-me-intact"
`
	if err := os.WriteFile(cfgPath, []byte(initial), 0o640); err != nil {
		t.Fatalf("write initial config: %v", err)
	}

	// Default load fills Proxy.NoProxy and Strict=true.
	cfg0, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load initial: %v", err)
	}
	if cfg0.Proxy.Enabled || cfg0.Proxy.NoProxy != proxy.DefaultNoProxy || !cfg0.Proxy.IsStrict() {
		t.Fatalf("unexpected default proxy config: %+v", cfg0.Proxy)
	}
	if cfg0.ConfigPath != cfgPath {
		t.Fatalf("expected ConfigPath=%q, got %q", cfgPath, cfg0.ConfigPath)
	}

	strictFalse := false
	newProxy := ProxyConfig{
		Enabled: true,
		URL:     "http://inut:GlobalSecretPass88@proxy.example:50011",
		NoProxy: "192.168.0.0/16,localhost",
		Strict:  &strictFalse,
	}
	if err := SaveProxyConfig(cfgPath, newProxy, cfg0); err != nil {
		t.Fatalf("SaveProxyConfig: %v", err)
	}

	rawBytes, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read saved config: %v", err)
	}
	raw := string(rawBytes)
	if strings.Contains(raw, "GlobalSecretPass88") {
		t.Fatalf("config.yaml leaked plaintext proxy password:\n%s", raw)
	}
	if !strings.Contains(raw, "enc:") {
		t.Fatalf("expected enc: ciphertext in config.yaml:\n%s", raw)
	}
	if !strings.Contains(raw, "custom_extra_field: \"keep-me-intact\"") && !strings.Contains(raw, "custom_extra_field: keep-me-intact") {
		t.Fatalf("SaveProxyConfig lost unrelated field:\n%s", raw)
	}
	if !strings.Contains(raw, "shinobi-grp-xyz") || !strings.Contains(raw, ":2099") {
		t.Fatalf("SaveProxyConfig lost existing server/shinobi fields:\n%s", raw)
	}

	loaded, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load after SaveProxyConfig: %v", err)
	}
	if !loaded.Proxy.Enabled || loaded.Proxy.URL != newProxy.URL || loaded.Proxy.NoProxy != newProxy.NoProxy || loaded.Proxy.IsStrict() {
		t.Fatalf("reloaded proxy mismatch: %+v", loaded.Proxy)
	}
	if loaded.Server.Addr != ":2099" || loaded.Shinobi.GroupKey != "shinobi-grp-xyz" {
		t.Fatalf("reloaded unrelated fields changed: addr=%q groupKey=%q", loaded.Server.Addr, loaded.Shinobi.GroupKey)
	}
}
