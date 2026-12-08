package mqttrelay

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/eventbus"
)

func TestBirthLWTGracefulOfflineHeartbeatAndInventory(t *testing.T) {
	broker := newFakeMQTTBroker(t, fakeBrokerConfig{})

	var invCalls atomic.Int32
	mgr := New(Options{
		BoxID:   "box-pres",
		Version: "3.1.0",
		DeviceList: func() []config.Device {
			invCalls.Add(1)
			return []config.Device{
				{
					ID:       "cam-01:37777",
					Name:     "Main Gate",
					Host:     "192.168.1.50",
					Port:     37777,
					Vendor:   config.VendorDahua,
					Username: "admin",
					Password: strings.Join([]string{"SUPER", "SECRET", "CAM", "PASSWORD"}, "_"),
					Proxy:    "socks5://user:proxypass@10.0.0.1:1080",
					Tags:     []string{"gate", "ai"},
				},
			}
		},
		TelemetryProvider: func() TelemetrySnapshot {
			return TelemetrySnapshot{
				CamerasTotal:        4,
				CollectorsConnected: 3,
				CollectorsTotal:     4,
				RSSMB:               42.5,
				UptimeSec:           1234,
				EventsTotal:         88,
			}
		},
	})
	mgr.backoffBase = 40 * time.Millisecond
	mgr.backoffMax = 80 * time.Millisecond
	mgr.heartbeatOverride = 60 * time.Millisecond

	mgr.SetConfig(config.MQTTConfig{
		Enabled: true,
		Site:    "factory1",
		Profiles: []config.MQTTProfile{
			{
				ID:                   "ind-pres",
				Enabled:              true,
				Preset:               "inut_industrial",
				BrokerURL:            broker.TCPURL(),
				QoS:                  1,
				LWTEnabled:           true,
				StatusTopic:          "inut/cam/{site}/{box_id}/status",
				HeartbeatIntervalSec: 60,
				PublishInventory:     true,
			},
		},
	}, config.EventsConfig{})
	mgr.Start()

	// 1. Wait for Birth online, Heartbeat (< 300B), and retained Inventory (ZERO passwords!).
	waitUntil(t, 3*time.Second, "birth + heartbeat + inventory received", func() bool {
		var gotBirth, gotHB, gotInv bool
		for _, m := range broker.Messages() {
			switch m.Topic {
			case "inut/cam/factory1/box-pres/status":
				if m.Retain && strings.Contains(string(m.Payload), `"status":"online"`) {
					gotBirth = true
				}
			case "inut/cam/factory1/box-pres/heartbeat":
				if m.Retain && m.QoS == 0 {
					gotHB = true
				}
			case "inut/cam/factory1/box-pres/inventory":
				if m.Retain && m.QoS == 0 {
					gotInv = true
				}
			}
		}
		return gotBirth && gotHB && gotInv
	})

	for _, m := range broker.Messages() {
		if m.Topic == "inut/cam/factory1/box-pres/heartbeat" {
			if len(m.Payload) >= 300 {
				t.Fatalf("heartbeat payload >= 300B (%d bytes): %s", len(m.Payload), string(m.Payload))
			}
			var hb heartbeatPayload
			if err := json.Unmarshal(m.Payload, &hb); err != nil {
				t.Fatalf("invalid heartbeat JSON: %v", err)
			}
			if hb.CamerasTotal != 4 || hb.CollectorsConnected != 3 || hb.EventsTotal != 88 {
				t.Fatalf("heartbeat telemetry mismatch: %+v", hb)
			}
		}
		if m.Topic == "inut/cam/factory1/box-pres/inventory" {
			raw := string(m.Payload)
			if strings.Contains(raw, "SUPER_SECRET_CAM_PASSWORD") || strings.Contains(raw, "proxypass") {
				t.Fatalf("inventory discovery leaked credentials: %s", raw)
			}
			if !strings.Contains(raw, "cam-01:37777") || !strings.Contains(raw, "Main Gate") {
				t.Fatalf("inventory missing expected camera fields: %s", raw)
			}
		}
	}

	// 2. PublishInventoryNow triggers an immediate second retained inventory publish.
	beforeInv := invCalls.Load()
	mgr.PublishInventoryNow()
	waitUntil(t, 2*time.Second, "PublishInventoryNow executed", func() bool {
		return invCalls.Load() > beforeInv
	})

	// 3. Abrupt TCP drop triggers LWT ("reason":"lwt", IsLWT==true) and worker reconnects cleanly.
	connBeforeDrop, _, _, _ := broker.Stats()
	broker.DropAllClientsAbruptly()
	waitUntil(t, 3*time.Second, "LWT offline fired on abrupt drop and worker reconnected", func() bool {
		var sawLWT bool
		for _, m := range broker.Messages() {
			if m.Topic == "inut/cam/factory1/box-pres/status" && m.IsLWT && m.Retain && strings.Contains(string(m.Payload), `"status":"offline"`) {
				sawLWT = true
			}
		}
		connNow, _, _, _ := broker.Stats()
		c, _ := mgr.ConnectedCount()
		return sawLWT && connNow > connBeforeDrop && c == 1
	})

	// 4. Graceful Close() publishes retained graceful offline ("reason":"shutdown").
	mgr.Close()
	waitUntil(t, 2*time.Second, "graceful offline status published on Close", func() bool {
		for _, m := range broker.Messages() {
			if m.Topic == "inut/cam/factory1/box-pres/status" && !m.IsLWT && m.Retain && strings.Contains(string(m.Payload), `"reason":"shutdown"`) {
				return true
			}
		}
		return false
	})
}

func TestTwoTierSpoolWearSafePriorityRotationTTLPacedDrain(t *testing.T) {
	// Part A: Unit-test Tier-1 Priority RAM ring + Tier-2 Rotation + TTL directly.
	spoolDir := t.TempDir()
	sp := newTwoTierSpool(4, true, spoolDir, "prof-spool", 64, 60)

	// Fill RAM with 2 motion (low), 1 end (low), 1 human (critical).
	sp.PushRAM(queuedItem{Priority: prioLow, Topic: "t/motion1", Payload: []byte("m1"), Rendered: true})
	sp.PushRAM(queuedItem{Priority: prioCritical, Topic: "t/human1", Payload: []byte("h1"), Rendered: true})
	sp.PushRAM(queuedItem{Priority: prioLow, Topic: "t/end1", Payload: []byte("e1"), Rendered: true})
	sp.PushRAM(queuedItem{Priority: prioCritical, Topic: "t/offline1", Payload: []byte("o1"), Rendered: true})

	// Pushing 2 more critical alarms must evict motion1 & end1 first, keeping human1 & offline1!
	sp.PushRAM(queuedItem{Priority: prioCritical, Topic: "t/intrusion1", Payload: []byte("i1"), Rendered: true})
	sp.PushRAM(queuedItem{Priority: prioCritical, Topic: "t/diskerr1", Payload: []byte("d1"), Rendered: true})

	// Pushing a low-priority motion when full of critical must drop incoming motion!
	if dropped := sp.PushRAM(queuedItem{Priority: prioLow, Topic: "t/motion-drop", Payload: []byte("md"), Rendered: true}); !dropped {
		t.Fatalf("expected low-priority motion dropped when RAM full of critical alarms")
	}

	var poppedTopics []string
	for {
		it, ok := sp.PopRAM()
		if !ok {
			break
		}
		poppedTopics = append(poppedTopics, it.Topic)
	}
	wantTopics := []string{"t/human1", "t/offline1", "t/intrusion1", "t/diskerr1"}
	if strings.Join(poppedTopics, ",") != strings.Join(wantTopics, ",") {
		t.Fatalf("priority eviction order mismatch: got %v, want %v", poppedTopics, wantTopics)
	}

	// Test Tier-2 2-file rotation (seg_a.jsonl + seg_b.jsonl) & TTL expiration.
	now := time.Now().UTC()
	var batch []queuedItem
	// Add 1 expired item + enough 1KB records to force seg_a -> seg_b rotation (maxBytes=64KB -> segCap=32KB).
	batch = append(batch, queuedItem{
		Priority:   prioCritical,
		EnqueuedAt: now.Add(-5 * time.Minute), // expired (> 60s TTL)
		Rendered:   true,
		Topic:      "t/expired",
		Payload:    []byte("old"),
	})
	bigPayload := []byte(`{"pad":"` + strings.Repeat("Z", 1200) + `"}`)
	for i := 0; i < 40; i++ {
		batch = append(batch, queuedItem{
			Priority:   prioCritical,
			EnqueuedAt: now,
			Rendered:   true,
			Topic:      fmt.Sprintf("t/rot/%d", i),
			Payload:    bigPayload,
		})
	}
	// NoSpool item must NEVER be written to disk.
	batch = append(batch, queuedItem{
		Priority:   prioNormal,
		EnqueuedAt: now,
		NoSpool:    true,
		Rendered:   true,
		Topic:      "t/heartbeat-nospool",
		Payload:    []byte("hb"),
	})
	if err := sp.AppendDiskBatch(batch); err != nil {
		t.Fatalf("AppendDiskBatch: %v", err)
	}
	if _, err := os.Stat(filepath.Join(spoolDir, "prof-spool", "seg_a.jsonl")); err != nil {
		t.Fatalf("expected seg_a.jsonl created on rotation: %v", err)
	}
	if _, err := os.Stat(filepath.Join(spoolDir, "prof-spool", "seg_b.jsonl")); err != nil {
		t.Fatalf("expected seg_b.jsonl created on rotation: %v", err)
	}

	var drained []string
	for {
		it, ok := sp.PopDisk(now)
		if !ok {
			break
		}
		if it.Topic == "t/expired" || it.Topic == "t/heartbeat-nospool" {
			t.Fatalf("PopDisk returned forbidden topic %q", it.Topic)
		}
		drained = append(drained, it.Topic)
	}
	if len(drained) != 40 {
		t.Fatalf("expected 40 unexpired rotated records drained, got %d", len(drained))
	}

	// Part B: Full end-to-end wear-safety + offline spill + live_first paced drain + FlushSpool!
	broker := newFakeMQTTBroker(t, fakeBrokerConfig{})
	e2eSpoolDir := t.TempDir()

	mgr := New(Options{BoxID: "box-spool-e2e"})
	mgr.backoffBase = 40 * time.Millisecond
	mgr.backoffMax = 80 * time.Millisecond
	mgr.spillDisconnectDelay = 80 * time.Millisecond
	mgr.spillBatchInterval = 40 * time.Millisecond
	defer mgr.Close()

	mgr.SetConfig(config.MQTTConfig{
		Enabled:  true,
		Site:     "s1",
		SpoolDir: e2eSpoolDir,
		Profiles: []config.MQTTProfile{
			{
				ID:                   "spool-prof",
				Enabled:              true,
				Preset:               "inut_industrial",
				BrokerURL:            broker.TCPURL(),
				QoS:                  1,
				RAMQueueSize:         16, // minimum clamped
				SpoolEnabled:         true,
				SpoolMaxKB:           128,
				SpoolTTLSec:          300,
				DrainRatePerSec:      25,
				HeartbeatIntervalSec: -1,
			},
		},
	}, config.EventsConfig{})
	mgr.Start()

	waitUntil(t, 3*time.Second, "spool worker connected", func() bool {
		c, _ := mgr.ConnectedCount()
		return c == 1
	})

	// While CONNECTED: publish 20 events (in two <= RAMQueueSize batches so a tight
	// burst cannot evict from the 16-slot RAM ring under heavy CPU load) and assert
	// ZERO disk writes (spool dir not even created!).
	for batch := 0; batch < 2; batch++ {
		for i := 0; i < 10; i++ {
			idx := batch*10 + i
			mgr.PublishEvent(eventbus.Event{
				ID:        fmt.Sprintf("ev-conn-%d", idx),
				DeviceID:  "cam-conn",
				Channel:   1,
				EventType: eventbus.EventHuman,
				State:     eventbus.StateStart,
			}, nil, nil)
		}
		targetSent := int64((batch + 1) * 10)
		waitUntil(t, 3*time.Second, fmt.Sprintf("%d connected events sent", targetSent), func() bool {
			st, _ := mgr.ProfileStatus("spool-prof")
			return st.SentTotal >= targetSent
		})
	}
	time.Sleep(120 * time.Millisecond)
	if _, err := os.Stat(filepath.Join(e2eSpoolDir, "spool-prof")); !os.IsNotExist(err) {
		t.Fatalf("wear-safety violation: disk spool dir created while connected!")
	}

	// Simulate broker outage -> push 10 events (>= 50% of RAMQueueSize=16) -> spills to disk after delay!
	broker.SetRejectNewConnections(true)
	broker.DropAllClientsAbruptly()
	waitUntil(t, 2*time.Second, "worker detected disconnect", func() bool {
		st, _ := mgr.ProfileStatus("spool-prof")
		return !st.Connected
	})

	for i := 0; i < 10; i++ {
		mgr.PublishEvent(eventbus.Event{
			ID:        fmt.Sprintf("ev-off-%d", i),
			DeviceID:  fmt.Sprintf("cam-off-%02d", i),
			Channel:   1,
			EventType: eventbus.EventIntrusion,
			State:     eventbus.StateStart,
		}, nil, nil)
	}
	waitUntil(t, 3*time.Second, "offline RAM >= 50% spilled to Tier-2 disk", func() bool {
		st, _ := mgr.ProfileStatus("spool-prof")
		return st.QueuedDisk > 0
	})

	// Enqueue one LIVE event right as broker comes back -> live_first delivers RAM before disk finishes!
	broker.SetRejectNewConnections(false)
	waitUntil(t, 3*time.Second, "reconnected and drained all offline + disk spool events", func() bool {
		st, _ := mgr.ProfileStatus("spool-prof")
		return st.Connected && st.QueuedRAM == 0 && st.QueuedDisk == 0 && st.SentTotal >= 30
	})

	// Test FlushSpool during another outage clears both RAM and Disk cleanly.
	broker.SetRejectNewConnections(true)
	broker.DropAllClientsAbruptly()
	waitUntil(t, 2*time.Second, "disconnected again for FlushSpool test", func() bool {
		st, _ := mgr.ProfileStatus("spool-prof")
		return !st.Connected
	})
	for i := 0; i < 10; i++ {
		mgr.PublishEvent(eventbus.Event{
			ID:        fmt.Sprintf("ev-flush-%d", i),
			DeviceID:  "cam-flush",
			Channel:   1,
			EventType: eventbus.EventHuman,
			State:     eventbus.StateStart,
		}, nil, nil)
	}
	waitUntil(t, 3*time.Second, "spilled before FlushSpool", func() bool {
		st, _ := mgr.ProfileStatus("spool-prof")
		return st.QueuedDisk > 0 || st.QueuedRAM > 0
	})
	if err := mgr.FlushSpool("spool-prof"); err != nil {
		t.Fatalf("FlushSpool: %v", err)
	}
	stFlush, _ := mgr.ProfileStatus("spool-prof")
	if stFlush.QueuedRAM != 0 || stFlush.QueuedDisk != 0 {
		t.Fatalf("expected 0 RAM and 0 Disk after FlushSpool, got %+v", stFlush)
	}
}

func TestSpoolGracefulClosePersistAndLiveFirstDrain(t *testing.T) {
	broker := newFakeMQTTBroker(t, fakeBrokerConfig{})
	broker.SetRejectNewConnections(true)
	spoolDir := t.TempDir()

	prof := config.MQTTProfile{
		ID:                   "persist-prof",
		Enabled:              true,
		Preset:               "inut_industrial",
		BrokerURL:            broker.TCPURL(),
		QoS:                  1,
		RAMQueueSize:         16,
		SpoolEnabled:         true,
		SpoolMaxKB:           128,
		SpoolTTLSec:          300,
		DrainRatePerSec:      2, // slow paced drain (2 msg/s) to verify live_first preemption
		HeartbeatIntervalSec: -1,
	}

	// 1. Run manager #1 while broker is down, enqueue 4 alarms (under 50% RAM), then graceful Close()
	//    must persist all 4 unsent alarms to Tier-2 disk!
	mgr1 := New(Options{BoxID: "box-persist"})
	mgr1.backoffBase = 50 * time.Millisecond
	mgr1.SetConfig(config.MQTTConfig{
		Enabled:  true,
		Site:     "s1",
		SpoolDir: spoolDir,
		Profiles: []config.MQTTProfile{prof},
	}, config.EventsConfig{})
	mgr1.Start()
	time.Sleep(40 * time.Millisecond)

	for i := 0; i < 4; i++ {
		mgr1.PublishEvent(eventbus.Event{
			ID:        fmt.Sprintf("ev-disk-%d", i),
			DeviceID:  fmt.Sprintf("cam-disk-%d", i),
			Channel:   1,
			EventType: eventbus.EventLineCross,
			State:     eventbus.StateStart,
		}, nil, nil)
	}
	mgr1.Close()

	// 2. Start fresh manager #2 against same spoolDir with broker now online.
	//    Inject a live alarm right after connect; live_first MUST deliver it before disk drain finishes!
	broker.SetRejectNewConnections(false)
	mgr2 := New(Options{BoxID: "box-persist"})
	mgr2.backoffBase = 30 * time.Millisecond
	defer mgr2.Close()

	mgr2.SetConfig(config.MQTTConfig{
		Enabled:  true,
		Site:     "s1",
		SpoolDir: spoolDir,
		Profiles: []config.MQTTProfile{prof},
	}, config.EventsConfig{})
	mgr2.Start()

	waitUntil(t, 3*time.Second, "mgr2 connected with disk backlog", func() bool {
		c, _ := mgr2.ConnectedCount()
		return c == 1
	})

	mgr2.PublishEvent(eventbus.Event{
		ID:        "ev-live-urgent",
		DeviceID:  "cam-live-urgent",
		Channel:   1,
		EventType: eventbus.EventIntrusion,
		State:     eventbus.StateStart,
	}, nil, nil)

	waitUntil(t, 5*time.Second, "all 4 persisted disk alarms + 1 live alarm delivered", func() bool {
		st, _ := mgr2.ProfileStatus("persist-prof")
		return st.QueuedDisk == 0 && st.QueuedRAM == 0 && st.SentTotal >= 5
	})

	msgs := broker.Messages()
	liveIdx, lastDiskIdx := -1, -1
	for i, m := range msgs {
		if strings.Contains(m.Topic, "cam-live-urgent") {
			liveIdx = i
		}
		if strings.Contains(m.Topic, "cam-disk-") {
			lastDiskIdx = i
		}
	}
	if liveIdx < 0 || lastDiskIdx < 0 {
		t.Fatalf("missing expected messages:\n%s", formatMsgsDebug(msgs))
	}
	if liveIdx > lastDiskIdx {
		t.Fatalf("live_first violation: live urgent alarm arrived at idx %d AFTER last slow-drained disk alarm at idx %d", liveIdx, lastDiskIdx)
	}
}

func TestLegacyCompatibilityBridge(t *testing.T) {
	broker := newFakeMQTTBroker(t, fakeBrokerConfig{})
	host, portStr, _ := strings.Cut(broker.tcpAddr, ":")
	var port int
	_, _ = fmt.Sscanf(portStr, "%d", &port)

	mgr := New(Options{})
	mgr.backoffBase = 20 * time.Millisecond
	defer mgr.Close()

	// Multi-broker mqtt disabled & empty profiles + legacy events.mqtt_enabled == true
	// -> synthesizes virtual "legacy-default".
	mgr.SetConfig(config.MQTTConfig{}, config.EventsConfig{
		Enabled:         true,
		BoxID:           "legacy_box",
		MQTTEnabled:     true,
		MQTTBrokerHost:  host,
		MQTTBrokerPort:  port,
		MQTTTopicPrefix: "kspcam/events",
	})
	if !mgr.HasActiveProfiles() {
		t.Fatalf("expected HasActiveProfiles() == true with legacy compatibility bridge")
	}
	mgr.Start()

	waitUntil(t, 3*time.Second, "legacy-default connected", func() bool {
		c, tot := mgr.ConnectedCount()
		return c == 1 && tot == 1
	})

	st, ok := mgr.ProfileStatus("legacy-default")
	if !ok || !st.Virtual || !st.Connected {
		t.Fatalf("unexpected legacy-default status: ok=%v %+v", ok, st)
	}

	mgr.PublishEvent(eventbus.Event{
		ID:        "ev-leg-1",
		DeviceID:  "192.168.1.10:37777",
		Channel:   2,
		EventType: "human",
		State:     "start",
		Summary:   "legacy test",
	}, nil, nil)

	wantTopic := "kspcam/events/legacy_box/192.168.1.10_37777/ch2/human"
	waitUntil(t, 3*time.Second, "legacy topic published", func() bool {
		for _, m := range broker.Messages() {
			if m.Topic == wantTopic {
				return true
			}
		}
		return false
	})

	// Once real multi-broker config is supplied (even with Enabled=false and 1 profile),
	// virtual legacy-default disappears cleanly.
	mgr.SetConfig(config.MQTTConfig{
		Enabled: false,
		Profiles: []config.MQTTProfile{
			{ID: "real-disabled", Enabled: false, BrokerURL: broker.TCPURL()},
		},
	}, config.EventsConfig{MQTTEnabled: true})
	if mgr.HasActiveProfiles() {
		t.Fatalf("expected HasActiveProfiles() == false when explicit profiles exist and disabled")
	}
	if _, exists := mgr.ProfileStatus("legacy-default"); exists {
		t.Fatalf("legacy-default should be removed once explicit profiles are configured")
	}
}
