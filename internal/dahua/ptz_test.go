package dahua

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"
)

func TestPTZControl_PresetsAndSpeedClamping(t *testing.T) {
	srv := newFakeMediaDVRIPServer(t)

	type ptzWireCall struct {
		method string
		object int64
		code   string
		arg1   int
		arg2   int
		arg3   int
		ch     int
	}
	var mu sync.Mutex
	var calls []ptzWireCall

	srv.customRPC = func(req mediaRPCReq) (fakeMediaRPCResult, bool) {
		switch req.Method {
		case "ptz.factory.instance":
			return fakeMediaRPCResult{Result: int64(4201)}, true
		case "ptz.destroy":
			return fakeMediaRPCResult{Result: true}, true
		case "ptz.stopMove":
			mu.Lock()
			calls = append(calls, ptzWireCall{
				method: req.Method,
				object: req.Object,
			})
			mu.Unlock()
			return fakeMediaRPCResult{Result: true}, true
		case "ptz.start", "ptz.stop":
			var p struct {
				Channel int    `json:"channel"`
				Code    string `json:"code"`
				Arg1    int    `json:"arg1"`
				Arg2    int    `json:"arg2"`
				Arg3    int    `json:"arg3"`
			}
			_ = json.Unmarshal(req.Params, &p)
			mu.Lock()
			calls = append(calls, ptzWireCall{
				method: req.Method,
				object: req.Object,
				code:   p.Code,
				arg1:   p.Arg1,
				arg2:   p.Arg2,
				arg3:   p.Arg3,
				ch:     p.Channel,
			})
			mu.Unlock()
			return fakeMediaRPCResult{Result: true}, true
		}
		return fakeMediaRPCResult{}, false
	}

	c := srv.dialClient(t)

	// Presets > 8 must NOT be clamped to 8; arg1=0, arg2=presetNum, arg3=0.
	if err := c.PTZControl(1, "GotoPreset", 15, true); err != nil {
		t.Fatalf("GotoPreset 15 start: %v", err)
	}
	if err := c.PTZControl(1, "SetPreset", 25, true); err != nil {
		t.Fatalf("SetPreset 25 start: %v", err)
	}
	if err := c.PTZControl(0, "ClearPreset", 32, false); err != nil {
		t.Fatalf("ClearPreset 32 stop: %v", err)
	}
	// Colon syntax ("GotoPreset:19") also supported cleanly.
	if err := c.PTZControl(0, "GotoPreset:19", 0, true); err != nil {
		t.Fatalf("GotoPreset:19 start: %v", err)
	}
	// Continuous move clamps speed to [1,8] and sends arg1=arg2=speed on start,
	// arg1=0, arg2=0 on stop (required for Dahua/KBVision NVRs to actually move).
	if err := c.PTZControl(0, "Up", 20, true); err != nil {
		t.Fatalf("Up speed 20: %v", err)
	}
	if err := c.PTZControl(1, "Left", 5, false); err != nil {
		t.Fatalf("Left stop: %v", err)
	}
	if err := c.PTZControl(1, "Stop", 0, false); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	// Unknown / malicious code rejected before sending RPC.
	if err := c.PTZControl(0, "EvilCode&foo=bar", 3, true); err == nil {
		t.Fatal("expected error for unknown PTZ code")
	}
	if err := c.PTZControl(0, "GotoPreset:0", 0, true); err == nil {
		t.Fatal("expected error for GotoPreset:0")
	}

	mu.Lock()
	defer mu.Unlock()
	if len(calls) != 7 {
		t.Fatalf("got %d PTZ wire calls, want 7: %+v", len(calls), calls)
	}
	want := []ptzWireCall{
		{method: "ptz.start", object: 4201, ch: 1, code: "GotoPreset", arg1: 0, arg2: 15, arg3: 0},
		{method: "ptz.start", object: 4201, ch: 1, code: "SetPreset", arg1: 0, arg2: 25, arg3: 0},
		{method: "ptz.stop", object: 4201, ch: 0, code: "ClearPreset", arg1: 0, arg2: 32, arg3: 0},
		{method: "ptz.start", object: 4201, ch: 0, code: "GotoPreset", arg1: 0, arg2: 19, arg3: 0},
		{method: "ptz.start", object: 4201, ch: 0, code: "Up", arg1: 8, arg2: 8, arg3: 0},
		{method: "ptz.stop", object: 4201, ch: 1, code: "Left", arg1: 0, arg2: 0, arg3: 0},
		{method: "ptz.stopMove", object: 4201},
	}
	for i := range want {
		if calls[i] != want[i] {
			t.Errorf("call[%d] = %+v, want %+v", i, calls[i], want[i])
		}
	}
}

func TestGetPTZPresets_RPCAndLeCollectionPointFallback(t *testing.T) {
	t.Run("ptz_getPresets_rpc", func(t *testing.T) {
		srv := newFakeMediaDVRIPServer(t)
		var mu sync.Mutex
		destroyed := false
		srv.customRPC = func(req mediaRPCReq) (fakeMediaRPCResult, bool) {
			switch req.Method {
			case "ptz.factory.instance":
				return fakeMediaRPCResult{Result: int64(9001)}, true
			case "ptz.getPresets":
				return fakeMediaRPCResult{
					Result: true,
					Params: map[string]any{
						"presets": []any{
							map[string]any{"Index": 1, "Name": "Front Gate"},
							map[string]any{"Index": 5, "Name": "Cashier"},
						},
					},
				}, true
			case "ptz.destroy":
				mu.Lock()
				destroyed = true
				mu.Unlock()
				return fakeMediaRPCResult{Result: true}, true
			}
			return fakeMediaRPCResult{}, false
		}

		c := srv.dialClient(t)
		presets, err := c.GetPTZPresets(context.Background(), 0)
		if err != nil {
			t.Fatalf("GetPTZPresets: %v", err)
		}
		if len(presets) != 2 || presets[0].Index != 1 || presets[0].Name != "Front Gate" || presets[1].Index != 5 || !presets[1].Enabled {
			t.Fatalf("unexpected presets: %+v", presets)
		}
		mu.Lock()
		gotDestroyed := destroyed
		mu.Unlock()
		if !gotDestroyed {
			t.Error("expected ptz.destroy to be called for factory instance cleanup")
		}
	})

	t.Run("imou_LeCollectionPoint_fallback", func(t *testing.T) {
		srv := newFakeMediaDVRIPServer(t)
		// ptz.getPresets unsupported on consumer Imou; presets live in LeCollectionPoint.
		srv.setTableValue("LeCollectionPoint", []any{
			map[string]any{"Pan": 0.25, "Tilt": 0.1, "Zoom": 0.0, "StayTime": 10, "Speed": 5},
			map[string]any{"Pan": 0.75, "Tilt": 0.4, "Zoom": 1.0, "StayTime": 15, "Speed": 3},
		})

		c := srv.dialClient(t)
		presets, err := c.GetPTZPresets(context.Background(), 0)
		if err != nil {
			t.Fatalf("GetPTZPresets LeCollectionPoint fallback: %v", err)
		}
		if len(presets) != 2 {
			t.Fatalf("got %d presets, want 2: %+v", len(presets), presets)
		}
		if presets[0].Index != 1 || presets[0].Pan != 0.25 || presets[0].StayTime != 10 || presets[0].Speed != 5 {
			t.Fatalf("preset[0] mismatch: %+v", presets[0])
		}
		if presets[1].Index != 2 || presets[1].Pan != 0.75 || presets[1].Tilt != 0.4 {
			t.Fatalf("preset[1] mismatch: %+v", presets[1])
		}
	})
}

func TestImouPTZExtras_FamB_FamA_AndStandardDahua(t *testing.T) {
	t.Run("imou_famb_both_tables", func(t *testing.T) {
		srv := newFakeMediaDVRIPServer(t)
		// Verified live shapes from #699: LeSmartTrack is array, LeLensMask is object.
		srv.setTableValue("LeSmartTrack", []any{map[string]any{"Enable": false, "StayTime": 30}})
		srv.setTableValue("LeLensMask", map[string]any{"Enable": false, "Mode": "Sleep"})

		c := srv.dialClient(t)
		ctx := context.Background()

		got, err := c.GetImouPTZExtras(ctx, 0)
		if err != nil {
			t.Fatalf("GetImouPTZExtras: %v", err)
		}
		if !got.SmartTrackSupported || got.SmartTrack || !got.LensMaskSupported || got.LensMask {
			t.Fatalf("initial ImouPTZExtras = %+v", got)
		}

		updated, err := c.SetImouPTZExtras(ctx, 0, mediaBoolPtr(true), mediaBoolPtr(true))
		if err != nil {
			t.Fatalf("SetImouPTZExtras: %v", err)
		}
		if !updated.SmartTrack || !updated.LensMask {
			t.Fatalf("updated ImouPTZExtras = %+v, want both true", updated)
		}
		// Lossless RMW check on extra keys.
		rawST := srv.getTableValue("LeSmartTrack").([]any)[0].(map[string]any)
		if mediaInt(rawST["StayTime"]) != 30 {
			t.Fatalf("LeSmartTrack.StayTime clobbered: %+v", rawST)
		}
		rawLM := srv.getTableValue("LeLensMask").(map[string]any)
		if rawLM["Mode"] != "Sleep" {
			t.Fatalf("LeLensMask.Mode clobbered: %+v", rawLM)
		}
	})

	t.Run("imou_fama_no_lensmask", func(t *testing.T) {
		srv := newFakeMediaDVRIPServer(t)
		srv.setTableValue("LeSmartTrack", []any{map[string]any{"Enable": false}})
		// LeLensMask intentionally absent (like IPC-GK2C-3C0WR).

		c := srv.dialClient(t)
		ctx := context.Background()

		got, err := c.GetImouPTZExtras(ctx, 0)
		if err != nil {
			t.Fatalf("GetImouPTZExtras FamA: %v", err)
		}
		if !got.SmartTrackSupported || got.LensMaskSupported {
			t.Fatalf("FamA supported flags = %+v, want SmartTrack=true LensMask=false", got)
		}

		// Updating only smartTrack succeeds cleanly.
		upd, err := c.SetImouPTZExtras(ctx, 0, mediaBoolPtr(true), nil)
		if err != nil {
			t.Fatalf("SetImouPTZExtras smartTrack only: %v", err)
		}
		if !upd.SmartTrack || upd.LensMaskSupported {
			t.Fatalf("unexpected FamA updated state: %+v", upd)
		}

		// Requesting lensMask returns ErrImouExtraUnsupported cleanly.
		if _, err := c.SetImouPTZExtras(ctx, 0, nil, mediaBoolPtr(true)); !errors.Is(err, ErrImouExtraUnsupported) {
			t.Fatalf("lensMask on FamA err = %v, want ErrImouExtraUnsupported", err)
		}
	})

	t.Run("standard_dahua_neither_table_and_ctx_cancel", func(t *testing.T) {
		srv := newFakeMediaDVRIPServer(t)
		c := srv.dialClient(t)

		got, err := c.GetImouPTZExtras(context.Background(), 0)
		if err != nil {
			t.Fatalf("GetImouPTZExtras standard Dahua: %v", err)
		}
		if got.SmartTrackSupported || got.LensMaskSupported {
			t.Fatalf("expected both unsupported, got %+v", got)
		}

		canceledCtx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := c.GetImouPTZExtras(canceledCtx, 0); !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
	})
}

func TestPTZControl_StopFallsBackWhenStopMoveSilent(t *testing.T) {
	srv := newFakeMediaDVRIPServer(t)
	srv.dropMethods = map[string]bool{"ptz.stopMove": true}

	var mu sync.Mutex
	var stopCh int = -1
	var stopCode string
	srv.customRPC = func(req mediaRPCReq) (fakeMediaRPCResult, bool) {
		switch req.Method {
		case "ptz.factory.instance":
			return fakeMediaRPCResult{Result: int64(7701)}, true
		case "ptz.destroy":
			return fakeMediaRPCResult{Result: true}, true
		case "ptz.stop":
			var p struct {
				Channel int    `json:"channel"`
				Code    string `json:"code"`
			}
			_ = json.Unmarshal(req.Params, &p)
			mu.Lock()
			stopCh = p.Channel
			stopCode = p.Code
			mu.Unlock()
			return fakeMediaRPCResult{Result: true}, true
		}
		return fakeMediaRPCResult{}, false
	}

	c := srv.dialClient(t)
	c.timeout = 8 * time.Second

	start := time.Now()
	if err := c.PTZControl(22, "Stop", 0, false); err != nil {
		t.Fatalf("PTZControl(Stop) with silent ptz.stopMove failed: %v", err)
	}
	elapsed := time.Since(start)
	if elapsed > 4*time.Second {
		t.Fatalf("PTZControl(Stop) took %v, expected <= 4s (bounded ptz.stopMove probe)", elapsed)
	}
	if c.timeout != 8*time.Second {
		t.Fatalf("client timeout was not restored: got %v, want 8s", c.timeout)
	}
	mu.Lock()
	defer mu.Unlock()
	if stopCh != 22 || stopCode != "Up" {
		t.Fatalf("fallback ptz.stop = (ch=%d, code=%q), want (22, \"Up\")", stopCh, stopCode)
	}
}
