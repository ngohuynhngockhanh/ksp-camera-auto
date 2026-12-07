package dahua

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestQueryDeviceLogs_NVRStartTimePaginationAndCleanup(t *testing.T) {
	var mu sync.Mutex
	pageCalls := 0
	stopped := false
	destroyed := false

	_, cli := startNVRSysMockServer(t, func(req nvrsysMockReq) (any, any, any) {
		mu.Lock()
		defer mu.Unlock()
		switch req.Method {
		case "log.getCaps":
			return true, map[string]any{"caps": map[string]any{"MaxSize": 31168}}, nil
		case "log.factory.instance":
			return 77, nil, nil
		case "log.startFind":
			var p struct {
				Condition map[string]any `json:"condition"`
			}
			_ = json.Unmarshal(req.Params, &p)
			if _, ok := p.Condition["StartTime"]; !ok {
				return false, nil, map[string]any{"code": DVRIPCodeInvalidParam, "message": "StartTime required"}
			}
			return true, map[string]any{"token": 555}, nil
		case "log.getCount":
			return true, map[string]any{"count": 3}, nil
		case "log.doFind":
			pageCalls++
			if pageCalls == 1 {
				return true, map[string]any{
					"found": 2,
					"items": []map[string]any{
						{
							"ID":   101,
							"Time": "2026-12-07 10:18:31",
							"Type": "System.StartUp",
							"User": "system",
							"Detail": map[string]any{
								"Flag":     "ExitPowerFail",
								"Password": nvrsysTestFixtureCred, // must be stripped
							},
						},
						{
							"ID":     102,
							"Time":   "2026-12-07 10:19:00",
							"Type":   "Account.LogIn",
							"User":   "admin",
							"Detail": map[string]any{"IP": "192.168.1.10"},
						},
					},
				}, nil
			}
			return true, map[string]any{
				"found": 1,
				"items": []map[string]any{
					{
						"ID":     103,
						"Time":   "2026-12-07 10:20:00",
						"Type":   "System.SetCurrentTime",
						"User":   "admin",
						"Detail": "NTP sync ok",
					},
				},
			}, nil
		case "log.stopFind":
			if req.Object == 77 {
				stopped = true
			}
			return true, nil, nil
		case "log.destroy":
			if req.Object == 77 {
				destroyed = true
			}
			return true, nil, nil
		}
		return false, nil, map[string]any{"code": 1, "message": "unexpected"}
	})

	start := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 12, 7, 23, 59, 59, 0, time.UTC)
	logs, err := cli.QueryDeviceLogs(context.Background(), start, end, 2)
	if err != nil {
		t.Fatalf("QueryDeviceLogs: %v", err)
	}
	if len(logs) != 2 {
		t.Fatalf("len(logs) = %d, want 2", len(logs))
	}
	if logs[0].Type != "System.StartUp" || logs[0].Detail["Flag"] != "ExitPowerFail" {
		t.Fatalf("unexpected log[0]: %+v", logs[0])
	}
	if _, leaked := logs[0].Detail["Password"]; leaked {
		t.Fatalf("sensitive Detail key was not stripped: %+v", logs[0].Detail)
	}

	mu.Lock()
	if !stopped || !destroyed {
		t.Errorf("expected stopFind=%v and destroy=%v both true", stopped, destroyed)
	}
	mu.Unlock()
}

func TestQueryDeviceLogs_IPCBeginTimeFallbackOn268959743(t *testing.T) {
	var mu sync.Mutex
	attempts := 0
	usedBeginTime := false
	stopped := false
	destroyed := false

	_, cli := startNVRSysMockServer(t, func(req nvrsysMockReq) (any, any, any) {
		mu.Lock()
		defer mu.Unlock()
		switch req.Method {
		case "log.getCaps":
			return false, nil, map[string]any{"code": 268632064, "message": "not supported"}
		case "log.factory.instance":
			return 88, nil, nil
		case "log.startFind":
			attempts++
			var p struct {
				Condition map[string]any `json:"condition"`
			}
			_ = json.Unmarshal(req.Params, &p)
			if _, ok := p.Condition["StartTime"]; ok {
				return false, nil, map[string]any{"code": DVRIPCodeInvalidParam, "message": "Invalid param"}
			}
			if _, ok := p.Condition["BeginTime"]; ok {
				usedBeginTime = true
				return true, map[string]any{"token": 9}, nil
			}
			return false, nil, map[string]any{"code": 1, "message": "bad condition"}
		case "log.getCount":
			return true, map[string]any{"count": 1}, nil
		case "log.doFind":
			return true, map[string]any{
				"found": 1,
				"items": []map[string]any{
					{"ID": 1, "Time": "2026-12-07 10:00:00", "Type": "Account.LogIn", "User": "admin"},
				},
			}, nil
		case "log.stopFind":
			stopped = true
			return true, nil, nil
		case "log.destroy":
			destroyed = true
			return true, nil, nil
		}
		return false, nil, map[string]any{"code": 1, "message": "unexpected"}
	})

	start := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	logs, err := cli.QueryDeviceLogs(context.Background(), start, end, 50)
	if err != nil {
		t.Fatalf("QueryDeviceLogs IPC fallback: %v", err)
	}
	if len(logs) != 1 || logs[0].Type != "Account.LogIn" {
		t.Fatalf("unexpected IPC logs: %+v", logs)
	}

	mu.Lock()
	if attempts != 2 || !usedBeginTime || !stopped || !destroyed {
		t.Fatalf("attempts=%d usedBeginTime=%v stopped=%v destroyed=%v", attempts, usedBeginTime, stopped, destroyed)
	}
	mu.Unlock()
}

func TestQueryDeviceLogs_ImouMaxSizeZeroReturnsEmptyCleanly(t *testing.T) {
	t.Run("direct_getCaps_MaxSize_0", func(t *testing.T) {
		_, cli := startNVRSysMockServer(t, func(req nvrsysMockReq) (any, any, any) {
			if req.Method == "log.getCaps" {
				return true, map[string]any{"caps": map[string]any{"MaxSize": 0}}, nil
			}
			return false, nil, map[string]any{"code": 268632064, "message": "internal error"}
		})

		logs, err := cli.QueryDeviceLogs(context.Background(), time.Now().Add(-time.Hour), time.Now(), 50)
		if err != nil {
			t.Fatalf("expected nil error on Imou MaxSize=0, got: %v", err)
		}
		if len(logs) != 0 {
			t.Fatalf("expected empty logs, got: %+v", logs)
		}
	})

	t.Run("object_getCaps_MaxSize_0_after_startFind_error", func(t *testing.T) {
		var mu sync.Mutex
		destroyed := false

		_, cli := startNVRSysMockServer(t, func(req nvrsysMockReq) (any, any, any) {
			mu.Lock()
			defer mu.Unlock()
			switch req.Method {
			case "log.getCaps":
				if req.Object == 0 {
					return false, nil, map[string]any{"code": 1, "message": "object required"}
				}
				return true, map[string]any{"caps": map[string]any{"MaxSize": 0}}, nil
			case "log.factory.instance":
				return 99, nil, nil
			case "log.startFind":
				return false, nil, map[string]any{"code": 268632064, "message": "internal error"}
			case "log.destroy":
				if req.Object == 99 {
					destroyed = true
				}
				return true, nil, nil
			}
			return false, nil, nil
		})

		logs, err := cli.QueryDeviceLogs(context.Background(), time.Now().Add(-time.Hour), time.Now(), 50)
		if err != nil {
			t.Fatalf("expected nil error on object-scoped Imou MaxSize=0, got: %v", err)
		}
		if len(logs) != 0 {
			t.Fatalf("expected empty logs, got: %+v", logs)
		}
		mu.Lock()
		if !destroyed {
			t.Error("expected log.destroy to be called on early Imou return")
		}
		mu.Unlock()
	})
}

func TestUsersAndSessions_RedactionAuthorityAndCRUD(t *testing.T) {
	const fakeStoredHash = "DEADBEEF00112233445566778899AABB"
	var mu sync.Mutex
	nonAdmin := false
	rejectHashedAdd := false
	var kickedID int64
	var deletedName string
	var lastAddPayload map[string]any

	_, cli := startNVRSysMockServer(t, func(req nvrsysMockReq) (any, any, any) {
		mu.Lock()
		defer mu.Unlock()
		switch req.Method {
		case "userManager.getUserInfoAll":
			return true, map[string]any{
				"users": []map[string]any{
					{
						"Id":            1,
						"Name":          "admin",
						"Group":         "admin",
						"Memo":          "builtin",
						"Password":      fakeStoredHash,
						"AuthorityList": []string{"Account", "Control", "Monitor_01"},
						"Reserved":      true,
						"Sharable":      true,
					},
					{
						"Id":            2,
						"Name":          "live",
						"Group":         "user",
						"Password":      fakeStoredHash,
						"AuthorityList": []string{"Monitor_01"},
						"Reserved":      false,
						"Sharable":      true,
					},
				},
			}, nil
		case "userManager.getGroupInfoAll":
			if nonAdmin {
				return false, nil, map[string]any{"code": DVRIPCodeAuthorityDenied, "message": "Authority:check failure"}
			}
			return true, map[string]any{
				"groups": []map[string]any{
					{"Name": "admin", "Memo": "administrators", "AuthorityList": []string{"Account", "Control"}},
					{"Name": "user", "Memo": "operators", "AuthorityList": []string{"Monitor_01"}},
				},
			}, nil
		case "userManager.getActiveUserInfoAll":
			return true, map[string]any{
				"users": []map[string]any{
					{
						"Id":            9001,
						"Name":          "admin",
						"Group":         "admin",
						"ClientAddress": "192.168.1.10",
						"ClientType":    "DVRIP",
						"LoginTime":     "2026-12-07 10:15:00",
					},
				},
			}, nil
		case "userManager.kickOut":
			if nonAdmin {
				return false, nil, map[string]any{"code": DVRIPCodeAuthorityDenied, "message": "Authority:check failure"}
			}
			var p struct {
				ID int64 `json:"id"`
			}
			_ = json.Unmarshal(req.Params, &p)
			kickedID = p.ID
			return true, nil, nil
		case "userManager.addUser":
			if nonAdmin {
				return false, nil, map[string]any{"code": DVRIPCodeAuthorityDenied, "message": "Authority:check failure"}
			}
			var p map[string]any
			_ = json.Unmarshal(req.Params, &p)
			u := p["user"].(map[string]any)
			if rejectHashedAdd && u["AuthorityType"] == "Default" {
				return false, nil, map[string]any{"code": DVRIPCodeInvalidParam, "message": "legacy firmware"}
			}
			lastAddPayload = u
			return true, nil, nil
		case "userManager.deleteUser":
			if nonAdmin {
				return false, nil, map[string]any{"code": DVRIPCodeAuthorityDenied, "message": "Authority:check failure"}
			}
			var p struct {
				Name string `json:"name"`
			}
			_ = json.Unmarshal(req.Params, &p)
			deletedName = p.Name
			return true, nil, nil
		}
		return false, nil, map[string]any{"code": 1, "message": "unexpected"}
	})

	ctx := context.Background()
	snap, err := cli.GetUsersAndSessions(ctx)
	if err != nil {
		t.Fatalf("GetUsersAndSessions: %v", err)
	}
	if len(snap.Users) != 2 || len(snap.Groups) != 2 || len(snap.ActiveSessions) != 1 {
		t.Fatalf("unexpected snapshot counts: users=%d groups=%d sessions=%d", len(snap.Users), len(snap.Groups), len(snap.ActiveSessions))
	}
	if snap.ActiveSessions[0].ClientAddress != "192.168.1.10" || snap.ActiveSessions[0].ClientType != "DVRIP" {
		t.Fatalf("unexpected active session: %+v", snap.ActiveSessions[0])
	}

	// Security invariant: stored hashes must NEVER appear in serialized snapshot.
	rawSnap, err := json.Marshal(snap)
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}
	if strings.Contains(string(rawSnap), fakeStoredHash) {
		t.Fatalf("security violation: password hash leaked in UsersSessionsSnapshot JSON")
	}

	// Kick session.
	if err := cli.KickActiveSession(ctx, 9001); err != nil {
		t.Fatalf("KickActiveSession: %v", err)
	}
	mu.Lock()
	if kickedID != 9001 {
		t.Errorf("kickedID = %d, want 9001", kickedID)
	}
	mu.Unlock()

	// CreateUser modern hashed form.
	if err := cli.CreateUser(ctx, CreateUserRequest{
		Name:          "viewer1",
		Password:      nvrsysTestFixtureCred,
		Group:         "user",
		AuthorityList: []string{"Monitor_01"},
		Sharable:      true,
	}); err != nil {
		t.Fatalf("CreateUser hashed: %v", err)
	}
	mu.Lock()
	wantHash := passwordHash("viewer1", "Login to MOCKNVRSYS", nvrsysTestFixtureCred)
	if lastAddPayload["Password"] != wantHash || lastAddPayload["AuthorityType"] != "Default" {
		t.Fatalf("expected gen2 hash in addUser payload, got %+v", lastAddPayload)
	}
	rejectHashedAdd = true
	mu.Unlock()

	// CreateUser legacy fallback when hashed form is rejected with non-authority error.
	if err := cli.CreateUser(ctx, CreateUserRequest{
		Name:     "viewer2",
		Password: nvrsysTestFixtureCred,
	}); err != nil {
		t.Fatalf("CreateUser legacy fallback: %v", err)
	}
	mu.Lock()
	if lastAddPayload["Group"] != "user" || lastAddPayload["Password"] != nvrsysTestFixtureCred {
		t.Fatalf("expected legacy plaintext fallback payload with default group=user, got %+v", lastAddPayload)
	}
	mu.Unlock()

	// DeleteUser.
	if err := cli.DeleteUser(ctx, "viewer1"); err != nil {
		t.Fatalf("DeleteUser: %v", err)
	}
	mu.Lock()
	if deletedName != "viewer1" {
		t.Errorf("deletedName = %q, want viewer1", deletedName)
	}
	nonAdmin = true
	mu.Unlock()

	// Non-admin graceful partial degradation on GET, typed ErrDVRIPAuthorityDenied on writes.
	snapLimited, err := cli.GetUsersAndSessions(ctx)
	if err != nil {
		t.Fatalf("GetUsersAndSessions non-admin should degrade gracefully, got: %v", err)
	}
	if !snapLimited.AuthorityLimited || len(snapLimited.DeniedMethods) != 1 || len(snapLimited.Users) != 2 {
		t.Fatalf("unexpected non-admin snapshot: %+v", snapLimited)
	}
	if err := cli.KickActiveSession(ctx, 9001); !errors.Is(err, ErrDVRIPAuthorityDenied) {
		t.Fatalf("KickActiveSession non-admin = %v, want ErrDVRIPAuthorityDenied", err)
	}
	if err := cli.CreateUser(ctx, CreateUserRequest{Name: "x", Password: nvrsysTestFixtureCred}); !errors.Is(err, ErrDVRIPAuthorityDenied) {
		t.Fatalf("CreateUser non-admin = %v, want ErrDVRIPAuthorityDenied", err)
	} else if strings.Contains(err.Error(), nvrsysTestFixtureCred) {
		t.Fatalf("CreateUser error leaked credential: %v", err)
	}
	if err := cli.DeleteUser(ctx, "viewer1"); !errors.Is(err, ErrDVRIPAuthorityDenied) {
		t.Fatalf("DeleteUser non-admin = %v, want ErrDVRIPAuthorityDenied", err)
	}
}

func TestExportConfigBackupAndRestoreExceptNetwork(t *testing.T) {
	const rawOpaqueConfig = `{"Encode":[],"Network":{},"Password":"` + nvrsysTestFixtureCred + `"}`
	var mu sync.Mutex
	var restoredNames []string
	denyAuthority := false

	_, cli := startNVRSysMockServer(t, func(req nvrsysMockReq) (any, any, any) {
		mu.Lock()
		defer mu.Unlock()
		if denyAuthority {
			return false, nil, map[string]any{"code": DVRIPCodeAuthorityDenied, "message": "Authority:check failure"}
		}
		switch req.Method {
		case "configManager.exportPackConfig":
			return true, map[string]any{
				"fileName": "config_backup.pack",
				"data":     rawOpaqueConfig,
			}, nil
		case "configManager.restoreExcept":
			var p struct {
				Names []string `json:"names"`
			}
			_ = json.Unmarshal(req.Params, &p)
			restoredNames = p.Names
			return true, nil, nil
		}
		return false, nil, map[string]any{"code": 1, "message": "unexpected"}
	})

	ctx := context.Background()
	meta, err := cli.ExportConfigBackup(ctx)
	if err != nil {
		t.Fatalf("ExportConfigBackup: %v", err)
	}
	wantSum := sha256.Sum256([]byte(rawOpaqueConfig))
	if meta.Format != "pack" || meta.FileName != "config_backup.pack" ||
		meta.SizeBytes != len(rawOpaqueConfig) || meta.SHA256 != hex.EncodeToString(wantSum[:]) {
		t.Fatalf("unexpected ConfigBackupMetadata: %+v", meta)
	}
	// Sections exposes non-sensitive top-level section names only.
	for _, s := range meta.Sections {
		if strings.EqualFold(s, "Password") {
			t.Fatalf("sensitive section key leaked in metadata: %v", meta.Sections)
		}
	}
	// JSON serialization must NEVER contain raw config blob or credentials.
	metaJSON, err := json.Marshal(meta)
	if err != nil {
		t.Fatalf("marshal ConfigBackupMetadata: %v", err)
	}
	if strings.Contains(string(metaJSON), nvrsysTestFixtureCred) || strings.Contains(string(metaJSON), "Encode\":[]") {
		t.Fatalf("security violation: raw backup contents leaked in JSON: %s", metaJSON)
	}

	// RestoreConfigExceptNetwork preserves all critical network/port/user tables.
	if err := cli.RestoreConfigExceptNetwork(ctx); err != nil {
		t.Fatalf("RestoreConfigExceptNetwork: %v", err)
	}
	mu.Lock()
	gotSet := map[string]bool{}
	for _, n := range restoredNames {
		gotSet[n] = true
	}
	for _, required := range []string{"Network", "WLan", "DVRIP", "Web", "Https", "RTSP", "User"} {
		if !gotSet[required] {
			t.Errorf("RestoreConfigExceptNetwork missing preserved table %q (got %v)", required, restoredNames)
		}
	}
	mu.Unlock()

	// Empty preserve list must be rejected.
	if err := cli.RestoreConfigExcept(ctx, nil); err == nil {
		t.Error("expected error when preserveTables is empty")
	}

	// Authority denial returns ErrDVRIPAuthorityDenied.
	mu.Lock()
	denyAuthority = true
	mu.Unlock()
	if _, err := cli.ExportConfigBackup(ctx); !errors.Is(err, ErrDVRIPAuthorityDenied) {
		t.Fatalf("ExportConfigBackup authority err = %v, want ErrDVRIPAuthorityDenied", err)
	}
	if err := cli.RestoreConfigExceptNetwork(ctx); !errors.Is(err, ErrDVRIPAuthorityDenied) {
		t.Fatalf("RestoreConfigExceptNetwork authority err = %v, want ErrDVRIPAuthorityDenied", err)
	}
}

func TestQueryDeviceLogs_ZeroCountShortCircuitAndValidation(t *testing.T) {
	var mu sync.Mutex
	doFindCalled := false
	stopped := false
	destroyed := false

	_, cli := startNVRSysMockServer(t, func(req nvrsysMockReq) (any, any, any) {
		mu.Lock()
		defer mu.Unlock()
		switch req.Method {
		case "log.getCaps":
			return true, map[string]any{"caps": map[string]any{"MaxSize": 1024}}, nil
		case "log.factory.instance":
			return 55, nil, nil
		case "log.startFind":
			return true, map[string]any{"token": 11}, nil
		case "log.getCount":
			return true, map[string]any{"count": 0}, nil
		case "log.doFind":
			doFindCalled = true
			return true, map[string]any{"found": 0, "items": []any{}}, nil
		case "log.stopFind":
			stopped = true
			return true, nil, nil
		case "log.destroy":
			destroyed = true
			return true, nil, nil
		}
		return false, nil, nil
	})

	start := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	end := time.Date(2026, 12, 7, 11, 0, 0, 0, time.UTC)
	logs, err := cli.QueryDeviceLogs(context.Background(), start, end, 25)
	if err != nil {
		t.Fatalf("QueryDeviceLogs zero count: %v", err)
	}
	if len(logs) != 0 {
		t.Fatalf("expected 0 logs, got %d", len(logs))
	}
	mu.Lock()
	if doFindCalled || !stopped || !destroyed {
		t.Fatalf("doFindCalled=%v stopped=%v destroyed=%v", doFindCalled, stopped, destroyed)
	}
	mu.Unlock()

	// Inverted time range rejected.
	if _, err := cli.QueryDeviceLogs(context.Background(), end, start, 10); err == nil {
		t.Error("expected validation error when end < start")
	}

	// User validation checks.
	if err := cli.KickActiveSession(context.Background(), 0); err == nil {
		t.Error("expected error for sessionID=0")
	}
	if err := cli.CreateUser(context.Background(), CreateUserRequest{Name: "", Password: nvrsysTestFixtureCred}); err == nil {
		t.Error("expected error for empty username")
	}
	if err := cli.CreateUser(context.Background(), CreateUserRequest{Name: "op1", Password: ""}); err == nil {
		t.Error("expected error for empty credential")
	}
	if err := cli.DeleteUser(context.Background(), "  "); err == nil {
		t.Error("expected error for blank delete username")
	}
}

func TestExportConfigBackup_FileReferenceFormat(t *testing.T) {
	_, cli := startNVRSysMockServer(t, func(req nvrsysMockReq) (any, any, any) {
		if req.Method == "configManager.exportPackConfig" {
			return true, map[string]any{"file": "pack_20261207.bin"}, nil
		}
		return false, nil, nil
	})

	meta, err := cli.ExportConfigBackup(context.Background())
	if err != nil {
		t.Fatalf("ExportConfigBackup file ref: %v", err)
	}
	if meta.Format != "file" || meta.FileName != "pack_20261207.bin" || meta.SHA256 == "" {
		t.Fatalf("unexpected file backup metadata: %+v", meta)
	}
}

func TestExportConfigBackup_MultiFrameBinaryAttachment(t *testing.T) {
	// Verbatim live wire behavior from Dahua DHI-NVR4232-4KS3 (4.20):
	// configManager.exportPackConfig returns a \xf6 response where
	// header[16:20] = JSON envelope length and header[20:24] = binary packed
	// config attachment length fragmented across multiple 32KB continuation frames.
	opaqueBlob := bytes.Repeat([]byte("MWPZWJGS_OPAQUE_PACK_"+nvrsysTestFixtureCred+"_"), 2000)
	jsonEnv := []byte(`{"id":1,"params":{"length":` + strings.TrimSpace(string(mustJSONInt(len(opaqueBlob)))) + `},"result":true,"session":1179452332}` + "\n")
	combined := append(append([]byte(nil), jsonEnv...), opaqueBlob...)

	cliConn, srvConn := net.Pipe()
	t.Cleanup(func() {
		_ = cliConn.Close()
		_ = srvConn.Close()
	})

	go func() {
		defer srvConn.Close()
		// Read the single \xf6 request frame from client.
		reqHdr := make([]byte, headerLen)
		if _, err := io.ReadFull(srvConn, reqHdr); err != nil {
			return
		}
		reqLen := binary.LittleEndian.Uint32(reqHdr[4:8])
		if reqLen > 0 {
			reqBody := make([]byte, reqLen)
			if _, err := io.ReadFull(srvConn, reqBody); err != nil {
				return
			}
		}

		// Stream response back across 32736-byte chunks with header[16:20]=jlen and header[20:24]=blen.
		const chunkSize = 32736
		for off := 0; off < len(combined); off += chunkSize {
			end := off + chunkSize
			if end > len(combined) {
				end = len(combined)
			}
			part := combined[off:end]
			h := make([]byte, headerLen)
			binary.BigEndian.PutUint32(h[0:4], 0xf6000000)
			binary.LittleEndian.PutUint32(h[4:8], uint32(len(part)))
			binary.LittleEndian.PutUint32(h[8:12], 1)
			binary.LittleEndian.PutUint32(h[16:20], uint32(len(jsonEnv)))
			binary.LittleEndian.PutUint32(h[20:24], uint32(len(opaqueBlob)))
			binary.LittleEndian.PutUint32(h[24:28], 1179452332)
			if _, err := srvConn.Write(append(h, part...)); err != nil {
				return
			}
		}
	}()

	cli := &Client{conn: cliConn, sessionID: 1179452332, timeout: 5 * time.Second}
	meta, err := cli.ExportConfigBackup(context.Background())
	if err != nil {
		t.Fatalf("ExportConfigBackup multi-frame binary attachment: %v", err)
	}
	wantSum := sha256.Sum256(opaqueBlob)
	if meta.Format != "pack" || meta.SizeBytes != len(opaqueBlob) || meta.SHA256 != hex.EncodeToString(wantSum[:]) {
		t.Fatalf("unexpected metadata: %+v (want size=%d sha=%s)", meta, len(opaqueBlob), hex.EncodeToString(wantSum[:]))
	}
	if !bytes.Equal(meta.OpaquePayload, opaqueBlob) {
		t.Fatalf("OpaquePayload mismatch: got %d bytes, want %d bytes", len(meta.OpaquePayload), len(opaqueBlob))
	}
	// JSON serialization must NEVER leak opaque payload bytes or secrets.
	metaJSON, err := json.Marshal(meta)
	if err != nil {
		t.Fatalf("marshal meta: %v", err)
	}
	if strings.Contains(string(metaJSON), "MWPZWJGS") || strings.Contains(string(metaJSON), nvrsysTestFixtureCred) {
		t.Fatalf("security violation: binary backup payload leaked in JSON: %s", metaJSON)
	}
}

func mustJSONInt(n int) []byte {
	b, _ := json.Marshal(n)
	return b
}
