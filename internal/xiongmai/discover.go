package xiongmai

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net"
	"sort"
	"strings"
	"time"
)

// Xiongmai Sofia UDP broadcast discovery constants (UDP 34569, MsgID 1530 / 1531).
const (
	DiscoverUDPPort       = 34569
	DiscoverBroadcastAddr = "255.255.255.255:34569"
	MsgIPSearchReq uint16 = 1530
	MsgIPSearchRsp uint16 = 1531
)

// DiscoveredDevice holds unauthenticated metadata parsed from one Sofia UDP
// :34569 MsgID 1531 (IPSearch) broadcast reply.
type DiscoveredDevice struct {
	IP          string `json:"ip"`
	Submask     string `json:"submask,omitempty"`
	Gateway     string `json:"gateway,omitempty"`
	MAC         string `json:"mac,omitempty"`
	HostName    string `json:"hostName,omitempty"`
	TCPPort     int    `json:"tcpPort"`
	HTTPPort    int    `json:"httpPort,omitempty"`
	UDPPort     int    `json:"udpPort,omitempty"`
	SSLPort     int    `json:"sslPort,omitempty"`
	SerialNo    string `json:"serialNo,omitempty"`
	Version     string `json:"version,omitempty"`
	BuildDate   string `json:"buildDate,omitempty"`
	DeviceType  int    `json:"deviceType"`
	DeviceModel string `json:"deviceModel,omitempty"`
	ChannelNum  int    `json:"channelNum,omitempty"`
}

// DeviceTypeName converts Xiongmai's integer DeviceType enum into a short label.
func DeviceTypeName(dt int) string {
	switch dt {
	case 0:
		return "IPC"
	case 1:
		return "DVR"
	case 2:
		return "HVR"
	case 3:
		return "NVR"
	case 4:
		return "HVR/NVR"
	default:
		return ""
	}
}

// BuildDiscoverPacket builds the 20-byte Sofia IPSearch probe (MsgID 1530, empty body).
func BuildDiscoverPacket() []byte {
	var pkt [sofiaHeaderLen]byte
	pkt[0] = 0xFF
	pkt[1] = 0x01
	binary.LittleEndian.PutUint16(pkt[14:16], MsgIPSearchReq)
	return pkt[:]
}

func decodeXMIPField(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if strings.HasPrefix(s, "0x") || strings.HasPrefix(s, "0X") {
		if dec, err := HexIPToDecIP(s); err == nil {
			return dec
		}
		return ""
	}
	if ip := net.ParseIP(s).To4(); ip != nil {
		return ip.String()
	}
	return ""
}

// ParseDiscoverReply parses one UDP :34569 Sofia MsgID 1531 (IPSearch) reply
// datagram. Echoed MsgID 1530 probes and non-Sofia datagrams are rejected.
func ParseDiscoverReply(pkt []byte, fallbackIP string) (*DiscoveredDevice, error) {
	if len(pkt) < sofiaHeaderLen || pkt[0] != 0xFF {
		return nil, fmt.Errorf("xiongmai discover: invalid Sofia header")
	}
	msgID := binary.LittleEndian.Uint16(pkt[14:16])
	if msgID != MsgIPSearchRsp {
		return nil, fmt.Errorf("xiongmai discover: ignoring MsgID %d (want %d)", msgID, MsgIPSearchRsp)
	}
	dataLen := binary.LittleEndian.Uint32(pkt[16:20])
	body := pkt[sofiaHeaderLen:]
	if dataLen > 0 && int(dataLen) <= len(body) {
		body = body[:dataLen]
	}
	body = bytes.TrimRight(body, "\x00\r\n ")
	if len(body) == 0 {
		return nil, fmt.Errorf("xiongmai discover: empty 1531 reply body")
	}

	var root map[string]any
	if err := json.Unmarshal(body, &root); err != nil {
		return nil, fmt.Errorf("xiongmai discover: decode JSON: %w", err)
	}
	nc, _ := root["NetWork.NetCommon"].(map[string]any)
	if nc == nil {
		// Fallback for firmware variants that return fields at top level.
		nc = root
	}

	ip := decodeXMIPField(stringFieldAny(nc, "HostIP"))
	if ip == "" || ip == "0.0.0.0" {
		ip = strings.TrimSpace(fallbackIP)
	}
	if ip == "" {
		return nil, fmt.Errorf("xiongmai discover: reply missing HostIP")
	}

	tcpPort := intFieldAny(nc, "TCPPort")
	if tcpPort <= 0 {
		tcpPort = DefaultSofiaPort
	}
	devType := intFieldAny(nc, "DeviceType")
	model := strings.TrimSpace(stringFieldAny(nc, "DeviceModel", "HardWare", "Hardware"))
	if model == "" {
		model = DeviceTypeName(devType)
	}

	return &DiscoveredDevice{
		IP:          ip,
		Submask:     decodeXMIPField(stringFieldAny(nc, "Submask")),
		Gateway:     decodeXMIPField(stringFieldAny(nc, "GateWay", "Gateway")),
		MAC:         strings.ToLower(strings.TrimSpace(stringFieldAny(nc, "MAC"))),
		HostName:    strings.TrimSpace(stringFieldAny(nc, "HostName")),
		TCPPort:     tcpPort,
		HTTPPort:    intFieldAny(nc, "HttpPort", "HTTPPort"),
		UDPPort:     intFieldAny(nc, "UDPPort"),
		SSLPort:     intFieldAny(nc, "SSLPort"),
		SerialNo:    strings.TrimSpace(stringFieldAny(nc, "SN", "SerialNo")),
		Version:     strings.TrimSpace(stringFieldAny(nc, "Version", "SoftWareVersion")),
		BuildDate:   strings.TrimSpace(stringFieldAny(nc, "BuildDate", "BuildTime")),
		DeviceType:  devType,
		DeviceModel: model,
		ChannelNum:  intFieldAny(nc, "ChannelNum"),
	}, nil
}

// DiscoverUDP binds UDP :34569 with SO_REUSEADDR/SO_REUSEPORT + SO_BROADCAST
// (required because Xiongmai cameras/NVRs broadcast MsgID 1531 replies to
// destination port 34569 rather than the sender's ephemeral port), falling back
// to :0 only if binding :34569 fails. It broadcasts a Sofia MsgID 1530 IPSearch
// packet and returns deduplicated devices sorted by IP.
func DiscoverUDP(ctx context.Context, timeout time.Duration) ([]DiscoveredDevice, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if timeout <= 0 {
		timeout = 2 * time.Second
	}

	lc := net.ListenConfig{
		Control: setXMDiscoverySocketOpts,
	}
	pc, err := lc.ListenPacket(ctx, "udp4", fmt.Sprintf(":%d", DiscoverUDPPort))
	if err != nil {
		// Fallback to ephemeral port only if :34569 cannot be bound.
		pc, err = lc.ListenPacket(ctx, "udp4", ":0")
		if err != nil {
			return nil, fmt.Errorf("xiongmai discover: listen udp: %w", err)
		}
	}
	defer pc.Close()

	probe := BuildDiscoverPacket()
	sent := false
	for _, dst := range discoverBroadcastTargets() {
		if _, werr := pc.WriteTo(probe, dst); werr == nil {
			sent = true
		}
	}
	if !sent {
		return nil, fmt.Errorf("xiongmai discover: failed to broadcast IPSearch probe on UDP %d", DiscoverUDPPort)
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
	buf := make([]byte, 8192)
	for {
		if ctx.Err() != nil {
			break
		}
		n, addr, rerr := pc.ReadFrom(buf)
		if rerr != nil {
			break
		}
		var fallbackIP string
		if ua, ok := addr.(*net.UDPAddr); ok && ua.IP != nil {
			fallbackIP = ua.IP.String()
		}
		dev, perr := ParseDiscoverReply(buf[:n], fallbackIP)
		if perr != nil || dev == nil {
			continue
		}
		dedupKey := dev.SerialNo
		if dedupKey == "" {
			dedupKey = dev.MAC
		}
		if dedupKey == "" {
			dedupKey = dev.IP
		}
		if _, dup := seen[dedupKey]; dup {
			continue
		}
		seen[dedupKey] = struct{}{}
		results = append(results, *dev)
	}

	sort.Slice(results, func(i, j int) bool {
		a, b := net.ParseIP(results[i].IP).To16(), net.ParseIP(results[j].IP).To16()
		if a == nil || b == nil {
			return results[i].IP < results[j].IP
		}
		return bytes.Compare(a, b) < 0
	})
	return results, nil
}

func discoverBroadcastTargets() []*net.UDPAddr {
	seen := map[string]bool{
		net.IPv4bcast.String(): true,
	}
	targets := []*net.UDPAddr{
		{IP: net.IPv4bcast, Port: DiscoverUDPPort},
	}
	ifaces, err := net.Interfaces()
	if err != nil {
		return targets
	}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagBroadcast == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipNet, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip4 := ipNet.IP.To4()
			if ip4 == nil || len(ipNet.Mask) != 4 {
				continue
			}
			bcast := make(net.IP, 4)
			for i := 0; i < 4; i++ {
				bcast[i] = ip4[i] | ^ipNet.Mask[i]
			}
			key := bcast.String()
			if !seen[key] {
				seen[key] = true
				targets = append(targets, &net.UDPAddr{IP: bcast, Port: DiscoverUDPPort})
			}
		}
	}
	return targets
}
