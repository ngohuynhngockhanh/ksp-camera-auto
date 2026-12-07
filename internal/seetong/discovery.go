package seetong

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"
)

// Seetong / Topsee UDP discovery protocol constants (UDP 3001).
const (
	DiscoveryUDPPort       = 3001
	DiscoveryBroadcastAddr = "255.255.255.255:3001"

	CodeSearchRequest = "1"
	CodeSearchReply   = "3"
)

// DiscoveredDevice holds unauthenticated metadata parsed from one UDP 3001
// SYSTEM_SEARCHIPC_MESSAGE (Msg_code="3") reply.
type DiscoveredDevice struct {
	IP                string `json:"ip"`
	MAC               string `json:"mac"`
	DeviceType        string `json:"deviceType,omitempty"`
	DeviceModule      string `json:"deviceModule,omitempty"` // e.g. "TR38Y22", "TR38Y51"
	SerialNumber      string `json:"serialNumber,omitempty"`
	DevID             string `json:"devId,omitempty"` // P2P ID (populated on TR38Y22, empty on TR38Y51)
	PTZPort           int    `json:"ptzPort"`         // default 8091
	WEBPort           int    `json:"webPort"`         // default 80
	VideoPort         int    `json:"videoPort"`       // default 554
	OSDTitle          string `json:"osdTitle,omitempty"`
	FileSystemVersion string `json:"fileSystemVersion,omitempty"`
	Netmask           string `json:"netmask,omitempty"`
	Gateway           string `json:"gateway,omitempty"`
}

// BuildSearchPacket constructs the UDP 3001 SYSTEM_SEARCHIPC_MESSAGE
// (Msg_code="1") discovery broadcast payload.
func BuildSearchPacket() []byte {
	return BuildEnvelope(MsgTypeSearchIPC, CodeSearchRequest, 0, 0, "", "")
}

// ParseSearchReply parses one UDP 3001 SYSTEM_SEARCHIPC_MESSAGE (Msg_code="3")
// datagram. Transparently handles both raw XML and 8-byte binary-framed
// (58 91 58 51) UDP datagrams, and rejects echoed Msg_code="1" search probes.
func ParseSearchReply(xmlData []byte) (*DiscoveredDevice, error) {
	data := xmlData
	// Strip optional 8-byte 58 91 58 51 frame prefix if present.
	if len(data) >= FrameHeaderSize && bytes.Equal(data[0:4], FrameMagic[:]) {
		n := binary.LittleEndian.Uint32(data[4:8])
		body := data[FrameHeaderSize:]
		if int(n) > 0 && int(n) <= len(body) {
			body = body[:n]
		}
		data = body
	}

	env, err := DecodeEnvelope(data)
	if err != nil {
		return nil, err
	}
	if !strings.EqualFold(env.Header.MsgType, MsgTypeSearchIPC) {
		return nil, fmt.Errorf("seetong: unexpected search reply Msg_type %q", env.Header.MsgType)
	}
	if strings.TrimSpace(env.Header.MsgCode) != CodeSearchReply {
		return nil, fmt.Errorf("seetong: ignoring search packet Msg_code %q (want %q)", env.Header.MsgCode, CodeSearchReply)
	}

	nodes, err := parseXMLFragment(env.Body.InnerXML)
	if err != nil {
		return nil, err
	}

	dev := &DiscoveredDevice{
		DeviceType:        findFieldValue(nodes, "DeviceType"),
		DeviceModule:      findFieldValue(nodes, "DeviceModule", "DeviceModel", "Model"),
		SerialNumber:      findFieldValue(nodes, "SerialNumber", "SerialNo"),
		DevID:             findFieldValue(nodes, "DevID", "DeviceID", "P2PID"),
		FileSystemVersion: findFieldValue(nodes, "FileSystemVersion", "Version"),
		PTZPort:           DefaultPort,
		WEBPort:           DefaultHTTPPort,
		VideoPort:         DefaultRTSPPort,
	}

	if osdRaw := findFieldValue(nodes, "OsdStr", "OSDStr", "Title"); osdRaw != "" {
		dev.OSDTitle = DecodeTitleHex(osdRaw)
	}

	if lanEl := findElem(nodes, "LANConfig"); lanEl != nil {
		dev.IP = strings.TrimSpace(lanEl.AttrOr("IPAddress", lanEl.AttrOr("IP", "")))
		dev.MAC = strings.ToLower(strings.TrimSpace(lanEl.AttrOr("MacAddress", lanEl.AttrOr("MAC", ""))))
		dev.Netmask = strings.TrimSpace(lanEl.AttrOr("Netmask", ""))
		dev.Gateway = strings.TrimSpace(lanEl.AttrOr("Gateway", ""))
	}
	if dev.IP == "" {
		dev.IP = strings.TrimSpace(findFieldValue(nodes, "IPAddress", "IP"))
	}
	if dev.MAC == "" {
		dev.MAC = strings.ToLower(strings.TrimSpace(findFieldValue(nodes, "MacAddress", "MAC")))
	}

	if saEl := findElem(nodes, "StreamAccess"); saEl != nil {
		if p := saEl.AttrInt("PTZPort", 0); p > 0 {
			dev.PTZPort = p
		}
		if p := saEl.AttrInt("WEBPort", 0); p > 0 {
			dev.WEBPort = p
		}
		if p := saEl.AttrInt("VideoPort", 0); p > 0 {
			dev.VideoPort = p
		}
	} else {
		if p, perr := strconv.Atoi(findFieldValue(nodes, "PTZPort")); perr == nil && p > 0 {
			dev.PTZPort = p
		}
		if p, perr := strconv.Atoi(findFieldValue(nodes, "WEBPort")); perr == nil && p > 0 {
			dev.WEBPort = p
		}
		if p, perr := strconv.Atoi(findFieldValue(nodes, "VideoPort")); perr == nil && p > 0 {
			dev.VideoPort = p
		}
	}

	if dev.IP == "" && dev.MAC == "" && dev.SerialNumber == "" {
		return nil, fmt.Errorf("seetong: search reply contained no device identifiers")
	}
	return dev, nil
}

// DiscoverUDP binds UDP :3001 with SO_BROADCAST | SO_REUSEADDR | SO_REUSEPORT
// (required because Seetong cameras broadcast Msg_code="3" replies back to
// 255.255.255.255:3001 rather than the sender's ephemeral port), broadcasts a
// SYSTEM_SEARCHIPC_MESSAGE (Msg_code="1") probe, and collects unique devices
// until timeout or ctx cancellation.
func DiscoverUDP(ctx context.Context, timeout time.Duration) ([]DiscoveredDevice, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if timeout <= 0 {
		timeout = 3 * time.Second
	}

	lc := net.ListenConfig{
		Control: setDiscoverySocketOpts,
	}
	pc, err := lc.ListenPacket(ctx, "udp4", fmt.Sprintf(":%d", DiscoveryUDPPort))
	if err != nil {
		return nil, fmt.Errorf("seetong: listen udp :%d: %w", DiscoveryUDPPort, err)
	}
	defer pc.Close()

	bcast, err := net.ResolveUDPAddr("udp4", DiscoveryBroadcastAddr)
	if err != nil {
		return nil, err
	}

	probe := BuildSearchPacket()
	if _, err := pc.WriteTo(probe, bcast); err != nil {
		return nil, fmt.Errorf("seetong: broadcast discovery probe: %w", err)
	}

	deadline := time.Now().Add(timeout)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	_ = pc.SetReadDeadline(deadline)
	stopCancel := context.AfterFunc(ctx, func() {
		_ = pc.SetReadDeadline(time.Now())
	})
	defer stopCancel()

	seen := make(map[string]struct{})
	var results []DiscoveredDevice
	buf := make([]byte, 65535)

	for {
		if ctx.Err() != nil {
			break
		}
		n, addr, err := pc.ReadFrom(buf)
		if err != nil {
			break
		}
		dev, perr := ParseSearchReply(buf[:n])
		if perr != nil || dev == nil {
			continue
		}
		if dev.IP == "" {
			if ua, ok := addr.(*net.UDPAddr); ok && ua.IP != nil {
				dev.IP = ua.IP.String()
			}
		}
		dedupKey := dev.SerialNumber
		if dedupKey == "" {
			dedupKey = dev.MAC
		}
		if dedupKey == "" {
			dedupKey = dev.IP
		}
		if _, exists := seen[dedupKey]; exists {
			continue
		}
		seen[dedupKey] = struct{}{}
		results = append(results, *dev)
	}

	return results, nil
}
