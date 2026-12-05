package hik8000

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestWireIPv4ReversedOctetVectorsAndValidation(t *testing.T) {
	vectors := []struct {
		ip      string
		wantHex string
		decoded string
	}{
		{"192.168.1.230", "e601a8c0", "192.168.1.230"},
		{"255.255.255.0", "00ffffff", "255.255.255.0"},
		{"192.168.1.1", "0101a8c0", "192.168.1.1"},
		{"8.8.4.4", "04040808", "8.8.4.4"},
		{"10.20.30.40", "281e140a", "10.20.30.40"},
		{"0.0.0.0", "00000000", ""},
		{"", "00000000", ""},
	}
	for _, tc := range vectors {
		var wire [4]byte
		if err := encodeWireIPv4(wire[:], tc.ip); err != nil {
			t.Fatalf("encodeWireIPv4(%q) unexpected error: %v", tc.ip, err)
		}
		if gotHex := hex.EncodeToString(wire[:]); gotHex != tc.wantHex {
			t.Errorf("encodeWireIPv4(%q) = %s, want %s", tc.ip, gotHex, tc.wantHex)
		}
		if gotDec := decodeWireIPv4(wire[:]); gotDec != tc.decoded {
			t.Errorf("decodeWireIPv4(%s) = %q, want %q", tc.wantHex, gotDec, tc.decoded)
		}
	}

	invalidIPs := []string{
		"not-an-ip",
		"999.168.1.1",
		"192.168.1",
		"192.168.1.1.1",
		"::1",
		"fe80::1",
		"::ffff:192.168.1.1",
		"192.168.1.256",
	}
	for _, bad := range invalidIPs {
		wire := [4]byte{0xAA, 0xBB, 0xCC, 0xDD}
		if err := encodeWireIPv4(wire[:], bad); err == nil {
			t.Errorf("encodeWireIPv4(%q) = nil, want error", bad)
		}
		if wire != ([4]byte{0xAA, 0xBB, 0xCC, 0xDD}) {
			t.Errorf("encodeWireIPv4(%q) mutated dst on error: %x", bad, wire)
		}
		if err := ValidateIPv4(bad); err == nil {
			t.Errorf("ValidateIPv4(%q) = nil, want error", bad)
		}
	}

	validMasks := []string{"255.255.255.0", "255.255.0.0", "255.0.0.0", "255.255.255.128", "255.255.255.252"}
	for _, m := range validMasks {
		if err := ValidateIPv4Mask(m); err != nil {
			t.Errorf("ValidateIPv4Mask(%q) = %v, want nil", m, err)
		}
	}
	invalidMasks := []string{"", "0.0.0.0", "255.255.255.255", "255.0.255.0", "192.168.1.1", "not-a-mask", "::ffff:255.255.255.0"}
	for _, m := range invalidMasks {
		if err := ValidateIPv4Mask(m); err == nil {
			t.Errorf("ValidateIPv4Mask(%q) = nil, want error", m)
		}
	}
}

func seedSyntheticNetCfgV30() []byte {
	buf := make([]byte, NetCfgV30Size)
	binary.BigEndian.PutUint32(buf[0x000:0x004], NetCfgV30Size)
	// NIC 0 @ 0x004: 192.168.1.230 / 255.255.255.0
	copy(buf[0x004:0x008], []byte{0xe6, 0x01, 0xa8, 0xc0})
	// Synthetic IPv6 bytes inside INTER_IPADDR (+0x04..+0x13) to confirm RMW preservation
	copy(buf[0x008:0x018], []byte{0xfe, 0x80, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0x23})
	copy(buf[0x01C:0x020], []byte{0x00, 0xff, 0xff, 0xff})
	binary.BigEndian.PutUint32(buf[0x034:0x038], 5)    // 10M/100M Auto
	binary.BigEndian.PutUint16(buf[0x038:0x03A], 8000) // wDVRPort
	binary.BigEndian.PutUint16(buf[0x03A:0x03C], 1500) // wMTU
	copy(buf[0x03C:0x042], []byte{0x02, 0x00, 0x5e, 0x10, 0x20, 0x30})
	buf[0x042] = 1 // EthernetPortNo

	// NIC 1 @ 0x044: 10.10.0.2 / 255.255.0.0
	copy(buf[0x044:0x048], []byte{0x02, 0x00, 0x0a, 0x0a})
	copy(buf[0x05C:0x060], []byte{0x00, 0x00, 0xff, 0xff})
	binary.BigEndian.PutUint16(buf[0x078:0x07A], 8000)
	binary.BigEndian.PutUint16(buf[0x07A:0x07C], 1492)
	copy(buf[0x07C:0x082], []byte{0x02, 0x00, 0x5e, 0x10, 0x20, 0x31})

	// Sentinel unknown/reserved regions to verify RMW preservation
	for i := 0x084; i < 0x0CC; i++ {
		buf[i] = byte((i * 7) & 0xFF)
	}
	buf[0x0D2] = DHCPEnabled                               // byUseDhcp = 1
	buf[0x0D3] = 0                                         // IPv6 RA
	buf[0x0D6] = 1                                         // EnableDNS
	copy(buf[0x0DC:0x0E0], []byte{0x08, 0x08, 0x08, 0x08}) // DNS1 = 8.8.8.8
	copy(buf[0x0F4:0x0F8], []byte{0x04, 0x04, 0x08, 0x08}) // DNS2 = 8.8.4.4
	copy(buf[0x10C:0x114], "resolver")
	binary.BigEndian.PutUint16(buf[0x14C:0x14E], 9090)     // wIpResolverPort
	binary.BigEndian.PutUint16(buf[0x14E:0x150], 80)       // wHttpPortNo
	copy(buf[0x16C:0x170], []byte{0x01, 0x01, 0xa8, 0xc0}) // Gateway = 192.168.1.1
	// Synthetic tail sentinel bytes (0x1D4..0x1EB)
	for i := 0x1D4; i < NetCfgV30Size; i++ {
		buf[i] = byte(0xA0 + (i - 0x1D4))
	}
	return buf
}

func TestNetCfgV30RoundTripRMWAndEncryption(t *testing.T) {
	srv := startMockHikServer(t, mockHikConfig{
		salted:       true,
		sha256Mode:   true,
		support7:     0x80, // msgEncrypt = true -> mandatory AES-128-ECB on SET_NETCFG_V30!
		encryptReply: true,
	})

	var mu sync.Mutex
	wireNet := seedSyntheticNetCfgV30()
	origRes := append([]byte(nil), wireNet[0x084:0x0CC]...)
	origTail := append([]byte(nil), wireNet[0x1D4:NetCfgV30Size]...)
	origIPv6 := append([]byte(nil), wireNet[0x008:0x018]...)
	var setEncrypted bool
	var setCount int

	srv.cmdHandler = func(conn net.Conn, cmd uint32, encrypted bool, payload []byte) (bool, uint32, []byte) {
		mu.Lock()
		defer mu.Unlock()
		switch cmd {
		case CmdGetNetCfgV30:
			return true, 1, append([]byte(nil), wireNet...)
		case CmdSetNetCfgV30:
			if len(payload) < NetCfgV30Size {
				return true, 14, nil
			}
			setEncrypted = encrypted
			setCount++
			copy(wireNet, payload[:NetCfgV30Size])
			return true, 1, nil
		default:
			return false, 0, nil
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cli, err := Dial(ctx, Options{
		Host: "127.0.0.1", Port: srv.port, Username: "admin", Password: srv.cfg.password, Timeout: 3 * time.Second,
	})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer cli.Close()

	cfg, err := cli.GetNetCfgV30(ctx)
	if err != nil {
		t.Fatalf("GetNetCfgV30: %v", err)
	}
	if cfg.NICs[0].IP != "192.168.1.230" || cfg.NICs[0].Mask != "255.255.255.0" ||
		cfg.NICs[0].DVRPort != 8000 || cfg.NICs[0].MTU != 1500 ||
		FormatMAC(cfg.NICs[0].MAC) != "02:00:5e:10:20:30" ||
		cfg.UseDHCP != DHCPEnabled || cfg.HTTPPort != 80 ||
		cfg.Gateway != "192.168.1.1" || cfg.DNS1 != "8.8.8.8" || cfg.DNS2 != "8.8.4.4" {
		t.Fatalf("GetNetCfgV30 decoded mismatch: %+v", cfg)
	}
	if cfg.NICs[1].IP != "10.10.0.2" || cfg.NICs[1].Mask != "255.255.0.0" || FormatMAC(cfg.NICs[1].MAC) != "02:00:5e:10:20:31" {
		t.Fatalf("GetNetCfgV30 NIC1 mismatch: %+v", cfg.NICs[1])
	}

	// Reject invalid IPv4 before touching network.
	badCfg := *cfg
	badCfg.NICs[0].IP = "192.168.1.999"
	if err := cli.SetNetCfgV30(ctx, &badCfg); err == nil {
		t.Fatal("SetNetCfgV30 should reject invalid IPv4")
	}
	mu.Lock()
	if setCount != 0 {
		t.Fatalf("expected 0 SET commands on invalid IPv4, got %d", setCount)
	}
	mu.Unlock()

	// Modify NIC0 to static 192.168.1.50/24, gateway 192.168.1.254, DNS 1.1.1.1 / 9.9.9.9.
	cfg.UseDHCP = DHCPDisabled
	cfg.NICs[0].IP = "192.168.1.50"
	cfg.NICs[0].Mask = "255.255.255.0"
	cfg.Gateway = "192.168.1.254"
	cfg.DNS1 = "1.1.1.1"
	cfg.DNS2 = "9.9.9.9"

	if err := cli.SetNetCfgV30(ctx, cfg); err != nil {
		t.Fatalf("SetNetCfgV30: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if !setEncrypted {
		t.Fatal("SetNetCfgV30 MUST encrypt request payload with AES-128-ECB when msgEncrypt is true")
	}
	// Verify reversed-octet wire bytes for 192.168.1.50, 255.255.255.0, 192.168.1.254, 1.1.1.1, 9.9.9.9.
	if !bytes.Equal(wireNet[0x004:0x008], []byte{50, 1, 168, 192}) {
		t.Errorf("wire NIC0 IP = %x, want 3201a8c0", wireNet[0x004:0x008])
	}
	if !bytes.Equal(wireNet[0x01C:0x020], []byte{0, 255, 255, 255}) {
		t.Errorf("wire NIC0 Mask = %x, want 00ffffff", wireNet[0x01C:0x020])
	}
	if !bytes.Equal(wireNet[0x16C:0x170], []byte{254, 1, 168, 192}) {
		t.Errorf("wire Gateway = %x, want fe01a8c0", wireNet[0x16C:0x170])
	}
	if !bytes.Equal(wireNet[0x0DC:0x0E0], []byte{1, 1, 1, 1}) || !bytes.Equal(wireNet[0x0F4:0x0F8], []byte{9, 9, 9, 9}) {
		t.Errorf("wire DNS mismatch: dns1=%x dns2=%x", wireNet[0x0DC:0x0E0], wireNet[0x0F4:0x0F8])
	}
	if wireNet[0x0D2] != DHCPDisabled {
		t.Errorf("wire byUseDhcp = %d, want 0", wireNet[0x0D2])
	}
	// Verify RMW preserved critical ports, MAC, MTU, NIC1, IPv6 slot, reserved, and tail bytes!
	if binary.BigEndian.Uint16(wireNet[0x038:0x03A]) != 8000 {
		t.Errorf("RMW clobbered wDVRPort: %d", binary.BigEndian.Uint16(wireNet[0x038:0x03A]))
	}
	if binary.BigEndian.Uint16(wireNet[0x03A:0x03C]) != 1500 {
		t.Errorf("RMW clobbered wMTU: %d", binary.BigEndian.Uint16(wireNet[0x03A:0x03C]))
	}
	if binary.BigEndian.Uint16(wireNet[0x14E:0x150]) != 80 {
		t.Errorf("RMW clobbered wHttpPortNo: %d", binary.BigEndian.Uint16(wireNet[0x14E:0x150]))
	}
	if binary.BigEndian.Uint16(wireNet[0x14C:0x14E]) != 9090 {
		t.Errorf("RMW clobbered wIpResolverPort: %d", binary.BigEndian.Uint16(wireNet[0x14C:0x14E]))
	}
	if !bytes.Equal(wireNet[0x03C:0x042], []byte{0x02, 0x00, 0x5e, 0x10, 0x20, 0x30}) {
		t.Errorf("RMW clobbered MAC: %x", wireNet[0x03C:0x042])
	}
	if !bytes.Equal(wireNet[0x008:0x018], origIPv6) {
		t.Errorf("RMW clobbered IPv6 bytes inside INTER_IPADDR")
	}
	if !bytes.Equal(wireNet[0x084:0x0CC], origRes) {
		t.Errorf("RMW clobbered reserved middle bytes")
	}
	if !bytes.Equal(wireNet[0x1D4:NetCfgV30Size], origTail) {
		t.Errorf("RMW clobbered unknown tail bytes")
	}
}

func TestNetCfgV50RoundTrip(t *testing.T) {
	srv := startMockHikServer(t, mockHikConfig{
		salted:   true,
		support7: 0x80,
	})

	wireV50 := make([]byte, NetCfgV50Size)
	copy(wireV50[:0x1D4], seedSyntheticNetCfgV30()[:0x1D4])
	binary.BigEndian.PutUint32(wireV50[0x000:0x004], NetCfgV50Size)
	copy(wireV50[0x1D4:0x1D8], []byte{99, 1, 168, 192}) // AlarmHost2 = 192.168.1.99
	binary.BigEndian.PutUint16(wireV50[0x1EC:0x1EE], 7200)
	for i := 0x1EE; i < NetCfgV50Size; i++ {
		wireV50[i] = byte((i * 3) & 0xFF)
	}
	origTail := append([]byte(nil), wireV50[0x1EE:NetCfgV50Size]...)

	var mu sync.Mutex
	var encryptedSet bool
	srv.cmdHandler = func(conn net.Conn, cmd uint32, encrypted bool, payload []byte) (bool, uint32, []byte) {
		mu.Lock()
		defer mu.Unlock()
		switch cmd {
		case CmdGetNetCfgV50:
			return true, 1, append([]byte(nil), wireV50...)
		case CmdSetNetCfgV50:
			if len(payload) < NetCfgV50Size {
				return true, 14, nil
			}
			encryptedSet = encrypted
			copy(wireV50, payload[:NetCfgV50Size])
			return true, 1, nil
		default:
			return false, 0, nil
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cli, err := Dial(ctx, Options{
		Host: "127.0.0.1", Port: srv.port, Username: "admin", Password: srv.cfg.password, Timeout: 3 * time.Second,
	})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer cli.Close()

	cfg, err := cli.GetNetCfgV50(ctx)
	if err != nil {
		t.Fatalf("GetNetCfgV50: %v", err)
	}
	if cfg.NICs[0].IP != "192.168.1.230" || cfg.UseDHCP != DHCPEnabled || cfg.AlarmHost2IP != "192.168.1.99" || cfg.AlarmHost2Port != 7200 {
		t.Fatalf("GetNetCfgV50 mismatch: %+v", cfg)
	}

	cfg.UseDHCP = DHCPDisabled
	cfg.NICs[0].IP = "192.168.10.25"
	if err := cli.SetNetCfgV50(ctx, cfg); err != nil {
		t.Fatalf("SetNetCfgV50: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if !encryptedSet {
		t.Fatal("SetNetCfgV50 MUST set AES-128-ECB encryption flag when msgEncrypt is true")
	}
	if binary.BigEndian.Uint32(wireV50[0:4]) != NetCfgV50Size {
		t.Errorf("V50 dwSize = %d, want %d", binary.BigEndian.Uint32(wireV50[0:4]), NetCfgV50Size)
	}
	if !bytes.Equal(wireV50[0x004:0x008], []byte{25, 10, 168, 192}) {
		t.Errorf("V50 wire IP = %x, want 190aa8c0", wireV50[0x004:0x008])
	}
	if !bytes.Equal(wireV50[0x1EE:NetCfgV50Size], origTail) {
		t.Error("SetNetCfgV50 RMW clobbered trailing reserved bytes")
	}
}

func seedSyntheticWiFiCfg(ssid, psk string, sec uint32, encType uint8) []byte {
	buf := make([]byte, WiFiCfgSize)
	binary.BigEndian.PutUint32(buf[0x00:0x04], WiFiCfgSize)
	copy(buf[0x04:0x08], []byte{0xe6, 0x01, 0xa8, 0xc0}) // 192.168.1.230
	copy(buf[0x08:0x0C], []byte{0x00, 0xff, 0xff, 0xff}) // 255.255.255.0
	copy(buf[0x0C:0x12], []byte{0x02, 0x00, 0x5e, 0x10, 0x20, 0x30})
	buf[0x12] = 0 // open/enabled
	buf[0x13] = 0x5A
	binary.BigEndian.PutUint32(buf[0x14:0x18], 1)        // EnableDHCP = 1
	binary.BigEndian.PutUint32(buf[0x18:0x1C], 1)        // AutoDNS = 1
	copy(buf[0x1C:0x20], []byte{0x08, 0x08, 0x08, 0x08}) // DNS1
	copy(buf[0x20:0x24], []byte{0x04, 0x04, 0x08, 0x08}) // DNS2
	copy(buf[0x24:0x28], []byte{0x01, 0x01, 0xa8, 0xc0}) // Gateway
	copy(buf[0x28:0x30], []byte{1, 2, 3, 4, 5, 6, 7, 8}) // bRes2 sentinel
	copy(buf[0x30:0x50], ssid)
	binary.BigEndian.PutUint32(buf[0x50:0x54], WiFiModeManaged)
	binary.BigEndian.PutUint32(buf[0x54:0x58], sec)
	if sec == WiFiSecurityWPAPSK || sec == WiFiSecurityWPA2PSK {
		binary.BigEndian.PutUint32(buf[0x58:0x5C], uint32(len(psk)))
		copy(buf[0x5C:0x9B], psk)
		buf[0x9B] = encType
		buf[0xE0] = WiFiKeyASCII
	}
	return buf
}

func TestWiFiCfgModesRMWAndZeroPSKLeak(t *testing.T) {
	const origSecret = "SyntheticPsk#9911"
	srv := startMockHikServer(t, mockHikConfig{
		salted:       true,
		support7:     0x80,
		encryptReply: true,
	})

	var mu sync.Mutex
	wireWiFi := seedSyntheticWiFiCfg("Lab-WiFi-5G", origSecret, WiFiSecurityWPA2PSK, WiFiEncryptAES)
	var setEnc bool
	srv.cmdHandler = func(conn net.Conn, cmd uint32, encrypted bool, payload []byte) (bool, uint32, []byte) {
		mu.Lock()
		defer mu.Unlock()
		switch cmd {
		case CmdGetWiFiCfg:
			return true, 1, append([]byte(nil), wireWiFi...)
		case CmdSetWiFiCfg:
			if len(payload) < WiFiCfgSize {
				return true, 14, nil
			}
			setEnc = encrypted
			copy(wireWiFi, payload[:WiFiCfgSize])
			return true, 1, nil
		default:
			return false, 0, nil
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cli, err := Dial(ctx, Options{
		Host: "127.0.0.1", Port: srv.port, Username: "admin", Password: srv.cfg.password, Timeout: 3 * time.Second,
	})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer cli.Close()

	// 1. GetWiFiCfg decodes fields, sets HasKey=true, NEVER exposes plaintext Key or leaks in String().
	cfg, err := cli.GetWiFiCfg(ctx)
	if err != nil {
		t.Fatalf("GetWiFiCfg: %v", err)
	}
	if cfg.SSID != "Lab-WiFi-5G" || cfg.IP != "192.168.1.230" || cfg.Mask != "255.255.255.0" ||
		cfg.Gateway != "192.168.1.1" || !cfg.EnableDHCP || !cfg.AutoDNS || cfg.CloseWiFi ||
		cfg.Security != WiFiSecurityWPA2PSK || cfg.EncryptType != WiFiEncryptAES || !cfg.HasKey {
		t.Fatalf("GetWiFiCfg mismatch: %s", cfg.String())
	}
	if cfg.Key != "" {
		t.Fatal("GetWiFiCfg MUST NOT populate plaintext Key")
	}
	if strings.Contains(cfg.String(), origSecret) {
		t.Fatal("WiFiCfg.String() leaked PSK!")
	}

	// 2. RMW with Key == "" preserves existing PSK and reserved bytes verbatim.
	cfg.EncryptType = WiFiEncryptTKIP
	if err := cli.SetWiFiCfg(ctx, cfg); err != nil {
		t.Fatalf("SetWiFiCfg RMW keep key: %v", err)
	}
	mu.Lock()
	if !setEnc {
		mu.Unlock()
		t.Fatal("SetWiFiCfg MUST encrypt request when msgEncrypt is true")
	}
	if gotPSK := string(trimAtNUL(wireWiFi[0x5C:0x9B])); gotPSK != origSecret {
		mu.Unlock()
		t.Fatalf("RMW with empty Key clobbered PSK: got len=%d", len(gotPSK))
	}
	if wireWiFi[0x9B] != WiFiEncryptTKIP {
		mu.Unlock()
		t.Fatalf("EncryptType = %d, want TKIP(1)", wireWiFi[0x9B])
	}
	if !bytes.Equal(wireWiFi[0x28:0x30], []byte{1, 2, 3, 4, 5, 6, 7, 8}) || wireWiFi[0x13] != 0x5A {
		mu.Unlock()
		t.Fatal("SetWiFiCfg RMW clobbered reserved bytes")
	}
	mu.Unlock()

	// 3. Zero PSK leak on validation error (too-short passphrase must NOT appear in error text).
	shortSecret := "Tiny99"
	bad := *cfg
	bad.Key = shortSecret
	err = cli.SetWiFiCfg(ctx, &bad)
	if err == nil {
		t.Fatal("expected error for short WPA2-PSK passphrase")
	}
	if strings.Contains(err.Error(), shortSecret) {
		t.Fatalf("error message leaked passphrase: %v", err)
	}

	// 4. Switch to WPA-PSK with a brand-new passphrase.
	const newSecret = "NewSyntheticPass2026"
	cfg.SSID = "Lab-WiFi-2G"
	cfg.Security = WiFiSecurityWPAPSK
	cfg.EncryptType = WiFiEncryptAES
	cfg.Key = newSecret
	if err := cli.SetWiFiCfg(ctx, cfg); err != nil {
		t.Fatalf("SetWiFiCfg WPA-PSK: %v", err)
	}
	mu.Lock()
	if string(trimAtNUL(wireWiFi[0x30:0x50])) != "Lab-WiFi-2G" ||
		binary.BigEndian.Uint32(wireWiFi[0x54:0x58]) != WiFiSecurityWPAPSK ||
		binary.BigEndian.Uint32(wireWiFi[0x58:0x5C]) != uint32(len(newSecret)) ||
		string(trimAtNUL(wireWiFi[0x5C:0x9B])) != newSecret {
		mu.Unlock()
		t.Fatal("SetWiFiCfg WPA-PSK wire bytes mismatch")
	}
	mu.Unlock()

	// 5. Switch to Open mode: MUST clear all key bytes 0x58..0xEC!
	cfg2, err := cli.GetWiFiCfg(ctx)
	if err != nil {
		t.Fatalf("GetWiFiCfg before Open: %v", err)
	}
	cfg2.SSID = "Guest-Open-Lab"
	cfg2.Security = WiFiSecurityOpen
	cfg2.Key = ""
	if err := cli.SetWiFiCfg(ctx, cfg2); err != nil {
		t.Fatalf("SetWiFiCfg Open: %v", err)
	}
	mu.Lock()
	if !isAllZero(wireWiFi[0x58:0xEC]) {
		mu.Unlock()
		t.Fatal("SetWiFiCfg Open mode did not clear key union bytes 0x58..0xEC")
	}
	mu.Unlock()
}

func TestGetAPInfoListMultiAP(t *testing.T) {
	srv := startMockHikServer(t, mockHikConfig{step1Base64: true, salted: true})

	apBuf := make([]byte, APInfoListSize)
	binary.BigEndian.PutUint32(apBuf[0x00:0x04], APInfoListSize)
	binary.BigEndian.PutUint32(apBuf[0x04:0x08], 3)

	writeAP := func(idx int, ssid string, mode, sec, ch, sig, spd uint32) {
		e := apBuf[8+idx*APInfoEntrySize : 8+(idx+1)*APInfoEntrySize]
		copy(e[0x00:0x20], ssid)
		binary.BigEndian.PutUint32(e[0x20:0x24], mode)
		binary.BigEndian.PutUint32(e[0x24:0x28], sec)
		binary.BigEndian.PutUint32(e[0x28:0x2C], ch)
		binary.BigEndian.PutUint32(e[0x2C:0x30], sig)
		binary.BigEndian.PutUint32(e[0x30:0x34], spd)
	}
	writeAP(0, "Lab-5G", WiFiModeManaged, WiFiSecurityWPA2PSK, 149, 92, 150)
	writeAP(1, "Lab-2G", WiFiModeManaged, WiFiSecurityWPAPSK, 6, 68, 72)
	writeAP(2, "Guest-Open", WiFiModeManaged, WiFiSecurityOpen, 11, 35, 54)

	srv.cmdHandler = func(conn net.Conn, cmd uint32, encrypted bool, payload []byte) (bool, uint32, []byte) {
		if cmd == CmdGetAPInfoList {
			return true, 1, apBuf
		}
		return false, 0, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cli, err := Dial(ctx, Options{
		Host: "127.0.0.1", Port: srv.port, Username: "admin", Password: srv.cfg.password, Timeout: 3 * time.Second,
	})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer cli.Close()

	aps, err := cli.GetAPInfoList(ctx)
	if err != nil {
		t.Fatalf("GetAPInfoList: %v", err)
	}
	if len(aps) != 3 {
		t.Fatalf("len(aps) = %d, want 3", len(aps))
	}
	if aps[0].SSID != "Lab-5G" || aps[0].Security != WiFiSecurityWPA2PSK || aps[0].Channel != 149 || aps[0].SignalStrength != 92 || aps[0].Speed != 150 {
		t.Errorf("ap[0] mismatch: %+v", aps[0])
	}
	if aps[2].SSID != "Guest-Open" || aps[2].Security != WiFiSecurityOpen || aps[2].SignalStrength != 35 {
		t.Errorf("ap[2] mismatch: %+v", aps[2])
	}

	// Regression: malformed dwCount=0xFFFFFFFF must clamp as uint32 (never overflow signed int on 32-bit ARM).
	overflowBuf := make([]byte, APInfoListSize)
	binary.BigEndian.PutUint32(overflowBuf[0x00:0x04], APInfoListSize)
	binary.BigEndian.PutUint32(overflowBuf[0x04:0x08], 0xFFFFFFFF)
	clamped, err := parseAPInfoList(overflowBuf)
	if err != nil {
		t.Fatalf("parseAPInfoList(0xFFFFFFFF) unexpected error: %v", err)
	}
	if len(clamped) != APInfoMaxEntries {
		t.Fatalf("parseAPInfoList(0xFFFFFFFF) len = %d, want %d", len(clamped), APInfoMaxEntries)
	}
	shortOverflow := make([]byte, 8+2*APInfoEntrySize)
	binary.BigEndian.PutUint32(shortOverflow[0x04:0x08], 0xFFFFFFFF)
	clampedShort, err := parseAPInfoList(shortOverflow)
	if err != nil || len(clampedShort) != 2 {
		t.Fatalf("parseAPInfoList short 0xFFFFFFFF = (%d, %v), want (2, nil)", len(clampedShort), err)
	}
}

func TestGetWiFiStatusBothDwSizeVariantsAndRTSPCfg(t *testing.T) {
	srv := startMockHikServer(t, mockHikConfig{step1Base64: true, salted: true})

	var mu sync.Mutex
	var useEZVIZQuirk bool
	var curStatus uint8 = WiFiStatusConnected
	var errCode uint32
	var gotChannel uint32

	srv.cmdHandler = func(conn net.Conn, cmd uint32, encrypted bool, payload []byte) (bool, uint32, []byte) {
		mu.Lock()
		defer mu.Unlock()
		switch cmd {
		case CmdGetWiFiStatus:
			if len(payload) < 4 {
				return true, 14, nil
			}
			gotChannel = binary.BigEndian.Uint32(payload[0:4])
			buf := make([]byte, WiFiStatusSize)
			if useEZVIZQuirk {
				// Live EZVIZ CS-H6c quirk: BE16(256) + 2 zero bytes = [01 00 00 00]
				buf[0], buf[1], buf[2], buf[3] = 0x01, 0x00, 0x00, 0x00
			} else {
				// Standard BE32(256) = [00 00 01 00]
				binary.BigEndian.PutUint32(buf[0:4], WiFiStatusSize)
			}
			buf[0x04] = curStatus
			binary.BigEndian.PutUint32(buf[0x08:0x0C], errCode)
			return true, 1, buf

		case CmdGetRTSPCfg:
			buf := make([]byte, RTSPCfgSize)
			binary.BigEndian.PutUint32(buf[0x00:0x04], RTSPCfgSize)
			binary.BigEndian.PutUint16(buf[0x04:0x06], 554)
			binary.BigEndian.PutUint16(buf[0x2E:0x30], 322)
			return true, 1, buf
		default:
			return false, 0, nil
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cli, err := Dial(ctx, Options{
		Host: "127.0.0.1", Port: srv.port, Username: "admin", Password: srv.cfg.password, Timeout: 3 * time.Second,
	})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer cli.Close()

	// Variant A: standard BE32(256) [00 00 01 00]
	st1, err := cli.GetWiFiStatus(ctx, 1)
	if err != nil {
		t.Fatalf("GetWiFiStatus standard dwSize: %v", err)
	}
	if st1.CurStatus != WiFiStatusConnected || st1.ErrorCode != 0 {
		t.Fatalf("st1 = %+v", st1)
	}
	mu.Lock()
	if gotChannel != 1 {
		mu.Unlock()
		t.Fatalf("GetWiFiStatus sent channel %d, want 1", gotChannel)
	}

	// Variant B: live EZVIZ BE16(256)+0000 [01 00 00 00]
	useEZVIZQuirk = true
	curStatus = WiFiStatusUnconnected
	errCode = 1 // auth error
	mu.Unlock()

	st2, err := cli.GetWiFiStatus(ctx, 0)
	if err != nil {
		t.Fatalf("GetWiFiStatus EZVIZ quirk dwSize: %v", err)
	}
	if st2.CurStatus != WiFiStatusUnconnected || st2.ErrorCode != 1 {
		t.Fatalf("st2 = %+v, want Unconnected/errCode=1", st2)
	}

	// Reject bogus dwSize header
	bogus := make([]byte, WiFiStatusSize)
	bogus[0], bogus[1], bogus[2], bogus[3] = 0xDE, 0xAD, 0xBE, 0xEF
	if _, err := parseWiFiStatus(bogus); err == nil {
		t.Fatal("parseWiFiStatus should reject bogus dwSize")
	}

	// GetRTSPCfg
	rtsp, err := cli.GetRTSPCfg(ctx)
	if err != nil {
		t.Fatalf("GetRTSPCfg: %v", err)
	}
	if rtsp.Port != 554 || rtsp.RTSPSPort != 322 {
		t.Fatalf("GetRTSPCfg = %+v, want Port=554 RTSPSPort=322", rtsp)
	}
}

func TestPostWriteSocketDropWrapsSentinel(t *testing.T) {
	srv := startMockHikServer(t, mockHikConfig{step1Base64: true, salted: true})
	srv.cmdHandler = func(conn net.Conn, cmd uint32, encrypted bool, payload []byte) (bool, uint32, []byte) {
		if cmd == CmdSetNetCfgV30 {
			// Simulate camera immediately bouncing NIC without replying.
			_ = conn.Close()
			return true, 0, nil
		}
		return false, 0, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cli, err := Dial(ctx, Options{
		Host: "127.0.0.1", Port: srv.port, Username: "admin", Password: srv.cfg.password, Timeout: 3 * time.Second,
	})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer cli.Close()

	cfg, _ := parseNetCfgV30(seedSyntheticNetCfgV30())
	err = cli.SetNetCfgV30(ctx, cfg)
	if !errors.Is(err, ErrConnectionDroppedAfterWrite) {
		t.Fatalf("expected ErrConnectionDroppedAfterWrite, got: %v", err)
	}
}

func TestWiFiCfgWEPHexAndGuards(t *testing.T) {
	// Hex 64-char PSK roundtrip & invalid hex rejection without leaking secret
	hexKey := strings.Repeat("a1b2c3d4", 8)
	cfg := &WiFiCfg{
		SSID:        "Lab-Hex",
		Mode:        WiFiModeManaged,
		Security:    WiFiSecurityWPA2PSK,
		EncryptType: WiFiEncryptAES,
		KeyType:     WiFiKeyHex,
		Key:         hexKey,
	}
	wire, err := marshalWiFiCfg(cfg)
	if err != nil {
		t.Fatalf("marshalWiFiCfg hex PSK: %v", err)
	}
	if wire[0xE0] != WiFiKeyHex || string(trimAtNUL(wire[0x9C:0xE0])) != hexKey {
		t.Fatalf("hex PSK not written to sNewKeyInfo/byKeyType")
	}
	parsed, err := parseWiFiCfg(wire)
	if err != nil || !parsed.HasKey || parsed.Key != "" || parsed.KeyType != WiFiKeyHex {
		t.Fatalf("parseWiFiCfg hex PSK = (%s, %v)", parsed.String(), err)
	}

	badHex := "zzzz" + strings.Repeat("0", 60)
	cfg.Key = badHex
	err = func() error { _, e := marshalWiFiCfg(cfg); return e }()
	if err == nil || strings.Contains(err.Error(), badHex) {
		t.Fatalf("bad hex PSK err = %v (must fail without leaking key)", err)
	}

	// WEP slot 2 roundtrip
	wepCfg := &WiFiCfg{
		SSID:       "Lab-WEP",
		Security:   WiFiSecurityWEP,
		WEPAuth:    1,
		WEPKeyLen:  1,
		WEPKeyType: 1,
		WEPActive:  2,
		Key:        "SyntheticWep1",
	}
	wepWire, err := marshalWiFiCfg(wepCfg)
	if err != nil {
		t.Fatalf("marshalWiFiCfg WEP: %v", err)
	}
	parsedWEP, err := parseWiFiCfg(wepWire)
	if err != nil || !parsedWEP.HasKey || parsedWEP.Key != "" || parsedWEP.WEPActive != 2 {
		t.Fatalf("parseWiFiCfg WEP = (%s, %v)", parsedWEP.String(), err)
	}
	// WEP RMW keeping existing key when Key == ""
	if _, err := marshalWiFiCfg(parsedWEP); err != nil {
		t.Fatalf("marshalWiFiCfg WEP RMW: %v", err)
	}

	// Empty Key without Raw on WPA2-PSK must fail when Wi-Fi is open/enabled.
	if _, err := marshalWiFiCfg(&WiFiCfg{SSID: "NoKeyAP", Security: WiFiSecurityWPA2PSK}); err == nil {
		t.Fatal("expected error when WPA2-PSK has neither Key nor Raw PSK")
	}
	// Closing Wi-Fi without specifying a new key is permitted.
	if _, err := marshalWiFiCfg(&WiFiCfg{CloseWiFi: true, Security: WiFiSecurityWPA2PSK}); err != nil {
		t.Fatalf("CloseWiFi=true without new key should succeed, got: %v", err)
	}
}
