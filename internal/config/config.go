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
	Enabled                      bool   `yaml:"enabled"`
	APIKey                       string `yaml:"api_key"`
	AllowUnauthenticatedLoopback bool   `yaml:"allow_unauthenticated_loopback"`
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
	Bridge      BridgeConfig    `yaml:"bridge"`
	Scheduler   SchedulerConfig `yaml:"scheduler"`
	Proxy       ProxyConfig     `yaml:"proxy,omitempty"`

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
		Bridge: BridgeConfig{
			Enabled:        true,
			SpoolDir:       "/dev/shm/kspcam-clips",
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

// Save writes the Config to path as YAML atomically, encrypting Proxy.URL and
// Events secrets at rest.
func (c *Config) Save(path string) error {
	out := *c
	out.Proxy = encryptProxyForDisk(out.Proxy)
	out.Events = encryptEventsForDisk(out.Events)
	data, err := yaml.Marshal(&out)
	if err != nil {
		return fmt.Errorf("marshal config: %w", err)
	}
	return writeFileAtomic(path, data, 0o640)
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
	cfg.applyDefaults()
	if strings.HasPrefix(cfg.Proxy.URL, encPrefix) {
		if pt, derr := Decrypt(cfg.Proxy.URL); derr == nil {
			cfg.Proxy.URL = pt
		} else {
			log.Printf("config: failed to decrypt proxy.url: %v (clearing proxy url)", derr)
			cfg.Proxy.URL = ""
		}
	}
	decryptEventsSecrets(&cfg.Events)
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
}
