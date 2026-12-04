// Package hik8000 implements a pure-Go (CGO_ENABLED=0) client for the
// Hikvision / EZVIZ native private SDK binary protocol over TCP port 8000 and
// SDK-over-TLS port 8443.
//
// Wire framing, authentication handshake, checksum calculation, STDXMLConfig
// ISAPI tunneling, legacy binary configuration structs, RealPlay MPEG-PS
// streaming, and AES-128-ECB (3/4/10-round) decryption follow the official
// Hikvision HCNetSDK v6.1.9.4 protocol specification.
package hik8000

import (
	"bytes"
	"crypto/aes"
	"crypto/md5"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
)

// Standard FIPS-197 AES S-Box (verified identical in libHCCore.so & libPlayCtrl.so).
var aesSBox = [256]byte{
	0x63, 0x7c, 0x77, 0x7b, 0xf2, 0x6b, 0x6f, 0xc5, 0x30, 0x01, 0x67, 0x2b, 0xfe, 0xd7, 0xab, 0x76,
	0xca, 0x82, 0xc9, 0x7d, 0xfa, 0x59, 0x47, 0xf0, 0xad, 0xd4, 0xa2, 0xaf, 0x9c, 0xa4, 0x72, 0xc0,
	0xb7, 0xfd, 0x93, 0x26, 0x36, 0x3f, 0xf7, 0xcc, 0x34, 0xa5, 0xe5, 0xf1, 0x71, 0xd8, 0x31, 0x15,
	0x04, 0xc7, 0x23, 0xc3, 0x18, 0x96, 0x05, 0x9a, 0x07, 0x12, 0x80, 0xe2, 0xeb, 0x27, 0xb2, 0x75,
	0x09, 0x83, 0x2c, 0x1a, 0x1b, 0x6e, 0x5a, 0xa0, 0x52, 0x3b, 0xd6, 0xb3, 0x29, 0xe3, 0x2f, 0x84,
	0x53, 0xd1, 0x00, 0xed, 0x20, 0xfc, 0xb1, 0x5b, 0x6a, 0xcb, 0xbe, 0x39, 0x4a, 0x4c, 0x58, 0xcf,
	0xd0, 0xef, 0xaa, 0xfb, 0x43, 0x4d, 0x33, 0x85, 0x45, 0xf9, 0x02, 0x7f, 0x50, 0x3c, 0x9f, 0xa8,
	0x51, 0xa3, 0x40, 0x8f, 0x92, 0x9d, 0x38, 0xf5, 0xbc, 0xb6, 0xda, 0x21, 0x10, 0xff, 0xf3, 0xd2,
	0xcd, 0x0c, 0x13, 0xec, 0x5f, 0x97, 0x44, 0x17, 0xc4, 0xa7, 0x7e, 0x3d, 0x64, 0x5d, 0x19, 0x73,
	0x60, 0x81, 0x4f, 0xdc, 0x22, 0x2a, 0x90, 0x88, 0x46, 0xee, 0xb8, 0x14, 0xde, 0x5e, 0x0b, 0xdb,
	0xe0, 0x32, 0x3a, 0x0a, 0x49, 0x06, 0x24, 0x5c, 0xc2, 0xd3, 0xac, 0x62, 0x91, 0x95, 0xe4, 0x79,
	0xe7, 0xc8, 0x37, 0x6d, 0x8d, 0xd5, 0x4e, 0xa9, 0x6c, 0x56, 0xf4, 0xea, 0x65, 0x7a, 0xae, 0x08,
	0xba, 0x78, 0x25, 0x2e, 0x1c, 0xa6, 0xb4, 0xc6, 0xe8, 0xdd, 0x74, 0x1f, 0x4b, 0xbd, 0x8b, 0x8a,
	0x70, 0x3e, 0xb5, 0x66, 0x48, 0x03, 0xf6, 0x0e, 0x61, 0x35, 0x57, 0xb9, 0x86, 0xc1, 0x1d, 0x9e,
	0xe1, 0xf8, 0x98, 0x11, 0x69, 0xd9, 0x8e, 0x94, 0x9b, 0x1e, 0x87, 0xe9, 0xce, 0x55, 0x28, 0xdf,
	0x8c, 0xa1, 0x89, 0x0d, 0xbf, 0xe6, 0x42, 0x68, 0x41, 0x99, 0x2d, 0x0f, 0xb0, 0x54, 0xbb, 0x16,
}

// Standard FIPS-197 AES Inverse S-Box.
var aesInvSBox = [256]byte{
	0x52, 0x09, 0x6a, 0xd5, 0x30, 0x36, 0xa5, 0x38, 0xbf, 0x40, 0xa3, 0x9e, 0x81, 0xf3, 0xd7, 0xfb,
	0x7c, 0xe3, 0x39, 0x82, 0x9b, 0x2f, 0xff, 0x87, 0x34, 0x8e, 0x43, 0x44, 0xc4, 0xde, 0xe9, 0xcb,
	0x54, 0x7b, 0x94, 0x32, 0xa6, 0xc2, 0x23, 0x3d, 0xee, 0x4c, 0x95, 0x0b, 0x42, 0xfa, 0xc3, 0x4e,
	0x08, 0x2e, 0xa1, 0x66, 0x28, 0xd9, 0x24, 0xb2, 0x76, 0x5b, 0xa2, 0x49, 0x6d, 0x8b, 0xd1, 0x25,
	0x72, 0xf8, 0xf6, 0x64, 0x86, 0x68, 0x98, 0x16, 0xd4, 0xa4, 0x5c, 0xcc, 0x5d, 0x65, 0xb6, 0x92,
	0x6c, 0x70, 0x48, 0x50, 0xfd, 0xed, 0xb9, 0xda, 0x5e, 0x15, 0x46, 0x57, 0xa7, 0x8d, 0x9d, 0x84,
	0x90, 0xd8, 0xab, 0x00, 0x8c, 0xbc, 0xd3, 0x0a, 0xf7, 0xe4, 0x58, 0x05, 0xb8, 0xb3, 0x45, 0x06,
	0xd0, 0x2c, 0x1e, 0x8f, 0xca, 0x3f, 0x0f, 0x02, 0xc1, 0xaf, 0xbd, 0x03, 0x01, 0x13, 0x8a, 0x6b,
	0x3a, 0x91, 0x11, 0x41, 0x4f, 0x67, 0xdc, 0xea, 0x97, 0xf2, 0xcf, 0xce, 0xf0, 0xb4, 0xe6, 0x73,
	0x96, 0xac, 0x74, 0x22, 0xe7, 0xad, 0x35, 0x85, 0xe2, 0xf9, 0x37, 0xe8, 0x1c, 0x75, 0xdf, 0x6e,
	0x47, 0xf1, 0x1a, 0x71, 0x1d, 0x29, 0xc5, 0x89, 0x6f, 0xb7, 0x62, 0x0e, 0xaa, 0x18, 0xbe, 0x1b,
	0xfc, 0x56, 0x3e, 0x4b, 0xc6, 0xd2, 0x79, 0x20, 0x9a, 0xdb, 0xc0, 0xfe, 0x78, 0xcd, 0x5a, 0xf4,
	0x1f, 0xdd, 0xa8, 0x33, 0x88, 0x07, 0xc7, 0x31, 0xb1, 0x12, 0x10, 0x59, 0x27, 0x80, 0xec, 0x5f,
	0x60, 0x51, 0x7f, 0xa9, 0x19, 0xb5, 0x4a, 0x0d, 0x2d, 0xe5, 0x7a, 0x9f, 0x93, 0xc9, 0x9c, 0xef,
	0xa0, 0xe0, 0x3b, 0x4d, 0xae, 0x2a, 0xf5, 0xb0, 0xc8, 0xeb, 0xbb, 0x3c, 0x83, 0x53, 0x99, 0x61,
	0x17, 0x2b, 0x04, 0x7e, 0xba, 0x77, 0xd6, 0x26, 0xe1, 0x69, 0x14, 0x63, 0x55, 0x21, 0x0c, 0x7d,
}

// Standard FIPS-197 AES round constants (1-indexed: rcon[1] = 0x01 ... rcon[10] = 0x36).
var aesRcon = [15]byte{
	0x00, 0x01, 0x02, 0x04, 0x08, 0x10, 0x20, 0x40, 0x80, 0x1b, 0x36, 0x6c, 0xd8, 0xab, 0x4d,
}

// defaultCheckSumKey is the fallback 16-byte AES key used by Inter_Aes128Encrypt
// when no session key is provided (little-endian uint64s 0x67b56e1f61a3786a, 0x64ce6fca68fe7aad).
var defaultCheckSumKey = [16]byte{
	0x6a, 0x78, 0xa3, 0x61, 0x1f, 0x6e, 0xb5, 0x67,
	0xad, 0x7a, 0xfe, 0x68, 0xca, 0x6f, 0xce, 0x64,
}

// maxStreamDecryptBytes matches AESLIB_decrypt's 4096-byte (0x1000) per-call cap.
const maxStreamDecryptBytes = 0x1000

var annexB4StartCode = []byte{0x00, 0x00, 0x00, 0x01}

func xtime(b byte) byte {
	if b&0x80 != 0 {
		return (b << 1) ^ 0x1b
	}
	return b << 1
}

func gfMul2(a byte) byte  { return xtime(a) }
func gfMul3(a byte) byte  { return xtime(a) ^ a }
func gfMul4(a byte) byte  { return xtime(xtime(a)) }
func gfMul8(a byte) byte  { return xtime(gfMul4(a)) }
func gfMul9(a byte) byte  { return gfMul8(a) ^ a }
func gfMul11(a byte) byte { return gfMul8(a) ^ gfMul2(a) ^ a }
func gfMul13(a byte) byte { return gfMul8(a) ^ gfMul4(a) ^ a }
func gfMul14(a byte) byte { return gfMul8(a) ^ gfMul4(a) ^ gfMul2(a) }

// aesExpandKey expands a 128-bit key into (rounds+1) 16-byte round keys per FIPS-197.
func aesExpandKey(key [16]byte, rounds int) [][16]byte {
	if rounds < 1 {
		rounds = 1
	}
	if rounds > 14 {
		rounds = 14
	}
	words := (rounds + 1) * 4
	raw := make([]byte, words*4)
	copy(raw[:16], key[:])
	for w := 4; w < words; w++ {
		off := w * 4
		prev := off - 4
		t0, t1, t2, t3 := raw[prev], raw[prev+1], raw[prev+2], raw[prev+3]
		if w&3 == 0 {
			rc := aesRcon[w>>2]
			t0, t1, t2, t3 = aesSBox[t1]^rc, aesSBox[t2], aesSBox[t3], aesSBox[t0]
		}
		p4 := off - 16
		raw[off] = raw[p4] ^ t0
		raw[off+1] = raw[p4+1] ^ t1
		raw[off+2] = raw[p4+2] ^ t2
		raw[off+3] = raw[p4+3] ^ t3
	}
	rk := make([][16]byte, rounds+1)
	for r := 0; r <= rounds; r++ {
		copy(rk[r][:], raw[r*16:(r+1)*16])
	}
	return rk
}

func addRoundKey(s *[16]byte, rk *[16]byte) {
	for i := 0; i < 16; i++ {
		s[i] ^= rk[i]
	}
}

func subBytes(s *[16]byte) {
	for i := 0; i < 16; i++ {
		s[i] = aesSBox[s[i]]
	}
}

func invSubBytes(s *[16]byte) {
	for i := 0; i < 16; i++ {
		s[i] = aesInvSBox[s[i]]
	}
}

func shiftRows(s *[16]byte) {
	s[1], s[5], s[9], s[13] = s[5], s[9], s[13], s[1]
	s[2], s[6], s[10], s[14] = s[10], s[14], s[2], s[6]
	s[3], s[7], s[11], s[15] = s[15], s[3], s[7], s[11]
}

func invShiftRows(s *[16]byte) {
	s[1], s[5], s[9], s[13] = s[13], s[1], s[5], s[9]
	s[2], s[6], s[10], s[14] = s[10], s[14], s[2], s[6]
	s[3], s[7], s[11], s[15] = s[7], s[11], s[15], s[3]
}

func mixColumns(s *[16]byte) {
	for c := 0; c < 16; c += 4 {
		a0, a1, a2, a3 := s[c], s[c+1], s[c+2], s[c+3]
		s[c] = gfMul2(a0) ^ gfMul3(a1) ^ a2 ^ a3
		s[c+1] = a0 ^ gfMul2(a1) ^ gfMul3(a2) ^ a3
		s[c+2] = a0 ^ a1 ^ gfMul2(a2) ^ gfMul3(a3)
		s[c+3] = gfMul3(a0) ^ a1 ^ a2 ^ gfMul2(a3)
	}
}

func invMixColumns(s *[16]byte) {
	for c := 0; c < 16; c += 4 {
		a0, a1, a2, a3 := s[c], s[c+1], s[c+2], s[c+3]
		s[c] = gfMul14(a0) ^ gfMul11(a1) ^ gfMul13(a2) ^ gfMul9(a3)
		s[c+1] = gfMul9(a0) ^ gfMul14(a1) ^ gfMul11(a2) ^ gfMul13(a3)
		s[c+2] = gfMul13(a0) ^ gfMul9(a1) ^ gfMul14(a2) ^ gfMul11(a3)
		s[c+3] = gfMul11(a0) ^ gfMul13(a1) ^ gfMul9(a2) ^ gfMul14(a3)
	}
}

// aes128EncryptBlockRounds encrypts a single 16-byte block using pre-expanded
// round keys for `rounds` FIPS-197 AES-128 rounds (e.g. 3, 4, or 10).
func aes128EncryptBlockRounds(block [16]byte, rk [][16]byte, rounds int) [16]byte {
	s := block
	addRoundKey(&s, &rk[0])
	for r := 1; r < rounds; r++ {
		subBytes(&s)
		shiftRows(&s)
		mixColumns(&s)
		addRoundKey(&s, &rk[r])
	}
	subBytes(&s)
	shiftRows(&s)
	addRoundKey(&s, &rk[rounds])
	return s
}

// aes128DecryptBlockRounds decrypts a single 16-byte block using pre-expanded
// round keys for `rounds` FIPS-197 AES-128 rounds (e.g. 3, 4, or 10).
func aes128DecryptBlockRounds(block [16]byte, rk [][16]byte, rounds int) [16]byte {
	s := block
	addRoundKey(&s, &rk[rounds])
	invShiftRows(&s)
	invSubBytes(&s)
	for r := rounds - 1; r >= 1; r-- {
		addRoundKey(&s, &rk[r])
		invMixColumns(&s)
		invShiftRows(&s)
		invSubBytes(&s)
	}
	addRoundKey(&s, &rk[0])
	return s
}

// AES128EncryptRounds encrypts one 16-byte block with standard FIPS-197 AES-128
// parameterized by round count Nr (typically 3, 4, or 10).
func AES128EncryptRounds(block, key [16]byte, rounds int) [16]byte {
	rk := aesExpandKey(key, rounds)
	return aes128EncryptBlockRounds(block, rk, rounds)
}

// AES128DecryptRounds decrypts one 16-byte block with standard FIPS-197 AES-128
// parameterized by round count Nr (typically 3, 4, or 10).
func AES128DecryptRounds(block, key [16]byte, rounds int) [16]byte {
	rk := aesExpandKey(key, rounds)
	return aes128DecryptBlockRounds(block, rk, rounds)
}

// computeCheckSum implements libHCCore.so ENCRYPT_CheckSumEncrypt:
// 4-round AES-128-ECB over uint64_LE(seed) keyed by sessionChallenge[0:16],
// XOR-folded across 4 little-endian uint32 words, plus synchronized devTimeTick.
func computeCheckSum(userID, userIndexSeed, cmd, devTimeTick uint32, mac [6]byte, key16 [16]byte) uint32 {
	seed := (uint32(mac[0]) & userID) +
		(uint32(mac[1]) & (userID >> 5)) +
		(uint32(mac[2]) & (userID >> 10)) +
		(uint32(mac[3]) & (userID >> 15)) +
		(uint32(mac[4]) & (userID >> 20)) +
		(uint32(mac[5]) & (userID >> 25)) +
		cmd*2 + userIndexSeed

	var block [16]byte
	binary.LittleEndian.PutUint64(block[0:8], uint64(seed))

	ct := AES128EncryptRounds(block, key16, 4)

	w0 := binary.LittleEndian.Uint32(ct[0:4])
	w1 := binary.LittleEndian.Uint32(ct[4:8])
	w2 := binary.LittleEndian.Uint32(ct[8:12])
	w3 := binary.LittleEndian.Uint32(ct[12:16])
	return (w0 ^ w1 ^ w2 ^ w3) + devTimeTick
}

// encryptMessageECB encrypts a post-login request payload with standard 10-round
// AES-128-ECB, zero-padded to the next 16-byte boundary (matching ENCRYPT_LevelFiveEncrypt).
func encryptMessageECB(plaintext []byte, key16 [16]byte) []byte {
	paddedLen := ((len(plaintext) + 15) / 16) * 16
	if paddedLen == 0 {
		paddedLen = 16
	}
	out := make([]byte, paddedLen)
	copy(out, plaintext)

	blk, err := aes.NewCipher(key16[:])
	if err != nil {
		// Unreachable for 16-byte key, fallback to pure-Go rounds.
		rk := aesExpandKey(key16, 10)
		for off := 0; off < paddedLen; off += 16 {
			var b [16]byte
			copy(b[:], out[off:off+16])
			ct := aes128EncryptBlockRounds(b, rk, 10)
			copy(out[off:off+16], ct[:])
		}
		return out
	}
	for off := 0; off < paddedLen; off += 16 {
		blk.Encrypt(out[off:off+16], out[off:off+16])
	}
	return out
}

// decryptMessageECBInPlace decrypts a post-login response payload in-place using
// standard 10-round AES-128-ECB (matching ENCRYPT_LevelFiveDecrypt: full 16-byte blocks only).
func decryptMessageECBInPlace(buf []byte, key16 [16]byte) {
	n := len(buf) &^ 15
	if n == 0 {
		return
	}
	blk, err := aes.NewCipher(key16[:])
	if err != nil {
		rk := aesExpandKey(key16, 10)
		for off := 0; off < n; off += 16 {
			var b [16]byte
			copy(b[:], buf[off:off+16])
			pt := aes128DecryptBlockRounds(b, rk, 10)
			copy(buf[off:off+16], pt[:])
		}
		return
	}
	for off := 0; off < n; off += 16 {
		blk.Decrypt(buf[off:off+16], buf[off:off+16])
	}
}

// hikAESDecryptInPlace implements libPlayCtrl.so AESLIB_decrypt:
// decrypts buf in-place using standard FIPS-197 AES-128-ECB with `rounds` (3 or 10).
// Capped at the first 4096 bytes (0x1000); only full 16-byte blocks are decrypted.
// Trailing (n % 16) bytes and bytes at offset >= 4096 remain untouched.
func hikAESDecryptInPlace(buf []byte, key16 [16]byte, rounds int) {
	if rounds <= 0 || len(buf) < 16 {
		return
	}
	rk := aesExpandKey(key16, rounds)
	hikAESDecryptInPlaceRK(buf, rk, rounds)
}

func hikAESDecryptInPlaceRK(buf []byte, rk [][16]byte, rounds int) {
	n := len(buf)
	if n > maxStreamDecryptBytes {
		n = maxStreamDecryptBytes
	}
	blocks := n >> 4
	for i := 0; i < blocks; i++ {
		off := i << 4
		var b [16]byte
		copy(b[:], buf[off:off+16])
		dec := aes128DecryptBlockRounds(b, rk, rounds)
		copy(buf[off:off+16], dec[:])
	}
}

// hikAESEncryptInPlace is the exact inverse of hikAESDecryptInPlace (used for tests).
func hikAESEncryptInPlace(buf []byte, key16 [16]byte, rounds int) {
	if rounds <= 0 || len(buf) < 16 {
		return
	}
	rk := aesExpandKey(key16, rounds)
	n := len(buf)
	if n > maxStreamDecryptBytes {
		n = maxStreamDecryptBytes
	}
	blocks := n >> 4
	for i := 0; i < blocks; i++ {
		off := i << 4
		var b [16]byte
		copy(b[:], buf[off:off+16])
		enc := aes128EncryptBlockRounds(b, rk, rounds)
		copy(buf[off:off+16], enc[:])
	}
}

// DecryptH264Frame decrypts an assembled Annex-B H.264 access unit in-place,
// matching libPlayCtrl.so CIDMXMPEG2Splitter::DecryptH264Frame (0x2588f0).
//
// Each 4-byte Annex-B start code (00 00 00 01) stays in the clear.
// For rounds == 3: the first 16 bytes of each NALU are decrypted; if the
// decrypted NALU type is neither IDR (5) nor non-IDR slice (1) and len > 16,
// the remainder of the NALU is also decrypted (capped at 4096B, 16B blocks).
// For rounds == 10: each NALU is decrypted (capped at 4096B, 16B blocks).
func DecryptH264Frame(frame []byte, key16 [16]byte, rounds int) {
	if len(frame) < 4 || (rounds != 3 && rounds != 10) {
		return
	}
	rk := aesExpandKey(key16, rounds)
	pos := bytes.Index(frame, annexB4StartCode)
	if pos < 0 {
		return
	}
	for pos+4 <= len(frame) {
		nalStart := pos + 4
		nextRel := bytes.Index(frame[nalStart:], annexB4StartCode)
		var nalEnd int
		if nextRel < 0 {
			nalEnd = len(frame)
		} else {
			nalEnd = nalStart + nextRel
		}
		nal := frame[nalStart:nalEnd]
		if rounds == 3 {
			if len(nal) >= 16 {
				hikAESDecryptInPlaceRK(nal[:16], rk, 3)
				nalType := nal[0] & 0x1F
				if nalType != 5 && nalType != 1 && len(nal) > 16 {
					hikAESDecryptInPlaceRK(nal[16:], rk, 3)
				}
			}
		} else {
			hikAESDecryptInPlaceRK(nal, rk, rounds)
		}
		if nextRel < 0 {
			break
		}
		pos = nalEnd
	}
}

// DecryptH265Frame decrypts an assembled Annex-B H.265/HEVC access unit in-place,
// matching libPlayCtrl.so CIDMXMPEG2Splitter::DecryptH265Frame (0x258792).
//
// Both the 4-byte start code (00 00 00 01) AND the 2-byte HEVC NALU header
// (nal[0:2]) remain in the clear; decryption begins at nal[2:].
func DecryptH265Frame(frame []byte, key16 [16]byte, rounds int) {
	if len(frame) < 4 || (rounds != 3 && rounds != 10) {
		return
	}
	rk := aesExpandKey(key16, rounds)
	pos := bytes.Index(frame, annexB4StartCode)
	if pos < 0 {
		return
	}
	for pos+4 <= len(frame) {
		nalStart := pos + 4
		nextRel := bytes.Index(frame[nalStart:], annexB4StartCode)
		var nalEnd int
		if nextRel < 0 {
			nalEnd = len(frame)
		} else {
			nalEnd = nalStart + nextRel
		}
		nal := frame[nalStart:nalEnd]
		if rounds == 3 {
			if len(nal) >= 18 {
				hikAESDecryptInPlaceRK(nal[2:18], rk, 3)
			}
		} else if len(nal) > 5 {
			hikAESDecryptInPlaceRK(nal[2:], rk, rounds)
		}
		if nextRel < 0 {
			break
		}
		pos = nalEnd
	}
}

// DecryptAudioFrame decrypts a single audio frame in-place, matching
// libPlayCtrl.so CIDMXMPEG2Splitter::ProcessAudioFrame (0x258ca6).
//
// For AAC frames (isAAC == true), the 7-byte ADTS header stays in the clear and
// decryption runs on frame[7:]. For G.711/G.722/PCM, decryption starts at offset 0.
func DecryptAudioFrame(frame []byte, isAAC bool, key16 [16]byte, rounds int) {
	if rounds != 3 && rounds != 10 {
		return
	}
	if isAAC {
		if len(frame) <= 7 {
			return
		}
		hikAESDecryptInPlace(frame[7:], key16, rounds)
		return
	}
	hikAESDecryptInPlace(frame, key16, rounds)
}

// StreamKeyDerivation identifies how a caller secret string (such as an EZVIZ
// 6-character verification code) is expanded into a 16-byte AES-128 stream key.
type StreamKeyDerivation string

const (
	// StreamKeyRawZeroPad copies up to 16 raw bytes and zero-pads the rest
	// (matching PlayM4_SetSecretKey / CMPEG2Splitter::SetDcryptKey).
	StreamKeyRawZeroPad StreamKeyDerivation = "raw_zeropad"
	// StreamKeyMD5Raw uses the 16-byte binary MD5 digest of the secret.
	StreamKeyMD5Raw StreamKeyDerivation = "md5_raw"
	// StreamKeyMD5HexLower16 uses the first 16 ASCII bytes of lowercase hex MD5(secret).
	StreamKeyMD5HexLower16 StreamKeyDerivation = "md5_hex_lower16"
	// StreamKeyMD5HexUpper16 uses the first 16 ASCII bytes of uppercase hex MD5(secret).
	StreamKeyMD5HexUpper16 StreamKeyDerivation = "md5_hex_upper16"
	// StreamKeySHA256Raw16 uses the first 16 bytes of binary SHA-256(secret).
	StreamKeySHA256Raw16 StreamKeyDerivation = "sha256_raw16"
	// StreamKeySHA256HexLower16 uses the first 16 ASCII bytes of lowercase hex SHA-256(secret).
	StreamKeySHA256HexLower16 StreamKeyDerivation = "sha256_hex_lower16"
)

// DeriveStreamKey converts a stream secret string into a 16-byte AES-128 key
// using the requested derivation rule.
func DeriveStreamKey(secret string, mode StreamKeyDerivation) [16]byte {
	var out [16]byte
	switch mode {
	case StreamKeyMD5Raw:
		return md5.Sum([]byte(secret))
	case StreamKeyMD5HexLower16:
		sum := md5.Sum([]byte(secret))
		copy(out[:], hex.EncodeToString(sum[:])[:16])
		return out
	case StreamKeyMD5HexUpper16:
		sum := md5.Sum([]byte(secret))
		h := hex.EncodeToString(sum[:])[:16]
		for i := 0; i < 16; i++ {
			c := h[i]
			if c >= 'a' && c <= 'f' {
				c -= 'a' - 'A'
			}
			out[i] = c
		}
		return out
	case StreamKeySHA256Raw16:
		sum := sha256.Sum256([]byte(secret))
		copy(out[:], sum[:16])
		return out
	case StreamKeySHA256HexLower16:
		sum := sha256.Sum256([]byte(secret))
		copy(out[:], hex.EncodeToString(sum[:])[:16])
		return out
	default:
		copy(out[:], secret)
		return out
	}
}
