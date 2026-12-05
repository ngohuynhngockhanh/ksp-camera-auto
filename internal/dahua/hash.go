package dahua

import (
	"crypto/md5"
	"fmt"
	"strings"
)

// md5Upper returns the uppercase hex MD5 of s.
func md5Upper(s string) string {
	sum := md5.Sum([]byte(s))
	return strings.ToUpper(fmt.Sprintf("%x", sum))
}

// gen1Hash is Dahua's "sofia" 8-character password hash (gen1), used inside the
// DVRIP login hash. It compresses the 16-byte MD5 of the password into 8 chars
// from the set [0-9A-Za-z]. Ported from mcw0's DahuaHashCreator/_compressor.
func gen1Hash(password string) string {
	sum := md5.Sum([]byte(password)) // 16 bytes
	out := make([]byte, 8)
	for j := 0; j < 8; j++ {
		v := (int(sum[2*j]) + int(sum[2*j+1])) % 62
		switch {
		case v < 10:
			v += 48 // '0'-'9'
		case v < 36:
			v += 55 // 'A'-'Z'
		default:
			v += 61 // 'a'-'z'
		}
		out[j] = byte(v)
	}
	return string(out)
}

// gen2Hash is the Dahua gen2 realm+random MD5 challenge:
//
//	UPPER(MD5(user:random:UPPER(MD5(user:realm:pass))))
//
// realm is the full realm string (e.g. "Login to 18038F6DBFE666A3").
func gen2Hash(user, pass, realm, random string) string {
	inner := md5Upper(user + ":" + realm + ":" + pass)
	return md5Upper(user + ":" + random + ":" + inner)
}

// dvripGen1ChallengeHash computes the second 32-char digest half (H2) of the
// DVRIP v6 two-step login payload:
//
//	UPPER(MD5(user:random:gen1Hash(pass)))
//
// Verified against official Dahua NetSDK
// CReqBuildLoginPacket::EncryptUserNameAndPasswdForDigestLogin (calls
// DH_Superencipherment(pass) followed by MD5HexEncrypt(user, random, gen1)).
// Note: user is case-sensitive and used verbatim (including '_' and '.').
func dvripGen1ChallengeHash(user, pass, random string) string {
	return md5Upper(user + ":" + random + ":" + gen1Hash(pass))
}

// dvripLoginHash assembles the DVRIP two-step MD5 digest login payload:
//
//	username + "&&" + H1 + H2
//
// where:
//
//	H1 = UPPER(MD5(user:random:UPPER(MD5(user:realm:pass))))   (Gen2)
//	H2 = UPPER(MD5(user:random:gen1Hash(pass)))                (Gen1/Sofia)
//
// Devices storing a Gen2 password hash validate H1; devices/accounts using a
// legacy Gen1 hash (or validating both halves) require H2 to include the
// "user:random:" challenge prefix per Dahua NetSDK.
func dvripLoginHash(user, pass, realm, random string) string {
	return user + "&&" + gen2Hash(user, pass, realm, random) + dvripGen1ChallengeHash(user, pass, random)
}
