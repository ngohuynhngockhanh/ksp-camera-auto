package eventbus

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math/rand"
	"reflect"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/raysharp"
)

var (
	globalRegMu      sync.RWMutex
	globalCollectors = map[string]CollectorFunc{}
	globalFallbackFn CollectorFunc
)

// RegisterCollector registers a vendor-specific CollectorFunc in the global
// collector registry (e.g. "dahua", "hikvision", "tiandy", "xiongmai",
// "seetong", "tvt", "uniview", "raysharp").
func RegisterCollector(vendor string, fn CollectorFunc) {
	key := strings.ToLower(strings.TrimSpace(vendor))
	if key == "" {
		return
	}
	globalRegMu.Lock()
	if fn == nil {
		delete(globalCollectors, key)
	} else {
		globalCollectors[key] = fn
	}
	globalRegMu.Unlock()
}

// RegisterFallbackCollector registers the global fallback CollectorFunc (e.g.
// ONVIF PullPoint) used when no vendor-specific collector is registered or when
// a vendor collector returns ErrFallbackToONVIF.
func RegisterFallbackCollector(fn CollectorFunc) {
	globalRegMu.Lock()
	globalFallbackFn = fn
	globalRegMu.Unlock()
}

func init() {
	// Register a default built-in Raysharp collector so existing Raysharp
	// long-polling continues working out-of-the-box until overridden by a
	// session-reusing collector via RegisterCollector("raysharp", ...).
	RegisterCollector(string(config.VendorRaysharp), defaultRaysharpCollector)
}

func defaultRaysharpCollector(
	ctx context.Context,
	dev config.Device,
	emit func(Event),
	onStatus func(mode string, connected bool, err error),
) error {
	cur := &raysharp.EventCheckCursor{}
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()

	pollOnce := func() error {
		pCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		cl := raysharp.New(dev.Host, dev.Port, dev.Username, dev.Password, 6*time.Second)
		items, err := cl.PollEventCheck(pCtx, cur)
		_ = cl.Close()
		if err != nil {
			return err
		}
		onStatus("raysharp_poll", true, nil)
		for _, item := range items {
			ch1 := item.Channel + 1
			if item.Channel < 0 {
				ch1 = 0
			}
			emit(Event{
				DeviceID:      dev.ID,
				DeviceName:    dev.Name,
				Vendor:        string(config.VendorRaysharp),
				Host:          dev.Host,
				Channel:       ch1,
				ChannelKey:    item.ChannelKey,
				ChannelName:   item.ChannelName,
				EventType:     item.EventType,
				RawSubType:    item.RawSubType,
				State:         StatePulse,
				Source:        "longpoll",
				Timestamp:     item.Timestamp,
				SnapshotB64:   item.SnapshotB64,
				BackgroundB64: item.BackgroundB64,
				Metadata:      item.Metadata,
			})
		}
		return nil
	}

	if err := pollOnce(); err != nil {
		return err
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			if err := pollOnce(); err != nil {
				return err
			}
		}
	}
}

var defaultBackoffSchedule = []time.Duration{
	2 * time.Second,
	5 * time.Second,
	15 * time.Second,
	30 * time.Second,
	60 * time.Second,
}

const (
	defaultOfflineThreshold = 2
	defaultOfflineDebounce  = 5 * time.Second
)

type healthState int

const (
	healthUnknown healthState = iota
	healthOnline
	healthOffline
)

type collectorWorker struct {
	devID       string
	dev         config.Device
	fingerprint string
	credSig     string
	endpointSig string
	primaryPtr  uintptr
	fallbackPtr uintptr
	primaryFn   CollectorFunc
	fallbackFn  CollectorFunc
	cancel      context.CancelFunc
	done        chan struct{}

	mu               sync.Mutex
	status           CollectorStatus
	health           healthState
	consecutiveFails int
	firstFailAt      time.Time
	backoffIdx       int
}

// Supervisor reconciles per-device collector goroutines against the camera
// inventory and runtime EventsConfig, managing jittered exponential backoff
// and debounced camera_offline / camera_online lifecycle events.
type Supervisor struct {
	bus *Bus

	mu               sync.Mutex
	started          bool
	stopped          bool
	supCtx           context.Context
	supCancel        context.CancelFunc
	workers          map[string]*collectorWorker
	wg               sync.WaitGroup
	backoffSchedule  []time.Duration
	jitterFraction   float64 // e.g. 0.20 => +/-20%
	offlineThreshold int
	offlineDebounce  time.Duration
	onBackoffHook    func(deviceID string, step int, delay time.Duration)
}

func newSupervisor(bus *Bus) *Supervisor {
	sched := make([]time.Duration, len(defaultBackoffSchedule))
	copy(sched, defaultBackoffSchedule)
	return &Supervisor{
		bus:              bus,
		workers:          make(map[string]*collectorWorker),
		backoffSchedule:  sched,
		jitterFraction:   0.20,
		offlineThreshold: defaultOfflineThreshold,
		offlineDebounce:  defaultOfflineDebounce,
	}
}

// Start binds the Supervisor to parentCtx and performs an initial reconcile.
// If cfg.Enabled is false at boot, Start still marks the Supervisor started so
// a later SetConfig(Enabled: true) immediately reconciles and launches collectors.
func (s *Supervisor) Start(parentCtx context.Context) {
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return
	}
	if !s.started {
		s.supCtx, s.supCancel = context.WithCancel(parentCtx)
		s.started = true
	}
	s.mu.Unlock()

	s.Reconcile()
}

// Stop cancels all running collector goroutines and waits for them to exit.
func (s *Supervisor) Stop() {
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return
	}
	s.stopped = true
	cancel := s.supCancel
	for id, w := range s.workers {
		w.cancel()
		delete(s.workers, id)
	}
	s.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	s.wg.Wait()
}

// Reconcile synchronizes running collector goroutines with the current
// EventsConfig and inventory snapshot.
func (s *Supervisor) Reconcile() {
	cfg := s.bus.GetConfig()
	var devs []config.Device
	if s.bus.inv != nil {
		devs = s.bus.inv.List()
	}

	disabledSet := make(map[string]struct{}, len(cfg.DisabledDevices))
	for _, raw := range cfg.DisabledDevices {
		k := strings.ToLower(strings.TrimSpace(raw))
		if k != "" {
			disabledSet[k] = struct{}{}
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.started || s.stopped {
		return
	}

	if !cfg.Enabled {
		for id, w := range s.workers {
			w.cancel()
			delete(s.workers, id)
		}
		return
	}

	desired := make(map[string]config.Device, len(devs))
	for _, d := range devs {
		if strings.TrimSpace(d.Host) == "" {
			continue
		}
		devID := strings.TrimSpace(d.ID)
		if devID == "" {
			devID = d.Addr()
		}
		d.ID = devID
		if _, dis := disabledSet[strings.ToLower(devID)]; dis {
			continue
		}
		if _, dis := disabledSet[strings.ToLower(strings.TrimSpace(d.Host))]; dis {
			continue
		}
		desired[devID] = d
	}

	prevDones := make(map[string]<-chan struct{})

	// Stop removed, disabled, reconfigured, or collector-changed workers.
	for id, w := range s.workers {
		d, keep := desired[id]
		if !keep {
			w.cancel()
			delete(s.workers, id)
			continue
		}
		fp := deviceFingerprint(d)
		cs := deviceCredSig(d)
		ep := deviceEndpointSig(d)
		pFn, fFn := s.bus.resolveCollectors(string(d.Vendor))

		w.mu.Lock()
		authParked := w.status.Mode == "auth_error"
		w.mu.Unlock()

		var needRestart bool
		if authParked {
			// While parked after an auth/lockout error, only wake up when
			// credentials, endpoint (host/port/vendor), or collector changes.
			// Cosmetic edits (e.g. Name or Tags) must NOT retry stale credentials.
			needRestart = w.credSig != cs || w.endpointSig != ep || w.primaryPtr != funcPtr(pFn) || w.fallbackPtr != funcPtr(fFn)
			if !needRestart {
				w.mu.Lock()
				w.status.DeviceName = d.Name
				w.mu.Unlock()
			}
		} else {
			needRestart = w.fingerprint != fp || w.credSig != cs || w.primaryPtr != funcPtr(pFn) || w.fallbackPtr != funcPtr(fFn)
		}
		if needRestart {
			w.cancel()
			prevDones[id] = w.done
			delete(s.workers, id)
		}
	}

	// Start workers for new or replaced devices.
	for id, d := range desired {
		if _, exists := s.workers[id]; exists {
			continue
		}
		pFn, fFn := s.bus.resolveCollectors(string(d.Vendor))
		wCtx, wCancel := context.WithCancel(s.supCtx)
		w := &collectorWorker{
			devID:       id,
			dev:         d,
			fingerprint: deviceFingerprint(d),
			credSig:     deviceCredSig(d),
			endpointSig: deviceEndpointSig(d),
			primaryPtr:  funcPtr(pFn),
			fallbackPtr: funcPtr(fFn),
			primaryFn:   pFn,
			fallbackFn:  fFn,
			cancel:      wCancel,
			done:        make(chan struct{}),
			status: CollectorStatus{
				DeviceID:   id,
				DeviceName: d.Name,
				Vendor:     string(d.Vendor),
				Host:       d.Host,
				Mode:       "starting",
			},
		}
		s.workers[id] = w
		prevDone := prevDones[id]
		s.wg.Add(1)
		go s.runWorker(wCtx, w, prevDone)
	}
}

// CollectorStatuses returns a sorted snapshot of all active supervised collectors.
func (s *Supervisor) CollectorStatuses() []CollectorStatus {
	s.mu.Lock()
	workers := make([]*collectorWorker, 0, len(s.workers))
	for _, w := range s.workers {
		workers = append(workers, w)
	}
	s.mu.Unlock()

	out := make([]CollectorStatus, 0, len(workers))
	for _, w := range workers {
		w.mu.Lock()
		out = append(out, w.status)
		w.mu.Unlock()
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].DeviceID < out[j].DeviceID
	})
	return out
}

func (s *Supervisor) runWorker(ctx context.Context, w *collectorWorker, prevDone <-chan struct{}) {
	defer s.wg.Done()
	defer close(w.done)

	// Wait for any previous worker on the same device ID to finish closing its
	// socket before opening a fresh session (critical for single-session cams).
	if prevDone != nil {
		select {
		case <-prevDone:
		case <-ctx.Done():
			return
		}
	}

	useFallback := w.primaryFn == nil
	if useFallback && w.fallbackFn == nil {
		w.mu.Lock()
		w.status.Mode = "unsupported"
		w.status.Connected = false
		w.status.LastError = "no collector registered"
		w.mu.Unlock()
		<-ctx.Done()
		return
	}

	rng := rand.New(rand.NewSource(time.Now().UnixNano() ^ int64(len(w.devID))*7919))

	emit := func(ev Event) {
		if ev.DeviceID == "" {
			ev.DeviceID = w.dev.ID
		}
		if ev.DeviceName == "" {
			ev.DeviceName = w.dev.Name
		}
		if ev.Vendor == "" {
			ev.Vendor = string(w.dev.Vendor)
		}
		if ev.Host == "" {
			ev.Host = w.dev.Host
		}
		if ev.Source == "" {
			ev.Source = "stream"
		}
		if s.bus.Publish(ev) {
			now := s.bus.now().UTC()
			w.mu.Lock()
			w.status.EventsTotal++
			w.status.LastEventAt = now
			w.mu.Unlock()
		}
	}

	onStatus := func(mode string, connected bool, err error) {
		var emitOnline bool
		var onlineMode string

		w.mu.Lock()
		if strings.TrimSpace(mode) != "" {
			w.status.Mode = strings.TrimSpace(mode)
		}
		w.status.Connected = connected
		if connected {
			w.status.LastError = ""
			w.consecutiveFails = 0
			w.firstFailAt = time.Time{}
			w.backoffIdx = 0
			if w.health == healthOffline {
				emitOnline = true
				onlineMode = w.status.Mode
			}
			w.health = healthOnline
		} else if err != nil {
			w.status.LastError = err.Error()
		}
		w.mu.Unlock()

		if emitOnline {
			s.emitLifecycleEvent(w.dev, EventCameraOnline, fmt.Sprintf("Camera reconnected (%s)", onlineMode), nil)
		}
	}

	for {
		if ctx.Err() != nil {
			return
		}

		var fn CollectorFunc
		if !useFallback {
			fn = w.primaryFn
		} else {
			fn = w.fallbackFn
		}
		if fn == nil {
			w.mu.Lock()
			w.status.Mode = "unsupported"
			w.status.Connected = false
			w.status.LastError = "no collector registered"
			w.mu.Unlock()
			<-ctx.Done()
			return
		}

		err := runCollectorSafe(ctx, fn, w.dev, emit, onStatus)
		if ctx.Err() != nil {
			w.mu.Lock()
			w.status.Connected = false
			w.mu.Unlock()
			return
		}

		if errors.Is(err, ErrFallbackToONVIF) {
			if !useFallback && w.fallbackFn != nil {
				useFallback = true
				w.mu.Lock()
				w.backoffIdx = 0
				w.status.Mode = "fallback"
				w.status.Connected = false
				w.status.LastError = ""
				w.mu.Unlock()
				continue
			}
			w.mu.Lock()
			w.status.Mode = "unsupported"
			w.status.Connected = false
			w.status.LastError = err.Error()
			w.mu.Unlock()
			<-ctx.Done()
			return
		}

		// Auth/lockout guard: NEVER retry bad credentials in a backoff loop and
		// NEVER fall back to ONVIF with the same bad credentials (prevents
		// 30-minute camera account lockouts). Stay parked until SyncInventory()
		// observes updated credentials (credSig change) or endpoint change.
		if errors.Is(err, ErrAuthFailed) || IsAuthError(err) {
			errMsg := ErrAuthFailed.Error()
			if err != nil {
				errMsg = err.Error()
			}
			w.mu.Lock()
			w.status.Mode = "auth_error"
			w.status.Connected = false
			w.status.LastError = errMsg
			w.mu.Unlock()
			<-ctx.Done()
			return
		}

		// Connection dropped or failed; update status, check debounced offline
		// transition, and sleep with jittered exponential backoff.
		now := s.bus.now()
		errMsg := "stream closed"
		if err != nil {
			errMsg = err.Error()
		}

		s.mu.Lock()
		sched := s.backoffSchedule
		jitter := s.jitterFraction
		threshold := s.offlineThreshold
		debounce := s.offlineDebounce
		hook := s.onBackoffHook
		s.mu.Unlock()

		var (
			emitOffline bool
			reconnects  int64
			step        int
		)
		w.mu.Lock()
		w.status.Connected = false
		w.status.LastError = errMsg
		w.status.Reconnects++
		reconnects = w.status.Reconnects
		w.consecutiveFails++
		if w.firstFailAt.IsZero() {
			w.firstFailAt = now
		}
		if w.consecutiveFails >= threshold && now.Sub(w.firstFailAt) >= debounce && w.health != healthOffline {
			w.health = healthOffline
			emitOffline = true
		}
		step = w.backoffIdx
		if step >= len(sched) {
			step = len(sched) - 1
		}
		if w.backoffIdx < len(sched)-1 {
			w.backoffIdx++
		}
		w.mu.Unlock()

		if emitOffline {
			s.emitLifecycleEvent(w.dev, EventCameraOffline, fmt.Sprintf("Camera disconnected: %s", errMsg), map[string]any{
				"error":      errMsg,
				"reconnects": reconnects,
			})
		}

		baseDelay := sched[step]
		delay := applyJitter(baseDelay, jitter, rng)
		if hook != nil {
			hook(w.devID, step, delay)
		}

		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func runCollectorSafe(
	ctx context.Context,
	fn CollectorFunc,
	dev config.Device,
	emit func(Event),
	onStatus func(mode string, connected bool, err error),
) (retErr error) {
	defer func() {
		if r := recover(); r != nil {
			retErr = fmt.Errorf("collector panic: %v", r)
		}
	}()
	return fn(ctx, dev, emit, onStatus)
}

func (s *Supervisor) emitLifecycleEvent(dev config.Device, eventType, summary string, meta map[string]any) {
	ev := Event{
		DeviceID:   dev.ID,
		DeviceName: dev.Name,
		Vendor:     string(dev.Vendor),
		Host:       dev.Host,
		Channel:    0,
		EventType:  eventType,
		State:      StatePulse,
		Source:     "supervisor",
		Summary:    summary,
		Metadata:   meta,
	}
	s.bus.Publish(ev)
}

func applyJitter(base time.Duration, frac float64, rng *rand.Rand) time.Duration {
	if frac <= 0 || base <= 0 {
		return base
	}
	// Uniform in [1-frac, 1+frac].
	mult := (1.0 - frac) + 2.0*frac*rng.Float64()
	d := time.Duration(float64(base) * mult)
	if d <= 0 {
		return time.Millisecond
	}
	return d
}

func deviceCredSig(d config.Device) string {
	// Hash credentials rather than storing plaintext in fingerprint strings.
	credSum := sha256.Sum256([]byte(d.Username + "\x00" + d.Password + "\x00" + d.Proxy))
	return hex.EncodeToString(credSum[:8])
}

func deviceEndpointSig(d config.Device) string {
	return fmt.Sprintf("%s|%s|%d|%d|%s", d.ID, d.Host, d.Port, d.RTSPPort, d.Vendor)
}

func deviceFingerprint(d config.Device) string {
	return fmt.Sprintf("%s|%s|%s", deviceEndpointSig(d), d.Name, deviceCredSig(d))
}

func funcPtr(fn CollectorFunc) uintptr {
	if fn == nil {
		return 0
	}
	return reflect.ValueOf(fn).Pointer()
}
