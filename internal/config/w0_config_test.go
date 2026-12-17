package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestW0SaveSectionAndVMSUplinkEncryption(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	t.Setenv("KSPCAM_KEY", "w0-test-key-material")

	// Start with an initial config file containing base settings.
	initial := "server:\n  addr: \":2028\"\n"
	if err := os.WriteFile(cfgPath, []byte(initial), 0o600); err != nil {
		t.Fatalf("write initial config: %v", err)
	}

	fb := Default()

	// Save a non-secret section via SaveSection.
	if err := SaveSection(cfgPath, "kiosk", KioskConfig{
		Enabled:         true,
		IdleLockMinutes: 15,
	}, fb); err != nil {
		t.Fatalf("SaveSection(kiosk): %v", err)
	}

	// Save VMSUplinkConfig with a pairing token (must encrypt at rest with enc:).
	const testToken = "test-pairing-token-abc123"
	if err := SaveVMSUplinkConfig(cfgPath, VMSUplinkConfig{
		Enabled:            true,
		BoxID:              "inut_test_01",
		BoxName:            "Test Edge Box",
		PairingToken:       testToken,
		RequireAttestation: true,
		SessionTTLHours:    12,
	}, fb); err != nil {
		t.Fatalf("SaveVMSUplinkConfig: %v", err)
	}

	rawBytes, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read config.yaml: %v", err)
	}
	raw := string(rawBytes)
	if strings.Contains(raw, testToken) {
		t.Fatalf("pairing_token leaked in plaintext in config.yaml!")
	}
	if !strings.Contains(raw, "enc:") {
		t.Fatalf("expected encrypted pairing_token (enc:) in config.yaml, got:\n%s", raw)
	}

	// Reload via Load and verify decryption + preservation of sibling sections!
	loaded, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if loaded.Server.Addr != ":2028" {
		t.Fatalf("server.addr clobbered: got %q", loaded.Server.Addr)
	}
	if !loaded.Kiosk.Enabled || loaded.Kiosk.IdleLockMinutes != 15 {
		t.Fatalf("kiosk section not preserved: %+v", loaded.Kiosk)
	}
	if !loaded.VMSUplink.Enabled || loaded.VMSUplink.BoxID != "inut_test_01" || loaded.VMSUplink.PairingToken != testToken {
		t.Fatalf("vms_uplink round-trip mismatch: %+v", loaded.VMSUplink)
	}
	if !loaded.EventStore.Enabled || loaded.EventStore.RetentionDays != 30 || loaded.EventStore.MaxEvents != 50000 {
		t.Fatalf("event_store defaults mismatch: %+v", loaded.EventStore)
	}
}
