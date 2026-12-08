package mqttrelay

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"runtime"
	"strings"
	"sync"
	"text/template"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/eventbus"
)

const (
	defaultBackoffBase          = 1 * time.Second
	defaultBackoffMax           = 60 * time.Second
	defaultSpillDisconnectDelay = 5 * time.Second
	defaultSpillBatchInterval   = 5 * time.Second
	defaultSnapWaitMax          = 1500 * time.Millisecond
	recentPayloadPreviewCap     = 4096
)

type birthOfflinePayload struct {
	BoxID   string `json:"box_id"`
	Site    string `json:"site,omitempty"`
	Status  string `json:"status"`
	Version string `json:"version,omitempty"`
	Reason  string `json:"reason,omitempty"`
	Value   int    `json:"value"`
	TS      int64  `json:"ts"`
	TSISO   string `json:"ts_iso,omitempty"`
}

type heartbeatPayload struct {
	BoxID               string  `json:"box_id"`
	Site                string  `json:"site,omitempty"`
	UptimeSec           int64   `json:"uptime_sec"`
	CamerasTotal        int     `json:"cameras_total"`
	CollectorsConnected int     `json:"collectors_connected"`
	CollectorsTotal     int     `json:"collectors_total"`
	RSSMB               float64 `json:"rss_mb"`
	RAMPct              float64 `json:"ram_pct,omitempty"`
	TempC               float64 `json:"temp_c,omitempty"`
	EventsTotal         int64   `json:"events_total"`
	SpoolDepth          int     `json:"spool_depth"`
	TS                  int64   `json:"ts"`
}

type inventoryCamera struct {
	ID       string   `json:"id"`
	Name     string   `json:"name,omitempty"`
	Vendor   string   `json:"vendor"`
	Host     string   `json:"host,omitempty"`
	Port     int      `json:"port,omitempty"`
	IsNVR    bool     `json:"is_nvr,omitempty"`
	Channels []int    `json:"channels,omitempty"`
	Tags     []string `json:"tags,omitempty"`
}

type inventoryPayload struct {
	BoxID   string            `json:"box_id"`
	Site    string            `json:"site,omitempty"`
	Count   int               `json:"count"`
	Cameras []inventoryCamera `json:"cameras"`
	TS      int64             `json:"ts"`
	TSISO   string            `json:"ts_iso"`
}

type profileWorker struct {
	profile     config.MQTTProfile
	virtual     bool
	fingerprint string
	boxID       string
	site        string
	version     string
	secrets     []string

	deviceLookup      func(id string) (config.Device, bool)
	deviceList        func() []config.Device
	telemetryProvider func() TelemetrySnapshot
	proxyDialer       ProxyDialerFunc
	clientFactory     func(*mqtt.ClientOptions) mqtt.Client
	nowFn             func() time.Time

	router      *RouteEngine
	compiledTpl *template.Template
	spool       *twoTierSpool
	drainLim    *drainLimiter
	cmdBridge   *commandBridge

	// Timing knobs (production defaults; overridable in package tests).
	backoffBase          time.Duration
	backoffMax           time.Duration
	spillDisconnectDelay time.Duration
	spillBatchInterval   time.Duration
	heartbeatInterval    time.Duration

	clientMu sync.RWMutex
	client   mqtt.Client

	statMu           sync.RWMutex
	startedAt        time.Time
	state            string
	connected        bool
	connectedSince   time.Time
	rttMS            int64
	sentTotal        int64
	failedTotal      int64
	reconnects       int64
	lastPubAt        time.Time
	lastPubTopic     string
	lastError        string
	clientIDMasked   string
	commandsExecuted int64
	lastCmdAt        time.Time

	ringMu sync.RWMutex
	recent []RecentMessage
	audit  []CommandAuditEntry

	connLostCh  chan struct{}
	reconnectCh chan struct{}
	inventoryCh chan struct{}
	stopCh      chan struct{}
	doneCh      chan struct{}
	stopOnce    sync.Once

	ctx    context.Context
	cancel context.CancelFunc
}

type workerConfig struct {
	profile           config.MQTTProfile
	virtual           bool
	fingerprint       string
	boxID             string
	site              string
	spoolDir          string
	version           string
	deviceLookup      func(id string) (config.Device, bool)
	deviceList        func() []config.Device
	telemetryProvider func() TelemetrySnapshot
	commandHandler    CommandHandler
	proxyDialer       ProxyDialerFunc
	clientFactory     func(*mqtt.ClientOptions) mqtt.Client
	nowFn             func() time.Time

	// Optional overrides for tests (0 = default).
	backoffBase          time.Duration
	backoffMax           time.Duration
	spillDisconnectDelay time.Duration
	spillBatchInterval   time.Duration
	heartbeatInterval    time.Duration
}

func newProfileWorker(cfg workerConfig) *profileWorker {
	p := config.CloneMQTTProfile(cfg.profile)
	config.ApplyMQTTProfileDefaults(&p)

	var compiled *template.Template
	if p.PayloadPreset == "custom_template" && strings.TrimSpace(p.CustomTemplate) != "" {
		compiled, _ = parseCustomTemplate(p.CustomTemplate)
	}

	ctx, cancel := context.WithCancel(context.Background())

	backoffBase := cfg.backoffBase
	if backoffBase <= 0 {
		backoffBase = defaultBackoffBase
	}
	backoffMax := cfg.backoffMax
	if backoffMax <= 0 {
		backoffMax = defaultBackoffMax
	}
	spillDelay := cfg.spillDisconnectDelay
	if spillDelay <= 0 {
		spillDelay = defaultSpillDisconnectDelay
	}
	spillInterval := cfg.spillBatchInterval
	if spillInterval <= 0 {
		spillInterval = defaultSpillBatchInterval
	}
	hbInterval := cfg.heartbeatInterval
	if hbInterval <= 0 && p.HeartbeatIntervalSec > 0 {
		hbInterval = time.Duration(p.HeartbeatIntervalSec) * time.Second
	}

	factory := cfg.clientFactory
	if factory == nil {
		factory = mqtt.NewClient
	}
	nowFn := cfg.nowFn
	if nowFn == nil {
		nowFn = time.Now
	}

	w := &profileWorker{
		profile:              p,
		virtual:              cfg.virtual,
		fingerprint:          cfg.fingerprint,
		boxID:                cfg.boxID,
		site:                 cfg.site,
		version:              cfg.version,
		secrets:              profileSecrets(p),
		deviceLookup:         cfg.deviceLookup,
		deviceList:           cfg.deviceList,
		telemetryProvider:    cfg.telemetryProvider,
		proxyDialer:          cfg.proxyDialer,
		clientFactory:        factory,
		nowFn:                nowFn,
		router:               NewRouteEngine(p.Routes),
		compiledTpl:          compiled,
		spool:                newTwoTierSpool(p.RAMQueueSize, p.SpoolEnabled, cfg.spoolDir, p.ID, p.SpoolMaxKB, p.SpoolTTLSec),
		drainLim:             newDrainLimiter(p.DrainRatePerSec),
		backoffBase:          backoffBase,
		backoffMax:           backoffMax,
		spillDisconnectDelay: spillDelay,
		spillBatchInterval:   spillInterval,
		heartbeatInterval:    hbInterval,
		startedAt:            nowFn().UTC(),
		state:                StateConnecting,
		connLostCh:           make(chan struct{}, 1),
		reconnectCh:          make(chan struct{}, 1),
		inventoryCh:          make(chan struct{}, 1),
		stopCh:               make(chan struct{}),
		doneCh:               make(chan struct{}),
		ctx:                  ctx,
		cancel:               cancel,
	}

	// Pre-populate masked client ID for immediate status visibility.
	if _, masked, err := resolveClientID(p, cfg.boxID, nowFn(), false); err == nil {
		w.clientIDMasked = masked
	}

	w.cmdBridge = newCommandBridge(
		p,
		cfg.boxID,
		cfg.site,
		cfg.commandHandler,
		cfg.telemetryProvider,
		func(topic string, qos byte, retain bool, payload []byte) {
			_ = w.publishDirect(w.ctx, topic, qos, retain, payload, false)
		},
		w.recordCommandAudit,
		nowFn,
	)

	return w
}

func (w *profileWorker) now() time.Time {
	return w.nowFn().UTC()
}

func (w *profileWorker) Start() {
	go w.runLoop()
}

func (w *profileWorker) Stop() {
	w.stopOnce.Do(func() {
		close(w.stopCh)
		w.cancel()
	})
	<-w.doneCh
}

func (w *profileWorker) TriggerReconnect() {
	select {
	case w.reconnectCh <- struct{}{}:
	default:
	}
}

func (w *profileWorker) TriggerInventory() {
	if !w.profile.PublishInventory {
		return
	}
	select {
	case w.inventoryCh <- struct{}{}:
	default:
	}
}

func (w *profileWorker) FlushSpool() error {
	return w.spool.Flush()
}

// Enqueue evaluates routing rules non-blockingly and pushes matched events to
// the Tier-1 Priority RAM Ring. Never blocks the caller (Bus.Publish).
func (w *profileWorker) Enqueue(ev eventbus.Event, snapReady <-chan struct{}, getSnap func(string) ([]byte, bool)) {
	var devPtr *config.Device
	if w.deviceLookup != nil && strings.TrimSpace(ev.DeviceID) != "" {
		if d, ok := w.deviceLookup(ev.DeviceID); ok {
			devCopy := d
			devPtr = &devCopy
		}
	}

	now := w.now()
	dec := w.router.Match(ev, devPtr, now)
	if !dec.Matched {
		return
	}

	prio := eventPriority(ev)
	qos := byte(w.profile.QoS)
	if qos > 1 {
		qos = 1
	}

	needsSnap := w.profile.SnapshotPolicy == "thumbnail_b64" || w.profile.SnapshotPolicy == "separate_topic"
	if !needsSnap {
		rendered, err := renderEvent(w.profile, w.compiledTpl, w.boxID, w.site, ev, devPtr, nil, dec)
		if err != nil {
			w.recordError(err)
			return
		}
		w.spool.PushRAM(queuedItem{
			Priority:      prio,
			EnqueuedAt:    now,
			Rendered:      true,
			Topic:         rendered.Topic,
			Payload:       rendered.Payload,
			QoS:           qos,
			Retain:        w.profile.Retain,
			ScalarTopic:   rendered.ScalarTopic,
			ScalarPayload: rendered.ScalarPayload,
		})
		return
	}

	// Lazy snapshot resolution happens asynchronously inside the worker loop
	// so Bus.Publish remains strictly non-blocking.
	w.spool.PushRAM(queuedItem{
		Priority:   prio,
		EnqueuedAt: now,
		Rendered:   false,
		QoS:        qos,
		Retain:     w.profile.Retain,
		Event:      ev,
		Device:     devPtr,
		Decision:   dec,
		SnapReady:  snapReady,
		GetSnap:    getSnap,
	})
}

func (w *profileWorker) getClient() mqtt.Client {
	w.clientMu.RLock()
	cl := w.client
	w.clientMu.RUnlock()
	return cl
}

func (w *profileWorker) setClient(cl mqtt.Client) mqtt.Client {
	w.clientMu.Lock()
	old := w.client
	w.client = cl
	w.clientMu.Unlock()
	return old
}

func (w *profileWorker) disconnectClient(quiesce uint) {
	old := w.setClient(nil)
	if old != nil {
		old.Disconnect(quiesce)
	}
	w.statMu.Lock()
	w.connected = false
	w.statMu.Unlock()
}

func (w *profileWorker) runLoop() {
	defer close(w.doneCh)
	defer w.shutdownCleanup()

	attempt := 0
	var disconnectedSince time.Time
	var reconnectTimer *time.Timer
	var reconnectC <-chan time.Time

	var drainTimer *time.Timer
	var drainC <-chan time.Time

	var hbTicker *time.Ticker
	var hbC <-chan time.Time
	if w.heartbeatInterval > 0 {
		hbTicker = time.NewTicker(w.heartbeatInterval)
		hbC = hbTicker.C
		defer hbTicker.Stop()
	}

	var spillTicker *time.Ticker
	var spillC <-chan time.Time
	if w.profile.SpoolEnabled {
		spillTicker = time.NewTicker(w.spillBatchInterval)
		spillC = spillTicker.C
		defer spillTicker.Stop()
	}

	stopTimer := func(t **time.Timer, c *<-chan time.Time) {
		if *t != nil {
			if !(*t).Stop() {
				select {
				case <-(*t).C:
				default:
				}
			}
			*t = nil
			*c = nil
		}
	}
	defer func() {
		stopTimer(&reconnectTimer, &reconnectC)
		stopTimer(&drainTimer, &drainC)
	}()

	scheduleReconnect := func() {
		if disconnectedSince.IsZero() {
			disconnectedSince = w.now()
		}
		delay := jitteredBackoff(attempt, w.backoffBase, w.backoffMax)
		attempt++
		stopTimer(&reconnectTimer, &reconnectC)
		reconnectTimer = time.NewTimer(delay)
		reconnectC = reconnectTimer.C
	}

	// Attempt initial connection immediately on startup.
	if err := w.connectOnce(); err != nil {
		scheduleReconnect()
	} else {
		attempt = 0
		disconnectedSince = time.Time{}
	}

	for {
		// Fast-path: while connected, process live RAM queue first (live_first),
		// then paced Tier-2 disk spool drain.
		if cl := w.getClient(); cl != nil && cl.IsConnected() {
			// Check priority control channels before draining more items.
			select {
			case <-w.stopCh:
				return
			case <-w.reconnectCh:
				w.disconnectClient(150)
				attempt = 0
				if err := w.connectOnce(); err != nil {
					w.incrementReconnects()
					scheduleReconnect()
				} else {
					w.incrementReconnects()
					disconnectedSince = time.Time{}
				}
				continue
			case <-w.connLostCh:
				w.disconnectClient(150)
				w.incrementReconnects()
				scheduleReconnect()
				continue
			case <-w.inventoryCh:
				w.publishInventory(cl)
				continue
			default:
			}

			// 1. Live Tier-1 RAM queue always preempts disk backlog (live_first).
			if item, ok := w.spool.PopRAM(); ok {
				stopTimer(&drainTimer, &drainC)
				if !w.deliverItem(cl, item, true) {
					// Broker connection dropped mid-publish: return to front of RAM and reconnect.
					if !item.NoSpool {
						w.spool.PushFrontRAM(item)
					}
					if w.ctx.Err() != nil {
						return
					}
					w.disconnectClient(150)
					w.incrementReconnects()
					scheduleReconnect()
				}
				continue
			}

			// 2. Tier-2 Disk Spool paced drain when RAM is empty.
			_, diskDepth, _, _ := w.spool.Stats()
			if diskDepth > 0 {
				allowed, waitDur := w.drainLim.Allow(w.now())
				if allowed {
					if item, ok := w.spool.PopDisk(w.now()); ok {
						if !w.deliverItem(cl, item, false) {
							if !item.NoSpool {
								w.spool.PushFrontRAM(item)
							}
							if w.ctx.Err() != nil {
								return
							}
							w.disconnectClient(150)
							w.incrementReconnects()
							scheduleReconnect()
						}
					}
					continue
				}
				// Wait for next token while remaining immediately wakeable by live RAM events!
				stopTimer(&drainTimer, &drainC)
				drainTimer = time.NewTimer(waitDur)
				drainC = drainTimer.C
			}
		}

		// Idle/disconnected wait select.
		select {
		case <-w.stopCh:
			return

		case <-w.reconnectCh:
			stopTimer(&reconnectTimer, &reconnectC)
			stopTimer(&drainTimer, &drainC)
			w.disconnectClient(150)
			attempt = 0
			w.incrementReconnects()
			if err := w.connectOnce(); err != nil {
				scheduleReconnect()
			} else {
				disconnectedSince = time.Time{}
			}

		case <-w.connLostCh:
			stopTimer(&drainTimer, &drainC)
			w.disconnectClient(150)
			w.incrementReconnects()
			scheduleReconnect()

		case <-reconnectC:
			reconnectTimer = nil
			reconnectC = nil
			w.incrementReconnects()
			if err := w.connectOnce(); err != nil {
				scheduleReconnect()
			} else {
				attempt = 0
				disconnectedSince = time.Time{}
			}

		case <-w.spool.Notify():
			// Wakes loop to publish immediately when connected.

		case <-drainC:
			drainTimer = nil
			drainC = nil

		case <-hbC:
			if cl := w.getClient(); cl != nil && cl.IsConnected() {
				w.publishHeartbeat(cl)
			}

		case <-w.inventoryCh:
			if cl := w.getClient(); cl != nil && cl.IsConnected() {
				w.publishInventory(cl)
			}

		case <-spillC:
			// Wear-safe invariant: ZERO disk writes while connected!
			// Spill ONLY when disconnected > 5s AND RAM >= 50%.
			if cl := w.getClient(); cl != nil && cl.IsConnected() {
				continue
			}
			if !w.profile.SpoolEnabled || disconnectedSince.IsZero() {
				continue
			}
			if w.now().Sub(disconnectedSince) < w.spillDisconnectDelay {
				continue
			}
			if w.spool.RAMFillPercent() < 50 {
				continue
			}
			w.spillRAMBatch(false)
		}
	}
}

func (w *profileWorker) connectOnce() error {
	w.statMu.Lock()
	if w.state != StateReconnecting {
		w.state = StateConnecting
	}
	w.statMu.Unlock()

	now := w.now()
	var willTopic string
	var willPayload []byte
	if w.profile.LWTEnabled {
		willTopic = resolveStatusTopic(w.profile, w.boxID, w.site)
		willPayload, _ = json.Marshal(birthOfflinePayload{
			BoxID:  w.boxID,
			Site:   w.site,
			Status: "offline",
			Reason: "lwt",
			Value:  0,
			TS:     now.Unix(),
		})
	}

	opts, maskedID, err := buildPahoOptions(
		w.profile,
		w.boxID,
		w.site,
		now,
		false,
		w.proxyDialer,
		willTopic,
		willPayload,
		func(cl mqtt.Client, lossErr error) {
			if cl != w.getClient() {
				return
			}
			w.statMu.Lock()
			w.connected = false
			w.state = StateReconnecting
			if lossErr != nil {
				w.lastError = redactSecrets(lossErr.Error(), w.secrets...)
			}
			w.statMu.Unlock()
			select {
			case w.connLostCh <- struct{}{}:
			default:
			}
		},
	)
	if maskedID != "" {
		w.statMu.Lock()
		w.clientIDMasked = maskedID
		w.statMu.Unlock()
	}
	if err != nil {
		w.setConnectError(err)
		return err
	}

	cl := w.clientFactory(opts)
	connStart := time.Now()
	tok := cl.Connect()

	connTimeout := time.Duration(w.profile.ConnectTimeoutSec)*time.Second + 500*time.Millisecond
	timer := time.NewTimer(connTimeout)
	var timedOut, stopped bool
	select {
	case <-tok.Done():
	case <-timer.C:
		timedOut = true
	case <-w.stopCh:
		stopped = true
	}
	if !timer.Stop() {
		select {
		case <-timer.C:
		default:
		}
	}

	if stopped {
		cl.Disconnect(100)
		return context.Canceled
	}
	if timedOut {
		cl.Disconnect(100)
		err := fmt.Errorf("connect timed out after %ds", w.profile.ConnectTimeoutSec)
		w.setConnectError(err)
		return err
	}
	if tok.Error() != nil || !cl.IsConnected() {
		err := tok.Error()
		if err == nil {
			err = errors.New("broker connection not established")
		}
		// Unconditionally disconnect failed client so zero paho goroutines leak.
		cl.Disconnect(100)
		w.setConnectError(err)
		return err
	}

	rttMS := time.Since(connStart).Milliseconds()
	if old := w.setClient(cl); old != nil && old != cl {
		old.Disconnect(100)
	}

	w.drainLim.Reset(w.now())

	w.statMu.Lock()
	w.connected = true
	w.state = StateConnected
	w.connectedSince = w.now()
	w.rttMS = rttMS
	w.lastError = ""
	w.statMu.Unlock()

	// Publish retained Birth online message on CONNECT.
	if w.profile.LWTEnabled && willTopic != "" {
		birthTime := w.now()
		birthJSON, _ := json.Marshal(birthOfflinePayload{
			BoxID:   w.boxID,
			Site:    w.site,
			Status:  "online",
			Version: w.version,
			Value:   1,
			TS:      birthTime.Unix(),
			TSISO:   birthTime.Format(time.RFC3339),
		})
		_ = w.publishWithClient(w.ctx, cl, willTopic, 1, true, birthJSON, false)
	}

	// Publish retained camera inventory discovery if opted in.
	if w.profile.PublishInventory {
		w.publishInventory(cl)
	}

	// Subscribe Phase 3 opt-in Command Bridge if enabled.
	if w.cmdBridge != nil {
		subTopic := w.cmdBridge.subscribeTopic()
		subTok := cl.Subscribe(subTopic, 1, func(_ mqtt.Client, msg mqtt.Message) {
			go w.cmdBridge.handleMessage(w.ctx, msg)
		})
		subTimeout := time.Duration(w.profile.WriteTimeoutSec) * time.Second
		if !subTok.WaitTimeout(subTimeout) || subTok.Error() != nil {
			subErr := subTok.Error()
			if subErr == nil {
				subErr = fmt.Errorf("subscribe %s timed out", subTopic)
			}
			w.recordError(subErr)
		}
	}

	return nil
}

func (w *profileWorker) shutdownCleanup() {
	// 1. Publish graceful retained offline message before disconnecting.
	if cl := w.getClient(); cl != nil && cl.IsConnected() && w.profile.LWTEnabled {
		statusTopic := resolveStatusTopic(w.profile, w.boxID, w.site)
		now := w.now()
		offJSON, _ := json.Marshal(birthOfflinePayload{
			BoxID:  w.boxID,
			Site:   w.site,
			Status: "offline",
			Reason: "shutdown",
			Value:  0,
			TS:     now.Unix(),
			TSISO:  now.Format(time.RFC3339),
		})
		ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
		_ = w.publishWithClient(ctx, cl, statusTopic, 1, true, offJSON, false)
		cancel()
	}

	// 2. Unconditionally disconnect managed paho client.
	w.disconnectClient(200)

	// 3. Flush unsent spoolable RAM items to Tier-2 disk on graceful close.
	if w.profile.SpoolEnabled {
		w.spillRAMBatch(true)
	}

	w.statMu.Lock()
	w.connected = false
	w.state = StateStopped
	w.statMu.Unlock()
}

func (w *profileWorker) spillRAMBatch(all bool) {
	maxItems := w.profile.RAMQueueSize / 2
	if maxItems < 8 {
		maxItems = 8
	}
	rawItems := w.spool.PopBatchForSpill(maxItems, all)
	if len(rawItems) == 0 {
		return
	}
	rendered := make([]queuedItem, 0, len(rawItems))
	for _, it := range rawItems {
		if !it.Rendered {
			if ok := w.resolveItem(&it, false); !ok {
				continue
			}
		}
		// Never spool binary snapshots to disk.
		it.SnapshotTopic = ""
		it.SnapshotBinary = nil
		rendered = append(rendered, it)
	}
	if err := w.spool.AppendDiskBatch(rendered); err != nil {
		w.recordError(err)
	}
}

func (w *profileWorker) resolveItem(item *queuedItem, allowWait bool) bool {
	if item.Rendered {
		return true
	}
	var snapBytes []byte
	if allowWait && item.SnapReady != nil {
		remaining := defaultSnapWaitMax - time.Since(item.EnqueuedAt)
		if remaining > 0 {
			timer := time.NewTimer(remaining)
			select {
			case <-item.SnapReady:
			case <-timer.C:
			case <-w.stopCh:
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				return false
			}
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
		}
	}
	if item.GetSnap != nil {
		if raw, ok := item.GetSnap(item.Event.ID); ok && len(raw) > 0 {
			snapBytes = raw
		}
	}

	rendered, err := renderEvent(w.profile, w.compiledTpl, w.boxID, w.site, item.Event, item.Device, snapBytes, item.Decision)
	if err != nil {
		w.recordError(err)
		return false
	}
	item.Topic = rendered.Topic
	item.Payload = rendered.Payload
	item.ScalarTopic = rendered.ScalarTopic
	item.ScalarPayload = rendered.ScalarPayload
	item.SnapshotTopic = rendered.SnapshotTopic
	item.SnapshotBinary = rendered.SnapshotBinary
	item.Rendered = true
	item.SnapReady = nil
	item.GetSnap = nil
	return true
}

// deliverItem publishes an event's primary payload, optional scalar /state
// packet, and optional separate_topic binary JPEG. Returns false if the
// underlying broker connection appears broken and needs reconnect.
func (w *profileWorker) deliverItem(cl mqtt.Client, item queuedItem, allowSnapWait bool) bool {
	if !item.Rendered {
		if !w.resolveItem(&item, allowSnapWait) {
			return true // rendering failed or stopped, not a broker drop
		}
	}
	if err := w.publishWithClient(w.ctx, cl, item.Topic, item.QoS, item.Retain, item.Payload, false); err != nil {
		if !cl.IsConnected() {
			return false
		}
		return false
	}

	// Optional FUXA zero-glue scalar /state sub-topic ("1" or "0", retained).
	if item.ScalarTopic != "" && len(item.ScalarPayload) > 0 {
		_ = w.publishWithClient(w.ctx, cl, item.ScalarTopic, item.QoS, true, item.ScalarPayload, false)
	}

	// Optional separate_topic raw binary JPEG (QoS 0, non-retained, never spooled).
	if item.SnapshotTopic != "" && len(item.SnapshotBinary) > 0 {
		_ = w.publishWithClient(w.ctx, cl, item.SnapshotTopic, 0, false, item.SnapshotBinary, true)
	}

	return true
}

func (w *profileWorker) publishHeartbeat(cl mqtt.Client) {
	now := w.now()
	var snap TelemetrySnapshot
	if w.telemetryProvider != nil {
		snap = w.telemetryProvider()
	}
	if snap.UptimeSec <= 0 {
		snap.UptimeSec = int64(now.Sub(w.startedAt).Seconds())
	}
	if snap.RSSMB <= 0 {
		var ms runtime.MemStats
		runtime.ReadMemStats(&ms)
		snap.RSSMB = math.Round((float64(ms.Alloc)/(1024*1024))*10) / 10
	}
	ramDepth, diskDepth, _, _ := w.spool.Stats()
	hb := heartbeatPayload{
		BoxID:               w.boxID,
		Site:                w.site,
		UptimeSec:           snap.UptimeSec,
		CamerasTotal:        snap.CamerasTotal,
		CollectorsConnected: snap.CollectorsConnected,
		CollectorsTotal:     snap.CollectorsTotal,
		RSSMB:               snap.RSSMB,
		RAMPct:              snap.RAMPct,
		TempC:               snap.TempC,
		EventsTotal:         snap.EventsTotal,
		SpoolDepth:          ramDepth + diskDepth,
		TS:                  now.Unix(),
	}
	data, err := json.Marshal(hb)
	if err != nil {
		return
	}
	topic := resolveHeartbeatTopic(w.profile, w.boxID, w.site)
	_ = w.publishWithClient(w.ctx, cl, topic, 0, true, data, false)
}

func (w *profileWorker) publishInventory(cl mqtt.Client) {
	now := w.now()
	var devs []config.Device
	if w.deviceList != nil {
		devs = w.deviceList()
	}
	cams := make([]inventoryCamera, 0, len(devs))
	for _, d := range devs {
		var chs []int
		if d.NVRChannel > 0 {
			chs = []int{d.NVRChannel}
		} else {
			chs = []int{1}
		}
		var tags []string
		if len(d.Tags) > 0 {
			tags = append([]string(nil), d.Tags...)
		}
		// Strictly exclude Password, Username, and Proxy from discovery payloads!
		cams = append(cams, inventoryCamera{
			ID:       d.ID,
			Name:     d.Name,
			Vendor:   string(d.Vendor),
			Host:     d.Host,
			Port:     d.Port,
			IsNVR:    d.IsNVR,
			Channels: chs,
			Tags:     tags,
		})
	}
	inv := inventoryPayload{
		BoxID:   w.boxID,
		Site:    w.site,
		Count:   len(cams),
		Cameras: cams,
		TS:      now.Unix(),
		TSISO:   now.Format(time.RFC3339),
	}
	data, err := json.Marshal(inv)
	if err != nil {
		return
	}
	topic := resolveInventoryTopic(w.profile, w.boxID, w.site)
	_ = w.publishWithClient(w.ctx, cl, topic, 0, true, data, false)
}

// publishDirect publishes synchronously on the worker's currently active client
// (used by PublishManual and CommandBridge ACK/snapshot).
func (w *profileWorker) publishDirect(ctx context.Context, topic string, qos byte, retain bool, payload []byte, binaryPayload bool) error {
	cl := w.getClient()
	if cl == nil || !cl.IsConnected() {
		return ErrNotConnected
	}
	return w.publishWithClient(ctx, cl, topic, qos, retain, payload, binaryPayload)
}

func (w *profileWorker) publishWithClient(ctx context.Context, cl mqtt.Client, topic string, qos byte, retain bool, payload []byte, binaryPayload bool) error {
	if cl == nil || !cl.IsConnected() {
		return ErrNotConnected
	}
	if qos > 1 {
		qos = 1
	}
	start := time.Now()
	tok := cl.Publish(topic, qos, retain, payload)

	timeout := time.Duration(w.profile.WriteTimeoutSec) * time.Second
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	timer := time.NewTimer(timeout)
	var err error
	select {
	case <-tok.Done():
		err = tok.Error()
	case <-timer.C:
		err = fmt.Errorf("publish %s timed out after %s", topic, timeout)
	case <-ctx.Done():
		err = ctx.Err()
	}
	if !timer.Stop() {
		select {
		case <-timer.C:
		default:
		}
	}

	latencyMS := time.Since(start).Milliseconds()
	now := w.now()

	preview := ""
	if binaryPayload {
		preview = fmt.Sprintf("[binary %d bytes]", len(payload))
	} else {
		preview = string(payload)
		if len(preview) > recentPayloadPreviewCap {
			preview = preview[:recentPayloadPreviewCap] + "...(truncated)"
		}
		preview = redactSecrets(preview, w.secrets...)
	}

	if err != nil {
		errMsg := redactSecrets(err.Error(), w.secrets...)
		w.statMu.Lock()
		w.failedTotal++
		w.lastError = errMsg
		w.statMu.Unlock()
		w.recordRecent(RecentMessage{
			ProfileID: w.profile.ID,
			TS:        now,
			Topic:     topic,
			Payload:   preview,
			Bytes:     len(payload),
			QoS:       qos,
			Retain:    retain,
			LatencyMS: latencyMS,
			OK:        false,
			Error:     errMsg,
		})
		return err
	}

	w.statMu.Lock()
	w.sentTotal++
	w.lastPubAt = now
	w.lastPubTopic = topic
	if qos == 1 && latencyMS >= 0 {
		w.rttMS = latencyMS
	}
	w.statMu.Unlock()

	w.recordRecent(RecentMessage{
		ProfileID: w.profile.ID,
		TS:        now,
		Topic:     topic,
		Payload:   preview,
		Bytes:     len(payload),
		QoS:       qos,
		Retain:    retain,
		LatencyMS: latencyMS,
		OK:        true,
	})
	return nil
}

func (w *profileWorker) setConnectError(err error) {
	if err == nil {
		return
	}
	msg := redactSecrets(err.Error(), w.secrets...)
	w.statMu.Lock()
	w.connected = false
	w.state = StateError
	w.lastError = msg
	w.statMu.Unlock()
}

func (w *profileWorker) recordError(err error) {
	if err == nil {
		return
	}
	msg := redactSecrets(err.Error(), w.secrets...)
	w.statMu.Lock()
	w.lastError = msg
	w.statMu.Unlock()
}

func (w *profileWorker) incrementReconnects() {
	w.statMu.Lock()
	w.reconnects++
	w.statMu.Unlock()
}

func (w *profileWorker) recordRecent(msg RecentMessage) {
	w.ringMu.Lock()
	w.recent = append(w.recent, msg)
	if len(w.recent) > recentMessagesCap {
		copy(w.recent, w.recent[len(w.recent)-recentMessagesCap:])
		w.recent = w.recent[:recentMessagesCap]
	}
	w.ringMu.Unlock()
}

func (w *profileWorker) recordCommandAudit(entry CommandAuditEntry, executed bool) {
	w.ringMu.Lock()
	w.audit = append(w.audit, entry)
	if len(w.audit) > commandAuditCap {
		copy(w.audit, w.audit[len(w.audit)-commandAuditCap:])
		w.audit = w.audit[:commandAuditCap]
	}
	w.ringMu.Unlock()

	if executed {
		w.statMu.Lock()
		w.commandsExecuted++
		w.lastCmdAt = entry.TS
		w.statMu.Unlock()
	}
}

func (w *profileWorker) Status() ProfileStatus {
	ramLen, diskLen, dropped, _ := w.spool.Stats()
	w.statMu.RLock()
	st := ProfileStatus{
		ID:               w.profile.ID,
		Name:             w.profile.Name,
		Enabled:          w.profile.Enabled,
		Virtual:          w.virtual,
		BrokerURL:        w.profile.BrokerURL,
		AuthMode:         w.profile.AuthMode,
		ClientIDMasked:   w.clientIDMasked,
		State:            w.state,
		Connected:        w.connected,
		ConnectedSince:   w.connectedSince,
		RTTMS:            w.rttMS,
		SentTotal:        w.sentTotal,
		FailedTotal:      w.failedTotal,
		DroppedTotal:     dropped,
		QueuedRAM:        ramLen,
		QueuedDisk:       diskLen,
		Reconnects:       w.reconnects,
		LastPubAt:        w.lastPubAt,
		LastPubTopic:     w.lastPubTopic,
		LastError:        w.lastError,
		CommandsExecuted: w.commandsExecuted,
		LastCmdAt:        w.lastCmdAt,
	}
	w.statMu.RUnlock()
	return st
}

func (w *profileWorker) RecentMessages(limit int) []RecentMessage {
	w.ringMu.RLock()
	defer w.ringMu.RUnlock()
	n := len(w.recent)
	if n == 0 {
		return nil
	}
	if limit <= 0 || limit > n {
		limit = n
	}
	out := make([]RecentMessage, 0, limit)
	for i := n - 1; i >= 0 && len(out) < limit; i-- {
		out = append(out, w.recent[i])
	}
	return out
}

func (w *profileWorker) CommandAudit(limit int) []CommandAuditEntry {
	w.ringMu.RLock()
	defer w.ringMu.RUnlock()
	n := len(w.audit)
	if n == 0 {
		return nil
	}
	if limit <= 0 || limit > n {
		limit = n
	}
	out := make([]CommandAuditEntry, 0, limit)
	for i := n - 1; i >= 0 && len(out) < limit; i-- {
		out = append(out, w.audit[i])
	}
	return out
}

// jitteredBackoff computes exponential backoff (base * 2^attempt, capped at max)
// with ±30% crypto-random jitter to eliminate fleet thundering-herd reconnects.
func jitteredBackoff(attempt int, base, max time.Duration) time.Duration {
	if base <= 0 {
		base = defaultBackoffBase
	}
	if max < base {
		max = base
	}
	if attempt < 0 {
		attempt = 0
	}
	if attempt > 20 {
		attempt = 20
	}
	d := base << uint(attempt)
	if d <= 0 || d > max {
		d = max
	}

	var rnd [8]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return d
	}
	// Map uint64 uniformly to [-0.30, +0.30].
	u := float64(binary.BigEndian.Uint64(rnd[:])) / float64(math.MaxUint64)
	factor := 0.70 + 0.60*u
	jittered := time.Duration(float64(d) * factor)
	if jittered < 10*time.Millisecond {
		jittered = 10 * time.Millisecond
	}
	return jittered
}
