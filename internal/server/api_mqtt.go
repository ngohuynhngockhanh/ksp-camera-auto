package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/camera"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/eventbus"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/mcp"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/mqttrelay"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/proxy"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/raysharp"
)

const maxMQTTProfiles = 16

// ============================================================================
// MQTT Relay Lifecycle Wiring Helpers (Telemetry, Proxy, Command Bridge, MCP)
// ============================================================================

func resolveServerBuildVersion(explicit string) string {
	if v := strings.TrimSpace(explicit); v != "" {
		return v
	}
	if bi, ok := debug.ReadBuildInfo(); ok {
		if v := strings.TrimSpace(bi.Main.Version); v != "" && v != "(devel)" {
			return v
		}
	}
	return "kspcam"
}

func (s *Server) mqttTelemetrySnapshot() mqttrelay.TelemetrySnapshot {
	snap := mqttrelay.TelemetrySnapshot{}
	if s.inv != nil {
		snap.CamerasTotal = len(s.inv.List())
	}
	if s.events != nil {
		st := s.events.Status()
		snap.CollectorsTotal = len(st.Collectors)
		for _, c := range st.Collectors {
			if c.Connected {
				snap.CollectorsConnected++
			}
		}
		snap.EventsTotal = st.TotalEvents
	}
	rssMB := readProcessRSSMB("/proc/self/status")
	if rssMB <= 0 {
		var ms runtime.MemStats
		runtime.ReadMemStats(&ms)
		rssMB = round1(float64(ms.Sys) / (1024.0 * 1024.0))
	}
	snap.RSSMB = rssMB

	_, _, _, ramPct, _, _, _, _ := readProcMeminfo()
	if ramPct > 0 {
		snap.RAMPct = float64(ramPct)
	}
	snap.TempC = readThermalTempC()

	up := readUptimeSec()
	if up <= 0 && !s.startedAt.IsZero() {
		up = int64(time.Since(s.startedAt).Seconds())
	}
	snap.UptimeSec = up
	return snap
}

func (s *Server) mqttProxyDialer(proxyMode string) func(ctx context.Context, network, addr string) (net.Conn, error) {
	mode := strings.TrimSpace(proxyMode)
	switch strings.ToLower(mode) {
	case "", "never", "direct", "none":
		return nil
	case "auto":
		rd := proxy.NewRouterDialer(s.proxyConfig(), "", 10*time.Second)
		return rd.DialContext
	case "global":
		g := s.proxyConfig()
		if strings.TrimSpace(g.URL) != "" {
			rd := proxy.NewRouterDialer(g, g.URL, 10*time.Second)
			return rd.DialContext
		}
		rd := proxy.NewRouterDialer(g, "", 10*time.Second)
		return rd.DialContext
	default:
		rd := proxy.NewRouterDialer(s.proxyConfig(), mode, 10*time.Second)
		return rd.DialContext
	}
}

// handleMQTTCommand executes the 6 strictly allowlisted Phase 3 inbound MQTT
// command actions on behalf of mqttrelay's opt-in 2-way Command Bridge.
func (s *Server) handleMQTTCommand(ctx context.Context, req mqttrelay.CommandRequest) (mqttrelay.CommandResult, error) {
	action := strings.ToLower(strings.TrimSpace(req.Action))
	switch action {
	case "status":
		data := map[string]any{
			"telemetry": s.mqttTelemetrySnapshot(),
		}
		if s.events != nil {
			data["events"] = s.events.Status()
		}
		if s.mqttRelay != nil {
			data["mqtt_profiles"] = s.mqttRelay.Statuses()
		}
		return mqttrelay.CommandResult{
			Data:    data,
			Message: "ok",
		}, nil

	case "poll_now":
		if s.events == nil {
			return mqttrelay.CommandResult{}, errors.New("event bus unavailable")
		}
		s.events.SyncInventory()
		cursors := make(map[string]*raysharp.EventCheckCursor)
		emitted := s.events.PollOnce(ctx, cursors)
		return mqttrelay.CommandResult{
			Data: map[string]any{
				"emitted": emitted,
				"status":  s.events.Status(),
			},
			Message: "polled",
		}, nil

	case "snapshot":
		devID := strings.TrimSpace(req.DeviceID)
		if devID == "" {
			return mqttrelay.CommandResult{}, errors.New("device_id is required for snapshot")
		}
		jpg, err := s.fetchEventSnapshot(ctx, devID, req.Channel)
		if err != nil {
			return mqttrelay.CommandResult{}, err
		}
		return mqttrelay.CommandResult{
			Data: map[string]any{
				"device_id": devID,
				"channel":   req.Channel,
				"bytes":     len(jpg),
			},
			Message:       "snapshot captured",
			SnapshotBytes: jpg,
		}, nil

	case "deterrence_trigger":
		dev, err := s.lookupMQTTCommandDevice(req.DeviceID)
		if err != nil {
			return mqttrelay.CommandResult{}, err
		}
		target := mqttParamString(req.Params, "target")
		if target == "" {
			return mqttrelay.CommandResult{}, errors.New("params.target is required (white_light or speaker)")
		}
		enable := mqttParamBool(req.Params, true, "enable", "on", "state")
		ch := req.Channel
		if ch < 0 {
			ch = 0
		}

		callCtx := s.proxyContextForDevice(ctx, dev)
		cam, err := openCamera(callCtx, dev, 8*time.Second)
		if err != nil {
			return mqttrelay.CommandResult{}, err
		}
		defer func() { _ = cam.Close() }()

		dm, ok := cam.(camera.DeterrenceManager)
		if !ok {
			return mqttrelay.CommandResult{}, fmt.Errorf("camera %q (vendor %s) does not support deterrence", dev.ID, dev.Vendor)
		}
		info, err := dm.TriggerDeterrence(callCtx, ch, target, enable)
		if err != nil {
			return mqttrelay.CommandResult{}, err
		}
		return mqttrelay.CommandResult{
			Data:    info,
			Message: "deterrence updated",
		}, nil

	case "defense_arm":
		dev, err := s.lookupMQTTCommandDevice(req.DeviceID)
		if err != nil {
			return mqttrelay.CommandResult{}, err
		}
		enable := mqttParamBool(req.Params, true, "enable", "arm", "on")
		ch := req.Channel
		if ch < 0 {
			ch = 0
		}

		callCtx := s.proxyContextForDevice(ctx, dev)
		cam, err := openCamera(callCtx, dev, 8*time.Second)
		if err != nil {
			return mqttrelay.CommandResult{}, err
		}
		defer func() { _ = cam.Close() }()

		ai, ok := cam.(camera.AIConfig)
		if !ok {
			return mqttrelay.CommandResult{}, fmt.Errorf("camera %q (vendor %s) does not support AI defense arming", dev.ID, dev.Vendor)
		}
		updated, err := ai.SetAISetting(callCtx, ch, "iot_defense", map[string]any{"enable": enable})
		if err != nil {
			return mqttrelay.CommandResult{}, err
		}
		return mqttrelay.CommandResult{
			Data:    updated,
			Message: "defense updated",
		}, nil

	case "ptz_preset":
		dev, err := s.lookupMQTTCommandDevice(req.DeviceID)
		if err != nil {
			return mqttrelay.CommandResult{}, err
		}
		presetID, ok := mqttParamInt(req.Params, "preset_id", "preset", "id")
		if !ok || presetID <= 0 {
			return mqttrelay.CommandResult{}, errors.New("params.preset_id must be a positive integer")
		}
		ch := req.Channel
		if ch < 0 {
			ch = 0
		}

		callCtx := s.proxyContextForDevice(ctx, dev)
		cam, err := openCamera(callCtx, dev, 8*time.Second)
		if err != nil {
			return mqttrelay.CommandResult{}, err
		}
		defer func() { _ = cam.Close() }()

		ptz, ok := cam.(camera.PTZControl)
		if !ok {
			return mqttrelay.CommandResult{}, fmt.Errorf("camera %q (vendor %s) does not support PTZ presets", dev.ID, dev.Vendor)
		}
		if err := ptz.PTZMove(callCtx, ch, "GotoPreset", presetID, true); err != nil {
			return mqttrelay.CommandResult{}, err
		}
		return mqttrelay.CommandResult{
			Data: map[string]any{
				"device_id": dev.ID,
				"channel":   ch,
				"preset_id": presetID,
			},
			Message: "ptz preset invoked",
		}, nil

	default:
		return mqttrelay.CommandResult{}, fmt.Errorf("unsupported command action %q", req.Action)
	}
}

func (s *Server) lookupMQTTCommandDevice(deviceID string) (config.Device, error) {
	id := strings.TrimSpace(deviceID)
	if id == "" {
		return config.Device{}, errors.New("device_id is required")
	}
	if s.inv == nil {
		return config.Device{}, errors.New("camera inventory unavailable")
	}
	dev, ok := s.inv.Get(id)
	if !ok {
		return config.Device{}, fmt.Errorf("camera %q not found", id)
	}
	return dev, nil
}

func mqttParamString(params map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := params[k]; ok && v != nil {
			if s, ok := v.(string); ok {
				if trimmed := strings.TrimSpace(s); trimmed != "" {
					return trimmed
				}
			}
		}
	}
	return ""
}

func mqttParamBool(params map[string]any, defaultVal bool, keys ...string) bool {
	for _, k := range keys {
		v, ok := params[k]
		if !ok || v == nil {
			continue
		}
		switch t := v.(type) {
		case bool:
			return t
		case float64:
			return t != 0
		case int:
			return t != 0
		case int64:
			return t != 0
		case string:
			switch strings.ToLower(strings.TrimSpace(t)) {
			case "true", "1", "on", "yes":
				return true
			case "false", "0", "off", "no":
				return false
			}
		}
	}
	return defaultVal
}

func mqttParamInt(params map[string]any, keys ...string) (int, bool) {
	for _, k := range keys {
		v, ok := params[k]
		if !ok || v == nil {
			continue
		}
		switch t := v.(type) {
		case int:
			return t, true
		case int64:
			return int(t), true
		case float64:
			return int(t), true
		case json.Number:
			if n, err := t.Int64(); err == nil {
				return int(n), true
			}
		case string:
			if n, err := strconv.Atoi(strings.TrimSpace(t)); err == nil {
				return n, true
			}
		}
	}
	return 0, false
}

// updateMQTTConfig serializes read-modify-write on MQTTConfig and config.yaml
// using the server's shared config save mutex, persists via SaveMQTTConfig, and
// hot-reloads s.mqttRelay without holding the disk lock.
func (s *Server) updateMQTTConfig(fn func(cur config.MQTTConfig) (config.MQTTConfig, error)) (config.MQTTConfig, error) {
	if s.mqttRelay == nil {
		return config.MQTTConfig{}, errors.New("mqtt relay unavailable")
	}

	ps := s.ensureProxyState()
	ps.saveMu.Lock()

	cur := s.mqttRelay.Config()
	next, err := fn(cur)
	if err != nil {
		ps.saveMu.Unlock()
		return cur, err
	}

	ps.mu.RLock()
	cfgPath := ps.cfgPath
	ps.mu.RUnlock()
	if cfgPath == "" {
		cfgPath = s.cfg.ConfigPath
	}

	if cfgPath != "" {
		fallbackCfg := s.cfg
		fallbackCfg.MQTT = next
		if err := config.SaveMQTTConfig(cfgPath, next, fallbackCfg); err != nil {
			ps.saveMu.Unlock()
			return cur, err
		}
	}
	ps.saveMu.Unlock()

	var evCfg config.EventsConfig
	if s.events != nil {
		evCfg = s.events.GetConfig()
	} else {
		evCfg = s.cfg.Events
	}
	s.mqttRelay.SetConfig(next, evCfg)
	if s.events != nil && s.mqttRelay.HasActiveProfiles() {
		s.events.SetMQTTRelay(s.mqttRelay)
	}
	return s.mqttRelay.Config(), nil
}

// resolveMQTTTestSinkProfile selects the target profile for POST /api/events/test-sink
// when sink == "mqtt" (explicit profile_id -> first enabled profile -> first
// configured profile -> legacy events.mqtt_* config).
func (s *Server) resolveMQTTTestSinkProfile(profileID string, evCfg config.EventsConfig) (config.MQTTProfile, error) {
	profileID = strings.TrimSpace(profileID)
	if s.mqttRelay != nil {
		cfg := s.mqttRelay.Config()
		if profileID != "" {
			for _, p := range cfg.Profiles {
				if p.ID == profileID {
					return config.CloneMQTTProfile(p), nil
				}
			}
			return config.MQTTProfile{}, fmt.Errorf("không tìm thấy MQTT profile %q", profileID)
		}
		for _, p := range cfg.Profiles {
			if p.Enabled {
				return config.CloneMQTTProfile(p), nil
			}
		}
		if len(cfg.Profiles) > 0 {
			return config.CloneMQTTProfile(cfg.Profiles[0]), nil
		}
	}
	host := strings.TrimSpace(evCfg.MQTTBrokerHost)
	if host != "" && (evCfg.MQTTEnabled || evCfg.MQTTBrokerPort > 0) {
		port := evCfg.MQTTBrokerPort
		if port <= 0 {
			port = 12369
		}
		prefix := strings.TrimSpace(evCfg.MQTTTopicPrefix)
		if prefix == "" {
			prefix = "kspcam/events"
		}
		authMode := "none"
		if strings.TrimSpace(evCfg.MQTTUsername) != "" || strings.TrimSpace(evCfg.MQTTPassword) != "" {
			authMode = "standard"
		}
		p := config.MQTTProfile{
			ID:            "legacy-default",
			Name:          "Legacy MQTT",
			Enabled:       true,
			Preset:        "local_redbida",
			BrokerURL:     fmt.Sprintf("tcp://%s:%d", host, port),
			AuthMode:      authMode,
			Username:      strings.TrimSpace(evCfg.MQTTUsername),
			Password:      evCfg.MQTTPassword,
			TopicPrefix:   prefix,
			TopicTemplate: "{prefix}/{box_id}/{device_id}/ch{channel}/{event_type}",
			PayloadPreset: "kspcam_v2",
		}
		config.ApplyMQTTProfileDefaults(&p)
		return p, nil
	}
	return config.MQTTProfile{}, errors.New("chưa cấu hình MQTT profile nào")
}

// ============================================================================
// MCP Adapter (implements mcp.MQTTRelayService)
// ============================================================================

type serverMCPMQTTRelayAdapter struct {
	s *Server
}

func (s *Server) newMCPMQTTRelayAdapter() mcp.MQTTRelayService {
	return &serverMCPMQTTRelayAdapter{s: s}
}

func (a *serverMCPMQTTRelayAdapter) GetConfig() config.MQTTConfig {
	return a.s.mqttRelay.Config()
}

func (a *serverMCPMQTTRelayAdapter) UpdateConfig(fn func(cur config.MQTTConfig) (config.MQTTConfig, error)) (config.MQTTConfig, error) {
	return a.s.updateMQTTConfig(fn)
}

func (a *serverMCPMQTTRelayAdapter) Statuses() []mqttrelay.ProfileStatus {
	return a.s.mqttRelay.Statuses()
}

func (a *serverMCPMQTTRelayAdapter) ProfileStatus(id string) (mqttrelay.ProfileStatus, bool) {
	return a.s.mqttRelay.ProfileStatus(id)
}

func (a *serverMCPMQTTRelayAdapter) ConnectedCount() (int, int) {
	return a.s.mqttRelay.ConnectedCount()
}

func (a *serverMCPMQTTRelayAdapter) TestProfile(ctx context.Context, p config.MQTTProfile) mqttrelay.TestResult {
	return a.s.mqttRelay.TestProfile(ctx, p)
}

func (a *serverMCPMQTTRelayAdapter) PreviewEvent(p config.MQTTProfile, ev eventbus.Event, dev *config.Device) mqttrelay.PreviewResult {
	return a.s.mqttRelay.PreviewEvent(p, ev, dev)
}

func (a *serverMCPMQTTRelayAdapter) RecentMessages(profileID string, limit int) []mqttrelay.RecentMessage {
	return a.s.mqttRelay.RecentMessages(profileID, limit)
}

func (a *serverMCPMQTTRelayAdapter) PublishManual(ctx context.Context, profileID, topic string, payload []byte, qos byte, retain bool) error {
	return a.s.mqttRelay.PublishManual(ctx, profileID, topic, payload, qos, retain)
}

// ============================================================================
// Masked JSON Views & Secret Helpers
// ============================================================================

type mqttCommandView struct {
	Enabled        bool     `json:"enabled"`
	TopicPrefix    string   `json:"topic_prefix,omitempty"`
	AllowedActions []string `json:"allowed_actions,omitempty"`
	HMACSecret     string   `json:"hmac_secret"`
	HMACSecretSet  bool     `json:"hmac_secret_set"`
	MaxAgeSec      int      `json:"max_age_sec"`
}

// mqttProfileView masks all 4 secret fields to "" while exposing *_set flags
// and live runtime Status for Admin callers.
type mqttProfileView struct {
	config.MQTTProfile
	ClientIDPrefix    string                  `json:"client_id_prefix"`
	Password          string                  `json:"password"`
	APISecret         string                  `json:"api_secret"`
	Commands          mqttCommandView         `json:"commands"`
	PasswordSet       bool                    `json:"password_set"`
	ClientIDPrefixSet bool                    `json:"client_id_prefix_set"`
	APISecretSet      bool                    `json:"api_secret_set"`
	HMACSecretSet     bool                    `json:"hmac_secret_set"`
	Status            mqttrelay.ProfileStatus `json:"status"`
}

// mqttProfileViewerStatus is the redacted status-only projection returned to
// read-only Viewer sessions on GET /api/mqtt/profiles (never exposes broker
// URLs, credentials, routing topology, client IDs, or error details).
type mqttProfileViewerStatus struct {
	ID               string    `json:"id"`
	Name             string    `json:"name,omitempty"`
	Enabled          bool      `json:"enabled"`
	State            string    `json:"state"`
	Connected        bool      `json:"connected"`
	ConnectedSince   time.Time `json:"connected_since,omitempty"`
	RTTMS            int64     `json:"rtt_ms"`
	SentTotal        int64     `json:"sent_total"`
	FailedTotal      int64     `json:"failed_total"`
	DroppedTotal     int64     `json:"dropped_total"`
	QueuedRAM        int       `json:"queued_ram"`
	QueuedDisk       int       `json:"queued_disk"`
	Reconnects       int64     `json:"reconnects"`
	LastPubAt        time.Time `json:"last_pub_at,omitempty"`
	CommandsExecuted int64     `json:"commands_executed"`
	LastCmdAt        time.Time `json:"last_cmd_at,omitempty"`
}

type mqttProfileViewerView struct {
	ID      string                  `json:"id"`
	Name    string                  `json:"name,omitempty"`
	Enabled bool                    `json:"enabled"`
	Preset  string                  `json:"preset,omitempty"`
	Status  mqttProfileViewerStatus `json:"status"`
}

func toMQTTProfileView(p config.MQTTProfile, st mqttrelay.ProfileStatus) mqttProfileView {
	cp := config.CloneMQTTProfile(p)
	passSet := strings.TrimSpace(cp.Password) != ""
	prefixSet := strings.TrimSpace(cp.ClientIDPrefix) != ""
	apiSecSet := strings.TrimSpace(cp.APISecret) != ""
	hmacSet := strings.TrimSpace(cp.Commands.HMACSecret) != ""

	cmdView := mqttCommandView{
		Enabled:        cp.Commands.Enabled,
		TopicPrefix:    cp.Commands.TopicPrefix,
		AllowedActions: append([]string(nil), cp.Commands.AllowedActions...),
		HMACSecret:     "",
		HMACSecretSet:  hmacSet,
		MaxAgeSec:      cp.Commands.MaxAgeSec,
	}

	cp.Password = ""
	cp.ClientIDPrefix = ""
	cp.APISecret = ""
	cp.Commands.HMACSecret = ""

	return mqttProfileView{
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

func toMQTTProfileViewerView(p config.MQTTProfile, st mqttrelay.ProfileStatus) mqttProfileViewerView {
	return mqttProfileViewerView{
		ID:      p.ID,
		Name:    p.Name,
		Enabled: p.Enabled,
		Preset:  p.Preset,
		Status: mqttProfileViewerStatus{
			ID:               p.ID,
			Name:             p.Name,
			Enabled:          p.Enabled,
			State:            st.State,
			Connected:        st.Connected,
			ConnectedSince:   st.ConnectedSince,
			RTTMS:            st.RTTMS,
			SentTotal:        st.SentTotal,
			FailedTotal:      st.FailedTotal,
			DroppedTotal:     st.DroppedTotal,
			QueuedRAM:        st.QueuedRAM,
			QueuedDisk:       st.QueuedDisk,
			Reconnects:       st.Reconnects,
			LastPubAt:        st.LastPubAt,
			CommandsExecuted: st.CommandsExecuted,
			LastCmdAt:        st.LastCmdAt,
		},
	}
}

func mergeMQTTSecret(submitted, existing string, clearFlag bool) string {
	if clearFlag {
		return ""
	}
	s := strings.TrimSpace(submitted)
	if s == "" || s == "***" {
		return existing
	}
	return s
}

func sanitizeMQTTSecretErr(msg string, profiles ...config.MQTTProfile) string {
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

func slugifyMQTTProfileID(name string) string {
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

func validateMQTTProfileID(id string) error {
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

func hydrateDraftMQTTSecrets(draft config.MQTTProfile, cur config.MQTTConfig, lookupID string) config.MQTTProfile {
	id := strings.TrimSpace(lookupID)
	if id == "" {
		id = strings.TrimSpace(draft.ID)
	}
	if id != "" {
		for _, stored := range cur.Profiles {
			if stored.ID == id {
				draft.Password = mergeMQTTSecret(draft.Password, stored.Password, false)
				draft.ClientIDPrefix = mergeMQTTSecret(draft.ClientIDPrefix, stored.ClientIDPrefix, false)
				draft.APISecret = mergeMQTTSecret(draft.APISecret, stored.APISecret, false)
				draft.Commands.HMACSecret = mergeMQTTSecret(draft.Commands.HMACSecret, stored.Commands.HMACSecret, false)
				break
			}
		}
	}
	if strings.TrimSpace(draft.ID) == "" {
		draft.ID = "draft"
	}
	return draft
}

// ============================================================================
// HTTP Handlers (/api/mqtt/*)
// ============================================================================

// handleMQTTProfiles serves:
//   - GET    /api/mqtt/profiles (Viewer: redacted status-only; Admin: full masked config + live status)
//   - POST   /api/mqtt/profiles (Admin: upsert profile with secret preservation & hot-reload)
//   - DELETE /api/mqtt/profiles (Admin: delete profile via ?id=<id> or JSON {id})
func (s *Server) handleMQTTProfiles(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if s.mqttRelay == nil {
		writeErr(w, http.StatusServiceUnavailable, "mqtt relay unavailable")
		return
	}
	switch r.Method {
	case http.MethodGet:
		s.handleMQTTProfilesGet(w, r)
	case http.MethodPost:
		s.handleMQTTProfilesUpsert(w, r)
	case http.MethodDelete:
		s.handleMQTTProfilesDelete(w, r)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) handleMQTTProfilesGet(w http.ResponseWriter, r *http.Request) {
	cfg := s.mqttRelay.Config()
	statusMap := make(map[string]mqttrelay.ProfileStatus)
	for _, st := range s.mqttRelay.Statuses() {
		statusMap[st.ID] = st
	}

	if s.sessionRole(r) == "viewer" {
		out := make([]mqttProfileViewerView, 0, len(cfg.Profiles))
		for _, p := range cfg.Profiles {
			out = append(out, toMQTTProfileViewerView(p, statusMap[p.ID]))
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"enabled":  cfg.Enabled,
			"site":     cfg.Site,
			"redacted": true,
			"profiles": out,
		})
		return
	}

	out := make([]mqttProfileView, 0, len(cfg.Profiles))
	for _, p := range cfg.Profiles {
		out = append(out, toMQTTProfileView(p, statusMap[p.ID]))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"enabled":   cfg.Enabled,
		"site":      cfg.Site,
		"spool_dir": cfg.SpoolDir,
		"profiles":  out,
	})
}

func (s *Server) handleMQTTProfilesUpsert(w http.ResponseWriter, r *http.Request) {
	rawBody, err := io.ReadAll(r.Body)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "failed to read body: "+err.Error())
		return
	}
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(rawBody, &probe); err != nil || probe == nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON")
		return
	}

	var (
		incoming            config.MQTTProfile
		topEnabled          *bool
		topSite             *string
		topSpoolDir         *string
		clearPassword       bool
		clearClientIDPrefix bool
		clearAPISecret      bool
		clearHMACSecret     bool
	)

	if profRaw, hasWrapped := probe["profile"]; hasWrapped && !bytes.Equal(bytes.TrimSpace(profRaw), []byte("null")) {
		var env struct {
			Profile             config.MQTTProfile `json:"profile"`
			Enabled             *bool              `json:"enabled"`
			Site                *string            `json:"site"`
			SpoolDir            *string            `json:"spool_dir"`
			ClearPassword       bool               `json:"clear_password"`
			ClearClientIDPrefix bool               `json:"clear_client_id_prefix"`
			ClearAPISecret      bool               `json:"clear_api_secret"`
			ClearHMACSecret     bool               `json:"clear_hmac_secret"`
		}
		if err := json.Unmarshal(rawBody, &env); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid profile payload: "+err.Error())
			return
		}
		incoming = env.Profile
		topEnabled = env.Enabled
		topSite = env.Site
		topSpoolDir = env.SpoolDir
		clearPassword = env.ClearPassword
		clearClientIDPrefix = env.ClearClientIDPrefix
		clearAPISecret = env.ClearAPISecret
		clearHMACSecret = env.ClearHMACSecret
	} else {
		if err := json.Unmarshal(rawBody, &incoming); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid profile payload: "+err.Error())
			return
		}
		var flags struct {
			ClearPassword       bool `json:"clear_password"`
			ClearClientIDPrefix bool `json:"clear_client_id_prefix"`
			ClearAPISecret      bool `json:"clear_api_secret"`
			ClearHMACSecret     bool `json:"clear_hmac_secret"`
		}
		_ = json.Unmarshal(rawBody, &flags)
		clearPassword = flags.ClearPassword
		clearClientIDPrefix = flags.ClearClientIDPrefix
		clearAPISecret = flags.ClearAPISecret
		clearHMACSecret = flags.ClearHMACSecret
	}

	incoming.ID = strings.TrimSpace(incoming.ID)
	if incoming.ID == "" {
		incoming.ID = slugifyMQTTProfileID(incoming.Name)
	}
	if err := validateMQTTProfileID(incoming.ID); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}

	var savedProfile config.MQTTProfile
	var validationErr bool
	_, err = s.updateMQTTConfig(func(cur config.MQTTConfig) (config.MQTTConfig, error) {
		next := config.CloneMQTTConfig(cur)
		if topEnabled != nil {
			next.Enabled = *topEnabled
		}
		if topSite != nil {
			next.Site = strings.TrimSpace(*topSite)
		}
		if topSpoolDir != nil {
			sd := strings.TrimSpace(*topSpoolDir)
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
			merged.Password = mergeMQTTSecret(merged.Password, ex.Password, clearPassword)
			merged.ClientIDPrefix = mergeMQTTSecret(merged.ClientIDPrefix, ex.ClientIDPrefix, clearClientIDPrefix)
			merged.APISecret = mergeMQTTSecret(merged.APISecret, ex.APISecret, clearAPISecret)
			merged.Commands.HMACSecret = mergeMQTTSecret(merged.Commands.HMACSecret, ex.Commands.HMACSecret, clearHMACSecret)
		} else {
			if len(next.Profiles) >= maxMQTTProfiles {
				validationErr = true
				return cur, fmt.Errorf("maximum of %d MQTT broker profiles reached", maxMQTTProfiles)
			}
			merged.Password = mergeMQTTSecret(merged.Password, "", clearPassword)
			merged.ClientIDPrefix = mergeMQTTSecret(merged.ClientIDPrefix, "", clearClientIDPrefix)
			merged.APISecret = mergeMQTTSecret(merged.APISecret, "", clearAPISecret)
			merged.Commands.HMACSecret = mergeMQTTSecret(merged.Commands.HMACSecret, "", clearHMACSecret)
		}

		config.ApplyMQTTProfileDefaults(&merged)
		if err := mqttrelay.ValidateProfile(merged); err != nil {
			validationErr = true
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
		safeErr := sanitizeMQTTSecretErr(err.Error(), incoming, savedProfile)
		if validationErr {
			writeErr(w, http.StatusBadRequest, safeErr)
			return
		}
		writeErr(w, http.StatusInternalServerError, "lưu cấu hình MQTT thất bại: "+safeErr)
		return
	}

	st, _ := s.mqttRelay.ProfileStatus(savedProfile.ID)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"profile": toMQTTProfileView(savedProfile, st),
		"status":  st,
	})
}

func (s *Server) handleMQTTProfilesDelete(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	if id == "" && r.Body != nil {
		var body struct {
			ID string `json:"id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err == nil {
			id = strings.TrimSpace(body.ID)
		}
	}
	if id == "" {
		writeErr(w, http.StatusBadRequest, "id is required")
		return
	}

	notFound := false
	_, err := s.updateMQTTConfig(func(cur config.MQTTConfig) (config.MQTTConfig, error) {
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
			notFound = true
			return cur, fmt.Errorf("profile %q not found", id)
		}
		next.Profiles = kept
		return next, nil
	})
	if err != nil {
		if notFound {
			writeErr(w, http.StatusNotFound, err.Error())
			return
		}
		writeErr(w, http.StatusInternalServerError, "xóa profile MQTT thất bại: "+err.Error())
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleMQTTConfig handles GET/POST /api/mqtt/config (Admin only).
func (s *Server) handleMQTTConfig(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if s.mqttRelay == nil {
		writeErr(w, http.StatusServiceUnavailable, "mqtt relay unavailable")
		return
	}
	switch r.Method {
	case http.MethodGet:
		cfg := s.mqttRelay.Config()
		writeJSON(w, http.StatusOK, map[string]any{
			"enabled":   cfg.Enabled,
			"site":      cfg.Site,
			"spool_dir": cfg.SpoolDir,
		})
	case http.MethodPost:
		var req struct {
			Enabled  *bool   `json:"enabled"`
			Site     *string `json:"site"`
			SpoolDir *string `json:"spool_dir"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
			return
		}
		updated, err := s.updateMQTTConfig(func(cur config.MQTTConfig) (config.MQTTConfig, error) {
			next := config.CloneMQTTConfig(cur)
			if req.Enabled != nil {
				next.Enabled = *req.Enabled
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
			return next, nil
		})
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "lưu cấu hình chung MQTT thất bại: "+err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":        true,
			"enabled":   updated.Enabled,
			"site":      updated.Site,
			"spool_dir": updated.SpoolDir,
		})
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

// handleMQTTTest handles POST /api/mqtt/test (Admin only).
// Accepts {profile_id?, profile?}. Hydrates stored decrypted secrets in memory
// ONLY for the single-shot test when a draft profile leaves secret fields empty
// or "***" and matches an existing stored profile ID.
func (s *Server) handleMQTTTest(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if s.mqttRelay == nil {
		writeErr(w, http.StatusServiceUnavailable, "mqtt relay unavailable")
		return
	}
	var req struct {
		ProfileID string              `json:"profile_id"`
		Profile   *config.MQTTProfile `json:"profile"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}

	cur := s.mqttRelay.Config()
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
			writeErr(w, http.StatusNotFound, fmt.Sprintf("profile %q not found", id))
			return
		}
	} else {
		writeErr(w, http.StatusBadRequest, "profile_id or profile is required")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	res := s.mqttRelay.TestProfile(ctx, target)
	res.Error = sanitizeMQTTSecretErr(res.Error, target)
	res.PayloadPreview = sanitizeMQTTSecretErr(res.PayloadPreview, target)
	writeJSON(w, http.StatusOK, res)
}

// handleMQTTPreview handles POST /api/mqtt/preview (Admin only).
// Runs zero-I/O route evaluation and topic/payload rendering.
func (s *Server) handleMQTTPreview(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if s.mqttRelay == nil {
		writeErr(w, http.StatusServiceUnavailable, "mqtt relay unavailable")
		return
	}
	var req struct {
		ProfileID   string              `json:"profile_id"`
		Profile     *config.MQTTProfile `json:"profile"`
		SampleEvent *eventbus.Event     `json:"sample_event"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}

	cur := s.mqttRelay.Config()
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
			writeErr(w, http.StatusNotFound, fmt.Sprintf("profile %q not found", id))
			return
		}
	} else {
		writeErr(w, http.StatusBadRequest, "profile or profile_id is required")
		return
	}

	now := time.Now().UTC()
	ev := eventbus.Event{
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

	res := s.mqttRelay.PreviewEvent(target, ev, nil)
	writeJSON(w, http.StatusOK, res)
}

// handleMQTTProfileReconnect handles POST /api/mqtt/profiles/reconnect (Admin only).
func (s *Server) handleMQTTProfileReconnect(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if s.mqttRelay == nil {
		writeErr(w, http.StatusServiceUnavailable, "mqtt relay unavailable")
		return
	}
	var req struct {
		ID string `json:"id"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&req)
	}
	id := strings.TrimSpace(req.ID)
	if id == "" {
		id = strings.TrimSpace(r.URL.Query().Get("id"))
	}
	if id == "" {
		writeErr(w, http.StatusBadRequest, "id is required")
		return
	}
	if err := s.mqttRelay.ReconnectProfile(id); err != nil {
		switch {
		case errors.Is(err, mqttrelay.ErrProfileNotFound):
			writeErr(w, http.StatusNotFound, err.Error())
		case errors.Is(err, mqttrelay.ErrProfileDisabled):
			writeErr(w, http.StatusBadRequest, err.Error())
		default:
			writeErr(w, http.StatusInternalServerError, err.Error())
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleMQTTProfileFlushSpool handles POST /api/mqtt/profiles/flush-spool (Admin only).
func (s *Server) handleMQTTProfileFlushSpool(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if s.mqttRelay == nil {
		writeErr(w, http.StatusServiceUnavailable, "mqtt relay unavailable")
		return
	}
	var req struct {
		ID string `json:"id"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&req)
	}
	id := strings.TrimSpace(req.ID)
	if id == "" {
		id = strings.TrimSpace(r.URL.Query().Get("id"))
	}
	if id == "" {
		writeErr(w, http.StatusBadRequest, "id is required")
		return
	}
	if err := s.mqttRelay.FlushSpool(id); err != nil {
		switch {
		case errors.Is(err, mqttrelay.ErrProfileNotFound):
			writeErr(w, http.StatusNotFound, err.Error())
		case errors.Is(err, mqttrelay.ErrProfileDisabled):
			writeErr(w, http.StatusBadRequest, err.Error())
		default:
			writeErr(w, http.StatusInternalServerError, err.Error())
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleMQTTRecent handles GET /api/mqtt/recent?profile_id=<id>&limit=30 (Admin only).
func (s *Server) handleMQTTRecent(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if s.mqttRelay == nil {
		writeErr(w, http.StatusServiceUnavailable, "mqtt relay unavailable")
		return
	}
	profileID := strings.TrimSpace(r.URL.Query().Get("profile_id"))
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 {
		limit = 30
	}
	if limit > 100 {
		limit = 100
	}
	msgs := s.mqttRelay.RecentMessages(profileID, limit)
	if msgs == nil {
		msgs = []mqttrelay.RecentMessage{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"messages": msgs,
	})
}
