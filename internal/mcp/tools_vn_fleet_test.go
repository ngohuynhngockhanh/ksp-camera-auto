package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/camera"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
)

const (
	testMCPVNFleetUser = "admin"
	testMCPVNFleetCred = "fixture-mcp-vnfleet-01"
)

func TestTools_VNFleetSchemasDefaultPortsAndPTZLimits(t *testing.T) {
	_, inv, srv := newTestSetup(t)

	// 1. Verify all 10 vendors appear in camera/credtest schemas and "tplink" in kspcam_scan_lan.
	allVendors := []string{"hikvision", "dahua", "tiandy", "raysharp", "xiongmai", "tvt", "seetong", "uniview", "tplink", "onvif"}
	checked := 0
	for _, tool := range srv.Registry().List() {
		raw, _ := json.Marshal(tool.InputSchema)
		s := string(raw)
		switch tool.Name {
		case "kspcam_list_cameras", "kspcam_upsert_camera", "kspcam_try_password":
			for _, v := range allVendors {
				if !strings.Contains(s, `"`+v+`"`) {
					t.Errorf("tool %s schema missing vendor %q: %s", tool.Name, v, s)
				}
			}
			checked++
		case "kspcam_scan_lan":
			if !strings.Contains(s, `"tplink"`) {
				t.Errorf("tool kspcam_scan_lan schema missing \"tplink\": %s", s)
			}
			checked++
		}
	}
	if checked != 4 {
		t.Fatalf("expected 4 schemas checked, got %d", checked)
	}

	// 2. Upsert all 5 Wave 1 vendors with port=0 and verify default port assignment + list filtering.
	targets := []struct {
		id       string
		vendor   config.Vendor
		host     string
		wantPort int
		maxP     int
	}{
		{"td-mcp-1", config.VendorTiandy, "192.168.20.1", 80, 256},
		{"rs-mcp-1", config.VendorRaysharp, "192.168.20.2", 80, 255},
		{"unv-mcp-1", config.VendorUniview, "192.168.20.3", 80, 255},
		{"tp-mcp-1", config.VendorTPLink, "192.168.20.4", 443, 255},
		{"ov-mcp-1", config.VendorONVIF, "192.168.20.5", 80, 255},
	}

	stubs := make(map[string]*mockMCPTVTXMCamera, len(targets))
	for _, tc := range targets {
		args := map[string]any{
			"id":       tc.id,
			"name":     "MCP " + string(tc.vendor),
			"host":     tc.host,
			"port":     0,
			"vendor":   string(tc.vendor),
			"username": testMCPVNFleetUser,
		}
		args["password"] = testMCPVNFleetCred
		callMCPToolOK(t, srv, "kspcam_upsert_camera", args)

		saved, ok := inv.Get(tc.id)
		if !ok || saved.Vendor != tc.vendor || saved.Port != tc.wantPort {
			t.Fatalf("%s saved = (ok=%v, vendor=%q, port=%d), want (%q, %d)",
				tc.id, ok, saved.Vendor, saved.Port, tc.vendor, tc.wantPort)
		}

		listOut := callMCPToolOK(t, srv, "kspcam_list_cameras", map[string]any{"vendor": string(tc.vendor)})
		if !strings.Contains(listOut, tc.id) {
			t.Errorf("kspcam_list_cameras(%s) missing %s: %s", tc.vendor, tc.id, listOut)
		}
		stubs[tc.id] = &mockMCPTVTXMCamera{vendor: tc.vendor}
	}

	// 3. Verify PTZ preset ceilings (256 for Tiandy, 255 for Raysharp/Uniview/TP-Link/ONVIF).
	prevOpen := mcpOpenCamera
	mcpOpenCamera = func(_ context.Context, d config.Device, _ time.Duration) (camera.Camera, error) {
		st, ok := stubs[d.ID]
		if !ok {
			return nil, fmt.Errorf("unexpected device %s", d.ID)
		}
		return st, nil
	}
	t.Cleanup(func() { mcpOpenCamera = prevOpen })

	ctx := context.Background()
	for _, tc := range targets {
		out := callMCPToolOK(t, srv, "kspcam_ptz_preset", map[string]any{
			"id":     tc.id,
			"code":   "GotoPreset",
			"preset": tc.maxP,
		})
		if !strings.Contains(out, fmt.Sprintf(`"preset":%d`, tc.maxP)) {
			t.Errorf("%s kspcam_ptz_preset(%d) = %s", tc.id, tc.maxP, out)
		}

		overJSON, _ := json.Marshal(map[string]any{
			"id":     tc.id,
			"code":   "GotoPreset",
			"preset": tc.maxP + 1,
		})
		res, err := srv.Registry().Call(ctx, "kspcam_ptz_preset", overJSON)
		if err == nil && !res.IsError {
			t.Errorf("%s preset %d should fail validation", tc.id, tc.maxP+1)
		}
	}
}
