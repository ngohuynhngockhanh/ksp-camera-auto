package server

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log"
	"mime"
	"mime/multipart"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/camera"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/eventbus"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/hik"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/hik8000"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/isapi"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/mcp"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/onvif"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/raysharp"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/shinobi"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/tiandy"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/tplink"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/uniview"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/xiongmai"
)

const (
	maxEventsIngestBodyBytes int64 = 4 << 20 // 4 MiB max request body for AI event ingest
	maxEventsIngestBatch           = 500
	defaultTelegramBaseURL         = "https://api.telegram.org"
)

func (s *Server) openAICamera(ctx context.Context, id string, timeoutSec int) (camera.Camera, camera.AIConfig, error) {
	d, ok := s.inv.Get(strings.TrimSpace(id))
	if !ok {
		return nil, nil, fmt.Errorf("không tìm thấy camera %q", id)
	}
	cam, err := camera.Open(ctx, d, s.reqTimeout(timeoutSec))
	if err != nil {
		return nil, nil, err
	}
	ai, ok := cam.(camera.AIConfig)
	if !ok {
		_ = cam.Close()
		return nil, nil, fmt.Errorf("camera %q (vendor %s) không hỗ trợ cấu hình AI", id, d.Vendor)
	}
	return cam, ai, nil
}

func writeCameraAIErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, camera.ErrInvalidParam):
		writeErr(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, camera.ErrAuthorityDenied):
		writeErr(w, http.StatusForbidden, err.Error())
	case errors.Is(err, camera.ErrUnsupported):
		writeErr(w, http.StatusNotImplemented, err.Error())
	default:
		writeErr(w, http.StatusBadGateway, err.Error())
	}
}

// handleAICapabilities handles GET/POST /api/ai/capabilities — reads all AI
// abilities and their On/Off status across channels (Raysharp /API/Event/ChnSmart/Get,
// Seetong SmartPerimeter/HumanForm/Vehicle/IotDefense, etc.).
func (s *Server) handleAICapabilities(w http.ResponseWriter, r *http.Request) {
	var id string
	var timeoutSec int
	if r.Method == http.MethodGet {
		id = r.URL.Query().Get("id")
	} else if r.Method == http.MethodPost {
		var req struct {
			ID             string `json:"id"`
			TimeoutSeconds int    `json:"timeoutSeconds"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
			return
		}
		id = req.ID
		timeoutSec = req.TimeoutSeconds
	} else {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if strings.TrimSpace(id) == "" {
		writeErr(w, http.StatusBadRequest, "id is required")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), s.reqTimeout(timeoutSec))
	defer cancel()

	cam, ai, err := s.openAICamera(ctx, id, timeoutSec)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	defer cam.Close()

	caps, err := ai.GetChnSmart(ctx)
	if err != nil {
		writeCameraAIErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id":       id,
		"channels": caps,
	})
}

// handleAISetting handles GET (read AI rule setting + range) and POST (update
// AI rule setting via lossless GET-Modify-SET) on /api/ai/setting.
func (s *Server) handleAISetting(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		id := r.URL.Query().Get("id")
		ability := strings.TrimSpace(r.URL.Query().Get("ability"))
		ch, _ := strconv.Atoi(r.URL.Query().Get("channel"))
		if id == "" || ability == "" {
			writeErr(w, http.StatusBadRequest, "id and ability are required")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), s.reqTimeout(0))
		defer cancel()
		cam, ai, err := s.openAICamera(ctx, id, 0)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		defer cam.Close()
		data, rng, err := ai.GetAISetting(ctx, ch, ability)
		if err != nil {
			writeCameraAIErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"id":      id,
			"channel": ch,
			"ability": ability,
			"data":    data,
			"range":   rng,
		})

	case http.MethodPost:
		var req struct {
			ID             string         `json:"id"`
			Channel        int            `json:"channel"`
			Ability        string         `json:"ability"`
			Changes        map[string]any `json:"changes"`
			TimeoutSeconds int            `json:"timeoutSeconds"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
			return
		}
		if req.ID == "" || req.Ability == "" {
			writeErr(w, http.StatusBadRequest, "id and ability are required")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), s.reqTimeout(req.TimeoutSeconds))
		defer cancel()
		cam, ai, err := s.openAICamera(ctx, req.ID, req.TimeoutSeconds)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		defer cam.Close()
		updated, err := ai.SetAISetting(ctx, req.Channel, req.Ability, req.Changes)
		if err != nil {
			writeCameraAIErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":      true,
			"id":      req.ID,
			"channel": req.Channel,
			"ability": req.Ability,
			"data":    updated,
		})

	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

// handleAILinkage handles GET and POST on /api/ai/linkage.
func (s *Server) handleAILinkage(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		id := r.URL.Query().Get("id")
		ability := strings.TrimSpace(r.URL.Query().Get("ability"))
		ch, _ := strconv.Atoi(r.URL.Query().Get("channel"))
		if id == "" || ability == "" {
			writeErr(w, http.StatusBadRequest, "id and ability are required")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), s.reqTimeout(0))
		defer cancel()
		cam, ai, err := s.openAICamera(ctx, id, 0)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		defer cam.Close()
		data, err := ai.GetAIAlarmLinkage(ctx, ch, ability)
		if err != nil {
			writeCameraAIErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"id":      id,
			"channel": ch,
			"ability": ability,
			"data":    data,
		})

	case http.MethodPost:
		var req struct {
			ID             string         `json:"id"`
			Channel        int            `json:"channel"`
			Ability        string         `json:"ability"`
			Changes        map[string]any `json:"changes"`
			TimeoutSeconds int            `json:"timeoutSeconds"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
			return
		}
		if req.ID == "" || req.Ability == "" {
			writeErr(w, http.StatusBadRequest, "id and ability are required")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), s.reqTimeout(req.TimeoutSeconds))
		defer cancel()
		cam, ai, err := s.openAICamera(ctx, req.ID, req.TimeoutSeconds)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		defer cam.Close()
		updated, err := ai.SetAIAlarmLinkage(ctx, req.Channel, req.Ability, req.Changes)
		if err != nil {
			writeCameraAIErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":      true,
			"id":      req.ID,
			"channel": req.Channel,
			"ability": req.Ability,
			"data":    updated,
		})

	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

// handleAIEventPush handles POST /api/ai/event-push to configure an NVR/IPC to
// push webhooks to kspcam.
func (s *Server) handleAIEventPush(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req struct {
		ID             string `json:"id"`
		Enable         bool   `json:"enable"`
		TargetHost     string `json:"targetHost"`
		TargetPort     int    `json:"targetPort"`
		TargetPath     string `json:"targetPath"`
		TimeoutSeconds int    `json:"timeoutSeconds"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if req.ID == "" || req.TargetHost == "" {
		writeErr(w, http.StatusBadRequest, "id and targetHost are required")
		return
	}
	if req.TargetPort <= 0 {
		req.TargetPort = 2028
	}
	ctx, cancel := context.WithTimeout(r.Context(), s.reqTimeout(req.TimeoutSeconds))
	defer cancel()
	cam, ai, err := s.openAICamera(ctx, req.ID, req.TimeoutSeconds)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	defer cam.Close()
	if err := ai.ConfigureEventPush(ctx, req.Enable, req.TargetHost, req.TargetPort, req.TargetPath); err != nil {
		writeCameraAIErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleRaysharpRaw handles POST /api/raysharp/raw — direct pass-through to any
// Raysharp /API/<Path> endpoint (including /API/AI/FDGroup/*, /API/AI/SnapedFaces/*,
// /API/AI/SnapedObjects/*, /API/AI/PlateGroup/*, etc.).
func (s *Server) handleRaysharpRaw(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req struct {
		ID             string `json:"id"`
		Path           string `json:"path"`
		Data           any    `json:"data"`
		TimeoutSeconds int    `json:"timeoutSeconds"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if strings.TrimSpace(req.ID) == "" || strings.TrimSpace(req.Path) == "" {
		writeErr(w, http.StatusBadRequest, "id and path are required")
		return
	}
	d, ok := s.inv.Get(strings.TrimSpace(req.ID))
	if !ok {
		writeErr(w, http.StatusNotFound, "camera not found")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), s.reqTimeout(req.TimeoutSeconds))
	defer cancel()

	cam, err := camera.Open(ctx, d, s.reqTimeout(req.TimeoutSeconds))
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	defer cam.Close()

	rawCaller, ok := cam.(camera.RawRPC)
	if !ok {
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("camera %q (vendor %s) does not support raw RPC", req.ID, d.Vendor))
		return
	}
	res, err := rawCaller.CallRaw(ctx, req.Path, req.Data)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"ok":       false,
			"error":    err.Error(),
			"response": res,
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"response": res,
	})
}

// ============================================================================
// EventBus V2 Wiring Helpers (Config Persistence, Snapshot Fetcher, Hooks)
// ============================================================================

func (s *Server) saveEventsConfigToDisk(evCfg config.EventsConfig) error {
	ps := s.ensureProxyState()
	ps.saveMu.Lock()

	ps.mu.RLock()
	cfgPath := ps.cfgPath
	ps.mu.RUnlock()
	if cfgPath == "" {
		cfgPath = s.cfg.ConfigPath
	}
	var saveErr error
	if cfgPath != "" {
		fallbackCfg := s.cfg
		fallbackCfg.Events = evCfg
		saveErr = config.SaveEventsConfig(cfgPath, evCfg, fallbackCfg)
	}
	ps.saveMu.Unlock()
	if saveErr != nil {
		return saveErr
	}
	// Keep MQTT Relay Manager synchronized with updated legacy events.mqtt_*
	// settings and events.box_id changes from both HTTP and MCP config writes.
	if s.mqttRelay != nil {
		s.mqttRelay.SetConfig(s.mqttRelay.Config(), evCfg)
		if s.events != nil && s.mqttRelay.HasActiveProfiles() {
			s.events.SetMQTTRelay(s.mqttRelay)
		}
	}
	return nil
}

// fetchEventSnapshot reuses s.snaps (4s TTL + per-key single-flight JPEG cache)
// so EventBus on-demand snapshot capture shares frames with the gallery UI and
// never spawns raw ffmpeg storms on 1GB boxes.
func (s *Server) fetchEventSnapshot(ctx context.Context, deviceID string, channel1Based int) ([]byte, error) {
	if s.inv == nil || s.snaps == nil {
		return nil, errors.New("snapshot cache unavailable")
	}
	d, found := s.inv.Get(strings.TrimSpace(deviceID))
	if !found {
		return nil, fmt.Errorf("device %q not found", deviceID)
	}
	ch0 := 0
	if channel1Based > 0 {
		ch0 = channel1Based - 1
	}
	key := fmt.Sprintf("%s|%d|%d", d.ID, ch0, 0)
	return s.snaps.get(key, func() ([]byte, error) {
		src, ch := s.liveSource(d, ch0)
		snapCtx := s.proxyContextForDevice(ctx, src)
		cam, err := openCamera(snapCtx, src, 3*time.Second)
		if err != nil && d.NVRID != "" && d.NVRID != d.ID && src.ID == d.ID {
			if nvr, ok := s.inv.Get(d.NVRID); ok {
				src, ch = nvr, d.NVRChannel-1
				snapCtx = s.proxyContextForDevice(ctx, src)
				cam, err = openCamera(snapCtx, src, 3*time.Second)
			}
		}
		if err != nil {
			return nil, err
		}
		defer func() { _ = cam.Close() }()
		return cam.Snapshot(snapCtx, ch, 0)
	})
}

// handleInternalBridgeEventHook is a lightweight, non-blocking internal EventBus
// hook active when RedBida or Shinobi integration is configured on the Server.
func (s *Server) handleInternalBridgeEventHook(ev eventbus.Event) {
	canon := eventbus.NormalizeEventType(ev.EventType)
	switch canon {
	case eventbus.EventCameraOffline, eventbus.EventCameraOnline,
		eventbus.EventDiskError, eventbus.EventDiskFull, eventbus.EventVideoLoss:
		mid := ""
		if s.shinobi != nil && s.inv != nil && ev.DeviceID != "" {
			if d, ok := s.inv.Get(ev.DeviceID); ok {
				mid = shinobi.DeviceToMid(d)
			}
		}
		if mid != "" {
			log.Printf("eventbus-hook: %s device=%s shinobi_mid=%s ch=%d state=%s summary=%q",
				canon, ev.DeviceID, mid, ev.Channel, ev.State, ev.Summary)
		} else {
			log.Printf("eventbus-hook: %s device=%s vendor=%s ch=%d state=%s summary=%q",
				canon, ev.DeviceID, ev.Vendor, ev.Channel, ev.State, ev.Summary)
		}
	}
}

// ============================================================================
// EventBus V2 HTTP API: Status, Masked Config, List, Stream, Snapshot, Poll
// ============================================================================

// eventsConfigResponse masks all secret credentials (never returning plaintext
// or encrypted values) while exposing *_set booleans and keeping backward
// compatibility with existing PascalCase UI consumers.
type eventsConfigResponse struct {
	config.EventsConfig
	TelegramBotTokenSet bool `json:"telegram_bot_token_set"`
	WebhookSecretSet    bool `json:"webhook_secret_set"`
	HubSecretSet        bool `json:"hub_secret_set"`
	MQTTPasswordSet     bool `json:"mqtt_password_set"`
}

func toEventsConfigResponse(cfg config.EventsConfig) eventsConfigResponse {
	resp := eventsConfigResponse{
		EventsConfig:        cfg,
		TelegramBotTokenSet: strings.TrimSpace(cfg.TelegramBotToken) != "",
		WebhookSecretSet:    strings.TrimSpace(cfg.WebhookSecret) != "",
		HubSecretSet:        strings.TrimSpace(cfg.HubSecret) != "",
		MQTTPasswordSet:     strings.TrimSpace(cfg.MQTTPassword) != "",
	}
	resp.TelegramBotToken = ""
	resp.WebhookSecret = ""
	resp.HubSecret = ""
	resp.MQTTPassword = ""
	return resp
}

// applyEventsConfigPatch merges a JSON payload (accepting both snake_case and
// legacy PascalCase keys) onto cur. Secret fields preserve existing stored
// values whenever omitted, empty "", or masked "***" unless an explicit
// clear_<secret>: true flag is provided.
func applyEventsConfigPatch(cur config.EventsConfig, rawBody []byte) (config.EventsConfig, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(rawBody, &raw); err != nil {
		return cur, fmt.Errorf("invalid JSON: %w", err)
	}
	if raw == nil {
		return cur, errors.New("invalid JSON: expected JSON object")
	}

	next := cur
	// Clone slices so patching never mutates cur.
	if len(cur.TelegramEventTypes) > 0 {
		next.TelegramEventTypes = append([]string(nil), cur.TelegramEventTypes...)
	}
	if len(cur.WebhookEventTypes) > 0 {
		next.WebhookEventTypes = append([]string(nil), cur.WebhookEventTypes...)
	}
	if len(cur.DisabledDevices) > 0 {
		next.DisabledDevices = append([]string(nil), cur.DisabledDevices...)
	}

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
		return nil
	}
	applySecret := func(dst *string, clearKey string, keys ...string) error {
		var wantClear bool
		if err := applyBool(&wantClear, clearKey); err != nil {
			return err
		}
		if wantClear {
			*dst = ""
			return nil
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
		return nil
	}

	checks := []error{
		applyBool(&next.Enabled, "Enabled", "enabled"),
		applyString(&next.BoxID, "BoxID", "box_id"),
		applyInt(&next.PollIntervalSeconds, "PollIntervalSeconds", "poll_interval_seconds"),
		applyInt(&next.CooldownSeconds, "CooldownSeconds", "cooldown_seconds"),
		applyBool(&next.CaptureSnapshots, "CaptureSnapshots", "capture_snapshots"),
		applyInt(&next.MaxSnapshotCache, "MaxSnapshotCache", "max_snapshot_cache"),
		applyBool(&next.MQTTEnabled, "MQTTEnabled", "mqtt_enabled"),
		applyString(&next.MQTTBrokerHost, "MQTTBrokerHost", "mqtt_broker_host"),
		applyInt(&next.MQTTBrokerPort, "MQTTBrokerPort", "mqtt_broker_port"),
		applyString(&next.MQTTUsername, "MQTTUsername", "mqtt_username"),
		applySecret(&next.MQTTPassword, "clear_mqtt_password", "MQTTPassword", "mqtt_password"),
		applyString(&next.MQTTTopicPrefix, "MQTTTopicPrefix", "mqtt_topic_prefix"),
		applyBool(&next.MQTTIncludeSnapshot, "MQTTIncludeSnapshot", "mqtt_include_snapshot"),
		applyBool(&next.HubPushEnabled, "HubPushEnabled", "hub_push_enabled"),
		applyString(&next.HubURL, "HubURL", "hub_url"),
		applySecret(&next.HubSecret, "clear_hub_secret", "HubSecret", "hub_secret"),
		applyBool(&next.TelegramEnabled, "TelegramEnabled", "telegram_enabled"),
		applySecret(&next.TelegramBotToken, "clear_telegram_bot_token", "TelegramBotToken", "telegram_bot_token"),
		applyString(&next.TelegramChatID, "TelegramChatID", "telegram_chat_id"),
		applyStringSlice(&next.TelegramEventTypes, "TelegramEventTypes", "telegram_event_types"),
		applyInt(&next.TelegramMinIntervalSec, "TelegramMinIntervalSec", "telegram_min_interval_sec"),
		applyBool(&next.TelegramIncludePhoto, "TelegramIncludePhoto", "telegram_include_photo"),
		applyBool(&next.WebhookEnabled, "WebhookEnabled", "webhook_enabled"),
		applyString(&next.WebhookURL, "WebhookURL", "webhook_url"),
		applySecret(&next.WebhookSecret, "clear_webhook_secret", "WebhookSecret", "webhook_secret"),
		applyStringSlice(&next.WebhookEventTypes, "WebhookEventTypes", "webhook_event_types"),
		applyInt(&next.WebhookTimeoutSec, "WebhookTimeoutSec", "webhook_timeout_sec"),
		applyStringSlice(&next.DisabledDevices, "DisabledDevices", "disabled_devices"),
		applyInt(&next.MaxRetainedEvents, "MaxRetainedEvents", "max_retained_events"),
	}
	for _, err := range checks {
		if err != nil {
			return cur, err
		}
	}
	return next, nil
}

// handleEventsStatus handles GET /api/events/status (Viewer/Admin).
func (s *Server) handleEventsStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	writeJSON(w, http.StatusOK, s.events.GetStatus())
}

// handleEventsConfig handles GET and POST /api/events/config (Admin only).
// Never leaks plaintext telegram_bot_token, webhook_secret, hub_secret, or
// mqtt_password; persists updates to config.yaml and reconciles collectors live.
func (s *Server) handleEventsConfig(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, toEventsConfigResponse(s.events.GetConfig()))
	case http.MethodPost:
		w.Header().Set("Cache-Control", "no-store")
		rawBody, err := io.ReadAll(r.Body)
		if err != nil {
			writeErr(w, http.StatusBadRequest, "failed to read body: "+err.Error())
			return
		}
		cur := s.events.GetConfig()
		next, err := applyEventsConfigPatch(cur, rawBody)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		if err := s.events.SetConfig(next); err != nil {
			writeErr(w, http.StatusInternalServerError, "lưu cấu hình EventBus thất bại: "+sanitizeEventSecretErr(err.Error(), next))
			return
		}
		saved := s.events.GetConfig()
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":     true,
			"config": toEventsConfigResponse(saved),
			"status": s.events.GetStatus(),
		})
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func sanitizeEventSecretErr(msg string, cfg config.EventsConfig) string {
	out := msg
	for _, sec := range []string{cfg.TelegramBotToken, cfg.WebhookSecret, cfg.HubSecret, cfg.MQTTPassword} {
		sec = strings.TrimSpace(sec)
		if sec != "" {
			out = strings.ReplaceAll(out, sec, "***")
		}
	}
	return out
}

// handleEventsSnapshot handles GET /api/events/snapshot?id=<event_id> (Viewer/Admin).
func (s *Server) handleEventsSnapshot(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	if id == "" {
		writeErr(w, http.StatusBadRequest, "id is required")
		return
	}
	if s.events == nil {
		writeErr(w, http.StatusServiceUnavailable, "event bus unavailable")
		return
	}
	jpg, ok := s.events.GetSnapshot(id)
	if !ok || len(jpg) == 0 {
		writeErr(w, http.StatusNotFound, "snapshot not found or evicted")
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "private, max-age=60")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(jpg)
}

// handleEventsList handles GET /api/events/list?device_id=&event_type=&limit=.
func (s *Server) handleEventsList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	devID := strings.TrimSpace(r.URL.Query().Get("device_id"))
	evType := strings.TrimSpace(r.URL.Query().Get("event_type"))
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 {
		limit = 50
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"events": s.events.ListEvents(devID, evType, limit),
		"status": s.events.GetStatus(),
	})
}

// handleEventsStream streams real-time AI/Alarm events over SSE (GET /api/events/stream).
func (s *Server) handleEventsStream(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	ch, unsub := s.events.Subscribe()
	defer unsub()

	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
			_, _ = fmt.Fprintf(w, ": keepalive\n\n")
			flusher.Flush()
		case ev, ok := <-ch:
			if !ok {
				return
			}
			b, err := json.Marshal(ev)
			if err != nil {
				continue
			}
			_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
			flusher.Flush()
		}
	}
}

// handleEventsPollNow triggers an immediate Event/Check poll across all Raysharp devices
// and reconciles supervised collectors against the current inventory.
func (s *Server) handleEventsPollNow(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	s.events.SyncInventory()
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	cursors := make(map[string]*raysharp.EventCheckCursor)
	count := s.events.PollOnce(ctx, cursors)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"emitted": count,
		"status":  s.events.GetStatus(),
	})
}

// ============================================================================
// Inbound Vendor Webhooks (HMAC Token + LAN/VPN/Inventory Guard)
// ============================================================================

// webhookToken derives a compact, unforgeable 128-bit hex HMAC-SHA256 tag bound
// to deviceID using the server's HMAC key (s.dlKey).
func (s *Server) webhookToken(deviceID string) string {
	mac := hmac.New(sha256.New, s.dlKey)
	_, _ = mac.Write([]byte("webhook|" + strings.TrimSpace(deviceID)))
	return hex.EncodeToString(mac.Sum(nil))[:32]
}

// validWebhookToken verifies ?device_id=<id>&token=<hmac> in constant time.
func (s *Server) validWebhookToken(r *http.Request) (string, bool) {
	q := r.URL.Query()
	devID := strings.TrimSpace(q.Get("device_id"))
	tok := strings.TrimSpace(q.Get("token"))
	if devID == "" || tok == "" {
		return "", false
	}
	want := s.webhookToken(devID)
	if !hmac.Equal([]byte(tok), []byte(want)) {
		return "", false
	}
	return devID, true
}

// authorizeVendorWebhook allows inbound camera webhooks carrying EITHER a valid
// HMAC ?device_id=...&token=... (NAT-safe) OR passing the LAN/VPN/inventory/auth
// guard. If a ?token= query parameter is supplied but invalid, it fails closed.
func (s *Server) authorizeVendorWebhook(r *http.Request) (tokenDeviceID string, ok bool) {
	if strings.TrimSpace(r.URL.Query().Get("token")) != "" {
		return s.validWebhookToken(r)
	}
	if s.authorizeRaysharpWebhook(r) {
		return "", true
	}
	return "", false
}

func (s *Server) resolveWebhookDevice(r *http.Request, tokenDeviceID, defaultVendor string) (devID, devName, vendor, host string) {
	remoteHost := clientIP(r)
	if s.inv != nil {
		if tokenDeviceID != "" {
			if d, ok := s.inv.Get(tokenDeviceID); ok {
				name := d.Name
				if name == "" {
					name = d.ID
				}
				v := string(d.Vendor)
				if v == "" {
					v = defaultVendor
				}
				h := d.Host
				if h == "" {
					h = remoteHost
				}
				return d.ID, name, v, h
			}
			return tokenDeviceID, tokenDeviceID, defaultVendor, remoteHost
		}
		if qID := strings.TrimSpace(r.URL.Query().Get("device_id")); qID != "" {
			if d, ok := s.inv.Get(qID); ok {
				name := d.Name
				if name == "" {
					name = d.ID
				}
				v := string(d.Vendor)
				if v == "" {
					v = defaultVendor
				}
				h := d.Host
				if h == "" {
					h = remoteHost
				}
				return d.ID, name, v, h
			}
		}
		if d, ok := s.inv.FindByHost(remoteHost, 0); ok {
			name := d.Name
			if name == "" {
				name = d.ID
			}
			v := string(d.Vendor)
			if v == "" {
				v = defaultVendor
			}
			return d.ID, name, v, d.Host
		}
	}
	if tokenDeviceID != "" {
		return tokenDeviceID, tokenDeviceID, defaultVendor, remoteHost
	}
	return remoteHost, remoteHost, defaultVendor, remoteHost
}

// handleRaysharpWebhook receives HTTP webhook pushes from Raysharp NVRs
// (/API/AlarmConfig/EventPush) and IPCs (/API/Event/Notification). Accepts both
// NAT-safe ?device_id=<id>&token=<hmac> and legacy LAN/VPN/inventory-IP auth.
func (s *Server) handleRaysharpWebhook(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost && r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	tokenDevID, authorized := s.authorizeVendorWebhook(r)
	if !authorized {
		writeErr(w, http.StatusForbidden, "forbidden: webhook restricted to valid token, local LAN, or configured camera hosts")
		return
	}
	remoteHost := clientIP(r)
	if tokenDevID != "" && s.inv != nil {
		if d, ok := s.inv.Get(tokenDevID); ok && strings.TrimSpace(d.Host) != "" {
			remoteHost = d.Host
		}
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 8<<20))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if len(bytes.TrimSpace(body)) == 0 {
		// Handle GET query-string notification webhooks (excluding auth params).
		qMap := make(map[string]any)
		for k, v := range r.URL.Query() {
			if k == "token" || k == "device_id" {
				continue
			}
			if len(v) > 0 {
				qMap[k] = v[0]
			}
		}
		body, _ = json.Marshal(qMap)
	}
	emitted, err := s.events.IngestRaysharpWebhook(remoteHost, body)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"ingested": len(emitted),
	})
}

// handleHikvisionWebhook handles POST /api/events/webhook/hikvision receiving
// ISAPI HttpHostNotification XML or multipart (XML + image/jpeg) payloads.
func (s *Server) handleHikvisionWebhook(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	tokenDevID, authorized := s.authorizeVendorWebhook(r)
	if !authorized {
		writeErr(w, http.StatusForbidden, "forbidden: webhook restricted to valid token, local LAN, or configured camera hosts")
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 8<<20))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	alerts, err := parseHikvisionWebhookPayload(r.Header.Get("Content-Type"), body)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}

	devID, devName, vendor, host := s.resolveWebhookDevice(r, tokenDevID, string(config.VendorHikvision))
	ingested := 0
	for _, a := range alerts {
		// Drop Hikvision videoloss inactive heartbeat keepalives cleanly.
		if strings.EqualFold(a.EventType, "videoloss") &&
			strings.EqualFold(a.EventState, "inactive") &&
			a.ActivePostCount == 0 {
			continue
		}
		ts := ""
		if !a.DateTime.IsZero() {
			ts = a.DateTime.UTC().Format(time.RFC3339)
		}
		summary := strings.TrimSpace(a.EventDescription)
		if summary == "" {
			summary = strings.TrimSpace(a.EventType)
		}
		ev := eventbus.Event{
			DeviceID:      devID,
			DeviceName:    devName,
			Vendor:        vendor,
			Host:          host,
			Channel:       a.ChannelID,
			EventType:     eventbus.NormalizeEventType(a.EventType),
			RawSubType:    a.EventType,
			State:         eventbus.NormalizeEventState(a.EventState),
			Source:        "webhook",
			Summary:       summary,
			Timestamp:     ts,
			SnapshotBytes: a.SnapshotJPEG,
			Metadata: map[string]any{
				"active_post_count": a.ActivePostCount,
			},
		}
		if s.events.Publish(ev) {
			ingested++
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"ingested": ingested,
	})
}

func parseHikvisionWebhookPayload(contentType string, body []byte) ([]isapi.AlertEvent, error) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return nil, errors.New("empty hikvision webhook body")
	}

	mediaType, params, _ := mime.ParseMediaType(contentType)
	if strings.HasPrefix(strings.ToLower(mediaType), "multipart/") {
		boundary := strings.TrimSpace(params["boundary"])
		if boundary != "" {
			// Handle Hikvision quirk where header advertises boundary=--boundary
			// while body lines use --boundary (not ----boundary).
			if strings.HasPrefix(boundary, "--") &&
				!bytes.HasPrefix(trimmed, []byte("--"+boundary)) &&
				bytes.HasPrefix(trimmed, []byte(boundary)) {
				boundary = strings.TrimPrefix(boundary, "--")
			}
			mr := multipart.NewReader(bytes.NewReader(body), boundary)
			var alerts []isapi.AlertEvent
			var looseJPEG []byte
			for {
				part, err := mr.NextPart()
				if err == io.EOF {
					break
				}
				if err != nil {
					if len(alerts) > 0 {
						break
					}
					return nil, fmt.Errorf("parse hikvision multipart: %w", err)
				}
				pBytes, rerr := io.ReadAll(io.LimitReader(part, 4<<20))
				_ = part.Close()
				if rerr != nil || len(pBytes) == 0 {
					continue
				}
				pct := strings.ToLower(part.Header.Get("Content-Type"))
				switch {
				case strings.Contains(pct, "image/jpeg") || strings.Contains(pct, "image/jpg") ||
					(len(pBytes) >= 3 && pBytes[0] == 0xFF && pBytes[1] == 0xD8 && pBytes[2] == 0xFF):
					if len(alerts) > 0 && len(alerts[len(alerts)-1].SnapshotJPEG) == 0 {
						alerts[len(alerts)-1].SnapshotJPEG = pBytes
					} else if len(looseJPEG) == 0 {
						looseJPEG = pBytes
					}
				case strings.Contains(pct, "xml") || bytes.Contains(pBytes, []byte("<EventNotificationAlert")):
					if ev, perr := isapi.ParseAlertXML(pBytes); perr == nil {
						if len(looseJPEG) > 0 && len(ev.SnapshotJPEG) == 0 {
							ev.SnapshotJPEG = looseJPEG
							looseJPEG = nil
						}
						alerts = append(alerts, ev)
					}
				}
			}
			if len(alerts) > 0 {
				return alerts, nil
			}
			return nil, errors.New("hikvision multipart webhook contained no EventNotificationAlert XML")
		}
	}

	ev, err := isapi.ParseAlertXML(trimmed)
	if err != nil {
		return nil, err
	}
	return []isapi.AlertEvent{ev}, nil
}

// handleUniviewWebhook handles POST /api/events/webhook/uniview receiving
// Uniview / Uniarch LAPI V1.0 JSON event notifications.
func (s *Server) handleUniviewWebhook(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	tokenDevID, authorized := s.authorizeVendorWebhook(r)
	if !authorized {
		writeErr(w, http.StatusForbidden, "forbidden: webhook restricted to valid token, local LAN, or configured camera hosts")
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 8<<20))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	alarms, err := uniview.ParseLAPIEventNotification(body)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}

	devID, devName, vendor, host := s.resolveWebhookDevice(r, tokenDevID, string(config.VendorUniview))
	ingested := 0
	for _, a := range alarms {
		ch := a.Channel
		if ch == 0 {
			ch = 1
		} else if ch < 0 {
			ch = 0
		}
		state := eventbus.StateStart
		if !a.Active {
			state = eventbus.StateEnd
		}
		evType := eventbus.NormalizeEventType(a.Type)
		if a.SubType != "" && (evType == eventbus.EventMotion || evType == "unknown") {
			subCanon := eventbus.NormalizeEventType(a.SubType)
			if eventbus.IsCanonicalEventType(subCanon) {
				evType = subCanon
			}
		}
		ts := ""
		if !a.Time.IsZero() {
			ts = a.Time.UTC().Format(time.RFC3339)
		}
		summary := strings.TrimSpace(a.Type)
		if a.SubType != "" {
			summary = fmt.Sprintf("%s (%s)", summary, a.SubType)
		}
		ev := eventbus.Event{
			DeviceID:    devID,
			DeviceName:  devName,
			Vendor:      vendor,
			Host:        host,
			Channel:     ch,
			EventType:   evType,
			SubType:     a.SubType,
			RawSubType:  a.Type,
			State:       state,
			Source:      "webhook",
			Summary:     summary,
			Timestamp:   ts,
			SnapshotB64: a.SnapshotB64,
			Metadata:    a.Raw,
		}
		if s.events.Publish(ev) {
			ingested++
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"ingested": ingested,
	})
}

// handleONVIFWebhook handles POST /api/events/webhook/onvif receiving inbound
// ONVIF WS-BaseNotification wsnt:Notify SOAP XML messages.
func (s *Server) handleONVIFWebhook(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	tokenDevID, authorized := s.authorizeVendorWebhook(r)
	if !authorized {
		writeErr(w, http.StatusForbidden, "forbidden: webhook restricted to valid token, local LAN, or configured camera hosts")
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	notifs, err := onvif.ParseNotificationMessages(body)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}

	devID, devName, vendor, host := s.resolveWebhookDevice(r, tokenDevID, string(config.VendorONVIF))
	ingested := 0
	for _, ne := range notifs {
		evType := strings.TrimSpace(ne.CanonicalType)
		if evType == "" {
			evType = eventbus.NormalizeEventType(ne.Topic)
		}
		if evType == "" || evType == "unknown" {
			evType = eventbus.NormalizeEventType(ne.RawTopic)
		}
		ts := ""
		if !ne.Time.IsZero() {
			ts = ne.Time.UTC().Format(time.RFC3339)
		}
		meta := map[string]any{}
		if ne.Topic != "" {
			meta["topic"] = ne.Topic
		}
		if ne.SourceName != "" {
			meta["source_name"] = ne.SourceName
			meta["source_value"] = ne.SourceValue
		}
		if ne.DataName != "" {
			meta["data_name"] = ne.DataName
			meta["data_value"] = ne.DataValue
		}
		if len(meta) == 0 {
			meta = nil
		}
		ev := eventbus.Event{
			DeviceID:   devID,
			DeviceName: devName,
			Vendor:     vendor,
			Host:       host,
			Channel:    ne.ChannelHint,
			EventType:  evType,
			RawSubType: ne.RawTopic,
			State:      eventbus.NormalizeEventState(ne.State),
			Source:     "webhook",
			Summary:    strings.TrimSpace(ne.Topic),
			Timestamp:  ts,
			Metadata:   meta,
		}
		if s.events.Publish(ev) {
			ingested++
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"ingested": ingested,
	})
}

// ============================================================================
// 1-Click Camera Webhook Provisioning (POST /api/events/provision)
// ============================================================================

func (s *Server) defaultCallbackPort(r *http.Request) int {
	if r != nil && strings.TrimSpace(r.Host) != "" {
		if _, pStr, err := net.SplitHostPort(strings.TrimSpace(r.Host)); err == nil {
			if p, err := strconv.Atoi(pStr); err == nil && p > 0 && p <= 65535 {
				return p
			}
		}
	}
	if addr := strings.TrimSpace(s.cfg.Server.Addr); addr != "" {
		if _, pStr, err := net.SplitHostPort(addr); err == nil {
			if p, err := strconv.Atoi(pStr); err == nil && p > 0 && p <= 65535 {
				return p
			}
		}
	}
	return 2028
}

func detectOutboundCallbackHost(targetHost string, r *http.Request) string {
	targetHost = strings.TrimSpace(targetHost)
	if targetHost != "" {
		if conn, err := net.DialTimeout("udp", net.JoinHostPort(targetHost, "80"), 500*time.Millisecond); err == nil {
			defer func() { _ = conn.Close() }()
			if ua, ok := conn.LocalAddr().(*net.UDPAddr); ok && ua.IP != nil && !ua.IP.IsUnspecified() {
				return ua.IP.String()
			}
		}
	}
	if r != nil && strings.TrimSpace(r.Host) != "" {
		h := strings.TrimSpace(r.Host)
		if sh, _, err := net.SplitHostPort(h); err == nil {
			h = sh
		}
		h = strings.Trim(h, "[]")
		if h != "" && !strings.EqualFold(h, "localhost") && h != "127.0.0.1" && h != "::1" {
			return h
		}
	}
	return ""
}

func resolveProvisionONVIFPort(d config.Device) int {
	switch d.Vendor {
	case config.VendorTPLink:
		if d.Port <= 0 || d.Port == 443 || d.Port == 80 {
			return tplink.DefaultONVIFPort
		}
		return d.Port
	case config.VendorDahua:
		if d.Port <= 0 || d.Port == 37777 || d.Port == 8888 {
			return onvif.DefaultPort
		}
		return d.Port
	case config.VendorTiandy:
		if d.Port <= 0 || d.Port == tiandy.DefaultSDKPort || d.Port == tiandy.FallbackSDKPort || d.Port == 554 {
			return onvif.DefaultPort
		}
		return d.Port
	case config.VendorXiongmai:
		if d.Port <= 0 || d.Port == xiongmai.DefaultSofiaPort {
			return 8899
		}
		return d.Port
	default:
		if d.Port > 0 {
			return d.Port
		}
		return onvif.DefaultPort
	}
}

func (s *Server) provisionCameraWebhook(ctx context.Context, d config.Device, callbackHost string, callbackPort int, protocol string) (mcp.EventProvisionResult, error) {
	callbackHost = strings.TrimSpace(callbackHost)
	if callbackHost == "" {
		return mcp.EventProvisionResult{}, fmt.Errorf("%w: callback_host is required", camera.ErrInvalidParam)
	}
	if callbackPort <= 0 || callbackPort > 65535 {
		callbackPort = 2028
	}
	protoUpper := "HTTP"
	scheme := "http"
	if strings.EqualFold(strings.TrimSpace(protocol), "HTTPS") {
		protoUpper = "HTTPS"
		scheme = "https"
	}

	tok := s.webhookToken(d.ID)
	q := url.Values{}
	q.Set("device_id", d.ID)
	q.Set("token", tok)

	var routePath string
	switch d.Vendor {
	case config.VendorHikvision:
		routePath = "/api/events/webhook/hikvision?" + q.Encode()
	case config.VendorUniview:
		routePath = "/api/events/webhook/uniview?" + q.Encode()
	case config.VendorRaysharp:
		routePath = "/api/events/webhook/raysharp?" + q.Encode()
	default:
		routePath = "/api/events/webhook/onvif?" + q.Encode()
	}
	fullURL := fmt.Sprintf("%s://%s:%d%s", scheme, callbackHost, callbackPort, routePath)

	timeout := s.reqTimeout(0)
	dialFn := s.dialContextForDevice(d, timeout)

	res := mcp.EventProvisionResult{
		OK:         true,
		ID:         d.ID,
		Vendor:     string(d.Vendor),
		WebhookURL: fullURL,
	}

	switch d.Vendor {
	case config.VendorHikvision:
		httpPort := d.Port
		if httpPort <= 0 || httpPort == hik8000.DefaultPort || httpPort == hik8000.DefaultTLSPort {
			httpPort = 80
		}
		cl := hik.DialWithDialer(d.Host, httpPort, httpPort == 443, d.Username, d.Password, timeout, dialFn)
		if err := cl.ConfigureHttpHost(ctx, callbackHost, callbackPort, routePath, protoUpper); err != nil {
			return mcp.EventProvisionResult{}, err
		}
		res.SubscriptionID = "1"
		res.Message = "Đã cấu hình Hikvision HttpHostNotification thành công"
		return res, nil

	case config.VendorUniview:
		port := d.Port
		if port <= 0 {
			port = config.DefaultPortForVendor(config.VendorUniview)
		}
		cl := uniview.New(d.Host, port, d.Username, d.Password, timeout)
		cl.SetDialContext(dialFn)
		defer func() { _ = cl.Close() }()
		subID, err := cl.SubscribeEventPush(ctx, callbackHost, callbackPort, routePath, 3600)
		if err != nil {
			return mcp.EventProvisionResult{}, err
		}
		res.SubscriptionID = subID
		res.Message = "Đã đăng ký Uniview LAPI Event Push thành công"
		return res, nil

	case config.VendorRaysharp:
		cl := raysharp.New(d.Host, d.Port, d.Username, d.Password, timeout)
		cl.SetDialContext(dialFn)
		defer func() { _ = cl.Close() }()
		if err := cl.ConfigureEventPush(ctx, true, callbackHost, callbackPort, routePath); err != nil {
			return mcp.EventProvisionResult{}, err
		}
		res.Message = "Đã cấu hình Raysharp EventPush webhook thành công"
		return res, nil

	default:
		port := resolveProvisionONVIFPort(d)
		cl := onvif.New(d.Host, port, d.Username, d.Password, timeout)
		cl.SetDialContext(dialFn)
		defer func() { _ = cl.Close() }()
		subRef, term, err := cl.SubscribeBaseNotification(ctx, fullURL, "PT3600S")
		if err != nil {
			return mcp.EventProvisionResult{}, err
		}
		res.SubscriptionID = subRef
		if !term.IsZero() {
			res.Termination = term.UTC().Format(time.RFC3339)
		}
		res.Message = "Đã đăng ký ONVIF WS-BaseNotification push thành công"
		return res, nil
	}
}

func (s *Server) provisionCameraWebhookMCP(ctx context.Context, deviceID, callbackHost string, callbackPort int, protocol string) (mcp.EventProvisionResult, error) {
	d, ok := s.inv.Get(strings.TrimSpace(deviceID))
	if !ok {
		return mcp.EventProvisionResult{}, fmt.Errorf("không tìm thấy camera %q", deviceID)
	}
	if strings.TrimSpace(callbackHost) == "" {
		callbackHost = detectOutboundCallbackHost(d.Host, nil)
	}
	if callbackPort <= 0 {
		callbackPort = s.defaultCallbackPort(nil)
	}
	return s.provisionCameraWebhook(ctx, d, callbackHost, callbackPort, protocol)
}

// handleEventsProvision handles POST /api/events/provision (Admin only).
func (s *Server) handleEventsProvision(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req struct {
		ID             string `json:"id"`
		CallbackHost   string `json:"callback_host"`
		CallbackHostCC string `json:"callbackHost"`
		CallbackPort   int    `json:"callback_port"`
		CallbackPortCC int    `json:"callbackPort"`
		Protocol       string `json:"protocol"`
		TimeoutSeconds int    `json:"timeoutSeconds"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	id := strings.TrimSpace(req.ID)
	if id == "" {
		writeErr(w, http.StatusBadRequest, "id is required")
		return
	}
	d, ok := s.inv.Get(id)
	if !ok {
		writeErr(w, http.StatusNotFound, fmt.Sprintf("không tìm thấy camera %q", id))
		return
	}

	cbHost := strings.TrimSpace(req.CallbackHost)
	if cbHost == "" {
		cbHost = strings.TrimSpace(req.CallbackHostCC)
	}
	if cbHost == "" {
		cbHost = detectOutboundCallbackHost(d.Host, r)
	}
	if cbHost == "" {
		writeErr(w, http.StatusBadRequest, "callback_host is required")
		return
	}

	cbPort := req.CallbackPort
	if cbPort <= 0 {
		cbPort = req.CallbackPortCC
	}
	if cbPort <= 0 {
		cbPort = s.defaultCallbackPort(r)
	}

	ctx, cancel := context.WithTimeout(r.Context(), s.reqTimeout(req.TimeoutSeconds))
	defer cancel()

	res, err := s.provisionCameraWebhook(ctx, d, cbHost, cbPort, req.Protocol)
	if err != nil {
		writeCameraAIErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// ============================================================================
// Synchronous Sink Connectivity Test (POST /api/events/test-sink)
// ============================================================================

func decryptRuntimeSecret(raw string) string {
	s := strings.TrimSpace(raw)
	if strings.HasPrefix(s, "enc:") {
		if pt, err := config.Decrypt(s); err == nil {
			return strings.TrimSpace(pt)
		}
		return ""
	}
	return s
}

// handleEventsTestSink handles POST /api/events/test-sink (Admin only).
// Sends one synthetic test event synchronously through the chosen configured
// sink ("telegram", "webhook", or "mqtt") and returns {"ok": bool, "error": string}.
func (s *Server) handleEventsTestSink(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req struct {
		Sink      string `json:"sink"`
		ProfileID string `json:"profile_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	sink := strings.ToLower(strings.TrimSpace(req.Sink))
	if sink != "telegram" && sink != "webhook" && sink != "mqtt" {
		writeErr(w, http.StatusBadRequest, "sink must be 'telegram', 'webhook', or 'mqtt'")
		return
	}

	cfg := s.events.GetConfig()
	now := time.Now().UTC()
	testEv := eventbus.Event{
		ID:         "test_" + generateIngestEventID(),
		BoxID:      cfg.BoxID,
		DeviceID:   "kspcam-test",
		DeviceName: "Kiểm thử kết nối kspcam",
		Vendor:     "system",
		Host:       "127.0.0.1",
		Channel:    1,
		EventType:  eventbus.EventMotion,
		State:      eventbus.StatePulse,
		Source:     "test",
		Summary:    "Sự kiện kiểm thử kết nối từ kspcam EventBus V2",
		Timestamp:  now.Format(time.RFC3339),
		ReceivedAt: now,
	}

	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	switch sink {
	case "telegram":
		if err := s.sendTestTelegram(ctx, cfg, testEv); err != nil {
			writeJSON(w, http.StatusOK, map[string]any{
				"ok":    false,
				"error": sanitizeEventSecretErr(err.Error(), cfg),
			})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":      true,
			"error":   "",
			"message": "Đã gửi tin nhắn kiểm thử tới Telegram thành công",
		})

	case "webhook":
		if err := s.sendTestWebhook(ctx, cfg, testEv); err != nil {
			writeJSON(w, http.StatusOK, map[string]any{
				"ok":    false,
				"error": sanitizeEventSecretErr(err.Error(), cfg),
			})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":      true,
			"error":   "",
			"message": "Đã gửi sự kiện kiểm thử tới Outbound Webhook thành công",
		})

	case "mqtt":
		w.Header().Set("Cache-Control", "no-store")
		if s.mqttRelay == nil {
			writeJSON(w, http.StatusOK, map[string]any{
				"ok":    false,
				"error": "MQTT Relay chưa sẵn sàng",
			})
			return
		}
		targetProfile, err := s.resolveMQTTTestSinkProfile(req.ProfileID, cfg)
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]any{
				"ok":    false,
				"error": err.Error(),
			})
			return
		}
		res := s.mqttRelay.TestProfile(ctx, targetProfile)
		res.Error = sanitizeMQTTSecretErr(res.Error, targetProfile)
		res.PayloadPreview = sanitizeMQTTSecretErr(res.PayloadPreview, targetProfile)
		resp := map[string]any{
			"ok":                        res.OK,
			"error":                     res.Error,
			"profile_id":                targetProfile.ID,
			"connect_ms":                res.ConnectMS,
			"publish_ms":                res.PublishMS,
			"resolved_client_id_masked": res.ResolvedClientIDMasked,
			"resolved_topic":            res.ResolvedTopic,
			"scalar_topic":              res.ScalarTopic,
			"payload_preview":           res.PayloadPreview,
			"payload_bytes":             res.PayloadBytes,
		}
		if res.OK {
			resp["message"] = fmt.Sprintf("Đã gửi sự kiện kiểm thử tới MQTT (%s) thành công", targetProfile.ID)
		}
		writeJSON(w, http.StatusOK, resp)
	}
}

func (s *Server) sendTestTelegram(ctx context.Context, cfg config.EventsConfig, ev eventbus.Event) error {
	token := decryptRuntimeSecret(cfg.TelegramBotToken)
	chatID := strings.TrimSpace(cfg.TelegramChatID)
	if token == "" || chatID == "" {
		return errors.New("chưa cấu hình Telegram Bot Token hoặc Chat ID")
	}
	baseURL := strings.TrimRight(strings.TrimSpace(s.telegramTestAPIBase), "/")
	if baseURL == "" {
		baseURL = defaultTelegramBaseURL
	}
	text := fmt.Sprintf("<b>[TEST]</b> %s\n%s\n<i>%s • %s</i>",
		html.EscapeString(ev.DeviceName),
		html.EscapeString(ev.Summary),
		html.EscapeString(ev.BoxID),
		html.EscapeString(ev.Timestamp),
	)
	payload, err := json.Marshal(map[string]any{
		"chat_id":    chatID,
		"text":       text,
		"parse_mode": "HTML",
	})
	if err != nil {
		return err
	}
	endpoint := fmt.Sprintf("%s/bot%s/sendMessage", baseURL, token)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return errors.New("không thể khởi tạo yêu cầu Telegram")
	}
	req.Header.Set("Content-Type", "application/json")

	cl := &http.Client{Timeout: 10 * time.Second}
	resp, err := cl.Do(req)
	if err != nil {
		return fmt.Errorf("kết nối Telegram thất bại: %s", strings.ReplaceAll(err.Error(), token, "***"))
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))

	var tgResp struct {
		OK          bool   `json:"ok"`
		Description string `json:"description"`
	}
	_ = json.Unmarshal(respBody, &tgResp)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || (len(respBody) > 0 && !tgResp.OK) {
		desc := strings.TrimSpace(tgResp.Description)
		if desc == "" {
			desc = fmt.Sprintf("HTTP %d", resp.StatusCode)
		}
		return fmt.Errorf("Telegram từ chối (%s)", desc)
	}
	return nil
}

func (s *Server) sendTestWebhook(ctx context.Context, cfg config.EventsConfig, ev eventbus.Event) error {
	targetURL := strings.TrimSpace(cfg.WebhookURL)
	if targetURL == "" {
		return errors.New("chưa cấu hình Webhook URL")
	}
	body, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	timeoutSec := cfg.WebhookTimeoutSec
	if timeoutSec <= 0 {
		timeoutSec = 5
	}
	reqCtx, cancel := context.WithTimeout(ctx, time.Duration(timeoutSec)*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, targetURL, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("Webhook URL không hợp lệ: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "kspcam-eventbus/2")
	req.Header.Set("X-Kspcam-Event-ID", ev.ID)
	req.Header.Set("X-Kspcam-Event-Type", ev.EventType)
	if secret := decryptRuntimeSecret(cfg.WebhookSecret); secret != "" {
		mac := hmac.New(sha256.New, []byte(secret))
		_, _ = mac.Write(body)
		req.Header.Set("X-Kspcam-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	}

	cl := &http.Client{Timeout: time.Duration(timeoutSec) * time.Second}
	resp, err := cl.Do(req)
	if err != nil {
		return fmt.Errorf("gửi Webhook thất bại: %v", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("Webhook trả về HTTP %d", resp.StatusCode)
	}
	return nil
}

// ============================================================================
// AI Edge Sidecar Event Ingest (POST /api/events/ingest)
// ============================================================================

func generateIngestEventID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err == nil {
		return "ev_" + hex.EncodeToString(b[:])
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("ingest|%d", time.Now().UTC().UnixNano())))
	return "ev_" + hex.EncodeToString(sum[:8])
}

// handleEventsIngest accepts vendor-agnostic normalized AI/alarm events from
// local or authenticated AI sidecars (e.g. inut-ai-edge) via POST
// /api/events/ingest and publishes them straight onto the Event Bus (SSE,
// REST /api/events/list, MQTT, and inut-bida-hub).
//
// Accepts either a single eventbus.Event JSON object or a batch envelope
// {"events": [ ... ]}.
func (s *Server) handleEventsIngest(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")

	if status, msg := s.authorizeEventsIngest(r); status != 0 {
		writeErr(w, status, msg)
		return
	}
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if s.events == nil {
		writeErr(w, http.StatusServiceUnavailable, "event bus unavailable")
		return
	}

	rawBody, err := io.ReadAll(r.Body)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeErr(w, http.StatusRequestEntityTooLarge, "request body too large")
			return
		}
		writeErr(w, http.StatusBadRequest, "failed to read request body: "+err.Error())
		return
	}

	trimmed := bytes.TrimSpace(rawBody)
	if len(trimmed) == 0 {
		writeErr(w, http.StatusBadRequest, "empty request body")
		return
	}

	var probe map[string]json.RawMessage
	probeDec := json.NewDecoder(bytes.NewReader(trimmed))
	if err := probeDec.Decode(&probe); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if probe == nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON: expected JSON object")
		return
	}
	var trailing any
	if err := probeDec.Decode(&trailing); err != io.EOF {
		writeErr(w, http.StatusBadRequest, "invalid JSON: unexpected trailing data")
		return
	}

	var events []eventbus.Event
	_, isBatch := probe["events"]
	if isBatch {
		var batch struct {
			Events []eventbus.Event `json:"events"`
		}
		dec := json.NewDecoder(bytes.NewReader(trimmed))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&batch); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid JSON batch: "+err.Error())
			return
		}
		if len(batch.Events) == 0 {
			writeErr(w, http.StatusBadRequest, "events must not be empty")
			return
		}
		if len(batch.Events) > maxEventsIngestBatch {
			writeErr(w, http.StatusBadRequest, fmt.Sprintf("too many events in batch (max %d)", maxEventsIngestBatch))
			return
		}
		events = batch.Events
	} else {
		var ev eventbus.Event
		dec := json.NewDecoder(bytes.NewReader(trimmed))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&ev); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid JSON event: "+err.Error())
			return
		}
		events = []eventbus.Event{ev}
	}

	now := time.Now().UTC()
	defaultTS := now.Format(time.RFC3339)

	for i := range events {
		ev := &events[i]
		ev.ID = strings.TrimSpace(ev.ID)
		ev.BoxID = strings.TrimSpace(ev.BoxID)
		ev.DeviceID = strings.TrimSpace(ev.DeviceID)
		ev.DeviceName = strings.TrimSpace(ev.DeviceName)
		ev.Vendor = strings.TrimSpace(ev.Vendor)
		ev.Host = strings.TrimSpace(ev.Host)
		ev.ChannelKey = strings.TrimSpace(ev.ChannelKey)
		ev.ChannelName = strings.TrimSpace(ev.ChannelName)
		ev.EventType = strings.TrimSpace(ev.EventType)
		ev.RawSubType = strings.TrimSpace(ev.RawSubType)
		ev.Source = strings.TrimSpace(ev.Source)
		ev.Timestamp = strings.TrimSpace(ev.Timestamp)

		prefix := ""
		if isBatch {
			prefix = fmt.Sprintf("events[%d]: ", i)
		}
		if ev.DeviceID == "" {
			writeErr(w, http.StatusBadRequest, prefix+"device_id is required")
			return
		}
		if ev.EventType == "" {
			writeErr(w, http.StatusBadRequest, prefix+"event_type is required")
			return
		}
		if ev.Channel < 0 {
			writeErr(w, http.StatusBadRequest, prefix+"channel must be >= 0")
			return
		}

		if ev.Source == "" {
			ev.Source = "inut-ai-edge"
		}
		if ev.Vendor == "" {
			ev.Vendor = "ai-edge"
		}
		if ev.Timestamp == "" {
			ev.Timestamp = defaultTS
		}
		if ev.ID == "" {
			ev.ID = generateIngestEventID()
		}
		if s.inv != nil {
			if d, ok := s.inv.Get(ev.DeviceID); ok {
				if ev.DeviceName == "" && d.Name != "" {
					ev.DeviceName = d.Name
				}
				if ev.Host == "" && d.Host != "" {
					ev.Host = d.Host
				}
			}
		}
	}

	ids := make([]string, 0, len(events))
	for _, ev := range events {
		if s.events.Publish(ev) {
			ids = append(ids, ev.ID)
		}
	}

	resp := map[string]any{
		"ok":       true,
		"accepted": len(ids),
		"ids":      ids,
	}
	if dup := len(events) - len(ids); dup > 0 {
		resp["deduplicated"] = dup
	}
	writeJSON(w, http.StatusOK, resp)
}
