package server

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"
)

func TestKioskPIN_PBKDF2HashAndConstantTimeVerify(t *testing.T) {
	hash1, err := HashKioskPIN("258099")
	if err != nil {
		t.Fatalf("HashKioskPIN: %v", err)
	}
	hash2, err := HashKioskPIN("258099")
	if err != nil {
		t.Fatalf("HashKioskPIN #2: %v", err)
	}
	if !strings.HasPrefix(hash1, "pbkdf2-sha256$100000$") {
		t.Fatalf("unexpected PBKDF2 format: %q", hash1)
	}
	if hash1 == hash2 {
		t.Fatalf("expected unique random salt per hash")
	}
	if !VerifyKioskPIN("258099", hash1) {
		t.Fatalf("VerifyKioskPIN failed for valid PIN")
	}
	if VerifyKioskPIN("000000", hash1) {
		t.Fatalf("VerifyKioskPIN accepted wrong PIN")
	}
	if VerifyKioskPIN("258099", "pbkdf2-sha256$1000$0011223344556677$00") {
		t.Fatalf("VerifyKioskPIN must reject weak (<100k) iterations")
	}
	if _, err := HashKioskPIN("12"); err == nil {
		t.Fatalf("expected error for too-short PIN")
	}
}

func TestW1_KioskConfigLockUnlockAndPersistence(t *testing.T) {
	srv, mux := newW1ServerTest(t)

	// 1. Initial GET /api/kiosk/config
	rec := doW1Req(t, mux, "admin", http.MethodGet, "/api/kiosk/config", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/kiosk/config status=%d body=%s", rec.Code, rec.Body.String())
	}
	var initCfg kioskConfigResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &initCfg)
	if initCfg.Enabled || initCfg.Locked || initCfg.HasPIN {
		t.Fatalf("unexpected initial kiosk config: %+v", initCfg)
	}

	// 2. Configure PIN + enable + lock immediately (never leaks pin_hash or plaintext PIN!)
	rec = doW1Req(t, mux, "admin", http.MethodPost, "/api/kiosk/config", map[string]any{
		"enabled":           true,
		"idle_lock_minutes": 5,
		"pin":               "741852",
		"action":            "lock",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/kiosk/config status=%d body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "741852") || strings.Contains(rec.Body.String(), "pbkdf2-sha256") {
		t.Fatalf("PIN or hash leaked in response: %s", rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"locked":true`) || !strings.Contains(rec.Body.String(), `"has_pin":true`) {
		t.Fatalf("expected locked=true has_pin=true, got %s", rec.Body.String())
	}

	// Verify persisted config.yaml contains PBKDF2 hash and ZERO plaintext PIN.
	rawCfg, err := os.ReadFile(srv.cfg.ConfigPath)
	if err != nil {
		t.Fatalf("read persisted config.yaml: %v", err)
	}
	if strings.Contains(string(rawCfg), "741852") {
		t.Fatalf("plaintext PIN leaked into config.yaml!")
	}
	if !strings.Contains(string(rawCfg), "pbkdf2-sha256$100000$") {
		t.Fatalf("expected PBKDF2 hash persisted in config.yaml, got:\n%s", string(rawCfg))
	}

	// 3. Wrong PIN -> 403 Forbidden, stays locked
	rec = doW1Req(t, mux, "admin", http.MethodPost, "/api/kiosk/unlock", map[string]any{
		"pin": "999999",
	})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for wrong PIN, got %d body=%s", rec.Code, rec.Body.String())
	}

	// 4. Correct PIN -> 200 OK, unlocked
	rec = doW1Req(t, mux, "admin", http.MethodPost, "/api/kiosk/unlock", map[string]any{
		"pin": "741852",
	})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"locked":false`) {
		t.Fatalf("expected 200 unlocked for valid PIN, got %d %s", rec.Code, rec.Body.String())
	}

	// 5. Verify audit logs recorded kiosk.lock + failed & successful kiosk.unlock with ZERO PIN plaintext
	rec = doW1Req(t, mux, "admin", http.MethodGet, "/api/audit/logs?action=kiosk.", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/audit/logs status=%d", rec.Code)
	}
	auditBody := rec.Body.String()
	if strings.Contains(auditBody, "741852") || strings.Contains(auditBody, "999999") {
		t.Fatalf("PIN leaked into audit logs: %s", auditBody)
	}
	if !strings.Contains(auditBody, `"kiosk.unlock"`) || !strings.Contains(auditBody, `"kiosk.lock"`) {
		t.Fatalf("expected kiosk audit entries in %s", auditBody)
	}

	// 6. Verify brute-force rate limit triggers 429 on 6th attempt after 5 wrong PINs
	for i := 0; i < kioskMaxFailedPINs; i++ {
		r := doW1Req(t, mux, "admin", http.MethodPost, "/api/kiosk/unlock", map[string]any{"pin": "111111"})
		if r.Code != http.StatusForbidden {
			t.Fatalf("attempt %d: expected 403, got %d", i+1, r.Code)
		}
	}
	r6 := doW1Req(t, mux, "admin", http.MethodPost, "/api/kiosk/unlock", map[string]any{"pin": "741852"})
	if r6.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 lockout after %d failed PINs, got %d", kioskMaxFailedPINs, r6.Code)
	}
}
