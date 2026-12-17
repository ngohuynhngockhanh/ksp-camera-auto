package mcp

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/eventstore"
)

// TelegramBotStatusProvider supplies a sanitized, read-only status map for the
// 2-way Telegram Bot (never containing plaintext bot tokens).
type TelegramBotStatusProvider func() map[string]any

// HADiscoveryStatusProvider supplies a sanitized, read-only status map for
// Home Assistant MQTT Auto-Discovery (never containing MQTT passwords/secrets).
type HADiscoveryStatusProvider func() map[string]any

// NormalizeEventFeedback maps accepted operator/Telegram/MCP feedback aliases
// onto canonical eventstore feedback labels:
//   - "false_alarm" -> "false_positive"
//   - "family"      -> "known_person"
//   - "confirmed", "false_positive", "known_person", "guest", "" -> preserved.
func NormalizeEventFeedback(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		return "", true
	case "confirmed":
		return "confirmed", true
	case "false_positive", "false_alarm":
		return "false_positive", true
	case "known_person", "family":
		return "known_person", true
	case "guest":
		return "guest", true
	default:
		return "", false
	}
}

// RegisterW1Tools registers the 5 safe Wave-1 MCP tools onto s.Registry().
// Kept separate from NewServer() until W6 integration so legacy hardcoded tool-count
// tests remain green while W1 streamable/eventstore tests exercise them directly.
func (s *Server) RegisterW1Tools() {
	registerW1Tools(s.registry, s)
}

func registerW1Tools(reg *Registry, srv *Server) {
	if reg == nil || srv == nil {
		return
	}

	// 1. kspcam_search_events (Vietnamese FTS5 đ->d search)
	reg.Register(Tool{
		Name:        "kspcam_search_events",
		Description: "Search persisted security and AI events using Vietnamese accent-insensitive FTS5 (including đ/Đ -> d/D folding) plus structured filters by device, event type, license plate, feedback, and time range.",
		InputSchema: ToolInputSchema{
			Type: "object",
			Properties: map[string]any{
				"q":          map[string]any{"type": "string", "description": "Free-text search query (Vietnamese diacritics and đ/Đ are folded automatically)."},
				"query":      map[string]any{"type": "string", "description": "Alias for q."},
				"device":     map[string]any{"type": "string", "description": "Filter by camera device ID."},
				"device_id":  map[string]any{"type": "string", "description": "Alias for device."},
				"type":       map[string]any{"type": "string", "description": "Filter by canonical event type (e.g. human, vehicle, fire, smoke, fall, lpr, lpr_barrier)."},
				"event_type": map[string]any{"type": "string", "description": "Alias for type."},
				"plate":      map[string]any{"type": "string", "description": "Filter by normalized or formatted license plate."},
				"feedback":   map[string]any{"type": "string", "description": "Filter by feedback label (confirmed, false_positive/false_alarm, known_person/family, guest)."},
				"from_unix":  map[string]any{"type": "integer", "description": "Start timestamp (Unix seconds, inclusive)."},
				"to_unix":    map[string]any{"type": "integer", "description": "End timestamp (Unix seconds, inclusive)."},
				"limit":      map[string]any{"type": "integer", "description": "Maximum results to return (default 50, max 500)."},
				"offset":     map[string]any{"type": "integer", "description": "Pagination offset (default 0)."},
			},
		},
	}, func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
		var p struct {
			Q         string `json:"q"`
			Query     string `json:"query"`
			Device    string `json:"device"`
			DeviceID  string `json:"device_id"`
			Type      string `json:"type"`
			EventType string `json:"event_type"`
			Plate     string `json:"plate"`
			Feedback  string `json:"feedback"`
			FromUnix  int64  `json:"from_unix"`
			ToUnix    int64  `json:"to_unix"`
			Limit     int    `json:"limit"`
			Offset    int    `json:"offset"`
		}
		if len(args) > 0 {
			if err := json.Unmarshal(args, &p); err != nil {
				return NewErrorResult("invalid arguments: " + err.Error()), nil
			}
		}
		qText := strings.TrimSpace(p.Q)
		if qText == "" {
			qText = strings.TrimSpace(p.Query)
		}
		devID := strings.TrimSpace(p.DeviceID)
		if devID == "" {
			devID = strings.TrimSpace(p.Device)
		}
		evType := strings.TrimSpace(p.EventType)
		if evType == "" {
			evType = strings.TrimSpace(p.Type)
		}
		fb := ""
		if strings.TrimSpace(p.Feedback) != "" {
			canon, ok := NormalizeEventFeedback(p.Feedback)
			if !ok {
				return NewErrorResult(fmt.Sprintf("invalid feedback filter %q", p.Feedback)), nil
			}
			fb = canon
		}
		limit := p.Limit
		if limit <= 0 {
			limit = 50
		}
		if limit > 500 {
			limit = 500
		}
		offset := p.Offset
		if offset < 0 {
			offset = 0
		}

		if st := srv.EventStore(); st != nil {
			res, err := st.SearchEvents(ctx, eventstore.SearchQuery{
				Query:     qText,
				DeviceID:  devID,
				EventType: evType,
				Plate:     strings.TrimSpace(p.Plate),
				Feedback:  fb,
				FromUnix:  p.FromUnix,
				ToUnix:    p.ToUnix,
				Limit:     limit,
				Offset:    offset,
			})
			if err != nil {
				return NewErrorResult("event search failed: " + err.Error()), nil
			}
			return NewJSONResult(map[string]any{
				"source": "event_store",
				"total":  res.Total,
				"limit":  limit,
				"offset": offset,
				"items":  res.Items,
			})
		}

		// Fallback to in-memory EventBus ring when EventStore is disabled.
		if bus := srv.EventBus(); bus != nil {
			foldedQ := eventstore.FoldVietnamese(qText)
			all := bus.ListEvents(devID, evType, 200)
			matched := make([]any, 0, len(all))
			for _, ev := range all {
				if devID != "" && ev.DeviceID != devID {
					continue
				}
				if evType != "" && !strings.EqualFold(ev.EventType, evType) {
					continue
				}
				if foldedQ != "" {
					hay := eventstore.FoldVietnamese(ev.DeviceName + " " + ev.DeviceID + " " + ev.EventType + " " + ev.Summary)
					if !strings.Contains(hay, foldedQ) {
						continue
					}
				}
				matched = append(matched, ev)
			}
			total := len(matched)
			if offset >= total {
				matched = []any{}
			} else {
				end := offset + limit
				if end > total {
					end = total
				}
				matched = matched[offset:end]
			}
			return NewJSONResult(map[string]any{
				"source": "event_bus",
				"total":  total,
				"limit":  limit,
				"offset": offset,
				"items":  matched,
			})
		}

		return NewErrorResult("event store and event bus are unavailable"), nil
	})

	// 2. kspcam_event_feedback
	reg.Register(Tool{
		Name:        "kspcam_event_feedback",
		Description: "Label a persisted security event with verification feedback (confirmed, false_alarm/false_positive, family/known_person, guest, or empty string to clear) and record an audit entry.",
		InputSchema: ToolInputSchema{
			Type:     "object",
			Required: []string{"event_id", "feedback"},
			Properties: map[string]any{
				"event_id": map[string]any{"type": "string", "description": "Persisted security event ID."},
				"feedback": map[string]any{"type": "string", "description": "Feedback value: confirmed, false_alarm (or false_positive), family (or known_person), guest, or empty string to clear."},
				"actor":    map[string]any{"type": "string", "description": "Optional operator label (defaults to mcp)."},
			},
		},
	}, func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
		var p struct {
			EventID  string `json:"event_id"`
			EventID2 string `json:"eventId"`
			Feedback string `json:"feedback"`
			Actor    string `json:"actor"`
		}
		if err := json.Unmarshal(args, &p); err != nil {
			return NewErrorResult("invalid arguments: " + err.Error()), nil
		}
		evID := strings.TrimSpace(p.EventID)
		if evID == "" {
			evID = strings.TrimSpace(p.EventID2)
		}
		if evID == "" {
			return NewErrorResult("event_id is required"), nil
		}
		canon, ok := NormalizeEventFeedback(p.Feedback)
		if !ok {
			return NewErrorResult(fmt.Sprintf("invalid feedback %q (allowed: confirmed, false_alarm/false_positive, family/known_person, guest)", p.Feedback)), nil
		}
		st := srv.EventStore()
		if st == nil {
			return NewErrorResult("event store is not enabled"), nil
		}
		actor := strings.TrimSpace(p.Actor)
		if actor == "" {
			actor = "mcp"
		}
		updated, err := st.UpdateEventFeedback(ctx, evID, canon, actor)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return NewErrorResult(fmt.Sprintf("event %q not found", evID)), nil
			}
			return NewErrorResult("update event feedback failed: " + err.Error()), nil
		}
		_ = st.InsertAudit(ctx, eventstore.AuditEntry{
			Actor:  actor,
			Role:   "mcp",
			Action: "event.feedback",
			Target: evID,
			OK:     true,
			Detail: "feedback=" + canon,
		})
		return NewJSONResult(map[string]any{
			"ok":       true,
			"feedback": updated.Feedback,
			"event":    updated,
		})
	})

	// 3. kspcam_audit_logs
	reg.Register(Tool{
		Name:        "kspcam_audit_logs",
		Description: "Read-only query of persisted administrative and automation audit logs filtered by actor, action prefix, and time range.",
		InputSchema: ToolInputSchema{
			Type: "object",
			Properties: map[string]any{
				"actor":     map[string]any{"type": "string", "description": "Filter by exact actor name (e.g. admin, mcp, telegram)."},
				"action":    map[string]any{"type": "string", "description": "Filter by action prefix (e.g. event., kiosk., camera.)."},
				"from_unix": map[string]any{"type": "integer", "description": "Start Unix timestamp (inclusive)."},
				"to_unix":   map[string]any{"type": "integer", "description": "End Unix timestamp (inclusive)."},
				"limit":     map[string]any{"type": "integer", "description": "Max rows (default 50, max 500)."},
				"offset":    map[string]any{"type": "integer", "description": "Pagination offset."},
			},
		},
	}, func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
		var p struct {
			Actor    string `json:"actor"`
			Action   string `json:"action"`
			FromUnix int64  `json:"from_unix"`
			ToUnix   int64  `json:"to_unix"`
			Limit    int    `json:"limit"`
			Offset   int    `json:"offset"`
		}
		if len(args) > 0 {
			if err := json.Unmarshal(args, &p); err != nil {
				return NewErrorResult("invalid arguments: " + err.Error()), nil
			}
		}
		st := srv.EventStore()
		if st == nil {
			return NewErrorResult("event store is not enabled"), nil
		}
		limit := p.Limit
		if limit <= 0 {
			limit = 50
		}
		if limit > 500 {
			limit = 500
		}
		offset := p.Offset
		if offset < 0 {
			offset = 0
		}
		total, items, err := st.QueryAuditLogs(ctx, eventstore.AuditQuery{
			Actor:    strings.TrimSpace(p.Actor),
			Action:   strings.TrimSpace(p.Action),
			FromUnix: p.FromUnix,
			ToUnix:   p.ToUnix,
			Limit:    limit,
			Offset:   offset,
		})
		if err != nil {
			return NewErrorResult("query audit logs failed: " + err.Error()), nil
		}
		return NewJSONResult(map[string]any{
			"total":  total,
			"limit":  limit,
			"offset": offset,
			"items":  items,
		})
	})

	// 4. kspcam_telegram_bot_status
	reg.Register(Tool{
		Name:        "kspcam_telegram_bot_status",
		Description: "Read-only status of the 2-way interactive Telegram Bot (enabled, polling state, armed/disarmed window, quiet hours, paired chat count; never exposes bot token).",
		InputSchema: ToolInputSchema{
			Type:       "object",
			Properties: map[string]any{},
		},
	}, func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
		return NewJSONResult(srv.buildTelegramBotStatus())
	})

	// 5. kspcam_ha_discovery_status
	reg.Register(Tool{
		Name:        "kspcam_ha_discovery_status",
		Description: "Read-only status of Home Assistant MQTT Auto-Discovery (prefix, base topic, eligible camera count up to 200, metrics per camera, MQTT connectivity; zero credentials).",
		InputSchema: ToolInputSchema{
			Type:       "object",
			Properties: map[string]any{},
		},
	}, func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
		return NewJSONResult(srv.buildHADiscoveryStatus())
	})
}

func (s *Server) buildTelegramBotStatus() map[string]any {
	if fn := s.telegramBotStatusProvider(); fn != nil {
		if st := fn(); st != nil {
			return st
		}
	}
	out := map[string]any{
		"enabled":          false,
		"polling":          false,
		"running":          false,
		"armed":            true,
		"paired_chats":     0,
		"quiet_hours":      map[string]string{"start": "", "end": ""},
		"bot_token_set":    false,
		"checked_at_utc":   time.Now().UTC().Format(time.RFC3339),
	}
	if s.cfg != nil {
		out["enabled"] = s.cfg.TelegramBot.Enabled
		out["polling"] = s.cfg.TelegramBot.Polling
		out["paired_chats"] = len(s.cfg.TelegramBot.AllowedChatIDs)
		out["quiet_hours"] = map[string]string{
			"start": s.cfg.TelegramBot.QuietHoursStart,
			"end":   s.cfg.TelegramBot.QuietHoursEnd,
		}
		out["bot_token_set"] = strings.TrimSpace(s.cfg.Events.TelegramBotToken) != ""
	}
	return out
}

func (s *Server) buildHADiscoveryStatus() map[string]any {
	if fn := s.haDiscoveryStatusProvider(); fn != nil {
		if st := fn(); st != nil {
			return st
		}
	}
	prefix := "homeassistant"
	base := "kspcam"
	enabled := false
	if s.cfg != nil {
		enabled = s.cfg.HAExport.Enabled
		if p := strings.TrimSpace(s.cfg.HAExport.DiscoveryPrefix); p != "" {
			prefix = p
		}
		if b := strings.TrimSpace(s.cfg.HAExport.BaseTopic); b != "" {
			base = b
		}
	}
	camCount := len(s.safeDeviceList())
	eligible := camCount
	if eligible > 200 {
		eligible = 200
	}
	conn, tot := 0, 0
	if rel := s.MQTTRelay(); rel != nil {
		conn, tot = rel.ConnectedCount()
	}
	return map[string]any{
		"enabled":              enabled,
		"discovery_prefix":     prefix,
		"base_topic":           base,
		"max_cameras":          200,
		"cameras_total":        camCount,
		"eligible_cameras":     eligible,
		"metrics_per_camera":   []string{"online", "motion", "person", "vehicle", "fire", "smoke", "fall", "lpr"},
		"estimated_topics":     eligible * 8,
		"mqtt_profiles_online": conn,
		"mqtt_profiles_total":  tot,
	}
}
