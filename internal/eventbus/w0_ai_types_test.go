package eventbus

import (
	"sync"
	"testing"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
)

func TestW0CanonicalAIEventTypes(t *testing.T) {
	newTypes := []string{
		EventFire,
		EventSmoke,
		EventFall,
		EventTripwireCount,
		EventLPRBarrier,
		EventHeatmapSnapshot,
	}
	for _, et := range newTypes {
		if !IsCanonicalEventType(et) {
			t.Fatalf("expected %q to be canonical", et)
		}
		if got := NormalizeEventType(et); got != et {
			t.Fatalf("NormalizeEventType(%q) = %q, want %q", et, got, et)
		}
	}

	aliases := []struct {
		raw  string
		want string
	}{
		{"FireDetection", EventFire},
		{"fire_alarm", EventFire},
		{"FlameDetection", EventFire},
		{"SmokeDetection", EventSmoke},
		{"smoke_alarm", EventSmoke},
		{"FallDown", EventFall},
		{"person_fall", EventFall},
		{"HumanFallDetection", EventFall},
		{"TripwireCount", EventTripwireCount},
		{"inout_count", EventTripwireCount},
		{"LPRBarrier", EventLPRBarrier},
		{"plate_barrier", EventLPRBarrier},
		{"BarrierTrigger", EventLPRBarrier},
		{"HeatmapSnapshot", EventHeatmapSnapshot},
		{"heatmap_16x9", EventHeatmapSnapshot},
		// Must not misclassify unrelated strings containing "fall".
		{"fallback_custom", "fallback_custom"},
	}
	for _, tc := range aliases {
		if got := NormalizeEventType(tc.raw); got != tc.want {
			t.Errorf("NormalizeEventType(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestW0ZeroCooldownAndStoreHook(t *testing.T) {
	bus := New(config.EventsConfig{
		BoxID:           "box-w0",
		CooldownSeconds: 10,
	}, nil)
	defer bus.Close()

	fixed := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	bus.nowFn = func() time.Time { return fixed }

	var (
		mu       sync.Mutex
		persisted []Event
	)
	bus.SetStoreHook(func(ev Event) {
		mu.Lock()
		persisted = append(persisted, ev)
		mu.Unlock()
	})

	// Rapid tripwire_count / lpr_barrier / heatmap_snapshot at the exact same timestamp must NOT be throttled.
	for _, et := range []string{EventTripwireCount, EventLPRBarrier, EventHeatmapSnapshot} {
		for i := 0; i < 3; i++ {
			ok := bus.Publish(Event{
				DeviceID:  "cam-gate-1",
				Channel:   1,
				EventType: et,
				State:     StatePulse,
				Summary:   "rapid burst",
			})
			if !ok {
				t.Fatalf("expected rapid %s event #%d to bypass cooldown", et, i)
			}
		}
	}

	// Explicit duplicate ID on zero-cooldown event IS still deduplicated.
	if !bus.Publish(Event{ID: "dup-barrier-1", DeviceID: "cam-gate-1", Channel: 1, EventType: EventLPRBarrier, State: StatePulse}) {
		t.Fatal("first explicit-ID lpr_barrier should pass")
	}
	if bus.Publish(Event{ID: "dup-barrier-1", DeviceID: "cam-gate-1", Channel: 1, EventType: EventLPRBarrier, State: StatePulse}) {
		t.Fatal("duplicate explicit-ID lpr_barrier should be deduped")
	}

	// Non-zero-cooldown AI types (fire, smoke, fall) still respect normal 2s AI cooldown.
	if !bus.Publish(Event{DeviceID: "cam-fire-1", Channel: 1, EventType: EventFire, State: StateStart, Timestamp: "2026-12-17T10:00:00Z"}) {
		t.Fatal("first fire event should pass")
	}
	if bus.Publish(Event{DeviceID: "cam-fire-1", Channel: 1, EventType: EventFire, State: StateStart, Timestamp: "2026-12-17T10:00:01Z"}) {
		t.Fatal("second fire event within cooldown should be suppressed")
	}

	mu.Lock()
	gotCount := len(persisted)
	mu.Unlock()
	// 3*3 rapid + 1 dup-barrier-1 + 1 fire = 11 events persisted synchronously before Publish returned.
	if gotCount != 11 {
		t.Fatalf("expected 11 events persisted via SetStoreHook, got %d", gotCount)
	}

	// Panic inside storeHook must be recovered and must not break Publish.
	bus.SetStoreHook(func(ev Event) {
		panic("simulated sqlite panic")
	})
	if !bus.Publish(Event{DeviceID: "cam-gate-1", Channel: 1, EventType: EventTripwireCount, State: StatePulse}) {
		t.Fatal("Publish should succeed even if storeHook panics")
	}
}
