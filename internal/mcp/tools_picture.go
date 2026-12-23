package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/camera"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
)

func registerPictureTools(r *Registry, cfg *config.Config, inv *config.Inventory) {
	// kspcam_get_picture
	r.Register(Tool{
		Name:        "kspcam_get_picture",
		Description: "Read current picture/color settings (Brightness, Contrast, Saturation, Sharpness, Hue) and ISP options (Flip, Mirror, DayNightColor, WDR, BLC, HLC, SmartIR, AntiFlicker, WhiteBalance, NoiseReduce, Exposure, Gain) plus capability flags for a camera channel (Dahua/KBVision, Hikvision/EZVIZ, Raysharp).",
		InputSchema: ToolInputSchema{
			Type:     "object",
			Required: []string{"id"},
			Properties: map[string]any{
				"id": map[string]any{
					"type":        "string",
					"description": "Device ID from kspcam inventory",
				},
				"channel": map[string]any{
					"type":        "integer",
					"description": "0-based channel index (default 0)",
				},
				"timeoutSeconds": map[string]any{
					"type":        "integer",
					"description": "Optional per-request timeout in seconds",
				},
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
		req.ID = strings.TrimSpace(req.ID)
		if req.ID == "" {
			return NewErrorResult("device id is required"), fmt.Errorf("device id is required")
		}
		if req.Channel < 0 {
			return NewErrorResult("channel cannot be negative"), fmt.Errorf("negative channel %d", req.Channel)
		}

		dev, ok := inv.Get(req.ID)
		if !ok {
			return NewErrorResult(fmt.Sprintf("device %q not found in inventory", req.ID)), fmt.Errorf("device not found")
		}

		to := time.Duration(cfg.Defaults.TimeoutSeconds) * time.Second
		if req.TimeoutSeconds > 0 {
			to = time.Duration(req.TimeoutSeconds) * time.Second
		}
		if to <= 0 {
			to = 30 * time.Second
		}

		callCtx, cancel := context.WithTimeout(ctx, to)
		defer cancel()

		cam, err := camera.Open(callCtx, dev, to)
		if err != nil {
			return NewErrorResult(fmt.Sprintf("failed to connect to %s: %v", req.ID, err)), err
		}
		defer cam.Close()

		ps, ok := cam.(camera.PictureSettings)
		if !ok {
			return NewErrorResult(fmt.Sprintf("camera %s (%s) does not support picture settings", req.ID, dev.Vendor)), fmt.Errorf("picture settings unsupported")
		}

		effCh := dev.ResolveChannel(req.Channel)
		color, options, err := ps.GetPicture(callCtx, effCh)
		if err != nil {
			return NewErrorResult(fmt.Sprintf("get picture failed: %v", err)), err
		}

		out := map[string]any{
			"status":  "success",
			"id":      req.ID,
			"channel": effCh,
			"color":   color,
			"options": options,
		}
		if caps, cerr := ps.GetPictureCaps(callCtx, effCh); cerr == nil {
			out["caps"] = caps
		} else {
			out["capsError"] = cerr.Error()
		}
		return NewJSONResult(out)
	})

	// kspcam_set_picture
	r.Register(Tool{
		Name:        "kspcam_set_picture",
		Description: "Update picture/color settings and ISP options via lossless read-modify-write for a camera channel and return the verified post-write read-back state (Dahua/KBVision, Hikvision/EZVIZ, Raysharp).",
		InputSchema: ToolInputSchema{
			Type:     "object",
			Required: []string{"id"},
			Properties: map[string]any{
				"id": map[string]any{
					"type":        "string",
					"description": "Device ID from kspcam inventory",
				},
				"channel": map[string]any{
					"type":        "integer",
					"description": "0-based channel index (default 0)",
				},
				"config": map[string]any{
					"type":        "integer",
					"description": "Optional picture profile/config index (default 0)",
				},
				"color": map[string]any{
					"type":        "object",
					"description": "Partial color fields to modify (0..100 for Hikvision/EZVIZ CCD/ISAPI & Dahua; e.g. Brightness, Contrast, Saturation, Sharpness, Hue)",
				},
				"options": map[string]any{
					"type":        "object",
					"description": "Partial ISP option fields to modify (e.g. Flip, Mirror, DayNightColor, DayNightSensitivity, DayNightFilterTime, WDREnable, WideDynamicRange, BacklightMode, BacklightLevel, HLC, SmartIR, AntiFlicker, WhiteBalance, NoiseReduceMode, NoiseReduceLevel, ExposureMode, GainLevel)",
				},
				"timeoutSeconds": map[string]any{
					"type":        "integer",
					"description": "Optional per-request timeout in seconds",
				},
			},
		},
	}, func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
		var req struct {
			ID             string         `json:"id"`
			Channel        int            `json:"channel,omitempty"`
			Config         int            `json:"config,omitempty"`
			Color          map[string]any `json:"color,omitempty"`
			Options        map[string]any `json:"options,omitempty"`
			TimeoutSeconds int            `json:"timeoutSeconds,omitempty"`
		}
		if err := json.Unmarshal(args, &req); err != nil {
			return NewErrorResult("invalid arguments: " + err.Error()), err
		}
		req.ID = strings.TrimSpace(req.ID)
		if req.ID == "" {
			return NewErrorResult("device id is required"), fmt.Errorf("device id is required")
		}
		if req.Channel < 0 {
			return NewErrorResult("channel cannot be negative"), fmt.Errorf("negative channel %d", req.Channel)
		}
		if len(req.Color) == 0 && len(req.Options) == 0 {
			return NewErrorResult("at least one field in color or options is required"), fmt.Errorf("empty picture update")
		}

		dev, ok := inv.Get(req.ID)
		if !ok {
			return NewErrorResult(fmt.Sprintf("device %q not found in inventory", req.ID)), fmt.Errorf("device not found")
		}

		to := time.Duration(cfg.Defaults.TimeoutSeconds) * time.Second
		if req.TimeoutSeconds > 0 {
			to = time.Duration(req.TimeoutSeconds) * time.Second
		}
		if to <= 0 {
			to = 30 * time.Second
		}

		callCtx, cancel := context.WithTimeout(ctx, to)
		defer cancel()

		cam, err := camera.Open(callCtx, dev, to)
		if err != nil {
			return NewErrorResult(fmt.Sprintf("failed to connect to %s: %v", req.ID, err)), err
		}
		defer cam.Close()

		ps, ok := cam.(camera.PictureSettings)
		if !ok {
			return NewErrorResult(fmt.Sprintf("camera %s (%s) does not support picture settings", req.ID, dev.Vendor)), fmt.Errorf("picture settings unsupported")
		}

		effCh := dev.ResolveChannel(req.Channel)
		color, options, err := ps.SetPicture(callCtx, effCh, req.Color, req.Options)
		if err != nil {
			return NewErrorResult(fmt.Sprintf("set picture failed: %v", err)), err
		}

		return NewJSONResult(map[string]any{
			"status":  "success",
			"id":      req.ID,
			"channel": effCh,
			"config":  req.Config,
			"color":   color,
			"options": options,
		})
	})
}
