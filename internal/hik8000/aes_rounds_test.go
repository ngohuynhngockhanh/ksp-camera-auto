package hik8000

import (
	"bytes"
	"crypto/aes"
	"encoding/hex"
	"testing"
)

func TestAES128RoundsNISTVector(t *testing.T) {
	// FIPS-197 Appendix C.1 AES-128 test vector.
	keyBytes, _ := hex.DecodeString("000102030405060708090a0b0c0d0e0f")
	ptBytes, _ := hex.DecodeString("00112233445566778899aabbccddeeff")
	wantCTBytes, _ := hex.DecodeString("69c4e0d86a7b0430d8cdb78070b4c55a")

	var key, pt, wantCT [16]byte
	copy(key[:], keyBytes)
	copy(pt[:], ptBytes)
	copy(wantCT[:], wantCTBytes)

	gotCT := AES128EncryptRounds(pt, key, 10)
	if gotCT != wantCT {
		t.Fatalf("AES-128 10R encrypt mismatch:\n got: %x\nwant: %x", gotCT, wantCT)
	}
	gotPT := AES128DecryptRounds(gotCT, key, 10)
	if gotPT != pt {
		t.Fatalf("AES-128 10R decrypt mismatch:\n got: %x\nwant: %x", gotPT, pt)
	}

	// Cross-check against Go stdlib crypto/aes across multiple keys/blocks.
	for i := 0; i < 16; i++ {
		var k, b [16]byte
		for j := 0; j < 16; j++ {
			k[j] = byte(i*17 + j*13 + 5)
			b[j] = byte(i*31 + j*7 + 1)
		}
		blk, err := aes.NewCipher(k[:])
		if err != nil {
			t.Fatal(err)
		}
		var stdCT [16]byte
		blk.Encrypt(stdCT[:], b[:])
		if ourCT := AES128EncryptRounds(b, k, 10); ourCT != stdCT {
			t.Fatalf("case %d: our 10R %x != stdlib %x", i, ourCT, stdCT)
		}
		if ourPT := AES128DecryptRounds(stdCT, k, 10); ourPT != b {
			t.Fatalf("case %d: our 10R decrypt %x != %x", i, ourPT, b)
		}
	}
}

func TestAES128ReducedRounds3And4(t *testing.T) {
	key := [16]byte{0x2b, 0x7e, 0x15, 0x16, 0x28, 0xae, 0xd2, 0xa6, 0xab, 0xf7, 0x15, 0x88, 0x09, 0xcf, 0x4f, 0x3c}
	pt := [16]byte{0x32, 0x43, 0xf6, 0xa8, 0x88, 0x5a, 0x30, 0x8d, 0x31, 0x31, 0x98, 0xa2, 0xe0, 0x37, 0x07, 0x34}

	ct3 := AES128EncryptRounds(pt, key, 3)
	ct4 := AES128EncryptRounds(pt, key, 4)
	ct10 := AES128EncryptRounds(pt, key, 10)

	if ct3 == pt || ct4 == pt || ct3 == ct4 || ct4 == ct10 || ct3 == ct10 {
		t.Fatalf("expected distinct ciphertexts for Nr=3,4,10: ct3=%x ct4=%x ct10=%x", ct3, ct4, ct10)
	}
	if dec3 := AES128DecryptRounds(ct3, key, 3); dec3 != pt {
		t.Fatalf("Nr=3 roundtrip mismatch: got %x want %x", dec3, pt)
	}
	if dec4 := AES128DecryptRounds(ct4, key, 4); dec4 != pt {
		t.Fatalf("Nr=4 roundtrip mismatch: got %x want %x", dec4, pt)
	}
}

func TestComputeCheckSum(t *testing.T) {
	mac := [6]byte{0x02, 0x11, 0x22, 0x33, 0x44, 0x55}
	key := [16]byte{'c', 'h', 'a', 'l', 'l', 'e', 'n', 'g', 'e', '1', '2', '3', '4', '5', '6', '7'}

	cs1 := computeCheckSum(0x12345678, 0, CmdGetDeviceCfgV40, 1000, mac, key)
	cs2 := computeCheckSum(0x12345678, 0, CmdGetDeviceCfgV40, 1005, mac, key)
	if cs2-cs1 != 5 {
		t.Fatalf("devTimeTick offset mismatch: cs1=%d cs2=%d diff=%d", cs1, cs2, cs2-cs1)
	}

	// Changing userIndexSeed, cmd, MAC, or key must alter the checksum.
	if cs := computeCheckSum(0x12345678, 42, CmdGetDeviceCfgV40, 1000, mac, key); cs == cs1 {
		t.Fatal("userIndexSeed had no effect on checksum")
	}
	if cs := computeCheckSum(0x12345678, 0, CmdSTDXMLGet, 1000, mac, key); cs == cs1 {
		t.Fatal("command had no effect on checksum")
	}
	mac2 := mac
	mac2[0] ^= 0xFF
	if cs := computeCheckSum(0x12345678, 0, CmdGetDeviceCfgV40, 1000, mac2, key); cs == cs1 {
		t.Fatal("MAC had no effect on checksum")
	}
}

func TestMessageECBRoundtrip(t *testing.T) {
	key := DeriveStreamKey("session-key-1234", StreamKeyRawZeroPad)
	for _, n := range []int{1, 15, 16, 17, 31, 32, 63, 64, 129} {
		orig := make([]byte, n)
		for i := range orig {
			orig[i] = byte(i*7 + 3)
		}
		ct := encryptMessageECB(orig, key)
		if len(ct)%16 != 0 || len(ct) < n {
			t.Fatalf("n=%d: invalid padded ciphertext len %d", n, len(ct))
		}
		dec := append([]byte(nil), ct...)
		decryptMessageECBInPlace(dec, key)
		if !bytes.Equal(dec[:n], orig) {
			t.Fatalf("n=%d: decrypted prefix mismatch", n)
		}
		for i := n; i < len(dec); i++ {
			if dec[i] != 0 {
				t.Fatalf("n=%d: expected zero pad at %d, got 0x%02x", n, i, dec[i])
			}
		}
	}
}

func TestHikAESCapAndTrailingBytes(t *testing.T) {
	key := DeriveStreamKey("ABCDEF", StreamKeyRawZeroPad)
	buf := make([]byte, 4096+37)
	for i := range buf {
		buf[i] = byte(i*13 + 7)
	}
	orig := append([]byte(nil), buf...)

	for _, rounds := range []int{3, 10} {
		work := append([]byte(nil), orig...)
		hikAESEncryptInPlace(work, key, rounds)

		// First 4096 bytes must change; bytes >= 4096 must remain untouched.
		if bytes.Equal(work[:4096], orig[:4096]) {
			t.Fatalf("rounds=%d: first 4096 bytes unchanged", rounds)
		}
		if !bytes.Equal(work[4096:], orig[4096:]) {
			t.Fatalf("rounds=%d: bytes past 4096 cap were mutated", rounds)
		}

		hikAESDecryptInPlace(work, key, rounds)
		if !bytes.Equal(work, orig) {
			t.Fatalf("rounds=%d: roundtrip mismatch", rounds)
		}
	}

	// Trailing non-16-aligned tail (< 4096) must remain untouched.
	small := make([]byte, 39) // 2 full blocks (32B) + 7 trailing bytes
	for i := range small {
		small[i] = byte(0xA0 + i)
	}
	smallOrig := append([]byte(nil), small...)
	hikAESEncryptInPlace(small, key, 3)
	if !bytes.Equal(small[32:], smallOrig[32:]) {
		t.Fatal("trailing partial block was mutated")
	}
	hikAESDecryptInPlace(small, key, 3)
	if !bytes.Equal(small, smallOrig) {
		t.Fatal("small roundtrip mismatch")
	}
}

func TestDecryptH264Frame3RAnd10R(t *testing.T) {
	key := DeriveStreamKey("ABCDEF", StreamKeyRawZeroPad)

	// Build a multi-NALU frame: SPS (type 7, 36B) + IDR (type 5, 48B) + P-slice (type 1, 40B).
	sps := make([]byte, 36)
	sps[0] = 0x67 // SPS (type 7)
	for i := 1; i < len(sps); i++ {
		sps[i] = byte(0x10 + i)
	}
	idr := make([]byte, 48)
	idr[0] = 0x65 // IDR (type 5)
	for i := 1; i < len(idr); i++ {
		idr[i] = byte(0x40 + i)
	}
	pslice := make([]byte, 40)
	pslice[0] = 0x41 // non-IDR slice (type 1)
	for i := 1; i < len(pslice); i++ {
		pslice[i] = byte(0x80 + i)
	}

	var plain []byte
	plain = append(plain, 0, 0, 0, 1)
	plain = append(plain, sps...)
	plain = append(plain, 0, 0, 0, 1)
	plain = append(plain, idr...)
	plain = append(plain, 0, 0, 0, 1)
	plain = append(plain, pslice...)

	// --- Test 3-round encryption/decryption (SPS fully encrypted; IDR/P only first 16B) ---
	enc3 := append([]byte(nil), plain...)
	// SPS at offset 4..40 (len 36): encrypt [0:16] and [16:36] (i.e. 16..32, tail 32..36 clear)
	hikAESEncryptInPlace(enc3[4:4+16], key, 3)
	hikAESEncryptInPlace(enc3[4+16:4+36], key, 3)
	// IDR at offset 44..92 (len 48): ONLY first 16B encrypted!
	idrOff := 4 + len(sps) + 4
	hikAESEncryptInPlace(enc3[idrOff:idrOff+16], key, 3)
	// P-slice at offset 96..136 (len 40): ONLY first 16B encrypted!
	pOff := idrOff + len(idr) + 4
	hikAESEncryptInPlace(enc3[pOff:pOff+16], key, 3)

	DecryptH264Frame(enc3, key, 3)
	if !bytes.Equal(enc3, plain) {
		t.Fatalf("H.264 3R decrypt mismatch")
	}

	// --- Test 10-round encryption/decryption (all NALUs encrypted up to 4096B) ---
	enc10 := append([]byte(nil), plain...)
	hikAESEncryptInPlace(enc10[4:4+len(sps)], key, 10)
	hikAESEncryptInPlace(enc10[idrOff:idrOff+len(idr)], key, 10)
	hikAESEncryptInPlace(enc10[pOff:pOff+len(pslice)], key, 10)

	DecryptH264Frame(enc10, key, 10)
	if !bytes.Equal(enc10, plain) {
		t.Fatalf("H.264 10R decrypt mismatch")
	}
}

func TestDecryptH265Frame3RAnd10R(t *testing.T) {
	key := DeriveStreamKey("XYZ123", StreamKeyRawZeroPad)

	// HEVC VPS (type 32 -> byte0=0x40, byte1=0x01) + IDR_W_RADL (type 19 -> byte0=0x26, byte1=0x01).
	vps := make([]byte, 34)
	vps[0], vps[1] = 0x40, 0x01
	for i := 2; i < len(vps); i++ {
		vps[i] = byte(0x20 + i)
	}
	idr := make([]byte, 54)
	idr[0], idr[1] = 0x26, 0x01
	for i := 2; i < len(idr); i++ {
		idr[i] = byte(0x70 + i)
	}

	var plain []byte
	plain = append(plain, 0, 0, 0, 1)
	plain = append(plain, vps...)
	plain = append(plain, 0, 0, 0, 1)
	plain = append(plain, idr...)

	idrOff := 4 + len(vps) + 4

	// 3R: 2B HEVC header stays clear, nal[2:18] encrypted.
	enc3 := append([]byte(nil), plain...)
	hikAESEncryptInPlace(enc3[4+2:4+18], key, 3)
	hikAESEncryptInPlace(enc3[idrOff+2:idrOff+18], key, 3)
	if enc3[4] != 0x40 || enc3[5] != 0x01 || enc3[idrOff] != 0x26 || enc3[idrOff+1] != 0x01 {
		t.Fatal("HEVC 2B header should stay clear")
	}
	DecryptH265Frame(enc3, key, 3)
	if !bytes.Equal(enc3, plain) {
		t.Fatal("H.265 3R decrypt mismatch")
	}

	// 10R: 2B HEVC header stays clear, nal[2:] encrypted.
	enc10 := append([]byte(nil), plain...)
	hikAESEncryptInPlace(enc10[4+2:4+len(vps)], key, 10)
	hikAESEncryptInPlace(enc10[idrOff+2:idrOff+len(idr)], key, 10)
	DecryptH265Frame(enc10, key, 10)
	if !bytes.Equal(enc10, plain) {
		t.Fatal("H.265 10R decrypt mismatch")
	}
}

func TestDecryptAudioFrameAACAndG711(t *testing.T) {
	key := DeriveStreamKey("SECRET", StreamKeyRawZeroPad)

	// AAC frame with 7-byte ADTS header + 38 bytes payload.
	aacPlain := make([]byte, 7+38)
	copy(aacPlain[:7], []byte{0xFF, 0xF1, 0x58, 0x40, 0x05, 0xBF, 0xFC})
	for i := 7; i < len(aacPlain); i++ {
		aacPlain[i] = byte(i * 5)
	}
	aacEnc := append([]byte(nil), aacPlain...)
	hikAESEncryptInPlace(aacEnc[7:], key, 10)
	// ADTS header untouched!
	if !bytes.Equal(aacEnc[:7], aacPlain[:7]) {
		t.Fatal("ADTS header mutated during encrypt")
	}
	DecryptAudioFrame(aacEnc, true, key, 10)
	if !bytes.Equal(aacEnc, aacPlain) {
		t.Fatal("AAC 10R decrypt mismatch")
	}

	// G.711 frame: encrypted from offset 0.
	g711Plain := make([]byte, 160)
	for i := range g711Plain {
		g711Plain[i] = byte(0xD5 ^ i)
	}
	g711Enc := append([]byte(nil), g711Plain...)
	hikAESEncryptInPlace(g711Enc, key, 3)
	DecryptAudioFrame(g711Enc, false, key, 3)
	if !bytes.Equal(g711Enc, g711Plain) {
		t.Fatal("G.711 3R decrypt mismatch")
	}
}
