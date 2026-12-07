package raysharp

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ============================================================================
// 1. Login & System Info Endpoints
// ============================================================================

// LoginDeviceInfo holds capability and identity fields from /API/Login/DeviceInfo/Get.
type LoginDeviceInfo struct {
	DeviceType        string   `json:"device_type"`
	ChannelNum        int      `json:"channel_num"`
	EncodeTypeAbility []string `json:"encode_type_ability"`
	PTZAbility        bool     `json:"ptz_ability"`
	PasswordEnc       bool     `json:"password_enc"`
	IntelligentChns   []string `json:"intelligent_chn_arr"`
}

// LoginChannelItem represents one channel entry from /API/Login/ChannelInfo/Get.
type LoginChannelItem struct {
	Channel            string   `json:"channel"`
	ConnectStatus      string   `json:"connect_status"`
	ChannelName        string   `json:"channel_name"`
	Ability            []string `json:"ability"`
	IntelligentAbility []string `json:"intelligent_ability"`
}

// SystemChannelStat holds live bitrate/status metadata from /API/SystemInfo/Channel/Get.
type SystemChannelStat struct {
	Channel       int
	ChannelKey    string
	Name          string
	Status        string
	BitrateKbps   int
	VideoStandard string
}

// SystemNetworkStats holds live bandwidth metrics from /API/SystemInfo/Network/Get.
type SystemNetworkStats struct {
	TotalBandwidthMbps float64
	UsedBandwidthMbps  float64
	NetworkState       string
}

// GetLoginDeviceInfo queries POST /API/Login/DeviceInfo/Get.
func (c *Client) GetLoginDeviceInfo(ctx context.Context) (LoginDeviceInfo, error) {
	env, err := c.Call(ctx, "Login/DeviceInfo/Get", map[string]any{
		"support_new_schedule": true,
	})
	if err != nil {
		return LoginDeviceInfo{}, err
	}
	var raw map[string]any
	if err := json.Unmarshal(env.Data, &raw); err != nil {
		return LoginDeviceInfo{}, fmt.Errorf("raysharp Login/DeviceInfo/Get decode: %w", err)
	}
	info := LoginDeviceInfo{
		DeviceType:        flexAnyString(raw["device_type"]),
		ChannelNum:        flexAnyInt(raw["channel_num"]),
		EncodeTypeAbility: parseStringSliceAny(raw["encode_type_ability"]),
		IntelligentChns:   parseStringSliceAny(raw["intelligent_chn_arr"]),
	}
	if b, ok := raw["ptz_ability"].(bool); ok {
		info.PTZAbility = b
	} else if flexAnyInt(raw["ptz_ability"]) > 0 {
		info.PTZAbility = true
	}
	if b, ok := raw["password_enc"].(bool); ok {
		info.PasswordEnc = b
	}
	return info, nil
}

// GetLoginChannelInfo queries POST /API/Login/ChannelInfo/Get.
func (c *Client) GetLoginChannelInfo(ctx context.Context) ([]LoginChannelItem, error) {
	env, err := c.Call(ctx, "Login/ChannelInfo/Get", map[string]any{})
	if err != nil {
		return nil, err
	}
	var payload struct {
		ChannelParam struct {
			Items []LoginChannelItem `json:"items"`
		} `json:"channel_param"`
		ChannelInfo map[string]LoginChannelItem `json:"channel_info"`
	}
	if err := json.Unmarshal(env.Data, &payload); err != nil {
		return nil, fmt.Errorf("raysharp Login/ChannelInfo/Get decode: %w", err)
	}
	if len(payload.ChannelParam.Items) > 0 {
		return payload.ChannelParam.Items, nil
	}
	if len(payload.ChannelInfo) > 0 {
		out := make([]LoginChannelItem, 0, len(payload.ChannelInfo))
		for k, v := range payload.ChannelInfo {
			if v.Channel == "" {
				v.Channel = k
			}
			out = append(out, v)
		}
		sort.Slice(out, func(i, j int) bool {
			ai, _ := ParseChannelKey(out[i].Channel)
			aj, _ := ParseChannelKey(out[j].Channel)
			return ai < aj
		})
		return out, nil
	}
	return nil, nil
}

// GetLoginDevicePage queries POST /API/Login/DevicePage/Get (best-effort feature map).
func (c *Client) GetLoginDevicePage(ctx context.Context) (map[string]any, error) {
	env, err := c.Call(ctx, "Login/DevicePage/Get", map[string]any{})
	if err != nil {
		return nil, err
	}
	var raw map[string]any
	if err := json.Unmarshal(env.Data, &raw); err != nil {
		return nil, fmt.Errorf("raysharp Login/DevicePage/Get decode: %w", err)
	}
	return raw, nil
}

// GetSystemChannelInfo queries POST /API/SystemInfo/Channel/Get for live channel bitrates.
func (c *Client) GetSystemChannelInfo(ctx context.Context) (map[int]SystemChannelStat, error) {
	env, err := c.Call(ctx, "SystemInfo/Channel/Get", map[string]any{})
	if err != nil {
		return nil, err
	}
	var raw map[string]any
	if err := json.Unmarshal(env.Data, &raw); err != nil {
		return nil, fmt.Errorf("raysharp SystemInfo/Channel/Get decode: %w", err)
	}
	out := make(map[int]SystemChannelStat)
	parseItem := func(chKey string, m map[string]any) {
		chIdx, ok := ParseChannelKey(chKey)
		if !ok {
			return
		}
		br := flexAnyInt(m["bitrate"])
		if br == 0 {
			br = flexAnyInt(m["mainstream_bitrate"])
		}
		if br == 0 {
			if ms, ok := m["mainstream"].(map[string]any); ok {
				br = flexAnyInt(ms["bitrate"])
			}
		}
		out[chIdx] = SystemChannelStat{
			Channel:       chIdx,
			ChannelKey:    chKey,
			Name:          flexAnyString(m["channel_name"]),
			Status:        flexAnyString(m["status"]),
			BitrateKbps:   br,
			VideoStandard: flexAnyString(m["video_standard"]),
		}
	}
	if ci, ok := raw["channel_info"].(map[string]any); ok {
		for k, v := range ci {
			if m, ok := v.(map[string]any); ok {
				parseItem(k, m)
			}
		}
	}
	if arr, ok := raw["channel_list"].([]any); ok {
		for _, item := range arr {
			if m, ok := item.(map[string]any); ok {
				if ck := flexAnyString(m["channel"]); ck != "" {
					parseItem(ck, m)
				}
			}
		}
	}
	return out, nil
}

// GetSystemNetworkInfo queries POST /API/SystemInfo/Network/Get for NVR bandwidth metrics.
func (c *Client) GetSystemNetworkInfo(ctx context.Context) (SystemNetworkStats, error) {
	env, err := c.Call(ctx, "SystemInfo/Network/Get", map[string]any{})
	if err != nil {
		return SystemNetworkStats{}, err
	}
	var payload struct {
		Bandwidth struct {
			TotalBandwidth float64 `json:"total_bandwidth"`
			UsedBandwidth  float64 `json:"used_bandwidth"`
		} `json:"bandwidth"`
		NetworkState string `json:"network_state"`
	}
	if err := json.Unmarshal(env.Data, &payload); err != nil {
		return SystemNetworkStats{}, fmt.Errorf("raysharp SystemInfo/Network/Get decode: %w", err)
	}
	return SystemNetworkStats{
		TotalBandwidthMbps: payload.Bandwidth.TotalBandwidth,
		UsedBandwidthMbps:  payload.Bandwidth.UsedBandwidth,
		NetworkState:       strings.TrimSpace(payload.NetworkState),
	}, nil
}

// ============================================================================
// 2. Storage Disk Work Mode & Overwrite Toggle
// ============================================================================

func formatRaysharpDiskTypeWire(workMode string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(workMode)) {
	case "readwrite", "rw", "read_write", "readandwritedisk":
		return "ReadAndWriteDisk", nil
	case "readonly", "ro", "read_only", "readonlydisk":
		return "ReadOnlyDisk", nil
	case "redundant", "redundancy", "redundantdisk":
		return "RedundantDisk", nil
	default:
		return "", fmt.Errorf("raysharp: invalid disk workMode %q: %w", workMode, ErrInvalidParam)
	}
}

// SetDiskWorkMode sets a disk's R/W property (ReadAndWriteDisk | ReadOnlyDisk |
// RedundantDisk) via /API/StorageConfig/Disk/Control (editHDD), with fallback
// to GET-Modify-SET on /API/StorageConfig/Disk/Set if Disk/Control is unsupported.
func (c *Client) SetDiskWorkMode(ctx context.Context, diskID int, workMode string) error {
	if diskID <= 0 {
		return fmt.Errorf("raysharp: disk ID %d must be > 0: %w", diskID, ErrInvalidParam)
	}
	wireType, err := formatRaysharpDiskTypeWire(workMode)
	if err != nil {
		return err
	}
	_, ctrlErr := c.Call(ctx, "StorageConfig/Disk/Control", map[string]any{
		"operation_type": "editHDD",
		"Info": map[string]any{
			"id":        diskID,
			"disk_type": wireType,
		},
	})
	if ctrlErr == nil {
		return nil
	}
	if !errors.Is(ctrlErr, ErrUnsupported) {
		return ctrlErr
	}

	// Fallback: GET-Modify-SET on StorageConfig/Disk/Set.
	env, err := c.Call(ctx, "StorageConfig/Disk/Get", map[string]any{})
	if err != nil {
		return err
	}
	var raw map[string]any
	if err := json.Unmarshal(env.Data, &raw); err != nil {
		return fmt.Errorf("raysharp StorageConfig/Disk/Get decode: %w", err)
	}
	if list, ok := raw["disk_info"].([]any); ok {
		updated := false
		for i, item := range list {
			if m, ok := item.(map[string]any); ok {
				id := flexAnyInt(m["id"])
				if id <= 0 {
					id = i + 1
				}
				if id == diskID {
					m["disk_type"] = wireType
					list[i] = m
					updated = true
					break
				}
			}
		}
		if !updated && len(list) > 0 {
			return fmt.Errorf("raysharp: disk ID %d not found: %w", diskID, ErrInvalidParam)
		}
		raw["disk_info"] = list
	}
	_, err = c.Call(ctx, "StorageConfig/Disk/Set", raw)
	return err
}

// SetDiskOverwrite toggles cyclic recording overwrite ("Auto" vs "Off") via
// GET-Modify-SET on /API/StorageConfig/Disk/Set.
func (c *Client) SetDiskOverwrite(ctx context.Context, recycle bool) error {
	env, err := c.Call(ctx, "StorageConfig/Disk/Get", map[string]any{})
	if err != nil {
		return err
	}
	var raw map[string]any
	if err := json.Unmarshal(env.Data, &raw); err != nil {
		return fmt.Errorf("raysharp StorageConfig/Disk/Get decode: %w", err)
	}
	if recycle {
		raw["over_write"] = "Auto"
	} else {
		raw["over_write"] = "Off"
	}
	_, err = c.Call(ctx, "StorageConfig/Disk/Set", raw)
	return err
}

// ============================================================================
// 3. Cloud / P2P (Raysharp P2P via NetworkConfig/NetBase + SystemInfo/Base)
// ============================================================================

// CloudP2PConfig holds sanitized Raysharp P2P state (NEVER includes qrcode_str).
type CloudP2PConfig struct {
	Enabled      bool
	Online       bool
	P2PID        string
	NetworkState string
}

// GetCloudP2P reads p2p_switch from NetworkConfig/NetBase/Get and online status
// from SystemInfo/Base/Get. Raw qrcode_str is intentionally discarded.
func (c *Client) GetCloudP2P(ctx context.Context) (CloudP2PConfig, error) {
	netEnv, err := c.Call(ctx, "NetworkConfig/NetBase/Get", map[string]any{})
	if err != nil {
		return CloudP2PConfig{}, err
	}
	var netRaw map[string]any
	if err := json.Unmarshal(netEnv.Data, &netRaw); err != nil {
		return CloudP2PConfig{}, fmt.Errorf("raysharp NetBase/Get decode: %w", err)
	}
	enabled, _ := netRaw["p2p_switch"].(bool)

	var p2pID, netState string
	if base, bErr := c.GetSystemBase(ctx); bErr == nil {
		p2pID = strings.TrimSpace(base.P2PID)
		netState = strings.TrimSpace(base.NetworkState)
	}
	online := enabled && isRaysharpOnlineState(netState)
	if enabled && netState == "" && p2pID != "" {
		// Firmware without explicit network_state reports online when P2P ID is provisioned.
		online = true
	}
	return CloudP2PConfig{
		Enabled:      enabled,
		Online:       online,
		P2PID:        p2pID,
		NetworkState: netState,
	}, nil
}

func isRaysharpOnlineState(state string) bool {
	s := strings.ToLower(strings.TrimSpace(state))
	return s == "online" || s == "connected" || s == "normal" || s == "ok" || strings.Contains(s, "connect")
}

// SetCloudP2P updates p2p_switch via GET-Modify-SET on /API/NetworkConfig/NetBase/Set.
func (c *Client) SetCloudP2P(ctx context.Context, enable bool) (CloudP2PConfig, error) {
	netEnv, err := c.Call(ctx, "NetworkConfig/NetBase/Get", map[string]any{})
	if err != nil {
		return CloudP2PConfig{}, err
	}
	var netRaw map[string]any
	if err := json.Unmarshal(netEnv.Data, &netRaw); err != nil {
		return CloudP2PConfig{}, fmt.Errorf("raysharp NetBase/Get decode: %w", err)
	}
	netRaw["p2p_switch"] = enable
	if _, err := c.Call(ctx, "NetworkConfig/NetBase/Set", netRaw); err != nil {
		return CloudP2PConfig{}, err
	}
	return c.GetCloudP2P(ctx)
}

// ============================================================================
// 4. Network Advanced (NetBase ports/UPnP + https + Rtsp)
// ============================================================================

// NetPortEntry represents one row in NetworkConfig/NetBase.port[].
type NetPortEntry struct {
	Service         string `json:"service"` // "Web" | "Rtsp" | "Https" | "Client"
	Protocol        string `json:"protocol"`
	InternalPort    int    `json:"internal_port"`
	ExternalPort    int    `json:"external_port"`
	UPnPStatus      string `json:"upnp_status"`
	MappingStrategy string `json:"maping_strategy"`
	UPnP            bool   `json:"upnp"`
}

// NetworkAdvancedConfig aggregates Raysharp service ports, UPnP, HTTPS, and RTSP state.
type NetworkAdvancedConfig struct {
	HTTPPort         int
	RTSPPort         int
	HTTPSPort        int
	ClientPort       int
	UPnPEnabled      bool
	UPnPWorking      bool
	UPnPInnerIP      string
	UPnPOuterIP      string
	DefaultInterface string
	HTTPSEnabled     *bool
	RTSPEnabled      *bool
	Ports            []NetPortEntry
}

// NetworkAdvancedUpdate carries partial updates for SetNetworkAdvanced.
type NetworkAdvancedUpdate struct {
	HTTPPort     *int
	RTSPPort     *int
	HTTPSPort    *int
	ClientPort   *int
	UPnPEnabled  *bool
	HTTPSEnabled *bool
	RTSPEnabled  *bool
}

// GetNetworkAdvanced reads NetworkConfig/NetBase/Get, NetworkConfig/https/Get,
// and NetworkConfig/Rtsp/Get (best-effort where device-specific).
func (c *Client) GetNetworkAdvanced(ctx context.Context) (NetworkAdvancedConfig, error) {
	env, err := c.Call(ctx, "NetworkConfig/NetBase/Get", map[string]any{})
	if err != nil {
		return NetworkAdvancedConfig{}, err
	}
	var payload struct {
		Port       []NetPortEntry `json:"port"`
		ExternIP   string         `json:"extern_ip"`
		UPnPEnable *bool          `json:"upnp_enable"`
		WebPort    int            `json:"web_port"`
		RTSPPort   int            `json:"rtsp_port"`
		HTTPSPort  int            `json:"https_port"`
		ClientPort int            `json:"client_port"`
		Wan        map[string]any `json:"wan"`
		Lan1       map[string]any `json:"lan1"`
		Lan2       map[string]any `json:"lan2"`
	}
	if err := json.Unmarshal(env.Data, &payload); err != nil {
		return NetworkAdvancedConfig{}, fmt.Errorf("raysharp NetBase/Get decode: %w", err)
	}

	out := NetworkAdvancedConfig{
		HTTPPort:    payload.WebPort,
		RTSPPort:    payload.RTSPPort,
		HTTPSPort:   payload.HTTPSPort,
		ClientPort:  payload.ClientPort,
		UPnPOuterIP: NormalizeIPv4(payload.ExternIP),
		Ports:       payload.Port,
	}
	if payload.UPnPEnable != nil {
		out.UPnPEnabled = *payload.UPnPEnable
	}
	if payload.Wan != nil {
		out.DefaultInterface = "wan"
		out.UPnPInnerIP = NormalizeIPv4(flexAnyString(payload.Wan["ip_address"]))
	} else if payload.Lan1 != nil {
		out.DefaultInterface = "lan1"
		out.UPnPInnerIP = NormalizeIPv4(flexAnyString(payload.Lan1["ip_address"]))
	} else if payload.Lan2 != nil {
		out.DefaultInterface = "lan2"
		out.UPnPInnerIP = NormalizeIPv4(flexAnyString(payload.Lan2["ip_address"]))
	}

	for _, p := range payload.Port {
		switch strings.ToLower(strings.TrimSpace(p.Service)) {
		case "web", "http":
			if p.InternalPort > 0 {
				out.HTTPPort = p.InternalPort
			}
		case "rtsp":
			if p.InternalPort > 0 {
				out.RTSPPort = p.InternalPort
			}
		case "https":
			if p.InternalPort > 0 {
				out.HTTPSPort = p.InternalPort
			}
		case "client", "media", "internal":
			if p.InternalPort > 0 {
				out.ClientPort = p.InternalPort
			}
		}
		if p.UPnP {
			out.UPnPEnabled = true
		}
		st := strings.ToLower(strings.TrimSpace(p.UPnPStatus))
		if st == "active" || st == "ok" || st == "success" || st == "connected" || st == "effective" {
			out.UPnPWorking = true
		}
	}
	if out.HTTPPort == 0 {
		out.HTTPPort = 80
	}
	if out.RTSPPort == 0 {
		out.RTSPPort = 554
	}
	if out.HTTPSPort == 0 {
		out.HTTPSPort = 443
	}

	// Best-effort HTTPS enable flag.
	if hEnv, hErr := c.Call(ctx, "NetworkConfig/https/Get", map[string]any{}); hErr == nil {
		var hp struct {
			HTTPSEnable *bool `json:"https_enable"`
			Enable      *bool `json:"enable"`
		}
		if json.Unmarshal(hEnv.Data, &hp) == nil {
			if hp.HTTPSEnable != nil {
				out.HTTPSEnabled = hp.HTTPSEnable
			} else if hp.Enable != nil {
				out.HTTPSEnabled = hp.Enable
			}
		}
	}

	// Best-effort RTSP enable flag (IPC).
	if rEnv, rErr := c.Call(ctx, "NetworkConfig/Rtsp/Get", map[string]any{}); rErr == nil {
		var rp struct {
			RTSPEnable *bool `json:"rtsp_enable"`
			Enable     *bool `json:"enable"`
		}
		if json.Unmarshal(rEnv.Data, &rp) == nil {
			if rp.RTSPEnable != nil {
				out.RTSPEnabled = rp.RTSPEnable
			} else if rp.Enable != nil {
				out.RTSPEnabled = rp.Enable
			}
		}
	}
	return out, nil
}

// SetNetworkAdvanced applies port/UPnP/HTTPS/RTSP updates and reports whether a
// device reboot is recommended (true whenever a listener port changed).
func (c *Client) SetNetworkAdvanced(ctx context.Context, upd NetworkAdvancedUpdate) (NetworkAdvancedConfig, bool, error) {
	portChanged := false
	needNetBase := upd.HTTPPort != nil || upd.RTSPPort != nil || upd.HTTPSPort != nil || upd.ClientPort != nil || upd.UPnPEnabled != nil
	if needNetBase {
		env, err := c.Call(ctx, "NetworkConfig/NetBase/Get", map[string]any{})
		if err != nil {
			return NetworkAdvancedConfig{}, false, err
		}
		var raw map[string]any
		if err := json.Unmarshal(env.Data, &raw); err != nil {
			return NetworkAdvancedConfig{}, false, fmt.Errorf("raysharp NetBase/Get decode: %w", err)
		}
		if upd.UPnPEnabled != nil {
			if _, hasTop := raw["upnp_enable"]; hasTop {
				raw["upnp_enable"] = *upd.UPnPEnabled
			}
		}
		if ports, ok := raw["port"].([]any); ok {
			for i, item := range ports {
				pm, ok := item.(map[string]any)
				if !ok {
					continue
				}
				svc := strings.ToLower(flexAnyString(pm["service"]))
				curPort := flexAnyInt(pm["internal_port"])
				switch svc {
				case "web", "http":
					if upd.HTTPPort != nil && *upd.HTTPPort != curPort {
						pm["internal_port"] = *upd.HTTPPort
						portChanged = true
					}
				case "rtsp":
					if upd.RTSPPort != nil && *upd.RTSPPort != curPort {
						pm["internal_port"] = *upd.RTSPPort
						portChanged = true
					}
				case "https":
					if upd.HTTPSPort != nil && *upd.HTTPSPort != curPort {
						pm["internal_port"] = *upd.HTTPSPort
						portChanged = true
					}
				case "client", "media", "internal":
					if upd.ClientPort != nil && *upd.ClientPort != curPort {
						pm["internal_port"] = *upd.ClientPort
						portChanged = true
					}
				}
				if upd.UPnPEnabled != nil {
					pm["upnp"] = *upd.UPnPEnabled
				}
				ports[i] = pm
			}
			raw["port"] = ports
		} else {
			if upd.HTTPPort != nil {
				raw["web_port"] = *upd.HTTPPort
				portChanged = true
			}
			if upd.RTSPPort != nil {
				raw["rtsp_port"] = *upd.RTSPPort
				portChanged = true
			}
			if upd.HTTPSPort != nil {
				raw["https_port"] = *upd.HTTPSPort
				portChanged = true
			}
			if upd.ClientPort != nil {
				raw["client_port"] = *upd.ClientPort
				portChanged = true
			}
		}
		if _, err := c.Call(ctx, "NetworkConfig/NetBase/Set", raw); err != nil {
			return NetworkAdvancedConfig{}, false, err
		}
	}

	if upd.HTTPSEnabled != nil {
		if hEnv, err := c.Call(ctx, "NetworkConfig/https/Get", map[string]any{}); err == nil {
			var raw map[string]any
			if json.Unmarshal(hEnv.Data, &raw) == nil {
				if _, hasHE := raw["https_enable"]; hasHE {
					raw["https_enable"] = *upd.HTTPSEnabled
				} else {
					raw["enable"] = *upd.HTTPSEnabled
				}
				if _, err := c.Call(ctx, "NetworkConfig/https/Set", raw); err != nil {
					return NetworkAdvancedConfig{}, portChanged, err
				}
			}
		} else if !errors.Is(err, ErrUnsupported) {
			return NetworkAdvancedConfig{}, portChanged, err
		}
	}

	if upd.RTSPEnabled != nil {
		if rEnv, err := c.Call(ctx, "NetworkConfig/Rtsp/Get", map[string]any{}); err == nil {
			var raw map[string]any
			if json.Unmarshal(rEnv.Data, &raw) == nil {
				if _, hasRE := raw["rtsp_enable"]; hasRE {
					raw["rtsp_enable"] = *upd.RTSPEnabled
				} else {
					raw["enable"] = *upd.RTSPEnabled
				}
				if _, err := c.Call(ctx, "NetworkConfig/Rtsp/Set", raw); err != nil {
					return NetworkAdvancedConfig{}, portChanged, err
				}
			}
		} else if !errors.Is(err, ErrUnsupported) {
			return NetworkAdvancedConfig{}, portChanged, err
		}
	}

	after, err := c.GetNetworkAdvanced(ctx)
	return after, portChanged, err
}

// ============================================================================
// 5. Security Configuration (General, Disk Overwrite, NetBase Encrypt, IPFilter, Onvif, Rtsp)
// ============================================================================

// SecurityConfig aggregates Raysharp security settings across SystemConfig/General,
// StorageConfig/Disk, NetworkConfig/NetBase, IPFilter, Onvif, and Rtsp.
type SecurityConfig struct {
	DeviceName           string
	SessionTimeout       int
	RecycleRecord        bool
	StreamEncryptEnabled bool
	IPFilterEnabled      *bool
	IPFilterType         string // "Whitelist" | "Blacklist"
	ONVIFEnabled         *bool
	ONVIFAuth            string
	RTSPAuthMode         int // 0=None/Anonymous, 1=Basic/Digest
	AuthorityLimited     bool
	DeniedTables         []string
}

// SecurityUpdate carries partial updates for SetSecurity.
type SecurityUpdate struct {
	DeviceName           *string
	RecycleRecord        *bool
	StreamEncryptEnabled *bool
	IPFilterEnabled      *bool
	ONVIFEnabled         *bool
	RTSPAuthMode         *int
}

// GetSecurity reads Raysharp security settings with graceful degradation on IPC
// where Onvif or General may be absent or empty.
func (c *Client) GetSecurity(ctx context.Context) (SecurityConfig, error) {
	var sec SecurityConfig

	// 1. SystemConfig/General/Get (device_name, session_timeout)
	if gEnv, gErr := c.Call(ctx, "SystemConfig/General/Get", map[string]any{}); gErr == nil {
		var gp struct {
			DeviceName     string `json:"device_name"`
			SessionTimeout int    `json:"session_timeout"`
		}
		if json.Unmarshal(gEnv.Data, &gp) == nil {
			sec.DeviceName = strings.TrimSpace(gp.DeviceName)
			sec.SessionTimeout = gp.SessionTimeout
		}
	} else if errors.Is(gErr, ErrAuthorityDenied) {
		sec.AuthorityLimited = true
		sec.DeniedTables = append(sec.DeniedTables, "SystemConfig/General")
	}
	if sec.DeviceName == "" {
		if base, bErr := c.GetSystemBase(ctx); bErr == nil {
			sec.DeviceName = strings.TrimSpace(base.DeviceName)
		}
	}

	// 2. StorageConfig/Disk/Get (over_write -> RecycleRecord)
	if dl, dErr := c.GetStorageDisks(ctx); dErr == nil {
		ow := strings.ToLower(strings.TrimSpace(dl.OverWrite))
		sec.RecycleRecord = ow != "" && ow != "off" && ow != "close" && ow != "false"
	} else if errors.Is(dErr, ErrAuthorityDenied) {
		sec.AuthorityLimited = true
		sec.DeniedTables = append(sec.DeniedTables, "StorageConfig/Disk")
	}

	// 3. NetworkConfig/NetBase/Get (video_encrypt_transfer[])
	if nEnv, nErr := c.Call(ctx, "NetworkConfig/NetBase/Get", map[string]any{}); nErr == nil {
		var np struct {
			VideoEncryptTransfer []string `json:"video_encrypt_transfer"`
		}
		if json.Unmarshal(nEnv.Data, &np) == nil {
			sec.StreamEncryptEnabled = len(np.VideoEncryptTransfer) > 0
		}
	} else if errors.Is(nErr, ErrAuthorityDenied) {
		sec.AuthorityLimited = true
		sec.DeniedTables = append(sec.DeniedTables, "NetworkConfig/NetBase")
	}

	// 4. NetworkConfig/IPFilter/Get (enable, restricted_type)
	if fEnv, fErr := c.Call(ctx, "NetworkConfig/IPFilter/Get", map[string]any{}); fErr == nil {
		var fp struct {
			Enable         bool   `json:"enable"`
			RestrictedType string `json:"restricted_type"`
		}
		if json.Unmarshal(fEnv.Data, &fp) == nil {
			en := fp.Enable
			sec.IPFilterEnabled = &en
			sec.IPFilterType = strings.TrimSpace(fp.RestrictedType)
		}
	} else if errors.Is(fErr, ErrAuthorityDenied) {
		sec.AuthorityLimited = true
		sec.DeniedTables = append(sec.DeniedTables, "NetworkConfig/IPFilter")
	}

	// 5. NetworkConfig/Onvif/Get (NVR; 404 on some IPC)
	if oEnv, oErr := c.Call(ctx, "NetworkConfig/Onvif/Get", map[string]any{}); oErr == nil {
		var op struct {
			Enable         *bool  `json:"enable"`
			OnvifEnable    *bool  `json:"onvif_enable"`
			Authentication string `json:"authentication"`
		}
		if json.Unmarshal(oEnv.Data, &op) == nil {
			if op.Enable != nil {
				sec.ONVIFEnabled = op.Enable
			} else if op.OnvifEnable != nil {
				sec.ONVIFEnabled = op.OnvifEnable
			}
			sec.ONVIFAuth = strings.TrimSpace(op.Authentication)
		}
	} else if errors.Is(oErr, ErrAuthorityDenied) {
		sec.AuthorityLimited = true
		sec.DeniedTables = append(sec.DeniedTables, "NetworkConfig/Onvif")
	}

	// 6. NetworkConfig/Rtsp/Get (IPC; rtsp_check_flag / anonymous_login)
	if rEnv, rErr := c.Call(ctx, "NetworkConfig/Rtsp/Get", map[string]any{}); rErr == nil {
		var rp struct {
			RTSPCheckFlag  *bool `json:"rtsp_check_flag"`
			AnonymousLogin *bool `json:"anonymous_login"`
		}
		if json.Unmarshal(rEnv.Data, &rp) == nil {
			if rp.AnonymousLogin != nil && *rp.AnonymousLogin {
				sec.RTSPAuthMode = 0
			} else if rp.RTSPCheckFlag != nil && *rp.RTSPCheckFlag {
				sec.RTSPAuthMode = 1
			}
		}
	} else if errors.Is(rErr, ErrAuthorityDenied) {
		sec.AuthorityLimited = true
		sec.DeniedTables = append(sec.DeniedTables, "NetworkConfig/Rtsp")
	}

	return sec, nil
}

// SetSecurity applies partial updates across Raysharp security endpoints.
func (c *Client) SetSecurity(ctx context.Context, upd SecurityUpdate) (SecurityConfig, error) {
	if upd.DeviceName != nil {
		if gEnv, err := c.Call(ctx, "SystemConfig/General/Get", map[string]any{}); err == nil {
			var raw map[string]any
			if json.Unmarshal(gEnv.Data, &raw) == nil {
				raw["device_name"] = *upd.DeviceName
				if _, err := c.Call(ctx, "SystemConfig/General/Set", raw); err != nil {
					return SecurityConfig{}, err
				}
			}
		} else if !errors.Is(err, ErrUnsupported) {
			return SecurityConfig{}, err
		}
	}

	if upd.RecycleRecord != nil {
		if err := c.SetDiskOverwrite(ctx, *upd.RecycleRecord); err != nil {
			return SecurityConfig{}, err
		}
	}

	if upd.StreamEncryptEnabled != nil {
		nEnv, err := c.Call(ctx, "NetworkConfig/NetBase/Get", map[string]any{})
		if err != nil {
			return SecurityConfig{}, err
		}
		var raw map[string]any
		if err := json.Unmarshal(nEnv.Data, &raw); err != nil {
			return SecurityConfig{}, err
		}
		if *upd.StreamEncryptEnabled {
			raw["video_encrypt_transfer"] = []string{"RTSP", "Private"}
		} else {
			raw["video_encrypt_transfer"] = []string{}
		}
		if _, err := c.Call(ctx, "NetworkConfig/NetBase/Set", raw); err != nil {
			return SecurityConfig{}, err
		}
	}

	if upd.IPFilterEnabled != nil {
		fEnv, err := c.Call(ctx, "NetworkConfig/IPFilter/Get", map[string]any{})
		if err != nil {
			return SecurityConfig{}, err
		}
		var raw map[string]any
		if err := json.Unmarshal(fEnv.Data, &raw); err != nil {
			return SecurityConfig{}, err
		}
		raw["enable"] = *upd.IPFilterEnabled
		if _, err := c.Call(ctx, "NetworkConfig/IPFilter/Set", raw); err != nil {
			return SecurityConfig{}, err
		}
	}

	if upd.ONVIFEnabled != nil {
		oEnv, err := c.Call(ctx, "NetworkConfig/Onvif/Get", map[string]any{})
		if err != nil {
			return SecurityConfig{}, err
		}
		var raw map[string]any
		if err := json.Unmarshal(oEnv.Data, &raw); err != nil {
			return SecurityConfig{}, err
		}
		if _, hasOE := raw["onvif_enable"]; hasOE {
			raw["onvif_enable"] = *upd.ONVIFEnabled
		} else {
			raw["enable"] = *upd.ONVIFEnabled
		}
		if _, err := c.Call(ctx, "NetworkConfig/Onvif/Set", raw); err != nil {
			return SecurityConfig{}, err
		}
	}

	if upd.RTSPAuthMode != nil {
		if rEnv, err := c.Call(ctx, "NetworkConfig/Rtsp/Get", map[string]any{}); err == nil {
			var raw map[string]any
			if json.Unmarshal(rEnv.Data, &raw) == nil {
				authOn := *upd.RTSPAuthMode > 0
				if _, hasCF := raw["rtsp_check_flag"]; hasCF {
					raw["rtsp_check_flag"] = authOn
				}
				if _, hasAL := raw["anonymous_login"]; hasAL {
					raw["anonymous_login"] = !authOn
				}
				if _, err := c.Call(ctx, "NetworkConfig/Rtsp/Set", raw); err != nil {
					return SecurityConfig{}, err
				}
			}
		} else if !errors.Is(err, ErrUnsupported) {
			return SecurityConfig{}, err
		}
	}

	return c.GetSecurity(ctx)
}

// ============================================================================
// 6. Timezone & DST (/API/SystemConfig/DateTime + /API/SystemConfig/DST)
// ============================================================================

// DSTPoint represents a Raysharp DST transition boundary.
type DSTPoint struct {
	Month    int // 1..12
	WeekNo   int // 1..5 (5 = Last)
	WeekDate int // 0=Sun..6=Sat
	Hour     int // 0..23
	Minute   int // 0..59
}

// ZoneAndDSTConfig holds timezone and DST settings.
type ZoneAndDSTConfig struct {
	TimeZone   string // e.g. "GMT+07:00"
	OffsetHour int    // e.g. 7
	DSTEnabled bool
	DSTBiasMin int // 60 or 120
	DSTMode    string
	BeginPoint *DSTPoint
	EndPoint   *DSTPoint
}

// ZoneAndDSTUpdate carries partial updates for SetZoneAndDST.
type ZoneAndDSTUpdate struct {
	OffsetHour *int
	DSTEnabled *bool
	DSTBiasMin *int
	BeginPoint *DSTPoint
	EndPoint   *DSTPoint
}

var (
	raysharpMonths = []string{"Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"}
	raysharpWeeks  = []string{"1st", "2nd", "3rd", "4th", "Last"}
	raysharpDays   = []string{"Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"}
)

func parseRaysharpMonth(s string) int {
	low := strings.ToLower(strings.TrimSpace(s))
	for i, m := range raysharpMonths {
		if strings.ToLower(m) == low || strings.HasPrefix(low, strings.ToLower(m)) {
			return i + 1
		}
	}
	if n, err := strconv.Atoi(low); err == nil && n >= 1 && n <= 12 {
		return n
	}
	return 1
}

func formatRaysharpMonth(m int) string {
	if m < 1 || m > 12 {
		m = 1
	}
	return raysharpMonths[m-1]
}

func parseRaysharpWeek(s string) int {
	low := strings.ToLower(strings.TrimSpace(s))
	switch low {
	case "1st", "1", "first":
		return 1
	case "2nd", "2", "second":
		return 2
	case "3rd", "3", "third":
		return 3
	case "4th", "4", "fourth":
		return 4
	case "last", "5th", "5":
		return 5
	default:
		return 1
	}
}

func formatRaysharpWeek(w int) string {
	if w <= 1 {
		return "1st"
	}
	if w >= 5 {
		return "Last"
	}
	return raysharpWeeks[w-1]
}

func parseRaysharpWeekday(s string) int {
	low := strings.ToLower(strings.TrimSpace(s))
	for i, d := range raysharpDays {
		if strings.HasPrefix(low, strings.ToLower(d)) {
			return i
		}
	}
	if n, err := strconv.Atoi(low); err == nil && n >= 0 && n <= 6 {
		return n
	}
	return 0
}

func formatRaysharpWeekday(d int) string {
	if d < 0 || d > 6 {
		d = 0
	}
	return raysharpDays[d]
}

func parseHHMMSS(s string) (hour, min int) {
	parts := strings.Split(strings.TrimSpace(s), ":")
	if len(parts) >= 2 {
		hour, _ = strconv.Atoi(parts[0])
		min, _ = strconv.Atoi(parts[1])
	}
	return hour, min
}

// ParseGMTTimeZone parses "GMT+07:00" / "GMT-05:00" / "GMT+00:00" into signed hours east of UTC.
func ParseGMTTimeZone(tz string) int {
	s := strings.ToUpper(strings.TrimSpace(tz))
	s = strings.TrimPrefix(s, "GMT")
	s = strings.TrimPrefix(s, "UTC")
	s = strings.TrimSpace(s)
	if s == "" || s == "0" {
		return 0
	}
	sign := 1
	if strings.HasPrefix(s, "-") {
		sign = -1
		s = s[1:]
	} else if strings.HasPrefix(s, "+") {
		s = s[1:]
	}
	parts := strings.Split(s, ":")
	h, err := strconv.Atoi(parts[0])
	if err != nil {
		return 0
	}
	return sign * h
}

// FormatGMTTimeZone formats signed hours (-12..+13) into Raysharp's "GMT+07:00" enum.
func FormatGMTTimeZone(hours int) string {
	if hours < 0 {
		return fmt.Sprintf("GMT-%02d:00", -hours)
	}
	return fmt.Sprintf("GMT+%02d:00", hours)
}

// GetZoneAndDST queries /API/SystemConfig/DateTime/Get and /API/SystemConfig/DST/Get.
func (c *Client) GetZoneAndDST(ctx context.Context) (ZoneAndDSTConfig, error) {
	dtEnv, err := c.Call(ctx, "SystemConfig/DateTime/Get", map[string]any{})
	if err != nil {
		return ZoneAndDSTConfig{}, err
	}
	var dt struct {
		TimeZone string `json:"time_zone"`
	}
	_ = json.Unmarshal(dtEnv.Data, &dt)

	out := ZoneAndDSTConfig{
		TimeZone:   strings.TrimSpace(dt.TimeZone),
		OffsetHour: ParseGMTTimeZone(dt.TimeZone),
		DSTMode:    "Week",
	}

	if dstEnv, dErr := c.Call(ctx, "SystemConfig/DST/Get", map[string]any{}); dErr == nil {
		var dp struct {
			DSTEnable    bool   `json:"dst_enable"`
			TimeOffset   any    `json:"time_offset"` // 1|2 hours (int or "1Hour"|"2Hour")
			DSTMode      string `json:"dst_mode"`
			StartMonth   string `json:"start_month"`
			StartWeek    string `json:"start_week"`
			StartWeekday string `json:"start_weekday"`
			StartHour    string `json:"start_hour"`
			EndMonth     string `json:"end_month"`
			EndWeek      string `json:"end_week"`
			EndWeekday   string `json:"end_weekday"`
			EndHour      string `json:"end_hour"`
		}
		if json.Unmarshal(dstEnv.Data, &dp) == nil {
			out.DSTEnabled = dp.DSTEnable
			if dp.DSTMode != "" {
				out.DSTMode = dp.DSTMode
			}
			offHr := parseDSTOffsetHours(dp.TimeOffset)
			if dp.DSTEnable && offHr == 0 {
				offHr = 1
			}
			out.DSTBiasMin = offHr * 60
			if dp.StartMonth != "" {
				sh, sm := parseHHMMSS(dp.StartHour)
				out.BeginPoint = &DSTPoint{
					Month:    parseRaysharpMonth(dp.StartMonth),
					WeekNo:   parseRaysharpWeek(dp.StartWeek),
					WeekDate: parseRaysharpWeekday(dp.StartWeekday),
					Hour:     sh,
					Minute:   sm,
				}
			}
			if dp.EndMonth != "" {
				eh, em := parseHHMMSS(dp.EndHour)
				out.EndPoint = &DSTPoint{
					Month:    parseRaysharpMonth(dp.EndMonth),
					WeekNo:   parseRaysharpWeek(dp.EndWeek),
					WeekDate: parseRaysharpWeekday(dp.EndWeekday),
					Hour:     eh,
					Minute:   em,
				}
			}
		}
	}
	return out, nil
}

func parseDSTOffsetHours(v any) int {
	switch x := v.(type) {
	case float64:
		if int(x) >= 60 {
			return int(x) / 60
		}
		return int(x)
	case int:
		if x >= 60 {
			return x / 60
		}
		return x
	case string:
		s := strings.ToLower(strings.TrimSpace(x))
		s = strings.TrimSuffix(s, "hours")
		s = strings.TrimSuffix(s, "hour")
		s = strings.TrimSpace(s)
		n, _ := strconv.Atoi(s)
		if n >= 60 {
			return n / 60
		}
		return n
	default:
		return 0
	}
}

// SetZoneAndDST writes timezone via SystemConfig/DateTime/Set and DST rules via
// SystemConfig/DST/Set using GET-Modify-SET.
func (c *Client) SetZoneAndDST(ctx context.Context, upd ZoneAndDSTUpdate) (ZoneAndDSTConfig, error) {
	if upd.OffsetHour != nil {
		dtEnv, err := c.Call(ctx, "SystemConfig/DateTime/Get", map[string]any{})
		if err != nil {
			return ZoneAndDSTConfig{}, err
		}
		var raw map[string]any
		if err := json.Unmarshal(dtEnv.Data, &raw); err != nil {
			return ZoneAndDSTConfig{}, err
		}
		raw["time_zone"] = FormatGMTTimeZone(*upd.OffsetHour)
		if _, err := c.Call(ctx, "SystemConfig/DateTime/Set", raw); err != nil {
			return ZoneAndDSTConfig{}, err
		}
	}

	if upd.DSTEnabled != nil || upd.DSTBiasMin != nil || upd.BeginPoint != nil || upd.EndPoint != nil {
		dstEnv, err := c.Call(ctx, "SystemConfig/DST/Get", map[string]any{})
		if err != nil {
			return ZoneAndDSTConfig{}, err
		}
		var raw map[string]any
		if err := json.Unmarshal(dstEnv.Data, &raw); err != nil {
			return ZoneAndDSTConfig{}, err
		}
		if upd.DSTEnabled != nil {
			raw["dst_enable"] = *upd.DSTEnabled
		}
		if upd.DSTBiasMin != nil {
			hrs := 1
			if *upd.DSTBiasMin >= 90 {
				hrs = 2
			}
			if _, isStr := raw["time_offset"].(string); isStr {
				if hrs == 2 {
					raw["time_offset"] = "2Hour"
				} else {
					raw["time_offset"] = "1Hour"
				}
			} else {
				raw["time_offset"] = hrs
			}
		}
		if upd.BeginPoint != nil {
			raw["dst_mode"] = "Week"
			raw["start_month"] = formatRaysharpMonth(upd.BeginPoint.Month)
			raw["start_week"] = formatRaysharpWeek(upd.BeginPoint.WeekNo)
			raw["start_weekday"] = formatRaysharpWeekday(upd.BeginPoint.WeekDate)
			raw["start_hour"] = fmt.Sprintf("%02d:%02d:00", upd.BeginPoint.Hour, upd.BeginPoint.Minute)
		}
		if upd.EndPoint != nil {
			raw["dst_mode"] = "Week"
			raw["end_month"] = formatRaysharpMonth(upd.EndPoint.Month)
			raw["end_week"] = formatRaysharpWeek(upd.EndPoint.WeekNo)
			raw["end_weekday"] = formatRaysharpWeekday(upd.EndPoint.WeekDate)
			raw["end_hour"] = fmt.Sprintf("%02d:%02d:00", upd.EndPoint.Hour, upd.EndPoint.Minute)
		}
		if _, err := c.Call(ctx, "SystemConfig/DST/Set", raw); err != nil {
			return ZoneAndDSTConfig{}, err
		}
	}
	return c.GetZoneAndDST(ctx)
}

// ============================================================================
// 7. Dynamic Capabilities Synthesis
// ============================================================================

// DeviceCapabilities holds synthesized hardware abilities for a Raysharp NVR or IPC.
type DeviceCapabilities struct {
	Resolutions               []string
	VideoCodecs               []string
	AudioCodecs               []string
	HasWDR                    bool
	HasHLC                    bool
	HasSmartIR                bool
	HasPrivacyMask            bool
	PTZSupported              bool
	EventTypes                []string
	SupportsDeterrenceLight   bool
	SupportsDeterrenceSpeaker bool
	SupportsSMD               bool
	SupportsSmartTrack        bool
	SupportsLensMask          bool
	SupportsNVRChannels       bool
	SupportsExceptions        bool
}

// GetCapabilities aggregates Login/DeviceInfo/Get, Login/ChannelInfo/Get,
// StreamConfig/MainStream/Range, DeviceConfig/Audio/Range, ChannelConfig/ImageControl/Range,
// and Login/DevicePage/Get.
func (c *Client) GetCapabilities(ctx context.Context) (DeviceCapabilities, error) {
	caps := DeviceCapabilities{
		Resolutions: []string{},
		VideoCodecs: []string{},
		AudioCodecs: []string{},
		EventTypes:  []string{},
	}

	seenRes := map[string]bool{}
	seenCodec := map[string]bool{}
	seenAudio := map[string]bool{}
	seenEvent := map[string]bool{}
	addRes := func(s string) {
		s = strings.TrimSpace(s)
		if s != "" && !seenRes[s] {
			seenRes[s] = true
			caps.Resolutions = append(caps.Resolutions, s)
		}
	}
	addCodec := func(s string) {
		s = strings.TrimSpace(s)
		if s != "" && !seenCodec[s] {
			seenCodec[s] = true
			caps.VideoCodecs = append(caps.VideoCodecs, s)
		}
	}
	addAudio := func(s string) {
		s = normalizeRaysharpAudioCodec(s)
		if s != "" && !seenAudio[s] {
			seenAudio[s] = true
			caps.AudioCodecs = append(caps.AudioCodecs, s)
		}
	}
	addEvent := func(s string) {
		s = strings.TrimSpace(s)
		if s != "" && !seenEvent[s] {
			seenEvent[s] = true
			caps.EventTypes = append(caps.EventTypes, s)
		}
	}

	// 1. Login/DeviceInfo/Get
	devInfo, devErr := c.GetLoginDeviceInfo(ctx)
	if devErr == nil {
		for _, enc := range devInfo.EncodeTypeAbility {
			addCodec(enc)
		}
		if devInfo.PTZAbility {
			caps.PTZSupported = true
		}
		if devInfo.ChannelNum > 1 || strings.Contains(strings.ToUpper(devInfo.DeviceType), "NVR") || strings.Contains(strings.ToUpper(devInfo.DeviceType), "HDD") {
			caps.SupportsNVRChannels = true
			caps.SupportsExceptions = true
		}
	}

	// 2. Login/ChannelInfo/Get
	if chs, err := c.GetLoginChannelInfo(ctx); err == nil {
		if len(chs) > 1 {
			caps.SupportsNVRChannels = true
			caps.SupportsExceptions = true
		}
		for _, ch := range chs {
			for _, ab := range ch.Ability {
				switch strings.ToLower(strings.TrimSpace(ab)) {
				case "ptz":
					caps.PTZSupported = true
				case "floodlight", "whitelight", "redbluelight", "deterrence":
					caps.SupportsDeterrenceLight = true
				case "audioalarm", "siren", "speaker":
					caps.SupportsDeterrenceSpeaker = true
				case "cover", "videocover", "privacymask":
					caps.HasPrivacyMask = true
				case "privacyprotection":
					caps.SupportsLensMask = true
				}
			}
			for _, ia := range ch.IntelligentAbility {
				addEvent(ia)
				low := strings.ToLower(strings.TrimSpace(ia))
				if low == "pvd" || low == "humanvehicle" || low == "smd" {
					caps.SupportsSMD = true
				}
			}
		}
	}
	addEvent("MotionDetection")

	// 3. StreamConfig/MainStream/Range
	if sEnv, err := c.Call(ctx, "StreamConfig/MainStream/Range", map[string]any{}); err == nil {
		var rng struct {
			ChannelInfo struct {
				Items map[string]struct {
					Items struct {
						StreamInfo struct {
							Items []struct {
								Resolution struct {
									Items []string `json:"items"`
								} `json:"resolution"`
								VideoEncodeType struct {
									Items []string `json:"items"`
								} `json:"video_encode_type"`
							} `json:"items"`
						} `json:"streaminfo"`
						VideoEncodeType struct {
							Items []string `json:"items"`
						} `json:"video_encode_type"`
					} `json:"items"`
				} `json:"items"`
			} `json:"channel_info"`
		}
		if json.Unmarshal(sEnv.Data, &rng) == nil {
			for _, ci := range rng.ChannelInfo.Items {
				for _, vc := range ci.Items.VideoEncodeType.Items {
					addCodec(vc)
				}
				for _, si := range ci.Items.StreamInfo.Items {
					for _, r := range si.Resolution.Items {
						w, h := ParseResolution(r)
						if w > 0 && h > 0 {
							addRes(fmt.Sprintf("%dx%d", w, h))
						}
					}
					for _, vc := range si.VideoEncodeType.Items {
						addCodec(vc)
					}
				}
			}
		}
	}

	// 4. DeviceConfig/Audio/Range
	if aEnv, err := c.Call(ctx, "DeviceConfig/Audio/Range", map[string]any{}); err == nil {
		var rng struct {
			ChannelInfo struct {
				Items map[string]struct {
					Items struct {
						AudioType struct {
							Items []string `json:"items"`
						} `json:"audio_type"`
					} `json:"items"`
				} `json:"items"`
			} `json:"channel_info"`
		}
		if json.Unmarshal(aEnv.Data, &rng) == nil {
			for _, ci := range rng.ChannelInfo.Items {
				for _, ac := range ci.Items.AudioType.Items {
					addAudio(ac)
				}
			}
		}
	}
	if len(caps.AudioCodecs) == 0 {
		addAudio("G711A")
		addAudio("G711U")
	}

	// 5. ChannelConfig/ImageControl/Range (WDR / HLC / SmartIR)
	if iEnv, err := c.Call(ctx, "ChannelConfig/ImageControl/Range", map[string]any{}); err == nil {
		body := strings.ToLower(string(iEnv.Data))
		if strings.Contains(body, `"wdr"`) || strings.Contains(body, `"dwdr"`) || strings.Contains(body, "backlight") {
			caps.HasWDR = true
		}
		if strings.Contains(body, `"hlc"`) {
			caps.HasHLC = true
		}
		if strings.Contains(body, "smart_ir") || strings.Contains(body, "smartir") || strings.Contains(body, "ir_led") {
			caps.HasSmartIR = true
		}
	}

	// 6. Login/DevicePage/Get (best-effort feature checks for NVR/Exception/PrivacyMask)
	if dp, err := c.GetLoginDevicePage(ctx); err == nil && len(dp) > 0 {
		rawBytes, _ := json.Marshal(dp)
		low := strings.ToLower(string(rawBytes))
		if strings.Contains(low, "videocover") || strings.Contains(low, "privacy_zone") {
			caps.HasPrivacyMask = true
		}
		if strings.Contains(low, "exception") {
			caps.SupportsExceptions = true
		}
		if strings.Contains(low, "ipchannel") {
			caps.SupportsNVRChannels = true
		}
		if strings.Contains(low, "autohumantrace") || strings.Contains(low, "smart_track") {
			caps.SupportsSmartTrack = true
		}
	}

	if !caps.HasPrivacyMask {
		caps.HasPrivacyMask = true // VideoCover is standard across Raysharp NVR & IPC
	}
	if len(caps.VideoCodecs) == 0 {
		addCodec("H.264")
		addCodec("H.265")
	}
	return caps, nil
}

// ============================================================================
// 8. NVR Channels Live, LAN Discovery & CRUD
// ============================================================================

// NVRChannelLive holds sanitized per-channel NVR slot metadata (ZERO password field).
type NVRChannelLive struct {
	Channel       int
	ChannelKey    string
	Name          string
	IP            string
	Port          int
	HTTPPort      int
	RTSPPort      int
	Protocol      string
	Vendor        string
	DeviceType    string
	Username      string
	Enable        bool
	PoE           bool
	Status        string // "Connected" | "Disconnected" | "Unconfigured"
	Online        bool
	VideoStandard string
	BitrateKbps   int
}

// NVRChannelsLive aggregates NVR capacity and live slot roster.
type NVRChannelsLive struct {
	TotalChannels  int
	ActiveChannels int
	Channels       []NVRChannelLive
}

// DiscoveredRemoteCamera represents one LAN camera returned by ChannelConfig/RemoteDev/Search.
type DiscoveredRemoteCamera struct {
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

// NVRChannelManageParams holds add/update/delete parameters for ChannelConfig/IPChannel/Set.
type NVRChannelManageParams struct {
	Action        string // "add" | "update" | "delete"
	Channel       int    // 0-based
	Name          string
	IP            string
	Port          int
	Protocol      string
	Username      string
	Secret        string // write-only; never logged or returned
	RemoteChannel int
	Enable        *bool
}

func isExplicitRaysharpIPCType(devType string) bool {
	u := strings.ToUpper(strings.TrimSpace(devType))
	return u == "IPC" || strings.Contains(u, "IP CAMERA") || strings.Contains(u, "IPCAMERA") ||
		strings.HasPrefix(u, "IPC-") || strings.HasPrefix(u, "IPC_")
}

func isRaysharpNVRType(devType string, chNum int) bool {
	if chNum > 1 {
		return true
	}
	u := strings.ToUpper(strings.TrimSpace(devType))
	if u == "" || isExplicitRaysharpIPCType(u) {
		return false
	}
	if strings.Contains(u, "NVR") || strings.Contains(u, "DVR") || strings.Contains(u, "XVR") || strings.Contains(u, "HDD") {
		return true
	}
	if len(u) >= 3 && u[0] == 'N' && u[1] >= '0' && u[1] <= '9' {
		return true
	}
	return false
}

// ensureNVRDevice ensures the device is a multi-channel NVR before calling
// NVR-only endpoints like ChannelConfig/IPChannel/Get, which silently stall
// until context deadline on standalone Raysharp IPC firmware (e.g. 6M019A).
func (c *Client) ensureNVRDevice(ctx context.Context) error {
	dt := strings.TrimSpace(c.DeviceType())
	chNum := 0
	if dt == "" {
		info, err := c.GetLoginDeviceInfo(ctx)
		if err != nil {
			if errors.Is(err, ErrAuthFailed) || errors.Is(err, ErrAuthorityDenied) {
				return err
			}
			dt = strings.TrimSpace(c.DeviceType())
		} else {
			chNum = info.ChannelNum
			if strings.TrimSpace(info.DeviceType) != "" {
				dt = strings.TrimSpace(info.DeviceType)
				c.mu.Lock()
				if c.devType == "" {
					c.devType = dt
				}
				c.mu.Unlock()
			} else {
				dt = strings.TrimSpace(c.DeviceType())
			}
		}
	}
	if isRaysharpNVRType(dt, chNum) {
		return nil
	}
	if dt != "" && !isExplicitRaysharpIPCType(dt) && chNum == 0 {
		if info, err := c.GetLoginDeviceInfo(ctx); err == nil {
			if isRaysharpNVRType(info.DeviceType, info.ChannelNum) {
				return nil
			}
			chNum = info.ChannelNum
			if strings.TrimSpace(info.DeviceType) != "" {
				dt = strings.TrimSpace(info.DeviceType)
			}
		}
	}
	if dt != "" || chNum == 1 {
		return fmt.Errorf("raysharp: NVR IPChannel/Get unsupported on non-NVR device (%q, channels=%d): %w", dt, chNum, ErrUnsupported)
	}
	return nil
}

// GetNVRChannelsLive merges ChannelConfig/IPChannel/Get + SystemInfo/Channel/Get +
// Login/ChannelInfo/Get into a sanitized NVR roster with ZERO passwords.
func (c *Client) GetNVRChannelsLive(ctx context.Context) (NVRChannelsLive, error) {
	if err := c.ensureNVRDevice(ctx); err != nil {
		return NVRChannelsLive{}, err
	}
	env, err := c.Call(ctx, "ChannelConfig/IPChannel/Get", map[string]any{})
	if err != nil {
		return NVRChannelsLive{}, err
	}
	var payload struct {
		ChannelInfo map[string]struct {
			State       string `json:"state"`
			IPAddress   string `json:"ip_address"`
			Port        int    `json:"port"`
			HTTPPort    int    `json:"http_port"`
			RTSPPort    int    `json:"rtsp_port"`
			ForwardPort int    `json:"forward_port"`
			Protocol    string `json:"protocol"`
			Vendor      string `json:"manufacturer"`
			DeviceType  string `json:"device_type"`
			ChannelName string `json:"channel_name"`
			Username    string `json:"username"`
			Enable      *bool  `json:"enable"`
			PoE         bool   `json:"poe"`
			PoEPort     int    `json:"poe_port"`
		} `json:"channel_info"`
	}
	if err := json.Unmarshal(env.Data, &payload); err != nil {
		return NVRChannelsLive{}, fmt.Errorf("raysharp IPChannel/Get decode: %w", err)
	}

	// Best-effort bitrate enrichment from SystemInfo/Channel/Get.
	statsByCh, _ := c.GetSystemChannelInfo(ctx)
	// Best-effort total channel count from Login/ChannelInfo/Get.
	loginChs, _ := c.GetLoginChannelInfo(ctx)

	total := len(payload.ChannelInfo)
	if len(loginChs) > total {
		total = len(loginChs)
	}
	out := NVRChannelsLive{
		TotalChannels: total,
		Channels:      make([]NVRChannelLive, 0, len(payload.ChannelInfo)),
	}

	for chKey, ch := range payload.ChannelInfo {
		chIdx, ok := ParseChannelKey(chKey)
		if !ok {
			continue
		}
		ip := NormalizeIPv4(ch.IPAddress)
		if ip == "0.0.0.0" {
			ip = ""
		}
		stateLow := strings.ToLower(strings.TrimSpace(ch.State))
		online := stateLow == "online" || stateLow == "connected"
		unconf := stateLow == "notconfigured" || stateLow == "unconfigured" || (ip == "" && !online)
		status := "Disconnected"
		switch {
		case online:
			status = "Connected"
			out.ActiveChannels++
		case unconf:
			status = "Unconfigured"
		}
		enable := !unconf
		if ch.Enable != nil {
			enable = *ch.Enable
		}
		name := strings.TrimSpace(ch.ChannelName)
		if name == "" {
			if st, ok := statsByCh[chIdx]; ok && st.Name != "" {
				name = st.Name
			}
		}
		bitrate := 0
		vidStd := ""
		if st, ok := statsByCh[chIdx]; ok {
			bitrate = st.BitrateKbps
			vidStd = st.VideoStandard
		}
		httpPort := ch.HTTPPort
		if httpPort == 0 && ch.ForwardPort > 0 {
			httpPort = ch.ForwardPort
		}
		vendor := strings.TrimSpace(ch.Vendor)
		if vendor == "" && strings.EqualFold(ch.Protocol, "Private") {
			vendor = "raysharp"
		}
		out.Channels = append(out.Channels, NVRChannelLive{
			Channel:       chIdx,
			ChannelKey:    chKey,
			Name:          name,
			IP:            ip,
			Port:          ch.Port,
			HTTPPort:      httpPort,
			RTSPPort:      ch.RTSPPort,
			Protocol:      strings.TrimSpace(ch.Protocol),
			Vendor:        vendor,
			DeviceType:    strings.TrimSpace(ch.DeviceType),
			Username:      strings.TrimSpace(ch.Username),
			Enable:        enable,
			PoE:           ch.PoE || ch.PoEPort > 0,
			Status:        status,
			Online:        online,
			VideoStandard: vidStd,
			BitrateKbps:   bitrate,
		})
	}
	sort.Slice(out.Channels, func(i, j int) bool { return out.Channels[i].Channel < out.Channels[j].Channel })
	return out, nil
}

// DiscoverNVRCameras invokes POST /API/ChannelConfig/RemoteDev/Search on the NVR.
func (c *Client) DiscoverNVRCameras(ctx context.Context) ([]DiscoveredRemoteCamera, error) {
	env, err := c.Call(ctx, "ChannelConfig/RemoteDev/Search", map[string]any{})
	if err != nil {
		return nil, err
	}
	var payload struct {
		DeviceInfo []map[string]any `json:"device_info"`
	}
	if err := json.Unmarshal(env.Data, &payload); err != nil {
		return nil, fmt.Errorf("raysharp RemoteDev/Search decode: %w", err)
	}
	out := make([]DiscoveredRemoteCamera, 0, len(payload.DeviceInfo))
	for _, m := range payload.DeviceInfo {
		ip := NormalizeIPv4(flexAnyString(m["ip"]))
		if ip == "" {
			ip = NormalizeIPv4(flexAnyString(m["ip_address"]))
		}
		if ip == "" {
			continue
		}
		vendor := flexAnyString(m["manufacturer"])
		if vendor == "" {
			vendor = flexAnyString(m["vendor"])
		}
		model := flexAnyString(m["device_type"])
		if model == "" {
			model = flexAnyString(m["model"])
		}
		serial := flexAnyString(m["serial_no"])
		if serial == "" {
			serial = flexAnyString(m["p2p_id"])
		}
		mac := strings.ReplaceAll(strings.ToLower(flexAnyString(m["mac_address"])), "-", ":")
		initd := true
		if b, ok := m["activated"].(bool); ok {
			initd = b
		} else if b, ok := m["initialized"].(bool); ok {
			initd = b
		}
		out = append(out, DiscoveredRemoteCamera{
			IP:          ip,
			Port:        flexAnyInt(m["port"]),
			HTTPPort:    flexAnyInt(m["http_port"]),
			RTSPPort:    flexAnyInt(m["rtsp_port"]),
			Vendor:      vendor,
			Model:       model,
			MAC:         mac,
			Serial:      serial,
			Protocol:    flexAnyString(m["protocol"]),
			Initialized: initd,
		})
	}
	return out, nil
}

// ManageNVRChannel adds, updates, or deletes an NVR IP channel slot via
// POST /API/ChannelConfig/IPChannel/Set.
func (c *Client) ManageNVRChannel(ctx context.Context, req NVRChannelManageParams) error {
	if req.Channel < 0 {
		return fmt.Errorf("raysharp NVR channel %d must be >= 0: %w", req.Channel, ErrInvalidParam)
	}
	chKey := ChannelKey(req.Channel)
	action := strings.ToLower(strings.TrimSpace(req.Action))
	switch action {
	case "delete":
		_, err := c.Call(ctx, "ChannelConfig/IPChannel/Set", map[string]any{
			"remove_ipc":   []string{chKey},
			"force_delete": true,
		})
		return err

	case "add", "update":
		entry := map[string]any{}
		if action == "update" {
			if curEnv, gErr := c.Call(ctx, "ChannelConfig/IPChannel/Get", map[string]any{}); gErr == nil {
				var cur struct {
					ChannelInfo map[string]map[string]any `json:"channel_info"`
				}
				if json.Unmarshal(curEnv.Data, &cur) == nil && cur.ChannelInfo[chKey] != nil {
					for k, v := range cur.ChannelInfo[chKey] {
						entry[k] = v
					}
				}
			}
		}
		if req.IP != "" {
			entry["ip_address"] = NormalizeIPv4(req.IP)
		}
		if req.Port > 0 {
			entry["port"] = req.Port
		} else if _, hasPort := entry["port"]; !hasPort {
			entry["port"] = 80
		}
		if req.Protocol != "" {
			entry["protocol"] = req.Protocol
		} else if _, hasProto := entry["protocol"]; !hasProto {
			entry["protocol"] = "Private"
		}
		if req.Name != "" {
			entry["channel_name"] = req.Name
		}
		if req.Username != "" {
			entry["username"] = req.Username
		}
		if req.Secret != "" {
			entry["password"] = req.Secret
		}
		if req.RemoteChannel > 0 {
			entry["remote_channel"] = req.RemoteChannel
		}
		if req.Enable != nil {
			entry["enable"] = *req.Enable
		} else if action == "add" {
			entry["enable"] = true
		}

		_, err := c.Call(ctx, "ChannelConfig/IPChannel/Set", map[string]any{
			"operation_type": "AddOrEditChannel",
			"channel_info": map[string]any{
				chKey: entry,
			},
		})
		return err

	default:
		return fmt.Errorf("raysharp NVR channel action %q invalid: %w", req.Action, ErrInvalidParam)
	}
}

// ============================================================================
// 9. Device Audit Logs (/API/Maintenance/Log/{Range,Search})
// ============================================================================

// DeviceLogEntry represents one record returned by POST /API/Maintenance/Log/Search.
type DeviceLogEntry struct {
	MainType  string `json:"main_type"`
	SubType   string `json:"sub_type"`
	StartDate string `json:"start_date"`
	StartTime string `json:"start_time"`
	Channel   string `json:"channel"`
	User      string `json:"user"`
	IP        string `json:"ip"`
	Content   string `json:"content"`
}

func formatRaysharpLogDate(t time.Time, dateFmt string) string {
	switch strings.ToUpper(strings.TrimSpace(dateFmt)) {
	case "YYYY-MM-DD":
		return t.Format("2006-01-02")
	case "YYYY/MM/DD":
		return t.Format("2006/01/02")
	case "DD/MM/YYYY":
		return t.Format("02/01/2006")
	case "DD-MM-YYYY":
		return t.Format("02-01-2006")
	case "MM-DD-YYYY":
		return t.Format("01-02-2006")
	default: // MM/DD/YYYY (Raysharp default verified live on NVR & IPC)
		return t.Format("01/02/2006")
	}
}

// QueryDeviceLogs queries POST /API/Maintenance/Log/Search formatting start/end
// dates according to /API/Maintenance/Log/Range (default "MM/DD/YYYY").
func (c *Client) QueryDeviceLogs(ctx context.Context, start, end time.Time, limit int) ([]DeviceLogEntry, error) {
	if end.IsZero() {
		end = time.Now()
	}
	if start.IsZero() {
		start = end.Add(-24 * time.Hour)
	}
	if limit <= 0 {
		limit = 100
	}
	if limit > 1000 {
		limit = 1000
	}

	dateFmt := "MM/DD/YYYY"
	if rngEnv, rErr := c.Call(ctx, "Maintenance/Log/Range", map[string]any{}); rErr == nil {
		var rng struct {
			StartDate struct {
				Format string `json:"format"`
			} `json:"start_date"`
		}
		if json.Unmarshal(rngEnv.Data, &rng) == nil && strings.TrimSpace(rng.StartDate.Format) != "" {
			dateFmt = strings.TrimSpace(rng.StartDate.Format)
		}
	}

	env, err := c.Call(ctx, "Maintenance/Log/Search", map[string]any{
		"start_date": formatRaysharpLogDate(start, dateFmt),
		"start_time": start.Format("15:04:05"),
		"end_date":   formatRaysharpLogDate(end, dateFmt),
		"end_time":   end.Format("15:04:05"),
		"main_type":  "All",
		"sub_type":   "All",
	})
	if err != nil {
		return nil, err
	}
	var payload struct {
		Log []DeviceLogEntry `json:"log"`
	}
	if err := json.Unmarshal(env.Data, &payload); err != nil {
		return nil, fmt.Errorf("raysharp Maintenance/Log/Search decode: %w", err)
	}
	if len(payload.Log) > limit {
		payload.Log = payload.Log[:limit]
	}
	return payload.Log, nil
}

// ============================================================================
// 10. Users & Permissions (/API/SystemConfig/User/{Get,Set} — NEVER User/Range!)
// ============================================================================

// DeviceUser is a sanitized Raysharp user account (ZERO password fields).
type DeviceUser struct {
	Slot          string
	Name          string
	Group         string
	Memo          string
	Enabled       bool
	Reserved      bool
	AuthorityList []string
}

// CreateUserParams carries parameters to provision a new USERx slot.
type CreateUserParams struct {
	Name          string
	Secret        string // write-only; never returned
	Group         string
	Memo          string
	AuthorityList []string
}

type rawUserSlot struct {
	UserName   string `json:"user_name"`
	UserEnable *bool  `json:"user_enable"`
	ShowUser   *bool  `json:"show_user"`
	UserType   string `json:"user_type"`
	Group      string `json:"group"`
	Memo       string `json:"memo"`
}

func parseUserSlotIndex(slot string) int {
	up := strings.ToUpper(strings.TrimSpace(slot))
	if up == "ADMIN" {
		return 0
	}
	if strings.HasPrefix(up, "USER") {
		if n, err := strconv.Atoi(strings.TrimPrefix(up, "USER")); err == nil {
			return n
		}
	}
	return 1 << 20
}

func sortUserSlots(slots []string) {
	sort.Slice(slots, func(i, j int) bool {
		ai, aj := parseUserSlotIndex(slots[i]), parseUserSlotIndex(slots[j])
		if ai != aj {
			return ai < aj
		}
		return slots[i] < slots[j]
	})
}

func extractPermissionNames(raw map[string]any) []string {
	var perms []string
	var walk func(prefix string, m map[string]any)
	walk = func(prefix string, m map[string]any) {
		for k, v := range m {
			low := strings.ToLower(k)
			if strings.Contains(low, "pass") || strings.Contains(low, "secret") || strings.Contains(low, "cipher") {
				continue
			}
			full := k
			if prefix != "" {
				full = prefix + "." + k
			}
			switch x := v.(type) {
			case bool:
				if x {
					perms = append(perms, full)
				}
			case map[string]any:
				walk(full, x)
			case []any:
				for _, it := range x {
					if s, ok := it.(string); ok && s != "" {
						perms = append(perms, full+":"+s)
					}
				}
			}
		}
	}
	walk("", raw)
	sort.Strings(perms)
	return perms
}

// GetUsers queries /API/SystemConfig/User/Get (77 KB — NEVER calls User/Range
// which is 4.67 MB on 256-ch NVRs!) and enriches enabled slots via GetPermission.
// Password fields are never decoded or emitted.
func (c *Client) GetUsers(ctx context.Context) ([]DeviceUser, error) {
	env, err := c.Call(ctx, "SystemConfig/User/Get", map[string]any{})
	if err != nil {
		return nil, err
	}
	var payload struct {
		UserInfo map[string]rawUserSlot `json:"user_info"`
	}
	if err := json.Unmarshal(env.Data, &payload); err != nil {
		return nil, fmt.Errorf("raysharp SystemConfig/User/Get decode: %w", err)
	}

	slots := make([]string, 0, len(payload.UserInfo))
	for k := range payload.UserInfo {
		slots = append(slots, k)
	}
	sortUserSlots(slots)

	users := make([]DeviceUser, 0)
	for _, slot := range slots {
		u := payload.UserInfo[slot]
		isAdmin := strings.EqualFold(slot, "ADMIN")
		enabled := isAdmin
		if u.UserEnable != nil {
			enabled = *u.UserEnable
		} else if u.ShowUser != nil {
			enabled = *u.ShowUser
		}
		if !isAdmin && !enabled {
			continue
		}
		name := strings.TrimSpace(u.UserName)
		if name == "" {
			if isAdmin {
				name = "admin"
			} else {
				continue
			}
		}
		group := strings.TrimSpace(u.Group)
		if group == "" {
			group = strings.TrimSpace(u.UserType)
		}
		if group == "" {
			if isAdmin {
				group = "Admin"
			} else {
				group = "User"
			}
		}

		var authList []string
		if pEnv, pErr := c.Call(ctx, "SystemConfig/User/Get", map[string]any{
			"user_level": slot,
			"type":       "GetPermission",
		}); pErr == nil {
			var pRaw map[string]any
			if json.Unmarshal(pEnv.Data, &pRaw) == nil {
				authList = extractPermissionNames(pRaw)
			}
		}
		if authList == nil {
			authList = []string{}
		}
		users = append(users, DeviceUser{
			Slot:          slot,
			Name:          name,
			Group:         group,
			Memo:          strings.TrimSpace(u.Memo),
			Enabled:       enabled,
			Reserved:      isAdmin,
			AuthorityList: authList,
		})
	}
	return users, nil
}

// CreateUser allocates the first disabled USERx slot via SystemConfig/User/Get
// and provisions it using TransKey-encrypted SavePassword + SavePermission.
func (c *Client) CreateUser(ctx context.Context, req CreateUserParams) error {
	name := strings.TrimSpace(req.Name)
	if name == "" || req.Secret == "" {
		return fmt.Errorf("raysharp CreateUser: username and credential are required: %w", ErrInvalidParam)
	}
	if strings.EqualFold(name, "admin") {
		return fmt.Errorf("raysharp CreateUser: cannot overwrite reserved ADMIN account: %w", ErrInvalidParam)
	}

	env, err := c.Call(ctx, "SystemConfig/User/Get", map[string]any{})
	if err != nil {
		return err
	}
	var payload struct {
		UserInfo map[string]rawUserSlot `json:"user_info"`
	}
	if err := json.Unmarshal(env.Data, &payload); err != nil {
		return fmt.Errorf("raysharp SystemConfig/User/Get decode: %w", err)
	}

	slots := make([]string, 0, len(payload.UserInfo))
	for k := range payload.UserInfo {
		slots = append(slots, k)
	}
	sortUserSlots(slots)

	freeSlot := ""
	for _, slot := range slots {
		u := payload.UserInfo[slot]
		isAdmin := strings.EqualFold(slot, "ADMIN")
		enabled := isAdmin || (u.UserEnable != nil && *u.UserEnable)
		if enabled && strings.EqualFold(strings.TrimSpace(u.UserName), name) {
			return fmt.Errorf("raysharp CreateUser: user %q already exists: %w", name, ErrInvalidParam)
		}
		if !isAdmin && !enabled && freeSlot == "" {
			freeSlot = slot
		}
	}
	if freeSlot == "" {
		freeSlot = "USER1"
	}

	saveReq := map[string]any{
		"type":       "SavePassword",
		"user_level": freeSlot,
		"user_info": map[string]any{
			freeSlot: map[string]any{
				"user_name":   name,
				"user_enable": true,
				"show_user":   true,
			},
		},
	}

	secAuth, encPass, cryptoErr := c.EncryptPassword(ctx, req.Secret, "")
	if cryptoErr == nil {
		saveReq["base_secondary_authentication"] = secAuth
		saveReq["base_enc_password"] = encPass
	} else if errors.Is(cryptoErr, ErrUnsupported) {
		slotMap := saveReq["user_info"].(map[string]any)[freeSlot].(map[string]any)
		slotMap["password"] = req.Secret
	} else {
		return cryptoErr
	}

	if _, err := c.Call(ctx, "SystemConfig/User/Set", saveReq); err != nil {
		return err
	}

	// Best-effort SavePermission step.
	permReq := map[string]any{
		"type":       "SavePermission",
		"user_level": freeSlot,
		"user_info": map[string]any{
			freeSlot: map[string]any{
				"user_name":   name,
				"user_enable": true,
				"show_user":   true,
				"permission":  req.AuthorityList,
			},
		},
	}
	_, _ = c.Call(ctx, "SystemConfig/User/Set", permReq)
	return nil
}

// DeleteUser disables a non-ADMIN USERx slot via SystemConfig/User/Set.
// Deleting ADMIN is strictly refused.
func (c *Client) DeleteUser(ctx context.Context, username string) error {
	name := strings.TrimSpace(username)
	if name == "" {
		return fmt.Errorf("raysharp DeleteUser: username is required: %w", ErrInvalidParam)
	}
	if strings.EqualFold(name, "admin") {
		return fmt.Errorf("raysharp DeleteUser: refusing to delete reserved ADMIN account: %w", ErrInvalidParam)
	}

	env, err := c.Call(ctx, "SystemConfig/User/Get", map[string]any{})
	if err != nil {
		return err
	}
	var payload struct {
		UserInfo map[string]rawUserSlot `json:"user_info"`
	}
	if err := json.Unmarshal(env.Data, &payload); err != nil {
		return fmt.Errorf("raysharp SystemConfig/User/Get decode: %w", err)
	}

	targetSlot := ""
	for slot, u := range payload.UserInfo {
		if strings.EqualFold(slot, "ADMIN") {
			if strings.EqualFold(strings.TrimSpace(u.UserName), name) {
				return fmt.Errorf("raysharp DeleteUser: refusing to delete reserved ADMIN account: %w", ErrInvalidParam)
			}
			continue
		}
		if strings.EqualFold(strings.TrimSpace(u.UserName), name) || strings.EqualFold(slot, name) {
			targetSlot = slot
			break
		}
	}
	if targetSlot == "" {
		return fmt.Errorf("raysharp DeleteUser: user %q not found: %w", name, ErrInvalidParam)
	}

	delReq := map[string]any{
		"user_level": targetSlot,
		"user_info": map[string]any{
			targetSlot: map[string]any{
				"user_name":   "",
				"user_enable": false,
				"show_user":   false,
			},
		},
	}
	if auth, aErr := c.SecondaryAuth(ctx, ""); aErr == nil {
		delReq["base_secondary_authentication"] = auth
	} else if !errors.Is(aErr, ErrUnsupported) {
		return aErr
	}

	_, err = c.Call(ctx, "SystemConfig/User/Set", delReq)
	return err
}

// ============================================================================
// 11. Config Backup Export & Safe Selective Restore
// ============================================================================

// ConfigBackupMeta holds sanitized metadata for an exported Raysharp config .bin.
// Raw configuration bytes are NEVER retained or exposed.
type ConfigBackupMeta struct {
	Format     string
	FileName   string
	SizeBytes  int
	SHA256     string
	Sections   []string
	ExportedAt time.Time
}

// ExportConfigBackup obtains SecondaryAuth, fetches POST /API/Maintenance/ParamManagement/Get,
// decodes Base64 data.param in memory to compute exact SizeBytes + SHA256, and
// immediately discards the raw bytes so secrets never leave memory.
func (c *Client) ExportConfigBackup(ctx context.Context) (ConfigBackupMeta, error) {
	req := map[string]any{}
	if auth, aErr := c.SecondaryAuth(ctx, ""); aErr == nil {
		req["base_secondary_authentication"] = auth
	} else if !errors.Is(aErr, ErrUnsupported) {
		return ConfigBackupMeta{}, aErr
	}

	env, err := c.Call(ctx, "Maintenance/ParamManagement/Get", req)
	if err != nil {
		return ConfigBackupMeta{}, err
	}
	var payload struct {
		Param    string `json:"param"`
		FileName string `json:"file_name"`
	}
	if err := json.Unmarshal(env.Data, &payload); err != nil {
		return ConfigBackupMeta{}, fmt.Errorf("raysharp ParamManagement/Get decode: %w", err)
	}
	b64 := strings.TrimSpace(payload.Param)
	if b64 == "" {
		return ConfigBackupMeta{}, fmt.Errorf("raysharp ParamManagement/Get returned empty param payload")
	}
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		raw, err = base64.RawStdEncoding.DecodeString(strings.TrimRight(b64, "="))
		if err != nil {
			return ConfigBackupMeta{}, fmt.Errorf("raysharp ParamManagement/Get base64 decode: %w", err)
		}
	}
	sum := sha256.Sum256(raw)
	sizeBytes := len(raw)
	// Wipe raw config buffer immediately after hashing.
	for i := range raw {
		raw[i] = 0
	}

	fileName := strings.TrimSpace(payload.FileName)
	if fileName == "" {
		fileName = "raysharp-config-backup.bin"
	}
	return ConfigBackupMeta{
		Format:     "raysharp-bin",
		FileName:   fileName,
		SizeBytes:  sizeBytes,
		SHA256:     hex.EncodeToString(sum[:]),
		Sections:   []string{"raysharp-param-binary"},
		ExportedAt: time.Now().UTC(),
	}, nil
}

// RestoreConfigSafe performs a network- and admin-password-preserving factory
// reset via POST /API/Maintenance/Reset/Set with factory_type:"restore_defaults"
// and PBKDF2 SecondaryAuth. It NEVER sends a full wipe factory_type.
func (c *Client) RestoreConfigSafe(ctx context.Context) ([]string, error) {
	req := map[string]any{
		"factory_type": "restore_defaults",
	}
	if auth, aErr := c.SecondaryAuth(ctx, ""); aErr == nil {
		req["base_secondary_authentication"] = auth
	} else if !errors.Is(aErr, ErrUnsupported) {
		return nil, aErr
	}

	if _, err := c.Call(ctx, "Maintenance/Reset/Set", req); err != nil {
		return nil, err
	}
	return []string{"Network", "Users"}, nil
}
