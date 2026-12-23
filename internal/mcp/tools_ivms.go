package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/camera"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
)

func resolveMCPTimeout(cfg *config.Config, timeoutSeconds, minSeconds int) time.Duration {
	sec := timeoutSeconds
	if sec <= 0 && cfg != nil {
		sec = cfg.Defaults.TimeoutSeconds
	}
	if sec <= 0 {
		sec = 30
	}
	if minSeconds > 0 && sec < minSeconds {
		sec = minSeconds
	}
	if sec > 600 {
		sec = 600
	}
	return time.Duration(sec) * time.Second
}

// mcpOpenCamera defaults to camera.Open and may be swapped in package tests.
var mcpOpenCamera = camera.Open

func openCameraForMCP(ctx context.Context, cfg *config.Config, inv *config.Inventory, rawID string, timeoutSeconds, minSeconds int) (camera.Camera, config.Device, context.Context, context.CancelFunc, ToolResult, error) {
	id := strings.TrimSpace(rawID)
	if id == "" {
		err := fmt.Errorf("device id is required")
		return nil, config.Device{}, nil, nil, NewErrorResult(err.Error()), err
	}
	dev, ok := inv.Get(id)
	if !ok {
		err := fmt.Errorf("device %q not found in inventory", id)
		return nil, config.Device{}, nil, nil, NewErrorResult(err.Error()), err
	}
	to := resolveMCPTimeout(cfg, timeoutSeconds, minSeconds)
	callCtx, cancel := context.WithTimeout(ctx, to)
	cam, err := mcpOpenCamera(callCtx, dev, to)
	if err != nil {
		cancel()
		return nil, dev, nil, nil, NewErrorResult(fmt.Sprintf("failed to connect to %s: %v", id, err)), err
	}
	return cam, dev, callCtx, cancel, ToolResult{}, nil
}

// registerIVMSTools registers all 30 iVMS-4200 & missing camera-parity MCP tools
// (11 existing-endpoint parity tools + 19 Phase A/B/C/D EZVIZ/Hikvision tools).
func registerIVMSTools(r *Registry, cfg *config.Config, inv *config.Inventory) {
	// --- Missing Existing-Endpoint Parity Tools (11) ---

	// 1. kspcam_get_storage
	r.Register(Tool{
		Name:        "kspcam_get_storage",
		Description: "Read SD card / HDD storage devices, capacity, used space, and health status on a camera or NVR.",
		InputSchema: ToolInputSchema{
			Type:     "object",
			Required: []string{"id"},
			Properties: map[string]any{
				"id":             map[string]any{"type": "string", "description": "Device ID from kspcam inventory"},
				"timeoutSeconds": map[string]any{"type": "integer", "description": "Optional timeout in seconds"},
			},
		},
	}, func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
		var req struct {
			ID             string `json:"id"`
			TimeoutSeconds int    `json:"timeoutSeconds,omitempty"`
		}
		if err := json.Unmarshal(args, &req); err != nil {
			return NewErrorResult("invalid arguments: " + err.Error()), err
		}
		cam, dev, callCtx, cancel, errRes, err := openCameraForMCP(ctx, cfg, inv, req.ID, req.TimeoutSeconds, 0)
		if err != nil {
			return errRes, err
		}
		defer cancel()
		defer cam.Close()

		sm, ok := cam.(camera.StorageManager)
		if !ok {
			err := fmt.Errorf("camera %s (%s) does not support storage inspection", dev.ID, dev.Vendor)
			return NewErrorResult(err.Error()), err
		}
		devs, err := sm.GetStorageInfo(callCtx)
		if err != nil {
			return NewErrorResult("get storage failed: " + err.Error()), err
		}
		return NewJSONResult(map[string]any{"status": "success", "id": dev.ID, "devices": devs})
	})

	// 2. kspcam_format_storage
	r.Register(Tool{
		Name:        "kspcam_format_storage",
		Description: "Format an SD card or HDD on a camera or NVR (DESTRUCTIVE: erases all recordings; requires confirm=true).",
		InputSchema: ToolInputSchema{
			Type:     "object",
			Required: []string{"id", "name", "confirm"},
			Properties: map[string]any{
				"id":             map[string]any{"type": "string", "description": "Device ID"},
				"name":           map[string]any{"type": "string", "description": "Storage device name or disk number (e.g. 'SD-0', 'HDD-1', or '0')"},
				"confirm":        map[string]any{"type": "boolean", "description": "Safety guard: must be true to erase and format storage"},
				"timeoutSeconds": map[string]any{"type": "integer", "description": "Optional timeout in seconds (minimum 120s enforced)"},
			},
		},
	}, func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
		var req struct {
			ID             string `json:"id"`
			Name           string `json:"name"`
			Confirm        bool   `json:"confirm"`
			TimeoutSeconds int    `json:"timeoutSeconds,omitempty"`
		}
		if err := json.Unmarshal(args, &req); err != nil {
			return NewErrorResult("invalid arguments: " + err.Error()), err
		}
		if !req.Confirm {
			err := fmt.Errorf("format_storage is destructive and erases all recordings; set confirm=true to proceed")
			return NewErrorResult(err.Error()), err
		}
		req.Name = strings.TrimSpace(req.Name)
		if req.Name == "" {
			err := fmt.Errorf("storage name is required")
			return NewErrorResult(err.Error()), err
		}
		cam, dev, callCtx, cancel, errRes, err := openCameraForMCP(ctx, cfg, inv, req.ID, req.TimeoutSeconds, 120)
		if err != nil {
			return errRes, err
		}
		defer cancel()
		defer cam.Close()

		sm, ok := cam.(camera.StorageManager)
		if !ok {
			err := fmt.Errorf("camera %s (%s) does not support storage formatting", dev.ID, dev.Vendor)
			return NewErrorResult(err.Error()), err
		}
		if err := sm.FormatStorage(callCtx, req.Name); err != nil {
			return NewErrorResult("format storage failed: " + err.Error()), err
		}
		return NewJSONResult(map[string]any{
			"status": "success",
			"id":     dev.ID,
			"name":   req.Name,
			"note":   "format command completed",
		})
	})

	// 3. kspcam_set_storage_property
	r.Register(Tool{
		Name:        "kspcam_set_storage_property",
		Description: "Set SD card / HDD ReadWrite (0), Redundancy (1), or ReadOnly (2) attribute and optional recycle/overwrite flag.",
		InputSchema: ToolInputSchema{
			Type:     "object",
			Required: []string{"id", "attr"},
			Properties: map[string]any{
				"id":             map[string]any{"type": "string", "description": "Device ID"},
				"hdNo":           map[string]any{"type": "integer", "description": "Disk/SD bay number (default 0)"},
				"attr":           map[string]any{"type": "integer", "description": "0=ReadWrite, 1=Redundancy, 2=ReadOnly"},
				"recycle":        map[string]any{"type": "boolean", "description": "Optional overwrite-when-full recycle toggle"},
				"timeoutSeconds": map[string]any{"type": "integer"},
			},
		},
	}, func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
		var req struct {
			ID             string `json:"id"`
			HDNo           int    `json:"hdNo,omitempty"`
			Attr           *int   `json:"attr"`
			Recycle        *bool  `json:"recycle,omitempty"`
			TimeoutSeconds int    `json:"timeoutSeconds,omitempty"`
		}
		if err := json.Unmarshal(args, &req); err != nil {
			return NewErrorResult("invalid arguments: " + err.Error()), err
		}
		if req.Attr == nil {
			err := fmt.Errorf("attr is required (0=ReadWrite, 1=Redundancy, 2=ReadOnly)")
			return NewErrorResult(err.Error()), err
		}
		cam, dev, callCtx, cancel, errRes, err := openCameraForMCP(ctx, cfg, inv, req.ID, req.TimeoutSeconds, 0)
		if err != nil {
			return errRes, err
		}
		defer cancel()
		defer cam.Close()

		rm, ok := cam.(camera.RecordScheduleManager)
		if !ok {
			err := fmt.Errorf("camera %s (%s) does not support storage property configuration", dev.ID, dev.Vendor)
			return NewErrorResult(err.Error()), err
		}
		if err := rm.SetStorageProperty(callCtx, req.HDNo, *req.Attr, req.Recycle); err != nil {
			return NewErrorResult("set storage property failed: " + err.Error()), err
		}
		return NewJSONResult(map[string]any{"status": "success", "id": dev.ID, "hdNo": req.HDNo, "attr": *req.Attr})
	})

	// 4. kspcam_get_device_time
	r.Register(Tool{
		Name:        "kspcam_get_device_time",
		Description: "Read device system clock, NTP settings, and optional Hikvision/EZVIZ timezone index & DST schedule.",
		InputSchema: ToolInputSchema{
			Type:     "object",
			Required: []string{"id"},
			Properties: map[string]any{
				"id":             map[string]any{"type": "string", "description": "Device ID"},
				"timeoutSeconds": map[string]any{"type": "integer"},
			},
		},
	}, func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
		var req struct {
			ID             string `json:"id"`
			TimeoutSeconds int    `json:"timeoutSeconds,omitempty"`
		}
		if err := json.Unmarshal(args, &req); err != nil {
			return NewErrorResult("invalid arguments: " + err.Error()), err
		}
		cam, dev, callCtx, cancel, errRes, err := openCameraForMCP(ctx, cfg, inv, req.ID, req.TimeoutSeconds, 0)
		if err != nil {
			return errRes, err
		}
		defer cancel()
		defer cam.Close()

		tc, ok := cam.(camera.DeviceTimeConfig)
		if !ok {
			err := fmt.Errorf("camera %s (%s) does not support device time config", dev.ID, dev.Vendor)
			return NewErrorResult(err.Error()), err
		}
		tcfg, err := tc.GetTimeConfig(callCtx)
		if err != nil {
			return NewErrorResult("get device time failed: " + err.Error()), err
		}
		out := map[string]any{
			"status":       "success",
			"id":           dev.ID,
			"currentTime":  tcfg.CurrentTime,
			"ntpEnable":    tcfg.NTPEnable,
			"ntpAddress":   tcfg.NTPAddress,
			"ntpPort":      tcfg.NTPPort,
			"updatePeriod": tcfg.UpdatePeriod,
			"timeZone":     tcfg.TimeZone,
			"timeZoneDesc": tcfg.TimeZoneDesc,
		}
		if zm, ok := cam.(camera.ZoneDSTManager); ok {
			if z, zerr := zm.GetZoneAndDST(callCtx); zerr == nil {
				out["timezoneIndex"] = z.TimezoneIndex
				out["dstEnabled"] = z.DSTEnabled
				out["dstBiasMin"] = z.DSTBiasMin
				if z.BeginPoint != nil {
					out["beginPoint"] = z.BeginPoint
				}
				if z.EndPoint != nil {
					out["endPoint"] = z.EndPoint
				}
			}
		}
		return NewJSONResult(out)
	})

	// 5. kspcam_set_device_time
	r.Register(Tool{
		Name:        "kspcam_set_device_time",
		Description: "Sync device clock, NTP settings, and optional Hikvision/EZVIZ timezone index & DST schedule via partial update.",
		InputSchema: ToolInputSchema{
			Type:     "object",
			Required: []string{"id"},
			Properties: map[string]any{
				"id":             map[string]any{"type": "string", "description": "Device ID"},
				"currentTime":    map[string]any{"type": "string", "description": "Wall-clock time 'YYYY-MM-DD HH:MM:SS'"},
				"ntpEnable":      map[string]any{"type": "boolean"},
				"ntpAddress":     map[string]any{"type": "string"},
				"ntpPort":        map[string]any{"type": "integer"},
				"updatePeriod":   map[string]any{"type": "integer", "description": "NTP sync interval in minutes"},
				"timeZone":       map[string]any{"type": "integer"},
				"timeZoneDesc":   map[string]any{"type": "string"},
				"timezoneIndex":  map[string]any{"type": "integer", "description": "Hikvision ZONEANDDST index (e.g. 26 = UTC+07:00)"},
				"dstEnabled":     map[string]any{"type": "boolean"},
				"dstBiasMin":     map[string]any{"type": "integer", "description": "DST offset in minutes (0..255, e.g. 60)"},
				"beginPoint":     map[string]any{"type": "object", "description": "Optional DST start rule {month,weekNo,weekDate,hour,minute}"},
				"endPoint":       map[string]any{"type": "object", "description": "Optional DST end rule {month,weekNo,weekDate,hour,minute}"},
				"timeoutSeconds": map[string]any{"type": "integer"},
			},
		},
	}, func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
		var req struct {
			ID             string                   `json:"id"`
			CurrentTime    *string                  `json:"currentTime,omitempty"`
			NTPEnable      *bool                    `json:"ntpEnable,omitempty"`
			NTPAddress     *string                  `json:"ntpAddress,omitempty"`
			NTPPort        *int                     `json:"ntpPort,omitempty"`
			UpdatePeriod   *int                     `json:"updatePeriod,omitempty"`
			TimeZone       *int                     `json:"timeZone,omitempty"`
			TimeZoneDesc   *string                  `json:"timeZoneDesc,omitempty"`
			TimezoneIndex  *int                     `json:"timezoneIndex,omitempty"`
			DSTEnabled     *bool                    `json:"dstEnabled,omitempty"`
			DSTBiasMin     *int                     `json:"dstBiasMin,omitempty"`
			BeginPoint     *camera.DSTTimePointInfo `json:"beginPoint,omitempty"`
			EndPoint       *camera.DSTTimePointInfo `json:"endPoint,omitempty"`
			TimeoutSeconds int                      `json:"timeoutSeconds,omitempty"`
		}
		if err := json.Unmarshal(args, &req); err != nil {
			return NewErrorResult("invalid arguments: " + err.Error()), err
		}
		hasTime := req.CurrentTime != nil || req.NTPEnable != nil || req.NTPAddress != nil ||
			req.NTPPort != nil || req.UpdatePeriod != nil || req.TimeZone != nil || req.TimeZoneDesc != nil
		hasZone := req.TimezoneIndex != nil || req.DSTEnabled != nil || req.DSTBiasMin != nil ||
			req.BeginPoint != nil || req.EndPoint != nil
		if !hasTime && !hasZone {
			err := fmt.Errorf("at least one time, NTP, or timezone/DST field is required")
			return NewErrorResult(err.Error()), err
		}

		cam, dev, callCtx, cancel, errRes, err := openCameraForMCP(ctx, cfg, inv, req.ID, req.TimeoutSeconds, 0)
		if err != nil {
			return errRes, err
		}
		defer cancel()
		defer cam.Close()

		tc, ok := cam.(camera.DeviceTimeConfig)
		if !ok {
			err := fmt.Errorf("camera %s (%s) does not support device time config", dev.ID, dev.Vendor)
			return NewErrorResult(err.Error()), err
		}
		if hasTime {
			merged := dahua.TimeConfig{}
			if cur, gerr := tc.GetTimeConfig(callCtx); gerr == nil {
				merged = cur
				merged.CurrentTime = "" // Only set clock if caller explicitly passed currentTime.
			}
			if req.CurrentTime != nil {
				merged.CurrentTime = *req.CurrentTime
			}
			if req.NTPEnable != nil {
				merged.NTPEnable = *req.NTPEnable
			}
			if req.NTPAddress != nil {
				merged.NTPAddress = *req.NTPAddress
			}
			if req.NTPPort != nil {
				merged.NTPPort = *req.NTPPort
			}
			if req.UpdatePeriod != nil {
				merged.UpdatePeriod = *req.UpdatePeriod
			}
			if req.TimeZone != nil {
				merged.TimeZone = *req.TimeZone
			}
			if req.TimeZoneDesc != nil {
				merged.TimeZoneDesc = *req.TimeZoneDesc
			}
			if err := tc.SetTimeConfig(callCtx, merged); err != nil {
				return NewErrorResult("set device time failed: " + err.Error()), err
			}
		}
		if hasZone {
			zm, ok := cam.(camera.ZoneDSTManager)
			if !ok {
				err := fmt.Errorf("camera %s (%s) does not support timezone/DST config", dev.ID, dev.Vendor)
				return NewErrorResult(err.Error()), err
			}
			if _, err := zm.SetZoneAndDST(callCtx, camera.ZoneAndDSTUpdate{
				TimezoneIndex: req.TimezoneIndex,
				DSTEnabled:    req.DSTEnabled,
				DSTBiasMin:    req.DSTBiasMin,
				BeginPoint:    req.BeginPoint,
				EndPoint:      req.EndPoint,
			}); err != nil {
				return NewErrorResult("set timezone/DST failed: " + err.Error()), err
			}
		}
		tcfg, err := tc.GetTimeConfig(callCtx)
		if err != nil {
			return NewJSONResult(map[string]any{"status": "success", "id": dev.ID})
		}
		out := map[string]any{
			"status":       "success",
			"id":           dev.ID,
			"currentTime":  tcfg.CurrentTime,
			"ntpEnable":    tcfg.NTPEnable,
			"ntpAddress":   tcfg.NTPAddress,
			"ntpPort":      tcfg.NTPPort,
			"updatePeriod": tcfg.UpdatePeriod,
			"timeZone":     tcfg.TimeZone,
			"timeZoneDesc": tcfg.TimeZoneDesc,
		}
		if zm, ok := cam.(camera.ZoneDSTManager); ok {
			if z, zerr := zm.GetZoneAndDST(callCtx); zerr == nil {
				out["timezoneIndex"] = z.TimezoneIndex
				out["dstEnabled"] = z.DSTEnabled
				out["dstBiasMin"] = z.DSTBiasMin
			}
		}
		return NewJSONResult(out)
	})

	// 6. kspcam_ptz_move
	r.Register(Tool{
		Name:        "kspcam_ptz_move",
		Description: "Start or stop directional PTZ movement (pan, tilt, zoom, focus, iris) on a camera channel (speed 1..7 on Hikvision/EZVIZ, 1..8 on Dahua).",
		InputSchema: ToolInputSchema{
			Type:     "object",
			Required: []string{"id", "code"},
			Properties: map[string]any{
				"id":      map[string]any{"type": "string", "description": "Device ID"},
				"channel": map[string]any{"type": "integer", "description": "0-based channel index (default 0)"},
				"code": map[string]any{
					"type": "string",
					"enum": []string{"Up", "Down", "Left", "Right", "LeftUp", "RightUp", "LeftDown", "RightDown", "ZoomTele", "ZoomWide", "FocusFar", "FocusNear", "IrisLarge", "IrisSmall", "PanAuto"},
				},
				"speed":          map[string]any{"type": "integer", "description": "Movement speed (default 4; clamped 1..7 on Hikvision/EZVIZ)"},
				"start":          map[string]any{"type": "boolean", "description": "true to start moving (default), false to stop"},
				"timeoutSeconds": map[string]any{"type": "integer"},
			},
		},
	}, func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
		var req struct {
			ID             string `json:"id"`
			Channel        int    `json:"channel,omitempty"`
			Code           string `json:"code"`
			Speed          int    `json:"speed,omitempty"`
			Start          *bool  `json:"start,omitempty"`
			TimeoutSeconds int    `json:"timeoutSeconds,omitempty"`
		}
		if err := json.Unmarshal(args, &req); err != nil {
			return NewErrorResult("invalid arguments: " + err.Error()), err
		}
		req.Code = strings.TrimSpace(req.Code)
		if req.Code == "" {
			err := fmt.Errorf("code is required")
			return NewErrorResult(err.Error()), err
		}
		if req.Channel < 0 {
			err := fmt.Errorf("channel cannot be negative")
			return NewErrorResult(err.Error()), err
		}
		start := true
		if req.Start != nil {
			start = *req.Start
		}
		speed := req.Speed
		if speed <= 0 {
			speed = 4
		}

		cam, dev, callCtx, cancel, errRes, err := openCameraForMCP(ctx, cfg, inv, req.ID, req.TimeoutSeconds, 0)
		if err != nil {
			return errRes, err
		}
		defer cancel()
		defer cam.Close()

		ptz, ok := cam.(camera.PTZControl)
		if !ok {
			err := fmt.Errorf("camera %s (%s) does not support PTZ control", dev.ID, dev.Vendor)
			return NewErrorResult(err.Error()), err
		}
		effCh := dev.ResolveChannel(req.Channel)
		if err := ptz.PTZMove(callCtx, effCh, req.Code, speed, start); err != nil {
			return NewErrorResult("ptz move failed: " + err.Error()), err
		}
		return NewJSONResult(map[string]any{
			"status":  "success",
			"id":      dev.ID,
			"channel": effCh,
			"code":    req.Code,
			"speed":   speed,
			"start":   start,
		})
	})

	// 7. kspcam_ptz_preset
	r.Register(Tool{
		Name:        "kspcam_ptz_preset",
		Description: "Invoke, save, or clear a PTZ preset point (1..32) using GotoPreset, SetPreset, or ClearPreset.",
		InputSchema: ToolInputSchema{
			Type:     "object",
			Required: []string{"id", "code", "preset"},
			Properties: map[string]any{
				"id":      map[string]any{"type": "string", "description": "Device ID"},
				"channel": map[string]any{"type": "integer", "description": "0-based channel index (default 0)"},
				"code": map[string]any{
					"type":        "string",
					"enum":        []string{"GotoPreset", "SetPreset", "ClearPreset"},
					"description": "Preset operation",
				},
				"preset":         map[string]any{"type": "integer", "description": "Preset index (1..32)"},
				"timeoutSeconds": map[string]any{"type": "integer"},
			},
		},
	}, func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
		var req struct {
			ID             string `json:"id"`
			Channel        int    `json:"channel,omitempty"`
			Code           string `json:"code"`
			Action         string `json:"action,omitempty"`
			Preset         int    `json:"preset"`
			TimeoutSeconds int    `json:"timeoutSeconds,omitempty"`
		}
		if err := json.Unmarshal(args, &req); err != nil {
			return NewErrorResult("invalid arguments: " + err.Error()), err
		}
		code := strings.TrimSpace(req.Code)
		if code == "" {
			code = strings.TrimSpace(req.Action)
		}
		switch code {
		case "GotoPreset", "SetPreset", "ClearPreset":
		default:
			err := fmt.Errorf("code must be GotoPreset, SetPreset, or ClearPreset (got %q)", code)
			return NewErrorResult(err.Error()), err
		}
		maxPreset := 32
		if dev, found := inv.Get(strings.TrimSpace(req.ID)); found {
			switch dev.Vendor {
			case config.VendorDahua:
				maxPreset = 300
			case config.VendorTiandy:
				maxPreset = 256
			case config.VendorSeetong, config.VendorTVT, config.VendorXiongmai,
				config.VendorRaysharp, config.VendorUniview, config.VendorTPLink, config.VendorONVIF:
				maxPreset = 255
			}
		}
		if req.Preset < 1 || req.Preset > maxPreset {
			err := fmt.Errorf("preset must be between 1 and %d (got %d)", maxPreset, req.Preset)
			return NewErrorResult(err.Error()), err
		}
		if req.Channel < 0 {
			err := fmt.Errorf("channel cannot be negative")
			return NewErrorResult(err.Error()), err
		}

		cam, dev, callCtx, cancel, errRes, err := openCameraForMCP(ctx, cfg, inv, req.ID, req.TimeoutSeconds, 0)
		if err != nil {
			return errRes, err
		}
		defer cancel()
		defer cam.Close()

		ptz, ok := cam.(camera.PTZControl)
		if !ok {
			err := fmt.Errorf("camera %s (%s) does not support PTZ presets", dev.ID, dev.Vendor)
			return NewErrorResult(err.Error()), err
		}
		effCh := dev.ResolveChannel(req.Channel)
		if err := ptz.PTZMove(callCtx, effCh, code, req.Preset, true); err != nil {
			return NewErrorResult("ptz preset failed: " + err.Error()), err
		}
		return NewJSONResult(map[string]any{
			"status":  "success",
			"id":      dev.ID,
			"channel": effCh,
			"code":    code,
			"preset":  req.Preset,
		})
	})

	// 8. kspcam_set_network
	r.Register(Tool{
		Name:        "kspcam_set_network",
		Description: "Update IPv4 static IP, subnet mask, gateway, DNS, or DHCP mode on a camera network interface.",
		InputSchema: ToolInputSchema{
			Type:     "object",
			Required: []string{"id", "interface"},
			Properties: map[string]any{
				"id":             map[string]any{"type": "string", "description": "Device ID"},
				"interface":      map[string]any{"type": "string", "description": "Interface name/ID (e.g. '1', 'eth0')"},
				"dhcpEnable":     map[string]any{"type": "boolean"},
				"ipAddress":      map[string]any{"type": "string"},
				"subnetMask":     map[string]any{"type": "string"},
				"gateway":        map[string]any{"type": "string"},
				"dns":            map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"timeoutSeconds": map[string]any{"type": "integer"},
			},
		},
	}, func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
		var req struct {
			ID             string   `json:"id"`
			Interface      string   `json:"interface"`
			DhcpEnable     bool     `json:"dhcpEnable"`
			IPAddress      string   `json:"ipAddress,omitempty"`
			SubnetMask     string   `json:"subnetMask,omitempty"`
			Gateway        string   `json:"gateway,omitempty"`
			DNS            []string `json:"dns,omitempty"`
			TimeoutSeconds int      `json:"timeoutSeconds,omitempty"`
		}
		if err := json.Unmarshal(args, &req); err != nil {
			return NewErrorResult("invalid arguments: " + err.Error()), err
		}
		req.Interface = strings.TrimSpace(req.Interface)
		if req.Interface == "" {
			err := fmt.Errorf("interface is required")
			return NewErrorResult(err.Error()), err
		}
		cam, dev, callCtx, cancel, errRes, err := openCameraForMCP(ctx, cfg, inv, req.ID, req.TimeoutSeconds, 0)
		if err != nil {
			return errRes, err
		}
		defer cancel()
		defer cam.Close()

		ns, ok := cam.(camera.NetworkSettings)
		if !ok {
			err := fmt.Errorf("camera %s (%s) does not support network configuration", dev.ID, dev.Vendor)
			return NewErrorResult(err.Error()), err
		}
		if err := ns.SetStaticIP(callCtx, req.Interface, req.DhcpEnable, req.IPAddress, req.SubnetMask, req.Gateway, req.DNS); err != nil {
			return NewErrorResult("set network failed: " + err.Error()), err
		}
		netCfg, rerr := ns.GetNetworkConfig(callCtx)
		if rerr != nil {
			return NewJSONResult(map[string]any{
				"status": "success",
				"id":     dev.ID,
				"note":   "network config applied; device may have switched IP or restarted",
			})
		}
		return NewJSONResult(map[string]any{"status": "success", "id": dev.ID, "network": netCfg})
	})

	// 9. kspcam_get_wifi
	r.Register(Tool{
		Name:        "kspcam_get_wifi",
		Description: "Read configured Wi-Fi SSID, security mode, IP, and live link status (never exposes raw Wi-Fi passphrases).",
		InputSchema: ToolInputSchema{
			Type:     "object",
			Required: []string{"id"},
			Properties: map[string]any{
				"id":             map[string]any{"type": "string", "description": "Device ID"},
				"timeoutSeconds": map[string]any{"type": "integer"},
			},
		},
	}, func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
		var req struct {
			ID             string `json:"id"`
			TimeoutSeconds int    `json:"timeoutSeconds,omitempty"`
		}
		if err := json.Unmarshal(args, &req); err != nil {
			return NewErrorResult("invalid arguments: " + err.Error()), err
		}
		cam, dev, callCtx, cancel, errRes, err := openCameraForMCP(ctx, cfg, inv, req.ID, req.TimeoutSeconds, 0)
		if err != nil {
			return errRes, err
		}
		defer cancel()
		defer cam.Close()

		ns, ok := cam.(camera.NetworkSettings)
		if !ok {
			err := fmt.Errorf("camera %s (%s) does not support Wi-Fi config", dev.ID, dev.Vendor)
			return NewErrorResult(err.Error()), err
		}
		wifiCfg, err := ns.GetWiFiConfig(callCtx)
		if err != nil {
			return NewErrorResult("get wifi failed: " + err.Error()), err
		}
		return NewJSONResult(map[string]any{"status": "success", "id": dev.ID, "wifi": wifiCfg})
	})

	// 10. kspcam_set_wifi
	r.Register(Tool{
		Name:        "kspcam_set_wifi",
		Description: "Connect a camera to a Wi-Fi SSID (write-only passphrase) or disable the Wi-Fi radio cleanly with disable=true (CloseWiFi).",
		InputSchema: ToolInputSchema{
			Type:     "object",
			Required: []string{"id"},
			Properties: map[string]any{
				"id":             map[string]any{"type": "string", "description": "Device ID"},
				"interface":      map[string]any{"type": "string", "description": "Wi-Fi interface name (default 'wlan0')"},
				"ssid":           map[string]any{"type": "string", "description": "Target Wi-Fi SSID (required unless disable=true)"},
				"password":       map[string]any{"type": "string", "description": "Write-only Wi-Fi passphrase (omit/empty to keep existing)"},
				"encryption":     map[string]any{"type": "string", "description": "Optional encryption mode (e.g. 'WPA2-PSK', 'WPA-PSK', 'Open')"},
				"disable":        map[string]any{"type": "boolean", "description": "Set true to disable Wi-Fi radio (CloseWiFi; wired LAN cameras only!)"},
				"timeoutSeconds": map[string]any{"type": "integer"},
			},
		},
	}, func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
		var req struct {
			ID             string `json:"id"`
			Interface      string `json:"interface,omitempty"`
			SSID           string `json:"ssid,omitempty"`
			Password       string `json:"password,omitempty"`
			Encryption     string `json:"encryption,omitempty"`
			Disable        bool   `json:"disable,omitempty"`
			TimeoutSeconds int    `json:"timeoutSeconds,omitempty"`
		}
		if err := json.Unmarshal(args, &req); err != nil {
			return NewErrorResult("invalid arguments: " + err.Error()), err
		}
		if !req.Disable && strings.TrimSpace(req.SSID) == "" {
			err := fmt.Errorf("ssid is required unless disable=true")
			return NewErrorResult(err.Error()), err
		}
		cam, dev, callCtx, cancel, errRes, err := openCameraForMCP(ctx, cfg, inv, req.ID, req.TimeoutSeconds, 0)
		if err != nil {
			return errRes, err
		}
		defer cancel()
		defer cam.Close()

		if req.Disable {
			wd, ok := cam.(camera.WiFiDisabler)
			if !ok {
				err := fmt.Errorf("camera %s (%s) does not support disabling Wi-Fi", dev.ID, dev.Vendor)
				return NewErrorResult(err.Error()), err
			}
			if err := wd.DisableWiFi(callCtx); err != nil {
				return NewErrorResult("disable wifi failed: " + err.Error()), err
			}
			return NewJSONResult(map[string]any{"status": "success", "id": dev.ID, "disabled": true})
		}

		ns, ok := cam.(camera.NetworkSettings)
		if !ok {
			err := fmt.Errorf("camera %s (%s) does not support Wi-Fi configuration", dev.ID, dev.Vendor)
			return NewErrorResult(err.Error()), err
		}
		iface := strings.TrimSpace(req.Interface)
		if iface == "" {
			iface = "wlan0"
		}
		if err := ns.SetWiFiConfig(callCtx, iface, req.SSID, req.Password, req.Encryption); err != nil {
			return NewErrorResult("set wifi failed: " + err.Error()), err
		}
		return NewJSONResult(map[string]any{"status": "success", "id": dev.ID, "interface": iface, "ssid": req.SSID})
	})

	// 11. kspcam_get_channel_info
	r.Register(Tool{
		Name:        "kspcam_get_channel_info",
		Description: "Read a camera channel's on-device hardware name, free-text OSD lines, enable states, and OSD support flag.",
		InputSchema: ToolInputSchema{
			Type:     "object",
			Required: []string{"id"},
			Properties: map[string]any{
				"id":             map[string]any{"type": "string", "description": "Device ID"},
				"channel":        map[string]any{"type": "integer", "description": "0-based channel index (default 0)"},
				"timeoutSeconds": map[string]any{"type": "integer"},
			},
		},
	}, func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
		var req struct {
			ID             string `json:"id"`
			Channel        int    `json:"channel,omitempty"`
			TimeoutSeconds int    `json:"timeoutSeconds,omitempty"`
		}
		if err := json.Unmarshal(args, &req); err != nil {
			return NewErrorResult("invalid arguments: " + err.Error()), err
		}
		if req.Channel < 0 {
			err := fmt.Errorf("channel cannot be negative")
			return NewErrorResult(err.Error()), err
		}
		cam, dev, callCtx, cancel, errRes, err := openCameraForMCP(ctx, cfg, inv, req.ID, req.TimeoutSeconds, 0)
		if err != nil {
			return errRes, err
		}
		defer cancel()
		defer cam.Close()

		name, lines, enabled, supported, err := cam.ChannelInfo(callCtx, req.Channel)
		if err != nil {
			return NewErrorResult("get channel info failed: " + err.Error()), err
		}
		return NewJSONResult(map[string]any{
			"status":       "success",
			"id":           dev.ID,
			"channel":      req.Channel,
			"name":         name,
			"osdLines":     lines,
			"osdEnabled":   enabled,
			"osdSupported": supported,
		})
	})

	// --- Phase A/B/C/D iVMS-4200 Configuration Tools (19) ---

	// 12. kspcam_get_record_schedule
	r.Register(Tool{
		Name:        "kspcam_get_record_schedule",
		Description: "Read 7-day SD recording schedule, mode (continuous/event/off/custom), overwrite/recycle flag, disk quota ratio, and live WorkState.",
		InputSchema: ToolInputSchema{
			Type:     "object",
			Required: []string{"id"},
			Properties: map[string]any{
				"id":             map[string]any{"type": "string", "description": "Device ID"},
				"channel":        map[string]any{"type": "integer", "description": "0-based channel index (default 0)"},
				"timeoutSeconds": map[string]any{"type": "integer"},
			},
		},
	}, func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
		var req struct {
			ID             string `json:"id"`
			Channel        int    `json:"channel,omitempty"`
			TimeoutSeconds int    `json:"timeoutSeconds,omitempty"`
		}
		if err := json.Unmarshal(args, &req); err != nil {
			return NewErrorResult("invalid arguments: " + err.Error()), err
		}
		if req.Channel < 0 {
			err := fmt.Errorf("channel cannot be negative")
			return NewErrorResult(err.Error()), err
		}
		cam, dev, callCtx, cancel, errRes, err := openCameraForMCP(ctx, cfg, inv, req.ID, req.TimeoutSeconds, 0)
		if err != nil {
			return errRes, err
		}
		defer cancel()
		defer cam.Close()

		rm, ok := cam.(camera.RecordScheduleManager)
		if !ok {
			err := fmt.Errorf("camera %s (%s) does not support recording schedule", dev.ID, dev.Vendor)
			return NewErrorResult(err.Error()), err
		}
		info, err := rm.GetRecordSchedule(callCtx, req.Channel)
		if err != nil {
			return NewErrorResult("get record schedule failed: " + err.Error()), err
		}
		return NewJSONResult(info)
	})

	// 13. kspcam_set_record_schedule
	r.Register(Tool{
		Name:        "kspcam_set_record_schedule",
		Description: "Configure SD recording mode (continuous 24/7, event, or off), audio recording, pre-record, post-record delay, recycle/overwrite, disk quota ratio, or custom 7-day segments.",
		InputSchema: ToolInputSchema{
			Type:     "object",
			Required: []string{"id"},
			Properties: map[string]any{
				"id":             map[string]any{"type": "string", "description": "Device ID"},
				"channel":        map[string]any{"type": "integer", "description": "0-based channel index (default 0)"},
				"mode":           map[string]any{"type": "string", "enum": []string{"continuous", "event", "off"}},
				"enabled":        map[string]any{"type": "boolean"},
				"audioRec":       map[string]any{"type": "boolean"},
				"redundancyRec":  map[string]any{"type": "boolean"},
				"preRecord":      map[string]any{"type": "integer", "description": "0..7 (0=0s,1=5s,2=10s,3=15s,4=20s,5=25s,6=30s,7=Max)"},
				"recordDelay":    map[string]any{"type": "integer", "description": "0..6 (0=5s,1=10s,2=30s,3=1m,4=2m,5=5m,6=10m)"},
				"streamType":     map[string]any{"type": "integer", "description": "0=Main, 1=Sub, 2=Main&Sub, 3=Stream3"},
				"recycleRecord":  map[string]any{"type": "boolean", "description": "Overwrite oldest footage when SD card is full"},
				"picRatio":       map[string]any{"type": "integer", "description": "Picture storage quota percent (0..100)"},
				"recRatio":       map[string]any{"type": "integer", "description": "Video storage quota percent (0..100)"},
				"days":           map[string]any{"type": "array", "items": map[string]any{"type": "object"}},
				"timeoutSeconds": map[string]any{"type": "integer"},
			},
		},
	}, func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
		var req struct {
			ID             string `json:"id"`
			Channel        int    `json:"channel,omitempty"`
			TimeoutSeconds int    `json:"timeoutSeconds,omitempty"`
			camera.RecordScheduleUpdate
		}
		if err := json.Unmarshal(args, &req); err != nil {
			return NewErrorResult("invalid arguments: " + err.Error()), err
		}
		if req.Channel < 0 {
			err := fmt.Errorf("channel cannot be negative")
			return NewErrorResult(err.Error()), err
		}
		cam, dev, callCtx, cancel, errRes, err := openCameraForMCP(ctx, cfg, inv, req.ID, req.TimeoutSeconds, 0)
		if err != nil {
			return errRes, err
		}
		defer cancel()
		defer cam.Close()

		rm, ok := cam.(camera.RecordScheduleManager)
		if !ok {
			err := fmt.Errorf("camera %s (%s) does not support recording schedule", dev.ID, dev.Vendor)
			return NewErrorResult(err.Error()), err
		}
		info, err := rm.SetRecordSchedule(callCtx, req.Channel, req.RecordScheduleUpdate)
		if err != nil {
			return NewErrorResult("set record schedule failed: " + err.Error()), err
		}
		return NewJSONResult(map[string]any{"status": "success", "id": dev.ID, "schedule": info})
	})

	// 14. kspcam_get_audio
	r.Register(Tool{
		Name:        "kspcam_get_audio",
		Description: "Read main/sub stream audio enable & codec, mic input/volume/noise filter, speaker volume, two-way voice talk codec, and EZVIZ alarm sound mode.",
		InputSchema: ToolInputSchema{
			Type:     "object",
			Required: []string{"id"},
			Properties: map[string]any{
				"id":             map[string]any{"type": "string", "description": "Device ID"},
				"channel":        map[string]any{"type": "integer", "description": "0-based channel index (default 0)"},
				"timeoutSeconds": map[string]any{"type": "integer"},
			},
		},
	}, func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
		var req struct {
			ID             string `json:"id"`
			Channel        int    `json:"channel,omitempty"`
			TimeoutSeconds int    `json:"timeoutSeconds,omitempty"`
		}
		if err := json.Unmarshal(args, &req); err != nil {
			return NewErrorResult("invalid arguments: " + err.Error()), err
		}
		if req.Channel < 0 {
			err := fmt.Errorf("channel cannot be negative")
			return NewErrorResult(err.Error()), err
		}
		cam, dev, callCtx, cancel, errRes, err := openCameraForMCP(ctx, cfg, inv, req.ID, req.TimeoutSeconds, 0)
		if err != nil {
			return errRes, err
		}
		defer cancel()
		defer cam.Close()

		am, ok := cam.(camera.HikAudioManager)
		if !ok {
			err := fmt.Errorf("camera %s (%s) does not support Hikvision/EZVIZ audio config", dev.ID, dev.Vendor)
			return NewErrorResult(err.Error()), err
		}
		audioCfg, err := am.GetHikAudio(callCtx, req.Channel)
		if err != nil {
			return NewErrorResult("get audio failed: " + err.Error()), err
		}
		return NewJSONResult(audioCfg)
	})

	// 15. kspcam_set_audio
	r.Register(Tool{
		Name:        "kspcam_set_audio",
		Description: "Configure stream audio, mic input/volume/noise filter, speaker volume, talk codec, or EZVIZ alarm sound mode (0=Beep, 1=Siren, 2=Mute).",
		InputSchema: ToolInputSchema{
			Type:     "object",
			Required: []string{"id"},
			Properties: map[string]any{
				"id":               map[string]any{"type": "string", "description": "Device ID"},
				"channel":          map[string]any{"type": "integer", "description": "0-based channel index (default 0)"},
				"mainAudioEnabled": map[string]any{"type": "boolean"},
				"mainAudioCodec":   map[string]any{"type": "string", "enum": []string{"AAC", "G.711U", "G.711A"}},
				"subAudioEnabled":  map[string]any{"type": "boolean"},
				"subAudioCodec":    map[string]any{"type": "string", "enum": []string{"AAC", "G.711U", "G.711A"}},
				"micInputType":     map[string]any{"type": "integer", "description": "0=MicIn, 1=LineIn"},
				"micVolume":        map[string]any{"type": "integer", "description": "0..100"},
				"noiseFilter":      map[string]any{"type": "boolean"},
				"speakerVolume":    map[string]any{"type": "integer", "description": "0..100"},
				"talkCodec":        map[string]any{"type": "string", "enum": []string{"AAC", "G.711U", "G.711A"}},
				"alarmSoundMode":   map[string]any{"type": "integer", "description": "0=Beep, 1=Siren, 2=Mute"},
				"timeoutSeconds":   map[string]any{"type": "integer"},
			},
		},
	}, func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
		var req struct {
			ID             string `json:"id"`
			Channel        int    `json:"channel,omitempty"`
			TimeoutSeconds int    `json:"timeoutSeconds,omitempty"`
			camera.HikAudioUpdate
		}
		if err := json.Unmarshal(args, &req); err != nil {
			return NewErrorResult("invalid arguments: " + err.Error()), err
		}
		if req.Channel < 0 {
			err := fmt.Errorf("channel cannot be negative")
			return NewErrorResult(err.Error()), err
		}
		cam, dev, callCtx, cancel, errRes, err := openCameraForMCP(ctx, cfg, inv, req.ID, req.TimeoutSeconds, 0)
		if err != nil {
			return errRes, err
		}
		defer cancel()
		defer cam.Close()

		am, ok := cam.(camera.HikAudioManager)
		if !ok {
			err := fmt.Errorf("camera %s (%s) does not support Hikvision/EZVIZ audio config", dev.ID, dev.Vendor)
			return NewErrorResult(err.Error()), err
		}
		audioCfg, err := am.SetHikAudio(callCtx, req.Channel, req.HikAudioUpdate)
		if err != nil {
			return NewErrorResult("set audio failed: " + err.Error()), err
		}
		return NewJSONResult(map[string]any{"status": "success", "id": dev.ID, "audio": audioCfg})
	})

	// 16. kspcam_get_osd_config
	r.Register(Tool{
		Name:        "kspcam_get_osd_config",
		Description: "Read full channel name, Date/Time OSD layout/format/coordinates, and EZVIZ watermark logo overlay state.",
		InputSchema: ToolInputSchema{
			Type:     "object",
			Required: []string{"id"},
			Properties: map[string]any{
				"id":             map[string]any{"type": "string", "description": "Device ID"},
				"channel":        map[string]any{"type": "integer", "description": "0-based channel index (default 0)"},
				"timeoutSeconds": map[string]any{"type": "integer"},
			},
		},
	}, func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
		var req struct {
			ID             string `json:"id"`
			Channel        int    `json:"channel,omitempty"`
			TimeoutSeconds int    `json:"timeoutSeconds,omitempty"`
		}
		if err := json.Unmarshal(args, &req); err != nil {
			return NewErrorResult("invalid arguments: " + err.Error()), err
		}
		if req.Channel < 0 {
			err := fmt.Errorf("channel cannot be negative")
			return NewErrorResult(err.Error()), err
		}
		cam, dev, callCtx, cancel, errRes, err := openCameraForMCP(ctx, cfg, inv, req.ID, req.TimeoutSeconds, 0)
		if err != nil {
			return errRes, err
		}
		defer cancel()
		defer cam.Close()

		om, ok := cam.(camera.OSDConfigManager)
		if !ok {
			err := fmt.Errorf("camera %s (%s) does not support full OSD config", dev.ID, dev.Vendor)
			return NewErrorResult(err.Error()), err
		}
		info, err := om.GetOSDConfig(callCtx, req.Channel)
		if err != nil {
			return NewErrorResult("get osd config failed: " + err.Error()), err
		}
		return NewJSONResult(info)
	})

	// 17. kspcam_set_osd_config
	r.Register(Tool{
		Name:        "kspcam_set_osd_config",
		Description: "Update channel name, Date/Time OSD format/position/12h/weekday/attrib, or toggle EZVIZ watermark logo overlay.",
		InputSchema: ToolInputSchema{
			Type:     "object",
			Required: []string{"id"},
			Properties: map[string]any{
				"id":                 map[string]any{"type": "string", "description": "Device ID"},
				"channel":            map[string]any{"type": "integer", "description": "0-based channel index (default 0)"},
				"channelName":        map[string]any{"type": "string"},
				"showName":           map[string]any{"type": "boolean"},
				"nameX":              map[string]any{"type": "integer"},
				"nameY":              map[string]any{"type": "integer"},
				"showDateTime":       map[string]any{"type": "boolean"},
				"osdX":               map[string]any{"type": "integer"},
				"osdY":               map[string]any{"type": "integer"},
				"osdType":            map[string]any{"type": "integer", "description": "0..7 (0=YYYY-MM-DD, 1=MM-DD-YYYY, 4=DD-MM-YYYY)"},
				"showWeek":           map[string]any{"type": "boolean"},
				"hour12":             map[string]any{"type": "boolean"},
				"osdAttrib":          map[string]any{"type": "integer", "description": "1..4"},
				"logoOverlayEnabled": map[string]any{"type": "boolean", "description": "Toggle EZVIZ watermark logo overlay"},
				"timeoutSeconds":     map[string]any{"type": "integer"},
			},
		},
	}, func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
		var req struct {
			ID             string `json:"id"`
			Channel        int    `json:"channel,omitempty"`
			TimeoutSeconds int    `json:"timeoutSeconds,omitempty"`
			camera.OSDConfigUpdate
		}
		if err := json.Unmarshal(args, &req); err != nil {
			return NewErrorResult("invalid arguments: " + err.Error()), err
		}
		if req.Channel < 0 {
			err := fmt.Errorf("channel cannot be negative")
			return NewErrorResult(err.Error()), err
		}
		cam, dev, callCtx, cancel, errRes, err := openCameraForMCP(ctx, cfg, inv, req.ID, req.TimeoutSeconds, 0)
		if err != nil {
			return errRes, err
		}
		defer cancel()
		defer cam.Close()

		om, ok := cam.(camera.OSDConfigManager)
		if !ok {
			err := fmt.Errorf("camera %s (%s) does not support full OSD config", dev.ID, dev.Vendor)
			return NewErrorResult(err.Error()), err
		}
		info, err := om.SetOSDConfig(callCtx, req.Channel, req.OSDConfigUpdate)
		if err != nil {
			return NewErrorResult("set osd config failed: " + err.Error()), err
		}
		return NewJSONResult(map[string]any{"status": "success", "id": dev.ID, "osd": info})
	})

	// 18. kspcam_get_privacy_mask
	r.Register(Tool{
		Name:        "kspcam_get_privacy_mask",
		Description: "Read privacy mask enable flag and up to 4 rectangular mask zones in 704x576 coordinate space.",
		InputSchema: ToolInputSchema{
			Type:     "object",
			Required: []string{"id"},
			Properties: map[string]any{
				"id":             map[string]any{"type": "string", "description": "Device ID"},
				"channel":        map[string]any{"type": "integer", "description": "0-based channel index (default 0)"},
				"timeoutSeconds": map[string]any{"type": "integer"},
			},
		},
	}, func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
		var req struct {
			ID             string `json:"id"`
			Channel        int    `json:"channel,omitempty"`
			TimeoutSeconds int    `json:"timeoutSeconds,omitempty"`
		}
		if err := json.Unmarshal(args, &req); err != nil {
			return NewErrorResult("invalid arguments: " + err.Error()), err
		}
		if req.Channel < 0 {
			err := fmt.Errorf("channel cannot be negative")
			return NewErrorResult(err.Error()), err
		}
		cam, dev, callCtx, cancel, errRes, err := openCameraForMCP(ctx, cfg, inv, req.ID, req.TimeoutSeconds, 0)
		if err != nil {
			return errRes, err
		}
		defer cancel()
		defer cam.Close()

		pm, ok := cam.(camera.PrivacyMaskManager)
		if !ok {
			err := fmt.Errorf("camera %s (%s) does not support privacy masks", dev.ID, dev.Vendor)
			return NewErrorResult(err.Error()), err
		}
		info, err := pm.GetPrivacyMask(callCtx, req.Channel)
		if err != nil {
			return NewErrorResult("get privacy mask failed: " + err.Error()), err
		}
		return NewJSONResult(info)
	})

	// 19. kspcam_set_privacy_mask
	r.Register(Tool{
		Name:        "kspcam_set_privacy_mask",
		Description: "Enable/disable privacy mask and write up to 4 rectangular zones ({x,y,w,h} in 704x576 canvas).",
		InputSchema: ToolInputSchema{
			Type:     "object",
			Required: []string{"id"},
			Properties: map[string]any{
				"id":      map[string]any{"type": "string", "description": "Device ID"},
				"channel": map[string]any{"type": "integer", "description": "0-based channel index (default 0)"},
				"enabled": map[string]any{"type": "boolean"},
				"zones": map[string]any{
					"type": "array",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"x": map[string]any{"type": "integer"},
							"y": map[string]any{"type": "integer"},
							"w": map[string]any{"type": "integer"},
							"h": map[string]any{"type": "integer"},
						},
					},
				},
				"timeoutSeconds": map[string]any{"type": "integer"},
			},
		},
	}, func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
		var req struct {
			ID             string `json:"id"`
			Channel        int    `json:"channel,omitempty"`
			TimeoutSeconds int    `json:"timeoutSeconds,omitempty"`
			camera.PrivacyMaskUpdate
		}
		if err := json.Unmarshal(args, &req); err != nil {
			return NewErrorResult("invalid arguments: " + err.Error()), err
		}
		if req.Channel < 0 {
			err := fmt.Errorf("channel cannot be negative")
			return NewErrorResult(err.Error()), err
		}
		cam, dev, callCtx, cancel, errRes, err := openCameraForMCP(ctx, cfg, inv, req.ID, req.TimeoutSeconds, 0)
		if err != nil {
			return errRes, err
		}
		defer cancel()
		defer cam.Close()

		pm, ok := cam.(camera.PrivacyMaskManager)
		if !ok {
			err := fmt.Errorf("camera %s (%s) does not support privacy masks", dev.ID, dev.Vendor)
			return NewErrorResult(err.Error()), err
		}
		info, err := pm.SetPrivacyMask(callCtx, req.Channel, req.PrivacyMaskUpdate)
		if err != nil {
			return NewErrorResult("set privacy mask failed: " + err.Error()), err
		}
		return NewJSONResult(map[string]any{"status": "success", "id": dev.ID, "privacyMask": info})
	})

	// 20. kspcam_get_motion
	r.Register(Tool{
		Name:        "kspcam_get_motion",
		Description: "Read 22x18 motion detection grid, sensitivity (0..5), guard schedule, and alarm/recording linkages.",
		InputSchema: ToolInputSchema{
			Type:     "object",
			Required: []string{"id"},
			Properties: map[string]any{
				"id":             map[string]any{"type": "string", "description": "Device ID"},
				"channel":        map[string]any{"type": "integer", "description": "0-based channel index (default 0)"},
				"timeoutSeconds": map[string]any{"type": "integer"},
			},
		},
	}, func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
		var req struct {
			ID             string `json:"id"`
			Channel        int    `json:"channel,omitempty"`
			TimeoutSeconds int    `json:"timeoutSeconds,omitempty"`
		}
		if err := json.Unmarshal(args, &req); err != nil {
			return NewErrorResult("invalid arguments: " + err.Error()), err
		}
		if req.Channel < 0 {
			err := fmt.Errorf("channel cannot be negative")
			return NewErrorResult(err.Error()), err
		}
		cam, dev, callCtx, cancel, errRes, err := openCameraForMCP(ctx, cfg, inv, req.ID, req.TimeoutSeconds, 0)
		if err != nil {
			return errRes, err
		}
		defer cancel()
		defer cam.Close()

		mm, ok := cam.(camera.MotionManager)
		if !ok {
			err := fmt.Errorf("camera %s (%s) does not support motion detection config", dev.ID, dev.Vendor)
			return NewErrorResult(err.Error()), err
		}
		info, err := mm.GetMotionConfig(callCtx, req.Channel)
		if err != nil {
			return NewErrorResult("get motion config failed: " + err.Error()), err
		}
		return NewJSONResult(info)
	})

	// 21. kspcam_set_motion
	r.Register(Tool{
		Name:        "kspcam_set_motion",
		Description: "Configure motion detection enable, sensitivity (0..5), fullScreen or 18x22 grid, 24/7 schedule, and alarm/recording linkages.",
		InputSchema: ToolInputSchema{
			Type:     "object",
			Required: []string{"id"},
			Properties: map[string]any{
				"id":             map[string]any{"type": "string", "description": "Device ID"},
				"channel":        map[string]any{"type": "integer", "description": "0-based channel index (default 0)"},
				"enabled":        map[string]any{"type": "boolean"},
				"sensitivity":    map[string]any{"type": "integer", "description": "0 (lowest) .. 5 (highest)"},
				"fullScreen":     map[string]any{"type": "boolean"},
				"grid":           map[string]any{"type": "array", "description": "18 rows x 22 cols boolean matrix"},
				"recordTrigger":  map[string]any{"type": "boolean"},
				"notifyCenter":   map[string]any{"type": "boolean"},
				"audibleWarning": map[string]any{"type": "boolean"},
				"monitorWarning": map[string]any{"type": "boolean"},
				"emailWarning":   map[string]any{"type": "boolean"},
				"schedule24x7":   map[string]any{"type": "boolean"},
				"timeoutSeconds": map[string]any{"type": "integer"},
			},
		},
	}, func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
		var req struct {
			ID             string `json:"id"`
			Channel        int    `json:"channel,omitempty"`
			TimeoutSeconds int    `json:"timeoutSeconds,omitempty"`
			camera.MotionConfigUpdate
		}
		if err := json.Unmarshal(args, &req); err != nil {
			return NewErrorResult("invalid arguments: " + err.Error()), err
		}
		if req.Channel < 0 {
			err := fmt.Errorf("channel cannot be negative")
			return NewErrorResult(err.Error()), err
		}
		cam, dev, callCtx, cancel, errRes, err := openCameraForMCP(ctx, cfg, inv, req.ID, req.TimeoutSeconds, 0)
		if err != nil {
			return errRes, err
		}
		defer cancel()
		defer cam.Close()

		mm, ok := cam.(camera.MotionManager)
		if !ok {
			err := fmt.Errorf("camera %s (%s) does not support motion detection config", dev.ID, dev.Vendor)
			return NewErrorResult(err.Error()), err
		}
		info, err := mm.SetMotionConfig(callCtx, req.Channel, req.MotionConfigUpdate)
		if err != nil {
			return NewErrorResult("set motion config failed: " + err.Error()), err
		}
		return NewJSONResult(map[string]any{"status": "success", "id": dev.ID, "motion": info})
	})

	// 22. kspcam_get_exceptions
	r.Register(Tool{
		Name:        "kspcam_get_exceptions",
		Description: "Read system exception alarm linkages (diskFull, diskError, nicBroken, ipConflict, illAccess).",
		InputSchema: ToolInputSchema{
			Type:     "object",
			Required: []string{"id"},
			Properties: map[string]any{
				"id":             map[string]any{"type": "string", "description": "Device ID"},
				"timeoutSeconds": map[string]any{"type": "integer"},
			},
		},
	}, func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
		var req struct {
			ID             string `json:"id"`
			TimeoutSeconds int    `json:"timeoutSeconds,omitempty"`
		}
		if err := json.Unmarshal(args, &req); err != nil {
			return NewErrorResult("invalid arguments: " + err.Error()), err
		}
		cam, dev, callCtx, cancel, errRes, err := openCameraForMCP(ctx, cfg, inv, req.ID, req.TimeoutSeconds, 0)
		if err != nil {
			return errRes, err
		}
		defer cancel()
		defer cam.Close()

		em, ok := cam.(camera.ExceptionManager)
		if !ok {
			err := fmt.Errorf("camera %s (%s) does not support exception linkages", dev.ID, dev.Vendor)
			return NewErrorResult(err.Error()), err
		}
		info, err := em.GetExceptions(callCtx)
		if err != nil {
			return NewErrorResult("get exceptions failed: " + err.Error()), err
		}
		return NewJSONResult(info)
	})

	// 23. kspcam_set_exceptions
	r.Register(Tool{
		Name:        "kspcam_set_exceptions",
		Description: "Update system exception alarm linkage flags (diskFull, diskError, nicBroken, ipConflict, illAccess).",
		InputSchema: ToolInputSchema{
			Type:     "object",
			Required: []string{"id", "items"},
			Properties: map[string]any{
				"id": map[string]any{"type": "string", "description": "Device ID"},
				"items": map[string]any{
					"type": "array",
					"items": map[string]any{
						"type":     "object",
						"required": []string{"key"},
						"properties": map[string]any{
							"key":            map[string]any{"type": "string", "enum": []string{"diskFull", "diskError", "nicBroken", "ipConflict", "illAccess"}},
							"monitorWarning": map[string]any{"type": "boolean"},
							"audibleWarning": map[string]any{"type": "boolean"},
							"notifyCenter":   map[string]any{"type": "boolean"},
							"alarmOut":       map[string]any{"type": "boolean"},
							"email":          map[string]any{"type": "boolean"},
						},
					},
				},
				"timeoutSeconds": map[string]any{"type": "integer"},
			},
		},
	}, func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
		var req struct {
			ID             string `json:"id"`
			TimeoutSeconds int    `json:"timeoutSeconds,omitempty"`
			camera.ExceptionsUpdate
		}
		if err := json.Unmarshal(args, &req); err != nil {
			return NewErrorResult("invalid arguments: " + err.Error()), err
		}
		cam, dev, callCtx, cancel, errRes, err := openCameraForMCP(ctx, cfg, inv, req.ID, req.TimeoutSeconds, 0)
		if err != nil {
			return errRes, err
		}
		defer cancel()
		defer cam.Close()

		em, ok := cam.(camera.ExceptionManager)
		if !ok {
			err := fmt.Errorf("camera %s (%s) does not support exception linkages", dev.ID, dev.Vendor)
			return NewErrorResult(err.Error()), err
		}
		info, err := em.SetExceptions(callCtx, req.ExceptionsUpdate)
		if err != nil {
			return NewErrorResult("set exceptions failed: " + err.Error()), err
		}
		return NewJSONResult(map[string]any{"status": "success", "id": dev.ID, "exceptions": info})
	})

	// 24. kspcam_get_ezviz_cloud
	r.Register(Tool{
		Name:        "kspcam_get_ezviz_cloud",
		Description: "Read EZVIZ / Hik-Connect cloud access status, online state, domain, and hasVerifCode (never returns raw verification code).",
		InputSchema: ToolInputSchema{
			Type:     "object",
			Required: []string{"id"},
			Properties: map[string]any{
				"id":             map[string]any{"type": "string", "description": "Device ID"},
				"timeoutSeconds": map[string]any{"type": "integer"},
			},
		},
	}, func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
		var req struct {
			ID             string `json:"id"`
			TimeoutSeconds int    `json:"timeoutSeconds,omitempty"`
		}
		if err := json.Unmarshal(args, &req); err != nil {
			return NewErrorResult("invalid arguments: " + err.Error()), err
		}
		cam, dev, callCtx, cancel, errRes, err := openCameraForMCP(ctx, cfg, inv, req.ID, req.TimeoutSeconds, 0)
		if err != nil {
			return errRes, err
		}
		defer cancel()
		defer cam.Close()

		cm, ok := cam.(camera.EzvizCloudManager)
		if !ok {
			err := fmt.Errorf("camera %s (%s) does not support EZVIZ cloud config", dev.ID, dev.Vendor)
			return NewErrorResult(err.Error()), err
		}
		info, err := cm.GetEzvizCloud(callCtx)
		if err != nil {
			return NewErrorResult("get ezviz cloud failed: " + err.Error()), err
		}
		return NewJSONResult(info)
	})

	// 25. kspcam_set_ezviz_cloud
	r.Register(Tool{
		Name:        "kspcam_set_ezviz_cloud",
		Description: "Enable/disable EZVIZ / Hik-Connect cloud access (e.g. for air-gapped LAN), update domain/netMode/timing, or write-only verifCode.",
		InputSchema: ToolInputSchema{
			Type:     "object",
			Required: []string{"id"},
			Properties: map[string]any{
				"id":             map[string]any{"type": "string", "description": "Device ID"},
				"enabled":        map[string]any{"type": "boolean"},
				"domain":         map[string]any{"type": "string"},
				"netMode":        map[string]any{"type": "integer", "description": "0=Reserved, 1=Auto, 2=WiredPrio, 3=Wired, 4=Wireless"},
				"enableTiming":   map[string]any{"type": "boolean"},
				"verifCode":      map[string]any{"type": "string", "description": "Write-only verification code (<= 32 bytes; never returned on GET)"},
				"timeoutSeconds": map[string]any{"type": "integer"},
			},
		},
	}, func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
		var req struct {
			ID             string `json:"id"`
			TimeoutSeconds int    `json:"timeoutSeconds,omitempty"`
			camera.EzvizCloudUpdate
		}
		if err := json.Unmarshal(args, &req); err != nil {
			return NewErrorResult("invalid arguments: " + err.Error()), err
		}
		cam, dev, callCtx, cancel, errRes, err := openCameraForMCP(ctx, cfg, inv, req.ID, req.TimeoutSeconds, 0)
		if err != nil {
			return errRes, err
		}
		defer cancel()
		defer cam.Close()

		cm, ok := cam.(camera.EzvizCloudManager)
		if !ok {
			err := fmt.Errorf("camera %s (%s) does not support EZVIZ cloud config", dev.ID, dev.Vendor)
			return NewErrorResult(err.Error()), err
		}
		info, err := cm.SetEzvizCloud(callCtx, req.EzvizCloudUpdate)
		if err != nil {
			return NewErrorResult("set ezviz cloud failed: " + err.Error()), err
		}
		return NewJSONResult(map[string]any{"status": "success", "id": dev.ID, "cloud": info})
	})

	// 26. kspcam_get_network_advanced
	r.Register(Tool{
		Name:        "kspcam_get_network_advanced",
		Description: "Read RTSP/HTTP/SDK service ports, NIC MTU, and UPnP/NAT port mapping toggles.",
		InputSchema: ToolInputSchema{
			Type:     "object",
			Required: []string{"id"},
			Properties: map[string]any{
				"id":             map[string]any{"type": "string", "description": "Device ID"},
				"timeoutSeconds": map[string]any{"type": "integer"},
			},
		},
	}, func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
		var req struct {
			ID             string `json:"id"`
			TimeoutSeconds int    `json:"timeoutSeconds,omitempty"`
		}
		if err := json.Unmarshal(args, &req); err != nil {
			return NewErrorResult("invalid arguments: " + err.Error()), err
		}
		cam, dev, callCtx, cancel, errRes, err := openCameraForMCP(ctx, cfg, inv, req.ID, req.TimeoutSeconds, 0)
		if err != nil {
			return errRes, err
		}
		defer cancel()
		defer cam.Close()

		nm, ok := cam.(camera.NetworkAdvancedManager)
		if !ok {
			err := fmt.Errorf("camera %s (%s) does not support advanced network config", dev.ID, dev.Vendor)
			return NewErrorResult(err.Error()), err
		}
		info, err := nm.GetNetworkAdvanced(callCtx)
		if err != nil {
			return NewErrorResult("get network advanced failed: " + err.Error()), err
		}
		return NewJSONResult(info)
	})

	// 27. kspcam_set_network_advanced
	r.Register(Tool{
		Name:        "kspcam_set_network_advanced",
		Description: "Update RTSP/HTTP/SDK service ports, MTU (500..9676), UPnP, or NAT (returns rebootRecommended=true when any port changed).",
		InputSchema: ToolInputSchema{
			Type:     "object",
			Required: []string{"id"},
			Properties: map[string]any{
				"id":             map[string]any{"type": "string", "description": "Device ID"},
				"rtspPort":       map[string]any{"type": "integer", "description": "1..65535"},
				"httpPort":       map[string]any{"type": "integer", "description": "1..65535"},
				"sdkPort":        map[string]any{"type": "integer", "description": "1..65535"},
				"mtu":            map[string]any{"type": "integer", "description": "500..9676"},
				"upnpEnabled":    map[string]any{"type": "boolean"},
				"natEnabled":     map[string]any{"type": "boolean"},
				"timeoutSeconds": map[string]any{"type": "integer"},
			},
		},
	}, func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
		var req struct {
			ID             string `json:"id"`
			TimeoutSeconds int    `json:"timeoutSeconds,omitempty"`
			camera.NetworkAdvancedUpdate
		}
		if err := json.Unmarshal(args, &req); err != nil {
			return NewErrorResult("invalid arguments: " + err.Error()), err
		}
		cam, dev, callCtx, cancel, errRes, err := openCameraForMCP(ctx, cfg, inv, req.ID, req.TimeoutSeconds, 0)
		if err != nil {
			return errRes, err
		}
		defer cancel()
		defer cam.Close()

		nm, ok := cam.(camera.NetworkAdvancedManager)
		if !ok {
			err := fmt.Errorf("camera %s (%s) does not support advanced network config", dev.ID, dev.Vendor)
			return NewErrorResult(err.Error()), err
		}
		info, rebootRecommended, err := nm.SetNetworkAdvanced(callCtx, req.NetworkAdvancedUpdate)
		if err != nil {
			return NewErrorResult("set network advanced failed: " + err.Error()), err
		}
		return NewJSONResult(map[string]any{
			"status":            "success",
			"id":                dev.ID,
			"networkAdvanced":   info,
			"rebootRecommended": rebootRecommended,
		})
	})

	// 28. kspcam_get_security
	r.Register(Tool{
		Name:        "kspcam_get_security",
		Description: "Read deviceName, recycleRecord, Web/RTSP authentication modes, Telnet/SSH toggles, illegal login lock, stream encryption, and anti-attack flag.",
		InputSchema: ToolInputSchema{
			Type:     "object",
			Required: []string{"id"},
			Properties: map[string]any{
				"id":             map[string]any{"type": "string", "description": "Device ID"},
				"timeoutSeconds": map[string]any{"type": "integer"},
			},
		},
	}, func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
		var req struct {
			ID             string `json:"id"`
			TimeoutSeconds int    `json:"timeoutSeconds,omitempty"`
		}
		if err := json.Unmarshal(args, &req); err != nil {
			return NewErrorResult("invalid arguments: " + err.Error()), err
		}
		cam, dev, callCtx, cancel, errRes, err := openCameraForMCP(ctx, cfg, inv, req.ID, req.TimeoutSeconds, 0)
		if err != nil {
			return errRes, err
		}
		defer cancel()
		defer cam.Close()

		sm, ok := cam.(camera.SecurityManager)
		if !ok {
			err := fmt.Errorf("camera %s (%s) does not support security hardening config", dev.ID, dev.Vendor)
			return NewErrorResult(err.Error()), err
		}
		info, err := sm.GetSecurityConfig(callCtx)
		if err != nil {
			return NewErrorResult("get security failed: " + err.Error()), err
		}
		return NewJSONResult(info)
	})

	// 29. kspcam_set_security
	r.Register(Tool{
		Name:        "kspcam_set_security",
		Description: "Apply device security hardening flags (Web/RTSP auth, Telnet/SSH, loginLock, streamEncrypt, antiAttack) or update deviceName / recycleRecord.",
		InputSchema: ToolInputSchema{
			Type:     "object",
			Required: []string{"id"},
			Properties: map[string]any{
				"id":                   map[string]any{"type": "string", "description": "Device ID"},
				"deviceName":           map[string]any{"type": "string", "description": "Device name (<= 32 bytes)"},
				"recycleRecord":        map[string]any{"type": "boolean"},
				"commuMode":            map[string]any{"type": "integer", "description": "0=Compatibility, 1=Security"},
				"webAuth":              map[string]any{"type": "integer", "description": "0=Digest, 1=Basic, 2=Digest/Basic"},
				"rtspAuth":             map[string]any{"type": "integer", "description": "0=Disable, 1=Basic, 2=Digest, 3=Digest/Basic"},
				"telnetEnabled":        map[string]any{"type": "boolean"},
				"sshEnabled":           map[string]any{"type": "boolean"},
				"loginLockEnabled":     map[string]any{"type": "boolean"},
				"streamEncryptEnabled": map[string]any{"type": "boolean"},
				"antiAttackEnabled":    map[string]any{"type": "boolean"},
				"timeoutSeconds":       map[string]any{"type": "integer"},
			},
		},
	}, func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
		var req struct {
			ID             string `json:"id"`
			TimeoutSeconds int    `json:"timeoutSeconds,omitempty"`
			camera.SecurityConfigUpdate
		}
		if err := json.Unmarshal(args, &req); err != nil {
			return NewErrorResult("invalid arguments: " + err.Error()), err
		}
		cam, dev, callCtx, cancel, errRes, err := openCameraForMCP(ctx, cfg, inv, req.ID, req.TimeoutSeconds, 0)
		if err != nil {
			return errRes, err
		}
		defer cancel()
		defer cam.Close()

		sm, ok := cam.(camera.SecurityManager)
		if !ok {
			err := fmt.Errorf("camera %s (%s) does not support security hardening config", dev.ID, dev.Vendor)
			return NewErrorResult(err.Error()), err
		}
		info, err := sm.SetSecurityConfig(callCtx, req.SecurityConfigUpdate)
		if err != nil {
			return NewErrorResult("set security failed: " + err.Error()), err
		}
		return NewJSONResult(map[string]any{"status": "success", "id": dev.ID, "security": info})
	})

	// 30. kspcam_get_capabilities
	r.Register(Tool{
		Name:        "kspcam_get_capabilities",
		Description: "Fetch dynamic per-SKU hardware & firmware capabilities (supported resolutions, video/audio/talk codecs, WDR, HLC, SmartIR, privacy mask, logo overlay, PTZ maxPresets, events, quota).",
		InputSchema: ToolInputSchema{
			Type:     "object",
			Required: []string{"id"},
			Properties: map[string]any{
				"id":             map[string]any{"type": "string", "description": "Device ID"},
				"timeoutSeconds": map[string]any{"type": "integer"},
			},
		},
	}, func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
		var req struct {
			ID             string `json:"id"`
			TimeoutSeconds int    `json:"timeoutSeconds,omitempty"`
		}
		if err := json.Unmarshal(args, &req); err != nil {
			return NewErrorResult("invalid arguments: " + err.Error()), err
		}
		cam, dev, callCtx, cancel, errRes, err := openCameraForMCP(ctx, cfg, inv, req.ID, req.TimeoutSeconds, 0)
		if err != nil {
			return errRes, err
		}
		defer cancel()
		defer cam.Close()

		cm, ok := cam.(camera.CapabilitiesManager)
		if !ok {
			err := fmt.Errorf("camera %s (%s) does not support capabilities query", dev.ID, dev.Vendor)
			return NewErrorResult(err.Error()), err
		}
		info, err := cm.GetDeviceCapabilities(callCtx)
		if err != nil {
			return NewErrorResult("get capabilities failed: " + err.Error()), err
		}
		return NewJSONResult(info)
	})
}
