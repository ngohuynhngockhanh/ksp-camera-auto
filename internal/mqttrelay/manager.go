package mqttrelay

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/eventbus"
)

// Compile-time verification that *Manager satisfies eventbus.MQTTRelay.
var _ eventbus.MQTTRelay = (*Manager)(nil)

type desiredProfileSpec struct {
	profile     config.MQTTProfile
	virtual     bool
	fingerprint string
}

// Manager supervises independent per-broker MQTT workers, handles legacy
// events.mqtt_* compatibility bridging, hot-reloads only modified profiles,
// and exposes runtime diagnostics, dry-run preview, single-shot test, and
// manual publish methods for HTTP/MCP layers.
type Manager struct {
	mu           sync.RWMutex
	opts         Options
	boxID        string
	cfg          config.MQTTConfig
	legacyEvents config.EventsConfig
	desired      []desiredProfileSpec
	workers      map[string]*profileWorker
	started      bool
	closed       bool

	// Package-internal hooks for deterministic unit tests.
	clientFactory        func(*mqtt.ClientOptions) mqtt.Client
	nowFn                func() time.Time
	backoffBase          time.Duration
	backoffMax           time.Duration
	spillDisconnectDelay time.Duration
	spillBatchInterval   time.Duration
	heartbeatOverride    time.Duration
}

// New constructs a new multi-broker MQTT Relay Manager. Call SetConfig and
// Start to launch active profile workers, and Close to shut down cleanly.
func New(opts Options) *Manager {
	boxID := strings.TrimSpace(opts.BoxID)
	return &Manager{
		opts:    opts,
		boxID:   boxID,
		workers: make(map[string]*profileWorker),
		nowFn:   time.Now,
	}
}

func (m *Manager) now() time.Time {
	m.mu.RLock()
	fn := m.nowFn
	m.mu.RUnlock()
	if fn != nil {
		return fn().UTC()
	}
	return time.Now().UTC()
}

func (m *Manager) effectiveBoxIDLocked() string {
	if m.boxID != "" {
		return m.boxID
	}
	if b := strings.TrimSpace(m.legacyEvents.BoxID); b != "" {
		return b
	}
	return "kspcam_edge"
}

// Start launches supervised workers for all currently configured active
// profiles. It is idempotent and safe to call before or after SetConfig.
func (m *Manager) Start() {
	m.mu.Lock()
	if m.closed || m.started {
		m.mu.Unlock()
		return
	}
	m.started = true
	toStop, toStart := m.planReconcileLocked()
	m.mu.Unlock()

	for _, w := range toStop {
		w.Stop()
	}
	for _, w := range toStart {
		w.Start()
	}
}

// SetConfig updates the multi-broker MQTTConfig and legacy EventsConfig,
// synthesizing the virtual "legacy-default" profile when needed, and
// hot-reloading ONLY profiles whose effective configuration changed (unchanged
// active profiles keep their live MQTT socket open!).
func (m *Manager) SetConfig(mqttCfg config.MQTTConfig, legacyEvents config.EventsConfig) {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.cfg = config.CloneMQTTConfig(mqttCfg)
	for i := range m.cfg.Profiles {
		config.ApplyMQTTProfileDefaults(&m.cfg.Profiles[i])
	}
	m.legacyEvents = legacyEvents
	if m.opts.BoxID == "" && strings.TrimSpace(legacyEvents.BoxID) != "" {
		m.boxID = strings.TrimSpace(legacyEvents.BoxID)
	}

	m.desired = m.buildDesiredSpecsLocked()

	var toStop, toStart []*profileWorker
	if m.started {
		toStop, toStart = m.planReconcileLocked()
	}
	m.mu.Unlock()

	for _, w := range toStop {
		w.Stop()
	}
	for _, w := range toStart {
		w.Start()
	}
}

func (m *Manager) buildDesiredSpecsLocked() []desiredProfileSpec {
	boxID := m.effectiveBoxIDLocked()
	site := strings.TrimSpace(m.cfg.Site)
	spoolDir := strings.TrimSpace(m.cfg.SpoolDir)

	// Legacy Compatibility Bridge: when multi-broker mqtt is disabled and has
	// zero configured profiles, but legacy events.mqtt_enabled is true,
	// synthesize virtual profile "legacy-default" preserving exact legacy wire
	// behavior.
	if !m.cfg.Enabled && len(m.cfg.Profiles) == 0 && m.legacyEvents.MQTTEnabled {
		p := synthesizeLegacyProfile(m.legacyEvents)
		return []desiredProfileSpec{
			{
				profile:     p,
				virtual:     true,
				fingerprint: profileFingerprint(p, boxID, "", ""),
			},
		}
	}

	specs := make([]desiredProfileSpec, 0, len(m.cfg.Profiles))
	seenIDs := make(map[string]struct{}, len(m.cfg.Profiles))
	for _, raw := range m.cfg.Profiles {
		p := config.CloneMQTTProfile(raw)
		config.ApplyMQTTProfileDefaults(&p)
		if p.ID == "" {
			continue
		}
		if _, dup := seenIDs[p.ID]; dup {
			continue
		}
		seenIDs[p.ID] = struct{}{}
		specs = append(specs, desiredProfileSpec{
			profile:     p,
			virtual:     false,
			fingerprint: profileFingerprint(p, boxID, site, spoolDir),
		})
	}
	return specs
}

func synthesizeLegacyProfile(ev config.EventsConfig) config.MQTTProfile {
	host := strings.TrimSpace(ev.MQTTBrokerHost)
	if host == "" {
		host = "127.0.0.1"
	}
	port := ev.MQTTBrokerPort
	if port <= 0 {
		port = 12369
	}
	prefix := strings.TrimSpace(ev.MQTTTopicPrefix)
	if prefix == "" {
		prefix = "kspcam/events"
	}
	authMode := "none"
	if strings.TrimSpace(ev.MQTTUsername) != "" || strings.TrimSpace(ev.MQTTPassword) != "" {
		authMode = "standard"
	}
	snapPolicy := "url_only"
	if ev.MQTTIncludeSnapshot {
		snapPolicy = "thumbnail_b64"
	}
	p := config.MQTTProfile{
		ID:                   legacyProfileID,
		Name:                 "Legacy MQTT (events.mqtt_*)",
		Enabled:              true,
		Preset:               "local_redbida",
		BrokerURL:            fmt.Sprintf("tcp://%s:%d", host, port),
		AuthMode:             authMode,
		Username:             strings.TrimSpace(ev.MQTTUsername),
		Password:             ev.MQTTPassword,
		KeepAliveSec:         25,
		PingTimeoutSec:       8,
		WriteTimeoutSec:      5,
		ConnectTimeoutSec:    5,
		QoS:                  0,
		Retain:               false,
		LWTEnabled:           false,
		HeartbeatIntervalSec: -1,
		TopicPrefix:          prefix,
		TopicTemplate:        "{prefix}/{box_id}/{device_id}/ch{channel}/{event_type}",
		PayloadPreset:        "kspcam_v2",
		SnapshotPolicy:       snapPolicy,
		MaxSnapshotKB:        64,
		RAMQueueSize:         128,
		SpoolEnabled:         false,
		PublishInventory:     false,
	}
	config.ApplyMQTTProfileDefaults(&p)
	return p
}

func profileFingerprint(p config.MQTTProfile, boxID, site, spoolDir string) string {
	// Include decrypted secrets so changing a password/prefix/secret triggers reload.
	type fpInput struct {
		BoxID          string
		Site           string
		SpoolDir       string
		Profile        config.MQTTProfile
		PassPlain      string
		PrefixPlain    string
		APISecretPlain string
		HMACPlain      string
	}
	san := config.CloneMQTTProfile(p)
	san.Password = ""
	san.ClientIDPrefix = ""
	san.APISecret = ""
	san.Commands.HMACSecret = ""

	b, _ := json.Marshal(fpInput{
		BoxID:          boxID,
		Site:           site,
		SpoolDir:       spoolDir,
		Profile:        san,
		PassPlain:      decryptSecret(p.Password),
		PrefixPlain:    decryptSecret(p.ClientIDPrefix),
		APISecretPlain: decryptSecret(p.APISecret),
		HMACPlain:      decryptSecret(p.Commands.HMACSecret),
	})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func (m *Manager) isProfileActiveLocked(spec desiredProfileSpec) bool {
	if spec.virtual {
		return spec.profile.Enabled
	}
	return m.cfg.Enabled && spec.profile.Enabled
}

func (m *Manager) planReconcileLocked() (toStop []*profileWorker, toStart []*profileWorker) {
	boxID := m.effectiveBoxIDLocked()
	site := strings.TrimSpace(m.cfg.Site)
	spoolDir := strings.TrimSpace(m.cfg.SpoolDir)

	activeDesired := make(map[string]desiredProfileSpec)
	for _, spec := range m.desired {
		if m.isProfileActiveLocked(spec) {
			activeDesired[spec.profile.ID] = spec
		}
	}

	// Stop workers removed, disabled, or changed.
	for id, w := range m.workers {
		spec, keep := activeDesired[id]
		if !keep || w.fingerprint != spec.fingerprint {
			delete(m.workers, id)
			toStop = append(toStop, w)
		}
	}

	// Create workers for newly enabled or changed active profiles.
	for _, spec := range m.desired {
		if !m.isProfileActiveLocked(spec) {
			continue
		}
		if _, exists := m.workers[spec.profile.ID]; exists {
			continue // Unchanged active profile keeps its live MQTT socket!
		}
		wSite := site
		wSpoolDir := spoolDir
		if spec.virtual {
			wSite = ""
			wSpoolDir = ""
		}
		w := newProfileWorker(workerConfig{
			profile:              spec.profile,
			virtual:              spec.virtual,
			fingerprint:          spec.fingerprint,
			boxID:                boxID,
			site:                 wSite,
			spoolDir:             wSpoolDir,
			version:              m.opts.Version,
			deviceLookup:         m.opts.DeviceLookup,
			deviceList:           m.opts.DeviceList,
			telemetryProvider:    m.opts.TelemetryProvider,
			commandHandler:       m.opts.CommandHandler,
			proxyDialer:          m.opts.ProxyDialer,
			clientFactory:        m.clientFactory,
			nowFn:                m.nowFn,
			backoffBase:          m.backoffBase,
			backoffMax:           m.backoffMax,
			spillDisconnectDelay: m.spillDisconnectDelay,
			spillBatchInterval:   m.spillBatchInterval,
			heartbeatInterval:    m.heartbeatOverride,
		})
		m.workers[spec.profile.ID] = w
		toStart = append(toStart, w)
	}

	return toStop, toStart
}

// PublishEvent fans out ev non-blockingly to every active profile worker.
// Implements eventbus.MQTTRelay.
func (m *Manager) PublishEvent(ev eventbus.Event, snapReady <-chan struct{}, getSnap func(string) ([]byte, bool)) {
	m.mu.RLock()
	if m.closed || len(m.workers) == 0 {
		m.mu.RUnlock()
		return
	}
	workers := make([]*profileWorker, 0, len(m.workers))
	for _, w := range m.workers {
		workers = append(workers, w)
	}
	m.mu.RUnlock()

	for _, w := range workers {
		w.Enqueue(ev, snapReady, getSnap)
	}
}

// HasActiveProfiles reports whether at least one broker profile (configured or
// legacy-default) is active. Implements eventbus.MQTTRelay.
func (m *Manager) HasActiveProfiles() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.closed {
		return false
	}
	for _, spec := range m.desired {
		if m.isProfileActiveLocked(spec) {
			return true
		}
	}
	return false
}

// ConnectedCount returns (connected, total) across active profiles.
// Implements eventbus.MQTTRelay.
func (m *Manager) ConnectedCount() (connected, total int) {
	m.mu.RLock()
	if m.closed {
		m.mu.RUnlock()
		return 0, 0
	}
	for _, spec := range m.desired {
		if m.isProfileActiveLocked(spec) {
			total++
		}
	}
	workers := make([]*profileWorker, 0, len(m.workers))
	for _, w := range m.workers {
		workers = append(workers, w)
	}
	m.mu.RUnlock()

	for _, w := range workers {
		if w.Status().Connected {
			connected++
		}
	}
	return connected, total
}

// Close gracefully shuts down all workers (sending retained offline status and
// flushing spoolable RAM items to Tier-2 disk when enabled). Safe to call
// multiple times. Implements eventbus.MQTTRelay.
func (m *Manager) Close() {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.closed = true
	workers := make([]*profileWorker, 0, len(m.workers))
	for id, w := range m.workers {
		workers = append(workers, w)
		delete(m.workers, id)
	}
	m.mu.Unlock()

	var wg sync.WaitGroup
	for _, w := range workers {
		wg.Add(1)
		go func(pw *profileWorker) {
			defer wg.Done()
			pw.Stop()
		}(w)
	}
	wg.Wait()
}

// Config returns a deep copy of the active multi-broker MQTTConfig.
func (m *Manager) Config() config.MQTTConfig {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return config.CloneMQTTConfig(m.cfg)
}

// Statuses returns the ordered live status snapshot of all configured (and
// virtual legacy-default, if active) profiles.
func (m *Manager) Statuses() []ProfileStatus {
	m.mu.RLock()
	specs := append([]desiredProfileSpec(nil), m.desired...)
	boxID := m.effectiveBoxIDLocked()
	workers := make(map[string]*profileWorker, len(m.workers))
	for k, v := range m.workers {
		workers[k] = v
	}
	masterEnabled := m.cfg.Enabled
	now := m.nowFn
	m.mu.RUnlock()

	nowT := time.Now().UTC()
	if now != nil {
		nowT = now().UTC()
	}

	out := make([]ProfileStatus, 0, len(specs))
	for _, spec := range specs {
		if w, ok := workers[spec.profile.ID]; ok {
			out = append(out, w.Status())
			continue
		}
		_, masked, _ := resolveClientID(spec.profile, boxID, nowT, false)
		state := StateDisabled
		if (spec.virtual || masterEnabled) && spec.profile.Enabled {
			state = StateStopped
		}
		out = append(out, ProfileStatus{
			ID:             spec.profile.ID,
			Name:           spec.profile.Name,
			Enabled:        spec.profile.Enabled,
			Virtual:        spec.virtual,
			BrokerURL:      spec.profile.BrokerURL,
			AuthMode:       spec.profile.AuthMode,
			ClientIDMasked: masked,
			State:          state,
			Connected:      false,
		})
	}
	return out
}

// ProfileStatus returns the live status of a single profile by ID.
func (m *Manager) ProfileStatus(id string) (ProfileStatus, bool) {
	id = strings.TrimSpace(id)
	for _, st := range m.Statuses() {
		if st.ID == id {
			return st, true
		}
	}
	return ProfileStatus{}, false
}

// RecentMessages returns up to limit newest publish records for profileID (or
// merged newest-first across all profiles when profileID is empty).
func (m *Manager) RecentMessages(profileID string, limit int) []RecentMessage {
	if limit <= 0 {
		limit = recentMessagesCap
	}
	profileID = strings.TrimSpace(profileID)

	m.mu.RLock()
	if profileID != "" {
		w := m.workers[profileID]
		m.mu.RUnlock()
		if w == nil {
			return []RecentMessage{}
		}
		res := w.RecentMessages(limit)
		if res == nil {
			return []RecentMessage{}
		}
		return res
	}
	workers := make([]*profileWorker, 0, len(m.workers))
	for _, w := range m.workers {
		workers = append(workers, w)
	}
	m.mu.RUnlock()

	var merged []RecentMessage
	for _, w := range workers {
		merged = append(merged, w.RecentMessages(limit)...)
	}
	sort.Slice(merged, func(i, j int) bool {
		return merged[i].TS.After(merged[j].TS)
	})
	if len(merged) > limit {
		merged = merged[:limit]
	}
	if merged == nil {
		return []RecentMessage{}
	}
	return merged
}

// CommandAudit returns up to limit newest Phase 3 command audit entries for
// profileID (or merged newest-first across all profiles when profileID == "").
func (m *Manager) CommandAudit(profileID string, limit int) []CommandAuditEntry {
	if limit <= 0 {
		limit = commandAuditCap
	}
	profileID = strings.TrimSpace(profileID)

	m.mu.RLock()
	if profileID != "" {
		w := m.workers[profileID]
		m.mu.RUnlock()
		if w == nil {
			return []CommandAuditEntry{}
		}
		res := w.CommandAudit(limit)
		if res == nil {
			return []CommandAuditEntry{}
		}
		return res
	}
	workers := make([]*profileWorker, 0, len(m.workers))
	for _, w := range m.workers {
		workers = append(workers, w)
	}
	m.mu.RUnlock()

	var merged []CommandAuditEntry
	for _, w := range workers {
		merged = append(merged, w.CommandAudit(limit)...)
	}
	sort.Slice(merged, func(i, j int) bool {
		return merged[i].TS.After(merged[j].TS)
	})
	if len(merged) > limit {
		merged = merged[:limit]
	}
	if merged == nil {
		return []CommandAuditEntry{}
	}
	return merged
}

// ReconnectProfile forces an immediate reconnect attempt for profile id.
func (m *Manager) ReconnectProfile(id string) error {
	id = strings.TrimSpace(id)
	m.mu.RLock()
	w, ok := m.workers[id]
	exists := m.hasDesiredLocked(id)
	m.mu.RUnlock()
	if !ok {
		if exists {
			return ErrProfileDisabled
		}
		return ErrProfileNotFound
	}
	w.TriggerReconnect()
	return nil
}

// FlushSpool clears both Tier-1 RAM and Tier-2 disk spool for profile id.
func (m *Manager) FlushSpool(id string) error {
	id = strings.TrimSpace(id)
	m.mu.RLock()
	w, ok := m.workers[id]
	exists := m.hasDesiredLocked(id)
	m.mu.RUnlock()
	if !ok {
		if exists {
			return ErrProfileDisabled
		}
		return ErrProfileNotFound
	}
	return w.FlushSpool()
}

func (m *Manager) hasDesiredLocked(id string) bool {
	for _, spec := range m.desired {
		if spec.profile.ID == id {
			return true
		}
	}
	return false
}

// PublishManual performs a size-capped (<= 64 KB), wildcard-free synchronous
// publish on an active profile worker.
func (m *Manager) PublishManual(ctx context.Context, profileID, topic string, payload []byte, qos byte, retain bool) error {
	if len(payload) > MaxManualPublishBytes {
		return fmt.Errorf("%w: %d bytes > %d max", ErrPayloadTooLarge, len(payload), MaxManualPublishBytes)
	}
	if err := ValidateTopic(topic); err != nil {
		return err
	}
	if qos > 1 {
		return ErrInvalidQoS
	}

	profileID = strings.TrimSpace(profileID)
	m.mu.RLock()
	w, ok := m.workers[profileID]
	exists := m.hasDesiredLocked(profileID)
	m.mu.RUnlock()
	if !ok {
		if exists {
			return ErrProfileDisabled
		}
		return ErrProfileNotFound
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return w.publishDirect(ctx, topic, qos, retain, payload, false)
}

// PublishInventoryNow triggers an immediate retained camera inventory publish
// on all connected profiles with PublishInventory == true.
func (m *Manager) PublishInventoryNow() {
	m.mu.RLock()
	workers := make([]*profileWorker, 0, len(m.workers))
	for _, w := range m.workers {
		if w.profile.PublishInventory {
			workers = append(workers, w)
		}
	}
	m.mu.RUnlock()

	for _, w := range workers {
		w.TriggerInventory()
	}
}

// PreviewEvent runs a zero-I/O dry-run route evaluation and topic/payload
// rendering for profile p and sample event ev, adding a WAN bandwidth warning
// when the rendered payload exceeds 2048 bytes.
func (m *Manager) PreviewEvent(p config.MQTTProfile, ev eventbus.Event, dev *config.Device) PreviewResult {
	config.ApplyMQTTProfileDefaults(&p)

	m.mu.RLock()
	boxID := m.effectiveBoxIDLocked()
	site := strings.TrimSpace(m.cfg.Site)
	lookup := m.opts.DeviceLookup
	m.mu.RUnlock()

	if dev == nil && lookup != nil && strings.TrimSpace(ev.DeviceID) != "" {
		if found, ok := lookup(ev.DeviceID); ok {
			dCopy := found
			dev = &dCopy
		}
	}

	if ev.BoxID == "" {
		ev.BoxID = boxID
	}
	if ev.EventType == "" {
		ev.EventType = eventbus.EventHuman
	}
	if ev.State == "" {
		ev.State = eventbus.StateStart
	}
	if ev.ReceivedAt.IsZero() {
		ev.ReceivedAt = m.now()
	}
	if ev.Timestamp == "" {
		ev.Timestamp = ev.ReceivedAt.Format(time.RFC3339)
	}

	re := NewRouteEngine(p.Routes)
	dec := re.PreviewMatch(ev, dev)
	if !dec.Matched {
		return PreviewResult{Matched: false}
	}

	var snapBytes []byte
	if len(ev.SnapshotBytes) > 0 {
		snapBytes = ev.SnapshotBytes
	}

	rendered, err := renderEvent(p, nil, boxID, site, ev, dev, snapBytes, dec)
	if err != nil {
		return PreviewResult{
			Matched:  true,
			RuleName: dec.RuleName,
			Warning:  redactSecrets(err.Error(), profileSecrets(p)...),
		}
	}

	warning := ""
	if len(rendered.Payload) > WANPayloadWarnBytes {
		warning = fmt.Sprintf("Payload size %d bytes exceeds recommended %d-byte WAN/FRPC threshold", len(rendered.Payload), WANPayloadWarnBytes)
	}

	return PreviewResult{
		Matched:      true,
		RuleName:     dec.RuleName,
		Topic:        rendered.Topic,
		ScalarTopic:  rendered.ScalarTopic,
		Payload:      string(rendered.Payload),
		PayloadBytes: len(rendered.Payload),
		Warning:      warning,
	}
}

// TestProfile performs an isolated, single-shot timed CONNECT -> PUBLISH
// (waiting for PUBACK when QoS 1) -> DISCONNECT against p.BrokerURL without
// disturbing any active worker session. Plaintext secrets are NEVER exposed in
// the returned TestResult.
func (m *Manager) TestProfile(ctx context.Context, p config.MQTTProfile) TestResult {
	if ctx == nil {
		ctx = context.Background()
	}
	config.ApplyMQTTProfileDefaults(&p)
	secrets := profileSecrets(p)

	m.mu.RLock()
	boxID := m.effectiveBoxIDLocked()
	site := strings.TrimSpace(m.cfg.Site)
	proxyDialer := m.opts.ProxyDialer
	factory := m.clientFactory
	m.mu.RUnlock()

	if factory == nil {
		factory = mqtt.NewClient
	}

	now := m.now()
	sampleEv := eventbus.Event{
		ID:         fmt.Sprintf("ev_test_%d", now.Unix()),
		BoxID:      boxID,
		DeviceID:   "test-camera",
		DeviceName: "Test Camera",
		Vendor:     "system",
		Host:       "127.0.0.1",
		Channel:    1,
		ChannelKey: "CH1",
		EventType:  eventbus.EventHuman,
		State:      eventbus.StatePulse,
		Source:     "test",
		Summary:    "kspcam MQTT relay connectivity test",
		Timestamp:  now.Format(time.RFC3339),
		ReceivedAt: now,
	}

	rendered, err := renderEvent(p, nil, boxID, site, sampleEv, nil, nil, RouteDecision{Matched: true, RuleName: "test"})
	if err != nil {
		return TestResult{
			OK:    false,
			Error: redactSecrets(err.Error(), secrets...),
		}
	}

	payloadPreview := string(rendered.Payload)
	if len(payloadPreview) > recentPayloadPreviewCap {
		payloadPreview = payloadPreview[:recentPayloadPreviewCap] + "...(truncated)"
	}

	res := TestResult{
		ResolvedTopic:  rendered.Topic,
		ScalarTopic:    rendered.ScalarTopic,
		PayloadPreview: redactSecrets(payloadPreview, secrets...),
		PayloadBytes:   len(rendered.Payload),
	}

	opts, maskedID, err := buildPahoOptions(p, boxID, site, now, true, proxyDialer, "", nil, nil)
	res.ResolvedClientIDMasked = maskedID
	if err != nil {
		res.Error = redactSecrets(err.Error(), secrets...)
		return res
	}

	cl := factory(opts)
	defer cl.Disconnect(150)

	// 1. Timed CONNECT
	connStart := time.Now()
	connTok := cl.Connect()
	connTimeout := time.Duration(p.ConnectTimeoutSec)*time.Second + 500*time.Millisecond
	connTimer := time.NewTimer(connTimeout)
	select {
	case <-connTok.Done():
	case <-connTimer.C:
		res.ConnectMS = time.Since(connStart).Milliseconds()
		res.Error = fmt.Sprintf("connect timed out after %ds", p.ConnectTimeoutSec)
		return res
	case <-ctx.Done():
		res.ConnectMS = time.Since(connStart).Milliseconds()
		res.Error = redactSecrets(ctx.Err().Error(), secrets...)
		return res
	}
	if !connTimer.Stop() {
		select {
		case <-connTimer.C:
		default:
		}
	}
	res.ConnectMS = time.Since(connStart).Milliseconds()

	if connTok.Error() != nil || !cl.IsConnected() {
		errMsg := "broker connection failed"
		if connTok.Error() != nil {
			errMsg = connTok.Error().Error()
		}
		res.Error = redactSecrets(errMsg, secrets...)
		return res
	}

	// 2. Timed PUBLISH (waits for PUBACK when QoS == 1)
	qos := byte(p.QoS)
	if qos > 1 {
		qos = 1
	}
	pubStart := time.Now()
	pubTok := cl.Publish(rendered.Topic, qos, false, rendered.Payload)
	pubTimeout := time.Duration(p.WriteTimeoutSec) * time.Second
	if pubTimeout <= 0 {
		pubTimeout = 5 * time.Second
	}
	pubTimer := time.NewTimer(pubTimeout)
	select {
	case <-pubTok.Done():
	case <-pubTimer.C:
		res.PublishMS = time.Since(pubStart).Milliseconds()
		res.Error = fmt.Sprintf("publish timed out after %ds", p.WriteTimeoutSec)
		return res
	case <-ctx.Done():
		res.PublishMS = time.Since(pubStart).Milliseconds()
		res.Error = redactSecrets(ctx.Err().Error(), secrets...)
		return res
	}
	if !pubTimer.Stop() {
		select {
		case <-pubTimer.C:
		default:
		}
	}
	res.PublishMS = time.Since(pubStart).Milliseconds()

	if pubTok.Error() != nil {
		res.Error = redactSecrets(pubTok.Error().Error(), secrets...)
		return res
	}

	// Optional scalar /state test packet (non-retained so test never pollutes broker LRU).
	if rendered.ScalarTopic != "" && len(rendered.ScalarPayload) > 0 {
		sTok := cl.Publish(rendered.ScalarTopic, qos, false, rendered.ScalarPayload)
		if !sTok.WaitTimeout(pubTimeout) || sTok.Error() != nil {
			errMsg := "scalar state publish failed"
			if sTok.Error() != nil {
				errMsg = sTok.Error().Error()
			}
			res.Error = redactSecrets(errMsg, secrets...)
			return res
		}
	}

	res.OK = true
	return res
}

// Check helper used internally when returning errors.
var _ = errors.Is
