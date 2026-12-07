package hik8000

import (
	"context"
	"encoding/binary"
	"fmt"
	"strings"
)

// Wire command opcodes for Phase D (Cloud Access, UPnP/NAT, Timezone/DST,
// Security Hardening, and Exception Linkages), verified against HCNetSDK v6.1.9.4
// (libHCGeneralCfgMgr.so & libHCCoreDevCfg.so:DetermineEncryptEnableFlag).
//
// CmdGetRTSPCfg (0x020C02), CmdSetRTSPCfg (0x020C03), CmdGetNetCfgV30 (0x110000),
// and CmdSetNetCfgV30 (0x110001) are defined in frame.go.
const (
	CmdGetEzvizAccessCfg  uint32 = 0x00113420 // NET_DVR_GET_EZVIZ_ACCESS_CFG (516B BE16, ch=1, forceEncrypt=true)
	CmdSetEzvizAccessCfg  uint32 = 0x00113421 // NET_DVR_SET_EZVIZ_ACCESS_CFG (BE32(ch)+516B BE16, forceEncrypt=true)
	CmdGetNATCfg          uint32 = 0x0011610B // NET_DVR_GET_NAT_CFG (240B BE32, ch=0, forceEncrypt=false)
	CmdSetNATCfg          uint32 = 0x0011610C // NET_DVR_SET_NAT_CFG (240B BE32, ch=0, forceEncrypt=false)
	CmdGetZoneAndDST      uint32 = 0x00090009 // NET_DVR_GET_ZONEANDDST (68B BE32, ch=0, forceEncrypt=false)
	CmdSetZoneAndDST      uint32 = 0x0009000A // NET_DVR_SET_ZONEANDDST (68B BE32, ch=0, forceEncrypt=false)
	CmdGetSecurityCfg     uint32 = 0x0002000B // NET_DVR_GET_SECURITY_CFG (40B BE16, ch=1 required, forceEncrypt=false)
	CmdSetSecurityCfg     uint32 = 0x0002000C // NET_DVR_SET_SECURITY_CFG (BE32(ch)+40B BE16, forceEncrypt=false)
	CmdGetExceptionCfgV30 uint32 = 0x00110120 // NET_DVR_GET_EXCEPTIONCFG_V30 (644B BE32, ch=0, forceEncrypt=false)
	CmdSetExceptionCfgV30 uint32 = 0x00110121 // NET_DVR_SET_EXCEPTIONCFG_V30 (644B BE32, ch=0, forceEncrypt=false)
)

// Fixed wire payload sizes for Phase D binary config structures.
const (
	EzvizAccessCfgSize  = 0x204 // 516 bytes (INTER_EZVIZ_ACCESS_CFG, BE16 wSize header)
	NATCfgSize          = 0xF0  // 240 bytes (INTER_NAT_CFG, BE32 dwSize header)
	ZoneAndDSTCfgSize   = 0x44  // 68 bytes  (INTER_ZONEANDDST, BE32 dwSize header)
	SecurityCfgSize     = 0x28  // 40 bytes  (INTER_SECURITY_CFG, BE16 wSize header)
	ExceptionCfgV30Size = 0x284 // 644 bytes (INTER_EXCEPTION_V30 = 4 + 32*20, BE32 dwSize header)
)

// EZVIZ / Hik-Connect cloud access constants (HCNetSDK.h NET_DVR_EZVIZ_ACCESS_CFG).
const (
	EzvizStatusReserved uint8 = 0 // Reserved / Offline
	EzvizStatusOnline   uint8 = 1 // Online
	EzvizStatusOffline  uint8 = 2 // Offline

	EzvizRedirectRetain uint8 = 0
	EzvizRedirectYes    uint8 = 1
	EzvizRedirectNo     uint8 = 2

	EzvizNetModeReserved  uint8 = 0
	EzvizNetModeAuto      uint8 = 1
	EzvizNetModeWiredPrio uint8 = 2
	EzvizNetModeWired     uint8 = 3
	EzvizNetModeWireless  uint8 = 4

	ezvizDomainOffset    = 0x07
	ezvizDomainMaxLen    = 64 // MAX_DOMAIN_NAME (0x07..0x46)
	ezvizExtMarkerOffset = 0x47
	ezvizVerifOffset     = 0x48
	ezvizVerifMaxLen     = 32 // NET_SDK_MAX_VERIFICATION_CODE_LEN (0x48..0x67)
)

// NAT / UPnP constants (HCNetSDK.h NET_DVR_NAT_CFG).
const (
	NATTypeManual uint8 = 0
	NATTypeAuto   uint8 = 1

	natFriendNameOffset = 0x50
	natFriendNameMaxLen = 64

	netMinMTU uint16 = 500
	netMaxMTU uint16 = 9676
)

// Device security configuration constants (HCNetSDK.h NET_DVR_SECURITY_CFG).
const (
	SecurityCommuCompat   uint8 = 0 // Compatibility mode
	SecurityCommuSecurity uint8 = 1 // Security mode

	SecurityWebAuthDigest      uint8 = 0 // Digest
	SecurityWebAuthBasic       uint8 = 1 // Basic
	SecurityWebAuthDigestBasic uint8 = 2 // Digest/Basic

	SecurityRTSPAuthDisable     uint8 = 0 // Disabled
	SecurityRTSPAuthBasic       uint8 = 1 // Basic
	SecurityRTSPAuthDigest      uint8 = 2 // Digest
	SecurityRTSPAuthDigestBasic uint8 = 3 // Digest/Basic
)

// ExceptionCfgV30 slot indices and linkage bitflags (HCNetSDK.h NET_DVR_EXCEPTION_V30,
// verified against QtDemo exceptionparams.cpp:22 and libHCGeneralCfgMgr.so:g_fConV30ExceptionStru).
const (
	ExceptionMaxSlots   = 32 // MAX_EXCEPTIONNUM_V30
	exceptionEntrySize  = 20 // 4B BE32 dwHandleType + 12B bit-packed alarm outs + 4B reserved
	exceptionAlarmBytes = 12 // 96 alarm outputs bit-packed LSB-first
	ExceptionMaxAlarms  = 96 // MAX_ALARMOUT_V30

	ExceptionSlotDiskFull      = 0 // HDD / SD card full
	ExceptionSlotDiskError     = 1 // HDD / SD card error
	ExceptionSlotNICBroken     = 2 // Network link broken
	ExceptionSlotIPConflict    = 3 // IP address conflict
	ExceptionSlotIllegalAccess = 4 // Illegal access

	ExceptionHandleNone           uint32 = 0x0000 // No response
	ExceptionHandleMonitorWarning uint32 = 0x0001 // Alarm on monitor
	ExceptionHandleAudioWarning   uint32 = 0x0002 // Audio alarm
	ExceptionHandleNotifyCenter   uint32 = 0x0004 // Upload / notify surveillance center
	ExceptionHandleAlarmOut       uint32 = 0x0008 // Trigger alarm output
	ExceptionHandleEmail          uint32 = 0x0010 // Capture JPEG and email
	ExceptionHandleWirelessAlarm  uint32 = 0x0020 // Wireless voice & light alarm
	ExceptionHandleEMap           uint32 = 0x0040 // Trigger e-map
	ExceptionHandleUploadFTP      uint32 = 0x0200 // Capture JPEG and upload to FTP
)

// parseBE16SizeHeader decodes Hikvision's compact BE16 wire header used by
// INTER_EZVIZ_ACCESS_CFG and INTER_SECURITY_CFG (libHCGeneralCfgMgr.so:
// HPR_Ntohs(b[0:2]) + b[3]*0xFFFF), accepting standard BE32(expected) as fallback.
func validateBE16SizeHeader(b []byte, expected uint32, name string) error {
	size16 := uint32(binary.BigEndian.Uint16(b[0:2])) + uint32(b[3])*0xFFFF
	size32 := binary.BigEndian.Uint32(b[0:4])
	if size16 >= expected || size32 == expected {
		return nil
	}
	return fmt.Errorf("hik8000: %s unexpected size header %x (want BE16 %04x 0000)", name, b[0:4], expected)
}

// ============================================================================
// 1. EZVIZ / Hik-Connect Cloud Access (0x00113420 / 0x00113421, 516B BE16)
// ============================================================================

// EzvizAccessCfg mirrors INTER_EZVIZ_ACCESS_CFG (0x00113420 / 0x00113421, 516B = 0x204).
//
// Verified wire layout (libHCGeneralCfgMgr.so:ConvertEZVIZAccessCfg & ConfigIPCParam):
//
//	0x00..0x01: BE16 wSize = 0x0204 (CRITICAL: BE16, NOT BE32!)
//	0x02..0x03: 0x00, 0x00
//	0x04:       byEnable (0=disabled, 1=enabled)
//	0x05:       byDeviceStatus (0=Reserved/Offline, 1=Online, 2=Offline)
//	0x06:       byAllowRedirect (0=Retain, 1=Yes, 2=No)
//	0x07..0x46: byDomainName[64]
//	0x47:       byRes1 (SDK ConvertEZVIZAccessCfg writes 0xFF on SET)
//	0x48..0x67: byVerificationCode[32] (SENSITIVE — NEVER exposed in fields/logs)
//	0x68:       byNetMode (0=Reserved, 1=Auto, 2=WiredPrio, 3=Wired, 4=Wireless)
//	0x69:       byOfflineStatus (read-only: 0=Reserved, 1=InvalidVerifCode)
//	0x6A:       byEnableTiming (0=disabled, 1=enabled)
//	0x6B:       byRes2
//	0x6C..0xAB: byOperateCode[64] (SENSITIVE — preserved via Raw only)
//	0xAC..0x203: byRes[344]
//
// Security invariant: GetEzvizAccessCfg NEVER populates SetVerifCode; it only
// reports HasVerifCode while retaining Raw for lossless RMW. String() redacts
// all secret fields and Raw bytes.
type EzvizAccessCfg struct {
	Enabled       bool   `json:"enabled"`
	DevStatus     uint8  `json:"dev_status"`
	AllowRedirect uint8  `json:"allow_redirect"`
	Domain        string `json:"domain"`
	NetMode       uint8  `json:"net_mode"`
	OfflineStatus uint8  `json:"offline_status"`
	EnableTiming  bool   `json:"enable_timing"`
	HasVerifCode  bool   `json:"has_verif_code"`
	SetVerifCode  string `json:"-"` // Write-only; NEVER populated on GET or serialized to JSON/logs

	Raw [EzvizAccessCfgSize]byte `json:"-"` // Full 516B wire buffer for lossless RMW (NEVER log)
}

// String returns a redacted diagnostic summary (never exposes SetVerifCode or Raw).
func (e *EzvizAccessCfg) String() string {
	if e == nil {
		return "<nil>"
	}
	return fmt.Sprintf("EzvizAccessCfg{enabled=%v status=%d netMode=%d timing=%v domain=%q hasVerifCode=%v}",
		e.Enabled, e.DevStatus, e.NetMode, e.EnableTiming, e.Domain, e.HasVerifCode)
}

func parseEzvizAccessCfg(b []byte) (*EzvizAccessCfg, error) {
	if len(b) < EzvizAccessCfgSize {
		return nil, fmt.Errorf("hik8000: EZVIZ_ACCESS_CFG payload too short (%dB < %dB)", len(b), EzvizAccessCfgSize)
	}
	if err := validateBE16SizeHeader(b, EzvizAccessCfgSize, "EZVIZ_ACCESS_CFG"); err != nil {
		return nil, err
	}
	cfg := &EzvizAccessCfg{
		Enabled:       b[0x04] != 0,
		DevStatus:     b[0x05],
		AllowRedirect: b[0x06],
		Domain:        string(trimAtNUL(b[ezvizDomainOffset : ezvizDomainOffset+ezvizDomainMaxLen])),
		NetMode:       b[0x68],
		OfflineStatus: b[0x69],
		EnableTiming:  b[0x6A] != 0,
		HasVerifCode:  len(trimAtNUL(b[ezvizVerifOffset:ezvizVerifOffset+ezvizVerifMaxLen])) > 0,
	}
	copy(cfg.Raw[:], b[:EzvizAccessCfgSize])
	return cfg, nil
}

func marshalEzvizAccessCfg(cfg *EzvizAccessCfg) ([]byte, error) {
	if cfg == nil {
		return nil, fmt.Errorf("hik8000: SetEzvizAccessCfg nil config")
	}
	if len(cfg.Domain) > ezvizDomainMaxLen {
		return nil, fmt.Errorf("hik8000: EZVIZ domain length %d exceeds %d bytes", len(cfg.Domain), ezvizDomainMaxLen)
	}
	if len(cfg.SetVerifCode) > ezvizVerifMaxLen {
		// Never echo verification code value in error messages.
		return nil, fmt.Errorf("hik8000: EZVIZ verification code length %d exceeds %d bytes", len(cfg.SetVerifCode), ezvizVerifMaxLen)
	}

	out := make([]byte, EzvizAccessCfgSize)
	copy(out, cfg.Raw[:])
	// CRITICAL: BE16(0x0204) at [0:2] + 0x00, 0x00 at [2:4].
	binary.BigEndian.PutUint16(out[0x00:0x02], EzvizAccessCfgSize)
	out[0x02] = 0
	out[0x03] = 0

	if cfg.Enabled {
		out[0x04] = 1
	} else {
		out[0x04] = 0
	}
	out[0x05] = cfg.DevStatus
	out[0x06] = cfg.AllowRedirect

	clear(out[ezvizDomainOffset : ezvizDomainOffset+ezvizDomainMaxLen])
	copy(out[ezvizDomainOffset:ezvizDomainOffset+ezvizDomainMaxLen], []byte(cfg.Domain))

	// Matches libHCGeneralCfgMgr.so:ConvertEZVIZAccessCfg (0x4e6e9: movb $0xff, 0x47(%rax)).
	out[ezvizExtMarkerOffset] = 0xFF

	if cfg.SetVerifCode != "" {
		clear(out[ezvizVerifOffset : ezvizVerifOffset+ezvizVerifMaxLen])
		copy(out[ezvizVerifOffset:ezvizVerifOffset+ezvizVerifMaxLen], []byte(cfg.SetVerifCode))
	}

	out[0x68] = cfg.NetMode
	// 0x69 (byOfflineStatus) is read-only — preserved from Raw.
	if cfg.EnableTiming {
		out[0x6A] = 1
	} else {
		out[0x6A] = 0
	}
	return out, nil
}

// GetEzvizAccessCfg reads INTER_EZVIZ_ACCESS_CFG (0x00113420, 516B BE16) for a
// 1-based channel (typically ch=1) with mandatory forceEncrypt=true per SDK
// DetermineEncryptEnableFlag. Never exposes raw verification code bytes.
func (c *Client) GetEzvizAccessCfg(ctx context.Context, channel int) (*EzvizAccessCfg, error) {
	if channel <= 0 {
		return nil, fmt.Errorf("hik8000: GetEzvizAccessCfg invalid channel %d", channel)
	}
	var req [4]byte
	binary.BigEndian.PutUint32(req[:], uint32(channel))
	rf, err := c.doCommand(ctx, CmdGetEzvizAccessCfg, req[:], cmdOptions{forceEncrypt: true})
	if err != nil {
		return nil, err
	}
	return parseEzvizAccessCfg(rf.Payload)
}

// SetEzvizAccessCfg writes INTER_EZVIZ_ACCESS_CFG (0x00113421, BE32(ch) + 516B BE16)
// using lossless RMW from cfg.Raw and mandatory forceEncrypt=true. Always start
// from GetEzvizAccessCfg so operate code and existing verification code survive.
func (c *Client) SetEzvizAccessCfg(ctx context.Context, channel int, cfg *EzvizAccessCfg) error {
	if channel <= 0 {
		return fmt.Errorf("hik8000: SetEzvizAccessCfg invalid channel %d", channel)
	}
	body, err := marshalEzvizAccessCfg(cfg)
	if err != nil {
		return err
	}
	req := make([]byte, 4+len(body))
	binary.BigEndian.PutUint32(req[0:4], uint32(channel))
	copy(req[4:], body)
	_, err = c.doCommand(ctx, CmdSetEzvizAccessCfg, req, cmdOptions{forceEncrypt: true})
	return err
}

// ============================================================================
// 2. RTSP Port Configuration SET (0x00020C03, 60B BE32, ch=0, unencrypted)
// ============================================================================

func marshalRTSPCfg(cfg *RTSPCfg) ([]byte, error) {
	if cfg == nil {
		return nil, fmt.Errorf("hik8000: SetRTSPCfg nil config")
	}
	if cfg.Port == 0 {
		return nil, fmt.Errorf("hik8000: SetRTSPCfg invalid RTSP port 0")
	}
	out := make([]byte, RTSPCfgSize)
	if len(cfg.Raw) > 0 {
		copy(out, cfg.Raw)
	}
	binary.BigEndian.PutUint32(out[0x00:0x04], RTSPCfgSize)
	binary.BigEndian.PutUint16(out[0x04:0x06], cfg.Port)
	binary.BigEndian.PutUint16(out[0x2E:0x30], cfg.RTSPSPort)
	return out, nil
}

// SetRTSPCfg writes NET_DVR_RTSPCFG (0x00020C03, 60B BE32, ch=0, unencrypted)
// using lossless RMW from cfg.Raw to preserve reserved bytes verbatim.
// Verified against libHCGeneralCfgMgr.so:COM_SetRtspConfig.
func (c *Client) SetRTSPCfg(ctx context.Context, cfg *RTSPCfg) error {
	body, err := marshalRTSPCfg(cfg)
	if err != nil {
		return err
	}
	_, err = c.doCommand(ctx, CmdSetRTSPCfg, body, cmdOptions{})
	return err
}

// SetRTSPPort performs a lossless read-modify-write on NET_DVR_RTSPCFG
// (0x00020C02 -> 0x00020C03) updating only the RTSP port while preserving
// RTSPSPort and all reserved bytes.
func (c *Client) SetRTSPPort(ctx context.Context, port uint16) (*RTSPCfg, error) {
	if port == 0 {
		return nil, fmt.Errorf("hik8000: SetRTSPPort invalid port 0")
	}
	cfg, err := c.GetRTSPCfg(ctx)
	if err != nil {
		return nil, err
	}
	cfg.Port = port
	if err := c.SetRTSPCfg(ctx, cfg); err != nil {
		return nil, err
	}
	return cfg, nil
}

// ============================================================================
// 3. Network Ports & MTU Helper on NetCfgV30 (0x00110000 / 0x00110001)
// ============================================================================

// NetPortsMTU holds the HTTP port, SDK command port (DVRPort), and NIC0 MTU
// stored inside INTER_NETCFG_V30 (492B).
type NetPortsMTU struct {
	HTTPPort uint16 `json:"http_port"` // NetCfgV30.HTTPPort (wire 0x14E..0x14F)
	SDKPort  uint16 `json:"sdk_port"`  // NetCfgV30.NICs[0].DVRPort (wire 0x038..0x039)
	MTU      uint16 `json:"mtu"`       // NetCfgV30.NICs[0].MTU (wire 0x03A..0x03B)
}

// NetPortsMTUUpdate selectively updates non-nil port/MTU fields on NetCfgV30
// without clobbering IP, subnet mask, gateway, DNS, DHCP, MAC, NIC1, IPv6,
// or PPPoE bytes.
type NetPortsMTUUpdate struct {
	HTTPPort *uint16
	SDKPort  *uint16
	MTU      *uint16
}

// PortsMTU extracts HTTPPort, SDKPort (NIC0 DVRPort), and NIC0 MTU from NetCfgV30.
func (n *NetCfgV30) PortsMTU() NetPortsMTU {
	if n == nil {
		return NetPortsMTU{}
	}
	return NetPortsMTU{
		HTTPPort: n.HTTPPort,
		SDKPort:  n.NICs[0].DVRPort,
		MTU:      n.NICs[0].MTU,
	}
}

// ApplyPortsMTU validates and applies selective HTTPPort, SDKPort, and/or MTU
// updates onto n without modifying IP/Mask/Gateway/DNS/DHCP/MAC/NIC1 or Raw.
func (n *NetCfgV30) ApplyPortsMTU(upd NetPortsMTUUpdate) error {
	if n == nil {
		return fmt.Errorf("hik8000: ApplyPortsMTU nil NetCfgV30")
	}
	if upd.HTTPPort != nil && *upd.HTTPPort == 0 {
		return fmt.Errorf("hik8000: invalid HTTP port 0")
	}
	if upd.SDKPort != nil && *upd.SDKPort == 0 {
		return fmt.Errorf("hik8000: invalid SDK port 0")
	}
	if upd.MTU != nil && (*upd.MTU < netMinMTU || *upd.MTU > netMaxMTU) {
		return fmt.Errorf("hik8000: MTU %d out of range [%d, %d]", *upd.MTU, netMinMTU, netMaxMTU)
	}
	if upd.HTTPPort != nil {
		n.HTTPPort = *upd.HTTPPort
	}
	if upd.SDKPort != nil {
		n.NICs[0].DVRPort = *upd.SDKPort
	}
	if upd.MTU != nil {
		n.NICs[0].MTU = *upd.MTU
	}
	return nil
}

// GetNetPortsMTU reads HTTPPort, SDKPort (DVRPort), and NIC0 MTU via GetNetCfgV30
// (0x00110000 with forceEncrypt=true).
func (c *Client) GetNetPortsMTU(ctx context.Context) (NetPortsMTU, error) {
	cfg, err := c.GetNetCfgV30(ctx)
	if err != nil {
		return NetPortsMTU{}, err
	}
	return cfg.PortsMTU(), nil
}

// SetNetPortsMTU performs a lossless read-modify-write on INTER_NETCFG_V30,
// updating only the specified HTTPPort, SDKPort, and/or MTU fields while
// preserving IPv4/Mask/Gateway/DNS/DHCP/MAC/NIC1/IPv6/PPPoE verbatim.
//
// Uses GetNetCfgV30 (0x00110000, forceEncrypt=true) and SetNetCfgV30 (0x00110001,
// which runs unencrypted on EZVIZ where msgEncrypt=false and AES-128-ECB encrypted
// on Hikvision where msgEncrypt=true per SDK DetermineEncryptEnableFlag).
func (c *Client) SetNetPortsMTU(ctx context.Context, upd NetPortsMTUUpdate) (*NetCfgV30, error) {
	// Validate inputs before issuing any network round-trip.
	if upd.HTTPPort != nil && *upd.HTTPPort == 0 {
		return nil, fmt.Errorf("hik8000: invalid HTTP port 0")
	}
	if upd.SDKPort != nil && *upd.SDKPort == 0 {
		return nil, fmt.Errorf("hik8000: invalid SDK port 0")
	}
	if upd.MTU != nil && (*upd.MTU < netMinMTU || *upd.MTU > netMaxMTU) {
		return nil, fmt.Errorf("hik8000: MTU %d out of range [%d, %d]", *upd.MTU, netMinMTU, netMaxMTU)
	}
	cfg, err := c.GetNetCfgV30(ctx)
	if err != nil {
		return nil, err
	}
	if err := cfg.ApplyPortsMTU(upd); err != nil {
		return nil, err
	}
	if err := c.SetNetCfgV30(ctx, cfg); err != nil {
		return nil, err
	}
	return cfg, nil
}

// ============================================================================
// 4. UPnP / NAT Port Mapping (0x0011610B / 0x0011610C, 240B BE32, ch=0)
// ============================================================================

// NATPortMapping mirrors one 16-byte INTER_NAT_PORT entry inside INTER_NAT_CFG.
type NATPortMapping struct {
	Enabled bool   `json:"enabled"`  // +0x00..0x01: BE16 wEnable (0=disabled, 1=enabled)
	ExtPort uint16 `json:"ext_port"` // +0x02..0x03: BE16 wExtPort
}

// NATCfg mirrors INTER_NAT_CFG (0x0011610B / 0x0011610C, 240B = 0xF0).
//
// Verified wire layout (libHCGeneralCfgMgr.so:UpnpCfgConvert & Config9000_20Param):
//
//	0x00..0x03: BE32 dwSize (0x000000F0 = 240)
//	0x04..0x05: BE16 wEnableUpnp
//	0x06..0x07: BE16 wEnableNat
//	0x08..0x0B: Router LAN IPv4 (reversed-octet [D, C, B, A])
//	0x0C..0x1F: Router IPv6 (16B) + 4B pad (preserved via Raw)
//	0x20..0x2F: struHttpPort (16B)
//	0x30..0x3F: struCmdPort / SDK port (16B)
//	0x40..0x4F: struRtspPort (16B)
//	0x50..0x8F: byFriendName[64]
//	0x90:       byNatType (0=manual, 1=auto)
//	0x91..0x93: byRes1[3]
//	0x94..0xA3: struHttpsPort (16B)
//	0xA4..0xB3: struSDKOverTLSPort (16B)
//	0xB4..0xC3: struRtspsPort (16B)
//	0xC4..0xEF: byRes[44]
type NATCfg struct {
	EnableUPnP     bool           `json:"enable_upnp"`
	EnableNAT      bool           `json:"enable_nat"`
	RouterIP       string         `json:"router_ip"`
	HTTPPort       NATPortMapping `json:"http_port"`
	SDKPort        NATPortMapping `json:"sdk_port"`
	RTSPPort       NATPortMapping `json:"rtsp_port"`
	FriendName     string         `json:"friend_name"`
	NATType        uint8          `json:"nat_type"` // 0=Manual, 1=Auto
	HTTPSPort      NATPortMapping `json:"https_port"`
	SDKOverTLSPort NATPortMapping `json:"sdk_over_tls_port"`
	RTSPSPort      NATPortMapping `json:"rtsps_port"`

	Raw [NATCfgSize]byte `json:"-"`
}

func parseNATPortMapping(b []byte) NATPortMapping {
	return NATPortMapping{
		Enabled: binary.BigEndian.Uint16(b[0:2]) != 0,
		ExtPort: binary.BigEndian.Uint16(b[2:4]),
	}
}

func writeNATPortMapping(dst []byte, m NATPortMapping) {
	if m.Enabled {
		binary.BigEndian.PutUint16(dst[0:2], 1)
	} else {
		binary.BigEndian.PutUint16(dst[0:2], 0)
	}
	binary.BigEndian.PutUint16(dst[2:4], m.ExtPort)
}

func parseNATCfg(b []byte) (*NATCfg, error) {
	if len(b) < NATCfgSize {
		return nil, fmt.Errorf("hik8000: NAT_CFG payload too short (%dB < %dB)", len(b), NATCfgSize)
	}
	if dwSize := binary.BigEndian.Uint32(b[0:4]); dwSize != NATCfgSize {
		return nil, fmt.Errorf("hik8000: NAT_CFG unexpected dwSize 0x%x (want 0x%x)", dwSize, NATCfgSize)
	}
	cfg := &NATCfg{
		EnableUPnP:     binary.BigEndian.Uint16(b[0x04:0x06]) != 0,
		EnableNAT:      binary.BigEndian.Uint16(b[0x06:0x08]) != 0,
		RouterIP:       decodeWireIPv4(b[0x08:0x0C]),
		HTTPPort:       parseNATPortMapping(b[0x20:0x30]),
		SDKPort:        parseNATPortMapping(b[0x30:0x40]),
		RTSPPort:       parseNATPortMapping(b[0x40:0x50]),
		FriendName:     string(trimAtNUL(b[natFriendNameOffset : natFriendNameOffset+natFriendNameMaxLen])),
		NATType:        b[0x90],
		HTTPSPort:      parseNATPortMapping(b[0x94:0xA4]),
		SDKOverTLSPort: parseNATPortMapping(b[0xA4:0xB4]),
		RTSPSPort:      parseNATPortMapping(b[0xB4:0xC4]),
	}
	copy(cfg.Raw[:], b[:NATCfgSize])
	return cfg, nil
}

func marshalNATCfg(cfg *NATCfg) ([]byte, error) {
	if cfg == nil {
		return nil, fmt.Errorf("hik8000: SetNATCfg nil config")
	}
	if len(cfg.FriendName) > natFriendNameMaxLen {
		return nil, fmt.Errorf("hik8000: NAT friend name length %d exceeds %d bytes", len(cfg.FriendName), natFriendNameMaxLen)
	}
	out := make([]byte, NATCfgSize)
	copy(out, cfg.Raw[:])
	binary.BigEndian.PutUint32(out[0x00:0x04], NATCfgSize)
	if cfg.EnableUPnP {
		binary.BigEndian.PutUint16(out[0x04:0x06], 1)
	} else {
		binary.BigEndian.PutUint16(out[0x04:0x06], 0)
	}
	if cfg.EnableNAT {
		binary.BigEndian.PutUint16(out[0x06:0x08], 1)
	} else {
		binary.BigEndian.PutUint16(out[0x06:0x08], 0)
	}
	if err := encodeWireIPv4(out[0x08:0x0C], cfg.RouterIP); err != nil {
		return nil, fmt.Errorf("hik8000: NAT router IP: %w", err)
	}
	writeNATPortMapping(out[0x20:0x30], cfg.HTTPPort)
	writeNATPortMapping(out[0x30:0x40], cfg.SDKPort)
	writeNATPortMapping(out[0x40:0x50], cfg.RTSPPort)
	clear(out[natFriendNameOffset : natFriendNameOffset+natFriendNameMaxLen])
	copy(out[natFriendNameOffset:natFriendNameOffset+natFriendNameMaxLen], []byte(cfg.FriendName))
	out[0x90] = cfg.NATType
	writeNATPortMapping(out[0x94:0xA4], cfg.HTTPSPort)
	writeNATPortMapping(out[0xA4:0xB4], cfg.SDKOverTLSPort)
	writeNATPortMapping(out[0xB4:0xC4], cfg.RTSPSPort)
	return out, nil
}

// GetNATCfg reads UPnP / NAT port mapping configuration via 0x0011610B (240B, ch=0).
func (c *Client) GetNATCfg(ctx context.Context) (*NATCfg, error) {
	rf, err := c.doCommand(ctx, CmdGetNATCfg, nil, cmdOptions{})
	if err != nil {
		return nil, err
	}
	return parseNATCfg(rf.Payload)
}

// SetNATCfg writes UPnP / NAT port mapping configuration via 0x0011610C (240B, ch=0),
// preserving untouched IPv6 and reserved bytes in cfg.Raw.
func (c *Client) SetNATCfg(ctx context.Context, cfg *NATCfg) error {
	body, err := marshalNATCfg(cfg)
	if err != nil {
		return err
	}
	_, err = c.doCommand(ctx, CmdSetNATCfg, body, cmdOptions{})
	return err
}

// ============================================================================
// 5. Timezone & DST (0x00090009 / 0x0009000A, 68B BE32, ch=0)
// ============================================================================

// DSTTimePoint mirrors NET_DVR_TIMEPOINT (20 bytes = 5 × BE32) inside INTER_ZONEANDDST.
type DSTTimePoint struct {
	Month    uint32 `json:"month"`     // 0..11 for Jan..Dec
	WeekNo   uint32 `json:"week_no"`   // 0=1st, 1=2nd, 2=3rd, 3=4th, 4=last week
	WeekDate uint32 `json:"week_date"` // 0=Sun .. 6=Sat
	Hour     uint32 `json:"hour"`      // 0..23
	Minute   uint32 `json:"minute"`    // 0..59
}

// ZoneAndDSTCfg mirrors INTER_ZONEANDDST (0x00090009 / 0x0009000A, 68B = 0x44).
//
// Verified wire layout (libHCGeneralCfgMgr.so:g_fConZoneAndDSTStru & ConfigZoneAndDST):
//
//	0x00..0x03: BE32 dwSize (0x44 = 68)
//	0x04..0x07: BE32 dwZoneIndex (e.g. 26 = UTC+07:00)
//	0x08..0x13: byRes1[12] (preserved via Raw)
//	0x14..0x17: BE32 dwEnableDST (0=disable, 1=enable)
//	0x18:       byDSTBias (single wire uint8 in minutes: 30, 60, 90, 120)
//	0x19..0x1B: byRes2[3] (preserved via Raw)
//	0x1C..0x2F: struBeginPoint (5 × BE32)
//	0x30..0x43: struEndPoint   (5 × BE32)
type ZoneAndDSTCfg struct {
	TimeZoneIndex int32        `json:"time_zone_index"` // e.g. 26 = UTC+07:00
	EnableDST     bool         `json:"enable_dst"`
	DSTBiasMin    int32        `json:"dst_bias_min"` // wire uint8 [0..255], typically 30/60/90/120
	BeginPoint    DSTTimePoint `json:"begin_point"`
	EndPoint      DSTTimePoint `json:"end_point"`

	Raw [ZoneAndDSTCfgSize]byte `json:"-"`
}

func parseDSTTimePoint(b []byte) DSTTimePoint {
	return DSTTimePoint{
		Month:    binary.BigEndian.Uint32(b[0x00:0x04]),
		WeekNo:   binary.BigEndian.Uint32(b[0x04:0x08]),
		WeekDate: binary.BigEndian.Uint32(b[0x08:0x0C]),
		Hour:     binary.BigEndian.Uint32(b[0x0C:0x10]),
		Minute:   binary.BigEndian.Uint32(b[0x10:0x14]),
	}
}

func writeDSTTimePoint(dst []byte, tp DSTTimePoint) {
	binary.BigEndian.PutUint32(dst[0x00:0x04], tp.Month)
	binary.BigEndian.PutUint32(dst[0x04:0x08], tp.WeekNo)
	binary.BigEndian.PutUint32(dst[0x08:0x0C], tp.WeekDate)
	binary.BigEndian.PutUint32(dst[0x0C:0x10], tp.Hour)
	binary.BigEndian.PutUint32(dst[0x10:0x14], tp.Minute)
}

func validateDSTTimePoint(name string, tp DSTTimePoint) error {
	if tp.Month > 11 {
		return fmt.Errorf("hik8000: DST %s month %d out of range [0, 11]", name, tp.Month)
	}
	if tp.WeekNo > 4 {
		return fmt.Errorf("hik8000: DST %s week_no %d out of range [0, 4]", name, tp.WeekNo)
	}
	if tp.WeekDate > 6 {
		return fmt.Errorf("hik8000: DST %s week_date %d out of range [0, 6]", name, tp.WeekDate)
	}
	if tp.Hour > 23 {
		return fmt.Errorf("hik8000: DST %s hour %d out of range [0, 23]", name, tp.Hour)
	}
	if tp.Minute > 59 {
		return fmt.Errorf("hik8000: DST %s minute %d out of range [0, 59]", name, tp.Minute)
	}
	return nil
}

func parseZoneAndDSTCfg(b []byte) (*ZoneAndDSTCfg, error) {
	if len(b) < ZoneAndDSTCfgSize {
		return nil, fmt.Errorf("hik8000: ZONEANDDST payload too short (%dB < %dB)", len(b), ZoneAndDSTCfgSize)
	}
	if dwSize := binary.BigEndian.Uint32(b[0:4]); dwSize != ZoneAndDSTCfgSize {
		return nil, fmt.Errorf("hik8000: ZONEANDDST unexpected dwSize 0x%x (want 0x%x)", dwSize, ZoneAndDSTCfgSize)
	}
	cfg := &ZoneAndDSTCfg{
		TimeZoneIndex: int32(binary.BigEndian.Uint32(b[0x04:0x08])),
		EnableDST:     binary.BigEndian.Uint32(b[0x14:0x18]) != 0,
		DSTBiasMin:    int32(b[0x18]),
		BeginPoint:    parseDSTTimePoint(b[0x1C:0x30]),
		EndPoint:      parseDSTTimePoint(b[0x30:0x44]),
	}
	copy(cfg.Raw[:], b[:ZoneAndDSTCfgSize])
	return cfg, nil
}

func marshalZoneAndDSTCfg(cfg *ZoneAndDSTCfg) ([]byte, error) {
	if cfg == nil {
		return nil, fmt.Errorf("hik8000: SetZoneAndDSTCfg nil config")
	}
	if cfg.DSTBiasMin < 0 || cfg.DSTBiasMin > 255 {
		return nil, fmt.Errorf("hik8000: DSTBiasMin %d out of wire uint8 range [0, 255]", cfg.DSTBiasMin)
	}
	if cfg.EnableDST {
		if err := validateDSTTimePoint("begin", cfg.BeginPoint); err != nil {
			return nil, err
		}
		if err := validateDSTTimePoint("end", cfg.EndPoint); err != nil {
			return nil, err
		}
	}
	out := make([]byte, ZoneAndDSTCfgSize)
	copy(out, cfg.Raw[:])
	binary.BigEndian.PutUint32(out[0x00:0x04], ZoneAndDSTCfgSize)
	binary.BigEndian.PutUint32(out[0x04:0x08], uint32(cfg.TimeZoneIndex))
	if cfg.EnableDST {
		binary.BigEndian.PutUint32(out[0x14:0x18], 1)
	} else {
		binary.BigEndian.PutUint32(out[0x14:0x18], 0)
	}
	out[0x18] = byte(cfg.DSTBiasMin)
	writeDSTTimePoint(out[0x1C:0x30], cfg.BeginPoint)
	writeDSTTimePoint(out[0x30:0x44], cfg.EndPoint)
	return out, nil
}

// GetZoneAndDSTCfg reads timezone index and DST schedule via 0x00090009 (68B, ch=0).
func (c *Client) GetZoneAndDSTCfg(ctx context.Context) (*ZoneAndDSTCfg, error) {
	rf, err := c.doCommand(ctx, CmdGetZoneAndDST, nil, cmdOptions{})
	if err != nil {
		return nil, err
	}
	return parseZoneAndDSTCfg(rf.Payload)
}

// SetZoneAndDSTCfg writes timezone index and DST schedule via 0x0009000A (68B, ch=0),
// preserving reserved bytes in cfg.Raw.
func (c *Client) SetZoneAndDSTCfg(ctx context.Context, cfg *ZoneAndDSTCfg) error {
	body, err := marshalZoneAndDSTCfg(cfg)
	if err != nil {
		return err
	}
	_, err = c.doCommand(ctx, CmdSetZoneAndDST, body, cmdOptions{})
	return err
}

// ============================================================================
// 6. Device Security Hardening (0x0002000B / 0x0002000C, 40B BE16, ch=1 REQ)
// ============================================================================

// SecurityCfg mirrors INTER_SECURITY_CFG (0x0002000B / 0x0002000C, 40B = 0x28).
//
// Verified wire layout (libHCGeneralCfgMgr.so:ConvertSecurityCfg & ConfigDevAdvancedCfg):
//
//	0x00..0x01: BE16 wSize = 0x0028 (CRITICAL: BE16, NOT BE32!)
//	0x02..0x03: 0x00, 0x00
//	0x04:       byCommuMode (0=Compatibility, 1=Security)
//	0x05..0x06: byRes1[2] (preserved via Raw)
//	0x07:       byWebAuthentication (0=Digest, 1=Basic, 2=Digest/Basic)
//	0x08:       byRtspAuthentication (0=Disable, 1=Basic, 2=Digest, 3=Digest/Basic)
//	0x09:       byTelnetServer (0=Close, 1=Open)
//	0x0A:       bySSHServer (0=Close, 1=Open)
//	0x0B:       byIllegalLoginLock (HCNetSDK.h: 0=Open/Enabled (def), 1=Close/Disabled!)
//	0x0C:       byStreamEncryption (0=No encryption, 1=Encryption)
//	0x0D:       byAntiAttack (0=Disabled, 1=Enabled)
//	0x0E..0x27: byRes[26] (preserved via Raw)
//
// CRITICAL: Both GET (0x0002000B) and SET (0x0002000C) REQUIRE BE32(ch) with
// ch >= 1 (typically ch=1); omitting the channel prefix returns status=7!
type SecurityCfg struct {
	CommuMode            uint8 `json:"commu_mode"`
	WebAuth              uint8 `json:"web_auth"`
	RTSPAuth             uint8 `json:"rtsp_auth"`
	TelnetEnabled        bool  `json:"telnet_enabled"`
	SSHEnabled           bool  `json:"ssh_enabled"`
	LoginLockEnabled     bool  `json:"login_lock_enabled"` // SDK wire byte 0x0B: 0=Open/Enabled (def), 1=Close/Disabled
	StreamEncryptEnabled bool  `json:"stream_encrypt_enabled"`
	AntiAttackEnabled    bool  `json:"anti_attack_enabled"`

	Raw [SecurityCfgSize]byte `json:"-"`
}

func parseSecurityCfg(b []byte) (*SecurityCfg, error) {
	if len(b) < SecurityCfgSize {
		return nil, fmt.Errorf("hik8000: SECURITY_CFG payload too short (%dB < %dB)", len(b), SecurityCfgSize)
	}
	if err := validateBE16SizeHeader(b, SecurityCfgSize, "SECURITY_CFG"); err != nil {
		return nil, err
	}
	cfg := &SecurityCfg{
		CommuMode:            b[0x04],
		WebAuth:              b[0x07],
		RTSPAuth:             b[0x08],
		TelnetEnabled:        b[0x09] != 0,
		SSHEnabled:           b[0x0A] != 0,
		LoginLockEnabled:     b[0x0B] == 0, // HCNetSDK.h: 0-Open(def), 1-Close
		StreamEncryptEnabled: b[0x0C] != 0,
		AntiAttackEnabled:    b[0x0D] != 0,
	}
	copy(cfg.Raw[:], b[:SecurityCfgSize])
	return cfg, nil
}

func marshalSecurityCfg(cfg *SecurityCfg) ([]byte, error) {
	if cfg == nil {
		return nil, fmt.Errorf("hik8000: SetSecurityCfg nil config")
	}
	out := make([]byte, SecurityCfgSize)
	copy(out, cfg.Raw[:])
	// CRITICAL: BE16(0x0028) at [0:2] + 0x00, 0x00 at [2:4].
	binary.BigEndian.PutUint16(out[0x00:0x02], SecurityCfgSize)
	out[0x02] = 0
	out[0x03] = 0

	out[0x04] = cfg.CommuMode
	out[0x07] = cfg.WebAuth
	out[0x08] = cfg.RTSPAuth
	if cfg.TelnetEnabled {
		out[0x09] = 1
	} else {
		out[0x09] = 0
	}
	if cfg.SSHEnabled {
		out[0x0A] = 1
	} else {
		out[0x0A] = 0
	}
	// HCNetSDK.h: byIllegalLoginLock 0-Open(def), 1-Close.
	if cfg.LoginLockEnabled {
		out[0x0B] = 0
	} else {
		out[0x0B] = 1
	}
	if cfg.StreamEncryptEnabled {
		out[0x0C] = 1
	} else {
		out[0x0C] = 0
	}
	if cfg.AntiAttackEnabled {
		out[0x0D] = 1
	} else {
		out[0x0D] = 0
	}
	return out, nil
}

// GetSecurityCfg reads INTER_SECURITY_CFG (0x0002000B, 40B BE16, unencrypted)
// for a 1-based channel (ch >= 1 REQUIRED; nil payload returns status=7).
func (c *Client) GetSecurityCfg(ctx context.Context, channel int) (*SecurityCfg, error) {
	if channel <= 0 {
		return nil, fmt.Errorf("hik8000: GetSecurityCfg invalid channel %d (ch >= 1 required)", channel)
	}
	var req [4]byte
	binary.BigEndian.PutUint32(req[:], uint32(channel))
	rf, err := c.doCommand(ctx, CmdGetSecurityCfg, req[:], cmdOptions{})
	if err != nil {
		return nil, err
	}
	return parseSecurityCfg(rf.Payload)
}

// SetSecurityCfg writes INTER_SECURITY_CFG (0x0002000C, BE32(ch) + 40B BE16,
// unencrypted) preserving reserved bytes in cfg.Raw.
func (c *Client) SetSecurityCfg(ctx context.Context, channel int, cfg *SecurityCfg) error {
	if channel <= 0 {
		return fmt.Errorf("hik8000: SetSecurityCfg invalid channel %d (ch >= 1 required)", channel)
	}
	body, err := marshalSecurityCfg(cfg)
	if err != nil {
		return err
	}
	req := make([]byte, 4+len(body))
	binary.BigEndian.PutUint32(req[0:4], uint32(channel))
	copy(req[4:], body)
	_, err = c.doCommand(ctx, CmdSetSecurityCfg, req, cmdOptions{})
	return err
}

// ============================================================================
// 7. Exception Alarm Linkages (0x00110120 / 0x00110121, 644B BE32, ch=0)
// ============================================================================

// ExceptionHandle mirrors one 20-byte INTER_HANDLEEXCEPTION_V30 slot inside
// INTER_EXCEPTION_V30 (libHCGeneralCfgMgr.so:g_fConV30ExceptionStru).
//
//	+0x00..0x03: BE32 dwHandleType (ExceptionHandle* bitmask)
//	+0x04..0x0F: byRelAlarmOut[12] (96 alarm outputs bit-packed LSB-first)
//	+0x10..0x13: 4B reserved (preserved via ExceptionCfgV30.Raw)
type ExceptionHandle struct {
	HandleType  uint32                    `json:"handle_type"`
	RelAlarmOut [exceptionAlarmBytes]byte `json:"-"`
}

// HasAlarmOut reports whether 0-based alarm output index [0..95] is linked.
func (h ExceptionHandle) HasAlarmOut(index int) bool {
	if index < 0 || index >= ExceptionMaxAlarms {
		return false
	}
	return (h.RelAlarmOut[index/8] & (1 << uint(index%8))) != 0
}

// SetAlarmOut sets or clears 0-based alarm output index [0..95].
func (h *ExceptionHandle) SetAlarmOut(index int, enabled bool) error {
	if h == nil {
		return fmt.Errorf("hik8000: SetAlarmOut nil ExceptionHandle")
	}
	if index < 0 || index >= ExceptionMaxAlarms {
		return fmt.Errorf("hik8000: alarm output index %d out of range [0, %d)", index, ExceptionMaxAlarms)
	}
	mask := byte(1 << uint(index%8))
	if enabled {
		h.RelAlarmOut[index/8] |= mask
	} else {
		h.RelAlarmOut[index/8] &^= mask
	}
	return nil
}

// ExceptionCfgV30 mirrors INTER_EXCEPTION_V30 (0x00110120 / 0x00110121, 644B = 0x284).
//
// Verified wire layout (libHCGeneralCfgMgr.so:g_fConV30ExceptionStru & ConfigException):
//
//	0x000..0x003: BE32 dwSize (0x284 = 644)
//	0x004..0x283: 32 × 20B INTER_HANDLEEXCEPTION_V30 slots (stride 20B = 0x14)
//	  Slot 0: DiskFull      (offset 0x004)
//	  Slot 1: DiskError     (offset 0x018)
//	  Slot 2: NICBroken     (offset 0x02C)
//	  Slot 3: IPConflict    (offset 0x040)
//	  Slot 4: IllegalAccess (offset 0x054)
//
// Full 644-byte wire buffer is preserved in Raw for lossless RMW across all 32
// slots and their 4-byte reserved tails.
type ExceptionCfgV30 struct {
	Slots [ExceptionMaxSlots]ExceptionHandle `json:"slots"`
	Raw   [ExceptionCfgV30Size]byte          `json:"-"`
}

// DiskFull returns a pointer to exception slot 0 (HDD / SD full).
func (e *ExceptionCfgV30) DiskFull() *ExceptionHandle { return &e.Slots[ExceptionSlotDiskFull] }

// DiskError returns a pointer to exception slot 1 (HDD / SD error).
func (e *ExceptionCfgV30) DiskError() *ExceptionHandle { return &e.Slots[ExceptionSlotDiskError] }

// NICBroken returns a pointer to exception slot 2 (Network link broken).
func (e *ExceptionCfgV30) NICBroken() *ExceptionHandle { return &e.Slots[ExceptionSlotNICBroken] }

// IPConflict returns a pointer to exception slot 3 (IP address conflict).
func (e *ExceptionCfgV30) IPConflict() *ExceptionHandle { return &e.Slots[ExceptionSlotIPConflict] }

// IllegalAccess returns a pointer to exception slot 4 (Illegal access).
func (e *ExceptionCfgV30) IllegalAccess() *ExceptionHandle {
	return &e.Slots[ExceptionSlotIllegalAccess]
}

// SetSlotHandleType updates the HandleType bitmask of a slot [0..31].
func (e *ExceptionCfgV30) SetSlotHandleType(slot int, handleType uint32) error {
	if e == nil {
		return fmt.Errorf("hik8000: SetSlotHandleType nil ExceptionCfgV30")
	}
	if slot < 0 || slot >= ExceptionMaxSlots {
		return fmt.Errorf("hik8000: exception slot %d out of range [0, %d)", slot, ExceptionMaxSlots)
	}
	e.Slots[slot].HandleType = handleType
	return nil
}

// EZVIZExceptionMap returns the 5 EZVIZ-relevant exception slot HandleType
// bitmasks keyed by EventAbility exception names.
func (e *ExceptionCfgV30) EZVIZExceptionMap() map[string]uint32 {
	if e == nil {
		return nil
	}
	return map[string]uint32{
		"diskFull":   e.Slots[ExceptionSlotDiskFull].HandleType,
		"diskError":  e.Slots[ExceptionSlotDiskError].HandleType,
		"nicBroken":  e.Slots[ExceptionSlotNICBroken].HandleType,
		"ipConflict": e.Slots[ExceptionSlotIPConflict].HandleType,
		"illAccess":  e.Slots[ExceptionSlotIllegalAccess].HandleType,
	}
}

// ExceptionSlotByName maps an EventAbility exception name (case-insensitive) to
// its INTER_EXCEPTION_V30 slot index.
func ExceptionSlotByName(name string) (int, bool) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "diskfull", "hddfull", "disk_full":
		return ExceptionSlotDiskFull, true
	case "diskerror", "hdderror", "disk_error":
		return ExceptionSlotDiskError, true
	case "nicbroken", "networkbroken", "nic_broken":
		return ExceptionSlotNICBroken, true
	case "ipconflict", "ip_conflict":
		return ExceptionSlotIPConflict, true
	case "illaccess", "illegalaccess", "illegal_access":
		return ExceptionSlotIllegalAccess, true
	default:
		return -1, false
	}
}

func parseExceptionCfgV30(b []byte) (*ExceptionCfgV30, error) {
	if len(b) < ExceptionCfgV30Size {
		return nil, fmt.Errorf("hik8000: EXCEPTIONCFG_V30 payload too short (%dB < %dB)", len(b), ExceptionCfgV30Size)
	}
	if dwSize := binary.BigEndian.Uint32(b[0:4]); dwSize != ExceptionCfgV30Size {
		return nil, fmt.Errorf("hik8000: EXCEPTIONCFG_V30 unexpected dwSize 0x%x (want 0x%x)", dwSize, ExceptionCfgV30Size)
	}
	cfg := &ExceptionCfgV30{}
	copy(cfg.Raw[:], b[:ExceptionCfgV30Size])
	for i := 0; i < ExceptionMaxSlots; i++ {
		off := 4 + i*exceptionEntrySize
		cfg.Slots[i].HandleType = binary.BigEndian.Uint32(b[off : off+4])
		copy(cfg.Slots[i].RelAlarmOut[:], b[off+4:off+4+exceptionAlarmBytes])
	}
	return cfg, nil
}

func marshalExceptionCfgV30(cfg *ExceptionCfgV30) ([]byte, error) {
	if cfg == nil {
		return nil, fmt.Errorf("hik8000: SetExceptionCfgV30 nil config")
	}
	out := make([]byte, ExceptionCfgV30Size)
	copy(out, cfg.Raw[:])
	binary.BigEndian.PutUint32(out[0:4], ExceptionCfgV30Size)
	for i := 0; i < ExceptionMaxSlots; i++ {
		off := 4 + i*exceptionEntrySize
		binary.BigEndian.PutUint32(out[off:off+4], cfg.Slots[i].HandleType)
		copy(out[off+4:off+4+exceptionAlarmBytes], cfg.Slots[i].RelAlarmOut[:])
	}
	return out, nil
}

// GetExceptionCfgV30 reads INTER_EXCEPTION_V30 (0x00110120, 644B BE32, ch=0).
func (c *Client) GetExceptionCfgV30(ctx context.Context) (*ExceptionCfgV30, error) {
	rf, err := c.doCommand(ctx, CmdGetExceptionCfgV30, nil, cmdOptions{})
	if err != nil {
		return nil, err
	}
	return parseExceptionCfgV30(rf.Payload)
}

// SetExceptionCfgV30 writes INTER_EXCEPTION_V30 (0x00110121, 644B BE32, ch=0),
// preserving untouched slots and per-slot reserved bytes from cfg.Raw.
func (c *Client) SetExceptionCfgV30(ctx context.Context, cfg *ExceptionCfgV30) error {
	body, err := marshalExceptionCfgV30(cfg)
	if err != nil {
		return err
	}
	_, err = c.doCommand(ctx, CmdSetExceptionCfgV30, body, cmdOptions{})
	return err
}
