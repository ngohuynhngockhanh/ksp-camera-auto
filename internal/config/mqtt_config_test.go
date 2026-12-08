package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestSaveMQTTConfigAtomicRoundTripAndEncryption(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")

	// 1. Legacy config.yaml with NO mqtt: section must load with safe defaults.
	legacyYAML := `# preserve header comment
server:
  addr: ":2091"
  username: "ops"
shinobi:
  enabled: true
  api_url: "http://127.0.0.1:8080"
  group_key: "grp-123"
events:
  enabled: true
  box_id: "box_legacy_91"
  mqtt_enabled: true
  mqtt_broker_host: "127.0.0.1"
  mqtt_broker_port: 12369
custom_extra: "keep-intact-xyz"
`
	if err := os.WriteFile(cfgPath, []byte(legacyYAML), 0o640); err != nil {
		t.Fatalf("write legacy config: %v", err)
	}

	loaded, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load legacy config without mqtt section: %v", err)
	}
	if loaded.MQTT.Enabled {
		t.Fatalf("expected default MQTT.Enabled=false for legacy config")
	}
	if len(loaded.MQTT.Profiles) != 0 {
		t.Fatalf("expected 0 MQTT profiles for legacy config, got %d", len(loaded.MQTT.Profiles))
	}
	if loaded.MQTT.SpoolDir != "/var/lib/kspcam/mqtt-spool" {
		t.Fatalf("expected default SpoolDir, got %q", loaded.MQTT.SpoolDir)
	}

	// 2. SaveMQTTConfig atomically merges top-level mqtt: section and encrypts
	//    Password, ClientIDPrefix, APISecret, and Commands.HMACSecret with enc:.
	const (
		secretPrefix = "inut620_prefix_secret_28chars"
		secretPass   = "mqtt-broker-pass-98765"
		secretAPI    = "dc-otp-api-secret-abc123"
		secretHMAC   = "cmd-bridge-hmac-secret-xyz"
	)

	mqttCfg := MQTTConfig{
		Enabled:  true,
		Site:     "xuong_a",
		SpoolDir: "/tmp/kspcam-spool-test",
		Profiles: []MQTTProfile{
			{
				ID:                    "inut-6-20",
				Name:                  "iNut Go Industrial (6.20:1993)",
				Enabled:               true,
				Preset:                "inut_industrial",
				BrokerURL:             "wss://qthang6-20-red2023.a.inut.vn/mqtt",
				AuthMode:              "client_id_prefix",
				ClientIDPrefix:        secretPrefix,
				Username:              "edge_cam",
				Password:              secretPass,
				TLSInsecureSkipVerify: false,
				UseProxy:              "never",
				KeepAliveSec:          25,
				PingTimeoutSec:        8,
				WriteTimeoutSec:       5,
				ConnectTimeoutSec:     5,
				QoS:                   1,
				Retain:                false,
				LWTEnabled:            true,
				StatusTopic:           "inut/cam/{site}/{box_id}/status",
				HeartbeatIntervalSec:  60,
				TopicPrefix:           "inut/cam",
				TopicTemplate:         "{prefix}/{site}/{box_id}/{device_id}/{canonical_type}",
				PayloadPreset:         "industrial_flat",
				EmitScalarState:       true,
				SnapshotPolicy:        "url_only",
				PublicBaseURL:         "https://cam.example.vn",
				MaxSnapshotKB:         32,
				RAMQueueSize:          128,
				SpoolEnabled:          true,
				SpoolMaxKB:            2048,
				SpoolTTLSec:           900,
				DrainRatePerSec:       10,
				PublishInventory:      true,
				Routes: []MQTTRouteRule{
					{
						Name:                  "AI Critical",
						Enabled:               true,
						EventTypes:            []string{"human", "intrusion", "line_cross"},
						States:                []string{"start", "end"},
						Vendors:               []string{"dahua", "hikvision"},
						DeviceIDs:             []string{"cam-*"},
						Tags:                  []string{"cong_chinh"},
						Channels:              []int{1, 2},
						CooldownSec:           3,
						MaxPerMin:             30,
						TopicOverride:         "inut/cam/critical/{device_id}",
						PayloadPresetOverride: "industrial_flat",
					},
					{
						Name:       "Disabled Motion",
						Enabled:    false,
						EventTypes: []string{"motion"},
					},
				},
				Commands: MQTTCommandConfig{
					Enabled:        true,
					TopicPrefix:    "inut/cam/{site}/{box_id}/cmd",
					AllowedActions: []string{"status", "snapshot", "poll_now"},
					HMACSecret:     secretHMAC,
					MaxAgeSec:      45,
				},
			},
			{
				ID:                   "dc-station",
				Name:                 "Signed DC OTP",
				Enabled:              true,
				Preset:               "custom",
				BrokerURL:            "tcp://10.10.0.20:1993",
				AuthMode:             "dc_otp",
				StationName:          "tram_01",
				APISecret:            secretAPI,
				QoS:                  0,
				HeartbeatIntervalSec: -1,
			},
		},
	}

	if err := SaveMQTTConfig(cfgPath, mqttCfg, loaded); err != nil {
		t.Fatalf("SaveMQTTConfig: %v", err)
	}

	rawBytes, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read config.yaml: %v", err)
	}
	raw := string(rawBytes)

	for _, secret := range []string{secretPrefix, secretPass, secretAPI, secretHMAC} {
		if strings.Contains(raw, secret) {
			t.Fatalf("config.yaml leaked plaintext secret %q:\n%s", secret, raw)
		}
	}
	for _, wantEnc := range []string{
		"client_id_prefix: enc:",
		"password: enc:",
		"api_secret: enc:",
		"hmac_secret: enc:",
	} {
		if !strings.Contains(raw, wantEnc) {
			t.Fatalf("expected %q in config.yaml:\n%s", wantEnc, raw)
		}
	}
	// Verify unrelated fields & comments survived untouched.
	for _, keep := range []string{
		"# preserve header comment",
		":2091",
		"grp-123",
		"box_legacy_91",
		"keep-intact-xyz",
	} {
		if !strings.Contains(raw, keep) {
			t.Fatalf("SaveMQTTConfig lost unrelated content %q:\n%s", keep, raw)
		}
	}

	// 3. Reload decrypts all 4 secrets transparently and preserves every field.
	reloaded, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load after SaveMQTTConfig: %v", err)
	}
	if !reloaded.MQTT.Enabled || reloaded.MQTT.Site != "xuong_a" || reloaded.MQTT.SpoolDir != "/tmp/kspcam-spool-test" {
		t.Fatalf("reloaded MQTT top-level mismatch: %+v", reloaded.MQTT)
	}
	if len(reloaded.MQTT.Profiles) != 2 {
		t.Fatalf("expected 2 reloaded profiles, got %d", len(reloaded.MQTT.Profiles))
	}
	p0 := reloaded.MQTT.Profiles[0]
	if p0.ClientIDPrefix != secretPrefix || p0.Password != secretPass || p0.Commands.HMACSecret != secretHMAC {
		t.Fatalf("decrypted secrets mismatch on profile 0")
	}
	if !p0.EmitScalarState || !p0.LWTEnabled || !p0.SpoolEnabled || !p0.PublishInventory || p0.QoS != 1 {
		t.Fatalf("profile 0 flags mismatch: %+v", p0)
	}
	if len(p0.Routes) != 2 || !p0.Routes[0].Enabled || p0.Routes[1].Enabled {
		t.Fatalf("profile 0 routes mismatch: %+v", p0.Routes)
	}
	if !reflect.DeepEqual(p0.Routes[0].Channels, []int{1, 2}) || !reflect.DeepEqual(p0.Routes[0].Tags, []string{"cong_chinh"}) {
		t.Fatalf("profile 0 route[0] filters mismatch: %+v", p0.Routes[0])
	}
	if !p0.Commands.Enabled || p0.Commands.MaxAgeSec != 45 || len(p0.Commands.AllowedActions) != 3 {
		t.Fatalf("profile 0 commands mismatch: %+v", p0.Commands)
	}

	p1 := reloaded.MQTT.Profiles[1]
	if p1.APISecret != secretAPI || p1.StationName != "tram_01" || p1.AuthMode != "dc_otp" || p1.QoS != 0 || p1.HeartbeatIntervalSec != -1 {
		t.Fatalf("profile 1 mismatch: %+v", p1)
	}

	// 4. Updating mqtt: a second time replaces the node in-place without duplicating keys.
	reloaded.MQTT.Site = "xuong_b"
	if err := SaveMQTTConfig(cfgPath, reloaded.MQTT, reloaded); err != nil {
		t.Fatalf("second SaveMQTTConfig: %v", err)
	}
	reloaded2, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load after second SaveMQTTConfig: %v", err)
	}
	if reloaded2.MQTT.Site != "xuong_b" || reloaded2.MQTT.Profiles[0].ClientIDPrefix != secretPrefix {
		t.Fatalf("second save round-trip mismatch: %+v", reloaded2.MQTT)
	}

	// 5. SaveMQTTConfig on a non-existent path writes fallback with encrypted secrets.
	freshPath := filepath.Join(dir, "fresh-config.yaml")
	if err := SaveMQTTConfig(freshPath, mqttCfg, Default()); err != nil {
		t.Fatalf("SaveMQTTConfig fresh path: %v", err)
	}
	freshRaw, err := os.ReadFile(freshPath)
	if err != nil {
		t.Fatalf("read fresh config: %v", err)
	}
	if strings.Contains(string(freshRaw), secretPrefix) || strings.Contains(string(freshRaw), secretPass) {
		t.Fatalf("fresh config leaked plaintext secret")
	}
	freshLoaded, err := Load(freshPath)
	if err != nil {
		t.Fatalf("Load fresh config: %v", err)
	}
	if freshLoaded.MQTT.Profiles[0].ClientIDPrefix != secretPrefix || freshLoaded.MQTT.Profiles[1].APISecret != secretAPI {
		t.Fatalf("fresh config decrypted secrets mismatch")
	}
}

func TestApplyMQTTProfileDefaultsBoundsAndIdempotency(t *testing.T) {
	// 1. Minimal industrial preset fills defaults & infers client_id_prefix auth.
	p := MQTTProfile{
		ID:             "  ind-1 ",
		Preset:         "INUT_INDUSTRIAL",
		BrokerURL:      " tcp://a.inut.vn:55620 ",
		ClientIDPrefix: "prefix-secret",
		QoS:            9, // clamped to 1
		MaxSnapshotKB:  256,
		KeepAliveSec:   5,
		PingTimeoutSec: 1,
		WriteTimeoutSec: 99,
		ConnectTimeoutSec: 1,
		RAMQueueSize:   4,
		SpoolMaxKB:     10,
		SpoolTTLSec:    10,
		DrainRatePerSec: 999,
		Commands: MQTTCommandConfig{
			MaxAgeSec: 9999,
		},
		Routes: []MQTTRouteRule{
			{Name: "r1", CooldownSec: -5, MaxPerMin: 99999},
		},
	}
	ApplyMQTTProfileDefaults(&p)

	if p.ID != "ind-1" || p.Preset != "inut_industrial" || p.AuthMode != "client_id_prefix" {
		t.Fatalf("unexpected normalized identity/auth: %+v", p)
	}
	if p.QoS != 1 || p.MaxSnapshotKB != 64 || p.KeepAliveSec != 10 || p.PingTimeoutSec != 2 ||
		p.WriteTimeoutSec != 30 || p.ConnectTimeoutSec != 2 || p.RAMQueueSize != 16 ||
		p.SpoolMaxKB != 64 || p.SpoolTTLSec != 60 || p.DrainRatePerSec != 100 ||
		p.Commands.MaxAgeSec != 600 {
		t.Fatalf("bounds clamping mismatch: %+v", p)
	}
	if p.TopicPrefix != "inut/cam" || p.PayloadPreset != "industrial_flat" || p.SnapshotPolicy != "url_only" || p.UseProxy != "never" {
		t.Fatalf("industrial preset defaults mismatch: %+v", p)
	}
	if p.HeartbeatIntervalSec != 60 {
		t.Fatalf("expected default HeartbeatIntervalSec=60, got %d", p.HeartbeatIntervalSec)
	}
	if p.Routes[0].CooldownSec != 0 || p.Routes[0].MaxPerMin != 6000 {
		t.Fatalf("route bounds clamping mismatch: %+v", p.Routes[0])
	}

	// Idempotency check: second call produces identical struct.
	snapshot := CloneMQTTProfile(p)
	ApplyMQTTProfileDefaults(&p)
	if !reflect.DeepEqual(p, snapshot) {
		t.Fatalf("ApplyMQTTProfileDefaults is not idempotent:\nfirst:  %+v\nsecond: %+v", snapshot, p)
	}

	// 2. Zero-value custom profile gets exact documented defaults and preserves QoS 0.
	c := MQTTProfile{ID: "local", BrokerURL: "tcp://127.0.0.1:12369", QoS: 0}
	ApplyMQTTProfileDefaults(&c)
	if c.Preset != "custom" || c.AuthMode != "none" || c.QoS != 0 ||
		c.KeepAliveSec != 25 || c.PingTimeoutSec != 8 || c.WriteTimeoutSec != 5 || c.ConnectTimeoutSec != 5 ||
		c.MaxSnapshotKB != 32 || c.RAMQueueSize != 128 || c.SpoolMaxKB != 2048 || c.SpoolTTLSec != 900 ||
		c.DrainRatePerSec != 10 || c.HeartbeatIntervalSec != 60 || c.Commands.MaxAgeSec != 60 ||
		c.TopicPrefix != "kspcam/events" || c.PayloadPreset != "kspcam_v2" || c.SnapshotPolicy != "url_only" {
		t.Fatalf("custom profile defaults mismatch: %+v", c)
	}

	// 3. Hand-written YAML route without enabled: defaults to enabled=true.
	yamlFile := filepath.Join(t.TempDir(), "route-default.yaml")
	rawYAML := `
mqtt:
  enabled: true
  profiles:
    - id: "p1"
      enabled: true
      broker_url: "tcp://127.0.0.1:1883"
      routes:
        - name: "Default Enabled Rule"
          event_types: ["human"]
        - name: "Explicitly Disabled Rule"
          enabled: false
          event_types: ["motion"]
`
	if err := os.WriteFile(yamlFile, []byte(rawYAML), 0o640); err != nil {
		t.Fatalf("write yaml: %v", err)
	}
	cfg, err := Load(yamlFile)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(cfg.MQTT.Profiles) != 1 || len(cfg.MQTT.Profiles[0].Routes) != 2 {
		t.Fatalf("unexpected loaded routes: %+v", cfg.MQTT.Profiles)
	}
	if !cfg.MQTT.Profiles[0].Routes[0].Enabled {
		t.Fatalf("expected omitted route.enabled to default true")
	}
	if cfg.MQTT.Profiles[0].Routes[1].Enabled {
		t.Fatalf("expected explicit route.enabled=false to stay false")
	}
}

func TestInventoryDeviceTagsRoundTripAndClone(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cameras.yaml")
	inv, err := LoadInventory(path)
	if err != nil {
		t.Fatalf("LoadInventory: %v", err)
	}

	tags := []string{"cong_chinh", "ai_critical"}
	if err := inv.Upsert(Device{
		ID:     "cam-tagged:37777",
		Name:   "Gate Cam",
		Host:   "192.168.1.50",
		Port:   37777,
		Vendor: VendorDahua,
		Tags:   tags,
	}); err != nil {
		t.Fatalf("Upsert tagged: %v", err)
	}
	if err := inv.Upsert(Device{
		ID:     "cam-plain:80",
		Name:   "Plain Cam",
		Host:   "192.168.1.51",
		Port:   80,
		Vendor: VendorHikvision,
	}); err != nil {
		t.Fatalf("Upsert plain: %v", err)
	}

	// Mutating caller's slice must not affect inventory.
	tags[0] = "mutated"
	got, ok := inv.Get("cam-tagged:37777")
	if !ok || !reflect.DeepEqual(got.Tags, []string{"cong_chinh", "ai_critical"}) {
		t.Fatalf("inventory aliased Tags slice: ok=%v tags=%v", ok, got.Tags)
	}
	got.Tags[1] = "mutated2"
	gotAgain, _ := inv.Get("cam-tagged:37777")
	if !reflect.DeepEqual(gotAgain.Tags, []string{"cong_chinh", "ai_critical"}) {
		t.Fatalf("Get() returned aliased Tags slice: %v", gotAgain.Tags)
	}

	// Verify persisted YAML round-trip and omitempty on untagged device.
	inv2, err := LoadInventory(path)
	if err != nil {
		t.Fatalf("reload inventory: %v", err)
	}
	dTagged, ok := inv2.Get("cam-tagged:37777")
	if !ok || !reflect.DeepEqual(dTagged.Tags, []string{"cong_chinh", "ai_critical"}) {
		t.Fatalf("reloaded tagged device mismatch: ok=%v tags=%v", ok, dTagged.Tags)
	}
	dPlain, ok := inv2.Get("cam-plain:80")
	if !ok || len(dPlain.Tags) != 0 {
		t.Fatalf("reloaded plain device expected empty tags: ok=%v tags=%v", ok, dPlain.Tags)
	}
}
