package tplink

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/proxy"
)

const (
	// UDP20002Magic is the 4-byte big-endian Tapo/VIGI UDP 20002 discovery header
	// magic (`version=0x02`, `reserved=0x00`, `msgType=0x0001`).
	UDP20002Magic uint32 = 0x02000001
	// UDP20002CRCSalt is placed into header bytes [12:16] before computing IEEE CRC32.
	UDP20002CRCSalt uint32 = 0x5A6B7C8D
	// UDP20002HeaderSize is the fixed 16-byte binary framing header size.
	UDP20002HeaderSize = 16
)

var (
	// ErrInvalidDiscoveryPacket indicates a malformed UDP 20002 binary frame or CRC mismatch.
	ErrInvalidDiscoveryPacket = errors.New("tplink: invalid UDP 20002 discovery packet")

	vigiLivePathRe   = regexp.MustCompile(`(?i)^/live/(\d+)/([12])/avm(?:/|$)`)
	vigiReplayPathRe = regexp.MustCompile(`(?i)^/replay/(\d+)/([12])/avm(?:/|$)`)
	legacyChStreamRe = regexp.MustCompile(`(?i)^/ch(\d+)/stream([12])(?:/|$)`)
	ipcStreamPathRe  = regexp.MustCompile(`(?i)^/stream([12])/?$`)
)

// UDP20002Header is the 16-byte big-endian binary header of Tapo/VIGI UDP 20002 packets.
type UDP20002Header struct {
	Magic  uint32
	Length uint16
	Flags  uint16
	TxID   uint32
	CRC32  uint32
}

// DiscoveredDevice describes one TP-Link Tapo or VIGI camera/NVR found over UDP 20002.
type DiscoveredDevice struct {
	IP              string
	MAC             string
	Model           string
	DeviceType      string
	FirmwareVersion string
	HardwareVersion string
	DeviceID        string
	Port            int
	IsNVR           bool
}

// StokProbeResult describes an unauthenticated HTTPS :443 / HTTP :80 stok login probe.
type StokProbeResult struct {
	Host         string
	Port         int
	Scheme       string
	ErrorCode    int
	HasNonce     bool
	EncryptTypes []string
	IsTPLink     bool
}

// BuildUDP20002Packet builds a binary-framed Tapo/VIGI UDP 20002 packet with
// standard big-endian header and IEEE CRC32 checksum (seeded with 0x5A6B7C8D).
func BuildUDP20002Packet(txID uint32, payload []byte) ([]byte, error) {
	if len(payload) > 0xFFFF {
		return nil, fmt.Errorf("tplink UDP 20002 payload too large (%d bytes)", len(payload))
	}
	pkt := make([]byte, UDP20002HeaderSize+len(payload))
	binary.BigEndian.PutUint32(pkt[0:4], UDP20002Magic)
	binary.BigEndian.PutUint16(pkt[4:6], uint16(len(payload)))
	binary.BigEndian.PutUint16(pkt[6:8], 0x0000)
	binary.BigEndian.PutUint32(pkt[8:12], txID)
	binary.BigEndian.PutUint32(pkt[12:16], UDP20002CRCSalt)
	copy(pkt[UDP20002HeaderSize:], payload)

	sum := crc32.ChecksumIEEE(pkt)
	binary.BigEndian.PutUint32(pkt[12:16], sum)
	return pkt, nil
}

// ParseUDP20002Packet validates the 16-byte Tapo/VIGI UDP 20002 header, payload
// length, and IEEE CRC32 (accepting both the standard 0x5A6B7C8D salt and zero-field
// variant), returning the parsed header and JSON payload slice.
func ParseUDP20002Packet(pkt []byte) (UDP20002Header, []byte, error) {
	if len(pkt) < UDP20002HeaderSize {
		return UDP20002Header{}, nil, fmt.Errorf("%w: packet too short (%d bytes)", ErrInvalidDiscoveryPacket, len(pkt))
	}
	hdr := UDP20002Header{
		Magic:  binary.BigEndian.Uint32(pkt[0:4]),
		Length: binary.BigEndian.Uint16(pkt[4:6]),
		Flags:  binary.BigEndian.Uint16(pkt[6:8]),
		TxID:   binary.BigEndian.Uint32(pkt[8:12]),
		CRC32:  binary.BigEndian.Uint32(pkt[12:16]),
	}
	// Accept version 0x02 packets (magic 0x02000001 or reply type 0x02000002 / 0x02000101).
	if (hdr.Magic >> 24) != 0x02 {
		return UDP20002Header{}, nil, fmt.Errorf("%w: unexpected magic 0x%08x", ErrInvalidDiscoveryPacket, hdr.Magic)
	}
	totalLen := UDP20002HeaderSize + int(hdr.Length)
	if len(pkt) < totalLen {
		return UDP20002Header{}, nil, fmt.Errorf("%w: truncated payload (have %d, want %d)", ErrInvalidDiscoveryPacket, len(pkt)-UDP20002HeaderSize, hdr.Length)
	}

	// Verify CRC32 over exact frame bytes [0:totalLen].
	checkBuf := make([]byte, totalLen)
	copy(checkBuf, pkt[:totalLen])
	binary.BigEndian.PutUint32(checkBuf[12:16], UDP20002CRCSalt)
	saltedCRC := crc32.ChecksumIEEE(checkBuf)
	if hdr.CRC32 != saltedCRC {
		// Accept zero-filled CRC field variant used on some VIGI models.
		binary.BigEndian.PutUint32(checkBuf[12:16], 0)
		zeroCRC := crc32.ChecksumIEEE(checkBuf)
		if hdr.CRC32 != zeroCRC {
			return UDP20002Header{}, nil, fmt.Errorf("%w: CRC32 mismatch (got 0x%08x, want 0x%08x)", ErrInvalidDiscoveryPacket, hdr.CRC32, saltedCRC)
		}
	}

	payload := make([]byte, hdr.Length)
	copy(payload, pkt[UDP20002HeaderSize:totalLen])
	return hdr, payload, nil
}

// ParseUDP20002DiscoveryJSON extracts TP-Link device metadata from a UDP 20002 JSON body.
func ParseUDP20002DiscoveryJSON(data []byte) (DiscoveredDevice, error) {
	var raw map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(data), &raw); err != nil {
		return DiscoveredDevice{}, fmt.Errorf("tplink discovery JSON: %w", err)
	}
	node := raw
	if res, ok := raw["result"].(map[string]any); ok {
		node = res
	}
	model := anyToString(node["device_model"])
	if model == "" {
		model = anyToString(node["model"])
	}
	devType := anyToString(node["device_type"])
	ip := anyToString(node["ip"])
	mac := anyToString(node["mac"])
	sw := anyToString(node["sw_version"])
	if sw == "" {
		sw = anyToString(node["firmware_version"])
	}
	hw := anyToString(node["hw_version"])
	devID := anyToString(node["device_id"])
	if devID == "" {
		devID = anyToString(node["dev_id"])
	}
	port := anyToInt(node["port"])
	if port <= 0 {
		port = DefaultHTTPSPort
	}
	if model == "" && ip == "" && mac == "" && devID == "" {
		return DiscoveredDevice{}, fmt.Errorf("%w: empty discovery JSON", ErrInvalidDiscoveryPacket)
	}
	return DiscoveredDevice{
		IP:              ip,
		MAC:             mac,
		Model:           model,
		DeviceType:      devType,
		FirmwareVersion: sw,
		HardwareVersion: hw,
		DeviceID:        devID,
		Port:            port,
		IsNVR:           isNVRModel(model, devType),
	}, nil
}

// DiscoverUDP20002 broadcasts a Tapo/VIGI UDP 20002 discovery probe on the LAN
// and collects unique responding devices until timeout or context cancellation.
func DiscoverUDP20002(ctx context.Context, timeout time.Duration) ([]DiscoveredDevice, error) {
	return DiscoverUDP20002OnAddr(ctx, fmt.Sprintf("255.255.255.255:%d", DiscoveryUDPPort), timeout)
}

// DiscoverUDP20002OnAddr sends a Tapo/VIGI UDP 20002 discovery probe to targetAddr
// (broadcast or unicast host:port, useful for deterministic loopback testing).
func DiscoverUDP20002OnAddr(ctx context.Context, targetAddr string, timeout time.Duration) ([]DiscoveredDevice, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	raddr, err := net.ResolveUDPAddr("udp4", targetAddr)
	if err != nil {
		return nil, fmt.Errorf("tplink discover resolve %s: %w", targetAddr, err)
	}
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: 0})
	if err != nil {
		return nil, fmt.Errorf("tplink discover listen udp4: %w", err)
	}
	defer conn.Close()

	// Tapo/VIGI UDP 20002 discovery probe JSON body.
	probeJSON := []byte(`{"params":{"rsa_key":""}}`)
	pkt, err := BuildUDP20002Packet(uint32(time.Now().UnixNano()&0xFFFFFFFF), probeJSON)
	if err != nil {
		return nil, err
	}
	if _, err := conn.WriteToUDP(pkt, raddr); err != nil {
		return nil, fmt.Errorf("tplink discover send %s: %w", targetAddr, err)
	}

	deadline := time.Now().Add(timeout)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	_ = conn.SetReadDeadline(deadline)

	stopCancel := context.AfterFunc(ctx, func() {
		_ = conn.SetReadDeadline(time.Now())
	})
	defer stopCancel()

	seen := make(map[string]bool)
	var devices []DiscoveredDevice
	buf := make([]byte, 8192)
	for {
		n, src, rerr := conn.ReadFromUDP(buf)
		if rerr != nil {
			var ne net.Error
			if errors.As(rerr, &ne) && ne.Timeout() {
				break
			}
			if ctx.Err() != nil {
				break
			}
			break
		}
		_, payload, perr := ParseUDP20002Packet(buf[:n])
		if perr != nil {
			continue
		}
		dev, derr := ParseUDP20002DiscoveryJSON(payload)
		if derr != nil {
			continue
		}
		if dev.IP == "" && src != nil && src.IP != nil {
			dev.IP = src.IP.String()
		}
		key := dev.IP + "|" + strings.ToUpper(dev.MAC)
		if seen[key] {
			continue
		}
		seen[key] = true
		devices = append(devices, dev)
	}
	return devices, nil
}

// ProbeStokHTTPS performs an unauthenticated TP-Link stok handshake probe on
// host:port (`POST /` `{"method":"login","params":{"encrypt_type":"3","username":"admin"}}`)
// and verifies the characteristic JSON `error_code` (`-40413`, `-40401`, etc.).
func ProbeStokHTTPS(ctx context.Context, host string, port int, timeout time.Duration) (*StokProbeResult, error) {
	return ProbeStokHTTPSWithDialer(ctx, host, port, timeout, nil)
}

// ProbeStokHTTPSWithDialer is ProbeStokHTTPS with an optional custom TCP dialer
// (e.g. proxy.RouterDialer).
func ProbeStokHTTPSWithDialer(ctx context.Context, host string, port int, timeout time.Duration, dialFn func(ctx context.Context, network, addr string) (net.Conn, error)) (*StokProbeResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if port <= 0 {
		port = DefaultHTTPSPort
	}
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	tr := proxy.HTTPTransportWithTimeout(nil, timeout)
	tr.TLSClientConfig = newTPLinkTLSConfig()
	if dialFn != nil {
		tr.DialContext = dialFn
	}
	hc := &http.Client{Timeout: timeout, Transport: tr}
	defer hc.CloseIdleConnections()

	scheme := "https"
	if port == DefaultHTTPPort {
		scheme = "http"
	}
	probeBody := []byte(`{"method":"login","params":{"encrypt_type":"3","username":"admin"}}`)

	doProbe := func(sch string) (*StokProbeResult, error) {
		endpoint := sch + "://" + net.JoinHostPort(strings.TrimSpace(host), strconv.Itoa(port)) + "/"
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(probeBody))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := hc.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		data, rerr := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		if rerr != nil {
			return nil, rerr
		}
		var parsed struct {
			ErrorCode *int `json:"error_code"`
			Result    struct {
				Data struct {
					Nonce       string   `json:"nonce"`
					EncryptType []string `json:"encrypt_type"`
				} `json:"data"`
			} `json:"result"`
		}
		if err := json.Unmarshal(data, &parsed); err != nil || parsed.ErrorCode == nil {
			return nil, fmt.Errorf("tplink probe %s:%d: non-stok response", host, port)
		}
		code := *parsed.ErrorCode
		isTP := code == -40413 || code == -40401 || code == -40404 || code == -40407 || code == -40101 || code == -40106 || code == -40210
		return &StokProbeResult{
			Host:         strings.TrimSpace(host),
			Port:         port,
			Scheme:       sch,
			ErrorCode:    code,
			HasNonce:     parsed.Result.Data.Nonce != "",
			EncryptTypes: parsed.Result.Data.EncryptType,
			IsTPLink:     isTP,
		}, nil
	}

	res, err := doProbe(scheme)
	if err != nil && scheme == "https" && strings.Contains(strings.ToLower(err.Error()), "http response to https client") {
		return doProbe("http")
	}
	return res, err
}

func extractRTSPPath(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if strings.Contains(s, "://") {
		if u, err := url.Parse(s); err == nil {
			s = u.Path
		}
	}
	if idx := strings.IndexByte(s, '?'); idx >= 0 {
		s = s[:idx]
	}
	if !strings.HasPrefix(s, "/") {
		s = "/" + s
	}
	return s
}

// IsTPLinkRTSPPath reports whether an RTSP URL or path matches TP-Link Tapo or
// VIGI IPC/NVR conventions:
//   - VIGI NVR live:   /live/<ch1>/1/avm, /live/<ch1>/2/avm
//   - VIGI NVR replay: /replay/<ch1>/1/avm
//   - Legacy NVR:      /ch<N>/stream1, /ch<N>/stream2
//   - Tapo / VIGI IPC: /stream1, /stream2
func IsTPLinkRTSPPath(raw string) bool {
	p := extractRTSPPath(raw)
	if p == "" {
		return false
	}
	return vigiLivePathRe.MatchString(p) ||
		vigiReplayPathRe.MatchString(p) ||
		legacyChStreamRe.MatchString(p) ||
		ipcStreamPathRe.MatchString(p)
}

// ParseChannelFromRTSP extracts the 1-based NVR channel number from VIGI NVR
// RTSP URLs/paths (`/live/<ch1>/[12]/avm`, `/replay/<ch1>/[12]/avm`, `/ch<N>/stream[12]`).
// Returns (0, false) for standalone IPC paths (`/stream1`, `/stream2`) that carry
// no multi-channel index.
func ParseChannelFromRTSP(rawURL, path string) (int, bool) {
	candidates := []string{extractRTSPPath(path), extractRTSPPath(rawURL)}
	for _, p := range candidates {
		if p == "" {
			continue
		}
		if m := vigiLivePathRe.FindStringSubmatch(p); len(m) >= 2 {
			if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
				return n, true
			}
		}
		if m := vigiReplayPathRe.FindStringSubmatch(p); len(m) >= 2 {
			if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
				return n, true
			}
		}
		if m := legacyChStreamRe.FindStringSubmatch(p); len(m) >= 2 {
			if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
				return n, true
			}
		}
	}
	return 0, false
}

// BuildRTSPLivePath constructs the TP-Link RTSP live stream path:
//   - Standalone Tapo/VIGI IPC (isNVR=false): `/stream1` (main) or `/stream2` (sub)
//   - VIGI NVR (isNVR=true): `/live/<ch1>/1/avm` (main) or `/live/<ch1>/2/avm` (sub)
func BuildRTSPLivePath(isNVR bool, channel1Based, stream int) string {
	s1 := 1
	if stream > 0 {
		s1 = 2
	}
	if !isNVR {
		return fmt.Sprintf("/stream%d", s1)
	}
	if channel1Based <= 0 {
		channel1Based = 1
	}
	return fmt.Sprintf("/live/%d/%d/avm", channel1Based, s1)
}

// BuildRTSPLiveURL constructs a full RTSP live URL with credentials for TP-Link.
func BuildRTSPLiveURL(host string, rtspPort int, user, pass string, isNVR bool, channel1Based, stream int) string {
	if rtspPort <= 0 {
		rtspPort = DefaultRTSPPort
	}
	u := &url.URL{
		Scheme: "rtsp",
		Host:   net.JoinHostPort(strings.TrimSpace(host), strconv.Itoa(rtspPort)),
	}
	if user != "" {
		u.User = url.UserPassword(user, pass)
	}
	return u.String() + BuildRTSPLivePath(isNVR, channel1Based, stream)
}

// BuildRTSPPlaybackURL constructs the VIGI NVR RTSP playback URL for [start, end]:
//
//	rtsp://<user>:<pass>@<host>:<port>/replay/<ch1>/<stream1|2>/avm?starttime=YYYYMMDDtHHMMSSz&endtime=YYYYMMDDtHHMMSSz
func BuildRTSPPlaybackURL(host string, rtspPort int, user, pass string, channel0Based, stream int, start, end time.Time) string {
	ch1 := channel0Based + 1
	if ch1 <= 0 {
		ch1 = 1
	}
	s1 := 1
	if stream > 0 {
		s1 = 2
	}
	if rtspPort <= 0 {
		rtspPort = DefaultRTSPPort
	}
	u := &url.URL{
		Scheme: "rtsp",
		Host:   net.JoinHostPort(strings.TrimSpace(host), strconv.Itoa(rtspPort)),
	}
	if user != "" {
		u.User = url.UserPassword(user, pass)
	}
	stStr := start.UTC().Format("20060102t150405z")
	etStr := end.UTC().Format("20060102t150405z")
	return u.String() + fmt.Sprintf("/replay/%d/%d/avm?starttime=%s&endtime=%s", ch1, s1, stStr, etStr)
}
