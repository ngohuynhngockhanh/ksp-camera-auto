package eventbus

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
)

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func newFakeClock(start time.Time) *fakeClock {
	return &fakeClock{t: start}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func waitUntil(t *testing.T, timeout time.Duration, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out after %v waiting for: %s", timeout, desc)
}

func newTestInventory(t *testing.T) *config.Inventory {
	t.Helper()
	inv, err := config.LoadInventory(filepath.Join(t.TempDir(), "cameras.yaml"))
	if err != nil {
		t.Fatalf("LoadInventory: %v", err)
	}
	return inv
}

func TestEventsConfigYAMLRoundTripAndEncryption(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")

	// 1. Legacy YAML without any V2 event fields must load cleanly with V2 defaults.
	legacyYAML := `# header comment preserved
server:
  addr: ":2088"
events:
  enabled: false
  box_id: "legacy_box_01"
  mqtt_enabled: true
  mqtt_broker_host: "10.0.0.5"
custom_extra: "keep-me"
`
	if err := os.WriteFile(cfgPath, []byte(legacyYAML), 0o640); err != nil {
		t.Fatalf("write legacy config: %v", err)
	}

	loaded, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("config.Load legacy: %v", err)
	}
	if loaded.Events.Enabled {
		t.Fatalf("expected legacy enabled=false to be preserved")
	}
	if loaded.Events.BoxID != "legacy_box_01" || !loaded.Events.MQTTEnabled || loaded.Events.MQTTBrokerHost != "10.0.0.5" {
		t.Fatalf("unexpected legacy events config: %+v", loaded.Events)
	}
	if !loaded.Events.CaptureSnapshots {
		t.Fatalf("expected CaptureSnapshots default true for legacy YAML")
	}
	if loaded.Events.CooldownSeconds != 5 {
		t.Fatalf("expected CooldownSeconds default 5, got %d", loaded.Events.CooldownSeconds)
	}
	if loaded.Events.MaxSnapshotCache != 20 {
		t.Fatalf("expected MaxSnapshotCache default 20, got %d", loaded.Events.MaxSnapshotCache)
	}
	if !loaded.Events.TelegramIncludePhoto || loaded.Events.TelegramMinIntervalSec != 10 {
		t.Fatalf("unexpected Telegram defaults: includePhoto=%v minSec=%d", loaded.Events.TelegramIncludePhoto, loaded.Events.TelegramMinIntervalSec)
	}
	if loaded.Events.WebhookTimeoutSec != 5 {
		t.Fatalf("expected WebhookTimeoutSec default 5, got %d", loaded.Events.WebhookTimeoutSec)
	}

	// 2. SaveEventsConfig encrypts TelegramBotToken, WebhookSecret, HubSecret,
	//    MQTTPassword at rest while keeping unrelated YAML intact.
	tgToken := "123456789:SUPER_SECRET_TG_BOT_TOKEN_XYZ"
	whSecret := "wh-super-hmac-secret-999"
	hubSecret := "hub-secret-abc"
	mqttPass := "mqtt-pass-xyz"

	updatedEv := loaded.Events
	updatedEv.Enabled = true
	updatedEv.CooldownSeconds = 7
	updatedEv.CaptureSnapshots = false
	updatedEv.MaxSnapshotCache = 15
	updatedEv.MQTTPassword = mqttPass
	updatedEv.HubSecret = hubSecret
	updatedEv.TelegramEnabled = true
	updatedEv.TelegramBotToken = tgToken
	updatedEv.TelegramChatID = "-1001234567890"
	updatedEv.TelegramEventTypes = []string{"human", "lpr"}
	updatedEv.TelegramMinIntervalSec = 15
	updatedEv.TelegramIncludePhoto = false
	updatedEv.WebhookEnabled = true
	updatedEv.WebhookURL = "https://hooks.example.test/cam"
	updatedEv.WebhookSecret = whSecret
	updatedEv.WebhookEventTypes = []string{"intrusion", "line_cross"}
	updatedEv.WebhookTimeoutSec = 4
	updatedEv.DisabledDevices = []string{"cam-noisy-1", "192.168.1.99"}

	if err := config.SaveEventsConfig(cfgPath, updatedEv, loaded); err != nil {
		t.Fatalf("SaveEventsConfig: %v", err)
	}

	rawBytes, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read saved config: %v", err)
	}
	raw := string(rawBytes)
	for _, secret := range []string{tgToken, whSecret, hubSecret, mqttPass} {
		if strings.Contains(raw, secret) {
			t.Fatalf("config.yaml leaked plaintext secret %q:\n%s", secret, raw)
		}
	}
	if !strings.Contains(raw, "telegram_bot_token: enc:") {
		t.Fatalf("expected encrypted telegram_bot_token in config.yaml:\n%s", raw)
	}
	if !strings.Contains(raw, "webhook_secret: enc:") {
		t.Fatalf("expected encrypted webhook_secret in config.yaml:\n%s", raw)
	}
	if !strings.Contains(raw, "custom_extra:") || !strings.Contains(raw, ":2088") {
		t.Fatalf("SaveEventsConfig lost unrelated config fields:\n%s", raw)
	}

	// 3. Reloading decrypts secrets transparently and respects explicit false booleans.
	reloaded, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("reload config: %v", err)
	}
	if !reloaded.Events.Enabled || reloaded.Events.CaptureSnapshots || reloaded.Events.TelegramIncludePhoto {
		t.Fatalf("expected explicit booleans preserved: %+v", reloaded.Events)
	}
	if reloaded.Events.TelegramBotToken != tgToken || reloaded.Events.WebhookSecret != whSecret ||
		reloaded.Events.HubSecret != hubSecret || reloaded.Events.MQTTPassword != mqttPass {
		t.Fatalf("decrypted secrets mismatch")
	}
	if reloaded.Events.CooldownSeconds != 7 || reloaded.Events.MaxSnapshotCache != 15 ||
		reloaded.Events.TelegramMinIntervalSec != 15 || reloaded.Events.WebhookTimeoutSec != 4 {
		t.Fatalf("reloaded numeric fields mismatch: %+v", reloaded.Events)
	}
	if len(reloaded.Events.DisabledDevices) != 2 || reloaded.Events.DisabledDevices[0] != "cam-noisy-1" {
		t.Fatalf("reloaded DisabledDevices mismatch: %+v", reloaded.Events.DisabledDevices)
	}
}

func TestNormalizeEventTypeAndState(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{"VMD", EventMotion},
		{"VideoMotion", EventMotion},
		{"tns1:RuleEngine/CellMotionDetector/Motion", EventMotion},
		{"tns1:VideoSource/MotionAlarm", EventMotion},
		{"HumanFormAlarmOn", EventHuman},
		{"human_vehicle", EventHuman},
		{"tnshik:RuleEngine/PeopleDetector/Human", EventHuman},
		{"SmartMotionVehicle", EventVehicle},
		{"Car", EventVehicle},
		{"AnimalDetection", EventPet},
		{"face_detection", EventFace},
		{"FaceRecognition", EventFace},
		{"license_plate", EventLPR},
		{"ANPR", EventLPR},
		{"CrossLineDetection", EventLineCross},
		{"tns1:RuleEngine/LineDetector/Crossed", EventLineCross},
		{"CrossBoundaryDetection", EventLineCross},
		{"fielddetection", EventIntrusion},
		{"SMD_ALARM_AREA", EventIntrusion},
		{"tns1:RuleEngine/FieldDetector/ObjectsInside", EventIntrusion},
		{"regionEntrance", EventRegionEnter},
		{"regionExiting", EventRegionExit},
		{"VideoBlind", EventTamper},
		{"shelteralarm", EventTamper},
		{"tns1:AudioAnalytics/Audio/DetectedSound", EventAudio},
		{"LocalAlarm", EventIOAlarm},
		{"tns1:Device/Trigger/DigitalInput", EventIOAlarm},
		{"diskfull", EventDiskFull},
		{"StorageLowSpace", EventDiskFull},
		{"disk_nodisk", EventDiskError},
		{"tns1:Device/HardwareFailure/StorageFailure", EventDiskError},
		{"VIDEOLOST", EventVideoLoss},
		{"tns1:VideoSource/SignalLoss", EventVideoLoss},
		{"camera_offline", EventCameraOffline},
		{"camera_online", EventCameraOnline},
		{"NetIPConflict", EventNetError},
		{"illaccess", EventIllegalAccess},
	}
	for _, tc := range cases {
		got := NormalizeEventType(tc.raw)
		if got != tc.want {
			t.Errorf("NormalizeEventType(%q) = %q, want %q", tc.raw, got, tc.want)
		}
		if !IsCanonicalEventType(got) {
			t.Errorf("expected %q to be canonical", got)
		}
	}
	if len(CanonicalEventTypes()) != 20 {
		t.Fatalf("expected 20 canonical event types, got %d", len(CanonicalEventTypes()))
	}

	if NormalizeEventState("Active") != StateStart {
		t.Fatalf("expected start")
	}
	if NormalizeEventState("0") != StateEnd || NormalizeEventState("inactive") != StateEnd {
		t.Fatalf("expected end")
	}
	if NormalizeEventState("") != StatePulse || NormalizeEventState("pulse") != StatePulse {
		t.Fatalf("expected pulse")
	}
}

func TestSnapshotLRUItemAnd3MiBByteEviction(t *testing.T) {
	bus := New(config.EventsConfig{
		BoxID:             "box-lru",
		MaxRetainedEvents: 200,
		MaxSnapshotCache:  20,
	}, nil)
	defer bus.Close()

	// 1. Verify raw SnapshotB64 & BackgroundB64 are NEVER retained in the 200-event ring,
	//    while LRU serves GetSnapshot and ring carries HasSnapshot + SnapshotURL.
	jpgBytes := []byte("\xff\xd8\xff\xe0fake-jpeg-payload-12345")
	b64 := base64.StdEncoding.EncodeToString(jpgBytes)
	if !bus.Publish(Event{
		ID:            "ev-snap-1",
		DeviceID:      "cam-1",
		Channel:       1,
		EventType:     EventHuman,
		State:         StateStart,
		SnapshotB64:   b64,
		BackgroundB64: b64,
	}) {
		t.Fatal("expected publish to succeed")
	}

	ring := bus.ListEvents("cam-1", "", 10)
	if len(ring) != 1 {
		t.Fatalf("expected 1 retained event, got %d", len(ring))
	}
	if ring[0].SnapshotB64 != "" || ring[0].BackgroundB64 != "" {
		t.Fatalf("ring buffer MUST NOT retain SnapshotB64/BackgroundB64: %+v", ring[0])
	}
	if !ring[0].HasSnapshot || ring[0].SnapshotURL != "/api/events/snapshot?id=ev-snap-1" {
		t.Fatalf("unexpected ring snapshot metadata: has=%v url=%q", ring[0].HasSnapshot, ring[0].SnapshotURL)
	}
	gotSnap, ok := bus.GetSnapshot("ev-snap-1")
	if !ok || !bytes.Equal(gotSnap, jpgBytes) {
		t.Fatalf("GetSnapshot mismatch: ok=%v len=%d", ok, len(gotSnap))
	}

	// 2. Hard 3 MiB byte cap: insert four 1 MiB raw snapshots -> oldest evicted, total <= 3 MiB.
	oneMiB := bytes.Repeat([]byte{0xAB}, 1024*1024)
	for i := 1; i <= 4; i++ {
		id := fmt.Sprintf("ev-1m-%d", i)
		ok := bus.Publish(Event{
			ID:            id,
			DeviceID:      fmt.Sprintf("cam-big-%d", i),
			Channel:       1,
			EventType:     EventLPR,
			SnapshotBytes: oneMiB,
		})
		if !ok {
			t.Fatalf("publish %s failed", id)
		}
	}
	st := bus.Status()
	if st.SnapshotCacheBytes > DefaultMaxSnapshotBytes {
		t.Fatalf("snapshot cache exceeded 3 MiB hard cap: %d > %d", st.SnapshotCacheBytes, DefaultMaxSnapshotBytes)
	}
	if st.SnapshotCacheCount != 3 {
		t.Fatalf("expected 3 items (3 MiB total) after four 1 MiB inserts, got count=%d bytes=%d", st.SnapshotCacheCount, st.SnapshotCacheBytes)
	}
	if _, ok := bus.GetSnapshot("ev-1m-1"); ok {
		t.Fatal("expected oldest 1 MiB snapshot ev-1m-1 to be evicted")
	}
	// Promote ev-1m-2 via GetSnapshot, then insert another 1 MiB -> ev-1m-3 must evict before ev-1m-2!
	if _, ok := bus.GetSnapshot("ev-1m-2"); !ok {
		t.Fatal("expected ev-1m-2 to still be cached")
	}
	bus.Publish(Event{
		ID:            "ev-1m-5",
		DeviceID:      "cam-big-5",
		Channel:       1,
		EventType:     EventLPR,
		SnapshotBytes: oneMiB,
	})
	if _, ok := bus.GetSnapshot("ev-1m-2"); !ok {
		t.Fatal("expected LRU-promoted ev-1m-2 to survive eviction")
	}
	if _, ok := bus.GetSnapshot("ev-1m-3"); ok {
		t.Fatal("expected least-recently-used ev-1m-3 to be evicted")
	}

	// 3. Oversized (> 3 MiB) single snapshot rejected safely without corrupting cache.
	tooBig := make([]byte, DefaultMaxSnapshotBytes+1024)
	bus.Publish(Event{
		ID:            "ev-giant",
		DeviceID:      "cam-giant",
		Channel:       1,
		EventType:     EventFace,
		SnapshotBytes: tooBig,
	})
	if _, ok := bus.GetSnapshot("ev-giant"); ok {
		t.Fatal("expected >3MiB snapshot to be rejected from LRU")
	}
	if _, total := bus.snapshots.Stats(); total > DefaultMaxSnapshotBytes {
		t.Fatalf("cache bytes exceeded cap: %d", total)
	}

	// 4. MaxSnapshotCache item cap (shrink to 2 via SetConfig -> immediately evicts to <= 2).
	cfg := bus.GetConfig()
	cfg.MaxSnapshotCache = 2
	if err := bus.SetConfig(cfg); err != nil {
		t.Fatalf("SetConfig shrink cache: %v", err)
	}
	if cnt, _ := bus.snapshots.Stats(); cnt > 2 {
		t.Fatalf("expected cache shrunk to <= 2 items, got %d", cnt)
	}
}

func TestOnDemandSnapshotPoolBoundedConcurrencyAndTimeout(t *testing.T) {
	bus := New(config.EventsConfig{
		BoxID:            "box-snap-pool",
		CaptureSnapshots: true,
		MaxSnapshotCache: 20,
	}, nil)
	defer bus.Close()

	var (
		inFlight      int32
		maxConcurrent int32
		fetchedCount  int32
		hadDeadline   atomic.Bool
	)
	bus.SetSnapshotFetcher(func(ctx context.Context, deviceID string, channel int) ([]byte, error) {
		if _, ok := ctx.Deadline(); ok {
			hadDeadline.Store(true)
		}
		cur := atomic.AddInt32(&inFlight, 1)
		for {
			prev := atomic.LoadInt32(&maxConcurrent)
			if cur <= prev || atomic.CompareAndSwapInt32(&maxConcurrent, prev, cur) {
				break
			}
		}
		defer atomic.AddInt32(&inFlight, -1)
		time.Sleep(40 * time.Millisecond)
		atomic.AddInt32(&fetchedCount, 1)
		return []byte(fmt.Sprintf("\xff\xd8snap-%s-ch%d", deviceID, channel)), nil
	})

	// Publish 8 events without snapshots -> Publish MUST return immediately (< 30ms).
	start := time.Now()
	for i := 0; i < 8; i++ {
		bus.Publish(Event{
			ID:        fmt.Sprintf("ev-cap-%d", i),
			DeviceID:  fmt.Sprintf("cam-%d", i),
			Channel:   1,
			EventType: EventHuman,
			State:     StateStart,
		})
	}
	if elapsed := time.Since(start); elapsed > 100*time.Millisecond {
		t.Fatalf("Publish blocked on snapshot capture: took %v", elapsed)
	}

	// End transitions & camera_offline MUST NOT trigger snapshot capture.
	bus.Publish(Event{ID: "ev-end-nocap", DeviceID: "cam-end", Channel: 1, EventType: EventMotion, State: StateEnd})
	bus.Publish(Event{ID: "ev-off-nocap", DeviceID: "cam-off", Channel: 0, EventType: EventCameraOffline, State: StatePulse})

	waitUntil(t, 3*time.Second, "all 8 on-demand snapshots captured", func() bool {
		return atomic.LoadInt32(&fetchedCount) == 8
	})

	if got := atomic.LoadInt32(&maxConcurrent); got > snapshotWorkerCount {
		t.Fatalf("snapshot pool exceeded 2 workers: maxConcurrent=%d", got)
	}
	if !hadDeadline.Load() {
		t.Fatal("expected snapshot fetcher context to have a 3s timeout deadline")
	}

	// Verify LRU populated AND retained ring event updated with HasSnapshot/SnapshotURL.
	snap, ok := bus.GetSnapshot("ev-cap-3")
	if !ok || !strings.Contains(string(snap), "snap-cam-3-ch1") {
		t.Fatalf("unexpected captured snapshot: ok=%v data=%q", ok, string(snap))
	}
	listed := bus.ListEvents("cam-3", "", 5)
	if len(listed) != 1 || !listed[0].HasSnapshot || listed[0].SnapshotURL != "/api/events/snapshot?id=ev-cap-3" {
		t.Fatalf("expected retained event updated with snapshot metadata: %+v", listed)
	}
	if _, ok := bus.GetSnapshot("ev-end-nocap"); ok {
		t.Fatal("State==end should not capture snapshot")
	}
	if _, ok := bus.GetSnapshot("ev-off-nocap"); ok {
		t.Fatal("camera_offline should not capture snapshot")
	}
}

func TestTwoStageDedupAndCooldown(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC))
	bus := New(config.EventsConfig{
		BoxID:           "box-cd",
		CooldownSeconds: 5, // default: 5s motion, 2s AI
	}, nil)
	bus.nowFn = clk.Now
	defer bus.Close()

	// Stage 1: exact (device, channel, type, state, timestamp) dedup.
	if !bus.Publish(Event{DeviceID: "cam-1", Channel: 1, EventType: EventMotion, State: StateStart, Timestamp: "2026-12-08T10:00:00Z"}) {
		t.Fatal("first motion start must pass")
	}
	if bus.Publish(Event{DeviceID: "cam-1", Channel: 1, EventType: EventMotion, State: StateStart, Timestamp: "2026-12-08T10:00:00Z"}) {
		t.Fatal("exact duplicate must be dropped by stage 1")
	}

	// Stage 2: motion burst with new timestamp at t+2s -> suppressed (5s motion cooldown).
	clk.Advance(2 * time.Second)
	if bus.Publish(Event{DeviceID: "cam-1", Channel: 1, EventType: EventMotion, State: StateStart, Timestamp: "2026-12-08T10:00:02Z"}) {
		t.Fatal("motion within 5s cooldown must be suppressed")
	}

	// State=="end" MUST ALWAYS pass even inside the 5s motion cooldown!
	if !bus.Publish(Event{DeviceID: "cam-1", Channel: 1, EventType: EventMotion, State: StateEnd, Timestamp: "2026-12-08T10:00:02Z"}) {
		t.Fatal("motion end clear transition MUST bypass stage 2 cooldown")
	}

	// Independent event type (AI human) on the SAME camera/channel passes immediately.
	if !bus.Publish(Event{DeviceID: "cam-1", Channel: 1, EventType: EventHuman, State: StateStart, Timestamp: "2026-12-08T10:00:02Z"}) {
		t.Fatal("AI human on same channel has independent cooldown")
	}
	// AI burst 1s later -> suppressed (2s AI cooldown).
	clk.Advance(1 * time.Second)
	if bus.Publish(Event{DeviceID: "cam-1", Channel: 1, EventType: EventHuman, State: StateStart, Timestamp: "2026-12-08T10:00:03Z"}) {
		t.Fatal("AI human within 2s cooldown must be suppressed")
	}
	// At t+4.1s (2.1s after first AI human, 4.1s after motion): AI passes, motion STILL suppressed!
	clk.Advance(1100 * time.Millisecond)
	if !bus.Publish(Event{DeviceID: "cam-1", Channel: 1, EventType: EventHuman, State: StateStart, Timestamp: "2026-12-08T10:00:04Z"}) {
		t.Fatal("AI human after 2s cooldown must pass")
	}
	if bus.Publish(Event{DeviceID: "cam-1", Channel: 1, EventType: EventMotion, State: StateStart, Timestamp: "2026-12-08T10:00:04Z"}) {
		t.Fatal("motion at 4.1s must still be inside 5s cooldown")
	}
	// At t+5.1s: motion passes!
	clk.Advance(1 * time.Second)
	if !bus.Publish(Event{DeviceID: "cam-1", Channel: 1, EventType: EventMotion, State: StateStart, Timestamp: "2026-12-08T10:00:05Z"}) {
		t.Fatal("motion after 5s cooldown must pass")
	}

	// camera_offline and camera_online ALWAYS bypass cooldown.
	if !bus.Publish(Event{DeviceID: "cam-1", Channel: 0, EventType: EventCameraOffline, Timestamp: "2026-12-08T10:00:05Z"}) {
		t.Fatal("first camera_offline must pass")
	}
	clk.Advance(500 * time.Millisecond)
	if !bus.Publish(Event{DeviceID: "cam-1", Channel: 0, EventType: EventCameraOffline, Timestamp: "2026-12-08T10:00:06Z"}) {
		t.Fatal("camera_offline must always bypass stage 2 cooldown")
	}
	if !bus.Publish(Event{DeviceID: "cam-1", Channel: 0, EventType: EventCameraOnline, Timestamp: "2026-12-08T10:00:06Z"}) {
		t.Fatal("camera_online must always bypass stage 2 cooldown")
	}
}

func TestSupervisorHotStartStopReconcileAndFallback(t *testing.T) {
	inv := newTestInventory(t)
	_ = inv.Upsert(config.Device{
		ID:     "dahua-1",
		Name:   "Cong Chinh",
		Host:   "192.168.1.10",
		Port:   37777,
		Vendor: config.VendorDahua,
	})
	_ = inv.Upsert(config.Device{
		ID:     "tvt-fallback",
		Name:   "San Sau",
		Host:   "192.168.1.20",
		Port:   80,
		Vendor: config.VendorTVT,
	})

	// Start with Enabled=false (verifying the critical hot-enable-after-boot bug fix!).
	bus := New(config.EventsConfig{
		Enabled: false,
		BoxID:   "box-sup",
	}, inv)
	defer bus.Close()

	var (
		mu             sync.Mutex
		activeCount    = map[string]int{}
		totalStarts    = map[string]int{}
		savedConfigs   []config.EventsConfig
		fallbackActive atomic.Int32
	)
	bus.SetOnConfigSave(func(cfg config.EventsConfig) error {
		mu.Lock()
		savedConfigs = append(savedConfigs, cfg)
		mu.Unlock()
		return nil
	})

	bus.RegisterCollector("dahua", func(ctx context.Context, dev config.Device, emit func(Event), onStatus func(string, bool, error)) error {
		mu.Lock()
		activeCount[dev.ID]++
		totalStarts[dev.ID]++
		mu.Unlock()
		defer func() {
			mu.Lock()
			activeCount[dev.ID]--
			mu.Unlock()
		}()
		onStatus("dvrip", true, nil)
		emit(Event{Channel: 1, EventType: EventHuman, State: StateStart, Summary: "Person detected"})
		<-ctx.Done()
		return ctx.Err()
	})
	// TVT primary collector signals ErrFallbackToONVIF -> Supervisor must immediately run fallback!
	bus.RegisterCollector("tvt", func(ctx context.Context, dev config.Device, emit func(Event), onStatus func(string, bool, error)) error {
		return ErrFallbackToONVIF
	})
	bus.RegisterFallbackCollector(func(ctx context.Context, dev config.Device, emit func(Event), onStatus func(string, bool, error)) error {
		fallbackActive.Add(1)
		defer fallbackActive.Add(-1)
		onStatus("onvif_pullpoint", true, nil)
		emit(Event{Channel: 1, EventType: EventMotion, State: StateStart})
		<-ctx.Done()
		return ctx.Err()
	})

	bus.Start(context.Background())
	time.Sleep(40 * time.Millisecond)
	if len(bus.CollectorStatuses()) != 0 {
		t.Fatalf("expected 0 collectors when Enabled=false at boot, got %+v", bus.CollectorStatuses())
	}

	// Hot-enable via SetConfig -> collectors MUST start immediately & config persisted!
	cfg := bus.GetConfig()
	cfg.Enabled = true
	if err := bus.SetConfig(cfg); err != nil {
		t.Fatalf("SetConfig enable: %v", err)
	}

	waitUntil(t, 2*time.Second, "dahua + tvt fallback collectors connected", func() bool {
		st := bus.Status()
		if len(st.Collectors) != 2 {
			return false
		}
		for _, c := range st.Collectors {
			if !c.Connected || c.EventsTotal < 1 {
				return false
			}
		}
		return true
	})

	st := bus.Status()
	if st.Collectors[0].DeviceID != "dahua-1" || st.Collectors[0].Mode != "dvrip" {
		t.Fatalf("unexpected dahua collector status: %+v", st.Collectors[0])
	}
	if st.Collectors[1].DeviceID != "tvt-fallback" || st.Collectors[1].Mode != "onvif_pullpoint" {
		t.Fatalf("unexpected tvt fallback collector status: %+v", st.Collectors[1])
	}
	if fallbackActive.Load() != 1 {
		t.Fatalf("expected 1 active fallback collector, got %d", fallbackActive.Load())
	}
	mu.Lock()
	if len(savedConfigs) != 1 || !savedConfigs[0].Enabled {
		mu.Unlock()
		t.Fatalf("expected onConfigSave called with Enabled=true, got %+v", savedConfigs)
	}
	mu.Unlock()

	// Add a 3rd camera (generic ONVIF, no primary collector) -> SyncInventory launches fallback!
	_ = inv.Upsert(config.Device{
		ID:     "onvif-3",
		Name:   "Cua Phu",
		Host:   "192.168.1.30",
		Port:   80,
		Vendor: config.VendorONVIF,
	})
	bus.SyncInventory()
	waitUntil(t, 2*time.Second, "3rd camera collector started", func() bool {
		return len(bus.CollectorStatuses()) == 3 && fallbackActive.Load() == 2
	})

	// Update dahua-1 port in inventory -> SyncInventory restarts it cleanly.
	_ = inv.Upsert(config.Device{
		ID:     "dahua-1",
		Name:   "Cong Chinh",
		Host:   "192.168.1.10",
		Port:   37778,
		Vendor: config.VendorDahua,
	})
	bus.SyncInventory()
	waitUntil(t, 2*time.Second, "dahua-1 restarted after port change", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return totalStarts["dahua-1"] >= 2 && activeCount["dahua-1"] == 1
	})

	// Opt-out tvt-fallback via DisabledDevices -> stops that collector only.
	cfg = bus.GetConfig()
	cfg.DisabledDevices = []string{"tvt-fallback"}
	_ = bus.SetConfig(cfg)
	waitUntil(t, 2*time.Second, "disabled device stopped", func() bool {
		return len(bus.CollectorStatuses()) == 2 && fallbackActive.Load() == 1
	})

	// Hot-disable via SetConfig -> all collectors stop cleanly.
	cfg = bus.GetConfig()
	cfg.Enabled = false
	_ = bus.SetConfig(cfg)
	waitUntil(t, 2*time.Second, "all collectors stopped on hot disable", func() bool {
		mu.Lock()
		dActive := activeCount["dahua-1"]
		mu.Unlock()
		return len(bus.CollectorStatuses()) == 0 && dActive == 0 && fallbackActive.Load() == 0
	})
}

func TestSupervisorBackoffAndDebouncedOfflineOnline(t *testing.T) {
	inv := newTestInventory(t)
	_ = inv.Upsert(config.Device{
		ID:     "cam-flaky",
		Name:   "Cam Flaky",
		Host:   "192.168.1.55",
		Port:   80,
		Vendor: config.VendorHikvision,
	})

	bus := New(config.EventsConfig{
		Enabled: true,
		BoxID:   "box-backoff",
	}, inv)
	defer bus.Close()

	// Configure fast deterministic schedule preserving the 5-step shape + 20% jitter.
	fastSched := []time.Duration{
		20 * time.Millisecond,
		30 * time.Millisecond,
		40 * time.Millisecond,
		50 * time.Millisecond,
		60 * time.Millisecond,
	}
	var (
		backoffMu     sync.Mutex
		backoffSteps  []int
		backoffDelays []time.Duration
	)
	bus.supervisor.mu.Lock()
	bus.supervisor.backoffSchedule = fastSched
	bus.supervisor.offlineThreshold = 2
	bus.supervisor.offlineDebounce = 15 * time.Millisecond
	bus.supervisor.onBackoffHook = func(devID string, step int, delay time.Duration) {
		backoffMu.Lock()
		backoffSteps = append(backoffSteps, step)
		backoffDelays = append(backoffDelays, delay)
		backoffMu.Unlock()
	}
	bus.supervisor.mu.Unlock()

	subCh, unsub := bus.Subscribe()
	defer unsub()

	// Collector sequence:
	// attempt 1: connect, then transient drop (1 failure -> NO offline!)
	// attempt 2: immediate reconnect (resets backoff & fails -> NO offline/online flap!)
	// attempts 3..7: sustained errors -> emits camera_offline ONCE, climbs backoff steps 0..4
	// attempt 8: reconnects -> emits camera_online ONCE & resets backoff!
	var attempt atomic.Int32
	bus.RegisterCollector("hikvision", func(ctx context.Context, dev config.Device, emit func(Event), onStatus func(string, bool, error)) error {
		n := attempt.Add(1)
		switch {
		case n == 1:
			onStatus("isapi", true, nil)
			return errors.New("transient drop")
		case n == 2:
			onStatus("isapi", true, nil)
			time.Sleep(5 * time.Millisecond)
			return errors.New("disconnect start")
		case n >= 3 && n <= 7:
			return fmt.Errorf("dial error #%d", n)
		default:
			onStatus("isapi", true, nil)
			<-ctx.Done()
			return ctx.Err()
		}
	})

	bus.Start(context.Background())

	var (
		offlineCnt int
		onlineCnt  int
	)
	deadline := time.After(4 * time.Second)
	for onlineCnt < 1 {
		select {
		case ev := <-subCh:
			if ev.EventType == EventCameraOffline {
				offlineCnt++
			}
			if ev.EventType == EventCameraOnline {
				onlineCnt++
			}
		case <-deadline:
			t.Fatalf("timed out waiting for offline->online transition (offline=%d online=%d attempt=%d)", offlineCnt, onlineCnt, attempt.Load())
		}
	}

	if offlineCnt != 1 || onlineCnt != 1 {
		t.Fatalf("expected exactly 1 camera_offline and 1 camera_online (debounced), got offline=%d online=%d", offlineCnt, onlineCnt)
	}

	backoffMu.Lock()
	steps := append([]int(nil), backoffSteps...)
	delays := append([]time.Duration(nil), backoffDelays...)
	backoffMu.Unlock()

	// Verify backoff climbed through steps 0, 1, 2, 3, 4 (after reset on attempt 2) and jitter stayed in +/-20%.
	maxStep := 0
	for i, step := range steps {
		if step > maxStep {
			maxStep = step
		}
		base := fastSched[step]
		minD := time.Duration(float64(base) * 0.79)
		maxD := time.Duration(float64(base) * 1.21)
		if delays[i] < minD || delays[i] > maxD {
			t.Fatalf("jittered delay[%d]=%v out of [0.8,1.2]*%v", i, delays[i], base)
		}
	}
	if maxStep < 4 {
		t.Fatalf("expected exponential backoff to reach max step 4, got steps=%v", steps)
	}
}

func TestAsyncMQTTSinkAndDropOldestBackpressure(t *testing.T) {
	bus := New(config.EventsConfig{
		BoxID:               "box_mqtt",
		MQTTEnabled:         true,
		MQTTTopicPrefix:     "kspcam/events",
		MQTTIncludeSnapshot: false,
	}, nil)
	defer bus.Close()

	gate := make(chan struct{})
	var (
		mu       sync.Mutex
		topics   []string
		payloads [][]byte
	)
	bus.mu.Lock()
	bus.mqttPubFn = func(topic string, payload []byte) error {
		<-gate
		mu.Lock()
		topics = append(topics, topic)
		payloads = append(payloads, append([]byte(nil), payload...))
		mu.Unlock()
		return nil
	}
	bus.mu.Unlock()

	// Publish while MQTT worker is stalled on gate -> Publish MUST return immediately!
	start := time.Now()
	jpg := []byte("\xff\xd8tiny-thumb")
	ok := bus.Publish(Event{
		ID:            "ev-mqtt-1",
		DeviceID:      "cam:01",
		Channel:       2,
		EventType:     EventHuman,
		State:         StateStart,
		SnapshotB64:   base64.StdEncoding.EncodeToString(jpg),
		BackgroundB64: base64.StdEncoding.EncodeToString(jpg),
	})
	if !ok {
		t.Fatal("Publish failed")
	}
	if elapsed := time.Since(start); elapsed > 50*time.Millisecond {
		t.Fatalf("Publish blocked on stalled MQTT sink: %v", elapsed)
	}

	close(gate)
	waitUntil(t, 2*time.Second, "async MQTT event delivered", func() bool {
		return bus.Status().MQTTPublished == 1
	})

	mu.Lock()
	defer mu.Unlock()
	if len(topics) != 1 || topics[0] != "kspcam/events/box_mqtt/cam_01/ch2/human" {
		t.Fatalf("unexpected MQTT topic: %v", topics)
	}
	var decoded Event
	if err := json.Unmarshal(payloads[0], &decoded); err != nil {
		t.Fatalf("decode MQTT payload: %v", err)
	}
	if decoded.SnapshotB64 != "" || decoded.BackgroundB64 != "" {
		t.Fatalf("expected SnapshotB64 stripped when MQTTIncludeSnapshot=false")
	}
	if !decoded.HasSnapshot || decoded.SnapshotURL != "/api/events/snapshot?id=ev-mqtt-1" {
		t.Fatalf("expected HasSnapshot & SnapshotURL in MQTT payload: %+v", decoded)
	}

	// Verify dropOldestQueue drops oldest when capacity is exceeded.
	q := newDropOldestQueue[int](3)
	for i := 1; i <= 5; i++ {
		q.Push(i)
	}
	if q.Dropped() != 2 || q.Len() != 3 {
		t.Fatalf("expected dropped=2 len=3, got dropped=%d len=%d", q.Dropped(), q.Len())
	}
	var got []int
	for {
		v, ok := q.TryPop()
		if !ok {
			break
		}
		got = append(got, v)
	}
	if len(got) != 3 || got[0] != 3 || got[1] != 4 || got[2] != 5 {
		t.Fatalf("expected [3 4 5] after drop-oldest, got %v", got)
	}
}

func TestAsyncHubBatchPushSink(t *testing.T) {
	encSecret, err := config.Encrypt("hub-secret-encrypted-77")
	if err != nil {
		t.Fatalf("config.Encrypt: %v", err)
	}

	var (
		mu        sync.Mutex
		gotSecret string
		gotEvents []Event
	)
	hubSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			BoxID  string  `json:"box_id"`
			Events []Event `json:"events"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		mu.Lock()
		gotSecret = r.Header.Get("X-Box-Secret")
		gotEvents = append(gotEvents, body.Events...)
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer hubSrv.Close()

	bus := New(config.EventsConfig{
		BoxID:          "box-hub-v2",
		HubPushEnabled: true,
		HubURL:         hubSrv.URL,
		HubSecret:      encSecret,
	}, nil)
	defer bus.Close()

	for i := 0; i < 5; i++ {
		bus.Publish(Event{
			DeviceID:  fmt.Sprintf("cam-%d", i),
			Channel:   1,
			EventType: EventIntrusion,
			State:     StateStart,
		})
	}

	waitUntil(t, 2*time.Second, "all 5 hub events pushed", func() bool {
		return bus.Status().HubPushed == 5
	})

	mu.Lock()
	defer mu.Unlock()
	if gotSecret != "hub-secret-encrypted-77" {
		t.Fatalf("expected decrypted hub secret header, got %q", gotSecret)
	}
	if len(gotEvents) != 5 {
		t.Fatalf("expected 5 hub events, got %d", len(gotEvents))
	}
}

func TestTelegramSinkPhotoMessageRateLimitAndEncryptedToken(t *testing.T) {
	plainToken := "99887766:ABCdefGHIjklMNOpqrstUVWXyz"
	encToken, err := config.Encrypt(plainToken)
	if err != nil {
		t.Fatalf("Encrypt token: %v", err)
	}

	type tgCall struct {
		path      string
		chatID    string
		text      string
		photoData []byte
	}
	var (
		mu    sync.Mutex
		calls []tgCall
	)
	tgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ct := r.Header.Get("Content-Type")
		call := tgCall{path: r.URL.Path}
		if strings.HasPrefix(ct, "multipart/form-data") {
			if err := r.ParseMultipartForm(4 << 20); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			call.chatID = r.FormValue("chat_id")
			call.text = r.FormValue("caption")
			f, _, err := r.FormFile("photo")
			if err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			call.photoData, _ = io.ReadAll(f)
			_ = f.Close()
		} else {
			var body struct {
				ChatID string `json:"chat_id"`
				Text   string `json:"text"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			call.chatID = body.ChatID
			call.text = body.Text
		}
		mu.Lock()
		calls = append(calls, call)
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer tgSrv.Close()

	clk := newFakeClock(time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC))
	bus := New(config.EventsConfig{
		BoxID:                  "box-tg",
		CaptureSnapshots:       true,
		TelegramEnabled:        true,
		TelegramBotToken:       encToken,
		TelegramChatID:         "-100999",
		TelegramEventTypes:     []string{"human", "intrusion"},
		TelegramMinIntervalSec: 10,
		TelegramIncludePhoto:   true,
	}, nil)
	bus.nowFn = clk.Now
	bus.SetTelegramAPIBase(tgSrv.URL)
	defer bus.Close()

	// On-demand snapshot fetcher returns JPEG for cam-photo, fails for cam-text.
	photoBytes := []byte("\xff\xd8\xff\xe0telegram-live-photo")
	bus.SetSnapshotFetcher(func(ctx context.Context, deviceID string, channel int) ([]byte, error) {
		if deviceID == "cam-photo" {
			time.Sleep(30 * time.Millisecond)
			return photoBytes, nil
		}
		return nil, errors.New("no snapshot")
	})

	// 1. Filtered-out event type (motion) -> must NOT hit Telegram.
	bus.Publish(Event{DeviceID: "cam-photo", Channel: 1, EventType: EventMotion, State: StateStart})

	// 2. End transition -> must NOT hit Telegram.
	bus.Publish(Event{DeviceID: "cam-photo", Channel: 1, EventType: EventHuman, State: StateEnd})

	// 3. Matching human event -> waits for on-demand snapshot and calls sendPhoto!
	bus.Publish(Event{
		ID:         "ev-tg-photo",
		DeviceID:   "cam-photo",
		DeviceName: "Gate <Main> & A",
		Channel:    1,
		EventType:  EventHuman,
		State:      StateStart,
		Summary:    "Person entered",
	})
	waitUntil(t, 3*time.Second, "Telegram sendPhoto delivered", func() bool {
		return bus.Status().TelegramSent == 1
	})

	// 4. Rate-limited second alert on SAME device 3s later (< 10s) -> skipped!
	clk.Advance(3 * time.Second)
	bus.Publish(Event{
		ID:        "ev-tg-ratelimited",
		DeviceID:  "cam-photo",
		Channel:   1,
		EventType: EventIntrusion,
		State:     StateStart,
	})

	// 5. Different device with failed snapshot -> falls back to sendMessage immediately!
	bus.Publish(Event{
		ID:        "ev-tg-text",
		DeviceID:  "cam-text",
		Channel:   2,
		EventType: EventIntrusion,
		State:     StateStart,
	})
	waitUntil(t, 2*time.Second, "Telegram sendMessage delivered", func() bool {
		return bus.Status().TelegramSent == 2
	})

	// 6. Advance fake clock past 10s -> cam-photo allowed again!
	clk.Advance(11 * time.Second)
	bus.Publish(Event{
		ID:        "ev-tg-after-rl",
		DeviceID:  "cam-photo",
		Channel:   1,
		EventType: EventHuman,
		State:     StateStart,
	})
	waitUntil(t, 2*time.Second, "Telegram 3rd alert delivered after rate limit", func() bool {
		return bus.Status().TelegramSent == 3
	})

	mu.Lock()
	defer mu.Unlock()
	if len(calls) != 3 {
		t.Fatalf("expected 3 Telegram API calls, got %d: %+v", len(calls), calls)
	}
	if calls[0].path != "/bot"+plainToken+"/sendPhoto" {
		t.Fatalf("expected sendPhoto with decrypted token, got %q", calls[0].path)
	}
	if !bytes.Equal(calls[0].photoData, photoBytes) {
		t.Fatalf("sendPhoto JPEG payload mismatch")
	}
	if !strings.Contains(calls[0].text, "Gate &lt;Main&gt; &amp; A") {
		t.Fatalf("expected HTML-escaped device name in caption, got %q", calls[0].text)
	}
	if calls[1].path != "/bot"+plainToken+"/sendMessage" || calls[1].chatID != "-100999" {
		t.Fatalf("expected sendMessage fallback on cam-text, got %+v", calls[1])
	}
}

func TestWebhookSinkHMACFilterTimeoutAndRetry(t *testing.T) {
	plainSecret := "kspcam-hmac-top-secret-42"
	encSecret, err := config.Encrypt(plainSecret)
	if err != nil {
		t.Fatalf("Encrypt webhook secret: %v", err)
	}

	var (
		mu       sync.Mutex
		attempts = map[string]int{}
		lastBody []byte
		lastSig  string
	)
	whSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		evID := r.Header.Get("X-Kspcam-Event-ID")
		mu.Lock()
		attempts[evID]++
		n := attempts[evID]
		lastBody = body
		lastSig = r.Header.Get("X-Kspcam-Signature")
		mu.Unlock()

		switch evID {
		case "ev-retry-ok":
			if n == 1 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			w.WriteHeader(http.StatusOK)
		case "ev-retry-fail":
			w.WriteHeader(http.StatusInternalServerError)
		case "ev-400-noretry":
			w.WriteHeader(http.StatusBadRequest)
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer whSrv.Close()

	bus := New(config.EventsConfig{
		BoxID:             "box-wh",
		WebhookEnabled:    true,
		WebhookURL:        whSrv.URL,
		WebhookSecret:     encSecret,
		WebhookEventTypes: []string{"lpr", "intrusion"},
		WebhookTimeoutSec: 5,
	}, nil)
	bus.mu.Lock()
	bus.webhookRetryDelay = 15 * time.Millisecond
	bus.mu.Unlock()
	defer bus.Close()

	// 1. Filtered event type (motion) -> never delivered.
	bus.Publish(Event{ID: "ev-filtered", DeviceID: "cam-1", Channel: 1, EventType: EventMotion})

	// 2. Retry=1 recovery: 503 on attempt 1, 200 on attempt 2 (also tests legacy alias "license_plate" -> "lpr" filter!).
	bus.Publish(Event{
		ID:          "ev-retry-ok",
		DeviceID:    "cam-lpr",
		Channel:     1,
		EventType:   "license_plate",
		State:       StateStart,
		SnapshotB64: base64.StdEncoding.EncodeToString([]byte("\xff\xd8plate-img")),
	})
	waitUntil(t, 2*time.Second, "webhook retry succeeded", func() bool {
		return bus.Status().WebhookSent == 1
	})

	mu.Lock()
	if attempts["ev-retry-ok"] != 2 {
		t.Fatalf("expected 2 attempts for ev-retry-ok, got %d", attempts["ev-retry-ok"])
	}
	expectedMAC := hmac.New(sha256.New, []byte(plainSecret))
	_, _ = expectedMAC.Write(lastBody)
	wantSig := "sha256=" + hex.EncodeToString(expectedMAC.Sum(nil))
	if lastSig != wantSig {
		t.Fatalf("HMAC signature mismatch: got %q want %q", lastSig, wantSig)
	}
	var decoded Event
	if err := json.Unmarshal(lastBody, &decoded); err != nil {
		t.Fatalf("unmarshal webhook body: %v", err)
	}
	if decoded.SnapshotB64 != "" || !decoded.HasSnapshot || decoded.SnapshotURL != "/api/events/snapshot?id=ev-retry-ok" {
		t.Fatalf("webhook payload should strip SnapshotB64 and keep HasSnapshot/SnapshotURL: %+v", decoded)
	}
	mu.Unlock()

	// 3. Persistent 500 stops after bounded retry=1 (exactly 2 total attempts).
	bus.Publish(Event{ID: "ev-retry-fail", DeviceID: "cam-2", Channel: 1, EventType: EventIntrusion})
	// 4. Permanent 400 does NOT retry (exactly 1 attempt).
	bus.Publish(Event{ID: "ev-400-noretry", DeviceID: "cam-3", Channel: 1, EventType: EventIntrusion})

	waitUntil(t, 2*time.Second, "bounded retry and 400 non-retry finished", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return attempts["ev-retry-fail"] == 2 && attempts["ev-400-noretry"] == 1
	})
	// Ensure no extra retries happen after settling.
	time.Sleep(60 * time.Millisecond)
	mu.Lock()
	if attempts["ev-filtered"] != 0 || attempts["ev-retry-fail"] != 2 || attempts["ev-400-noretry"] != 1 {
		mu.Unlock()
		t.Fatalf("unexpected webhook attempt counts: %+v", attempts)
	}
	mu.Unlock()
}

func TestInternalHooksAsyncPanicSafeAndMaskedSecrets(t *testing.T) {
	bus := New(config.EventsConfig{
		BoxID:            "box-hooks",
		TelegramBotToken: "orig-tg-token",
		WebhookSecret:    "orig-wh-secret",
	}, nil)
	defer bus.Close()

	// Verify "***" sentinel in SetConfig preserves existing secrets.
	cfg := bus.GetConfig()
	cfg.TelegramBotToken = "***"
	cfg.WebhookSecret = "***"
	if err := bus.SetConfig(cfg); err != nil {
		t.Fatalf("SetConfig masked: %v", err)
	}
	gotCfg := bus.GetConfig()
	if gotCfg.TelegramBotToken != "orig-tg-token" || gotCfg.WebhookSecret != "orig-wh-secret" {
		t.Fatalf("masked secrets were overwritten: %+v", gotCfg)
	}

	// Hook 1 panics; Hook 2 must still receive events cleanly!
	bus.AddHook(func(ev Event) {
		panic("simulated redbida hook crash")
	})
	var (
		mu      sync.Mutex
		hookEvs []Event
	)
	bus.AddHook(func(ev Event) {
		mu.Lock()
		hookEvs = append(hookEvs, ev)
		mu.Unlock()
	})

	bus.Publish(Event{ID: "ev-hook-1", DeviceID: "cam-1", Channel: 1, EventType: EventLineCross, State: StateStart})
	bus.Publish(Event{ID: "ev-hook-2", DeviceID: "cam-2", Channel: 1, EventType: EventFace, State: StateStart})

	waitUntil(t, 2*time.Second, "hook 2 received both events", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(hookEvs) == 2
	})
}
