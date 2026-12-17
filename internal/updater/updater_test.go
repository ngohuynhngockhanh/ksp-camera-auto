package updater

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func genTestKeypair(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey, string) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		t.Fatalf("MarshalPKIXPublicKey: %v", err)
	}
	pemStr := string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
	return pub, priv, pemStr
}

func TestParsePubKeyAndExactInutOPCSignature(t *testing.T) {
	pub, priv, pemStr := genTestKeypair(t)

	parsedPEM, err := ParseEd25519PublicKey(pemStr)
	if err != nil || !parsedPEM.Equal(pub) {
		t.Fatalf("ParseEd25519PublicKey(PEM) failed: err=%v", err)
	}
	parsedB64, err := ParseEd25519PublicKey(base64.StdEncoding.EncodeToString(pub))
	if err != nil || !parsedB64.Equal(pub) {
		t.Fatalf("ParseEd25519PublicKey(base64) failed: err=%v", err)
	}
	parsedHex, err := ParseEd25519PublicKey(hex.EncodeToString(pub))
	if err != nil || !parsedHex.Equal(pub) {
		t.Fatalf("ParseEd25519PublicKey(hex) failed: err=%v", err)
	}

	// Exact inut-opc spec: Ed25519 signature over UTF-8 lowercase sha256 hex.
	sum := sha256.Sum256([]byte("kspcam-binary-v2.1.0"))
	digestHex := hex.EncodeToString(sum[:])
	sigB64, err := SignSHA256Hex(digestHex, priv)
	if err != nil {
		t.Fatalf("SignSHA256Hex: %v", err)
	}

	m := Manifest{
		Version:   "2.1.0",
		URL:       "https://ota.example.com/kspcam-2.1.0",
		SHA256:    strings.ToUpper(digestHex), // uppercase in JSON must normalize to lowercase
		Signature: sigB64,
	}
	if err := VerifyManifestSignature(m, pub); err != nil {
		t.Fatalf("VerifyManifestSignature valid failed: %v", err)
	}

	// Tampered SHA256 must fail signature verification.
	badM := m
	badM.SHA256 = strings.Repeat("a", 64)
	if err := VerifyManifestSignature(badM, pub); err == nil {
		t.Fatal("expected VerifyManifestSignature to fail on mismatched digest")
	}
}

func TestCompareVersionsAndManifestValidation(t *testing.T) {
	if CompareVersions("2.1.0", "2.0.9") <= 0 {
		t.Fatal("expected 2.1.0 > 2.0.9")
	}
	if CompareVersions("v2.10.0", "2.2.0") <= 0 {
		t.Fatal("expected v2.10.0 > 2.2.0")
	}
	if CompareVersions("2.1.0", "2.1.0-rc1") <= 0 {
		t.Fatal("expected 2.1.0 > 2.1.0-rc1")
	}
	if CompareVersions("1.0.0", "1.0.0") != 0 {
		t.Fatal("expected 1.0.0 == 1.0.0")
	}

	_, priv, _ := genTestKeypair(t)
	h := strings.Repeat("0", 64)
	sig, _ := SignSHA256Hex(h, priv)

	// Reject plain HTTP in production mode.
	err := ValidateManifest(Manifest{
		Version:   "2.0.0",
		URL:       "http://insecure.example.com/bin",
		SHA256:    h,
		Signature: sig,
	}, "1.0.0", ValidateOptions{})
	if err == nil {
		t.Fatal("expected HTTPS enforcement failure")
	}

	// Reject path traversal version.
	err = ValidateManifest(Manifest{
		Version:   "../2.0.0",
		URL:       "https://ota.example.com/bin",
		SHA256:    h,
		Signature: sig,
	}, "1.0.0", ValidateOptions{})
	if err == nil {
		t.Fatal("expected invalid version error")
	}

	// Reject downgrade.
	err = ValidateManifest(Manifest{
		Version:   "1.0.0",
		URL:       "https://ota.example.com/bin",
		SHA256:    h,
		Signature: sig,
	}, "2.0.0", ValidateOptions{})
	if err == nil {
		t.Fatal("expected downgrade error")
	}
}

func TestUpdaterCheckApplyAndThreeStrikeRollback(t *testing.T) {
	pub, priv, _ := genTestKeypair(t)
	dir := t.TempDir()
	stateDir := filepath.Join(dir, "ota")
	targetBin := filepath.Join(dir, "kspcam")

	oldContent := []byte("OLD-BINARY-V1.0.0")
	newContent := []byte("NEW-BINARY-V2.0.0-SIGNED")
	if err := os.WriteFile(targetBin, oldContent, 0o755); err != nil {
		t.Fatalf("write old binary: %v", err)
	}

	newSum := sha256.Sum256(newContent)
	newSHA := hex.EncodeToString(newSum[:])
	sigB64, err := SignSHA256Hex(newSHA, priv)
	if err != nil {
		t.Fatalf("SignSHA256Hex: %v", err)
	}

	var srv *httptest.Server
	serveTampered := false
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ota/manifest":
			m := Manifest{
				Version:      "2.0.0",
				URL:          srv.URL + "/ota/files/kspcam-2.0.0",
				SHA256:       newSHA,
				Signature:    sigB64,
				Channel:      "stable",
				ReleaseNotes: "W2 self-OTA test release",
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(m)
		case "/ota/files/kspcam-2.0.0":
			if serveTampered {
				_, _ = w.Write([]byte("TAMPERED-BYTES"))
				return
			}
			_, _ = w.Write(newContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	u := New(Options{
		StateDir:          stateDir,
		TargetBinaryPath:  targetBin,
		CurrentVersion:    "1.0.0",
		ManifestURL:       srv.URL + "/ota/manifest",
		Channel:           "stable",
		PubKey:            pub,
		HTTPClient:        srv.Client(),
		AllowInsecureHTTP: true,
	})

	// 1. Safe read-only Check().
	chk, err := u.Check(context.Background())
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	if !chk.Available || !chk.VerifiedEd25519 || chk.LatestVersion != "2.0.0" || chk.Manifest == nil {
		t.Fatalf("unexpected CheckResult: %+v", chk)
	}

	// 2. Tampered download MUST fail SHA-256 check and leave old binary intact!
	serveTampered = true
	if _, err := u.Apply(context.Background(), *chk.Manifest); err == nil {
		t.Fatal("expected Apply to reject tampered artifact SHA-256")
	}
	gotBytes, _ := os.ReadFile(targetBin)
	if string(gotBytes) != string(oldContent) {
		t.Fatalf("tampered apply altered target binary: got %q", string(gotBytes))
	}

	// 3. Valid Apply() downloads -> verifies SHA-256 + Ed25519 -> atomically swaps binary -> writes .health & current.
	serveTampered = false
	res, err := u.Apply(context.Background(), *chk.Manifest)
	if err != nil {
		t.Fatalf("Apply valid failed: %v", err)
	}
	if !res.Applied || !res.VerifiedEd25519 || res.NewVersion != "2.0.0" || res.PreviousVersion != "1.0.0" {
		t.Fatalf("unexpected ApplyResult: %+v", res)
	}
	gotBytes, _ = os.ReadFile(targetBin)
	if string(gotBytes) != string(newContent) {
		t.Fatalf("swapped binary = %q, want %q", string(gotBytes), string(newContent))
	}

	// 4. Simulate 3 consecutive crashes (boot_count = 1, 2, 3 -> rollback + blocklist!).
	rb1, err := u.RecordBootAndCheckRollback()
	if err != nil || rb1.RolledBack || rb1.BootCount != 1 {
		t.Fatalf("boot 1: %+v err=%v", rb1, err)
	}
	rb2, err := u.RecordBootAndCheckRollback()
	if err != nil || rb2.RolledBack || rb2.BootCount != 2 {
		t.Fatalf("boot 2: %+v err=%v", rb2, err)
	}
	rb3, err := u.RecordBootAndCheckRollback()
	if err != nil || !rb3.RolledBack || !rb3.Blocklisted || rb3.FailedVersion != "2.0.0" || rb3.RestoredVersion != "1.0.0" {
		t.Fatalf("boot 3 rollback failed: %+v err=%v", rb3, err)
	}

	// Verify previous binary was restored!
	gotBytes, _ = os.ReadFile(targetBin)
	if string(gotBytes) != string(oldContent) {
		t.Fatalf("post-rollback binary = %q, want %q", string(gotBytes), string(oldContent))
	}

	// Verify 2.0.0 is now blocklisted: Check() reports Blocklisted=true & Available=false, and Apply() refuses!
	chkAfter, err := u.Check(context.Background())
	if err != nil {
		t.Fatalf("Check after rollback: %v", err)
	}
	if !chkAfter.Blocklisted || chkAfter.Available {
		t.Fatalf("expected 2.0.0 blocklisted & unavailable, got %+v", chkAfter)
	}
	if _, err := u.Apply(context.Background(), *chk.Manifest); err == nil {
		t.Fatal("expected Apply to refuse blocklisted version 2.0.0")
	}

	// Verify MarkHealthy resets boot_count to 0.
	if err := u.MarkHealthy("1.0.0"); err != nil {
		t.Fatalf("MarkHealthy: %v", err)
	}
	h, err := u.ReadHealth()
	if err != nil || h.BootCount != 0 || h.Version != "1.0.0" {
		t.Fatalf("unexpected health after MarkHealthy: %+v err=%v", h, err)
	}
}
