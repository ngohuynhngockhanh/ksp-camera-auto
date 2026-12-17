package mqttrelay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
)

const (
	// DefaultHADiscoveryPrefix is the standard Home Assistant MQTT discovery root.
	DefaultHADiscoveryPrefix = "homeassistant"
	// DefaultHABaseTopic is the default kspcam state/availability MQTT prefix for HA entities.
	DefaultHABaseTopic = "kspcam"
	// MaxHADiscoveryCameras caps discovery fan-out to protect broker and ARM box resources.
	MaxHADiscoveryCameras = 200
)

// HADiscoveryMetric defines one Home Assistant entity blueprint generated per camera.
type HADiscoveryMetric struct {
	Key         string // e.g. "online", "motion", "person", "vehicle", "fire", "smoke", "fall", "lpr"
	Component   string // "binary_sensor" or "sensor"
	Name        string
	DeviceClass string
	Icon        string
	StateSuffix string // event/state topic suffix
	OffDelaySec int
	ValueTpl    string
}

// DefaultHAMetrics returns the 8 canonical Home Assistant entity definitions per camera.
func DefaultHAMetrics() []HADiscoveryMetric {
	return []HADiscoveryMetric{
		{
			Key:         "online",
			Component:   "binary_sensor",
			Name:        "Online",
			DeviceClass: "connectivity",
			StateSuffix: "online",
		},
		{
			Key:         "motion",
			Component:   "binary_sensor",
			Name:        "Motion",
			DeviceClass: "motion",
			StateSuffix: "motion",
			OffDelaySec: 15,
		},
		{
			Key:         "person",
			Component:   "binary_sensor",
			Name:        "Person",
			DeviceClass: "occupancy",
			StateSuffix: "human",
			OffDelaySec: 15,
		},
		{
			Key:         "vehicle",
			Component:   "binary_sensor",
			Name:        "Vehicle",
			DeviceClass: "moving",
			StateSuffix: "vehicle",
			OffDelaySec: 15,
		},
		{
			Key:         "fire",
			Component:   "binary_sensor",
			Name:        "Fire",
			DeviceClass: "heat",
			StateSuffix: "fire",
			OffDelaySec: 30,
		},
		{
			Key:         "smoke",
			Component:   "binary_sensor",
			Name:        "Smoke",
			DeviceClass: "smoke",
			StateSuffix: "smoke",
			OffDelaySec: 30,
		},
		{
			Key:         "fall",
			Component:   "binary_sensor",
			Name:        "Fall Detected",
			DeviceClass: "safety",
			StateSuffix: "fall",
			OffDelaySec: 30,
		},
		{
			Key:         "lpr",
			Component:   "sensor",
			Name:        "License Plate",
			Icon:        "mdi:car-info",
			StateSuffix: "lpr",
			ValueTpl:    "{{ value_json.plate | default(value) }}",
		},
	}
}

// HADeviceMetadata describes the Home Assistant device block attached to each discovery entity.
type HADeviceMetadata struct {
	Identifiers  []string `json:"identifiers"`
	Name         string   `json:"name"`
	Manufacturer string   `json:"manufacturer"`
	Model        string   `json:"model"`
	SWVersion    string   `json:"sw_version,omitempty"`
	ViaDevice    string   `json:"via_device,omitempty"`
}

// HADiscoveryPayload is the JSON configuration published to Home Assistant discovery topics.
type HADiscoveryPayload struct {
	UniqueID            string           `json:"unique_id"`
	ObjectID            string           `json:"object_id"`
	Name                string           `json:"name"`
	StateTopic          string           `json:"state_topic"`
	AvailabilityTopic   string           `json:"availability_topic"`
	PayloadAvailable    string           `json:"payload_available"`
	PayloadNotAvailable string           `json:"payload_not_available"`
	DeviceClass         string           `json:"device_class,omitempty"`
	Icon                string           `json:"icon,omitempty"`
	PayloadOn           string           `json:"payload_on,omitempty"`
	PayloadOff          string           `json:"payload_off,omitempty"`
	OffDelay            int              `json:"off_delay,omitempty"`
	ValueTemplate       string           `json:"value_template,omitempty"`
	Device              HADeviceMetadata `json:"device"`
}

// HADiscoveryMessage pairs one retained discovery topic with its serialized JSON payload.
type HADiscoveryMessage struct {
	CameraID  string
	Metric    string
	Component string
	Topic     string
	Payload   []byte
}

// HADiscoveryReport summarizes a build or live publish of Home Assistant Auto-Discovery payloads.
type HADiscoveryReport struct {
	OK               bool      `json:"ok"`
	DiscoveryPrefix  string    `json:"discovery_prefix"`
	BaseTopic        string    `json:"base_topic"`
	BoxID            string    `json:"box_id"`
	ProfileID        string    `json:"profile_id,omitempty"`
	TotalCameras     int       `json:"total_cameras"`
	PublishedDevices int       `json:"published_devices"`
	SkippedCameras   int       `json:"skipped_cameras,omitempty"`
	Truncated        bool      `json:"truncated,omitempty"`
	TopicsCount      int       `json:"topics_count"`
	FailedTopics     int       `json:"failed_topics,omitempty"`
	SampleTopics     []string  `json:"sample_topics,omitempty"`
	PublishedAt      time.Time `json:"published_at,omitempty"`
}

func sanitizeHASlug(raw string) string {
	s := strings.ToLower(sanitizeClientSlug(raw))
	if s == "" {
		return "unknown"
	}
	return s
}

func haVendorManufacturer(v config.Vendor) string {
	switch v {
	case config.VendorDahua:
		return "Dahua / KBVision"
	case config.VendorHikvision:
		return "Hikvision"
	case config.VendorTiandy:
		return "Tiandy"
	case config.VendorRaysharp:
		return "Raysharp"
	case config.VendorXiongmai:
		return "Xiongmai"
	case config.VendorTVT:
		return "TVT"
	case config.VendorSeetong:
		return "Seetong"
	case config.VendorUniview:
		return "Uniview"
	case config.VendorTPLink:
		return "TP-Link"
	case config.VendorONVIF:
		return "ONVIF"
	default:
		return "iNut kspcam"
	}
}

// BuildHADiscoveryMessages constructs deterministic, sanitized Home Assistant
// MQTT Auto-Discovery messages for up to MaxHADiscoveryCameras (200) cameras.
// Topics strictly follow:
//
//	<prefix>/{binary_sensor,sensor}/kspcam_<cam>_<metric>/config
func BuildHADiscoveryMessages(haCfg config.HAExportConfig, boxID, version string, devices []config.Device) ([]HADiscoveryMessage, HADiscoveryReport) {
	prefix := sanitizeTopicPath(haCfg.DiscoveryPrefix)
	if prefix == "" {
		prefix = DefaultHADiscoveryPrefix
	}
	baseTopic := sanitizeTopicPath(haCfg.BaseTopic)
	if baseTopic == "" {
		baseTopic = DefaultHABaseTopic
	}
	boxSlug := sanitizeHASlug(boxID)
	if boxSlug == "unknown" {
		boxSlug = "kspcam_edge"
	}
	if strings.TrimSpace(version) == "" {
		version = "2.0.0"
	}

	sorted := append([]config.Device(nil), devices...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].ID < sorted[j].ID })

	totalCams := len(sorted)
	skipped := 0
	truncated := false
	if len(sorted) > MaxHADiscoveryCameras {
		skipped = len(sorted) - MaxHADiscoveryCameras
		sorted = sorted[:MaxHADiscoveryCameras]
		truncated = true
	}

	metrics := DefaultHAMetrics()
	availTopic := fmt.Sprintf("%s/%s/status", baseTopic, boxSlug)
	msgs := make([]HADiscoveryMessage, 0, len(sorted)*len(metrics))
	sampleTopics := make([]string, 0, 8)
	seenCamSlugs := make(map[string]int, len(sorted))

	for _, dev := range sorted {
		camSlug := sanitizeHASlug(dev.ID)
		if count := seenCamSlugs[camSlug]; count > 0 {
			camSlug = fmt.Sprintf("%s_%d", camSlug, count+1)
		}
		seenCamSlugs[sanitizeHASlug(dev.ID)]++

		camName := strings.TrimSpace(dev.Name)
		if camName == "" {
			camName = dev.ID
		}
		model := strings.TrimSpace(dev.Model)
		if model == "" {
			if dev.IsNVR {
				model = strings.ToUpper(string(dev.Vendor)) + " NVR"
			} else {
				model = strings.ToUpper(string(dev.Vendor)) + " IP Camera"
			}
		}

		haDevice := HADeviceMetadata{
			Identifiers:  []string{fmt.Sprintf("kspcam_%s_%s", boxSlug, camSlug)},
			Name:         camName,
			Manufacturer: haVendorManufacturer(dev.Vendor),
			Model:        strings.TrimSpace(model),
			SWVersion:    version,
			ViaDevice:    "kspcam_" + boxSlug,
		}

		for _, m := range metrics {
			objectID := fmt.Sprintf("kspcam_%s_%s", camSlug, m.Key)
			uniqueID := fmt.Sprintf("kspcam_%s_%s_%s", boxSlug, camSlug, m.Key)
			topic := fmt.Sprintf("%s/%s/%s/config", prefix, m.Component, objectID)
			if err := ValidateTopic(topic); err != nil {
				continue
			}

			stateTopic := fmt.Sprintf("%s/%s/%s/state/%s", baseTopic, boxSlug, camSlug, m.StateSuffix)
			payload := HADiscoveryPayload{
				UniqueID:            uniqueID,
				ObjectID:            objectID,
				Name:                m.Name,
				StateTopic:          stateTopic,
				AvailabilityTopic:   availTopic,
				PayloadAvailable:    "online",
				PayloadNotAvailable: "offline",
				DeviceClass:         m.DeviceClass,
				Icon:                m.Icon,
				ValueTemplate:       m.ValueTpl,
				Device:              haDevice,
			}
			if m.Component == "binary_sensor" {
				payload.PayloadOn = "ON"
				payload.PayloadOff = "OFF"
				if m.OffDelaySec > 0 {
					payload.OffDelay = m.OffDelaySec
				}
			}

			raw, err := json.Marshal(payload)
			if err != nil {
				continue
			}
			msgs = append(msgs, HADiscoveryMessage{
				CameraID:  dev.ID,
				Metric:    m.Key,
				Component: m.Component,
				Topic:     topic,
				Payload:   raw,
			})
			if len(sampleTopics) < 8 {
				sampleTopics = append(sampleTopics, topic)
			}
		}
	}

	report := HADiscoveryReport{
		OK:               true,
		DiscoveryPrefix:  prefix,
		BaseTopic:        baseTopic,
		BoxID:            boxSlug,
		TotalCameras:     totalCams,
		PublishedDevices: len(sorted),
		SkippedCameras:   skipped,
		Truncated:        truncated,
		TopicsCount:      len(msgs),
		SampleTopics:     sampleTopics,
	}
	return msgs, report
}

// HAPublishFunc publishes a single retained Home Assistant discovery message.
type HAPublishFunc func(ctx context.Context, topic string, payload []byte, qos byte, retain bool) error

// PublishHADiscoveryWithPublisher builds and publishes all Home Assistant
// discovery payloads via pubFn (QoS 1, retain=true).
func PublishHADiscoveryWithPublisher(
	ctx context.Context,
	haCfg config.HAExportConfig,
	boxID, version string,
	devices []config.Device,
	pubFn HAPublishFunc,
) (HADiscoveryReport, error) {
	if pubFn == nil {
		return HADiscoveryReport{}, errors.New("mqttrelay: nil HA discovery publisher")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	msgs, report := BuildHADiscoveryMessages(haCfg, boxID, version, devices)
	published := 0
	failed := 0
	var firstErr error
	for _, msg := range msgs {
		if ctx.Err() != nil {
			report.OK = false
			report.TopicsCount = published
			report.FailedTopics = len(msgs) - published
			return report, ctx.Err()
		}
		if err := pubFn(ctx, msg.Topic, msg.Payload, 1, true); err != nil {
			failed++
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		published++
	}
	report.TopicsCount = published
	report.FailedTopics = failed
	report.PublishedAt = time.Now().UTC()
	report.OK = failed == 0
	return report, firstErr
}

// PublishHADiscovery publishes Home Assistant MQTT Auto-Discovery configs for
// up to 200 cameras in the inventory onto profileID (or the first connected
// active MQTT Relay profile when profileID is empty).
func (m *Manager) PublishHADiscovery(ctx context.Context, profileID string, haCfg config.HAExportConfig) (HADiscoveryReport, error) {
	if m == nil {
		return HADiscoveryReport{}, errors.New("mqttrelay: manager is nil")
	}
	m.mu.RLock()
	boxID := m.effectiveBoxIDLocked()
	version := m.opts.Version
	deviceListFn := m.opts.DeviceList
	m.mu.RUnlock()

	var devices []config.Device
	if deviceListFn != nil {
		devices = deviceListFn()
	}

	targetProfile := strings.TrimSpace(profileID)
	if targetProfile == "" {
		for _, st := range m.Statuses() {
			if st.Enabled && st.Connected {
				targetProfile = st.ID
				break
			}
		}
		if targetProfile == "" {
			for _, st := range m.Statuses() {
				if st.Enabled {
					targetProfile = st.ID
					break
				}
			}
		}
	}
	if targetProfile == "" {
		return HADiscoveryReport{}, ErrProfileNotFound
	}

	report, err := PublishHADiscoveryWithPublisher(ctx, haCfg, boxID, version, devices, func(c context.Context, topic string, payload []byte, qos byte, retain bool) error {
		return m.PublishManual(c, targetProfile, topic, payload, qos, retain)
	})
	report.ProfileID = targetProfile
	return report, err
}
