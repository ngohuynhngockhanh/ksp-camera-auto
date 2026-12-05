package dahua

import (
	"strings"
	"testing"
)

func TestParseRealm(t *testing.T) {
	// Real capture from a live device.
	body := "Realm:Login to 18038F6DBFE666A3\r\nRandom:166042717d\r\n\r\n"
	realm, random, err := parseRealm(body)
	if err != nil {
		t.Fatalf("parseRealm: %v", err)
	}
	if realm != "Login to 18038F6DBFE666A3" {
		t.Errorf("realm = %q", realm)
	}
	if random != "166042717d" {
		t.Errorf("random = %q", random)
	}
}

func TestParseRealmErrors(t *testing.T) {
	if _, _, err := parseRealm("garbage"); err == nil {
		t.Error("expected error on garbage input")
	}
}

func TestGen1HashShape(t *testing.T) {
	h := gen1Hash("testpass9")
	if len(h) != 8 {
		t.Fatalf("gen1 hash must be 8 chars, got %d (%q)", len(h), h)
	}
	const allowed = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
	for _, r := range h {
		if !strings.ContainsRune(allowed, r) {
			t.Errorf("gen1 hash char %q outside [0-9A-Za-z]", r)
		}
	}
	// Deterministic.
	if gen1Hash("testpass9") != h {
		t.Error("gen1 hash not deterministic")
	}
}

func TestDvripLoginHashFormat(t *testing.T) {
	h := dvripLoginHash("admin", "testpass9", "Login to 18038F6DBFE666A3", "166042717d")
	parts := strings.SplitN(h, "&&", 2)
	if len(parts) != 2 || parts[0] != "admin" {
		t.Fatalf("login hash must start with 'admin&&', got %q", h)
	}
	// tail = 32-char H1 (gen2) + 32-char H2 (md5(user:random:gen1)) = 64 uppercase hex chars.
	tail := parts[1]
	if len(tail) != 64 {
		t.Errorf("expected 64 hex chars after &&, got %d (%q)", len(tail), tail)
	}
	if tail != strings.ToUpper(tail) {
		t.Error("hash tail should be uppercase")
	}
}

// TestDvripLoginHashNetSDKVectors verifies the exact DVRIP v6 two-step MD5
// digest login payload against reference vectors cross-checked byte-for-byte
// with official Dahua NetSDK (CReqBuildLoginPacket::EncryptUserNameAndPasswdForDigestLogin,
// DH_Superencipherment, md5_hexstr), including mixed-case usernames with '_' and '.'.
func TestDvripLoginHashNetSDKVectors(t *testing.T) {
	cases := []struct {
		name     string
		user     string
		pass     string
		realm    string
		random   string
		wantGen1 string
		wantH1   string
		wantH2   string
	}{
		{
			name:     "admin_classic",
			user:     "admin",
			pass:     "testpass9",
			realm:    "Login to 18038F6DBFE666A3",
			random:   "166042717d",
			wantGen1: "0Qvmlgrv",
			wantH1:   "696823300F10541D976D6DD2E2A17A2A",
			wantH2:   "28F1F209136E04818ABC00F588C94BE6",
		},
		{
			name:     "mixed_case_underscore_dot_dvrip_v6",
			user:     "User_2.2",
			pass:     "PassWord!9",
			realm:    "Login to 0123456789abcdef0123456789abcdef",
			random:   "1234567890",
			wantGen1: "VvqpqNB5",
			wantH1:   "14C53B614B5C32D4BCEECE927439BF8B",
			wantH2:   "C3E8BBFDE802FD8DF9FC83303E13B208",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := gen1Hash(tc.pass); got != tc.wantGen1 {
				t.Fatalf("gen1Hash = %q, want %q", got, tc.wantGen1)
			}
			if got := gen2Hash(tc.user, tc.pass, tc.realm, tc.random); got != tc.wantH1 {
				t.Fatalf("gen2Hash (H1) = %q, want %q", got, tc.wantH1)
			}
			gotH2 := dvripGen1ChallengeHash(tc.user, tc.pass, tc.random)
			if gotH2 != tc.wantH2 {
				t.Fatalf("dvripGen1ChallengeHash (H2) = %q, want %q", gotH2, tc.wantH2)
			}
			// Regression guard: H2 must NEVER collapse to the unchallenged md5Upper(gen1Hash(pass)).
			if buggyH2 := md5Upper(tc.wantGen1); gotH2 == buggyH2 {
				t.Fatalf("H2 unexpectedly equals unchallenged md5Upper(gen1): %q", gotH2)
			}
			wantWire := tc.user + "&&" + tc.wantH1 + tc.wantH2
			if gotWire := dvripLoginHash(tc.user, tc.pass, tc.realm, tc.random); gotWire != wantWire {
				t.Fatalf("dvripLoginHash =\n  %q\nwant:\n  %q", gotWire, wantWire)
			}
		})
	}

	// Verify username stays strictly case-sensitive in both H1 and H2.
	upper := dvripLoginHash("User_2.2", "PassWord!9", "Login to 0123456789abcdef0123456789abcdef", "1234567890")
	lower := dvripLoginHash("user_2.2", "PassWord!9", "Login to 0123456789abcdef0123456789abcdef", "1234567890")
	uTail := strings.SplitN(upper, "&&", 2)[1]
	lTail := strings.SplitN(lower, "&&", 2)[1]
	if uTail[:32] == lTail[:32] || uTail[32:] == lTail[32:] {
		t.Fatalf("expected case-sensitive H1 and H2, got upper=%q lower=%q", uTail, lTail)
	}
}

func TestParseLockLeftTime(t *testing.T) {
	cases := []struct {
		name   string
		body   []byte
		want   int
		wantOK bool
	}{
		{name: "standard_crlf", body: []byte("LockLeftTime:1474\r\n"), want: 1474, wantOK: true},
		{name: "nul_prefixed_devtype", body: []byte("NVR4108HS\x00LockLeftTime:1800\r\n"), want: 1800, wantOK: true},
		{name: "lf_and_spaces", body: []byte("LockLeftTime: 600\n"), want: 600, wantOK: true},
		{name: "no_trailing_newline", body: []byte("LockLeftTime:300"), want: 300, wantOK: true},
		{name: "zero_seconds", body: []byte("LockLeftTime:0\r\n"), want: 0, wantOK: true},
		{name: "empty", body: nil, want: 0, wantOK: false},
		{name: "unrelated_body", body: []byte("OtherKey:123\r\n"), want: 0, wantOK: false},
		{name: "non_numeric", body: []byte("LockLeftTime:abc\r\n"), want: 0, wantOK: false},
		{name: "negative", body: []byte("LockLeftTime:-5\r\n"), want: 0, wantOK: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := parseLockLeftTime(tc.body)
			if ok != tc.wantOK || got != tc.want {
				t.Fatalf("parseLockLeftTime(%q) = (%d, %v), want (%d, %v)", tc.body, got, ok, tc.want, tc.wantOK)
			}
		})
	}
}

func TestMd5Upper(t *testing.T) {
	// echo -n "abc" | md5sum -> 900150983cd24fb0d6963f7d28e17f72
	if got := md5Upper("abc"); got != "900150983CD24FB0D6963F7D28E17F72" {
		t.Errorf("md5Upper(abc) = %s", got)
	}
}

func TestFormatOfNavigation(t *testing.T) {
	table := []any{
		map[string]any{
			"MainFormat":  []any{map[string]any{"Video": map[string]any{"Width": float64(1920)}}},
			"ExtraFormat": []any{map[string]any{"Video": map[string]any{"Width": float64(640)}}},
		},
	}
	main, err := formatOf(table, 0, StreamMain)
	if err != nil {
		t.Fatalf("main: %v", err)
	}
	if toInt(main["Video"].(map[string]any)["Width"]) != 1920 {
		t.Error("wrong main format")
	}
	sub, err := formatOf(table, 0, StreamSub1)
	if err != nil {
		t.Fatalf("sub1: %v", err)
	}
	if toInt(sub["Video"].(map[string]any)["Width"]) != 640 {
		t.Error("wrong sub format")
	}
	if _, err := formatOf(table, 5, StreamMain); err == nil {
		t.Error("expected out-of-range channel error")
	}
}

func TestFillFromFormat(t *testing.T) {
	// Numbers come back as float64 and BitRateControl as a plain string,
	// mirroring how encoding/json decodes the device's getConfig response.
	fmtObj := map[string]any{
		"Video": map[string]any{
			"Width":          float64(1920),
			"Height":         float64(1080),
			"FPS":            float64(25),
			"Compression":    "H.265",
			"Profile":        "Main",
			"GOP":            float64(50),
			"BitRate":        float64(4096),
			"BitRateControl": "CBR",
		},
		"Audio": map[string]any{
			"Compression": "AAC",
		},
		"AudioEnable": true,
	}
	var info StreamInfo
	fillFromFormat(&info, fmtObj)

	if info.Width != 1920 || info.Height != 1080 {
		t.Errorf("resolution = %dx%d, want 1920x1080", info.Width, info.Height)
	}
	if info.GOP != 50 {
		t.Errorf("GOP = %d, want 50", info.GOP)
	}
	if info.BitRate != 4096 {
		t.Errorf("BitRate = %d, want 4096", info.BitRate)
	}
	if info.BitRateControl != "CBR" {
		t.Errorf("BitRateControl = %q, want CBR", info.BitRateControl)
	}
	if info.AudioCodec != "AAC" || !info.AudioEnable {
		t.Errorf("audio = %+v", info)
	}
}
