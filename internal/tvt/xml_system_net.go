package tvt

import (
	"context"
	"encoding/xml"
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ============================================================================
// 1. Network, Ports, RTSP, API Server, UPnP, P2P & Security
// ============================================================================

// NICConfigXML describes one network interface entry from /queryNetCfgV2.
type NICConfigXML struct {
	ID                string `json:"id"`
	IP                string `json:"ip"`
	Mask              string `json:"mask"`
	Gateway           string `json:"gateway"`
	DHCPSwitch        bool   `json:"dhcpSwitch"`
	MTU               int    `json:"mtu"`
	DNS1              string `json:"dns1,omitempty"`
	DNS2              string `json:"dns2,omitempty"`
	IPv4DNSDHCPSwitch bool   `json:"ipv4DnsDhcpSwitch"`
	MAC               string `json:"mac,omitempty"`
	IPv6Switch        bool   `json:"ipv6Switch,omitempty"`
	IPv6IP            string `json:"ipv6Ip,omitempty"`
}

// NetCfgV2XML holds NVR/camera multi-NIC configuration from /queryNetCfgV2.
type NetCfgV2XML struct {
	DefaultNIC  string         `json:"defaultNic,omitempty"`
	CurWorkMode string         `json:"curWorkMode,omitempty"`
	NICs        []NICConfigXML `json:"nics"`
}

func validateOptionalIPv4(field, v string) error {
	v = strings.TrimSpace(v)
	if v == "" || v == "0.0.0.0" {
		return nil
	}
	ip := net.ParseIP(v)
	if ip == nil || ip.To4() == nil {
		return fmt.Errorf("tvt: %w: invalid IPv4 %s=%q", ErrInvalidParam, field, v)
	}
	return nil
}

// GetNetCfgV2 queries IPv4/IPv6/DHCP/DNS/MTU configuration via POST /queryNetCfgV2.
func (c *Client) GetNetCfgV2(ctx context.Context) (*NetCfgV2XML, error) {
	data, err := c.CallXML(ctx, "queryNetCfgV2", "")
	if err != nil {
		return nil, err
	}
	type rawNIC struct {
		ID                string `xml:"id,attr"`
		IDTag             string `xml:"id"`
		IP                string `xml:"ip"`
		Mask              string `xml:"mask"`
		Gateway           string `xml:"gateway"`
		DHCPSwitch        string `xml:"dhcpSwitch"`
		MTU               string `xml:"mtu"`
		DNS1              string `xml:"dns1"`
		DNS2              string `xml:"dns2"`
		IPv4DNSDHCPSwitch string `xml:"ipv4DnsDhcpSwitch"`
		MAC               string `xml:"mac"`
		IPv6Switch        string `xml:"ipV6Switch"`
		IPv6IP            string `xml:"ipV6"`
	}
	var env struct {
		Status    string `xml:"status"`
		ErrorCode string `xml:"errorCode"`
		Content   struct {
			DefaultNIC  string `xml:"defaultNic"`
			CurWorkMode string `xml:"curWorkMode"`
			NICConfigs  struct {
				Items []rawNIC `xml:"item"`
			} `xml:"nicConfigs"`
		} `xml:"content"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("tvt queryNetCfgV2 decode: %w", err)
	}
	if err := xmlStatusErr("queryNetCfgV2", env.Status, env.ErrorCode); err != nil {
		return nil, err
	}
	res := &NetCfgV2XML{
		DefaultNIC:  strings.TrimSpace(env.Content.DefaultNIC),
		CurWorkMode: strings.TrimSpace(env.Content.CurWorkMode),
		NICs:        make([]NICConfigXML, 0, len(env.Content.NICConfigs.Items)),
	}
	for i, n := range env.Content.NICConfigs.Items {
		id := strings.TrimSpace(n.ID)
		if id == "" {
			id = strings.TrimSpace(n.IDTag)
		}
		if id == "" {
			id = fmt.Sprintf("eth%d", i)
		}
		res.NICs = append(res.NICs, NICConfigXML{
			ID:                id,
			IP:                strings.TrimSpace(n.IP),
			Mask:              strings.TrimSpace(n.Mask),
			Gateway:           strings.TrimSpace(n.Gateway),
			DHCPSwitch:        xmlBool(n.DHCPSwitch),
			MTU:               parseFlexibleInt(n.MTU),
			DNS1:              strings.TrimSpace(n.DNS1),
			DNS2:              strings.TrimSpace(n.DNS2),
			IPv4DNSDHCPSwitch: xmlBool(n.IPv4DNSDHCPSwitch),
			MAC:               strings.TrimSpace(n.MAC),
			IPv6Switch:        xmlBool(n.IPv6Switch),
			IPv6IP:            strings.TrimSpace(n.IPv6IP),
		})
	}
	return res, nil
}

// SetNetCfgV2 updates NIC IPv4/DHCP/DNS/MTU configuration via POST /editNetCfgV2.
func (c *Client) SetNetCfgV2(ctx context.Context, cfg NetCfgV2XML) error {
	if len(cfg.NICs) == 0 {
		return fmt.Errorf("tvt editNetCfgV2: %w: no NIC entries", ErrInvalidParam)
	}
	for _, n := range cfg.NICs {
		if !n.DHCPSwitch {
			if err := validateOptionalIPv4("ip", n.IP); err != nil {
				return err
			}
			if err := validateOptionalIPv4("mask", n.Mask); err != nil {
				return err
			}
			if err := validateOptionalIPv4("gateway", n.Gateway); err != nil {
				return err
			}
		}
		if err := validateOptionalIPv4("dns1", n.DNS1); err != nil {
			return err
		}
		if err := validateOptionalIPv4("dns2", n.DNS2); err != nil {
			return err
		}
	}
	var b strings.Builder
	b.WriteString(`<content>`)
	if cfg.DefaultNIC != "" {
		fmt.Fprintf(&b, `<defaultNic>%s</defaultNic>`, xmlEscapeText(cfg.DefaultNIC))
	}
	if cfg.CurWorkMode != "" {
		fmt.Fprintf(&b, `<curWorkMode>%s</curWorkMode>`, xmlEscapeText(cfg.CurWorkMode))
	}
	fmt.Fprintf(&b, `<nicConfigs type="list" count="%d">`, len(cfg.NICs))
	for _, n := range cfg.NICs {
		fmt.Fprintf(&b, `<item id="%s"><id>%s</id>`, xmlEscapeText(n.ID), xmlEscapeText(n.ID))
		fmt.Fprintf(&b, `<dhcpSwitch>%s</dhcpSwitch>`, boolToXML(n.DHCPSwitch))
		if n.IP != "" {
			fmt.Fprintf(&b, `<ip>%s</ip>`, xmlEscapeText(n.IP))
		}
		if n.Mask != "" {
			fmt.Fprintf(&b, `<mask>%s</mask>`, xmlEscapeText(n.Mask))
		}
		if n.Gateway != "" {
			fmt.Fprintf(&b, `<gateway>%s</gateway>`, xmlEscapeText(n.Gateway))
		}
		if n.MTU > 0 {
			fmt.Fprintf(&b, `<mtu>%d</mtu>`, n.MTU)
		}
		fmt.Fprintf(&b, `<ipv4DnsDhcpSwitch>%s</ipv4DnsDhcpSwitch>`, boolToXML(n.IPv4DNSDHCPSwitch))
		if n.DNS1 != "" {
			fmt.Fprintf(&b, `<dns1>%s</dns1>`, xmlEscapeText(n.DNS1))
		}
		if n.DNS2 != "" {
			fmt.Fprintf(&b, `<dns2>%s</dns2>`, xmlEscapeText(n.DNS2))
		}
		b.WriteString(`</item>`)
	}
	b.WriteString(`</nicConfigs></content>`)
	resp, err := c.CallXML(ctx, "editNetCfgV2", b.String())
	if err != nil {
		return err
	}
	return checkXMLSuccess("editNetCfgV2", resp)
}

// NetStatusItem describes live interface link state and throughput from /queryNetStatus.
type NetStatusItem struct {
	ID        string `json:"id"`
	LinkState string `json:"linkState,omitempty"`
	Speed     string `json:"speed,omitempty"`
	IP        string `json:"ip,omitempty"`
	MAC       string `json:"mac,omitempty"`
	RxKbps    int    `json:"rxKbps,omitempty"`
	TxKbps    int    `json:"txKbps,omitempty"`
}

// GetNetStatus queries live network interface status via POST /queryNetStatus.
func (c *Client) GetNetStatus(ctx context.Context) ([]NetStatusItem, error) {
	data, err := c.CallXML(ctx, "queryNetStatus", "")
	if err != nil {
		return nil, err
	}
	type rawNS struct {
		ID        string `xml:"id,attr"`
		Name      string `xml:"name"`
		LinkState string `xml:"linkState"`
		Status    string `xml:"status"`
		Speed     string `xml:"speed"`
		IP        string `xml:"ip"`
		MAC       string `xml:"mac"`
		RxKbps    string `xml:"rxRate"`
		TxKbps    string `xml:"txRate"`
	}
	var env struct {
		Status    string `xml:"status"`
		ErrorCode string `xml:"errorCode"`
		Content   struct {
			Items   []rawNS `xml:"item"`
			NicList struct {
				Items []rawNS `xml:"item"`
			} `xml:"nicList"`
		} `xml:"content"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("tvt queryNetStatus decode: %w", err)
	}
	if err := xmlStatusErr("queryNetStatus", env.Status, env.ErrorCode); err != nil {
		return nil, err
	}
	raws := env.Content.Items
	if len(raws) == 0 {
		raws = env.Content.NicList.Items
	}
	out := make([]NetStatusItem, 0, len(raws))
	for i, it := range raws {
		id := strings.TrimSpace(it.ID)
		if id == "" {
			id = strings.TrimSpace(it.Name)
		}
		if id == "" {
			id = fmt.Sprintf("eth%d", i)
		}
		st := strings.TrimSpace(it.LinkState)
		if st == "" {
			st = strings.TrimSpace(it.Status)
		}
		out = append(out, NetStatusItem{
			ID:        id,
			LinkState: st,
			Speed:     strings.TrimSpace(it.Speed),
			IP:        strings.TrimSpace(it.IP),
			MAC:       strings.TrimSpace(it.MAC),
			RxKbps:    parseFlexibleInt(it.RxKbps),
			TxKbps:    parseFlexibleInt(it.TxKbps),
		})
	}
	return out, nil
}

// NetPortCfgXML holds HTTP, HTTPS, Server/SDK, POS ports & virtual host toggle (/queryNetPortCfg).
type NetPortCfgXML struct {
	HTTPPort           int  `json:"httpPort"`
	HTTPSPort          int  `json:"httpsPort"`
	NetPort            int  `json:"netPort"`
	PosPort            int  `json:"posPort,omitempty"`
	VirtualHostEnabled bool `json:"virtualHostEnabled,omitempty"`
}

// GetNetPortCfg queries service port assignments via POST /queryNetPortCfg.
func (c *Client) GetNetPortCfg(ctx context.Context) (*NetPortCfgXML, error) {
	data, err := c.CallXML(ctx, "queryNetPortCfg", "")
	if err != nil {
		return nil, err
	}
	var env struct {
		Status    string `xml:"status"`
		ErrorCode string `xml:"errorCode"`
		Content   struct {
			HTTPPort           string `xml:"httpPort"`
			HTTPSPort          string `xml:"httpsPort"`
			NetPort            string `xml:"netPort"`
			PosPort            string `xml:"posPort"`
			VirtualHostEnabled string `xml:"virtualHostEnabled"`
		} `xml:"content"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("tvt queryNetPortCfg decode: %w", err)
	}
	if err := xmlStatusErr("queryNetPortCfg", env.Status, env.ErrorCode); err != nil {
		return nil, err
	}
	return &NetPortCfgXML{
		HTTPPort:           parseFlexibleInt(env.Content.HTTPPort),
		HTTPSPort:          parseFlexibleInt(env.Content.HTTPSPort),
		NetPort:            parseFlexibleInt(env.Content.NetPort),
		PosPort:            parseFlexibleInt(env.Content.PosPort),
		VirtualHostEnabled: xmlBool(env.Content.VirtualHostEnabled),
	}, nil
}

// SetNetPortCfg updates service port assignments via POST /editNetPortCfg.
func (c *Client) SetNetPortCfg(ctx context.Context, cfg NetPortCfgXML) error {
	for _, p := range []struct {
		name string
		val  int
	}{
		{"httpPort", cfg.HTTPPort},
		{"httpsPort", cfg.HTTPSPort},
		{"netPort", cfg.NetPort},
		{"posPort", cfg.PosPort},
	} {
		if p.val < 0 || p.val > 65535 {
			return fmt.Errorf("tvt editNetPortCfg: %w: %s=%d out of range", ErrInvalidParam, p.name, p.val)
		}
	}
	var b strings.Builder
	b.WriteString(`<content>`)
	if cfg.HTTPPort > 0 {
		fmt.Fprintf(&b, `<httpPort>%d</httpPort>`, cfg.HTTPPort)
	}
	if cfg.HTTPSPort > 0 {
		fmt.Fprintf(&b, `<httpsPort>%d</httpsPort>`, cfg.HTTPSPort)
	}
	if cfg.NetPort > 0 {
		fmt.Fprintf(&b, `<netPort>%d</netPort>`, cfg.NetPort)
	}
	if cfg.PosPort > 0 {
		fmt.Fprintf(&b, `<posPort>%d</posPort>`, cfg.PosPort)
	}
	fmt.Fprintf(&b, `<virtualHostEnabled>%s</virtualHostEnabled></content>`, boolToXML(cfg.VirtualHostEnabled))
	resp, err := c.CallXML(ctx, "editNetPortCfg", b.String())
	if err != nil {
		return err
	}
	return checkXMLSuccess("editNetPortCfg", resp)
}

// RTSPServerCfgXML holds RTSP server switch, port, authentication mode, and anonymous toggle.
type RTSPServerCfgXML struct {
	Switch          bool   `json:"switch"`
	AuthType        string `json:"authType,omitempty"` // digest | basic | none
	Port            int    `json:"port"`
	AnonymousAccess bool   `json:"anonymousAccess"`
}

// GetRTSPServer queries RTSP server configuration via POST /queryRTSPServer.
func (c *Client) GetRTSPServer(ctx context.Context) (*RTSPServerCfgXML, error) {
	data, err := c.CallXML(ctx, "queryRTSPServer", "")
	if err != nil {
		return nil, err
	}
	var env struct {
		Status    string `xml:"status"`
		ErrorCode string `xml:"errorCode"`
		Content   struct {
			Switch          string `xml:"rtspServerSwitch"`
			AuthType        string `xml:"rtspAuthType"`
			Port            string `xml:"rtspPort"`
			AnonymousAccess string `xml:"anonymousAccess"`
		} `xml:"content"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("tvt queryRTSPServer decode: %w", err)
	}
	if err := xmlStatusErr("queryRTSPServer", env.Status, env.ErrorCode); err != nil {
		return nil, err
	}
	return &RTSPServerCfgXML{
		Switch:          xmlBool(env.Content.Switch),
		AuthType:        strings.TrimSpace(env.Content.AuthType),
		Port:            parseFlexibleInt(env.Content.Port),
		AnonymousAccess: xmlBool(env.Content.AnonymousAccess),
	}, nil
}

// SetRTSPServer updates RTSP server configuration via POST /editRTSPServer.
func (c *Client) SetRTSPServer(ctx context.Context, cfg RTSPServerCfgXML) error {
	if cfg.Port < 0 || cfg.Port > 65535 {
		return fmt.Errorf("tvt editRTSPServer: %w: port=%d out of range", ErrInvalidParam, cfg.Port)
	}
	var b strings.Builder
	fmt.Fprintf(&b, `<content><rtspServerSwitch>%s</rtspServerSwitch>`, boolToXML(cfg.Switch))
	if cfg.AuthType != "" {
		fmt.Fprintf(&b, `<rtspAuthType>%s</rtspAuthType>`, xmlEscapeText(cfg.AuthType))
	}
	if cfg.Port > 0 {
		fmt.Fprintf(&b, `<rtspPort>%d</rtspPort>`, cfg.Port)
	}
	fmt.Fprintf(&b, `<anonymousAccess>%s</anonymousAccess></content>`, boolToXML(cfg.AnonymousAccess))
	resp, err := c.CallXML(ctx, "editRTSPServer", b.String())
	if err != nil {
		return err
	}
	return checkXMLSuccess("editRTSPServer", resp)
}

// ApiServerCfgXML holds HTTP API server switch & auth mode (/queryApiServer & /editApiServer).
type ApiServerCfgXML struct {
	Switch             bool   `json:"switch"`
	AuthenticationType string `json:"authenticationType,omitempty"`
	Port               int    `json:"port,omitempty"`
}

// GetApiServer queries API server configuration via POST /queryApiServer.
func (c *Client) GetApiServer(ctx context.Context) (*ApiServerCfgXML, error) {
	data, err := c.CallXML(ctx, "queryApiServer", "")
	if err != nil {
		return nil, err
	}
	var env struct {
		Status    string `xml:"status"`
		ErrorCode string `xml:"errorCode"`
		Content   struct {
			Switch   string `xml:"apiserverSwitch"`
			AuthType string `xml:"authenticationType"`
			Port     string `xml:"port"`
		} `xml:"content"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("tvt queryApiServer decode: %w", err)
	}
	if err := xmlStatusErr("queryApiServer", env.Status, env.ErrorCode); err != nil {
		return nil, err
	}
	return &ApiServerCfgXML{
		Switch:             xmlBool(env.Content.Switch),
		AuthenticationType: strings.TrimSpace(env.Content.AuthType),
		Port:               parseFlexibleInt(env.Content.Port),
	}, nil
}

// SetApiServer updates API server configuration via POST /editApiServer.
func (c *Client) SetApiServer(ctx context.Context, cfg ApiServerCfgXML) error {
	var b strings.Builder
	fmt.Fprintf(&b, `<content><apiserverSwitch>%s</apiserverSwitch>`, boolToXML(cfg.Switch))
	if cfg.AuthenticationType != "" {
		fmt.Fprintf(&b, `<authenticationType>%s</authenticationType>`, xmlEscapeText(cfg.AuthenticationType))
	}
	if cfg.Port > 0 {
		fmt.Fprintf(&b, `<port>%d</port>`, cfg.Port)
	}
	b.WriteString(`</content>`)
	resp, err := c.CallXML(ctx, "editApiServer", b.String())
	if err != nil {
		return err
	}
	return checkXMLSuccess("editApiServer", resp)
}

// UPnPPortXML describes one UPnP port forwarding entry.
type UPnPPortXML struct {
	PortType     string `json:"portType"`
	ExternalPort int    `json:"externalPort"`
	InternalPort int    `json:"internalPort"`
	Status       string `json:"status,omitempty"`
}

// UPnPCfgXML holds UPnP enablement, mapping mode, and active port mappings.
type UPnPCfgXML struct {
	Switch      bool          `json:"switch"`
	MappingType string        `json:"mappingType,omitempty"` // auto | manual
	Ports       []UPnPPortXML `json:"ports,omitempty"`
}

// GetUPnPCfg queries UPnP settings and port mapping status via POST /queryUPnPCfg.
func (c *Client) GetUPnPCfg(ctx context.Context) (*UPnPCfgXML, error) {
	data, err := c.CallXML(ctx, "queryUPnPCfg", "")
	if err != nil {
		return nil, err
	}
	var env struct {
		Status    string `xml:"status"`
		ErrorCode string `xml:"errorCode"`
		Content   struct {
			Switch      string `xml:"switch"`
			MappingType string `xml:"mappingType"`
			Ports       struct {
				Items []struct {
					PortType     string `xml:"portType"`
					ExternalPort string `xml:"externalPort"`
					InternalPort string `xml:"internalPort"`
					Status       string `xml:"status"`
				} `xml:"item"`
			} `xml:"ports"`
		} `xml:"content"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("tvt queryUPnPCfg decode: %w", err)
	}
	if err := xmlStatusErr("queryUPnPCfg", env.Status, env.ErrorCode); err != nil {
		return nil, err
	}
	res := &UPnPCfgXML{
		Switch:      xmlBool(env.Content.Switch),
		MappingType: strings.TrimSpace(env.Content.MappingType),
		Ports:       make([]UPnPPortXML, 0, len(env.Content.Ports.Items)),
	}
	for _, it := range env.Content.Ports.Items {
		res.Ports = append(res.Ports, UPnPPortXML{
			PortType:     strings.TrimSpace(it.PortType),
			ExternalPort: parseFlexibleInt(it.ExternalPort),
			InternalPort: parseFlexibleInt(it.InternalPort),
			Status:       strings.TrimSpace(it.Status),
		})
	}
	return res, nil
}

// SetUPnPCfg updates UPnP configuration via POST /editUPnPCfg.
func (c *Client) SetUPnPCfg(ctx context.Context, cfg UPnPCfgXML) error {
	var b strings.Builder
	fmt.Fprintf(&b, `<content><switch>%s</switch>`, boolToXML(cfg.Switch))
	if cfg.MappingType != "" {
		fmt.Fprintf(&b, `<mappingType>%s</mappingType>`, xmlEscapeText(cfg.MappingType))
	}
	if len(cfg.Ports) > 0 {
		fmt.Fprintf(&b, `<ports type="list" count="%d">`, len(cfg.Ports))
		for _, p := range cfg.Ports {
			fmt.Fprintf(&b, `<item><portType>%s</portType><externalPort>%d</externalPort><internalPort>%d</internalPort></item>`,
				xmlEscapeText(p.PortType), p.ExternalPort, p.InternalPort)
		}
		b.WriteString(`</ports>`)
	}
	b.WriteString(`</content>`)
	resp, err := c.CallXML(ctx, "editUPnPCfg", b.String())
	if err != nil {
		return err
	}
	return checkXMLSuccess("editUPnPCfg", resp)
}

// P2PCfgXML holds sanitized TVT P2P/NAT cloud configuration (/queryP2PCfg & /editP2PCfg).
// Security invariant: raw security/verification codes are NEVER queried or exposed.
type P2PCfgXML struct {
	Switch         bool   `json:"switch"`
	Index          int    `json:"index,omitempty"`
	NATServerState string `json:"natServerState,omitempty"`
	NATServerType  string `json:"natServerType,omitempty"` // NAT1_0 | NAT2_0
	SerialNumber   string `json:"sn,omitempty"`
	QRCodeContent  string `json:"qrCodeContent,omitempty"`
}

// GetP2PCfg queries TVT P2P/NAT state via POST /queryP2PCfg (NEVER calls querySecurityCode).
func (c *Client) GetP2PCfg(ctx context.Context) (*P2PCfgXML, error) {
	data, err := c.CallXML(ctx, "queryP2PCfg", "")
	if err != nil {
		return nil, err
	}
	var env struct {
		Status    string `xml:"status"`
		ErrorCode string `xml:"errorCode"`
		Content   struct {
			Switch struct {
				Index string `xml:"index,attr"`
				Text  string `xml:",chardata"`
			} `xml:"switch"`
			NATServerState string `xml:"natServerState"`
			NATServerType  string `xml:"natServerType"`
			SN             string `xml:"sn"`
			QRCodeContent  string `xml:"qrCodeContent"`
		} `xml:"content"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("tvt queryP2PCfg decode: %w", err)
	}
	if err := xmlStatusErr("queryP2PCfg", env.Status, env.ErrorCode); err != nil {
		return nil, err
	}
	return &P2PCfgXML{
		Switch:         xmlBool(env.Content.Switch.Text),
		Index:          parseFlexibleInt(env.Content.Switch.Index),
		NATServerState: strings.TrimSpace(env.Content.NATServerState),
		NATServerType:  strings.TrimSpace(env.Content.NATServerType),
		SerialNumber:   strings.TrimSpace(env.Content.SN),
		QRCodeContent:  strings.TrimSpace(env.Content.QRCodeContent),
	}, nil
}

// SetP2PCfg updates TVT P2P/NAT switch and NAT server type via POST /editP2PCfg.
func (c *Client) SetP2PCfg(ctx context.Context, cfg P2PCfgXML) error {
	var b strings.Builder
	b.WriteString(`<content>`)
	if cfg.Index > 0 {
		fmt.Fprintf(&b, `<switch index="%d">%s</switch>`, cfg.Index, boolToXML(cfg.Switch))
	} else {
		fmt.Fprintf(&b, `<switch>%s</switch>`, boolToXML(cfg.Switch))
	}
	if cfg.NATServerType != "" {
		fmt.Fprintf(&b, `<natServerType>%s</natServerType>`, xmlEscapeText(cfg.NATServerType))
	}
	b.WriteString(`</content>`)
	resp, err := c.CallXML(ctx, "editP2PCfg", b.String())
	if err != nil {
		return err
	}
	return checkXMLSuccess("editP2PCfg", resp)
}

// SecurityAccessCfgXML holds sanitized cloud security access settings (/querySecurityAccess).
// Security invariant: raw security code is write-only and never echoed in JSON.
type SecurityAccessCfgXML struct {
	Switch           bool   `json:"switch"`
	AllowAnonymous   bool   `json:"allowAnonymous,omitempty"`
	AuthMode         string `json:"authMode,omitempty"`
	HasSecurityCode  bool   `json:"hasSecurityCode"`
	NewSecurityCode  string `json:"-"` // write-only secret; never serialized
}

// GetSecurityAccess queries security access settings via POST /querySecurityAccess
// without exposing any raw security code.
func (c *Client) GetSecurityAccess(ctx context.Context) (*SecurityAccessCfgXML, error) {
	data, err := c.CallXML(ctx, "querySecurityAccess", "")
	if err != nil {
		return nil, err
	}
	var env struct {
		Status    string `xml:"status"`
		ErrorCode string `xml:"errorCode"`
		Content   struct {
			Switch         string `xml:"switch"`
			AllowAnonymous string `xml:"allowAnonymous"`
			AuthMode       string `xml:"authMode"`
			SecurityCode   string `xml:"securityCode"`
			HasCode        string `xml:"hasSecurityCode"`
		} `xml:"content"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("tvt querySecurityAccess decode: %w", err)
	}
	if err := xmlStatusErr("querySecurityAccess", env.Status, env.ErrorCode); err != nil {
		return nil, err
	}
	hasCode := xmlBool(env.Content.HasCode) || strings.TrimSpace(env.Content.SecurityCode) != ""
	return &SecurityAccessCfgXML{
		Switch:          xmlBool(env.Content.Switch),
		AllowAnonymous:  xmlBool(env.Content.AllowAnonymous),
		AuthMode:        strings.TrimSpace(env.Content.AuthMode),
		HasSecurityCode: hasCode,
	}, nil
}

// SetSecurityAccess updates security access settings via POST /editSecurityAccess.
func (c *Client) SetSecurityAccess(ctx context.Context, cfg SecurityAccessCfgXML) error {
	var b strings.Builder
	fmt.Fprintf(&b, `<content><switch>%s</switch><allowAnonymous>%s</allowAnonymous>`,
		boolToXML(cfg.Switch), boolToXML(cfg.AllowAnonymous))
	if cfg.AuthMode != "" {
		fmt.Fprintf(&b, `<authMode>%s</authMode>`, xmlEscapeText(cfg.AuthMode))
	}
	if cfg.NewSecurityCode != "" {
		fmt.Fprintf(&b, `<securityCode><![CDATA[%s]]></securityCode>`, xmlEscapeCDATA(cfg.NewSecurityCode))
	}
	b.WriteString(`</content>`)
	resp, err := c.CallXML(ctx, "editSecurityAccess", b.String())
	if err != nil {
		return err
	}
	return checkXMLSuccess("editSecurityAccess", resp)
}

// OnvifCfgXML holds ONVIF service enablement and auth configuration (/queryOnvifCfg & /editOnvifCfg).
type OnvifCfgXML struct {
	Switch          bool   `json:"switch"`
	AuthType        string `json:"authType,omitempty"`
	Version         string `json:"version,omitempty"`
	DiscoverySwitch bool   `json:"discoverySwitch,omitempty"`
}

// GetOnvifCfg queries ONVIF service settings via POST /queryOnvifCfg.
func (c *Client) GetOnvifCfg(ctx context.Context) (*OnvifCfgXML, error) {
	data, err := c.CallXML(ctx, "queryOnvifCfg", "")
	if err != nil {
		return nil, err
	}
	var env struct {
		Status    string `xml:"status"`
		ErrorCode string `xml:"errorCode"`
		Content   struct {
			Switch          string `xml:"switch"`
			OnvifSwitch     string `xml:"onvifSwitch"`
			AuthType        string `xml:"authType"`
			Version         string `xml:"version"`
			DiscoverySwitch string `xml:"discoverySwitch"`
		} `xml:"content"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("tvt queryOnvifCfg decode: %w", err)
	}
	if err := xmlStatusErr("queryOnvifCfg", env.Status, env.ErrorCode); err != nil {
		return nil, err
	}
	sw := xmlBool(env.Content.Switch)
	if env.Content.Switch == "" {
		sw = xmlBool(env.Content.OnvifSwitch)
	}
	return &OnvifCfgXML{
		Switch:          sw,
		AuthType:        strings.TrimSpace(env.Content.AuthType),
		Version:         strings.TrimSpace(env.Content.Version),
		DiscoverySwitch: xmlBool(env.Content.DiscoverySwitch),
	}, nil
}

// SetOnvifCfg updates ONVIF service settings via POST /editOnvifCfg.
func (c *Client) SetOnvifCfg(ctx context.Context, cfg OnvifCfgXML) error {
	var b strings.Builder
	fmt.Fprintf(&b, `<content><switch>%s</switch><onvifSwitch>%s</onvifSwitch>`, boolToXML(cfg.Switch), boolToXML(cfg.Switch))
	if cfg.AuthType != "" {
		fmt.Fprintf(&b, `<authType>%s</authType>`, xmlEscapeText(cfg.AuthType))
	}
	fmt.Fprintf(&b, `<discoverySwitch>%s</discoverySwitch></content>`, boolToXML(cfg.DiscoverySwitch))
	resp, err := c.CallXML(ctx, "editOnvifCfg", b.String())
	if err != nil {
		return err
	}
	return checkXMLSuccess("editOnvifCfg", resp)
}

// PasswordSecurityCfgXML holds password complexity, expiration, and login lockout policy.
type PasswordSecurityCfgXML struct {
	PwdSecLevel  string `json:"pwdSecLevel,omitempty"` // weak | medium | strong
	Expiration   int    `json:"expiration,omitempty"`  // days (0 = never)
	LockEnable   bool   `json:"lockEnable,omitempty"`
	LockTimes    int    `json:"lockTimes,omitempty"`
	LockDuration int    `json:"lockDuration,omitempty"` // minutes
}

// GetPasswordSecurity queries password security policy via POST /queryPasswordSecurity.
func (c *Client) GetPasswordSecurity(ctx context.Context) (*PasswordSecurityCfgXML, error) {
	data, err := c.CallXML(ctx, "queryPasswordSecurity", "")
	if err != nil {
		return nil, err
	}
	var env struct {
		Status    string `xml:"status"`
		ErrorCode string `xml:"errorCode"`
		Content   struct {
			PwdSecLevel  string `xml:"pwdSecLevel"`
			Expiration   string `xml:"expiration"`
			LockEnable   string `xml:"lockEnable"`
			LockTimes    string `xml:"lockTimes"`
			LockDuration string `xml:"lockDuration"`
		} `xml:"content"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("tvt queryPasswordSecurity decode: %w", err)
	}
	if err := xmlStatusErr("queryPasswordSecurity", env.Status, env.ErrorCode); err != nil {
		return nil, err
	}
	return &PasswordSecurityCfgXML{
		PwdSecLevel:  strings.TrimSpace(env.Content.PwdSecLevel),
		Expiration:   parseFlexibleInt(env.Content.Expiration),
		LockEnable:   xmlBool(env.Content.LockEnable),
		LockTimes:    parseFlexibleInt(env.Content.LockTimes),
		LockDuration: parseFlexibleInt(env.Content.LockDuration),
	}, nil
}

// SetPasswordSecurity updates password security policy via POST /editPasswordSecurity.
func (c *Client) SetPasswordSecurity(ctx context.Context, cfg PasswordSecurityCfgXML) error {
	var b strings.Builder
	b.WriteString(`<content>`)
	if cfg.PwdSecLevel != "" {
		fmt.Fprintf(&b, `<pwdSecLevel>%s</pwdSecLevel>`, xmlEscapeText(cfg.PwdSecLevel))
	}
	fmt.Fprintf(&b, `<expiration>%d</expiration><lockEnable>%s</lockEnable>`, cfg.Expiration, boolToXML(cfg.LockEnable))
	if cfg.LockTimes > 0 {
		fmt.Fprintf(&b, `<lockTimes>%d</lockTimes>`, cfg.LockTimes)
	}
	if cfg.LockDuration > 0 {
		fmt.Fprintf(&b, `<lockDuration>%d</lockDuration>`, cfg.LockDuration)
	}
	b.WriteString(`</content>`)
	resp, err := c.CallXML(ctx, "editPasswordSecurity", b.String())
	if err != nil {
		return err
	}
	return checkXMLSuccess("editPasswordSecurity", resp)
}

// BlackWhiteListCfgXML holds IP allow/refuse access filter configuration.
type BlackWhiteListCfgXML struct {
	Switch     bool     `json:"switch"`
	FilterType string   `json:"filterType"` // "allow" | "refuse"
	FilterList []string `json:"filterList"`
}

// GetBlackAndWhiteList queries IP filter allow/block list via POST /queryBlackAndWhiteList.
func (c *Client) GetBlackAndWhiteList(ctx context.Context) (*BlackWhiteListCfgXML, error) {
	data, err := c.CallXML(ctx, "queryBlackAndWhiteList", "")
	if err != nil {
		return nil, err
	}
	var env struct {
		Status    string `xml:"status"`
		ErrorCode string `xml:"errorCode"`
		Content   struct {
			Switch     string `xml:"switch"`
			FilterType string `xml:"filterType"`
			FilterList struct {
				Items []struct {
					IP   string `xml:"ip"`
					Text string `xml:",chardata"`
				} `xml:"item"`
			} `xml:"filterList"`
		} `xml:"content"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("tvt queryBlackAndWhiteList decode: %w", err)
	}
	if err := xmlStatusErr("queryBlackAndWhiteList", env.Status, env.ErrorCode); err != nil {
		return nil, err
	}
	list := make([]string, 0, len(env.Content.FilterList.Items))
	for _, it := range env.Content.FilterList.Items {
		v := strings.TrimSpace(it.IP)
		if v == "" {
			v = strings.TrimSpace(it.Text)
		}
		if v != "" {
			list = append(list, v)
		}
	}
	return &BlackWhiteListCfgXML{
		Switch:     xmlBool(env.Content.Switch),
		FilterType: strings.TrimSpace(env.Content.FilterType),
		FilterList: list,
	}, nil
}

// SetBlackAndWhiteList updates IP filter allow/block list via POST /editBlackAndWhiteList.
func (c *Client) SetBlackAndWhiteList(ctx context.Context, cfg BlackWhiteListCfgXML) error {
	ft := strings.ToLower(strings.TrimSpace(cfg.FilterType))
	if ft == "" {
		ft = "allow"
	}
	if ft != "allow" && ft != "refuse" {
		return fmt.Errorf("tvt editBlackAndWhiteList: %w: filterType=%q (want allow|refuse)", ErrInvalidParam, cfg.FilterType)
	}
	var b strings.Builder
	fmt.Fprintf(&b, `<content><switch>%s</switch><filterType>%s</filterType><filterList type="list" count="%d">`,
		boolToXML(cfg.Switch), ft, len(cfg.FilterList))
	for _, entry := range cfg.FilterList {
		fmt.Fprintf(&b, `<item><ip>%s</ip></item>`, xmlEscapeText(strings.TrimSpace(entry)))
	}
	b.WriteString(`</filterList></content>`)
	resp, err := c.CallXML(ctx, "editBlackAndWhiteList", b.String())
	if err != nil {
		return err
	}
	return checkXMLSuccess("editBlackAndWhiteList", resp)
}

// ArpCfgXML holds ARP anti-spoofing / gateway binding settings (/queryArpCfg & /editArpCfg).
type ArpCfgXML struct {
	Switch     bool   `json:"switch"`
	AutoBind   bool   `json:"autoBind,omitempty"`
	GatewayIP  string `json:"gatewayIp,omitempty"`
	GatewayMAC string `json:"gatewayMac,omitempty"`
}

// GetArpCfg queries ARP defense settings via POST /queryArpCfg.
func (c *Client) GetArpCfg(ctx context.Context) (*ArpCfgXML, error) {
	data, err := c.CallXML(ctx, "queryArpCfg", "")
	if err != nil {
		return nil, err
	}
	var env struct {
		Status    string `xml:"status"`
		ErrorCode string `xml:"errorCode"`
		Content   struct {
			Switch     string `xml:"switch"`
			AutoBind   string `xml:"autoBind"`
			GatewayIP  string `xml:"gatewayIp"`
			GatewayMAC string `xml:"gatewayMac"`
		} `xml:"content"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("tvt queryArpCfg decode: %w", err)
	}
	if err := xmlStatusErr("queryArpCfg", env.Status, env.ErrorCode); err != nil {
		return nil, err
	}
	return &ArpCfgXML{
		Switch:     xmlBool(env.Content.Switch),
		AutoBind:   xmlBool(env.Content.AutoBind),
		GatewayIP:  strings.TrimSpace(env.Content.GatewayIP),
		GatewayMAC: strings.TrimSpace(env.Content.GatewayMAC),
	}, nil
}

// SetArpCfg updates ARP defense settings via POST /editArpCfg.
func (c *Client) SetArpCfg(ctx context.Context, cfg ArpCfgXML) error {
	if err := validateOptionalIPv4("gatewayIp", cfg.GatewayIP); err != nil {
		return err
	}
	var b strings.Builder
	fmt.Fprintf(&b, `<content><switch>%s</switch><autoBind>%s</autoBind>`, boolToXML(cfg.Switch), boolToXML(cfg.AutoBind))
	if cfg.GatewayIP != "" {
		fmt.Fprintf(&b, `<gatewayIp>%s</gatewayIp>`, xmlEscapeText(cfg.GatewayIP))
	}
	if cfg.GatewayMAC != "" {
		fmt.Fprintf(&b, `<gatewayMac>%s</gatewayMac>`, xmlEscapeText(cfg.GatewayMAC))
	}
	b.WriteString(`</content>`)
	resp, err := c.CallXML(ctx, "editArpCfg", b.String())
	if err != nil {
		return err
	}
	return checkXMLSuccess("editArpCfg", resp)
}

// ============================================================================
// 2. Time, DST, AutoMaintenance, SystemCaps & BasicCfg
// ============================================================================

// TimeCfgXML holds NVMS-9000 timezone, DST, NTP/manual sync, and display format settings.
type TimeCfgXML struct {
	TimeZone       string `json:"timeZone"`
	DaylightSwitch bool   `json:"daylightSwitch"`
	SyncType       string `json:"syncType"` // "manually" | "NTP"
	NTPServer      string `json:"ntpServer,omitempty"`
	CurrentTime    string `json:"currentTime,omitempty"`
	DateFormat     string `json:"dateFormat,omitempty"`
	TimeFormat     string `json:"timeFormat,omitempty"`
}

// GetTimeCfgXML queries timezone, DST, NTP, and clock settings via POST /queryTimeCfg.
func (c *Client) GetTimeCfgXML(ctx context.Context) (*TimeCfgXML, error) {
	data, err := c.CallXML(ctx, "queryTimeCfg", "")
	if err != nil {
		return nil, err
	}
	var env struct {
		Status    string `xml:"status"`
		ErrorCode string `xml:"errorCode"`
		Content   struct {
			TimezoneInfo struct {
				TimeZone       string `xml:"timeZone"`
				DaylightSwitch string `xml:"daylightSwitch"`
			} `xml:"timezoneInfo"`
			SynchronizeInfo struct {
				Type        string `xml:"type"`
				NTPServer   string `xml:"ntpServer"`
				CurrentTime string `xml:"currentTime"`
			} `xml:"synchronizeInfo"`
			FormatInfo struct {
				Date string `xml:"date"`
				Time string `xml:"time"`
			} `xml:"formatInfo"`
		} `xml:"content"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("tvt queryTimeCfg decode: %w", err)
	}
	if err := xmlStatusErr("queryTimeCfg", env.Status, env.ErrorCode); err != nil {
		return nil, err
	}
	return &TimeCfgXML{
		TimeZone:       strings.TrimSpace(env.Content.TimezoneInfo.TimeZone),
		DaylightSwitch: xmlBool(env.Content.TimezoneInfo.DaylightSwitch),
		SyncType:       strings.TrimSpace(env.Content.SynchronizeInfo.Type),
		NTPServer:      strings.TrimSpace(env.Content.SynchronizeInfo.NTPServer),
		CurrentTime:    strings.TrimSpace(env.Content.SynchronizeInfo.CurrentTime),
		DateFormat:     strings.TrimSpace(env.Content.FormatInfo.Date),
		TimeFormat:     strings.TrimSpace(env.Content.FormatInfo.Time),
	}, nil
}

// SetTimeCfgXML updates timezone, DST, NTP/manual clock, and display format via POST /editTimeCfg.
func (c *Client) SetTimeCfgXML(ctx context.Context, cfg TimeCfgXML) error {
	var b strings.Builder
	b.WriteString(`<content>`)
	b.WriteString(`<timezoneInfo>`)
	if cfg.TimeZone != "" {
		fmt.Fprintf(&b, `<timeZone>%s</timeZone>`, xmlEscapeText(cfg.TimeZone))
	}
	fmt.Fprintf(&b, `<daylightSwitch>%s</daylightSwitch></timezoneInfo>`, boolToXML(cfg.DaylightSwitch))
	b.WriteString(`<synchronizeInfo>`)
	syncType := strings.TrimSpace(cfg.SyncType)
	if syncType == "" {
		if cfg.NTPServer != "" {
			syncType = "NTP"
		} else {
			syncType = "manually"
		}
	}
	fmt.Fprintf(&b, `<type>%s</type>`, xmlEscapeText(syncType))
	if cfg.NTPServer != "" {
		fmt.Fprintf(&b, `<ntpServer>%s</ntpServer>`, xmlEscapeText(cfg.NTPServer))
	}
	if cfg.CurrentTime != "" {
		fmt.Fprintf(&b, `<currentTime>%s</currentTime>`, xmlEscapeText(cfg.CurrentTime))
	}
	b.WriteString(`</synchronizeInfo>`)
	if cfg.DateFormat != "" || cfg.TimeFormat != "" {
		b.WriteString(`<formatInfo>`)
		if cfg.DateFormat != "" {
			fmt.Fprintf(&b, `<date>%s</date>`, xmlEscapeText(cfg.DateFormat))
		}
		if cfg.TimeFormat != "" {
			fmt.Fprintf(&b, `<time>%s</time>`, xmlEscapeText(cfg.TimeFormat))
		}
		b.WriteString(`</formatInfo>`)
	}
	b.WriteString(`</content>`)
	resp, err := c.CallXML(ctx, "editTimeCfg", b.String())
	if err != nil {
		return err
	}
	return checkXMLSuccess("editTimeCfg", resp)
}

// AutoMaintenanceCfgXML holds scheduled auto-reboot settings (/queryAutoMaintenance).
type AutoMaintenanceCfgXML struct {
	Switch   bool   `json:"switch"`
	Interval int    `json:"interval"` // 1..365 days
	Time     string `json:"time"`     // HH:MM
}

// GetAutoMaintenance queries scheduled auto-reboot settings via POST /queryAutoMaintenance.
func (c *Client) GetAutoMaintenance(ctx context.Context) (*AutoMaintenanceCfgXML, error) {
	data, err := c.CallXML(ctx, "queryAutoMaintenance", "")
	if err != nil {
		return nil, err
	}
	type node struct {
		Switch   string `xml:"switch"`
		Interval string `xml:"interval"`
		Time     string `xml:"time"`
	}
	var env struct {
		Status    string `xml:"status"`
		ErrorCode string `xml:"errorCode"`
		Content   struct {
			Cfg node `xml:"autoMaintenanceCfg"`
			node
		} `xml:"content"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("tvt queryAutoMaintenance decode: %w", err)
	}
	if err := xmlStatusErr("queryAutoMaintenance", env.Status, env.ErrorCode); err != nil {
		return nil, err
	}
	n := env.Content.Cfg
	if n.Switch == "" && n.Interval == "" && n.Time == "" {
		n = env.Content.node
	}
	return &AutoMaintenanceCfgXML{
		Switch:   xmlBool(n.Switch),
		Interval: parseFlexibleInt(n.Interval),
		Time:     strings.TrimSpace(n.Time),
	}, nil
}

// SetAutoMaintenance updates scheduled auto-reboot settings via POST /editAutoMaintenance.
func (c *Client) SetAutoMaintenance(ctx context.Context, cfg AutoMaintenanceCfgXML) error {
	interval := cfg.Interval
	if interval == 0 {
		interval = 7
	}
	if interval < 1 || interval > 365 {
		return fmt.Errorf("tvt editAutoMaintenance: %w: interval=%d out of range [1,365]", ErrInvalidParam, interval)
	}
	tm := strings.TrimSpace(cfg.Time)
	if tm == "" {
		tm = "03:00"
	}
	inner := fmt.Sprintf(`<content><autoMaintenanceCfg><switch>%s</switch><interval>%d</interval><time>%s</time></autoMaintenanceCfg></content>`,
		boolToXML(cfg.Switch), interval, xmlEscapeText(tm))
	resp, err := c.CallXML(ctx, "editAutoMaintenance", inner)
	if err != nil {
		return err
	}
	return checkXMLSuccess("editAutoMaintenance", resp)
}

// SystemCapsXML holds device hardware & feature capabilities from /querySystemCaps.
type SystemCapsXML struct {
	ChlMaxCount             int  `json:"chlMaxCount"`
	IPChlMaxCount           int  `json:"ipChlMaxCount"`
	PoeChlMaxCount          int  `json:"poeChlMaxCount"`
	SupportRaid             bool `json:"supportRaid"`
	SupportFaceMatch        bool `json:"supportFaceMatch"`
	SupportPlateMatch       bool `json:"supportPlateMatch"`
	SupportAlarmAudioConfig bool `json:"supportAlarmAudioConfig"`
	SupportModifyPoeMode    bool `json:"supportModifyPoeMode"`
	SupportDiskHealth       bool `json:"supportDiskHealth,omitempty"`
	SupportSmartTrack       bool `json:"supportSmartTrack,omitempty"`
}

// GetSystemCaps queries device hardware and feature flags via POST /querySystemCaps.
func (c *Client) GetSystemCaps(ctx context.Context) (*SystemCapsXML, error) {
	data, err := c.CallXML(ctx, "querySystemCaps", "")
	if err != nil {
		return nil, err
	}
	var env struct {
		Status    string `xml:"status"`
		ErrorCode string `xml:"errorCode"`
		Content   struct {
			ChlMaxCount             string `xml:"chlMaxCount"`
			IPChlMaxCount           string `xml:"ipChlMaxCount"`
			PoeChlMaxCount          string `xml:"poeChlMaxCount"`
			SupportRaid             string `xml:"supportRaid"`
			SupportFaceMatch        string `xml:"supportFaceMatch"`
			SupportPlateMatch       string `xml:"supportPlateMatch"`
			SupportAlarmAudioConfig string `xml:"supportAlarmAudioConfig"`
			SupportModifyPoeMode    string `xml:"supportModifyPoeMode"`
			SupportDiskHealth       string `xml:"supportDiskHealth"`
			SupportSmartTrack       string `xml:"supportSmartTrack"`
		} `xml:"content"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("tvt querySystemCaps decode: %w", err)
	}
	if err := xmlStatusErr("querySystemCaps", env.Status, env.ErrorCode); err != nil {
		return nil, err
	}
	ct := env.Content
	return &SystemCapsXML{
		ChlMaxCount:             parseFlexibleInt(ct.ChlMaxCount),
		IPChlMaxCount:           parseFlexibleInt(ct.IPChlMaxCount),
		PoeChlMaxCount:          parseFlexibleInt(ct.PoeChlMaxCount),
		SupportRaid:             xmlBool(ct.SupportRaid),
		SupportFaceMatch:        xmlBool(ct.SupportFaceMatch),
		SupportPlateMatch:       xmlBool(ct.SupportPlateMatch),
		SupportAlarmAudioConfig: xmlBool(ct.SupportAlarmAudioConfig),
		SupportModifyPoeMode:    xmlBool(ct.SupportModifyPoeMode),
		SupportDiskHealth:       xmlBool(ct.SupportDiskHealth),
		SupportSmartTrack:       xmlBool(ct.SupportSmartTrack),
	}, nil
}

// BasicCfgXML holds full system identity metadata from /queryBasicCfg.
type BasicCfgXML struct {
	Name            string `json:"name"`
	ProductModel    string `json:"productModel"`
	SoftwareVersion string `json:"softwareVersion"`
	HardwareVersion string `json:"hardwareVersion,omitempty"`
	KernelVersion   string `json:"kernelVersion,omitempty"`
	MCUVersion      string `json:"mcuVersion,omitempty"`
	SerialNumber    string `json:"sn,omitempty"`
	DeviceNumber    string `json:"deviceNumber,omitempty"`
	VideoType       string `json:"videoType,omitempty"`
	APIVersion      string `json:"apiVersion,omitempty"`
	ONVIFVersion    string `json:"onvifVersion,omitempty"`
}

// GetBasicCfg queries full device identity metadata via POST /queryBasicCfg.
func (c *Client) GetBasicCfg(ctx context.Context) (*BasicCfgXML, error) {
	data, err := c.CallXML(ctx, "queryBasicCfg", "")
	if err != nil {
		return nil, err
	}
	var env struct {
		Status    string `xml:"status"`
		ErrorCode string `xml:"errorCode"`
		Content   struct {
			Name            string `xml:"name"`
			ProductModel    string `xml:"productModel"`
			SoftwareVersion string `xml:"softwareVersion"`
			HardwareVersion string `xml:"hardwareVersion"`
			KenerlVersion   string `xml:"kenerlVersion"` // NVMS-9000 firmware spelling
			KernelVersion   string `xml:"kernelVersion"`
			MCUVersion      string `xml:"mcuVersion"`
			SN              string `xml:"sn"`
			DeviceNumber    string `xml:"deviceNumber"`
			VideoType       string `xml:"videoType"`
			APIVersion      string `xml:"apiVersion"`
			ONVIFVersion    string `xml:"onvifVersion"`
		} `xml:"content"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("tvt queryBasicCfg decode: %w", err)
	}
	if err := xmlStatusErr("queryBasicCfg", env.Status, env.ErrorCode); err != nil {
		return nil, err
	}
	ct := env.Content
	kernel := strings.TrimSpace(ct.KenerlVersion)
	if kernel == "" {
		kernel = strings.TrimSpace(ct.KernelVersion)
	}
	sn := strings.TrimSpace(ct.SN)
	if sn == "" {
		sn = strings.TrimSpace(ct.DeviceNumber)
	}
	return &BasicCfgXML{
		Name:            strings.TrimSpace(ct.Name),
		ProductModel:    strings.TrimSpace(ct.ProductModel),
		SoftwareVersion: strings.TrimSpace(ct.SoftwareVersion),
		HardwareVersion: strings.TrimSpace(ct.HardwareVersion),
		KernelVersion:   kernel,
		MCUVersion:      strings.TrimSpace(ct.MCUVersion),
		SerialNumber:    sn,
		DeviceNumber:    strings.TrimSpace(ct.DeviceNumber),
		VideoType:       strings.TrimSpace(ct.VideoType),
		APIVersion:      strings.TrimSpace(ct.APIVersion),
		ONVIFVersion:    strings.TrimSpace(ct.ONVIFVersion),
	}, nil
}

// ============================================================================
// 3. Record Schedule, Distribute Info & Live Recording Status
// ============================================================================

// RecordScheduleChannelXML maps one channel to its schedule template GUIDs.
type RecordScheduleChannelXML struct {
	ChannelID        string `json:"channelId"`
	Channel          int    `json:"channel"` // 1-based
	ScheduleRecID    string `json:"scheduleRecId,omitempty"`
	MotionRecID      string `json:"motionRecId,omitempty"`
	AlarmRecID       string `json:"alarmRecId,omitempty"`
	IntelligentRecID string `json:"intelligentRecId,omitempty"`
}

// ScheduleSegmentXML represents one time span ("HH:MM" .. "HH:MM") within a weekday.
type ScheduleSegmentXML struct {
	Start string `json:"start"`
	End   string `json:"end"`
}

// ScheduleDayXML holds all active segments for one day of a weekly schedule template.
type ScheduleDayXML struct {
	Day      string               `json:"day"` // e.g. "Monday", "Tuesday", ..., "Sunday"
	Segments []ScheduleSegmentXML `json:"segments"`
}

// ScheduleTemplateXML describes one reusable weekly schedule template (/querySchedule).
type ScheduleTemplateXML struct {
	ID   string           `json:"id"`
	Name string           `json:"name,omitempty"`
	Days []ScheduleDayXML `json:"days,omitempty"`
}

// RecordScheduleBundleXML aggregates per-channel schedule assignments and templates.
type RecordScheduleBundleXML struct {
	Channels  []RecordScheduleChannelXML `json:"channels"`
	Templates []ScheduleTemplateXML      `json:"templates,omitempty"`
}

// GetRecordScheduleXML aggregates /queryRecordScheduleList, /queryScheduleList,
// and per-template /querySchedule details.
func (c *Client) GetRecordScheduleXML(ctx context.Context) (*RecordScheduleBundleXML, error) {
	data, err := c.CallXML(ctx, "queryRecordScheduleList", "")
	if err != nil {
		return nil, err
	}
	var env struct {
		Status    string `xml:"status"`
		ErrorCode string `xml:"errorCode"`
		Content   struct {
			Items []struct {
				ID          string `xml:"id,attr"`
				ChlIndex    int    `xml:"chlIndex"`
				ScheduleRec struct {
					ID   string `xml:"id,attr"`
					Text string `xml:",chardata"`
				} `xml:"scheduleRec"`
				MotionRec struct {
					ID   string `xml:"id,attr"`
					Text string `xml:",chardata"`
				} `xml:"motionRec"`
				AlarmRec struct {
					ID   string `xml:"id,attr"`
					Text string `xml:",chardata"`
				} `xml:"alarmRec"`
				IntelligentRec struct {
					ID   string `xml:"id,attr"`
					Text string `xml:",chardata"`
				} `xml:"intelligentRec"`
			} `xml:"item"`
		} `xml:"content"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("tvt queryRecordScheduleList decode: %w", err)
	}
	if err := xmlStatusErr("queryRecordScheduleList", env.Status, env.ErrorCode); err != nil {
		return nil, err
	}
	pickID := func(attr, text string) string {
		if s := strings.TrimSpace(attr); s != "" {
			return s
		}
		return strings.TrimSpace(text)
	}
	bundle := &RecordScheduleBundleXML{
		Channels: make([]RecordScheduleChannelXML, 0, len(env.Content.Items)),
	}
	for i, it := range env.Content.Items {
		chID := strings.TrimSpace(it.ID)
		ch1 := c.resolveChannelNumFromID(ctx, chID, it.ChlIndex, i)
		bundle.Channels = append(bundle.Channels, RecordScheduleChannelXML{
			ChannelID:        chID,
			Channel:          ch1,
			ScheduleRecID:    pickID(it.ScheduleRec.ID, it.ScheduleRec.Text),
			MotionRecID:      pickID(it.MotionRec.ID, it.MotionRec.Text),
			AlarmRecID:       pickID(it.AlarmRec.ID, it.AlarmRec.Text),
			IntelligentRecID: pickID(it.IntelligentRec.ID, it.IntelligentRec.Text),
		})
	}
	sort.Slice(bundle.Channels, func(i, j int) bool { return bundle.Channels[i].Channel < bundle.Channels[j].Channel })

	// Best-effort fetch of schedule templates via queryScheduleList + querySchedule.
	if listData, lerr := c.CallXML(ctx, "queryScheduleList", ""); lerr == nil {
		var lenv struct {
			Status  string `xml:"status"`
			Content struct {
				Items []struct {
					ID   string `xml:"id,attr"`
					Name string `xml:"name"`
				} `xml:"item"`
			} `xml:"content"`
		}
		if xml.Unmarshal(listData, &lenv) == nil && strings.EqualFold(lenv.Status, "success") {
			for _, st := range lenv.Content.Items {
				sid := strings.TrimSpace(st.ID)
				if sid == "" {
					continue
				}
				tmpl := ScheduleTemplateXML{ID: sid, Name: strings.TrimSpace(st.Name)}
				if detailData, derr := c.CallXML(ctx, "querySchedule", fmt.Sprintf(`<condition><schedule id="%s"/></condition>`, xmlEscapeText(sid))); derr == nil {
					var denv struct {
						Status  string `xml:"status"`
						Content struct {
							Schedule struct {
								Name   string `xml:"name"`
								Weekly struct {
									Days []struct {
										Name  string `xml:"name,attr"`
										Day   string `xml:"day,attr"`
										Items []struct {
											Start string `xml:"start,attr"`
											End   string `xml:"end,attr"`
											Text  string `xml:",chardata"`
										} `xml:"item"`
									} `xml:"day"`
								} `xml:"weekly"`
							} `xml:"schedule"`
						} `xml:"content"`
					}
					if xml.Unmarshal(detailData, &denv) == nil && strings.EqualFold(denv.Status, "success") {
						if nm := strings.TrimSpace(denv.Content.Schedule.Name); nm != "" {
							tmpl.Name = nm
						}
						for _, d := range denv.Content.Schedule.Weekly.Days {
							dayName := strings.TrimSpace(d.Name)
							if dayName == "" {
								dayName = strings.TrimSpace(d.Day)
							}
							var segs []ScheduleSegmentXML
							for _, seg := range d.Items {
								stStr := strings.TrimSpace(seg.Start)
								enStr := strings.TrimSpace(seg.End)
								if stStr == "" && enStr == "" && strings.Contains(seg.Text, "-") {
									parts := strings.SplitN(strings.TrimSpace(seg.Text), "-", 2)
									stStr = strings.TrimSpace(parts[0])
									enStr = strings.TrimSpace(parts[1])
								}
								if stStr != "" && enStr != "" {
									segs = append(segs, ScheduleSegmentXML{Start: stStr, End: enStr})
								}
							}
							tmpl.Days = append(tmpl.Days, ScheduleDayXML{Day: dayName, Segments: segs})
						}
					}
				}
				bundle.Templates = append(bundle.Templates, tmpl)
			}
		}
	}
	return bundle, nil
}

// SetRecordScheduleXML updates per-channel schedule mappings (/editRecordScheduleList)
// and/or weekly schedule templates (/editSchedule).
func (c *Client) SetRecordScheduleXML(ctx context.Context, channels []RecordScheduleChannelXML, templates []ScheduleTemplateXML) error {
	if len(channels) > 0 {
		var b strings.Builder
		fmt.Fprintf(&b, `<content type="list" count="%d">`, len(channels))
		for _, ch := range channels {
			chID := strings.TrimSpace(ch.ChannelID)
			if chID == "" && ch.Channel > 0 {
				chID = c.ChannelID(ctx, ch.Channel-1)
			}
			fmt.Fprintf(&b, `<item id="%s">`, xmlEscapeText(chID))
			if ch.ScheduleRecID != "" {
				fmt.Fprintf(&b, `<scheduleRec id="%s"/>`, xmlEscapeText(ch.ScheduleRecID))
			}
			if ch.MotionRecID != "" {
				fmt.Fprintf(&b, `<motionRec id="%s"/>`, xmlEscapeText(ch.MotionRecID))
			}
			if ch.AlarmRecID != "" {
				fmt.Fprintf(&b, `<alarmRec id="%s"/>`, xmlEscapeText(ch.AlarmRecID))
			}
			if ch.IntelligentRecID != "" {
				fmt.Fprintf(&b, `<intelligentRec id="%s"/>`, xmlEscapeText(ch.IntelligentRecID))
			}
			b.WriteString(`</item>`)
		}
		b.WriteString(`</content>`)
		resp, err := c.CallXML(ctx, "editRecordScheduleList", b.String())
		if err != nil {
			return err
		}
		if err := checkXMLSuccess("editRecordScheduleList", resp); err != nil {
			return err
		}
	}

	for _, tmpl := range templates {
		if strings.TrimSpace(tmpl.ID) == "" {
			return fmt.Errorf("tvt editSchedule: %w: empty schedule template id", ErrInvalidParam)
		}
		var b strings.Builder
		fmt.Fprintf(&b, `<content><schedule id="%s">`, xmlEscapeText(tmpl.ID))
		if tmpl.Name != "" {
			fmt.Fprintf(&b, `<name><![CDATA[%s]]></name>`, xmlEscapeCDATA(tmpl.Name))
		}
		b.WriteString(`<weekly>`)
		for _, d := range tmpl.Days {
			fmt.Fprintf(&b, `<day name="%s">`, xmlEscapeText(d.Day))
			for _, seg := range d.Segments {
				fmt.Fprintf(&b, `<item start="%s" end="%s">%s-%s</item>`,
					xmlEscapeText(seg.Start), xmlEscapeText(seg.End), xmlEscapeText(seg.Start), xmlEscapeText(seg.End))
			}
			b.WriteString(`</day>`)
		}
		b.WriteString(`</weekly></schedule></content>`)
		resp, err := c.CallXML(ctx, "editSchedule", b.String())
		if err != nil {
			return err
		}
		if err := checkXMLSuccess("editSchedule", resp); err != nil {
			return err
		}
	}
	return nil
}

// RecordDistributeInfoXML holds recycle/overwrite & dual-stream recording settings + bandwidth budget.
type RecordDistributeInfoXML struct {
	LoopRecSwitch         bool `json:"loopRecSwitch"`
	DoubleStreamRecSwitch bool `json:"doubleStreamRecSwitch"`
	MaxBitrateKbps        int  `json:"maxBitrateKbps,omitempty"`
	UsedBitrateKbps       int  `json:"usedBitrateKbps,omitempty"`
	RemainBitrateKbps     int  `json:"remainBitrateKbps,omitempty"`
}

// GetRecordDistributeInfo queries overwrite/dual-stream settings via POST /queryRecordDistributeInfo.
func (c *Client) GetRecordDistributeInfo(ctx context.Context) (*RecordDistributeInfoXML, error) {
	data, err := c.CallXML(ctx, "queryRecordDistributeInfo", "")
	if err != nil {
		return nil, err
	}
	var env struct {
		Status    string `xml:"status"`
		ErrorCode string `xml:"errorCode"`
		Content   struct {
			LoopRecSwitch         string `xml:"loopRecSwitch"`
			DoubleStreamRecSwitch string `xml:"doubleStreamRecSwitch"`
			MaxBitrate            string `xml:"maxBitrate"`
			UsedBitrate           string `xml:"usedBitrate"`
			RemainBitrate         string `xml:"remainBitrate"`
		} `xml:"content"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("tvt queryRecordDistributeInfo decode: %w", err)
	}
	if err := xmlStatusErr("queryRecordDistributeInfo", env.Status, env.ErrorCode); err != nil {
		return nil, err
	}
	return &RecordDistributeInfoXML{
		LoopRecSwitch:         xmlBool(env.Content.LoopRecSwitch),
		DoubleStreamRecSwitch: xmlBool(env.Content.DoubleStreamRecSwitch),
		MaxBitrateKbps:        parseFlexibleInt(env.Content.MaxBitrate),
		UsedBitrateKbps:       parseFlexibleInt(env.Content.UsedBitrate),
		RemainBitrateKbps:     parseFlexibleInt(env.Content.RemainBitrate),
	}, nil
}

// SetRecordDistributeInfo updates overwrite/dual-stream settings via POST /editRecordDistributeInfo.
func (c *Client) SetRecordDistributeInfo(ctx context.Context, cfg RecordDistributeInfoXML) error {
	inner := fmt.Sprintf(`<content><loopRecSwitch>%s</loopRecSwitch><doubleStreamRecSwitch>%s</doubleStreamRecSwitch></content>`,
		boolToXML(cfg.LoopRecSwitch), boolToXML(cfg.DoubleStreamRecSwitch))
	resp, err := c.CallXML(ctx, "editRecordDistributeInfo", inner)
	if err != nil {
		return err
	}
	return checkXMLSuccess("editRecordDistributeInfo", resp)
}

// RecStatusItemXML describes live per-channel recording status from /queryRecStatus.
type RecStatusItemXML struct {
	ChannelID  string   `json:"channelId"`
	Channel    int      `json:"channel"` // 1-based
	RecStatus  string   `json:"recStatus"` // "on" | "off" | "abnormal"
	Resolution string   `json:"resolution,omitempty"`
	FrameRate  int      `json:"frameRate,omitempty"`
	Quality    int      `json:"quality,omitempty"`
	BitType    string   `json:"bitType,omitempty"`
	RecTypes   []string `json:"recTypes,omitempty"`
}

// GetRecStatus queries live recording status across channels via POST /queryRecStatus.
func (c *Client) GetRecStatus(ctx context.Context) ([]RecStatusItemXML, error) {
	data, err := c.CallXML(ctx, "queryRecStatus", "")
	if err != nil {
		return nil, err
	}
	var env struct {
		Status    string `xml:"status"`
		ErrorCode string `xml:"errorCode"`
		Content   struct {
			Items []struct {
				ID         string `xml:"id,attr"`
				ChlIndex   int    `xml:"chlIndex"`
				RecStatus  string `xml:"recStatus"`
				Resolution string `xml:"resolution"`
				FrameRate  string `xml:"frameRate"`
				Quality    string `xml:"quality"`
				BitType    string `xml:"bitType"`
				RecTypes   struct {
					Items []string `xml:"item"`
				} `xml:"recTypes"`
			} `xml:"item"`
		} `xml:"content"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("tvt queryRecStatus decode: %w", err)
	}
	if err := xmlStatusErr("queryRecStatus", env.Status, env.ErrorCode); err != nil {
		return nil, err
	}
	out := make([]RecStatusItemXML, 0, len(env.Content.Items))
	for i, it := range env.Content.Items {
		chID := strings.TrimSpace(it.ID)
		ch1 := c.resolveChannelNumFromID(ctx, chID, it.ChlIndex, i)
		out = append(out, RecStatusItemXML{
			ChannelID:  chID,
			Channel:    ch1,
			RecStatus:  strings.TrimSpace(it.RecStatus),
			Resolution: strings.TrimSpace(it.Resolution),
			FrameRate:  parseFlexibleInt(it.FrameRate),
			Quality:    parseFlexibleInt(it.Quality),
			BitType:    strings.TrimSpace(it.BitType),
			RecTypes:   it.RecTypes.Items,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Channel < out[j].Channel })
	return out, nil
}

// ============================================================================
// 4. NVR Channels, PoE Power, LAN Discovery & Add/Edit/Delete
// ============================================================================

// ChlStatusItemXML holds live per-channel online/motion/AI/recording status (/queryChlStatus).
type ChlStatusItemXML struct {
	ChannelID         string `json:"channelId"`
	Channel           int    `json:"channel"` // 1-based
	Name              string `json:"name,omitempty"`
	Online            bool   `json:"online"`
	MotionStatus      bool   `json:"motionStatus"`
	IntelligentStatus bool   `json:"intelligentStatus"`
	RecStatus         string `json:"recStatus,omitempty"`
}

// GetChlStatus queries live channel online/event/recording status via POST /queryChlStatus.
func (c *Client) GetChlStatus(ctx context.Context) ([]ChlStatusItemXML, error) {
	data, err := c.CallXML(ctx, "queryChlStatus", "")
	if err != nil {
		return nil, err
	}
	var env struct {
		Status    string `xml:"status"`
		ErrorCode string `xml:"errorCode"`
		Content   struct {
			Items []struct {
				ID                string `xml:"id,attr"`
				ChlIndex          int    `xml:"chlIndex"`
				Name              string `xml:"name"`
				Online            string `xml:"online"`
				MotionStatus      string `xml:"motionStatus"`
				IntelligentStatus string `xml:"intelligentStatus"`
				RecStatus         string `xml:"recStatus"`
			} `xml:"item"`
		} `xml:"content"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("tvt queryChlStatus decode: %w", err)
	}
	if err := xmlStatusErr("queryChlStatus", env.Status, env.ErrorCode); err != nil {
		return nil, err
	}
	out := make([]ChlStatusItemXML, 0, len(env.Content.Items))
	for i, it := range env.Content.Items {
		chID := strings.TrimSpace(it.ID)
		ch1 := c.resolveChannelNumFromID(ctx, chID, it.ChlIndex, i)
		out = append(out, ChlStatusItemXML{
			ChannelID:         chID,
			Channel:           ch1,
			Name:              strings.TrimSpace(it.Name),
			Online:            xmlBool(it.Online),
			MotionStatus:      xmlBool(it.MotionStatus),
			IntelligentStatus: xmlBool(it.IntelligentStatus),
			RecStatus:         strings.TrimSpace(it.RecStatus),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Channel < out[j].Channel })
	return out, nil
}

// PoePortPowerXML describes one NVR PoE port's switch & power draw.
type PoePortPowerXML struct {
	Index  int     `json:"index"`
	Switch bool    `json:"switch"`
	PowerW float64 `json:"powerW"`
	Status string  `json:"status,omitempty"`
}

// PoePowerXML holds NVR PoE budget and per-port readings from /queryPoePower.
type PoePowerXML struct {
	TotalPowerW  float64           `json:"totalPowerW"`
	RemainPowerW float64           `json:"remainPowerW"`
	Ports        []PoePortPowerXML `json:"ports"`
}

// GetPoePower queries NVR PoE power budget and per-port draw via POST /queryPoePower.
func (c *Client) GetPoePower(ctx context.Context) (*PoePowerXML, error) {
	data, err := c.CallXML(ctx, "queryPoePower", "")
	if err != nil {
		return nil, err
	}
	var env struct {
		Status    string `xml:"status"`
		ErrorCode string `xml:"errorCode"`
		Content   struct {
			TotalPower  string `xml:"totalPower"`
			RemainPower string `xml:"remainPower"`
			PoePort     struct {
				Items []struct {
					ID     string `xml:"id,attr"`
					Index  string `xml:"index,attr"`
					Switch string `xml:"switch"`
					Power  string `xml:"power"`
					Status string `xml:"status"`
				} `xml:"item"`
			} `xml:"poePort"`
		} `xml:"content"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("tvt queryPoePower decode: %w", err)
	}
	if err := xmlStatusErr("queryPoePower", env.Status, env.ErrorCode); err != nil {
		return nil, err
	}
	res := &PoePowerXML{
		TotalPowerW:  parseFlexibleFloat(env.Content.TotalPower),
		RemainPowerW: parseFlexibleFloat(env.Content.RemainPower),
		Ports:        make([]PoePortPowerXML, 0, len(env.Content.PoePort.Items)),
	}
	for i, it := range env.Content.PoePort.Items {
		idx := parseFlexibleInt(it.Index)
		if idx <= 0 {
			idx = parseFlexibleInt(it.ID)
		}
		if idx <= 0 {
			idx = i + 1
		}
		res.Ports = append(res.Ports, PoePortPowerXML{
			Index:  idx,
			Switch: xmlBool(it.Switch),
			PowerW: parseFlexibleFloat(it.Power),
			Status: strings.TrimSpace(it.Status),
		})
	}
	return res, nil
}

// OnlineChlItemXML describes one entry from /queryOnlineChlList.
type OnlineChlItemXML struct {
	ChannelID string `json:"channelId"`
	Channel   int    `json:"channel"` // 1-based
	Name      string `json:"name,omitempty"`
	Online    bool   `json:"online"`
}

// GetOnlineChlList queries online channel IDs via POST /queryOnlineChlList.
func (c *Client) GetOnlineChlList(ctx context.Context) ([]OnlineChlItemXML, error) {
	data, err := c.CallXML(ctx, "queryOnlineChlList", "")
	if err != nil {
		return nil, err
	}
	var env struct {
		Status    string `xml:"status"`
		ErrorCode string `xml:"errorCode"`
		Content   struct {
			Items []struct {
				ID       string `xml:"id,attr"`
				ChlIndex int    `xml:"chlIndex"`
				Name     string `xml:"name"`
				Online   string `xml:"online"`
				Text     string `xml:",chardata"`
			} `xml:"item"`
		} `xml:"content"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("tvt queryOnlineChlList decode: %w", err)
	}
	if err := xmlStatusErr("queryOnlineChlList", env.Status, env.ErrorCode); err != nil {
		return nil, err
	}
	out := make([]OnlineChlItemXML, 0, len(env.Content.Items))
	for i, it := range env.Content.Items {
		chID := strings.TrimSpace(it.ID)
		if chID == "" {
			chID = strings.TrimSpace(it.Text)
		}
		if chID == "" {
			continue
		}
		ch1 := c.resolveChannelNumFromID(ctx, chID, it.ChlIndex, i)
		online := true
		if strings.TrimSpace(it.Online) != "" {
			online = xmlBool(it.Online)
		}
		out = append(out, OnlineChlItemXML{
			ChannelID: chID,
			Channel:   ch1,
			Name:      strings.TrimSpace(it.Name),
			Online:    online,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Channel < out[j].Channel })
	return out, nil
}

// LanFreeDeviceXML describes one unadded IP camera discovered on LAN/PoE by the NVR.
type LanFreeDeviceXML struct {
	IP        string `json:"ip"`
	Port      int    `json:"port,omitempty"`
	HTTPPort  int    `json:"httpPort,omitempty"`
	RTSPPort  int    `json:"rtspPort,omitempty"`
	Protocol  string `json:"protocol,omitempty"`
	Vendor    string `json:"vendor,omitempty"`
	Model     string `json:"model,omitempty"`
	MAC       string `json:"mac,omitempty"`
	Serial    string `json:"serial,omitempty"`
	Activated bool   `json:"activated,omitempty"`
}

// DiscoverLanFreeDevices discovers unadded IP cameras on the NVR's LAN/PoE bus via POST /queryLanFreeDeviceList.
func (c *Client) DiscoverLanFreeDevices(ctx context.Context) ([]LanFreeDeviceXML, error) {
	data, err := c.CallXML(ctx, "queryLanFreeDeviceList", "")
	if err != nil {
		return nil, err
	}
	var env struct {
		Status    string `xml:"status"`
		ErrorCode string `xml:"errorCode"`
		Content   struct {
			Items []struct {
				IP           string `xml:"ip"`
				Port         string `xml:"port"`
				HTTPPort     string `xml:"httpPort"`
				RTSPPort     string `xml:"rtspPort"`
				ProtocolType string `xml:"protocolType"`
				Manufacturer string `xml:"manufacturer"`
				ProductModel string `xml:"productModel"`
				MAC          string `xml:"mac"`
				SN           string `xml:"sn"`
				Activated    string `xml:"activated"`
			} `xml:"item"`
		} `xml:"content"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("tvt queryLanFreeDeviceList decode: %w", err)
	}
	if err := xmlStatusErr("queryLanFreeDeviceList", env.Status, env.ErrorCode); err != nil {
		return nil, err
	}
	out := make([]LanFreeDeviceXML, 0, len(env.Content.Items))
	for _, it := range env.Content.Items {
		ip := strings.TrimSpace(it.IP)
		if ip == "" {
			continue
		}
		out = append(out, LanFreeDeviceXML{
			IP:        ip,
			Port:      parseFlexibleInt(it.Port),
			HTTPPort:  parseFlexibleInt(it.HTTPPort),
			RTSPPort:  parseFlexibleInt(it.RTSPPort),
			Protocol:  strings.TrimSpace(it.ProtocolType),
			Vendor:    strings.TrimSpace(it.Manufacturer),
			Model:     strings.TrimSpace(it.ProductModel),
			MAC:       strings.TrimSpace(it.MAC),
			Serial:    strings.TrimSpace(it.SN),
			Activated: xmlBool(it.Activated),
		})
	}
	return out, nil
}

// DevManageItem carries add/update parameters for one NVR IP channel (/createDevList & /editDev).
type DevManageItem struct {
	ID       string `json:"id,omitempty"`
	Channel  int    `json:"channel,omitempty"` // 1-based channel slot
	Name     string `json:"name,omitempty"`
	IP       string `json:"ip,omitempty"`
	Port     int    `json:"port,omitempty"`
	Protocol string `json:"protocol,omitempty"` // e.g. "ONVIF" | "TVT" | "PRIVATE"
	Username string `json:"username,omitempty"`
	Password string `json:"-"` // write-only secret; AES-ECB zero-padded with sessionKey
	Enable   *bool  `json:"enable,omitempty"`
}

// AddDevList adds one or more IP cameras to the NVR via POST /createDevList,
// encrypting non-empty IPC passwords with AES-ECB zero-padding using sessionKey.
func (c *Client) AddDevList(ctx context.Context, items []DevManageItem) error {
	if len(items) == 0 {
		return fmt.Errorf("tvt createDevList: %w: empty device list", ErrInvalidParam)
	}
	for _, it := range items {
		if strings.TrimSpace(it.IP) == "" {
			return fmt.Errorf("tvt createDevList: %w: empty device IP", ErrInvalidParam)
		}
		if err := validateOptionalIPv4("ip", it.IP); err != nil {
			return err
		}
	}
	resp, err := c.callXMLBuilder(ctx, "createDevList", func() string {
		var b strings.Builder
		fmt.Fprintf(&b, `<content type="list" count="%d">`, len(items))
		for _, it := range items {
			b.WriteString(`<item>`)
			if it.Channel > 0 {
				fmt.Fprintf(&b, `<chlIndex>%d</chlIndex>`, it.Channel)
			}
			if it.Name != "" {
				fmt.Fprintf(&b, `<name><![CDATA[%s]]></name>`, xmlEscapeCDATA(it.Name))
			}
			fmt.Fprintf(&b, `<ip>%s</ip>`, xmlEscapeText(strings.TrimSpace(it.IP)))
			if it.Port > 0 {
				fmt.Fprintf(&b, `<port>%d</port>`, it.Port)
			}
			if it.Protocol != "" {
				fmt.Fprintf(&b, `<protocolType>%s</protocolType>`, xmlEscapeText(it.Protocol))
			}
			if it.Username != "" {
				fmt.Fprintf(&b, `<userName><![CDATA[%s]]></userName>`, xmlEscapeCDATA(it.Username))
			}
			if it.Password != "" {
				enc, secVer := c.encryptIPCField(it.Password)
				if secVer != "" {
					fmt.Fprintf(&b, `<password securityVer="%s"><![CDATA[%s]]></password>`, xmlEscapeText(secVer), xmlEscapeCDATA(enc))
				} else {
					fmt.Fprintf(&b, `<password><![CDATA[%s]]></password>`, xmlEscapeCDATA(enc))
				}
			}
			if it.Enable != nil {
				fmt.Fprintf(&b, `<enable>%s</enable>`, boolToXML(*it.Enable))
			}
			b.WriteString(`</item>`)
		}
		b.WriteString(`</content>`)
		return b.String()
	})
	if err != nil {
		return err
	}
	if err := checkXMLSuccess("createDevList", resp); err != nil {
		return err
	}
	c.InvalidateChannelIDCache()
	return nil
}

// EditDev updates an existing NVR IP channel via POST /editDev, encrypting any
// non-empty Password with AES-ECB zero-padding using sessionKey.
func (c *Client) EditDev(ctx context.Context, item DevManageItem) error {
	chID := strings.TrimSpace(item.ID)
	if chID == "" && item.Channel > 0 {
		chID = c.ChannelID(ctx, item.Channel-1)
	}
	if chID == "" {
		return fmt.Errorf("tvt editDev: %w: missing device id/channel", ErrInvalidParam)
	}
	if item.IP != "" {
		if err := validateOptionalIPv4("ip", item.IP); err != nil {
			return err
		}
	}
	resp, err := c.callXMLBuilder(ctx, "editDev", func() string {
		var b strings.Builder
		fmt.Fprintf(&b, `<content><id>%s</id>`, xmlEscapeText(chID))
		if item.Name != "" {
			fmt.Fprintf(&b, `<name><![CDATA[%s]]></name>`, xmlEscapeCDATA(item.Name))
		}
		if item.IP != "" {
			fmt.Fprintf(&b, `<ip>%s</ip>`, xmlEscapeText(strings.TrimSpace(item.IP)))
		}
		if item.Port > 0 {
			fmt.Fprintf(&b, `<port>%d</port>`, item.Port)
		}
		if item.Protocol != "" {
			fmt.Fprintf(&b, `<protocolType>%s</protocolType>`, xmlEscapeText(item.Protocol))
		}
		if item.Username != "" {
			fmt.Fprintf(&b, `<userName><![CDATA[%s]]></userName>`, xmlEscapeCDATA(item.Username))
		}
		if item.Password != "" {
			enc, secVer := c.encryptIPCField(item.Password)
			if secVer != "" {
				fmt.Fprintf(&b, `<password securityVer="%s"><![CDATA[%s]]></password>`, xmlEscapeText(secVer), xmlEscapeCDATA(enc))
			} else {
				fmt.Fprintf(&b, `<password><![CDATA[%s]]></password>`, xmlEscapeCDATA(enc))
			}
		}
		if item.Enable != nil {
			fmt.Fprintf(&b, `<enable>%s</enable>`, boolToXML(*item.Enable))
		}
		b.WriteString(`</content>`)
		return b.String()
	})
	if err != nil {
		return err
	}
	if err := checkXMLSuccess("editDev", resp); err != nil {
		return err
	}
	c.InvalidateChannelIDCache()
	return nil
}

// DeleteDevList deletes one or more NVR IP channels by opaque string ID via POST /delDevList.
func (c *Client) DeleteDevList(ctx context.Context, ids []string) error {
	var clean []string
	for _, id := range ids {
		if s := strings.TrimSpace(id); s != "" {
			clean = append(clean, s)
		}
	}
	if len(clean) == 0 {
		return fmt.Errorf("tvt delDevList: %w: empty id list", ErrInvalidParam)
	}
	var b strings.Builder
	fmt.Fprintf(&b, `<content><devIds type="list" count="%d">`, len(clean))
	for _, id := range clean {
		fmt.Fprintf(&b, `<item>%s</item>`, xmlEscapeText(id))
	}
	b.WriteString(`</devIds></content>`)
	resp, err := c.CallXML(ctx, "delDevList", b.String())
	if err != nil {
		return err
	}
	if err := checkXMLSuccess("delDevList", resp); err != nil {
		return err
	}
	c.InvalidateChannelIDCache()
	return nil
}

// ============================================================================
// 5. Logs, Users, Auth Groups, Online Sessions & Password Change
// ============================================================================

// LogItemXML describes one sanitized audit/system log entry from /queryLog.
type LogItemXML struct {
	LogType    string `json:"logType"`
	Time       string `json:"time"`
	UserName   string `json:"userName,omitempty"`
	ClientType string `json:"clientType,omitempty"`
	Content    string `json:"content,omitempty"`
	Channel    string `json:"chl,omitempty"`
	IP         string `json:"ip,omitempty"`
}

// QueryLogsXML queries NVR/camera audit logs via POST /queryLog (UTC startTime/endTime).
func (c *Client) QueryLogsXML(ctx context.Context, start, end time.Time, logType string, pageIndex, pageSize int) ([]LogItemXML, int, error) {
	if strings.TrimSpace(logType) == "" {
		logType = "LOG_ALL"
	}
	if pageIndex <= 0 {
		pageIndex = 1
	}
	if pageSize <= 0 {
		pageSize = 100
	}
	if pageSize > 500 {
		pageSize = 500
	}
	if end.IsZero() {
		end = time.Now().UTC()
	}
	if start.IsZero() {
		start = end.Add(-24 * time.Hour)
	}
	inner := fmt.Sprintf(`<condition><pageIndex>%d</pageIndex><pageSize>%d</pageSize><logType>%s</logType><startTime>%s</startTime><endTime>%s</endTime></condition>`,
		pageIndex, pageSize, xmlEscapeText(logType),
		start.UTC().Format("2006-01-02 15:04:05"),
		end.UTC().Format("2006-01-02 15:04:05"),
	)
	data, err := c.CallXML(ctx, "queryLog", inner)
	if err != nil {
		return nil, 0, err
	}
	var env struct {
		Status    string `xml:"status"`
		ErrorCode string `xml:"errorCode"`
		Content   struct {
			Total string `xml:"total,attr"`
			Items []struct {
				LogType    string `xml:"logType"`
				Time       string `xml:"time"`
				UserName   string `xml:"userName"`
				ClientType string `xml:"clientType"`
				Content    string `xml:"content"`
				Chl        string `xml:"chl"`
				IP         string `xml:"ip"`
			} `xml:"item"`
		} `xml:"content"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, 0, fmt.Errorf("tvt queryLog decode: %w", err)
	}
	if err := xmlStatusErr("queryLog", env.Status, env.ErrorCode); err != nil {
		return nil, 0, err
	}
	out := make([]LogItemXML, 0, len(env.Content.Items))
	for _, it := range env.Content.Items {
		out = append(out, LogItemXML{
			LogType:    strings.TrimSpace(it.LogType),
			Time:       strings.TrimSpace(it.Time),
			UserName:   strings.TrimSpace(it.UserName),
			ClientType: strings.TrimSpace(it.ClientType),
			Content:    strings.TrimSpace(it.Content),
			Channel:    strings.TrimSpace(it.Chl),
			IP:         strings.TrimSpace(it.IP),
		})
	}
	total := parseFlexibleInt(env.Content.Total)
	if total < len(out) {
		total = len(out)
	}
	return out, total, nil
}

// UserItemXML describes one sanitized NVMS-9000 user account (ZERO password hashes!).
type UserItemXML struct {
	ID            string `json:"id"`
	UserName      string `json:"userName"`
	AuthGroupID   string `json:"authGroupId,omitempty"`
	AuthGroupName string `json:"authGroupName,omitempty"`
	Email         string `json:"email,omitempty"`
	MAC           string `json:"mac,omitempty"`
	BindMACSwitch bool   `json:"bindMacSwitch,omitempty"`
	IsAdmin       bool   `json:"isAdmin,omitempty"`
	Enabled       bool   `json:"enabled"`
}

// AuthGroupItemXML describes one NVMS-9000 permission group from /queryAuthGroupList.
type AuthGroupItemXML struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Authorities []string `json:"authorities,omitempty"`
}

// GetUserListXML queries /queryUserList and /queryAuthGroupList, returning sanitized
// user & group records with ZERO password hashes.
func (c *Client) GetUserListXML(ctx context.Context) ([]UserItemXML, []AuthGroupItemXML, error) {
	uData, err := c.CallXML(ctx, "queryUserList", "")
	if err != nil {
		return nil, nil, err
	}
	var uEnv struct {
		Status    string `xml:"status"`
		ErrorCode string `xml:"errorCode"`
		Content   struct {
			Items []struct {
				ID            string `xml:"id,attr"`
				UserName      string `xml:"userName"`
				Name          string `xml:"name"`
				AuthGroupID   string `xml:"authGroupId"`
				AuthGroupName string `xml:"authGroupName"`
				Email         string `xml:"email"`
				MAC           string `xml:"mac"`
				BindMACSwitch string `xml:"bindMacSwitch"`
				UserType      string `xml:"userType"`
				Enabled       string `xml:"enable"`
			} `xml:"item"`
		} `xml:"content"`
	}
	if err := xml.Unmarshal(uData, &uEnv); err != nil {
		return nil, nil, fmt.Errorf("tvt queryUserList decode: %w", err)
	}
	if err := xmlStatusErr("queryUserList", uEnv.Status, uEnv.ErrorCode); err != nil {
		return nil, nil, err
	}

	var groups []AuthGroupItemXML
	groupNames := make(map[string]string)
	if gData, gerr := c.CallXML(ctx, "queryAuthGroupList", ""); gerr == nil {
		var gEnv struct {
			Status  string `xml:"status"`
			Content struct {
				Items []struct {
					ID          string `xml:"id,attr"`
					Name        string `xml:"name"`
					Authorities struct {
						Items []string `xml:"item"`
					} `xml:"authorities"`
				} `xml:"item"`
			} `xml:"content"`
		}
		if xml.Unmarshal(gData, &gEnv) == nil && strings.EqualFold(gEnv.Status, "success") {
			for _, g := range gEnv.Content.Items {
				gid := strings.TrimSpace(g.ID)
				gnm := strings.TrimSpace(g.Name)
				if gid != "" {
					groupNames[gid] = gnm
				}
				groups = append(groups, AuthGroupItemXML{
					ID:          gid,
					Name:        gnm,
					Authorities: g.Authorities.Items,
				})
			}
		}
	}

	users := make([]UserItemXML, 0, len(uEnv.Content.Items))
	for _, u := range uEnv.Content.Items {
		unm := strings.TrimSpace(u.UserName)
		if unm == "" {
			unm = strings.TrimSpace(u.Name)
		}
		gid := strings.TrimSpace(u.AuthGroupID)
		gnm := strings.TrimSpace(u.AuthGroupName)
		if gnm == "" && gid != "" {
			gnm = groupNames[gid]
		}
		isAdmin := strings.EqualFold(unm, "admin") ||
			strings.EqualFold(strings.TrimSpace(u.UserType), "admin") ||
			strings.EqualFold(strings.TrimSpace(u.UserType), "administrator") ||
			strings.EqualFold(gnm, "Administrator") ||
			strings.EqualFold(gnm, "admin")
		en := true
		if strings.TrimSpace(u.Enabled) != "" {
			en = xmlBool(u.Enabled)
		}
		users = append(users, UserItemXML{
			ID:            strings.TrimSpace(u.ID),
			UserName:      unm,
			AuthGroupID:   gid,
			AuthGroupName: gnm,
			Email:         strings.TrimSpace(u.Email),
			MAC:           strings.TrimSpace(u.MAC),
			BindMACSwitch: xmlBool(u.BindMACSwitch),
			IsAdmin:       isAdmin,
			Enabled:       en,
		})
	}
	return users, groups, nil
}

// CreateUserReqXML carries parameters for /createUser (Password is write-only).
type CreateUserReqXML struct {
	UserName      string `json:"userName"`
	Password      string `json:"-"` // write-only secret; never serialized
	AuthGroupID   string `json:"authGroupId"`
	Email         string `json:"email,omitempty"`
	MAC           string `json:"mac,omitempty"`
	BindMACSwitch bool   `json:"bindMacSwitch,omitempty"`
}

// CreateUserXML creates one NVMS-9000 user via POST /createUser with the required
// high-privilege <auth> block (AuthBlockXML()).
func (c *Client) CreateUserXML(ctx context.Context, req CreateUserReqXML) error {
	if strings.TrimSpace(req.UserName) == "" || req.Password == "" {
		return fmt.Errorf("tvt createUser: %w: userName and password required", ErrInvalidParam)
	}
	encPass := PasswordMD5Base64(req.Password)
	resp, err := c.callXMLBuilder(ctx, "createUser", func() string {
		var b strings.Builder
		fmt.Fprintf(&b, `<content><userName><![CDATA[%s]]></userName><password encryptType="md5"><![CDATA[%s]]></password>`,
			xmlEscapeCDATA(strings.TrimSpace(req.UserName)), encPass)
		if req.AuthGroupID != "" {
			fmt.Fprintf(&b, `<authGroupId>%s</authGroupId>`, xmlEscapeText(strings.TrimSpace(req.AuthGroupID)))
		}
		if req.Email != "" {
			fmt.Fprintf(&b, `<email>%s</email>`, xmlEscapeText(strings.TrimSpace(req.Email)))
		}
		if req.MAC != "" {
			fmt.Fprintf(&b, `<mac>%s</mac>`, xmlEscapeText(strings.TrimSpace(req.MAC)))
		}
		fmt.Fprintf(&b, `<bindMacSwitch>%s</bindMacSwitch></content>`, boolToXML(req.BindMACSwitch))
		b.WriteString(c.AuthBlockXML())
		return b.String()
	})
	if err != nil {
		return err
	}
	return checkXMLSuccess("createUser", resp)
}

// DeleteUserXML removes one NVMS-9000 user by opaque user ID (or matching username) via POST /delUser.
func (c *Client) DeleteUserXML(ctx context.Context, userID string) error {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return fmt.Errorf("tvt delUser: %w: empty userID", ErrInvalidParam)
	}
	resp, err := c.callXMLBuilder(ctx, "delUser", func() string {
		return fmt.Sprintf(`<content><userIds type="list"><item>%s</item></userIds></content>%s`,
			xmlEscapeText(userID), c.AuthBlockXML())
	})
	if err != nil {
		return err
	}
	return checkXMLSuccess("delUser", resp)
}

// OnlineUserItemXML describes one active client session from /queryOnlineUserInfo.
type OnlineUserItemXML struct {
	ID               string `json:"id,omitempty"`
	UserName         string `json:"userName"`
	LoginType        string `json:"loginType,omitempty"`
	IP               string `json:"ip,omitempty"`
	Time             string `json:"time,omitempty"`
	PreviewChlCount  int    `json:"previewChlCount,omitempty"`
	PlaybackChlCount int    `json:"playbackChlCount,omitempty"`
}

// GetOnlineUsersXML lists active logged-in sessions via POST /queryOnlineUserInfo.
func (c *Client) GetOnlineUsersXML(ctx context.Context) ([]OnlineUserItemXML, error) {
	data, err := c.CallXML(ctx, "queryOnlineUserInfo", "")
	if err != nil {
		return nil, err
	}
	var env struct {
		Status    string `xml:"status"`
		ErrorCode string `xml:"errorCode"`
		Content   struct {
			Items []struct {
				ID               string `xml:"id,attr"`
				UserName         string `xml:"userName"`
				LoginType        string `xml:"loginType"`
				IP               string `xml:"ip"`
				Time             string `xml:"time"`
				PreviewChlCount  string `xml:"previewChlCount"`
				PlaybackChlCount string `xml:"playbackChlCount"`
			} `xml:"item"`
		} `xml:"content"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("tvt queryOnlineUserInfo decode: %w", err)
	}
	if err := xmlStatusErr("queryOnlineUserInfo", env.Status, env.ErrorCode); err != nil {
		return nil, err
	}
	out := make([]OnlineUserItemXML, 0, len(env.Content.Items))
	for i, it := range env.Content.Items {
		id := strings.TrimSpace(it.ID)
		if id == "" {
			id = strconv.Itoa(i + 1)
		}
		out = append(out, OnlineUserItemXML{
			ID:               id,
			UserName:         strings.TrimSpace(it.UserName),
			LoginType:        strings.TrimSpace(it.LoginType),
			IP:               strings.TrimSpace(it.IP),
			Time:             strings.TrimSpace(it.Time),
			PreviewChlCount:  parseFlexibleInt(it.PreviewChlCount),
			PlaybackChlCount: parseFlexibleInt(it.PlaybackChlCount),
		})
	}
	return out, nil
}

// EditUserPasswordXML updates an NVMS-9000 account password via POST /editUserPassword
// using PasswordMD5Base64(oldPass) and PasswordMD5Base64(newPass).
func (c *Client) EditUserPasswordXML(ctx context.Context, username, oldPass, newPass string) error {
	c.mu.Lock()
	curUser := c.username
	curPass := c.password
	c.mu.Unlock()
	if strings.TrimSpace(username) == "" {
		username = curUser
	}
	if oldPass == "" {
		oldPass = curPass
	}
	if strings.TrimSpace(username) == "" || newPass == "" {
		return fmt.Errorf("tvt editUserPassword: %w: username and new password required", ErrInvalidParam)
	}
	inner := fmt.Sprintf(`<content><userName><![CDATA[%s]]></userName><oldPassword encryptType="md5"><![CDATA[%s]]></oldPassword><password encryptType="md5"><![CDATA[%s]]></password></content>`,
		xmlEscapeCDATA(strings.TrimSpace(username)),
		PasswordMD5Base64(oldPass),
		PasswordMD5Base64(newPass),
	)
	resp, err := c.CallXML(ctx, "editUserPassword", inner)
	if err != nil {
		return err
	}
	if err := checkXMLSuccess("editUserPassword", resp); err != nil {
		return err
	}
	if strings.EqualFold(strings.TrimSpace(username), curUser) {
		c.mu.Lock()
		c.password = newPass
		c.mu.Unlock()
	}
	return nil
}

// ============================================================================
// 6. Safe Network-Preserving Factory Restore (/restoreDefaults)
// ============================================================================

// RestoreDefaultsExceptNetworkXML performs a safe factory reset that preserves
// network configuration (<exceptNetworkConfigSwitch>true</exceptNetworkConfigSwitch>)
// via POST /restoreDefaults with the required high-privilege <auth> block.
func (c *Client) RestoreDefaultsExceptNetworkXML(ctx context.Context) error {
	resp, err := c.callXMLBuilder(ctx, "restoreDefaults", func() string {
		return `<content><exceptNetworkConfigSwitch>true</exceptNetworkConfigSwitch></content>` + c.AuthBlockXML()
	})
	if err != nil {
		return err
	}
	return checkXMLSuccess("restoreDefaults", resp)
}
