package dahua

import (
	"encoding/json"
	"sync"
	"testing"
)

func TestPicture_IndexedPerChannelOnBusyNVRWithNullFullTable(t *testing.T) {
	srv := newFakeMediaDVRIPServer(t)

	var mu sync.Mutex
	colorCh10 := []any{
		map[string]any{"Brightness": float64(50), "Contrast": float64(50), "Saturation": float64(50), "Hue": float64(50)},
		map[string]any{"Brightness": float64(50), "Contrast": float64(50), "Saturation": float64(50), "Hue": float64(50)},
	}
	optsCh10 := map[string]any{
		"Flip":                 false,
		"ExposureCompensation": float64(50),
		"Backlight":            float64(0),
		"DayNightColor":        float64(1),
	}
	var setColorIndexed, setOptsIndexed bool

	srv.customRPC = func(req mediaRPCReq) (fakeMediaRPCResult, bool) {
		switch req.Method {
		case "configManager.getConfig":
			var p struct {
				Name string `json:"name"`
			}
			_ = json.Unmarshal(req.Params, &p)
			mu.Lock()
			defer mu.Unlock()
			switch p.Name {
			case "VideoColor[10]":
				return fakeMediaRPCResult{Result: true, Params: map[string]any{"table": colorCh10}}, true
			case "VideoInOptions[10]":
				return fakeMediaRPCResult{Result: true, Params: map[string]any{"table": optsCh10}}, true
			case "VideoInOptions":
				// Simulate DH-NVR4232-HDS2 full table returning null for timed-out remote channels.
				full := make([]any, 32)
				return fakeMediaRPCResult{Result: true, Params: map[string]any{"table": full}}, true
			}
		case "configManager.setConfig":
			var p struct {
				Name  string `json:"name"`
				Table any    `json:"table"`
			}
			_ = json.Unmarshal(req.Params, &p)
			mu.Lock()
			defer mu.Unlock()
			switch p.Name {
			case "VideoColor[10]":
				if arr, ok := p.Table.([]any); ok {
					colorCh10 = arr
					setColorIndexed = true
					return fakeMediaRPCResult{Result: true}, true
				}
			case "VideoInOptions[10]":
				if m, ok := p.Table.(map[string]any); ok {
					optsCh10 = m
					setOptsIndexed = true
					return fakeMediaRPCResult{Result: true}, true
				}
			}
		}
		return fakeMediaRPCResult{}, false
	}

	c := srv.dialClient(t)

	col, opts, err := c.GetPicture(10)
	if err != nil {
		t.Fatalf("GetPicture(10) failed: %v", err)
	}
	if col["Brightness"] != float64(50) || opts["ExposureCompensation"] != float64(50) {
		t.Fatalf("GetPicture(10) unexpected values: col=%+v opts=%+v", col, opts)
	}

	colAfter, optsAfter, err := c.SetPicture(10,
		map[string]any{"Brightness": float64(42), "Contrast": float64(60), "Saturation": float64(58)},
		map[string]any{"ExposureCompensation": float64(35), "Backlight": float64(3)},
	)
	if err != nil {
		t.Fatalf("SetPicture(10) failed: %v", err)
	}
	if !setColorIndexed || !setOptsIndexed {
		t.Fatalf("expected indexed writes, got setColorIndexed=%v setOptsIndexed=%v", setColorIndexed, setOptsIndexed)
	}
	if colAfter["Brightness"] != float64(42) || colAfter["Contrast"] != float64(60) || colAfter["Saturation"] != float64(58) {
		t.Fatalf("SetPicture(10) color read-back mismatch: %+v", colAfter)
	}
	if optsAfter["ExposureCompensation"] != float64(35) || optsAfter["Backlight"] != float64(3) {
		t.Fatalf("SetPicture(10) options read-back mismatch: %+v", optsAfter)
	}
}

func TestPicture_FullTableFallbackWhenIndexedUnsupported(t *testing.T) {
	srv := newFakeMediaDVRIPServer(t)
	srv.rejectIndexed = true
	srv.setTableValue("VideoColor", []any{
		[]any{map[string]any{"Brightness": float64(50), "Contrast": float64(50), "Saturation": float64(50)}},
	})
	srv.setTableValue("VideoInOptions", []any{
		map[string]any{"Flip": false, "ExposureCompensation": float64(50)},
	})

	c := srv.dialClient(t)
	col, opts, err := c.SetPicture(0,
		map[string]any{"Brightness": float64(44)},
		map[string]any{"ExposureCompensation": float64(40)},
	)
	if err != nil {
		t.Fatalf("SetPicture fallback failed: %v", err)
	}
	if col["Brightness"] != float64(44) || opts["ExposureCompensation"] != float64(40) {
		t.Fatalf("SetPicture fallback read-back mismatch: col=%+v opts=%+v", col, opts)
	}
}

func TestPicture_ColorOnlySucceedsWhenVideoInOptionsNull(t *testing.T) {
	srv := newFakeMediaDVRIPServer(t)
	srv.setTableValue("VideoColor", []any{
		[]any{map[string]any{"Brightness": float64(50), "Contrast": float64(50), "Saturation": float64(50)}},
	})
	srv.setTableValue("VideoInOptions", []any{nil})

	c := srv.dialClient(t)
	col, opts, err := c.SetPicture(0, map[string]any{"Contrast": float64(62)}, nil)
	if err != nil {
		t.Fatalf("SetPicture color-only with null VideoInOptions failed: %v", err)
	}
	if col["Contrast"] != float64(62) || len(opts) != 0 {
		t.Fatalf("unexpected read-back: col=%+v opts=%+v", col, opts)
	}
}
