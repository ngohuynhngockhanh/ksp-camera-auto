// Package mqttrelay implements a multi-broker MQTT v3.1.1 Message-Relay Station
// for kspcam, supporting independent per-broker workers, 4 authentication modes
// (none, standard, client_id_prefix, dc_otp), TLS/WebSocket/Proxy transports,
// smart routing with cooldown & rate limits, payload presets & scalar FUXA
// state sub-topics, wear-safe 2-tier Store-and-Forward spooling, LWT/Birth/
// Heartbeat/Inventory discovery, and an opt-in 2-way Command Bridge.
package mqttrelay

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
)

const (
	// MaxTopicBytes is the maximum permitted MQTT publish topic length.
	MaxTopicBytes = 256
	// MaxCustomTemplateBytes caps custom_template rendered output size.
	MaxCustomTemplateBytes = 8 * 1024
	// MaxManualPublishBytes caps PublishManual payload size (64 KB).
	MaxManualPublishBytes = 64 * 1024
	// MaxMetadataBytes caps Event.Metadata serialized size in kspcam_v2 payloads.
	MaxMetadataBytes = 2 * 1024
	// WANPayloadWarnBytes triggers a WAN/FRPC bandwidth warning in PreviewEvent.
	WANPayloadWarnBytes = 2048

	recentMessagesCap = 30
	commandAuditCap   = 50
	legacyProfileID   = "legacy-default"
)

// Profile runtime state constants.
const (
	StateDisabled     = "disabled"
	StateConnecting   = "connecting"
	StateConnected    = "connected"
	StateReconnecting = "reconnecting"
	StateError        = "error"
	StateStopped      = "stopped"
)

// TelemetrySnapshot holds box-level metrics published in periodic heartbeats
// and used by the built-in "status" command action.
type TelemetrySnapshot struct {
	CamerasTotal        int     `json:"cameras_total"`
	CollectorsConnected int     `json:"collectors_connected"`
	CollectorsTotal     int     `json:"collectors_total"`
	RSSMB               float64 `json:"rss_mb"`
	RAMPct              float64 `json:"ram_pct,omitempty"`
	TempC               float64 `json:"temp_c,omitempty"`
	UptimeSec           int64   `json:"uptime_sec"`
	EventsTotal         int64   `json:"events_total"`
}

// CommandRequest describes a validated inbound command received by the Phase 3
// opt-in 2-way Command Bridge.
type CommandRequest struct {
	ProfileID string         `json:"profile_id"`
	RequestID string         `json:"request_id"`
	Action    string         `json:"action"`
	DeviceID  string         `json:"device_id,omitempty"`
	Channel   int            `json:"channel,omitempty"`
	Params    map[string]any `json:"params,omitempty"`
	Timestamp time.Time      `json:"timestamp"`
}

// CommandResult holds the structured result returned by CommandHandler and
// serialized into the command ACK topic.
type CommandResult struct {
	Data          any    `json:"data,omitempty"`
	Message       string `json:"message,omitempty"`
	SnapshotBytes []byte `json:"-"` // Optional raw JPEG for "snapshot" action -> <cmd_prefix>/snapshot/<device_id>
}

// CommandHandler executes an authorized inbound MQTT command.
type CommandHandler func(ctx context.Context, req CommandRequest) (CommandResult, error)

// ProxyDialerFunc builds a net.DialContext function for a profile's UseProxy mode.
type ProxyDialerFunc func(proxyMode string) func(ctx context.Context, network, addr string) (net.Conn, error)

// Options configures a Manager instance.
type Options struct {
	BoxID             string
	Version           string
	DeviceLookup      func(id string) (config.Device, bool)
	DeviceList        func() []config.Device
	TelemetryProvider func() TelemetrySnapshot
	CommandHandler    CommandHandler
	ProxyDialer       ProxyDialerFunc
}

// ProfileStatus summarizes live runtime health and counters for one broker profile.
type ProfileStatus struct {
	ID               string    `json:"id"`
	Name             string    `json:"name,omitempty"`
	Enabled          bool      `json:"enabled"`
	Virtual          bool      `json:"virtual,omitempty"`
	BrokerURL        string    `json:"broker_url,omitempty"`
	AuthMode         string    `json:"auth_mode,omitempty"`
	ClientIDMasked   string    `json:"client_id_masked,omitempty"`
	State            string    `json:"state"`
	Connected        bool      `json:"connected"`
	ConnectedSince   time.Time `json:"connected_since,omitempty"`
	RTTMS            int64     `json:"rtt_ms"`
	SentTotal        int64     `json:"sent_total"`
	FailedTotal      int64     `json:"failed_total"`
	DroppedTotal     int64     `json:"dropped_total"`
	QueuedRAM        int       `json:"queued_ram"`
	QueuedDisk       int       `json:"queued_disk"`
	Reconnects       int64     `json:"reconnects"`
	LastPubAt        time.Time `json:"last_pub_at,omitempty"`
	LastPubTopic     string    `json:"last_pub_topic,omitempty"`
	LastError        string    `json:"last_error,omitempty"`
	CommandsExecuted int64     `json:"commands_executed"`
	LastCmdAt        time.Time `json:"last_cmd_at,omitempty"`
}

// RecentMessage captures one recent publish attempt in a profile's 30-entry ring.
type RecentMessage struct {
	ProfileID string    `json:"profile_id,omitempty"`
	TS        time.Time `json:"ts"`
	Topic     string    `json:"topic"`
	Payload   string    `json:"payload"`
	Bytes     int       `json:"bytes"`
	QoS       byte      `json:"qos"`
	Retain    bool      `json:"retain"`
	LatencyMS int64     `json:"latency_ms"`
	OK        bool      `json:"ok"`
	Error     string    `json:"error,omitempty"`
}

// CommandAuditEntry records one inbound command decision/execution in a 50-entry ring.
type CommandAuditEntry struct {
	ProfileID string    `json:"profile_id,omitempty"`
	TS        time.Time `json:"ts"`
	RequestID string    `json:"request_id,omitempty"`
	Action    string    `json:"action"`
	DeviceID  string    `json:"device_id,omitempty"`
	Channel   int       `json:"channel,omitempty"`
	Topic     string    `json:"topic,omitempty"`
	OK        bool      `json:"ok"`
	Error     string    `json:"error,omitempty"`
	LatencyMS int64     `json:"latency_ms"`
}

// TestResult is returned by Manager.TestProfile for single-shot broker diagnostics.
type TestResult struct {
	OK                     bool   `json:"ok"`
	ConnectMS              int64  `json:"connect_ms"`
	PublishMS              int64  `json:"publish_ms"`
	ResolvedClientIDMasked string `json:"resolved_client_id_masked"`
	ResolvedTopic          string `json:"resolved_topic"`
	ScalarTopic            string `json:"scalar_topic,omitempty"`
	PayloadPreview         string `json:"payload_preview"`
	PayloadBytes           int    `json:"payload_bytes"`
	Error                  string `json:"error,omitempty"`
}

// PreviewResult is returned by Manager.PreviewEvent for zero-I/O dry-run inspection.
type PreviewResult struct {
	Matched      bool   `json:"matched"`
	RuleName     string `json:"rule_name,omitempty"`
	Topic        string `json:"topic,omitempty"`
	ScalarTopic  string `json:"scalar_topic,omitempty"`
	Payload      string `json:"payload,omitempty"`
	PayloadBytes int    `json:"payload_bytes"`
	Warning      string `json:"warning,omitempty"`
}

// Sentinel errors returned by runtime control methods.
var (
	ErrProfileNotFound  = errors.New("mqttrelay: profile not found")
	ErrProfileDisabled  = errors.New("mqttrelay: profile is disabled or not running")
	ErrNotConnected     = errors.New("mqttrelay: profile is not connected")
	ErrInvalidTopic     = errors.New("mqttrelay: invalid MQTT publish topic")
	ErrPayloadTooLarge  = errors.New("mqttrelay: payload exceeds maximum allowed size")
	ErrInvalidQoS       = errors.New("mqttrelay: QoS must be 0 or 1")
	ErrInvalidBrokerURL = errors.New("mqttrelay: invalid broker_url")
)

// sanitizeTopicSegment preserves [a-zA-Z0-9_.-] and maps all other characters
// (including '/', '+', '#', NUL, spaces) to '_'.
func sanitizeTopicSegment(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	var out strings.Builder
	out.Grow(len(s))
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' || r == '.' {
			out.WriteRune(r)
		} else {
			out.WriteByte('_')
		}
	}
	return out.String()
}

// sanitizeClientSlug produces an identifier slug restricted to [a-zA-Z0-9_-].
func sanitizeClientSlug(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	var out strings.Builder
	out.Grow(len(s))
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			out.WriteRune(r)
		} else {
			out.WriteByte('_')
		}
	}
	return strings.Trim(out.String(), "_")
}

// sanitizeTopicPath sanitizes a slash-delimited topic prefix/path while keeping
// non-empty segments safe (no '+', '#', NUL, or whitespace).
func sanitizeTopicPath(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	parts := strings.Split(s, "/")
	clean := make([]string, 0, len(parts))
	for _, part := range parts {
		seg := sanitizeTopicSegment(part)
		if seg != "" {
			clean = append(clean, seg)
		}
	}
	return strings.Join(clean, "/")
}

// ValidateTopic checks that topic is non-empty, <= 256 bytes, and contains no
// MQTT wildcards ('+', '#') or NUL/control bytes.
func ValidateTopic(topic string) error {
	if topic == "" {
		return fmt.Errorf("%w: empty topic", ErrInvalidTopic)
	}
	if len(topic) > MaxTopicBytes {
		return fmt.Errorf("%w: length %d exceeds %d bytes", ErrInvalidTopic, len(topic), MaxTopicBytes)
	}
	for i := 0; i < len(topic); i++ {
		c := topic[i]
		if c == '+' || c == '#' || c == 0 || c == '\r' || c == '\n' {
			return fmt.Errorf("%w: contains forbidden character %q", ErrInvalidTopic, c)
		}
	}
	return nil
}

// decryptSecret decrypts an "enc:"-prefixed secret via config.Decrypt without
// ever logging the plaintext value. Plaintext values are returned trimmed.
func decryptSecret(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if !strings.HasPrefix(s, "enc:") {
		return s
	}
	pt, err := config.Decrypt(s)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(pt)
}

// redactSecrets strips any secret values from error or status strings so
// credentials never leak to API responses, logs, or audit rings.
func redactSecrets(msg string, secrets ...string) string {
	if msg == "" {
		return ""
	}
	out := msg
	for _, sec := range secrets {
		if len(sec) >= 3 && strings.Contains(out, sec) {
			out = strings.ReplaceAll(out, sec, "***")
		}
	}
	return out
}

// profileSecrets extracts decrypted secret strings for redaction.
func profileSecrets(p config.MQTTProfile) []string {
	var out []string
	for _, raw := range []string{p.ClientIDPrefix, p.Password, p.APISecret, p.Commands.HMACSecret} {
		if s := decryptSecret(raw); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// ValidateProfile checks that a profile has a valid broker URL, auth fields,
// topic template, and custom template syntax before saving or connecting.
func ValidateProfile(p config.MQTTProfile) error {
	config.ApplyMQTTProfileDefaults(&p)
	if p.ID == "" {
		return errors.New("mqttrelay: profile id is required")
	}
	if _, _, err := normalizeBrokerURL(p.BrokerURL); err != nil {
		return err
	}
	switch p.AuthMode {
	case "none", "standard":
	case "client_id_prefix":
		pref := decryptSecret(p.ClientIDPrefix)
		if pref == "" {
			return errors.New("mqttrelay: client_id_prefix is required when auth_mode is client_id_prefix")
		}
		if len(pref) >= 120 {
			return errors.New("mqttrelay: client_id_prefix is too long (must leave room for suffix within 128 chars)")
		}
	case "dc_otp":
		if strings.TrimSpace(p.StationName) == "" {
			return errors.New("mqttrelay: station_name is required when auth_mode is dc_otp")
		}
		if decryptSecret(p.APISecret) == "" {
			return errors.New("mqttrelay: api_secret is required when auth_mode is dc_otp")
		}
	default:
		return fmt.Errorf("mqttrelay: unsupported auth_mode %q", p.AuthMode)
	}
	if p.PayloadPreset == "custom_template" {
		if strings.TrimSpace(p.CustomTemplate) == "" {
			return errors.New("mqttrelay: custom_template is required when payload_preset is custom_template")
		}
		if _, err := parseCustomTemplate(p.CustomTemplate); err != nil {
			return fmt.Errorf("mqttrelay: invalid custom_template: %w", err)
		}
	}
	if strings.ContainsAny(p.TopicTemplate, "+#\x00") {
		return fmt.Errorf("%w: topic_template contains wildcards", ErrInvalidTopic)
	}
	return nil
}
