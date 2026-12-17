// Package config loads and persists the tool's runtime configuration and the
// camera inventory. Configuration is YAML; every field has a safe default so a
// missing or partial file still yields a working setup.
package config

import (
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/proxy"
)

// Vendor identifies a supported camera family.
type Vendor string

const (
	VendorHikvision Vendor = "hikvision"
	VendorDahua     Vendor = "dahua"    // covers KBVision (Dahua OEM)
	VendorTiandy    Vendor = "tiandy"   // Tiandy IPC & NVR (Dual-Auth HTTP :80/:8081 Digest + SessionCheck/Logon + ONVIF + RTSP)
	VendorRaysharp  Vendor = "raysharp" // Raysharp / Advantech NVR & AI IP Camera (HTTP JSON API V1.0)
	VendorXiongmai  Vendor = "xiongmai" // Xiongmai / XMEye / iCSee / Vitacam / Sofia (TCP 34567 + HTTP CGI 80)
	VendorTVT       Vendor = "tvt"      // TVT Digital / Secuvision / Speco NVMS-9000 & ONVIF Profile S/G (HTTP 80 + RTSP 554)
	VendorSeetong   Vendor = "seetong"  // Seetong / Topsee (TpseeCAM) IPC (TCP 8091 XML + UDP 3001 + RTSP 554)
	VendorUniview   Vendor = "uniview"  // Uniview / Uniarch IPC & NVR (LAPI V1.0 HTTP/HTTPS + Digest + RTSP)
	VendorTPLink    Vendor = "tplink"   // TP-Link VIGI & Tapo IPC/NVR (HTTPS :443 stok JSON-RPC + ONVIF :2020 + UDP 20002)
	VendorONVIF     Vendor = "onvif"    // Generic ONVIF Profile S/T/G (HeroSpeed/Longse, Vantech, Questek, Hanwha, Axis, Bosch, OEM)
)

// AllVendors returns all supported canonical vendor identifiers.
func AllVendors() []Vendor {
	return []Vendor{
		VendorDahua,
		VendorHikvision,
		VendorTiandy,
		VendorRaysharp,
		VendorXiongmai,
		VendorTVT,
		VendorSeetong,
		VendorUniview,
		VendorTPLink,
		VendorONVIF,
	}
}

// IsValidVendor reports whether v is one of the 10 supported canonical vendors.
func IsValidVendor(v Vendor) bool {
	switch v {
	case VendorDahua, VendorHikvision, VendorTiandy, VendorRaysharp,
		VendorXiongmai, VendorTVT, VendorSeetong, VendorUniview,
		VendorTPLink, VendorONVIF:
		return true
	default:
		return false
	}
}

// NormalizeVendor maps canonical vendor names and common OEM/discovery aliases
// onto one of the 10 canonical Vendor values.
func NormalizeVendor(raw string) (Vendor, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "dahua", "kbvision", "lechange", "imou", "lc":
		return VendorDahua, true
	case "hikvision", "hik", "ezviz", "hilook":
		return VendorHikvision, true
	case "tiandy":
		return VendorTiandy, true
	case "raysharp", "advantech", "lorex", "swann", "rs":
		return VendorRaysharp, true
	case "xiongmai", "xmeye", "icsee", "xm", "vitacam", "jftech", "sofia":
		return VendorXiongmai, true
	case "tvt", "nvms", "nvms-9000", "secuvision", "speco":
		return VendorTVT, true
	case "seetong", "topsee", "tpsee", "anjvision", "anjoy":
		return VendorSeetong, true
	case "uniview", "unv", "uniarch", "ezview", "lapi":
		return VendorUniview, true
	case "tplink", "tp-link", "tapo", "vigi":
		return VendorTPLink, true
	case "onvif", "herospeed", "longse", "vantech", "questek", "hanwha", "wisenet", "axis", "bosch", "yoosee", "v380":
		return VendorONVIF, true
	default:
		return "", false
	}
}

// DefaultPortForVendor returns the configured control port for v, falling back
// to built-in defaults whenever the matching Defaults field is zero.
func (d Defaults) DefaultPortForVendor(v Vendor) int {
	builtIn := Default().Defaults
	switch v {
	case VendorDahua:
		if d.DahuaPort > 0 {
			return d.DahuaPort
		}
		return builtIn.DahuaPort
	case VendorHikvision:
		if d.HikvisionPort > 0 {
			return d.HikvisionPort
		}
		return builtIn.HikvisionPort
	case VendorTiandy:
		if d.TiandyPort > 0 {
			return d.TiandyPort
		}
		return builtIn.TiandyPort
	case VendorRaysharp:
		if d.RaysharpPort > 0 {
			return d.RaysharpPort
		}
		return builtIn.RaysharpPort
	case VendorXiongmai:
		if d.XiongmaiPort > 0 {
			return d.XiongmaiPort
		}
		return builtIn.XiongmaiPort
	case VendorTVT:
		if d.TVTPort > 0 {
			return d.TVTPort
		}
		return builtIn.TVTPort
	case VendorSeetong:
		if d.SeetongPort > 0 {
			return d.SeetongPort
		}
		return builtIn.SeetongPort
	case VendorUniview:
		if d.UniviewPort > 0 {
			return d.UniviewPort
		}
		return builtIn.UniviewPort
	case VendorTPLink:
		if d.TPLinkPort > 0 {
			return d.TPLinkPort
		}
		return builtIn.TPLinkPort
	case VendorONVIF:
		if d.ONVIFPort > 0 {
			return d.ONVIFPort
		}
		return builtIn.ONVIFPort
	default:
		if d.HikvisionPort > 0 {
			return d.HikvisionPort
		}
		return builtIn.HikvisionPort
	}
}

// DefaultPortForVendor resolves the default control port for v using optional
// Defaults overrides (or built-in defaults when omitted).
func DefaultPortForVendor(v Vendor, overrides ...Defaults) int {
	var d Defaults
	if len(overrides) > 0 {
		d = overrides[0]
	}
	return d.DefaultPortForVendor(v)
}

// Server holds web UI listener + login settings.
type Server struct {
	Addr     string `yaml:"addr"`
	Username string `yaml:"username"`
	Password string `yaml:"password"`
	// PasswordHash, if set, is a bcrypt hash checked instead of Password
	// (generate with `kspcam --hash-password <pw>`).
	PasswordHash string `yaml:"password_hash"`
	// Viewer is a read-only login that may only use the "Xem lại" review view
	// (list/play/download recordings). Defaults to viewer/inut12345 when unset.
	ViewerUsername string `yaml:"viewer_username"`
	ViewerPassword string `yaml:"viewer_password"`
	// LoginMaxAttempts is how many consecutive failed logins from one IP
	// trigger a lockout.
	LoginMaxAttempts int `yaml:"login_max_attempts"`
	// LoginLockoutMinutes is how long a locked-out IP is blocked for, reset
	// on every further failed attempt while still locked (sliding window).
	LoginLockoutMinutes int `yaml:"login_lockout_minutes"`
}

// Defaults are applied to camera entries that omit a field.
type Defaults struct {
	HikvisionPort int `yaml:"hikvision_port"`
	DahuaPort     int `yaml:"dahua_port"`
	// TiandyPort is the primary HTTP control port stored for a Tiandy device
	// (default 80; legacy inventories storing 554 auto-resolve to :80 -> :8081
	// inside tiandy.NewWithPort).
	TiandyPort   int    `yaml:"tiandy_port"`
	RaysharpPort int    `yaml:"raysharp_port"`
	XiongmaiPort int    `yaml:"xiongmai_port"`
	TVTPort      int    `yaml:"tvt_port"`
	SeetongPort  int    `yaml:"seetong_port"`
	UniviewPort  int    `yaml:"uniview_port"`
	TPLinkPort   int    `yaml:"tplink_port"`
	ONVIFPort    int    `yaml:"onvif_port"`
	Username     string `yaml:"username"`
	Password     string `yaml:"password"`
	// TimeoutSeconds bounds one device operation; higher helps slow multi-channel
	// NVRs. The web UI can override it per request.
	TimeoutSeconds int `yaml:"timeout_seconds"`
	// NewPassword is the default when bulk-changing a camera's password.
	NewPassword string `yaml:"new_password"`
	// MaxReviewHours caps the length of a recording range the "Xem lại" view can
	// play/download (guards against absurdly long requests). Default 72.
	MaxReviewHours int `yaml:"max_review_hours"`
}

// ShinobiConfig holds connection parameters for the Shinobi NVR REST API.
type ShinobiConfig struct {
	Enabled  bool   `yaml:"enabled"`
	APIURL   string `yaml:"api_url"`   // Base URL e.g. "http://127.0.0.1:8080"
	APIKey   string `yaml:"api_key"`   // 30-character API key
	GroupKey string `yaml:"group_key"` // Shinobi Group Key (ke)
}

func (s *ShinobiConfig) UnmarshalYAML(value *yaml.Node) error {
	type rawShinobi ShinobiConfig
	var raw struct {
		rawShinobi `yaml:",inline"`
		URL        string `yaml:"url"`
		Key        string `yaml:"apiKey"`
		Group      string `yaml:"groupKey"`
	}
	if err := value.Decode(&raw); err != nil {
		return err
	}
	*s = ShinobiConfig(raw.rawShinobi)
	if s.APIURL == "" && raw.URL != "" {
		s.APIURL = raw.URL
	}
	if s.APIKey == "" && raw.Key != "" {
		s.APIKey = raw.Key
	}
	if s.GroupKey == "" && raw.Group != "" {
		s.GroupKey = raw.Group
	}
	return nil
}

// MCPConfig holds configuration for the embedded Model Context Protocol (MCP) server.
type MCPConfig struct {
	Enabled                      bool     `yaml:"enabled"`
	APIKey                       string   `yaml:"api_key"`
	AllowUnauthenticatedLoopback bool     `yaml:"allow_unauthenticated_loopback"`
	AllowedOrigins               []string `yaml:"allowed_origins,omitempty"`
}

// LiveHubConfig tunes concurrent upstream camera sessions in internal/livehub.
// Zero values preserve RAM-aware safe ARM defaults (4/8/12 main, 10/20/32 sub).
type LiveHubConfig struct {
	MaxStreams    int `yaml:"max_streams,omitempty" json:"max_streams,omitempty"`
	MaxSubStreams int `yaml:"max_sub_streams,omitempty" json:"max_sub_streams,omitempty"`
}

// VMSUplinkConfig controls the hardware-locked /api/vms/* feeder exposed to KSP VMS Desktop.
type VMSUplinkConfig struct {
	Enabled            bool   `yaml:"enabled" json:"enabled"`
	BoxID              string `yaml:"box_id,omitempty" json:"box_id,omitempty"`
	BoxName            string `yaml:"box_name,omitempty" json:"box_name,omitempty"`
	Ed25519KeyPath     string `yaml:"ed25519_key_path,omitempty" json:"ed25519_key_path,omitempty"`
	BoxCertPath        string `yaml:"box_cert_path,omitempty" json:"box_cert_path,omitempty"`
	PairingToken       string `yaml:"pairing_token,omitempty" json:"-"` // AES-256-GCM encrypted ("enc:") at rest
	RequireAttestation bool   `yaml:"require_attestation" json:"require_attestation"`
	SessionTTLHours    int    `yaml:"session_ttl_hours,omitempty" json:"session_ttl_hours,omitempty"`
}

// EventStoreConfig configures the persistent pure-Go SQLite WAL + Vietnamese FTS5 store.
type EventStoreConfig struct {
	Enabled       bool   `yaml:"enabled" json:"enabled"`
	DBPath        string `yaml:"db_path,omitempty" json:"db_path,omitempty"`
	RetentionDays int    `yaml:"retention_days,omitempty" json:"retention_days,omitempty"`
	MaxEvents     int    `yaml:"max_events,omitempty" json:"max_events,omitempty"`
	MaxAuditRows  int    `yaml:"max_audit_rows,omitempty" json:"max_audit_rows,omitempty"`
}

// TelegramBotConfig configures optional 2-way interactive Telegram Bot polling (/pair, /status, /snap, /arm, /disarm).
type TelegramBotConfig struct {
	Enabled         bool     `yaml:"enabled" json:"enabled"`
	Polling         bool     `yaml:"polling" json:"polling"`
	AllowedChatIDs  []string `yaml:"allowed_chat_ids,omitempty" json:"allowed_chat_ids,omitempty"`
	QuietHoursStart string   `yaml:"quiet_hours_start,omitempty" json:"quiet_hours_start,omitempty"`
	QuietHoursEnd   string   `yaml:"quiet_hours_end,omitempty" json:"quiet_hours_end,omitempty"`
}

// HAExportConfig configures Home Assistant MQTT Auto-Discovery export.
type HAExportConfig struct {
	Enabled         bool   `yaml:"enabled" json:"enabled"`
	DiscoveryPrefix string `yaml:"discovery_prefix,omitempty" json:"discovery_prefix,omitempty"`
	BaseTopic       string `yaml:"base_topic,omitempty" json:"base_topic,omitempty"`
}

// KioskConfig controls operator Kiosk auto-lock with PBKDF2-HMAC-SHA256 PIN verification.
type KioskConfig struct {
	Enabled         bool   `yaml:"enabled" json:"enabled"`
	PinHash         string `yaml:"pin_hash,omitempty" json:"-"`
	IdleLockMinutes int    `yaml:"idle_lock_minutes,omitempty" json:"idle_lock_minutes,omitempty"`
}

// UpdaterConfig configures Ed25519 + SHA-256 signed self-OTA updates.
type UpdaterConfig struct {
	Enabled              bool   `yaml:"enabled" json:"enabled"`
	ManifestURL          string `yaml:"manifest_url,omitempty" json:"manifest_url,omitempty"`
	Ed25519Pubkey        string `yaml:"ed25519_pubkey,omitempty" json:"ed25519_pubkey,omitempty"`
	Channel              string `yaml:"channel,omitempty" json:"channel,omitempty"`
	CheckIntervalMinutes int    `yaml:"check_interval_minutes,omitempty" json:"check_interval_minutes,omitempty"`
}

// TalkConfig controls pure-Go 2-way Audio PTT and multi-camera broadcast limits.
type TalkConfig struct {
	Enabled             bool `yaml:"enabled" json:"enabled"`
	MaxBroadcastTargets int  `yaml:"max_broadcast_targets,omitempty" json:"max_broadcast_targets,omitempty"`
}

// ForensicConfig controls 6-part Evidence .zip and 2x2 grid export behavior.
type ForensicConfig struct {
	AllowTranscodeWatermark bool `yaml:"allow_transcode_watermark" json:"allow_transcode_watermark"`
	MaxConcurrentJobs       int  `yaml:"max_concurrent_jobs,omitempty" json:"max_concurrent_jobs,omitempty"`
}

// IPRecoveryConfig controls background DHCP MAC/Serial auto-IP recovery for offline cameras.
type IPRecoveryConfig struct {
	Enabled         bool `yaml:"enabled" json:"enabled"`
	IntervalMinutes int  `yaml:"interval_minutes,omitempty" json:"interval_minutes,omitempty"`
	AutoApply       bool `yaml:"auto_apply" json:"auto_apply"`
}

// RedbidaConfig describes the local OTA-MQTT bridge used by the RedBida
// settings console. Node-RED remains a read-only survey target; writes travel
// through ota-mqtt's private MQTT topics.
type RedbidaConfig struct {
	Enabled        bool   `yaml:"enabled"`
	BrokerHost     string `yaml:"broker_host"`
	BrokerPort     int    `yaml:"broker_port"`
	ReadTopic      string `yaml:"read_topic"`
	ReadAckTopic   string `yaml:"read_ack_topic"`
	WriteTopic     string `yaml:"write_topic"`
	WriteAckTopic  string `yaml:"write_ack_topic"`
	KeyDir         string `yaml:"key_dir"`
	TimeoutSeconds int    `yaml:"timeout_seconds"`
	MaxBatchKeys   int    `yaml:"max_batch_keys"`
}

func (r *RedbidaConfig) UnmarshalYAML(value *yaml.Node) error {
	type rawRedbida RedbidaConfig
	var raw struct {
		rawRedbida `yaml:",inline"`
		Broker     string `yaml:"broker"`
		CatalogDir string `yaml:"catalog_dir"`
	}
	if err := value.Decode(&raw); err != nil {
		return err
	}
	*r = RedbidaConfig(raw.rawRedbida)
	if raw.Broker != "" {
		if host, portStr, err := net.SplitHostPort(raw.Broker); err == nil {
			r.BrokerHost = host
			if p, err := strconv.Atoi(portStr); err == nil && p > 0 {
				r.BrokerPort = p
			}
		} else {
			r.BrokerHost = raw.Broker
		}
	}
	if r.KeyDir == "" && raw.CatalogDir != "" {
		r.KeyDir = raw.CatalogDir
	}
	return nil
}

// AntiAConfig configures the Anti-A Guardian watchdog that locks cameras to H.265, Smart Codec and Audio AAC.
type AntiAConfig struct {
	Enabled          bool   `yaml:"enabled"`
	IntervalMinutes  int    `yaml:"interval_minutes"` // Default 30
	Mode             string `yaml:"mode"`             // "random" (default) or "full"
	BitrateKbps      int    `yaml:"bitrate_kbps"`     // Default 1280
	SmartCodec       *bool  `yaml:"smart_codec"`      // nil/true = require H.265+, false = allow/enforce SmartCodec disabled (fixed GOP)
	ResolutionWidth  int    `yaml:"resolution_width,omitempty"`
	ResolutionHeight int    `yaml:"resolution_height,omitempty"`
	FPS              int    `yaml:"fps,omitempty"`
	GOP              int    `yaml:"gop,omitempty"`
}

// EventsConfig configures the real-time AI/Alarm Event Bus (Multi-Vendor
// Collectors + Inbound Webhooks + Snapshot LRU + Bounded Async Sinks:
// SSE, MQTT, Hub, Telegram, Outbound Webhook, and internal Go hooks).
type EventsConfig struct {
	Enabled                bool     `yaml:"enabled"`
	BoxID                  string   `yaml:"box_id"`
	PollIntervalSeconds    int      `yaml:"poll_interval_seconds"`        // Default 2
	CooldownSeconds        int      `yaml:"cooldown_seconds,omitempty"`   // Default 5 (motion=5s, AI=2s)
	CaptureSnapshots       bool     `yaml:"capture_snapshots"`            // Default true
	MaxSnapshotCache       int      `yaml:"max_snapshot_cache,omitempty"` // Default 20 (hard cap 3 MiB)
	MQTTEnabled            bool     `yaml:"mqtt_enabled"`
	MQTTBrokerHost         string   `yaml:"mqtt_broker_host"`
	MQTTBrokerPort         int      `yaml:"mqtt_broker_port"`
	MQTTUsername           string   `yaml:"mqtt_username,omitempty"`
	MQTTPassword           string   `yaml:"mqtt_password,omitempty"`
	MQTTTopicPrefix        string   `yaml:"mqtt_topic_prefix"`     // Default "kspcam/events"
	MQTTIncludeSnapshot    bool     `yaml:"mqtt_include_snapshot"` // Include Base64 thumbnail in MQTT JSON
	HubPushEnabled         bool     `yaml:"hub_push_enabled"`
	HubURL                 string   `yaml:"hub_url,omitempty"`
	HubSecret              string   `yaml:"hub_secret,omitempty"`
	TelegramEnabled        bool     `yaml:"telegram_enabled,omitempty"`
	TelegramBotToken       string   `yaml:"telegram_bot_token,omitempty"` // Encrypted at rest via enc:
	TelegramChatID         string   `yaml:"telegram_chat_id,omitempty"`
	TelegramEventTypes     []string `yaml:"telegram_event_types,omitempty"`
	TelegramMinIntervalSec int      `yaml:"telegram_min_interval_sec,omitempty"` // Default 10
	TelegramIncludePhoto   bool     `yaml:"telegram_include_photo"`              // Default true
	WebhookEnabled         bool     `yaml:"webhook_enabled,omitempty"`
	WebhookURL             string   `yaml:"webhook_url,omitempty"`
	WebhookSecret          string   `yaml:"webhook_secret,omitempty"` // Encrypted at rest via enc:
	WebhookEventTypes      []string `yaml:"webhook_event_types,omitempty"`
	WebhookTimeoutSec      int      `yaml:"webhook_timeout_sec,omitempty"` // Default 5
	DisabledDevices        []string `yaml:"disabled_devices,omitempty"`    // Optional per-device opt-out list
	MaxRetainedEvents      int      `yaml:"max_retained_events"`           // Default 200
}

func (e *EventsConfig) UnmarshalYAML(value *yaml.Node) error {
	type rawEvents EventsConfig
	raw := rawEvents{
		Enabled:                true,
		PollIntervalSeconds:    2,
		CooldownSeconds:        5,
		CaptureSnapshots:       true,
		MaxSnapshotCache:       20,
		MQTTBrokerHost:         "127.0.0.1",
		MQTTBrokerPort:         12369,
		MQTTTopicPrefix:        "kspcam/events",
		TelegramMinIntervalSec: 10,
		TelegramIncludePhoto:   true,
		WebhookTimeoutSec:      5,
		MaxRetainedEvents:      200,
	}
	if err := value.Decode(&raw); err != nil {
		return err
	}
	*e = EventsConfig(raw)
	return nil
}

// BridgeConfig configures the internal NVR / Cam-SD Playback Bridge (:2028)
// consumed by go-shinobi-ksp (:8080) and redbida-go (:2023) via X-Kspcam-Key.
type BridgeConfig struct {
	Enabled        bool   `yaml:"enabled" json:"enabled"`
	APIKey         string `yaml:"api_key" json:"apiKey"`
	SpoolDir       string `yaml:"spool_dir" json:"spoolDir"`
	MaxSpoolMB     int    `yaml:"max_spool_mb" json:"maxSpoolMb"`
	ClipTTLSeconds int    `yaml:"clip_ttl_seconds" json:"clipTtlSeconds"`
	MaxPerNVR      int    `yaml:"max_per_nvr" json:"maxPerNvr"`
	MaxLiveStreams int    `yaml:"max_live_streams" json:"maxLiveStreams"`
}

func (b *BridgeConfig) UnmarshalYAML(value *yaml.Node) error {
	type rawBridge BridgeConfig
	raw := rawBridge{
		Enabled: true,
	}
	if err := value.Decode(&raw); err != nil {
		return err
	}
	*b = BridgeConfig(raw)
	return nil
}

// SchedulerConfig configures the periodic task scheduler for camera actions.
type SchedulerConfig struct {
	Enabled       bool   `yaml:"enabled" json:"enabled"`
	SchedulesFile string `yaml:"schedules_file" json:"schedulesFile"`
}

func (s *SchedulerConfig) UnmarshalYAML(value *yaml.Node) error {
	type rawScheduler SchedulerConfig
	raw := rawScheduler{
		Enabled:       true,
		SchedulesFile: "schedules.json",
	}
	if err := value.Decode(&raw); err != nil {
		return err
	}
	*s = SchedulerConfig(raw)
	if s.SchedulesFile == "" {
		s.SchedulesFile = "schedules.json"
	}
	return nil
}

// ProxyConfig configures an optional global outbound proxy (HTTP/HTTPS CONNECT
// or SOCKS5/SOCKS5H) used to reach remote cameras/NVRs.
type ProxyConfig struct {
	Enabled bool   `yaml:"enabled" json:"enabled"`
	URL     string `yaml:"url,omitempty" json:"url,omitempty"`
	NoProxy string `yaml:"no_proxy,omitempty" json:"noProxy,omitempty"`
	Strict  *bool  `yaml:"strict,omitempty" json:"strict,omitempty"` // default true (fail-closed)
}

// IsStrict reports whether proxy failures must fail closed without falling back
// to a direct connection.
func (p ProxyConfig) IsStrict() bool {
	return p.Strict == nil || *p.Strict
}

// ToProxyConfig converts ProxyConfig into internal/proxy.Config.
func (p ProxyConfig) ToProxyConfig() proxy.Config {
	var strictCopy *bool
	if p.Strict != nil {
		v := *p.Strict
		strictCopy = &v
	}
	return proxy.Config{
		Enabled: p.Enabled,
		URL:     p.URL,
		NoProxy: p.NoProxy,
		Strict:  strictCopy,
	}
}

// MQTTRouteRule filters and rate-limits events delivered to an MQTTProfile.
// When a profile has no Routes, all events pass through by default.
type MQTTRouteRule struct {
	Name                  string   `yaml:"name,omitempty" json:"name,omitempty"`
	Enabled               bool     `yaml:"enabled" json:"enabled"`
	EventTypes            []string `yaml:"event_types,omitempty" json:"event_types,omitempty"`
	States                []string `yaml:"states,omitempty" json:"states,omitempty"`
	Vendors               []string `yaml:"vendors,omitempty" json:"vendors,omitempty"`
	DeviceIDs             []string `yaml:"device_ids,omitempty" json:"device_ids,omitempty"`
	Tags                  []string `yaml:"tags,omitempty" json:"tags,omitempty"`
	Channels              []int    `yaml:"channels,omitempty" json:"channels,omitempty"`
	CooldownSec           int      `yaml:"cooldown_sec,omitempty" json:"cooldown_sec"`
	MaxPerMin             int      `yaml:"max_per_min,omitempty" json:"max_per_min"`
	TopicOverride         string   `yaml:"topic_override,omitempty" json:"topic_override,omitempty"`
	PayloadPresetOverride string   `yaml:"payload_preset_override,omitempty" json:"payload_preset_override,omitempty"`
}

func (r *MQTTRouteRule) UnmarshalYAML(value *yaml.Node) error {
	type rawRoute MQTTRouteRule
	raw := rawRoute{
		Enabled: true,
	}
	if err := value.Decode(&raw); err != nil {
		return err
	}
	*r = MQTTRouteRule(raw)
	return nil
}

// MQTTCommandConfig configures the strict opt-in 2-way inbound MQTT command
// bridge for a single broker profile.
type MQTTCommandConfig struct {
	Enabled        bool     `yaml:"enabled" json:"enabled"`
	TopicPrefix    string   `yaml:"topic_prefix,omitempty" json:"topic_prefix,omitempty"`
	AllowedActions []string `yaml:"allowed_actions,omitempty" json:"allowed_actions,omitempty"`
	HMACSecret     string   `yaml:"hmac_secret,omitempty" json:"hmac_secret,omitempty"` // Encrypted at rest via enc:
	MaxAgeSec      int      `yaml:"max_age_sec,omitempty" json:"max_age_sec"`           // Default 60
}

// MQTTProfile defines one independently supervised outbound (and optional
// inbound command) MQTT broker target in the multi-broker MQTT Relay Station.
type MQTTProfile struct {
	ID                    string            `yaml:"id" json:"id"`
	Name                  string            `yaml:"name,omitempty" json:"name,omitempty"`
	Enabled               bool              `yaml:"enabled" json:"enabled"`
	Preset                string            `yaml:"preset,omitempty" json:"preset,omitempty"` // "inut_industrial"|"local_redbida"|"custom"
	BrokerURL             string            `yaml:"broker_url" json:"broker_url"`
	AuthMode              string            `yaml:"auth_mode,omitempty" json:"auth_mode,omitempty"`               // "none"|"standard"|"client_id_prefix"|"dc_otp"
	ClientIDPrefix        string            `yaml:"client_id_prefix,omitempty" json:"client_id_prefix,omitempty"` // Secret -> enc:
	ClientID              string            `yaml:"client_id,omitempty" json:"client_id,omitempty"`
	Username              string            `yaml:"username,omitempty" json:"username,omitempty"`
	Password              string            `yaml:"password,omitempty" json:"password,omitempty"` // Secret -> enc:
	StationName           string            `yaml:"station_name,omitempty" json:"station_name,omitempty"`
	APISecret             string            `yaml:"api_secret,omitempty" json:"api_secret,omitempty"` // Secret -> enc:
	TLSInsecureSkipVerify bool              `yaml:"tls_insecure_skip_verify,omitempty" json:"tls_insecure_skip_verify"`
	TLSCAFile             string            `yaml:"tls_ca_file,omitempty" json:"tls_ca_file,omitempty"`
	UseProxy              string            `yaml:"use_proxy,omitempty" json:"use_proxy,omitempty"`
	KeepAliveSec          int               `yaml:"keepalive_sec,omitempty" json:"keepalive_sec"`             // Default 25 (clamped 10..300)
	PingTimeoutSec        int               `yaml:"ping_timeout_sec,omitempty" json:"ping_timeout_sec"`       // Default 8 (clamped 2..60)
	WriteTimeoutSec       int               `yaml:"write_timeout_sec,omitempty" json:"write_timeout_sec"`     // Default 5 (clamped 2..30)
	ConnectTimeoutSec     int               `yaml:"connect_timeout_sec,omitempty" json:"connect_timeout_sec"` // Default 5 (clamped 2..30)
	QoS                   int               `yaml:"qos" json:"qos"`                                           // 0 or 1
	Retain                bool              `yaml:"retain,omitempty" json:"retain"`
	LWTEnabled            bool              `yaml:"lwt_enabled,omitempty" json:"lwt_enabled"`
	StatusTopic           string            `yaml:"status_topic,omitempty" json:"status_topic,omitempty"`
	HeartbeatIntervalSec  int               `yaml:"heartbeat_interval_sec,omitempty" json:"heartbeat_interval_sec"` // Default 60 (<0 disables; >0 clamped 10..3600)
	TopicPrefix           string            `yaml:"topic_prefix,omitempty" json:"topic_prefix,omitempty"`
	TopicTemplate         string            `yaml:"topic_template,omitempty" json:"topic_template,omitempty"`
	PayloadPreset         string            `yaml:"payload_preset,omitempty" json:"payload_preset,omitempty"` // "kspcam_v2"|"industrial_flat"|"custom_template"
	CustomTemplate        string            `yaml:"custom_template,omitempty" json:"custom_template,omitempty"`
	EmitScalarState       bool              `yaml:"emit_scalar_state,omitempty" json:"emit_scalar_state"`
	SnapshotPolicy        string            `yaml:"snapshot_policy,omitempty" json:"snapshot_policy,omitempty"` // "none"|"url_only"|"thumbnail_b64"|"separate_topic"
	PublicBaseURL         string            `yaml:"public_base_url,omitempty" json:"public_base_url,omitempty"`
	MaxSnapshotKB         int               `yaml:"max_snapshot_kb,omitempty" json:"max_snapshot_kb"`       // Default 32 (clamped 1..64)
	RAMQueueSize          int               `yaml:"ram_queue_size,omitempty" json:"ram_queue_size"`         // Default 128 (clamped 16..2048)
	SpoolEnabled          bool              `yaml:"spool_enabled,omitempty" json:"spool_enabled"`
	SpoolMaxKB            int               `yaml:"spool_max_kb,omitempty" json:"spool_max_kb"`             // Default 2048 (clamped 64..8192)
	SpoolTTLSec           int               `yaml:"spool_ttl_sec,omitempty" json:"spool_ttl_sec"`           // Default 900 (clamped 60..86400)
	DrainRatePerSec       int               `yaml:"drain_rate_per_sec,omitempty" json:"drain_rate_per_sec"` // Default 10 (clamped 1..100)
	PublishInventory      bool              `yaml:"publish_inventory,omitempty" json:"publish_inventory"`
	Routes                []MQTTRouteRule   `yaml:"routes,omitempty" json:"routes,omitempty"`
	Commands              MQTTCommandConfig `yaml:"commands,omitempty" json:"commands"`
}

// MQTTConfig configures the scalable multi-broker MQTT Relay Station.
type MQTTConfig struct {
	Enabled  bool          `yaml:"enabled" json:"enabled"`
	Site     string        `yaml:"site,omitempty" json:"site,omitempty"`
	SpoolDir string        `yaml:"spool_dir,omitempty" json:"spool_dir,omitempty"`
	Profiles []MQTTProfile `yaml:"profiles,omitempty" json:"profiles,omitempty"`
}

// ApplyMQTTProfileDefaults normalizes string tokens and enforces safe runtime
// bounds on an MQTTProfile. It is idempotent and preserves explicit valid values
// such as QoS 0 and boolean flags.
func ApplyMQTTProfileDefaults(p *MQTTProfile) {
	if p == nil {
		return
	}
	p.ID = strings.TrimSpace(p.ID)
	p.Name = strings.TrimSpace(p.Name)
	p.Preset = strings.ToLower(strings.TrimSpace(p.Preset))
	switch p.Preset {
	case "inut_industrial", "local_redbida", "custom":
	default:
		p.Preset = "custom"
	}

	p.BrokerURL = strings.TrimSpace(p.BrokerURL)
	p.ClientID = strings.TrimSpace(p.ClientID)
	p.Username = strings.TrimSpace(p.Username)
	p.StationName = strings.TrimSpace(p.StationName)
	p.TLSCAFile = strings.TrimSpace(p.TLSCAFile)
	p.StatusTopic = strings.TrimSpace(p.StatusTopic)
	p.TopicPrefix = strings.TrimSpace(p.TopicPrefix)
	p.TopicTemplate = strings.TrimSpace(p.TopicTemplate)
	p.PublicBaseURL = strings.TrimSpace(p.PublicBaseURL)
	p.Commands.TopicPrefix = strings.TrimSpace(p.Commands.TopicPrefix)

	p.AuthMode = strings.ToLower(strings.TrimSpace(p.AuthMode))
	switch p.AuthMode {
	case "none", "standard", "client_id_prefix", "dc_otp":
	default:
		switch {
		case strings.TrimSpace(p.APISecret) != "" && p.StationName != "":
			p.AuthMode = "dc_otp"
		case strings.TrimSpace(p.ClientIDPrefix) != "":
			p.AuthMode = "client_id_prefix"
		case p.Username != "" || strings.TrimSpace(p.Password) != "":
			p.AuthMode = "standard"
		default:
			p.AuthMode = "none"
		}
	}

	p.UseProxy = strings.TrimSpace(p.UseProxy)
	switch strings.ToLower(p.UseProxy) {
	case "":
		p.UseProxy = "never"
	case "never", "auto", "global":
		p.UseProxy = strings.ToLower(p.UseProxy)
	}

	if p.KeepAliveSec <= 0 {
		p.KeepAliveSec = 25
	} else if p.KeepAliveSec < 10 {
		p.KeepAliveSec = 10
	} else if p.KeepAliveSec > 300 {
		p.KeepAliveSec = 300
	}

	if p.PingTimeoutSec <= 0 {
		p.PingTimeoutSec = 8
	} else if p.PingTimeoutSec < 2 {
		p.PingTimeoutSec = 2
	} else if p.PingTimeoutSec > 60 {
		p.PingTimeoutSec = 60
	}

	if p.WriteTimeoutSec <= 0 {
		p.WriteTimeoutSec = 5
	} else if p.WriteTimeoutSec < 2 {
		p.WriteTimeoutSec = 2
	} else if p.WriteTimeoutSec > 30 {
		p.WriteTimeoutSec = 30
	}

	if p.ConnectTimeoutSec <= 0 {
		p.ConnectTimeoutSec = 5
	} else if p.ConnectTimeoutSec < 2 {
		p.ConnectTimeoutSec = 2
	} else if p.ConnectTimeoutSec > 30 {
		p.ConnectTimeoutSec = 30
	}

	if p.QoS < 0 {
		p.QoS = 0
	} else if p.QoS > 1 {
		p.QoS = 1
	}

	if p.HeartbeatIntervalSec == 0 {
		p.HeartbeatIntervalSec = 60
	} else if p.HeartbeatIntervalSec < 0 {
		p.HeartbeatIntervalSec = -1
	} else if p.HeartbeatIntervalSec < 10 {
		p.HeartbeatIntervalSec = 10
	} else if p.HeartbeatIntervalSec > 3600 {
		p.HeartbeatIntervalSec = 3600
	}

	if p.TopicPrefix == "" {
		if p.Preset == "inut_industrial" {
			p.TopicPrefix = "inut/cam"
		} else {
			p.TopicPrefix = "kspcam/events"
		}
	}

	if p.TopicTemplate == "" {
		if p.Preset == "inut_industrial" {
			p.TopicTemplate = "{prefix}/{site}/{box_id}/{device_id}/{canonical_type}"
		} else {
			p.TopicTemplate = "{prefix}/{box_id}/{device_id}/ch{channel}/{event_type}"
		}
	}

	p.PayloadPreset = strings.ToLower(strings.TrimSpace(p.PayloadPreset))
	switch p.PayloadPreset {
	case "kspcam_v2", "industrial_flat", "custom_template":
	default:
		if p.Preset == "inut_industrial" {
			p.PayloadPreset = "industrial_flat"
		} else {
			p.PayloadPreset = "kspcam_v2"
		}
	}

	p.SnapshotPolicy = strings.ToLower(strings.TrimSpace(p.SnapshotPolicy))
	switch p.SnapshotPolicy {
	case "none", "url_only", "thumbnail_b64", "separate_topic":
	default:
		p.SnapshotPolicy = "url_only"
	}

	if p.MaxSnapshotKB <= 0 {
		p.MaxSnapshotKB = 32
	} else if p.MaxSnapshotKB < 1 {
		p.MaxSnapshotKB = 1
	} else if p.MaxSnapshotKB > 64 {
		p.MaxSnapshotKB = 64
	}

	if p.RAMQueueSize <= 0 {
		p.RAMQueueSize = 128
	} else if p.RAMQueueSize < 16 {
		p.RAMQueueSize = 16
	} else if p.RAMQueueSize > 2048 {
		p.RAMQueueSize = 2048
	}

	if p.SpoolMaxKB <= 0 {
		p.SpoolMaxKB = 2048
	} else if p.SpoolMaxKB < 64 {
		p.SpoolMaxKB = 64
	} else if p.SpoolMaxKB > 8192 {
		p.SpoolMaxKB = 8192
	}

	if p.SpoolTTLSec <= 0 {
		p.SpoolTTLSec = 900
	} else if p.SpoolTTLSec < 60 {
		p.SpoolTTLSec = 60
	} else if p.SpoolTTLSec > 86400 {
		p.SpoolTTLSec = 86400
	}

	if p.DrainRatePerSec <= 0 {
		p.DrainRatePerSec = 10
	} else if p.DrainRatePerSec < 1 {
		p.DrainRatePerSec = 1
	} else if p.DrainRatePerSec > 100 {
		p.DrainRatePerSec = 100
	}

	if p.Commands.MaxAgeSec <= 0 {
		p.Commands.MaxAgeSec = 60
	} else if p.Commands.MaxAgeSec < 5 {
		p.Commands.MaxAgeSec = 5
	} else if p.Commands.MaxAgeSec > 600 {
		p.Commands.MaxAgeSec = 600
	}

	for i := range p.Routes {
		r := &p.Routes[i]
		r.Name = strings.TrimSpace(r.Name)
		r.TopicOverride = strings.TrimSpace(r.TopicOverride)
		r.PayloadPresetOverride = strings.ToLower(strings.TrimSpace(r.PayloadPresetOverride))
		if r.CooldownSec < 0 {
			r.CooldownSec = 0
		} else if r.CooldownSec > 3600 {
			r.CooldownSec = 3600
		}
		if r.MaxPerMin < 0 {
			r.MaxPerMin = 0
		} else if r.MaxPerMin > 6000 {
			r.MaxPerMin = 6000
		}
	}
}

// CloneMQTTProfile returns a deep copy of p so callers never alias slices.
func CloneMQTTProfile(p MQTTProfile) MQTTProfile {
	out := p
	if len(p.Commands.AllowedActions) > 0 {
		out.Commands.AllowedActions = append([]string(nil), p.Commands.AllowedActions...)
	}
	if len(p.Routes) > 0 {
		out.Routes = make([]MQTTRouteRule, len(p.Routes))
		for i, r := range p.Routes {
			rc := r
			if len(r.EventTypes) > 0 {
				rc.EventTypes = append([]string(nil), r.EventTypes...)
			}
			if len(r.States) > 0 {
				rc.States = append([]string(nil), r.States...)
			}
			if len(r.Vendors) > 0 {
				rc.Vendors = append([]string(nil), r.Vendors...)
			}
			if len(r.DeviceIDs) > 0 {
				rc.DeviceIDs = append([]string(nil), r.DeviceIDs...)
			}
			if len(r.Tags) > 0 {
				rc.Tags = append([]string(nil), r.Tags...)
			}
			if len(r.Channels) > 0 {
				rc.Channels = append([]int(nil), r.Channels...)
			}
			out.Routes[i] = rc
		}
	}
	return out
}

// CloneMQTTConfig returns a deep copy of m.
func CloneMQTTConfig(m MQTTConfig) MQTTConfig {
	out := m
	if len(m.Profiles) > 0 {
		out.Profiles = make([]MQTTProfile, len(m.Profiles))
		for i, p := range m.Profiles {
			out.Profiles[i] = CloneMQTTProfile(p)
		}
	}
	return out
}

// Config is the top-level configuration document.
type Config struct {
	Server      Server          `yaml:"server"`
	CamerasFile string          `yaml:"cameras_file"`
	Defaults    Defaults        `yaml:"defaults"`
	Shinobi     ShinobiConfig   `yaml:"shinobi"`
	MCP         MCPConfig       `yaml:"mcp"`
	Redbida     RedbidaConfig   `yaml:"redbida"`
	AntiA       AntiAConfig     `yaml:"anti_a"`
	Events      EventsConfig    `yaml:"events"`
	MQTT        MQTTConfig      `yaml:"mqtt,omitempty" json:"mqtt"`
	Bridge      BridgeConfig      `yaml:"bridge"`
	Scheduler   SchedulerConfig   `yaml:"scheduler"`
	Proxy       ProxyConfig       `yaml:"proxy,omitempty"`
	LiveHub     LiveHubConfig     `yaml:"livehub,omitempty"`
	VMSUplink   VMSUplinkConfig   `yaml:"vms_uplink,omitempty"`
	EventStore  EventStoreConfig  `yaml:"event_store,omitempty"`
	TelegramBot TelegramBotConfig `yaml:"telegram_bot,omitempty"`
	HAExport    HAExportConfig    `yaml:"ha_export,omitempty"`
	Kiosk       KioskConfig       `yaml:"kiosk,omitempty"`
	Updater     UpdaterConfig     `yaml:"updater,omitempty"`
	Talk        TalkConfig        `yaml:"talk,omitempty"`
	Forensic    ForensicConfig    `yaml:"forensic,omitempty"`
	IPRecovery  IPRecoveryConfig  `yaml:"ip_recovery,omitempty"`

	// ConfigPath records the path passed to Load (not persisted in YAML).
	ConfigPath string `yaml:"-"`
}

// Default returns a Config populated with built-in defaults.
func Default() Config {
	strictDefault := true
	return Config{
		Server: Server{
			Addr:                ":2028",
			Username:            "admin",
			Password:            "smarthome12345",
			LoginMaxAttempts:    5,
			LoginLockoutMinutes: 30,
		},
		CamerasFile: "cameras.yaml",
		Defaults: Defaults{
			HikvisionPort:  8000,
			DahuaPort:      37777,
			TiandyPort:     80,
			RaysharpPort:   80,
			XiongmaiPort:   34567,
			TVTPort:        80,
			SeetongPort:    8091,
			UniviewPort:    80,
			TPLinkPort:     443,
			ONVIFPort:      80,
			Username:       "admin",
			Password:       "smarthome12345",
			TimeoutSeconds: 30,
			NewPassword:    "smarthome12345",
			MaxReviewHours: 72,
		},
		Shinobi: ShinobiConfig{
			APIURL: "http://127.0.0.1:8080",
		},
		MCP: MCPConfig{
			Enabled:                      true,
			AllowUnauthenticatedLoopback: true,
		},
		Redbida: RedbidaConfig{
			Enabled:        false,
			BrokerHost:     "127.0.0.1",
			BrokerPort:     12369,
			ReadTopic:      "/private/i_gets",
			ReadAckTopic:   "/private/i_gets/ack",
			WriteTopic:     "/private/i_sets",
			WriteAckTopic:  "/private/i_sets/ack",
			KeyDir:         "/root/ota-mqtt/change_ok",
			TimeoutSeconds: 10,
			MaxBatchKeys:   200,
		},
		AntiA: AntiAConfig{
			Enabled:         false,
			IntervalMinutes: 30,
			Mode:            "random",
			BitrateKbps:     1280,
		},
		Events: EventsConfig{
			Enabled:                true,
			PollIntervalSeconds:    2,
			CooldownSeconds:        5,
			CaptureSnapshots:       true,
			MaxSnapshotCache:       20,
			MQTTEnabled:            false,
			MQTTBrokerHost:         "127.0.0.1",
			MQTTBrokerPort:         12369,
			MQTTTopicPrefix:        "kspcam/events",
			MQTTIncludeSnapshot:    false,
			HubPushEnabled:         false,
			TelegramEnabled:        false,
			TelegramMinIntervalSec: 10,
			TelegramIncludePhoto:   true,
			WebhookEnabled:         false,
			WebhookTimeoutSec:      5,
			MaxRetainedEvents:      200,
		},
		MQTT: MQTTConfig{
			Enabled:  false,
			SpoolDir: DefaultMQTTSpoolDir(),
		},
		Bridge: BridgeConfig{
			Enabled:        true,
			SpoolDir:       DefaultSpoolDir(),
			MaxSpoolMB:     0, // 0 = auto-detect by system RAM (120 MB on <=1.3GB, 240 MB on >=2GB)
			ClipTTLSeconds: 600,
			MaxPerNVR:      2,
			MaxLiveStreams: 64,
		},
		Scheduler: SchedulerConfig{
			Enabled:       true,
			SchedulesFile: "schedules.json",
		},
		Proxy: ProxyConfig{
			Enabled: false,
			NoProxy: proxy.DefaultNoProxy,
			Strict:  &strictDefault,
		},
		LiveHub: LiveHubConfig{
			MaxStreams:    0, // 0 = RAM-aware ARM default
			MaxSubStreams: 0,
		},
		VMSUplink: VMSUplinkConfig{
			Enabled:            true,
			RequireAttestation: true,
			SessionTTLHours:    12,
		},
		EventStore: EventStoreConfig{
			Enabled:       true,
			RetentionDays: 30,
			MaxEvents:     50000,
			MaxAuditRows:  20000,
		},
		TelegramBot: TelegramBotConfig{
			Enabled: false,
			Polling: true,
		},
		HAExport: HAExportConfig{
			Enabled:         false,
			DiscoveryPrefix: "homeassistant",
			BaseTopic:       "kspcam",
		},
		Kiosk: KioskConfig{
			Enabled:         false,
			IdleLockMinutes: 10,
		},
		Updater: UpdaterConfig{
			Enabled:              false,
			Channel:              "stable",
			CheckIntervalMinutes: 60,
		},
		Talk: TalkConfig{
			Enabled:             true,
			MaxBroadcastTargets: 8,
		},
		Forensic: ForensicConfig{
			AllowTranscodeWatermark: false, // Safe Tier-1 ARM default; enable on Tier 2/3
			MaxConcurrentJobs:       2,
		},
		IPRecovery: IPRecoveryConfig{
			Enabled:         false,
			IntervalMinutes: 10,
			AutoApply:       false,
		},
	}
}

func encryptProxyForDisk(p ProxyConfig) ProxyConfig {
	out := p
	if p.Strict != nil {
		v := *p.Strict
		out.Strict = &v
	}
	u := strings.TrimSpace(out.URL)
	if u != "" && !proxy.IsDirect(u) {
		if enc, err := Encrypt(u); err == nil {
			out.URL = enc
		}
	}
	return out
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	if fi, err := os.Stat(path); err == nil {
		perm = fi.Mode().Perm()
	}
	dir := filepath.Dir(path)
	if dir == "" {
		dir = "."
	}
	f, err := os.CreateTemp(dir, filepath.Base(path)+".tmp-*")
	if err != nil {
		return fmt.Errorf("create temp config %s: %w", path, err)
	}
	tmp := f.Name()
	cleanup := func() { _ = os.Remove(tmp) }
	if err := f.Chmod(perm); err != nil {
		_ = f.Close()
		cleanup()
		return fmt.Errorf("chmod temp config %s: %w", path, err)
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		cleanup()
		return fmt.Errorf("write config %s: %w", path, err)
	}
	if err := f.Close(); err != nil {
		cleanup()
		return fmt.Errorf("close config %s: %w", path, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		cleanup()
		return fmt.Errorf("commit config %s: %w", path, err)
	}
	return nil
}

func encryptEventsForDisk(e EventsConfig) EventsConfig {
	out := e
	if len(e.TelegramEventTypes) > 0 {
		out.TelegramEventTypes = append([]string(nil), e.TelegramEventTypes...)
	}
	if len(e.WebhookEventTypes) > 0 {
		out.WebhookEventTypes = append([]string(nil), e.WebhookEventTypes...)
	}
	if len(e.DisabledDevices) > 0 {
		out.DisabledDevices = append([]string(nil), e.DisabledDevices...)
	}
	encryptField := func(s string) string {
		trimmed := strings.TrimSpace(s)
		if trimmed == "" {
			return ""
		}
		if enc, err := Encrypt(trimmed); err == nil {
			return enc
		}
		return s
	}
	out.TelegramBotToken = encryptField(out.TelegramBotToken)
	out.WebhookSecret = encryptField(out.WebhookSecret)
	out.HubSecret = encryptField(out.HubSecret)
	out.MQTTPassword = encryptField(out.MQTTPassword)
	return out
}

func decryptEventsSecrets(e *EventsConfig) {
	if e == nil {
		return
	}
	decryptField := func(name string, val *string) {
		if strings.HasPrefix(*val, encPrefix) {
			if pt, err := Decrypt(*val); err == nil {
				*val = pt
			} else {
				log.Printf("config: failed to decrypt events.%s: %v (clearing secret)", name, err)
				*val = ""
			}
		}
	}
	decryptField("telegram_bot_token", &e.TelegramBotToken)
	decryptField("webhook_secret", &e.WebhookSecret)
	decryptField("hub_secret", &e.HubSecret)
	decryptField("mqtt_password", &e.MQTTPassword)
}

func encryptMQTTForDisk(m MQTTConfig) (MQTTConfig, error) {
	out := CloneMQTTConfig(m)
	out.Site = strings.TrimSpace(out.Site)
	out.SpoolDir = strings.TrimSpace(out.SpoolDir)
	encryptField := func(name, s string) (string, error) {
		trimmed := strings.TrimSpace(s)
		if trimmed == "" {
			return "", nil
		}
		enc, err := Encrypt(trimmed)
		if err != nil {
			return "", fmt.Errorf("encrypt mqtt.%s: %w", name, err)
		}
		return enc, nil
	}
	for i := range out.Profiles {
		ApplyMQTTProfileDefaults(&out.Profiles[i])
		var err error
		if out.Profiles[i].Password, err = encryptField("password", out.Profiles[i].Password); err != nil {
			return out, err
		}
		if out.Profiles[i].ClientIDPrefix, err = encryptField("client_id_prefix", out.Profiles[i].ClientIDPrefix); err != nil {
			return out, err
		}
		if out.Profiles[i].APISecret, err = encryptField("api_secret", out.Profiles[i].APISecret); err != nil {
			return out, err
		}
		if out.Profiles[i].Commands.HMACSecret, err = encryptField("commands.hmac_secret", out.Profiles[i].Commands.HMACSecret); err != nil {
			return out, err
		}
	}
	return out, nil
}

func decryptMQTTSecrets(m *MQTTConfig) {
	if m == nil {
		return
	}
	decryptField := func(profileID, name string, val *string) {
		if strings.HasPrefix(*val, encPrefix) {
			if pt, err := Decrypt(*val); err == nil {
				*val = pt
			} else {
				log.Printf("config: failed to decrypt mqtt.profiles[%s].%s: %v (clearing secret)", profileID, name, err)
				*val = ""
			}
		}
	}
	for i := range m.Profiles {
		p := &m.Profiles[i]
		pid := p.ID
		if pid == "" {
			pid = strconv.Itoa(i)
		}
		decryptField(pid, "password", &p.Password)
		decryptField(pid, "client_id_prefix", &p.ClientIDPrefix)
		decryptField(pid, "api_secret", &p.APISecret)
		decryptField(pid, "commands.hmac_secret", &p.Commands.HMACSecret)
	}
}

func encryptVMSUplinkForDisk(v VMSUplinkConfig) VMSUplinkConfig {
	out := v
	if tok := strings.TrimSpace(out.PairingToken); tok != "" && !strings.HasPrefix(tok, encPrefix) {
		if enc, err := Encrypt(tok); err == nil {
			out.PairingToken = enc
		}
	}
	return out
}

// SaveSection atomically updates a single top-level YAML mapping key in path,
// preserving all other keys and comments verbatim.
func SaveSection(path, sectionKey string, val any, fallback Config) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return fallback.Save(path)
		}
		return fmt.Errorf("read config %s: %w", path, err)
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return fmt.Errorf("parse config %s: %w", path, err)
	}
	if doc.Kind == 0 || len(doc.Content) == 0 {
		return fallback.Save(path)
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return fmt.Errorf("config %s root is not a YAML mapping", path)
	}
	secBytes, err := yaml.Marshal(val)
	if err != nil {
		return fmt.Errorf("marshal %s config: %w", sectionKey, err)
	}
	var secDoc yaml.Node
	if err := yaml.Unmarshal(secBytes, &secDoc); err != nil || len(secDoc.Content) == 0 {
		return fmt.Errorf("encode %s yaml node: %w", sectionKey, err)
	}
	secValNode := secDoc.Content[0]
	replaced := false
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value == sectionKey {
			root.Content[i+1] = secValNode
			replaced = true
			break
		}
	}
	if !replaced {
		root.Content = append(root.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: sectionKey},
			secValNode,
		)
	}
	outBytes, err := yaml.Marshal(&doc)
	if err != nil {
		return fmt.Errorf("marshal config %s: %w", path, err)
	}
	return writeFileAtomic(path, outBytes, 0o640)
}

// SaveVMSUplinkConfig atomically persists the vms_uplink section with PairingToken encrypted.
func SaveVMSUplinkConfig(path string, v VMSUplinkConfig, fallback Config) error {
	enc := encryptVMSUplinkForDisk(v)
	fallback.VMSUplink = v
	return SaveSection(path, "vms_uplink", &enc, fallback)
}

// Save writes the Config to path as YAML atomically, encrypting Proxy.URL,
// Events secrets, MQTT secrets, and VMSUplink.PairingToken at rest.
func (c *Config) Save(path string) error {
	out := *c
	out.Proxy = encryptProxyForDisk(out.Proxy)
	out.Events = encryptEventsForDisk(out.Events)
	out.VMSUplink = encryptVMSUplinkForDisk(out.VMSUplink)
	encMQTT, err := encryptMQTTForDisk(out.MQTT)
	if err != nil {
		return err
	}
	out.MQTT = encMQTT
	data, err := yaml.Marshal(&out)
	if err != nil {
		return fmt.Errorf("marshal config: %w", err)
	}
	return writeFileAtomic(path, data, 0o640)
}

// SaveMQTTConfig atomically updates ONLY the top-level "mqtt" section in path,
// preserving all other fields and comments in config.yaml verbatim and
// encrypting Password, ClientIDPrefix, APISecret, and Commands.HMACSecret at
// rest via Encrypt ("enc:"). If path does not yet exist, fallback is written
// with MQTT set to m.
func SaveMQTTConfig(path string, m MQTTConfig, fallback Config) error {
	encMQTT, err := encryptMQTTForDisk(m)
	if err != nil {
		return err
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			fb := fallback
			fb.MQTT = m
			return fb.Save(path)
		}
		return fmt.Errorf("read config %s: %w", path, err)
	}

	var doc yaml.Node
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return fmt.Errorf("parse config %s: %w", path, err)
	}
	if doc.Kind == 0 || len(doc.Content) == 0 {
		fb := fallback
		fb.MQTT = m
		return fb.Save(path)
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return fmt.Errorf("config %s root is not a YAML mapping", path)
	}

	mqttBytes, err := yaml.Marshal(&encMQTT)
	if err != nil {
		return fmt.Errorf("marshal mqtt config: %w", err)
	}
	var mqttDoc yaml.Node
	if err := yaml.Unmarshal(mqttBytes, &mqttDoc); err != nil || len(mqttDoc.Content) == 0 {
		return fmt.Errorf("encode mqtt yaml node: %w", err)
	}
	mqttValNode := mqttDoc.Content[0]

	replaced := false
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value == "mqtt" {
			root.Content[i+1] = mqttValNode
			replaced = true
			break
		}
	}
	if !replaced {
		root.Content = append(root.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "mqtt"},
			mqttValNode,
		)
	}

	outBytes, err := yaml.Marshal(&doc)
	if err != nil {
		return fmt.Errorf("marshal config %s: %w", path, err)
	}
	return writeFileAtomic(path, outBytes, 0o640)
}

// SaveEventsConfig atomically updates ONLY the top-level "events" section in
// path, preserving all other fields and comments in config.yaml verbatim and
// encrypting Events secrets at rest. If path does not yet exist, fallback is
// written with Events set to e.
func SaveEventsConfig(path string, e EventsConfig, fallback Config) error {
	encEvents := encryptEventsForDisk(e)
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			fb := fallback
			fb.Events = e
			return fb.Save(path)
		}
		return fmt.Errorf("read config %s: %w", path, err)
	}

	var doc yaml.Node
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return fmt.Errorf("parse config %s: %w", path, err)
	}
	if doc.Kind == 0 || len(doc.Content) == 0 {
		fb := fallback
		fb.Events = e
		return fb.Save(path)
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return fmt.Errorf("config %s root is not a YAML mapping", path)
	}

	evBytes, err := yaml.Marshal(&encEvents)
	if err != nil {
		return fmt.Errorf("marshal events config: %w", err)
	}
	var evDoc yaml.Node
	if err := yaml.Unmarshal(evBytes, &evDoc); err != nil || len(evDoc.Content) == 0 {
		return fmt.Errorf("encode events yaml node: %w", err)
	}
	evValNode := evDoc.Content[0]

	replaced := false
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value == "events" {
			root.Content[i+1] = evValNode
			replaced = true
			break
		}
	}
	if !replaced {
		root.Content = append(root.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "events"},
			evValNode,
		)
	}

	outBytes, err := yaml.Marshal(&doc)
	if err != nil {
		return fmt.Errorf("marshal config %s: %w", path, err)
	}
	return writeFileAtomic(path, outBytes, 0o640)
}

// SaveProxyConfig atomically updates ONLY the top-level "proxy" section in path,
// preserving all other fields and comments in config.yaml verbatim. If path does
// not yet exist, fallback is written with Proxy set to p.
func SaveProxyConfig(path string, p ProxyConfig, fallback Config) error {
	encProxy := encryptProxyForDisk(p)
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			fb := fallback
			fb.Proxy = p
			return fb.Save(path)
		}
		return fmt.Errorf("read config %s: %w", path, err)
	}

	var doc yaml.Node
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return fmt.Errorf("parse config %s: %w", path, err)
	}
	if doc.Kind == 0 || len(doc.Content) == 0 {
		fb := fallback
		fb.Proxy = p
		return fb.Save(path)
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return fmt.Errorf("config %s root is not a YAML mapping", path)
	}

	proxyBytes, err := yaml.Marshal(&encProxy)
	if err != nil {
		return fmt.Errorf("marshal proxy config: %w", err)
	}
	var proxyDoc yaml.Node
	if err := yaml.Unmarshal(proxyBytes, &proxyDoc); err != nil || len(proxyDoc.Content) == 0 {
		return fmt.Errorf("encode proxy yaml node: %w", err)
	}
	proxyValNode := proxyDoc.Content[0]

	replaced := false
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value == "proxy" {
			root.Content[i+1] = proxyValNode
			replaced = true
			break
		}
	}
	if !replaced {
		root.Content = append(root.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "proxy"},
			proxyValNode,
		)
	}

	outBytes, err := yaml.Marshal(&doc)
	if err != nil {
		return fmt.Errorf("marshal config %s: %w", path, err)
	}
	return writeFileAtomic(path, outBytes, 0o640)
}

// Load reads config from path, filling any unset field with its default. A
// missing file is not an error: defaults are returned so the tool still starts.
func Load(path string) (Config, error) {
	cfg := Default()
	cfg.ConfigPath = path
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return cfg, nil
		}
		return cfg, fmt.Errorf("read config %s: %w", path, err)
	}
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return cfg, fmt.Errorf("parse config %s: %w", path, err)
	}
	cfg.ConfigPath = path
	if strings.HasPrefix(cfg.Proxy.URL, encPrefix) {
		if pt, derr := Decrypt(cfg.Proxy.URL); derr == nil {
			cfg.Proxy.URL = pt
		} else {
			log.Printf("config: failed to decrypt proxy.url: %v (clearing proxy url)", derr)
			cfg.Proxy.URL = ""
		}
	}
	decryptEventsSecrets(&cfg.Events)
	decryptMQTTSecrets(&cfg.MQTT)
	if strings.HasPrefix(cfg.VMSUplink.PairingToken, encPrefix) {
		if pt, derr := Decrypt(cfg.VMSUplink.PairingToken); derr == nil {
			cfg.VMSUplink.PairingToken = pt
		} else {
			log.Printf("config: failed to decrypt vms_uplink.pairing_token: %v", derr)
			cfg.VMSUplink.PairingToken = ""
		}
	}
	cfg.applyDefaults()
	if !filepath.IsAbs(cfg.Scheduler.SchedulesFile) {
		if dir := filepath.Dir(path); dir != "" && dir != "." {
			cfg.Scheduler.SchedulesFile = filepath.Join(dir, cfg.Scheduler.SchedulesFile)
		}
	}
	return cfg, nil
}

// applyDefaults backfills zero-valued fields after unmarshalling a partial file.
func (c *Config) applyDefaults() {
	d := Default()
	if c.Server.Addr == "" {
		c.Server.Addr = d.Server.Addr
	}
	if c.Server.Username == "" {
		c.Server.Username = d.Server.Username
	}
	if c.Server.Password == "" {
		c.Server.Password = d.Server.Password
	}
	if c.Server.LoginMaxAttempts == 0 {
		c.Server.LoginMaxAttempts = d.Server.LoginMaxAttempts
	}
	if c.Server.LoginLockoutMinutes == 0 {
		c.Server.LoginLockoutMinutes = d.Server.LoginLockoutMinutes
	}
	if c.CamerasFile == "" {
		c.CamerasFile = d.CamerasFile
	}
	if c.Defaults.HikvisionPort == 0 {
		c.Defaults.HikvisionPort = d.Defaults.HikvisionPort
	}
	if c.Defaults.DahuaPort == 0 {
		c.Defaults.DahuaPort = d.Defaults.DahuaPort
	}
	if c.Defaults.TiandyPort == 0 {
		c.Defaults.TiandyPort = d.Defaults.TiandyPort
	}
	if c.Defaults.RaysharpPort == 0 {
		c.Defaults.RaysharpPort = d.Defaults.RaysharpPort
	}
	if c.Defaults.XiongmaiPort == 0 {
		c.Defaults.XiongmaiPort = d.Defaults.XiongmaiPort
	}
	if c.Defaults.TVTPort == 0 {
		c.Defaults.TVTPort = d.Defaults.TVTPort
	}
	if c.Defaults.SeetongPort == 0 {
		c.Defaults.SeetongPort = d.Defaults.SeetongPort
	}
	if c.Defaults.UniviewPort == 0 {
		c.Defaults.UniviewPort = d.Defaults.UniviewPort
	}
	if c.Defaults.TPLinkPort == 0 {
		c.Defaults.TPLinkPort = d.Defaults.TPLinkPort
	}
	if c.Defaults.ONVIFPort == 0 {
		c.Defaults.ONVIFPort = d.Defaults.ONVIFPort
	}
	if c.Defaults.Username == "" {
		c.Defaults.Username = d.Defaults.Username
	}
	if c.Defaults.TimeoutSeconds == 0 {
		c.Defaults.TimeoutSeconds = d.Defaults.TimeoutSeconds
	}
	if c.Defaults.MaxReviewHours == 0 {
		c.Defaults.MaxReviewHours = d.Defaults.MaxReviewHours
	}
	if c.Defaults.NewPassword == "" {
		c.Defaults.NewPassword = d.Defaults.NewPassword
	}
	if c.Defaults.Password == "" {
		c.Defaults.Password = d.Defaults.Password
	}
	if c.Shinobi.APIURL == "" {
		c.Shinobi.APIURL = d.Shinobi.APIURL
	}
	if c.Redbida.BrokerHost == "" {
		c.Redbida.BrokerHost = d.Redbida.BrokerHost
	}
	if c.Redbida.BrokerPort == 0 {
		c.Redbida.BrokerPort = d.Redbida.BrokerPort
	}
	if c.Redbida.ReadTopic == "" {
		c.Redbida.ReadTopic = d.Redbida.ReadTopic
	}
	if c.Redbida.ReadAckTopic == "" {
		c.Redbida.ReadAckTopic = d.Redbida.ReadAckTopic
	}
	if c.Redbida.WriteTopic == "" {
		c.Redbida.WriteTopic = d.Redbida.WriteTopic
	}
	if c.Redbida.WriteAckTopic == "" {
		c.Redbida.WriteAckTopic = d.Redbida.WriteAckTopic
	}
	if c.Redbida.KeyDir == "" {
		c.Redbida.KeyDir = d.Redbida.KeyDir
	}
	if c.Redbida.TimeoutSeconds == 0 {
		c.Redbida.TimeoutSeconds = d.Redbida.TimeoutSeconds
	}
	if c.Redbida.MaxBatchKeys == 0 {
		c.Redbida.MaxBatchKeys = d.Redbida.MaxBatchKeys
	}
	if c.AntiA.IntervalMinutes <= 0 {
		c.AntiA.IntervalMinutes = d.AntiA.IntervalMinutes
	}
	if c.AntiA.Mode == "" {
		c.AntiA.Mode = d.AntiA.Mode
	}
	if c.AntiA.BitrateKbps <= 0 {
		c.AntiA.BitrateKbps = d.AntiA.BitrateKbps
	}
	if c.Events.PollIntervalSeconds <= 0 {
		c.Events.PollIntervalSeconds = d.Events.PollIntervalSeconds
	}
	if c.Events.CooldownSeconds <= 0 {
		c.Events.CooldownSeconds = d.Events.CooldownSeconds
	}
	if c.Events.MaxSnapshotCache <= 0 {
		c.Events.MaxSnapshotCache = d.Events.MaxSnapshotCache
	}
	if c.Events.MQTTBrokerHost == "" {
		c.Events.MQTTBrokerHost = d.Events.MQTTBrokerHost
	}
	if c.Events.MQTTBrokerPort == 0 {
		c.Events.MQTTBrokerPort = d.Events.MQTTBrokerPort
	}
	if c.Events.MQTTTopicPrefix == "" {
		c.Events.MQTTTopicPrefix = d.Events.MQTTTopicPrefix
	}
	if c.Events.TelegramMinIntervalSec <= 0 {
		c.Events.TelegramMinIntervalSec = d.Events.TelegramMinIntervalSec
	}
	if c.Events.WebhookTimeoutSec <= 0 {
		c.Events.WebhookTimeoutSec = d.Events.WebhookTimeoutSec
	}
	if c.Events.MaxRetainedEvents <= 0 {
		c.Events.MaxRetainedEvents = d.Events.MaxRetainedEvents
	}
	if strings.TrimSpace(c.MQTT.SpoolDir) == "" {
		c.MQTT.SpoolDir = d.MQTT.SpoolDir
	}
	for i := range c.MQTT.Profiles {
		ApplyMQTTProfileDefaults(&c.MQTT.Profiles[i])
	}
	if c.Bridge.SpoolDir == "" {
		c.Bridge.SpoolDir = d.Bridge.SpoolDir
	}
	if c.Bridge.ClipTTLSeconds <= 0 {
		c.Bridge.ClipTTLSeconds = d.Bridge.ClipTTLSeconds
	}
	if c.Bridge.MaxPerNVR <= 0 {
		c.Bridge.MaxPerNVR = d.Bridge.MaxPerNVR
	}
	if c.Bridge.MaxLiveStreams <= 0 {
		c.Bridge.MaxLiveStreams = d.Bridge.MaxLiveStreams
	}
	if c.Scheduler.SchedulesFile == "" {
		c.Scheduler.SchedulesFile = d.Scheduler.SchedulesFile
	}
	if c.VMSUplink.SessionTTLHours <= 0 {
		c.VMSUplink.SessionTTLHours = d.VMSUplink.SessionTTLHours
	}
	if c.EventStore.RetentionDays <= 0 {
		c.EventStore.RetentionDays = d.EventStore.RetentionDays
	}
	if c.EventStore.MaxEvents <= 0 {
		c.EventStore.MaxEvents = d.EventStore.MaxEvents
	}
	if c.EventStore.MaxAuditRows <= 0 {
		c.EventStore.MaxAuditRows = d.EventStore.MaxAuditRows
	}
	if c.HAExport.DiscoveryPrefix == "" {
		c.HAExport.DiscoveryPrefix = d.HAExport.DiscoveryPrefix
	}
	if c.HAExport.BaseTopic == "" {
		c.HAExport.BaseTopic = d.HAExport.BaseTopic
	}
	if c.Kiosk.IdleLockMinutes <= 0 {
		c.Kiosk.IdleLockMinutes = d.Kiosk.IdleLockMinutes
	}
	if c.Updater.Channel == "" {
		c.Updater.Channel = d.Updater.Channel
	}
	if c.Updater.CheckIntervalMinutes <= 0 {
		c.Updater.CheckIntervalMinutes = d.Updater.CheckIntervalMinutes
	}
	if c.Talk.MaxBroadcastTargets <= 0 {
		c.Talk.MaxBroadcastTargets = d.Talk.MaxBroadcastTargets
	}
	if c.Forensic.MaxConcurrentJobs <= 0 {
		c.Forensic.MaxConcurrentJobs = d.Forensic.MaxConcurrentJobs
	}
	if c.IPRecovery.IntervalMinutes <= 0 {
		c.IPRecovery.IntervalMinutes = d.IPRecovery.IntervalMinutes
	}
}
