// Package tplink implements a pure-Go (CGO_ENABLED=0, stdlib crypto) dual-plane
// client for TP-Link VIGI (IPC & NVR1004H/1008H/1016H/2016H) and Tapo
// (C1xx/C2xx/C3xx/C5xx) IP cameras and recorders.
//
// Plane 1 speaks TP-Link's native HTTPS :443 / HTTP :80 JSON-RPC `/stok=<token>/ds`
// protocol supporting both Generation v3 (`encrypt_type: "3"`, SHA-256 challenge +
// `lsk`/`ivb` session key derivation + AES-128-CBC-PKCS7 `securePassthrough` with
// `Seq` and `Tapo_tag` headers) and Legacy MD5 (`hashed: true`) firmware.
//
// Plane 2 provides graceful ONVIF Profile S/T/G fallback (:2020 / :80) through a
// pluggable ONVIFBackend interface (plus a built-in pure-Go SOAP fallback).
package tplink

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

var (
	// ErrInvalidCiphertext indicates malformed base64, non-block-aligned length,
	// or invalid PKCS#7 padding during AES-128-CBC decryption.
	ErrInvalidCiphertext = errors.New("tplink: invalid securePassthrough ciphertext")
)

// GenerateCNonce returns a cryptographically random 16-character uppercase
// hexadecimal client nonce for Generation v3 stok authentication.
func GenerateCNonce() (string, error) {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("tplink: generate cnonce: %w", err)
	}
	return strings.ToUpper(hex.EncodeToString(raw[:])), nil
}

// HashPasswordMD5 computes UPPER(HEX(MD5(plain))) used by legacy TP-Link
// VIGI/Tapo `hashed: true` stok login.
func HashPasswordMD5(plain string) string {
	sum := md5.Sum([]byte(plain))
	return strings.ToUpper(hex.EncodeToString(sum[:]))
}

// HashPasswordSHA256 computes UPPER(HEX(SHA256(plain))) used by Generation v3
// (`encrypt_type: "3"`) TP-Link Tapo & VIGI authentication.
func HashPasswordSHA256(plain string) string {
	sum := sha256.Sum256([]byte(plain))
	return strings.ToUpper(hex.EncodeToString(sum[:]))
}

// ComputeDigestPasswdV3 computes the Generation v3 login digest_passwd:
//
//	UPPER(HEX(SHA256(hashedPwd + cnonce + nonce))) + cnonce + nonce
func ComputeDigestPasswdV3(hashedPwd, cnonce, nonce string) string {
	sum := sha256.Sum256([]byte(hashedPwd + cnonce + nonce))
	return strings.ToUpper(hex.EncodeToString(sum[:])) + cnonce + nonce
}

// DeriveSessionKeysV3 derives the 16-byte AES-128 key (lsk) and 16-byte CBC IV
// (ivb) for Generation v3 `securePassthrough` envelopes:
//
//	hashedKey = UPPER(HEX(SHA256(hashedPwd + cnonce + nonce)))
//	lsk       = SHA256("lsk" + cnonce + nonce + hashedKey)[0:16]
//	ivb       = SHA256("ivb" + cnonce + nonce + hashedKey)[0:16]
func DeriveSessionKeysV3(hashedPwd, cnonce, nonce string) (lsk, ivb []byte) {
	hkSum := sha256.Sum256([]byte(hashedPwd + cnonce + nonce))
	hashedKey := strings.ToUpper(hex.EncodeToString(hkSum[:]))

	lskSum := sha256.Sum256([]byte("lsk" + cnonce + nonce + hashedKey))
	ivbSum := sha256.Sum256([]byte("ivb" + cnonce + nonce + hashedKey))

	lsk = make([]byte, aes.BlockSize)
	ivb = make([]byte, aes.BlockSize)
	copy(lsk, lskSum[:aes.BlockSize])
	copy(ivb, ivbSum[:aes.BlockSize])
	return lsk, ivb
}

// ComputeTapoTag computes the `Tapo_tag` HTTP authentication header for a
// Generation v3 `securePassthrough` request body and sequence number:
//
//	inner = UPPER(HEX(SHA256(hashedPwd + cnonce)))
//	tag   = UPPER(HEX(SHA256(inner + body + strconv.FormatInt(seq, 10))))
func ComputeTapoTag(hashedPwd, cnonce string, body []byte, seq int64) string {
	innerSum := sha256.Sum256([]byte(hashedPwd + cnonce))
	innerHex := strings.ToUpper(hex.EncodeToString(innerSum[:]))

	h := sha256.New()
	_, _ = h.Write([]byte(innerHex))
	_, _ = h.Write(body)
	_, _ = h.Write([]byte(strconv.FormatInt(seq, 10)))
	return strings.ToUpper(hex.EncodeToString(h.Sum(nil)))
}

// PKCS7Pad appends PKCS#7 padding to data for the given block size (1..255).
func PKCS7Pad(data []byte, blockSize int) []byte {
	if blockSize <= 0 || blockSize > 255 {
		blockSize = aes.BlockSize
	}
	padLen := blockSize - (len(data) % blockSize)
	out := make([]byte, len(data)+padLen)
	copy(out, data)
	for i := len(data); i < len(out); i++ {
		out[i] = byte(padLen)
	}
	return out
}

// PKCS7Unpad validates and strips PKCS#7 padding from data in constant time
// across the padding trailer.
func PKCS7Unpad(data []byte, blockSize int) ([]byte, error) {
	if blockSize <= 0 || blockSize > 255 {
		blockSize = aes.BlockSize
	}
	if len(data) == 0 || len(data)%blockSize != 0 {
		return nil, ErrInvalidCiphertext
	}
	padLen := int(data[len(data)-1])
	if padLen <= 0 || padLen > blockSize || padLen > len(data) {
		return nil, ErrInvalidCiphertext
	}
	var bad byte
	start := len(data) - padLen
	for i := start; i < len(data); i++ {
		bad |= data[i] ^ byte(padLen)
	}
	if subtle.ConstantTimeByteEq(bad, 0) != 1 {
		return nil, ErrInvalidCiphertext
	}
	out := make([]byte, start)
	copy(out, data[:start])
	return out, nil
}

// EncryptAES128CBCBase64 encrypts plaintext with AES-128-CBC + PKCS#7 padding
// using the 16-byte lsk and ivb and returns standard Base64 ciphertext.
func EncryptAES128CBCBase64(lsk, ivb, plaintext []byte) (string, error) {
	if len(lsk) != aes.BlockSize || len(ivb) != aes.BlockSize {
		return "", fmt.Errorf("tplink: invalid AES-128 key/IV length (%d/%d)", len(lsk), len(ivb))
	}
	block, err := aes.NewCipher(lsk)
	if err != nil {
		return "", fmt.Errorf("tplink: aes cipher: %w", err)
	}
	padded := PKCS7Pad(plaintext, aes.BlockSize)
	dst := make([]byte, len(padded))
	mode := cipher.NewCBCEncrypter(block, ivb)
	mode.CryptBlocks(dst, padded)
	return base64.StdEncoding.EncodeToString(dst), nil
}

// DecryptAES128CBCBase64 decodes standard Base64 ciphertext, decrypts it with
// AES-128-CBC using the 16-byte lsk and ivb, and removes PKCS#7 padding.
func DecryptAES128CBCBase64(lsk, ivb []byte, b64Cipher string) ([]byte, error) {
	if len(lsk) != aes.BlockSize || len(ivb) != aes.BlockSize {
		return nil, fmt.Errorf("tplink: invalid AES-128 key/IV length (%d/%d)", len(lsk), len(ivb))
	}
	cleaned := strings.TrimSpace(b64Cipher)
	if cleaned == "" {
		return nil, ErrInvalidCiphertext
	}
	raw, err := base64.StdEncoding.DecodeString(cleaned)
	if err != nil || len(raw) == 0 || len(raw)%aes.BlockSize != 0 {
		return nil, ErrInvalidCiphertext
	}
	block, err := aes.NewCipher(lsk)
	if err != nil {
		return nil, fmt.Errorf("tplink: aes cipher: %w", err)
	}
	plain := make([]byte, len(raw))
	mode := cipher.NewCBCDecrypter(block, ivb)
	mode.CryptBlocks(plain, raw)
	unpadded, err := PKCS7Unpad(plain, aes.BlockSize)
	if err != nil {
		// Fallback for older firmware variants that occasionally pad with trailing NULs
		// around a JSON object when strict PKCS#7 fails.
		trimmed := bytes.TrimRight(plain, "\x00")
		if len(trimmed) > 1 && trimmed[0] == '{' && trimmed[len(trimmed)-1] == '}' {
			out := make([]byte, len(trimmed))
			copy(out, trimmed)
			return out, nil
		}
		return nil, ErrInvalidCiphertext
	}
	return unpadded, nil
}

// ZeroBytes overwrites sensitive key material in place.
func ZeroBytes(b []byte) {
	for i := range b {
		b[i] = 0
	}
}
