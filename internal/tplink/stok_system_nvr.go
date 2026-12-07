package tplink

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/mediaexport"
)

// SystemTelemetry holds hardware identity + live CPU/RAM/uptime counters.
type SystemTelemetry struct {
	Info            DeviceInfo
	CPUUsagePercent int
	MemoryTotalMB   int64
	MemoryFreeMB    int64
	UptimeSeconds   int64
}

// ClockTimeConfig holds TP-Link `system` (`clock_status`, `basic`, `dst`) fields.
type ClockTimeConfig struct {
	CurrentTime   string
	UnixTime      int64
	TimingMode    string // "ntp" | "manual"
	NTPServer     string
	NTPPort       int
	Timezone      string // e.g. "UTC+07:00"
	ZoneID        string // e.g. "Asia/Ho_Chi_Minh"
	DSTEnabled    bool
	DSTOffsetMin  int
	DSTStartMonth int
	DSTStartWeek  int
	DSTStartDay   int
	DSTStartHour  int
	DSTEndMonth   int
	DSTEndWeek    int
	DSTEndDay     int
	DSTEndHour    int
}

// AutoRebootConfig holds TP-Link `auto_reboot.common` schedule settings.
type AutoRebootConfig struct {
	Enabled     bool
	Day         string // "Everyday" | "Mon".."Sun"
	Time        string // "HH:MM"
	RandomRange int
}

// NetworkWANConfig holds wired/primary WAN interface settings (`network.wan`).
type NetworkWANConfig struct {
	Interface  string
	DHCP       bool
	IP         string
	Mask       string
	Gateway    string
	DNS1       string
	DNS2       string
	MAC        string
	MTU        int
	LinkStatus string
}

// UPnPMapping describes one UPnP port forwarding entry (`network.upnp`).
type UPnPMapping struct {
	ServiceName string
	Protocol    string
	InnerPort   int
	OuterPort   int
	Status      string
}

// NetworkServicesConfig aggregates HTTP/HTTPS/RTSP/ONVIF/UPnP/MTU settings.
type NetworkServicesConfig struct {
	HTTPPort     int
	HTTPEnabled  bool
	HTTPSPort    int
	HTTPSEnabled bool
	RTSPPort     int
	RTSPEnabled  bool
	RTSPAuth     string
	ONVIFPort    int
	ONVIFEnabled bool
	UPnPEnabled  bool
	UPnPMappings []UPnPMapping
	MTU          int
}

// WiFiStatus holds sanitized Wi-Fi station status (`wlan.sta_info` — NEVER contains PSK).
type WiFiStatus struct {
	Interface   string
	Enabled     bool
	Connected   bool
	SSID        string
	BSSID       string
	AuthMode    string
	Encryption  string
	SignalRSSI  int
	LinkQuality int
	IP          string
}

// CloudConfig holds sanitized TP-Link Cloud status (`cloud_config` — ZERO credentials).
type CloudConfig struct {
	Enabled      bool
	Online       bool
	Bound        bool
	Domain       string
	CloudType    string
	HasVerifCode bool
}

// UserAccount describes one sanitized device account (ZERO password/hash fields).
type UserAccount struct {
	ID       int
	Username string
	Group    string
	Reserved bool
	Enabled  bool
	Memo     string
}

// LogEntry describes one sanitized syslog audit entry.
type LogEntry struct {
	ID      int64
	Time    string
	Type    string
	User    string
	Client  string
	Content string
}

// SecurityConfig holds TP-Link security hardening parameters.
type SecurityConfig struct {
	DeviceName          string
	ONVIFEnabled        bool
	RTSPAuth            string // "digest" | "basic" | "none"
	LoginLockEnabled    bool
	LockLoginTimes      int
	LoginFailLockSec    int
	IPFilterEnabled     bool
	IPFilterMode        string // "allow" | "deny"
	SSHEnabled          bool
	TelnetEnabled       bool
	StreamEncryptEnable bool
	LoopOverwrite       bool
}

// ConfigBackupResult holds non-secret metadata from a config backup export.
type ConfigBackupResult struct {
	Format     string
	FileName   string
	SizeBytes  int
	SHA256     string
	Sections   []string
	ExportedAt time.Time
}

// HDDHealth holds TP-Link `harddisk_manage` disk & S.M.A.R.T. health counters.
type HDDHealth struct {
	ID                   string
	Name                 string
	Model                string
	Serial               string
	Firmware             string
	Bus                  string
	Status               string
	RWAttr               string
	CapacityMB           int64
	UsedMB               int64
	FreeMB               int64
	TemperatureC         int
	PowerOnHours         int64
	ReallocatedSectors   int64
	PendingSectors       int64
	UncorrectableSectors int64
	CRCErrors            int64
	SmartSupported       bool
	IsSD                 bool
	Attributes           []dahua.SMARTAttribute
}

// RecordPlanSlot represents one time slot inside a day's TP-Link `record_plan`.
type RecordPlanSlot struct {
	StartH     int
	StartM     int
	StopH      int
	StopM      int
	RecordType int // 0=continuous, 1=event/motion
}

// RecordPlan holds TP-Link `record_plan.chn<N>_channel` weekly recording schedule.
type RecordPlan struct {
	Enabled       bool
	LoopOverwrite bool
	AudioRecord   bool
	Days          [7][]RecordPlanSlot // 0=Mon..6=Sun
}

// NVRChannel holds sanitized metadata for one VIGI NVR channel (`chmng`).
// Security invariant: NEVER includes remote camera passwords.
type NVRChannel struct {
	Channel     int // 0-based
	DeviceID    string
	Name        string
	IP          string
	Port        int
	HTTPPort    int
	RTSPPort    int
	Protocol    string
	Vendor      string
	Model       string
	Username    string
	Enable      bool
	Online      bool
	PoE         bool
	BitrateKbps int
}

// NVRDiscoveredCamera describes one LAN IPC discovered by a VIGI NVR via `chmng.discover_device`.
type NVRDiscoveredCamera struct {
	IP          string
	Port        int
	HTTPPort    int
	RTSPPort    int
	Vendor      string
	Model       string
	MAC         string
	Serial      string
	Protocol    string
	Initialized bool
}

// NVRChannelManage carries add/edit parameters for VIGI NVR `chmng` (Password write-only).
type NVRChannelManage struct {
	Channel  int // 0-based
	Name     string
	IP       string
	Port     int
	HTTPPort int
	RTSPPort int
	Protocol string
	Username string
	Password string // write-only secret; NEVER logged or returned
	Enable   *bool
}

// GetDeviceInfo reads device identity via Plane 1 `device_info.basic_info` or Plane 2 ONVIF.
func (c *Client) GetDeviceInfo(ctx context.Context) (DeviceInfo, error) {
	if err := c.ensureAuth(ctx); err != nil {
		return DeviceInfo{}, err
	}
	if c.IsONVIFOnly() {
		ob, err := c.getONVIF(ctx)
		if err != nil {
			return DeviceInfo{}, err
		}
		info, err := ob.GetDeviceInfo(ctx)
		if err == nil {
			c.mu.Lock()
			c.devInfo = &info
			if info.IsNVR {
				c.isNVR = true
			}
			c.mu.Unlock()
		}
		return info, err
	}

	raw, err := c.DSGet(ctx, "device_info", map[string]any{
		"name": []string{"basic_info"},
	})
	if err != nil {
		return DeviceInfo{}, err
	}
	mod, err := decodeSectionMap(raw, "device_info")
	if err != nil {
		return DeviceInfo{}, err
	}
	bi, _ := mod["basic_info"].(map[string]any)
	if bi == nil {
		bi = mod
	}
	model := anyToString(bi["device_model"])
	devType := anyToString(bi["device_type"])
	serial := anyToString(bi["serial_number"])
	devID := anyToString(bi["dev_id"])
	if serial == "" {
		serial = devID
	}
	alias := anyToString(bi["device_alias"])
	name := anyToString(bi["device_name"])
	if name == "" {
		name = alias
	}
	if name == "" {
		name = model
	}
	info := DeviceInfo{
		Name:            name,
		Alias:           alias,
		Manufacturer:    "TP-Link",
		Model:           model,
		DeviceType:      devType,
		FirmwareVersion: anyToString(bi["sw_version"]),
		HardwareVersion: anyToString(bi["hw_version"]),
		SerialNumber:    serial,
		DeviceID:        devID,
		MAC:             anyToString(bi["mac"]),
		OEMID:           anyToString(bi["oem_id"]),
		Region:          anyToString(bi["region"]),
		IsNVR:           isNVRModel(model, devType),
	}
	c.mu.Lock()
	c.devInfo = &info
	if info.IsNVR {
		c.isNVR = true
	}
	c.mu.Unlock()
	return info, nil
}

// GetSerialNumber returns the hardware serial number (or dev_id fallback).
func (c *Client) GetSerialNumber(ctx context.Context) (string, error) {
	info, err := c.GetDeviceInfo(ctx)
	if err != nil {
		return "", err
	}
	if info.SerialNumber != "" {
		return info.SerialNumber, nil
	}
	return info.DeviceID, nil
}

// GetSystemTelemetry combines `device_info.basic_info` and VIGI `system.sys` runtime stats.
func (c *Client) GetSystemTelemetry(ctx context.Context) (SystemTelemetry, error) {
	info, err := c.GetDeviceInfo(ctx)
	if err != nil {
		return SystemTelemetry{}, err
	}
	out := SystemTelemetry{Info: info}
	if c.IsONVIFOnly() {
		return out, nil
	}
	if raw, serr := c.DSGet(ctx, "system", map[string]any{"name": []string{"sys"}}); serr == nil {
		if mod, derr := decodeSectionMap(raw, "system"); derr == nil {
			if sys, ok := mod["sys"].(map[string]any); ok {
				out.CPUUsagePercent = anyToInt(sys["cpu_usage"])
				out.MemoryTotalMB = anyToInt64(sys["mem_total_mb"])
				if out.MemoryTotalMB == 0 {
					if kb := anyToInt64(sys["mem_total"]); kb > 0 {
						out.MemoryTotalMB = kb / 1024
					}
				}
				out.MemoryFreeMB = anyToInt64(sys["mem_free_mb"])
				if out.MemoryFreeMB == 0 {
					if kb := anyToInt64(sys["mem_free"]); kb > 0 {
						out.MemoryFreeMB = kb / 1024
					}
				}
				out.UptimeSeconds = anyToInt64(sys["uptime"])
			}
		}
	}
	return out, nil
}

// GetClockAndTime reads `system` (`clock_status`, `basic`, `dst`).
func (c *Client) GetClockAndTime(ctx context.Context) (ClockTimeConfig, error) {
	raw, err := c.DSGet(ctx, "system", map[string]any{
		"name": []string{"clock_status", "basic", "dst"},
	})
	if err != nil {
		return ClockTimeConfig{}, err
	}
	mod, err := decodeSectionMap(raw, "system")
	if err != nil {
		return ClockTimeConfig{}, err
	}
	out := ClockTimeConfig{
		TimingMode: "ntp",
		NTPPort:    123,
	}
	if cs, ok := mod["clock_status"].(map[string]any); ok {
		out.UnixTime = anyToInt64(cs["seconds_from_1970"])
		out.CurrentTime = anyToString(cs["local_time"])
		if out.CurrentTime == "" && out.UnixTime > 0 {
			out.CurrentTime = time.Unix(out.UnixTime, 0).UTC().Format("2006-01-02 15:04:05")
		}
	}
	if basic, ok := mod["basic"].(map[string]any); ok {
		if tm := strings.ToLower(anyToString(basic["timing_mode"])); tm != "" {
			out.TimingMode = tm
		}
		out.NTPServer = anyToString(basic["ntp_svr"])
		if p := anyToInt(basic["ntp_port"]); p > 0 {
			out.NTPPort = p
		}
		out.Timezone = anyToString(basic["timezone"])
		out.ZoneID = anyToString(basic["zone_id"])
	}
	if dst, ok := mod["dst"].(map[string]any); ok {
		out.DSTEnabled = parseTPLinkBool(dst["enabled"])
		out.DSTOffsetMin = anyToInt(dst["offset"])
		if out.DSTEnabled && out.DSTOffsetMin == 0 {
			out.DSTOffsetMin = 60
		}
		out.DSTStartMonth = anyToInt(dst["start_month"])
		out.DSTStartWeek = anyToInt(dst["start_week"])
		out.DSTStartDay = anyToInt(dst["start_day"])
		out.DSTStartHour = anyToInt(dst["start_hour"])
		out.DSTEndMonth = anyToInt(dst["end_month"])
		out.DSTEndWeek = anyToInt(dst["end_week"])
		out.DSTEndDay = anyToInt(dst["end_day"])
		out.DSTEndHour = anyToInt(dst["end_hour"])
	}
	return out, nil
}

// SetClockAndTime writes `system` (`basic`, `dst`, and optional manual `clock_status`).
func (c *Client) SetClockAndTime(ctx context.Context, cfg ClockTimeConfig) error {
	basic := map[string]any{}
	if cfg.TimingMode != "" {
		basic["timing_mode"] = strings.ToLower(cfg.TimingMode)
	}
	if cfg.NTPServer != "" {
		basic["ntp_svr"] = cfg.NTPServer
	}
	if cfg.NTPPort > 0 {
		basic["ntp_port"] = strconv.Itoa(cfg.NTPPort)
	}
	if cfg.Timezone != "" {
		basic["timezone"] = cfg.Timezone
	}
	if cfg.ZoneID != "" {
		basic["zone_id"] = cfg.ZoneID
	}

	dst := map[string]any{
		"enabled": formatTPLinkOnOff(cfg.DSTEnabled),
	}
	if cfg.DSTOffsetMin > 0 {
		dst["offset"] = strconv.Itoa(cfg.DSTOffsetMin)
	}
	if cfg.DSTStartMonth > 0 {
		dst["start_month"] = strconv.Itoa(cfg.DSTStartMonth)
		dst["start_week"] = strconv.Itoa(cfg.DSTStartWeek)
		dst["start_day"] = strconv.Itoa(cfg.DSTStartDay)
		dst["start_hour"] = strconv.Itoa(cfg.DSTStartHour)
	}
	if cfg.DSTEndMonth > 0 {
		dst["end_month"] = strconv.Itoa(cfg.DSTEndMonth)
		dst["end_week"] = strconv.Itoa(cfg.DSTEndWeek)
		dst["end_day"] = strconv.Itoa(cfg.DSTEndDay)
		dst["end_hour"] = strconv.Itoa(cfg.DSTEndHour)
	}

	spec := map[string]any{
		"basic": basic,
		"dst":   dst,
	}
	if cfg.UnixTime > 0 && strings.EqualFold(cfg.TimingMode, "manual") {
		spec["clock_status"] = map[string]any{
			"seconds_from_1970": cfg.UnixTime,
		}
	}
	_, err := c.DSSet(ctx, "system", spec)
	return err
}

// Reboot triggers a remote reboot via Plane 1 `system.reboot` or Plane 2 ONVIF.
func (c *Client) Reboot(ctx context.Context) error {
	if err := c.ensureAuth(ctx); err != nil {
		return err
	}
	if c.IsONVIFOnly() {
		ob, err := c.getONVIF(ctx)
		if err != nil {
			return err
		}
		return ob.Reboot(ctx)
	}
	_, err := c.DSDo(ctx, "system", map[string]any{"reboot": "null"})
	return err
}

// GetAutoReboot reads scheduled maintenance reboot (`auto_reboot.common`).
func (c *Client) GetAutoReboot(ctx context.Context) (AutoRebootConfig, error) {
	if err := c.ensureAuth(ctx); err != nil {
		return AutoRebootConfig{}, err
	}
	if c.IsONVIFOnly() {
		return AutoRebootConfig{}, fmt.Errorf("tplink auto_reboot requires stok session: %w", ErrAuthorityDenied)
	}
	raw, err := c.DSGet(ctx, "auto_reboot", map[string]any{
		"name": []string{"common"},
	})
	if err != nil {
		return AutoRebootConfig{}, err
	}
	mod, err := decodeSectionMap(raw, "auto_reboot")
	if err != nil {
		return AutoRebootConfig{}, err
	}
	cm, _ := mod["common"].(map[string]any)
	if cm == nil {
		cm = mod
	}
	return AutoRebootConfig{
		Enabled:     parseTPLinkBool(cm["enabled"]),
		Day:         anyToString(cm["day"]),
		Time:        anyToString(cm["time"]),
		RandomRange: anyToInt(cm["random_range"]),
	}, nil
}

// SetAutoReboot writes scheduled maintenance reboot (`auto_reboot.common`).
func (c *Client) SetAutoReboot(ctx context.Context, cfg AutoRebootConfig) error {
	if err := c.ensureAuth(ctx); err != nil {
		return err
	}
	if c.IsONVIFOnly() {
		return fmt.Errorf("tplink auto_reboot requires stok session: %w", ErrAuthorityDenied)
	}
	day := cfg.Day
	if day == "" {
		day = "Everyday"
	}
	tStr := cfg.Time
	if tStr == "" {
		tStr = "03:00"
	}
	_, err := c.DSSet(ctx, "auto_reboot", map[string]any{
		"common": map[string]any{
			"enabled":      formatTPLinkOnOff(cfg.Enabled),
			"day":          day,
			"time":         tStr,
			"random_range": strconv.Itoa(cfg.RandomRange),
		},
	})
	return err
}

// GetNetwork reads `network` (`wan`, `dhcp`, `rtsp`, `onvif`, `upnp`, `http`, `https`).
func (c *Client) GetNetwork(ctx context.Context) (NetworkWANConfig, NetworkServicesConfig, error) {
	raw, err := c.DSGet(ctx, "network", map[string]any{
		"name": []string{"wan", "dhcp", "rtsp", "onvif", "upnp", "http", "https"},
	})
	if err != nil {
		return NetworkWANConfig{}, NetworkServicesConfig{}, err
	}
	mod, err := decodeSectionMap(raw, "network")
	if err != nil {
		return NetworkWANConfig{}, NetworkServicesConfig{}, err
	}
	wan := NetworkWANConfig{
		Interface: "eth0",
		MTU:       1500,
	}
	if w, ok := mod["wan"].(map[string]any); ok {
		if ifn := anyToString(w["interface"]); ifn != "" {
			wan.Interface = ifn
		}
		wType := strings.ToLower(anyToString(w["wan_type"]))
		wan.DHCP = wType == "dhcp" || parseTPLinkBool(w["dhcp"])
		wan.IP = anyToString(w["ipaddr"])
		if wan.IP == "" {
			wan.IP = anyToString(w["ip"])
		}
		wan.Mask = anyToString(w["netmask"])
		wan.Gateway = anyToString(w["gateway"])
		wan.DNS1 = anyToString(w["pri_dns"])
		wan.DNS2 = anyToString(w["snd_dns"])
		wan.MAC = anyToString(w["mac"])
		if mtu := anyToInt(w["mtu"]); mtu > 0 {
			wan.MTU = mtu
		}
		wan.LinkStatus = anyToString(w["status"])
	}
	if d, ok := mod["dhcp"].(map[string]any); ok {
		if wan.IP == "" {
			wan.IP = anyToString(d["ipaddr"])
		}
		if wan.Mask == "" {
			wan.Mask = anyToString(d["netmask"])
		}
		if wan.Gateway == "" {
			wan.Gateway = anyToString(d["gateway"])
		}
		if wan.DNS1 == "" {
			wan.DNS1 = anyToString(d["pri_dns"])
		}
		if wan.DNS2 == "" {
			wan.DNS2 = anyToString(d["snd_dns"])
		}
	}

	svc := NetworkServicesConfig{
		HTTPPort:     DefaultHTTPPort,
		HTTPSPort:    DefaultHTTPSPort,
		HTTPSEnabled: true,
		RTSPPort:     DefaultRTSPPort,
		RTSPEnabled:  true,
		RTSPAuth:     "digest",
		ONVIFPort:    DefaultONVIFPort,
		ONVIFEnabled: true,
		MTU:          wan.MTU,
	}
	if r, ok := mod["rtsp"].(map[string]any); ok {
		if p := anyToInt(r["port"]); p > 0 {
			svc.RTSPPort = p
		}
		if _, ok := r["enabled"]; ok {
			svc.RTSPEnabled = parseTPLinkBool(r["enabled"])
		}
		if auth := anyToString(r["auth_type"]); auth != "" {
			svc.RTSPAuth = auth
		}
	}
	if o, ok := mod["onvif"].(map[string]any); ok {
		if p := anyToInt(o["port"]); p > 0 {
			svc.ONVIFPort = p
		}
		if _, ok := o["enabled"]; ok {
			svc.ONVIFEnabled = parseTPLinkBool(o["enabled"])
		}
	}
	if h, ok := mod["http"].(map[string]any); ok {
		if p := anyToInt(h["port"]); p > 0 {
			svc.HTTPPort = p
		}
		if _, ok := h["enabled"]; ok {
			svc.HTTPEnabled = parseTPLinkBool(h["enabled"])
		}
	}
	if hs, ok := mod["https"].(map[string]any); ok {
		if p := anyToInt(hs["port"]); p > 0 {
			svc.HTTPSPort = p
		}
		if _, ok := hs["enabled"]; ok {
			svc.HTTPSEnabled = parseTPLinkBool(hs["enabled"])
		}
	}
	if u, ok := mod["upnp"].(map[string]any); ok {
		svc.UPnPEnabled = parseTPLinkBool(u["enabled"])
		if mps, ok := u["mappings"].([]any); ok {
			for _, item := range mps {
				if mm, ok := item.(map[string]any); ok {
					svc.UPnPMappings = append(svc.UPnPMappings, UPnPMapping{
						ServiceName: anyToString(mm["service"]),
						Protocol:    anyToString(mm["protocol"]),
						InnerPort:   anyToInt(mm["inner_port"]),
						OuterPort:   anyToInt(mm["outer_port"]),
						Status:      anyToString(mm["status"]),
					})
				}
			}
		}
	}
	return wan, svc, nil
}

// SetNetworkWAN writes wired IPv4/DHCP settings (`network.wan`).
func (c *Client) SetNetworkWAN(ctx context.Context, cfg NetworkWANConfig) error {
	if !cfg.DHCP {
		if !isValidIPv4(cfg.IP) || !isValidIPv4(cfg.Mask) {
			return fmt.Errorf("tplink SetNetworkWAN: valid IPv4 address and netmask required: %w", ErrInvalidParam)
		}
		if cfg.Gateway != "" && !isValidIPv4(cfg.Gateway) {
			return fmt.Errorf("tplink SetNetworkWAN: invalid gateway: %w", ErrInvalidParam)
		}
	}
	wanType := "static"
	if cfg.DHCP {
		wanType = "dhcp"
	}
	wan := map[string]any{
		"wan_type": wanType,
		"dhcp":     formatTPLinkOnOff(cfg.DHCP),
	}
	if !cfg.DHCP {
		wan["ipaddr"] = cfg.IP
		wan["netmask"] = cfg.Mask
		if cfg.Gateway != "" {
			wan["gateway"] = cfg.Gateway
		}
	}
	if cfg.DNS1 != "" {
		wan["pri_dns"] = cfg.DNS1
	}
	if cfg.DNS2 != "" {
		wan["snd_dns"] = cfg.DNS2
	}
	if cfg.MTU > 0 {
		wan["mtu"] = strconv.Itoa(cfg.MTU)
	}
	_, err := c.DSSet(ctx, "network", map[string]any{"wan": wan})
	return err
}

// SetNetworkServices updates service ports, UPnP, and MTU under `network`.
func (c *Client) SetNetworkServices(ctx context.Context, cfg NetworkServicesConfig) error {
	spec := map[string]any{
		"rtsp": map[string]any{
			"port":      strconv.Itoa(cfg.RTSPPort),
			"enabled":   formatTPLinkOnOff(cfg.RTSPEnabled),
			"auth_type": cfg.RTSPAuth,
		},
		"onvif": map[string]any{
			"port":    strconv.Itoa(cfg.ONVIFPort),
			"enabled": formatTPLinkOnOff(cfg.ONVIFEnabled),
		},
		"http": map[string]any{
			"port":    strconv.Itoa(cfg.HTTPPort),
			"enabled": formatTPLinkOnOff(cfg.HTTPEnabled),
		},
		"https": map[string]any{
			"port":    strconv.Itoa(cfg.HTTPSPort),
			"enabled": formatTPLinkOnOff(cfg.HTTPSEnabled),
		},
		"upnp": map[string]any{
			"enabled": formatTPLinkOnOff(cfg.UPnPEnabled),
		},
	}
	if cfg.MTU > 0 {
		spec["wan"] = map[string]any{"mtu": strconv.Itoa(cfg.MTU)}
	}
	_, err := c.DSSet(ctx, "network", spec)
	return err
}

func isValidIPv4(s string) bool {
	ip := net.ParseIP(strings.TrimSpace(s))
	return ip != nil && ip.To4() != nil
}

// GetWiFi reads sanitized Wi-Fi station info (`wlan.sta_info` — ZERO PSK returned).
func (c *Client) GetWiFi(ctx context.Context) (WiFiStatus, error) {
	if err := c.ensureAuth(ctx); err != nil {
		return WiFiStatus{}, err
	}
	if c.IsONVIFOnly() {
		return WiFiStatus{}, fmt.Errorf("tplink Wi-Fi config requires stok session: %w", ErrUnsupported)
	}
	raw, err := c.DSGet(ctx, "wlan", map[string]any{
		"name": []string{"sta_info"},
	})
	if err != nil {
		return WiFiStatus{}, err
	}
	mod, err := decodeSectionMap(raw, "wlan")
	if err != nil {
		return WiFiStatus{}, err
	}
	sta, _ := mod["sta_info"].(map[string]any)
	if sta == nil {
		return WiFiStatus{}, fmt.Errorf("tplink wlan.sta_info missing: %w", ErrUnsupported)
	}
	enabled := true
	if _, ok := sta["enabled"]; ok {
		enabled = parseTPLinkBool(sta["enabled"])
	}
	rssi := anyToInt(sta["rssi"])
	lq := anyToInt(sta["link_quality"])
	if lq == 0 && rssi != 0 {
		lq = rssiToQuality(rssi)
	}
	return WiFiStatus{
		Interface:   "wlan0",
		Enabled:     enabled,
		Connected:   parseTPLinkBool(sta["connected"]) || anyToString(sta["ssid"]) != "",
		SSID:        anyToString(sta["ssid"]),
		BSSID:       anyToString(sta["bssid"]),
		AuthMode:    anyToString(sta["auth"]),
		Encryption:  anyToString(sta["encryption"]),
		SignalRSSI:  rssi,
		LinkQuality: lq,
		IP:          anyToString(sta["ipaddr"]),
	}, nil
}

func rssiToQuality(rssi int) int {
	if rssi >= 0 && rssi <= 100 {
		return rssi
	}
	// Convert dBm (-100..-30) -> 0..100%.
	q := (rssi + 100) * 100 / 70
	if q < 0 {
		return 0
	}
	if q > 100 {
		return 100
	}
	return q
}

// SetWiFi configures Wi-Fi station credentials (`wlan.sta_info`).
func (c *Client) SetWiFi(ctx context.Context, ssid, authCred, encryption string) error {
	if err := c.ensureAuth(ctx); err != nil {
		return err
	}
	if c.IsONVIFOnly() {
		return fmt.Errorf("tplink SetWiFi requires stok session: %w", ErrUnsupported)
	}
	if strings.TrimSpace(ssid) == "" {
		return fmt.Errorf("tplink SetWiFi: SSID is required: %w", ErrInvalidParam)
	}
	sta := map[string]any{
		"enabled": "on",
		"ssid":    ssid,
	}
	if encryption != "" {
		sta["encryption"] = encryption
	}
	if authCred != "" {
		sta["password"] = authCred
	}
	_, err := c.DSSet(ctx, "wlan", map[string]any{"sta_info": sta})
	return err
}

// DisableWiFi disables the Wi-Fi station radio (`wlan.sta_info.enabled = "off"`).
func (c *Client) DisableWiFi(ctx context.Context) error {
	if err := c.ensureAuth(ctx); err != nil {
		return err
	}
	if c.IsONVIFOnly() {
		return fmt.Errorf("tplink DisableWiFi requires stok session: %w", ErrUnsupported)
	}
	_, err := c.DSSet(ctx, "wlan", map[string]any{
		"sta_info": map[string]any{
			"enabled": "off",
		},
	})
	return err
}

// ScanWiFi scans nearby access points via `wlan.scan_ap_list` / `wlan.ap_list`.
func (c *Client) ScanWiFi(ctx context.Context) ([]dahua.WiFiAP, error) {
	if err := c.ensureAuth(ctx); err != nil {
		return nil, err
	}
	if c.IsONVIFOnly() {
		return nil, fmt.Errorf("tplink ScanWiFi requires stok session: %w", ErrUnsupported)
	}
	raw, err := c.DSDo(ctx, "wlan", map[string]any{"scan_ap_list": "null"})
	if err != nil {
		raw, err = c.DSGet(ctx, "wlan", map[string]any{"table": []string{"ap_list"}})
		if err != nil {
			return nil, err
		}
	}
	mod, err := decodeSectionMap(raw, "wlan")
	if err != nil {
		return nil, err
	}
	var list []any
	if l, ok := mod["ap_list"].([]any); ok {
		list = l
	} else if scan, ok := mod["scan_ap_list"].(map[string]any); ok {
		list, _ = scan["ap_list"].([]any)
	}
	out := make([]dahua.WiFiAP, 0, len(list))
	for _, entry := range list {
		em, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		ssid := anyToString(em["ssid"])
		if ssid == "" {
			continue
		}
		auth := anyToString(em["auth"])
		if auth == "" {
			auth = anyToString(em["encryption"])
		}
		if auth == "" {
			auth = "WPA2-PSK"
		}
		out = append(out, dahua.WiFiAP{
			SSID:        ssid,
			BSSID:       anyToString(em["bssid"]),
			AuthMode:    auth,
			LinkQuality: rssiToQuality(anyToInt(em["rssi"])),
		})
	}
	return out, nil
}

// GetCloudConfig reads sanitized TP-Link Cloud status (`cloud_config`).
// Security invariant: raw cloud tokens/passwords/codes are NEVER returned.
func (c *Client) GetCloudConfig(ctx context.Context) (CloudConfig, error) {
	if err := c.ensureAuth(ctx); err != nil {
		return CloudConfig{}, err
	}
	if c.IsONVIFOnly() {
		return CloudConfig{}, fmt.Errorf("tplink cloud_config requires stok session: %w", ErrAuthorityDenied)
	}
	raw, err := c.DSGet(ctx, "cloud_config", map[string]any{
		"name": []string{"device_status", "cloud_info"},
	})
	if err != nil {
		return CloudConfig{}, err
	}
	mod, err := decodeSectionMap(raw, "cloud_config")
	if err != nil {
		return CloudConfig{}, err
	}
	out := CloudConfig{
		CloudType: "tplink-cloud",
	}
	if ds, ok := mod["device_status"].(map[string]any); ok {
		out.Bound = parseTPLinkBool(ds["bind_status"]) || strings.EqualFold(anyToString(ds["bind_status"]), "bound")
		out.Online = parseTPLinkBool(ds["connect_status"]) || strings.EqualFold(anyToString(ds["cloud_status"]), "online")
		if _, ok := ds["enabled"]; ok {
			out.Enabled = parseTPLinkBool(ds["enabled"])
		} else {
			out.Enabled = out.Bound || out.Online
		}
	}
	if ci, ok := mod["cloud_info"].(map[string]any); ok {
		if d := anyToString(ci["cloud_server"]); d != "" {
			out.Domain = d
		} else if d := anyToString(ci["domain"]); d != "" {
			out.Domain = d
		}
		if _, ok := ci["enabled"]; ok {
			out.Enabled = parseTPLinkBool(ci["enabled"])
		}
		if parseTPLinkBool(ci["has_verif_code"]) || anyToString(ci["bind_account"]) != "" {
			out.HasVerifCode = true
		}
	}
	return out, nil
}

// SetCloudConfig updates TP-Link Cloud toggle/domain (`cloud_config`).
func (c *Client) SetCloudConfig(ctx context.Context, enabled *bool, domain *string) error {
	if err := c.ensureAuth(ctx); err != nil {
		return err
	}
	if c.IsONVIFOnly() {
		return fmt.Errorf("tplink cloud_config requires stok session: %w", ErrAuthorityDenied)
	}
	ci := map[string]any{}
	if enabled != nil {
		ci["enabled"] = formatTPLinkOnOff(*enabled)
	}
	if domain != nil && strings.TrimSpace(*domain) != "" {
		ci["cloud_server"] = strings.TrimSpace(*domain)
	}
	_, err := c.DSSet(ctx, "cloud_config", map[string]any{"cloud_info": ci})
	return err
}

// GetUsers returns sanitized user accounts (`user_management` — ZERO password hashes!).
func (c *Client) GetUsers(ctx context.Context) ([]UserAccount, error) {
	if err := c.ensureAuth(ctx); err != nil {
		return nil, err
	}
	if c.IsONVIFOnly() {
		ob, err := c.getONVIF(ctx)
		if err != nil {
			return nil, err
		}
		users, err := ob.GetUsers(ctx)
		if err != nil {
			return nil, err
		}
		out := make([]UserAccount, 0, len(users))
		for i, u := range users {
			out = append(out, UserAccount{
				ID:       i + 1,
				Username: u.Username,
				Group:    u.UserLevel,
				Reserved: strings.EqualFold(u.UserLevel, "Administrator"),
				Enabled:  true,
			})
		}
		return out, nil
	}

	raw, err := c.DSGet(ctx, "user_management", map[string]any{
		"name":  []string{"third_account"},
		"table": []string{"user_list"},
	})
	if err != nil {
		return nil, err
	}
	mod, err := decodeSectionMap(raw, "user_management")
	if err != nil {
		return nil, err
	}
	var out []UserAccount
	seen := make(map[string]bool)
	if tbl, ok := mod["user_list"].([]any); ok {
		for i, entry := range tbl {
			em, ok := entry.(map[string]any)
			if !ok {
				continue
			}
			uname := anyToString(em["username"])
			if uname == "" {
				continue
			}
			seen[strings.ToLower(uname)] = true
			grp := anyToString(em["group"])
			if grp == "" {
				grp = anyToString(em["role"])
			}
			if grp == "" {
				if strings.EqualFold(uname, "admin") {
					grp = "Administrator"
				} else {
					grp = "User"
				}
			}
			out = append(out, UserAccount{
				ID:       i + 1,
				Username: uname,
				Group:    grp,
				Reserved: strings.EqualFold(uname, "admin") || strings.EqualFold(grp, "Administrator"),
				Enabled:  !strings.EqualFold(anyToString(em["enabled"]), "off"),
				Memo:     anyToString(em["memo"]),
			})
		}
	}
	if ta, ok := mod["third_account"].(map[string]any); ok {
		if uname := anyToString(ta["username"]); uname != "" && !seen[strings.ToLower(uname)] {
			out = append(out, UserAccount{
				ID:       len(out) + 1,
				Username: uname,
				Group:    "CameraAccount",
				Enabled:  !strings.EqualFold(anyToString(ta["enabled"]), "off"),
				Memo:     "RTSP/ONVIF third_account",
			})
		}
	}
	if len(out) == 0 {
		out = append(out, UserAccount{
			ID:       1,
			Username: c.loginUsername(),
			Group:    "Administrator",
			Reserved: true,
			Enabled:  true,
		})
	}
	return out, nil
}

// ChangeAdminPassword rotates the account credential via `user_management.change_admin_password`
// (or ONVIF SetUsers on Plane 2). Never echoes credentials.
func (c *Client) ChangeAdminPassword(ctx context.Context, newUser, newCred string) error {
	if newCred == "" {
		return fmt.Errorf("tplink ChangeAdminPassword: new credential required: %w", ErrInvalidParam)
	}
	if err := c.ensureAuth(ctx); err != nil {
		return err
	}
	targetUser := strings.TrimSpace(newUser)
	if targetUser == "" {
		targetUser = c.loginUsername()
	}
	if c.IsONVIFOnly() {
		ob, err := c.getONVIF(ctx)
		if err != nil {
			return err
		}
		if err := ob.SetUsers(ctx, []ONVIFUser{{Username: targetUser, Password: newCred, UserLevel: "Administrator"}}); err != nil {
			return err
		}
		c.mu.Lock()
		c.password = newCred
		c.mu.Unlock()
		return nil
	}

	c.mu.Lock()
	oldCred := c.password
	authGen := c.authGen
	c.mu.Unlock()

	var oldHash, newHash string
	if authGen == AuthGenV3 {
		oldHash = HashPasswordSHA256(oldCred)
		newHash = HashPasswordSHA256(newCred)
	} else {
		oldHash = HashPasswordMD5(oldCred)
		newHash = HashPasswordMD5(newCred)
	}

	_, err := c.DSDo(ctx, "user_management", map[string]any{
		"change_admin_password": map[string]any{
			"username": targetUser,
			"old_pwd":  oldHash,
			"new_pwd":  newHash,
		},
	})
	if err != nil {
		return err
	}
	c.mu.Lock()
	c.password = newCred
	c.stok = "" // force fresh auth with rotated credential on next call
	c.mu.Unlock()
	return nil
}

// CreateUser creates a device user via `user_management.add_user` (or ONVIF CreateUsers).
func (c *Client) CreateUser(ctx context.Context, username, cred, group string) error {
	username = strings.TrimSpace(username)
	if username == "" || cred == "" {
		return fmt.Errorf("tplink CreateUser: username and credential required: %w", ErrInvalidParam)
	}
	if err := c.ensureAuth(ctx); err != nil {
		return err
	}
	if c.IsONVIFOnly() {
		ob, err := c.getONVIF(ctx)
		if err != nil {
			return err
		}
		return ob.CreateUsers(ctx, []ONVIFUser{{Username: username, Password: cred, UserLevel: group}})
	}
	grp := strings.TrimSpace(group)
	if grp == "" {
		grp = "User"
	}
	_, err := c.DSDo(ctx, "user_management", map[string]any{
		"add_user": map[string]any{
			"username": username,
			"password": HashPasswordSHA256(cred),
			"group":    grp,
		},
	})
	return err
}

// DeleteUser deletes a device user via `user_management.del_user` (or ONVIF DeleteUsers).
func (c *Client) DeleteUser(ctx context.Context, username string) error {
	username = strings.TrimSpace(username)
	if username == "" {
		return fmt.Errorf("tplink DeleteUser: username required: %w", ErrInvalidParam)
	}
	if err := c.ensureAuth(ctx); err != nil {
		return err
	}
	if c.IsONVIFOnly() {
		ob, err := c.getONVIF(ctx)
		if err != nil {
			return err
		}
		return ob.DeleteUsers(ctx, []string{username})
	}
	_, err := c.DSDo(ctx, "user_management", map[string]any{
		"del_user": map[string]any{
			"username": username,
		},
	})
	return err
}

// QueryLogs reads sanitized audit/system logs (`syslog`).
func (c *Client) QueryLogs(ctx context.Context, start, end time.Time, limit int) ([]LogEntry, error) {
	if err := c.ensureAuth(ctx); err != nil {
		return nil, err
	}
	if c.IsONVIFOnly() {
		return nil, fmt.Errorf("tplink syslog requires stok session: %w", ErrAuthorityDenied)
	}
	if limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}
	reqParams := map[string]any{"limit": limit}
	if !start.IsZero() {
		reqParams["start_time"] = start.UTC().Unix()
	}
	if !end.IsZero() {
		reqParams["end_time"] = end.UTC().Unix()
	}

	raw, err := c.DSDo(ctx, "syslog", map[string]any{"get_log_list": reqParams})
	if err != nil {
		if errors.Is(err, ErrUnsupported) {
			raw, err = c.DSGet(ctx, "syslog", map[string]any{"table": []string{"log_list"}})
		}
		if err != nil {
			return nil, err
		}
	}
	mod, err := decodeSectionMap(raw, "syslog")
	if err != nil {
		return nil, err
	}
	var list []any
	if l, ok := mod["log_list"].([]any); ok {
		list = l
	} else if gl, ok := mod["get_log_list"].(map[string]any); ok {
		list, _ = gl["log_list"].([]any)
	}
	out := make([]LogEntry, 0, len(list))
	for i, entry := range list {
		if len(out) >= limit {
			break
		}
		em, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		tStr := anyToString(em["time"])
		if tStr == "" {
			if ts := anyToInt64(em["timestamp"]); ts > 0 {
				tStr = time.Unix(ts, 0).UTC().Format("2006-01-02 15:04:05")
			}
		}
		out = append(out, LogEntry{
			ID:      int64(i + 1),
			Time:    tStr,
			Type:    anyToString(em["type"]),
			User:    anyToString(em["user"]),
			Client:  anyToString(em["ip"]),
			Content: anyToString(em["content"]),
		})
	}
	return out, nil
}

// GetSecurity reads device security hardening configuration (`security` / `ip_filter` + `network`).
func (c *Client) GetSecurity(ctx context.Context) (SecurityConfig, error) {
	if err := c.ensureAuth(ctx); err != nil {
		return SecurityConfig{}, err
	}
	if c.IsONVIFOnly() {
		return SecurityConfig{}, fmt.Errorf("tplink security config requires stok session: %w", ErrAuthorityDenied)
	}
	out := SecurityConfig{
		RTSPAuth:     "digest",
		ONVIFEnabled: true,
	}
	if info, err := c.GetDeviceInfo(ctx); err == nil {
		out.DeviceName = info.Name
	}
	if _, svc, err := c.GetNetwork(ctx); err == nil {
		out.ONVIFEnabled = svc.ONVIFEnabled
		out.RTSPAuth = svc.RTSPAuth
	}
	if raw, err := c.DSGet(ctx, "security", map[string]any{
		"name": []string{"login_lock", "ip_filter", "access_control"},
	}); err == nil {
		if mod, derr := decodeSectionMap(raw, "security"); derr == nil {
			if ll, ok := mod["login_lock"].(map[string]any); ok {
				out.LoginLockEnabled = parseTPLinkBool(ll["enabled"])
				out.LockLoginTimes = anyToInt(ll["max_attempts"])
				out.LoginFailLockSec = anyToInt(ll["lock_time"])
			}
			if ipf, ok := mod["ip_filter"].(map[string]any); ok {
				out.IPFilterEnabled = parseTPLinkBool(ipf["enabled"])
				out.IPFilterMode = anyToString(ipf["mode"])
			}
			if ac, ok := mod["access_control"].(map[string]any); ok {
				out.SSHEnabled = parseTPLinkBool(ac["ssh"])
				out.TelnetEnabled = parseTPLinkBool(ac["telnet"])
				out.StreamEncryptEnable = parseTPLinkBool(ac["stream_encrypt"])
			}
		}
	}
	if raw, err := c.DSGet(ctx, "harddisk_manage", map[string]any{"name": []string{"harddisk"}}); err == nil {
		if mod, derr := decodeSectionMap(raw, "harddisk_manage"); derr == nil {
			if hd, ok := mod["harddisk"].(map[string]any); ok {
				out.LoopOverwrite = parseTPLinkBool(hd["loop"])
			}
		}
	}
	return out, nil
}

// SetSecurity updates TP-Link security controls (`security` + `network` + `harddisk_manage`).
func (c *Client) SetSecurity(ctx context.Context, cfg SecurityConfig) error {
	if err := c.ensureAuth(ctx); err != nil {
		return err
	}
	if c.IsONVIFOnly() {
		return fmt.Errorf("tplink SetSecurity requires stok session: %w", ErrAuthorityDenied)
	}
	_, err := c.DSSet(ctx, "security", map[string]any{
		"login_lock": map[string]any{
			"enabled":      formatTPLinkOnOff(cfg.LoginLockEnabled),
			"max_attempts": strconv.Itoa(cfg.LockLoginTimes),
			"lock_time":    strconv.Itoa(cfg.LoginFailLockSec),
		},
		"ip_filter": map[string]any{
			"enabled": formatTPLinkOnOff(cfg.IPFilterEnabled),
			"mode":    cfg.IPFilterMode,
		},
		"access_control": map[string]any{
			"ssh":            formatTPLinkOnOff(cfg.SSHEnabled),
			"telnet":         formatTPLinkOnOff(cfg.TelnetEnabled),
			"stream_encrypt": formatTPLinkOnOff(cfg.StreamEncryptEnable),
		},
	})
	if err != nil && !errors.Is(err, ErrUnsupported) {
		return err
	}
	return nil
}

// ExportConfigBackup exports a non-secret configuration backup archive (or JSON snapshot)
// and returns ONLY its SHA-256 digest, size, and section manifest — NEVER raw bytes or secrets.
func (c *Client) ExportConfigBackup(ctx context.Context) (ConfigBackupResult, error) {
	if err := c.ensureAuth(ctx); err != nil {
		return ConfigBackupResult{}, err
	}
	if c.IsONVIFOnly() {
		return ConfigBackupResult{}, fmt.Errorf("tplink ExportConfigBackup requires stok session: %w", ErrAuthorityDenied)
	}

	// Attempt native system.backup first.
	if raw, err := c.DSDo(ctx, "system", map[string]any{"backup": "null"}); err == nil {
		sum := sha256.Sum256(raw)
		return ConfigBackupResult{
			Format:     "tplink-stok-backup",
			FileName:   fmt.Sprintf("tplink-backup-%s.json", time.Now().UTC().Format("20060102-150405")),
			SizeBytes:  len(raw),
			SHA256:     hex.EncodeToString(sum[:]),
			Sections:   []string{"system.backup"},
			ExportedAt: time.Now().UTC(),
		}, nil
	}

	// Fallback: assemble a sanitized JSON snapshot of non-secret device modules.
	snapshot := map[string]any{}
	var sections []string
	if info, err := c.GetDeviceInfo(ctx); err == nil {
		snapshot["device_info"] = info
		sections = append(sections, "device_info")
	}
	if streams, err := c.ProbeAll(ctx); err == nil {
		snapshot["video"] = streams
		sections = append(sections, "video")
	}
	if wan, svc, err := c.GetNetwork(ctx); err == nil {
		snapshot["network"] = map[string]any{"wan": wan, "services": svc}
		sections = append(sections, "network")
	}
	if osd, err := c.GetOSDConfig(ctx, 0); err == nil {
		snapshot["osd"] = osd
		sections = append(sections, "osd")
	}
	if len(sections) == 0 {
		return ConfigBackupResult{}, fmt.Errorf("tplink ExportConfigBackup: no exportable modules: %w", ErrUnsupported)
	}
	blob, err := json.Marshal(snapshot)
	if err != nil {
		return ConfigBackupResult{}, err
	}
	sum := sha256.Sum256(blob)
	return ConfigBackupResult{
		Format:     "tplink-config-snapshot-json",
		FileName:   fmt.Sprintf("tplink-snapshot-%s.json", time.Now().UTC().Format("20060102-150405")),
		SizeBytes:  len(blob),
		SHA256:     hex.EncodeToString(sum[:]),
		Sections:   sections,
		ExportedAt: time.Now().UTC(),
	}, nil
}

// RestoreConfigSafe issues ONLY a soft/network-preserving factory reset.
// Safety invariant: NEVER issues a destructive full factory wipe — if firmware
// does not support network-preserving soft reset, returns ErrUnsupported.
func (c *Client) RestoreConfigSafe(ctx context.Context, preserveTables []string) ([]string, error) {
	if err := c.ensureAuth(ctx); err != nil {
		return nil, err
	}
	if c.IsONVIFOnly() {
		return nil, fmt.Errorf("tplink RestoreConfigSafe requires stok session: %w", ErrAuthorityDenied)
	}
	_, err := c.DSDo(ctx, "system", map[string]any{
		"soft_reset": map[string]any{
			"preserve_network": true,
			"mode":             "soft",
		},
	})
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{"Network": true}
	out := []string{"Network"}
	for _, t := range preserveTables {
		t = strings.TrimSpace(t)
		if t != "" && !seen[t] {
			seen[t] = true
			out = append(out, t)
		}
	}
	return out, nil
}

// parseCapacityMB converts TP-Link capacity strings like "128.0 GB", "59482 MB",
// "1.8 TB", or raw MB integers into megabytes.
func parseCapacityMB(v any) int64 {
	s := strings.TrimSpace(anyToString(v))
	if s == "" {
		return 0
	}
	upper := strings.ToUpper(s)
	mult := 1.0
	switch {
	case strings.HasSuffix(upper, "TB"):
		mult = 1024.0 * 1024.0
		upper = strings.TrimSpace(strings.TrimSuffix(upper, "TB"))
	case strings.HasSuffix(upper, "GB"):
		mult = 1024.0
		upper = strings.TrimSpace(strings.TrimSuffix(upper, "GB"))
	case strings.HasSuffix(upper, "MB"):
		mult = 1.0
		upper = strings.TrimSpace(strings.TrimSuffix(upper, "MB"))
	case strings.HasSuffix(upper, "KB"):
		mult = 1.0 / 1024.0
		upper = strings.TrimSpace(strings.TrimSuffix(upper, "KB"))
	case strings.HasSuffix(upper, "B"):
		mult = 1.0 / (1024.0 * 1024.0)
		upper = strings.TrimSpace(strings.TrimSuffix(upper, "B"))
	}
	f, err := strconv.ParseFloat(upper, 64)
	if err != nil || f < 0 {
		return 0
	}
	return int64(f * mult)
}

// GetStorageInfo reads microSD / SATA HDD status from `harddisk_manage.hd_info`.
func (c *Client) GetStorageInfo(ctx context.Context) ([]dahua.StorageDevice, error) {
	if err := c.ensureAuth(ctx); err != nil {
		return nil, err
	}
	if c.IsONVIFOnly() {
		return nil, fmt.Errorf("tplink storage requires stok session: %w", ErrAuthorityDenied)
	}
	disks, err := c.GetHDDHealth(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]dahua.StorageDevice, 0, len(disks))
	for _, d := range disks {
		stLow := strings.ToLower(strings.TrimSpace(d.Status))
		isErr := stLow == "error" || stLow == "offline" || stLow == "broken" || stLow == "abnormal"
		needFmt := stLow == "unformatted" || stLow == "uninitialized" || stLow == "need_format"
		rwType := "ReadWrite"
		switch strings.ToLower(strings.TrimSpace(d.RWAttr)) {
		case "ro", "read", "readonly", "r":
			rwType = "ReadOnly"
		case "redundant":
			rwType = "Redundant"
		}
		state := "Success"
		if isErr {
			state = "Error"
		} else if needFmt {
			state = "NeedFormat"
		}
		out = append(out, dahua.StorageDevice{
			Name:  d.Name,
			State: state,
			Details: []dahua.StorageDetail{
				{
					Path:         d.ID,
					Type:         rwType,
					TotalBytes:   d.CapacityMB * 1024 * 1024,
					UsedBytes:    d.UsedMB * 1024 * 1024,
					IsError:      isErr,
					IsNeedFormat: needFmt,
				},
			},
		})
	}
	return out, nil
}

// FormatStorage explicitly formats one storage disk/SD card (`harddisk_manage.format_hd`).
// Safety invariant: requires explicit non-empty diskID.
func (c *Client) FormatStorage(ctx context.Context, diskID string) error {
	diskID = strings.TrimSpace(diskID)
	if diskID == "" {
		return fmt.Errorf("tplink FormatStorage: disk ID is required: %w", ErrInvalidParam)
	}
	if err := c.ensureAuth(ctx); err != nil {
		return err
	}
	if c.IsONVIFOnly() {
		return fmt.Errorf("tplink FormatStorage requires stok session: %w", ErrAuthorityDenied)
	}
	_, err := c.DSDo(ctx, "harddisk_manage", map[string]any{
		"format_hd": map[string]any{
			"disk_id": diskID,
		},
	})
	return err
}

// SetStorageWorkMode changes disk R/W mode (`rw` | `ro` | `redundant`).
func (c *Client) SetStorageWorkMode(ctx context.Context, diskID, rwAttr string) error {
	diskID = strings.TrimSpace(diskID)
	if diskID == "" {
		return fmt.Errorf("tplink SetStorageWorkMode: disk ID required: %w", ErrInvalidParam)
	}
	if err := c.ensureAuth(ctx); err != nil {
		return err
	}
	if c.IsONVIFOnly() {
		return fmt.Errorf("tplink SetStorageWorkMode requires stok session: %w", ErrAuthorityDenied)
	}
	_, err := c.DSSet(ctx, "harddisk_manage", map[string]any{
		"hd_info": map[string]any{
			"disk_id": diskID,
			"rw_attr": rwAttr,
		},
	})
	return err
}

// SetStorageLoop toggles loop recording overwrite (`harddisk_manage.harddisk.loop`).
func (c *Client) SetStorageLoop(ctx context.Context, recycle bool) error {
	if err := c.ensureAuth(ctx); err != nil {
		return err
	}
	if c.IsONVIFOnly() {
		return fmt.Errorf("tplink SetStorageLoop requires stok session: %w", ErrAuthorityDenied)
	}
	_, err := c.DSSet(ctx, "harddisk_manage", map[string]any{
		"harddisk": map[string]any{
			"loop": formatTPLinkOnOff(recycle),
		},
	})
	return err
}

// GetHDDHealth reads disk inventory and S.M.A.R.T. health (`harddisk_manage`).
func (c *Client) GetHDDHealth(ctx context.Context) ([]HDDHealth, error) {
	if err := c.ensureAuth(ctx); err != nil {
		return nil, err
	}
	if c.IsONVIFOnly() {
		return nil, fmt.Errorf("tplink GetHDDHealth requires stok session: %w", ErrAuthorityDenied)
	}
	raw, err := c.DSGet(ctx, "harddisk_manage", map[string]any{
		"table": []string{"hd_info", "smart_info"},
		"name":  []string{"harddisk"},
	})
	if err != nil {
		return nil, err
	}
	mod, err := decodeSectionMap(raw, "harddisk_manage")
	if err != nil {
		return nil, err
	}

	smartByID := make(map[string]map[string]any)
	if smList, ok := mod["smart_info"].([]any); ok {
		for _, entry := range smList {
			if em, ok := entry.(map[string]any); ok {
				id := anyToString(em["disk_id"])
				if id != "" {
					smartByID[id] = em
				}
			}
		}
	}

	var out []HDDHealth
	parseDisk := func(idx int, em map[string]any) {
		id := anyToString(em["disk_id"])
		if id == "" {
			id = strconv.Itoa(idx + 1)
		}
		name := anyToString(em["name"])
		dType := strings.ToLower(anyToString(em["type"]))
		if name == "" {
			if dType == "local" || dType == "sd" || dType == "sdcard" || !c.IsNVR() {
				name = "sd" + id
			} else {
				name = "hdd" + id
			}
		}
		totalMB := parseCapacityMB(em["total_space"])
		freeMB := parseCapacityMB(em["free_space"])
		usedMB := parseCapacityMB(em["used_space"])
		if usedMB == 0 && totalMB > 0 && freeMB >= 0 && totalMB >= freeMB {
			usedMB = totalMB - freeMB
		}
		if freeMB == 0 && totalMB >= usedMB {
			freeMB = totalMB - usedMB
		}
		isSD := dType == "local" || dType == "sd" || dType == "sdcard" || strings.HasPrefix(strings.ToLower(name), "sd")
		bus := "SATA"
		if isSD {
			bus = "SD"
		}
		d := HDDHealth{
			ID:         id,
			Name:       name,
			Model:      anyToString(em["model"]),
			Serial:     anyToString(em["serial"]),
			Firmware:   anyToString(em["firmware"]),
			Bus:        bus,
			Status:     anyToString(em["status"]),
			RWAttr:     anyToString(em["rw_attr"]),
			CapacityMB: totalMB,
			UsedMB:     usedMB,
			FreeMB:     freeMB,
			IsSD:       isSD,
		}
		if sm, ok := smartByID[id]; ok {
			d.SmartSupported = true
			d.TemperatureC = anyToInt(sm["temperature"])
			d.PowerOnHours = anyToInt64(sm["power_on_hours"])
			d.ReallocatedSectors = anyToInt64(sm["reallocated_sectors"])
			d.PendingSectors = anyToInt64(sm["pending_sectors"])
			d.UncorrectableSectors = anyToInt64(sm["uncorrectable_sectors"])
			d.CRCErrors = anyToInt64(sm["crc_errors"])
			if attrs, ok := sm["attributes"].([]any); ok {
				for _, a := range attrs {
					if am, ok := a.(map[string]any); ok {
						d.Attributes = append(d.Attributes, dahua.SMARTAttribute{
							ID:        anyToInt(am["id"]),
							Name:      anyToString(am["name"]),
							Value:     anyToInt(am["value"]),
							Worst:     anyToInt(am["worst"]),
							Threshold: anyToInt(am["threshold"]),
							Raw:       anyToInt64(am["raw"]),
							Status:    anyToString(am["status"]),
						})
					}
				}
			}
		}
		out = append(out, d)
	}

	if hdList, ok := mod["hd_info"].([]any); ok {
		for i, entry := range hdList {
			if em, ok := entry.(map[string]any); ok {
				if _, hasStatus := em["status"]; hasStatus || em["disk_id"] != nil || em["total_space"] != nil {
					parseDisk(i, em)
					continue
				}
				// Tapo wraps as [{"hd_info_1": {...}}]
				keys := make([]string, 0, len(em))
				for k := range em {
					keys = append(keys, k)
				}
				sort.Strings(keys)
				for _, k := range keys {
					if inner, ok := em[k].(map[string]any); ok {
						parseDisk(i, inner)
					}
				}
			}
		}
	}
	return out, nil
}

var tplinkDayKeys = [7]string{
	"monday", "tuesday", "wednesday", "thursday", "friday", "saturday", "sunday",
}

func parseTPLinkRecordSlot(raw string) (RecordPlanSlot, bool) {
	// Format: "0000-2400,1" or "0800-1800,2" (1=continuous -> 0, 2=motion -> 1).
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return RecordPlanSlot{}, false
	}
	rangePart, typePart, _ := strings.Cut(raw, ",")
	startStr, endStr, ok := strings.Cut(strings.TrimSpace(rangePart), "-")
	if !ok {
		return RecordPlanSlot{}, false
	}
	parseHHMM := func(s string) (int, int, bool) {
		s = strings.ReplaceAll(strings.TrimSpace(s), ":", "")
		if len(s) != 4 {
			return 0, 0, false
		}
		hh, e1 := strconv.Atoi(s[:2])
		mm, e2 := strconv.Atoi(s[2:])
		if e1 != nil || e2 != nil || hh < 0 || hh > 24 || mm < 0 || mm > 59 {
			return 0, 0, false
		}
		return hh, mm, true
	}
	sh, sm, ok1 := parseHHMM(startStr)
	eh, em, ok2 := parseHHMM(endStr)
	if !ok1 || !ok2 {
		return RecordPlanSlot{}, false
	}
	recType := 0
	if strings.TrimSpace(typePart) == "2" || strings.EqualFold(strings.TrimSpace(typePart), "motion") || strings.EqualFold(strings.TrimSpace(typePart), "event") {
		recType = 1
	}
	return RecordPlanSlot{StartH: sh, StartM: sm, StopH: eh, StopM: em, RecordType: recType}, true
}

// GetRecordPlan reads weekly recording schedule (`record_plan.chn<ch1>_channel`).
func (c *Client) GetRecordPlan(ctx context.Context, ch0 int) (RecordPlan, error) {
	if err := c.ensureAuth(ctx); err != nil {
		return RecordPlan{}, err
	}
	if c.IsONVIFOnly() {
		return RecordPlan{}, fmt.Errorf("tplink record_plan requires stok session: %w", ErrAuthorityDenied)
	}
	secName := fmt.Sprintf("chn%d_channel", ch0+1)
	raw, err := c.DSGet(ctx, "record_plan", map[string]any{
		"name": []string{secName},
	})
	if err != nil {
		return RecordPlan{}, err
	}
	mod, err := decodeSectionMap(raw, "record_plan")
	if err != nil {
		return RecordPlan{}, err
	}
	sub, _ := mod[secName].(map[string]any)
	if sub == nil {
		sub, _ = mod["chn1_channel"].(map[string]any)
	}
	if sub == nil {
		return RecordPlan{}, fmt.Errorf("tplink record_plan.%s missing: %w", secName, ErrUnsupported)
	}

	out := RecordPlan{
		Enabled:       parseTPLinkBool(sub["enabled"]),
		LoopOverwrite: true,
		AudioRecord:   true,
	}
	if _, ok := sub["audio_record"]; ok {
		out.AudioRecord = parseTPLinkBool(sub["audio_record"])
	}
	for d, key := range tplinkDayKeys {
		if arr, ok := sub[key].([]any); ok {
			for _, item := range arr {
				if slot, ok := parseTPLinkRecordSlot(anyToString(item)); ok {
					out.Days[d] = append(out.Days[d], slot)
				}
			}
		}
	}
	if rawHD, herr := c.DSGet(ctx, "harddisk_manage", map[string]any{"name": []string{"harddisk"}}); herr == nil {
		if hdMod, derr := decodeSectionMap(rawHD, "harddisk_manage"); derr == nil {
			if hd, ok := hdMod["harddisk"].(map[string]any); ok {
				if _, hasLoop := hd["loop"]; hasLoop {
					out.LoopOverwrite = parseTPLinkBool(hd["loop"])
				}
			}
		}
	}
	return out, nil
}

// SetRecordPlan writes weekly recording schedule (`record_plan.chn<ch1>_channel`).
func (c *Client) SetRecordPlan(ctx context.Context, ch0 int, plan RecordPlan) error {
	if err := c.ensureAuth(ctx); err != nil {
		return err
	}
	if c.IsONVIFOnly() {
		return fmt.Errorf("tplink record_plan requires stok session: %w", ErrAuthorityDenied)
	}
	secName := fmt.Sprintf("chn%d_channel", ch0+1)
	sec := map[string]any{
		"enabled":      formatTPLinkOnOff(plan.Enabled),
		"audio_record": formatTPLinkOnOff(plan.AudioRecord),
	}
	for d, key := range tplinkDayKeys {
		arr := make([]string, 0, len(plan.Days[d]))
		for _, slot := range plan.Days[d] {
			tpType := 1
			if slot.RecordType == 1 {
				tpType = 2
			}
			arr = append(arr, fmt.Sprintf("%02d%02d-%02d%02d,%d", slot.StartH, slot.StartM, slot.StopH, slot.StopM, tpType))
		}
		sec[key] = arr
	}
	_, err := c.DSSet(ctx, "record_plan", map[string]any{
		secName: sec,
	})
	return err
}

// FindRecordings searches recorded segments via `playback.search_video_with_utc`
// (or Plane 2 ONVIF Profile G if on ONVIF-only).
func (c *Client) FindRecordings(ctx context.Context, ch0 int, start, end time.Time) ([]dahua.Recording, error) {
	if !end.After(start) {
		return nil, nil
	}
	if err := c.ensureAuth(ctx); err != nil {
		return nil, err
	}
	if c.IsONVIFOnly() {
		ob, err := c.getONVIF(ctx)
		if err != nil {
			return nil, err
		}
		return ob.FindRecordings(ctx, ch0, start, end)
	}

	raw, err := c.DSDo(ctx, "playback", map[string]any{
		"search_video_with_utc": map[string]any{
			"channel":     ch0,
			"start_time":  start.UTC().Unix(),
			"end_time":    end.UTC().Unix(),
			"start_index": 0,
			"end_index":   99,
		},
	})
	if err != nil {
		return nil, err
	}
	mod, err := decodeSectionMap(raw, "playback")
	if err != nil {
		return nil, err
	}
	var results []any
	if sub, ok := mod["search_video_results"].([]any); ok {
		results = sub
	} else if sr, ok := mod["search_video_with_utc"].(map[string]any); ok {
		results, _ = sr["search_video_results"].([]any)
	}

	out := make([]dahua.Recording, 0, len(results))
	for _, entry := range results {
		em, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		stUnix := anyToInt64(em["start_time"])
		etUnix := anyToInt64(em["end_time"])
		if stUnix <= 0 || etUnix <= stUnix {
			continue
		}
		recType := anyToString(em["type"])
		var evts []string
		if recType != "" {
			evts = []string{recType}
		}
		out = append(out, dahua.Recording{
			Channel:     ch0,
			StartTime:   time.Unix(stUnix, 0).UTC().Format("2006-01-02 15:04:05"),
			EndTime:     time.Unix(etUnix, 0).UTC().Format("2006-01-02 15:04:05"),
			Duration:    int(etUnix - stUnix),
			Type:        "mp4",
			VideoStream: "main",
			Events:      evts,
		})
	}
	return out, nil
}

// StreamPlaybackFast exports [start, end] on 0-based channel as MP4 via VIGI NVR
// RTSP replay (`/replay/<ch1>/1/avm?starttime=...&endtime=...`) using zero-CPU stream copy.
func (c *Client) StreamPlaybackFast(ctx context.Context, w io.Writer, ch0 int, start, end time.Time) error {
	c.mu.Lock()
	host, rtspPort, user, cred := c.host, c.rtspPort, c.username, c.password
	c.mu.Unlock()
	if rtspPort <= 0 {
		rtspPort = DefaultRTSPPort
	}
	durSec := end.Sub(start).Seconds()
	parallel := 2
	chunkSec := 60
	if durSec <= 65 {
		parallel = 1
		chunkSec = int(durSec) + 1
	}
	return mediaexport.FastMP4Range(ctx, w, start, end, chunkSec, func(cs, ce time.Time) string {
		return BuildRTSPPlaybackURL(host, rtspPort, user, cred, ch0, 0, cs, ce)
	}, true, parallel)
}

// StreamNative exports [start, end] on 0-based channel as MKV preserving video + G.711 audio.
func (c *Client) StreamNative(ctx context.Context, w io.Writer, ch0 int, start, end time.Time) error {
	c.mu.Lock()
	host, rtspPort, user, cred := c.host, c.rtspPort, c.username, c.password
	c.mu.Unlock()
	if rtspPort <= 0 {
		rtspPort = DefaultRTSPPort
	}
	durSec := end.Sub(start).Seconds()
	parallel := 2
	chunkSec := 60
	if durSec <= 65 {
		parallel = 1
		chunkSec = int(durSec) + 1
	}
	return mediaexport.FastNativeRange(ctx, w, start, end, chunkSec, func(cs, ce time.Time) string {
		return BuildRTSPPlaybackURL(host, rtspPort, user, cred, ch0, 0, cs, ce)
	}, parallel)
}

// PTZMove issues pan/tilt/zoom movement (`motor.move` / `motor.manual_move` or Plane 2 ONVIF).
func (c *Client) PTZMove(ctx context.Context, ch0 int, pan, tilt, zoom float64) error {
	if err := c.ensureAuth(ctx); err != nil {
		return err
	}
	if c.IsONVIFOnly() {
		ob, err := c.getONVIF(ctx)
		if err != nil {
			return err
		}
		return ob.PTZContinuousMove(ctx, ch0, pan, tilt, zoom)
	}
	if zoom != 0 && pan == 0 && tilt == 0 {
		step := int(zoom * 10)
		if step == 0 {
			if zoom > 0 {
				step = 1
			} else {
				step = -1
			}
		}
		_, err := c.DSDo(ctx, "motor", c.channelParamSpec(ch0, map[string]any{
			"lens_zoom": map[string]any{
				"zoom_step": strconv.Itoa(step),
			},
		}))
		return err
	}
	xCoord := int(pan * 10)
	yCoord := int(tilt * 10)
	if pan != 0 && xCoord == 0 {
		if pan > 0 {
			xCoord = 1
		} else {
			xCoord = -1
		}
	}
	if tilt != 0 && yCoord == 0 {
		if tilt > 0 {
			yCoord = 1
		} else {
			yCoord = -1
		}
	}
	_, err := c.DSDo(ctx, "motor", c.channelParamSpec(ch0, map[string]any{
		"move": map[string]any{
			"x_coord": strconv.Itoa(xCoord),
			"y_coord": strconv.Itoa(yCoord),
		},
	}))
	return err
}

// PTZStop halts active PTZ motion (`motor.stop` or Plane 2 ONVIF).
func (c *Client) PTZStop(ctx context.Context, ch0 int) error {
	if err := c.ensureAuth(ctx); err != nil {
		return err
	}
	if c.IsONVIFOnly() {
		ob, err := c.getONVIF(ctx)
		if err != nil {
			return err
		}
		return ob.PTZStop(ctx, ch0)
	}
	_, err := c.DSDo(ctx, "motor", c.channelParamSpec(ch0, map[string]any{
		"stop": "null",
	}))
	return err
}

// GetPTZPresets reads saved PTZ presets (`preset.preset` parallel arrays or list, or ONVIF).
func (c *Client) GetPTZPresets(ctx context.Context, ch0 int) ([]PTZPreset, error) {
	if err := c.ensureAuth(ctx); err != nil {
		return nil, err
	}
	if c.IsONVIFOnly() {
		ob, err := c.getONVIF(ctx)
		if err != nil {
			return nil, err
		}
		return ob.GetPTZPresets(ctx, ch0)
	}
	raw, err := c.DSGet(ctx, "preset", c.channelParamSpec(ch0, map[string]any{
		"name": []string{"preset"},
	}))
	if err != nil {
		return nil, err
	}
	mod, err := decodeSectionMap(raw, "preset")
	if err != nil {
		return nil, err
	}
	sub, _ := mod["preset"].(map[string]any)
	if sub == nil {
		sub = mod
	}

	var out []PTZPreset
	// Tapo/VIGI parallel array schema: {"id":["1","2"],"name":["Gate","Desk"],"position_pan":["0.1","0.5"],"position_tilt":["0.0","0.2"]}
	if ids, ok := sub["id"].([]any); ok {
		names, _ := sub["name"].([]any)
		pans, _ := sub["position_pan"].([]any)
		tilts, _ := sub["position_tilt"].([]any)
		for i, idVal := range ids {
			idStr := anyToString(idVal)
			idx, _ := strconv.Atoi(idStr)
			if idx <= 0 {
				idx = i + 1
			}
			p := PTZPreset{Index: idx, Token: idStr}
			if i < len(names) {
				p.Name = anyToString(names[i])
			}
			if i < len(pans) {
				p.Pan = anyToFloat(pans[i])
			}
			if i < len(tilts) {
				p.Tilt = anyToFloat(tilts[i])
			}
			out = append(out, p)
		}
		return out, nil
	}
	// Object-list schema fallback (VIGI NVR).
	if list, ok := sub["preset_list"].([]any); ok {
		for i, entry := range list {
			if em, ok := entry.(map[string]any); ok {
				idStr := anyToString(em["id"])
				idx, _ := strconv.Atoi(idStr)
				if idx <= 0 {
					idx = i + 1
				}
				out = append(out, PTZPreset{
					Index: idx,
					Token: idStr,
					Name:  anyToString(em["name"]),
					Pan:   anyToFloat(em["pan"]),
					Tilt:  anyToFloat(em["tilt"]),
					Zoom:  anyToFloat(em["zoom"]),
				})
			}
		}
	}
	return out, nil
}

// GotoPTZPreset moves PTZ to saved preset ID (`preset.goto_preset` or ONVIF).
func (c *Client) GotoPTZPreset(ctx context.Context, ch0 int, presetID string) error {
	if err := c.ensureAuth(ctx); err != nil {
		return err
	}
	if c.IsONVIFOnly() {
		ob, err := c.getONVIF(ctx)
		if err != nil {
			return err
		}
		return ob.GotoPTZPreset(ctx, ch0, presetID)
	}
	_, err := c.DSDo(ctx, "preset", c.channelParamSpec(ch0, map[string]any{
		"goto_preset": map[string]any{
			"id": presetID,
		},
	}))
	return err
}

// SetPTZPreset saves current PTZ position as preset (`preset.set_preset` or ONVIF).
func (c *Client) SetPTZPreset(ctx context.Context, ch0 int, presetID, name string) error {
	if err := c.ensureAuth(ctx); err != nil {
		return err
	}
	if c.IsONVIFOnly() {
		ob, err := c.getONVIF(ctx)
		if err != nil {
			return err
		}
		_, err = ob.SetPTZPreset(ctx, ch0, presetID, name)
		return err
	}
	if strings.TrimSpace(name) == "" {
		name = "Preset " + presetID
	}
	_, err := c.DSDo(ctx, "preset", c.channelParamSpec(ch0, map[string]any{
		"set_preset": map[string]any{
			"id":       presetID,
			"name":     name,
			"save_ptz": "1",
		},
	}))
	return err
}

// RemovePTZPreset deletes saved PTZ preset (`preset.remove_preset` or ONVIF).
func (c *Client) RemovePTZPreset(ctx context.Context, ch0 int, presetID string) error {
	if err := c.ensureAuth(ctx); err != nil {
		return err
	}
	if c.IsONVIFOnly() {
		ob, err := c.getONVIF(ctx)
		if err != nil {
			return err
		}
		return ob.RemovePTZPreset(ctx, ch0, presetID)
	}
	_, err := c.DSDo(ctx, "preset", c.channelParamSpec(ch0, map[string]any{
		"remove_preset": map[string]any{
			"id": []string{presetID},
		},
	}))
	return err
}

// GetNVRChannels enumerates VIGI NVR channels via `chmng` (ZERO passwords serialized!).
func (c *Client) GetNVRChannels(ctx context.Context) ([]NVRChannel, error) {
	if err := c.ensureAuth(ctx); err != nil {
		return nil, err
	}
	if c.IsONVIFOnly() {
		ob, err := c.getONVIF(ctx)
		if err != nil {
			return nil, err
		}
		rcs, err := ob.GetRemoteDevices(ctx)
		if err != nil {
			return nil, err
		}
		out := make([]NVRChannel, 0, len(rcs))
		for _, rc := range rcs {
			out = append(out, NVRChannel{
				Channel:  rc.Channel,
				DeviceID: strconv.Itoa(rc.Channel + 1),
				Name:     rc.Name,
				IP:       rc.Address,
				Port:     rc.Port,
				Protocol: "ONVIF",
				Vendor:   "TP-Link",
				Enable:   rc.Enable,
				Online:   rc.Enable,
			})
		}
		return out, nil
	}

	raw, err := c.DSGet(ctx, "chmng", map[string]any{
		"name":  []string{"chmng_info"},
		"table": []string{"channel_list"},
	})
	if err != nil {
		return nil, err
	}
	mod, err := decodeSectionMap(raw, "chmng")
	if err != nil {
		return nil, err
	}
	tbl, _ := mod["channel_list"].([]any)
	out := make([]NVRChannel, 0, len(tbl))
	for i, entry := range tbl {
		em, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		ch1 := anyToInt(em["channel"])
		if ch1 <= 0 {
			ch1 = anyToInt(em["ch_id"])
		}
		if ch1 <= 0 {
			ch1 = i + 1
		}
		stLow := strings.ToLower(anyToString(em["status"]))
		online := parseTPLinkBool(em["online"]) || stLow == "online" || stLow == "connected"
		proto := anyToString(em["protocol"])
		if proto == "" {
			proto = "VIGI"
		}
		vendor := anyToString(em["vendor"])
		if vendor == "" {
			vendor = "TP-Link"
		}
		out = append(out, NVRChannel{
			Channel:     ch1 - 1,
			DeviceID:    anyToString(em["dev_id"]),
			Name:        anyToString(em["name"]),
			IP:          anyToString(em["ip"]),
			Port:        anyToInt(em["port"]),
			HTTPPort:    anyToInt(em["http_port"]),
			RTSPPort:    anyToInt(em["rtsp_port"]),
			Protocol:    proto,
			Vendor:      vendor,
			Model:       anyToString(em["model"]),
			Username:    anyToString(em["username"]),
			Enable:      !strings.EqualFold(anyToString(em["enabled"]), "off"),
			Online:      online,
			PoE:         parseTPLinkBool(em["poe"]),
			BitrateKbps: anyToInt(em["bitrate"]),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Channel < out[j].Channel })
	return out, nil
}

// GetRemoteDevices maps VIGI NVR channels to dahua.RemoteChannel for RemoteDeviceLister.
func (c *Client) GetRemoteDevices(ctx context.Context) ([]dahua.RemoteChannel, error) {
	chs, err := c.GetNVRChannels(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]dahua.RemoteChannel, 0, len(chs))
	for _, ch := range chs {
		out = append(out, dahua.RemoteChannel{
			Channel: ch.Channel,
			Address: ch.IP,
			Port:    ch.Port,
			Name:    ch.Name,
			Enable:  ch.Enable,
		})
	}
	return out, nil
}

// DiscoverNVRCameras triggers LAN IPC discovery on a VIGI NVR (`chmng.discover_device`).
func (c *Client) DiscoverNVRCameras(ctx context.Context) ([]NVRDiscoveredCamera, error) {
	if err := c.ensureAuth(ctx); err != nil {
		return nil, err
	}
	if c.IsONVIFOnly() {
		return nil, fmt.Errorf("tplink DiscoverNVRCameras requires stok session: %w", ErrAuthorityDenied)
	}
	raw, err := c.DSDo(ctx, "chmng", map[string]any{
		"discover_device": "null",
	})
	if err != nil {
		return nil, err
	}
	mod, err := decodeSectionMap(raw, "chmng")
	if err != nil {
		return nil, err
	}
	var list []any
	if sub, ok := mod["discover_device"].(map[string]any); ok {
		list, _ = sub["device_list"].([]any)
	}
	if len(list) == 0 {
		list, _ = mod["device_list"].([]any)
	}
	out := make([]NVRDiscoveredCamera, 0, len(list))
	for _, entry := range list {
		em, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		out = append(out, NVRDiscoveredCamera{
			IP:          anyToString(em["ip"]),
			Port:        anyToInt(em["port"]),
			HTTPPort:    anyToInt(em["http_port"]),
			RTSPPort:    anyToInt(em["rtsp_port"]),
			Vendor:      anyToString(em["vendor"]),
			Model:       anyToString(em["model"]),
			MAC:         anyToString(em["mac"]),
			Serial:      anyToString(em["serial"]),
			Protocol:    anyToString(em["protocol"]),
			Initialized: parseTPLinkBool(em["initialized"]),
		})
	}
	return out, nil
}

// AddNVRChannel adds an IP camera to a VIGI NVR channel (`chmng.add_channel`).
func (c *Client) AddNVRChannel(ctx context.Context, item NVRChannelManage) error {
	if err := c.ensureAuth(ctx); err != nil {
		return err
	}
	if c.IsONVIFOnly() {
		return fmt.Errorf("tplink AddNVRChannel requires stok session: %w", ErrAuthorityDenied)
	}
	params := map[string]any{
		"channel":  item.Channel + 1,
		"name":     item.Name,
		"ip":       strings.TrimSpace(item.IP),
		"port":     item.Port,
		"protocol": item.Protocol,
		"username": item.Username,
	}
	if item.HTTPPort > 0 {
		params["http_port"] = item.HTTPPort
	}
	if item.RTSPPort > 0 {
		params["rtsp_port"] = item.RTSPPort
	}
	if item.Password != "" {
		params["password"] = item.Password
	}
	if item.Enable != nil {
		params["enabled"] = formatTPLinkOnOff(*item.Enable)
	}
	_, err := c.DSDo(ctx, "chmng", map[string]any{"add_channel": params})
	return err
}

// EditNVRChannel modifies an existing VIGI NVR channel (`chmng.edit_channel`).
func (c *Client) EditNVRChannel(ctx context.Context, item NVRChannelManage) error {
	if err := c.ensureAuth(ctx); err != nil {
		return err
	}
	if c.IsONVIFOnly() {
		return fmt.Errorf("tplink EditNVRChannel requires stok session: %w", ErrAuthorityDenied)
	}
	params := map[string]any{
		"channel": item.Channel + 1,
	}
	if item.Name != "" {
		params["name"] = item.Name
	}
	if item.IP != "" {
		params["ip"] = strings.TrimSpace(item.IP)
	}
	if item.Port > 0 {
		params["port"] = item.Port
	}
	if item.Protocol != "" {
		params["protocol"] = item.Protocol
	}
	if item.Username != "" {
		params["username"] = item.Username
	}
	if item.Password != "" {
		params["password"] = item.Password
	}
	if item.Enable != nil {
		params["enabled"] = formatTPLinkOnOff(*item.Enable)
	}
	_, err := c.DSDo(ctx, "chmng", map[string]any{"edit_channel": params})
	return err
}

// DeleteNVRChannel removes a camera from a VIGI NVR channel (`chmng.delete_channel`).
func (c *Client) DeleteNVRChannel(ctx context.Context, ch0 int) error {
	if err := c.ensureAuth(ctx); err != nil {
		return err
	}
	if c.IsONVIFOnly() {
		return fmt.Errorf("tplink DeleteNVRChannel requires stok session: %w", ErrAuthorityDenied)
	}
	_, err := c.DSDo(ctx, "chmng", map[string]any{
		"delete_channel": map[string]any{
			"channel": ch0 + 1,
		},
	})
	return err
}
