package eventbus

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
)

func TestIsAuthErrorAcrossAllVendors(t *testing.T) {
	mustMatch := []struct {
		name string
		err  error
	}{
		{"sentinel", ErrAuthFailed},
		{"wrapped sentinel", fmt.Errorf("dahua dial: %w", ErrAuthFailed)},
		{"dahua lockout", errors.New("dahua: account locked (LockLeftTime: 1800s)")},
		{"dahua code 268632079", errors.New("dahua login error 268632079")},
		{"dahua code 268632081", errors.New("dahua login error 268632081")},
		{"hikvision 401", errors.New("isapi GET /ISAPI/Event: HTTP 401 Unauthorized")},
		{"hikvision bare 401", errors.New("401")},
		{"hikvision notAuthorized", errors.New("<subStatusCode>notAuthorized</subStatusCode>")},
		{"hikvision user locked", errors.New("hik8000: user has been locked for 30 min")},
		{"tiandy login fail", errors.New("tiandy: Login Failed on port 3001")},
		{"raysharp invalid password", errors.New("raysharp: Invalid Password")},
		{"xiongmai ret=203", errors.New("xiongmai sofia login failed (Ret=203)")},
		{"xiongmai ret=205", errors.New("xiongmai sofia login failed ret=205")},
		{"xiongmai ret=207", errors.New("xiongmai sofia login failed ret=207, locked")},
		{"seetong auth fail", errors.New("seetong: authentication failed")},
		{"tvt temp locked", errors.New("tvt: user account temporarily locked")},
		{"uniview auth fail", errors.New("uniview: auth failed")},
		{"tplink -40404", errors.New("tplink stok error_code=-40404")},
		{"tplink -40407", errors.New("tplink stok error_code=-40407")},
		{"onvif user locked", errors.New("onvif: user locked")},
		{"wrong password", errors.New("camera rejected: wrong password")},
		{"password error", errors.New("login reply: Password Error")},
		{"ErrAuthorityDenied", errors.New("ErrAuthorityDenied")},
		{"authority denied", errors.New("onvif: authority denied")},
	}

	for _, tc := range mustMatch {
		t.Run("match/"+tc.name, func(t *testing.T) {
			if !IsAuthError(tc.err) {
				t.Fatalf("IsAuthError(%v) = false, want true", tc.err)
			}
		})
	}

	mustNotMatch := []struct {
		name string
		err  error
	}{
		{"nil", nil},
		{"ErrFallbackToONVIF", ErrFallbackToONVIF},
		{"TVT ErrAuthorityDenied wrapped with ErrFallbackToONVIF", fmt.Errorf("tvt native alarm (ErrAuthorityDenied): %w", ErrFallbackToONVIF)},
		{"ephemeral port containing 401", errors.New("dial tcp 127.0.0.1:40123: connect: connection refused")},
		{"port 5401 containing 401", errors.New("dial tcp 127.0.0.1:5401: i/o timeout")},
		{"literal port 401 dial error", errors.New("dial tcp 10.0.0.1:401: connect: connection refused")},
		{"ret=2050 non-auth", errors.New("vendor rpc ret=2050 busy")},
		{"connection refused", errors.New("dial tcp 192.168.1.50:37777: connect: connection refused")},
		{"eof", errors.New("unexpected EOF")},
		{"timeout", context.DeadlineExceeded},
	}

	for _, tc := range mustNotMatch {
		t.Run("no-match/"+tc.name, func(t *testing.T) {
			if IsAuthError(tc.err) {
				t.Fatalf("IsAuthError(%v) = true, want false", tc.err)
			}
		})
	}
}

func TestSupervisorParksImmediatelyOnAuthErrorAndResumesOnCredChange(t *testing.T) {
	stalePass := strings.Join([]string{"stale", "old", "cred"}, "-")
	badPass := strings.Join([]string{"bad", "cred"}, "-")
	freshPass := strings.Join([]string{"fresh", "good", "cred"}, "-")

	inv := newTestInventory(t)
	_ = inv.Upsert(config.Device{
		ID:       "dahua-xvr-8227",
		Name:     "XVR 8.227",
		Host:     "192.168.8.227",
		Port:     37777,
		Vendor:   config.VendorDahua,
		Username: "admin",
		Password: stalePass,
	})
	_ = inv.Upsert(config.Device{
		ID:       "hik-bad-sentinel",
		Name:     "Hik Sentinel",
		Host:     "192.168.8.228",
		Port:     80,
		Vendor:   config.VendorHikvision,
		Username: "admin",
		Password: badPass,
	})

	bus := New(config.EventsConfig{
		Enabled: true,
		BoxID:   "box-auth-guard",
	}, inv)
	defer bus.Close()

	// Aggressive 10ms backoff so any unintended retry loop would fire many times
	// within the 120ms observation window.
	bus.supervisor.mu.Lock()
	bus.supervisor.backoffSchedule = []time.Duration{
		10 * time.Millisecond,
		10 * time.Millisecond,
		10 * time.Millisecond,
	}
	bus.supervisor.offlineThreshold = 1
	bus.supervisor.offlineDebounce = 0
	bus.supervisor.mu.Unlock()

	var (
		dahuaAttempts atomic.Int32
		hikAttempts   atomic.Int32
		fallbackCalls atomic.Int32
	)
	bus.RegisterCollector("dahua", func(ctx context.Context, dev config.Device, emit func(Event), onStatus func(string, bool, error)) error {
		dahuaAttempts.Add(1)
		if dev.Password != freshPass {
			return errors.New("dahua: account locked (LockLeftTime: 1800s)")
		}
		onStatus("native_stream", true, nil)
		<-ctx.Done()
		return ctx.Err()
	})
	bus.RegisterCollector("hikvision", func(ctx context.Context, dev config.Device, emit func(Event), onStatus func(string, bool, error)) error {
		hikAttempts.Add(1)
		return fmt.Errorf("hikvision isapi: %w", ErrAuthFailed)
	})
	bus.RegisterFallbackCollector(func(ctx context.Context, dev config.Device, emit func(Event), onStatus func(string, bool, error)) error {
		fallbackCalls.Add(1)
		<-ctx.Done()
		return ctx.Err()
	})

	bus.Start(context.Background())

	waitUntil(t, 2*time.Second, "both auth-failing collectors parked in auth_error", func() bool {
		cols := bus.CollectorStatuses()
		if len(cols) != 2 {
			return false
		}
		for _, c := range cols {
			if c.Mode != "auth_error" || c.Connected {
				return false
			}
		}
		return true
	})

	// Wait > 10x backoff interval: MUST make ZERO further retries and ZERO ONVIF fallbacks!
	time.Sleep(120 * time.Millisecond)
	if got := dahuaAttempts.Load(); got != 1 {
		t.Fatalf("dahua collector retried after auth error: attempts=%d, want 1", got)
	}
	if got := hikAttempts.Load(); got != 1 {
		t.Fatalf("hikvision collector retried after ErrAuthFailed: attempts=%d, want 1", got)
	}
	if got := fallbackCalls.Load(); got != 0 {
		t.Fatalf("supervisor invoked ONVIF fallback on auth error: fallbackCalls=%d, want 0", got)
	}
	for _, c := range bus.CollectorStatuses() {
		if c.Reconnects != 0 {
			t.Fatalf("expected 0 reconnects while parked in auth_error for %s, got %d", c.DeviceID, c.Reconnects)
		}
	}

	// Cosmetic update (rename + add Tags) via SyncInventory must NOT wake up or
	// retry stale credentials against a parked auth_error camera!
	_ = inv.Upsert(config.Device{
		ID:       "dahua-xvr-8227",
		Name:     "XVR 8.227 Renamed",
		Host:     "192.168.8.227",
		Port:     37777,
		Vendor:   config.VendorDahua,
		Username: "admin",
		Password: stalePass,
		Tags:     []string{"cong_chinh"},
	})
	bus.SyncInventory()
	time.Sleep(80 * time.Millisecond)
	if got := dahuaAttempts.Load(); got != 1 {
		t.Fatalf("cosmetic name/tags edit woke parked auth_error collector: attempts=%d, want 1", got)
	}
	for _, c := range bus.CollectorStatuses() {
		if c.DeviceID == "dahua-xvr-8227" && c.DeviceName != "XVR 8.227 Renamed" {
			t.Fatalf("expected parked worker DeviceName updated to %q, got %q", "XVR 8.227 Renamed", c.DeviceName)
		}
	}

	// Admin fixes the password -> SyncInventory detects credSig change and
	// AUTOMATICALLY wakes up and reconnects the parked collector!
	_ = inv.Upsert(config.Device{
		ID:       "dahua-xvr-8227",
		Name:     "XVR 8.227 Renamed",
		Host:     "192.168.8.227",
		Port:     37777,
		Vendor:   config.VendorDahua,
		Username: "admin",
		Password: freshPass,
		Tags:     []string{"cong_chinh"},
	})
	bus.SyncInventory()

	waitUntil(t, 2*time.Second, "dahua collector resumed and connected after password fix", func() bool {
		for _, c := range bus.CollectorStatuses() {
			if c.DeviceID == "dahua-xvr-8227" {
				return c.Mode == "native_stream" && c.Connected && c.LastError == ""
			}
		}
		return false
	})
	if got := dahuaAttempts.Load(); got != 2 {
		t.Fatalf("expected exactly 2 total dahua attempts (1 failed + 1 resumed), got %d", got)
	}
	if got := hikAttempts.Load(); got != 1 {
		t.Fatalf("unchanged hikvision collector should stay parked with 1 attempt, got %d", got)
	}
}

type mockMQTTRelay struct {
	mu        sync.Mutex
	active    bool
	connected int
	total     int
	closed    atomic.Int32
	events    []Event
	snaps     map[string][]byte
}

func (m *mockMQTTRelay) PublishEvent(ev Event, snapReady <-chan struct{}, getSnap func(string) ([]byte, bool)) {
	var snap []byte
	if snapReady != nil {
		select {
		case <-snapReady:
		case <-time.After(2 * time.Second):
		}
	}
	if getSnap != nil {
		if b, ok := getSnap(ev.ID); ok {
			snap = b
		}
	}
	m.mu.Lock()
	m.events = append(m.events, ev)
	if m.snaps == nil {
		m.snaps = make(map[string][]byte)
	}
	if len(snap) > 0 {
		m.snaps[ev.ID] = snap
	}
	m.mu.Unlock()
}

func (m *mockMQTTRelay) HasActiveProfiles() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.active
}

func (m *mockMQTTRelay) ConnectedCount() (int, int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.connected, m.total
}

func (m *mockMQTTRelay) Close() {
	m.closed.Add(1)
}

func TestBusForwardsToMQTTRelayAndStatusCounts(t *testing.T) {
	bus := New(config.EventsConfig{
		Enabled:          true,
		BoxID:            "box-relay-test",
		CaptureSnapshots: true,
		MQTTEnabled:      true,
		MQTTTopicPrefix:  "kspcam/events",
	}, nil)

	var legacyPubCount atomic.Int32
	bus.mu.Lock()
	bus.mqttPubFn = func(topic string, payload []byte) error {
		legacyPubCount.Add(1)
		return nil
	}
	bus.mu.Unlock()

	wantJPG := []byte("\xff\xd8\xff\xe0relay-snapshot-bytes\xff\xd9")
	bus.SetSnapshotFetcher(func(ctx context.Context, deviceID string, channel int) ([]byte, error) {
		time.Sleep(20 * time.Millisecond)
		return wantJPG, nil
	})

	relay := &mockMQTTRelay{
		active:    true,
		connected: 1,
		total:     2,
	}
	bus.SetMQTTRelay(relay)

	st := bus.Status()
	if !st.MQTTEnabled || !st.MQTTConnected || st.MQTTProfilesConnected != 1 || st.MQTTProfilesTotal != 2 {
		t.Fatalf("unexpected status with 1/2 connected relay: %+v", st)
	}

	// Verify 0/2 connected sets MQTTConnected=false while preserving total count.
	relay.mu.Lock()
	relay.connected = 0
	relay.mu.Unlock()
	st0 := bus.Status()
	if st0.MQTTConnected || st0.MQTTProfilesConnected != 0 || st0.MQTTProfilesTotal != 2 {
		t.Fatalf("unexpected status with 0/2 connected relay: %+v", st0)
	}

	// Publish while relay is active -> MUST forward to relay and SKIP legacy queue!
	if !bus.Publish(Event{
		ID:        "ev-relay-1",
		DeviceID:  "cam-1",
		Channel:   1,
		EventType: EventHuman,
		State:     StateStart,
	}) {
		t.Fatal("Publish ev-relay-1 returned false")
	}

	relay.mu.Lock()
	gotEvents := len(relay.events)
	gotSnap := append([]byte(nil), relay.snaps["ev-relay-1"]...)
	relay.mu.Unlock()
	if gotEvents != 1 {
		t.Fatalf("expected relay to receive 1 event, got %d", gotEvents)
	}
	if !bytes.Equal(gotSnap, wantJPG) {
		t.Fatalf("expected relay getSnap after snapReady to return fetched JPEG (%d bytes), got %d bytes", len(wantJPG), len(gotSnap))
	}
	time.Sleep(60 * time.Millisecond)
	if got := legacyPubCount.Load(); got != 0 {
		t.Fatalf("expected 0 legacy MQTT deliveries while relay has active profiles, got %d", got)
	}

	// When relay reports HasActiveProfiles() == false, Bus falls back to legacy queue.
	relay.mu.Lock()
	relay.active = false
	relay.mu.Unlock()
	if !bus.Publish(Event{
		ID:        "ev-legacy-fallback",
		DeviceID:  "cam-2",
		Channel:   1,
		EventType: EventIntrusion,
		State:     StateStart,
	}) {
		t.Fatal("Publish ev-legacy-fallback returned false")
	}
	waitUntil(t, 2*time.Second, "legacy MQTT fallback delivery", func() bool {
		return legacyPubCount.Load() == 1
	})

	// Bus.Stop() (and subsequent Bus.Close()) must cleanly close relay once.
	bus.Stop()
	bus.Close()
	if got := relay.closed.Load(); got != 1 {
		t.Fatalf("expected relay.Close() called exactly once, got %d", got)
	}
}

type fakeMQTTToken struct {
	err error
}

func (f *fakeMQTTToken) Wait() bool                     { return true }
func (f *fakeMQTTToken) WaitTimeout(time.Duration) bool { return true }
func (f *fakeMQTTToken) Done() <-chan struct{} {
	ch := make(chan struct{})
	close(ch)
	return ch
}
func (f *fakeMQTTToken) Error() error { return f.err }

type fakeMQTTClient struct {
	mqtt.Client
	connected   atomic.Bool
	connectErr  error
	disconnects atomic.Int32
	publishes   atomic.Int32
}

func (c *fakeMQTTClient) IsConnected() bool      { return c.connected.Load() }
func (c *fakeMQTTClient) IsConnectionOpen() bool { return c.connected.Load() }
func (c *fakeMQTTClient) Connect() mqtt.Token {
	if c.connectErr != nil {
		return &fakeMQTTToken{err: c.connectErr}
	}
	c.connected.Store(true)
	return &fakeMQTTToken{}
}
func (c *fakeMQTTClient) Disconnect(uint) {
	c.connected.Store(false)
	c.disconnects.Add(1)
}
func (c *fakeMQTTClient) Publish(topic string, qos byte, retained bool, payload interface{}) mqtt.Token {
	c.publishes.Add(1)
	return &fakeMQTTToken{}
}

func TestLegacyMQTTReconnectNoGoroutineLeak(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC))

	var (
		mu             sync.Mutex
		createdClients []*fakeMQTTClient
		nextConnectErr = errors.New("simulated WAN/FRPC outage")
	)

	bus := New(config.EventsConfig{
		Enabled:        true,
		BoxID:          "box-noleak",
		MQTTEnabled:    true,
		MQTTBrokerHost: "127.0.0.1",
		MQTTBrokerPort: 1993,
	}, nil)
	bus.mu.Lock()
	bus.nowFn = clk.Now
	bus.mqttReconnectCooldown = 5 * time.Second
	bus.mqttClientFactory = func(opts *mqtt.ClientOptions) mqtt.Client {
		if opts.AutoReconnect {
			t.Errorf("legacy MQTT client must disable hidden paho AutoReconnect to prevent goroutine leaks")
		}
		if opts.WriteTimeout <= 0 {
			t.Errorf("legacy MQTT client must set WriteTimeout to avoid half-open socket hangs")
		}
		mu.Lock()
		err := nextConnectErr
		cl := &fakeMQTTClient{connectErr: err}
		createdClients = append(createdClients, cl)
		mu.Unlock()
		return cl
	}
	bus.mu.Unlock()

	// 1. Burst 10 events during an outage within the 5s cooldown -> must dial
	//    AT MOST ONCE and immediately Disconnect() the failed client!
	cfg := bus.GetConfig()
	for i := 0; i < 10; i++ {
		if cl := bus.connectMQTTAsync(cfg); cl != nil {
			t.Fatalf("expected nil client during outage, got %v", cl)
		}
	}

	mu.Lock()
	if len(createdClients) != 1 {
		mu.Unlock()
		t.Fatalf("expected 1 dial attempt during cooldown burst, got %d", len(createdClients))
	}
	if createdClients[0].disconnects.Load() != 1 {
		mu.Unlock()
		t.Fatalf("failed client must be disconnected immediately, disconnects=%d", createdClients[0].disconnects.Load())
	}
	mu.Unlock()

	// 2. Advance past cooldown and restore broker -> connects cleanly (client #2).
	clk.Advance(6 * time.Second)
	mu.Lock()
	nextConnectErr = nil
	mu.Unlock()

	cl2 := bus.connectMQTTAsync(cfg)
	if cl2 == nil || !cl2.IsConnected() {
		t.Fatalf("expected reconnect success after cooldown")
	}

	// 3. Simulate mid-session WAN drop (IsConnected becomes false) and reconnect
	//    after cooldown -> old disconnected client #2 MUST still have Disconnect()
	//    called unconditionally before client #3 is created!
	mu.Lock()
	c2 := createdClients[1]
	mu.Unlock()
	c2.connected.Store(false)

	clk.Advance(6 * time.Second)
	cl3 := bus.connectMQTTAsync(cfg)
	if cl3 == nil || !cl3.IsConnected() {
		t.Fatalf("expected client #3 to connect cleanly")
	}
	if c2.disconnects.Load() != 1 {
		t.Fatalf("old disconnected client #2 was NOT cleanly disconnected (leak!): disconnects=%d", c2.disconnects.Load())
	}

	// 4. Closing bus disconnects active client #3 cleanly.
	bus.Close()
	mu.Lock()
	c3 := createdClients[2]
	mu.Unlock()
	if c3.disconnects.Load() != 1 {
		t.Fatalf("active client #3 not disconnected on Bus.Close(): disconnects=%d", c3.disconnects.Load())
	}
}
