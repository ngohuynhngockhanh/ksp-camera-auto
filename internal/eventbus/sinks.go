package eventbus

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
)

const (
	mqttQueueCap                 = 128
	hubQueueCap                  = 128
	hubMaxBatchSize              = 20
	telegramQueueCap             = 64
	webhookQueueCap              = 64
	hookQueueCap                 = 128
	defaultMQTTReconnectCooldown = 5 * time.Second
)

// dropOldestQueue is a fixed-capacity ring queue whose Push never blocks.
// When full, the oldest unconsumed item is evicted and returned so callers can
// release any associated resources (such as completion channels).
type dropOldestQueue[T any] struct {
	mu      sync.Mutex
	buf     []T
	head    int
	count   int
	dropped int64
	notify  chan struct{}
}

func newDropOldestQueue[T any](capacity int) *dropOldestQueue[T] {
	if capacity <= 0 {
		capacity = 16
	}
	return &dropOldestQueue[T]{
		buf:    make([]T, capacity),
		notify: make(chan struct{}, 1),
	}
}

func (q *dropOldestQueue[T]) Push(v T) (dropped T, wasDropped bool) {
	q.mu.Lock()
	if q.count == len(q.buf) {
		dropped = q.buf[q.head]
		q.buf[q.head] = v
		q.head = (q.head + 1) % len(q.buf)
		q.dropped++
		wasDropped = true
	} else {
		idx := (q.head + q.count) % len(q.buf)
		q.buf[idx] = v
		q.count++
	}
	q.mu.Unlock()

	select {
	case q.notify <- struct{}{}:
	default:
	}
	return dropped, wasDropped
}

func (q *dropOldestQueue[T]) TryPop() (T, bool) {
	var zero T
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.count == 0 {
		return zero, false
	}
	v := q.buf[q.head]
	q.buf[q.head] = zero
	q.head = (q.head + 1) % len(q.buf)
	q.count--
	return v, true
}

func (q *dropOldestQueue[T]) Pop(ctx context.Context) (T, bool) {
	var zero T
	for {
		if v, ok := q.TryPop(); ok {
			return v, true
		}
		select {
		case <-ctx.Done():
			return zero, false
		case <-q.notify:
		}
	}
}

func (q *dropOldestQueue[T]) Len() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.count
}

func (q *dropOldestQueue[T]) Dropped() int64 {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.dropped
}

// AddHook registers an internal Go callback invoked asynchronously on a
// bounded worker goroutine for each published event (e.g. RedBida / Shinobi
// integrations). Panics inside fn are recovered so hooks never crash the bus.
func (b *Bus) AddHook(fn func(Event)) {
	if fn == nil {
		return
	}
	b.mu.Lock()
	b.hooks = append(b.hooks, fn)
	b.mu.Unlock()
}

func (b *Bus) startSinkWorkers(ctx context.Context) {
	b.sinkWG.Add(5)
	go b.mqttWorkerLoop(ctx)
	go b.hubWorkerLoop(ctx)
	go b.telegramWorkerLoop(ctx)
	go b.webhookWorkerLoop(ctx)
	go b.hookWorkerLoop(ctx)
}

func (b *Bus) signalMQTTReconfigure() {
	select {
	case b.mqttReconfCh <- struct{}{}:
	default:
	}
}

// mqttWorkerLoop owns the paho MQTT client lifecycle and processes the bounded
// drop-oldest MQTT queue without ever blocking Bus.Publish or SetConfig.
func (b *Bus) mqttWorkerLoop(ctx context.Context) {
	defer b.sinkWG.Done()
	defer b.disconnectMQTTClient()

	for {
		// Handle any pending reconfigure request first.
		select {
		case <-b.mqttReconfCh:
			b.reconfigureMQTTClient(ctx)
			continue
		default:
		}

		if ev, ok := b.mqttQueue.TryPop(); ok {
			b.deliverMQTTEvent(ctx, ev)
			continue
		}

		select {
		case <-ctx.Done():
			return
		case <-b.mqttReconfCh:
			b.reconfigureMQTTClient(ctx)
		case <-b.mqttQueue.notify:
		}
	}
}

func (b *Bus) disconnectMQTTClient() {
	b.mqttDialMu.Lock()
	defer b.mqttDialMu.Unlock()

	b.mu.Lock()
	cl := b.mqttClient
	b.mqttClient = nil
	b.mqttLastDialAt = time.Time{}
	b.mu.Unlock()
	if cl != nil {
		// Always disconnect unconditionally so a half-open or reconnecting paho
		// client cannot leak goroutines or TCP sockets.
		cl.Disconnect(150)
	}
}

func (b *Bus) reconfigureMQTTClient(ctx context.Context) {
	b.mu.RLock()
	cfg := b.cfg
	pubHook := b.mqttPubFn
	relay := b.mqttRelay
	b.mu.RUnlock()

	b.disconnectMQTTClient()
	if !cfg.MQTTEnabled || pubHook != nil || ctx.Err() != nil {
		return
	}
	if relay != nil && relay.HasActiveProfiles() {
		return
	}
	b.connectMQTTAsync(cfg)
}

func (b *Bus) connectMQTTAsync(cfg config.EventsConfig) mqtt.Client {
	b.mu.RLock()
	relay := b.mqttRelay
	b.mu.RUnlock()
	if relay != nil && relay.HasActiveProfiles() {
		b.disconnectMQTTClient()
		return nil
	}

	b.mqttDialMu.Lock()
	defer b.mqttDialMu.Unlock()

	b.mu.RLock()
	existing := b.mqttClient
	lastDial := b.mqttLastDialAt
	cooldown := b.mqttReconnectCooldown
	factory := b.mqttClientFactory
	b.mu.RUnlock()

	if existing != nil && existing.IsConnected() {
		return existing
	}

	// Cleanly tear down any disconnected/stale client before deciding whether to
	// dial a replacement, ensuring zero leaked paho goroutines.
	if existing != nil {
		b.mu.Lock()
		if b.mqttClient == existing {
			b.mqttClient = nil
		}
		b.mu.Unlock()
		existing.Disconnect(100)
	}

	now := b.now()
	if cooldown <= 0 {
		cooldown = defaultMQTTReconnectCooldown
	}
	if !lastDial.IsZero() && now.Sub(lastDial) < cooldown {
		return nil
	}

	b.mu.Lock()
	b.mqttLastDialAt = now
	b.mu.Unlock()

	boxSlug := sanitizeTopicSegment(cfg.BoxID)
	if boxSlug == "" {
		boxSlug = "edge"
	}
	brokerURL := fmt.Sprintf("tcp://%s:%d", cfg.MQTTBrokerHost, cfg.MQTTBrokerPort)
	opts := mqtt.NewClientOptions().
		AddBroker(brokerURL).
		SetClientID("kspcam-events-" + boxSlug).
		SetCleanSession(true).
		SetAutoReconnect(false).
		SetConnectTimeout(3 * time.Second).
		SetWriteTimeout(5 * time.Second).
		SetKeepAlive(25 * time.Second).
		SetPingTimeout(8 * time.Second)
	if cfg.MQTTUsername != "" {
		pass := decryptSecret(cfg.MQTTPassword)
		opts.SetUsername(cfg.MQTTUsername)
		opts.SetPassword(pass)
	}
	if factory == nil {
		factory = mqtt.NewClient
	}
	cl := factory(opts)
	tok := cl.Connect()
	if !tok.WaitTimeout(3*time.Second) || tok.Error() != nil || !cl.IsConnected() {
		// Immediately clean up failed or timed-out connect attempts so no
		// background paho goroutine or socket leaks during WAN outages.
		cl.Disconnect(100)
		return nil
	}

	b.mu.Lock()
	old := b.mqttClient
	b.mqttClient = cl
	b.mu.Unlock()
	if old != nil && old != cl {
		old.Disconnect(100)
	}
	return cl
}

func (b *Bus) deliverMQTTEvent(ctx context.Context, ev Event) {
	if ctx.Err() != nil {
		return
	}
	b.mu.RLock()
	cfg := b.cfg
	pubHook := b.mqttPubFn
	cl := b.mqttClient
	relay := b.mqttRelay
	b.mu.RUnlock()

	if !cfg.MQTTEnabled || (relay != nil && relay.HasActiveProfiles()) {
		return
	}

	outEv := ev
	outEv.SnapshotBytes = nil
	if cfg.MQTTIncludeSnapshot {
		if outEv.SnapshotB64 == "" {
			if raw, ok := b.GetSnapshot(ev.ID); ok && len(raw) > 0 {
				outEv.SnapshotB64 = base64.StdEncoding.EncodeToString(raw)
			}
		}
	} else {
		outEv.SnapshotB64 = ""
		outEv.BackgroundB64 = ""
	}
	data, err := json.Marshal(outEv)
	if err != nil {
		return
	}

	prefix := strings.TrimSuffix(cfg.MQTTTopicPrefix, "/")
	devSlug := sanitizeTopicSegment(ev.DeviceID)
	if devSlug == "" {
		devSlug = sanitizeTopicSegment(ev.Host)
	}
	topic := fmt.Sprintf("%s/%s/%s/ch%d/%s", prefix, sanitizeTopicSegment(ev.BoxID), devSlug, ev.Channel, sanitizeTopicSegment(ev.EventType))

	if pubHook != nil {
		if err := pubHook(topic, data); err == nil {
			b.mu.Lock()
			b.mqttPubCnt++
			b.mu.Unlock()
		}
		return
	}

	if cl == nil || !cl.IsConnected() {
		cl = b.connectMQTTAsync(cfg)
		if cl == nil || !cl.IsConnected() {
			return
		}
	}
	tok := cl.Publish(topic, 0, false, data)
	if tok.WaitTimeout(2*time.Second) && tok.Error() == nil {
		b.mu.Lock()
		b.mqttPubCnt++
		b.mu.Unlock()
	}
}

func sanitizeTopicSegment(s string) string {
	s = strings.TrimSpace(s)
	var out strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' || r == '.' {
			out.WriteRune(r)
		} else {
			out.WriteByte('_')
		}
	}
	return out.String()
}

// hubWorkerLoop drains the bounded Hub queue in small bursts and pushes them
// asynchronously to <HubURL>/api/agent/events without spawning unbounded goroutines.
func (b *Bus) hubWorkerLoop(ctx context.Context) {
	defer b.sinkWG.Done()
	batch := make([]Event, 0, hubMaxBatchSize)

	for {
		first, ok := b.hubQueue.Pop(ctx)
		if !ok {
			return
		}
		batch = append(batch[:0], first)
		for len(batch) < hubMaxBatchSize {
			next, ok := b.hubQueue.TryPop()
			if !ok {
				break
			}
			batch = append(batch, next)
		}
		b.deliverHubBatch(ctx, batch)
	}
}

func (b *Bus) deliverHubBatch(ctx context.Context, batch []Event) {
	if len(batch) == 0 || ctx.Err() != nil {
		return
	}
	b.mu.RLock()
	cfg := b.cfg
	cl := b.httpClient
	b.mu.RUnlock()

	if !cfg.HubPushEnabled || strings.TrimSpace(cfg.HubURL) == "" {
		return
	}

	endpoint := strings.TrimRight(strings.TrimSpace(cfg.HubURL), "/") + "/api/agent/events"
	body, err := json.Marshal(map[string]any{
		"box_id": cfg.BoxID,
		"events": batch,
	})
	if err != nil {
		return
	}

	reqCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Box-ID", cfg.BoxID)
	if secret := decryptSecret(cfg.HubSecret); secret != "" {
		req.Header.Set("X-Box-Secret", secret)
		req.Header.Set("X-Hub-Key", secret)
	}

	resp, err := cl.Do(req)
	if err != nil {
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		b.mu.Lock()
		b.hubPushCnt += int64(len(batch))
		b.mu.Unlock()
	}
}

func (b *Bus) hookWorkerLoop(ctx context.Context) {
	defer b.sinkWG.Done()
	for {
		ev, ok := b.hookQueue.Pop(ctx)
		if !ok {
			return
		}
		b.mu.RLock()
		hooks := make([]func(Event), len(b.hooks))
		copy(hooks, b.hooks)
		b.mu.RUnlock()
		for _, fn := range hooks {
			callHookSafe(fn, ev)
		}
	}
}

func callHookSafe(fn func(Event), ev Event) {
	defer func() {
		_ = recover()
	}()
	fn(ev)
}

// decryptSecret decrypts an "enc:"-prefixed secret via config.Decrypt, returning
// empty string on decryption failure without ever logging the secret value.
func decryptSecret(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if !strings.HasPrefix(s, "enc:") {
		return s
	}
	pt, err := config.Decrypt(s)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(pt)
}
