package mcp

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/eventbus"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/mqttrelay"
)

// MQTTRelayService is the decoupled backend interface bound to the MCP server
// via (*Server).SetMQTTRelay by the HTTP server layer. Keeping this interface
// in internal/mcp avoids circular imports with internal/server.
type MQTTRelayService interface {
	GetConfig() config.MQTTConfig
	UpdateConfig(fn func(cur config.MQTTConfig) (config.MQTTConfig, error)) (config.MQTTConfig, error)
	Statuses() []mqttrelay.ProfileStatus
	ProfileStatus(id string) (mqttrelay.ProfileStatus, bool)
	ConnectedCount() (connected, total int)
	TestProfile(ctx context.Context, p config.MQTTProfile) mqttrelay.TestResult
	PreviewEvent(p config.MQTTProfile, ev eventbus.Event, dev *config.Device) mqttrelay.PreviewResult
	RecentMessages(profileID string, limit int) []mqttrelay.RecentMessage
	PublishManual(ctx context.Context, profileID, topic string, payload []byte, qos byte, retain bool) error
}

type mcpMQTTCommandView struct {
	Enabled        bool     `json:"enabled"`
	TopicPrefix    string   `json:"topic_prefix,omitempty"`
	AllowedActions []string `json:"allowed_actions,omitempty"`
	HMACSecret     string   `json:"hmac_secret"`
	HMACSecretSet  bool     `json:"hmac_secret_set"`
	MaxAgeSec      int      `json:"max_age_sec"`
}

type mcpMQTTProfileView struct {
	config.MQTTProfile
	ClientIDPrefix    string                  `json:"client_id_prefix"`
	Password          string                  `json:"password"`
	APISecret         string                  `json:"api_secret"`
	Commands          mcpMQTTCommandView      `json:"commands"`
	PasswordSet       bool                    `json:"password_set"`
	ClientIDPrefixSet bool                    `json:"client_id_prefix_set"`
	APISecretSet      bool                    `json:"api_secret_set"`
	HMACSecretSet     bool                    `json:"hmac_secret_set"`
	Status            mqttrelay.ProfileStatus `json:"status"`
}

func maskMCPMQTTProfile(p config.MQTTProfile, st mqttrelay.ProfileStatus) mcpMQTTProfileView {
	cp := config.CloneMQTTProfile(p)
	passSet := strings.TrimSpace(cp.Password) != ""
	prefixSet := strings.TrimSpace(cp.ClientIDPrefix) != ""
	apiSecSet := strings.TrimSpace(cp.APISecret) != ""
	hmacSet := strings.TrimSpace(cp.Commands.HMACSecret) != ""

	cmdView := mcpMQTTCommandView{
		Enabled:        cp.Commands.Enabled,
		TopicPrefix:    cp.Commands.TopicPrefix,
		AllowedActions: append([]string(nil), cp.Commands.AllowedActions...),
		HMACSecret:     "",
		HMACSecretSet:  hmacSet,
		MaxAgeSec:      cp.Commands.MaxAgeSec,
	}

	// Scrub embedded copy as defense-in-depth.
	cp.Password = ""
	cp.ClientIDPrefix = ""
	cp.APISecret = ""
	cp.Commands.HMACSecret = ""

	return mcpMQTTProfileView{
		MQTTProfile:       cp,
		ClientIDPrefix:    "",
		Password:          "",
		APISecret:         "",
		Commands:          cmdView,
		PasswordSet:       passSet,
		ClientIDPrefixSet: prefixSet,
		APISecretSet:      apiSecSet,
		HMACSecretSet:     hmacSet,
		Status:            st,
	}
}

func mergeMCPMQTTSecret(submitted, existing string, clearFlag bool) string {
	if clearFlag {
		return ""
	}
	s := strings.TrimSpace(submitted)
	if s == "" || s == "***" {
		return existing
	}
	return s
}

func sanitizeMCPMQTTSecretErr(msg string, profiles ...config.MQTTProfile) string {
	out := msg
	for _, p := range profiles {
		for _, raw := range []string{p.Password, p.ClientIDPrefix, p.APISecret, p.Commands.HMACSecret} {
			raw = strings.TrimSpace(raw)
			if raw == "" {
				continue
			}
			if len(raw) >= 3 {
				out = strings.ReplaceAll(out, raw, "***")
			}
			if strings.HasPrefix(raw, "enc:") {
				if pt, err := config.Decrypt(raw); err == nil {
					pt = strings.TrimSpace(pt)
					if len(pt) >= 3 {
						out = strings.ReplaceAll(out, pt, "***")
					}
				}
			}
		}
	}
	return out
}

func slugifyMCPMQTTProfileID(name string) string {
	var b strings.Builder
	prevUnder := false
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' {
			b.WriteRune(r)
			prevUnder = false
		} else if !prevUnder && b.Len() > 0 {
			b.WriteByte('_')
			prevUnder = true
		}
		if b.Len() >= 32 {
			break
		}
	}
	slug := strings.Trim(b.String(), "_-")
	if slug != "" {
		return slug
	}
	var rnd [2]byte
	_, _ = rand.Read(rnd[:])
	return "broker_" + hex.EncodeToString(rnd[:])
}

func validateMCPMQTTProfileID(id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return errors.New("profile id is required")
	}
	if strings.EqualFold(id, "legacy-default") {
		return errors.New("profile id 'legacy-default' is reserved")
	}
	if len(id) > 64 {
		return errors.New("profile id must be <= 64 characters")
	}
	if strings.Contains(id, "..") || strings.ContainsAny(id, "/\\+#\x00 \t\r\n") {
		return errors.New("profile id contains forbidden characters")
	}
	return nil
}

func applyMCPMQTTPresetTemplate(preset string) config.MQTTProfile {
	switch strings.ToLower(strings.TrimSpace(preset)) {
	case "inut_industrial", "inut_industrial_wss", "inut_industrial_tcp":
		return config.MQTTProfile{
			Enabled:              true,
			Preset:               "inut_industrial",
			AuthMode:             "client_id_prefix",
			UseProxy:             "never",
			KeepAliveSec:         25,
			PingTimeoutSec:       8,
			WriteTimeoutSec:      5,
			ConnectTimeoutSec:    5,
			QoS:                  1,
			LWTEnabled:           true,
			HeartbeatIntervalSec: 60,
			TopicPrefix:          "inut/cam",
			TopicTemplate:        "{prefix}/{site}/{box_id}/{device_id}/{canonical_type}",
			PayloadPreset:        "industrial_flat",
			EmitScalarState:      true,
			SnapshotPolicy:       "url_only",
			MaxSnapshotKB:        32,
			RAMQueueSize:         128,
			SpoolEnabled:         true,
			SpoolMaxKB:           2048,
			SpoolTTLSec:          900,
			DrainRatePerSec:      10,
		}
	case "local_redbida":
		return config.MQTTProfile{
			Enabled:              true,
			Preset:               "local_redbida",
			BrokerURL:            "tcp://127.0.0.1:12369",
			AuthMode:             "none",
			UseProxy:             "never",
			KeepAliveSec:         25,
			PingTimeoutSec:       8,
			WriteTimeoutSec:      5,
			ConnectTimeoutSec:    5,
			QoS:                  0,
			LWTEnabled:           false,
			HeartbeatIntervalSec: 60,
			TopicPrefix:          "kspcam/events",
			TopicTemplate:        "{prefix}/{box_id}/{device_id}/ch{channel}/{event_type}",
			PayloadPreset:        "kspcam_v2",
			SnapshotPolicy:       "url_only",
			MaxSnapshotKB:        32,
			RAMQueueSize:         128,
			SpoolEnabled:         false,
		}
	default:
		return config.MQTTProfile{
			Enabled: true,
			Preset:  "custom",
		}
	}
}

func hydrateDraftMQTTSecrets(draft config.MQTTProfile, cur config.MQTTConfig, lookupID string) config.MQTTProfile {
	id := strings.TrimSpace(lookupID)
	if id == "" {
		id = strings.TrimSpace(draft.ID)
	}
	if id != "" {
		for _, stored := range cur.Profiles {
			if stored.ID == id {
				draft.Password = mergeMCPMQTTSecret(draft.Password, stored.Password, false)
				draft.ClientIDPrefix = mergeMCPMQTTSecret(draft.ClientIDPrefix, stored.ClientIDPrefix, false)
				draft.APISecret = mergeMCPMQTTSecret(draft.APISecret, stored.APISecret, false)
				draft.Commands.HMACSecret = mergeMCPMQTTSecret(draft.Commands.HMACSecret, stored.Commands.HMACSecret, false)
				break
			}
		}
	}
	if strings.TrimSpace(draft.ID) == "" {
		draft.ID = "draft"
	}
	return draft
}

func registerMQTTTools(r *Registry, srv *Server) {
	// 1. kspcam_mqtt_status
	r.Register(Tool{
		Name:        "kspcam_mqtt_status",
		Description: "Get live Multi-Broker MQTT Relay Station health: master enabled state, site slug, connected/total broker count, and per-profile RTT (ms), sent/failed/dropped counters, RAM+Disk spool depth, reconnects, last error, and 2-way command counts.",
		InputSchema: ToolInputSchema{
			Type:       "object",
			Properties: map[string]any{},
		},
	}, func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
		relay := srv.MQTTRelay()
		if relay == nil {
			return NewErrorResult("mqtt relay not bound"), errors.New("mqtt relay not bound")
		}
		cfg := relay.GetConfig()
		conn, total := relay.ConnectedCount()
		statuses := relay.Statuses()
		if statuses == nil {
			statuses = []mqttrelay.ProfileStatus{}
		}
		return NewJSONResult(map[string]any{
			"enabled":   cfg.Enabled,
			"site":      cfg.Site,
			"spool_dir": cfg.SpoolDir,
			"connected": conn,
			"total":     total,
			"profiles":  statuses,
		})
	})

	// 2. kspcam_mqtt_profiles
	r.Register(Tool{
		Name:        "kspcam_mqtt_profiles",
		Description: "Manage Multi-Broker MQTT Relay profiles (list, upsert with optional quick-add preset, toggle, or delete) and optional top-level relay settings (relay_enabled, site, spool_dir). All secrets (password, client_id_prefix, api_secret, hmac_secret) are always masked in output and preserved when omitted or '***'.",
		InputSchema: ToolInputSchema{
			Type: "object",
			Properties: map[string]any{
				"action": map[string]any{
					"type":        "string",
					"enum":        []string{"list", "upsert", "delete", "toggle"},
					"description": "Operation: 'list' (default), 'upsert', 'delete', or 'toggle'",
				},
				"id": map[string]any{
					"type":        "string",
					"description": "Profile ID (required for 'delete' and 'toggle'; optional override for 'upsert')",
				},
				"preset": map[string]any{
					"type":        "string",
					"enum":        []string{"inut_industrial", "inut_industrial_wss", "inut_industrial_tcp", "local_redbida", "custom"},
					"description": "Optional quick-add preset defaults applied before profile fields on 'upsert'",
				},
				"enabled": map[string]any{
					"type":        "boolean",
					"description": "Explicit enabled state for 'toggle' (if omitted, flips current state)",
				},
				"relay_enabled": map[string]any{
					"type":        "boolean",
					"description": "Optional master MQTT Relay ON/OFF toggle updated alongside 'upsert'/'toggle'",
				},
				"site": map[string]any{
					"type":        "string",
					"description": "Optional global {site} slug updated alongside 'upsert'/'toggle'",
				},
				"spool_dir": map[string]any{
					"type":        "string",
					"description": "Optional global spool directory updated alongside 'upsert'/'toggle'",
				},
				"profile": map[string]any{
					"type":        "object",
					"description": "MQTTProfile object for 'upsert' (snake_case fields: id, name, enabled, broker_url, auth_mode, client_id_prefix, username, password, station_name, api_secret, qos, topic_prefix, topic_template, payload_preset, emit_scalar_state, snapshot_policy, spool_enabled, routes, commands, etc.)",
				},
				"clear_password":         map[string]any{"type": "boolean", "description": "Explicitly clear stored broker password"},
				"clear_client_id_prefix": map[string]any{"type": "boolean", "description": "Explicitly clear stored client_id_prefix"},
				"clear_api_secret":       map[string]any{"type": "boolean", "description": "Explicitly clear stored dc_otp api_secret"},
				"clear_hmac_secret":      map[string]any{"type": "boolean", "description": "Explicitly clear stored command hmac_secret"},
			},
		},
	}, func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
		relay := srv.MQTTRelay()
		if relay == nil {
			return NewErrorResult("mqtt relay not bound"), errors.New("mqtt relay not bound")
		}
		var req struct {
			Action              string          `json:"action"`
			ID                  string          `json:"id"`
			Preset              string          `json:"preset"`
			Enabled             *bool           `json:"enabled"`
			RelayEnabled        *bool           `json:"relay_enabled"`
			Site                *string         `json:"site"`
			SpoolDir            *string         `json:"spool_dir"`
			Profile             json.RawMessage `json:"profile"`
			ClearPassword       bool            `json:"clear_password"`
			ClearClientIDPrefix bool            `json:"clear_client_id_prefix"`
			ClearAPISecret      bool            `json:"clear_api_secret"`
			ClearHMACSecret     bool            `json:"clear_hmac_secret"`
		}
		if len(bytes.TrimSpace(args)) > 0 {
			if err := json.Unmarshal(args, &req); err != nil {
				return NewErrorResult("invalid arguments: " + err.Error()), err
			}
		}

		action := strings.ToLower(strings.TrimSpace(req.Action))
		if action == "" {
			action = "list"
		}

		switch action {
		case "list":
			cfg := relay.GetConfig()
			statusMap := make(map[string]mqttrelay.ProfileStatus)
			for _, st := range relay.Statuses() {
				statusMap[st.ID] = st
			}
			views := make([]mcpMQTTProfileView, 0, len(cfg.Profiles))
			for _, p := range cfg.Profiles {
				views = append(views, maskMCPMQTTProfile(p, statusMap[p.ID]))
			}
			return NewJSONResult(map[string]any{
				"enabled":   cfg.Enabled,
				"site":      cfg.Site,
				"spool_dir": cfg.SpoolDir,
				"profiles":  views,
			})

		case "upsert":
			if len(bytes.TrimSpace(req.Profile)) == 0 || bytes.Equal(bytes.TrimSpace(req.Profile), []byte("null")) {
				return NewErrorResult("profile object is required for action 'upsert'"), errors.New("profile is required")
			}
			presetName := strings.TrimSpace(req.Preset)
			var probePreset struct {
				Preset string `json:"preset"`
			}
			_ = json.Unmarshal(req.Profile, &probePreset)
			if presetName == "" {
				presetName = probePreset.Preset
			}
			incoming := applyMCPMQTTPresetTemplate(presetName)
			if err := json.Unmarshal(req.Profile, &incoming); err != nil {
				return NewErrorResult("invalid profile JSON: " + err.Error()), err
			}
			if strings.TrimSpace(incoming.ID) == "" && strings.TrimSpace(req.ID) != "" {
				incoming.ID = strings.TrimSpace(req.ID)
			}
			if strings.TrimSpace(incoming.ID) == "" {
				incoming.ID = slugifyMCPMQTTProfileID(incoming.Name)
			}
			incoming.ID = strings.TrimSpace(incoming.ID)
			if err := validateMCPMQTTProfileID(incoming.ID); err != nil {
				return NewErrorResult(err.Error()), err
			}

			var savedProfile config.MQTTProfile
			updatedCfg, err := relay.UpdateConfig(func(cur config.MQTTConfig) (config.MQTTConfig, error) {
				next := config.CloneMQTTConfig(cur)
				if req.RelayEnabled != nil {
					next.Enabled = *req.RelayEnabled
				}
				if req.Site != nil {
					next.Site = strings.TrimSpace(*req.Site)
				}
				if req.SpoolDir != nil {
					sd := strings.TrimSpace(*req.SpoolDir)
					if sd == "" {
						sd = "/var/lib/kspcam/mqtt-spool"
					}
					next.SpoolDir = sd
				}

				idx := -1
				for i := range next.Profiles {
					if next.Profiles[i].ID == incoming.ID {
						idx = i
						break
					}
				}
				merged := config.CloneMQTTProfile(incoming)
				if idx >= 0 {
					ex := next.Profiles[idx]
					merged.Password = mergeMCPMQTTSecret(merged.Password, ex.Password, req.ClearPassword)
					merged.ClientIDPrefix = mergeMCPMQTTSecret(merged.ClientIDPrefix, ex.ClientIDPrefix, req.ClearClientIDPrefix)
					merged.APISecret = mergeMCPMQTTSecret(merged.APISecret, ex.APISecret, req.ClearAPISecret)
					merged.Commands.HMACSecret = mergeMCPMQTTSecret(merged.Commands.HMACSecret, ex.Commands.HMACSecret, req.ClearHMACSecret)
				} else {
					if len(next.Profiles) >= 16 {
						return cur, errors.New("maximum of 16 MQTT broker profiles reached")
					}
					merged.Password = mergeMCPMQTTSecret(merged.Password, "", req.ClearPassword)
					merged.ClientIDPrefix = mergeMCPMQTTSecret(merged.ClientIDPrefix, "", req.ClearClientIDPrefix)
					merged.APISecret = mergeMCPMQTTSecret(merged.APISecret, "", req.ClearAPISecret)
					merged.Commands.HMACSecret = mergeMCPMQTTSecret(merged.Commands.HMACSecret, "", req.ClearHMACSecret)
				}
				config.ApplyMQTTProfileDefaults(&merged)
				if err := mqttrelay.ValidateProfile(merged); err != nil {
					return cur, err
				}
				if idx >= 0 {
					next.Profiles[idx] = merged
				} else {
					next.Profiles = append(next.Profiles, merged)
				}
				savedProfile = merged
				return next, nil
			})
			if err != nil {
				safeErr := sanitizeMCPMQTTSecretErr(err.Error(), incoming, savedProfile)
				return NewErrorResult(safeErr), errors.New(safeErr)
			}
			st, _ := relay.ProfileStatus(savedProfile.ID)
			return NewJSONResult(map[string]any{
				"ok":        true,
				"enabled":   updatedCfg.Enabled,
				"site":      updatedCfg.Site,
				"spool_dir": updatedCfg.SpoolDir,
				"profile":   maskMCPMQTTProfile(savedProfile, st),
				"status":    st,
			})

		case "toggle":
			id := strings.TrimSpace(req.ID)
			if id == "" {
				return NewErrorResult("id is required for action 'toggle'"), errors.New("id is required")
			}
			var toggled config.MQTTProfile
			updatedCfg, err := relay.UpdateConfig(func(cur config.MQTTConfig) (config.MQTTConfig, error) {
				next := config.CloneMQTTConfig(cur)
				if req.RelayEnabled != nil {
					next.Enabled = *req.RelayEnabled
				}
				found := false
				for i := range next.Profiles {
					if next.Profiles[i].ID == id {
						if req.Enabled != nil {
							next.Profiles[i].Enabled = *req.Enabled
						} else {
							next.Profiles[i].Enabled = !next.Profiles[i].Enabled
						}
						toggled = config.CloneMQTTProfile(next.Profiles[i])
						found = true
						break
					}
				}
				if !found {
					return cur, fmt.Errorf("profile %q not found", id)
				}
				return next, nil
			})
			if err != nil {
				return NewErrorResult(err.Error()), err
			}
			st, _ := relay.ProfileStatus(toggled.ID)
			return NewJSONResult(map[string]any{
				"ok":      true,
				"enabled": updatedCfg.Enabled,
				"profile": maskMCPMQTTProfile(toggled, st),
				"status":  st,
			})

		case "delete":
			id := strings.TrimSpace(req.ID)
			if id == "" {
				return NewErrorResult("id is required for action 'delete'"), errors.New("id is required")
			}
			_, err := relay.UpdateConfig(func(cur config.MQTTConfig) (config.MQTTConfig, error) {
				next := config.CloneMQTTConfig(cur)
				kept := make([]config.MQTTProfile, 0, len(next.Profiles))
				found := false
				for _, p := range next.Profiles {
					if p.ID == id {
						found = true
						continue
					}
					kept = append(kept, p)
				}
				if !found {
					return cur, fmt.Errorf("profile %q not found", id)
				}
				next.Profiles = kept
				return next, nil
			})
			if err != nil {
				return NewErrorResult(err.Error()), err
			}
			return NewJSONResult(map[string]any{
				"ok": true,
				"id": id,
			})

		default:
			return NewErrorResult("action must be 'list', 'upsert', 'delete', or 'toggle'"), fmt.Errorf("invalid action %q", action)
		}
	})

	// 3. kspcam_mqtt_test
	r.Register(Tool{
		Name:        "kspcam_mqtt_test",
		Description: "Run a synchronous single-shot MQTT connectivity and publish test (CONNECT -> PUBLISH -> DISCONNECT) using an isolated client ID against a saved profile_id or an unsaved draft profile. Returns connect_ms, publish_ms, masked client ID, resolved topic, scalar /state topic, payload preview, or exact error without leaking secrets.",
		InputSchema: ToolInputSchema{
			Type: "object",
			Properties: map[string]any{
				"profile_id": map[string]any{
					"type":        "string",
					"description": "Saved profile ID to test (or to hydrate preserved secrets from when testing a draft profile)",
				},
				"profile": map[string]any{
					"type":        "object",
					"description": "Optional unsaved draft MQTTProfile object to test",
				},
			},
		},
	}, func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
		relay := srv.MQTTRelay()
		if relay == nil {
			return NewErrorResult("mqtt relay not bound"), errors.New("mqtt relay not bound")
		}
		var req struct {
			ProfileID string              `json:"profile_id"`
			Profile   *config.MQTTProfile `json:"profile"`
		}
		if len(bytes.TrimSpace(args)) > 0 {
			if err := json.Unmarshal(args, &req); err != nil {
				return NewErrorResult("invalid arguments: " + err.Error()), err
			}
		}

		cur := relay.GetConfig()
		var target config.MQTTProfile
		if req.Profile != nil {
			target = hydrateDraftMQTTSecrets(*req.Profile, cur, req.ProfileID)
		} else if id := strings.TrimSpace(req.ProfileID); id != "" {
			found := false
			for _, p := range cur.Profiles {
				if p.ID == id {
					target = config.CloneMQTTProfile(p)
					found = true
					break
				}
			}
			if !found {
				return NewErrorResult(fmt.Sprintf("profile %q not found", id)), fmt.Errorf("profile %q not found", id)
			}
		} else {
			return NewErrorResult("profile_id or profile is required"), errors.New("profile_id or profile is required")
		}

		callCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		res := relay.TestProfile(callCtx, target)
		res.Error = sanitizeMCPMQTTSecretErr(res.Error, target)
		res.PayloadPreview = sanitizeMCPMQTTSecretErr(res.PayloadPreview, target)
		return NewJSONResult(res)
	})

	// 4. kspcam_mqtt_preview
	r.Register(Tool{
		Name:        "kspcam_mqtt_preview",
		Description: "Run a zero-I/O dry-run route match and topic/payload preview for an MQTT profile (or saved profile_id) and optional sample_event, flagging payloads exceeding 2 KB over WAN.",
		InputSchema: ToolInputSchema{
			Type: "object",
			Properties: map[string]any{
				"profile_id": map[string]any{
					"type":        "string",
					"description": "Optional saved profile ID when profile object is omitted",
				},
				"profile": map[string]any{
					"type":        "object",
					"description": "Optional draft MQTTProfile object to preview",
				},
				"sample_event": map[string]any{
					"type":        "object",
					"description": "Optional sample event fields (device_id, device_name, vendor, host, channel, event_type, state, source, summary)",
				},
			},
		},
	}, func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
		relay := srv.MQTTRelay()
		if relay == nil {
			return NewErrorResult("mqtt relay not bound"), errors.New("mqtt relay not bound")
		}
		var req struct {
			ProfileID   string              `json:"profile_id"`
			Profile     *config.MQTTProfile `json:"profile"`
			SampleEvent *eventbus.Event     `json:"sample_event"`
		}
		if len(bytes.TrimSpace(args)) > 0 {
			if err := json.Unmarshal(args, &req); err != nil {
				return NewErrorResult("invalid arguments: " + err.Error()), err
			}
		}

		cur := relay.GetConfig()
		var target config.MQTTProfile
		if req.Profile != nil {
			target = *req.Profile
			if strings.TrimSpace(target.ID) == "" {
				target.ID = "preview"
			}
		} else if id := strings.TrimSpace(req.ProfileID); id != "" {
			found := false
			for _, p := range cur.Profiles {
				if p.ID == id {
					target = config.CloneMQTTProfile(p)
					found = true
					break
				}
			}
			if !found {
				return NewErrorResult(fmt.Sprintf("profile %q not found", id)), fmt.Errorf("profile %q not found", id)
			}
		} else {
			return NewErrorResult("profile or profile_id is required"), errors.New("profile or profile_id is required")
		}

		ev := defaultPreviewSampleEvent()
		if req.SampleEvent != nil {
			ev = *req.SampleEvent
			if strings.TrimSpace(ev.DeviceID) == "" {
				ev.DeviceID = "cam_demo_01"
			}
			if strings.TrimSpace(ev.EventType) == "" {
				ev.EventType = eventbus.EventHuman
			}
			if strings.TrimSpace(ev.State) == "" {
				ev.State = eventbus.StateStart
			}
			if strings.TrimSpace(ev.Source) == "" {
				ev.Source = "preview"
			}
		}

		res := relay.PreviewEvent(target, ev, nil)
		return NewJSONResult(res)
	})

	// 5. kspcam_mqtt_recent
	r.Register(Tool{
		Name:        "kspcam_mqtt_recent",
		Description: "Inspect up to 30 most recently published MQTT messages from a profile's in-memory inspector ring (or merged across all active profiles when profile_id is omitted), including topic, byte count, QoS, latency_ms, and errors.",
		InputSchema: ToolInputSchema{
			Type: "object",
			Properties: map[string]any{
				"profile_id": map[string]any{
					"type":        "string",
					"description": "Optional profile ID filter (omit to merge newest-first across all active profiles)",
				},
				"limit": map[string]any{
					"type":        "integer",
					"description": "Maximum number of messages to return (default 30, max 100)",
				},
			},
		},
	}, func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
		relay := srv.MQTTRelay()
		if relay == nil {
			return NewErrorResult("mqtt relay not bound"), errors.New("mqtt relay not bound")
		}
		var req struct {
			ProfileID string `json:"profile_id"`
			Limit     int    `json:"limit"`
		}
		if len(bytes.TrimSpace(args)) > 0 {
			if err := json.Unmarshal(args, &req); err != nil {
				return NewErrorResult("invalid arguments: " + err.Error()), err
			}
		}
		limit := req.Limit
		if limit <= 0 {
			limit = 30
		}
		if limit > 100 {
			limit = 100
		}
		msgs := relay.RecentMessages(strings.TrimSpace(req.ProfileID), limit)
		if msgs == nil {
			msgs = []mqttrelay.RecentMessage{}
		}
		return NewJSONResult(map[string]any{
			"messages": msgs,
		})
	})

	// 6. kspcam_mqtt_publish
	r.Register(Tool{
		Name:        "kspcam_mqtt_publish",
		Description: "Publish one controlled test or diagnostic message on an active MQTT Relay profile (enforces <= 64 KB payload cap, QoS 0 or 1, and rejects wildcard '+'/'#' topics).",
		InputSchema: ToolInputSchema{
			Type:     "object",
			Required: []string{"profile_id", "topic", "payload"},
			Properties: map[string]any{
				"profile_id": map[string]any{
					"type":        "string",
					"description": "Active MQTT profile ID to publish through",
				},
				"topic": map[string]any{
					"type":        "string",
					"description": "Destination MQTT topic (max 256 bytes, no '+' or '#' wildcards)",
				},
				"payload": map[string]any{
					"description": "Message payload (string or JSON value; max 64 KB)",
				},
				"qos": map[string]any{
					"type":        "integer",
					"enum":        []int{0, 1},
					"description": "MQTT QoS level (0 or 1, default 0)",
				},
				"retain": map[string]any{
					"type":        "boolean",
					"description": "Optional MQTT retain flag (default false)",
				},
			},
		},
	}, func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
		relay := srv.MQTTRelay()
		if relay == nil {
			return NewErrorResult("mqtt relay not bound"), errors.New("mqtt relay not bound")
		}
		var req struct {
			ProfileID string          `json:"profile_id"`
			Topic     string          `json:"topic"`
			Payload   json.RawMessage `json:"payload"`
			QoS       int             `json:"qos"`
			Retain    bool            `json:"retain"`
		}
		if err := json.Unmarshal(args, &req); err != nil {
			return NewErrorResult("invalid arguments: " + err.Error()), err
		}
		profileID := strings.TrimSpace(req.ProfileID)
		topic := strings.TrimSpace(req.Topic)
		if profileID == "" {
			return NewErrorResult("profile_id is required"), errors.New("profile_id is required")
		}
		if err := mqttrelay.ValidateTopic(topic); err != nil {
			return NewErrorResult(err.Error()), err
		}
		if req.QoS < 0 || req.QoS > 1 {
			return NewErrorResult(mqttrelay.ErrInvalidQoS.Error()), mqttrelay.ErrInvalidQoS
		}
		trimmedPayload := bytes.TrimSpace(req.Payload)
		if len(trimmedPayload) == 0 {
			return NewErrorResult("payload is required"), errors.New("payload is required")
		}
		var payloadBytes []byte
		var strPayload string
		if trimmedPayload[0] == '"' {
			if err := json.Unmarshal(trimmedPayload, &strPayload); err != nil {
				return NewErrorResult("invalid payload string: " + err.Error()), err
			}
			payloadBytes = []byte(strPayload)
		} else {
			payloadBytes = trimmedPayload
		}
		if len(payloadBytes) > mqttrelay.MaxManualPublishBytes {
			err := fmt.Errorf("%w: %d bytes > %d max", mqttrelay.ErrPayloadTooLarge, len(payloadBytes), mqttrelay.MaxManualPublishBytes)
			return NewErrorResult(err.Error()), err
		}

		callCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		if err := relay.PublishManual(callCtx, profileID, topic, payloadBytes, byte(req.QoS), req.Retain); err != nil {
			return NewErrorResult(err.Error()), err
		}
		return NewJSONResult(map[string]any{
			"ok":         true,
			"profile_id": profileID,
			"topic":      topic,
			"bytes":      len(payloadBytes),
			"qos":        req.QoS,
			"retain":     req.Retain,
		})
	})
}

func defaultPreviewSampleEvent() eventbus.Event {
	now := time.Now().UTC()
	return eventbus.Event{
		ID:         "ev_preview_sample",
		DeviceID:   "cam_demo_01",
		DeviceName: "Camera Demo",
		Vendor:     "dahua",
		Host:       "192.168.1.10",
		Channel:    1,
		ChannelKey: "CH1",
		EventType:  eventbus.EventHuman,
		State:      eventbus.StateStart,
		Source:     "preview",
		Summary:    "Sample preview event",
		Timestamp:  now.Format(time.RFC3339),
		ReceivedAt: now,
	}
}
