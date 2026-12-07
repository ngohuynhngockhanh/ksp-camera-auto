package tiandy

import (
	"bytes"
	"context"
	"crypto/des"
	"crypto/md5"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// ============================================================================
// Device Identity, Telemetry & Capabilities
// ============================================================================

// DeviceInfo holds identity and live CPU/Memory/Flash telemetry from
// GET /CGI/System/deviceInfo (or /ISAPI/System/deviceInfo fallback).
type DeviceInfo struct {
	DeviceName           string
	DeviceID             string
	Model                string
	SerialNumber         string
	FactoryNumber        string
	MACAddress           string
	FirmwareVersion      string
	FirmwareReleasedDate string
	HardwareVersion      string
	DeviceType           string
	CPU                  int
	Memory               int
	Flash                int
	UptimeSeconds        int64
}

// GetDeviceInfo fetches /CGI/System/deviceInfo (falling back to
// /ISAPI/System/deviceInfo on legacy firmware).
func (c *Client) GetDeviceInfo(ctx context.Context) (DeviceInfo, error) {
	data, err := c.Do(ctx, http.MethodGet, "/CGI/System/deviceInfo", nil)
	if err != nil && isNotFoundOrUnsupported(err) {
		data, err = c.Do(ctx, http.MethodGet, "/ISAPI/System/deviceInfo", nil)
	}
	if err != nil {
		return DeviceInfo{}, err
	}
	info := DeviceInfo{
		DeviceName:           xmlField(data, "deviceName"),
		DeviceID:             xmlField(data, "deviceID"),
		Model:                xmlField(data, "model"),
		SerialNumber:         xmlField(data, "serialNumber"),
		FactoryNumber:        xmlField(data, "factoryNumber"),
		MACAddress:           xmlField(data, "macAddress"),
		FirmwareVersion:      xmlField(data, "firmwareVersion"),
		FirmwareReleasedDate: xmlField(data, "firmwareReleasedDate"),
		HardwareVersion:      xmlField(data, "hardwareVersion"),
		DeviceType:           xmlField(data, "deviceType"),
	}
	if info.SerialNumber == "" {
		info.SerialNumber = info.FactoryNumber
	}
	if v := xmlField(data, "CPU"); v != "" {
		info.CPU = parseIntLoose(v)
	}
	if v := xmlField(data, "Memory"); v != "" {
		info.Memory = parseIntLoose(v)
	}
	if v := xmlField(data, "FLASH"); v != "" {
		info.Flash = parseIntLoose(v)
	}
	if v := xmlField(data, "systemUpTime"); v != "" {
		info.UptimeSeconds = int64(parseIntLoose(v))
	} else if v := xmlField(data, "uptime"); v != "" {
		info.UptimeSeconds = int64(parseIntLoose(v))
	}
	return info, nil
}

// GetSerialNumber reads the device's stable hardware serial number.
func (c *Client) GetSerialNumber(ctx context.Context) (string, error) {
	info, err := c.GetDeviceInfo(ctx)
	if err != nil {
		return "", err
	}
	if info.SerialNumber == "" {
		return "", fmt.Errorf("tiandy: deviceInfo returned empty serialNumber")
	}
	return info.SerialNumber, nil
}

// BasicCapabilities summarizes GET /ISAPI/System/basic/capabilities.
type BasicCapabilities struct {
	VideoInputNum     int
	DigitalChannelNum int
	AudioInputNum     int
	MaxStreamNum      int
	RawFlags          map[string]string
}

// GetBasicCapabilities reads /ISAPI/System/basic/capabilities.
func (c *Client) GetBasicCapabilities(ctx context.Context) (BasicCapabilities, error) {
	data, err := c.Do(ctx, http.MethodGet, "/ISAPI/System/basic/capabilities", nil)
	if err != nil {
		return BasicCapabilities{}, err
	}
	flags := flattenXMLTags(data)
	out := BasicCapabilities{
		VideoInputNum:     parseIntLoose(firstXMLTag(flags, "videoInputChannelNum", "VideoInputNum", "analogChannelNum")),
		DigitalChannelNum: parseIntLoose(firstXMLTag(flags, "digitalChannelNum", "ipChannelNum", "DigitalChannelNum")),
		AudioInputNum:     parseIntLoose(firstXMLTag(flags, "audioInputChannelNum", "AudioInputNum")),
		MaxStreamNum:      parseIntLoose(firstXMLTag(flags, "streamNum", "MaxStreamNum")),
		RawFlags:          flags,
	}
	return out, nil
}

// AllCapabilities holds parsed capability flags from
// GET /CGI/Device/AllCapabilities/AllCapabilities (UTF-8 BOM stripped).
type AllCapabilities struct {
	Flags map[string]string
}

// GetAllCapabilities reads /CGI/Device/AllCapabilities/AllCapabilities.
func (c *Client) GetAllCapabilities(ctx context.Context) (AllCapabilities, error) {
	data, err := c.Do(ctx, http.MethodGet, "/CGI/Device/AllCapabilities/AllCapabilities", nil)
	if err != nil {
		return AllCapabilities{}, err
	}
	return AllCapabilities{Flags: flattenXMLTags(data)}, nil
}

// Bool looks up the first matching capability key (supports both "oNetWork.bWireless"
// and unqualified "bWireless") and interprets true/1/yes vs false/0/no.
func (a AllCapabilities) Bool(keys ...string) (bool, bool) {
	for _, k := range keys {
		if v, ok := a.Flags[k]; ok {
			return parseBoolLoose(v), true
		}
		if v, ok := a.Flags[strings.ToLower(k)]; ok {
			return parseBoolLoose(v), true
		}
	}
	return false, false
}

// HasWireless reports whether the device advertises Wi-Fi support.
func (a AllCapabilities) HasWireless() bool {
	if v, ok := a.Bool("oNetWork.bWireless", "bWireless"); ok {
		return v
	}
	return false
}

// IsDigitalNVR reports whether the device advertises NVR digital IP channels.
func (a AllCapabilities) IsDigitalNVR() bool {
	if v, ok := a.Bool("oDigital.bDigital", "bDigital"); ok {
		return v
	}
	return false
}

// HasWhiteLight reports whether active white-light deterrence is supported.
func (a AllCapabilities) HasWhiteLight() bool {
	if v, ok := a.Bool("bWhiteLightSet", "oImage.bWhiteLightSet", "bWhiteLight"); ok {
		return v
	}
	return false
}

// HasLoudSpeaker reports whether speaker audio deterrent playback is supported.
func (a AllCapabilities) HasLoudSpeaker() bool {
	if v, ok := a.Bool("bNoLoudSpeaker", "oAudio.bNoLoudSpeaker"); ok {
		return !v
	}
	if v, ok := a.Bool("bLoudSpeaker", "bSpeaker"); ok {
		return v
	}
	return false
}

// HasSmartTrack reports whether PTZ auto-tracking (IntelliTrace) is supported.
func (a AllCapabilities) HasSmartTrack() bool {
	if v, ok := a.Bool("oVCA.bNoIntelliTrace", "bNoIntelliTrace"); ok {
		return !v
	}
	if v, ok := a.Bool("oVCA.bIntelliTrace", "bIntelliTrace"); ok {
		return v
	}
	return false
}

// HasPTZ reports whether PTZ control is supported.
func (a AllCapabilities) HasPTZ() bool {
	if v, ok := a.Bool("bNoPtz", "oPtz.bNoPtz", "bNoPTZ"); ok {
		return !v
	}
	if v, ok := a.Bool("bPtz", "bPTZ", "oPtz.bPTZ"); ok {
		return v
	}
	return false
}

// ============================================================================
// Time, Timezone/DST, NTP & AutoReboot
// ============================================================================

// TimeInfo mirrors GET/PUT /ISAPI/System/time.
type TimeInfo struct {
	TimeMode  string // "manual" | "NTP"
	LocalTime string // "YYYY-MM-DDTHH:MM:SS"
	TimeZone  string // e.g. "CST+7:00:00" or "CST+7:00:00DST+01:00:00,M3.2.0/02:00:00,M11.1.0/02:00:00"
	RawXML    string
}

// GetTime reads /ISAPI/System/time.
func (c *Client) GetTime(ctx context.Context) (TimeInfo, error) {
	data, err := c.Do(ctx, http.MethodGet, "/ISAPI/System/time", nil)
	if err != nil {
		return TimeInfo{}, err
	}
	return TimeInfo{
		TimeMode:  xmlField(data, "timeMode"),
		LocalTime: xmlField(data, "localTime"),
		TimeZone:  xmlField(data, "timeZone"),
		RawXML:    string(data),
	}, nil
}

// SetTime updates /ISAPI/System/time using merge-PUT when RawXML is present.
func (c *Client) SetTime(ctx context.Context, info TimeInfo) error {
	var body string
	if strings.TrimSpace(info.RawXML) != "" {
		body = info.RawXML
		if info.TimeMode != "" {
			body = xmlSetTag(body, "timeMode", info.TimeMode)
		}
		if info.LocalTime != "" {
			body = xmlSetTag(body, "localTime", info.LocalTime)
		}
		if info.TimeZone != "" {
			body = xmlSetTag(body, "timeZone", info.TimeZone)
		}
	} else {
		mode := info.TimeMode
		if mode == "" {
			mode = "manual"
		}
		var b strings.Builder
		b.WriteString(`<?xml version="1.0" encoding="UTF-8"?><Time>`)
		fmt.Fprintf(&b, `<timeMode>%s</timeMode>`, xmlEscape(mode))
		if info.LocalTime != "" {
			fmt.Fprintf(&b, `<localTime>%s</localTime>`, xmlEscape(info.LocalTime))
		}
		if info.TimeZone != "" {
			fmt.Fprintf(&b, `<timeZone>%s</timeZone>`, xmlEscape(info.TimeZone))
		}
		b.WriteString(`</Time>`)
		body = b.String()
	}
	_, err := c.Do(ctx, http.MethodPut, "/ISAPI/System/time", stripOptMax([]byte(body)))
	return err
}

// NTPConfig mirrors GET/PUT /CGI/System/Network/NTP.
// Note: Tiandy firmware spells the interval tag "<Inerval>" (typo preserved on write).
type NTPConfig struct {
	Server   string
	Port     int
	Interval int
	RawXML   string
}

// GetNTP reads /CGI/System/Network/NTP.
func (c *Client) GetNTP(ctx context.Context) (NTPConfig, error) {
	data, err := c.Do(ctx, http.MethodGet, "/CGI/System/Network/NTP", nil)
	if err != nil {
		return NTPConfig{}, err
	}
	port := parseIntLoose(xmlField(data, "PortNO"))
	if port <= 0 {
		port = parseIntLoose(xmlField(data, "portNo"))
	}
	if port <= 0 {
		port = 123
	}
	interval := parseIntLoose(xmlField(data, "Inerval"))
	if interval <= 0 {
		interval = parseIntLoose(xmlField(data, "Interval"))
	}
	srv := xmlField(data, "NTPServer")
	if srv == "" {
		srv = xmlField(data, "hostName")
	}
	return NTPConfig{
		Server:   srv,
		Port:     port,
		Interval: interval,
		RawXML:   string(data),
	}, nil
}

// SetNTP writes /CGI/System/Network/NTP, preserving Tiandy's "<Inerval>" spelling.
func (c *Client) SetNTP(ctx context.Context, cfg NTPConfig) error {
	port := cfg.Port
	if port <= 0 {
		port = 123
	}
	interval := cfg.Interval
	if interval <= 0 {
		interval = 60
	}
	var body string
	if strings.TrimSpace(cfg.RawXML) != "" {
		body = cfg.RawXML
		body = xmlSetTag(body, "NTPServer", cfg.Server)
		body = xmlSetTag(body, "PortNO", strconv.Itoa(port))
		if strings.Contains(body, "<Inerval") {
			body = xmlSetTag(body, "Inerval", strconv.Itoa(interval))
		} else {
			body = xmlSetTag(body, "Interval", strconv.Itoa(interval))
		}
	} else {
		body = fmt.Sprintf(
			`<?xml version="1.0" encoding="UTF-8"?><NTP><NTPServer>%s</NTPServer><PortNO>%d</PortNO><Inerval>%d</Inerval></NTP>`,
			xmlEscape(cfg.Server), port, interval,
		)
	}
	_, err := c.Do(ctx, http.MethodPut, "/CGI/System/Network/NTP", stripOptMax([]byte(body)))
	return err
}

// AutoRebootPara mirrors GET/PUT /CGI/System/AutoReboot.
type AutoRebootPara struct {
	Frequency string // "never" | "everyday" | "Monday".."Sunday"
	Month     int
	Day       int
	Hour      int
	Minute    int
	RawXML    string
}

// GetAutoReboot reads /CGI/System/AutoReboot.
func (c *Client) GetAutoReboot(ctx context.Context) (AutoRebootPara, error) {
	data, err := c.Do(ctx, http.MethodGet, "/CGI/System/AutoReboot", nil)
	if err != nil {
		return AutoRebootPara{}, err
	}
	return AutoRebootPara{
		Frequency: xmlField(data, "frequency"),
		Month:     parseIntLoose(xmlField(data, "month")),
		Day:       parseIntLoose(xmlField(data, "day")),
		Hour:      parseIntLoose(xmlField(data, "hour")),
		Minute:    parseIntLoose(xmlField(data, "minute")),
		RawXML:    string(data),
	}, nil
}

// SetAutoReboot writes /CGI/System/AutoReboot.
func (c *Client) SetAutoReboot(ctx context.Context, para AutoRebootPara) error {
	freq := strings.TrimSpace(para.Frequency)
	if freq == "" {
		freq = "never"
	}
	var body string
	if strings.TrimSpace(para.RawXML) != "" {
		body = para.RawXML
		body = xmlSetTag(body, "frequency", freq)
		body = xmlSetTag(body, "month", strconv.Itoa(para.Month))
		body = xmlSetTag(body, "day", strconv.Itoa(para.Day))
		body = xmlSetTag(body, "hour", strconv.Itoa(para.Hour))
		body = xmlSetTag(body, "minute", strconv.Itoa(para.Minute))
	} else {
		body = fmt.Sprintf(
			`<?xml version="1.0" encoding="UTF-8"?><AutoRebootPara><frequency>%s</frequency><month>%d</month><day>%d</day><hour>%d</hour><minute>%d</minute></AutoRebootPara>`,
			xmlEscape(freq), para.Month, para.Day, para.Hour, para.Minute,
		)
	}
	_, err := c.Do(ctx, http.MethodPut, "/CGI/System/AutoReboot", stripOptMax([]byte(body)))
	return err
}

// ============================================================================
// Network Interfaces, Wireless, Admin Ports, UPnP, Platform & Security
// ============================================================================

// NetworkInterface holds one parsed /ISAPI/System/Network/interfaces/{id}/ipAddress doc.
type NetworkInterface struct {
	ID             string
	MACAddress     string
	MTU            int
	AddressingType string // "static" | "dynamic"
	IPAddress      string
	SubnetMask     string
	DefaultGateway string
	PrimaryDNS     string
	SecondaryDNS   string
	RawXML         string
}

// GetNetworkInterface reads /ISAPI/System/Network/interfaces/{id}/ipAddress.
func (c *Client) GetNetworkInterface(ctx context.Context, id int) (NetworkInterface, error) {
	if id <= 0 {
		id = 1
	}
	data, err := c.Do(ctx, http.MethodGet, fmt.Sprintf("/ISAPI/System/Network/interfaces/%d/ipAddress", id), nil)
	if err != nil {
		return NetworkInterface{}, err
	}
	ni := parseNetworkInterfaceXML(data, strconv.Itoa(id))
	return ni, nil
}

// GetNetworkInterfaces probes interfaces 1..2 and synthesizes the interface list
// (Tiandy returns notSupport on the collection endpoint).
func (c *Client) GetNetworkInterfaces(ctx context.Context) ([]NetworkInterface, error) {
	var out []NetworkInterface
	var firstErr error
	for id := 1; id <= 2; id++ {
		ni, err := c.GetNetworkInterface(ctx, id)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			if errors.Is(err, ErrAuthFailed) || errors.Is(err, ErrAccountLocked) || errors.Is(err, ErrAuthorityDenied) {
				return nil, err
			}
			continue
		}
		out = append(out, ni)
	}
	if len(out) == 0 && firstErr != nil {
		return nil, firstErr
	}
	return out, nil
}

func parseNetworkInterfaceXML(data []byte, fallbackID string) NetworkInterface {
	type ipHolder struct {
		IPAddress string `xml:"ipAddress"`
	}
	type doc struct {
		ID        string `xml:"id"`
		IPAddress struct {
			AddressingType string   `xml:"addressingType"`
			IPAddress      string   `xml:"ipAddress"`
			SubnetMask     string   `xml:"subnetMask"`
			DefaultGateway ipHolder `xml:"DefaultGateway"`
			PrimaryDNS     ipHolder `xml:"PrimaryDNS"`
			SecondaryDNS   ipHolder `xml:"SecondaryDNS"`
		} `xml:"IPAddress"`
		Link struct {
			MACAddress string `xml:"MACAddress"`
			MTU        int    `xml:"MTU"`
		} `xml:"Link"`
		// Some Tiandy firmware places fields directly under <NetworkInterface> or <IPAddress> root.
		AddressingType string   `xml:"addressingType"`
		IPDirect       string   `xml:"ipAddress"`
		SubnetDirect   string   `xml:"subnetMask"`
		MACDirect      string   `xml:"MACAddress"`
		MTUDirect      int      `xml:"MTU"`
		GWDirect       ipHolder `xml:"DefaultGateway"`
		DNS1Direct     ipHolder `xml:"PrimaryDNS"`
		DNS2Direct     ipHolder `xml:"SecondaryDNS"`
	}
	var parsed doc
	_ = xml.Unmarshal(data, &parsed)

	ni := NetworkInterface{
		ID:             firstNonEmpty(parsed.ID, fallbackID),
		MACAddress:     firstNonEmpty(parsed.Link.MACAddress, parsed.MACDirect),
		MTU:            parsed.Link.MTU,
		AddressingType: firstNonEmpty(parsed.IPAddress.AddressingType, parsed.AddressingType),
		IPAddress:      firstNonEmpty(parsed.IPAddress.IPAddress, parsed.IPDirect),
		SubnetMask:     firstNonEmpty(parsed.IPAddress.SubnetMask, parsed.SubnetDirect),
		DefaultGateway: firstNonEmpty(parsed.IPAddress.DefaultGateway.IPAddress, parsed.GWDirect.IPAddress),
		PrimaryDNS:     firstNonEmpty(parsed.IPAddress.PrimaryDNS.IPAddress, parsed.DNS1Direct.IPAddress),
		SecondaryDNS:   firstNonEmpty(parsed.IPAddress.SecondaryDNS.IPAddress, parsed.DNS2Direct.IPAddress),
		RawXML:         string(data),
	}
	if ni.MTU <= 0 {
		ni.MTU = parsed.MTUDirect
	}
	if ni.MTU <= 0 {
		ni.MTU = 1500
	}
	return ni
}

// SetNetworkInterface writes /ISAPI/System/Network/interfaces/{id}/ipAddress.
func (c *Client) SetNetworkInterface(ctx context.Context, id int, ni NetworkInterface) error {
	if id <= 0 {
		id = 1
	}
	addrType := ni.AddressingType
	if addrType == "" {
		addrType = "static"
	}
	mtu := ni.MTU
	if mtu <= 0 {
		mtu = 1500
	}
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>`)
	b.WriteString(`<NetworkInterface><id>`)
	b.WriteString(strconv.Itoa(id))
	b.WriteString(`</id><IPAddress><ipVersion>v4</ipVersion>`)
	fmt.Fprintf(&b, `<addressingType>%s</addressingType>`, xmlEscape(addrType))
	fmt.Fprintf(&b, `<ipAddress>%s</ipAddress>`, xmlEscape(ni.IPAddress))
	fmt.Fprintf(&b, `<subnetMask>%s</subnetMask>`, xmlEscape(ni.SubnetMask))
	fmt.Fprintf(&b, `<DefaultGateway><ipAddress>%s</ipAddress></DefaultGateway>`, xmlEscape(ni.DefaultGateway))
	fmt.Fprintf(&b, `<PrimaryDNS><ipAddress>%s</ipAddress></PrimaryDNS>`, xmlEscape(ni.PrimaryDNS))
	fmt.Fprintf(&b, `<SecondaryDNS><ipAddress>%s</ipAddress></SecondaryDNS>`, xmlEscape(ni.SecondaryDNS))
	b.WriteString(`</IPAddress><Link>`)
	if ni.MACAddress != "" {
		fmt.Fprintf(&b, `<MACAddress>%s</MACAddress>`, xmlEscape(ni.MACAddress))
	}
	fmt.Fprintf(&b, `<MTU>%d</MTU></Link></NetworkInterface>`, mtu)
	_, err := c.Do(ctx, http.MethodPut, fmt.Sprintf("/ISAPI/System/Network/interfaces/%d/ipAddress", id), stripOptMax([]byte(b.String())))
	return err
}

// WirelessConfig mirrors /ISAPI/System/Network/interfaces/0/wireless.
type WirelessConfig struct {
	Enabled    bool
	SSID       string
	Encryption string
	Key        string // write-only, never populated on GET
	RawXML     string
}

// WirelessAP describes one Wi-Fi access point from accessPointList.
type WirelessAP struct {
	SSID        string
	BSSID       string
	Security    string
	SignalLevel int
}

// GetWireless reads /ISAPI/System/Network/interfaces/0/wireless.
func (c *Client) GetWireless(ctx context.Context) (WirelessConfig, error) {
	data, err := c.Do(ctx, http.MethodGet, "/ISAPI/System/Network/interfaces/0/wireless", nil)
	if err != nil {
		return WirelessConfig{}, err
	}
	return WirelessConfig{
		Enabled:    parseBoolLoose(xmlField(data, "enabled")),
		SSID:       xmlField(data, "ssid"),
		Encryption: firstNonEmpty(xmlField(data, "securityMode"), xmlField(data, "encryptionType")),
		RawXML:     string(data),
	}, nil
}

// SetWireless updates /ISAPI/System/Network/interfaces/0/wireless.
func (c *Client) SetWireless(ctx context.Context, cfg WirelessConfig) error {
	secMode := cfg.Encryption
	if secMode == "" {
		secMode = "WPA2-personal"
	}
	body := fmt.Sprintf(
		`<?xml version="1.0" encoding="UTF-8"?><Wireless><enabled>%t</enabled><ssid>%s</ssid><WirelessSecurity><securityMode>%s</securityMode><WPA><sharedKey>%s</sharedKey></WPA></WirelessSecurity></Wireless>`,
		cfg.Enabled, xmlEscape(cfg.SSID), xmlEscape(secMode), xmlEscape(cfg.Key),
	)
	_, err := c.Do(ctx, http.MethodPut, "/ISAPI/System/Network/interfaces/0/wireless", []byte(body))
	return err
}

// ScanWirelessAPs queries /ISAPI/System/Network/interfaces/0/wireless/accessPointList.
func (c *Client) ScanWirelessAPs(ctx context.Context) ([]WirelessAP, error) {
	data, err := c.Do(ctx, http.MethodGet, "/ISAPI/System/Network/interfaces/0/wireless/accessPointList", nil)
	if err != nil {
		return nil, err
	}
	type apXML struct {
		SSID        string `xml:"ssid"`
		BSSID       string `xml:"bssid"`
		Security    string `xml:"securityMode"`
		SignalLevel int    `xml:"signalStrength"`
	}
	type listXML struct {
		APs []apXML `xml:"AccessPoint"`
	}
	var parsed listXML
	_ = xml.Unmarshal(data, &parsed)
	out := make([]WirelessAP, 0, len(parsed.APs))
	for _, a := range parsed.APs {
		if a.SSID == "" {
			continue
		}
		out = append(out, WirelessAP{
			SSID:        a.SSID,
			BSSID:       a.BSSID,
			Security:    a.Security,
			SignalLevel: a.SignalLevel,
		})
	}
	return out, nil
}

// AdminAccessProtocol mirrors one <AdminAccessProtocol> entry from
// GET/PUT /ISAPI/Security/adminAccesses.
type AdminAccessProtocol struct {
	ID       string `xml:"id"`
	Enabled  bool   `xml:"enabled"`
	Protocol string `xml:"protocol"` // HTTP | HTTPS | RTSP | DATA_PORT
	PortNo   int    `xml:"portNo"`
}

// GetAdminAccesses reads /ISAPI/Security/adminAccesses.
func (c *Client) GetAdminAccesses(ctx context.Context) ([]AdminAccessProtocol, error) {
	data, err := c.Do(ctx, http.MethodGet, "/ISAPI/Security/adminAccesses", nil)
	if err != nil {
		return nil, err
	}
	type adminAccessXML struct {
		ID       string `xml:"id"`
		Enabled  string `xml:"enabled"`
		Protocol string `xml:"protocol"`
		PortNo   string `xml:"portNo"`
	}
	var parsed struct {
		Items []adminAccessXML `xml:"AdminAccessProtocol"`
	}
	if err := xml.Unmarshal(data, &parsed); err != nil {
		return nil, fmt.Errorf("tiandy: parse adminAccesses: %w", err)
	}
	out := make([]AdminAccessProtocol, 0, len(parsed.Items))
	for _, it := range parsed.Items {
		en := strings.TrimSpace(it.Enabled)
		out = append(out, AdminAccessProtocol{
			ID:       strings.TrimSpace(it.ID),
			Enabled:  strings.EqualFold(en, "true") || en == "1",
			Protocol: strings.TrimSpace(it.Protocol),
			PortNo:   parseIntLoose(it.PortNo),
		})
	}
	return out, nil
}

// SetAdminAccesses writes /ISAPI/Security/adminAccesses.
func (c *Client) SetAdminAccesses(ctx context.Context, items []AdminAccessProtocol) error {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?><AdminAccessProtocolList>`)
	for i, it := range items {
		id := it.ID
		if id == "" {
			id = strconv.Itoa(i + 1)
		}
		fmt.Fprintf(&b, `<AdminAccessProtocol><id>%s</id><enabled>%t</enabled><protocol>%s</protocol><portNo>%d</portNo></AdminAccessProtocol>`,
			xmlEscape(id), it.Enabled, xmlEscape(it.Protocol), it.PortNo)
	}
	b.WriteString(`</AdminAccessProtocolList>`)
	_, err := c.Do(ctx, http.MethodPut, "/ISAPI/Security/adminAccesses", []byte(b.String()))
	return err
}

// UPnPConfig mirrors GET/PUT /ISAPI/System/Network/UPnP.
type UPnPConfig struct {
	Enabled bool
	RawXML  string
}

// UPnPPortStatus mirrors one entry from GET /ISAPI/System/Network/UPnP/ports/status.
type UPnPPortStatus struct {
	Protocol     string `xml:"internalPort"`
	Name         string `xml:"protocolName"`
	InternalPort int    `xml:"internalPortNo"`
	ExternalPort int    `xml:"externalPortNo"`
	ExternalIP   string `xml:"ipAddress"`
	Status       string `xml:"status"`
}

// GetUPnP reads /ISAPI/System/Network/UPnP.
func (c *Client) GetUPnP(ctx context.Context) (UPnPConfig, error) {
	data, err := c.Do(ctx, http.MethodGet, "/ISAPI/System/Network/UPnP", nil)
	if err != nil {
		return UPnPConfig{}, err
	}
	return UPnPConfig{
		Enabled: parseBoolLoose(xmlField(data, "enabled")),
		RawXML:  string(data),
	}, nil
}

// SetUPnP writes /ISAPI/System/Network/UPnP.
func (c *Client) SetUPnP(ctx context.Context, enabled bool) error {
	body := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?><UPnP><enabled>%t</enabled></UPnP>`, enabled)
	_, err := c.Do(ctx, http.MethodPut, "/ISAPI/System/Network/UPnP", []byte(body))
	return err
}

// GetUPnPPortsStatus reads /ISAPI/System/Network/UPnP/ports/status.
func (c *Client) GetUPnPPortsStatus(ctx context.Context) ([]UPnPPortStatus, error) {
	data, err := c.Do(ctx, http.MethodGet, "/ISAPI/System/Network/UPnP/ports/status", nil)
	if err != nil {
		return nil, err
	}
	type rawEntry struct {
		ProtocolName string `xml:"protocolName"`
		Proto        string `xml:"protocol"`
		InternalPort int    `xml:"internalPort"`
		ExternalPort int    `xml:"externalPort"`
		InternalNo   int    `xml:"internalPortNo"`
		ExternalNo   int    `xml:"externalPortNo"`
		IPAddress    string `xml:"ipAddress"`
		Status       string `xml:"status"`
	}
	var parsed struct {
		List []rawEntry `xml:"portStatus"`
	}
	_ = xml.Unmarshal(data, &parsed)
	out := make([]UPnPPortStatus, 0, len(parsed.List))
	for _, r := range parsed.List {
		inP := r.InternalNo
		if inP == 0 {
			inP = r.InternalPort
		}
		exP := r.ExternalNo
		if exP == 0 {
			exP = r.ExternalPort
		}
		out = append(out, UPnPPortStatus{
			Name:         firstNonEmpty(r.ProtocolName, r.Proto),
			Protocol:     firstNonEmpty(r.Proto, "TCP"),
			InternalPort: inP,
			ExternalPort: exP,
			ExternalIP:   r.IPAddress,
			Status:       r.Status,
		})
	}
	return out, nil
}

// PlatformEntry mirrors one <Platform> element in GET/PUT /CGI/System/Platform
// (controls p2p, onvif, rtsp, cgi).
type PlatformEntry struct {
	Name        string `xml:"platformName"`
	Enabled     bool   `xml:"enabled"`
	Status      string `xml:"status"`
	Domain      string `xml:"serverAddr"`
	SupportH265 string `xml:"supportH265"`
}

// GetPlatforms reads /CGI/System/Platform.
func (c *Client) GetPlatforms(ctx context.Context) ([]PlatformEntry, string, error) {
	data, err := c.Do(ctx, http.MethodGet, "/CGI/System/Platform", nil)
	if err != nil {
		return nil, "", err
	}
	var parsed struct {
		Items []PlatformEntry `xml:"Platform"`
	}
	if err := xml.Unmarshal(data, &parsed); err != nil {
		return nil, string(data), fmt.Errorf("tiandy: parse PlatformList: %w", err)
	}
	return parsed.Items, string(data), nil
}

// SetPlatforms writes /CGI/System/Platform.
func (c *Client) SetPlatforms(ctx context.Context, items []PlatformEntry) error {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?><PlatformList>`)
	for _, it := range items {
		b.WriteString(`<Platform>`)
		fmt.Fprintf(&b, `<platformName>%s</platformName><enabled>%t</enabled>`, xmlEscape(it.Name), it.Enabled)
		if it.SupportH265 != "" {
			fmt.Fprintf(&b, `<supportH265>%s</supportH265>`, xmlEscape(it.SupportH265))
		}
		if it.Domain != "" {
			fmt.Fprintf(&b, `<serverAddr>%s</serverAddr>`, xmlEscape(it.Domain))
		}
		b.WriteString(`</Platform>`)
	}
	b.WriteString(`</PlatformList>`)
	_, err := c.Do(ctx, http.MethodPut, "/CGI/System/Platform", []byte(b.String()))
	return err
}

// GetInternetStatus reads /CGI/System/Network/InternetStatus (best-effort P2P online status).
func (c *Client) GetInternetStatus(ctx context.Context) (bool, string, error) {
	data, err := c.Do(ctx, http.MethodGet, "/CGI/System/Network/InternetStatus", nil)
	if err != nil {
		return false, "", err
	}
	st := firstNonEmpty(xmlField(data, "status"), xmlField(data, "internetStatus"), xmlField(data, "p2pStatus"))
	low := strings.ToLower(strings.TrimSpace(st))
	online := low == "online" || low == "connected" || low == "true" || low == "1" || low == "ok"
	return online, st, nil
}

// IPFilterConfig mirrors GET/PUT /ISAPI/System/Network/ipFilter.
type IPFilterConfig struct {
	Enabled        bool
	PermissionType string // "allow" | "deny" | "unset"
	Addresses      []string
	RawXML         string
}

// GetIPFilter reads /ISAPI/System/Network/ipFilter.
func (c *Client) GetIPFilter(ctx context.Context) (IPFilterConfig, error) {
	data, err := c.Do(ctx, http.MethodGet, "/ISAPI/System/Network/ipFilter", nil)
	if err != nil {
		return IPFilterConfig{}, err
	}
	type addrEntry struct {
		IP     string `xml:"ipV4Address"`
		MaskIP string `xml:"AddressMask>ipAddress"`
	}
	var parsed struct {
		Enabled        string      `xml:"enabled"`
		PermissionType string      `xml:"permissionType"`
		List           []addrEntry `xml:"IPFilterAddressList>IPFilterAddress"`
	}
	_ = xml.Unmarshal(data, &parsed)
	addrs := make([]string, 0, len(parsed.List))
	for _, a := range parsed.List {
		if s := firstNonEmpty(strings.TrimSpace(a.IP), strings.TrimSpace(a.MaskIP)); s != "" {
			addrs = append(addrs, s)
		}
	}
	return IPFilterConfig{
		Enabled:        parseBoolLoose(parsed.Enabled),
		PermissionType: parsed.PermissionType,
		Addresses:      addrs,
		RawXML:         string(data),
	}, nil
}

// SetIPFilter writes /ISAPI/System/Network/ipFilter.
func (c *Client) SetIPFilter(ctx context.Context, cfg IPFilterConfig) error {
	perm := strings.TrimSpace(cfg.PermissionType)
	if !cfg.Enabled {
		if perm == "" {
			perm = "unset"
		}
	} else if perm == "" || strings.EqualFold(perm, "unset") {
		// Live Tiandy Web6 rejects enabling permissionType="allow" with an empty
		// address list (it would lock out all clients); use "deny" when empty.
		if len(cfg.Addresses) == 0 {
			perm = "deny"
		} else {
			perm = "allow"
		}
	}
	useAddrMask := strings.Contains(cfg.RawXML, "<AddressMask")
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?><IPFilter>`)
	fmt.Fprintf(&b, `<enabled>%t</enabled><permissionType>%s</permissionType><IPFilterAddressList>`, cfg.Enabled, xmlEscape(perm))
	for i, ip := range cfg.Addresses {
		if useAddrMask {
			fmt.Fprintf(&b, `<IPFilterAddress><id>%d</id><permissionType>%s</permissionType><addressFilterType>mask</addressFilterType><AddressMask><ipAddress>%s</ipAddress><bitMask>24</bitMask></AddressMask></IPFilterAddress>`,
				i, xmlEscape(perm), xmlEscape(ip))
		} else {
			fmt.Fprintf(&b, `<IPFilterAddress><id>%d</id><permissionType>%s</permissionType><ipV4Address>%s</ipV4Address></IPFilterAddress>`,
				i+1, xmlEscape(perm), xmlEscape(ip))
		}
	}
	b.WriteString(`</IPFilterAddressList></IPFilter>`)
	_, err := c.Do(ctx, http.MethodPut, "/ISAPI/System/Network/ipFilter", []byte(b.String()))
	return err
}

// ProtocolAuthType mirrors GET/PUT /CGI/System/Network/ProtocolAuthType.
type ProtocolAuthType struct {
	HTTP   string // "digest" | "basic" | "digest/basic" | "none"
	RTSP   string
	RawXML string
}

func formatTiandyProtoAuthFlags(digest, basic bool) string {
	switch {
	case digest && basic:
		return "digest/basic"
	case digest:
		return "digest"
	case basic:
		return "basic"
	default:
		return "none"
	}
}

func parseTiandyProtoAuthFlags(mode string) (digest, basic bool) {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "none", "off", "0":
		return false, false
	case "basic":
		return false, true
	case "digest/basic", "basic/digest", "both":
		return true, true
	default:
		return true, false
	}
}

// GetProtocolAuthType reads /CGI/System/Network/ProtocolAuthType.
// Supports both live Tiandy NVSS_V26.x nested <protocolList><protocol> XML
// (<name>http|rtsp</name><digest>true</digest><basic>false</basic>) and legacy
// flat <http>/<rtsp> XML.
func (c *Client) GetProtocolAuthType(ctx context.Context) (ProtocolAuthType, error) {
	data, err := c.Do(ctx, http.MethodGet, "/CGI/System/Network/ProtocolAuthType", nil)
	if err != nil {
		return ProtocolAuthType{}, err
	}
	httpAuth := firstNonEmpty(xmlField(data, "http"), xmlField(data, "webAuth"), xmlField(data, "HTTP"))
	rtspAuth := firstNonEmpty(xmlField(data, "rtsp"), xmlField(data, "rtspAuth"), xmlField(data, "RTSP"))
	type protoEntry struct {
		Name   string `xml:"name"`
		Digest string `xml:"digest"`
		Basic  string `xml:"basic"`
	}
	var parsed struct {
		List []protoEntry `xml:"protocolList>protocol"`
	}
	if xml.Unmarshal(data, &parsed) == nil && len(parsed.List) > 0 {
		for _, p := range parsed.List {
			mode := formatTiandyProtoAuthFlags(parseBoolLoose(p.Digest), parseBoolLoose(p.Basic))
			switch strings.ToLower(strings.TrimSpace(p.Name)) {
			case "http":
				if httpAuth == "" {
					httpAuth = mode
				}
			case "rtsp":
				if rtspAuth == "" {
					rtspAuth = mode
				}
			}
		}
	}
	return ProtocolAuthType{
		HTTP:   httpAuth,
		RTSP:   rtspAuth,
		RawXML: string(data),
	}, nil
}

// SetProtocolAuthType writes /CGI/System/Network/ProtocolAuthType.
func (c *Client) SetProtocolAuthType(ctx context.Context, cfg ProtocolAuthType) error {
	var body string
	if strings.TrimSpace(cfg.RawXML) != "" && strings.Contains(cfg.RawXML, "<protocolList") {
		type protoEntry struct {
			Name   string `xml:"name"`
			Digest string `xml:"digest"`
			Basic  string `xml:"basic"`
		}
		var parsed struct {
			List []protoEntry `xml:"protocolList>protocol"`
		}
		if xml.Unmarshal([]byte(cfg.RawXML), &parsed) == nil && len(parsed.List) > 0 {
			var b strings.Builder
			b.WriteString(`<?xml version="1.0" encoding="UTF-8"?><ProtocolAuthType><protocolList>`)
			for _, p := range parsed.List {
				d := parseBoolLoose(p.Digest)
				bas := parseBoolLoose(p.Basic)
				switch strings.ToLower(strings.TrimSpace(p.Name)) {
				case "http":
					if cfg.HTTP != "" {
						d, bas = parseTiandyProtoAuthFlags(cfg.HTTP)
					}
				case "rtsp":
					if cfg.RTSP != "" {
						d, bas = parseTiandyProtoAuthFlags(cfg.RTSP)
					}
				}
				fmt.Fprintf(&b, `<protocol><name>%s</name><digest>%t</digest><basic>%t</basic></protocol>`,
					xmlEscape(p.Name), d, bas)
			}
			b.WriteString(`</protocolList></ProtocolAuthType>`)
			body = b.String()
		}
	}
	if body == "" && strings.TrimSpace(cfg.RawXML) != "" {
		body = cfg.RawXML
		if cfg.HTTP != "" {
			if strings.Contains(body, "<http") {
				body = xmlSetTag(body, "http", cfg.HTTP)
			} else if strings.Contains(body, "<HTTP") {
				body = xmlSetTag(body, "HTTP", cfg.HTTP)
			}
		}
		if cfg.RTSP != "" {
			if strings.Contains(body, "<rtsp") {
				body = xmlSetTag(body, "rtsp", cfg.RTSP)
			} else if strings.Contains(body, "<RTSP") {
				body = xmlSetTag(body, "RTSP", cfg.RTSP)
			}
		}
	}
	if body == "" {
		httpA := firstNonEmpty(cfg.HTTP, "digest")
		rtspA := firstNonEmpty(cfg.RTSP, "digest")
		body = fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?><ProtocolAuthType><http>%s</http><rtsp>%s</rtsp></ProtocolAuthType>`,
			xmlEscape(httpA), xmlEscape(rtspA))
	}
	_, err := c.Do(ctx, http.MethodPut, "/CGI/System/Network/ProtocolAuthType", stripOptMax([]byte(body)))
	return err
}

// GetTelnetCtrl reads /CGI/System/TelnetCtrl.
func (c *Client) GetTelnetCtrl(ctx context.Context) (bool, error) {
	data, err := c.Do(ctx, http.MethodGet, "/CGI/System/TelnetCtrl", nil)
	if err != nil {
		return false, err
	}
	v := firstNonEmpty(xmlField(data, "enable"), xmlField(data, "enabled"))
	return parseBoolLoose(v), nil
}

// SetTelnetCtrl writes /CGI/System/TelnetCtrl using Tiandy Web6's exact
// lowercase <telnetCtrl> root element. Note that hardened production IPC
// firmwares (e.g. NVSS_V26.1 / NVSS_V26.2) may reply HTTP 200 statusCode=1 OK
// while keeping Telnet locked disabled; callers should read back GetTelnetCtrl
// to confirm the device actually applied the change.
func (c *Client) SetTelnetCtrl(ctx context.Context, enable bool) error {
	body := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?><telnetCtrl><enable>%t</enable></telnetCtrl>`, enable)
	_, err := c.Do(ctx, http.MethodPut, "/CGI/System/TelnetCtrl", []byte(body))
	return err
}

// ============================================================================
// Active Sessions (ConnectInfo) & Audit Logs (logSearch)
// ============================================================================

// ConnectSession describes one active client connection from
// GET /CGI/System/Network/ConnectInfo.
type ConnectSession struct {
	UserIP      string
	UserName    string
	ChannelType string
	NetMode     string
	LoginTime   string
}

// GetConnectInfo reads /CGI/System/Network/ConnectInfo.
func (c *Client) GetConnectInfo(ctx context.Context) ([]ConnectSession, error) {
	data, err := c.Do(ctx, http.MethodGet, "/CGI/System/Network/ConnectInfo", nil)
	if err != nil {
		return nil, err
	}
	type itemXML struct {
		UserIP      string `xml:"UserIP"`
		UserName    string `xml:"UserName"`
		ChannelType string `xml:"ChannelType"`
		NetMode     string `xml:"NetMode"`
		LoginTime   string `xml:"ConnectTime"`
	}
	// Support both <ConnectInfoList><ConnectInfo>... and <ConnectInfo><Connect>...
	var out []ConnectSession
	dec := xml.NewDecoder(bytes.NewReader(data))
	var cur *ConnectSession
	var curTag string
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			name := t.Name.Local
			if strings.EqualFold(name, "ConnectInfo") || strings.EqualFold(name, "Connect") || strings.EqualFold(name, "ClientInfo") || strings.EqualFold(name, "UserInfo") {
				if cur != nil && (cur.UserIP != "" || cur.UserName != "") {
					out = append(out, *cur)
				}
				cur = &ConnectSession{}
			}
			curTag = name
		case xml.CharData:
			if cur == nil {
				continue
			}
			val := strings.TrimSpace(string(t))
			if val == "" {
				continue
			}
			switch strings.ToLower(curTag) {
			case "userip", "ipaddress", "clientip":
				cur.UserIP = val
			case "username", "user":
				cur.UserName = val
			case "channeltype", "clienttype":
				cur.ChannelType = val
			case "netmode", "protocol":
				cur.NetMode = val
			case "connecttime", "logintime":
				cur.LoginTime = val
			}
		case xml.EndElement:
			name := t.Name.Local
			if cur != nil && (strings.EqualFold(name, "ConnectInfo") || strings.EqualFold(name, "Connect") || strings.EqualFold(name, "ClientInfo") || strings.EqualFold(name, "UserInfo")) {
				if cur.UserIP != "" || cur.UserName != "" {
					out = append(out, *cur)
				}
				cur = nil
			}
			curTag = ""
		}
	}
	if cur != nil && (cur.UserIP != "" || cur.UserName != "") {
		out = append(out, *cur)
	}
	_ = itemXML{}
	return out, nil
}

// LogEntry holds one audit log record from POST /ISAPI/ContentMgmt/logSearch.
type LogEntry struct {
	ID      int64
	Time    string
	Type    string
	SubType string
	User    string
	IP      string
	Detail  string
}

// SearchLogs queries POST /ISAPI/ContentMgmt/logSearch using Tiandy's exact
// /xml/Log/CMSearchDescription_log.xml template (note `<searchResultPostion>`).
func (c *Client) SearchLogs(ctx context.Context, start, end time.Time, logType string, position, maxResults int) ([]LogEntry, error) {
	if logType == "" {
		logType = "ALL"
	}
	if position <= 0 {
		position = 1
	}
	if maxResults <= 0 {
		maxResults = 20
	}
	if maxResults > 500 {
		maxResults = 500
	}
	if end.IsZero() {
		end = time.Now().UTC()
	}
	if start.IsZero() {
		start = end.Add(-7 * 24 * time.Hour)
	}
	body := fmt.Sprintf(
		`<?xml version="1.0" encoding="UTF-8"?>`+
			`<CMSearchDescription>`+
			`<searchID>1</searchID>`+
			`<languageID>1</languageID>`+
			`<channelID>0</channelID>`+
			`<LogTypeList><logType>%s</logType></LogTypeList>`+
			`<timeSpan><startTime>%s</startTime><endTime>%s</endTime></timeSpan>`+
			`<searchResultPostion>%d</searchResultPostion>`+
			`<maxResults>%d</maxResults>`+
			`</CMSearchDescription>`,
		xmlEscape(logType),
		start.UTC().Format("2006-01-02T15:04:05Z"),
		end.UTC().Format("2006-01-02T15:04:05Z"),
		position,
		maxResults,
	)
	data, err := c.Do(ctx, http.MethodPost, "/ISAPI/ContentMgmt/logSearch", []byte(body))
	if err != nil {
		return nil, err
	}
	return parseLogSearchXML(data), nil
}

func parseLogSearchXML(data []byte) []LogEntry {
	var out []LogEntry
	dec := xml.NewDecoder(bytes.NewReader(data))
	var cur *LogEntry
	var curTag string
	var idx int64
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			name := t.Name.Local
			if strings.EqualFold(name, "searchMatchItem") || strings.EqualFold(name, "logDescriptor") {
				if cur == nil {
					idx++
					cur = &LogEntry{ID: idx}
				}
			}
			curTag = name
		case xml.CharData:
			if cur == nil {
				continue
			}
			val := strings.TrimSpace(string(t))
			if val == "" {
				continue
			}
			switch strings.ToLower(curTag) {
			case "startdatetime", "time", "datetime":
				cur.Time = val
			case "metaid", "logtype", "majortype":
				if cur.Type == "" {
					cur.Type = val
				}
			case "minortype", "subtype":
				cur.SubType = val
			case "username", "userid", "localid":
				cur.User = val
			case "ipaddress", "remoteip":
				cur.IP = val
			case "content", "detail", "object", "para":
				if cur.Detail != "" {
					cur.Detail += "; " + val
				} else {
					cur.Detail = val
				}
			}
		case xml.EndElement:
			if cur != nil && strings.EqualFold(t.Name.Local, "searchMatchItem") {
				if cur.Time != "" || cur.Type != "" || cur.Detail != "" {
					out = append(out, *cur)
				}
				cur = nil
			}
			curTag = ""
		}
	}
	if cur != nil && (cur.Time != "" || cur.Type != "" || cur.Detail != "") {
		out = append(out, *cur)
	}
	return out
}

// ============================================================================
// Users, Tiandy DES-ECB Credential Helper & ONVIF Users
// ============================================================================

// DeviceUser holds a sanitized device user account (NEVER contains passwords).
type DeviceUser struct {
	ID    string
	Name  string
	Level string // "Administrator" | "Operator" | "User"
}

// DeriveTiandyDESKey derives Tiandy's 8-byte DES-ECB key used by
// /ISAPI/Security/users: hex(MD5(access + curSecret + salt))[12:20].
func DeriveTiandyDESKey(access, curSecret, salt string) []byte {
	sum := md5.Sum([]byte(access + curSecret + salt))
	hexStr := hex.EncodeToString(sum[:]) // 32 chars
	return []byte(hexStr[12:20])         // 8 ASCII bytes
}

// TiandyDESEncryptBase64 encrypts plaintext with DES-ECB (PKCS#7 padding) and
// returns standard Base64, matching Tiandy's web des.min.js.
func TiandyDESEncryptBase64(plain string, key []byte) (string, error) {
	if len(key) != 8 {
		return "", fmt.Errorf("tiandy DES key must be 8 bytes, got %d", len(key))
	}
	block, err := des.NewCipher(key)
	if err != nil {
		return "", err
	}
	bs := block.BlockSize()
	src := []byte(plain)
	pad := bs - (len(src) % bs)
	padded := make([]byte, len(src)+pad)
	copy(padded, src)
	for i := len(src); i < len(padded); i++ {
		padded[i] = byte(pad)
	}
	dst := make([]byte, len(padded))
	for off := 0; off < len(padded); off += bs {
		block.Encrypt(dst[off:off+bs], padded[off:off+bs])
	}
	return base64.StdEncoding.EncodeToString(dst), nil
}

// TiandyDESDecryptBase64 decrypts a Base64 DES-ECB field (handles both PKCS#7
// and zero padding used across Tiandy firmware versions).
func TiandyDESDecryptBase64(b64 string, key []byte) (string, error) {
	if len(key) != 8 {
		return "", fmt.Errorf("tiandy DES key must be 8 bytes, got %d", len(key))
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(b64))
	if err != nil {
		return "", err
	}
	if len(raw) == 0 || len(raw)%des.BlockSize != 0 {
		return "", fmt.Errorf("tiandy DES ciphertext invalid length %d", len(raw))
	}
	block, err := des.NewCipher(key)
	if err != nil {
		return "", err
	}
	dst := make([]byte, len(raw))
	for off := 0; off < len(raw); off += des.BlockSize {
		block.Decrypt(dst[off:off+des.BlockSize], raw[off:off+des.BlockSize])
	}
	// Strip valid PKCS#7 padding if present, otherwise trim NUL padding.
	if n := int(dst[len(dst)-1]); n >= 1 && n <= des.BlockSize && n <= len(dst) {
		valid := true
		for i := len(dst) - n; i < len(dst); i++ {
			if dst[i] != byte(n) {
				valid = false
				break
			}
		}
		if valid {
			dst = dst[:len(dst)-n]
		}
	}
	dst = bytes.TrimRight(dst, "\x00")
	return string(dst), nil
}

// GetUsers returns sanitized device user accounts (ZERO passwords!).
// Primary: ONVIF Device.GetUsers (live-verified plaintext Username + UserLevel
// on TC-C130N & TC-C14XN). Fallback: GET /ISAPI/Security/users (with optional
// DES-ECB username decoding, never decoding/returning passwords).
func (c *Client) GetUsers(ctx context.Context) ([]DeviceUser, error) {
	if users, err := c.GetUsersONVIF(ctx); err == nil && len(users) > 0 {
		return users, nil
	}
	data, err := c.Do(ctx, http.MethodGet, "/ISAPI/Security/users", nil)
	if err != nil {
		return nil, err
	}
	access := xmlField(data, "access")
	var key []byte
	if access != "" {
		key = DeriveTiandyDESKey(access, c.pass, "")
	}
	type userXML struct {
		ID    string `xml:"id"`
		Name  string `xml:"userName"`
		Level string `xml:"userLevel"`
	}
	var parsed struct {
		Users []userXML `xml:"User"`
	}
	_ = xml.Unmarshal(data, &parsed)
	out := make([]DeviceUser, 0, len(parsed.Users))
	for i, u := range parsed.Users {
		name := strings.TrimSpace(u.Name)
		if key != nil && name != "" && isLikelyBase64Ciphertext(name) {
			if dec, derr := TiandyDESDecryptBase64(name, key); derr == nil && isPrintableASCII(dec) {
				name = dec
			}
		}
		level := strings.TrimSpace(u.Level)
		if key != nil && level != "" && isLikelyBase64Ciphertext(level) {
			if dec, derr := TiandyDESDecryptBase64(level, key); derr == nil && isPrintableASCII(dec) {
				level = dec
			}
		}
		if name == "" {
			continue
		}
		id := u.ID
		if id == "" {
			id = strconv.Itoa(i + 1)
		}
		if level == "" {
			if strings.EqualFold(name, "admin") {
				level = "Administrator"
			} else {
				level = "User"
			}
		}
		out = append(out, DeviceUser{ID: id, Name: name, Level: level})
	}
	return out, nil
}

// GetUsersONVIF calls ONVIF Device.GetUsers on /onvif/device.
func (c *Client) GetUsersONVIF(ctx context.Context) ([]DeviceUser, error) {
	const soapBody = `<tds:GetUsers xmlns:tds="http://www.onvif.org/ver10/device/wsdl"/>`
	data, err := c.DoONVIF(ctx, "/onvif/device", "http://www.onvif.org/ver10/device/wsdl/GetUsers", soapBody)
	if err != nil {
		return nil, err
	}
	var out []DeviceUser
	dec := xml.NewDecoder(bytes.NewReader(data))
	var cur *DeviceUser
	var curTag string
	id := 0
	for {
		tok, derr := dec.Token()
		if derr != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if strings.EqualFold(t.Name.Local, "User") {
				id++
				cur = &DeviceUser{ID: strconv.Itoa(id)}
			}
			curTag = t.Name.Local
		case xml.CharData:
			if cur == nil {
				continue
			}
			val := strings.TrimSpace(string(t))
			if val == "" {
				continue
			}
			switch strings.ToLower(curTag) {
			case "username":
				cur.Name = val
			case "userlevel":
				cur.Level = val
			}
		case xml.EndElement:
			if cur != nil && strings.EqualFold(t.Name.Local, "User") {
				if cur.Name != "" {
					out = append(out, *cur)
				}
				cur = nil
			}
			curTag = ""
		}
	}
	return out, nil
}

// ChangePassword updates a user's password via PUT /ISAPI/Security/users (with
// Tiandy DES-ECB Base64 credential fields) and falls back to ONVIF SetUser.
func (c *Client) ChangePassword(ctx context.Context, targetUser, newSecret string) error {
	if strings.TrimSpace(newSecret) == "" {
		return fmt.Errorf("tiandy: new password required: %w", ErrInvalidParam)
	}
	if strings.TrimSpace(targetUser) == "" {
		targetUser = c.user
	}
	if targetUser == "" {
		targetUser = "Admin"
	}
	accessSum := md5.Sum([]byte(ts()))
	access := hex.EncodeToString(accessSum[:])
	key := DeriveTiandyDESKey(access, c.pass, "")

	encUser, err := TiandyDESEncryptBase64(targetUser, key)
	if err != nil {
		return err
	}
	encSecret, err := TiandyDESEncryptBase64(newSecret, key)
	if err != nil {
		return err
	}
	encOld, err := TiandyDESEncryptBase64(c.pass, key)
	if err != nil {
		return err
	}

	body := fmt.Sprintf(
		`<?xml version="1.0" encoding="UTF-8"?>`+
			`<UserList><access>%s</access>`+
			`<User><id>1</id><userName>%s</userName><password>%s</password><oldPassword>%s</oldPassword><userLevel>Administrator</userLevel></User>`+
			`</UserList>`,
		access, encUser, encSecret, encOld,
	)
	_, err = c.Do(ctx, http.MethodPut, "/ISAPI/Security/users", []byte(body))
	if err == nil {
		return nil
	}
	if !isNotFoundOrUnsupported(err) {
		return err
	}
	return c.setUserONVIF(ctx, targetUser, newSecret, "Administrator")
}

// CreateUser creates a new user account via POST /ISAPI/Security/users with
// ONVIF CreateUsers fallback.
func (c *Client) CreateUser(ctx context.Context, username, newSecret, level string) error {
	username = strings.TrimSpace(username)
	if username == "" || newSecret == "" {
		return fmt.Errorf("tiandy: username and credential required: %w", ErrInvalidParam)
	}
	lvl := normalizeTiandyUserLevel(level)
	accessSum := md5.Sum([]byte(ts()))
	access := hex.EncodeToString(accessSum[:])
	key := DeriveTiandyDESKey(access, c.pass, "")
	encUser, err := TiandyDESEncryptBase64(username, key)
	if err != nil {
		return err
	}
	encSecret, err := TiandyDESEncryptBase64(newSecret, key)
	if err != nil {
		return err
	}
	body := fmt.Sprintf(
		`<?xml version="1.0" encoding="UTF-8"?>`+
			`<UserList><access>%s</access>`+
			`<User><userName>%s</userName><password>%s</password><userLevel>%s</userLevel></User>`+
			`</UserList>`,
		access, encUser, encSecret, xmlEscape(lvl),
	)
	_, err = c.Do(ctx, http.MethodPost, "/ISAPI/Security/users", []byte(body))
	if err == nil {
		return nil
	}
	if !isNotFoundOrUnsupported(err) {
		return err
	}
	soapBody := fmt.Sprintf(
		`<tds:CreateUsers xmlns:tds="http://www.onvif.org/ver10/device/wsdl" xmlns:tt="http://www.onvif.org/ver10/schema">`+
			`<tds:User><tt:Username>%s</tt:Username><tt:Password>%s</tt:Password><tt:UserLevel>%s</tt:UserLevel></tds:User>`+
			`</tds:CreateUsers>`,
		xmlEscape(username), xmlEscape(newSecret), xmlEscape(lvl),
	)
	_, oerr := c.DoONVIF(ctx, "/onvif/device", "http://www.onvif.org/ver10/device/wsdl/CreateUsers", soapBody)
	return oerr
}

// DeleteUser removes a non-admin user account via DELETE /ISAPI/Security/users/{id}
// with ONVIF DeleteUsers fallback. Refuses to delete "admin"/"Admin".
func (c *Client) DeleteUser(ctx context.Context, username string) error {
	username = strings.TrimSpace(username)
	if username == "" {
		return fmt.Errorf("tiandy: username required: %w", ErrInvalidParam)
	}
	if strings.EqualFold(username, "admin") {
		return fmt.Errorf("tiandy: cannot delete built-in Admin account: %w", ErrInvalidParam)
	}
	// Resolve numeric ID when available.
	targetID := username
	if users, err := c.GetUsers(ctx); err == nil {
		for _, u := range users {
			if strings.EqualFold(u.Name, username) && u.ID != "" {
				targetID = u.ID
				break
			}
		}
	}
	_, err := c.Do(ctx, http.MethodDelete, "/ISAPI/Security/users/"+targetID, nil)
	if err == nil {
		return nil
	}
	if !isNotFoundOrUnsupported(err) {
		return err
	}
	soapBody := fmt.Sprintf(
		`<tds:DeleteUsers xmlns:tds="http://www.onvif.org/ver10/device/wsdl"><tds:Username>%s</tds:Username></tds:DeleteUsers>`,
		xmlEscape(username),
	)
	_, oerr := c.DoONVIF(ctx, "/onvif/device", "http://www.onvif.org/ver10/device/wsdl/DeleteUsers", soapBody)
	return oerr
}

func (c *Client) setUserONVIF(ctx context.Context, username, newSecret, level string) error {
	soapBody := fmt.Sprintf(
		`<tds:SetUser xmlns:tds="http://www.onvif.org/ver10/device/wsdl" xmlns:tt="http://www.onvif.org/ver10/schema">`+
			`<tds:User><tt:Username>%s</tt:Username><tt:Password>%s</tt:Password><tt:UserLevel>%s</tt:UserLevel></tds:User>`+
			`</tds:SetUser>`,
		xmlEscape(username), xmlEscape(newSecret), xmlEscape(normalizeTiandyUserLevel(level)),
	)
	_, err := c.DoONVIF(ctx, "/onvif/device", "http://www.onvif.org/ver10/device/wsdl/SetUser", soapBody)
	return err
}

func normalizeTiandyUserLevel(level string) string {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "admin", "administrator":
		return "Administrator"
	case "operator":
		return "Operator"
	default:
		return "User"
	}
}

// ============================================================================
// Config Backup Export, Network-Preserving Safe Factory Restore & Reboot
// ============================================================================

// ConfigBackupResult carries sanitized metadata for an exported configuration
// backup (NEVER raw secret bytes).
type ConfigBackupResult struct {
	Format     string
	FileName   string
	SizeBytes  int
	SHA256     string
	Sections   []string
	ExportedAt time.Time
}

// ExportConfigBackup attempts native NVR binary backup export
// (PUT /CGI/UploadCheck + POST /CGI/System/S/configData/export/{ts}.box). When
// the device returns HTTP 400 / ErrUnsupported (as on TC-C130N IPCs), it
// synthesizes a sanitized multi-section JSON config bundle (ZERO passwords,
// tokens, or session IDs) and returns only its SizeBytes, SHA256, and sections.
func (c *Client) ExportConfigBackup(ctx context.Context) (ConfigBackupResult, error) {
	now := time.Now().UTC()
	tsName := now.Format("20060102_150405")
	fileName := fmt.Sprintf("tiandy_config_%s.box", tsName)

	// Step 1: Try native binary .box export (NVRs).
	if _, err := c.Do(ctx, http.MethodPut, "/CGI/UploadCheck", nil); err == nil {
		raw, _, status, eerr := c.DoRaw(ctx, http.MethodPost, "/CGI/System/S/configData/export/"+tsName+".box", nil, "")
		if eerr == nil && status == http.StatusOK && len(raw) > 0 && !bytes.Contains(bytes.ToLower(raw), []byte("<responsestatus")) {
			sum := sha256.Sum256(raw)
			return ConfigBackupResult{
				Format:     "tiandy-box",
				FileName:   fileName,
				SizeBytes:  len(raw),
				SHA256:     hex.EncodeToString(sum[:]),
				Sections:   []string{"tiandy-config-box"},
				ExportedAt: now,
			}, nil
		}
		if errors.Is(eerr, ErrAuthFailed) || errors.Is(eerr, ErrAccountLocked) || errors.Is(eerr, ErrAuthorityDenied) {
			return ConfigBackupResult{}, eerr
		}
	} else if errors.Is(err, ErrAuthFailed) || errors.Is(err, ErrAccountLocked) || errors.Is(err, ErrAuthorityDenied) {
		return ConfigBackupResult{}, err
	}

	// Step 2: IPC fallback — synthesize sanitized multi-section bundle (ZERO secrets).
	bundle := make(map[string]any)
	var sections []string

	if di, err := c.GetDeviceInfo(ctx); err == nil {
		bundle["deviceInfo"] = di
		sections = append(sections, "deviceInfo")
	} else if errors.Is(err, ErrAuthFailed) || errors.Is(err, ErrAccountLocked) {
		return ConfigBackupResult{}, err
	}
	if caps, err := c.GetAllCapabilities(ctx); err == nil && len(caps.Flags) > 0 {
		bundle["capabilities"] = caps.Flags
		sections = append(sections, "capabilities")
	}
	if sc, err := c.GetStreamingChannel(ctx, 1, 1); err == nil {
		sc.RawXML = ""
		bundle["streaming"] = sc
		sections = append(sections, "streaming")
	}
	if nics, err := c.GetNetworkInterfaces(ctx); err == nil && len(nics) > 0 {
		for i := range nics {
			nics[i].RawXML = ""
		}
		bundle["network"] = nics
		sections = append(sections, "network")
	}
	if ports, err := c.GetAdminAccesses(ctx); err == nil && len(ports) > 0 {
		bundle["ports"] = ports
		sections = append(sections, "ports")
	}
	if plats, _, err := c.GetPlatforms(ctx); err == nil && len(plats) > 0 {
		bundle["platform"] = plats
		sections = append(sections, "platform")
	}
	if tm, err := c.GetTime(ctx); err == nil {
		tm.RawXML = ""
		bundle["time"] = tm
		sections = append(sections, "time")
	}
	if ntp, err := c.GetNTP(ctx); err == nil {
		ntp.RawXML = ""
		bundle["ntp"] = ntp
		sections = append(sections, "ntp")
	}
	if ar, err := c.GetAutoReboot(ctx); err == nil {
		ar.RawXML = ""
		bundle["autoreboot"] = ar
		sections = append(sections, "autoreboot")
	}
	if ov, err := c.GetVideoOverlay(ctx, 1); err == nil {
		ov.RawXML = ""
		bundle["osd"] = ov
		sections = append(sections, "osd")
	}
	if pm, err := c.GetPrivacyMask(ctx, 1); err == nil {
		bundle["privacy"] = pm
		sections = append(sections, "privacy")
	}
	if md, err := c.GetMotionDetection(ctx, 1); err == nil {
		md.RawXML = ""
		bundle["motion"] = md
		sections = append(sections, "motion")
	}
	if excs, err := c.GetAllExceptionTriggers(ctx); err == nil && len(excs) > 0 {
		bundle["exceptions"] = excs
		sections = append(sections, "exceptions")
	}
	if pic, err := c.GetPictureBundle(ctx, 1); err == nil {
		bundle["picture"] = pic
		sections = append(sections, "picture")
	}

	if len(sections) == 0 {
		return ConfigBackupResult{}, fmt.Errorf("tiandy: config backup unavailable: %w", ErrUnsupported)
	}
	encoded, err := json.Marshal(bundle)
	if err != nil {
		return ConfigBackupResult{}, fmt.Errorf("tiandy: encode sanitized backup bundle: %w", err)
	}
	sum := sha256.Sum256(encoded)
	return ConfigBackupResult{
		Format:     "tiandy-sanitized-bundle",
		FileName:   fmt.Sprintf("tiandy_config_%s.json", tsName),
		SizeBytes:  len(encoded),
		SHA256:     hex.EncodeToString(sum[:]),
		Sections:   sections,
		ExportedAt: now,
	}, nil
}

// SafeFactoryResetBody is the exact live-verified Tiandy Default.xml payload
// that resets camera settings while explicitly preserving network configuration
// (<net>false</net>).
const SafeFactoryResetBody = `<?xml version="1.0" encoding="UTF-8"?><default><channel>true</channel><net>false</net><event>true</event><syscnf>true</syscnf><storage>true</storage><preview>true</preview></default>`

// RestoreConfigSafe performs a network-preserving factory reset via
// PUT /ISAPI/System/factoryReset/type/0 with <net>false</net>.
func (c *Client) RestoreConfigSafe(ctx context.Context) error {
	_, err := c.Do(ctx, http.MethodPut, "/ISAPI/System/factoryReset/type/0", []byte(SafeFactoryResetBody))
	return err
}

// Reboot triggers a remote reboot via PUT /ISAPI/System/reboot (falling back
// to PUT /CGI/System/reboot/type/1 on firmware variants). A transport reset
// right after transmitting the request is treated as success.
func (c *Client) Reboot(ctx context.Context) error {
	_, err := c.Do(ctx, http.MethodPut, "/ISAPI/System/reboot", nil)
	if err != nil && isNotFoundOrUnsupported(err) {
		_, err = c.Do(ctx, http.MethodPut, "/CGI/System/reboot/type/1", nil)
	}
	if err != nil {
		var netErr net.Error
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
			strings.Contains(err.Error(), "connection reset") ||
			(errors.As(err, &netErr) && !errors.Is(err, ErrAuthFailed)) {
			return nil
		}
		return err
	}
	return nil
}

// ============================================================================
// Tiandy Timezone / DST Helpers & XML Utilities
// ============================================================================

var tiandyTZOffsetRe = regexp.MustCompile(`(?i)^(?:CST|GMT|UTC|STD)\s*([+-]?)(\d{1,2})(?::(\d{2}))?(?::(\d{2}))?`)

// ParseTiandyTimeZone parses Tiandy's /ISAPI/System/time <timeZone> value:
//
//	CST+7:00:00
//	CST+7:00:00DST+01:00:00,M3.2.0/02:00:00,M11.1.0/02:00:00
//
// Note: Live audit on Vietnam (UTC+7) Tiandy IPCs confirmed Tiandy uses direct
// sign ("CST+7:00:00" = UTC+7 = +420 min).
func ParseTiandyTimeZone(raw string) (offsetMin int, dstEnabled bool, dstBiasMin int, beginRule, endRule string, ok bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, false, 0, "", "", false
	}
	basePart := s
	dstPart := ""
	if idx := strings.Index(strings.ToUpper(s), "DST"); idx >= 0 {
		basePart = s[:idx]
		dstPart = s[idx+3:]
		dstEnabled = true
	}
	if m := tiandyTZOffsetRe.FindStringSubmatch(basePart); len(m) >= 3 {
		sign := 1
		if m[1] == "-" {
			sign = -1
		}
		h, _ := strconv.Atoi(m[2])
		mn := 0
		if len(m) >= 4 && m[3] != "" {
			mn, _ = strconv.Atoi(m[3])
		}
		offsetMin = sign * (h*60 + mn)
		ok = true
	}
	if dstEnabled {
		dstBiasMin = 60
		parts := strings.Split(dstPart, ",")
		if len(parts) >= 1 {
			biasStr := strings.TrimSpace(parts[0])
			if biasStr != "" {
				if bm, bok := parseSignedHM(biasStr); bok && bm > 0 {
					dstBiasMin = bm
				}
			}
		}
		if len(parts) >= 3 {
			beginRule = strings.TrimSpace(parts[1])
			endRule = strings.TrimSpace(parts[2])
		}
	}
	return offsetMin, dstEnabled, dstBiasMin, beginRule, endRule, ok
}

// FormatTiandyTimeZone formats an offset (minutes from UTC) and optional DST
// rule into Tiandy's CST±H:MM:SS[DST+HH:MM:SS,M...,M...] format.
func FormatTiandyTimeZone(offsetMin int, dstEnabled bool, dstBiasMin int, beginRule, endRule string) string {
	sign := "+"
	absMin := offsetMin
	if absMin < 0 {
		sign = "-"
		absMin = -absMin
	}
	base := fmt.Sprintf("CST%s%d:%02d:00", sign, absMin/60, absMin%60)
	if !dstEnabled {
		return base
	}
	if dstBiasMin <= 0 {
		dstBiasMin = 60
	}
	if beginRule == "" {
		beginRule = "M3.2.0/02:00:00"
	}
	if endRule == "" {
		endRule = "M11.1.0/02:00:00"
	}
	return fmt.Sprintf("%sDST+%02d:%02d:00,%s,%s", base, dstBiasMin/60, dstBiasMin%60, beginRule, endRule)
}

func parseSignedHM(s string) (int, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, false
	}
	sign := 1
	if s[0] == '-' {
		sign = -1
		s = s[1:]
	} else if s[0] == '+' {
		s = s[1:]
	}
	parts := strings.Split(s, ":")
	h, err := strconv.Atoi(parts[0])
	if err != nil {
		return 0, false
	}
	m := 0
	if len(parts) >= 2 {
		m, _ = strconv.Atoi(parts[1])
	}
	return sign * (h*60 + m), true
}

func flattenXMLTags(data []byte) map[string]string {
	out := make(map[string]string)
	dec := xml.NewDecoder(bytes.NewReader(data))
	var stack []string
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			stack = append(stack, t.Name.Local)
		case xml.CharData:
			if len(stack) == 0 {
				continue
			}
			val := strings.TrimSpace(string(t))
			if val == "" {
				continue
			}
			leaf := stack[len(stack)-1]
			if _, exists := out[leaf]; !exists {
				out[leaf] = val
			}
			out[strings.ToLower(leaf)] = val
			if len(stack) >= 2 {
				parentLeaf := stack[len(stack)-2] + "." + leaf
				out[parentLeaf] = val
				out[strings.ToLower(parentLeaf)] = val
			}
		case xml.EndElement:
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		}
	}
	return out
}

func firstXMLTag(flags map[string]string, keys ...string) string {
	for _, k := range keys {
		if v := strings.TrimSpace(flags[k]); v != "" {
			return v
		}
		if v := strings.TrimSpace(flags[strings.ToLower(k)]); v != "" {
			return v
		}
	}
	return ""
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func parseIntLoose(s string) int {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	// Strip trailing units like "%" or "MB".
	var b strings.Builder
	for i, r := range s {
		if (r >= '0' && r <= '9') || (i == 0 && r == '-') {
			b.WriteRune(r)
		} else {
			break
		}
	}
	n, _ := strconv.Atoi(b.String())
	return n
}

func parseBoolLoose(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "true", "1", "yes", "on", "open", "enable", "enabled":
		return true
	default:
		return false
	}
}

func isLikelyBase64Ciphertext(s string) bool {
	if len(s) < 8 || len(s)%4 != 0 {
		return false
	}
	hasEqOrSpecial := strings.HasSuffix(s, "=") || strings.ContainsAny(s, "+/")
	if !hasEqOrSpecial {
		return false
	}
	raw, err := base64.StdEncoding.DecodeString(s)
	return err == nil && len(raw) >= 8 && len(raw)%des.BlockSize == 0
}

func isPrintableASCII(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r > 0x7E {
			return false
		}
	}
	return true
}
