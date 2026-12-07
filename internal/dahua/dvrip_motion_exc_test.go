package dahua

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
)

func TestMotionRegionBitmaskHelpers(t *testing.T) {
	// Full screen: 18 * 22 = 396 cells, every row = 0x3FFFFF.
	full := FullScreenMotionRegion()
	fullGrid := DecodeMotionRegion(full)
	if got := CountMotionGridCells(fullGrid); got != MotionGridRows*MotionGridCols {
		t.Fatalf("full cell count = %d, want %d", got, MotionGridRows*MotionGridCols)
	}
	if re := EncodeMotionRegion(fullGrid); re != full {
		t.Fatalf("full round-trip mismatch: got %v, want %v", re, full)
	}

	// Sparse pattern: corners (0,0), (0,21), (17,0), (17,21), and center (9,11).
	var sparse [MotionGridRows][MotionGridCols]bool
	sparse[0][0] = true
	sparse[0][21] = true
	sparse[17][0] = true
	sparse[17][21] = true
	sparse[9][11] = true

	packed := EncodeMotionRegion(sparse)
	if packed[0] != (1 | (1 << 21)) {
		t.Fatalf("packed[0] = 0x%x, want 0x%x", packed[0], uint32(1|(1<<21)))
	}
	if packed[9] != (1 << 11) {
		t.Fatalf("packed[9] = 0x%x, want 0x%x", packed[9], uint32(1<<11))
	}
	if packed[17] != (1 | (1 << 21)) {
		t.Fatalf("packed[17] = 0x%x, want 0x%x", packed[17], uint32(1|(1<<21)))
	}
	if unpacked := DecodeMotionRegion(packed); unpacked != sparse {
		t.Fatal("DecodeMotionRegion(EncodeMotionRegion(sparse)) != sparse")
	}

	// High bits above bit 21 must be masked off cleanly.
	var dirty [MotionGridRows]uint32
	dirty[0] = 0xFFFFFFFF
	if got := EncodeMotionRegion(DecodeMotionRegion(dirty))[0]; got != MotionRowFullMask {
		t.Fatalf("masked row = 0x%x, want 0x%x", got, MotionRowFullMask)
	}

	// Slice helpers + dimension validation.
	sliceGrid := MotionRegionToGridSlice(packed)
	rePacked, err := GridSliceToMotionRegion(sliceGrid)
	if err != nil {
		t.Fatalf("GridSliceToMotionRegion: %v", err)
	}
	if rePacked != packed {
		t.Fatalf("slice round-trip mismatch: %v != %v", rePacked, packed)
	}
	if _, err := GridSliceToMotionRegion(make([][]bool, 10)); err == nil {
		t.Fatal("expected error for wrong row count")
	}
	badCols := make([][]bool, MotionGridRows)
	for i := range badCols {
		badCols[i] = make([]bool, 10)
	}
	if _, err := GridSliceToMotionRegion(badCols); err == nil {
		t.Fatal("expected error for wrong col count")
	}
}

func makeSampleMotionDetectTable() []any {
	fullRegion := regionToAnySlice(FullScreenMotionRegion())
	return []any{
		map[string]any{
			"Enable":        true,
			"DetectVersion": "V3.0",
			"Level":         3,
			"MotionDetectWindow": []any{
				map[string]any{
					"Name":      "Region1",
					"Sensitive": 60,
					"Threshold": 5,
					"Region":    fullRegion,
				},
				map[string]any{
					"Name":      "Region2",
					"Sensitive": 40,
					"Threshold": 10,
					"Region":    regionToAnySlice([MotionGridRows]uint32{}),
				},
			},
			"EventHandler": map[string]any{
				"RecordEnable":   true,
				"LogEnable":      true,
				"BeepEnable":     false,
				"MailEnable":     false,
				"SnapshotEnable": true,
				"AlarmOutEnable": false,
				"VoiceEnable":    false,
				"LightingLink": map[string]any{
					"Enable":        false,
					"LightDuration": 30,
				},
				"AlarmOutLatch": 10,
				"TimeSection":   timingSchedule(),
			},
		},
	}
}

func TestMotionDVRIP_GetSetLosslessAndNVRGraceful(t *testing.T) {
	t.Run("v3_lossless_rmw", func(t *testing.T) {
		srv := newFakeMediaDVRIPServer(t)
		srv.setTableValue("MotionDetect", makeSampleMotionDetectTable())

		c := srv.dialClient(t)
		ctx := context.Background()

		got, err := c.GetMotionDVRIP(ctx, 0)
		if err != nil {
			t.Fatalf("GetMotionDVRIP: %v", err)
		}
		if !got.Supported || !got.Enable || got.DetectVersion != "V3.0" || got.Level != 3 || got.Sensitive != 60 || got.Threshold != 5 {
			t.Fatalf("unexpected MotionDVRIP: %+v", got)
		}
		if !got.FullScreen || got.CellCount != 396 {
			t.Fatalf("expected full screen 396 cells, got full=%v count=%d", got.FullScreen, got.CellCount)
		}
		if !got.EventHandler.RecordEnable || !got.EventHandler.SnapshotEnable || got.EventHandler.LightingLink || !got.EventHandler.Schedule24x7 {
			t.Fatalf("unexpected EventHandler: %+v", got.EventHandler)
		}

		// Update with custom 18x22 grid, sensitivity, linkages, LightingLink=true, and disable 24x7 schedule.
		var customGrid [MotionGridRows][MotionGridCols]bool
		customGrid[2][4] = true
		customGrid[15][20] = true

		upd, err := c.SetMotionDVRIP(ctx, 0, MotionDVRIPUpdate{
			Enable:    mediaBoolPtr(true),
			Level:     mediaIntPtr(5),
			Sensitive: mediaIntPtr(80),
			Threshold: mediaIntPtr(12),
			Grid:      &customGrid,
			EventHandler: &MotionEventHandlerUpdate{
				BeepEnable:     mediaBoolPtr(true),
				MailEnable:     mediaBoolPtr(true),
				AlarmOutEnable: mediaBoolPtr(true),
				VoiceEnable:    mediaBoolPtr(true),
				LightingLink:   mediaBoolPtr(true),
				Schedule24x7:   mediaBoolPtr(false),
			},
		})
		if err != nil {
			t.Fatalf("SetMotionDVRIP: %v", err)
		}
		if upd.Level != 5 || upd.Sensitive != 80 || upd.Threshold != 12 {
			t.Fatalf("updated scalar fields = %+v", upd)
		}
		if upd.FullScreen || upd.CellCount != 2 || upd.Grid != customGrid {
			t.Fatalf("updated grid mismatch: cellCount=%d full=%v", upd.CellCount, upd.FullScreen)
		}
		if !upd.EventHandler.BeepEnable || !upd.EventHandler.MailEnable || !upd.EventHandler.AlarmOutEnable || !upd.EventHandler.VoiceEnable || !upd.EventHandler.LightingLink || upd.EventHandler.Schedule24x7 {
			t.Fatalf("updated EventHandler mismatch: %+v", upd.EventHandler)
		}
		// Untouched EventHandler.RecordEnable & SnapshotEnable stay true!
		if !upd.EventHandler.RecordEnable || !upd.EventHandler.SnapshotEnable {
			t.Fatalf("untouched EventHandler flags clobbered: %+v", upd.EventHandler)
		}

		// Lossless checks on wire table: Region2, LightingLink.LightDuration, AlarmOutLatch must survive!
		rawMD := srv.getTableValue("MotionDetect").([]any)[0].(map[string]any)
		wins := rawMD["MotionDetectWindow"].([]any)
		if len(wins) != 2 || wins[1].(map[string]any)["Name"] != "Region2" {
			t.Fatalf("MotionDetectWindow[1] clobbered: %+v", wins)
		}
		rawEH := rawMD["EventHandler"].(map[string]any)
		if mediaInt(rawEH["AlarmOutLatch"]) != 10 {
			t.Fatalf("EventHandler.AlarmOutLatch clobbered: %+v", rawEH)
		}
		llMap, ok := rawEH["LightingLink"].(map[string]any)
		if !ok || !mediaBool(llMap["Enable"]) || mediaInt(llMap["LightDuration"]) != 30 {
			t.Fatalf("EventHandler.LightingLink object shape clobbered: %+v", rawEH["LightingLink"])
		}
	})

	t.Run("v2_top_level_region", func(t *testing.T) {
		srv := newFakeMediaDVRIPServer(t)
		srv.setTableValue("MotionDetect", []any{
			map[string]any{
				"Enable":       false,
				"Level":        2,
				"Region":       regionToAnySlice([MotionGridRows]uint32{}),
				"EventHandler": map[string]any{"RecordEnable": false, "LightingLink": false},
			},
		})
		c := srv.dialClient(t)
		upd, err := c.SetMotionDVRIP(context.Background(), 0, MotionDVRIPUpdate{
			Enable:     mediaBoolPtr(true),
			FullScreen: mediaBoolPtr(true),
			EventHandler: &MotionEventHandlerUpdate{
				LightingLink: mediaBoolPtr(true),
			},
		})
		if err != nil {
			t.Fatalf("SetMotionDVRIP V2: %v", err)
		}
		if !upd.Enable || !upd.FullScreen || upd.CellCount != 396 || !upd.EventHandler.LightingLink {
			t.Fatalf("V2 read-back mismatch: %+v", upd)
		}
	})

	t.Run("nvr_motion_not_exposed_graceful", func(t *testing.T) {
		srv := newFakeMediaDVRIPServer(t)
		// DHI-NVR4232-4KS3 does not expose MotionDetect directly via configManager.
		c := srv.dialClient(t)

		got, err := c.GetMotionDVRIP(context.Background(), 0)
		if err != nil {
			t.Fatalf("GetMotionDVRIP should degrade gracefully on NVR, got err: %v", err)
		}
		if got.Supported {
			t.Fatalf("expected Supported=false on NVR without MotionDetect, got %+v", got)
		}
		if _, err := c.SetMotionDVRIP(context.Background(), 0, MotionDVRIPUpdate{Enable: mediaBoolPtr(true)}); !errors.Is(err, ErrMotionUnsupported) {
			t.Fatalf("SetMotionDVRIP err = %v, want ErrMotionUnsupported", err)
		}
	})
}

func TestSMDDVRIP_PrimaryAndLocalFallback(t *testing.T) {
	t.Run("ipc_SmartMotionDetect", func(t *testing.T) {
		srv := newFakeMediaDVRIPServer(t)
		srv.setTableValue("SmartMotionDetect", []any{
			map[string]any{
				"Enable":      true,
				"Sensitivity": "Middle",
				"ObjectTypes": map[string]any{
					"Human":   true,
					"Vehicle": false,
					"Animal":  false,
				},
				"EventHandler": map[string]any{"VoiceEnable": true},
			},
		})

		c := srv.dialClient(t)
		ctx := context.Background()

		got, err := c.GetSMDDVRIP(ctx, 0)
		if err != nil {
			t.Fatalf("GetSMDDVRIP: %v", err)
		}
		if !got.Supported || got.TableName != "SmartMotionDetect" || !got.Enable || got.Sensitivity != "Middle" || !got.Human || got.Vehicle || got.Animal {
			t.Fatalf("unexpected SMD: %+v", got)
		}

		upd, err := c.SetSMDDVRIP(ctx, 0, SMDDVRIPUpdate{
			Sensitivity: mediaStrPtr("high"),
			Vehicle:     mediaBoolPtr(true),
			Animal:      mediaBoolPtr(true),
		})
		if err != nil {
			t.Fatalf("SetSMDDVRIP: %v", err)
		}
		if upd.Sensitivity != "High" || !upd.Human || !upd.Vehicle || !upd.Animal {
			t.Fatalf("updated SMD mismatch: %+v", upd)
		}
		// Preserve EventHandler!
		raw := srv.getTableValue("SmartMotionDetect").([]any)[0].(map[string]any)
		if eh, ok := raw["EventHandler"].(map[string]any); !ok || !mediaBool(eh["VoiceEnable"]) {
			t.Fatalf("SmartMotionDetect.EventHandler clobbered: %+v", raw)
		}
		// Reject invalid sensitivity.
		if _, err := c.SetSMDDVRIP(ctx, 0, SMDDVRIPUpdate{Sensitivity: mediaStrPtr("Ultra")}); err == nil {
			t.Fatal("expected error for invalid SMD sensitivity")
		}
	})

	t.Run("nvr_LocalSmartMotionDetect_fallback", func(t *testing.T) {
		srv := newFakeMediaDVRIPServer(t)
		// Dahua NVR4232-4KS3 exposes LocalSmartMotionDetect instead of SmartMotionDetect!
		srv.setTableValue("LocalSmartMotionDetect", []any{
			map[string]any{
				"Enable":      false,
				"Sensitivity": "Low",
				"ObjectTypes": map[string]any{"Human": true, "Vehicle": true, "Animal": false},
			},
		})

		c := srv.dialClient(t)
		ctx := context.Background()

		got, err := c.GetSMDDVRIP(ctx, 0)
		if err != nil {
			t.Fatalf("GetSMDDVRIP Local fallback: %v", err)
		}
		if !got.Supported || got.TableName != "LocalSmartMotionDetect" || got.Sensitivity != "Low" || !got.Vehicle {
			t.Fatalf("unexpected NVR SMD: %+v", got)
		}

		upd, err := c.SetSMDDVRIP(ctx, 0, SMDDVRIPUpdate{
			Enable:      mediaBoolPtr(true),
			Sensitivity: mediaStrPtr("Medium"), // alias -> Middle
			Vehicle:     mediaBoolPtr(false),
		})
		if err != nil {
			t.Fatalf("SetSMDDVRIP Local fallback: %v", err)
		}
		if !upd.Enable || upd.Sensitivity != "Middle" || upd.Vehicle || !upd.Human {
			t.Fatalf("updated NVR SMD mismatch: %+v", upd)
		}
	})

	t.Run("unsupported_smd", func(t *testing.T) {
		srv := newFakeMediaDVRIPServer(t)
		c := srv.dialClient(t)

		got, err := c.GetSMDDVRIP(context.Background(), 0)
		if err != nil {
			t.Fatalf("GetSMDDVRIP unsupported should not error: %v", err)
		}
		if got.Supported {
			t.Fatalf("expected Supported=false, got %+v", got)
		}
		if _, err := c.SetSMDDVRIP(context.Background(), 0, SMDDVRIPUpdate{Enable: mediaBoolPtr(true)}); !errors.Is(err, ErrSMDUnsupported) {
			t.Fatalf("SetSMDDVRIP err = %v, want ErrSMDUnsupported", err)
		}
	})
}

func TestExceptionsDVRIP_AllFiveTablesAndFallbacks(t *testing.T) {
	t.Run("all_five_tables_mixed_shapes", func(t *testing.T) {
		srv := newFakeMediaDVRIPServer(t)
		// Mix object-shaped and 1-element array-shaped tables to test both firmware variants!
		srv.setTableValue("StorageLowSpace", map[string]any{
			"Enable":     true,
			"LowerLimit": 10,
			"EventHandler": map[string]any{
				"BeepEnable":     true,
				"LogEnable":      true,
				"MailEnable":     false,
				"AlarmOutEnable": false,
				"TipEnable":      true,
				"AlarmOutLatch":  15,
			},
		})
		srv.setTableValue("StorageFailure", []any{
			map[string]any{
				"Enable": true,
				"EventHandler": map[string]any{
					"BeepEnable":     true,
					"LogEnable":      true,
					"MailEnable":     true,
					"AlarmOutEnable": true,
					"TipEnable":      true,
				},
			},
		})
		srv.setTableValue("NetAbort", map[string]any{
			"Enable": false,
			"EventHandler": map[string]any{
				"BeepEnable": false, "LogEnable": true, "MailEnable": false, "AlarmOutEnable": false, "TipEnable": false,
			},
		})
		srv.setTableValue("IPConflict", map[string]any{
			"Enable": true,
			"EventHandler": map[string]any{
				"BeepEnable": false, "LogEnable": true, "MailEnable": false, "AlarmOutEnable": false, "TipEnable": true,
			},
		})
		srv.setTableValue("LoginFailureAlarm", map[string]any{
			"Enable": true,
			"EventHandler": map[string]any{
				"BeepEnable": false, "LogEnable": true, "MailEnable": true, "AlarmOutEnable": false, "TipEnable": false,
			},
		})

		c := srv.dialClient(t)
		ctx := context.Background()

		cfg, err := c.GetExceptionsDVRIP(ctx)
		if err != nil {
			t.Fatalf("GetExceptionsDVRIP: %v", err)
		}
		if len(cfg.Items) != 5 {
			t.Fatalf("got %d exception items, want 5", len(cfg.Items))
		}
		byKey := map[string]ExceptionItemDVRIP{}
		for _, it := range cfg.Items {
			byKey[it.Key] = it
		}
		if !byKey["diskFull"].Supported || byKey["diskFull"].TableName != "StorageLowSpace" || !byKey["diskFull"].BeepEnable || !byKey["diskFull"].TipEnable {
			t.Fatalf("diskFull mismatch: %+v", byKey["diskFull"])
		}
		if !byKey["diskError"].Supported || !byKey["diskError"].AlarmOutEnable || !byKey["diskError"].MailEnable {
			t.Fatalf("diskError mismatch: %+v", byKey["diskError"])
		}
		if !byKey["illAccess"].Supported || !byKey["illAccess"].MailEnable {
			t.Fatalf("illAccess mismatch: %+v", byKey["illAccess"])
		}

		// Update diskFull, nicBroken, and illAccess.
		updated, err := c.SetExceptionsDVRIP(ctx, ExceptionsDVRIPUpdate{
			Items: []ExceptionItemDVRIPUpdate{
				{Key: "diskFull", BeepEnable: false, LogEnable: true, MailEnable: true, AlarmOutEnable: true, TipEnable: false},
				{Key: "nicBroken", BeepEnable: true, LogEnable: true, MailEnable: false, AlarmOutEnable: false, TipEnable: true},
				{Key: "illAccess", BeepEnable: false, LogEnable: false, MailEnable: false, AlarmOutEnable: false, TipEnable: false},
			},
		})
		if err != nil {
			t.Fatalf("SetExceptionsDVRIP: %v", err)
		}
		uMap := map[string]ExceptionItemDVRIP{}
		for _, it := range updated.Items {
			uMap[it.Key] = it
		}
		if uMap["diskFull"].BeepEnable || !uMap["diskFull"].MailEnable || !uMap["diskFull"].AlarmOutEnable || !uMap["diskFull"].Enable {
			t.Fatalf("updated diskFull mismatch: %+v", uMap["diskFull"])
		}
		if !uMap["nicBroken"].Enable || !uMap["nicBroken"].BeepEnable || !uMap["nicBroken"].TipEnable {
			t.Fatalf("updated nicBroken mismatch: %+v", uMap["nicBroken"])
		}
		if uMap["illAccess"].Enable || uMap["illAccess"].LogEnable {
			t.Fatalf("updated illAccess should be disarmed when all linkages false: %+v", uMap["illAccess"])
		}

		// Lossless check: StorageLowSpace.LowerLimit and EventHandler.AlarmOutLatch must survive!
		rawSLS := srv.getTableValue("StorageLowSpace").(map[string]any)
		if mediaInt(rawSLS["LowerLimit"]) != 10 {
			t.Fatalf("StorageLowSpace.LowerLimit clobbered: %+v", rawSLS)
		}
		if mediaInt(rawSLS["EventHandler"].(map[string]any)["AlarmOutLatch"]) != 15 {
			t.Fatalf("StorageLowSpace.EventHandler.AlarmOutLatch clobbered: %+v", rawSLS["EventHandler"])
		}

		// Unknown exception key must be rejected.
		if _, err := c.SetExceptionsDVRIP(ctx, ExceptionsDVRIPUpdate{
			Items: []ExceptionItemDVRIPUpdate{{Key: "unknownAlarm"}},
		}); err == nil {
			t.Fatal("expected error for unknown exception key")
		}
	})

	t.Run("StorageNotExist_fallback_and_authority_degradation", func(t *testing.T) {
		srv := newFakeMediaDVRIPServer(t)
		// Omit StorageLowSpace -> diskFull must fall back to StorageNotExist!
		srv.setTableValue("StorageNotExist", map[string]any{
			"Enable": true,
			"EventHandler": map[string]any{
				"BeepEnable": true, "LogEnable": true, "MailEnable": false, "AlarmOutEnable": false, "TipEnable": true,
			},
		})
		srv.setTableValue("NetAbort", map[string]any{
			"Enable":       true,
			"EventHandler": map[string]any{"LogEnable": true},
		})
		// Simulate Authority:check failure (285278249) on LoginFailureAlarm (e.g. non-admin user).
		srv.customRPC = func(req mediaRPCReq) (fakeMediaRPCResult, bool) {
			if req.Method == "configManager.getConfig" {
				var p struct{ Name string }
				_ = json.Unmarshal(req.Params, &p)
				if p.Name == "LoginFailureAlarm" {
					return fakeMediaRPCResult{
						Result: false,
						Error:  map[string]any{"code": 285278249, "message": "Authority:check failure"},
					}, true
				}
			}
			return fakeMediaRPCResult{}, false
		}

		c := srv.dialClient(t)
		cfg, err := c.GetExceptionsDVRIP(context.Background())
		if err != nil {
			t.Fatalf("GetExceptionsDVRIP fallback: %v", err)
		}
		byKey := map[string]ExceptionItemDVRIP{}
		for _, it := range cfg.Items {
			byKey[it.Key] = it
		}
		if !byKey["diskFull"].Supported || byKey["diskFull"].TableName != "StorageNotExist" || !byKey["diskFull"].BeepEnable {
			t.Fatalf("diskFull fallback mismatch: %+v", byKey["diskFull"])
		}
		if !byKey["nicBroken"].Supported || !byKey["nicBroken"].LogEnable {
			t.Fatalf("nicBroken mismatch: %+v", byKey["nicBroken"])
		}
		if byKey["illAccess"].Supported {
			t.Fatalf("expected illAccess Supported=false on 285278249, got %+v", byKey["illAccess"])
		}
		if byKey["diskError"].Supported {
			t.Fatalf("expected missing diskError Supported=false, got %+v", byKey["diskError"])
		}
	})
}
