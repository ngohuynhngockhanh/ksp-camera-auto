package mqttrelay

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/eventbus"
)

func TestRouterFiltersTagsGlobsCooldownAndRateLimit(t *testing.T) {
	devGate := &config.Device{
		ID:     "cam-gate-01:37777",
		Name:   "Gate Cam 1",
		Vendor: config.VendorDahua,
		Host:   "192.168.1.50",
		Tags:   []string{"cong_chinh", "ai_critical"},
	}
	devLobby := &config.Device{
		ID:     "cam-lobby-02:80",
		Name:   "Lobby Cam",
		Vendor: config.VendorHikvision,
		Host:   "192.168.1.51",
		Tags:   []string{"sanh"},
	}

	rules := []config.MQTTRouteRule{
		{
			Name:       "Disabled Catch-All",
			Enabled:    false,
			EventTypes: []string{"*"},
		},
		{
			Name:                  "Gate AI Critical",
			Enabled:               true,
			DeviceIDs:             []string{"cam-gate-*"},
			Vendors:               []string{"dahua"},
			Tags:                  []string{"cong_chinh"},
			Channels:              []int{1, 2},
			EventTypes:            []string{"human", "intrusion", "camera_offline"},
			States:                []string{"start", "end"},
			CooldownSec:           5,
			MaxPerMin:             2,
			TopicOverride:         "inut/critical/{device_id}/{canonical_type}",
			PayloadPresetOverride: "industrial_flat",
		},
	}

	re := NewRouteEngine(rules)
	t0 := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)

	// 1. Non-matching lobby cam -> rejected.
	if dec := re.Match(eventbus.Event{
		DeviceID:  devLobby.ID,
		Vendor:    "hikvision",
		Channel:   1,
		EventType: "human",
		State:     "start",
	}, devLobby, t0); dec.Matched {
		t.Fatalf("expected lobby cam not to match gate rule: %+v", dec)
	}

	// 2. Matching vendor alias ("PersonDetection" -> canonical "human") on ch1 -> matched!
	evStart := eventbus.Event{
		DeviceID:  devGate.ID,
		Vendor:    "dahua",
		Channel:   1,
		EventType: "PersonDetection",
		State:     "start",
	}
	dec1 := re.Match(evStart, devGate, t0)
	if !dec1.Matched || dec1.RuleName != "Gate AI Critical" || dec1.TopicOverride == "" {
		t.Fatalf("expected match for gate human start, got %+v", dec1)
	}

	// 3. Same (device, ch1, human) within 5s cooldown -> throttled!
	if dec2 := re.Match(evStart, devGate, t0.Add(2*time.Second)); dec2.Matched || !dec2.Throttled {
		t.Fatalf("expected cooldown throttle at +2s, got %+v", dec2)
	}

	// 4. state=="end" ALWAYS bypasses cooldown so SCADA coils never stick ON!
	evEnd := evStart
	evEnd.State = "end"
	if decEnd := re.Match(evEnd, devGate, t0.Add(2*time.Second)); !decEnd.Matched {
		t.Fatalf("expected state=end to bypass cooldown, got %+v", decEnd)
	}

	// 5. Different channel (ch2) passes, hitting MaxPerMin=2 (count=2 now).
	evCh2 := evStart
	evCh2.Channel = 2
	if decCh2 := re.Match(evCh2, devGate, t0.Add(3*time.Second)); !decCh2.Matched {
		t.Fatalf("expected ch2 to pass (2nd event in window), got %+v", decCh2)
	}

	// 6. 3rd start event after cooldown (at +10s, still inside 60s window) -> throttled by MaxPerMin=2!
	if decRate := re.Match(evStart, devGate, t0.Add(10*time.Second)); decRate.Matched || !decRate.Throttled {
		t.Fatalf("expected MaxPerMin=2 rate-limit throttle at +10s, got %+v", decRate)
	}

	// 7. camera_offline ALWAYS bypasses both cooldown AND MaxPerMin!
	evOffline := eventbus.Event{
		DeviceID:  devGate.ID,
		Vendor:    "dahua",
		Channel:   1,
		EventType: eventbus.EventCameraOffline,
		State:     eventbus.StateStart,
	}
	if decOff := re.Match(evOffline, devGate, t0.Add(11*time.Second)); !decOff.Matched {
		t.Fatalf("expected camera_offline to bypass MaxPerMin rate limit, got %+v", decOff)
	}

	// 8. After sliding 60s window passes (+65s), start event passes again!
	if decAfter := re.Match(evStart, devGate, t0.Add(65*time.Second)); !decAfter.Matched {
		t.Fatalf("expected event to pass after 60s sliding window, got %+v", decAfter)
	}

	// 9. Empty Routes[] passes everything.
	emptyRE := NewRouteEngine(nil)
	if dec := emptyRE.Match(eventbus.Event{DeviceID: "any", EventType: "motion", State: "pulse"}, nil, t0); !dec.Matched {
		t.Fatalf("expected empty routes to pass all events")
	}
}

func TestTopicSanitizationAndPayloadPresets(t *testing.T) {
	dev := &config.Device{
		ID:     "cam+/bad#name 01",
		Name:   "Cổng Chính #1/A",
		Vendor: config.VendorHikvision,
		Host:   "192.168.1.99",
		Tags:   []string{"gate"},
	}
	bigMeta := map[string]any{
		"blob": strings.Repeat("x", 3500),
		"zone": "north",
	}
	ev := eventbus.Event{
		ID:          "ev_abc123",
		BoxID:       "box/01",
		DeviceID:    dev.ID,
		DeviceName:  dev.Name,
		Vendor:      "hikvision",
		Host:        dev.Host,
		Channel:     2,
		ChannelKey:  "CH2",
		EventType:   "PersonDetection",
		SubType:     "zone+1",
		State:       eventbus.StateStart,
		Source:      "stream",
		Summary:     "Human at gate",
		HasSnapshot: true,
		SnapshotURL: "/api/events/snapshot?id=ev_abc123",
		ReceivedAt:  time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC),
		Metadata:    bigMeta,
	}

	// 1. Topic template with all tokens -> zero wildcards/spaces/NUL.
	p := config.MQTTProfile{
		ID:              "p1",
		Preset:          "inut_industrial",
		TopicPrefix:     "inut/cam",
		TopicTemplate:   "{prefix}/{site}/{box_id}/{device_id}/{device_name}/{vendor}/{host}/ch{channel}/{channel_key}/{event_type}/{canonical_type}/{sub_type}/{state}/{source}",
		PayloadPreset:   "industrial_flat",
		EmitScalarState: true,
		SnapshotPolicy:  "url_only",
		PublicBaseURL:   "https://cam.inut.vn/",
	}
	r, err := renderEvent(p, nil, "box/01", "xuong a", ev, dev, nil, RouteDecision{Matched: true})
	if err != nil {
		t.Fatalf("renderEvent industrial_flat: %v", err)
	}
	if strings.ContainsAny(r.Topic, "+# \x00") {
		t.Fatalf("sanitized topic contains forbidden chars: %q", r.Topic)
	}
	if !strings.HasPrefix(r.Topic, "inut/cam/xuong_a/box_01/") {
		t.Fatalf("unexpected topic prefix/site/box: %q", r.Topic)
	}
	if r.ScalarTopic != r.Topic+"/state" || string(r.ScalarPayload) != "1" {
		t.Fatalf("expected scalar topic + '1', got %q = %q", r.ScalarTopic, string(r.ScalarPayload))
	}

	var flat map[string]any
	if err := json.Unmarshal(r.Payload, &flat); err != nil {
		t.Fatalf("unmarshal industrial_flat: %v", err)
	}
	if flat["type"] != "human" || flat["state"] != "start" || flat["value"] != float64(1) || flat["alarm"] != true {
		t.Fatalf("industrial_flat start fields mismatch: %+v", flat)
	}
	if flat["snap_url"] != "https://cam.inut.vn/api/events/snapshot?id=ev_abc123" {
		t.Fatalf("unexpected snap_url: %v", flat["snap_url"])
	}

	// End state -> scalar "0", value 0, alarm false.
	evEnd := ev
	evEnd.State = eventbus.StateEnd
	rEnd, err := renderEvent(p, nil, "box/01", "xuong a", evEnd, dev, nil, RouteDecision{Matched: true})
	if err != nil {
		t.Fatalf("renderEvent end: %v", err)
	}
	if string(rEnd.ScalarPayload) != "0" {
		t.Fatalf("expected scalar '0' for end state, got %q", string(rEnd.ScalarPayload))
	}
	var flatEnd map[string]any
	_ = json.Unmarshal(rEnd.Payload, &flatEnd)
	if flatEnd["value"] != float64(0) || flatEnd["alarm"] != false {
		t.Fatalf("industrial_flat end mismatch: %+v", flatEnd)
	}

	// 2. kspcam_v2 caps metadata <= 2KB and strips SnapshotBytes/BackgroundB64.
	pV2 := config.MQTTProfile{
		ID:             "p2",
		PayloadPreset:  "kspcam_v2",
		SnapshotPolicy: "url_only",
	}
	ev.BackgroundB64 = "SHOULD_BE_STRIPPED"
	rV2, err := renderEvent(pV2, nil, "box01", "", ev, dev, nil, RouteDecision{Matched: true})
	if err != nil {
		t.Fatalf("renderEvent kspcam_v2: %v", err)
	}
	if strings.Contains(string(rV2.Payload), "SHOULD_BE_STRIPPED") {
		t.Fatalf("kspcam_v2 failed to strip BackgroundB64")
	}
	var parsedV2 eventbus.Event
	if err := json.Unmarshal(rV2.Payload, &parsedV2); err != nil {
		t.Fatalf("unmarshal kspcam_v2: %v", err)
	}
	metaBytes, _ := json.Marshal(parsedV2.Metadata)
	if len(metaBytes) > MaxMetadataBytes {
		t.Fatalf("kspcam_v2 metadata exceeded 2KB cap: %d bytes", len(metaBytes))
	}

	// 3. custom_template allowlisted FuncMap + 8KB cap.
	pTpl := config.MQTTProfile{
		ID:             "p3",
		PayloadPreset:  "custom_template",
		CustomTemplate: `{"cam":{{json (slug .Camera)}},"t":"{{upper .CanonicalType}}","l":"{{lower .State}}","v":{{boolInt .Alarm}},"u":{{unix .TSISO}}}`,
	}
	rTpl, err := renderEvent(pTpl, nil, "box01", "site1", ev, dev, nil, RouteDecision{Matched: true})
	if err != nil {
		t.Fatalf("renderEvent custom_template: %v", err)
	}
	var tplOut map[string]any
	if err := json.Unmarshal(rTpl.Payload, &tplOut); err != nil {
		t.Fatalf("invalid JSON from custom_template (%q): %v", string(rTpl.Payload), err)
	}
	if tplOut["t"] != "HUMAN" || tplOut["l"] != "start" || tplOut["v"] != float64(1) || tplOut["u"] != float64(ev.ReceivedAt.Unix()) {
		t.Fatalf("custom_template output mismatch: %+v", tplOut)
	}

	// Verify > 8KB output cap fails cleanly.
	pBigTpl := pTpl
	pBigTpl.CustomTemplate = strings.Repeat("A", MaxCustomTemplateBytes+100)
	if _, err := renderEvent(pBigTpl, nil, "box01", "site1", ev, dev, nil, RouteDecision{Matched: true}); err == nil {
		t.Fatalf("expected custom_template exceeding 8KB to fail")
	}
}

func TestSnapshotPolicies(t *testing.T) {
	broker := newFakeMQTTBroker(t, fakeBrokerConfig{})
	mgr := New(Options{BoxID: "box-snap"})
	mgr.backoffBase = 20 * time.Millisecond
	defer mgr.Close()

	smallJPEG := append([]byte{0xff, 0xd8, 0xff, 0xe0}, bytes.Repeat([]byte("J"), 512)...)
	oversizedJPEG := append([]byte{0xff, 0xd8, 0xff, 0xe0}, bytes.Repeat([]byte("X"), 5*1024)...) // > 2KB cap

	mgr.SetConfig(config.MQTTConfig{
		Enabled: true,
		Site:    "s1",
		Profiles: []config.MQTTProfile{
			{
				ID:             "p-none",
				Enabled:        true,
				BrokerURL:      broker.TCPURL(),
				TopicPrefix:    "pnone",
				PayloadPreset:  "kspcam_v2",
				SnapshotPolicy: "none",
			},
			{
				ID:             "p-b64",
				Enabled:        true,
				BrokerURL:      broker.TCPURL(),
				TopicPrefix:    "pb64",
				PayloadPreset:  "kspcam_v2",
				SnapshotPolicy: "thumbnail_b64",
				MaxSnapshotKB:  2, // 2048 bytes cap
			},
			{
				ID:             "p-sep",
				Enabled:        true,
				BrokerURL:      broker.TCPURL(),
				TopicPrefix:    "psep",
				PayloadPreset:  "industrial_flat",
				SnapshotPolicy: "separate_topic",
			},
		},
	}, config.EventsConfig{})
	mgr.Start()

	waitUntil(t, 3*time.Second, "all 3 snapshot profiles connected", func() bool {
		c, tot := mgr.ConnectedCount()
		return c == 3 && tot == 3
	})

	// Async snapReady completing in 40ms with smallJPEG -> thumbnail_b64 embeds it, separate_topic sends raw JPEG.
	snapReady1 := make(chan struct{})
	go func() {
		time.Sleep(40 * time.Millisecond)
		close(snapReady1)
	}()
	mgr.PublishEvent(eventbus.Event{
		ID:          "ev-snap-small",
		DeviceID:    "cam-1",
		Channel:     1,
		EventType:   eventbus.EventHuman,
		State:       eventbus.StateStart,
		HasSnapshot: true,
		SnapshotURL: "/api/events/snapshot?id=ev-snap-small",
	}, snapReady1, func(id string) ([]byte, bool) {
		if id == "ev-snap-small" {
			return smallJPEG, true
		}
		return nil, false
	})

	// Oversized JPEG -> thumbnail_b64 MUST drop snapshot_b64 field!
	snapReady2 := make(chan struct{})
	close(snapReady2)
	mgr.PublishEvent(eventbus.Event{
		ID:          "ev-snap-big",
		DeviceID:    "cam-2",
		Channel:     1,
		EventType:   eventbus.EventVehicle,
		State:       eventbus.StateStart,
		HasSnapshot: true,
		SnapshotURL: "/api/events/snapshot?id=ev-snap-big",
	}, snapReady2, func(id string) ([]byte, bool) {
		if id == "ev-snap-big" {
			return oversizedJPEG, true
		}
		return nil, false
	})

	waitUntil(t, 3*time.Second, "all snapshot policy publications arrived", func() bool {
		var gotNone, gotB64Small, gotB64Big, gotSepJSON, gotSepBin bool
		for _, m := range broker.Messages() {
			switch {
			case strings.HasPrefix(m.Topic, "pnone/") && strings.Contains(m.Topic, "cam-1"):
				gotNone = true
			case strings.HasPrefix(m.Topic, "pb64/") && strings.Contains(m.Topic, "cam-1"):
				gotB64Small = true
			case strings.HasPrefix(m.Topic, "pb64/") && strings.Contains(m.Topic, "cam-2"):
				gotB64Big = true
			case strings.HasPrefix(m.Topic, "psep/") && strings.Contains(m.Topic, "cam-1") && !strings.HasSuffix(m.Topic, "/snapshot"):
				gotSepJSON = true
			case strings.HasPrefix(m.Topic, "psep/") && strings.Contains(m.Topic, "cam-1") && strings.HasSuffix(m.Topic, "/snapshot"):
				gotSepBin = true
			}
		}
		return gotNone && gotB64Small && gotB64Big && gotSepJSON && gotSepBin
	})

	wantB64 := base64.StdEncoding.EncodeToString(smallJPEG)
	for _, m := range broker.Messages() {
		switch {
		case strings.HasPrefix(m.Topic, "pnone/") && strings.Contains(m.Topic, "cam-1"):
			var ev eventbus.Event
			_ = json.Unmarshal(m.Payload, &ev)
			if ev.HasSnapshot || ev.SnapshotURL != "" || ev.SnapshotB64 != "" {
				t.Fatalf("none policy leaked snapshot fields: %+v", ev)
			}
		case strings.HasPrefix(m.Topic, "pb64/") && strings.Contains(m.Topic, "cam-1"):
			var ev eventbus.Event
			_ = json.Unmarshal(m.Payload, &ev)
			if ev.SnapshotB64 != wantB64 {
				t.Fatalf("thumbnail_b64 did not embed expected small JPEG (got len %d, want %d)", len(ev.SnapshotB64), len(wantB64))
			}
		case strings.HasPrefix(m.Topic, "pb64/") && strings.Contains(m.Topic, "cam-2"):
			var ev eventbus.Event
			_ = json.Unmarshal(m.Payload, &ev)
			if ev.SnapshotB64 != "" {
				t.Fatalf("thumbnail_b64 should drop oversized JPEG (> 2KB), got len %d", len(ev.SnapshotB64))
			}
		case strings.HasPrefix(m.Topic, "psep/") && strings.Contains(m.Topic, "cam-1") && strings.HasSuffix(m.Topic, "/snapshot"):
			if m.QoS != 0 || m.Retain || !bytes.Equal(m.Payload, smallJPEG) {
				t.Fatalf("separate_topic binary JPEG mismatch: qos=%d retain=%v len=%d", m.QoS, m.Retain, len(m.Payload))
			}
		}
	}
}

func TestPreviewEventAndManualPublishValidation(t *testing.T) {
	broker := newFakeMQTTBroker(t, fakeBrokerConfig{})
	mgr := New(Options{BoxID: "box-prev"})
	defer mgr.Close()

	// 1. PreviewEvent WAN size warning when payload > 2048 bytes.
	p := config.MQTTProfile{
		ID:              "ind",
		Preset:          "inut_industrial",
		BrokerURL:       broker.TCPURL(),
		PayloadPreset:   "industrial_flat",
		EmitScalarState: true,
		SnapshotPolicy:  "thumbnail_b64",
		MaxSnapshotKB:   16,
	}
	prevBig := mgr.PreviewEvent(p, eventbus.Event{
		DeviceID:      "cam-1",
		Channel:       1,
		EventType:     eventbus.EventHuman,
		State:         eventbus.StateStart,
		SnapshotBytes: bytes.Repeat([]byte("A"), 3000),
	}, nil)
	if !prevBig.Matched || prevBig.PayloadBytes <= WANPayloadWarnBytes || prevBig.Warning == "" {
		t.Fatalf("expected WAN size warning for >2048B preview, got %+v", prevBig)
	}

	// Small preview has NO warning.
	pSmall := p
	pSmall.SnapshotPolicy = "url_only"
	prevSmall := mgr.PreviewEvent(pSmall, eventbus.Event{
		DeviceID:  "cam-1",
		Channel:   1,
		EventType: eventbus.EventHuman,
		State:     eventbus.StateStart,
	}, nil)
	if !prevSmall.Matched || prevSmall.Warning != "" || prevSmall.ScalarTopic == "" {
		t.Fatalf("unexpected small preview: %+v", prevSmall)
	}

	// 2. PublishManual validation & live publish + 30-entry RecentMessages ring.
	pSmall.Enabled = true
	mgr.SetConfig(config.MQTTConfig{
		Enabled:  true,
		Site:     "site1",
		Profiles: []config.MQTTProfile{pSmall},
	}, config.EventsConfig{})
	mgr.Start()
	waitUntil(t, 3*time.Second, "profile connected", func() bool {
		c, _ := mgr.ConnectedCount()
		return c == 1
	})

	if err := mgr.PublishManual(context.Background(), "ind", "bad/+/topic", []byte("hi"), 0, false); !errors.Is(err, ErrInvalidTopic) {
		t.Fatalf("expected ErrInvalidTopic for '+', got %v", err)
	}
	if err := mgr.PublishManual(context.Background(), "ind", "bad/#", []byte("hi"), 0, false); !errors.Is(err, ErrInvalidTopic) {
		t.Fatalf("expected ErrInvalidTopic for '#', got %v", err)
	}
	if err := mgr.PublishManual(context.Background(), "ind", "ok/topic", bytes.Repeat([]byte("a"), MaxManualPublishBytes+1), 0, false); !errors.Is(err, ErrPayloadTooLarge) {
		t.Fatalf("expected ErrPayloadTooLarge for >64KB, got %v", err)
	}
	if err := mgr.PublishManual(context.Background(), "ind", "ok/topic", []byte("hi"), 2, false); !errors.Is(err, ErrInvalidQoS) {
		t.Fatalf("expected ErrInvalidQoS for QoS 2, got %v", err)
	}

	// Publish 35 manual messages and confirm ring stays capped at 30 newest-first.
	for i := 0; i < 35; i++ {
		if err := mgr.PublishManual(context.Background(), "ind", "manual/test", []byte(`{"n":1}`), 1, false); err != nil {
			t.Fatalf("PublishManual #%d: %v", i, err)
		}
	}
	recent := mgr.RecentMessages("ind", 50)
	if len(recent) != recentMessagesCap {
		t.Fatalf("expected RecentMessages ring capped at %d, got %d", recentMessagesCap, len(recent))
	}
	if !recent[0].OK || recent[0].Topic != "manual/test" {
		t.Fatalf("unexpected newest RecentMessage: %+v", recent[0])
	}
}
