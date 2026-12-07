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
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const (
	testFixtureUser     = "admin"
	testFixtureCred     = "FixtureKey#2026"
	testFixtureNewCred  = "RotatedKey#2026"
	testFixtureUserCred = "OperatorKey#2026"
)

func decryptTestX25519Blob(t *testing.T, serverPriv *ecdh.PrivateKey, peerKeyPrefixed, cipherPrefixed string) string {
	t.Helper()
	if !strings.HasPrefix(peerKeyPrefixed, "0") {
		t.Fatalf("expected peer_key prefix '0', got %q", peerKeyPrefixed)
	}
	if !strings.HasPrefix(cipherPrefixed, "0") {
		t.Fatalf("expected cipher prefix '0', got %q", cipherPrefixed)
	}
	peerBytes, err := base64.StdEncoding.DecodeString(peerKeyPrefixed[1:])
	if err != nil {
		t.Fatalf("decode peer_key: %v", err)
	}
	peerPub, err := ecdh.X25519().NewPublicKey(peerBytes)
	if err != nil {
		t.Fatalf("parse peer_key: %v", err)
	}
	shared, err := serverPriv.ECDH(peerPub)
	if err != nil {
		t.Fatalf("ecdh: %v", err)
	}
	aesKey, err := hkdf.Expand(sha256.New, shared, "expand key", 32)
	if err != nil {
		t.Fatalf("hkdf key: %v", err)
	}
	iv, err := hkdf.Expand(sha256.New, shared, "expand iv", 12)
	if err != nil {
		t.Fatalf("hkdf iv: %v", err)
	}
	blob, err := base64.StdEncoding.DecodeString(cipherPrefixed[1:])
	if err != nil {
		t.Fatalf("decode cipher blob: %v", err)
	}
	if len(blob) < 28 {
		t.Fatalf("cipher blob too short: %d", len(blob))
	}
	// Verify Raysharp wire layout: ciphertext || iv(12B) || tag(16B).
	ctLen := len(blob) - 28
	ct := blob[:ctLen]
	embeddedIV := blob[ctLen : ctLen+12]
	tag := blob[ctLen+12:]
	if string(embeddedIV) != string(iv) {
		t.Fatalf("embedded IV does not match HKDF-derived IV")
	}
	block, err := aes.NewCipher(aesKey)
	if err != nil {
		t.Fatalf("aes init: %v", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatalf("gcm init: %v", err)
	}
	sealed := append(append([]byte(nil), ct...), tag...)
	plain, err := gcm.Open(nil, iv, sealed, nil)
	if err != nil {
		t.Fatalf("gcm open: %v", err)
	}
	return string(plain)
}

func TestTransKeyCryptoVectors(t *testing.T) {
	// 1. PBKDF2-HMAC-SHA256 on raw base64url-decoded 32-byte salt
	rawSalt := make([]byte, 32)
	for i := range rawSalt {
		rawSalt[i] = byte(0xa0 + i)
	}
	saltB64URL := base64.URLEncoding.EncodeToString(rawSalt) // 44 chars with '=' padding

	gotCipher, err := ComputeSecondaryAuthCipher(testFixtureCred, saltB64URL, 10086)
	if err != nil {
		t.Fatalf("ComputeSecondaryAuthCipher failed: %v", err)
	}
	wantDK, err := pbkdf2.Key(sha256.New, testFixtureCred, rawSalt, 10086, 32)
	if err != nil {
		t.Fatalf("pbkdf2 reference: %v", err)
	}
	wantCipher := base64.StdEncoding.EncodeToString(wantDK)
	if gotCipher != wantCipher {
		t.Fatalf("PBKDF2 cipher mismatch: got %q want %q", gotCipher, wantCipher)
	}
	// Guard: raw ASCII salt must NOT match decoded salt bytes.
	wrongDK, _ := pbkdf2.Key(sha256.New, testFixtureCred, []byte(saltB64URL), 10086, 32)
	if gotCipher == base64.StdEncoding.EncodeToString(wrongDK) {
		t.Fatalf("PBKDF2 must use decoded raw salt bytes, not ASCII base64 string")
	}

	// 2. X25519 + HKDF-Expand-SHA256 + AES-256-GCM (ct || iv || tag) round-trip
	serverPriv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("server keygen: %v", err)
	}
	serverPubPrefixed := "0" + base64.StdEncoding.EncodeToString(serverPriv.PublicKey().Bytes())
	peerKey, encCipher, err := EncryptWithX25519PubKey(testFixtureNewCred, serverPubPrefixed, nil)
	if err != nil {
		t.Fatalf("EncryptWithX25519PubKey failed: %v", err)
	}
	decrypted := decryptTestX25519Blob(t, serverPriv, peerKey, encCipher)
	if decrypted != testFixtureNewCred {
		t.Fatalf("X25519/AES-GCM round-trip mismatch: got %q want %q", decrypted, testFixtureNewCred)
	}
}

func TestAPIErrorSentinelMapping(t *testing.T) {
	cases := []struct {
		name string
		err  *APIError
		want error
	}{
		{"http401", &APIError{Path: "X/Get", HTTPStatus: 401}, ErrSessionExpired},
		{"one_IE", &APIError{Path: "X/Get", ErrorCode: "one_IE"}, ErrSessionExpired},
		{"session_invalid", &APIError{Path: "X/Get", ErrorCode: "session_invalid"}, ErrSessionExpired},
		{"forced_offline", &APIError{Path: "X/Get", ErrorCode: "forced_offline"}, ErrSessionExpired},
		{"no_permission", &APIError{Path: "X/Set", ErrorCode: "no_permission"}, ErrAuthorityDenied},
		{"overreach", &APIError{Path: "X/Set", ErrorCode: "overreach"}, ErrAuthorityDenied},
		{"current_pwd_error", &APIError{Path: "X/Set", ErrorCode: "current_pwd_error"}, ErrAuthorityDenied},
		{"verify_failed", &APIError{Path: "X/Set", ErrorCode: "verify_failed"}, ErrAuthorityDenied},
		{"http404", &APIError{Path: "X/Get", HTTPStatus: 404, ErrorCode: "not_found"}, ErrUnsupported},
		{"no_support", &APIError{Path: "X/Get", ErrorCode: "no_support"}, ErrUnsupported},
		{"reason_not_support", &APIError{Path: "X/Get", Reason: "Not support"}, ErrUnsupported},
		{"param_error", &APIError{Path: "X/Set", ErrorCode: "param_error"}, ErrInvalidParam},
		{"illegal_param", &APIError{Path: "X/Set", ErrorCode: "illegal_param"}, ErrInvalidParam},
		{"invalid_region", &APIError{Path: "X/Set", ErrorCode: "invalid_region_error"}, ErrInvalidParam},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if !errors.Is(tc.err, tc.want) {
				t.Fatalf("APIError %+v: expected errors.Is(%v), got false", tc.err, tc.want)
			}
		})
	}
}

func TestIPCKeepAlive404EOFRetry(t *testing.T) {
	var hits atomic.Int32
	var forceDropNext atomic.Bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/API/Web/Login":
			w.Header().Set("Set-Cookie", "session_80=test-ka;HttpOnly;path=/")
			w.Header().Set("X-csrftoken", "csrf-ka")
			_, _ = w.Write([]byte(`{"result":"success","device_type":"IPC","data":{}}`))
		case "/API/AlarmConfig/Exception/Get":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"version":"1.0","error_code":"not_found"}`))
			forceDropNext.Store(true)
		case "/API/SystemInfo/Base/Get":
			n := hits.Add(1)
			if forceDropNext.Swap(false) || n == 1 {
				// Simulate IPC abrupt TCP drop on first attempt after 404.
				if hj, ok := w.(http.Hijacker); ok {
					if conn, _, err := hj.Hijack(); err == nil {
						_ = conn.Close()
						return
					}
				}
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"result":"success","data":{"device_type":"IP Camera","p2p_id":"4H3GSGDS6M7HPYPT111A"}}`))
		default:
			_, _ = w.Write([]byte(`{"result":"success","data":{}}`))
		}
	}))
	defer srv.Close()

	cl := NewWithBaseURL(srv.URL, testFixtureUser, testFixtureCred, 5*time.Second)
	ctx := context.Background()

	// 404 on IPC Exception/Get must unwrap to ErrUnsupported.
	_, err := cl.GetExceptions(ctx)
	if !errors.Is(err, ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported on 404, got %v", err)
	}

	// Next read call hits simulated abrupt EOF once and succeeds via single retry!
	base, err := cl.GetSystemBase(ctx)
	if err != nil {
		t.Fatalf("GetSystemBase should have recovered from transient EOF: %v", err)
	}
	if base.P2PID != "4H3GSGDS6M7HPYPT111A" {
		t.Fatalf("unexpected base after retry: %+v", base)
	}
	if hits.Load() < 2 {
		t.Fatalf("expected retry attempt (hits >= 2), got %d", hits.Load())
	}
}

func TestMotionGridResamplingRoundTrip(t *testing.T) {
	in := make([][]bool, CanonicalMotionRows)
	wantCount := 0
	for r := 0; r < CanonicalMotionRows; r++ {
		in[r] = make([]bool, CanonicalMotionCols)
		for c := 0; c < CanonicalMotionCols; c++ {
			if (r+c)%3 == 0 || (r == 0 && c == 21) || (r == 17 && c == 0) {
				in[r][c] = true
				wantCount++
			}
		}
	}
	flat := Grid18x22ToRegionSetting(in, 30, 44, 1600)
	if len(flat) != 1600 {
		t.Fatalf("expected padded region_setting len 1600, got %d", len(flat))
	}
	out, count, full := RegionSettingToGrid18x22(flat, 30, 44)
	if full {
		t.Fatalf("expected full=false for sparse grid")
	}
	if count != wantCount {
		t.Fatalf("cell count mismatch after 18x22->30x44->18x22 round-trip: got %d want %d", count, wantCount)
	}
	for r := 0; r < CanonicalMotionRows; r++ {
		for c := 0; c < CanonicalMotionCols; c++ {
			if out[r][c] != in[r][c] {
				t.Fatalf("cell (%d,%d) mismatch after round-trip: got %v want %v", r, c, out[r][c], in[r][c])
			}
		}
	}
}

func TestSixBugFixesAndExtendedEndpoints(t *testing.T) {
	serverPriv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("keygen: %v", err)
	}
	serverPubPrefixed := "0" + base64.StdEncoding.EncodeToString(serverPriv.PublicKey().Bytes())
	saltRaw := make([]byte, 32)
	for i := range saltRaw {
		saltRaw[i] = byte(i + 1)
	}
	saltB64URL := base64.URLEncoding.EncodeToString(saltRaw)
	wantSecCipher, _ := ComputeSecondaryAuthCipher(testFixtureCred, saltB64URL, 10086)

	var (
		mu              sync.Mutex
		transKeyEnabled = true
		lastFormatReq   map[string]any
		lastPTZCmds     []string
		lastPasswordDec string
		lastPlainPass   string
		lastResetType   string
		lastWorkMode    string
		userRangeCalled bool
		backupRawBytes  = []byte("RAYSHARP-BINARY-PARAM-PAYLOAD-V1")
		usersState      = map[string]map[string]any{
			"ADMIN": {"user_name": "admin", "user_enable": true, "show_user": true, "user_type": "Admin"},
			"USER1": {"user_name": "", "user_enable": false, "show_user": false, "user_type": "User"},
			"USER2": {"user_name": "viewer1", "user_enable": true, "show_user": true, "user_type": "User"},
		}
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var env struct {
			Version string         `json:"version"`
			Data    map[string]any `json:"data"`
		}
		_ = json.NewDecoder(r.Body).Decode(&env)

		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/API/Web/Login" {
			w.Header().Set("Set-Cookie", "session_80=ext-sess;HttpOnly;path=/")
			w.Header().Set("X-csrftoken", "ext-csrf")
			_, _ = w.Write([]byte(`{"result":"success","device_type":"N10256-16HDD","data":{}}`))
			return
		}

		mu.Lock()
		defer mu.Unlock()

		switch r.URL.Path {
		case "/API/Maintenance/TransKey/Get":
			if !transKeyEnabled {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"version":"1.0","error_code":"not_found"}`))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"result": "success",
				"data": map[string]any{
					"Key_lists": []map[string]any{
						{"type": "base_salt", "seq": 77, "iter": 10086, "key": saltB64URL},
						{"type": "base_x_public", "seq": 78, "key": serverPubPrefixed},
					},
				},
			})

		case "/API/StorageConfig/Disk/Get":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"result": "success",
				"data": map[string]any{
					"over_write":      "Auto",
					"hdd_format_type": "AllHddData",
					"disk_info": []map[string]any{
						{
							"id":            1,
							"display_id":    "1",
							"slot_no":       1,
							"model":         "ST4000VX016",
							"serial_no":     "WD-ABC123",
							"firmware":      "CV11",
							"device_type":   "Normal",
							"status":        "Normal",
							"total_size":    3815447,
							"free_size":     1000000,
							"disk_type":     "ReadAndWriteDisk",
							"format_enable": true,
						},
						{
							"id":            2,
							"display_id":    "2",
							"slot_no":       2,
							"model":         "SD-128G",
							"serial_no":     "SD-999",
							"firmware":      "1.0",
							"device_type":   "Sd",
							"status":        "Unformatted",
							"total_size":    122880,
							"free_size":     122880,
							"disk_type":     "ReadOnlyDisk",
							"format_enable": true,
						},
					},
				},
			})

		case "/API/StorageConfig/Disk/Format":
			lastFormatReq = env.Data
			_, _ = w.Write([]byte(`{"result":"success","data":{}}`))

		case "/API/StorageConfig/Disk/Control":
			if info, ok := env.Data["Info"].(map[string]any); ok {
				lastWorkMode, _ = info["disk_type"].(string)
			}
			_, _ = w.Write([]byte(`{"result":"success","data":{}}`))

		case "/API/PreviewChannel/PTZ/Control":
			if cmd, ok := env.Data["cmd"].(string); ok {
				lastPTZCmds = append(lastPTZCmds, cmd)
			}
			_, _ = w.Write([]byte(`{"result":"success","data":{}}`))

		case "/API/Login/Password/Set":
			if enc, ok := env.Data["base_enc_password"].(map[string]any); ok {
				pk, _ := enc["peer_key"].(string)
				cp, _ := enc["cipher"].(string)
				lastPasswordDec = decryptTestX25519Blob(t, serverPriv, pk, cp)
			} else if rawP, ok := env.Data["password"].(string); ok {
				lastPlainPass = rawP
			}
			_, _ = w.Write([]byte(`{"result":"success","data":{}}`))

		case "/API/SystemConfig/User/Range":
			userRangeCalled = true
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"result":"failed","error_code":"forbidden_range"}`))

		case "/API/SystemConfig/User/Get":
			if tStr, _ := env.Data["type"].(string); tStr == "GetPermission" {
				_, _ = w.Write([]byte(`{"result":"success","data":{"live_view":true,"playback":true,"remote_config":false}}`))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"result": "success",
				"data":   map[string]any{"user_info": usersState},
			})

		case "/API/SystemConfig/User/Set":
			slot, _ := env.Data["user_level"].(string)
			if ui, ok := env.Data["user_info"].(map[string]any); ok && slot != "" {
				if sm, ok := ui[slot].(map[string]any); ok {
					usersState[slot] = sm
				}
			}
			_, _ = w.Write([]byte(`{"result":"success","data":{}}`))

		case "/API/Maintenance/ParamManagement/Get":
			auth, _ := env.Data["base_secondary_authentication"].(map[string]any)
			if auth == nil || auth["cipher"] != wantSecCipher {
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"result":"failed","error_code":"verify_failed"}`))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"result": "success",
				"data": map[string]any{
					"file_name": "nvr-n10256.bin",
					"param":     base64.StdEncoding.EncodeToString(backupRawBytes),
				},
			})

		case "/API/Maintenance/Reset/Set":
			lastResetType, _ = env.Data["factory_type"].(string)
			_, _ = w.Write([]byte(`{"result":"success","data":{}}`))

		default:
			_, _ = w.Write([]byte(`{"result":"success","data":{}}`))
		}
	}))
	defer srv.Close()

	cl := NewWithBaseURL(srv.URL, testFixtureUser, testFixtureCred, 5*time.Second)
	ctx := context.Background()

	// Bug #1: GetStorageDisks & GetStorageInfo decode live fields.
	disks, err := cl.GetStorageDisks(ctx)
	if err != nil || len(disks.Disks) != 2 {
		t.Fatalf("GetStorageDisks failed: err=%v len=%d", err, len(disks.Disks))
	}
	if disks.Disks[0].Model != "ST4000VX016" || disks.Disks[0].SerialNo != "WD-ABC123" || disks.Disks[0].TotalSizeMB != 3815447 {
		t.Fatalf("unexpected disk[0]: %+v", disks.Disks[0])
	}
	if disks.Disks[1].DeviceType != "Sd" || disks.Disks[1].Name != "SD-2" {
		t.Fatalf("unexpected disk[1]: %+v", disks.Disks[1])
	}
	stor, err := cl.GetStorageInfo(ctx)
	if err != nil || len(stor) != 2 {
		t.Fatalf("GetStorageInfo failed: err=%v len=%d", err, len(stor))
	}
	if stor[0].Details[0].TotalBytes != int64(3815447)*1024*1024 || stor[0].Details[0].Type != "ReadWrite" {
		t.Fatalf("unexpected storage detail[0]: %+v", stor[0].Details[0])
	}
	if !stor[1].Details[0].IsNeedFormat || stor[1].Details[0].Type != "ReadOnly" {
		t.Fatalf("unexpected storage detail[1]: %+v", stor[1].Details[0])
	}

	// Bug #2: FormatStorage calls StorageConfig/Disk/Format with SecondaryAuth.
	if err := cl.FormatStorage(ctx, "HDD-1"); err != nil {
		t.Fatalf("FormatStorage failed: %v", err)
	}
	mu.Lock()
	if lastFormatReq == nil || lastFormatReq["hdd_format_type"] != "AllHddData" {
		t.Fatalf("unexpected FormatStorage payload: %+v", lastFormatReq)
	}
	if auth, _ := lastFormatReq["base_secondary_authentication"].(map[string]any); auth == nil || auth["cipher"] != wantSecCipher {
		t.Fatalf("FormatStorage missing valid secondary auth: %+v", lastFormatReq)
	}
	mu.Unlock()

	// SetDiskWorkMode maps ReadWrite/ReadOnly/Redundant -> Raysharp wire enum.
	if err := cl.SetDiskWorkMode(ctx, 1, "Redundant"); err != nil {
		t.Fatalf("SetDiskWorkMode failed: %v", err)
	}
	mu.Lock()
	if lastWorkMode != "RedundantDisk" {
		t.Fatalf("expected RedundantDisk, got %q", lastWorkMode)
	}
	mu.Unlock()

	// Bug #3: PTZMove uses ZoomMinus/Add, FocusMinus/Add, IrisMinus/Add + Presets.
	for _, code := range []string{"ZoomWide", "ZoomTele", "FocusNear", "FocusFar", "IrisSmall", "IrisLarge"} {
		if err := cl.PTZMove(ctx, 0, code, 4, true); err != nil {
			t.Fatalf("PTZMove(%s) failed: %v", code, err)
		}
	}
	if err := cl.PTZMove(ctx, 0, "GotoPreset", 5, true); err != nil {
		t.Fatalf("PTZMove(GotoPreset) failed: %v", err)
	}
	if err := cl.PTZMove(ctx, 0, "SetPreset:12", 0, true); err != nil {
		t.Fatalf("PTZMove(SetPreset:12) failed: %v", err)
	}
	if err := cl.PTZMove(ctx, 0, "ClearPreset", 12, true); err != nil {
		t.Fatalf("PTZMove(ClearPreset) failed: %v", err)
	}
	if err := cl.PTZMove(ctx, 0, "InvalidCode", 1, true); !errors.Is(err, ErrInvalidParam) {
		t.Fatalf("expected ErrInvalidParam for InvalidCode, got %v", err)
	}
	wantCmds := []string{
		"Ptz_Cmd_ZoomMinus", "Ptz_Cmd_ZoomAdd",
		"Ptz_Cmd_FocusMinus", "Ptz_Cmd_FocusAdd",
		"Ptz_Cmd_IrisMinus", "Ptz_Cmd_IrisAdd",
		"Ptz_Cmd_CallPreset", "Ptz_Cmd_AddPreset", "Ptz_Cmd_ClearPreset",
	}
	mu.Lock()
	if strings.Join(lastPTZCmds, ",") != strings.Join(wantCmds, ",") {
		t.Fatalf("PTZ cmds mismatch:\n got: %v\nwant: %v", lastPTZCmds, wantCmds)
	}
	mu.Unlock()

	// Bug #6: Users NEVER call User/Range; ADMIN deletion blocked.
	users, err := cl.GetUsers(ctx)
	if err != nil || len(users) != 2 {
		t.Fatalf("GetUsers failed: err=%v users=%+v", err, users)
	}
	if err := cl.CreateUser(ctx, CreateUserParams{Name: "operator2", Secret: testFixtureUserCred}); err != nil {
		t.Fatalf("CreateUser failed: %v", err)
	}
	if err := cl.DeleteUser(ctx, "admin"); !errors.Is(err, ErrInvalidParam) {
		t.Fatalf("expected ErrInvalidParam deleting admin, got %v", err)
	}
	if err := cl.DeleteUser(ctx, "operator2"); err != nil {
		t.Fatalf("DeleteUser failed: %v", err)
	}
	mu.Lock()
	if userRangeCalled {
		t.Fatalf("CRITICAL Bug #6 regression: SystemConfig/User/Range was called!")
	}
	mu.Unlock()

	// Config Backup & Safe Restore (SHA-256 + SizeBytes; restore_defaults only)
	backupMeta, err := cl.ExportConfigBackup(ctx)
	if err != nil {
		t.Fatalf("ExportConfigBackup failed: %v", err)
	}
	wantSum := sha256.Sum256(backupRawBytes)
	if backupMeta.SizeBytes != len(backupRawBytes) || backupMeta.SHA256 != hex.EncodeToString(wantSum[:]) {
		t.Fatalf("unexpected backup meta: %+v", backupMeta)
	}
	preserved, err := cl.RestoreConfigSafe(ctx)
	if err != nil {
		t.Fatalf("RestoreConfigSafe failed: %v", err)
	}
	mu.Lock()
	if lastResetType != "restore_defaults" {
		t.Fatalf("CRITICAL: RestoreConfigSafe must send factory_type=restore_defaults, got %q", lastResetType)
	}
	mu.Unlock()
	if len(preserved) != 2 || preserved[0] != "Network" || preserved[1] != "Users" {
		t.Fatalf("unexpected preserved tables: %v", preserved)
	}

	// Bug #4: ChangePasswordEncrypted uses TransKey X25519+AES-GCM, then falls back on 404.
	if err := cl.ChangePasswordEncrypted(ctx, testFixtureUser, testFixtureNewCred); err != nil {
		t.Fatalf("ChangePasswordEncrypted failed: %v", err)
	}
	mu.Lock()
	if lastPasswordDec != testFixtureNewCred {
		t.Fatalf("decrypted password mismatch: got %q want %q", lastPasswordDec, testFixtureNewCred)
	}
	transKeyEnabled = false
	mu.Unlock()

	if err := cl.ChangePasswordEncrypted(ctx, testFixtureUser, testFixtureCred); err != nil {
		t.Fatalf("ChangePasswordEncrypted plaintext fallback failed: %v", err)
	}
	mu.Lock()
	if lastPlainPass != testFixtureCred {
		t.Fatalf("plaintext fallback mismatch: got %q want %q", lastPlainPass, testFixtureCred)
	}
	mu.Unlock()
}

func TestRaysharpIPCInstantErrUnsupportedWithoutIPChannelGet(t *testing.T) {
	// Live Raysharp 6M019A IPC silently stalls on ChannelConfig/IPChannel/Get until timeout.
	// Verify both GetNVRChannelsLive and GetRemoteDevices detect non-NVR via Login/DeviceInfo/Get
	// (even when Web/Login omits device_type) and return ErrUnsupported without EVER calling IPChannel/Get.
	var ipChannelHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/API/Web/Login":
			w.Header().Set("Set-Cookie", "session_80=mock-ipc-sess;HttpOnly;path=/")
			w.Header().Set("X-csrftoken", "mock-ipc-csrf")
			// Intentionally omit device_type so client must probe Login/DeviceInfo/Get.
			_, _ = w.Write([]byte(`{"result":"success","data":{}}`))
		case "/API/Login/DeviceInfo/Get":
			_, _ = w.Write([]byte(`{"result":"success","data":{"device_type":"IP Camera","channel_num":1}}`))
		case "/API/ChannelConfig/IPChannel/Get":
			ipChannelHits.Add(1)
			t.Errorf("ChannelConfig/IPChannel/Get MUST NOT be called on standalone IPC!")
			w.WriteHeader(http.StatusInternalServerError)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cl := NewWithBaseURL(srv.URL, testFixtureUser, testFixtureCred, 3*time.Second)
	defer cl.Close()
	ctx := context.Background()

	if _, err := cl.GetNVRChannelsLive(ctx); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("GetNVRChannelsLive on IPC = %v, want ErrUnsupported", err)
	}
	if _, err := cl.GetRemoteDevices(ctx); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("GetRemoteDevices on IPC = %v, want ErrUnsupported", err)
	}
	if hits := ipChannelHits.Load(); hits != 0 {
		t.Fatalf("ChannelConfig/IPChannel/Get hit %d times on IPC, want 0", hits)
	}
}

func TestRaysharpFindRecordingsDateFormatAndDiskless(t *testing.T) {
	var mu sync.Mutex
	var lastReq map[string]any
	hasDisk := true
	forceParamErr := false

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/API/Web/Login":
			w.Header().Set("Set-Cookie", "session_80=mock-rec-sess;HttpOnly;path=/")
			w.Header().Set("X-csrftoken", "mock-rec-csrf")
			_, _ = w.Write([]byte(`{"result":"success","device_type":"N10256-16HDD","data":{}}`))
		case "/API/Playback/SearchRecord/Range":
			w.WriteHeader(http.StatusNotFound)
		case "/API/SystemConfig/DateTime/Get":
			_, _ = w.Write([]byte(`{"result":"success","data":{"date_format":"MM/DD/YYYY"}}`))
		case "/API/StorageConfig/Disk/Get":
			mu.Lock()
			hd := hasDisk
			mu.Unlock()
			if hd {
				_, _ = w.Write([]byte(`{"result":"success","data":{"disk_info":[{"id":1,"model":"ST4000","device_type":"Normal","status":"Normal","total_size":4000000,"free_size":1000000,"disk_type":"ReadAndWriteDisk"}]}}`))
			} else {
				_, _ = w.Write([]byte(`{"result":"success","data":{"disk_info":[]}}`))
			}
		case "/API/Playback/SearchRecord/Search":
			var env struct {
				Data map[string]any `json:"data"`
			}
			_ = json.NewDecoder(r.Body).Decode(&env)
			mu.Lock()
			lastReq = env.Data
			fpe := forceParamErr
			mu.Unlock()
			if fpe {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"result":"failed","error_code":"param_error","reason":"Requested startTime error!"}`))
				return
			}
			_, _ = w.Write([]byte(`{"result":"success","data":{"channel_info":{"CH1":{"record_infos":[{"start_time":"2026-12-07 08:00:00","end_time":"2026-12-07 08:15:00","size":1048576,"type":"normal"}]}}}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cl := NewWithBaseURL(srv.URL, testFixtureUser, testFixtureCred, 5*time.Second)
	defer cl.Close()
	ctx := context.Background()

	start := time.Date(2026, 12, 7, 8, 0, 0, 0, time.UTC)
	end := time.Date(2026, 12, 7, 9, 30, 0, 0, time.UTC)

	// 1. Disks present: verifies default MM/DD/YYYY date format & 15:04:05 times.
	recs, err := cl.FindRecordings(ctx, 0, start, end)
	if err != nil || len(recs) != 1 || recs[0].Length != 1048576 {
		t.Fatalf("FindRecordings (disk present) = (%+v, %v), want 1 segment", recs, err)
	}
	mu.Lock()
	gotSD, _ := lastReq["start_date"].(string)
	gotST, _ := lastReq["start_time"].(string)
	gotED, _ := lastReq["end_date"].(string)
	gotET, _ := lastReq["end_time"].(string)
	mu.Unlock()
	if gotSD != "12/07/2026" || gotED != "12/07/2026" || gotST != "08:00:00" || gotET != "09:30:00" {
		t.Fatalf("SearchRecord request dates = start(%q %q) end(%q %q), want 12/07/2026 08:00:00 .. 09:30:00", gotSD, gotST, gotED, gotET)
	}

	// 2. Diskless device returning HTTP 400 param_error -> clean empty slice, nil error.
	mu.Lock()
	hasDisk = false
	forceParamErr = true
	mu.Unlock()
	recs2, err := cl.FindRecordings(ctx, 0, start, end)
	if err != nil || len(recs2) != 0 || recs2 == nil {
		t.Fatalf("FindRecordings (diskless param_error) = (%#v, %v), want non-nil empty slice + nil err", recs2, err)
	}

	// 3. Disk present + genuine param_error -> still returns ErrInvalidParam.
	mu.Lock()
	hasDisk = true
	forceParamErr = true
	mu.Unlock()
	if _, err := cl.FindRecordings(ctx, 0, start, end); !errors.Is(err, ErrInvalidParam) {
		t.Fatalf("FindRecordings (disk present + param_error) = %v, want ErrInvalidParam", err)
	}
}

func TestPrivacyMaskRangeMaxZonesLosslessRMWAndDisplayFallback(t *testing.T) {
	ctx := context.Background()

	// --- Case A: NVR with /Range max_size=6 while /Get starts with 4 slots + extra slot keys ---
	var (
		mu       sync.Mutex
		setCalls int
		ch1State = map[string]any{
			"status":              "Online",
			"reason":              "",
			"privacy_zone_enable": true,
			"zone_info": []any{
				map[string]any{"zone_no": 1, "zone_enable": true, "color": "#000000", "zone_type": "black", "rect": map[string]any{"left": 10, "top": 20, "width": 100, "height": 80}},
				map[string]any{"zone_no": 2, "zone_enable": false, "color": "#000000", "rect": map[string]any{"left": 0, "top": 0, "width": 0, "height": 0}},
				map[string]any{"zone_no": 3, "zone_enable": false, "color": "#000000", "rect": map[string]any{"left": 0, "top": 0, "width": 0, "height": 0}},
				map[string]any{"zone_no": 4, "zone_enable": false, "color": "#000000", "rect": map[string]any{"left": 0, "top": 0, "width": 0, "height": 0}},
			},
		}
	)
	nvrSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var env struct {
			Data map[string]any `json:"data"`
		}
		_ = json.NewDecoder(r.Body).Decode(&env)
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/API/Web/Login" {
			w.Header().Set("Set-Cookie", "session_80=rs-pm;HttpOnly;path=/")
			w.Header().Set("X-csrftoken", "rs-pm-csrf")
			_, _ = w.Write([]byte(`{"result":"success","device_type":"N10256-16HDD","data":{}}`))
			return
		}
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/API/ChannelConfig/VideoCover/Get":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"result": "success",
				"data":   map[string]any{"channel_info": map[string]any{"CH1": ch1State}},
			})
		case "/API/ChannelConfig/VideoCover/Range":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"result": "success",
				"data": map[string]any{
					"channel_info": map[string]any{
						"items": map[string]any{
							"CH1": map[string]any{
								"items": map[string]any{
									"zone_info": map[string]any{
										"max_size": 6,
										"items": map[string]any{
											"rect": map[string]any{
												"items": map[string]any{
													"left":   map[string]any{"min": 0, "max": 704},
													"top":    map[string]any{"min": 0, "max": 576},
													"width":  map[string]any{"min": 0, "max": 704},
													"height": map[string]any{"min": 0, "max": 576},
												},
											},
										},
									},
								},
							},
						},
					},
				},
			})
		case "/API/ChannelConfig/VideoCover/Set":
			setCalls++
			if ci, ok := env.Data["channel_info"].(map[string]any); ok {
				if cm, ok := ci["CH1"].(map[string]any); ok {
					ch1State = cm
				}
			}
			_, _ = w.Write([]byte(`{"result":"success","data":{}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer nvrSrv.Close()

	cl := NewWithBaseURL(nvrSrv.URL, testFixtureUser, testFixtureCred, 5*time.Second)
	defer cl.Close()

	// 1. No-op update must issue zero VideoCover/Set calls.
	pm0, err := cl.SetPrivacyMask(ctx, 0, nil, nil)
	if err != nil || pm0.MaxZones != 6 || len(pm0.Zones) != 1 || setCalls != 0 {
		t.Fatalf("no-op SetPrivacyMask = %+v, err=%v, setCalls=%d", pm0, err, setCalls)
	}

	// 2. Writing 5 zones (valid because /Range max_size=6 even though /Get started with 4 slots)
	// must succeed, pad to 6 slots, preserve extra slot keys, strip empty reason, and disable slot 6.
	fiveZones := []PrivacyMaskRect{
		{Left: 10, Top: 10, Width: 80, Height: 60},
		{Left: 110, Top: 10, Width: 80, Height: 60},
		{Left: 210, Top: 10, Width: 80, Height: 60},
		{Left: 310, Top: 10, Width: 80, Height: 60},
		{Left: 410, Top: 10, Width: 80, Height: 60},
	}
	enTrue := true
	pm5, err := cl.SetPrivacyMask(ctx, 0, &enTrue, &fiveZones)
	if err != nil || !pm5.Enabled || pm5.MaxZones != 6 || len(pm5.Zones) != 5 {
		t.Fatalf("SetPrivacyMask(5 zones) = %+v, err=%v", pm5, err)
	}
	mu.Lock()
	if _, hasReason := ch1State["reason"]; hasReason {
		mu.Unlock()
		t.Fatalf("expected stale empty reason deleted from VideoCover/Set payload")
	}
	ziRaw := ch1State["zone_info"].([]any)
	if len(ziRaw) != 6 {
		mu.Unlock()
		t.Fatalf("expected 6 padded slots, got %d", len(ziRaw))
	}
	slot0 := ziRaw[0].(map[string]any)
	slot5 := ziRaw[5].(map[string]any)
	mu.Unlock()
	if slot0["color"] != "#000000" || slot0["zone_type"] != "black" {
		t.Fatalf("sibling slot fields clobbered by VideoCover/Set: %+v", slot0)
	}
	if slot5["zone_enable"] != false || flexAnyInt(slot5["zone_no"]) != 6 {
		t.Fatalf("expected slot 6 disabled with zone_no=6, got %+v", slot5)
	}

	// 3. 7 zones (> max_size 6) must return ErrInvalidParam.
	sevenZones := append(append([]PrivacyMaskRect(nil), fiveZones...),
		PrivacyMaskRect{Left: 510, Top: 10, Width: 80, Height: 60},
		PrivacyMaskRect{Left: 10, Top: 100, Width: 80, Height: 60},
	)
	if _, err := cl.SetPrivacyMask(ctx, 0, &enTrue, &sevenZones); !errors.Is(err, ErrInvalidParam) {
		t.Fatalf("expected ErrInvalidParam for 7 > max 6 zones, got %v", err)
	}

	// 4. Shrink 5 -> 1 zone -> slots 2..6 disabled/zeroed, slot count stays 6.
	oneZone := []PrivacyMaskRect{{Left: 50, Top: 60, Width: 120, Height: 90}}
	pm1, err := cl.SetPrivacyMask(ctx, 0, nil, &oneZone)
	if err != nil || !pm1.Enabled || len(pm1.Zones) != 1 || pm1.Zones[0].Rect != oneZone[0] {
		t.Fatalf("shrink->1 failed: %+v err=%v", pm1, err)
	}
	mu.Lock()
	ziAfter := ch1State["zone_info"].([]any)
	mu.Unlock()
	if len(ziAfter) != 6 || ziAfter[1].(map[string]any)["zone_enable"] != false {
		t.Fatalf("expected 6 slots with slot 2 disabled after shrink, got %+v", ziAfter)
	}

	// --- Case B: Display/VideoCover fallback + flat IPC payload + switch + rect{x,y,w,h} + 0..10000 scale ---
	var (
		fbMu    sync.Mutex
		fbState = map[string]any{
			"switch": false,
			"zone_info": []any{
				map[string]any{"zone_no": 0, "enable": false, "rect": map[string]any{"x": 0, "y": 0, "w": 0, "h": 0}},
				map[string]any{"zone_no": 1, "enable": false, "rect": map[string]any{"x": 0, "y": 0, "w": 0, "h": 0}},
				map[string]any{"zone_no": 2, "enable": false, "rect": map[string]any{"x": 0, "y": 0, "w": 0, "h": 0}},
				map[string]any{"zone_no": 3, "enable": false, "rect": map[string]any{"x": 0, "y": 0, "w": 0, "h": 0}},
			},
		}
	)
	fbSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var env struct {
			Data map[string]any `json:"data"`
		}
		_ = json.NewDecoder(r.Body).Decode(&env)
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/API/Web/Login" {
			w.Header().Set("Set-Cookie", "session_80=rs-fb;HttpOnly;path=/")
			w.Header().Set("X-csrftoken", "rs-fb-csrf")
			_, _ = w.Write([]byte(`{"result":"success","device_type":"IPC","data":{}}`))
			return
		}
		fbMu.Lock()
		defer fbMu.Unlock()
		switch r.URL.Path {
		case "/API/ChannelConfig/VideoCover/Get":
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"version":"1.0","error_code":"not_found"}`))
		case "/API/Display/VideoCover/Get":
			_ = json.NewEncoder(w).Encode(map[string]any{"result": "success", "data": fbState})
		case "/API/Display/VideoCover/Range":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"result": "success",
				"data": map[string]any{
					"zone_info": map[string]any{
						"max_size": 4,
						"items": map[string]any{
							"rect": map[string]any{
								"items": map[string]any{
									"x": map[string]any{"max": 10000},
									"y": map[string]any{"max": 10000},
									"w": map[string]any{"max": 10000},
									"h": map[string]any{"max": 10000},
								},
							},
						},
					},
				},
			})
		case "/API/Display/VideoCover/Set":
			fbState = env.Data
			_, _ = w.Write([]byte(`{"result":"success","data":{}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer fbSrv.Close()

	fbCl := NewWithBaseURL(fbSrv.URL, testFixtureUser, testFixtureCred, 5*time.Second)
	defer fbCl.Close()

	// PAL (176, 144, 352, 288) = exact 25%..75% X, 25%..75% Y -> 0..10000 wire (2500, 2500, 5000, 5000).
	palZone := []PrivacyMaskRect{{Left: 176, Top: 144, Width: 352, Height: 288}}
	pmFB, err := fbCl.SetPrivacyMask(ctx, 0, &enTrue, &palZone)
	if err != nil || !pmFB.Enabled || len(pmFB.Zones) != 1 || pmFB.Zones[0].Rect != palZone[0] {
		t.Fatalf("Display/VideoCover 0..10000 fallback failed: %+v err=%v", pmFB, err)
	}
	fbMu.Lock()
	fbSlot0 := fbState["zone_info"].([]any)[0].(map[string]any)
	fbRect0 := fbSlot0["rect"].(map[string]any)
	fbSwitch := fbState["switch"]
	fbMu.Unlock()
	if fbSwitch != true || flexAnyInt(fbSlot0["zone_no"]) != 0 || fbSlot0["enable"] != true ||
		flexAnyInt(fbRect0["x"]) != 2500 || flexAnyInt(fbRect0["y"]) != 2500 ||
		flexAnyInt(fbRect0["w"]) != 5000 || flexAnyInt(fbRect0["h"]) != 5000 {
		t.Fatalf("Display/VideoCover wire schema mismatch: switch=%v slot0=%+v", fbSwitch, fbSlot0)
	}
}
