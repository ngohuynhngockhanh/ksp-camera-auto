// Package eventbus implements the unified EventBus V2 for kspcam.
//
// It combines:
//  1. A pluggable multi-vendor Supervisor & Collector Registry with hot
//     start/stop, inventory reconciliation, jittered exponential backoff, and
//     debounced camera_offline/camera_online lifecycle events.
//  2. Inbound HTTP Webhook & AI sidecar ingestion.
//  3. Two-stage deduplication & per-(device, channel, event_type) cooldown
//     that always passes clear ("end") and connectivity transitions.
//  4. A RAM-safe metadata-only 200-event ring buffer paired with a bounded
//     JPEG snapshot LRU (default 20 items, hard 3 MiB cap) and an async
//     2-worker on-demand snapshot capture pool.
//  5. Bounded drop-oldest async sinks: SSE, MQTT, inut-bida-hub HTTP batch
//     push, Telegram Bot (sendPhoto/sendMessage), HMAC-SHA256 signed Outbound
//     Webhooks, and internal Go hooks.
package eventbus

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/raysharp"
)

// Bus manages multi-vendor event collection, webhook ingestion, two-stage
// dedup/cooldown, bounded snapshot caching, SSE broadcasting, and async sinks.
type Bus struct {
	mu               sync.RWMutex
	cfg              config.EventsConfig
	inv              *config.Inventory
	events           []Event
	dedup            map[string]time.Time
	cooldown         map[string]time.Time
	subs             map[chan Event]struct{}
	hooks            []func(Event)
	storeHook        func(Event)
	onConfigSave     func(config.EventsConfig) error
	snapshotFetcher  SnapshotFetcher
	localCollectors  map[string]CollectorFunc
	localFallbackSet bool
	localFallbackFn  CollectorFunc

	snapshots *snapshotLRU

	mqttClient            mqtt.Client
	mqttRelay             MQTTRelay
	mqttDialMu            sync.Mutex
	mqttLastDialAt        time.Time
	mqttReconnectCooldown time.Duration
	mqttClientFactory     func(*mqtt.ClientOptions) mqtt.Client
	mqttPubFn             func(topic string, payload []byte) error
	mqttReconfCh          chan struct{}
	httpClient            *http.Client

	telegramAPIBase   string
	webhookRetryDelay time.Duration

	snapQueue     *dropOldestQueue[snapshotJob]
	mqttQueue     *dropOldestQueue[Event]
	hubQueue      *dropOldestQueue[Event]
	telegramQueue *dropOldestQueue[telegramJob]
	webhookQueue  *dropOldestQueue[Event]
	hookQueue     *dropOldestQueue[Event]

	totalEvents  int64
	mqttPubCnt   int64
	hubPushCnt   int64
	telegramSent int64
	webhookSent  int64
	lastEventAt  time.Time

	supervisor *Supervisor

	baseCtx    context.Context
	baseCancel context.CancelFunc
	sinkWG     sync.WaitGroup
	stopOnce   sync.Once

	nowFn func() time.Time
}

// New creates a new Event Bus V2 instance and starts its fixed-size async
// snapshot and sink worker pools. Call Start(ctx) to launch supervised camera
// collectors, and Close() to stop all workers cleanly.
func New(cfg config.EventsConfig, inv *config.Inventory) *Bus {
	cfg = normalizeEventsConfig(cfg, "")
	baseCtx, baseCancel := context.WithCancel(context.Background())

	b := &Bus{
		cfg:               cfg,
		inv:               inv,
		events:            make([]Event, 0, cfg.MaxRetainedEvents),
		dedup:             make(map[string]time.Time),
		cooldown:          make(map[string]time.Time),
		subs:              make(map[chan Event]struct{}),
		localCollectors:   make(map[string]CollectorFunc),
		snapshots:             newSnapshotLRU(cfg.MaxSnapshotCache, DefaultMaxSnapshotBytes),
		mqttReconnectCooldown: defaultMQTTReconnectCooldown,
		mqttReconfCh:          make(chan struct{}, 1),
		httpClient:        &http.Client{Timeout: 12 * time.Second},
		telegramAPIBase:   defaultTelegramAPIBase,
		webhookRetryDelay: defaultWebhookRetryDelay,
		snapQueue:         newDropOldestQueue[snapshotJob](snapshotQueueCap),
		mqttQueue:         newDropOldestQueue[Event](mqttQueueCap),
		hubQueue:          newDropOldestQueue[Event](hubQueueCap),
		telegramQueue:     newDropOldestQueue[telegramJob](telegramQueueCap),
		webhookQueue:      newDropOldestQueue[Event](webhookQueueCap),
		hookQueue:         newDropOldestQueue[Event](hookQueueCap),
		baseCtx:           baseCtx,
		baseCancel:        baseCancel,
		nowFn:             time.Now,
	}
	b.supervisor = newSupervisor(b)
	b.startSnapshotWorkers(baseCtx)
	b.startSinkWorkers(baseCtx)
	return b
}

func normalizeEventsConfig(cfg config.EventsConfig, prevBoxID string) config.EventsConfig {
	out := cloneEventsConfig(cfg)
	if strings.TrimSpace(out.BoxID) == "" {
		if prevBoxID != "" {
			out.BoxID = prevBoxID
		} else {
			out.BoxID = detectBoxID()
		}
	}
	if out.PollIntervalSeconds <= 0 {
		out.PollIntervalSeconds = 2
	}
	if out.CooldownSeconds <= 0 {
		out.CooldownSeconds = 5
	}
	if out.MaxSnapshotCache <= 0 {
		out.MaxSnapshotCache = DefaultMaxSnapshotCache
	}
	if strings.TrimSpace(out.MQTTBrokerHost) == "" {
		out.MQTTBrokerHost = "127.0.0.1"
	}
	if out.MQTTBrokerPort <= 0 {
		out.MQTTBrokerPort = 12369
	}
	if strings.TrimSpace(out.MQTTTopicPrefix) == "" {
		out.MQTTTopicPrefix = "kspcam/events"
	}
	if out.TelegramMinIntervalSec <= 0 {
		out.TelegramMinIntervalSec = defaultTelegramMinSec
	}
	if out.WebhookTimeoutSec <= 0 {
		out.WebhookTimeoutSec = defaultWebhookTimeoutSec
	}
	if out.MaxRetainedEvents <= 0 {
		out.MaxRetainedEvents = 200
	}
	return out
}

func detectBoxID() string {
	for _, k := range []string{"INUT_BOX_ID", "BOX_ID"} {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			return v
		}
	}
	if raw, err := os.ReadFile("/etc/tinc/inut/tinc.conf"); err == nil {
		for _, line := range strings.Split(string(raw), "\n") {
			parts := strings.SplitN(strings.TrimSpace(line), "=", 2)
			if len(parts) == 2 && strings.EqualFold(strings.TrimSpace(parts[0]), "Name") {
				if v := strings.TrimSpace(parts[1]); v != "" {
					return v
				}
			}
		}
	}
	if h, err := os.Hostname(); err == nil && strings.TrimSpace(h) != "" {
		return strings.ReplaceAll(strings.TrimSpace(h), "-", "_")
	}
	return "kspcam_edge"
}

func (b *Bus) now() time.Time {
	b.mu.RLock()
	fn := b.nowFn
	b.mu.RUnlock()
	if fn != nil {
		return fn()
	}
	return time.Now()
}

// RegisterCollector registers a Bus-local vendor collector that takes priority
// over the global registry for this Bus instance.
func (b *Bus) RegisterCollector(vendor string, fn CollectorFunc) {
	key := strings.ToLower(strings.TrimSpace(vendor))
	if key == "" {
		return
	}
	b.mu.Lock()
	if fn == nil {
		delete(b.localCollectors, key)
	} else {
		b.localCollectors[key] = fn
	}
	b.mu.Unlock()
}

// RegisterFallbackCollector registers a Bus-local fallback collector that takes
// priority over the global fallback collector for this Bus instance.
func (b *Bus) RegisterFallbackCollector(fn CollectorFunc) {
	b.mu.Lock()
	b.localFallbackSet = true
	b.localFallbackFn = fn
	b.mu.Unlock()
}

func (b *Bus) resolveCollectors(vendor string) (primary CollectorFunc, fallback CollectorFunc) {
	key := strings.ToLower(strings.TrimSpace(vendor))

	b.mu.RLock()
	if fn, ok := b.localCollectors[key]; ok {
		primary = fn
	}
	if b.localFallbackSet {
		fallback = b.localFallbackFn
	}
	hasLocalFallback := b.localFallbackSet
	b.mu.RUnlock()

	if primary == nil || !hasLocalFallback {
		globalRegMu.RLock()
		if primary == nil {
			primary = globalCollectors[key]
		}
		if !hasLocalFallback {
			fallback = globalFallbackFn
		}
		globalRegMu.RUnlock()
	}
	return primary, fallback
}

// Start activates the Supervisor (reconciling collectors against inv.List()
// whenever Enabled is true or toggled true later) and initiates async MQTT
// connection if legacy MQTTEnabled is set and no active MQTTRelay overrides it.
func (b *Bus) Start(ctx context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}
	b.mu.RLock()
	mqttEnabled := b.cfg.MQTTEnabled
	relay := b.mqttRelay
	b.mu.RUnlock()

	if mqttEnabled && (relay == nil || !relay.HasActiveProfiles()) {
		b.signalMQTTReconfigure()
	}
	b.supervisor.Start(ctx)
}

// SetMQTTRelay attaches (or clears when nil) a multi-broker MQTTRelay backend.
// When r != nil and r.HasActiveProfiles() is true, Bus.Publish forwards events
// to r.PublishEvent instead of the legacy single-broker MQTT queue so there are
// zero duplicate deliveries.
func (b *Bus) SetMQTTRelay(r MQTTRelay) {
	b.mu.Lock()
	b.mqttRelay = r
	b.mu.Unlock()
	if r != nil && r.HasActiveProfiles() {
		b.signalMQTTReconfigure()
	}
}

// Close stops all supervised collectors, async sink workers, snapshot workers,
// disconnects any legacy MQTT client, and cleanly closes any attached MQTTRelay.
func (b *Bus) Close() {
	b.stopOnce.Do(func() {
		b.supervisor.Stop()
		b.baseCancel()
		b.sinkWG.Wait()
		b.disconnectMQTTClient()
		b.mu.RLock()
		relay := b.mqttRelay
		b.mu.RUnlock()
		if relay != nil {
			relay.Close()
		}
	})
}

// Stop is an alias for Close so callers using Start/Stop lifecycle naming
// cleanly shut down collectors, sinks, and any attached MQTTRelay.
func (b *Bus) Stop() {
	b.Close()
}

// SetOnConfigSave registers a persistence callback invoked whenever SetConfig
// or UpdateConfig updates the Event Bus configuration.
func (b *Bus) SetOnConfigSave(fn func(config.EventsConfig) error) {
	b.mu.Lock()
	b.onConfigSave = fn
	b.mu.Unlock()
}

// SetStoreHook registers a synchronous persistence hook (e.g. SQLite WAL
// eventstore) invoked outside b.mu for every published event prior to async
// sink fan-out. Panics in fn are recovered so storage issues never disrupt
// live event delivery.
func (b *Bus) SetStoreHook(fn func(Event)) {
	b.mu.Lock()
	b.storeHook = fn
	b.mu.Unlock()
}

func invokeStoreHook(fn func(Event), ev Event) {
	if fn == nil {
		return
	}
	defer func() {
		_ = recover()
	}()
	fn(ev)
}

func isZeroCooldownEventType(canon string) bool {
	return canon == EventTripwireCount || canon == EventLPRBarrier || canon == EventHeatmapSnapshot
}

// SetConfig atomically updates the Event Bus configuration, resizes the
// snapshot LRU, reconfigures MQTT asynchronously, reconciles the Supervisor
// (supporting hot enable/disable after boot), and invokes the configured
// persistence callback if set.
func (b *Bus) SetConfig(cfg config.EventsConfig) error {
	b.mu.Lock()
	prev := b.cfg
	next := normalizeEventsConfig(cfg, prev.BoxID)

	// Preserve existing secrets when callers submit the masked sentinel "***".
	if next.TelegramBotToken == "***" {
		next.TelegramBotToken = prev.TelegramBotToken
	}
	if next.WebhookSecret == "***" {
		next.WebhookSecret = prev.WebhookSecret
	}
	if next.HubSecret == "***" {
		next.HubSecret = prev.HubSecret
	}
	if next.MQTTPassword == "***" {
		next.MQTTPassword = prev.MQTTPassword
	}

	mqttChanged := prev.MQTTEnabled != next.MQTTEnabled ||
		prev.MQTTBrokerHost != next.MQTTBrokerHost ||
		prev.MQTTBrokerPort != next.MQTTBrokerPort ||
		prev.MQTTUsername != next.MQTTUsername ||
		prev.MQTTPassword != next.MQTTPassword

	b.cfg = next
	if len(b.events) > next.MaxRetainedEvents {
		b.events = append([]Event(nil), b.events[len(b.events)-next.MaxRetainedEvents:]...)
	}
	saveFn := b.onConfigSave
	savedCopy := cloneEventsConfig(next)
	b.mu.Unlock()

	b.snapshots.UpdateLimits(next.MaxSnapshotCache, 0)
	if mqttChanged {
		b.signalMQTTReconfigure()
	}
	b.supervisor.Reconcile()

	if saveFn != nil {
		return saveFn(savedCopy)
	}
	return nil
}

// UpdateConfig dynamically updates the Event Bus configuration (backward-compatible
// wrapper around SetConfig).
func (b *Bus) UpdateConfig(cfg config.EventsConfig) {
	_ = b.SetConfig(cfg)
}

// SyncInventory reconciles supervised camera collectors against the latest
// inventory snapshot (adding new cameras, stopping removed/disabled ones, and
// restarting devices whose host, port, vendor, credentials, or proxy changed).
func (b *Bus) SyncInventory() {
	b.supervisor.Reconcile()
}

// GetConfig returns a deep copy of the current EventsConfig.
func (b *Bus) GetConfig() config.EventsConfig {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return cloneEventsConfig(b.cfg)
}

// CollectorStatuses returns a sorted snapshot of supervised collector health.
func (b *Bus) CollectorStatuses() []CollectorStatus {
	return b.supervisor.CollectorStatuses()
}

// Status returns the current runtime status, counters, snapshot cache stats,
// and supervised collector statuses of the Event Bus.
func (b *Bus) Status() Status {
	return b.GetStatus()
}

// GetStatus returns the current status and metrics of the Event Bus.
func (b *Bus) GetStatus() Status {
	snapCount, snapBytes := b.snapshots.Stats()
	collectors := b.supervisor.CollectorStatuses()

	b.mu.RLock()
	relay := b.mqttRelay
	b.mu.RUnlock()

	var (
		relayActive   bool
		profilesConn  int
		profilesTotal int
	)
	if relay != nil {
		relayActive = relay.HasActiveProfiles()
		profilesConn, profilesTotal = relay.ConnectedCount()
	}

	b.mu.RLock()
	defer b.mu.RUnlock()
	legacyConn := b.mqttClient != nil && b.mqttClient.IsConnected()
	mqttConn := legacyConn || profilesConn > 0
	return Status{
		Enabled:               b.cfg.Enabled,
		BoxID:                 b.cfg.BoxID,
		PollIntervalSeconds:   b.cfg.PollIntervalSeconds,
		CooldownSeconds:       b.cfg.CooldownSeconds,
		CaptureSnapshots:      b.cfg.CaptureSnapshots,
		MaxSnapshotCache:      b.cfg.MaxSnapshotCache,
		SnapshotCacheCount:    snapCount,
		SnapshotCacheBytes:    snapBytes,
		MQTTEnabled:           b.cfg.MQTTEnabled || relayActive,
		MQTTConnected:         mqttConn,
		MQTTProfilesConnected: profilesConn,
		MQTTProfilesTotal:     profilesTotal,
		MQTTBroker:            fmt.Sprintf("%s:%d", b.cfg.MQTTBrokerHost, b.cfg.MQTTBrokerPort),
		MQTTTopicPrefix:       b.cfg.MQTTTopicPrefix,
		MQTTIncludeSnapshot:   b.cfg.MQTTIncludeSnapshot,
		HubPushEnabled:        b.cfg.HubPushEnabled,
		HubURL:                b.cfg.HubURL,
		TelegramEnabled:       b.cfg.TelegramEnabled,
		TelegramSent:          b.telegramSent,
		WebhookEnabled:        b.cfg.WebhookEnabled,
		WebhookURL:            b.cfg.WebhookURL,
		WebhookSent:           b.webhookSent,
		TotalEvents:           b.totalEvents,
		MQTTPublished:         b.mqttPubCnt,
		HubPushed:             b.hubPushCnt,
		RetainedCount:         len(b.events),
		LastEventAt:           b.lastEventAt,
		Collectors:            collectors,
	}
}

// ListEvents returns retained metadata-only events (newest first), optionally
// filtered by deviceID and eventType, up to limit.
func (b *Bus) ListEvents(deviceID, eventType string, limit int) []Event {
	b.mu.RLock()
	defer b.mu.RUnlock()
	if limit <= 0 || limit > len(b.events) {
		limit = len(b.events)
	}
	var out []Event
	for i := len(b.events) - 1; i >= 0 && len(out) < limit; i-- {
		ev := b.events[i]
		if deviceID != "" && !strings.EqualFold(ev.DeviceID, deviceID) {
			continue
		}
		if eventType != "" && !matchesEventTypeFilter(ev.EventType, []string{eventType}) {
			continue
		}
		out = append(out, ev)
	}
	return out
}

// Subscribe registers a live event channel for SSE streaming.
func (b *Bus) Subscribe() (chan Event, func()) {
	ch := make(chan Event, 32)
	b.mu.Lock()
	b.subs[ch] = struct{}{}
	b.mu.Unlock()
	var once sync.Once
	unsub := func() {
		once.Do(func() {
			b.mu.Lock()
			delete(b.subs, ch)
			close(ch)
			b.mu.Unlock()
		})
	}
	return ch, unsub
}

func cooldownForType(cfg config.EventsConfig, canon string) time.Duration {
	if isZeroCooldownEventType(canon) {
		return 0
	}
	baseSec := cfg.CooldownSeconds
	if baseSec <= 0 {
		baseSec = 5
	}
	if canon == EventMotion {
		return time.Duration(baseSec) * time.Second
	}
	// AI/rules default to 2s when CooldownSeconds is unset or default 5s, and
	// scale proportionally when customized.
	if cfg.CooldownSeconds <= 0 || cfg.CooldownSeconds == 5 {
		return 2 * time.Second
	}
	aiSec := (baseSec * 2) / 5
	if aiSec < 1 {
		aiSec = 1
	}
	return time.Duration(aiSec) * time.Second
}

// Publish validates, deduplicates (Stage 1 exact + Stage 2 per-type cooldown),
// caches any embedded snapshot in the bounded 3 MiB LRU (clearing raw base64
// on the retained ring copy), broadcasts to SSE subscribers, triggers async
// on-demand snapshot capture if needed, and enqueues non-blockingly onto all
// enabled async sinks.
func (b *Bus) Publish(ev Event) bool {
	now := b.now().UTC()
	if ev.ReceivedAt.IsZero() {
		ev.ReceivedAt = now
	}
	ev.DeviceID = strings.TrimSpace(ev.DeviceID)
	ev.DeviceName = strings.TrimSpace(ev.DeviceName)
	ev.Vendor = strings.TrimSpace(ev.Vendor)
	ev.Host = strings.TrimSpace(ev.Host)
	ev.EventType = strings.TrimSpace(ev.EventType)
	if ev.EventType == "" {
		ev.EventType = "unknown"
	}
	ev.State = NormalizeEventState(ev.State)
	canon := NormalizeEventType(ev.EventType)

	// Extract raw snapshot bytes outside b.mu so base64 decoding never holds
	// the main bus lock.
	var snapBytes []byte
	if len(ev.SnapshotBytes) > 0 {
		snapBytes = ev.SnapshotBytes
	} else if ev.SnapshotB64 != "" {
		if decoded, ok := decodeSnapshotB64(ev.SnapshotB64); ok {
			snapBytes = decoded
		}
	}

	b.mu.Lock()
	if ev.BoxID == "" {
		ev.BoxID = b.cfg.BoxID
	}
	if ev.Timestamp == "" {
		ev.Timestamp = now.Format(time.RFC3339)
	}

	// Stage 1: exact (device_id, host, channel, event_type, state, timestamp) dedup.
	// Zero-cooldown high-frequency telemetry/counter events (tripwire_count,
	// lpr_barrier, heatmap_snapshot) only deduplicate when a caller supplies an
	// explicit duplicate Event.ID so distinct crossings within the same second
	// are never dropped.
	zeroCooldown := isZeroCooldownEventType(canon)
	dedupKey := fmt.Sprintf("%s|%s|%d|%s|%s|%s", ev.DeviceID, ev.Host, ev.Channel, ev.EventType, ev.State, ev.Timestamp)
	if zeroCooldown {
		if ev.ID != "" {
			dedupKey = "id|" + ev.ID
			if last, seen := b.dedup[dedupKey]; seen && now.Sub(last) < 5*time.Second {
				b.mu.Unlock()
				return false
			}
		}
	} else {
		if last, seen := b.dedup[dedupKey]; seen && now.Sub(last) < 5*time.Second {
			b.mu.Unlock()
			return false
		}
	}

	// Stage 2: per-(device_id, channel, canonical_event_type) cooldown.
	// ALWAYS pass "end" clear transitions, connectivity transitions, and
	// zero-cooldown counter/barrier/heatmap types.
	bypassCooldown := ev.State == StateEnd || canon == EventCameraOffline || canon == EventCameraOnline || zeroCooldown
	devKey := ev.DeviceID
	if devKey == "" {
		devKey = ev.Host
	}
	cdKey := fmt.Sprintf("%s|%d|%s", devKey, ev.Channel, canon)
	if !bypassCooldown {
		cdWindow := cooldownForType(b.cfg, canon)
		if last, seen := b.cooldown[cdKey]; seen && now.Sub(last) < cdWindow {
			b.mu.Unlock()
			return false
		}
	}

	// Prune stale dedup and cooldown maps to keep RAM bounded.
	if len(b.dedup) > 1000 {
		for k, t := range b.dedup {
			if now.Sub(t) > 30*time.Second {
				delete(b.dedup, k)
			}
		}
	}
	if len(b.cooldown) > 2000 {
		for k, t := range b.cooldown {
			if now.Sub(t) > 5*time.Minute {
				delete(b.cooldown, k)
			}
		}
	}

	if !zeroCooldown || ev.ID != "" {
		b.dedup[dedupKey] = now
	}
	if !bypassCooldown {
		b.cooldown[cdKey] = now
	}

	if ev.ID == "" {
		sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%d|%d", dedupKey, now.UnixNano(), b.totalEvents+1)))
		ev.ID = "ev_" + hex.EncodeToString(sum[:8])
	}

	// Store snapshot bytes in the RAM-capped LRU (leaf lock; never calls back into Bus).
	if len(snapBytes) > 0 && b.snapshots.Put(ev.ID, snapBytes) {
		ev.HasSnapshot = true
		ev.SnapshotURL = "/api/events/snapshot?id=" + ev.ID
	}

	// Retained ring buffer copy MUST NEVER store raw SnapshotB64 / BackgroundB64.
	ringEv := ev
	ringEv.SnapshotB64 = ""
	ringEv.BackgroundB64 = ""
	ringEv.SnapshotBytes = nil

	// Live SSE copy preserves caller-supplied SnapshotB64 for backward compat
	// while also exposing HasSnapshot & SnapshotURL.
	sseEv := ev
	sseEv.SnapshotBytes = nil

	b.totalEvents++
	b.lastEventAt = now
	b.events = append(b.events, ringEv)
	if len(b.events) > b.cfg.MaxRetainedEvents {
		b.events = b.events[len(b.events)-b.cfg.MaxRetainedEvents:]
	}

	for ch := range b.subs {
		select {
		case ch <- sseEv:
		default:
		}
	}

	cfg := b.cfg
	fetcher := b.snapshotFetcher
	hasHooks := len(b.hooks) > 0
	storeHook := b.storeHook
	relay := b.mqttRelay
	b.mu.Unlock()

	// Synchronous persistence hook (outside b.mu) for immediate read-your-writes
	// consistency in SQLite WAL eventstore.
	if storeHook != nil {
		invokeStoreHook(storeHook, ringEv)
	}

	// On-demand async snapshot capture (bounded 2-worker pool, 3s timeout).
	var snapReady <-chan struct{}
	if !ev.HasSnapshot && cfg.CaptureSnapshots && fetcher != nil &&
		ev.State != StateEnd && canon != EventCameraOffline && ev.DeviceID != "" {
		snapReady = b.enqueueSnapshotCapture(ringEv)
	}

	// Non-blocking bounded drop-oldest async sink fan-out.
	if relay != nil && relay.HasActiveProfiles() {
		relay.PublishEvent(ringEv, snapReady, b.GetSnapshot)
	} else if cfg.MQTTEnabled {
		mqttEv := ringEv
		if cfg.MQTTIncludeSnapshot {
			mqttEv.SnapshotB64 = ev.SnapshotB64
		}
		b.mqttQueue.Push(mqttEv)
	}
	if cfg.HubPushEnabled && strings.TrimSpace(cfg.HubURL) != "" {
		hubEv := ringEv
		// Preserve compact SnapshotB64 if caller provided one; background frames stay stripped.
		if len(ev.SnapshotB64) > 0 && len(ev.SnapshotB64) <= 256*1024 {
			hubEv.SnapshotB64 = ev.SnapshotB64
		}
		b.hubQueue.Push(hubEv)
	}
	if cfg.TelegramEnabled && strings.TrimSpace(cfg.TelegramBotToken) != "" && strings.TrimSpace(cfg.TelegramChatID) != "" {
		b.telegramQueue.Push(telegramJob{
			ev:        ringEv,
			snapReady: snapReady,
		})
	}
	if cfg.WebhookEnabled && strings.TrimSpace(cfg.WebhookURL) != "" {
		b.webhookQueue.Push(ringEv)
	}
	if hasHooks {
		b.hookQueue.Push(ringEv)
	}

	return true
}

// IngestRaysharpWebhook parses an inbound Raysharp HTTP webhook payload (from
// NVR /API/AlarmConfig/EventPush or IPC /API/Event/Notification) and publishes
// the normalized events to the bus.
func (b *Bus) IngestRaysharpWebhook(remoteHost string, rawBody []byte) ([]Event, error) {
	var raw map[string]any
	if err := json.Unmarshal(rawBody, &raw); err != nil {
		return nil, fmt.Errorf("invalid webhook json: %w", err)
	}

	devID := remoteHost
	devName := remoteHost
	if b.inv != nil {
		if d, ok := b.inv.FindByHost(remoteHost, 0); ok {
			devID = d.ID
			if d.Name != "" {
				devName = d.Name
			}
		}
	}

	// Check if payload wraps data in {"data": ...}
	dataMap := raw
	if d, ok := raw["data"].(map[string]any); ok {
		dataMap = d
	}

	var emitted []Event
	// Case 1: Event/Check / AlarmList style webhook
	if _, hasAlarmList := dataMap["alarm_list"]; hasAlarmList || dataMap["ai_snap_picture"] != nil {
		var env struct {
			AlarmList     json.RawMessage `json:"alarm_list"`
			AISnapPicture *struct {
				FaceInfo      []map[string]any `json:"FaceInfo"`
				SnapedObjInfo []map[string]any `json:"SnapedObjInfo"`
				PlateInfo     []map[string]any `json:"PlateInfo"`
			} `json:"ai_snap_picture"`
		}
		bData, _ := json.Marshal(dataMap)
		if json.Unmarshal(bData, &env) == nil && env.AISnapPicture != nil {
			for _, f := range env.AISnapPicture.FaceInfo {
				ev := b.fromCheckItem(devID, devName, remoteHost, "webhook", raysharp.CheckEventItem{
					Channel:     0,
					EventType:   "face_detection",
					SnapshotB64: stringField(f, "FaceImg"),
					Metadata:    f,
				})
				b.Publish(ev)
				emitted = append(emitted, ev)
			}
			for _, o := range env.AISnapPicture.SnapedObjInfo {
				ev := b.fromCheckItem(devID, devName, remoteHost, "webhook", raysharp.CheckEventItem{
					Channel:     0,
					EventType:   "human_vehicle",
					SnapshotB64: stringField(o, "ObjectImg"),
					Metadata:    o,
				})
				b.Publish(ev)
				emitted = append(emitted, ev)
			}
			for _, p := range env.AISnapPicture.PlateInfo {
				ev := b.fromCheckItem(devID, devName, remoteHost, "webhook", raysharp.CheckEventItem{
					Channel:     0,
					EventType:   "license_plate",
					SnapshotB64: stringField(p, "PlateImg"),
					Metadata:    p,
				})
				b.Publish(ev)
				emitted = append(emitted, ev)
			}
		}
	}

	if len(emitted) == 0 {
		evType := stringField(dataMap, "event_type", "alarm_type", "type", "ability", "sub_type")
		if evType == "" {
			evType = "raysharp_webhook"
		}
		chKey := stringField(dataMap, "channel", "Chn", "chn")
		chIdx, ok := raysharp.ParseChannelKey(chKey)
		chNum := 1
		if ok {
			chNum = chIdx + 1
		}
		snap := stringField(dataMap, "snapshot_b64", "img_data", "FaceImg", "ObjectImg", "PlateImg")
		ev := Event{
			DeviceID:    devID,
			DeviceName:  devName,
			Vendor:      "raysharp",
			Host:        remoteHost,
			Channel:     chNum,
			ChannelKey:  chKey,
			EventType:   strings.ToLower(evType),
			Source:      "webhook",
			SnapshotB64: snap,
			Metadata:    dataMap,
		}
		b.Publish(ev)
		emitted = append(emitted, ev)
	}
	return emitted, nil
}

func stringField(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k].(string); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func (b *Bus) fromCheckItem(devID, devName, host, source string, item raysharp.CheckEventItem) Event {
	ch1 := item.Channel + 1
	if item.Channel < 0 {
		ch1 = 0
	}
	return Event{
		DeviceID:      devID,
		DeviceName:    devName,
		Vendor:        "raysharp",
		Host:          host,
		Channel:       ch1,
		ChannelKey:    item.ChannelKey,
		ChannelName:   item.ChannelName,
		EventType:     item.EventType,
		RawSubType:    item.RawSubType,
		Source:        source,
		Timestamp:     item.Timestamp,
		SnapshotB64:   item.SnapshotB64,
		BackgroundB64: item.BackgroundB64,
		Metadata:      item.Metadata,
	}
}

// PollOnce actively polls all enabled Raysharp devices in the inventory once via
// POST /API/Event/Check and publishes any detected events.
func (b *Bus) PollOnce(ctx context.Context, cursors map[string]*raysharp.EventCheckCursor) int {
	if b.inv == nil {
		return 0
	}
	cfg := b.GetConfig()
	disabled := make(map[string]struct{}, len(cfg.DisabledDevices))
	for _, raw := range cfg.DisabledDevices {
		if k := strings.ToLower(strings.TrimSpace(raw)); k != "" {
			disabled[k] = struct{}{}
		}
	}

	devs := b.inv.List()
	seenHosts := make(map[string]bool)
	emitted := 0

	for _, d := range devs {
		if d.Vendor != config.VendorRaysharp || d.Host == "" {
			continue
		}
		if _, dis := disabled[strings.ToLower(strings.TrimSpace(d.ID))]; dis {
			continue
		}
		if _, dis := disabled[strings.ToLower(strings.TrimSpace(d.Host))]; dis {
			continue
		}
		hostKey := fmt.Sprintf("%s:%d", d.Host, d.Port)
		if seenHosts[hostKey] {
			continue
		}
		seenHosts[hostKey] = true

		cur := cursors[hostKey]
		if cur == nil {
			cur = &raysharp.EventCheckCursor{}
			cursors[hostKey] = cur
		}

		cl := raysharp.New(d.Host, d.Port, d.Username, d.Password, 6*time.Second)
		items, err := cl.PollEventCheck(ctx, cur)
		_ = cl.Close()
		if err != nil {
			continue
		}
		for _, item := range items {
			ev := b.fromCheckItem(d.ID, d.Name, d.Host, "longpoll", item)
			if b.Publish(ev) {
				emitted++
			}
		}
	}
	return emitted
}
