package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/camera"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
)

type mcpEventsConfigView struct {
	Enabled                bool     `json:"enabled"`
	BoxID                  string   `json:"box_id"`
	PollIntervalSeconds    int      `json:"poll_interval_seconds"`
	CooldownSeconds        int      `json:"cooldown_seconds"`
	CaptureSnapshots       bool     `json:"capture_snapshots"`
	MaxSnapshotCache       int      `json:"max_snapshot_cache"`
	MQTTEnabled            bool     `json:"mqtt_enabled"`
	MQTTBrokerHost         string   `json:"mqtt_broker_host"`
	MQTTBrokerPort         int      `json:"mqtt_broker_port"`
	MQTTUsername           string   `json:"mqtt_username,omitempty"`
	MQTTPassword           string   `json:"mqtt_password"`
	MQTTPasswordSet        bool     `json:"mqtt_password_set"`
	MQTTTopicPrefix        string   `json:"mqtt_topic_prefix"`
	MQTTIncludeSnapshot    bool     `json:"mqtt_include_snapshot"`
	HubPushEnabled         bool     `json:"hub_push_enabled"`
	HubURL                 string   `json:"hub_url,omitempty"`
	HubSecret              string   `json:"hub_secret"`
	HubSecretSet           bool     `json:"hub_secret_set"`
	TelegramEnabled        bool     `json:"telegram_enabled"`
	TelegramBotToken       string   `json:"telegram_bot_token"`
	TelegramBotTokenSet    bool     `json:"telegram_bot_token_set"`
	TelegramChatID         string   `json:"telegram_chat_id,omitempty"`
	TelegramEventTypes     []string `json:"telegram_event_types,omitempty"`
	TelegramMinIntervalSec int      `json:"telegram_min_interval_sec"`
	TelegramIncludePhoto   bool     `json:"telegram_include_photo"`
	WebhookEnabled         bool     `json:"webhook_enabled"`
	WebhookURL             string   `json:"webhook_url,omitempty"`
	WebhookSecret          string   `json:"webhook_secret"`
	WebhookSecretSet       bool     `json:"webhook_secret_set"`
	WebhookEventTypes      []string `json:"webhook_event_types,omitempty"`
	WebhookTimeoutSec      int      `json:"webhook_timeout_sec"`
	DisabledDevices        []string `json:"disabled_devices,omitempty"`
	MaxRetainedEvents      int      `json:"max_retained_events"`
}

func maskMCPEventsConfig(cfg config.EventsConfig) mcpEventsConfigView {
	return mcpEventsConfigView{
		Enabled:                cfg.Enabled,
		BoxID:                  cfg.BoxID,
		PollIntervalSeconds:    cfg.PollIntervalSeconds,
		CooldownSeconds:        cfg.CooldownSeconds,
		CaptureSnapshots:       cfg.CaptureSnapshots,
		MaxSnapshotCache:       cfg.MaxSnapshotCache,
		MQTTEnabled:            cfg.MQTTEnabled,
		MQTTBrokerHost:         cfg.MQTTBrokerHost,
		MQTTBrokerPort:         cfg.MQTTBrokerPort,
		MQTTUsername:           cfg.MQTTUsername,
		MQTTPassword:           "",
		MQTTPasswordSet:        strings.TrimSpace(cfg.MQTTPassword) != "",
		MQTTTopicPrefix:        cfg.MQTTTopicPrefix,
		MQTTIncludeSnapshot:    cfg.MQTTIncludeSnapshot,
		HubPushEnabled:         cfg.HubPushEnabled,
		HubURL:                 cfg.HubURL,
		HubSecret:              "",
		HubSecretSet:           strings.TrimSpace(cfg.HubSecret) != "",
		TelegramEnabled:        cfg.TelegramEnabled,
		TelegramBotToken:       "",
		TelegramBotTokenSet:    strings.TrimSpace(cfg.TelegramBotToken) != "",
		TelegramChatID:         cfg.TelegramChatID,
		TelegramEventTypes:     append([]string(nil), cfg.TelegramEventTypes...),
		TelegramMinIntervalSec: cfg.TelegramMinIntervalSec,
		TelegramIncludePhoto:   cfg.TelegramIncludePhoto,
		WebhookEnabled:         cfg.WebhookEnabled,
		WebhookURL:             cfg.WebhookURL,
		WebhookSecret:          "",
		WebhookSecretSet:       strings.TrimSpace(cfg.WebhookSecret) != "",
		WebhookEventTypes:      append([]string(nil), cfg.WebhookEventTypes...),
		WebhookTimeoutSec:      cfg.WebhookTimeoutSec,
		DisabledDevices:        append([]string(nil), cfg.DisabledDevices...),
		MaxRetainedEvents:      cfg.MaxRetainedEvents,
	}
}

func applyMCPEventsConfigPatch(cur config.EventsConfig, raw map[string]json.RawMessage) (config.EventsConfig, bool, error) {
	next := cur
	if len(cur.TelegramEventTypes) > 0 {
		next.TelegramEventTypes = append([]string(nil), cur.TelegramEventTypes...)
	}
	if len(cur.WebhookEventTypes) > 0 {
		next.WebhookEventTypes = append([]string(nil), cur.WebhookEventTypes...)
	}
	if len(cur.DisabledDevices) > 0 {
		next.DisabledDevices = append([]string(nil), cur.DisabledDevices...)
	}

	mutated := false
	pickRaw := func(keys ...string) (json.RawMessage, bool) {
		for _, k := range keys {
			if v, ok := raw[k]; ok {
				return v, true
			}
		}
		return nil, false
	}
	applyBool := func(dst *bool, keys ...string) error {
		v, ok := pickRaw(keys...)
		if !ok || bytes.Equal(bytes.TrimSpace(v), []byte("null")) {
			return nil
		}
		var b bool
		if err := json.Unmarshal(v, &b); err != nil {
			return fmt.Errorf("field %s: %w", keys[0], err)
		}
		*dst = b
		mutated = true
		return nil
	}
	applyInt := func(dst *int, keys ...string) error {
		v, ok := pickRaw(keys...)
		if !ok || bytes.Equal(bytes.TrimSpace(v), []byte("null")) {
			return nil
		}
		var n int
		if err := json.Unmarshal(v, &n); err != nil {
			return fmt.Errorf("field %s: %w", keys[0], err)
		}
		*dst = n
		mutated = true
		return nil
	}
	applyString := func(dst *string, keys ...string) error {
		v, ok := pickRaw(keys...)
		if !ok || bytes.Equal(bytes.TrimSpace(v), []byte("null")) {
			return nil
		}
		var str string
		if err := json.Unmarshal(v, &str); err != nil {
			return fmt.Errorf("field %s: %w", keys[0], err)
		}
		*dst = strings.TrimSpace(str)
		mutated = true
		return nil
	}
	applySecret := func(dst *string, clearKey string, keys ...string) error {
		var wantClear bool
		if v, ok := raw[clearKey]; ok && !bytes.Equal(bytes.TrimSpace(v), []byte("null")) {
			if err := json.Unmarshal(v, &wantClear); err != nil {
				return fmt.Errorf("field %s: %w", clearKey, err)
			}
			if wantClear {
				*dst = ""
				mutated = true
				return nil
			}
		}
		v, ok := pickRaw(keys...)
		if !ok || bytes.Equal(bytes.TrimSpace(v), []byte("null")) {
			return nil
		}
		var str string
		if err := json.Unmarshal(v, &str); err != nil {
			return fmt.Errorf("field %s: %w", keys[0], err)
		}
		str = strings.TrimSpace(str)
		if str == "" || str == "***" {
			return nil
		}
		*dst = str
		mutated = true
		return nil
	}
	applyStringSlice := func(dst *[]string, keys ...string) error {
		v, ok := pickRaw(keys...)
		if !ok {
			return nil
		}
		trimmed := bytes.TrimSpace(v)
		if bytes.Equal(trimmed, []byte("null")) {
			*dst = nil
			mutated = true
			return nil
		}
		var list []string
		if err := json.Unmarshal(trimmed, &list); err != nil {
			return fmt.Errorf("field %s: %w", keys[0], err)
		}
		out := make([]string, 0, len(list))
		for _, item := range list {
			if s := strings.TrimSpace(item); s != "" {
				out = append(out, s)
			}
		}
		*dst = out
		mutated = true
		return nil
	}

	checks := []error{
		applyBool(&next.Enabled, "enabled", "Enabled"),
		applyString(&next.BoxID, "box_id", "BoxID"),
		applyInt(&next.PollIntervalSeconds, "poll_interval_seconds", "PollIntervalSeconds"),
		applyInt(&next.CooldownSeconds, "cooldown_seconds", "CooldownSeconds"),
		applyBool(&next.CaptureSnapshots, "capture_snapshots", "CaptureSnapshots"),
		applyInt(&next.MaxSnapshotCache, "max_snapshot_cache", "MaxSnapshotCache"),
		applyBool(&next.MQTTEnabled, "mqtt_enabled", "MQTTEnabled"),
		applyString(&next.MQTTBrokerHost, "mqtt_broker_host", "MQTTBrokerHost"),
		applyInt(&next.MQTTBrokerPort, "mqtt_broker_port", "MQTTBrokerPort"),
		applyString(&next.MQTTUsername, "mqtt_username", "MQTTUsername"),
		applySecret(&next.MQTTPassword, "clear_mqtt_password", "mqtt_password", "MQTTPassword"),
		applyString(&next.MQTTTopicPrefix, "mqtt_topic_prefix", "MQTTTopicPrefix"),
		applyBool(&next.MQTTIncludeSnapshot, "mqtt_include_snapshot", "MQTTIncludeSnapshot"),
		applyBool(&next.HubPushEnabled, "hub_push_enabled", "HubPushEnabled"),
		applyString(&next.HubURL, "hub_url", "HubURL"),
		applySecret(&next.HubSecret, "clear_hub_secret", "hub_secret", "HubSecret"),
		applyBool(&next.TelegramEnabled, "telegram_enabled", "TelegramEnabled"),
		applySecret(&next.TelegramBotToken, "clear_telegram_bot_token", "telegram_bot_token", "TelegramBotToken"),
		applyString(&next.TelegramChatID, "telegram_chat_id", "TelegramChatID"),
		applyStringSlice(&next.TelegramEventTypes, "telegram_event_types", "TelegramEventTypes"),
		applyInt(&next.TelegramMinIntervalSec, "telegram_min_interval_sec", "TelegramMinIntervalSec"),
		applyBool(&next.TelegramIncludePhoto, "telegram_include_photo", "TelegramIncludePhoto"),
		applyBool(&next.WebhookEnabled, "webhook_enabled", "WebhookEnabled"),
		applyString(&next.WebhookURL, "webhook_url", "WebhookURL"),
		applySecret(&next.WebhookSecret, "clear_webhook_secret", "webhook_secret", "WebhookSecret"),
		applyStringSlice(&next.WebhookEventTypes, "webhook_event_types", "WebhookEventTypes"),
		applyInt(&next.WebhookTimeoutSec, "webhook_timeout_sec", "WebhookTimeoutSec"),
		applyStringSlice(&next.DisabledDevices, "disabled_devices", "DisabledDevices"),
		applyInt(&next.MaxRetainedEvents, "max_retained_events", "MaxRetainedEvents"),
	}
	for _, err := range checks {
		if err != nil {
			return cur, false, err
		}
	}
	return next, mutated, nil
}

func registerAIAndEventTools(r *Registry, cfg *config.Config, inv *config.Inventory, srv *Server) {
	// 1. kspcam_ai_get_capabilities
	r.Register(Tool{
		Name:        "kspcam_ai_get_capabilities",
		Description: "Read all AI / Smart Event capabilities and their On/Off status across channels for a camera or NVR (e.g. FaceDetection, HumanVehicle, LicensePlate, LineCrossing, Intrusion, Seetong region_detection/cross_boundary/human_form/vehicle_detect).",
		InputSchema: ToolInputSchema{
			Type:     "object",
			Required: []string{"id"},
			Properties: map[string]any{
				"id": map[string]any{
					"type":        "string",
					"description": "Device ID in inventory",
				},
			},
		},
	}, func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
		var req struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(args, &req); err != nil {
			return NewErrorResult("invalid arguments: " + err.Error()), err
		}
		d, ok := inv.Get(strings.TrimSpace(req.ID))
		if !ok {
			return NewErrorResult(fmt.Sprintf("camera %q not found", req.ID)), fmt.Errorf("not found")
		}
		cam, err := camera.Open(ctx, d, 15*time.Second)
		if err != nil {
			return NewErrorResult(err.Error()), err
		}
		defer cam.Close()
		ai, ok := cam.(camera.AIConfig)
		if !ok {
			return NewErrorResult("camera vendor does not support AI capabilities"), fmt.Errorf("unsupported")
		}
		caps, err := ai.GetChnSmart(ctx)
		if err != nil {
			return NewErrorResult(err.Error()), err
		}
		return NewJSONResult(map[string]any{
			"id":       req.ID,
			"channels": caps,
		})
	})

	// 2. kspcam_ai_get_setting
	r.Register(Tool{
		Name:        "kspcam_ai_get_setting",
		Description: "Read detailed AI rule configuration and range for a specific channel and ability (FaceDetection, HumanVehicle, LicensePlate, LineCrossing, Intrusion, or Seetong Smart Perimeter/Tripwire abilities).",
		InputSchema: ToolInputSchema{
			Type:     "object",
			Required: []string{"id", "ability"},
			Properties: map[string]any{
				"id": map[string]any{
					"type":        "string",
					"description": "Device ID in inventory",
				},
				"channel": map[string]any{
					"type":        "integer",
					"description": "0-based channel index (default 0)",
				},
				"ability": map[string]any{
					"type":        "string",
					"description": "AI ability name (e.g. HumanVehicle, FaceDetection, LicensePlate, LineCrossing, Intrusion, region_detection, cross_boundary)",
				},
			},
		},
	}, func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
		var req struct {
			ID      string `json:"id"`
			Channel int    `json:"channel"`
			Ability string `json:"ability"`
		}
		if err := json.Unmarshal(args, &req); err != nil {
			return NewErrorResult("invalid arguments: " + err.Error()), err
		}
		d, ok := inv.Get(strings.TrimSpace(req.ID))
		if !ok {
			return NewErrorResult(fmt.Sprintf("camera %q not found", req.ID)), fmt.Errorf("not found")
		}
		cam, err := camera.Open(ctx, d, 15*time.Second)
		if err != nil {
			return NewErrorResult(err.Error()), err
		}
		defer cam.Close()
		ai, ok := cam.(camera.AIConfig)
		if !ok {
			return NewErrorResult("camera vendor does not support AI settings"), fmt.Errorf("unsupported")
		}
		data, rng, err := ai.GetAISetting(ctx, req.Channel, req.Ability)
		if err != nil {
			return NewErrorResult(err.Error()), err
		}
		return NewJSONResult(map[string]any{
			"id":      req.ID,
			"channel": req.Channel,
			"ability": req.Ability,
			"data":    data,
			"range":   rng,
		})
	})

	// 3. kspcam_ai_set_setting
	r.Register(Tool{
		Name:        "kspcam_ai_set_setting",
		Description: "Update AI rule configuration (e.g. switch, sensitivity, detection_type, rule_info, points, showAlarmLine, trackEnable) for a channel and ability with automatic read-back verification.",
		InputSchema: ToolInputSchema{
			Type:     "object",
			Required: []string{"id", "ability", "changes"},
			Properties: map[string]any{
				"id": map[string]any{
					"type":        "string",
					"description": "Device ID in inventory",
				},
				"channel": map[string]any{
					"type":        "integer",
					"description": "0-based channel index",
				},
				"ability": map[string]any{
					"type":        "string",
					"description": "AI ability name (e.g. HumanVehicle, FaceDetection, LicensePlate, LineCrossing, Intrusion, region_detection, cross_boundary)",
				},
				"changes": map[string]any{
					"type":        "object",
					"description": "Key-value changes to merge into the channel's AI setting",
				},
			},
		},
	}, func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
		var req struct {
			ID      string         `json:"id"`
			Channel int            `json:"channel"`
			Ability string         `json:"ability"`
			Changes map[string]any `json:"changes"`
		}
		if err := json.Unmarshal(args, &req); err != nil {
			return NewErrorResult("invalid arguments: " + err.Error()), err
		}
		d, ok := inv.Get(strings.TrimSpace(req.ID))
		if !ok {
			return NewErrorResult(fmt.Sprintf("camera %q not found", req.ID)), fmt.Errorf("not found")
		}
		cam, err := camera.Open(ctx, d, 15*time.Second)
		if err != nil {
			return NewErrorResult(err.Error()), err
		}
		defer cam.Close()
		ai, ok := cam.(camera.AIConfig)
		if !ok {
			return NewErrorResult("camera vendor does not support AI settings"), fmt.Errorf("unsupported")
		}
		updated, err := ai.SetAISetting(ctx, req.Channel, req.Ability, req.Changes)
		if err != nil {
			return NewErrorResult(err.Error()), err
		}
		return NewJSONResult(map[string]any{
			"ok":      true,
			"id":      req.ID,
			"channel": req.Channel,
			"ability": req.Ability,
			"data":    updated,
		})
	})

	// 4. kspcam_ai_get_linkage
	r.Register(Tool{
		Name:        "kspcam_ai_get_linkage",
		Description: "Read AI alarm linkage actions (sound/light deterrence, push, email, recording) for a camera channel and AI ability.",
		InputSchema: ToolInputSchema{
			Type:     "object",
			Required: []string{"id", "ability"},
			Properties: map[string]any{
				"id": map[string]any{
					"type":        "string",
					"description": "Device ID in inventory",
				},
				"channel": map[string]any{
					"type":        "integer",
					"description": "0-based channel index (default 0)",
				},
				"ability": map[string]any{
					"type":        "string",
					"description": "AI ability name (e.g. HumanVehicle, region_detection, cross_boundary)",
				},
			},
		},
	}, func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
		var req struct {
			ID      string `json:"id"`
			Channel int    `json:"channel"`
			Ability string `json:"ability"`
		}
		if err := json.Unmarshal(args, &req); err != nil {
			return NewErrorResult("invalid arguments: " + err.Error()), err
		}
		if strings.TrimSpace(req.ID) == "" || strings.TrimSpace(req.Ability) == "" {
			return NewErrorResult("id and ability are required"), fmt.Errorf("invalid arguments")
		}
		d, ok := inv.Get(strings.TrimSpace(req.ID))
		if !ok {
			return NewErrorResult(fmt.Sprintf("camera %q not found", req.ID)), fmt.Errorf("not found")
		}
		cam, err := camera.Open(ctx, d, 15*time.Second)
		if err != nil {
			return NewErrorResult(err.Error()), err
		}
		defer cam.Close()
		ai, ok := cam.(camera.AIConfig)
		if !ok {
			return NewErrorResult("camera vendor does not support AI linkage"), fmt.Errorf("unsupported")
		}
		data, err := ai.GetAIAlarmLinkage(ctx, req.Channel, req.Ability)
		if err != nil {
			return NewErrorResult(err.Error()), err
		}
		return NewJSONResult(map[string]any{
			"id":      req.ID,
			"channel": req.Channel,
			"ability": req.Ability,
			"data":    data,
		})
	})

	// 5. kspcam_ai_set_linkage
	r.Register(Tool{
		Name:        "kspcam_ai_set_linkage",
		Description: "Update AI alarm linkage actions (sound/light alarm duration, audio repeat count, email, push, record) for a camera channel and AI ability.",
		InputSchema: ToolInputSchema{
			Type:     "object",
			Required: []string{"id", "ability", "changes"},
			Properties: map[string]any{
				"id": map[string]any{
					"type":        "string",
					"description": "Device ID in inventory",
				},
				"channel": map[string]any{
					"type":        "integer",
					"description": "0-based channel index (default 0)",
				},
				"ability": map[string]any{
					"type":        "string",
					"description": "AI ability name (e.g. HumanVehicle, region_detection, cross_boundary)",
				},
				"changes": map[string]any{
					"type":        "object",
					"description": "Key-value alarm linkage updates to merge",
				},
			},
		},
	}, func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
		var req struct {
			ID      string         `json:"id"`
			Channel int            `json:"channel"`
			Ability string         `json:"ability"`
			Changes map[string]any `json:"changes"`
		}
		if err := json.Unmarshal(args, &req); err != nil {
			return NewErrorResult("invalid arguments: " + err.Error()), err
		}
		if strings.TrimSpace(req.ID) == "" || strings.TrimSpace(req.Ability) == "" {
			return NewErrorResult("id and ability are required"), fmt.Errorf("invalid arguments")
		}
		d, ok := inv.Get(strings.TrimSpace(req.ID))
		if !ok {
			return NewErrorResult(fmt.Sprintf("camera %q not found", req.ID)), fmt.Errorf("not found")
		}
		cam, err := camera.Open(ctx, d, 15*time.Second)
		if err != nil {
			return NewErrorResult(err.Error()), err
		}
		defer cam.Close()
		ai, ok := cam.(camera.AIConfig)
		if !ok {
			return NewErrorResult("camera vendor does not support AI linkage"), fmt.Errorf("unsupported")
		}
		updated, err := ai.SetAIAlarmLinkage(ctx, req.Channel, req.Ability, req.Changes)
		if err != nil {
			return NewErrorResult(err.Error()), err
		}
		return NewJSONResult(map[string]any{
			"ok":      true,
			"id":      req.ID,
			"channel": req.Channel,
			"ability": req.Ability,
			"data":    updated,
		})
	})

	// 6. kspcam_raysharp_raw
	r.Register(Tool{
		Name:        "kspcam_raysharp_raw",
		Description: "Execute any raw Raysharp /API/<Path> endpoint (e.g. AI/FDGroup/Get, AI/SnapedFaces/Search, AI/SnapedObjects/Search, Event/AlarmLinkage/Get).",
		InputSchema: ToolInputSchema{
			Type:     "object",
			Required: []string{"id", "path"},
			Properties: map[string]any{
				"id": map[string]any{
					"type":        "string",
					"description": "Device ID in inventory",
				},
				"path": map[string]any{
					"type":        "string",
					"description": "Raysharp API path without /API/ prefix (e.g. 'AI/Model/Get', 'SystemInfo/Base/Get')",
				},
				"data": map[string]any{
					"type":        "object",
					"description": "JSON request data payload",
				},
			},
		},
	}, func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
		var req struct {
			ID   string `json:"id"`
			Path string `json:"path"`
			Data any    `json:"data"`
		}
		if err := json.Unmarshal(args, &req); err != nil {
			return NewErrorResult("invalid arguments: " + err.Error()), err
		}
		d, ok := inv.Get(strings.TrimSpace(req.ID))
		if !ok {
			return NewErrorResult(fmt.Sprintf("camera %q not found", req.ID)), fmt.Errorf("not found")
		}
		cam, err := camera.Open(ctx, d, 20*time.Second)
		if err != nil {
			return NewErrorResult(err.Error()), err
		}
		defer cam.Close()
		rawCaller, ok := cam.(camera.RawRPC)
		if !ok {
			return NewErrorResult("camera vendor does not support raw Raysharp RPC"), fmt.Errorf("unsupported")
		}
		res, err := rawCaller.CallRaw(ctx, req.Path, req.Data)
		if err != nil {
			return NewErrorResult(err.Error()), err
		}
		return NewJSONResult(res)
	})

	// 7. kspcam_events_list
	r.Register(Tool{
		Name:        "kspcam_events_list",
		Description: "List recent AI and alarm events captured by kspcam's Event Bus (Multi-Vendor Streams, ONVIF PullPoint, Long-Polling, and Webhooks) and inspect MQTT / Hub / Telegram / Webhook sink status.",
		InputSchema: ToolInputSchema{
			Type: "object",
			Properties: map[string]any{
				"device_id": map[string]any{
					"type":        "string",
					"description": "Optional device ID filter",
				},
				"event_type": map[string]any{
					"type":        "string",
					"description": "Optional event type filter (e.g. human, vehicle, intrusion, line_cross, motion, face, lpr)",
				},
				"limit": map[string]any{
					"type":        "integer",
					"description": "Maximum number of events to return (default 50)",
				},
			},
		},
	}, func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
		var req struct {
			DeviceID  string `json:"device_id"`
			EventType string `json:"event_type"`
			Limit     int    `json:"limit"`
		}
		if len(args) > 0 {
			_ = json.Unmarshal(args, &req)
		}
		if req.Limit <= 0 {
			req.Limit = 50
		}
		bus := srv.EventBus()
		if bus == nil {
			return NewJSONResult(map[string]any{"events": []any{}, "note": "eventbus not bound"})
		}
		return NewJSONResult(map[string]any{
			"status": bus.GetStatus(),
			"events": bus.ListEvents(req.DeviceID, req.EventType, req.Limit),
		})
	})

	// 8. kspcam_events_status
	r.Register(Tool{
		Name:        "kspcam_events_status",
		Description: "Get live EventBus V2 runtime health: enabled state, per-camera collector statuses (vendor, mode, connected, events_total, last_error), snapshot LRU memory usage, and MQTT/Hub/Telegram/Webhook sink counters.",
		InputSchema: ToolInputSchema{
			Type:       "object",
			Properties: map[string]any{},
		},
	}, func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
		bus := srv.EventBus()
		if bus == nil {
			return NewErrorResult("eventbus not bound"), errors.New("eventbus not bound")
		}
		return NewJSONResult(bus.GetStatus())
	})

	// 9. kspcam_events_config
	r.Register(Tool{
		Name:        "kspcam_events_config",
		Description: "Read or update EventBus V2 configuration (enable/disable collectors, cooldown, snapshot capture, MQTT, Hub, Telegram Bot, Outbound HMAC Webhook). Secrets are always masked in output and preserved when omitted or '***'.",
		InputSchema: ToolInputSchema{
			Type: "object",
			Properties: map[string]any{
				"action": map[string]any{
					"type":        "string",
					"enum":        []string{"get", "set"},
					"description": "Operation mode: 'get' (default when no config fields passed) or 'set'",
				},
				"enabled":                   map[string]any{"type": "boolean", "description": "Enable/disable EventBus collectors"},
				"box_id":                    map[string]any{"type": "string", "description": "Edge box identifier"},
				"poll_interval_seconds":     map[string]any{"type": "integer", "description": "Long-poll interval in seconds"},
				"cooldown_seconds":          map[string]any{"type": "integer", "description": "Per-(device,channel,type) cooldown in seconds"},
				"capture_snapshots":         map[string]any{"type": "boolean", "description": "Auto-capture on-demand snapshots into LRU"},
				"max_snapshot_cache":        map[string]any{"type": "integer", "description": "Maximum cached snapshots in RAM LRU (capped at 3 MiB)"},
				"max_retained_events":       map[string]any{"type": "integer", "description": "Maximum metadata-only events retained in ring buffer"},
				"mqtt_enabled":              map[string]any{"type": "boolean", "description": "Enable MQTT event publishing"},
				"mqtt_broker_host":          map[string]any{"type": "string", "description": "MQTT broker hostname/IP"},
				"mqtt_broker_port":          map[string]any{"type": "integer", "description": "MQTT broker port"},
				"mqtt_username":             map[string]any{"type": "string", "description": "Optional MQTT username"},
				"mqtt_password":             map[string]any{"type": "string", "description": "Optional MQTT password (omit or '***' to keep existing)"},
				"mqtt_topic_prefix":         map[string]any{"type": "string", "description": "MQTT topic prefix (default kspcam/events)"},
				"mqtt_include_snapshot":     map[string]any{"type": "boolean", "description": "Include Base64 thumbnail in MQTT JSON"},
				"hub_push_enabled":          map[string]any{"type": "boolean", "description": "Enable HTTP batch push to Hub"},
				"hub_url":                   map[string]any{"type": "string", "description": "Hub base URL"},
				"hub_secret":                map[string]any{"type": "string", "description": "Hub secret (omit or '***' to keep existing)"},
				"telegram_enabled":          map[string]any{"type": "boolean", "description": "Enable Telegram Bot alert sink"},
				"telegram_bot_token":        map[string]any{"type": "string", "description": "Telegram Bot token (encrypted at rest; omit or '***' to keep existing)"},
				"telegram_chat_id":          map[string]any{"type": "string", "description": "Telegram destination Chat ID"},
				"telegram_event_types":      map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Canonical event types forwarded to Telegram (empty = all)"},
				"telegram_min_interval_sec": map[string]any{"type": "integer", "description": "Per-camera Telegram rate limit in seconds"},
				"telegram_include_photo":    map[string]any{"type": "boolean", "description": "Send JPEG snapshot via Telegram sendPhoto"},
				"webhook_enabled":           map[string]any{"type": "boolean", "description": "Enable outbound HMAC-SHA256 webhook sink"},
				"webhook_url":               map[string]any{"type": "string", "description": "Outbound webhook destination URL"},
				"webhook_secret":            map[string]any{"type": "string", "description": "HMAC-SHA256 signing secret (omit or '***' to keep existing)"},
				"webhook_event_types":       map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Canonical event types forwarded to webhook (empty = all)"},
				"webhook_timeout_sec":       map[string]any{"type": "integer", "description": "Webhook HTTP timeout in seconds"},
				"disabled_devices":          map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Device IDs or hosts opted out of EventBus collection"},
			},
		},
	}, func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
		bus := srv.EventBus()
		if bus == nil {
			return NewErrorResult("eventbus not bound"), errors.New("eventbus not bound")
		}
		raw := map[string]json.RawMessage{}
		if len(bytes.TrimSpace(args)) > 0 {
			if err := json.Unmarshal(args, &raw); err != nil {
				return NewErrorResult("invalid arguments: " + err.Error()), err
			}
		}
		var action string
		if v, ok := raw["action"]; ok {
			_ = json.Unmarshal(v, &action)
			action = strings.ToLower(strings.TrimSpace(action))
		}
		cur := bus.GetConfig()
		next, mutated, err := applyMCPEventsConfigPatch(cur, raw)
		if err != nil {
			return NewErrorResult("invalid config field: " + err.Error()), err
		}

		if action == "get" || (action == "" && !mutated) {
			return NewJSONResult(map[string]any{
				"config": maskMCPEventsConfig(cur),
				"status": bus.GetStatus(),
			})
		}
		if action != "" && action != "set" {
			return NewErrorResult("action must be 'get' or 'set'"), fmt.Errorf("invalid action %q", action)
		}

		if err := bus.SetConfig(next); err != nil {
			return NewErrorResult("failed to save eventbus config: " + err.Error()), err
		}
		saved := bus.GetConfig()
		return NewJSONResult(map[string]any{
			"ok":     true,
			"config": maskMCPEventsConfig(saved),
			"status": bus.GetStatus(),
		})
	})

	// 10. kspcam_events_provision
	r.Register(Tool{
		Name:        "kspcam_events_provision",
		Description: "Provision a camera or NVR (Hikvision HttpHostNotification, Uniview LAPI Event/Subscription, Raysharp EventPush, or ONVIF WS-BaseNotification) to push real-time alarm webhooks back to kspcam using an HMAC-tokenized callback URL.",
		InputSchema: ToolInputSchema{
			Type:     "object",
			Required: []string{"id"},
			Properties: map[string]any{
				"id": map[string]any{
					"type":        "string",
					"description": "Device ID in inventory",
				},
				"callback_host": map[string]any{
					"type":        "string",
					"description": "Optional kspcam IP/hostname reachable by the camera (auto-detected if omitted)",
				},
				"callback_port": map[string]any{
					"type":        "integer",
					"description": "Optional kspcam HTTP port (default 2028)",
				},
				"protocol": map[string]any{
					"type":        "string",
					"enum":        []string{"HTTP", "HTTPS"},
					"description": "Callback scheme (default HTTP)",
				},
			},
		},
	}, func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
		var req struct {
			ID           string `json:"id"`
			CallbackHost string `json:"callback_host"`
			CallbackPort int    `json:"callback_port"`
			Protocol     string `json:"protocol"`
		}
		if err := json.Unmarshal(args, &req); err != nil {
			return NewErrorResult("invalid arguments: " + err.Error()), err
		}
		if strings.TrimSpace(req.ID) == "" {
			return NewErrorResult("id is required"), errors.New("id is required")
		}
		prov := srv.EventProvisioner()
		if prov == nil {
			return NewErrorResult("event webhook provisioner not bound to HTTP server"), errors.New("provisioner not bound")
		}
		res, err := prov(ctx, strings.TrimSpace(req.ID), strings.TrimSpace(req.CallbackHost), req.CallbackPort, strings.TrimSpace(req.Protocol))
		if err != nil {
			return NewErrorResult(err.Error()), err
		}
		return NewJSONResult(res)
	})
}
