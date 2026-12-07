package xiongmai

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ============================================================================
// 1. Zone & DST (System.TimeZone + General.Location)
// ============================================================================

// DSTPoint represents a Xiongmai General.Location DSTStart/DSTEnd transition.
type DSTPoint struct {
	Year   int `json:"year,omitempty"`
	Month  int `json:"month"`
	Week   int `json:"week"`
	Day    int `json:"day"`
	Hour   int `json:"hour"`
	Minute int `json:"minute"`
}

// ZoneAndDSTConfig combines System.TimeZone and General.Location.
type ZoneAndDSTConfig struct {
	TimeMin           int       `json:"timeMin"` // minutes West of UTC (e.g. -420 = UTC+7)
	FirstUserTimeZone bool      `json:"firstUserTimeZone,omitempty"`
	TimeZoneDesc      string    `json:"timeZoneDesc,omitempty"` // e.g. "UTC+07:00"
	DSTRule           string    `json:"dstRule"`                // "Off" | "On"
	DSTEnabled        bool      `json:"dstEnabled"`
	DSTStart          *DSTPoint `json:"dstStart,omitempty"`
	DSTEnd            *DSTPoint `json:"dstEnd,omitempty"`
	DateFormat        string    `json:"dateFormat,omitempty"`    // "YYMMDD" | "MMDDYY" | "DDMMYY"
	DateSeparator     string    `json:"dateSeparator,omitempty"` // "-" | "." | "/"
	TimeFormat        string    `json:"timeFormat,omitempty"`    // "24" | "12"
	Language          string    `json:"language,omitempty"`
	VideoFormat       string    `json:"videoFormat,omitempty"`
}

// ZoneAndDSTUpdate carries partial updates for System.TimeZone and General.Location.
type ZoneAndDSTUpdate struct {
	TimeMin       *int      `json:"timeMin,omitempty"`
	DSTEnabled    *bool     `json:"dstEnabled,omitempty"`
	DSTRule       *string   `json:"dstRule,omitempty"`
	DSTStart      *DSTPoint `json:"dstStart,omitempty"`
	DSTEnd        *DSTPoint `json:"dstEnd,omitempty"`
	DateFormat    *string   `json:"dateFormat,omitempty"`
	DateSeparator *string   `json:"dateSeparator,omitempty"`
	TimeFormat    *string   `json:"timeFormat,omitempty"`
}

func xmExtParseDSTPoint(raw any) *DSTPoint {
	m, ok := raw.(map[string]any)
	if !ok || m == nil {
		return nil
	}
	return &DSTPoint{
		Year:   intFieldAny(m, "Year"),
		Month:  intFieldAny(m, "Month"),
		Week:   intFieldAny(m, "Week"),
		Day:    intFieldAny(m, "Day"),
		Hour:   intFieldAny(m, "Hour"),
		Minute: intFieldAny(m, "Minute"),
	}
}

func xmExtApplyDSTPoint(dst map[string]any, pt *DSTPoint) map[string]any {
	if dst == nil {
		dst = map[string]any{}
	}
	if pt.Year > 0 {
		dst["Year"] = pt.Year
	} else if _, has := dst["Year"]; !has {
		dst["Year"] = 2000
	}
	dst["Month"] = pt.Month
	dst["Week"] = pt.Week
	dst["Day"] = pt.Day
	dst["Hour"] = pt.Hour
	dst["Minute"] = pt.Minute
	return dst
}

// GetZoneAndDST reads System.TimeZone (timeMin) and General.Location (DST and date/time formatting).
func (c *Client) GetZoneAndDST(ctx context.Context) (ZoneAndDSTConfig, error) {
	tr, err := c.Transport(ctx)
	if err != nil {
		return ZoneAndDSTConfig{}, err
	}
	var out ZoneAndDSTConfig
	var gotAny bool
	var firstErr error

	if tzResp, tzErr := tr.GetConfig(ctx, "System.TimeZone"); tzErr == nil {
		if m, ok := tzResp["System.TimeZone"].(map[string]any); ok {
			gotAny = true
			out.FirstUserTimeZone = boolFieldAny(m, "FirstUserTimeZone")
			if rawMin, ok := m["timeMin"]; ok {
				if v, ok := parseIntOrHex(rawMin); ok {
					out.TimeMin = v
					out.TimeZoneDesc = FormatTimeZoneMin(v)
				}
			}
		}
	} else if !isUnsupportedErr(tzErr) {
		firstErr = tzErr
	}

	if locResp, locErr := tr.GetConfig(ctx, "General.Location"); locErr == nil {
		if m, ok := locResp["General.Location"].(map[string]any); ok {
			gotAny = true
			out.DSTRule = strings.TrimSpace(stringFieldAny(m, "DSTRule"))
			out.DSTEnabled = out.DSTRule != "" && !strings.EqualFold(out.DSTRule, "Off")
			out.DSTStart = xmExtParseDSTPoint(m["DSTStart"])
			out.DSTEnd = xmExtParseDSTPoint(m["DSTEnd"])
			out.DateFormat = strings.TrimSpace(stringFieldAny(m, "DateFormat"))
			out.DateSeparator = strings.TrimSpace(stringFieldAny(m, "DateSeparator"))
			out.TimeFormat = strings.TrimSpace(stringFieldAny(m, "TimeFormat"))
			out.Language = strings.TrimSpace(stringFieldAny(m, "Language"))
			out.VideoFormat = strings.TrimSpace(stringFieldAny(m, "VideoFormat"))
		}
	} else if !isUnsupportedErr(locErr) && firstErr == nil {
		firstErr = locErr
	}

	if !gotAny {
		if firstErr != nil {
			return ZoneAndDSTConfig{}, firstErr
		}
		return ZoneAndDSTConfig{}, fmt.Errorf("%w: System.TimeZone and General.Location unavailable", ErrUnsupported)
	}
	return out, nil
}

// SetZoneAndDST updates System.TimeZone and/or General.Location via lossless read-modify-write.
func (c *Client) SetZoneAndDST(ctx context.Context, upd ZoneAndDSTUpdate) (ZoneAndDSTConfig, error) {
	if upd.TimeMin != nil && (*upd.TimeMin < -840 || *upd.TimeMin > 840) {
		return ZoneAndDSTConfig{}, fmt.Errorf("xiongmai: timeMin %d out of range [-840..840]", *upd.TimeMin)
	}
	tr, err := c.Transport(ctx)
	if err != nil {
		return ZoneAndDSTConfig{}, err
	}

	if upd.TimeMin != nil {
		tzMap := map[string]any{"FirstUserTimeZone": false}
		if tzResp, tzErr := tr.GetConfig(ctx, "System.TimeZone"); tzErr == nil {
			if existing, ok := tzResp["System.TimeZone"].(map[string]any); ok {
				tzMap = existing
			}
		} else if !isUnsupportedErr(tzErr) {
			return ZoneAndDSTConfig{}, tzErr
		}
		tzMap["timeMin"] = *upd.TimeMin
		if _, werr := tr.SetConfig(ctx, "System.TimeZone", tzMap); werr != nil {
			return ZoneAndDSTConfig{}, werr
		}
	}

	needLoc := upd.DSTEnabled != nil || upd.DSTRule != nil || upd.DSTStart != nil ||
		upd.DSTEnd != nil || upd.DateFormat != nil || upd.DateSeparator != nil || upd.TimeFormat != nil
	if needLoc {
		locResp, locErr := tr.GetConfig(ctx, "General.Location")
		if locErr != nil {
			return ZoneAndDSTConfig{}, locErr
		}
		locMap, ok := locResp["General.Location"].(map[string]any)
		if !ok {
			locMap = map[string]any{}
		}
		if upd.DSTRule != nil {
			locMap["DSTRule"] = strings.TrimSpace(*upd.DSTRule)
		} else if upd.DSTEnabled != nil {
			if *upd.DSTEnabled {
				locMap["DSTRule"] = "On"
			} else {
				locMap["DSTRule"] = "Off"
			}
		}
		if upd.DSTStart != nil {
			prev, _ := locMap["DSTStart"].(map[string]any)
			locMap["DSTStart"] = xmExtApplyDSTPoint(prev, upd.DSTStart)
		}
		if upd.DSTEnd != nil {
			prev, _ := locMap["DSTEnd"].(map[string]any)
			locMap["DSTEnd"] = xmExtApplyDSTPoint(prev, upd.DSTEnd)
		}
		if upd.DateFormat != nil && strings.TrimSpace(*upd.DateFormat) != "" {
			locMap["DateFormat"] = strings.TrimSpace(*upd.DateFormat)
		}
		if upd.DateSeparator != nil && strings.TrimSpace(*upd.DateSeparator) != "" {
			locMap["DateSeparator"] = strings.TrimSpace(*upd.DateSeparator)
		}
		if upd.TimeFormat != nil && strings.TrimSpace(*upd.TimeFormat) != "" {
			locMap["TimeFormat"] = strings.TrimSpace(*upd.TimeFormat)
		}
		if _, werr := tr.SetConfig(ctx, "General.Location", locMap); werr != nil {
			return ZoneAndDSTConfig{}, werr
		}
	}

	return c.GetZoneAndDST(ctx)
}

// ============================================================================
// 2. Cloud P2P (NetWork.Nat + Status.NatInfo — handles "Conneted" typo!)
// ============================================================================

// CloudP2PConfig combines NetWork.Nat and Status.NatInfo for XMEye/iCSee P2P cloud.
type CloudP2PConfig struct {
	Enabled          bool   `json:"enabled"`
	Online           bool   `json:"online"`
	NatStatus        string `json:"natStatus,omitempty"`
	NatInfoCode      string `json:"natInfoCode,omitempty"`
	Addr             string `json:"addr,omitempty"`
	Port             int    `json:"port,omitempty"`
	XMeyeMTU         int    `json:"xmeyeMTU,omitempty"`
	AuthorityLimited bool   `json:"authorityLimited,omitempty"`
}

// CloudP2PUpdate carries partial updates for NetWork.Nat.
type CloudP2PUpdate struct {
	Enabled  *bool   `json:"enabled,omitempty"`
	Addr     *string `json:"addr,omitempty"`
	Port     *int    `json:"port,omitempty"`
	XMeyeMTU *int    `json:"xmeyeMTU,omitempty"`
}

func xmExtIsNatOnline(natStatus string) bool {
	s := strings.ToLower(strings.TrimSpace(natStatus))
	// Live Xiongmai firmware returns the typo "Conneted" as well as "Connected".
	return s == "connected" || s == "conneted"
}

// GetCloudP2P reads NetWork.Nat and Status.NatInfo, treating both Xiongmai's
// firmware typo "Conneted" and "Connected" as Online: true.
func (c *Client) GetCloudP2P(ctx context.Context) (CloudP2PConfig, error) {
	tr, err := c.Transport(ctx)
	if err != nil {
		return CloudP2PConfig{}, err
	}
	var out CloudP2PConfig
	var gotAny bool
	var firstErr error

	if natResp, natErr := tr.GetConfig(ctx, "NetWork.Nat"); natErr == nil {
		if m, ok := natResp["NetWork.Nat"].(map[string]any); ok {
			gotAny = true
			out.Enabled = boolFieldAny(m, "NatEnable", "Enable")
			out.Addr = strings.TrimSpace(stringFieldAny(m, "Addr"))
			out.Port = intFieldAny(m, "Port")
			out.XMeyeMTU = intFieldAny(m, "XMeyeMTU", "MTU")
		}
	} else if isAuthorityDeniedErr(natErr) {
		out.AuthorityLimited = true
	} else if !isUnsupportedErr(natErr) {
		firstErr = natErr
	}

	stResp, stErr := tr.GetConfig(ctx, "Status.NatInfo")
	if stErr != nil && isUnsupportedErr(stErr) {
		stResp, stErr = tr.GetInfo(ctx, "Status.NatInfo")
	}
	if stErr == nil {
		if m, ok := stResp["Status.NatInfo"].(map[string]any); ok {
			gotAny = true
			out.NatStatus = strings.TrimSpace(stringFieldAny(m, "NatStatus"))
			out.NatInfoCode = strings.TrimSpace(stringFieldAny(m, "NaInfoCode", "NatInfoCode"))
			out.Online = xmExtIsNatOnline(out.NatStatus)
		}
	} else if isAuthorityDeniedErr(stErr) {
		out.AuthorityLimited = true
	} else if !isUnsupportedErr(stErr) && firstErr == nil {
		firstErr = stErr
	}

	if !gotAny && !out.AuthorityLimited {
		if firstErr != nil {
			return CloudP2PConfig{}, firstErr
		}
		return CloudP2PConfig{}, fmt.Errorf("%w: NetWork.Nat and Status.NatInfo unavailable", ErrUnsupported)
	}
	return out, nil
}

// SetCloudP2P updates NetWork.Nat via lossless read-modify-write.
func (c *Client) SetCloudP2P(ctx context.Context, upd CloudP2PUpdate) (CloudP2PConfig, error) {
	if upd.Port != nil && (*upd.Port < 1 || *upd.Port > 65535) {
		return CloudP2PConfig{}, fmt.Errorf("xiongmai: invalid P2P port %d", *upd.Port)
	}
	if upd.XMeyeMTU != nil && (*upd.XMeyeMTU < 576 || *upd.XMeyeMTU > 1500) {
		return CloudP2PConfig{}, fmt.Errorf("xiongmai: invalid XMeyeMTU %d (want 576..1500)", *upd.XMeyeMTU)
	}
	tr, err := c.Transport(ctx)
	if err != nil {
		return CloudP2PConfig{}, err
	}
	resp, err := tr.GetConfig(ctx, "NetWork.Nat")
	if err != nil {
		return CloudP2PConfig{}, err
	}
	m, ok := resp["NetWork.Nat"].(map[string]any)
	if !ok {
		m = map[string]any{}
	}
	if upd.Enabled != nil {
		m["NatEnable"] = *upd.Enabled
	}
	if upd.Addr != nil {
		m["Addr"] = strings.TrimSpace(*upd.Addr)
	}
	if upd.Port != nil {
		m["Port"] = *upd.Port
	}
	if upd.XMeyeMTU != nil {
		m["XMeyeMTU"] = *upd.XMeyeMTU
	}
	if _, err := tr.SetConfig(ctx, "NetWork.Nat", m); err != nil {
		return CloudP2PConfig{}, err
	}
	return c.GetCloudP2P(ctx)
}

// ============================================================================
// 3. Network Advanced (NetWork.NetCommon + NetWork.Upnp + NetWork.RTSP + NetWork.Nat)
// ============================================================================

// NetworkAdvancedConfig aggregates service ports, UPnP, RTSP, NAT, and MTU settings.
type NetworkAdvancedConfig struct {
	HostName         string `json:"hostName,omitempty"`
	HTTPPort         int    `json:"httpPort"`
	TCPPort          int    `json:"tcpPort"`
	UDPPort          int    `json:"udpPort,omitempty"`
	SSLPort          int    `json:"sslPort,omitempty"`
	TCPMaxConn       int    `json:"tcpMaxConn,omitempty"`
	RTSPPort         int    `json:"rtspPort"`
	RTSPEnabled      bool   `json:"rtspEnabled"`
	UPnPEnabled      bool   `json:"upnpEnabled"`
	UPnPHTTPPort     int    `json:"upnpHttpPort,omitempty"`
	UPnPMediaPort    int    `json:"upnpMediaPort,omitempty"`
	UPnPMobilePort   int    `json:"upnpMobilePort,omitempty"`
	UPnPState        bool   `json:"upnpState,omitempty"`
	NATEnabled       bool   `json:"natEnabled"`
	MTU              int    `json:"mtu,omitempty"`
	AuthorityLimited bool   `json:"authorityLimited,omitempty"`
}

// NetworkAdvancedUpdate carries partial updates for service ports, UPnP, RTSP, NAT, and MTU.
type NetworkAdvancedUpdate struct {
	HostName    *string `json:"hostName,omitempty"`
	HTTPPort    *int    `json:"httpPort,omitempty"`
	TCPPort     *int    `json:"tcpPort,omitempty"`
	UDPPort     *int    `json:"udpPort,omitempty"`
	SSLPort     *int    `json:"sslPort,omitempty"`
	RTSPPort    *int    `json:"rtspPort,omitempty"`
	RTSPEnabled *bool   `json:"rtspEnabled,omitempty"`
	UPnPEnabled *bool   `json:"upnpEnabled,omitempty"`
	NATEnabled  *bool   `json:"natEnabled,omitempty"`
	MTU         *int    `json:"mtu,omitempty"`
}

// GetNetworkAdvanced reads NetWork.NetCommon, NetWork.Upnp (exact casing),
// NetWork.RTSP, and NetWork.Nat (XMeyeMTU).
func (c *Client) GetNetworkAdvanced(ctx context.Context) (NetworkAdvancedConfig, error) {
	tr, err := c.Transport(ctx)
	if err != nil {
		return NetworkAdvancedConfig{}, err
	}
	var out NetworkAdvancedConfig
	var gotAny bool
	var firstErr error

	if ncResp, ncErr := tr.GetConfig(ctx, "NetWork.NetCommon"); ncErr == nil {
		if m, ok := ncResp["NetWork.NetCommon"].(map[string]any); ok {
			gotAny = true
			out.HostName = strings.TrimSpace(stringFieldAny(m, "HostName"))
			out.HTTPPort = intFieldAny(m, "HttpPort", "HTTPPort")
			out.TCPPort = intFieldAny(m, "TCPPort")
			out.UDPPort = intFieldAny(m, "UDPPort")
			out.SSLPort = intFieldAny(m, "SSLPort")
			out.TCPMaxConn = intFieldAny(m, "TCPMaxConn")
		}
	} else if isAuthorityDeniedErr(ncErr) {
		out.AuthorityLimited = true
	} else if !isUnsupportedErr(ncErr) {
		firstErr = ncErr
	}

	// Exact firmware casing is "NetWork.Upnp" (NOT "NetWork.UPNP", which returns 607).
	if upResp, upErr := tr.GetConfig(ctx, "NetWork.Upnp"); upErr == nil {
		if m, ok := upResp["NetWork.Upnp"].(map[string]any); ok {
			gotAny = true
			out.UPnPEnabled = boolFieldAny(m, "Enable")
			out.UPnPHTTPPort = intFieldAny(m, "HTTPPort", "HttpPort")
			out.UPnPMediaPort = intFieldAny(m, "MediaPort")
			out.UPnPMobilePort = intFieldAny(m, "MobilePort")
			out.UPnPState = boolFieldAny(m, "State")
		}
	} else if isAuthorityDeniedErr(upErr) {
		out.AuthorityLimited = true
	} else if !isUnsupportedErr(upErr) && firstErr == nil {
		firstErr = upErr
	}

	if rtResp, rtErr := tr.GetConfig(ctx, "NetWork.RTSP"); rtErr == nil {
		if m, ok := rtResp["NetWork.RTSP"].(map[string]any); ok {
			gotAny = true
			out.RTSPEnabled = boolFieldAny(m, "IsServer", "Enable")
			if srv, ok := m["Server"].(map[string]any); ok {
				out.RTSPPort = intFieldAny(srv, "Port")
			}
			if out.RTSPPort <= 0 {
				out.RTSPPort = intFieldAny(m, "Port")
			}
		}
	} else if isAuthorityDeniedErr(rtErr) {
		out.AuthorityLimited = true
	} else if !isUnsupportedErr(rtErr) && firstErr == nil {
		firstErr = rtErr
	}

	if natResp, natErr := tr.GetConfig(ctx, "NetWork.Nat"); natErr == nil {
		if m, ok := natResp["NetWork.Nat"].(map[string]any); ok {
			gotAny = true
			out.NATEnabled = boolFieldAny(m, "NatEnable", "Enable")
			out.MTU = intFieldAny(m, "XMeyeMTU", "MTU")
		}
	} else if isAuthorityDeniedErr(natErr) {
		out.AuthorityLimited = true
	} else if !isUnsupportedErr(natErr) && firstErr == nil {
		firstErr = natErr
	}

	if !gotAny && !out.AuthorityLimited {
		if firstErr != nil {
			return NetworkAdvancedConfig{}, firstErr
		}
		return NetworkAdvancedConfig{}, fmt.Errorf("%w: network advanced tables unavailable", ErrUnsupported)
	}
	return out, nil
}

func xmExtValidatePort(name string, p *int) error {
	if p == nil {
		return nil
	}
	if *p < 1 || *p > 65535 {
		return fmt.Errorf("xiongmai: invalid %s %d (want 1..65535)", name, *p)
	}
	return nil
}

// SetNetworkAdvanced updates NetWork.NetCommon, NetWork.Upnp, NetWork.RTSP,
// and/or NetWork.Nat via lossless read-modify-write.
func (c *Client) SetNetworkAdvanced(ctx context.Context, upd NetworkAdvancedUpdate) (cfg NetworkAdvancedConfig, rebootRecommended bool, err error) {
	for _, chk := range []struct {
		name string
		val  *int
	}{
		{"HTTPPort", upd.HTTPPort},
		{"TCPPort", upd.TCPPort},
		{"UDPPort", upd.UDPPort},
		{"SSLPort", upd.SSLPort},
		{"RTSPPort", upd.RTSPPort},
	} {
		if err := xmExtValidatePort(chk.name, chk.val); err != nil {
			return NetworkAdvancedConfig{}, false, err
		}
	}
	if upd.MTU != nil && (*upd.MTU < 576 || *upd.MTU > 1500) {
		return NetworkAdvancedConfig{}, false, fmt.Errorf("xiongmai: invalid MTU %d (want 576..1500)", *upd.MTU)
	}

	tr, err := c.Transport(ctx)
	if err != nil {
		return NetworkAdvancedConfig{}, false, err
	}

	if upd.HostName != nil || upd.HTTPPort != nil || upd.TCPPort != nil || upd.UDPPort != nil || upd.SSLPort != nil {
		resp, err := tr.GetConfig(ctx, "NetWork.NetCommon")
		if err != nil {
			return NetworkAdvancedConfig{}, false, err
		}
		m, ok := resp["NetWork.NetCommon"].(map[string]any)
		if !ok {
			return NetworkAdvancedConfig{}, false, fmt.Errorf("xiongmai: missing NetWork.NetCommon")
		}
		if upd.HostName != nil {
			m["HostName"] = strings.TrimSpace(*upd.HostName)
		}
		if upd.HTTPPort != nil {
			if intFieldAny(m, "HttpPort", "HTTPPort") != *upd.HTTPPort {
				rebootRecommended = true
			}
			m["HttpPort"] = *upd.HTTPPort
		}
		if upd.TCPPort != nil {
			if intFieldAny(m, "TCPPort") != *upd.TCPPort {
				rebootRecommended = true
			}
			m["TCPPort"] = *upd.TCPPort
		}
		if upd.UDPPort != nil {
			if intFieldAny(m, "UDPPort") != *upd.UDPPort {
				rebootRecommended = true
			}
			m["UDPPort"] = *upd.UDPPort
		}
		if upd.SSLPort != nil {
			if intFieldAny(m, "SSLPort") != *upd.SSLPort {
				rebootRecommended = true
			}
			m["SSLPort"] = *upd.SSLPort
		}
		wResp, err := tr.SetConfig(ctx, "NetWork.NetCommon", m)
		if err != nil {
			return NetworkAdvancedConfig{}, rebootRecommended, err
		}
		if extractRet(wResp) == RetNeedReboot {
			rebootRecommended = true
		}
	}

	if upd.UPnPEnabled != nil {
		resp, err := tr.GetConfig(ctx, "NetWork.Upnp")
		if err != nil {
			return NetworkAdvancedConfig{}, rebootRecommended, err
		}
		m, ok := resp["NetWork.Upnp"].(map[string]any)
		if !ok {
			m = map[string]any{}
		}
		m["Enable"] = *upd.UPnPEnabled
		wResp, err := tr.SetConfig(ctx, "NetWork.Upnp", m)
		if err != nil {
			return NetworkAdvancedConfig{}, rebootRecommended, err
		}
		if extractRet(wResp) == RetNeedReboot {
			rebootRecommended = true
		}
	}

	if upd.RTSPPort != nil || upd.RTSPEnabled != nil {
		resp, err := tr.GetConfig(ctx, "NetWork.RTSP")
		if err != nil {
			return NetworkAdvancedConfig{}, rebootRecommended, err
		}
		m, ok := resp["NetWork.RTSP"].(map[string]any)
		if !ok {
			m = map[string]any{}
		}
		if upd.RTSPEnabled != nil {
			m["IsServer"] = *upd.RTSPEnabled
		}
		if upd.RTSPPort != nil {
			srv, _ := m["Server"].(map[string]any)
			if srv == nil {
				srv = map[string]any{}
				m["Server"] = srv
			}
			if intFieldAny(srv, "Port") != *upd.RTSPPort {
				rebootRecommended = true
			}
			srv["Port"] = *upd.RTSPPort
		}
		wResp, err := tr.SetConfig(ctx, "NetWork.RTSP", m)
		if err != nil {
			return NetworkAdvancedConfig{}, rebootRecommended, err
		}
		if extractRet(wResp) == RetNeedReboot {
			rebootRecommended = true
		}
	}

	if upd.NATEnabled != nil || upd.MTU != nil {
		resp, err := tr.GetConfig(ctx, "NetWork.Nat")
		if err != nil {
			return NetworkAdvancedConfig{}, rebootRecommended, err
		}
		m, ok := resp["NetWork.Nat"].(map[string]any)
		if !ok {
			m = map[string]any{}
		}
		if upd.NATEnabled != nil {
			m["NatEnable"] = *upd.NATEnabled
		}
		if upd.MTU != nil {
			m["XMeyeMTU"] = *upd.MTU
		}
		wResp, err := tr.SetConfig(ctx, "NetWork.Nat", m)
		if err != nil {
			return NetworkAdvancedConfig{}, rebootRecommended, err
		}
		if extractRet(wResp) == RetNeedReboot {
			rebootRecommended = true
		}
	}

	cfg, err = c.GetNetworkAdvanced(ctx)
	return cfg, rebootRecommended, err
}

// ============================================================================
// 4. Security (General.General + NetWork.NetIPFilter)
// ============================================================================

// SecurityConfig aggregates General.General and NetWork.NetIPFilter settings.
type SecurityConfig struct {
	MachineName      string   `json:"machineName,omitempty"`
	OverWrite        string   `json:"overWrite,omitempty"` // "OverWrite" | "StopRecord"
	RecycleRecord    bool     `json:"recycleRecord"`
	FontSize         int      `json:"fontSize,omitempty"`
	AutoLogout       int      `json:"autoLogout,omitempty"`
	IPFilterEnabled  bool     `json:"ipFilterEnabled"`
	BannedIPs        []string `json:"bannedIPs,omitempty"`
	TrustedIPs       []string `json:"trustedIPs,omitempty"`
	AuthorityLimited bool     `json:"authorityLimited,omitempty"`
	DeniedTables     []string `json:"deniedTables,omitempty"`
}

// SecurityUpdate carries partial updates for General.General and NetWork.NetIPFilter.
type SecurityUpdate struct {
	MachineName     *string   `json:"machineName,omitempty"`
	OverWrite       *string   `json:"overWrite,omitempty"`
	RecycleRecord   *bool     `json:"recycleRecord,omitempty"`
	AutoLogout      *int      `json:"autoLogout,omitempty"`
	IPFilterEnabled *bool     `json:"ipFilterEnabled,omitempty"`
	BannedIPs       *[]string `json:"bannedIPs,omitempty"`
	TrustedIPs      *[]string `json:"trustedIPs,omitempty"`
}

func xmExtDecodeHexIPList(raw any) []string {
	arr, ok := raw.([]any)
	if !ok || len(arr) == 0 {
		return nil
	}
	var out []string
	for _, item := range arr {
		s, ok := item.(string)
		if !ok {
			continue
		}
		ip := decodeXMIPField(s)
		if ip == "" || ip == "0.0.0.0" {
			continue
		}
		out = append(out, ip)
	}
	return out
}

func xmExtEncodeHexIPList(ips []string, existingRaw any) ([]string, error) {
	padLen := 0
	if existingArr, ok := existingRaw.([]any); ok && len(existingArr) > len(ips) {
		padLen = len(existingArr)
	}
	outLen := len(ips)
	if padLen > outLen {
		outLen = padLen
	}
	out := make([]string, 0, outLen)
	for _, rawIP := range ips {
		s := strings.TrimSpace(rawIP)
		if s == "" || s == "0.0.0.0" {
			continue
		}
		hexIP, err := DecIPToHexIP(s)
		if err != nil {
			return nil, err
		}
		out = append(out, hexIP)
	}
	for len(out) < padLen {
		out = append(out, "0x00000000")
	}
	return out, nil
}

// GetSecurity reads General.General and NetWork.NetIPFilter (decoding LE hex IP lists).
func (c *Client) GetSecurity(ctx context.Context) (SecurityConfig, error) {
	tr, err := c.Transport(ctx)
	if err != nil {
		return SecurityConfig{}, err
	}
	var out SecurityConfig
	var gotAny bool
	var firstErr error

	if gResp, gErr := tr.GetConfig(ctx, "General.General"); gErr == nil {
		if m, ok := gResp["General.General"].(map[string]any); ok {
			gotAny = true
			out.MachineName = strings.TrimSpace(stringFieldAny(m, "MachineName"))
			out.OverWrite = strings.TrimSpace(stringFieldAny(m, "OverWrite"))
			out.RecycleRecord = !strings.EqualFold(out.OverWrite, "StopRecord")
			out.FontSize = intFieldAny(m, "FontSize")
			out.AutoLogout = intFieldAny(m, "AutoLogout")
		}
	} else if isAuthorityDeniedErr(gErr) {
		out.AuthorityLimited = true
		out.DeniedTables = append(out.DeniedTables, "General.General")
	} else if !isUnsupportedErr(gErr) {
		firstErr = gErr
	}

	if ipResp, ipErr := tr.GetConfig(ctx, "NetWork.NetIPFilter"); ipErr == nil {
		if m, ok := ipResp["NetWork.NetIPFilter"].(map[string]any); ok {
			gotAny = true
			out.IPFilterEnabled = boolFieldAny(m, "Enable")
			out.BannedIPs = xmExtDecodeHexIPList(m["Banned"])
			out.TrustedIPs = xmExtDecodeHexIPList(m["Trusted"])
		}
	} else if isAuthorityDeniedErr(ipErr) {
		out.AuthorityLimited = true
		out.DeniedTables = append(out.DeniedTables, "NetWork.NetIPFilter")
	} else if !isUnsupportedErr(ipErr) && firstErr == nil {
		firstErr = ipErr
	}

	if !gotAny && !out.AuthorityLimited {
		if firstErr != nil {
			return SecurityConfig{}, firstErr
		}
		return SecurityConfig{}, fmt.Errorf("%w: security config tables unavailable", ErrUnsupported)
	}
	return out, nil
}

// SetSecurity updates General.General and/or NetWork.NetIPFilter via lossless read-modify-write.
func (c *Client) SetSecurity(ctx context.Context, upd SecurityUpdate) (SecurityConfig, error) {
	tr, err := c.Transport(ctx)
	if err != nil {
		return SecurityConfig{}, err
	}

	if upd.MachineName != nil || upd.OverWrite != nil || upd.RecycleRecord != nil || upd.AutoLogout != nil {
		gResp, gErr := tr.GetConfig(ctx, "General.General")
		if gErr != nil {
			return SecurityConfig{}, gErr
		}
		m, ok := gResp["General.General"].(map[string]any)
		if !ok {
			m = map[string]any{}
		}
		if upd.MachineName != nil {
			m["MachineName"] = strings.TrimSpace(*upd.MachineName)
		}
		if upd.OverWrite != nil && strings.TrimSpace(*upd.OverWrite) != "" {
			m["OverWrite"] = strings.TrimSpace(*upd.OverWrite)
		} else if upd.RecycleRecord != nil {
			if *upd.RecycleRecord {
				m["OverWrite"] = "OverWrite"
			} else {
				m["OverWrite"] = "StopRecord"
			}
		}
		if upd.AutoLogout != nil {
			if *upd.AutoLogout < 0 {
				return SecurityConfig{}, fmt.Errorf("xiongmai: AutoLogout must be >= 0")
			}
			m["AutoLogout"] = *upd.AutoLogout
		}
		if _, err := tr.SetConfig(ctx, "General.General", m); err != nil {
			return SecurityConfig{}, err
		}
	}

	if upd.IPFilterEnabled != nil || upd.BannedIPs != nil || upd.TrustedIPs != nil {
		ipResp, ipErr := tr.GetConfig(ctx, "NetWork.NetIPFilter")
		if ipErr != nil {
			return SecurityConfig{}, ipErr
		}
		m, ok := ipResp["NetWork.NetIPFilter"].(map[string]any)
		if !ok {
			m = map[string]any{}
		}
		if upd.IPFilterEnabled != nil {
			m["Enable"] = *upd.IPFilterEnabled
		}
		if upd.BannedIPs != nil {
			enc, err := xmExtEncodeHexIPList(*upd.BannedIPs, m["Banned"])
			if err != nil {
				return SecurityConfig{}, err
			}
			m["Banned"] = enc
		}
		if upd.TrustedIPs != nil {
			enc, err := xmExtEncodeHexIPList(*upd.TrustedIPs, m["Trusted"])
			if err != nil {
				return SecurityConfig{}, err
			}
			m["Trusted"] = enc
		}
		if _, err := tr.SetConfig(ctx, "NetWork.NetIPFilter", m); err != nil {
			return SecurityConfig{}, err
		}
	}

	return c.GetSecurity(ctx)
}

// ============================================================================
// 5. Wi-Fi (NetWork.Wifi — NEVER echoes Keys on GET!)
// ============================================================================

// WiFiConfig represents NetWork.Wifi without exposing the wireless passphrase.
type WiFiConfig struct {
	Enable      bool   `json:"enable"`
	SSID        string `json:"ssid,omitempty"`
	Auth        string `json:"auth,omitempty"`
	EncrypType  string `json:"encrypType,omitempty"`
	HasPassword bool   `json:"hasPassword"`
	HostIP      string `json:"hostIP,omitempty"`
	Submask     string `json:"submask,omitempty"`
	Gateway     string `json:"gateway,omitempty"`
	Channel     int    `json:"channel,omitempty"`
}

// WiFiUpdate carries partial updates for NetWork.Wifi (Password is write-only).
type WiFiUpdate struct {
	Enable     *bool   `json:"enable,omitempty"`
	SSID       *string `json:"ssid,omitempty"`
	Auth       *string `json:"auth,omitempty"`
	EncrypType *string `json:"encrypType,omitempty"`
	Password   *string `json:"-"` // write-only secret; never serialized
	HostIP     *string `json:"hostIP,omitempty"`
	Submask    *string `json:"submask,omitempty"`
	Gateway    *string `json:"gateway,omitempty"`
}

// GetWiFi reads NetWork.Wifi without ever echoing the stored Keys passphrase.
func (c *Client) GetWiFi(ctx context.Context) (WiFiConfig, error) {
	tr, err := c.Transport(ctx)
	if err != nil {
		return WiFiConfig{}, err
	}
	resp, err := tr.GetConfig(ctx, "NetWork.Wifi")
	if err != nil {
		return WiFiConfig{}, err
	}
	m, ok := resp["NetWork.Wifi"].(map[string]any)
	if !ok {
		return WiFiConfig{}, fmt.Errorf("%w: missing NetWork.Wifi", ErrUnsupported)
	}
	return WiFiConfig{
		Enable:      boolFieldAny(m, "Enable"),
		SSID:        strings.TrimSpace(stringFieldAny(m, "SSID")),
		Auth:        strings.TrimSpace(stringFieldAny(m, "Auth")),
		EncrypType:  strings.TrimSpace(stringFieldAny(m, "EncrypType")),
		HasPassword: strings.TrimSpace(stringFieldAny(m, "Keys")) != "",
		HostIP:      decodeXMIPField(stringFieldAny(m, "HostIP")),
		Submask:     decodeXMIPField(stringFieldAny(m, "Submask")),
		Gateway:     decodeXMIPField(stringFieldAny(m, "GateWay", "Gateway")),
		Channel:     intFieldAny(m, "Channel"),
	}, nil
}

// SetWiFi updates NetWork.Wifi via lossless read-modify-write, preserving
// existing Keys whenever upd.Password is nil.
func (c *Client) SetWiFi(ctx context.Context, upd WiFiUpdate) (WiFiConfig, error) {
	tr, err := c.Transport(ctx)
	if err != nil {
		return WiFiConfig{}, err
	}
	resp, err := tr.GetConfig(ctx, "NetWork.Wifi")
	if err != nil {
		return WiFiConfig{}, err
	}
	m, ok := resp["NetWork.Wifi"].(map[string]any)
	if !ok {
		m = map[string]any{}
	}
	if upd.Enable != nil {
		m["Enable"] = *upd.Enable
	}
	if upd.SSID != nil {
		m["SSID"] = strings.TrimSpace(*upd.SSID)
	}
	if upd.Auth != nil {
		m["Auth"] = strings.TrimSpace(*upd.Auth)
	}
	if upd.EncrypType != nil {
		m["EncrypType"] = strings.TrimSpace(*upd.EncrypType)
	}
	if upd.Password != nil {
		m["Keys"] = *upd.Password
	}
	if upd.HostIP != nil && strings.TrimSpace(*upd.HostIP) != "" {
		h, err := DecIPToHexIP(*upd.HostIP)
		if err != nil {
			return WiFiConfig{}, err
		}
		m["HostIP"] = h
	}
	if upd.Submask != nil && strings.TrimSpace(*upd.Submask) != "" {
		h, err := DecIPToHexIP(*upd.Submask)
		if err != nil {
			return WiFiConfig{}, err
		}
		m["Submask"] = h
	}
	if upd.Gateway != nil && strings.TrimSpace(*upd.Gateway) != "" {
		h, err := DecIPToHexIP(*upd.Gateway)
		if err != nil {
			return WiFiConfig{}, err
		}
		m["GateWay"] = h
	}
	if _, err := tr.SetConfig(ctx, "NetWork.Wifi", m); err != nil {
		return WiFiConfig{}, err
	}
	return c.GetWiFi(ctx)
}

// ============================================================================
// 6. Live WorkState (1020 WorkState)
// ============================================================================

// WorkStateChannel captures per-channel live bitrate and recording flag.
type WorkStateChannel struct {
	Channel     int  `json:"channel"`
	BitrateKbps int  `json:"bitrateKbps"`
	Recording   bool `json:"recording"`
}

// WorkStateAlarm holds active alarm bitmasks from WorkState.AlarmState.
type WorkStateAlarm struct {
	AlarmIn     uint64 `json:"alarmIn"`
	AlarmOut    uint64 `json:"alarmOut"`
	VideoBlind  uint64 `json:"videoBlind"`
	VideoLoss   uint64 `json:"videoLoss"`
	VideoMotion uint64 `json:"videoMotion"`
}

// WorkStateInfo represents the live telemetry snapshot from GetInfo("WorkState").
type WorkStateInfo struct {
	Channels []WorkStateChannel `json:"channels"`
	Alarm    WorkStateAlarm     `json:"alarm"`
}

func xmExtParseUint64Field(m map[string]any, key string) uint64 {
	v, ok := m[key]
	if !ok {
		return 0
	}
	switch val := v.(type) {
	case float64:
		if val < 0 {
			return 0
		}
		return uint64(val)
	case int:
		if val < 0 {
			return 0
		}
		return uint64(val)
	case int64:
		if val < 0 {
			return 0
		}
		return uint64(val)
	case string:
		s := strings.TrimSpace(val)
		if strings.HasPrefix(s, "0x") || strings.HasPrefix(s, "0X") {
			if n, err := strconv.ParseUint(s[2:], 16, 64); err == nil {
				return n
			}
		} else if n, err := strconv.ParseUint(s, 10, 64); err == nil {
			return n
		}
	}
	return 0
}

// GetWorkState queries Sofia 1020 / CGI getinfo.cgi "WorkState".
func (c *Client) GetWorkState(ctx context.Context) (WorkStateInfo, error) {
	tr, err := c.Transport(ctx)
	if err != nil {
		return WorkStateInfo{}, err
	}
	resp, err := tr.GetInfo(ctx, "WorkState")
	if err != nil {
		return WorkStateInfo{}, err
	}
	ws, ok := resp["WorkState"].(map[string]any)
	if !ok {
		return WorkStateInfo{}, fmt.Errorf("xiongmai: missing WorkState object")
	}
	out := WorkStateInfo{
		Channels: []WorkStateChannel{},
	}
	if chArr, ok := ws["ChannelState"].([]any); ok {
		for idx, item := range chArr {
			cm, ok := item.(map[string]any)
			if !ok {
				continue
			}
			out.Channels = append(out.Channels, WorkStateChannel{
				Channel:     idx,
				BitrateKbps: intFieldAny(cm, "Bitrate", "BitRate"),
				Recording:   boolFieldAny(cm, "Record"),
			})
		}
	}
	if am, ok := ws["AlarmState"].(map[string]any); ok {
		out.Alarm = WorkStateAlarm{
			AlarmIn:     xmExtParseUint64Field(am, "AlarmIn"),
			AlarmOut:    xmExtParseUint64Field(am, "AlarmOut"),
			VideoBlind:  xmExtParseUint64Field(am, "VideoBlind"),
			VideoLoss:   xmExtParseUint64Field(am, "VideoLoss"),
			VideoMotion: xmExtParseUint64Field(am, "VideoMotion"),
		}
	}
	return out, nil
}

// ============================================================================
// 7. Device Capabilities (1360 / getability.cgi — NO "Ability." prefix!)
// ============================================================================

// DeviceCapabilities aggregates all Xiongmai 1360 ability tables.
type DeviceCapabilities struct {
	SystemFunction           map[string]map[string]bool `json:"systemFunction,omitempty"`
	VideoCodecs              []string                   `json:"videoCodecs,omitempty"`
	Resolutions              []string                   `json:"resolutions,omitempty"`
	TalkAudioFormats         []string                   `json:"talkAudioFormats,omitempty"`
	PTZProtocols             []string                   `json:"ptzProtocols,omitempty"`
	BlindCoverNum            int                        `json:"blindCoverNum"`
	MotionGridCols           int                        `json:"motionGridCols"`
	MotionGridRows           int                        `json:"motionGridRows"`
	HasMotionDetect          bool                       `json:"hasMotionDetect"`
	HasBlindDetect           bool                       `json:"hasBlindDetect"`
	HasLossDetect            bool                       `json:"hasLossDetect"`
	HasHumanDetect           bool                       `json:"hasHumanDetect"`
	HasCarDetect             bool                       `json:"hasCarDetect"`
	HasFaceDetect            bool                       `json:"hasFaceDetect"`
	HasPrivacyMask           bool                       `json:"hasPrivacyMask"`
	HasWhiteLight            bool                       `json:"hasWhiteLight"`
	HasAlarmVoiceTips        bool                       `json:"hasAlarmVoiceTips"`
	HasTimeZone              bool                       `json:"hasTimeZone"`
	HasVolumeControl         bool                       `json:"hasVolumeControl"`
	HasNVR                   bool                       `json:"hasNVR"`
	HasWifi                  bool                       `json:"hasWifi"`
	HasUPnP                  bool                       `json:"hasUPnP"`
	HasRTSP                  bool                       `json:"hasRTSP"`
	HasNAT                   bool                       `json:"hasNAT"`
	HasIPFilter              bool                       `json:"hasIPFilter"`
	HasWDR                   bool                       `json:"hasWDR"`
	SupportIntellDoubleLight bool                       `json:"supportIntellDoubleLight"`
	NetAbility               map[string]any             `json:"netAbility,omitempty"`
	CameraAbility            map[string]any             `json:"cameraAbility,omitempty"`
	DeviceDesc               map[string]any             `json:"deviceDesc,omitempty"`
}

func xmExtIsAbilitySoftErr(err error) bool {
	if err == nil {
		return false
	}
	if isUnsupportedErr(err) || isAuthorityDeniedErr(err) {
		return true
	}
	var re *RetError
	if errors.As(err, &re) {
		return re.Ret == RetUnknownErr || re.Ret == RetNoSupport || re.Ret == RetInvalidReq ||
			re.Ret == RetConfigNotFound || re.Ret == RetConfigNotExist || re.Ret == RetNoPower
	}
	return false
}

func xmExtSysFuncFlag(sf map[string]map[string]bool, section string, keys ...string) bool {
	sec := sf[section]
	if sec == nil {
		return false
	}
	for _, k := range keys {
		if sec[k] {
			return true
		}
	}
	return false
}

// GetCapabilities queries all 9 live-verified 1360 ability tables (without any
// "Ability." prefix) and tolerates per-SKU optional table absences (e.g.
// Camera/DeviceDesc=101 on pure NVR, NetAbility=103 on IPC).
func (c *Client) GetCapabilities(ctx context.Context) (DeviceCapabilities, error) {
	tr, err := c.Transport(ctx)
	if err != nil {
		return DeviceCapabilities{}, err
	}
	out := DeviceCapabilities{
		SystemFunction: map[string]map[string]bool{},
	}
	var gotAny bool
	var firstErr error

	recordErr := func(e error) {
		if e != nil && !xmExtIsAbilitySoftErr(e) && firstErr == nil {
			firstErr = e
		}
	}

	// 1. SystemFunction
	if resp, err := tr.GetAbility(ctx, "SystemFunction"); err == nil {
		if sf, ok := resp["SystemFunction"].(map[string]any); ok {
			gotAny = true
			for secName, secRaw := range sf {
				secMap, ok := secRaw.(map[string]any)
				if !ok {
					continue
				}
				flags := make(map[string]bool, len(secMap))
				for k, v := range secMap {
					if b, ok := v.(bool); ok {
						flags[k] = b
					}
				}
				out.SystemFunction[secName] = flags
			}
			out.HasMotionDetect = xmExtSysFuncFlag(out.SystemFunction, "AlarmFunction", "MotionDetect")
			out.HasBlindDetect = xmExtSysFuncFlag(out.SystemFunction, "AlarmFunction", "BlindDetect")
			out.HasLossDetect = xmExtSysFuncFlag(out.SystemFunction, "AlarmFunction", "LossDetect")
			out.HasHumanDetect = xmExtSysFuncFlag(out.SystemFunction, "AlarmFunction", "HumanDection", "HumanDectionNVRNew", "HumanDetection", "PEAInHumanPed")
			out.HasCarDetect = xmExtSysFuncFlag(out.SystemFunction, "AlarmFunction", "CarShapeDetection")
			out.HasFaceDetect = xmExtSysFuncFlag(out.SystemFunction, "AlarmFunction", "FaceDetect", "FaceDetection")
			out.HasWhiteLight = xmExtSysFuncFlag(out.SystemFunction, "OtherFunction", "SupportPCSetDoubleLight", "SupportCameraWhiteLight")
			out.HasAlarmVoiceTips = xmExtSysFuncFlag(out.SystemFunction, "OtherFunction", "SupportAlarmVoiceTips")
			out.HasTimeZone = xmExtSysFuncFlag(out.SystemFunction, "OtherFunction", "SupportTimeZone")
			out.HasVolumeControl = xmExtSysFuncFlag(out.SystemFunction, "OtherFunction", "SupportSetVolume")
			out.HasNVR = xmExtSysFuncFlag(out.SystemFunction, "OtherFunction", "SupportNVR")
			out.HasWifi = xmExtSysFuncFlag(out.SystemFunction, "NetServerFunction", "NetWifi")
			out.HasUPnP = xmExtSysFuncFlag(out.SystemFunction, "NetServerFunction", "NetUPNP", "NetUpnp")
			out.HasRTSP = xmExtSysFuncFlag(out.SystemFunction, "NetServerFunction", "NetRTSP")
			out.HasNAT = xmExtSysFuncFlag(out.SystemFunction, "NetServerFunction", "NetNat")
			out.HasIPFilter = xmExtSysFuncFlag(out.SystemFunction, "NetServerFunction", "NetIPFilter")
		}
	} else {
		recordErr(err)
	}

	// 2. EncodeCapability
	if resp, err := tr.GetAbility(ctx, "EncodeCapability"); err == nil {
		if ec, ok := resp["EncodeCapability"].(map[string]any); ok {
			gotAny = true
			compMask := xmExtParseUint64Field(ec, "CompressionMask")
			if compMask == 0 {
				if ci, ok := ec["EncodeInfo"].([]any); ok && len(ci) > 0 {
					if m0, ok := ci[0].(map[string]any); ok {
						compMask = xmExtParseUint64Field(m0, "CompressionMask")
					}
				}
			}
			var codecs []string
			if compMask&(1<<7) != 0 {
				codecs = append(codecs, "H.264")
			}
			if compMask&(1<<8) != 0 || xmExtSysFuncFlag(out.SystemFunction, "OtherFunction", "SupportShowH265X") {
				codecs = append(codecs, "H.265")
			}
			if len(codecs) == 0 && compMask != 0 {
				codecs = append(codecs, "H.264")
			}
			out.VideoCodecs = codecs
		}
	} else {
		recordErr(err)
	}

	// 3. BlindCapability
	if resp, err := tr.GetAbility(ctx, "BlindCapability"); err == nil {
		if bc, ok := resp["BlindCapability"].(map[string]any); ok {
			gotAny = true
			out.BlindCoverNum = intFieldAny(bc, "BlindCoverNum")
			if out.BlindCoverNum > 0 {
				out.HasPrivacyMask = true
			}
		}
	} else {
		recordErr(err)
	}

	// 4. MotionArea
	if resp, err := tr.GetAbility(ctx, "MotionArea"); err == nil {
		if ma, ok := resp["MotionArea"].(map[string]any); ok {
			gotAny = true
			out.MotionGridCols = intFieldAny(ma, "GridColumn", "Column")
			out.MotionGridRows = intFieldAny(ma, "GridRow", "Row")
		}
	} else {
		recordErr(err)
	}

	// 5. TalkAudioFormat
	if resp, err := tr.GetAbility(ctx, "TalkAudioFormat"); err == nil {
		if raw, exists := resp["TalkAudioFormat"]; exists && raw != nil {
			gotAny = true
			seen := map[string]bool{}
			addCodec := func(s string) {
				n := normalizeAudioCodec(s)
				if n != "" && !seen[n] {
					seen[n] = true
					out.TalkAudioFormats = append(out.TalkAudioFormats, n)
				}
			}
			switch v := raw.(type) {
			case []any:
				for _, item := range v {
					if m, ok := item.(map[string]any); ok {
						addCodec(stringFieldAny(m, "EncodeType", "Compression"))
					} else if s, ok := item.(string); ok {
						addCodec(s)
					}
				}
			case map[string]any:
				if arr, ok := v["AudioFormat"].([]any); ok {
					for _, item := range arr {
						if m, ok := item.(map[string]any); ok {
							addCodec(stringFieldAny(m, "EncodeType", "Compression"))
						}
					}
				} else if s := stringFieldAny(v, "EncodeType", "Compression"); s != "" {
					addCodec(s)
				}
			}
		}
	} else {
		recordErr(err)
	}

	// 6. PTZProtocol
	if resp, err := tr.GetAbility(ctx, "PTZProtocol"); err == nil {
		if raw, exists := resp["PTZProtocol"]; exists && raw != nil {
			gotAny = true
			switch v := raw.(type) {
			case []any:
				for _, item := range v {
					if m, ok := item.(map[string]any); ok {
						if name := strings.TrimSpace(stringFieldAny(m, "Name")); name != "" {
							out.PTZProtocols = append(out.PTZProtocols, name)
						}
					} else if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
						out.PTZProtocols = append(out.PTZProtocols, strings.TrimSpace(s))
					}
				}
			case map[string]any:
				if arr, ok := v["PTZProtocol"].([]any); ok {
					for _, item := range arr {
						if m, ok := item.(map[string]any); ok {
							if name := strings.TrimSpace(stringFieldAny(m, "Name")); name != "" {
								out.PTZProtocols = append(out.PTZProtocols, name)
							}
						}
					}
				}
			}
		}
	} else {
		recordErr(err)
	}

	// 7. NetAbility (optional — returns 103 on standalone IPC)
	if resp, err := tr.GetAbility(ctx, "NetAbility"); err == nil {
		if m, ok := resp["NetAbility"].(map[string]any); ok {
			gotAny = true
			out.NetAbility = m
		}
	} else {
		recordErr(err)
	}

	// 8. Camera (optional — returns 101 on pure NVR)
	if resp, err := tr.GetAbility(ctx, "Camera"); err == nil {
		if m, ok := resp["Camera"].(map[string]any); ok {
			gotAny = true
			out.CameraAbility = m
			if intFieldAny(m, "SupportIntellDoubleLight") > 0 || boolFieldAny(m, "SupportIntellDoubleLight") {
				out.SupportIntellDoubleLight = true
				out.HasWhiteLight = true
			}
			if intFieldAny(m, "SupportWDR") > 0 || boolFieldAny(m, "SupportWDR") || intFieldAny(m, "BroadTrends") > 0 {
				out.HasWDR = true
			}
		}
	} else {
		recordErr(err)
	}

	// 9. DeviceDesc (optional — returns 101 on pure NVR)
	if resp, err := tr.GetAbility(ctx, "DeviceDesc"); err == nil {
		if m, ok := resp["DeviceDesc"].(map[string]any); ok {
			gotAny = true
			out.DeviceDesc = m
		}
	} else {
		recordErr(err)
	}

	if !gotAny {
		if firstErr != nil {
			return DeviceCapabilities{}, firstErr
		}
		return DeviceCapabilities{}, fmt.Errorf("%w: device ability tables unavailable", ErrUnsupported)
	}
	return out, nil
}

// ============================================================================
// 8. NVR Live Channels & Management
//    (NetWork.RemoteDeviceV3 + NetWork.ChnStatus + WorkState + ChannelTitle)
// ============================================================================

// NVRChannelLive is the sanitized live view of one NVR channel.
// Remote camera passwords are NEVER stored or serialized.
type NVRChannelLive struct {
	Channel       int    `json:"channel"` // 0-based channel index
	Name          string `json:"name,omitempty"`
	IP            string `json:"ip,omitempty"`
	Port          int    `json:"port,omitempty"`
	Protocol      string `json:"protocol,omitempty"` // "NETIP" | "ONVIF" | ...
	Username      string `json:"username,omitempty"`
	MAC           string `json:"mac,omitempty"`
	SerialNo      string `json:"serialNo,omitempty"`
	RemoteChannel int    `json:"remoteChannel,omitempty"`
	Enable        bool   `json:"enable"`
	SingleConnId  int    `json:"singleConnId"`
	Status        string `json:"status"` // "Connected" | "Offline" | "LoginFailed" | "NoConfig"
	Online        bool   `json:"online"`
	CurRes        string `json:"curRes,omitempty"`
	MaxRes        string `json:"maxRes,omitempty"`
	BitrateKbps   int    `json:"bitrateKbps,omitempty"`
	Recording     bool   `json:"recording"`
}

// NVRChannelsLive aggregates NVR channel capacity and live connection telemetry.
type NVRChannelsLive struct {
	TotalChannels  int              `json:"totalChannels"`
	ActiveChannels int              `json:"activeChannels"`
	LocalChannels  int              `json:"localChannels"`
	RemoteChannels int              `json:"remoteChannels"`
	Channels       []NVRChannelLive `json:"channels"`
}

// NVRChannelManageRequest carries add/update/delete parameters for one NVR digital channel.
// Password is write-only and excluded from JSON serialization.
type NVRChannelManageRequest struct {
	Action        string `json:"action"` // "add" | "update" | "delete"
	Channel       int    `json:"channel"`
	Name          string `json:"name,omitempty"`
	IP            string `json:"ip,omitempty"`
	Port          int    `json:"port,omitempty"`
	Protocol      string `json:"protocol,omitempty"` // default "NETIP"
	Username      string `json:"username,omitempty"`
	Password      string `json:"-"` // write-only secret; never serialized
	RemoteChannel int    `json:"remoteChannel,omitempty"`
	Enable        *bool  `json:"enable,omitempty"`
}

// GetNVRChannelsLive joins NetWork.RemoteDeviceV3, NetWork.ChnStatus, WorkState,
// and ChannelTitle into a sanitized NVR channel table (NEVER echoes PassWord).
func (c *Client) GetNVRChannelsLive(ctx context.Context) (NVRChannelsLive, error) {
	tr, err := c.Transport(ctx)
	if err != nil {
		return NVRChannelsLive{}, err
	}
	sys, _ := c.GetSystemInfo(ctx)
	titles, _ := c.GetChannelTitles(ctx)
	ws, _ := c.GetWorkState(ctx)

	var chnStatuses []map[string]any
	if stResp, serr := tr.GetConfig(ctx, "NetWork.ChnStatus"); serr == nil {
		if arr, ok := stResp["NetWork.ChnStatus"].([]any); ok {
			chnStatuses = toMapSlice(arr)
		}
	}

	remResp, remErr := tr.GetConfig(ctx, "NetWork.RemoteDeviceV3")
	isV3 := true
	if remErr != nil {
		remResp, remErr = tr.GetConfig(ctx, "NetWork.RemoteDevice")
		isV3 = false
	}
	if remErr != nil && len(chnStatuses) == 0 {
		return NVRChannelsLive{}, remErr
	}

	var remArr []any
	if remResp != nil {
		if isV3 {
			remArr, _ = remResp["NetWork.RemoteDeviceV3"].([]any)
		} else {
			remArr, _ = remResp["NetWork.RemoteDevice"].([]any)
		}
	}

	totalCh := sys.TotalChannels()
	if len(chnStatuses) > totalCh {
		totalCh = len(chnStatuses)
	}
	if sys.VideoInChannel+len(remArr) > totalCh {
		totalCh = sys.VideoInChannel + len(remArr)
	}

	out := NVRChannelsLive{
		TotalChannels: totalCh,
		LocalChannels: sys.VideoInChannel,
		Channels:      make([]NVRChannelLive, 0, totalCh),
	}

	for ch := 0; ch < totalCh; ch++ {
		entry := NVRChannelLive{
			Channel: ch,
			Status:  "NoConfig",
		}
		if ch < len(titles) {
			entry.Name = strings.TrimSpace(titles[ch])
		}
		if ch < len(chnStatuses) {
			sm := chnStatuses[ch]
			if st := strings.TrimSpace(stringFieldAny(sm, "Status")); st != "" {
				entry.Status = st
			}
			if entry.Name == "" {
				entry.Name = strings.TrimSpace(stringFieldAny(sm, "ChnName"))
			}
			entry.CurRes = strings.TrimSpace(stringFieldAny(sm, "CurRes"))
			entry.MaxRes = strings.TrimSpace(stringFieldAny(sm, "MaxRes"))
		}
		if ch < len(ws.Channels) {
			entry.BitrateKbps = ws.Channels[ch].BitrateKbps
			entry.Recording = ws.Channels[ch].Recording
		}

		digIdx := ch - sys.VideoInChannel
		if digIdx >= 0 && digIdx < len(remArr) {
			if rm, ok := remArr[digIdx].(map[string]any); ok {
				entry.Enable = boolFieldAny(rm, "Enable")
				if isV3 {
					singleID := 1
					if rawID, hasID := rm["SingleConnId"]; hasID {
						if parsed, valid := parseIntOrHex(rawID); valid {
							singleID = parsed
						}
					}
					entry.SingleConnId = singleID
					if singleID > 0 {
						if decs, ok := rm["Decoder"].([]any); ok && len(decs) > 0 {
							idx := singleID - 1
							if idx < 0 || idx >= len(decs) {
								idx = 0
							}
							if dm, ok := decs[idx].(map[string]any); ok {
								// Explicitly omit PassWord — NEVER read or serialize remote passwords!
								entry.IP = decodeXMIPField(stringFieldAny(dm, "IPAddress", "Address"))
								entry.Port = intFieldAny(dm, "Port")
								entry.Protocol = strings.TrimSpace(stringFieldAny(dm, "Protocol", "Protocal"))
								entry.Username = strings.TrimSpace(stringFieldAny(dm, "UserName"))
								entry.MAC = strings.ToLower(strings.TrimSpace(stringFieldAny(dm, "MacAddr", "MAC")))
								entry.SerialNo = strings.TrimSpace(stringFieldAny(dm, "SerialNo"))
								entry.RemoteChannel = intFieldAny(dm, "Channel")
							}
						}
					}
				} else {
					entry.IP = decodeXMIPField(stringFieldAny(rm, "IPAddress", "Address"))
					entry.Port = intFieldAny(rm, "Port")
					entry.Protocol = strings.TrimSpace(stringFieldAny(rm, "Protocol", "Protocal"))
					entry.Username = strings.TrimSpace(stringFieldAny(rm, "UserName"))
					entry.MAC = strings.ToLower(strings.TrimSpace(stringFieldAny(rm, "MacAddr", "MAC")))
					entry.SerialNo = strings.TrimSpace(stringFieldAny(rm, "SerialNo"))
					entry.RemoteChannel = intFieldAny(rm, "Channel")
				}
			}
		}

		entry.Online = strings.EqualFold(entry.Status, "Connected")
		if entry.IP != "" && entry.IP != "0.0.0.0" && !strings.EqualFold(entry.Status, "NoConfig") {
			out.RemoteChannels++
		}
		if entry.Online {
			out.ActiveChannels++
		}
		out.Channels = append(out.Channels, entry)
	}
	return out, nil
}

// ManageNVRChannel adds, updates, or deletes a digital IP camera slot in
// NetWork.RemoteDeviceV3. On update with blank Password, the existing remote
// password is preserved; on delete, Enable=false and SingleConnId="0x00000000".
func (c *Client) ManageNVRChannel(ctx context.Context, req NVRChannelManageRequest) error {
	action := strings.ToLower(strings.TrimSpace(req.Action))
	if action != "add" && action != "update" && action != "delete" {
		return fmt.Errorf("xiongmai: unsupported ManageNVRChannel action %q (want add, update, delete)", req.Action)
	}
	if req.Channel < 0 {
		return fmt.Errorf("xiongmai: invalid NVR channel %d", req.Channel)
	}
	if action == "add" {
		if ip := net.ParseIP(strings.TrimSpace(req.IP)).To4(); ip == nil {
			return fmt.Errorf("xiongmai: ManageNVRChannel add requires valid IPv4 address")
		}
	}

	tr, err := c.Transport(ctx)
	if err != nil {
		return err
	}
	sys, _ := c.GetSystemInfo(ctx)
	digIdx := req.Channel - sys.VideoInChannel
	if digIdx < 0 {
		digIdx = req.Channel
	}

	// Prefer per-channel NetWork.RemoteDeviceV3.[digIdx] when supported; fall back
	// to full NetWork.RemoteDeviceV3 array otherwise.
	perChKey := fmt.Sprintf("NetWork.RemoteDeviceV3.[%d]", digIdx)
	var saveKey string
	var fullPayload any
	var slot map[string]any

	if resp, perr := tr.GetConfig(ctx, perChKey); perr == nil {
		if m, ok := resp[perChKey].(map[string]any); ok {
			saveKey = perChKey
			fullPayload = m
			slot = m
		}
	}
	if slot == nil {
		resp, gerr := tr.GetConfig(ctx, "NetWork.RemoteDeviceV3")
		if gerr != nil {
			return gerr
		}
		arr, ok := resp["NetWork.RemoteDeviceV3"].([]any)
		if !ok || digIdx >= len(arr) {
			return fmt.Errorf("xiongmai: NetWork.RemoteDeviceV3 channel %d out of range", digIdx)
		}
		m, ok := arr[digIdx].(map[string]any)
		if !ok {
			return fmt.Errorf("xiongmai: invalid NetWork.RemoteDeviceV3[%d] entry", digIdx)
		}
		saveKey = "NetWork.RemoteDeviceV3"
		fullPayload = arr
		slot = m
	}

	switch action {
	case "delete":
		slot["Enable"] = false
		slot["SingleConnId"] = "0x00000000"

	case "add", "update":
		decs, _ := slot["Decoder"].([]any)
		connIdx := 0
		if rawID, hasID := slot["SingleConnId"]; hasID {
			if parsed, valid := parseIntOrHex(rawID); valid && parsed > 0 {
				connIdx = parsed - 1
			}
		}
		for len(decs) <= connIdx {
			decs = append(decs, map[string]any{})
		}
		dm, ok := decs[connIdx].(map[string]any)
		if !ok || dm == nil {
			dm = map[string]any{}
			decs[connIdx] = dm
		}

		if action == "add" {
			enable := true
			if req.Enable != nil {
				enable = *req.Enable
			}
			slot["Enable"] = enable
			slot["SingleConnId"] = fmt.Sprintf("0x%08X", connIdx+1)
			proto := strings.TrimSpace(req.Protocol)
			if proto == "" {
				proto = "NETIP"
			}
			port := req.Port
			if port <= 0 {
				if strings.EqualFold(proto, "ONVIF") {
					port = 80
				} else {
					port = DefaultSofiaPort
				}
			}
			user := strings.TrimSpace(req.Username)
			if user == "" {
				user = "admin"
			}
			dm["IPAddress"] = strings.TrimSpace(req.IP)
			dm["Port"] = port
			dm["Protocol"] = proto
			dm["UserName"] = user
			dm["PassWord"] = req.Password
			dm["Channel"] = req.RemoteChannel
			dm["Enable"] = enable
			if _, has := dm["DevType"]; !has {
				dm["DevType"] = "IPC"
			}
			if _, has := dm["StreamType"]; !has {
				dm["StreamType"] = "Main"
			}
		} else { // "update"
			if req.Enable != nil {
				slot["Enable"] = *req.Enable
				dm["Enable"] = *req.Enable
			}
			if rawID, hasID := slot["SingleConnId"]; !hasID {
				slot["SingleConnId"] = fmt.Sprintf("0x%08X", connIdx+1)
			} else if parsed, valid := parseIntOrHex(rawID); valid && parsed <= 0 {
				slot["SingleConnId"] = fmt.Sprintf("0x%08X", connIdx+1)
			}
			if strings.TrimSpace(req.IP) != "" {
				if net.ParseIP(strings.TrimSpace(req.IP)).To4() == nil {
					return fmt.Errorf("xiongmai: invalid IPv4 address %q", req.IP)
				}
				dm["IPAddress"] = strings.TrimSpace(req.IP)
			}
			if req.Port > 0 {
				dm["Port"] = req.Port
			}
			if strings.TrimSpace(req.Protocol) != "" {
				dm["Protocol"] = strings.TrimSpace(req.Protocol)
			}
			if strings.TrimSpace(req.Username) != "" {
				dm["UserName"] = strings.TrimSpace(req.Username)
			}
			// Preserve existing PassWord when blank on update!
			if req.Password != "" {
				dm["PassWord"] = req.Password
			}
			if req.RemoteChannel > 0 {
				dm["Channel"] = req.RemoteChannel
			}
		}
		slot["Decoder"] = decs
	}

	if _, err := tr.SetConfig(ctx, saveKey, fullPayload); err != nil {
		return err
	}
	if action != "delete" && strings.TrimSpace(req.Name) != "" {
		_ = c.SetChannelName(ctx, req.Channel, strings.TrimSpace(req.Name))
	}
	return nil
}

// ============================================================================
// 9. Honest Disk Health (StorageInfo — SmartSupported: false)
// ============================================================================

// DiskHealthInfo describes physical disk health derived from StorageInfo.
// SmartSupported is always false on Xiongmai/XMEye firmware because no S.M.A.R.T.
// or temperature RPC is exposed.
type DiskHealthInfo struct {
	Name           string                   `json:"name"`
	PhysicalNo     int                      `json:"physicalNo"`
	Model          string                   `json:"model,omitempty"`
	Serial         string                   `json:"serial,omitempty"`
	WorkMode       string                   `json:"workMode"`
	CapacityMB     int64                    `json:"capacityMB"`
	UsedMB         int64                    `json:"usedMB"`
	FreeMB         int64                    `json:"freeMB"`
	Status         int                      `json:"status"`
	Health         string                   `json:"health"` // "healthy" | "warning" | "critical"
	HealthReason   string                   `json:"healthReason,omitempty"`
	SmartSupported bool                     `json:"smartSupported"`
	IsCurrent      bool                     `json:"isCurrent"`
	OldStartTime   string                   `json:"oldStartTime,omitempty"`
	OldEndTime     string                   `json:"oldEndTime,omitempty"`
	NewStartTime   string                   `json:"newStartTime,omitempty"`
	NewEndTime     string                   `json:"newEndTime,omitempty"`
	Partitions     []StoragePartitionDetail `json:"partitions,omitempty"`
}

// GetDiskHealth constructs honest SmartSupported=false disk health records from
// StorageInfo (Status, DirverType work mode, capacity, free space, timestamps).
func (c *Client) GetDiskHealth(ctx context.Context) ([]DiskHealthInfo, error) {
	disks, err := c.GetStorageInfoDetailed(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]DiskHealthInfo, 0, len(disks))
	for _, d := range disks {
		capMB := d.TotalBytes / (1024 * 1024)
		freeMB := d.RemainBytes / (1024 * 1024)
		usedMB := d.UsedBytes / (1024 * 1024)

		health := "healthy"
		reason := "StorageInfo reports OK (S.M.A.R.T. not exposed by XMEye firmware)"
		if d.Status != 0 {
			health = "critical"
			reason = fmt.Sprintf("StorageInfo partition error status %d", d.Status)
		} else if capMB > 0 && freeMB == 0 && strings.EqualFold(d.WorkMode, "ReadOnly") {
			health = "warning"
			reason = "disk is ReadOnly with 0 MB free"
		}

		var isCur bool
		var oldStart, oldEnd, newStart, newEnd string
		for _, p := range d.Partitions {
			if p.IsCurrent {
				isCur = true
			}
			if p.OldStartTime != "" && (oldStart == "" || p.OldStartTime < oldStart) {
				oldStart = p.OldStartTime
			}
			if p.OldEndTime != "" && (oldEnd == "" || p.OldEndTime > oldEnd) {
				oldEnd = p.OldEndTime
			}
			if p.NewStartTime != "" && (newStart == "" || p.NewStartTime < newStart) {
				newStart = p.NewStartTime
			}
			if p.NewEndTime != "" && (newEnd == "" || p.NewEndTime > newEnd) {
				newEnd = p.NewEndTime
			}
		}

		out = append(out, DiskHealthInfo{
			Name:           fmt.Sprintf("Disk-%d", d.PhysicalNo),
			PhysicalNo:     d.PhysicalNo,
			Model:          d.ModelNumber,
			Serial:         d.SerialNumber,
			WorkMode:       d.WorkMode,
			CapacityMB:     capMB,
			UsedMB:         usedMB,
			FreeMB:         freeMB,
			Status:         d.Status,
			Health:         health,
			HealthReason:   reason,
			SmartSupported: false,
			IsCurrent:      isCur,
			OldStartTime:   oldStart,
			OldEndTime:     oldEnd,
			NewStartTime:   newStart,
			NewEndTime:     newEnd,
			Partitions:     d.Partitions,
		})
	}
	return out, nil
}

// ============================================================================
// 10. Paginated Audit Logs (OPLogQuery — 128/page advancing LogPosition)
// ============================================================================

const xmLogPageSize = 128

// QueryDeviceLogs fetches device audit logs over [start, end], automatically
// paginating 128-entry OPLogQuery pages by advancing LogPosition.
func (c *Client) QueryDeviceLogs(ctx context.Context, start, end time.Time, maxCount int) ([]LogEntry, error) {
	tr, err := c.Transport(ctx)
	if err != nil {
		return nil, err
	}
	if end.IsZero() {
		end = time.Now()
	}
	if start.IsZero() {
		start = end.Add(-24 * time.Hour)
	}
	if maxCount <= 0 {
		maxCount = 256
	}
	if maxCount > 2000 {
		maxCount = 2000
	}

	beginStr := start.Format(xmTimeLayout)
	endStr := end.Format(xmTimeLayout)

	var all []LogEntry
	logPos := 0
	for range 32 {
		if len(all) >= maxCount {
			break
		}
		batch, err := tr.QueryLogs(ctx, beginStr, endStr, logPos, "LogAll")
		if err != nil {
			if len(all) > 0 && (errors.Is(err, ErrNoRecordings) || isUnsupportedErr(err)) {
				break
			}
			return nil, err
		}
		if len(batch) == 0 {
			break
		}
		all = append(all, batch...)
		if len(batch) < xmLogPageSize {
			break
		}
		nextPos := logPos + len(batch)
		if last := batch[len(batch)-1].Position; last >= nextPos {
			nextPos = last + 1
		}
		if nextPos <= logPos {
			break
		}
		logPos = nextPos
	}
	if len(all) > maxCount {
		all = all[:maxCount]
	}
	if all == nil {
		all = []LogEntry{}
	}
	return all, nil
}

// ============================================================================
// 11. Users & Groups (1470/1472/1474/1486/1488 & CGI usermanager.cgi)
// ============================================================================

// UsersAndGroupsInfo aggregates sanitized device users, groups, and authority
// names with graceful Ret=107 (AuthorityLimited) degradation and ZERO password hashes.
type UsersAndGroupsInfo struct {
	AuthorityLimited bool              `json:"authorityLimited"`
	DeniedMethods    []string          `json:"deniedMethods,omitempty"`
	Users            []DeviceUser      `json:"users"`
	Groups           []DeviceUserGroup `json:"groups"`
	AuthorityList    []string          `json:"authorityList,omitempty"`
}

// GetUsersAndGroups reads users, groups, and authority names, degrading cleanly
// with AuthorityLimited=true when the authenticated account receives Ret=107.
func (c *Client) GetUsersAndGroups(ctx context.Context) (UsersAndGroupsInfo, error) {
	tr, err := c.Transport(ctx)
	if err != nil {
		return UsersAndGroupsInfo{}, err
	}
	out := UsersAndGroupsInfo{
		Users:  []DeviceUser{},
		Groups: []DeviceUserGroup{},
	}

	users, uerr := tr.GetUsers(ctx)
	switch {
	case uerr == nil:
		if users != nil {
			out.Users = users
		}
	case isAuthorityDeniedErr(uerr):
		out.AuthorityLimited = true
		out.DeniedMethods = append(out.DeniedMethods, "Users")
	case isUnsupportedErr(uerr):
	default:
		return UsersAndGroupsInfo{}, uerr
	}

	groups, gerr := tr.GetGroups(ctx)
	switch {
	case gerr == nil:
		if groups != nil {
			out.Groups = groups
		}
	case isAuthorityDeniedErr(gerr):
		out.AuthorityLimited = true
		out.DeniedMethods = append(out.DeniedMethods, "Groups")
	case isUnsupportedErr(gerr):
	default:
		return UsersAndGroupsInfo{}, gerr
	}

	auths, aerr := tr.GetAuthorityList(ctx)
	switch {
	case aerr == nil:
		out.AuthorityList = auths
	case isAuthorityDeniedErr(aerr):
		out.AuthorityLimited = true
		out.DeniedMethods = append(out.DeniedMethods, "AuthorityList")
	case isUnsupportedErr(aerr):
	default:
		// AuthorityList is auxiliary; preserve users/groups if already retrieved.
		if len(out.Users) == 0 && len(out.Groups) == 0 && !out.AuthorityLimited {
			return UsersAndGroupsInfo{}, aerr
		}
	}

	return out, nil
}

// CreateDeviceUser adds a new device account via Sofia 1486 or CGI AddUser.
func (c *Client) CreateDeviceUser(ctx context.Context, req AddUserRequest) error {
	tr, err := c.Transport(ctx)
	if err != nil {
		return err
	}
	return tr.AddUser(ctx, req)
}

// DeleteDeviceUser removes a device account via Sofia 1488 or CGI DeleteUser.
func (c *Client) DeleteDeviceUser(ctx context.Context, name string) error {
	tr, err := c.Transport(ctx)
	if err != nil {
		return err
	}
	return tr.DeleteUser(ctx, name)
}

// ============================================================================
// 12. Config Backup & Safe Restore (1542 ConfigExport + Sanitized JSON Fallback + OPDefaultConfig)
// ============================================================================

// ConfigBackup holds sanitized metadata for an exported device configuration.
// OpaquePayload is NEVER serialized to JSON (json:"-").
type ConfigBackup struct {
	Format        string    `json:"format"` // "sofia-bin" | "json-bundle"
	FileName      string    `json:"fileName,omitempty"`
	SizeBytes     int       `json:"sizeBytes"`
	SHA256        string    `json:"sha256"`
	Sections      []string  `json:"sections"`
	ExportedAt    time.Time `json:"exportedAt"`
	OpaquePayload []byte    `json:"-"` // NEVER serialized to JSON or logged
}

// Readable config tables probed when Sofia 1542 ConfigExport is denied (107) or unavailable (CGI).
var xmBackupConfigTables = []string{
	"General.General",
	"General.Location",
	"General.AutoMaintain",
	"System.TimeZone",
	"NetWork.NetCommon",
	"NetWork.NetDHCP",
	"NetWork.NetDNS",
	"NetWork.NetNTP",
	"NetWork.Upnp",
	"NetWork.RTSP",
	"NetWork.Nat",
	"NetWork.NetIPFilter",
	"NetWork.Wifi",
	"ChannelTitle",
	"AVEnc.Encode",
	"AVEnc.VideoWidget",
	"AVEnc.VideoColor",
	"Record",
	"Detect.MotionDetect",
	"Detect.BlindDetect",
	"Detect.LossDetect",
	"Storage.StorageLowSpace",
	"Storage.StorageFailure",
	"Storage.StorageNotExist",
	"Alarm.NetAbort",
	"Alarm.NetIPConflict",
	"NetWork.RemoteDeviceV3",
}

func xmExtIsSecretKey(k string) bool {
	low := strings.ToLower(strings.TrimSpace(k))
	return strings.Contains(low, "pass") ||
		strings.Contains(low, "pwd") ||
		strings.Contains(low, "secret") ||
		strings.Contains(low, "token") ||
		low == "keys" ||
		low == "dtak" ||
		low == "verk" ||
		low == "salt" ||
		strings.Contains(low, "privatekey") ||
		strings.Contains(low, "authkey")
}

func xmExtSanitizeValue(v any) any {
	switch val := v.(type) {
	case map[string]any:
		clean := make(map[string]any, len(val))
		for k, item := range val {
			if xmExtIsSecretKey(k) {
				continue
			}
			clean[k] = xmExtSanitizeValue(item)
		}
		return clean
	case []any:
		clean := make([]any, len(val))
		for i, item := range val {
			clean[i] = xmExtSanitizeValue(item)
		}
		return clean
	default:
		return val
	}
}

// ExportConfigBackup attempts native Sofia 1542 ConfigExport first; when denied
// with Ret=107 or running over HTTP CGI, it builds a deterministic sanitized
// JSON bundle of all readable config tables with secrets stripped.
func (c *Client) ExportConfigBackup(ctx context.Context) (ConfigBackup, error) {
	tr, err := c.Transport(ctx)
	if err != nil {
		return ConfigBackup{}, err
	}
	now := time.Now().UTC()

	raw, rawErr := tr.ExportConfigRaw(ctx)
	if rawErr == nil && len(raw) > 0 {
		sum := sha256.Sum256(raw)
		return ConfigBackup{
			Format:        "sofia-bin",
			FileName:      fmt.Sprintf("xiongmai-config-%s.bin", now.Format("20060102-150405")),
			SizeBytes:     len(raw),
			SHA256:        hex.EncodeToString(sum[:]),
			Sections:      []string{"ConfigExport"},
			ExportedAt:    now,
			OpaquePayload: raw,
		}, nil
	}
	if rawErr != nil && !isAuthorityDeniedErr(rawErr) && !isUnsupportedErr(rawErr) {
		return ConfigBackup{}, rawErr
	}

	// Fallback: deterministic sanitized JSON bundle of readable configuration tables.
	bundle := make(map[string]any)
	var sections []string
	var lastErr error
	for _, tbl := range xmBackupConfigTables {
		resp, gerr := tr.GetConfig(ctx, tbl)
		if gerr != nil {
			lastErr = gerr
			if isUnsupportedErr(gerr) || isAuthorityDeniedErr(gerr) {
				continue
			}
			// Continue collecting remaining tables on soft device errors, abort on ctx cancel.
			if ctx.Err() != nil {
				return ConfigBackup{}, ctx.Err()
			}
			continue
		}
		if payload, ok := resp[tbl]; ok && payload != nil {
			bundle[tbl] = xmExtSanitizeValue(payload)
			sections = append(sections, tbl)
		}
	}
	if len(sections) == 0 {
		if lastErr != nil {
			return ConfigBackup{}, lastErr
		}
		return ConfigBackup{}, fmt.Errorf("%w: no readable config tables available for backup", ErrUnsupported)
	}
	sort.Strings(sections)
	encoded, err := json.Marshal(bundle)
	if err != nil {
		return ConfigBackup{}, err
	}
	sum := sha256.Sum256(encoded)
	return ConfigBackup{
		Format:        "json-bundle",
		FileName:      fmt.Sprintf("xiongmai-config-%s.json", now.Format("20060102-150405")),
		SizeBytes:     len(encoded),
		SHA256:        hex.EncodeToString(sum[:]),
		Sections:      sections,
		ExportedAt:    now,
		OpaquePayload: encoded,
	}, nil
}

// RestoreConfigSafe invokes OPDefaultConfig while ALWAYS preserving network
// connectivity (NetCommon: false, NetServer: false) and user accounts
// (Account: false) plus any extra caller-specified sections. Returns the sorted
// list of preserved section names.
func (c *Client) RestoreConfigSafe(ctx context.Context, preserveTables ...string) ([]string, error) {
	tr, err := c.Transport(ctx)
	if err != nil {
		return nil, err
	}
	opts := map[string]bool{
		"General":     true,
		"Encode":      true,
		"Record":      true,
		"CommPtz":     true,
		"NetCommon":   false, // ALWAYS preserved
		"NetServer":   false, // ALWAYS preserved
		"Alarm":       true,
		"Account":     false, // Preserved so remote admin login is never broken
		"Preview":     true,
		"CameraPARAM": true,
		"Tour":        true,
		"Snap":        true,
	}

	for _, raw := range preserveTables {
		switch strings.ToLower(strings.TrimSpace(raw)) {
		case "general":
			opts["General"] = false
		case "encode":
			opts["Encode"] = false
		case "record":
			opts["Record"] = false
		case "commptz", "ptz":
			opts["CommPtz"] = false
		case "alarm":
			opts["Alarm"] = false
		case "account", "user", "users":
			opts["Account"] = false
		case "preview":
			opts["Preview"] = false
		case "cameraparam", "camera":
			opts["CameraPARAM"] = false
		case "tour":
			opts["Tour"] = false
		case "snap":
			opts["Snap"] = false
		case "netcommon", "netserver", "network", "wlan":
			opts["NetCommon"] = false
			opts["NetServer"] = false
		}
	}
	// Safety invariant: NEVER allow network settings to be reset by RestoreConfigSafe.
	opts["NetCommon"] = false
	opts["NetServer"] = false

	if err := tr.DefaultConfig(ctx, opts); err != nil {
		return nil, err
	}
	var preserved []string
	for k, reset := range opts {
		if !reset {
			preserved = append(preserved, k)
		}
	}
	sort.Strings(preserved)
	return preserved, nil
}
