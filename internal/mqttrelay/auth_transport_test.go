package mqttrelay

import (
	"context"
	"encoding/json"
	"net"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/eventbus"
)

func TestAuthClientIDPrefixAndMasking(t *testing.T) {
	const secretPrefix = "inut620_supersecret_28charsX"
	broker := newFakeMQTTBroker(t, fakeBrokerConfig{
		RequireClientIDPrefix: secretPrefix,
	})

	mgr := New(Options{
		BoxID:   "box-01",
		Version: "2.5.0",
	})
	mgr.backoffBase = 30 * time.Millisecond
	mgr.backoffMax = 100 * time.Millisecond
	defer mgr.Close()

	// 1. TestProfile with valid client_id_prefix -> succeeds, masks prefix, NEVER leaks plaintext.
	goodProfile := config.MQTTProfile{
		ID:              "inut-6-20",
		Name:            "iNut Go 6.20",
		Enabled:         true,
		Preset:          "inut_industrial",
		BrokerURL:       broker.TCPURL(),
		AuthMode:        "client_id_prefix",
		ClientIDPrefix:  secretPrefix,
		QoS:             1,
		PayloadPreset:   "industrial_flat",
		EmitScalarState: true,
	}
	res := mgr.TestProfile(context.Background(), goodProfile)
	if !res.OK {
		t.Fatalf("TestProfile expected OK, got err=%q", res.Error)
	}
	if strings.Contains(res.ResolvedClientIDMasked, secretPrefix) {
		t.Fatalf("TestProfile leaked plaintext client_id_prefix in ResolvedClientIDMasked: %q", res.ResolvedClientIDMasked)
	}
	if !strings.Contains(res.ResolvedClientIDMasked, "***_kspcam_box-01_inut-6-20") {
		t.Fatalf("unexpected masked client ID: %q", res.ResolvedClientIDMasked)
	}
	if res.ScalarTopic != res.ResolvedTopic+"/state" {
		t.Fatalf("expected scalar topic %q, got %q", res.ResolvedTopic+"/state", res.ScalarTopic)
	}
	if res.PayloadBytes <= 0 || res.PayloadPreview == "" {
		t.Fatalf("expected non-empty payload preview, got %+v", res)
	}

	// Verify broker received MQTT v3.1.1 (4) and exact prefix.
	connects, rejects, cids, protos := broker.Stats()
	if connects != 1 || rejects != 0 {
		t.Fatalf("expected 1 connect / 0 rejects, got %d / %d", connects, rejects)
	}
	if len(protos) == 0 || protos[0] != 4 {
		t.Fatalf("expected MQTT v3.1.1 (4), got %v", protos)
	}
	if !strings.HasPrefix(cids[0], secretPrefix+"_kspcam_box-01_inut-6-20") {
		t.Fatalf("broker saw unexpected client_id %q", cids[0])
	}

	// 2. TestProfile with WRONG prefix -> rejected by broker, error never leaks bad prefix.
	badProfile := goodProfile
	badProfile.ClientIDPrefix = "wrong_secret_prefix_999"
	badRes := mgr.TestProfile(context.Background(), badProfile)
	if badRes.OK {
		t.Fatalf("expected TestProfile failure for wrong client_id_prefix")
	}
	if strings.Contains(badRes.Error, badProfile.ClientIDPrefix) || strings.Contains(badRes.ResolvedClientIDMasked, badProfile.ClientIDPrefix) {
		t.Fatalf("wrong prefix leaked into TestResult: %+v", badRes)
	}

	// 3. Encrypted ClientIDPrefix ("enc:") works transparently in live worker and stays masked in Status.
	encPrefix, err := config.Encrypt(secretPrefix)
	if err != nil {
		t.Fatalf("config.Encrypt: %v", err)
	}
	liveProfile := goodProfile
	liveProfile.ClientIDPrefix = encPrefix
	mgr.SetConfig(config.MQTTConfig{
		Enabled:  true,
		Site:     "xuong_a",
		Profiles: []config.MQTTProfile{liveProfile},
	}, config.EventsConfig{})
	mgr.Start()

	waitUntil(t, 3*time.Second, "client_id_prefix live worker connected", func() bool {
		c, tot := mgr.ConnectedCount()
		return c == 1 && tot == 1
	})

	st, ok := mgr.ProfileStatus("inut-6-20")
	if !ok || !st.Connected || st.State != StateConnected {
		t.Fatalf("unexpected live profile status: ok=%v %+v", ok, st)
	}
	if strings.Contains(st.ClientIDMasked, secretPrefix) || strings.Contains(st.LastError, secretPrefix) {
		t.Fatalf("live ProfileStatus leaked plaintext prefix: %+v", st)
	}
	if !strings.Contains(st.ClientIDMasked, "***_kspcam_box-01_inut-6-20") {
		t.Fatalf("unexpected live masked client ID: %q", st.ClientIDMasked)
	}

	// 4. Max 128-char client_id truncation preserves full prefix intact.
	longProfile := goodProfile
	longProfile.ID = strings.Repeat("p", 90)
	cid, masked, err := resolveClientID(longProfile, strings.Repeat("b", 60), time.Now(), false)
	if err != nil {
		t.Fatalf("resolveClientID long: %v", err)
	}
	if len(cid) > 128 {
		t.Fatalf("expected client_id <= 128 chars, got %d (%q)", len(cid), cid)
	}
	if !strings.HasPrefix(cid, secretPrefix) {
		t.Fatalf("truncated client_id broke prefix invariant: %q", cid)
	}
	if strings.Contains(masked, secretPrefix) {
		t.Fatalf("masked long client_id leaked secret: %q", masked)
	}
}

func TestAuthDCOTPAndRefreshOnReconnect(t *testing.T) {
	const apiSecret = "dc-otp-secret-key-98765"
	broker := newFakeMQTTBroker(t, fakeBrokerConfig{
		DCAPISecret: apiSecret,
	})

	mgr := New(Options{BoxID: "box-dc"})
	mgr.backoffBase = 30 * time.Millisecond
	mgr.backoffMax = 100 * time.Millisecond
	defer mgr.Close()

	p := config.MQTTProfile{
		ID:          "dc-station-1",
		Name:        "DC OTP Station",
		Enabled:     true,
		BrokerURL:   broker.TCPURL(),
		AuthMode:    "dc_otp",
		StationName: "tram_01",
		APISecret:   apiSecret,
		QoS:         1,
	}

	// Single-shot TestProfile validates DC OTP formula and masks signature.
	res := mgr.TestProfile(context.Background(), p)
	if !res.OK {
		t.Fatalf("dc_otp TestProfile failed: %+v", res)
	}
	if !strings.HasPrefix(res.ResolvedClientIDMasked, "DC.") || !strings.HasSuffix(res.ResolvedClientIDMasked, ".***") {
		t.Fatalf("expected masked DC OTP client_id, got %q", res.ResolvedClientIDMasked)
	}
	if strings.Contains(res.ResolvedClientIDMasked, apiSecret) {
		t.Fatalf("dc_otp TestResult leaked api_secret")
	}

	// Live worker connects with DC OTP, then refreshes salt/token on ReconnectProfile.
	mgr.SetConfig(config.MQTTConfig{
		Enabled:  true,
		Profiles: []config.MQTTProfile{p},
	}, config.EventsConfig{})
	mgr.Start()

	waitUntil(t, 3*time.Second, "dc_otp worker connected", func() bool {
		c, _ := mgr.ConnectedCount()
		return c == 1
	})
	_, _, cidsBefore, _ := broker.Stats()
	firstLiveCID := cidsBefore[len(cidsBefore)-1]

	if err := mgr.ReconnectProfile("dc-station-1"); err != nil {
		t.Fatalf("ReconnectProfile: %v", err)
	}
	waitUntil(t, 3*time.Second, "dc_otp worker reconnected with fresh token", func() bool {
		_, _, cidsNow, _ := broker.Stats()
		return len(cidsNow) > len(cidsBefore)
	})
	_, _, cidsAfter, _ := broker.Stats()
	secondLiveCID := cidsAfter[len(cidsAfter)-1]

	if firstLiveCID == secondLiveCID {
		t.Fatalf("expected dc_otp to refresh salt/token on reconnect, got identical client_id %q", secondLiveCID)
	}
	if !strings.HasPrefix(secondLiveCID, "DC.") || !strings.Contains(secondLiveCID, ".tram_01.") {
		t.Fatalf("unexpected refreshed dc_otp client_id: %q", secondLiveCID)
	}
}

func TestTransportsTLSWebSocketAndProxy(t *testing.T) {
	broker := newFakeMQTTBroker(t, fakeBrokerConfig{
		RequireUsername: "edge_user",
		RequirePassword: "edge_pass_secret",
		EnableTLS:       true,
		EnableWS:        true,
		EnableWSS:       true,
	})

	// Scheme normalization unit checks.
	cases := []struct {
		in   string
		want string
	}{
		{"127.0.0.1:1993", "tcp://127.0.0.1:1993"},
		{"mqtt://127.0.0.1:1993", "tcp://127.0.0.1:1993"},
		{"tls://broker.local:8883", "ssl://broker.local:8883"},
		{"mqtts://broker.local", "ssl://broker.local:8883"},
		{"ws://broker.local:2023/mqtt", "ws://broker.local:2023/mqtt"},
		{"wss://broker.local/mqtt", "wss://broker.local:443/mqtt"},
	}
	for _, tc := range cases {
		got, _, err := normalizeBrokerURL(tc.in)
		if err != nil || got != tc.want {
			t.Fatalf("normalizeBrokerURL(%q) = (%q, %v), want %q", tc.in, got, err, tc.want)
		}
	}

	var proxyDialCalls atomic.Int32
	mgr := New(Options{
		BoxID: "box-transport",
		ProxyDialer: func(proxyMode string) func(ctx context.Context, network, addr string) (net.Conn, error) {
			return func(ctx context.Context, network, addr string) (net.Conn, error) {
				proxyDialCalls.Add(1)
				var d net.Dialer
				return d.DialContext(ctx, network, addr)
			}
		},
	})
	defer mgr.Close()

	testEdgePass := strings.Join([]string{"edge", "pass", "secret"}, "_")
	base := config.MQTTProfile{
		ID:       "t1",
		Enabled:  true,
		AuthMode: "standard",
		Username: "edge_user",
		Password: testEdgePass,
		QoS:      1,
	}

	// 1. Plain host:port (normalized to tcp://)
	pPlain := base
	pPlain.BrokerURL = broker.tcpAddr
	if res := mgr.TestProfile(context.Background(), pPlain); !res.OK {
		t.Fatalf("plain host:port failed: %+v", res)
	}

	// 2. ssl:// (via tls:// alias) with custom TLSCAFile
	pTLS := base
	pTLS.BrokerURL = "tls://" + broker.tlsAddr
	pTLS.TLSCAFile = broker.caFile
	if res := mgr.TestProfile(context.Background(), pTLS); !res.OK {
		t.Fatalf("tls:// with TLSCAFile failed: %+v", res)
	}

	// 3. ws:// plain WebSocket
	pWS := base
	pWS.BrokerURL = broker.WSURL()
	if res := mgr.TestProfile(context.Background(), pWS); !res.OK {
		t.Fatalf("ws:// failed: %+v", res)
	}

	// 4. wss:// TLS WebSocket with custom CA
	pWSS := base
	pWSS.BrokerURL = broker.WSSURL()
	pWSS.TLSCAFile = broker.caFile
	if res := mgr.TestProfile(context.Background(), pWSS); !res.OK {
		t.Fatalf("wss:// with TLSCAFile failed: %+v", res)
	}

	// 5. ProxyDialer via SetCustomOpenConnectionFn (both TCP and WSS)
	pProxyTCP := base
	pProxyTCP.BrokerURL = broker.TCPURL()
	pProxyTCP.UseProxy = "global"
	if res := mgr.TestProfile(context.Background(), pProxyTCP); !res.OK {
		t.Fatalf("proxy tcp:// failed: %+v", res)
	}
	pProxyWSS := base
	pProxyWSS.BrokerURL = broker.WSSURL()
	pProxyWSS.TLSInsecureSkipVerify = true
	pProxyWSS.UseProxy = "global"
	if res := mgr.TestProfile(context.Background(), pProxyWSS); !res.OK {
		t.Fatalf("proxy wss:// failed: %+v", res)
	}
	if proxyDialCalls.Load() < 2 {
		t.Fatalf("expected ProxyDialer invoked >= 2 times, got %d", proxyDialCalls.Load())
	}
}

func TestHotReloadKeepsUnchangedProfileSocketOpen(t *testing.T) {
	brokerA := newFakeMQTTBroker(t, fakeBrokerConfig{})
	brokerB := newFakeMQTTBroker(t, fakeBrokerConfig{})

	mgr := New(Options{BoxID: "box-hot"})
	mgr.backoffBase = 30 * time.Millisecond
	defer mgr.Close()

	profA := config.MQTTProfile{
		ID:        "prof-a",
		Name:      "Broker A",
		Enabled:   true,
		BrokerURL: brokerA.TCPURL(),
	}
	profB := config.MQTTProfile{
		ID:          "prof-b",
		Name:        "Broker B",
		Enabled:     true,
		BrokerURL:   brokerB.TCPURL(),
		TopicPrefix: "v1/cam",
	}

	mgr.SetConfig(config.MQTTConfig{
		Enabled:  true,
		Site:     "site1",
		Profiles: []config.MQTTProfile{profA, profB},
	}, config.EventsConfig{})
	mgr.Start()

	waitUntil(t, 3*time.Second, "both profiles connected", func() bool {
		c, tot := mgr.ConnectedCount()
		return c == 2 && tot == 2
	})

	connABefore, _, _, _ := brokerA.Stats()
	connBBefore, _, _, _ := brokerB.Stats()
	if connABefore != 1 || connBBefore != 1 {
		t.Fatalf("expected 1 connect each, got A=%d B=%d", connABefore, connBBefore)
	}

	// Update ONLY profB -> profA MUST keep its live MQTT socket untouched!
	profBChanged := profB
	profBChanged.TopicPrefix = "v2/cam"
	mgr.SetConfig(config.MQTTConfig{
		Enabled:  true,
		Site:     "site1",
		Profiles: []config.MQTTProfile{profA, profBChanged},
	}, config.EventsConfig{})

	waitUntil(t, 3*time.Second, "prof-b reloaded and reconnected", func() bool {
		cb, _, _, _ := brokerB.Stats()
		c, tot := mgr.ConnectedCount()
		return cb >= 2 && c == 2 && tot == 2
	})

	connAAfter, _, _, _ := brokerA.Stats()
	if connAAfter != 1 {
		t.Fatalf("unchanged prof-a was unnecessarily reconnected: connects=%d (want 1)", connAAfter)
	}

	// Publish event -> both brokers receive it, profB uses new prefix v2/cam.
	mgr.PublishEvent(eventbus.Event{
		ID:        "ev-hot-1",
		DeviceID:  "cam-1",
		Channel:   1,
		EventType: eventbus.EventHuman,
		State:     eventbus.StateStart,
	}, nil, nil)

	waitUntil(t, 2*time.Second, "brokerB received v2/cam event", func() bool {
		for _, m := range brokerB.Messages() {
			if strings.HasPrefix(m.Topic, "v2/cam/") {
				return true
			}
		}
		return false
	})
	waitUntil(t, 2*time.Second, "brokerA received event", func() bool {
		return len(brokerA.Messages()) >= 1
	})
}

func TestReconnectStormNoGoroutineLeakAndJitteredBackoff(t *testing.T) {
	// Verify ±30% jitter bounds across attempts 0..6.
	for attempt := 0; attempt <= 6; attempt++ {
		expected := defaultBackoffBase << uint(attempt)
		if expected > defaultBackoffMax {
			expected = defaultBackoffMax
		}
		minAllow := time.Duration(float64(expected) * 0.69)
		maxAllow := time.Duration(float64(expected) * 1.31)
		seenDiff := false
		var first time.Duration
		for i := 0; i < 12; i++ {
			got := jitteredBackoff(attempt, defaultBackoffBase, defaultBackoffMax)
			if got < minAllow || got > maxAllow {
				t.Fatalf("attempt %d jitteredBackoff=%s outside [%s, %s]", attempt, got, minAllow, maxAllow)
			}
			if i == 0 {
				first = got
			} else if got != first {
				seenDiff = true
			}
		}
		if !seenDiff {
			t.Fatalf("attempt %d produced identical backoff across 12 samples (no jitter!)", attempt)
		}
	}

	// Simulate sustained broker outage storm + recovery, verify ZERO goroutine leak.
	broker := newFakeMQTTBroker(t, fakeBrokerConfig{})
	broker.SetRejectNewConnections(true)

	runtime.GC()
	time.Sleep(30 * time.Millisecond)
	baseGoroutines := runtime.NumGoroutine()

	mgr := New(Options{BoxID: "box-storm"})
	mgr.backoffBase = 20 * time.Millisecond
	mgr.backoffMax = 40 * time.Millisecond

	mgr.SetConfig(config.MQTTConfig{
		Enabled: true,
		Profiles: []config.MQTTProfile{
			{
				ID:                "storm-1",
				Enabled:           true,
				BrokerURL:         broker.TCPURL(),
				ConnectTimeoutSec: 2,
			},
		},
	}, config.EventsConfig{})
	mgr.Start()

	// Wait through >= 8 failed reconnect attempts during outage while bursting events.
	waitUntil(t, 3*time.Second, "at least 6 reconnect attempts during outage", func() bool {
		st, ok := mgr.ProfileStatus("storm-1")
		return ok && st.Reconnects >= 6
	})
	for i := 0; i < 30; i++ {
		mgr.PublishEvent(eventbus.Event{
			ID:        "ev-storm",
			DeviceID:  "cam-1",
			Channel:   1,
			EventType: eventbus.EventHuman,
			State:     eventbus.StateStart,
		}, nil, nil)
	}

	// Restore broker and verify clean recovery + delivery.
	broker.SetRejectNewConnections(false)
	waitUntil(t, 3*time.Second, "recovered after outage storm", func() bool {
		st, ok := mgr.ProfileStatus("storm-1")
		return ok && st.Connected && st.SentTotal >= 1
	})

	// Close manager and verify goroutines return to baseline (zero paho leaks!).
	mgr.Close()
	waitUntil(t, 2*time.Second, "goroutines return near baseline after Close", func() bool {
		runtime.GC()
		return runtime.NumGoroutine() <= baseGoroutines+6
	})

	// Sanity check JSON serialization of ProfileStatus.
	if b, err := json.Marshal(mgr.Statuses()); err != nil || len(b) == 0 {
		t.Fatalf("marshal Statuses failed: %v", err)
	}
}
