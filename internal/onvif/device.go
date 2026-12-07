package onvif

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"
)

// DeviceInfo holds hardware identity fields from Device.GetDeviceInformation.
type DeviceInfo struct {
	Manufacturer    string
	Model           string
	FirmwareVersion string
	SerialNumber    string
	HardwareID      string
}

// SystemDateTime holds Device.GetSystemDateAndTime fields.
type SystemDateTime struct {
	DateTimeType    string // "Manual" | "NTP"
	DaylightSavings bool
	POSIXTZ         string // e.g. "CST-7", "EST-10EST,M10.1.0,M4.1.0/3"
	UTCTime         time.Time
	LocalTime       time.Time
	OffsetMinutes   int
}

// SystemDateTimeUpdate carries partial updates for Device.SetSystemDateAndTime.
type SystemDateTimeUpdate struct {
	DateTimeType    string     // "Manual" | "NTP" (empty preserves current)
	DaylightSavings *bool      // nil preserves current
	POSIXTZ         *string    // nil preserves current
	UTCDateTime     *time.Time // sent when DateTimeType == "Manual" (defaults to time.Now().UTC())
}

// NTPInfo holds Device.GetNTP results.
type NTPInfo struct {
	FromDHCP    bool
	NTPFromDHCP []string
	NTPManual   []string
	Servers     []string
}

// NetworkInterface summarizes one NIC from Device.GetNetworkInterfaces.
type NetworkInterface struct {
	Token        string
	Name         string
	HwAddress    string
	MTU          int
	Enabled      bool
	IPv4Enabled  bool
	DHCP         bool
	Address      string
	PrefixLength int
	SubnetMask   string
}

// NetworkInterfaceUpdate carries partial updates for Device.SetNetworkInterfaces.
type NetworkInterfaceUpdate struct {
	Token        string
	Enabled      *bool
	MTU          *int
	DHCP         *bool
	Address      string
	PrefixLength int
	SubnetMask   string
}

// DNSInfo summarizes DNS settings from Device.GetDNS.
type DNSInfo struct {
	FromDHCP      bool
	SearchDomains []string
	DNSFromDHCP   []string
	DNSManual     []string
	Servers       []string
}

// NetworkProtocol describes one protocol entry from Device.GetNetworkProtocols.
type NetworkProtocol struct {
	Name    string // "HTTP" | "HTTPS" | "RTSP"
	Enabled bool
	Ports   []int
	Port    int // primary port (Ports[0])
}

// User holds sanitized account metadata from Device.GetUsers.
// Security invariant: raw passwords are NEVER decoded or stored here.
type User struct {
	Username  string
	UserLevel string // "Administrator" | "Operator" | "User" | "Anonymous" | "Extended"
}

// GetDeviceInformation queries Device.GetDeviceInformation.
func (c *Client) GetDeviceInformation(ctx context.Context) (DeviceInfo, error) {
	data, err := c.callService(ctx, NSDevice, `<tds:GetDeviceInformation/>`, true, false)
	if err != nil {
		return DeviceInfo{}, err
	}
	var env struct {
		Body struct {
			Resp struct {
				Manufacturer    string `xml:"Manufacturer"`
				Model           string `xml:"Model"`
				FirmwareVersion string `xml:"FirmwareVersion"`
				SerialNumber    string `xml:"SerialNumber"`
				HardwareId      string `xml:"HardwareId"`
			} `xml:"GetDeviceInformationResponse"`
		} `xml:"Body"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return DeviceInfo{}, fmt.Errorf("onvif GetDeviceInformation decode: %w", err)
	}
	r := env.Body.Resp
	info := DeviceInfo{
		Manufacturer:    strings.TrimSpace(r.Manufacturer),
		Model:           strings.TrimSpace(r.Model),
		FirmwareVersion: strings.TrimSpace(r.FirmwareVersion),
		SerialNumber:    strings.TrimSpace(r.SerialNumber),
		HardwareID:      strings.TrimSpace(r.HardwareId),
	}
	c.mu.Lock()
	cp := info
	c.devInfo = &cp
	c.mu.Unlock()
	return info, nil
}

// GetScopes returns scope URIs advertised by Device.GetScopes.
func (c *Client) GetScopes(ctx context.Context) ([]string, error) {
	data, err := c.callService(ctx, NSDevice, `<tds:GetScopes/>`, true, false)
	if err != nil {
		return nil, err
	}
	var env struct {
		Body struct {
			Resp struct {
				Scopes []struct {
					ScopeItems []string `xml:"ScopeItem"`
				} `xml:"Scopes"`
			} `xml:"GetScopesResponse"`
		} `xml:"Body"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("onvif GetScopes decode: %w", err)
	}
	out := make([]string, 0, len(env.Body.Resp.Scopes))
	for _, sc := range env.Body.Resp.Scopes {
		for _, item := range sc.ScopeItems {
			if v := strings.TrimSpace(item); v != "" {
				out = append(out, v)
			}
		}
	}
	return out, nil
}

// GetHostname returns the device hostname via Device.GetHostname.
func (c *Client) GetHostname(ctx context.Context) (string, error) {
	data, err := c.callService(ctx, NSDevice, `<tds:GetHostname/>`, true, false)
	if err != nil {
		return "", err
	}
	var env struct {
		Body struct {
			Resp struct {
				Info struct {
					Name string `xml:"Name"`
				} `xml:"HostnameInformation"`
			} `xml:"GetHostnameResponse"`
		} `xml:"Body"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return "", fmt.Errorf("onvif GetHostname decode: %w", err)
	}
	return strings.TrimSpace(env.Body.Resp.Info.Name), nil
}

// SetHostname updates the device hostname via Device.SetHostname.
func (c *Client) SetHostname(ctx context.Context, name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("%w: hostname must not be empty", ErrInvalidParam)
	}
	body := fmt.Sprintf(`<tds:SetHostname><tds:Name>%s</tds:Name></tds:SetHostname>`, xmlEscapeText(name))
	_, err := c.callService(ctx, NSDevice, body, true, true)
	return err
}

// GetDiscoveryMode returns "Discoverable" or "NonDiscoverable".
func (c *Client) GetDiscoveryMode(ctx context.Context) (string, error) {
	data, err := c.callService(ctx, NSDevice, `<tds:GetDiscoveryMode/>`, true, false)
	if err != nil {
		return "", err
	}
	var env struct {
		Body struct {
			Resp struct {
				Mode string `xml:"DiscoveryMode"`
			} `xml:"GetDiscoveryModeResponse"`
		} `xml:"Body"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return "", fmt.Errorf("onvif GetDiscoveryMode decode: %w", err)
	}
	return strings.TrimSpace(env.Body.Resp.Mode), nil
}

// SetDiscoveryMode updates WS-Discovery visibility ("Discoverable" or "NonDiscoverable").
func (c *Client) SetDiscoveryMode(ctx context.Context, mode string) error {
	var norm string
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "discoverable", "true", "on":
		norm = "Discoverable"
	case "nondiscoverable", "false", "off":
		norm = "NonDiscoverable"
	default:
		return fmt.Errorf("%w: invalid discovery mode %q", ErrInvalidParam, mode)
	}
	body := fmt.Sprintf(`<tds:SetDiscoveryMode><tds:DiscoveryMode>%s</tds:DiscoveryMode></tds:SetDiscoveryMode>`, norm)
	_, err := c.callService(ctx, NSDevice, body, true, true)
	return err
}

// GetSystemDateAndTime queries Device.GetSystemDateAndTime and updates cached
// device timezone location and clock offset.
func (c *Client) GetSystemDateAndTime(ctx context.Context) (SystemDateTime, error) {
	t0 := time.Now().UTC()
	// Try unauthenticated first (ONVIF Core spec allows unauth), falling back to auth.
	data, err := c.callService(ctx, NSDevice, `<tds:GetSystemDateAndTime/>`, false, false)
	if err != nil && (c.username != "" || c.secret != "") {
		data, err = c.callService(ctx, NSDevice, `<tds:GetSystemDateAndTime/>`, true, false)
	}
	if err != nil {
		return SystemDateTime{}, err
	}
	t1 := time.Now().UTC()
	dt, err := parseSystemDateAndTimeXML(data)
	if err != nil {
		return SystemDateTime{}, err
	}
	c.mu.Lock()
	if !dt.UTCTime.IsZero() {
		localMid := t0.Add(t1.Sub(t0) / 2)
		c.clockOffset = dt.UTCTime.Sub(localMid)
		c.clockSynced = true
	}
	if dt.OffsetMinutes != 0 || dt.POSIXTZ != "" {
		c.devLoc = time.FixedZone(fmt.Sprintf("ONVIF%+03d:%02d", dt.OffsetMinutes/60, absInt(dt.OffsetMinutes%60)), dt.OffsetMinutes*60)
	}
	c.mu.Unlock()
	return dt, nil
}

// DeviceLocation returns the device's local timezone derived from
// GetSystemDateAndTime, falling back to time.Local if unavailable.
func (c *Client) DeviceLocation(ctx context.Context) *time.Location {
	c.mu.Lock()
	loc := c.devLoc
	c.mu.Unlock()
	if loc != nil {
		return loc
	}
	tctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if _, err := c.GetSystemDateAndTime(tctx); err == nil {
		c.mu.Lock()
		loc = c.devLoc
		c.mu.Unlock()
		if loc != nil {
			return loc
		}
	}
	return time.Local
}

// SetSystemDateAndTime updates DateTimeType, DaylightSavings, POSIX TZ, and/or
// manual UTCDateTime via Device.SetSystemDateAndTime.
func (c *Client) SetSystemDateAndTime(ctx context.Context, upd SystemDateTimeUpdate) error {
	dtType := strings.TrimSpace(upd.DateTimeType)
	var dst bool
	var tz string
	if dtType == "" || upd.DaylightSavings == nil || upd.POSIXTZ == nil {
		if cur, err := c.GetSystemDateAndTime(ctx); err == nil {
			if dtType == "" {
				dtType = cur.DateTimeType
			}
			dst = cur.DaylightSavings
			tz = cur.POSIXTZ
		}
	}
	if dtType == "" {
		dtType = "NTP"
	}
	switch strings.ToLower(dtType) {
	case "manual":
		dtType = "Manual"
	case "ntp":
		dtType = "NTP"
	default:
		return fmt.Errorf("%w: invalid DateTimeType %q", ErrInvalidParam, dtType)
	}
	if upd.DaylightSavings != nil {
		dst = *upd.DaylightSavings
	}
	if upd.POSIXTZ != nil {
		tz = strings.TrimSpace(*upd.POSIXTZ)
	}

	var b strings.Builder
	b.WriteString(`<tds:SetSystemDateAndTime>`)
	fmt.Fprintf(&b, `<tds:DateTimeType>%s</tds:DateTimeType>`, xmlEscapeText(dtType))
	fmt.Fprintf(&b, `<tds:DaylightSavings>%t</tds:DaylightSavings>`, dst)
	if tz != "" {
		fmt.Fprintf(&b, `<tds:TimeZone><tt:TZ>%s</tt:TZ></tds:TimeZone>`, xmlEscapeText(tz))
	}
	if dtType == "Manual" || upd.UTCDateTime != nil {
		t := time.Now().UTC()
		if upd.UTCDateTime != nil {
			t = upd.UTCDateTime.UTC()
		}
		fmt.Fprintf(&b, `<tds:UTCDateTime><tt:Time><tt:Hour>%d</tt:Hour><tt:Minute>%d</tt:Minute><tt:Second>%d</tt:Second></tt:Time><tt:Date><tt:Year>%d</tt:Year><tt:Month>%d</tt:Month><tt:Day>%d</tt:Day></tt:Date></tds:UTCDateTime>`,
			t.Hour(), t.Minute(), t.Second(), t.Year(), int(t.Month()), t.Day())
	}
	b.WriteString(`</tds:SetSystemDateAndTime>`)

	if _, err := c.callService(ctx, NSDevice, b.String(), true, true); err != nil {
		return err
	}
	c.mu.Lock()
	c.devLoc = nil
	c.clockSynced = false
	c.mu.Unlock()
	return nil
}

// GetNTP queries Device.GetNTP, inspecting DNSname, IPv4Address, and IPv6Address
// regardless of <Type> (handles HeroSpeed FW 9.1.51.5 putting hostnames like
// "time.windows.com" inside <Type>IPv4</Type><IPv4Address>).
func (c *Client) GetNTP(ctx context.Context) (NTPInfo, error) {
	data, err := c.callService(ctx, NSDevice, `<tds:GetNTP/>`, true, false)
	if err != nil {
		return NTPInfo{}, err
	}
	type ntpHost struct {
		Type string `xml:"Type"`
		IPv4 string `xml:"IPv4Address"`
		IPv6 string `xml:"IPv6Address"`
		DNS  string `xml:"DNSname"`
	}
	var env struct {
		Body struct {
			Resp struct {
				Info struct {
					FromDHCP    bool      `xml:"FromDHCP"`
					NTPFromDHCP []ntpHost `xml:"NTPFromDHCP"`
					NTPManual   []ntpHost `xml:"NTPManual"`
				} `xml:"NTPInformation"`
			} `xml:"GetNTPResponse"`
		} `xml:"Body"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return NTPInfo{}, fmt.Errorf("onvif GetNTP decode: %w", err)
	}
	extract := func(in []ntpHost) []string {
		var out []string
		for _, h := range in {
			switch {
			case strings.TrimSpace(h.DNS) != "":
				out = append(out, strings.TrimSpace(h.DNS))
			case strings.TrimSpace(h.IPv4) != "":
				out = append(out, strings.TrimSpace(h.IPv4))
			case strings.TrimSpace(h.IPv6) != "":
				out = append(out, strings.TrimSpace(h.IPv6))
			}
		}
		return out
	}
	info := NTPInfo{
		FromDHCP:    env.Body.Resp.Info.FromDHCP,
		NTPFromDHCP: extract(env.Body.Resp.Info.NTPFromDHCP),
		NTPManual:   extract(env.Body.Resp.Info.NTPManual),
	}
	if info.FromDHCP && len(info.NTPFromDHCP) > 0 {
		info.Servers = append([]string(nil), info.NTPFromDHCP...)
	} else {
		info.Servers = append([]string(nil), info.NTPManual...)
	}
	return info, nil
}

// SetNTP configures manual NTP servers (or DHCP NTP when servers is empty).
func (c *Client) SetNTP(ctx context.Context, servers []string) error {
	clean := trimStringSlice(servers)
	if len(clean) == 0 {
		_, err := c.callService(ctx, NSDevice, `<tds:SetNTP><tds:FromDHCP>true</tds:FromDHCP></tds:SetNTP>`, true, true)
		return err
	}
	var b strings.Builder
	b.WriteString(`<tds:SetNTP><tds:FromDHCP>false</tds:FromDHCP>`)
	for _, s := range clean {
		if ip := net.ParseIP(s); ip != nil {
			if ip.To4() != nil {
				fmt.Fprintf(&b, `<tds:NTPManual><tt:Type>IPv4</tt:Type><tt:IPv4Address>%s</tt:IPv4Address></tds:NTPManual>`, xmlEscapeText(s))
			} else {
				fmt.Fprintf(&b, `<tds:NTPManual><tt:Type>IPv6</tt:Type><tt:IPv6Address>%s</tt:IPv6Address></tds:NTPManual>`, xmlEscapeText(s))
			}
		} else {
			fmt.Fprintf(&b, `<tds:NTPManual><tt:Type>DNS</tt:Type><tt:DNSname>%s</tt:DNSname></tds:NTPManual>`, xmlEscapeText(s))
		}
	}
	b.WriteString(`</tds:SetNTP>`)
	_, err := c.callService(ctx, NSDevice, b.String(), true, true)
	return err
}

func prefixToMask(prefix int) string {
	if prefix <= 0 || prefix > 32 {
		return ""
	}
	m := net.CIDRMask(prefix, 32)
	return fmt.Sprintf("%d.%d.%d.%d", m[0], m[1], m[2], m[3])
}

func maskToPrefix(mask string) int {
	ip := net.ParseIP(strings.TrimSpace(mask))
	if ip == nil {
		return 0
	}
	ip4 := ip.To4()
	if ip4 == nil {
		return 0
	}
	ones, bits := net.IPMask(ip4).Size()
	if bits != 32 || ones <= 0 {
		return 0
	}
	return ones
}

func validIPv4(s string) bool {
	ip := net.ParseIP(strings.TrimSpace(s))
	return ip != nil && ip.To4() != nil
}

// GetNetworkInterfaces queries Device.GetNetworkInterfaces.
func (c *Client) GetNetworkInterfaces(ctx context.Context) ([]NetworkInterface, error) {
	data, err := c.callService(ctx, NSDevice, `<tds:GetNetworkInterfaces/>`, true, false)
	if err != nil {
		return nil, err
	}
	type ipAddr struct {
		Address      string `xml:"Address"`
		PrefixLength int    `xml:"PrefixLength"`
	}
	var env struct {
		Body struct {
			Resp struct {
				Ifaces []struct {
					Token   string `xml:"token,attr"`
					Enabled bool   `xml:"Enabled"`
					Info    struct {
						Name      string `xml:"Name"`
						HwAddress string `xml:"HwAddress"`
						MTU       int    `xml:"MTU"`
					} `xml:"Info"`
					IPv4 struct {
						Enabled bool `xml:"Enabled"`
						Config  struct {
							Manual   []ipAddr `xml:"Manual"`
							FromDHCP *ipAddr  `xml:"FromDHCP"`
							DHCP     bool     `xml:"DHCP"`
						} `xml:"Config"`
					} `xml:"IPv4"`
				} `xml:"NetworkInterfaces"`
			} `xml:"GetNetworkInterfacesResponse"`
		} `xml:"Body"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("onvif GetNetworkInterfaces decode: %w", err)
	}
	out := make([]NetworkInterface, 0, len(env.Body.Resp.Ifaces))
	for _, nif := range env.Body.Resp.Ifaces {
		var addr string
		var prefix int
		if nif.IPv4.Config.DHCP && nif.IPv4.Config.FromDHCP != nil && strings.TrimSpace(nif.IPv4.Config.FromDHCP.Address) != "" {
			addr = strings.TrimSpace(nif.IPv4.Config.FromDHCP.Address)
			prefix = nif.IPv4.Config.FromDHCP.PrefixLength
		} else if len(nif.IPv4.Config.Manual) > 0 {
			addr = strings.TrimSpace(nif.IPv4.Config.Manual[0].Address)
			prefix = nif.IPv4.Config.Manual[0].PrefixLength
		} else if nif.IPv4.Config.FromDHCP != nil {
			addr = strings.TrimSpace(nif.IPv4.Config.FromDHCP.Address)
			prefix = nif.IPv4.Config.FromDHCP.PrefixLength
		}
		name := strings.TrimSpace(nif.Info.Name)
		tok := strings.TrimSpace(nif.Token)
		if name == "" {
			name = tok
		}
		out = append(out, NetworkInterface{
			Token:        tok,
			Name:         name,
			HwAddress:    strings.TrimSpace(nif.Info.HwAddress),
			MTU:          nif.Info.MTU,
			Enabled:      nif.Enabled,
			IPv4Enabled:  nif.IPv4.Enabled,
			DHCP:         nif.IPv4.Config.DHCP,
			Address:      addr,
			PrefixLength: prefix,
			SubnetMask:   prefixToMask(prefix),
		})
	}
	return out, nil
}

// SetNetworkInterfaces updates NIC settings (IPv4 static/DHCP, MTU, Enabled)
// via Device.SetNetworkInterfaces and reports whether RebootNeeded is true.
func (c *Client) SetNetworkInterfaces(ctx context.Context, upd NetworkInterfaceUpdate) (bool, error) {
	ifaces, err := c.GetNetworkInterfaces(ctx)
	if err != nil {
		return false, err
	}
	var cur *NetworkInterface
	tok := strings.TrimSpace(upd.Token)
	for i := range ifaces {
		if tok == "" || ifaces[i].Token == tok || ifaces[i].Name == tok {
			cur = &ifaces[i]
			break
		}
	}
	if cur == nil {
		if tok == "" {
			return false, fmt.Errorf("onvif SetNetworkInterfaces: no network interfaces found")
		}
		cur = &NetworkInterface{Token: tok, Enabled: true, IPv4Enabled: true}
	}

	enabled := cur.Enabled
	if upd.Enabled != nil {
		enabled = *upd.Enabled
	}
	mtu := cur.MTU
	if upd.MTU != nil {
		if *upd.MTU < 576 || *upd.MTU > 9000 {
			return false, fmt.Errorf("%w: invalid MTU %d (want 576..9000)", ErrInvalidParam, *upd.MTU)
		}
		mtu = *upd.MTU
	}
	dhcp := cur.DHCP
	if upd.DHCP != nil {
		dhcp = *upd.DHCP
	}
	addr := strings.TrimSpace(upd.Address)
	if addr == "" && !dhcp {
		addr = cur.Address
	}
	prefix := upd.PrefixLength
	if prefix <= 0 && strings.TrimSpace(upd.SubnetMask) != "" {
		prefix = maskToPrefix(upd.SubnetMask)
	}
	if prefix <= 0 && !dhcp {
		prefix = cur.PrefixLength
	}
	if !dhcp && addr != "" {
		if !validIPv4(addr) {
			return false, fmt.Errorf("%w: invalid IPv4 address %q", ErrInvalidParam, addr)
		}
		if prefix <= 0 || prefix > 32 {
			return false, fmt.Errorf("%w: invalid prefix length %d", ErrInvalidParam, prefix)
		}
	}

	var cfg strings.Builder
	fmt.Fprintf(&cfg, `<tt:Enabled>%t</tt:Enabled>`, enabled)
	if mtu > 0 {
		fmt.Fprintf(&cfg, `<tt:MTU>%d</tt:MTU>`, mtu)
	}
	cfg.WriteString(`<tt:IPv4><tt:Enabled>true</tt:Enabled>`)
	if !dhcp && addr != "" {
		fmt.Fprintf(&cfg, `<tt:Manual><tt:Address>%s</tt:Address><tt:PrefixLength>%d</tt:PrefixLength></tt:Manual>`,
			xmlEscapeText(addr), prefix)
	}
	fmt.Fprintf(&cfg, `<tt:DHCP>%t</tt:DHCP></tt:IPv4>`, dhcp)

	body := fmt.Sprintf(`<tds:SetNetworkInterfaces><tds:InterfaceToken>%s</tds:InterfaceToken><tds:NetworkInterface>%s</tds:NetworkInterface></tds:SetNetworkInterfaces>`,
		xmlEscapeText(cur.Token), cfg.String())
	data, err := c.callService(ctx, NSDevice, body, true, true)
	if err != nil {
		return false, err
	}
	var env struct {
		Body struct {
			Resp struct {
				RebootNeeded bool `xml:"RebootNeeded"`
			} `xml:"SetNetworkInterfacesResponse"`
		} `xml:"Body"`
	}
	_ = xml.Unmarshal(data, &env)
	return env.Body.Resp.RebootNeeded, nil
}

// GetDNS queries Device.GetDNS.
func (c *Client) GetDNS(ctx context.Context) (DNSInfo, error) {
	data, err := c.callService(ctx, NSDevice, `<tds:GetDNS/>`, true, false)
	if err != nil {
		return DNSInfo{}, err
	}
	type dnsAddr struct {
		IPv4 string `xml:"IPv4Address"`
		IPv6 string `xml:"IPv6Address"`
	}
	var env struct {
		Body struct {
			Resp struct {
				Info struct {
					FromDHCP     bool      `xml:"FromDHCP"`
					SearchDomain []string  `xml:"SearchDomain"`
					DNSFromDHCP  []dnsAddr `xml:"DNSFromDHCP"`
					DNSManual    []dnsAddr `xml:"DNSManual"`
				} `xml:"DNSInformation"`
			} `xml:"GetDNSResponse"`
		} `xml:"Body"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return DNSInfo{}, fmt.Errorf("onvif GetDNS decode: %w", err)
	}
	extract := func(in []dnsAddr) []string {
		var out []string
		for _, a := range in {
			if s := strings.TrimSpace(a.IPv4); s != "" {
				out = append(out, s)
			} else if s := strings.TrimSpace(a.IPv6); s != "" {
				out = append(out, s)
			}
		}
		return out
	}
	info := DNSInfo{
		FromDHCP:      env.Body.Resp.Info.FromDHCP,
		SearchDomains: trimStringSlice(env.Body.Resp.Info.SearchDomain),
		DNSFromDHCP:   extract(env.Body.Resp.Info.DNSFromDHCP),
		DNSManual:     extract(env.Body.Resp.Info.DNSManual),
	}
	if info.FromDHCP && len(info.DNSFromDHCP) > 0 {
		info.Servers = append([]string(nil), info.DNSFromDHCP...)
	} else {
		info.Servers = append([]string(nil), info.DNSManual...)
	}
	return info, nil
}

// SetDNS configures manual IPv4 DNS servers (or DHCP DNS when servers is empty).
func (c *Client) SetDNS(ctx context.Context, servers []string) error {
	var clean []string
	for _, raw := range servers {
		s := strings.TrimSpace(raw)
		if s == "" {
			continue
		}
		if !validIPv4(s) {
			return fmt.Errorf("%w: invalid IPv4 DNS %q", ErrInvalidParam, s)
		}
		clean = append(clean, s)
	}
	if len(clean) == 0 {
		_, err := c.callService(ctx, NSDevice, `<tds:SetDNS><tds:FromDHCP>true</tds:FromDHCP></tds:SetDNS>`, true, true)
		return err
	}
	var b strings.Builder
	b.WriteString(`<tds:SetDNS><tds:FromDHCP>false</tds:FromDHCP>`)
	for _, s := range clean {
		fmt.Fprintf(&b, `<tds:DNSManual><tt:Type>IPv4</tt:Type><tt:IPv4Address>%s</tt:IPv4Address></tds:DNSManual>`, xmlEscapeText(s))
	}
	b.WriteString(`</tds:SetDNS>`)
	_, err := c.callService(ctx, NSDevice, b.String(), true, true)
	return err
}

// GetDefaultGateway returns configured IPv4 (or IPv6) default gateways.
func (c *Client) GetDefaultGateway(ctx context.Context) ([]string, error) {
	data, err := c.callService(ctx, NSDevice, `<tds:GetNetworkDefaultGateway/>`, true, false)
	if err != nil {
		return nil, err
	}
	var env struct {
		Body struct {
			Resp struct {
				GW struct {
					IPv4 []string `xml:"IPv4Address"`
					IPv6 []string `xml:"IPv6Address"`
				} `xml:"NetworkGateway"`
			} `xml:"GetNetworkDefaultGatewayResponse"`
		} `xml:"Body"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("onvif GetNetworkDefaultGateway decode: %w", err)
	}
	out := trimStringSlice(env.Body.Resp.GW.IPv4)
	if len(out) == 0 {
		out = trimStringSlice(env.Body.Resp.GW.IPv6)
	}
	return out, nil
}

// SetDefaultGateway updates the IPv4 default gateway via Device.SetNetworkDefaultGateway.
func (c *Client) SetDefaultGateway(ctx context.Context, gw string) error {
	gw = strings.TrimSpace(gw)
	if gw == "" || !validIPv4(gw) {
		return fmt.Errorf("%w: invalid IPv4 gateway %q", ErrInvalidParam, gw)
	}
	body := fmt.Sprintf(`<tds:SetNetworkDefaultGateway><tds:IPv4Address>%s</tds:IPv4Address></tds:SetNetworkDefaultGateway>`,
		xmlEscapeText(gw))
	_, err := c.callService(ctx, NSDevice, body, true, true)
	return err
}

// GetNetworkProtocols queries Device.GetNetworkProtocols (HTTP/HTTPS/RTSP).
// Preserves raw firmware-reported port/enabled values without corruption.
func (c *Client) GetNetworkProtocols(ctx context.Context) ([]NetworkProtocol, error) {
	data, err := c.callService(ctx, NSDevice, `<tds:GetNetworkProtocols/>`, true, false)
	if err != nil {
		return nil, err
	}
	var env struct {
		Body struct {
			Resp struct {
				Protocols []struct {
					Name    string `xml:"Name"`
					Enabled bool   `xml:"Enabled"`
					Ports   []int  `xml:"Port"`
				} `xml:"NetworkProtocols"`
			} `xml:"GetNetworkProtocolsResponse"`
		} `xml:"Body"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("onvif GetNetworkProtocols decode: %w", err)
	}
	out := make([]NetworkProtocol, 0, len(env.Body.Resp.Protocols))
	for _, p := range env.Body.Resp.Protocols {
		nm := strings.TrimSpace(p.Name)
		if nm == "" {
			continue
		}
		primary := 0
		if len(p.Ports) > 0 {
			primary = p.Ports[0]
		}
		out = append(out, NetworkProtocol{
			Name:    nm,
			Enabled: p.Enabled,
			Ports:   append([]int(nil), p.Ports...),
			Port:    primary,
		})
	}
	return out, nil
}

// SetNetworkProtocols updates HTTP/HTTPS/RTSP protocol ports and enabled states.
func (c *Client) SetNetworkProtocols(ctx context.Context, upd []NetworkProtocol) error {
	if len(upd) == 0 {
		return fmt.Errorf("%w: empty network protocol list", ErrInvalidParam)
	}
	var b strings.Builder
	b.WriteString(`<tds:SetNetworkProtocols>`)
	for _, p := range upd {
		nm := strings.ToUpper(strings.TrimSpace(p.Name))
		if nm == "" {
			return fmt.Errorf("%w: empty protocol name", ErrInvalidParam)
		}
		ports := p.Ports
		if len(ports) == 0 && p.Port > 0 {
			ports = []int{p.Port}
		}
		for _, port := range ports {
			if port < 1 || port > 65535 {
				return fmt.Errorf("%w: invalid port %d for %s", ErrInvalidParam, port, nm)
			}
		}
		fmt.Fprintf(&b, `<tds:NetworkProtocols><tt:Name>%s</tt:Name><tt:Enabled>%t</tt:Enabled>`, xmlEscapeText(nm), p.Enabled)
		for _, port := range ports {
			fmt.Fprintf(&b, `<tt:Port>%d</tt:Port>`, port)
		}
		b.WriteString(`</tds:NetworkProtocols>`)
	}
	b.WriteString(`</tds:SetNetworkProtocols>`)
	_, err := c.callService(ctx, NSDevice, b.String(), true, true)
	return err
}

func normalizeUserLevel(level string) string {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "", "user":
		return "User"
	case "admin", "administrator":
		return "Administrator"
	case "operator":
		return "Operator"
	case "anonymous":
		return "Anonymous"
	case "extended":
		return "Extended"
	default:
		return ""
	}
}

// GetUsers lists device accounts via Device.GetUsers.
// Security invariant: raw passwords are NEVER read, returned, or logged.
func (c *Client) GetUsers(ctx context.Context) ([]User, error) {
	data, err := c.callService(ctx, NSDevice, `<tds:GetUsers/>`, true, true)
	if err != nil {
		return nil, err
	}
	var env struct {
		Body struct {
			Resp struct {
				Users []struct {
					Username  string `xml:"Username"`
					UserLevel string `xml:"UserLevel"`
				} `xml:"User"`
			} `xml:"GetUsersResponse"`
		} `xml:"Body"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("onvif GetUsers decode: %w", err)
	}
	out := make([]User, 0, len(env.Body.Resp.Users))
	for _, u := range env.Body.Resp.Users {
		nm := strings.TrimSpace(u.Username)
		if nm == "" {
			continue
		}
		out = append(out, User{
			Username:  nm,
			UserLevel: strings.TrimSpace(u.UserLevel),
		})
	}
	return out, nil
}

// CreateUsers creates one ONVIF account via Device.CreateUsers.
func (c *Client) CreateUsers(ctx context.Context, username, secret, level string) error {
	username = strings.TrimSpace(username)
	if username == "" || secret == "" {
		return fmt.Errorf("%w: username and credential are required", ErrInvalidParam)
	}
	lvl := normalizeUserLevel(level)
	if lvl == "" {
		return fmt.Errorf("%w: invalid ONVIF user level %q", ErrInvalidParam, level)
	}
	body := fmt.Sprintf(`<tds:CreateUsers><tds:User><tt:Username>%s</tt:Username><tt:Password>%s</tt:Password><tt:UserLevel>%s</tt:UserLevel></tds:User></tds:CreateUsers>`,
		xmlEscapeText(username), xmlEscapeText(secret), xmlEscapeText(lvl))
	_, err := c.callService(ctx, NSDevice, body, true, true)
	return err
}

// SetUser updates an existing ONVIF user's credential and/or level via
// Device.SetUser. When level is empty, the user's current UserLevel from
// GetUsers is preserved (defaulting to "Administrator" if unavailable).
func (c *Client) SetUser(ctx context.Context, username, secret, level string) error {
	username = strings.TrimSpace(username)
	if username == "" {
		username = c.username
	}
	if username == "" || secret == "" {
		return fmt.Errorf("%w: username and new credential are required", ErrInvalidParam)
	}
	lvl := ""
	if strings.TrimSpace(level) != "" {
		lvl = normalizeUserLevel(level)
		if lvl == "" {
			return fmt.Errorf("%w: invalid ONVIF user level %q", ErrInvalidParam, level)
		}
	} else {
		if users, err := c.GetUsers(ctx); err == nil {
			for _, u := range users {
				if strings.EqualFold(u.Username, username) && u.UserLevel != "" {
					lvl = u.UserLevel
					break
				}
			}
		} else if errors.Is(err, ErrAuthFailed) || errors.Is(err, ErrAccountLocked) {
			return err
		}
		if lvl == "" {
			lvl = "Administrator"
		}
	}
	body := fmt.Sprintf(`<tds:SetUser><tds:User><tt:Username>%s</tt:Username><tt:Password>%s</tt:Password><tt:UserLevel>%s</tt:UserLevel></tds:User></tds:SetUser>`,
		xmlEscapeText(username), xmlEscapeText(secret), xmlEscapeText(lvl))
	_, err := c.callService(ctx, NSDevice, body, true, true)
	return err
}

// DeleteUsers deletes an ONVIF user via Device.DeleteUsers.
func (c *Client) DeleteUsers(ctx context.Context, username string) error {
	username = strings.TrimSpace(username)
	if username == "" {
		return fmt.Errorf("%w: username is required", ErrInvalidParam)
	}
	body := fmt.Sprintf(`<tds:DeleteUsers><tds:Username>%s</tds:Username></tds:DeleteUsers>`, xmlEscapeText(username))
	_, err := c.callService(ctx, NSDevice, body, true, true)
	return err
}

// SystemReboot triggers a remote reboot via Device.SystemReboot and returns the
// device's status message.
func (c *Client) SystemReboot(ctx context.Context) (string, error) {
	data, err := c.callService(ctx, NSDevice, `<tds:SystemReboot/>`, true, true)
	if err != nil {
		return "", err
	}
	var env struct {
		Body struct {
			Resp struct {
				Message string `xml:"Message"`
			} `xml:"SystemRebootResponse"`
		} `xml:"Body"`
	}
	_ = xml.Unmarshal(data, &env)
	return strings.TrimSpace(env.Body.Resp.Message), nil
}
