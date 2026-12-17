package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/eventbus"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/eventstore"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/mcp"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/mqttrelay"
)

// w1RuntimeState holds Wave-1 mutable runtime state keyed by *Server so W1
// never needs to modify hot-spot struct fields in server.go.
type w1RuntimeState struct {
	mu                  sync.RWMutex
	kioskCfg            config.KioskConfig
	kioskLocked         bool
	kioskFailedAttempts int
	kioskLockoutUntil   time.Time

	telegramCfg config.TelegramBotConfig
	telegramBot *eventbus.TelegramBot

	haCfg        config.HAExportConfig
	haLastReport *mqttrelay.HADiscoveryReport
}

var (
	w1StateMu sync.Mutex
	w1States  = make(map[*Server]*w1RuntimeState)
)

func (s *Server) w1State() *w1RuntimeState {
	w1StateMu.Lock()
	defer w1StateMu.Unlock()
	if st, ok := w1States[s]; ok {
		return st
	}
	st := &w1RuntimeState{
		kioskCfg:    s.cfg.Kiosk,
		telegramCfg: s.cfg.TelegramBot,
		haCfg:       s.cfg.HAExport,
	}
	w1States[s] = st
	return st
}

// CleanupW1State stops any W1 background Telegram bot and releases runtime state
// associated with s. Safe to call multiple times (wired by W6 into Server.Close).
func (s *Server) CleanupW1State() {
	w1StateMu.Lock()
	st, ok := w1States[s]
	if ok {
		delete(w1States, s)
	}
	w1StateMu.Unlock()
	if ok && st != nil {
		st.mu.Lock()
		bot := st.telegramBot
		st.telegramBot = nil
		st.mu.Unlock()
		if bot != nil {
			bot.Stop()
		}
	}
}

// registerW1Routes mounts all Wave-1 HTTP API routes onto mux using the standard
// requireAuth + 8MiB body cap middleware convention from server.go.
func (s *Server) registerW1Routes(mux *http.ServeMux) {
	if mux == nil {
		return
	}
	api := func(h http.HandlerFunc) http.Handler {
		return s.requireAuth(limitBody(8<<20, h))
	}
	mux.Handle("/api/events/search", api(s.handleEventsSearch))
	mux.Handle("/api/events/feedback", api(s.handleEventsFeedback))
	mux.Handle("/api/audit/logs", api(s.handleAuditLogs))
	mux.Handle("/api/kiosk/config", api(s.handleKioskConfig))
	mux.Handle("/api/kiosk/unlock", api(s.handleKioskUnlock))
	mux.Handle("/api/kiosk", api(s.handleKioskConfig))
	mux.Handle("/api/telegram/bot", api(s.handleTelegramBot))
	mux.Handle("/api/mqtt/ha-discovery/status", api(s.handleHADiscoveryStatus))
	mux.Handle("/api/mqtt/ha-discovery/publish", api(s.handleHADiscoveryPublish))
}

// RegisterW1Routes is the exported wrapper around registerW1Routes for external wiring/tests.
func (s *Server) RegisterW1Routes(mux *http.ServeMux) {
	s.registerW1Routes(mux)
}

// BindW1MCPProviders binds EventStore, 2-way Telegram Bot status, HA Auto-Discovery
// status, and registers the 5 W1 MCP tools onto s.mcp (called during W6 integration).
func (s *Server) BindW1MCPProviders() {
	if s == nil || s.mcp == nil {
		return
	}
	s.mcp.SetEventStore(s.EventStore())
	s.mcp.SetTelegramBotStatusProvider(func() map[string]any {
		bot := s.ensureTelegramBot()
		st := bot.Status()
		b, _ := json.Marshal(st)
		var out map[string]any
		_ = json.Unmarshal(b, &out)
		return out
	})
	s.mcp.SetHADiscoveryStatusProvider(func() map[string]any {
		return s.buildHADiscoveryStatusMap()
	})
	s.mcp.RegisterW1Tools()
}

// normalizeEventFeedback maps W1/Telegram feedback aliases onto canonical eventstore labels.
func normalizeEventFeedback(raw string) (string, bool) {
	return mcp.NormalizeEventFeedback(raw)
}

// handleEventsSearch serves GET /api/events/search?q=&device=&type=&plate=&feedback=&from=&to=&limit=&offset=
// performing Vietnamese accent-insensitive FTS5 search (including đ/Đ -> d/D folding).
func (s *Server) handleEventsSearch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	st := s.EventStore()
	if st == nil {
		writeErr(w, http.StatusServiceUnavailable, "kho lưu trữ sự kiện SQLite đang tắt")
		return
	}

	q := r.URL.Query()
	queryText := strings.TrimSpace(q.Get("q"))
	if queryText == "" {
		queryText = strings.TrimSpace(q.Get("query"))
	}
	deviceID := strings.TrimSpace(q.Get("device"))
	if deviceID == "" {
		deviceID = strings.TrimSpace(q.Get("deviceId"))
	}
	if deviceID == "" {
		deviceID = strings.TrimSpace(q.Get("device_id"))
	}
	eventType := strings.TrimSpace(q.Get("type"))
	if eventType == "" {
		eventType = strings.TrimSpace(q.Get("eventType"))
	}
	if eventType == "" {
		eventType = strings.TrimSpace(q.Get("event_type"))
	}
	plate := strings.TrimSpace(q.Get("plate"))

	fbFilter := ""
	if rawFB := strings.TrimSpace(q.Get("feedback")); rawFB != "" {
		canon, ok := normalizeEventFeedback(rawFB)
		if !ok {
			writeErr(w, http.StatusBadRequest, fmt.Sprintf("nhãn phản hồi %q không hợp lệ", rawFB))
			return
		}
		fbFilter = canon
	}

	fromUnix, err := parseFlexibleUnix(q.Get("from"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "tham số 'from' không hợp lệ")
		return
	}
	toUnix, err := parseFlexibleUnix(q.Get("to"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "tham số 'to' không hợp lệ")
		return
	}

	limit := atoiDefault(q.Get("limit"), 100)
	if limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}
	offset := atoiDefault(q.Get("offset"), 0)
	if offset < 0 {
		offset = 0
	}

	res, err := st.SearchEvents(r.Context(), eventstore.SearchQuery{
		Query:     queryText,
		DeviceID:  deviceID,
		EventType: eventType,
		Plate:     plate,
		Feedback:  fbFilter,
		FromUnix:  fromUnix,
		ToUnix:    toUnix,
		Limit:     limit,
		Offset:    offset,
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "lỗi tìm kiếm sự kiện: "+err.Error())
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"total":  res.Total,
		"items":  res.Items,
		"query":  queryText,
		"limit":  limit,
		"offset": offset,
	})
}

type eventFeedbackReq struct {
	EventID  string `json:"eventId"`
	EventID2 string `json:"event_id"`
	ID       string `json:"id"`
	Feedback string `json:"feedback"`
}

// handleEventsFeedback serves POST /api/events/feedback (Admin only).
// Accepts confirmed, false_alarm/false_positive, family/known_person, guest, or empty string to clear.
func (s *Server) handleEventsFeedback(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if s.sessionRole(r) != "admin" {
		writeErr(w, http.StatusForbidden, "chỉ quản trị viên mới được đánh dấu phản hồi sự kiện")
		return
	}
	st := s.EventStore()
	if st == nil {
		writeErr(w, http.StatusServiceUnavailable, "kho lưu trữ sự kiện SQLite đang tắt")
		return
	}

	var req eventFeedbackReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	eventID := strings.TrimSpace(req.EventID)
	if eventID == "" {
		eventID = strings.TrimSpace(req.EventID2)
	}
	if eventID == "" {
		eventID = strings.TrimSpace(req.ID)
	}
	if eventID == "" {
		writeErr(w, http.StatusBadRequest, "event_id là bắt buộc")
		return
	}
	canon, ok := normalizeEventFeedback(req.Feedback)
	if !ok {
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("feedback %q không hợp lệ (chấp nhận: confirmed, false_alarm/false_positive, family/known_person, guest)", req.Feedback))
		return
	}

	actor, _, _ := s.auditActor(r)
	updated, err := st.UpdateEventFeedback(r.Context(), eventID, canon, actor)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeErr(w, http.StatusNotFound, fmt.Sprintf("không tìm thấy sự kiện %q", eventID))
			return
		}
		writeErr(w, http.StatusInternalServerError, "lỗi cập nhật phản hồi sự kiện: "+err.Error())
		return
	}

	s.recordAudit(r, "event.feedback", eventID, true, "feedback="+canon)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"feedback": updated.Feedback,
		"event":    updated,
	})
}

func (s *Server) ensureTelegramBot() *eventbus.TelegramBot {
	st := s.w1State()
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.telegramBot != nil {
		return st.telegramBot
	}
	botToken := s.cfg.Events.TelegramBotToken
	if s.events != nil {
		if tok := strings.TrimSpace(s.events.GetConfig().TelegramBotToken); tok != "" {
			botToken = tok
		}
	}
	bot := eventbus.NewTelegramBot(eventbus.TelegramBotOptions{
		BotToken:   botToken,
		APIBase:    s.telegramTestAPIBase,
		Config:     st.telegramCfg,
		Inventory:  s.inv,
		Bus:        s.events,
		EventStore: s.EventStore(),
		SnapshotFetcher: func(ctx context.Context, deviceID string, channel int) ([]byte, error) {
			if s.events != nil {
				return s.fetchEventSnapshot(ctx, deviceID, channel)
			}
			return nil, errors.New("snapshot fetcher unavailable")
		},
		OnAllowedChatsChanged: func(chats []string) {
			st.mu.Lock()
			st.telegramCfg.AllowedChatIDs = append([]string(nil), chats...)
			cfgCopy := st.telegramCfg
			st.mu.Unlock()
			if cfgPath := strings.TrimSpace(s.cfg.ConfigPath); cfgPath != "" {
				fb := s.cfg
				fb.TelegramBot = cfgCopy
				_ = config.SaveSection(cfgPath, "telegram_bot", cfgCopy, fb)
			}
		},
		OnAudit: func(actor, action, target string, ok bool, detail string) {
			s.recordAuditEntry(context.Background(), actor, "telegram", "", action, target, ok, detail)
		},
	})
	st.telegramBot = bot
	return bot
}

type telegramBotUpdateReq struct {
	Enabled         *bool    `json:"enabled"`
	Polling         *bool    `json:"polling"`
	AllowedChatIDs  []string `json:"allowed_chat_ids"`
	QuietHoursStart *string  `json:"quiet_hours_start"`
	QuietHoursEnd   *string  `json:"quiet_hours_end"`
	PairStart       bool     `json:"pairStart"`
	PairStartSnake  bool     `json:"pair_start"`
	DisarmMinutes   int      `json:"disarmMinutes"`
	DisarmMinSnake  int      `json:"disarm_minutes"`
	Action          string   `json:"action"` // "", "pair", "arm", "disarm"
}

// handleTelegramBot serves GET/POST /api/telegram/bot (Admin only).
func (s *Server) handleTelegramBot(w http.ResponseWriter, r *http.Request) {
	if s.sessionRole(r) != "admin" {
		writeErr(w, http.StatusForbidden, "chỉ quản trị viên mới được cấu hình Telegram Bot")
		return
	}
	bot := s.ensureTelegramBot()

	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, bot.Status())
		return

	case http.MethodPost:
		var req telegramBotUpdateReq
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
			return
		}

		st := s.w1State()
		st.mu.Lock()
		nextCfg := st.telegramCfg
		cfgChanged := false
		if req.Enabled != nil {
			nextCfg.Enabled = *req.Enabled
			cfgChanged = true
		}
		if req.Polling != nil {
			nextCfg.Polling = *req.Polling
			cfgChanged = true
		}
		if req.AllowedChatIDs != nil {
			clean := make([]string, 0, len(req.AllowedChatIDs))
			for _, id := range req.AllowedChatIDs {
				if v := strings.TrimSpace(id); v != "" {
					clean = append(clean, v)
				}
			}
			nextCfg.AllowedChatIDs = clean
			cfgChanged = true
		}
		if req.QuietHoursStart != nil {
			nextCfg.QuietHoursStart = strings.TrimSpace(*req.QuietHoursStart)
			cfgChanged = true
		}
		if req.QuietHoursEnd != nil {
			nextCfg.QuietHoursEnd = strings.TrimSpace(*req.QuietHoursEnd)
			cfgChanged = true
		}
		st.telegramCfg = nextCfg
		st.mu.Unlock()

		if cfgChanged {
			botToken := s.cfg.Events.TelegramBotToken
			if s.events != nil {
				if tok := strings.TrimSpace(s.events.GetConfig().TelegramBotToken); tok != "" {
					botToken = tok
				}
			}
			bot.SetConfig(nextCfg, botToken)
			if cfgPath := strings.TrimSpace(s.cfg.ConfigPath); cfgPath != "" {
				fb := s.cfg
				fb.TelegramBot = nextCfg
				if err := config.SaveSection(cfgPath, "telegram_bot", nextCfg, fb); err != nil {
					writeErr(w, http.StatusInternalServerError, "không thể lưu cấu hình Telegram Bot: "+err.Error())
					return
				}
			}
			if nextCfg.Enabled && nextCfg.Polling {
				bot.Start(context.Background())
			} else {
				bot.Stop()
			}
			s.recordAudit(r, "telegram.config", "telegram_bot", true, fmt.Sprintf("enabled=%v polling=%v", nextCfg.Enabled, nextCfg.Polling))
		}

		resp := map[string]any{"ok": true}
		action := strings.ToLower(strings.TrimSpace(req.Action))
		if req.PairStart || req.PairStartSnake || action == "pair" {
			code, exp := bot.StartPairing()
			resp["pairCode"] = code
			resp["pair_code"] = code
			resp["pairExpiresAt"] = exp.Format(time.RFC3339)
			resp["pair_expires_at"] = exp.Format(time.RFC3339)
			s.recordAudit(r, "telegram.pair_start", "telegram_bot", true, "ttl=120s")
		}
		if action == "arm" {
			bot.Arm()
			s.recordAudit(r, "telegram.arm", "telegram_bot", true, "armed")
		}
		disarmMin := req.DisarmMinutes
		if disarmMin <= 0 {
			disarmMin = req.DisarmMinSnake
		}
		if action == "disarm" || disarmMin > 0 {
			if disarmMin <= 0 {
				disarmMin = 30
			}
			until := bot.Disarm(time.Duration(disarmMin) * time.Minute)
			resp["disarmedUntil"] = until.Format(time.RFC3339)
			resp["disarmed_until"] = until.Format(time.RFC3339)
			s.recordAudit(r, "telegram.disarm", "telegram_bot", true, fmt.Sprintf("minutes=%d", disarmMin))
		}

		resp["status"] = bot.Status()
		writeJSON(w, http.StatusOK, resp)
		return

	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) buildHADiscoveryStatusMap() map[string]any {
	st := s.w1State()
	st.mu.RLock()
	haCfg := st.haCfg
	lastRep := st.haLastReport
	st.mu.RUnlock()

	var devices []config.Device
	if s.inv != nil {
		devices = s.inv.List()
	}
	boxID := ""
	if s.events != nil {
		boxID = s.events.GetConfig().BoxID
	}
	_, preview := mqttrelay.BuildHADiscoveryMessages(haCfg, boxID, s.version, devices)
	conn, tot := 0, 0
	if s.mqttRelay != nil {
		conn, tot = s.mqttRelay.ConnectedCount()
	}

	out := map[string]any{
		"enabled":              haCfg.Enabled,
		"discovery_prefix":     preview.DiscoveryPrefix,
		"base_topic":           preview.BaseTopic,
		"box_id":               preview.BoxID,
		"max_cameras":          mqttrelay.MaxHADiscoveryCameras,
		"total_cameras":        preview.TotalCameras,
		"eligible_cameras":     preview.PublishedDevices,
		"estimated_topics":     preview.TopicsCount,
		"sample_topics":        preview.SampleTopics,
		"mqtt_profiles_online": conn,
		"mqtt_profiles_total":  tot,
	}
	if lastRep != nil {
		out["last_publish"] = lastRep
	}
	return out
}

// handleHADiscoveryStatus serves GET /api/mqtt/ha-discovery/status (Admin only).
func (s *Server) handleHADiscoveryStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if s.sessionRole(r) != "admin" {
		writeErr(w, http.StatusForbidden, "chỉ quản trị viên mới được xem trạng thái HA Auto-Discovery")
		return
	}
	writeJSON(w, http.StatusOK, s.buildHADiscoveryStatusMap())
}

// handleHADiscoveryPublish serves POST /api/mqtt/ha-discovery/publish (Admin only).
func (s *Server) handleHADiscoveryPublish(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		s.handleHADiscoveryStatus(w, r)
		return
	}
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if s.sessionRole(r) != "admin" {
		writeErr(w, http.StatusForbidden, "chỉ quản trị viên mới được xuất bản HA Auto-Discovery")
		return
	}

	var req struct {
		ProfileID       string `json:"profileId"`
		ProfileIDSnake  string `json:"profile_id"`
		DiscoveryPrefix string `json:"discovery_prefix"`
		BaseTopic       string `json:"base_topic"`
		Enabled         *bool  `json:"enabled"`
		DryRun          bool   `json:"dry_run"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && err.Error() != "EOF" {
		writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}

	st := s.w1State()
	st.mu.Lock()
	haCfg := st.haCfg
	changed := false
	if strings.TrimSpace(req.DiscoveryPrefix) != "" {
		haCfg.DiscoveryPrefix = strings.TrimSpace(req.DiscoveryPrefix)
		changed = true
	}
	if strings.TrimSpace(req.BaseTopic) != "" {
		haCfg.BaseTopic = strings.TrimSpace(req.BaseTopic)
		changed = true
	}
	if req.Enabled != nil {
		haCfg.Enabled = *req.Enabled
		changed = true
	}
	st.haCfg = haCfg
	st.mu.Unlock()

	if changed {
		if cfgPath := strings.TrimSpace(s.cfg.ConfigPath); cfgPath != "" {
			fb := s.cfg
			fb.HAExport = haCfg
			_ = config.SaveSection(cfgPath, "ha_export", haCfg, fb)
		}
	}

	if req.DryRun {
		var devices []config.Device
		if s.inv != nil {
			devices = s.inv.List()
		}
		boxID := ""
		if s.events != nil {
			boxID = s.events.GetConfig().BoxID
		}
		_, report := mqttrelay.BuildHADiscoveryMessages(haCfg, boxID, s.version, devices)
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":               true,
			"dry_run":          true,
			"publishedDevices": report.PublishedDevices,
			"topicsCount":      report.TopicsCount,
			"report":           report,
		})
		return
	}

	if s.mqttRelay == nil {
		writeErr(w, http.StatusServiceUnavailable, "MQTT Relay chưa sẵn sàng")
		return
	}
	profileID := strings.TrimSpace(req.ProfileID)
	if profileID == "" {
		profileID = strings.TrimSpace(req.ProfileIDSnake)
	}
	report, err := s.mqttRelay.PublishHADiscovery(r.Context(), profileID, haCfg)
	if err != nil {
		s.recordAudit(r, "mqtt.ha_discovery", profileID, false, err.Error())
		status := http.StatusBadGateway
		if errors.Is(err, mqttrelay.ErrProfileNotFound) || errors.Is(err, mqttrelay.ErrProfileDisabled) {
			status = http.StatusBadRequest
		}
		writeErr(w, status, "xuất bản HA Auto-Discovery thất bại: "+err.Error())
		return
	}

	st.mu.Lock()
	repCopy := report
	st.haLastReport = &repCopy
	st.mu.Unlock()

	s.recordAudit(r, "mqtt.ha_discovery", report.ProfileID, true, fmt.Sprintf("devices=%d topics=%d", report.PublishedDevices, report.TopicsCount))
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":               report.OK,
		"publishedDevices": report.PublishedDevices,
		"topicsCount":      report.TopicsCount,
		"report":           report,
	})
}
