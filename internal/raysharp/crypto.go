package raysharp

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
)

const (
	defaultTransKeyIter = 10086
	hkdfInfoKey         = "expand key"
	hkdfInfoIV          = "expand iv"
)

// TransKeyItem represents one ephemeral key material entry returned by
// POST /API/Maintenance/TransKey/Get.
type TransKeyItem struct {
	Type string `json:"type"`
	Seq  int64  `json:"seq"`
	Iter int    `json:"iter"`
	Key  string `json:"key"`
}

// SecondaryAuthBlock is the base_secondary_authentication object required by
// privileged Raysharp HTTP JSON API V1.0 endpoints (Disk/Format, User/Set,
// Password/Set, ParamManagement/Get, Maintenance/Reset/Set).
type SecondaryAuthBlock struct {
	Seq    int64  `json:"seq"`
	Cipher string `json:"cipher"`
}

// EncPasswordBlock is the base_enc_password object used to transmit encrypted
// credentials via ephemeral X25519 + HKDF-SHA256 + AES-256-GCM.
type EncPasswordBlock struct {
	Seq     int64  `json:"seq"`
	PeerKey string `json:"peer_key"`
	Cipher  string `json:"cipher"`
}

// decodeBase64URLRaw decodes a Base64URL (padded or unpadded) string into raw
// bytes, with fallback to standard Base64 if standard alphabet characters appear.
func decodeBase64URLRaw(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, fmt.Errorf("raysharp crypto: empty base64 value")
	}
	if b, err := base64.URLEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	trimmed := strings.TrimRight(s, "=")
	if b, err := base64.RawURLEncoding.DecodeString(trimmed); err == nil {
		return b, nil
	}
	if b, err := base64.StdEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	if b, err := base64.RawStdEncoding.DecodeString(trimmed); err == nil {
		return b, nil
	}
	return nil, fmt.Errorf("raysharp crypto: invalid base64 encoding")
}

// decodeBase64StdRaw decodes a standard Base64 (padded or unpadded) string,
// falling back to URL-safe Base64 if needed.
func decodeBase64StdRaw(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, fmt.Errorf("raysharp crypto: empty base64 value")
	}
	if b, err := base64.StdEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	trimmed := strings.TrimRight(s, "=")
	if b, err := base64.RawStdEncoding.DecodeString(trimmed); err == nil {
		return b, nil
	}
	if b, err := base64.URLEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	if b, err := base64.RawURLEncoding.DecodeString(trimmed); err == nil {
		return b, nil
	}
	return nil, fmt.Errorf("raysharp crypto: invalid base64 encoding")
}

// ComputeSecondaryAuthCipher computes Raysharp's PBKDF2-HMAC-SHA256 secondary
// authentication cipher:
//
//	saltBytes = base64url_decode(saltB64URL)
//	cipher    = base64_std(PBKDF2-HMAC-SHA256(utf8(secret), saltBytes, iter, 32))
//
// Passing the raw decoded salt bytes (not the ASCII base64 string) matches
// Raysharp core.js / sdk_se_wasm.wasm verified on N10256N and VC31 firmware.
func ComputeSecondaryAuthCipher(secret, saltB64URL string, iter int) (string, error) {
	if iter <= 0 {
		iter = defaultTransKeyIter
	}
	saltBytes, err := decodeBase64URLRaw(saltB64URL)
	if err != nil {
		return "", fmt.Errorf("raysharp secondary auth salt: %w", err)
	}
	dk, err := pbkdf2.Key(sha256.New, secret, saltBytes, iter, 32)
	if err != nil {
		return "", fmt.Errorf("raysharp secondary auth pbkdf2: %w", err)
	}
	return base64.StdEncoding.EncodeToString(dk), nil
}

// EncryptWithX25519PubKey encrypts plaintext using an ephemeral X25519 keypair,
// HKDF-Expand-SHA256 ("expand key" -> 32B AES-256 key, "expand iv" -> 12B GCM
// nonce), and AES-256-GCM formatted in Raysharp's wire layout:
//
//	peer_key = "0" + base64_std(ephemeralPubKey32B)
//	cipher   = "0" + base64_std(ciphertext || iv(12B) || tag(16B))
//
// If ephPriv is nil, a fresh cryptographically random X25519 key is generated.
func EncryptWithX25519PubKey(plaintext, serverPubKeyPrefixed string, ephPriv *ecdh.PrivateKey) (peerKey, cipherStr string, err error) {
	rawKeyStr := strings.TrimSpace(serverPubKeyPrefixed)
	if len(rawKeyStr) > 1 && rawKeyStr[0] == '0' {
		rawKeyStr = rawKeyStr[1:]
	}
	pubBytes, err := decodeBase64StdRaw(rawKeyStr)
	if err != nil {
		return "", "", fmt.Errorf("raysharp x25519 server pubkey decode: %w", err)
	}
	curve := ecdh.X25519()
	remotePub, err := curve.NewPublicKey(pubBytes)
	if err != nil {
		return "", "", fmt.Errorf("raysharp x25519 server pubkey parse: %w", err)
	}
	if ephPriv == nil {
		ephPriv, err = curve.GenerateKey(rand.Reader)
		if err != nil {
			return "", "", fmt.Errorf("raysharp x25519 ephemeral keygen: %w", err)
		}
	}
	shared, err := ephPriv.ECDH(remotePub)
	if err != nil {
		return "", "", fmt.Errorf("raysharp x25519 ecdh: %w", err)
	}
	aesKey, err := hkdf.Expand(sha256.New, shared, hkdfInfoKey, 32)
	if err != nil {
		return "", "", fmt.Errorf("raysharp hkdf key expand: %w", err)
	}
	iv, err := hkdf.Expand(sha256.New, shared, hkdfInfoIV, 12)
	if err != nil {
		return "", "", fmt.Errorf("raysharp hkdf iv expand: %w", err)
	}
	block, err := aes.NewCipher(aesKey)
	if err != nil {
		return "", "", fmt.Errorf("raysharp aes-256 init: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", "", fmt.Errorf("raysharp aes-gcm init: %w", err)
	}
	// Go's gcm.Seal appends tag(16B) directly after ciphertext; Raysharp expects
	// ciphertext || iv(12B) || tag(16B).
	sealed := gcm.Seal(nil, iv, []byte(plaintext), nil)
	tagLen := gcm.Overhead()
	ct := sealed[:len(sealed)-tagLen]
	tag := sealed[len(sealed)-tagLen:]

	blob := make([]byte, 0, len(ct)+len(iv)+len(tag))
	blob = append(blob, ct...)
	blob = append(blob, iv...)
	blob = append(blob, tag...)

	peerKey = "0" + base64.StdEncoding.EncodeToString(ephPriv.PublicKey().Bytes())
	cipherStr = "0" + base64.StdEncoding.EncodeToString(blob)
	return peerKey, cipherStr, nil
}

// GetTransKeys requests ephemeral key material from POST /API/Maintenance/TransKey/Get.
func (c *Client) GetTransKeys(ctx context.Context, types []string) ([]TransKeyItem, error) {
	if len(types) == 0 {
		types = []string{"base_salt"}
	}
	env, err := c.Call(ctx, "Maintenance/TransKey/Get", map[string]any{
		"type": types,
	})
	if err != nil {
		return nil, err
	}
	var payload struct {
		KeyLists      []TransKeyItem `json:"Key_lists"`
		KeyListsLower []TransKeyItem `json:"key_lists"`
	}
	if err := json.Unmarshal(env.Data, &payload); err != nil {
		return nil, fmt.Errorf("raysharp Maintenance/TransKey/Get decode: %w", err)
	}
	if len(payload.KeyLists) > 0 {
		return payload.KeyLists, nil
	}
	return payload.KeyListsLower, nil
}

// SecondaryAuth fetches a fresh base_salt from /API/Maintenance/TransKey/Get
// and computes the PBKDF2-HMAC-SHA256 base_secondary_authentication block.
// If secret is empty, the client's active login credential is used.
func (c *Client) SecondaryAuth(ctx context.Context, secret string) (SecondaryAuthBlock, error) {
	if secret == "" {
		secret = c.currentPassword()
	}
	keys, err := c.GetTransKeys(ctx, []string{"base_salt"})
	if err != nil {
		return SecondaryAuthBlock{}, err
	}
	for _, k := range keys {
		if strings.EqualFold(k.Type, "base_salt") {
			ciph, err := ComputeSecondaryAuthCipher(secret, k.Key, k.Iter)
			if err != nil {
				return SecondaryAuthBlock{}, err
			}
			return SecondaryAuthBlock{
				Seq:    k.Seq,
				Cipher: ciph,
			}, nil
		}
	}
	return SecondaryAuthBlock{}, fmt.Errorf("raysharp TransKey/Get: missing base_salt entry")
}

// EncryptPassword fetches both base_salt and base_x_public in a single
// /API/Maintenance/TransKey/Get round-trip and returns the secondary auth block
// (derived from adminSecret, defaulting to the client's current credential) and
// the X25519+HKDF+AES-256-GCM encrypted newSecret block.
func (c *Client) EncryptPassword(ctx context.Context, newSecret, adminSecret string) (SecondaryAuthBlock, EncPasswordBlock, error) {
	if adminSecret == "" {
		adminSecret = c.currentPassword()
	}
	keys, err := c.GetTransKeys(ctx, []string{"base_salt", "base_x_public"})
	if err != nil {
		return SecondaryAuthBlock{}, EncPasswordBlock{}, err
	}
	var saltItem, xpubItem *TransKeyItem
	for i := range keys {
		switch strings.ToLower(strings.TrimSpace(keys[i].Type)) {
		case "base_salt":
			saltItem = &keys[i]
		case "base_x_public":
			xpubItem = &keys[i]
		}
	}
	if saltItem == nil {
		return SecondaryAuthBlock{}, EncPasswordBlock{}, fmt.Errorf("raysharp TransKey/Get: missing base_salt entry")
	}
	if xpubItem == nil {
		return SecondaryAuthBlock{}, EncPasswordBlock{}, fmt.Errorf("raysharp TransKey/Get: missing base_x_public entry")
	}

	secCipher, err := ComputeSecondaryAuthCipher(adminSecret, saltItem.Key, saltItem.Iter)
	if err != nil {
		return SecondaryAuthBlock{}, EncPasswordBlock{}, err
	}
	peerKey, encCipher, err := EncryptWithX25519PubKey(newSecret, xpubItem.Key, nil)
	if err != nil {
		return SecondaryAuthBlock{}, EncPasswordBlock{}, err
	}
	return SecondaryAuthBlock{
			Seq:    saltItem.Seq,
			Cipher: secCipher,
		}, EncPasswordBlock{
			Seq:     xpubItem.Seq,
			PeerKey: peerKey,
			Cipher:  encCipher,
		}, nil
}
