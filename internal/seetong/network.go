package seetong

import (
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"strings"
)

// LANConfig represents <LANConfig> from GET 305 / GET 300.
type LANConfig struct {
	MacAddress          string `json:"macAddress"`
	DHCP                bool   `json:"dhcp"`
	IPAddress           string `json:"ipAddress"`
	Netmask             string `json:"netmask"`
	Gateway             string `json:"gateway"`
	DNS1                string `json:"dns1"`
	DNS2                string `json:"dns2"`
	MTU                 int    `json:"mtu"`
	AllNetConnectEnable bool   `json:"allNetConnectEnable"`
}

// LANUpdate carries partial updates for SET 325 (<LANConfig>).
type LANUpdate struct {
	DHCP                *bool   `json:"dhcp,omitempty"`
	IPAddress           *string `json:"ipAddress,omitempty"`
	Netmask             *string `json:"netmask,omitempty"`
	Gateway             *string `json:"gateway,omitempty"`
	DNS1                *string `json:"dns1,omitempty"`
	DNS2                *string `json:"dns2,omitempty"`
	MTU                 *int    `json:"mtu,omitempty"`
	AllNetConnectEnable *bool   `json:"allNetConnectEnable,omitempty"`
}

// StreamAccessConfig represents <StreamAccess> (inside <MediaStreamConfig>)
// from GET 600 / SET 620.
type StreamAccessConfig struct {
	Auth             bool `json:"auth"`
	VideoPort        int  `json:"videoPort"`        // default 554 (RTSP)
	RTPOverRTSP      bool `json:"rtpOverRtsp"`      // interleaved TCP RTP
	PTZPort          int  `json:"ptzPort"`          // default 8091 (control)
	WEBPort          int  `json:"webPort"`          // default 80 (HTTP/ONVIF)
	RTSPClientNumber int  `json:"rtspClientNumber"` // default 8
	RTPPacketSize    int  `json:"rtpPacketSize"`    // default 8192
}

// StreamAccessUpdate carries partial port/RTSP updates for SET 620.
type StreamAccessUpdate struct {
	Auth             *bool `json:"auth,omitempty"`
	VideoPort        *int  `json:"videoPort,omitempty"`
	RTPOverRTSP      *bool `json:"rtpOverRtsp,omitempty"`
	PTZPort          *int  `json:"ptzPort,omitempty"`
	WEBPort          *int  `json:"webPort,omitempty"`
	RTSPClientNumber *int  `json:"rtspClientNumber,omitempty"`
	RTPPacketSize    *int  `json:"rtpPacketSize,omitempty"`
}

// P2PConfig represents <P2PConfig> from GET 315 / SET 335.
// Security invariant: raw P2P Passwd is NEVER exposed in JSON or public fields.
type P2PConfig struct {
	Enable      bool   `json:"enable"`
	SyncTime    bool   `json:"syncTime"`
	User        string `json:"user"`
	HasPassword bool   `json:"hasPassword"`
}

// P2PUpdate carries partial P2P updates for SET 335.
// Passwd is write-only (`json:"-"`) and is never echoed back on GET.
type P2PUpdate struct {
	Enable   *bool   `json:"enable,omitempty"`
	SyncTime *bool   `json:"syncTime,omitempty"`
	User     *string `json:"user,omitempty"`
	Passwd   *string `json:"-"`
}

// GetNetworkConfig reads <LANConfig> via GET 305 (falling back to GET 300).
func (c *Client) GetNetworkConfig(ctx context.Context) (*LANConfig, error) {
	lanEl, err := c.getLANElem(ctx)
	if err != nil {
		return nil, err
	}
	return parseLANElem(lanEl), nil
}

func (c *Client) getLANElem(ctx context.Context) (*xmlElem, error) {
	if env, err := c.RoundTrip(ctx, MsgTypeConfigGet, CodeGetLAN, ""); err == nil && env.FlagInt() >= 0 {
		if nodes, perr := parseXMLFragment(env.Body.InnerXML); perr == nil {
			if lan := findElem(nodes, "LANConfig"); lan != nil {
				return lan, nil
			}
		}
	}
	env, err := c.doOK(ctx, MsgTypeConfigGet, CodeGetNetworkAll, 0, "")
	if err != nil {
		return nil, err
	}
	nodes, err := parseXMLFragment(env.Body.InnerXML)
	if err != nil {
		return nil, err
	}
	lan := findElem(nodes, "LANConfig")
	if lan == nil {
		return nil, fmt.Errorf("seetong: GET 300/305 response missing <LANConfig>")
	}
	return lan, nil
}

func parseLANElem(lan *xmlElem) *LANConfig {
	return &LANConfig{
		MacAddress:          strings.TrimSpace(lan.AttrOr("MacAddress", "")),
		DHCP:                lan.AttrBool("DHCP"),
		IPAddress:           strings.TrimSpace(lan.AttrOr("IPAddress", "")),
		Netmask:             strings.TrimSpace(lan.AttrOr("Netmask", "")),
		Gateway:             strings.TrimSpace(lan.AttrOr("Gateway", "")),
		DNS1:                strings.TrimSpace(lan.AttrOr("DNS1", "")),
		DNS2:                strings.TrimSpace(lan.AttrOr("DNS2", "")),
		MTU:                 lan.AttrInt("MTU", 1470),
		AllNetConnectEnable: lan.AttrBool("AllNetConnectEnable"),
	}
}

// SetLANConfig performs strict IPv4 validation and lossless partial-merge RMW
// (GET 305 -> SET 325) on <LANConfig>.
func (c *Client) SetLANConfig(ctx context.Context, update LANUpdate) (*LANConfig, error) {
	if update.IPAddress != nil {
		if !isStrictIPv4(*update.IPAddress) {
			return nil, fmt.Errorf("%w: invalid IPv4 address %q", ErrInvalidParam, *update.IPAddress)
		}
	}
	if update.Netmask != nil {
		if !isValidIPv4Mask(*update.Netmask) {
			return nil, fmt.Errorf("%w: invalid IPv4 netmask %q", ErrInvalidParam, *update.Netmask)
		}
	}
	if update.Gateway != nil && *update.Gateway != "" {
		if !isStrictIPv4(*update.Gateway) {
			return nil, fmt.Errorf("%w: invalid IPv4 gateway %q", ErrInvalidParam, *update.Gateway)
		}
	}
	if update.DNS1 != nil && *update.DNS1 != "" {
		if !isStrictIPv4(*update.DNS1) {
			return nil, fmt.Errorf("%w: invalid IPv4 DNS1 %q", ErrInvalidParam, *update.DNS1)
		}
	}
	if update.DNS2 != nil && *update.DNS2 != "" {
		if !isStrictIPv4(*update.DNS2) {
			return nil, fmt.Errorf("%w: invalid IPv4 DNS2 %q", ErrInvalidParam, *update.DNS2)
		}
	}
	if update.MTU != nil && (*update.MTU < 576 || *update.MTU > 1500) {
		return nil, fmt.Errorf("%w: MTU must be in 576..1500, got %d", ErrInvalidParam, *update.MTU)
	}

	lanEl, err := c.getLANElem(ctx)
	if err != nil {
		return nil, err
	}

	if update.DHCP != nil {
		lanEl.SetAttrBool("DHCP", *update.DHCP)
	}
	if update.IPAddress != nil {
		lanEl.SetAttr("IPAddress", *update.IPAddress)
	}
	if update.Netmask != nil {
		lanEl.SetAttr("Netmask", *update.Netmask)
	}
	if update.Gateway != nil {
		lanEl.SetAttr("Gateway", *update.Gateway)
	}
	if update.DNS1 != nil {
		lanEl.SetAttr("DNS1", *update.DNS1)
	}
	if update.DNS2 != nil {
		lanEl.SetAttr("DNS2", *update.DNS2)
	}
	if update.MTU != nil {
		lanEl.SetAttrInt("MTU", *update.MTU)
	}
	if update.AllNetConnectEnable != nil {
		lanEl.SetAttrBool("AllNetConnectEnable", *update.AllNetConnectEnable)
	}

	if _, err := c.doOK(ctx, MsgTypeConfigSet, CodeSetLAN, 0, lanEl.Serialize()); err != nil {
		return nil, err
	}
	return parseLANElem(lanEl), nil
}

func isStrictIPv4(s string) bool {
	if s == "" || strings.TrimSpace(s) != s || strings.Count(s, ".") != 3 {
		return false
	}
	ip := net.ParseIP(s)
	if ip == nil {
		return false
	}
	v4 := ip.To4()
	if v4 == nil {
		return false
	}
	// Reject leading zeros or alternate notations by requiring canonical round-trip.
	return v4.String() == s
}

func isValidIPv4Mask(s string) bool {
	if !isStrictIPv4(s) {
		return false
	}
	v4 := net.ParseIP(s).To4()
	mask := binary.BigEndian.Uint32(v4)
	if mask == 0 || mask == 0xFFFFFFFF {
		return false
	}
	inv := ^mask
	// Valid contiguous subnet mask has inv+1 as a power of two.
	return (inv & (inv + 1)) == 0
}

// GetStreamAccess reads GET 600 (<MediaStreamConfig><StreamAccess .../></MediaStreamConfig>).
func (c *Client) GetStreamAccess(ctx context.Context) (*StreamAccessConfig, error) {
	saEl, _, err := c.getStreamAccessElem(ctx)
	if err != nil {
		return nil, err
	}
	return parseStreamAccessElem(saEl), nil
}

func (c *Client) getStreamAccessElem(ctx context.Context) (saEl *xmlElem, rootEl *xmlElem, err error) {
	env, err := c.doOK(ctx, MsgTypeConfigGet, CodeGetStreamAcc, 0, "")
	if err != nil {
		return nil, nil, err
	}
	nodes, err := parseXMLFragment(env.Body.InnerXML)
	if err != nil {
		return nil, nil, err
	}
	root := findElem(nodes, "MediaStreamConfig")
	sa := findElem(nodes, "StreamAccess")
	if sa == nil {
		if root != nil {
			sa = root
		} else {
			return nil, nil, fmt.Errorf("seetong: GET 600 response missing <StreamAccess>")
		}
	}
	return sa, root, nil
}

func parseStreamAccessElem(sa *xmlElem) *StreamAccessConfig {
	return &StreamAccessConfig{
		Auth:             sa.AttrBool("Auth"),
		VideoPort:        sa.AttrInt("VideoPort", DefaultRTSPPort),
		RTPOverRTSP:      sa.AttrBool("RTPOverRTSP"),
		PTZPort:          sa.AttrInt("PTZPort", DefaultPort),
		WEBPort:          sa.AttrInt("WEBPort", DefaultHTTPPort),
		RTSPClientNumber: sa.AttrInt("RTSPClientNumber", 8),
		RTPPacketSize:    sa.AttrInt("RTPPacketSize", 8192),
	}
}

// SetStreamAccess performs a lossless read-modify-write (GET 600 -> SET 620) on
// <StreamAccess> ports and RTSP settings.
func (c *Client) SetStreamAccess(ctx context.Context, update StreamAccessUpdate) (*StreamAccessConfig, error) {
	for name, p := range map[string]*int{
		"videoPort": update.VideoPort,
		"ptzPort":   update.PTZPort,
		"webPort":   update.WEBPort,
	} {
		if p != nil && (*p < 1 || *p > 65535) {
			return nil, fmt.Errorf("%w: %s must be in 1..65535, got %d", ErrInvalidParam, name, *p)
		}
	}
	if update.RTSPClientNumber != nil && (*update.RTSPClientNumber < 1 || *update.RTSPClientNumber > 64) {
		return nil, fmt.Errorf("%w: rtspClientNumber must be in 1..64, got %d", ErrInvalidParam, *update.RTSPClientNumber)
	}
	if update.RTPPacketSize != nil && (*update.RTPPacketSize < 512 || *update.RTPPacketSize > 65535) {
		return nil, fmt.Errorf("%w: rtpPacketSize must be in 512..65535, got %d", ErrInvalidParam, *update.RTPPacketSize)
	}

	saEl, rootEl, err := c.getStreamAccessElem(ctx)
	if err != nil {
		return nil, err
	}
	if update.Auth != nil {
		saEl.SetAttrBool("Auth", *update.Auth)
	}
	if update.VideoPort != nil {
		saEl.SetAttrInt("VideoPort", *update.VideoPort)
	}
	if update.RTPOverRTSP != nil {
		saEl.SetAttrBool("RTPOverRTSP", *update.RTPOverRTSP)
	}
	if update.PTZPort != nil {
		saEl.SetAttrInt("PTZPort", *update.PTZPort)
	}
	if update.WEBPort != nil {
		saEl.SetAttrInt("WEBPort", *update.WEBPort)
	}
	if update.RTSPClientNumber != nil {
		saEl.SetAttrInt("RTSPClientNumber", *update.RTSPClientNumber)
	}
	if update.RTPPacketSize != nil {
		saEl.SetAttrInt("RTPPacketSize", *update.RTPPacketSize)
	}

	sendEl := saEl
	if rootEl != nil {
		sendEl = rootEl
	}
	if _, err := c.doOK(ctx, MsgTypeConfigSet, CodeSetStreamAcc, 0, sendEl.Serialize()); err != nil {
		return nil, err
	}
	return parseStreamAccessElem(saEl), nil
}

// GetP2PConfig reads GET 315 (<P2PConfig>) with Passwd strictly redacted
// (exposed only as HasPassword bool).
func (c *Client) GetP2PConfig(ctx context.Context) (*P2PConfig, error) {
	p2pEl, err := c.getP2PElem(ctx)
	if err != nil {
		return nil, err
	}
	return parseP2PElem(p2pEl), nil
}

func (c *Client) getP2PElem(ctx context.Context) (*xmlElem, error) {
	env, err := c.doOK(ctx, MsgTypeConfigGet, CodeGetP2P, 0, "")
	if err != nil {
		return nil, err
	}
	nodes, err := parseXMLFragment(env.Body.InnerXML)
	if err != nil {
		return nil, err
	}
	p2p := findElem(nodes, "P2PConfig")
	if p2p == nil {
		return nil, fmt.Errorf("seetong: GET 315 response missing <P2PConfig>")
	}
	return p2p, nil
}

func parseP2PElem(p2p *xmlElem) *P2PConfig {
	rawPass := strings.TrimSpace(p2p.AttrOr("Passwd", p2p.AttrOr("Password", "")))
	return &P2PConfig{
		Enable:      p2p.AttrBool("Enable"),
		SyncTime:    p2p.AttrBool("SyncTime"),
		User:        strings.TrimSpace(p2p.AttrOr("User", "")),
		HasPassword: rawPass != "",
	}
}

// SetP2PConfig performs a lossless read-modify-write (GET 315 -> SET 335) on
// <P2PConfig>, preserving the existing Passwd attribute when update.Passwd is
// nil and never returning the raw password in the response struct.
func (c *Client) SetP2PConfig(ctx context.Context, update P2PUpdate) (*P2PConfig, error) {
	p2pEl, err := c.getP2PElem(ctx)
	if err != nil {
		return nil, err
	}
	if update.Enable != nil {
		p2pEl.SetAttrBool("Enable", *update.Enable)
	}
	if update.SyncTime != nil {
		p2pEl.SetAttrBool("SyncTime", *update.SyncTime)
	}
	if update.User != nil {
		p2pEl.SetAttr("User", *update.User)
	}
	if update.Passwd != nil {
		p2pEl.SetAttr("Passwd", *update.Passwd)
	}

	if _, err := c.doOK(ctx, MsgTypeConfigSet, CodeSetP2P, 0, p2pEl.Serialize()); err != nil {
		return nil, err
	}
	return parseP2PElem(p2pEl), nil
}
