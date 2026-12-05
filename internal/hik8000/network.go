package hik8000

import (
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"strings"
)

// Fixed wire payload sizes for Hikvision/EZVIZ Port 8000/8443 network & Wi-Fi
// binary commands (verified against HCNetSDK v6.1.9.4 + live EZVIZ CS-H6c).
const (
	NetCfgV30Size    = 0x1EC // 492 bytes (INTER_NETCFG_V30)
	NetCfgV50Size    = 0x320 // 800 bytes (INTER_NETCFG_V50)
	WiFiCfgSize      = 0xEC  // 236 bytes (_INTER_WIFI_CFG)
	APInfoListSize   = 0x418 // 1048 bytes (INTER_AP_INFO_LIST = 8 + 20*52)
	APInfoEntrySize  = 0x34  // 52 bytes (INTER_AP_INFO)
	APInfoMaxEntries = 20
	WiFiStatusSize   = 0x100 // 256 bytes (_INTER_WIFI_STATUS)
	RTSPCfgSize      = 0x3C  // 60 bytes (COM_GetRtspConfig)
)

// DHCP mode values for INTER_NETCFG_V30 / V50 byUseDhcp (@0x0D2).
const (
	DHCPDisabled uint8 = 0
	DHCPEnabled  uint8 = 1
	DHCPInvalid  uint8 = 0xFF
)

// Wi-Fi mode, security, cipher, key type, and status constants (HCNetSDK.h).
const (
	WiFiModeManaged uint32 = 0
	WiFiModeAdHoc   uint32 = 1

	WiFiSecurityOpen           uint32 = 0
	WiFiSecurityWEP            uint32 = 1
	WiFiSecurityWPAPSK         uint32 = 2
	WiFiSecurityWPAEnterprise  uint32 = 3
	WiFiSecurityWPA2PSK        uint32 = 4
	WiFiSecurityWPA2Enterprise uint32 = 5

	WiFiEncryptAES  uint8 = 0
	WiFiEncryptTKIP uint8 = 1

	WiFiKeyASCII uint8 = 0
	WiFiKeyHex   uint8 = 1

	WiFiStatusConnected   uint8 = 1
	WiFiStatusUnconnected uint8 = 2
	WiFiStatusConnecting  uint8 = 3
)

// parseStrictIPv4 validates that s is a strict dotted-decimal IPv4 address
// (rejecting empty strings, IPv6, and IPv4-mapped IPv6 literals like ::ffff:...).
func parseStrictIPv4(s string) (net.IP, error) {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" || strings.Contains(trimmed, ":") {
		return nil, fmt.Errorf("hik8000: invalid IPv4 address %q", s)
	}
	ip := net.ParseIP(trimmed)
	if ip == nil {
		return nil, fmt.Errorf("hik8000: invalid IPv4 address %q", s)
	}
	v4 := ip.To4()
	if v4 == nil {
		return nil, fmt.Errorf("hik8000: invalid IPv4 address %q", s)
	}
	return v4, nil
}

// ValidateIPv4 validates a strict dotted-decimal IPv4 address.
func ValidateIPv4(s string) error {
	_, err := parseStrictIPv4(s)
	return err
}

// ValidateIPv4Mask validates that s is a contiguous dotted-decimal IPv4 subnet
// mask (/1../31), rejecting 0.0.0.0, 255.255.255.255, and non-contiguous masks.
func ValidateIPv4Mask(s string) error {
	v4, err := parseStrictIPv4(s)
	if err != nil {
		return fmt.Errorf("hik8000: invalid IPv4 subnet mask %q", s)
	}
	ones, bits := net.IPMask(v4).Size()
	if bits != 32 || ones == 0 || ones == 32 {
		return fmt.Errorf("hik8000: invalid IPv4 subnet mask %q", s)
	}
	return nil
}

// decodeWireIPv4 decodes Hikvision's 4-byte reversed-octet IPv4 [D, C, B, A]
// into "A.B.C.D". Returns "" if all 4 bytes are zero.
func decodeWireIPv4(b []byte) string {
	if len(b) < 4 || (b[0]|b[1]|b[2]|b[3]) == 0 {
		return ""
	}
	return fmt.Sprintf("%d.%d.%d.%d", b[3], b[2], b[1], b[0])
}

// encodeWireIPv4 encodes dotted-decimal IPv4 "A.B.C.D" into Hikvision's 4-byte
// reversed-octet wire format [D, C, B, A]. An empty string writes 0.0.0.0;
// malformed IPv4 strings return an error without mutating dst.
func encodeWireIPv4(dst []byte, s string) error {
	if len(dst) < 4 {
		return fmt.Errorf("hik8000: IPv4 wire destination too short (%dB < 4B)", len(dst))
	}
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		dst[0], dst[1], dst[2], dst[3] = 0, 0, 0, 0
		return nil
	}
	v4, err := parseStrictIPv4(trimmed)
	if err != nil {
		return err
	}
	dst[0], dst[1], dst[2], dst[3] = v4[3], v4[2], v4[1], v4[0]
	return nil
}

// FormatMAC formats a 6-byte hardware address as lowercase colon-separated hex.
// Returns "" when all 6 bytes are zero.
func FormatMAC(mac [6]byte) string {
	if mac == ([6]byte{}) {
		return ""
	}
	return fmt.Sprintf("%02x:%02x:%02x:%02x:%02x:%02x",
		mac[0], mac[1], mac[2], mac[3], mac[4], mac[5])
}

func isAllZero(b []byte) bool {
	for _, v := range b {
		if v != 0 {
			return false
		}
	}
	return true
}

func isValidHexString(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

// EthernetV30 mirrors one 64-byte INTER_ETHERNET_V30 NIC block inside
// INTER_NETCFG_V30 / INTER_NETCFG_V50.
type EthernetV30 struct {
	IP             string
	Mask           string
	NetInterface   uint32 // 1=10M-HD .. 5=10/100M Auto, 6=1000M-FD
	DVRPort        uint16 // SDK command port (default 8000)
	MTU            uint16 // MTU (default 1500)
	MAC            [6]byte
	EthernetPortNo uint8
}

// NetCfgV30 mirrors INTER_NETCFG_V30 (0x00110000 / 0x00110001, 492 bytes).
// Raw retains the full 492-byte wire buffer so Read-Modify-Write preserves
// wDVRPort, wHttpPortNo, wMTU, MAC, NIC1, IPv6 slots, PPPoE credentials, and
// all reserved bytes verbatim.
type NetCfgV30 struct {
	NICs        [2]EthernetV30
	UseDHCP     uint8 // 0=Static, 1=DHCP, 0xFF=invalid
	IPv6Mode    uint8 // 0=RA, 1=Manual, 2=DHCPv6
	EnableDNS   uint8 // 0=default, 1=auto-DNS on, 2=off
	DNS1        string
	DNS2        string
	HTTPPort    uint16
	Gateway     string
	PPPoEEnable uint32 // read-only indicator from struPPPoE.dwPPPOE
	Raw         []byte // full 492-byte wire buffer for RMW (never log — contains PPPoE slot)
}

// String returns a redacted diagnostic summary (never exposes Raw/PPPoE bytes).
func (n *NetCfgV30) String() string {
	if n == nil {
		return "<nil>"
	}
	return fmt.Sprintf("NetCfgV30{nic0=%s/%s mac=%s dhcp=%d gw=%s dns=%s,%s dvrPort=%d httpPort=%d mtu=%d}",
		n.NICs[0].IP, n.NICs[0].Mask, FormatMAC(n.NICs[0].MAC), n.UseDHCP,
		n.Gateway, n.DNS1, n.DNS2, n.NICs[0].DVRPort, n.HTTPPort, n.NICs[0].MTU)
}

// NetCfgV50 mirrors INTER_NETCFG_V50 (0x00110002 / 0x00110003, 800 bytes).
// Bytes 0x004..0x1D3 are byte-for-byte identical to INTER_NETCFG_V30.
type NetCfgV50 struct {
	NICs           [2]EthernetV30
	UseDHCP        uint8 // 0=Static, 1=DHCP, 0xFF=invalid (identical to V30!)
	IPv6Mode       uint8
	EnableDNS      uint8
	DNS1           string
	DNS2           string
	HTTPPort       uint16
	Gateway        string
	PPPoEEnable    uint32
	AlarmHost2IP   string
	AlarmHost2Port uint16
	Raw            []byte // full 800-byte wire buffer for RMW (never log)
}

// String returns a redacted diagnostic summary (never exposes Raw/PPPoE bytes).
func (n *NetCfgV50) String() string {
	if n == nil {
		return "<nil>"
	}
	return fmt.Sprintf("NetCfgV50{nic0=%s/%s mac=%s dhcp=%d gw=%s dns=%s,%s dvrPort=%d httpPort=%d mtu=%d}",
		n.NICs[0].IP, n.NICs[0].Mask, FormatMAC(n.NICs[0].MAC), n.UseDHCP,
		n.Gateway, n.DNS1, n.DNS2, n.NICs[0].DVRPort, n.HTTPPort, n.NICs[0].MTU)
}

func parseEthernetV30(b []byte) EthernetV30 {
	var nic EthernetV30
	nic.IP = decodeWireIPv4(b[0x00:0x04])
	nic.Mask = decodeWireIPv4(b[0x18:0x1C])
	nic.NetInterface = binary.BigEndian.Uint32(b[0x30:0x34])
	nic.DVRPort = binary.BigEndian.Uint16(b[0x34:0x36])
	nic.MTU = binary.BigEndian.Uint16(b[0x36:0x38])
	copy(nic.MAC[:], b[0x38:0x3E])
	nic.EthernetPortNo = b[0x3E]
	return nic
}

func marshalEthernetV30(dst []byte, nic EthernetV30) error {
	if err := encodeWireIPv4(dst[0x00:0x04], nic.IP); err != nil {
		return fmt.Errorf("nic IP: %w", err)
	}
	if err := encodeWireIPv4(dst[0x18:0x1C], nic.Mask); err != nil {
		return fmt.Errorf("nic mask: %w", err)
	}
	if nic.NetInterface != 0 {
		binary.BigEndian.PutUint32(dst[0x30:0x34], nic.NetInterface)
	}
	if nic.DVRPort != 0 {
		binary.BigEndian.PutUint16(dst[0x34:0x36], nic.DVRPort)
	}
	if nic.MTU != 0 {
		binary.BigEndian.PutUint16(dst[0x36:0x38], nic.MTU)
	}
	if nic.MAC != ([6]byte{}) {
		copy(dst[0x38:0x3E], nic.MAC[:])
	}
	if nic.EthernetPortNo != 0 {
		dst[0x3E] = nic.EthernetPortNo
	}
	return nil
}

func parseNetCfgCommon(b []byte) (nics [2]EthernetV30, useDHCP, ipv6Mode, enableDNS uint8, dns1, dns2 string, httpPort uint16, gw string, pppoe uint32) {
	nics[0] = parseEthernetV30(b[0x004:0x044])
	nics[1] = parseEthernetV30(b[0x044:0x084])
	useDHCP = b[0x0D2]
	ipv6Mode = b[0x0D3]
	enableDNS = b[0x0D6]
	dns1 = decodeWireIPv4(b[0x0DC:0x0E0])
	dns2 = decodeWireIPv4(b[0x0F4:0x0F8])
	httpPort = binary.BigEndian.Uint16(b[0x14E:0x150])
	gw = decodeWireIPv4(b[0x16C:0x170])
	pppoe = binary.BigEndian.Uint32(b[0x184:0x188])
	return
}

func marshalNetCfgCommon(out []byte, nics [2]EthernetV30, useDHCP, ipv6Mode, enableDNS uint8, dns1, dns2 string, httpPort uint16, gw string) error {
	if err := marshalEthernetV30(out[0x004:0x044], nics[0]); err != nil {
		return fmt.Errorf("hik8000: nic0: %w", err)
	}
	if err := marshalEthernetV30(out[0x044:0x084], nics[1]); err != nil {
		return fmt.Errorf("hik8000: nic1: %w", err)
	}
	out[0x0D2] = useDHCP
	out[0x0D3] = ipv6Mode
	out[0x0D6] = enableDNS
	if err := encodeWireIPv4(out[0x0DC:0x0E0], dns1); err != nil {
		return fmt.Errorf("hik8000: DNS1: %w", err)
	}
	if err := encodeWireIPv4(out[0x0F4:0x0F8], dns2); err != nil {
		return fmt.Errorf("hik8000: DNS2: %w", err)
	}
	if httpPort != 0 {
		binary.BigEndian.PutUint16(out[0x14E:0x150], httpPort)
	}
	if err := encodeWireIPv4(out[0x16C:0x170], gw); err != nil {
		return fmt.Errorf("hik8000: gateway: %w", err)
	}
	return nil
}

func parseNetCfgV30(b []byte) (*NetCfgV30, error) {
	if len(b) < NetCfgV30Size {
		return nil, fmt.Errorf("hik8000: NETCFG_V30 payload too short (%dB < %dB)", len(b), NetCfgV30Size)
	}
	raw := make([]byte, NetCfgV30Size)
	copy(raw, b[:NetCfgV30Size])
	nics, dhcp, ipv6, enDNS, dns1, dns2, httpPort, gw, pppoe := parseNetCfgCommon(raw)
	return &NetCfgV30{
		NICs:        nics,
		UseDHCP:     dhcp,
		IPv6Mode:    ipv6,
		EnableDNS:   enDNS,
		DNS1:        dns1,
		DNS2:        dns2,
		HTTPPort:    httpPort,
		Gateway:     gw,
		PPPoEEnable: pppoe,
		Raw:         raw,
	}, nil
}

func marshalNetCfgV30(cfg *NetCfgV30) ([]byte, error) {
	if cfg == nil {
		return nil, fmt.Errorf("hik8000: SetNetCfgV30 nil config")
	}
	out := make([]byte, NetCfgV30Size)
	copy(out, cfg.Raw)
	binary.BigEndian.PutUint32(out[0x000:0x004], NetCfgV30Size)
	if err := marshalNetCfgCommon(out, cfg.NICs, cfg.UseDHCP, cfg.IPv6Mode, cfg.EnableDNS, cfg.DNS1, cfg.DNS2, cfg.HTTPPort, cfg.Gateway); err != nil {
		return nil, err
	}
	return out, nil
}

// GetNetCfgV30 reads INTER_NETCFG_V30 (0x00110000, 492 bytes).
func (c *Client) GetNetCfgV30(ctx context.Context) (*NetCfgV30, error) {
	rf, err := c.doCommand(ctx, CmdGetNetCfgV30, nil, cmdOptions{forceEncrypt: true})
	if err != nil {
		return nil, err
	}
	return parseNetCfgV30(rf.Payload)
}

// SetNetCfgV30 writes INTER_NETCFG_V30 (0x00110001, 492 bytes) using RMW from
// cfg.Raw and mandatory AES-128-ECB encryption when msgEncrypt is negotiated.
func (c *Client) SetNetCfgV30(ctx context.Context, cfg *NetCfgV30) error {
	body, err := marshalNetCfgV30(cfg)
	if err != nil {
		return err
	}
	_, err = c.doCommand(ctx, CmdSetNetCfgV30, body, cmdOptions{forceEncrypt: true})
	return err
}

func parseNetCfgV50(b []byte) (*NetCfgV50, error) {
	if len(b) < NetCfgV50Size {
		return nil, fmt.Errorf("hik8000: NETCFG_V50 payload too short (%dB < %dB)", len(b), NetCfgV50Size)
	}
	raw := make([]byte, NetCfgV50Size)
	copy(raw, b[:NetCfgV50Size])
	nics, dhcp, ipv6, enDNS, dns1, dns2, httpPort, gw, pppoe := parseNetCfgCommon(raw)
	return &NetCfgV50{
		NICs:           nics,
		UseDHCP:        dhcp,
		IPv6Mode:       ipv6,
		EnableDNS:      enDNS,
		DNS1:           dns1,
		DNS2:           dns2,
		HTTPPort:       httpPort,
		Gateway:        gw,
		PPPoEEnable:    pppoe,
		AlarmHost2IP:   decodeWireIPv4(raw[0x1D4:0x1D8]),
		AlarmHost2Port: binary.BigEndian.Uint16(raw[0x1EC:0x1EE]),
		Raw:            raw,
	}, nil
}

func marshalNetCfgV50(cfg *NetCfgV50) ([]byte, error) {
	if cfg == nil {
		return nil, fmt.Errorf("hik8000: SetNetCfgV50 nil config")
	}
	out := make([]byte, NetCfgV50Size)
	copy(out, cfg.Raw)
	binary.BigEndian.PutUint32(out[0x000:0x004], NetCfgV50Size)
	if err := marshalNetCfgCommon(out, cfg.NICs, cfg.UseDHCP, cfg.IPv6Mode, cfg.EnableDNS, cfg.DNS1, cfg.DNS2, cfg.HTTPPort, cfg.Gateway); err != nil {
		return nil, err
	}
	if err := encodeWireIPv4(out[0x1D4:0x1D8], cfg.AlarmHost2IP); err != nil {
		return nil, fmt.Errorf("hik8000: alarmHost2 IP: %w", err)
	}
	if cfg.AlarmHost2Port != 0 {
		binary.BigEndian.PutUint16(out[0x1EC:0x1EE], cfg.AlarmHost2Port)
	}
	return out, nil
}

// GetNetCfgV50 reads INTER_NETCFG_V50 (0x00110002, 800 bytes).
func (c *Client) GetNetCfgV50(ctx context.Context) (*NetCfgV50, error) {
	rf, err := c.doCommand(ctx, CmdGetNetCfgV50, nil, cmdOptions{forceEncrypt: true})
	if err != nil {
		return nil, err
	}
	return parseNetCfgV50(rf.Payload)
}

// SetNetCfgV50 writes INTER_NETCFG_V50 (0x00110003, 800 bytes) using RMW from
// cfg.Raw and mandatory AES-128-ECB encryption when msgEncrypt is negotiated.
func (c *Client) SetNetCfgV50(ctx context.Context, cfg *NetCfgV50) error {
	body, err := marshalNetCfgV50(cfg)
	if err != nil {
		return err
	}
	_, err = c.doCommand(ctx, CmdSetNetCfgV50, body, cmdOptions{forceEncrypt: true})
	return err
}

// WiFiCfg mirrors _INTER_WIFI_CFG (0x00020141 / 0x00020142, 236 bytes).
//
// Security invariant: GetWiFiCfg never populates Key (only sets HasKey=true
// while retaining Raw for RMW), and SetWiFiCfg never logs or echoes Key in
// any error message.
type WiFiCfg struct {
	IP          string
	Mask        string
	MAC         [6]byte
	CloseWiFi   bool // wire 0x12: false(0)=enabled, true(1)=disabled/closed
	EnableDHCP  bool // wire 0x14: uint32 BE
	AutoDNS     bool // wire 0x18: uint32 BE
	DNS1        string
	DNS2        string
	Gateway     string
	SSID        string // max 32 bytes
	Mode        uint32 // 0=Managed/Infrastructure, 1=Ad-hoc
	Security    uint32 // 0=Open, 1=WEP, 2=WPA-PSK, 3=WPA-Ent, 4=WPA2-PSK, 5=WPA2-Ent
	EncryptType uint8  // 0=AES, 1=TKIP (for WPA/WPA2)
	KeyType     uint8  // 0=ASCII (sKeyInfo), 1=Hex (sNewKeyInfo)
	Key         string // Write-only passphrase/key; NEVER populated by GetWiFiCfg or logged
	HasKey      bool   // True when device returned non-empty key material in Raw[0x58:0xEC]
	WEPAuth     uint32 // WEP: 0=Open, 1=Shared
	WEPKeyLen   uint32 // WEP: 0=64-bit, 1=128-bit, 2=152-bit
	WEPKeyType  uint32 // WEP: 0=Hex, 1=ASCII
	WEPActive   uint32 // WEP: active slot 0..3
	Raw         []byte // full 236-byte wire buffer for RMW (never log)
}

// String returns a redacted diagnostic summary (never exposes Key or Raw).
func (w *WiFiCfg) String() string {
	if w == nil {
		return "<nil>"
	}
	return fmt.Sprintf("WiFiCfg{ssid=%q close=%v ip=%s mac=%s dhcp=%v sec=%d enc=%d hasKey=%v}",
		w.SSID, w.CloseWiFi, w.IP, FormatMAC(w.MAC), w.EnableDHCP, w.Security, w.EncryptType, w.HasKey)
}

func parseWiFiCfg(b []byte) (*WiFiCfg, error) {
	if len(b) < WiFiCfgSize {
		return nil, fmt.Errorf("hik8000: WIFI_CFG payload too short (%dB < %dB)", len(b), WiFiCfgSize)
	}
	raw := make([]byte, WiFiCfgSize)
	copy(raw, b[:WiFiCfgSize])

	cfg := &WiFiCfg{
		IP:         decodeWireIPv4(raw[0x04:0x08]),
		Mask:       decodeWireIPv4(raw[0x08:0x0C]),
		CloseWiFi:  raw[0x12] != 0,
		EnableDHCP: binary.BigEndian.Uint32(raw[0x14:0x18]) != 0,
		AutoDNS:    binary.BigEndian.Uint32(raw[0x18:0x1C]) != 0,
		DNS1:       decodeWireIPv4(raw[0x1C:0x20]),
		DNS2:       decodeWireIPv4(raw[0x20:0x24]),
		Gateway:    decodeWireIPv4(raw[0x24:0x28]),
		SSID:       string(trimAtNUL(raw[0x30:0x50])),
		Mode:       binary.BigEndian.Uint32(raw[0x50:0x54]),
		Security:   binary.BigEndian.Uint32(raw[0x54:0x58]),
		Raw:        raw,
	}
	copy(cfg.MAC[:], raw[0x0C:0x12])

	switch cfg.Security {
	case WiFiSecurityWPAPSK, WiFiSecurityWPA2PSK:
		keyLen := binary.BigEndian.Uint32(raw[0x58:0x5C])
		cfg.EncryptType = raw[0x9B]
		cfg.KeyType = raw[0xE0]
		cfg.HasKey = keyLen > 0 || len(trimAtNUL(raw[0x5C:0x9B])) > 0 || len(trimAtNUL(raw[0x9C:0xE0])) > 0
	case WiFiSecurityWEP:
		cfg.WEPAuth = binary.BigEndian.Uint32(raw[0x58:0x5C])
		cfg.WEPKeyLen = binary.BigEndian.Uint32(raw[0x5C:0x60])
		cfg.WEPKeyType = binary.BigEndian.Uint32(raw[0x60:0x64])
		cfg.WEPActive = binary.BigEndian.Uint32(raw[0x64:0x68])
		slot := 0x68 + int(cfg.WEPActive&3)*33
		cfg.HasKey = len(trimAtNUL(raw[slot:slot+33])) > 0
	case WiFiSecurityWPAEnterprise, WiFiSecurityWPA2Enterprise:
		cfg.EncryptType = raw[0x58]
		cfg.HasKey = !isAllZero(raw[0x58:0xEC])
	}
	return cfg, nil
}

func marshalWiFiCfg(cfg *WiFiCfg) ([]byte, error) {
	if cfg == nil {
		return nil, fmt.Errorf("hik8000: SetWiFiCfg nil config")
	}
	if len(cfg.SSID) > 32 {
		return nil, fmt.Errorf("hik8000: Wi-Fi SSID length %d exceeds 32 bytes", len(cfg.SSID))
	}
	if !cfg.CloseWiFi && strings.TrimSpace(cfg.SSID) == "" {
		return nil, fmt.Errorf("hik8000: Wi-Fi SSID is required")
	}

	out := make([]byte, WiFiCfgSize)
	hasRaw := len(cfg.Raw) >= WiFiCfgSize
	if hasRaw {
		copy(out, cfg.Raw[:WiFiCfgSize])
	}
	binary.BigEndian.PutUint32(out[0x00:0x04], WiFiCfgSize)

	if err := encodeWireIPv4(out[0x04:0x08], cfg.IP); err != nil {
		return nil, fmt.Errorf("hik8000: Wi-Fi IP: %w", err)
	}
	if err := encodeWireIPv4(out[0x08:0x0C], cfg.Mask); err != nil {
		return nil, fmt.Errorf("hik8000: Wi-Fi mask: %w", err)
	}
	if cfg.MAC != ([6]byte{}) {
		copy(out[0x0C:0x12], cfg.MAC[:])
	}
	if cfg.CloseWiFi {
		out[0x12] = 1
	} else {
		out[0x12] = 0
	}
	if cfg.EnableDHCP {
		binary.BigEndian.PutUint32(out[0x14:0x18], 1)
	} else {
		binary.BigEndian.PutUint32(out[0x14:0x18], 0)
	}
	if cfg.AutoDNS {
		binary.BigEndian.PutUint32(out[0x18:0x1C], 1)
	} else {
		binary.BigEndian.PutUint32(out[0x18:0x1C], 0)
	}
	if err := encodeWireIPv4(out[0x1C:0x20], cfg.DNS1); err != nil {
		return nil, fmt.Errorf("hik8000: Wi-Fi DNS1: %w", err)
	}
	if err := encodeWireIPv4(out[0x20:0x24], cfg.DNS2); err != nil {
		return nil, fmt.Errorf("hik8000: Wi-Fi DNS2: %w", err)
	}
	if err := encodeWireIPv4(out[0x24:0x28], cfg.Gateway); err != nil {
		return nil, fmt.Errorf("hik8000: Wi-Fi gateway: %w", err)
	}

	var oldSec uint32
	if hasRaw {
		oldSec = binary.BigEndian.Uint32(cfg.Raw[0x54:0x58])
	}

	clear(out[0x30:0x50])
	copy(out[0x30:0x50], []byte(cfg.SSID))
	binary.BigEndian.PutUint32(out[0x50:0x54], cfg.Mode)
	binary.BigEndian.PutUint32(out[0x54:0x58], cfg.Security)

	switch cfg.Security {
	case WiFiSecurityOpen:
		clear(out[0x58:0xEC])

	case WiFiSecurityWPAPSK, WiFiSecurityWPA2PSK:
		if cfg.Key != "" {
			clear(out[0x58:0xEC])
			if cfg.KeyType == WiFiKeyHex {
				if len(cfg.Key) != 64 || !isValidHexString(cfg.Key) {
					return nil, fmt.Errorf("hik8000: WPA/WPA2-PSK hex key must be 64 hex characters")
				}
				binary.BigEndian.PutUint32(out[0x58:0x5C], 64)
				copy(out[0x9C:0xE0], []byte(cfg.Key))
				out[0x9B] = cfg.EncryptType
				out[0xE0] = WiFiKeyHex
			} else {
				if len(cfg.Key) < 8 || len(cfg.Key) > 63 {
					return nil, fmt.Errorf("hik8000: WPA/WPA2-PSK passphrase length %d out of range [8, 63]", len(cfg.Key))
				}
				binary.BigEndian.PutUint32(out[0x58:0x5C], uint32(len(cfg.Key)))
				copy(out[0x5C:0x9B], []byte(cfg.Key))
				out[0x9B] = cfg.EncryptType
				out[0xE0] = WiFiKeyASCII
			}
		} else {
			// Empty Key on SetWiFiCfg: preserve existing PSK bytes from Raw
			// when available (e.g. UI "để trống = giữ nguyên"); otherwise fail
			// unless Wi-Fi is being disabled.
			rawHasPSK := hasRaw &&
				(oldSec == WiFiSecurityWPAPSK || oldSec == WiFiSecurityWPA2PSK) &&
				(binary.BigEndian.Uint32(cfg.Raw[0x58:0x5C]) > 0 ||
					len(trimAtNUL(cfg.Raw[0x5C:0x9B])) > 0 ||
					len(trimAtNUL(cfg.Raw[0x9C:0xE0])) > 0)
			if rawHasPSK {
				out[0x9B] = cfg.EncryptType
			} else if !cfg.CloseWiFi {
				return nil, fmt.Errorf("hik8000: WPA/WPA2-PSK requires a passphrase (8..63 bytes)")
			}
		}

	case WiFiSecurityWEP:
		if cfg.Key != "" {
			if len(cfg.Key) > 32 {
				return nil, fmt.Errorf("hik8000: WEP key length %d exceeds 32 bytes", len(cfg.Key))
			}
			clear(out[0x58:0xEC])
			active := cfg.WEPActive & 3
			binary.BigEndian.PutUint32(out[0x58:0x5C], cfg.WEPAuth)
			binary.BigEndian.PutUint32(out[0x5C:0x60], cfg.WEPKeyLen)
			binary.BigEndian.PutUint32(out[0x60:0x64], cfg.WEPKeyType)
			binary.BigEndian.PutUint32(out[0x64:0x68], active)
			slot := 0x68 + int(active)*33
			copy(out[slot:slot+33], []byte(cfg.Key))
		} else {
			rawHasWEP := hasRaw && oldSec == WiFiSecurityWEP
			if !rawHasWEP && !cfg.CloseWiFi {
				return nil, fmt.Errorf("hik8000: WEP security requires a key")
			}
		}

	case WiFiSecurityWPAEnterprise, WiFiSecurityWPA2Enterprise:
		// Preserve Raw[0x58:0xEC] verbatim.

	default:
		return nil, fmt.Errorf("hik8000: unsupported Wi-Fi security mode %d", cfg.Security)
	}

	return out, nil
}

// GetWiFiCfg reads _INTER_WIFI_CFG (0x00020141, 236 bytes).
// Never exposes plaintext PSK in WiFiCfg.Key (use HasKey / Raw for RMW).
func (c *Client) GetWiFiCfg(ctx context.Context) (*WiFiCfg, error) {
	rf, err := c.doCommand(ctx, CmdGetWiFiCfg, nil, cmdOptions{forceEncrypt: true})
	if err != nil {
		return nil, err
	}
	return parseWiFiCfg(rf.Payload)
}

// SetWiFiCfg writes _INTER_WIFI_CFG (0x00020142, 236 bytes) using RMW from
// cfg.Raw and mandatory AES-128-ECB encryption when msgEncrypt is negotiated.
// Never logs or echoes Wi-Fi passphrases in errors.
func (c *Client) SetWiFiCfg(ctx context.Context, cfg *WiFiCfg) error {
	body, err := marshalWiFiCfg(cfg)
	if err != nil {
		return err
	}
	_, err = c.doCommand(ctx, CmdSetWiFiCfg, body, cmdOptions{forceEncrypt: true})
	return err
}

// WiFiAPInfo describes one access point returned by GET_AP_INFO_LIST (0x00020140).
type WiFiAPInfo struct {
	SSID           string
	Mode           uint32 // 0=Managed, 1=Ad-hoc
	Security       uint32 // 0=Open, 1=WEP, 2=WPA-PSK, 3=WPA-Ent, 4=WPA2-PSK, 5=WPA2-Ent
	Channel        uint32
	SignalStrength uint32 // 0..100
	Speed          uint32
}

func parseAPInfoList(b []byte) ([]WiFiAPInfo, error) {
	if len(b) < 8 {
		return nil, fmt.Errorf("hik8000: AP_INFO_LIST payload too short (%dB < 8B)", len(b))
	}
	rawCount := binary.BigEndian.Uint32(b[0x04:0x08])
	avail := uint32((len(b) - 8) / APInfoEntrySize)
	if rawCount > avail {
		rawCount = avail
	}
	if rawCount > APInfoMaxEntries {
		rawCount = APInfoMaxEntries
	}
	count := int(rawCount)
	aps := make([]WiFiAPInfo, 0, count)
	for i := 0; i < count; i++ {
		off := 8 + i*APInfoEntrySize
		e := b[off : off+APInfoEntrySize]
		aps = append(aps, WiFiAPInfo{
			SSID:           string(trimAtNUL(e[0x00:0x20])),
			Mode:           binary.BigEndian.Uint32(e[0x20:0x24]),
			Security:       binary.BigEndian.Uint32(e[0x24:0x28]),
			Channel:        binary.BigEndian.Uint32(e[0x28:0x2C]),
			SignalStrength: binary.BigEndian.Uint32(e[0x2C:0x30]),
			Speed:          binary.BigEndian.Uint32(e[0x30:0x34]),
		})
	}
	return aps, nil
}

// GetAPInfoList performs a live Wi-Fi access point scan via 0x00020140 (1048B).
func (c *Client) GetAPInfoList(ctx context.Context) ([]WiFiAPInfo, error) {
	rf, err := c.doCommand(ctx, CmdGetAPInfoList, nil, cmdOptions{})
	if err != nil {
		return nil, err
	}
	return parseAPInfoList(rf.Payload)
}

// WiFiStatus mirrors _INTER_WIFI_STATUS (0x00020145, 256 bytes).
type WiFiStatus struct {
	CurStatus uint8  // 1=Connected, 2=Unconnected, 3=Connecting
	ErrorCode uint32 // when Unconnected: 1=auth error, 2=router nonexistent, 3=unknown
}

func parseWiFiStatus(b []byte) (*WiFiStatus, error) {
	if len(b) < WiFiStatusSize {
		return nil, fmt.Errorf("hik8000: WIFI_STATUS payload too short (%dB < %dB)", len(b), WiFiStatusSize)
	}
	// Accept BOTH standard BE32(256) [00 00 01 00] AND EZVIZ BE16(256)+0000 [01 00 00 00]
	// per libHCGeneralCfgMgr.so g_fConWIFIStatus.
	sizeBE32 := binary.BigEndian.Uint32(b[0x00:0x04])
	sizeBE16 := binary.BigEndian.Uint16(b[0x00:0x02])
	if sizeBE32 != WiFiStatusSize && !(sizeBE16 == WiFiStatusSize && b[0x02] == 0 && b[0x03] == 0) {
		return nil, fmt.Errorf("hik8000: WIFI_STATUS unexpected dwSize header %x", b[0x00:0x04])
	}
	return &WiFiStatus{
		CurStatus: b[0x04],
		ErrorCode: binary.BigEndian.Uint32(b[0x08:0x0C]),
	}, nil
}

// GetWiFiStatus reads live Wi-Fi link status via 0x00020145 (bUseChannel=1, BE32(ch)).
func (c *Client) GetWiFiStatus(ctx context.Context, channel int) (*WiFiStatus, error) {
	if channel < 0 {
		return nil, fmt.Errorf("hik8000: GetWiFiStatus invalid channel %d", channel)
	}
	var req [4]byte
	binary.BigEndian.PutUint32(req[:], uint32(channel))
	rf, err := c.doCommand(ctx, CmdGetWiFiStatus, req[:], cmdOptions{})
	if err != nil {
		return nil, err
	}
	return parseWiFiStatus(rf.Payload)
}

// RTSPCfg mirrors COM_GetRtspConfig (0x00020C02, 60 bytes).
type RTSPCfg struct {
	Port      uint16
	RTSPSPort uint16
	Raw       []byte
}

func parseRTSPCfg(b []byte) (*RTSPCfg, error) {
	if len(b) < RTSPCfgSize {
		return nil, fmt.Errorf("hik8000: RTSP_CFG payload too short (%dB < %dB)", len(b), RTSPCfgSize)
	}
	raw := make([]byte, RTSPCfgSize)
	copy(raw, b[:RTSPCfgSize])
	return &RTSPCfg{
		Port:      binary.BigEndian.Uint16(raw[0x04:0x06]),
		RTSPSPort: binary.BigEndian.Uint16(raw[0x2E:0x30]),
		Raw:       raw,
	}, nil
}

// GetRTSPCfg reads RTSP/RTSPS port configuration via 0x00020C02 (60 bytes).
func (c *Client) GetRTSPCfg(ctx context.Context) (*RTSPCfg, error) {
	rf, err := c.doCommand(ctx, CmdGetRTSPCfg, nil, cmdOptions{})
	if err != nil {
		return nil, err
	}
	return parseRTSPCfg(rf.Payload)
}
