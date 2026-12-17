//go:build windows

package config

import (
	"bytes"
	"encoding/base64"
	"errors"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	cryptProtectUIForbid     uint32 = 0x01
	cryptProtectLocalMachine uint32 = 0x04
)

var dpapiPrefix = []byte("dpapi:v1:")

// sealKeyBytes protects the 32-byte AES master key with Windows DPAPI.
// It tries CurrentUser scope (CRYPTPROTECT_UI_FORBID) first and falls back to
// LocalMachine scope (CRYPTPROTECT_UI_FORBID | CRYPTPROTECT_LOCAL_MACHINE) for
// non-interactive Windows Service / OpenSSH sessions where CurrentUser DPAPI
// returns ERROR_ACCESS_DENIED.
func sealKeyBytes(raw []byte) ([]byte, error) {
	if len(raw) == 0 {
		return nil, errors.New("empty key")
	}
	var inBlob windows.DataBlob
	inBlob.Size = uint32(len(raw))
	inBlob.Data = &raw[0]
	var outBlob windows.DataBlob
	if err := windows.CryptProtectData(&inBlob, nil, nil, 0, nil, cryptProtectUIForbid, &outBlob); err != nil {
		if err2 := windows.CryptProtectData(&inBlob, nil, nil, 0, nil, cryptProtectUIForbid|cryptProtectLocalMachine, &outBlob); err2 != nil {
			return nil, err2
		}
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(outBlob.Data)))
	sealed := unsafe.Slice(outBlob.Data, outBlob.Size)
	encoded := make([]byte, len(dpapiPrefix)+base64.StdEncoding.EncodedLen(len(sealed)))
	copy(encoded, dpapiPrefix)
	base64.StdEncoding.Encode(encoded[len(dpapiPrefix):], sealed)
	return encoded, nil
}

// unsealKeyBytes reverses sealKeyBytes. Legacy raw 32-byte keyfiles remain readable for migration.
func unsealKeyBytes(stored []byte) ([]byte, error) {
	if !bytes.HasPrefix(stored, dpapiPrefix) {
		return stored, nil
	}
	enc := bytes.TrimSpace(stored[len(dpapiPrefix):])
	cipherBytes := make([]byte, base64.StdEncoding.DecodedLen(len(enc)))
	n, err := base64.StdEncoding.Decode(cipherBytes, enc)
	if err != nil {
		return nil, err
	}
	cipherBytes = cipherBytes[:n]
	if len(cipherBytes) == 0 {
		return nil, errors.New("empty dpapi payload")
	}
	var inBlob windows.DataBlob
	inBlob.Size = uint32(len(cipherBytes))
	inBlob.Data = &cipherBytes[0]
	var outBlob windows.DataBlob
	if err := windows.CryptUnprotectData(&inBlob, nil, nil, 0, nil, cryptProtectUIForbid, &outBlob); err != nil {
		return nil, err
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(outBlob.Data)))
	plain := make([]byte, outBlob.Size)
	copy(plain, unsafe.Slice(outBlob.Data, outBlob.Size))
	return plain, nil
}
