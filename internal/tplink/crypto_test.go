package tplink

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/md5"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"
	"testing"
)

const (
	cryptoFixtureAuth   = "TapoSampleCred#2026"
	cryptoFixtureCNonce = "A1B2C3D4E5F60718"
	cryptoFixtureNonce  = "9988776655443322"
)

func TestGenerateCNonce(t *testing.T) {
	c1, err := GenerateCNonce()
	if err != nil {
		t.Fatalf("GenerateCNonce: %v", err)
	}
	c2, err := GenerateCNonce()
	if err != nil {
		t.Fatalf("GenerateCNonce #2: %v", err)
	}
	if len(c1) != 16 || len(c2) != 16 {
		t.Fatalf("expected 16-char cnonce, got %q and %q", c1, c2)
	}
	if c1 != strings.ToUpper(c1) {
		t.Fatalf("expected uppercase hex cnonce, got %q", c1)
	}
	if _, err := hex.DecodeString(c1); err != nil {
		t.Fatalf("cnonce is not valid hex: %v", err)
	}
	if c1 == c2 {
		t.Fatalf("two random cnonces unexpectedly collided: %q", c1)
	}
}

func TestHashPasswordVectors(t *testing.T) {
	// Known RFC 1321 MD5("abc") and FIPS 180-4 SHA256("abc").
	wantMD5 := "900150983CD24FB0D6963F7D28E17F72"
	if got := HashPasswordMD5("abc"); got != wantMD5 {
		t.Fatalf("HashPasswordMD5(abc) = %q, want %q", got, wantMD5)
	}
	wantSHA := "BA7816BF8F01CFEA414140DE5DAE2223B00361A396177A9CB410FF61F20015AD"
	if got := HashPasswordSHA256("abc"); got != wantSHA {
		t.Fatalf("HashPasswordSHA256(abc) = %q, want %q", got, wantSHA)
	}

	// Verify MD5 and SHA256 helpers match stdlib directly for arbitrary fixture.
	m := md5.Sum([]byte(cryptoFixtureAuth))
	if got := HashPasswordMD5(cryptoFixtureAuth); got != strings.ToUpper(hex.EncodeToString(m[:])) {
		t.Fatalf("MD5 mismatch: %q", got)
	}
	s := sha256.Sum256([]byte(cryptoFixtureAuth))
	if got := HashPasswordSHA256(cryptoFixtureAuth); got != strings.ToUpper(hex.EncodeToString(s[:])) {
		t.Fatalf("SHA256 mismatch: %q", got)
	}
}

func TestDigestAndSessionKeyDerivationV3(t *testing.T) {
	hp := HashPasswordSHA256(cryptoFixtureAuth)
	dig := ComputeDigestPasswdV3(hp, cryptoFixtureCNonce, cryptoFixtureNonce)

	wantSuffix := cryptoFixtureCNonce + cryptoFixtureNonce
	if !strings.HasSuffix(dig, wantSuffix) {
		t.Fatalf("digest_passwd %q missing cnonce+nonce suffix %q", dig, wantSuffix)
	}
	if len(dig) != 64+len(wantSuffix) {
		t.Fatalf("unexpected digest_passwd length %d", len(dig))
	}

	lsk, ivb := DeriveSessionKeysV3(hp, cryptoFixtureCNonce, cryptoFixtureNonce)
	if len(lsk) != aes.BlockSize || len(ivb) != aes.BlockSize {
		t.Fatalf("unexpected key/iv length %d/%d", len(lsk), len(ivb))
	}
	if bytes.Equal(lsk, ivb) {
		t.Fatal("lsk and ivb must be distinct")
	}

	// Verify determinism and nonce sensitivity.
	lsk2, ivb2 := DeriveSessionKeysV3(hp, cryptoFixtureCNonce, cryptoFixtureNonce)
	if !bytes.Equal(lsk, lsk2) || !bytes.Equal(ivb, ivb2) {
		t.Fatal("DeriveSessionKeysV3 not deterministic")
	}
	lskDiff, _ := DeriveSessionKeysV3(hp, cryptoFixtureCNonce, "1111222233334444")
	if bytes.Equal(lsk, lskDiff) {
		t.Fatal("changing nonce did not change lsk")
	}
}

func TestComputeTapoTag(t *testing.T) {
	hp := HashPasswordSHA256(cryptoFixtureAuth)
	body := []byte(`{"method":"securePassthrough","params":{"request":"AAAA"}}`)
	tag1 := ComputeTapoTag(hp, cryptoFixtureCNonce, body, 100)
	tag2 := ComputeTapoTag(hp, cryptoFixtureCNonce, body, 101)
	if len(tag1) != 64 || tag1 != strings.ToUpper(tag1) {
		t.Fatalf("unexpected Tapo_tag format: %q", tag1)
	}
	if tag1 == tag2 {
		t.Fatal("Tapo_tag must change when Seq increments")
	}
}

func TestPKCS7AndAES128CBCRoundTrip(t *testing.T) {
	hp := HashPasswordSHA256(cryptoFixtureAuth)
	lsk, ivb := DeriveSessionKeysV3(hp, cryptoFixtureCNonce, cryptoFixtureNonce)

	lengths := []int{0, 1, 7, 15, 16, 17, 31, 32, 128, 1024}
	for _, n := range lengths {
		plain := bytes.Repeat([]byte("A"), n)
		enc, err := EncryptAES128CBCBase64(lsk, ivb, plain)
		if err != nil {
			t.Fatalf("encrypt len=%d: %v", n, err)
		}
		dec, err := DecryptAES128CBCBase64(lsk, ivb, enc)
		if err != nil {
			t.Fatalf("decrypt len=%d: %v", n, err)
		}
		if !bytes.Equal(dec, plain) {
			t.Fatalf("round-trip mismatch len=%d: got %d bytes", n, len(dec))
		}
	}

	// Corrupt padding rejection.
	if _, err := PKCS7Unpad([]byte{1, 2, 3, 4}, 16); !errors.Is(err, ErrInvalidCiphertext) {
		t.Fatalf("expected ErrInvalidCiphertext for non-multiple block, got %v", err)
	}
	badPad := make([]byte, 16)
	badPad[15] = 4
	badPad[14] = 4
	badPad[13] = 3 // corrupted
	badPad[12] = 4
	if _, err := PKCS7Unpad(badPad, 16); !errors.Is(err, ErrInvalidCiphertext) {
		t.Fatalf("expected ErrInvalidCiphertext for corrupted pad, got %v", err)
	}

	// Bad key/IV length errors.
	if _, err := EncryptAES128CBCBase64([]byte("short"), ivb, []byte("hi")); err == nil {
		t.Fatal("expected error for short AES-128 key")
	}
	if _, err := DecryptAES128CBCBase64(lsk, []byte("short"), "AAAA"); err == nil {
		t.Fatal("expected error for short AES-128 IV")
	}

	// NUL-padded JSON firmware fallback.
	jsonPlain := []byte(`{"error_code":0}`)
	nulBlock := make([]byte, 32)
	copy(nulBlock, jsonPlain)
	blk, _ := aes.NewCipher(lsk)
	dst := make([]byte, len(nulBlock))
	cipher.NewCBCEncrypter(blk, ivb).CryptBlocks(dst, nulBlock)
	decNul, err := DecryptAES128CBCBase64(lsk, ivb, base64.StdEncoding.EncodeToString(dst))
	if err != nil {
		t.Fatalf("NUL-padded JSON decrypt failed: %v", err)
	}
	if !bytes.Equal(decNul, jsonPlain) {
		t.Fatalf("got %q, want %q", decNul, jsonPlain)
	}

	// ZeroBytes wipes keys in place.
	ZeroBytes(lsk)
	for i, b := range lsk {
		if b != 0 {
			t.Fatalf("ZeroBytes left non-zero byte at %d", i)
		}
	}
}
