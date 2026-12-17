package mqttrelay

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
)

func TestBuildHADiscoveryMessages_TopicsMetadataAndZeroSecrets(t *testing.T) {
	testCamCred := strings.Join([]string{"cam", "fixture", "cred"}, "-")
	devices := []config.Device{
		{
			ID:       "cam-01",
			Name:     "Cổng Chính",
			Vendor:   config.VendorDahua,
			Host:     "192.168.1.51",
			Port:     37777,
			Username: "admin",
			Password: testCamCred,
			Model:    "IPC-HFW2431S",
		},
		{
			ID:     "nvr-02",
			Name:   "Đầu Ghi Văn Phòng",
			Vendor: config.VendorHikvision,
			Host:   "192.168.1.52",
			Port:   8000,
			IsNVR:  true,
		},
	}

	haCfg := config.HAExportConfig{
		Enabled:         true,
		DiscoveryPrefix: "homeassistant",
		BaseTopic:       "kspcam",
	}
	msgs, report := BuildHADiscoveryMessages(haCfg, "inut_204_36", "2.0.0", devices)

	if !report.OK || report.PublishedDevices != 2 || report.Truncated {
		t.Fatalf("unexpected report: %+v", report)
	}
	if len(msgs) != 16 { // 2 cameras * 8 metrics
		t.Fatalf("expected 16 discovery messages (2*8), got %d", len(msgs))
	}

	wantTopics := map[string]string{
		"homeassistant/binary_sensor/kspcam_cam-01_online/config":  "binary_sensor",
		"homeassistant/binary_sensor/kspcam_cam-01_motion/config":  "binary_sensor",
		"homeassistant/binary_sensor/kspcam_cam-01_person/config":  "binary_sensor",
		"homeassistant/binary_sensor/kspcam_cam-01_vehicle/config": "binary_sensor",
		"homeassistant/binary_sensor/kspcam_cam-01_fire/config":    "binary_sensor",
		"homeassistant/binary_sensor/kspcam_cam-01_smoke/config":   "binary_sensor",
		"homeassistant/binary_sensor/kspcam_cam-01_fall/config":    "binary_sensor",
		"homeassistant/sensor/kspcam_cam-01_lpr/config":            "sensor",
	}

	seen := make(map[string]bool)
	for _, msg := range msgs {
		seen[msg.Topic] = true
		raw := string(msg.Payload)
		if strings.Contains(raw, testCamCred) {
			t.Fatalf("camera credential leaked into HA discovery payload on %s!", msg.Topic)
		}
		var payload HADiscoveryPayload
		if err := json.Unmarshal(msg.Payload, &payload); err != nil {
			t.Fatalf("unmarshal payload for %s: %v", msg.Topic, err)
		}
		if payload.AvailabilityTopic != "kspcam/inut_204_36/status" {
			t.Fatalf("unexpected availability_topic %q", payload.AvailabilityTopic)
		}
		if payload.PayloadAvailable != "online" || payload.PayloadNotAvailable != "offline" {
			t.Fatalf("unexpected availability payloads: %+v", payload)
		}
		if len(payload.Device.Identifiers) == 0 || payload.Device.Name == "" || payload.Device.Manufacturer == "" {
			t.Fatalf("incomplete device metadata on %s: %+v", msg.Topic, payload.Device)
		}
		if msg.Metric == "lpr" && payload.ValueTemplate == "" {
			t.Fatalf("expected value_template on lpr sensor")
		}
	}

	for topic := range wantTopics {
		if !seen[topic] {
			t.Errorf("missing expected HA discovery topic %q", topic)
		}
	}
}

func TestBuildHADiscoveryMessages_200CameraCap(t *testing.T) {
	devices := make([]config.Device, 215)
	for i := 0; i < 215; i++ {
		devices[i] = config.Device{
			ID:     fmt.Sprintf("cam-%03d", i+1),
			Name:   fmt.Sprintf("Camera %03d", i+1),
			Vendor: config.VendorDahua,
			Host:   "192.168.1.10",
		}
	}

	msgs, report := BuildHADiscoveryMessages(config.HAExportConfig{}, "box01", "2.0.0", devices)
	if report.TotalCameras != 215 || report.PublishedDevices != MaxHADiscoveryCameras || report.SkippedCameras != 15 || !report.Truncated {
		t.Fatalf("expected 200 camera cap with 15 skipped, got %+v", report)
	}
	if len(msgs) != MaxHADiscoveryCameras*8 {
		t.Fatalf("expected %d topics (200*8), got %d", MaxHADiscoveryCameras*8, len(msgs))
	}
}

func TestPublishHADiscoveryWithPublisher_RetainedQoS1(t *testing.T) {
	devices := []config.Device{
		{ID: "cam-a", Name: "Cam A", Vendor: config.VendorUniview, Host: "10.0.0.2"},
	}
	var mu sync.Mutex
	var published []string
	report, err := PublishHADiscoveryWithPublisher(
		context.Background(),
		config.HAExportConfig{Enabled: true, DiscoveryPrefix: "homeassistant", BaseTopic: "kspcam"},
		"box-test",
		"2.0.0",
		devices,
		func(_ context.Context, topic string, payload []byte, qos byte, retain bool) error {
			if qos != 1 || !retain {
				t.Errorf("expected qos=1 retain=true on %s, got qos=%d retain=%v", topic, qos, retain)
			}
			if len(payload) == 0 {
				t.Errorf("empty payload on %s", topic)
			}
			mu.Lock()
			published = append(published, topic)
			mu.Unlock()
			return nil
		},
	)
	if err != nil {
		t.Fatalf("PublishHADiscoveryWithPublisher error: %v", err)
	}
	if !report.OK || report.TopicsCount != 8 || len(published) != 8 {
		t.Fatalf("expected 8 published topics, got report=%+v len=%d", report, len(published))
	}
}
