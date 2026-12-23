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

func parseMCPSmartPSSTime(raw string) (time.Time, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}, nil
	}
	for _, layout := range []string{
		time.RFC3339,
		"2006-01-02 15:04:05",
		"2006-01-02T15:04:05",
		"2006-01-02T15:04",
		"2006-01-02 15:04",
		"2006-01-02",
	} {
		if layout == time.RFC3339 {
			if t, err := time.Parse(layout, s); err == nil {
				return t, nil
			}
		} else {
			if t, err := time.ParseInLocation(layout, s, time.Local); err == nil {
				return t, nil
			}
		}
	}
	return time.Time{}, fmt.Errorf("invalid timestamp %q (expected RFC3339 or YYYY-MM-DD HH:MM:SS)", raw)
}

// registerSmartPSSTools registers all 14 Pure-Go Dahua/KBVision/Imou SmartPSS MCP tools.
func registerSmartPSSTools(r *Registry, cfg *config.Config, inv *config.Inventory) {
	// 1. kspcam_get_hdd_smart
	r.Register(Tool{
		Name:        "kspcam_get_hdd_smart",
		Description: "Read physical HDD S.M.A.R.T. health telemetry (temperature °C, power-on hours, reallocated/pending/uncorrectable/CRC sectors, health status) and microSD CID info over pure DVRIP.",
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

		hd, ok := cam.(camera.HDDHealthDevice)
		if !ok {
			err := fmt.Errorf("camera %s (%s) does not support HDD S.M.A.R.T. health inspection", dev.ID, dev.Vendor)
			return NewErrorResult(err.Error()), err
		}
		disks, err := hd.GetHDDHealth(callCtx)
		if err != nil {
			return NewErrorResult("get hdd smart failed: " + err.Error()), err
		}
		if disks == nil {
			disks = []camera.HDDHealthInfo{}
		}
		return NewJSONResult(map[string]any{"status": "success", "id": dev.ID, "disks": disks})
	})

	// 2. kspcam_get_system_telemetry
	r.Register(Tool{
		Name:        "kspcam_get_system_telemetry",
		Description: "Read live device CPU usage %, RAM total/free/used MB & %, uptime seconds, serial number, device type, and firmware version.",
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

		td, ok := cam.(camera.SystemTelemetryDevice)
		if !ok {
			err := fmt.Errorf("camera %s (%s) does not support system telemetry", dev.ID, dev.Vendor)
			return NewErrorResult(err.Error()), err
		}
		info, err := td.GetSystemTelemetry(callCtx)
		if err != nil {
			return NewErrorResult("get system telemetry failed: " + err.Error()), err
		}
		return NewJSONResult(struct {
			Status string `json:"status"`
			ID     string `json:"id"`
			camera.SystemTelemetryInfo
		}{
			Status:              "success",
			ID:                  dev.ID,
			SystemTelemetryInfo: info,
		})
	})

	// 3. kspcam_get_smd
	r.Register(Tool{
		Name:        "kspcam_get_smd",
		Description: "Read Dahua/KBVision/Imou Smart Motion Detection (SMD 4.0) settings: enabled, sensitivity (Low/Middle/High), Human, Vehicle, and Animal classification filters.",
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

		sm, ok := cam.(camera.SMDManager)
		if !ok {
			err := fmt.Errorf("camera %s (%s) does not support Smart Motion Detection (SMD)", dev.ID, dev.Vendor)
			return NewErrorResult(err.Error()), err
		}
		info, err := sm.GetSMD(callCtx, req.Channel)
		if err != nil {
			return NewErrorResult("get smd failed: " + err.Error()), err
		}
		return NewJSONResult(struct {
			Status  string `json:"status"`
			ID      string `json:"id"`
			Channel int    `json:"channel"`
			camera.SMDConfigInfo
		}{
			Status:        "success",
			ID:            dev.ID,
			Channel:       req.Channel,
			SMDConfigInfo: info,
		})
	})

	// 4. kspcam_set_smd
	r.Register(Tool{
		Name:        "kspcam_set_smd",
		Description: "Configure Smart Motion Detection (SMD 4.0) enable, sensitivity (Low/Middle/High), and Human/Vehicle/Animal object filters.",
		InputSchema: ToolInputSchema{
			Type:     "object",
			Required: []string{"id"},
			Properties: map[string]any{
				"id":             map[string]any{"type": "string", "description": "Device ID"},
				"channel":        map[string]any{"type": "integer", "description": "0-based channel index (default 0)"},
				"enabled":        map[string]any{"type": "boolean"},
				"sensitivity":    map[string]any{"type": "string", "enum": []string{"Low", "Middle", "High"}},
				"human":          map[string]any{"type": "boolean"},
				"vehicle":        map[string]any{"type": "boolean"},
				"animal":         map[string]any{"type": "boolean"},
				"timeoutSeconds": map[string]any{"type": "integer"},
			},
		},
	}, func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
		var req struct {
			ID             string `json:"id"`
			Channel        int    `json:"channel,omitempty"`
			TimeoutSeconds int    `json:"timeoutSeconds,omitempty"`
			camera.SMDConfigUpdate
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

		sm, ok := cam.(camera.SMDManager)
		if !ok {
			err := fmt.Errorf("camera %s (%s) does not support Smart Motion Detection (SMD)", dev.ID, dev.Vendor)
			return NewErrorResult(err.Error()), err
		}
		info, err := sm.SetSMD(callCtx, req.Channel, req.SMDConfigUpdate)
		if err != nil {
			return NewErrorResult("set smd failed: " + err.Error()), err
		}
		return NewJSONResult(map[string]any{"status": "success", "id": dev.ID, "channel": req.Channel, "smd": info})
	})

	// 5. kspcam_get_deterrence
	r.Register(Tool{
		Name:        "kspcam_get_deterrence",
		Description: "Read Active Deterrence capabilities and live status (white_light strobe/spotlight and speaker/siren) via CoaxialControlIO.",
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

		dm, ok := cam.(camera.DeterrenceManager)
		if !ok {
			err := fmt.Errorf("camera %s (%s) does not support Active Deterrence", dev.ID, dev.Vendor)
			return NewErrorResult(err.Error()), err
		}
		info, err := dm.GetDeterrence(callCtx, req.Channel)
		if err != nil {
			return NewErrorResult("get deterrence failed: " + err.Error()), err
		}
		return NewJSONResult(struct {
			Status  string `json:"status"`
			ID      string `json:"id"`
			Channel int    `json:"channel"`
			camera.DeterrenceInfo
		}{
			Status:         "success",
			ID:             dev.ID,
			Channel:        req.Channel,
			DeterrenceInfo: info,
		})
	})

	// 6. kspcam_trigger_deterrence
	r.Register(Tool{
		Name:        "kspcam_trigger_deterrence",
		Description: "Trigger or stop Active Deterrence output (target='white_light' or 'speaker', enable=true|false) via CoaxialControlIO.",
		InputSchema: ToolInputSchema{
			Type:     "object",
			Required: []string{"id", "target", "enable"},
			Properties: map[string]any{
				"id":      map[string]any{"type": "string", "description": "Device ID"},
				"channel": map[string]any{"type": "integer", "description": "0-based channel index (default 0)"},
				"target": map[string]any{
					"type":        "string",
					"enum":        []string{"white_light", "speaker"},
					"description": "Deterrence actuator to control",
				},
				"enable":         map[string]any{"type": "boolean", "description": "true to turn ON, false to turn OFF"},
				"timeoutSeconds": map[string]any{"type": "integer"},
			},
		},
	}, func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
		var req struct {
			ID             string `json:"id"`
			Channel        int    `json:"channel,omitempty"`
			Target         string `json:"target"`
			Enable         *bool  `json:"enable"`
			TimeoutSeconds int    `json:"timeoutSeconds,omitempty"`
		}
		if err := json.Unmarshal(args, &req); err != nil {
			return NewErrorResult("invalid arguments: " + err.Error()), err
		}
		if req.Channel < 0 {
			err := fmt.Errorf("channel cannot be negative")
			return NewErrorResult(err.Error()), err
		}
		req.Target = strings.TrimSpace(req.Target)
		if req.Target == "" {
			err := fmt.Errorf("target is required (white_light or speaker)")
			return NewErrorResult(err.Error()), err
		}
		if req.Enable == nil {
			err := fmt.Errorf("enable (boolean) is required")
			return NewErrorResult(err.Error()), err
		}
		cam, dev, callCtx, cancel, errRes, err := openCameraForMCP(ctx, cfg, inv, req.ID, req.TimeoutSeconds, 0)
		if err != nil {
			return errRes, err
		}
		defer cancel()
		defer cam.Close()

		dm, ok := cam.(camera.DeterrenceManager)
		if !ok {
			err := fmt.Errorf("camera %s (%s) does not support Active Deterrence", dev.ID, dev.Vendor)
			return NewErrorResult(err.Error()), err
		}
		info, err := dm.TriggerDeterrence(callCtx, req.Channel, req.Target, *req.Enable)
		if err != nil {
			return NewErrorResult("trigger deterrence failed: " + err.Error()), err
		}
		return NewJSONResult(map[string]any{
			"status":     "success",
			"id":         dev.ID,
			"channel":    req.Channel,
			"target":     req.Target,
			"enable":     *req.Enable,
			"deterrence": info,
		})
	})

	// 7. kspcam_get_imou_ptz_extras
	r.Register(Tool{
		Name:        "kspcam_get_imou_ptz_extras",
		Description: "Read Imou PTZ extra switches: SmartTrack (auto human tracking, LeSmartTrack) and LensMask (physical privacy shutter/sleep mode, LeLensMask).",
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

		im, ok := cam.(camera.ImouPTZExtrasManager)
		if !ok {
			err := fmt.Errorf("camera %s (%s) does not support Imou PTZ extras", dev.ID, dev.Vendor)
			return NewErrorResult(err.Error()), err
		}
		effCh := dev.ResolveChannel(req.Channel)
		info, err := im.GetImouPTZExtras(callCtx, effCh)
		if err != nil {
			return NewErrorResult("get imou ptz extras failed: " + err.Error()), err
		}
		return NewJSONResult(struct {
			Status  string `json:"status"`
			ID      string `json:"id"`
			Channel int    `json:"channel"`
			camera.ImouPTZExtrasInfo
		}{
			Status:            "success",
			ID:                dev.ID,
			Channel:           effCh,
			ImouPTZExtrasInfo: info,
		})
	})

	// 8. kspcam_set_imou_ptz_extras
	r.Register(Tool{
		Name:        "kspcam_set_imou_ptz_extras",
		Description: "Toggle Imou PTZ SmartTrack (LeSmartTrack) and/or physical LensMask privacy shutter (LeLensMask).",
		InputSchema: ToolInputSchema{
			Type:     "object",
			Required: []string{"id"},
			Properties: map[string]any{
				"id":             map[string]any{"type": "string", "description": "Device ID"},
				"channel":        map[string]any{"type": "integer", "description": "0-based channel index (default 0)"},
				"smartTrack":     map[string]any{"type": "boolean", "description": "Enable/disable auto-tracking"},
				"lensMask":       map[string]any{"type": "boolean", "description": "Enable/disable physical privacy lens mask"},
				"timeoutSeconds": map[string]any{"type": "integer"},
			},
		},
	}, func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
		var req struct {
			ID             string `json:"id"`
			Channel        int    `json:"channel,omitempty"`
			TimeoutSeconds int    `json:"timeoutSeconds,omitempty"`
			camera.ImouPTZExtrasUpdate
		}
		if err := json.Unmarshal(args, &req); err != nil {
			return NewErrorResult("invalid arguments: " + err.Error()), err
		}
		if req.Channel < 0 {
			err := fmt.Errorf("channel cannot be negative")
			return NewErrorResult(err.Error()), err
		}
		if req.SmartTrack == nil && req.LensMask == nil {
			err := fmt.Errorf("at least one of smartTrack or lensMask is required")
			return NewErrorResult(err.Error()), err
		}
		cam, dev, callCtx, cancel, errRes, err := openCameraForMCP(ctx, cfg, inv, req.ID, req.TimeoutSeconds, 0)
		if err != nil {
			return errRes, err
		}
		defer cancel()
		defer cam.Close()

		im, ok := cam.(camera.ImouPTZExtrasManager)
		if !ok {
			err := fmt.Errorf("camera %s (%s) does not support Imou PTZ extras", dev.ID, dev.Vendor)
			return NewErrorResult(err.Error()), err
		}
		effCh := dev.ResolveChannel(req.Channel)
		info, err := im.SetImouPTZExtras(callCtx, effCh, req.ImouPTZExtrasUpdate)
		if err != nil {
			return NewErrorResult("set imou ptz extras failed: " + err.Error()), err
		}
		return NewJSONResult(map[string]any{"status": "success", "id": dev.ID, "channel": effCh, "imouExtras": info})
	})

	// 9. kspcam_get_nvr_channels_live
	r.Register(Tool{
		Name:        "kspcam_get_nvr_channels_live",
		Description: "Read live NVR/XVR channel list, connection status (Connected/Disconnected/Unconfigured), IP, port, protocol, vendor, and username (NEVER exposes saved camera passwords).",
		InputSchema: ToolInputSchema{
			Type:     "object",
			Required: []string{"id"},
			Properties: map[string]any{
				"id":             map[string]any{"type": "string", "description": "NVR Device ID"},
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

		nm, ok := cam.(camera.NVRChannelManager)
		if !ok {
			err := fmt.Errorf("camera %s (%s) does not support live NVR channel inspection", dev.ID, dev.Vendor)
			return NewErrorResult(err.Error()), err
		}
		info, err := nm.GetNVRChannelsLive(callCtx)
		if err != nil {
			return NewErrorResult("get nvr channels live failed: " + err.Error()), err
		}
		if info.Channels == nil {
			info.Channels = []camera.NVRChannelLiveInfo{}
		}
		return NewJSONResult(struct {
			Status string `json:"status"`
			ID     string `json:"id"`
			camera.NVRChannelsLiveInfo
		}{
			Status:              "success",
			ID:                  dev.ID,
			NVRChannelsLiveInfo: info,
		})
	})

	// 10. kspcam_discover_nvr_lan
	r.Register(Tool{
		Name:        "kspcam_discover_nvr_lan",
		Description: "Trigger IP camera discovery from inside an NVR over its local LAN via deviceDiscovery.ipScan (optional IPv4 ipBegin/ipEnd range).",
		InputSchema: ToolInputSchema{
			Type:     "object",
			Required: []string{"id"},
			Properties: map[string]any{
				"id":             map[string]any{"type": "string", "description": "NVR Device ID"},
				"ipBegin":        map[string]any{"type": "string", "description": "Optional IPv4 start address"},
				"ipEnd":          map[string]any{"type": "string", "description": "Optional IPv4 end address"},
				"timeoutSeconds": map[string]any{"type": "integer", "description": "Optional scan timeout in seconds"},
			},
		},
	}, func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
		var req struct {
			ID             string `json:"id"`
			IPBegin        string `json:"ipBegin,omitempty"`
			IPEnd          string `json:"ipEnd,omitempty"`
			TimeoutSeconds int    `json:"timeoutSeconds,omitempty"`
		}
		if err := json.Unmarshal(args, &req); err != nil {
			return NewErrorResult("invalid arguments: " + err.Error()), err
		}
		cam, dev, callCtx, cancel, errRes, err := openCameraForMCP(ctx, cfg, inv, req.ID, req.TimeoutSeconds, 15)
		if err != nil {
			return errRes, err
		}
		defer cancel()
		defer cam.Close()

		nm, ok := cam.(camera.NVRChannelManager)
		if !ok {
			err := fmt.Errorf("camera %s (%s) does not support NVR LAN camera discovery", dev.ID, dev.Vendor)
			return NewErrorResult(err.Error()), err
		}
		devices, err := nm.DiscoverNVRCameras(callCtx, req.IPBegin, req.IPEnd, req.TimeoutSeconds)
		if err != nil {
			return NewErrorResult("discover nvr lan failed: " + err.Error()), err
		}
		if devices == nil {
			devices = []camera.NVRDiscoveredCamera{}
		}
		return NewJSONResult(map[string]any{"status": "success", "id": dev.ID, "devices": devices})
	})

	// 11. kspcam_manage_nvr_channel
	r.Register(Tool{
		Name:        "kspcam_manage_nvr_channel",
		Description: "Add, update, or delete an IP camera channel on a Dahua/KBVision NVR via LogicDeviceManager (password is strictly write-only and never echoed).",
		InputSchema: ToolInputSchema{
			Type:     "object",
			Required: []string{"id", "action", "channel"},
			Properties: map[string]any{
				"id":             map[string]any{"type": "string", "description": "NVR Device ID"},
				"action":         map[string]any{"type": "string", "enum": []string{"add", "update", "delete"}},
				"channel":        map[string]any{"type": "integer", "description": "0-based NVR channel index"},
				"name":           map[string]any{"type": "string", "description": "Optional camera label"},
				"ip":             map[string]any{"type": "string", "description": "Camera IPv4 address (required for add)"},
				"port":           map[string]any{"type": "integer", "description": "DVRIP/Private port (default 37777)"},
				"httpPort":       map[string]any{"type": "integer"},
				"rtspPort":       map[string]any{"type": "integer"},
				"protocol":       map[string]any{"type": "string", "description": "Private | ONVIF | RTSP"},
				"vendor":         map[string]any{"type": "string"},
				"username":       map[string]any{"type": "string"},
				"password":       map[string]any{"type": "string", "description": "Write-only camera credential (never echoed)"},
				"remoteChannel":  map[string]any{"type": "integer"},
				"enable":         map[string]any{"type": "boolean"},
				"timeoutSeconds": map[string]any{"type": "integer"},
			},
		},
	}, func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
		var req struct {
			ID             string `json:"id"`
			Action         string `json:"action"`
			Channel        *int   `json:"channel"`
			Name           string `json:"name,omitempty"`
			IP             string `json:"ip,omitempty"`
			Port           int    `json:"port,omitempty"`
			HTTPPort       int    `json:"httpPort,omitempty"`
			RTSPPort       int    `json:"rtspPort,omitempty"`
			Protocol       string `json:"protocol,omitempty"`
			Vendor         string `json:"vendor,omitempty"`
			Username       string `json:"username,omitempty"`
			Password       string `json:"password,omitempty"`
			RemoteChannel  int    `json:"remoteChannel,omitempty"`
			Enable         *bool  `json:"enable,omitempty"`
			TimeoutSeconds int    `json:"timeoutSeconds,omitempty"`
		}
		if err := json.Unmarshal(args, &req); err != nil {
			return NewErrorResult("invalid arguments: " + err.Error()), err
		}
		action := strings.ToLower(strings.TrimSpace(req.Action))
		if action != "add" && action != "update" && action != "delete" {
			err := fmt.Errorf("action must be add, update, or delete (got %q)", req.Action)
			return NewErrorResult(err.Error()), err
		}
		if req.Channel == nil || *req.Channel < 0 {
			err := fmt.Errorf("channel must be >= 0")
			return NewErrorResult(err.Error()), err
		}
		cam, dev, callCtx, cancel, errRes, err := openCameraForMCP(ctx, cfg, inv, req.ID, req.TimeoutSeconds, 0)
		if err != nil {
			return errRes, err
		}
		defer cancel()
		defer cam.Close()

		nm, ok := cam.(camera.NVRChannelManager)
		if !ok {
			err := fmt.Errorf("camera %s (%s) does not support NVR channel management", dev.ID, dev.Vendor)
			return NewErrorResult(err.Error()), err
		}
		err = nm.ManageNVRChannel(callCtx, camera.NVRChannelManageRequest{
			Action:        action,
			Channel:       *req.Channel,
			Name:          req.Name,
			IP:            req.IP,
			Port:          req.Port,
			HTTPPort:      req.HTTPPort,
			RTSPPort:      req.RTSPPort,
			Protocol:      req.Protocol,
			Vendor:        req.Vendor,
			Username:      req.Username,
			Password:      req.Password,
			RemoteChannel: req.RemoteChannel,
			Enable:        req.Enable,
		})
		if err != nil {
			return NewErrorResult("manage nvr channel failed: " + err.Error()), err
		}
		return NewJSONResult(map[string]any{
			"status":  "success",
			"id":      dev.ID,
			"action":  action,
			"channel": *req.Channel,
		})
	})

	// 12. kspcam_query_device_logs
	r.Register(Tool{
		Name:        "kspcam_query_device_logs",
		Description: "Query device system and audit logs over DVRIP within a time window (defaults to last 24h, up to limit entries; credentials stripped).",
		InputSchema: ToolInputSchema{
			Type:     "object",
			Required: []string{"id"},
			Properties: map[string]any{
				"id":             map[string]any{"type": "string", "description": "Device ID"},
				"start":          map[string]any{"type": "string", "description": "Optional start time (RFC3339 or 'YYYY-MM-DD HH:MM:SS')"},
				"end":            map[string]any{"type": "string", "description": "Optional end time (RFC3339 or 'YYYY-MM-DD HH:MM:SS')"},
				"limit":          map[string]any{"type": "integer", "description": "Max entries to return (default 100, max 5000)"},
				"timeoutSeconds": map[string]any{"type": "integer"},
			},
		},
	}, func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
		var req struct {
			ID             string `json:"id"`
			Start          string `json:"start,omitempty"`
			End            string `json:"end,omitempty"`
			Limit          int    `json:"limit,omitempty"`
			TimeoutSeconds int    `json:"timeoutSeconds,omitempty"`
		}
		if err := json.Unmarshal(args, &req); err != nil {
			return NewErrorResult("invalid arguments: " + err.Error()), err
		}
		start, err := parseMCPSmartPSSTime(req.Start)
		if err != nil {
			return NewErrorResult(err.Error()), err
		}
		end, err := parseMCPSmartPSSTime(req.End)
		if err != nil {
			return NewErrorResult(err.Error()), err
		}
		limit := req.Limit
		if limit <= 0 {
			limit = 100
		}
		if limit > 5000 {
			limit = 5000
		}
		cam, dev, callCtx, cancel, errRes, err := openCameraForMCP(ctx, cfg, inv, req.ID, req.TimeoutSeconds, 0)
		if err != nil {
			return errRes, err
		}
		defer cancel()
		defer cam.Close()

		lr, ok := cam.(camera.DeviceLogReader)
		if !ok {
			err := fmt.Errorf("camera %s (%s) does not support device audit log query", dev.ID, dev.Vendor)
			return NewErrorResult(err.Error()), err
		}
		logs, err := lr.QueryDeviceLogs(callCtx, start, end, limit)
		if err != nil {
			return NewErrorResult("query device logs failed: " + err.Error()), err
		}
		if logs == nil {
			logs = []camera.DeviceLogItem{}
		}
		return NewJSONResult(map[string]any{
			"status": "success",
			"id":     dev.ID,
			"total":  len(logs),
			"logs":   logs,
		})
	})

	// 13. kspcam_get_users_sessions
	r.Register(Tool{
		Name:        "kspcam_get_users_sessions",
		Description: "Inspect device user accounts, permission groups, and live active client sessions (ZERO password hashes returned; degrades gracefully when authority-limited).",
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

		um, ok := cam.(camera.UsersSessionsManager)
		if !ok {
			err := fmt.Errorf("camera %s (%s) does not support user/session inspection", dev.ID, dev.Vendor)
			return NewErrorResult(err.Error()), err
		}
		info, err := um.GetUsersAndSessions(callCtx)
		if err != nil {
			return NewErrorResult("get users/sessions failed: " + err.Error()), err
		}
		return NewJSONResult(struct {
			Status string `json:"status"`
			ID     string `json:"id"`
			camera.UsersSessionsInfo
		}{
			Status:            "success",
			ID:                dev.ID,
			UsersSessionsInfo: info,
		})
	})

	// 14. kspcam_kick_session
	r.Register(Tool{
		Name:        "kspcam_kick_session",
		Description: "Forcibly disconnect an active client session on a Dahua/KBVision/Imou device by numeric sessionId via userManager.kickOut.",
		InputSchema: ToolInputSchema{
			Type:     "object",
			Required: []string{"id", "sessionId"},
			Properties: map[string]any{
				"id":             map[string]any{"type": "string", "description": "Device ID"},
				"sessionId":      map[string]any{"type": "integer", "description": "Active session ID (> 0) from kspcam_get_users_sessions"},
				"timeoutSeconds": map[string]any{"type": "integer"},
			},
		},
	}, func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
		var req struct {
			ID             string `json:"id"`
			SessionID      int64  `json:"sessionId"`
			TimeoutSeconds int    `json:"timeoutSeconds,omitempty"`
		}
		if err := json.Unmarshal(args, &req); err != nil {
			return NewErrorResult("invalid arguments: " + err.Error()), err
		}
		if req.SessionID <= 0 {
			err := fmt.Errorf("sessionId must be > 0")
			return NewErrorResult(err.Error()), err
		}
		cam, dev, callCtx, cancel, errRes, err := openCameraForMCP(ctx, cfg, inv, req.ID, req.TimeoutSeconds, 0)
		if err != nil {
			return errRes, err
		}
		defer cancel()
		defer cam.Close()

		um, ok := cam.(camera.UsersSessionsManager)
		if !ok {
			err := fmt.Errorf("camera %s (%s) does not support kicking active sessions", dev.ID, dev.Vendor)
			return NewErrorResult(err.Error()), err
		}
		if err := um.KickSession(callCtx, req.SessionID); err != nil {
			return NewErrorResult("kick session failed: " + err.Error()), err
		}
		return NewJSONResult(map[string]any{
			"status":    "success",
			"id":        dev.ID,
			"sessionId": req.SessionID,
		})
	})
}
