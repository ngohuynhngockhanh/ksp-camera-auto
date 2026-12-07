package hik8000

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

const testFixtureVerifCode = "Z9X8C7"

// ============================================================================
// 1. EzvizAccessCfg (0x00113420 / 0x00113421, 516B BE16, ch=1, forceEncrypt=true)
// ============================================================================

func seedRealisticEzvizAccessBytes() [EzvizAccessCfgSize]byte {
	var b [EzvizAccessCfgSize]byte
	// Non-zero sentinel pattern so RMW tests prove every untouched byte survives verbatim.
	for i := range b {
		b[i] = byte(0x50 ^ (i & 0x3F))
	}
	// CRITICAL: BE16(0x0204) at [0:2] + 0x00, 0x00 at [2:4].
	binary.BigEndian.PutUint16(b[0x00:0x02], EzvizAccessCfgSize)
	b[0x02] = 0
	b[0x03] = 0

	b[0x04] = 1 // byEnable
	b[0x05] = EzvizStatusOnline
	b[0x06] = EzvizRedirectYes
	clear(b[0x07:0x47])
	copy(b[0x07:0x47], "litedev.ezvizlife.com")
	b[0x47] = 0xFF
	clear(b[0x48:0x68])
	copy(b[0x48:0x68], testFixtureVerifCode)
	b[0x68] = EzvizNetModeAuto
	b[0x69] = 0 // byOfflineStatus (read-only)
	b[0x6A] = 1 // byEnableTiming
	b[0x6B] = 0x77
	// Sensitive byOperateCode [0x6C:0xAC] filled with sentinel pattern from loop.
	return b
}

func TestEzvizAccessCfgParseMarshalOffsetsRedactionAndRMW(t *testing.T) {
	orig := seedRealisticEzvizAccessBytes()

	cfg, err := parseEzvizAccessCfg(orig[:])
	if err != nil {
		t.Fatalf("parseEzvizAccessCfg: %v", err)
	}
	if !cfg.Enabled || cfg.DevStatus != EzvizStatusOnline || cfg.AllowRedirect != EzvizRedirectYes {
		t.Fatalf("basic flags mismatch: %+v", cfg)
	}
	if cfg.Domain != "litedev.ezvizlife.com" {
		t.Fatalf("Domain = %q, want litedev.ezvizlife.com", cfg.Domain)
	}
	if cfg.NetMode != EzvizNetModeAuto || cfg.OfflineStatus != 0 || !cfg.EnableTiming {
		t.Fatalf("netMode/timing mismatch: %+v", cfg)
	}
	if !cfg.HasVerifCode {
		t.Fatalf("HasVerifCode = false, want true")
	}

	// SECURITY INVARIANT: raw verification code must NEVER be populated on GET,
	// exposed in String(), or serialized in JSON.
	if cfg.SetVerifCode != "" {
		t.Fatalf("SetVerifCode must remain empty on GET")
	}
	if strings.Contains(cfg.String(), testFixtureVerifCode) {
		t.Fatalf("String() leaked verification code: %s", cfg.String())
	}
	js, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	if bytes.Contains(js, []byte(testFixtureVerifCode)) {
		t.Fatalf("JSON leaked verification code: %s", string(js))
	}
	if bytes.Contains(js, []byte("Raw")) || bytes.Contains(js, []byte("SetVerifCode")) {
		t.Fatalf("JSON unexpectedly exposed hidden field: %s", string(js))
	}

	// Lossless RMW without setting SetVerifCode must preserve existing verification code,
	// operate code (0x6C..0xAB), offline status (0x69), and tail bytes (0xAC..0x203).
	cfg.Enabled = false
	cfg.Domain = "dev.ezviz7.com"
	cfg.NetMode = EzvizNetModeWired
	cfg.EnableTiming = false
	out, err := marshalEzvizAccessCfg(cfg)
	if err != nil {
		t.Fatalf("marshalEzvizAccessCfg: %v", err)
	}
	if len(out) != EzvizAccessCfgSize {
		t.Fatalf("marshaled len = %d, want %d", len(out), EzvizAccessCfgSize)
	}
	// Verify BE16(0x0204) header + 0x00,0x00 (NOT BE32!).
	if out[0] != 0x02 || out[1] != 0x04 || out[2] != 0x00 || out[3] != 0x00 {
		t.Fatalf("header = %x, want 02040000", out[0:4])
	}
	if out[0x04] != 0 || out[0x68] != EzvizNetModeWired || out[0x6A] != 0 {
		t.Fatalf("mutated bytes wrong: enable=%d netMode=%d timing=%d", out[0x04], out[0x68], out[0x6A])
	}
	if out[0x47] != 0xFF {
		t.Fatalf("0x47 marker = 0x%02x, want 0xFF", out[0x47])
	}
	if got := string(trimAtNUL(out[0x07:0x47])); got != "dev.ezviz7.com" {
		t.Fatalf("domain on wire = %q, want dev.ezviz7.com", got)
	}
	if !bytes.Equal(out[0x48:0x68], orig[0x48:0x68]) {
		t.Fatalf("existing verification code bytes were clobbered when SetVerifCode was empty")
	}
	if out[0x69] != orig[0x69] || out[0x6B] != orig[0x6B] {
		t.Fatalf("read-only/reserved bytes 0x69/0x6B clobbered")
	}
	if !bytes.Equal(out[0x6C:], orig[0x6C:]) {
		t.Fatalf("operate code or tail reserved bytes 0x6C..0x203 clobbered during RMW")
	}

	// Explicit SetVerifCode writes new code cleanly, never echoing in String() or JSON.
	newCode := "NEW987"
	cfg.SetVerifCode = newCode
	if strings.Contains(cfg.String(), newCode) {
		t.Fatalf("String() leaked write-only SetVerifCode")
	}
	js2, _ := json.Marshal(cfg)
	if bytes.Contains(js2, []byte(newCode)) {
		t.Fatalf("JSON leaked write-only SetVerifCode")
	}
	out2, err := marshalEzvizAccessCfg(cfg)
	if err != nil {
		t.Fatalf("marshalEzvizAccessCfg(newCode): %v", err)
	}
	if got := string(trimAtNUL(out2[0x48:0x68])); got != newCode {
		t.Fatalf("updated verification code wire bytes mismatch")
	}
}

func TestEzvizAccessCfgValidationAndErrors(t *testing.T) {
	if _, err := parseEzvizAccessCfg(make([]byte, EzvizAccessCfgSize-1)); err == nil {
		t.Fatalf("expected short payload error")
	}
	badHdr := make([]byte, EzvizAccessCfgSize)
	binary.BigEndian.PutUint16(badHdr[0:2], 0x0010)
	if _, err := parseEzvizAccessCfg(badHdr); err == nil {
		t.Fatalf("expected bad BE16 header error")
	}
	if _, err := marshalEzvizAccessCfg(nil); err == nil {
		t.Fatalf("expected nil cfg error")
	}
	if _, err := marshalEzvizAccessCfg(&EzvizAccessCfg{Domain: strings.Repeat("a", ezvizDomainMaxLen+1)}); err == nil {
		t.Fatalf("expected oversized domain error")
	}
	oversizedSecret := strings.Repeat("Q", ezvizVerifMaxLen+1)
	if _, err := marshalEzvizAccessCfg(&EzvizAccessCfg{SetVerifCode: oversizedSecret}); err == nil {
		t.Fatalf("expected oversized verification code error")
	} else if strings.Contains(err.Error(), oversizedSecret) {
		t.Fatalf("error echoed verification code: %v", err)
	}
	var nilCfg *EzvizAccessCfg
	if nilCfg.String() != "<nil>" {
		t.Fatalf("nil String() = %q", nilCfg.String())
	}
}

func TestGetSetEzvizAccessCfg_ForceEncryptAndChannel(t *testing.T) {
	cases := []struct {
		name     string
		support7 byte
		wantEnc  bool
	}{
		{"HikvisionMsgEncryptOn", 0x80, true},
		{"EZVIZMsgEncryptOff", 0x02, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := startMockHikServer(t, mockHikConfig{
				support7:     tc.support7,
				encryptReply: tc.wantEnc,
			})
			buf := seedRealisticEzvizAccessBytes()
			var mu sync.Mutex
			var getEnc, setEnc bool
			var getCh, setCh uint32
			srv.cmdHandler = func(_ net.Conn, cmd uint32, encrypted bool, payload []byte) (bool, uint32, []byte) {
				mu.Lock()
				defer mu.Unlock()
				wantLen := func(n int) int {
					if encrypted {
						return (n + 15) &^ 15
					}
					return n
				}
				switch cmd {
				case CmdGetEzvizAccessCfg:
					getEnc = encrypted
					if len(payload) != wantLen(4) {
						return true, 7, nil
					}
					getCh = binary.BigEndian.Uint32(payload[0:4])
					return true, 1, append([]byte(nil), buf[:]...)
				case CmdSetEzvizAccessCfg:
					setEnc = encrypted
					if len(payload) != wantLen(4+EzvizAccessCfgSize) {
						return true, 14, nil
					}
					setCh = binary.BigEndian.Uint32(payload[0:4])
					if payload[4] != 0x02 || payload[5] != 0x04 || payload[6] != 0x00 || payload[7] != 0x00 {
						return true, 14, nil
					}
					copy(buf[:], payload[4:4+EzvizAccessCfgSize])
					return true, 1, nil
				}
				return false, 0, nil
			}

			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			cli, err := Dial(ctx, Options{Host: "127.0.0.1", Port: srv.port, Username: "admin", Password: srv.cfg.password})
			if err != nil {
				t.Fatalf("Dial: %v", err)
			}
			defer cli.Close()

			if _, err := cli.GetEzvizAccessCfg(ctx, 0); err == nil {
				t.Fatalf("expected invalid channel=0 error on GET")
			}
			if err := cli.SetEzvizAccessCfg(ctx, 0, &EzvizAccessCfg{}); err == nil {
				t.Fatalf("expected invalid channel=0 error on SET")
			}

			cfg, err := cli.GetEzvizAccessCfg(ctx, 1)
			if err != nil {
				t.Fatalf("GetEzvizAccessCfg: %v", err)
			}
			if getCh != 1 || getEnc != tc.wantEnc {
				t.Fatalf("GET framing: ch=%d enc=%v, want ch=1 enc=%v", getCh, getEnc, tc.wantEnc)
			}
			cfg.Enabled = false
			cfg.Domain = "cloud.example.net"
			if err := cli.SetEzvizAccessCfg(ctx, 1, cfg); err != nil {
				t.Fatalf("SetEzvizAccessCfg: %v", err)
			}
			if setCh != 1 || setEnc != tc.wantEnc {
				t.Fatalf("SET framing: ch=%d enc=%v, want ch=1 enc=%v", setCh, setEnc, tc.wantEnc)
			}
			if buf[0x04] != 0 || string(trimAtNUL(buf[0x07:0x47])) != "cloud.example.net" {
				t.Fatalf("server buffer not updated properly")
			}
		})
	}
}

// ============================================================================
// 2. RTSP Port Configuration SET (0x00020C03, 60B BE32, ch=0, unencrypted)
// ============================================================================

func TestSetRTSPCfgAndSetRTSPPortRMW(t *testing.T) {
	srv := startMockHikServer(t, mockHikConfig{support7: 0x80})
	var rtspBuf [RTSPCfgSize]byte
	for i := range rtspBuf {
		rtspBuf[i] = byte(0xC0 ^ (i & 0x1F))
	}
	binary.BigEndian.PutUint32(rtspBuf[0x00:0x04], RTSPCfgSize)
	binary.BigEndian.PutUint16(rtspBuf[0x04:0x06], 554)
	binary.BigEndian.PutUint16(rtspBuf[0x2E:0x30], 322)
	orig := rtspBuf

	var mu sync.Mutex
	var getEnc, setEnc bool
	var getLen, setLen int
	srv.cmdHandler = func(_ net.Conn, cmd uint32, encrypted bool, payload []byte) (bool, uint32, []byte) {
		mu.Lock()
		defer mu.Unlock()
		switch cmd {
		case CmdGetRTSPCfg:
			getEnc = encrypted
			getLen = len(payload)
			return true, 1, append([]byte(nil), rtspBuf[:]...)
		case CmdSetRTSPCfg:
			setEnc = encrypted
			setLen = len(payload)
			if len(payload) != RTSPCfgSize || binary.BigEndian.Uint32(payload[0:4]) != RTSPCfgSize {
				return true, 14, nil
			}
			copy(rtspBuf[:], payload)
			return true, 1, nil
		}
		return false, 0, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cli, err := Dial(ctx, Options{Host: "127.0.0.1", Port: srv.port, Username: "admin", Password: srv.cfg.password})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer cli.Close()

	if err := cli.SetRTSPCfg(ctx, nil); err == nil {
		t.Fatalf("expected nil config error")
	}
	if _, err := cli.SetRTSPPort(ctx, 0); err == nil {
		t.Fatalf("expected invalid port 0 error")
	}

	updated, err := cli.SetRTSPPort(ctx, 8554)
	if err != nil {
		t.Fatalf("SetRTSPPort: %v", err)
	}
	if updated.Port != 8554 || updated.RTSPSPort != 322 {
		t.Fatalf("updated RTSP cfg mismatch: %+v", updated)
	}
	if getEnc || setEnc || getLen != 0 || setLen != RTSPCfgSize {
		t.Fatalf("RTSP framing wrong: get=(len=%d,enc=%v) set=(len=%d,enc=%v)", getLen, getEnc, setLen, setEnc)
	}
	if binary.BigEndian.Uint16(rtspBuf[0x04:0x06]) != 8554 {
		t.Fatalf("wire RTSP port = %d, want 8554", binary.BigEndian.Uint16(rtspBuf[0x04:0x06]))
	}
	if binary.BigEndian.Uint16(rtspBuf[0x2E:0x30]) != 322 {
		t.Fatalf("RTSPSPort clobbered: got %d, want 322", binary.BigEndian.Uint16(rtspBuf[0x2E:0x30]))
	}
	if !bytes.Equal(rtspBuf[0x06:0x2E], orig[0x06:0x2E]) || !bytes.Equal(rtspBuf[0x30:], orig[0x30:]) {
		t.Fatalf("reserved bytes in RTSPCfg were clobbered during RMW")
	}
}

// ============================================================================
// 3. NetPortsMTU Helper on NetCfgV30 (0x00110000 / 0x00110001)
// ============================================================================

func TestNetPortsMTUGetSetLosslessRMW(t *testing.T) {
	cases := []struct {
		name     string
		support7 byte
		wantEnc  bool
	}{
		{"EZVIZUnencrypted", 0x02, false},
		{"HikvisionEncrypted", 0x80, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := startMockHikServer(t, mockHikConfig{
				support7:     tc.support7,
				encryptReply: tc.wantEnc,
			})
			netBuf := seedSyntheticNetCfgV30()
			orig := append([]byte(nil), netBuf...)

			var mu sync.Mutex
			var setEnc bool
			srv.cmdHandler = func(_ net.Conn, cmd uint32, encrypted bool, payload []byte) (bool, uint32, []byte) {
				mu.Lock()
				defer mu.Unlock()
				switch cmd {
				case CmdGetNetCfgV30:
					return true, 1, append([]byte(nil), netBuf...)
				case CmdSetNetCfgV30:
					setEnc = encrypted
					wantLen := NetCfgV30Size
					if encrypted {
						wantLen = (NetCfgV30Size + 15) &^ 15
					}
					if len(payload) != wantLen {
						return true, 14, nil
					}
					copy(netBuf, payload[:NetCfgV30Size])
					return true, 1, nil
				}
				return false, 0, nil
			}

			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			cli, err := Dial(ctx, Options{Host: "127.0.0.1", Port: srv.port, Username: "admin", Password: srv.cfg.password})
			if err != nil {
				t.Fatalf("Dial: %v", err)
			}
			defer cli.Close()

			pm, err := cli.GetNetPortsMTU(ctx)
			if err != nil {
				t.Fatalf("GetNetPortsMTU: %v", err)
			}
			if pm.HTTPPort != 80 || pm.SDKPort != 8000 || pm.MTU != 1500 {
				t.Fatalf("initial PortsMTU = %+v, want {80 8000 1500}", pm)
			}

			// Validation failures must happen before network round-trip.
			zero := uint16(0)
			lowMTU := uint16(499)
			highMTU := uint16(9677)
			if _, err := cli.SetNetPortsMTU(ctx, NetPortsMTUUpdate{HTTPPort: &zero}); err == nil {
				t.Fatalf("expected HTTPPort=0 error")
			}
			if _, err := cli.SetNetPortsMTU(ctx, NetPortsMTUUpdate{SDKPort: &zero}); err == nil {
				t.Fatalf("expected SDKPort=0 error")
			}
			if _, err := cli.SetNetPortsMTU(ctx, NetPortsMTUUpdate{MTU: &lowMTU}); err == nil {
				t.Fatalf("expected low MTU error")
			}
			if _, err := cli.SetNetPortsMTU(ctx, NetPortsMTUUpdate{MTU: &highMTU}); err == nil {
				t.Fatalf("expected high MTU error")
			}
			var nilNet *NetCfgV30
			if nilNet.PortsMTU() != (NetPortsMTU{}) {
				t.Fatalf("nil PortsMTU() non-zero")
			}
			if err := nilNet.ApplyPortsMTU(NetPortsMTUUpdate{}); err == nil {
				t.Fatalf("expected nil ApplyPortsMTU error")
			}

			newHTTP := uint16(8080)
			newSDK := uint16(8001)
			newMTU := uint16(1440)
			res, err := cli.SetNetPortsMTU(ctx, NetPortsMTUUpdate{
				HTTPPort: &newHTTP,
				SDKPort:  &newSDK,
				MTU:      &newMTU,
			})
			if err != nil {
				t.Fatalf("SetNetPortsMTU: %v", err)
			}
			if setEnc != tc.wantEnc {
				t.Fatalf("SetNetCfgV30 encrypted=%v, want %v", setEnc, tc.wantEnc)
			}
			if res.PortsMTU() != (NetPortsMTU{HTTPPort: 8080, SDKPort: 8001, MTU: 1440}) {
				t.Fatalf("updated PortsMTU = %+v", res.PortsMTU())
			}

			// Verify ONLY bytes [0x038:0x03C] and [0x14E:0x150] changed — IP/Mask/GW/DNS/DHCP/MAC/IPv6 untouched!
			for i := 0; i < NetCfgV30Size; i++ {
				inMutated := (i >= 0x038 && i < 0x03C) || (i >= 0x14E && i < 0x150)
				if !inMutated && netBuf[i] != orig[i] {
					t.Fatalf("NetCfgV30 byte 0x%03x clobbered: got 0x%02x want 0x%02x", i, netBuf[i], orig[i])
				}
			}
		})
	}
}

// ============================================================================
// 4. NATCfg / UPnP (0x0011610B / 0x0011610C, 240B BE32, ch=0, unencrypted)
// ============================================================================

func seedRealisticNATBytes() [NATCfgSize]byte {
	var b [NATCfgSize]byte
	for i := range b {
		b[i] = byte(0x90 ^ (i & 0x2F))
	}
	binary.BigEndian.PutUint32(b[0x00:0x04], NATCfgSize)
	binary.BigEndian.PutUint16(b[0x04:0x06], 1) // wEnableUpnp
	binary.BigEndian.PutUint16(b[0x06:0x08], 1) // wEnableNat
	// RouterIP 192.168.1.1 in reversed-octet [D,C,B,A]
	copy(b[0x08:0x0C], []byte{0x01, 0x01, 0xA8, 0xC0})
	// HTTP @ 0x20, SDK @ 0x30, RTSP @ 0x40
	binary.BigEndian.PutUint16(b[0x20:0x22], 1)
	binary.BigEndian.PutUint16(b[0x22:0x24], 8081)
	binary.BigEndian.PutUint16(b[0x30:0x32], 1)
	binary.BigEndian.PutUint16(b[0x32:0x34], 8000)
	binary.BigEndian.PutUint16(b[0x40:0x42], 0)
	binary.BigEndian.PutUint16(b[0x42:0x44], 554)
	clear(b[0x50:0x90])
	copy(b[0x50:0x90], "CS-H6c-Lobby")
	b[0x90] = NATTypeAuto
	// HTTPS @ 0x94, SDKOverTLS @ 0xA4, RTSPS @ 0xB4
	binary.BigEndian.PutUint16(b[0x94:0x96], 1)
	binary.BigEndian.PutUint16(b[0x96:0x98], 443)
	binary.BigEndian.PutUint16(b[0xA4:0xA6], 0)
	binary.BigEndian.PutUint16(b[0xA6:0xA8], 8443)
	binary.BigEndian.PutUint16(b[0xB4:0xB6], 1)
	binary.BigEndian.PutUint16(b[0xB6:0xB8], 322)
	return b
}

func TestNATCfgParseMarshalRMWAndRPC(t *testing.T) {
	orig := seedRealisticNATBytes()
	cfg, err := parseNATCfg(orig[:])
	if err != nil {
		t.Fatalf("parseNATCfg: %v", err)
	}
	if !cfg.EnableUPnP || !cfg.EnableNAT || cfg.RouterIP != "192.168.1.1" {
		t.Fatalf("NAT header fields mismatch: %+v", cfg)
	}
	if cfg.HTTPPort != (NATPortMapping{Enabled: true, ExtPort: 8081}) ||
		cfg.SDKPort != (NATPortMapping{Enabled: true, ExtPort: 8000}) ||
		cfg.RTSPPort != (NATPortMapping{Enabled: false, ExtPort: 554}) {
		t.Fatalf("NAT primary ports mismatch: %+v", cfg)
	}
	if cfg.FriendName != "CS-H6c-Lobby" || cfg.NATType != NATTypeAuto {
		t.Fatalf("FriendName/NATType mismatch: %+v", cfg)
	}
	if cfg.HTTPSPort != (NATPortMapping{Enabled: true, ExtPort: 443}) ||
		cfg.SDKOverTLSPort != (NATPortMapping{Enabled: false, ExtPort: 8443}) ||
		cfg.RTSPSPort != (NATPortMapping{Enabled: true, ExtPort: 322}) {
		t.Fatalf("NAT TLS ports mismatch: %+v", cfg)
	}

	// Mutate fields & verify lossless preservation of IPv6 (0x0C..0x1F), per-port 12B tails, 0x91..0x93, 0xC4..0xEF.
	cfg.EnableNAT = false
	cfg.RouterIP = "10.0.0.1"
	cfg.RTSPPort = NATPortMapping{Enabled: true, ExtPort: 10554}
	cfg.NATType = NATTypeManual
	cfg.FriendName = "Cam-01"

	srv := startMockHikServer(t, mockHikConfig{support7: 0x80})
	natBuf := orig
	var mu sync.Mutex
	var getEnc, setEnc bool
	srv.cmdHandler = func(_ net.Conn, cmd uint32, encrypted bool, payload []byte) (bool, uint32, []byte) {
		mu.Lock()
		defer mu.Unlock()
		switch cmd {
		case CmdGetNATCfg:
			getEnc = encrypted
			if len(payload) != 0 {
				return true, 14, nil
			}
			return true, 1, append([]byte(nil), natBuf[:]...)
		case CmdSetNATCfg:
			setEnc = encrypted
			if len(payload) != NATCfgSize || binary.BigEndian.Uint32(payload[0:4]) != NATCfgSize {
				return true, 14, nil
			}
			copy(natBuf[:], payload)
			return true, 1, nil
		}
		return false, 0, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cli, err := Dial(ctx, Options{Host: "127.0.0.1", Port: srv.port, Username: "admin", Password: srv.cfg.password})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer cli.Close()

	got, err := cli.GetNATCfg(ctx)
	if err != nil {
		t.Fatalf("GetNATCfg: %v", err)
	}
	got.EnableNAT = false
	got.RouterIP = "10.0.0.1"
	got.RTSPPort = NATPortMapping{Enabled: true, ExtPort: 10554}
	got.NATType = NATTypeManual
	got.FriendName = "Cam-01"
	if err := cli.SetNATCfg(ctx, got); err != nil {
		t.Fatalf("SetNATCfg: %v", err)
	}
	if getEnc || setEnc {
		t.Fatalf("NATCfg must be unencrypted even when support7=0x80")
	}
	if !bytes.Equal(natBuf[0x08:0x0C], []byte{0x01, 0x00, 0x00, 0x0A}) {
		t.Fatalf("router IPv4 reversed octets mismatch: %x", natBuf[0x08:0x0C])
	}
	if !bytes.Equal(natBuf[0x0C:0x20], orig[0x0C:0x20]) {
		t.Fatalf("IPv6/pad bytes 0x0C..0x1F clobbered")
	}
	if !bytes.Equal(natBuf[0x24:0x30], orig[0x24:0x30]) ||
		!bytes.Equal(natBuf[0x34:0x40], orig[0x34:0x40]) ||
		!bytes.Equal(natBuf[0x44:0x50], orig[0x44:0x50]) ||
		!bytes.Equal(natBuf[0x91:0x94], orig[0x91:0x94]) ||
		!bytes.Equal(natBuf[0xC4:], orig[0xC4:]) {
		t.Fatalf("NATCfg reserved bytes clobbered during RMW")
	}

	// Validation checks.
	if _, err := parseNATCfg(make([]byte, NATCfgSize-1)); err == nil {
		t.Fatalf("expected short NAT payload error")
	}
	if _, err := marshalNATCfg(nil); err == nil {
		t.Fatalf("expected nil NAT config error")
	}
	if _, err := marshalNATCfg(&NATCfg{FriendName: strings.Repeat("f", natFriendNameMaxLen+1)}); err == nil {
		t.Fatalf("expected oversized FriendName error")
	}
	if _, err := marshalNATCfg(&NATCfg{RouterIP: "999.0.0.1"}); err == nil {
		t.Fatalf("expected invalid router IP error")
	}
}

// ============================================================================
// 5. ZoneAndDSTCfg (0x00090009 / 0x0009000A, 68B BE32, ch=0, unencrypted)
// ============================================================================

func seedRealisticZoneAndDSTBytes() [ZoneAndDSTCfgSize]byte {
	var b [ZoneAndDSTCfgSize]byte
	for i := range b {
		b[i] = byte(0x30 ^ (i & 0x0F))
	}
	binary.BigEndian.PutUint32(b[0x00:0x04], ZoneAndDSTCfgSize)
	binary.BigEndian.PutUint32(b[0x04:0x08], 26) // UTC+07:00
	binary.BigEndian.PutUint32(b[0x14:0x18], 1)  // dwEnableDST = 1
	b[0x18] = 60                                 // byDSTBias = 60 min (single byte!)
	// BeginPoint: March (2), 2nd week (1), Sun (0), 02:00
	binary.BigEndian.PutUint32(b[0x1C:0x20], 2)
	binary.BigEndian.PutUint32(b[0x20:0x24], 1)
	binary.BigEndian.PutUint32(b[0x24:0x28], 0)
	binary.BigEndian.PutUint32(b[0x28:0x2C], 2)
	binary.BigEndian.PutUint32(b[0x2C:0x30], 0)
	// EndPoint: Nov (10), 1st week (0), Sun (0), 02:00
	binary.BigEndian.PutUint32(b[0x30:0x34], 10)
	binary.BigEndian.PutUint32(b[0x34:0x38], 0)
	binary.BigEndian.PutUint32(b[0x38:0x3C], 0)
	binary.BigEndian.PutUint32(b[0x3C:0x40], 2)
	binary.BigEndian.PutUint32(b[0x40:0x44], 0)
	return b
}

func TestZoneAndDSTCfgParseMarshalRMWAndRPC(t *testing.T) {
	orig := seedRealisticZoneAndDSTBytes()
	srv := startMockHikServer(t, mockHikConfig{support7: 0x80})
	zoneBuf := orig
	var mu sync.Mutex
	var getEnc, setEnc bool
	srv.cmdHandler = func(_ net.Conn, cmd uint32, encrypted bool, payload []byte) (bool, uint32, []byte) {
		mu.Lock()
		defer mu.Unlock()
		switch cmd {
		case CmdGetZoneAndDST:
			getEnc = encrypted
			if len(payload) != 0 {
				return true, 14, nil
			}
			return true, 1, append([]byte(nil), zoneBuf[:]...)
		case CmdSetZoneAndDST:
			setEnc = encrypted
			if len(payload) != ZoneAndDSTCfgSize || binary.BigEndian.Uint32(payload[0:4]) != ZoneAndDSTCfgSize {
				return true, 14, nil
			}
			copy(zoneBuf[:], payload)
			return true, 1, nil
		}
		return false, 0, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cli, err := Dial(ctx, Options{Host: "127.0.0.1", Port: srv.port, Username: "admin", Password: srv.cfg.password})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer cli.Close()

	cfg, err := cli.GetZoneAndDSTCfg(ctx)
	if err != nil {
		t.Fatalf("GetZoneAndDSTCfg: %v", err)
	}
	if cfg.TimeZoneIndex != 26 || !cfg.EnableDST || cfg.DSTBiasMin != 60 {
		t.Fatalf("parsed ZoneAndDST mismatch: %+v", cfg)
	}
	if cfg.BeginPoint != (DSTTimePoint{Month: 2, WeekNo: 1, WeekDate: 0, Hour: 2, Minute: 0}) ||
		cfg.EndPoint != (DSTTimePoint{Month: 10, WeekNo: 0, WeekDate: 0, Hour: 2, Minute: 0}) {
		t.Fatalf("DST points mismatch: begin=%+v end=%+v", cfg.BeginPoint, cfg.EndPoint)
	}

	// Mutate to UTC+07:00 without DST and verify byRes1[12] (0x08..0x13) & byRes2[3] (0x19..0x1B) survive!
	cfg.TimeZoneIndex = 27 // UTC+08:00
	cfg.EnableDST = false
	cfg.DSTBiasMin = 30
	if err := cli.SetZoneAndDSTCfg(ctx, cfg); err != nil {
		t.Fatalf("SetZoneAndDSTCfg: %v", err)
	}
	if getEnc || setEnc {
		t.Fatalf("ZoneAndDST must be unencrypted")
	}
	if binary.BigEndian.Uint32(zoneBuf[0x04:0x08]) != 27 ||
		binary.BigEndian.Uint32(zoneBuf[0x14:0x18]) != 0 ||
		zoneBuf[0x18] != 30 {
		t.Fatalf("wire ZoneAndDST mutated fields wrong")
	}
	if !bytes.Equal(zoneBuf[0x08:0x14], orig[0x08:0x14]) || !bytes.Equal(zoneBuf[0x19:0x1C], orig[0x19:0x1C]) {
		t.Fatalf("ZoneAndDST reserved bytes clobbered: byRes1 or byRes2 changed")
	}

	// Validation checks.
	if _, err := parseZoneAndDSTCfg(make([]byte, ZoneAndDSTCfgSize-1)); err == nil {
		t.Fatalf("expected short payload error")
	}
	if _, err := marshalZoneAndDSTCfg(nil); err == nil {
		t.Fatalf("expected nil config error")
	}
	if _, err := marshalZoneAndDSTCfg(&ZoneAndDSTCfg{DSTBiasMin: 300}); err == nil {
		t.Fatalf("expected out-of-range DSTBiasMin error")
	}
	if _, err := marshalZoneAndDSTCfg(&ZoneAndDSTCfg{EnableDST: true, BeginPoint: DSTTimePoint{Month: 12}}); err == nil {
		t.Fatalf("expected invalid month error")
	}
	if _, err := marshalZoneAndDSTCfg(&ZoneAndDSTCfg{EnableDST: true, EndPoint: DSTTimePoint{Hour: 24}}); err == nil {
		t.Fatalf("expected invalid hour error")
	}
}

// ============================================================================
// 6. SecurityCfg (0x0002000B / 0x0002000C, 40B BE16, ch=1 REQUIRED, unencrypted)
// ============================================================================

func seedRealisticSecurityBytes() [SecurityCfgSize]byte {
	var b [SecurityCfgSize]byte
	for i := range b {
		b[i] = byte(0xE0 ^ (i & 0x1F))
	}
	// CRITICAL: BE16(0x0028) at [0:2] + 0x00, 0x00 at [2:4].
	binary.BigEndian.PutUint16(b[0x00:0x02], SecurityCfgSize)
	b[0x02] = 0
	b[0x03] = 0

	b[0x04] = SecurityCommuSecurity
	b[0x07] = SecurityWebAuthDigest
	b[0x08] = SecurityRTSPAuthDigestBasic
	b[0x09] = 0 // Telnet closed
	b[0x0A] = 0 // SSH closed
	b[0x0B] = 0 // byIllegalLoginLock: 0=Open/Enabled (inverted polarity!)
	b[0x0C] = 1 // StreamEncryption enabled
	b[0x0D] = 1 // AntiAttack enabled
	return b
}

func TestSecurityCfgInvertedLoginLockChannelRequiredAndRMW(t *testing.T) {
	orig := seedRealisticSecurityBytes()
	srv := startMockHikServer(t, mockHikConfig{support7: 0x80})
	secBuf := orig
	var mu sync.Mutex
	var getEnc, setEnc bool
	var getCh, setCh uint32
	srv.cmdHandler = func(_ net.Conn, cmd uint32, encrypted bool, payload []byte) (bool, uint32, []byte) {
		mu.Lock()
		defer mu.Unlock()
		switch cmd {
		case CmdGetSecurityCfg:
			getEnc = encrypted
			// Mimic real EZVIZ firmware: missing ch prefix returns status=7!
			if len(payload) != 4 {
				return true, 7, nil
			}
			getCh = binary.BigEndian.Uint32(payload[0:4])
			return true, 1, append([]byte(nil), secBuf[:]...)
		case CmdSetSecurityCfg:
			setEnc = encrypted
			if len(payload) != 4+SecurityCfgSize {
				return true, 7, nil
			}
			setCh = binary.BigEndian.Uint32(payload[0:4])
			if payload[4] != 0x00 || payload[5] != 0x28 || payload[6] != 0x00 || payload[7] != 0x00 {
				return true, 14, nil
			}
			copy(secBuf[:], payload[4:])
			return true, 1, nil
		}
		return false, 0, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cli, err := Dial(ctx, Options{Host: "127.0.0.1", Port: srv.port, Username: "admin", Password: srv.cfg.password})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer cli.Close()

	if _, err := cli.GetSecurityCfg(ctx, 0); err == nil {
		t.Fatalf("expected error for ch=0 on GetSecurityCfg")
	}
	if err := cli.SetSecurityCfg(ctx, 0, &SecurityCfg{}); err == nil {
		t.Fatalf("expected error for ch=0 on SetSecurityCfg")
	}

	cfg, err := cli.GetSecurityCfg(ctx, 1)
	if err != nil {
		t.Fatalf("GetSecurityCfg: %v", err)
	}
	if getCh != 1 || getEnc {
		t.Fatalf("GET SecurityCfg framing: ch=%d enc=%v, want ch=1 enc=false", getCh, getEnc)
	}
	if cfg.CommuMode != SecurityCommuSecurity || cfg.WebAuth != SecurityWebAuthDigest || cfg.RTSPAuth != SecurityRTSPAuthDigestBasic {
		t.Fatalf("auth/commu fields mismatch: %+v", cfg)
	}
	if cfg.TelnetEnabled || cfg.SSHEnabled || !cfg.LoginLockEnabled || !cfg.StreamEncryptEnabled || !cfg.AntiAttackEnabled {
		t.Fatalf("boolean flags mismatch (note LoginLockEnabled inverted wire 0=enabled): %+v", cfg)
	}

	// Flip LoginLockEnabled -> false (must serialize to wire byte 0x0B = 1!), enable SSH, disable StreamEncrypt.
	cfg.LoginLockEnabled = false
	cfg.SSHEnabled = true
	cfg.StreamEncryptEnabled = false
	cfg.AntiAttackEnabled = false
	if err := cli.SetSecurityCfg(ctx, 1, cfg); err != nil {
		t.Fatalf("SetSecurityCfg: %v", err)
	}
	if setCh != 1 || setEnc {
		t.Fatalf("SET SecurityCfg framing: ch=%d enc=%v, want ch=1 enc=false", setCh, setEnc)
	}
	if secBuf[0x0A] != 1 || secBuf[0x0B] != 1 || secBuf[0x0C] != 0 || secBuf[0x0D] != 0 {
		t.Fatalf("wire SecurityCfg flags wrong: ssh=%d lock=%d streamEnc=%d antiAttack=%d",
			secBuf[0x0A], secBuf[0x0B], secBuf[0x0C], secBuf[0x0D])
	}
	// Verify byRes1[2] (0x05..0x06) and byRes[26] (0x0E..0x27) survived verbatim!
	if !bytes.Equal(secBuf[0x05:0x07], orig[0x05:0x07]) || !bytes.Equal(secBuf[0x0E:], orig[0x0E:]) {
		t.Fatalf("SecurityCfg reserved bytes clobbered during RMW")
	}

	// Re-parse confirms LoginLockEnabled == false when wire byte 0x0B == 1.
	cfg2, err := cli.GetSecurityCfg(ctx, 1)
	if err != nil {
		t.Fatalf("second GetSecurityCfg: %v", err)
	}
	if cfg2.LoginLockEnabled || !cfg2.SSHEnabled || cfg2.StreamEncryptEnabled {
		t.Fatalf("round-trip SecurityCfg mismatch: %+v", cfg2)
	}
}

// ============================================================================
// 7. ExceptionCfgV30 (0x00110120 / 0x00110121, 644B BE32, ch=0, unencrypted)
// ============================================================================

func seedRealisticExceptionV30Bytes() [ExceptionCfgV30Size]byte {
	var b [ExceptionCfgV30Size]byte
	for i := range b {
		b[i] = byte(0x70 ^ (i & 0x1F))
	}
	binary.BigEndian.PutUint32(b[0x000:0x004], ExceptionCfgV30Size)
	// Slot 0 (DiskFull @ 0x004): NotifyCenter | Email
	binary.BigEndian.PutUint32(b[0x004:0x008], ExceptionHandleNotifyCenter|ExceptionHandleEmail)
	clear(b[0x008:0x014])
	b[0x008] = 0x05 // Alarm outputs 0 and 2 set
	// Slot 1 (DiskError @ 0x018): AudioWarning | NotifyCenter
	binary.BigEndian.PutUint32(b[0x018:0x01C], ExceptionHandleAudioWarning|ExceptionHandleNotifyCenter)
	// Slot 2 (NICBroken @ 0x02C): MonitorWarning
	binary.BigEndian.PutUint32(b[0x02C:0x030], ExceptionHandleMonitorWarning)
	// Slot 3 (IPConflict @ 0x040): None
	binary.BigEndian.PutUint32(b[0x040:0x044], ExceptionHandleNone)
	// Slot 4 (IllegalAccess @ 0x054): AudioWarning | NotifyCenter | AlarmOut
	binary.BigEndian.PutUint32(b[0x054:0x058], ExceptionHandleAudioWarning|ExceptionHandleNotifyCenter|ExceptionHandleAlarmOut)
	return b
}

func TestExceptionCfgV30SlotsBitmasksAlarmOutsAndRMW(t *testing.T) {
	orig := seedRealisticExceptionV30Bytes()
	srv := startMockHikServer(t, mockHikConfig{support7: 0x80})
	excBuf := orig
	var mu sync.Mutex
	var getEnc, setEnc bool
	srv.cmdHandler = func(_ net.Conn, cmd uint32, encrypted bool, payload []byte) (bool, uint32, []byte) {
		mu.Lock()
		defer mu.Unlock()
		switch cmd {
		case CmdGetExceptionCfgV30:
			getEnc = encrypted
			if len(payload) != 0 {
				return true, 14, nil
			}
			return true, 1, append([]byte(nil), excBuf[:]...)
		case CmdSetExceptionCfgV30:
			setEnc = encrypted
			if len(payload) != ExceptionCfgV30Size || binary.BigEndian.Uint32(payload[0:4]) != ExceptionCfgV30Size {
				return true, 14, nil
			}
			copy(excBuf[:], payload)
			return true, 1, nil
		}
		return false, 0, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cli, err := Dial(ctx, Options{Host: "127.0.0.1", Port: srv.port, Username: "admin", Password: srv.cfg.password})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer cli.Close()

	cfg, err := cli.GetExceptionCfgV30(ctx)
	if err != nil {
		t.Fatalf("GetExceptionCfgV30: %v", err)
	}
	if cfg.DiskFull().HandleType != (ExceptionHandleNotifyCenter | ExceptionHandleEmail) {
		t.Fatalf("DiskFull HandleType = 0x%x", cfg.DiskFull().HandleType)
	}
	if !cfg.DiskFull().HasAlarmOut(0) || cfg.DiskFull().HasAlarmOut(1) || !cfg.DiskFull().HasAlarmOut(2) || cfg.DiskFull().HasAlarmOut(96) {
		t.Fatalf("DiskFull HasAlarmOut bit-unpack mismatch")
	}
	m := cfg.EZVIZExceptionMap()
	if m["diskFull"] != (ExceptionHandleNotifyCenter|ExceptionHandleEmail) ||
		m["diskError"] != (ExceptionHandleAudioWarning|ExceptionHandleNotifyCenter) ||
		m["nicBroken"] != ExceptionHandleMonitorWarning ||
		m["ipConflict"] != ExceptionHandleNone ||
		m["illAccess"] != (ExceptionHandleAudioWarning|ExceptionHandleNotifyCenter|ExceptionHandleAlarmOut) {
		t.Fatalf("EZVIZExceptionMap mismatch: %+v", m)
	}

	for name, wantSlot := range map[string]int{
		"diskFull":      ExceptionSlotDiskFull,
		"diskError":     ExceptionSlotDiskError,
		"nicBroken":     ExceptionSlotNICBroken,
		"ipConflict":    ExceptionSlotIPConflict,
		"illAccess":     ExceptionSlotIllegalAccess,
		"illegalaccess": ExceptionSlotIllegalAccess,
	} {
		if slot, ok := ExceptionSlotByName(name); !ok || slot != wantSlot {
			t.Fatalf("ExceptionSlotByName(%q) = (%d, %v), want (%d, true)", name, slot, ok, wantSlot)
		}
	}
	if _, ok := ExceptionSlotByName("unknownSlot"); ok {
		t.Fatalf("expected unknownSlot to fail lookup")
	}

	// Mutate slot 3 (IPConflict) and alarm output bit 95 on slot 0.
	if err := cfg.SetSlotHandleType(ExceptionSlotIPConflict, ExceptionHandleNotifyCenter|ExceptionHandleAudioWarning); err != nil {
		t.Fatalf("SetSlotHandleType: %v", err)
	}
	if err := cfg.DiskFull().SetAlarmOut(95, true); err != nil {
		t.Fatalf("SetAlarmOut(95): %v", err)
	}
	if err := cfg.DiskFull().SetAlarmOut(0, false); err != nil {
		t.Fatalf("SetAlarmOut(0, false): %v", err)
	}
	if err := cfg.DiskFull().SetAlarmOut(96, true); err == nil {
		t.Fatalf("expected out-of-range alarm output error")
	}
	if err := cfg.SetSlotHandleType(32, 0); err == nil {
		t.Fatalf("expected out-of-range slot error")
	}

	if err := cli.SetExceptionCfgV30(ctx, cfg); err != nil {
		t.Fatalf("SetExceptionCfgV30: %v", err)
	}
	if getEnc || setEnc {
		t.Fatalf("ExceptionCfgV30 must be unencrypted")
	}
	// Verify slot 3 updated @ 0x040, slot 0 alarm bits updated @ 0x008..0x013.
	if binary.BigEndian.Uint32(excBuf[0x040:0x044]) != (ExceptionHandleNotifyCenter | ExceptionHandleAudioWarning) {
		t.Fatalf("wire slot 3 HandleType mismatch")
	}
	if excBuf[0x008] != 0x04 || excBuf[0x013] != 0x80 {
		t.Fatalf("wire slot 0 alarm outs = byte0=0x%02x byte11=0x%02x, want 0x04, 0x80", excBuf[0x008], excBuf[0x013])
	}
	// Verify per-slot 4B reserved tails (every slot i: +16..+19) AND untouched slots 5..31 survived verbatim!
	for i := 0; i < ExceptionMaxSlots; i++ {
		tailOff := 4 + i*exceptionEntrySize + 16
		if !bytes.Equal(excBuf[tailOff:tailOff+4], orig[tailOff:tailOff+4]) {
			t.Fatalf("slot %d reserved tail clobbered", i)
		}
	}
	if !bytes.Equal(excBuf[4+5*exceptionEntrySize:], orig[4+5*exceptionEntrySize:]) {
		t.Fatalf("untouched exception slots 5..31 clobbered")
	}
}
