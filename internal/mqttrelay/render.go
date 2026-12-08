package mqttrelay

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strconv"
	"strings"
	"text/template"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/eventbus"
)

// renderedEvent holds all MQTT publish artifacts rendered for one event.
type renderedEvent struct {
	Topic          string
	Payload        []byte
	ScalarTopic    string
	ScalarPayload  []byte
	SnapshotTopic  string
	SnapshotBinary []byte
}

// industrialFlatPayload is the compact 1-level JSON schema optimized for
// iNut Go Industrial, FUXA Pro, Node-RED, and SCADA consumers.
type industrialFlatPayload struct {
	Box         string `json:"box"`
	Site        string `json:"site,omitempty"`
	Camera      string `json:"camera"`
	DeviceID    string `json:"device_id"`
	Ch          int    `json:"ch"`
	Vendor      string `json:"vendor"`
	Type        string `json:"type"`
	State       string `json:"state"`
	Value       int    `json:"value"`
	Alarm       bool   `json:"alarm"`
	TS          int64  `json:"ts"`
	TSISO       string `json:"ts_iso"`
	Summary     string `json:"summary,omitempty"`
	SnapURL     string `json:"snap_url,omitempty"`
	SnapshotB64 string `json:"snapshot_b64,omitempty"`
}

// templateContext is passed into custom_template execution.
type templateContext struct {
	Event         eventbus.Event
	Device        *config.Device
	BoxID         string
	Site          string
	Camera        string
	CanonicalType string
	State         string
	Value         int
	Alarm         bool
	TS            int64
	TSISO         string
	SnapURL       string
	SnapshotB64   string
	Topic         string
}

// customTemplateFuncs is the strict allowlist of functions available in
// custom_template payloads.
var customTemplateFuncs = template.FuncMap{
	"lower": strings.ToLower,
	"upper": strings.ToUpper,
	"slug":  sanitizeTopicSegment,
	"json": func(v any) (string, error) {
		b, err := json.Marshal(v)
		if err != nil {
			return "", err
		}
		return string(b), nil
	},
	"unix": func(v any) int64 {
		switch t := v.(type) {
		case time.Time:
			if t.IsZero() {
				return 0
			}
			return t.Unix()
		case string:
			if parsed, err := time.Parse(time.RFC3339, strings.TrimSpace(t)); err == nil {
				return parsed.Unix()
			}
			if n, err := strconv.ParseInt(strings.TrimSpace(t), 10, 64); err == nil {
				return n
			}
			return 0
		case int64:
			return t
		case int:
			return int64(t)
		default:
			return 0
		}
	},
	"boolInt": func(v any) int {
		switch b := v.(type) {
		case bool:
			if b {
				return 1
			}
			return 0
		case string:
			if eventbus.NormalizeEventState(b) == eventbus.StateEnd {
				return 0
			}
			return 1
		case int:
			if b != 0 {
				return 1
			}
			return 0
		default:
			return 0
		}
	},
}

func parseCustomTemplate(raw string) (*template.Template, error) {
	return template.New("mqtt_payload").
		Funcs(customTemplateFuncs).
		Option("missingkey=zero").
		Parse(raw)
}

type limitedWriter struct {
	buf   bytes.Buffer
	limit int
	over  bool
}

func (lw *limitedWriter) Write(p []byte) (int, error) {
	if lw.buf.Len()+len(p) > lw.limit {
		lw.over = true
		return 0, fmt.Errorf("custom_template output exceeds %d bytes", lw.limit)
	}
	return lw.buf.Write(p)
}

// resolveEventTopic expands all supported topic template tokens and validates
// the final MQTT publish topic.
func resolveEventTopic(p config.MQTTProfile, boxID, site string, ev eventbus.Event, dev *config.Device, topicOverride string) (string, error) {
	tpl := strings.TrimSpace(topicOverride)
	if tpl == "" {
		tpl = strings.TrimSpace(p.TopicTemplate)
	}
	if tpl == "" {
		if p.Preset == "inut_industrial" {
			tpl = "{prefix}/{site}/{box_id}/{device_id}/{canonical_type}"
		} else {
			tpl = "{prefix}/{box_id}/{device_id}/ch{channel}/{event_type}"
		}
	}

	prefix := sanitizeTopicPath(p.TopicPrefix)
	if prefix == "" {
		if p.Preset == "inut_industrial" {
			prefix = "inut/cam"
		} else {
			prefix = "kspcam/events"
		}
	}

	siteSlug := sanitizeTopicSegment(site)
	if siteSlug == "" {
		siteSlug = "default"
	}

	effBox := strings.TrimSpace(boxID)
	if effBox == "" {
		effBox = strings.TrimSpace(ev.BoxID)
	}
	boxSlug := sanitizeTopicSegment(effBox)
	if boxSlug == "" {
		boxSlug = "edge"
	}

	devIDRaw := strings.TrimSpace(ev.DeviceID)
	if devIDRaw == "" && dev != nil {
		devIDRaw = dev.ID
	}
	if devIDRaw == "" {
		devIDRaw = strings.TrimSpace(ev.Host)
	}
	devIDSlug := sanitizeTopicSegment(devIDRaw)
	if devIDSlug == "" {
		devIDSlug = "unknown"
	}

	devNameRaw := strings.TrimSpace(ev.DeviceName)
	if devNameRaw == "" && dev != nil {
		devNameRaw = dev.Name
	}
	devNameSlug := sanitizeTopicSegment(devNameRaw)
	if devNameSlug == "" {
		devNameSlug = devIDSlug
	}

	vendorRaw := strings.TrimSpace(ev.Vendor)
	if vendorRaw == "" && dev != nil {
		vendorRaw = string(dev.Vendor)
	}
	vendorSlug := sanitizeTopicSegment(vendorRaw)
	if vendorSlug == "" {
		vendorSlug = "unknown"
	}

	hostRaw := strings.TrimSpace(ev.Host)
	if hostRaw == "" && dev != nil {
		hostRaw = dev.Host
	}
	hostSlug := sanitizeTopicSegment(hostRaw)
	if hostSlug == "" {
		hostSlug = "unknown"
	}

	chStr := strconv.Itoa(ev.Channel)
	chKeySlug := sanitizeTopicSegment(ev.ChannelKey)
	if chKeySlug == "" {
		chKeySlug = fmt.Sprintf("CH%d", ev.Channel)
	}

	evTypeSlug := sanitizeTopicSegment(ev.EventType)
	if evTypeSlug == "" {
		evTypeSlug = "unknown"
	}
	canonSlug := sanitizeTopicSegment(eventbus.NormalizeEventType(ev.EventType))
	if canonSlug == "" {
		canonSlug = "unknown"
	}
	subTypeSlug := sanitizeTopicSegment(ev.SubType)
	if subTypeSlug == "" {
		subTypeSlug = "none"
	}
	stateSlug := sanitizeTopicSegment(eventbus.NormalizeEventState(ev.State))
	if stateSlug == "" {
		stateSlug = eventbus.StatePulse
	}
	sourceSlug := sanitizeTopicSegment(ev.Source)
	if sourceSlug == "" {
		sourceSlug = "unknown"
	}

	replacer := strings.NewReplacer(
		"{prefix}", prefix,
		"{site}", siteSlug,
		"{box_id}", boxSlug,
		"{device_id}", devIDSlug,
		"{device_name}", devNameSlug,
		"{vendor}", vendorSlug,
		"{host}", hostSlug,
		"{channel}", chStr,
		"{channel_key}", chKeySlug,
		"{event_type}", evTypeSlug,
		"{canonical_type}", canonSlug,
		"{sub_type}", subTypeSlug,
		"{state}", stateSlug,
		"{source}", sourceSlug,
	)

	rendered := replacer.Replace(tpl)
	// Clean any empty/double slashes while preserving sanitized segments.
	parts := strings.Split(rendered, "/")
	clean := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		clean = append(clean, part)
	}
	topic := strings.Join(clean, "/")
	if err := ValidateTopic(topic); err != nil {
		return "", err
	}
	return topic, nil
}

// renderEvent builds the topic, primary payload, optional scalar /state topic,
// and optional separate_topic binary snapshot payload for an event.
func renderEvent(
	p config.MQTTProfile,
	compiledTpl *template.Template,
	boxID string,
	site string,
	ev eventbus.Event,
	dev *config.Device,
	snapBytes []byte,
	dec RouteDecision,
) (renderedEvent, error) {
	config.ApplyMQTTProfileDefaults(&p)

	topic, err := resolveEventTopic(p, boxID, site, ev, dev, dec.TopicOverride)
	if err != nil {
		return renderedEvent{}, err
	}

	preset := strings.ToLower(strings.TrimSpace(dec.PayloadPresetOverride))
	if preset == "" {
		preset = p.PayloadPreset
	}

	effBox := strings.TrimSpace(boxID)
	if effBox == "" {
		effBox = strings.TrimSpace(ev.BoxID)
	}
	if effBox == "" {
		effBox = "edge"
	}

	evTime := ev.ReceivedAt.UTC()
	if evTime.IsZero() && ev.Timestamp != "" {
		if parsed, pErr := time.Parse(time.RFC3339, ev.Timestamp); pErr == nil {
			evTime = parsed.UTC()
		}
	}
	if evTime.IsZero() {
		evTime = time.Now().UTC()
	}
	tsISO := ev.Timestamp
	if tsISO == "" {
		tsISO = evTime.Format(time.RFC3339)
	}

	canonType := eventbus.NormalizeEventType(ev.EventType)
	normState := eventbus.NormalizeEventState(ev.State)
	alarm := normState != eventbus.StateEnd
	val := 0
	if alarm {
		val = 1
	}

	cameraName := strings.TrimSpace(ev.DeviceName)
	if cameraName == "" && dev != nil {
		cameraName = strings.TrimSpace(dev.Name)
	}
	if cameraName == "" {
		cameraName = strings.TrimSpace(ev.DeviceID)
	}
	if cameraName == "" {
		cameraName = strings.TrimSpace(ev.Host)
	}

	vendor := strings.TrimSpace(ev.Vendor)
	if vendor == "" && dev != nil {
		vendor = string(dev.Vendor)
	}

	// Apply SnapshotPolicy rules.
	snapURL := strings.TrimSpace(ev.SnapshotURL)
	if snapURL != "" && p.PublicBaseURL != "" && strings.HasPrefix(snapURL, "/") {
		snapURL = strings.TrimRight(p.PublicBaseURL, "/") + snapURL
	}
	hasSnap := ev.HasSnapshot || len(snapBytes) > 0
	var snapB64 string
	var separateBinary []byte

	switch p.SnapshotPolicy {
	case "none":
		hasSnap = false
		snapURL = ""
		snapB64 = ""
	case "url_only":
		snapB64 = ""
	case "thumbnail_b64":
		maxBytes := p.MaxSnapshotKB * 1024
		if len(snapBytes) > 0 && len(snapBytes) <= maxBytes {
			snapB64 = base64.StdEncoding.EncodeToString(snapBytes)
			hasSnap = true
		} else if len(snapBytes) == 0 && ev.SnapshotB64 != "" {
			// Check decoded size estimate (3/4 of base64 len) against cap.
			if (len(ev.SnapshotB64)*3)/4 <= maxBytes {
				snapB64 = ev.SnapshotB64
				hasSnap = true
			}
		}
	case "separate_topic":
		snapB64 = ""
		if len(snapBytes) > 0 {
			separateBinary = snapBytes
		}
	}

	var payload []byte
	switch preset {
	case "industrial_flat":
		flat := industrialFlatPayload{
			Box:         effBox,
			Site:        strings.TrimSpace(site),
			Camera:      cameraName,
			DeviceID:    ev.DeviceID,
			Ch:          ev.Channel,
			Vendor:      vendor,
			Type:        canonType,
			State:       normState,
			Value:       val,
			Alarm:       alarm,
			TS:          evTime.Unix(),
			TSISO:       tsISO,
			Summary:     ev.Summary,
			SnapURL:     snapURL,
			SnapshotB64: snapB64,
		}
		payload, err = json.Marshal(flat)
		if err != nil {
			return renderedEvent{}, fmt.Errorf("marshal industrial_flat: %w", err)
		}

	case "custom_template":
		tpl := compiledTpl
		if tpl == nil {
			if strings.TrimSpace(p.CustomTemplate) == "" {
				return renderedEvent{}, errors.New("custom_template is empty")
			}
			tpl, err = parseCustomTemplate(p.CustomTemplate)
			if err != nil {
				return renderedEvent{}, fmt.Errorf("parse custom_template: %w", err)
			}
		}
		sanitizedEv := prepareKspcamV2Event(ev, effBox, tsISO, evTime, hasSnap, snapURL, snapB64)
		data := templateContext{
			Event:         sanitizedEv,
			Device:        dev,
			BoxID:         effBox,
			Site:          strings.TrimSpace(site),
			Camera:        cameraName,
			CanonicalType: canonType,
			State:         normState,
			Value:         val,
			Alarm:         alarm,
			TS:            evTime.Unix(),
			TSISO:         tsISO,
			SnapURL:       snapURL,
			SnapshotB64:   snapB64,
			Topic:         topic,
		}
		lw := &limitedWriter{limit: MaxCustomTemplateBytes}
		if err := tpl.Execute(lw, data); err != nil {
			return renderedEvent{}, fmt.Errorf("execute custom_template: %w", err)
		}
		payload = bytes.TrimSpace(lw.buf.Bytes())

	default: // "kspcam_v2"
		outEv := prepareKspcamV2Event(ev, effBox, tsISO, evTime, hasSnap, snapURL, snapB64)
		payload, err = json.Marshal(outEv)
		if err != nil {
			return renderedEvent{}, fmt.Errorf("marshal kspcam_v2: %w", err)
		}
	}

	out := renderedEvent{
		Topic:   topic,
		Payload: payload,
	}

	if p.EmitScalarState {
		scalarTopic := topic + "/state"
		if err := ValidateTopic(scalarTopic); err == nil {
			out.ScalarTopic = scalarTopic
			if alarm {
				out.ScalarPayload = []byte("1")
			} else {
				out.ScalarPayload = []byte("0")
			}
		}
	}

	if len(separateBinary) > 0 {
		snapTopic := topic + "/snapshot"
		if err := ValidateTopic(snapTopic); err == nil {
			out.SnapshotTopic = snapTopic
			out.SnapshotBinary = separateBinary
		}
	}

	return out, nil
}

func prepareKspcamV2Event(ev eventbus.Event, boxID, tsISO string, evTime time.Time, hasSnap bool, snapURL, snapB64 string) eventbus.Event {
	out := ev
	out.BoxID = boxID
	if out.Timestamp == "" {
		out.Timestamp = tsISO
	}
	if out.ReceivedAt.IsZero() {
		out.ReceivedAt = evTime
	}
	out.SnapshotBytes = nil
	out.BackgroundB64 = ""
	out.HasSnapshot = hasSnap
	out.SnapshotURL = snapURL
	out.SnapshotB64 = snapB64
	if len(out.Metadata) > 0 {
		out.Metadata = capMetadataMap(out.Metadata, MaxMetadataBytes)
	}
	return out
}

func capMetadataMap(m map[string]any, maxBytes int) map[string]any {
	b, err := json.Marshal(m)
	if err == nil && len(b) <= maxBytes {
		return m
	}
	// Preserve as many scalar entries as fit within maxBytes.
	trimmed := make(map[string]any)
	used := 2 // "{}"
	for k, v := range m {
		entry, err := json.Marshal(map[string]any{k: v})
		if err != nil {
			continue
		}
		if used+len(entry) > maxBytes-32 {
			trimmed["_truncated"] = true
			break
		}
		trimmed[k] = v
		used += len(entry)
	}
	return trimmed
}

func expandBaseTopicTokens(tpl, prefix, site, boxID string) string {
	p := sanitizeTopicPath(prefix)
	if p == "" {
		p = "inut/cam"
	}
	s := sanitizeTopicSegment(site)
	if s == "" {
		s = "default"
	}
	b := sanitizeTopicSegment(boxID)
	if b == "" {
		b = "edge"
	}
	replacer := strings.NewReplacer(
		"{prefix}", p,
		"{site}", s,
		"{box_id}", b,
	)
	raw := replacer.Replace(tpl)
	parts := strings.Split(raw, "/")
	clean := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part != "" {
			clean = append(clean, part)
		}
	}
	return strings.Join(clean, "/")
}

func resolveStatusTopic(p config.MQTTProfile, boxID, site string) string {
	if strings.TrimSpace(p.StatusTopic) != "" {
		t := expandBaseTopicTokens(p.StatusTopic, p.TopicPrefix, site, boxID)
		if ValidateTopic(t) == nil {
			return t
		}
	}
	if strings.TrimSpace(site) != "" {
		return expandBaseTopicTokens("{prefix}/{site}/{box_id}/status", p.TopicPrefix, site, boxID)
	}
	return expandBaseTopicTokens("{prefix}/{box_id}/status", p.TopicPrefix, site, boxID)
}

func resolveHeartbeatTopic(p config.MQTTProfile, boxID, site string) string {
	st := resolveStatusTopic(p, boxID, site)
	parent := path.Dir(st)
	if parent == "." || parent == "/" || parent == "" {
		return st + "/heartbeat"
	}
	return parent + "/heartbeat"
}

func resolveInventoryTopic(p config.MQTTProfile, boxID, site string) string {
	if strings.TrimSpace(site) != "" {
		return expandBaseTopicTokens("{prefix}/{site}/{box_id}/inventory", p.TopicPrefix, site, boxID)
	}
	return expandBaseTopicTokens("{prefix}/{box_id}/inventory", p.TopicPrefix, site, boxID)
}

func resolveCommandPrefix(p config.MQTTProfile, boxID, site string) string {
	if strings.TrimSpace(p.Commands.TopicPrefix) != "" {
		t := expandBaseTopicTokens(p.Commands.TopicPrefix, p.TopicPrefix, site, boxID)
		if ValidateTopic(t) == nil {
			return t
		}
	}
	if strings.TrimSpace(site) != "" {
		return expandBaseTopicTokens("{prefix}/{site}/{box_id}/cmd", p.TopicPrefix, site, boxID)
	}
	return expandBaseTopicTokens("{prefix}/{box_id}/cmd", p.TopicPrefix, site, boxID)
}
