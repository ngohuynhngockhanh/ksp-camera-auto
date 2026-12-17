package updater

import (
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

// ParseEd25519PublicKey parses an Ed25519 public key from PEM SubjectPublicKeyInfo
// (same format as inut-opc ota-pubkey.js), raw 32-byte base64, or 64-char hex.
func ParseEd25519PublicKey(raw string) (ed25519.PublicKey, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, errors.New("ed25519 public key is empty")
	}
	if strings.Contains(s, "-----BEGIN") {
		block, _ := pem.Decode([]byte(s))
		if block == nil {
			return nil, errors.New("invalid PEM public key block")
		}
		pubAny, err := x509.ParsePKIXPublicKey(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("parse PKIX public key: %w", err)
		}
		pub, ok := pubAny.(ed25519.PublicKey)
		if !ok || len(pub) != ed25519.PublicKeySize {
			return nil, errors.New("PEM key is not an Ed25519 public key")
		}
		return pub, nil
	}
	if b, err := hex.DecodeString(s); err == nil && len(b) == ed25519.PublicKeySize {
		return ed25519.PublicKey(b), nil
	}
	if b, err := base64.StdEncoding.DecodeString(s); err == nil && len(b) == ed25519.PublicKeySize {
		return ed25519.PublicKey(b), nil
	}
	if b, err := base64.RawStdEncoding.DecodeString(s); err == nil && len(b) == ed25519.PublicKeySize {
		return ed25519.PublicKey(b), nil
	}
	return nil, errors.New("unsupported Ed25519 public key encoding (use PEM, 32B base64, or 64-char hex)")
}

// SignSHA256Hex produces the canonical inut-opc base64 Ed25519 signature over
// the UTF-8 lowercase SHA-256 hex digest.
func SignSHA256Hex(sha256Hex string, priv ed25519.PrivateKey) (string, error) {
	norm := strings.ToLower(strings.TrimSpace(sha256Hex))
	if !sha256Re.MatchString(norm) {
		return "", errors.New("sha256 must be 64 hex characters")
	}
	if len(priv) != ed25519.PrivateKeySize {
		return "", errors.New("invalid Ed25519 private key size")
	}
	sig := ed25519.Sign(priv, []byte(norm))
	return base64.StdEncoding.EncodeToString(sig), nil
}

// VerifyManifestSignature verifies the Ed25519 signature over the UTF-8
// lowercase sha256 hex string, matching inut-opc updater.js byte-for-byte.
func VerifyManifestSignature(m Manifest, pub ed25519.PublicKey) error {
	if len(pub) != ed25519.PublicKeySize {
		return errors.New("invalid Ed25519 public key")
	}
	shaHex := strings.ToLower(strings.TrimSpace(m.SHA256))
	if !sha256Re.MatchString(shaHex) {
		return errors.New("invalid sha256 hex in manifest")
	}
	sigBytes, err := base64.StdEncoding.DecodeString(strings.TrimSpace(m.Signature))
	if err != nil {
		return fmt.Errorf("decode base64 signature: %w", err)
	}
	if len(sigBytes) != ed25519.SignatureSize {
		return fmt.Errorf("invalid Ed25519 signature length: %d", len(sigBytes))
	}
	if !ed25519.Verify(pub, []byte(shaHex), sigBytes) {
		return errors.New("Ed25519 signature verification failed")
	}
	return nil
}

// ComputeFileSHA256 computes the lowercase SHA-256 hex digest of filePath via streaming I/O.
func ComputeFileSHA256(filePath string) (string, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// VerifyFileSHA256 computes the streaming SHA-256 of filePath and compares it
// in constant time against expectedHex.
func VerifyFileSHA256(filePath, expectedHex string) (string, error) {
	want := strings.ToLower(strings.TrimSpace(expectedHex))
	if !sha256Re.MatchString(want) {
		return "", errors.New("expected sha256 must be 64 hex characters")
	}
	got, err := ComputeFileSHA256(filePath)
	if err != nil {
		return "", err
	}
	if subtle.ConstantTimeCompare([]byte(got), []byte(want)) != 1 {
		return got, fmt.Errorf("SHA-256 mismatch: got %s, want %s", got, want)
	}
	return got, nil
}

// VerifyArtifact verifies BOTH the Ed25519 manifest signature (over UTF-8
// lowercase sha256 hex) AND the downloaded artifact's streaming SHA-256 digest.
func VerifyArtifact(filePath string, m Manifest, pub ed25519.PublicKey) error {
	if err := VerifyManifestSignature(m, pub); err != nil {
		return err
	}
	actual, err := VerifyFileSHA256(filePath, m.SHA256)
	if err != nil {
		return err
	}
	// Re-verify signature directly against computed digest as defense in depth.
	mCopy := m
	mCopy.SHA256 = actual
	return VerifyManifestSignature(mCopy, pub)
}
