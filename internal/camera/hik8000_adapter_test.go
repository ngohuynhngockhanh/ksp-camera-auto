package camera

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/md5"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/hik8000"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/hik8000/hik8000test"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/isapi"
)

// fakeHik8000Server is a compact loopback Hikvision/EZVIZ Port 8000 mock server
// for verifying camera.Open auto-fallback and dual-path STDXML / Legacy Binary
// operations end-to-end without touching any external network.
type fakeHik8000Server struct {
	ln       net.Listener
	port     int
	username string
	password string
	serial   string
	model    string
	devName  string

	stdXMLSupported bool
	stdXMLSnapFail  bool
	stdXMLNetFail   bool
	noDisk          bool
	noWiFi          bool
	dropOnNetSet    bool
	dropOnWiFiSet   bool
	wifiStatusCh0   bool

	mu          sync.Mutex
	conns       atomic.Int32
	stdXMLCalls atomic.Int32
	netSetCalls atomic.Int32
	compress    [0x74]byte
	picBuf      [hik8000.PicCfgV30Size]byte
	netBuf      [hik8000.NetCfgV30Size]byte
	wifiBuf     [hik8000.WiFiCfgSize]byte
	apListBuf   [hik8000.APInfoListSize]byte
	effect      hik8000.VideoEffect
	devTime     hik8000.DeviceTime
	ntpBuf      [0x50]byte
	ptzLog       []string
	formatDisks  []uint32
	rebootCount  int
	logoutCount  int
}

func startFakeHik8000Server(t *testing.T, stdXML bool, serial, model string) *fakeHik8000Server {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen fake hik8000: %v", err)
	}
	_, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(portStr)

	s := &fakeHik8000Server{
		ln:              ln,
		port:            port,
		username:        "admin",
		password:        "Verify123",
		serial:          serial,
		model:           model,
		devName:         "EZVIZ H6c",
		stdXMLSupported: stdXML,
		effect: hik8000.VideoEffect{
			Brightness: 100,
			Contrast:   110,
			Saturation: 120,
			Hue:        130,
		},
		devTime: hik8000.DeviceTime{Year: 2026, Month: 12, Day: 5, Hour: 2, Minute: 16, Second: 42},
	}

	// Seed CompressCfg matching live EZVIZ CS-H6c (#334):
	// Main: res=169 (2880x1616), br=0x16 (1792Kbps), fps=0, gop=60, H.265(10), AAC(7), wire streamType=3 (host 1)
	// Sub:  res=3   (768x432),   br=0x11 (768Kbps),  fps=10, gop=40, H.265(10), AAC(7), wire streamType=3 (host 1)
	binary.BigEndian.PutUint32(s.compress[0x00:0x04], 0x74)
	// Main block at 0x04..0x20
	s.compress[0x04+0x00] = 3 // wire 3 -> host 1 (Video+Audio)
	s.compress[0x04+0x01] = 169
	s.compress[0x04+0x02] = 0 // VBR
	binary.BigEndian.PutUint32(s.compress[0x04+0x04:0x04+0x08], 0x16)
	binary.BigEndian.PutUint32(s.compress[0x04+0x08:0x04+0x0C], 0)
	binary.BigEndian.PutUint16(s.compress[0x04+0x0C:0x04+0x0E], 60)
	s.compress[0x04+0x10] = 10 // H.265
	s.compress[0x04+0x11] = 7  // AAC
	// Event block bit 7 preserved
	s.compress[0x3C+0x00] = 0x83
	// Sub block at 0x58..0x74
	s.compress[0x58+0x00] = 3
	s.compress[0x58+0x01] = 3
	s.compress[0x58+0x02] = 0 // VBR
	binary.BigEndian.PutUint32(s.compress[0x58+0x04:0x58+0x08], 0x11)
	binary.BigEndian.PutUint32(s.compress[0x58+0x08:0x58+0x0C], 10)
	binary.BigEndian.PutUint16(s.compress[0x58+0x0C:0x58+0x0E], 40)
	s.compress[0x58+0x10] = 10 // H.265
	s.compress[0x58+0x11] = 7  // AAC

	// Seed PicCfgV30 with non-zero motion-grid sentinel bytes for RMW verification.
	binary.BigEndian.PutUint32(s.picBuf[0x00:0x04], hik8000.PicCfgV30Size)
	copy(s.picBuf[0x04:0x24], "EZVIZ")
	binary.BigEndian.PutUint32(s.picBuf[0x24:0x28], 2)   // PAL
	binary.BigEndian.PutUint32(s.picBuf[0x68:0x6C], 0)   // ShowChanName = 0
	binary.BigEndian.PutUint32(s.picBuf[0x78C:0x790], 1) // ShowOSD = 1
	for i := 0x260; i < 0x460; i++ {
		s.picBuf[i] = byte((i * 13) & 0xFF)
	}

	// Seed NTPCfg
	copy(s.ntpBuf[0x00:0x40], "0.amazon.pool.ntp.org")
	binary.BigEndian.PutUint16(s.ntpBuf[0x40:0x42], 60)
	s.ntpBuf[0x42] = 1 // Enable
	s.ntpBuf[0x43] = 7 // +07:00
	s.ntpBuf[0x44] = 0
	binary.BigEndian.PutUint16(s.ntpBuf[0x46:0x48], 123)

	// Seed NetCfgV30 (synthetic 192.168.1.230/24, GW 192.168.1.1, DNS 8.8.8.8 / 8.8.4.4, DHCP ON)
	binary.BigEndian.PutUint32(s.netBuf[0x000:0x004], hik8000.NetCfgV30Size)
	copy(s.netBuf[0x004:0x008], []byte{230, 1, 168, 192}) // reversed IPv4
	copy(s.netBuf[0x01C:0x020], []byte{0, 255, 255, 255}) // reversed mask
	binary.BigEndian.PutUint32(s.netBuf[0x034:0x038], 5)
	binary.BigEndian.PutUint16(s.netBuf[0x038:0x03A], 8000) // wDVRPort
	binary.BigEndian.PutUint16(s.netBuf[0x03A:0x03C], 1500) // wMTU
	copy(s.netBuf[0x03C:0x042], []byte{0x02, 0x00, 0x5e, 0xaa, 0xbb, 0xcc})
	s.netBuf[0x0D2] = hik8000.DHCPEnabled
	copy(s.netBuf[0x0DC:0x0E0], []byte{8, 8, 8, 8})
	copy(s.netBuf[0x0F4:0x0F8], []byte{4, 4, 8, 8})
	binary.BigEndian.PutUint16(s.netBuf[0x14E:0x150], 80) // wHttpPortNo
	copy(s.netBuf[0x16C:0x170], []byte{1, 1, 168, 192})
	for i := 0x1D4; i < hik8000.NetCfgV30Size; i++ {
		s.netBuf[i] = byte(0x50 + (i - 0x1D4))
	}

	// Seed WiFiCfg (synthetic Lab-WiFi-5G, WPA2-PSK AES)
	const seedPSK = "SyntheticWifiPass#1"
	binary.BigEndian.PutUint32(s.wifiBuf[0x00:0x04], hik8000.WiFiCfgSize)
	copy(s.wifiBuf[0x04:0x08], []byte{230, 1, 168, 192})
	copy(s.wifiBuf[0x08:0x0C], []byte{0, 255, 255, 255})
	copy(s.wifiBuf[0x0C:0x12], []byte{0x02, 0x00, 0x5e, 0xaa, 0xbb, 0xcc})
	s.wifiBuf[0x12] = 0 // Wi-Fi enabled
	binary.BigEndian.PutUint32(s.wifiBuf[0x14:0x18], 1)
	binary.BigEndian.PutUint32(s.wifiBuf[0x18:0x1C], 1)
	copy(s.wifiBuf[0x1C:0x20], []byte{8, 8, 8, 8})
	copy(s.wifiBuf[0x20:0x24], []byte{4, 4, 8, 8})
	copy(s.wifiBuf[0x24:0x28], []byte{1, 1, 168, 192})
	copy(s.wifiBuf[0x28:0x30], []byte{0x11, 0x22, 0x33, 0x44, 0x55, 0x66, 0x77, 0x88})
	copy(s.wifiBuf[0x30:0x50], "Lab-WiFi-5G")
	binary.BigEndian.PutUint32(s.wifiBuf[0x50:0x54], hik8000.WiFiModeManaged)
	binary.BigEndian.PutUint32(s.wifiBuf[0x54:0x58], hik8000.WiFiSecurityWPA2PSK)
	binary.BigEndian.PutUint32(s.wifiBuf[0x58:0x5C], uint32(len(seedPSK)))
	copy(s.wifiBuf[0x5C:0x9B], seedPSK)
	s.wifiBuf[0x9B] = hik8000.WiFiEncryptAES

	// Seed APInfoList (4 entries including duplicate SSID + empty hidden SSID to verify dedupe/sort)
	binary.BigEndian.PutUint32(s.apListBuf[0x00:0x04], hik8000.APInfoListSize)
	binary.BigEndian.PutUint32(s.apListBuf[0x04:0x08], 4)
	writeFakeAP := func(idx int, ssid string, sec, ch, sig, spd uint32) {
		e := s.apListBuf[8+idx*hik8000.APInfoEntrySize : 8+(idx+1)*hik8000.APInfoEntrySize]
		copy(e[0x00:0x20], ssid)
		binary.BigEndian.PutUint32(e[0x24:0x28], sec)
		binary.BigEndian.PutUint32(e[0x28:0x2C], ch)
		binary.BigEndian.PutUint32(e[0x2C:0x30], sig)
		binary.BigEndian.PutUint32(e[0x30:0x34], spd)
	}
	writeFakeAP(0, "Lab-WiFi-2G", hik8000.WiFiSecurityWPAPSK, 6, 42, 72)
	writeFakeAP(1, "Lab-WiFi-5G", hik8000.WiFiSecurityWPA2PSK, 149, 94, 150)
	writeFakeAP(2, "Lab-WiFi-5G", hik8000.WiFiSecurityWPA2PSK, 36, 70, 150) // weaker duplicate
	writeFakeAP(3, "", hik8000.WiFiSecurityOpen, 1, 80, 54)                 // hidden empty SSID

	go s.serve()
	t.Cleanup(func() { _ = ln.Close() })
	return s
}

func writeFakeResp(conn net.Conn, checkSum, rawStatus, flags uint32, payload []byte) {
	hdr := make([]byte, 16)
	binary.BigEndian.PutUint32(hdr[0:4], uint32(16+len(payload)))
	binary.BigEndian.PutUint32(hdr[4:8], checkSum)
	binary.BigEndian.PutUint32(hdr[8:12], rawStatus)
	binary.BigEndian.PutUint32(hdr[12:16], flags)
	_, _ = conn.Write(append(hdr, payload...))
}

func (s *fakeHik8000Server) serve() {
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		s.conns.Add(1)
		go s.handleConn(conn)
	}
}

func (s *fakeHik8000Server) handleConn(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	var peek [16]byte
	if _, err := io.ReadFull(conn, peek[:]); err != nil {
		return
	}
	totalLen := binary.BigEndian.Uint32(peek[0:4])
	cmd := binary.BigEndian.Uint32(peek[0x0C:0x10])
	rest := make([]byte, int(totalLen)-16)
	if _, err := io.ReadFull(conn, rest); err != nil {
		return
	}
	frame := append(peek[:], rest...)

	if cmd == hik8000.CmdLogin {
		const chal = "EzvizTestChallengeKey1234567890"
		const salt = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
		chalBlob := append([]byte(base64.StdEncoding.EncodeToString([]byte(chal))), []byte(salt)...)
		// Status 100 + bit 24 salted SHA-256 + HMAC-MD5 (matches live EZVIZ CS-H6c #334)
		writeFakeResp(conn, 0x1000, 0x01000064, 0, chalBlob)

		var p2 [16]byte
		if _, err := io.ReadFull(conn, p2[:]); err != nil {
			return
		}
		l2 := binary.BigEndian.Uint32(p2[0:4])
		r2 := make([]byte, int(l2)-16)
		if _, err := io.ReadFull(conn, r2); err != nil {
			return
		}
		f2 := append(p2[:], r2...)
		hdrLen := 36
		if f2[5] == 1 {
			hdrLen = 52
		}
		auth := f2[hdrLen:]

		h := sha256.Sum256([]byte(s.username + salt + s.password))
		pwHex := hex.EncodeToString(h[:])
		want := make([]byte, 48)
		hu := hmac.New(md5.New, []byte(chal))
		hu.Write([]byte(s.username))
		copy(want[0:16], hu.Sum(nil))
		hp := hmac.New(md5.New, []byte(chal))
		hp.Write([]byte(pwHex))
		copy(want[32:48], hp.Sum(nil))
		if !bytes.Equal(auth, want) {
			writeFakeResp(conn, 0, 3, 0, nil) // auth failed
			return
		}

		devInfo := make([]byte, 0x64)
		binary.BigEndian.PutUint32(devInfo[0x00:0x04], 0x2001)
		copy(devInfo[0x04:0x34], s.serial)
		devInfo[0x34] = 0x1f
		devInfo[0x35] = 1 // 1 analog chan
		devInfo[0x36] = 1 // startChan=1
		devInfo[0x39] = 1 // 1 disk
		devInfo[0x3B] = 1 // 1 audio
		devInfo[0x4A] = 0x04
		writeFakeResp(conn, 0, 1, 0x05003d16, devInfo)
		return
	}

	hdrLen := 32
	if frame[5] == 1 {
		hdrLen = 48
	}
	payload := frame[hdrLen:]

	switch cmd {
	case hik8000.CmdLogout:
		s.mu.Lock()
		s.logoutCount++
		s.mu.Unlock()
		writeFakeResp(conn, 0, 1, 0, nil)

	case hik8000.CmdSTDXMLGet, hik8000.CmdSTDXMLPut, hik8000.CmdSTDXMLPost, hik8000.CmdSTDXMLDelete:
		s.stdXMLCalls.Add(1)
		if !s.stdXMLSupported {
			writeFakeResp(conn, 0, 13, 0, nil) // NET_DVR_NOSUPPORT
			return
		}
		urlLen := binary.BigEndian.Uint32(payload[12:16])
		reqLine := string(payload[20 : 20+urlLen])
		var xmlResp []byte
		switch {
		case strings.Contains(reqLine, "/ISAPI/System/deviceInfo"):
			xmlResp = []byte(fmt.Sprintf(`<DeviceInfo><model>%s</model><serialNumber>%s</serialNumber></DeviceInfo>`, s.model, s.serial))
		case strings.Contains(reqLine, "/ISAPI/Streaming/channels/101/picture"):
			if s.stdXMLSnapFail {
				writeFakeResp(conn, 0, 13, 0, nil)
				return
			}
			xmlResp = []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0xFF, 0xD9}
		case strings.Contains(reqLine, "/ISAPI/System/Network/interfaces"):
			if s.stdXMLNetFail {
				writeFakeResp(conn, 0, 13, 0, nil)
				return
			}
			xmlResp = []byte(`<NetworkInterfaceList><NetworkInterface><id>1</id><IPAddress><addressingType>static</addressingType><ipAddress>192.168.50.10</ipAddress><subnetMask>255.255.255.0</subnetMask><DefaultGateway><ipAddress>192.168.50.1</ipAddress></DefaultGateway><PrimaryDNS><ipAddress>8.8.8.8</ipAddress></PrimaryDNS></IPAddress><Link><MACAddress>02:00:5e:50:50:10</MACAddress><MTU>1500</MTU></Link></NetworkInterface></NetworkInterfaceList>`)
		case strings.Contains(reqLine, "/ISAPI/Streaming/channels"):
			xmlResp = []byte(`<StreamingChannelList><StreamingChannel><id>101</id><channelName>STDXML-Cam</channelName><enabled>true</enabled><Video><enabled>true</enabled><videoCodecType>H.264</videoCodecType><videoResolutionWidth>1920</videoResolutionWidth><videoResolutionHeight>1080</videoResolutionHeight><maxFrameRate>2500</maxFrameRate><videoQualityControlType>CBR</videoQualityControlType><constantBitRate>2048</constantBitRate><GovLength>50</GovLength></Video></StreamingChannel></StreamingChannelList>`)
		default:
			xmlResp = []byte(`<ResponseStatus><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>`)
		}
		seg := make([]byte, 12+len(xmlResp))
		binary.BigEndian.PutUint32(seg[0:4], uint32(12+len(xmlResp)))
		binary.BigEndian.PutUint32(seg[4:8], uint32(len(xmlResp)))
		seg[8] = 1
		copy(seg[12:], xmlResp)
		writeFakeResp(conn, 0, 1, 0, seg)

	case hik8000.CmdGetDeviceCfgV40:
		buf := make([]byte, 0xB4)
		binary.BigEndian.PutUint32(buf[0x00:0x04], 0xB4)
		copy(buf[0x04:0x24], s.devName)
		copy(buf[0x2C:0x5C], s.serial)
		buf[0x7A] = 1 // DiskNum
		buf[0x7C] = 1 // ChanNum
		buf[0x7D] = 1 // StartChan
		buf[0x82] = 1 // AudioNum
		copy(buf[0x8C:0xA4], s.model)
		writeFakeResp(conn, 0, 1, 0, buf)

	case hik8000.CmdGetCompressCfgV30:
		s.mu.Lock()
		out := append([]byte(nil), s.compress[:]...)
		s.mu.Unlock()
		writeFakeResp(conn, 0, 1, 0, out)

	case hik8000.CmdSetCompressCfgV30:
		if len(payload) < 4+0x74 {
			writeFakeResp(conn, 0, 14, 0, nil)
			return
		}
		s.mu.Lock()
		copy(s.compress[:], payload[4:4+0x74])
		s.mu.Unlock()
		writeFakeResp(conn, 0, 1, 0, nil)

	case hik8000.CmdGetPicCfgV30:
		s.mu.Lock()
		out := append([]byte(nil), s.picBuf[:]...)
		s.mu.Unlock()
		writeFakeResp(conn, 0, 1, 0, out)

	case hik8000.CmdSetPicCfgV30:
		if len(payload) < 4+hik8000.PicCfgV30Size {
			writeFakeResp(conn, 0, 14, 0, nil)
			return
		}
		s.mu.Lock()
		copy(s.picBuf[:], payload[4:4+hik8000.PicCfgV30Size])
		s.mu.Unlock()
		writeFakeResp(conn, 0, 1, 0, nil)

	case hik8000.CmdCaptureJPEG:
		jpeg := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'H', 'I', 'K', '8', '0', '0', '0', 0xFF, 0xD9}
		writeFakeResp(conn, 0, 1, 0, jpeg)

	case hik8000.CmdPTZControl:
		ch := binary.BigEndian.Uint32(payload[0:4])
		pcmd := binary.BigEndian.Uint32(payload[4:8])
		entry := fmt.Sprintf("0x30200:ch=%d:cmd=0x%x", ch, pcmd)
		if len(payload) >= 12 {
			entry += fmt.Sprintf(":arg=%d", binary.BigEndian.Uint32(payload[8:12]))
		}
		s.mu.Lock()
		s.ptzLog = append(s.ptzLog, entry)
		s.mu.Unlock()
		writeFakeResp(conn, 0, 1, 0, nil)

	case hik8000.CmdPTZControlSpeed:
		ch := binary.BigEndian.Uint32(payload[0:4])
		pcmd := binary.BigEndian.Uint32(payload[4:8])
		spd := binary.BigEndian.Uint32(payload[8:12])
		s.mu.Lock()
		s.ptzLog = append(s.ptzLog, fmt.Sprintf("0x30203:ch=%d:cmd=0x%x:speed=%d", ch, pcmd, spd))
		s.mu.Unlock()
		writeFakeResp(conn, 0, 1, 0, nil)

	case hik8000.CmdGetVideoEffect:
		s.mu.Lock()
		eff := s.effect
		s.mu.Unlock()
		writeFakeResp(conn, 0, 1, 0, []byte{eff.Brightness, eff.Contrast, eff.Saturation, eff.Hue})

	case hik8000.CmdSetVideoEffect:
		if len(payload) < 8 {
			writeFakeResp(conn, 0, 14, 0, nil)
			return
		}
		s.mu.Lock()
		s.effect = hik8000.VideoEffect{
			Brightness: payload[4],
			Contrast:   payload[5],
			Saturation: payload[6],
			Hue:        payload[7],
		}
		s.mu.Unlock()
		writeFakeResp(conn, 0, 1, 0, nil)

	case hik8000.CmdGetTime:
		s.mu.Lock()
		dt := s.devTime
		s.mu.Unlock()
		buf := make([]byte, 24)
		binary.BigEndian.PutUint32(buf[0:4], dt.Year)
		binary.BigEndian.PutUint32(buf[4:8], dt.Month)
		binary.BigEndian.PutUint32(buf[8:12], dt.Day)
		binary.BigEndian.PutUint32(buf[12:16], dt.Hour)
		binary.BigEndian.PutUint32(buf[16:20], dt.Minute)
		binary.BigEndian.PutUint32(buf[20:24], dt.Second)
		writeFakeResp(conn, 0, 1, 0, buf)

	case hik8000.CmdSetTime:
		if len(payload) < 24 {
			writeFakeResp(conn, 0, 14, 0, nil)
			return
		}
		s.mu.Lock()
		s.devTime = hik8000.DeviceTime{
			Year:   binary.BigEndian.Uint32(payload[0:4]),
			Month:  binary.BigEndian.Uint32(payload[4:8]),
			Day:    binary.BigEndian.Uint32(payload[8:12]),
			Hour:   binary.BigEndian.Uint32(payload[12:16]),
			Minute: binary.BigEndian.Uint32(payload[16:20]),
			Second: binary.BigEndian.Uint32(payload[20:24]),
		}
		s.mu.Unlock()
		writeFakeResp(conn, 0, 1, 0, nil)

	case hik8000.CmdGetNTP:
		s.mu.Lock()
		out := append([]byte(nil), s.ntpBuf[:]...)
		s.mu.Unlock()
		writeFakeResp(conn, 0, 1, 0, out)

	case hik8000.CmdSetNTP:
		if len(payload) < 0x50 {
			writeFakeResp(conn, 0, 14, 0, nil)
			return
		}
		s.mu.Lock()
		copy(s.ntpBuf[:], payload[:0x50])
		s.mu.Unlock()
		writeFakeResp(conn, 0, 1, 0, nil)

	case hik8000.CmdGetHDCfg:
		if s.noDisk {
			writeFakeResp(conn, 0, 12, 0, nil) // NET_DVR_NODISK
			return
		}
		buf := make([]byte, 8+0x90)
		binary.BigEndian.PutUint32(buf[0:4], uint32(len(buf)))
		binary.BigEndian.PutUint32(buf[4:8], 1) // 1 disk
		e := buf[8:]
		binary.BigEndian.PutUint32(e[0x00:0x04], 0)     // HDNo 0
		binary.BigEndian.PutUint32(e[0x04:0x08], 60906) // CapacityMB
		binary.BigEndian.PutUint32(e[0x08:0x0C], 2048)  // FreeSpaceMB
		binary.BigEndian.PutUint32(e[0x0C:0x10], 0)     // Status Normal
		e[0x10] = 0                                     // ReadWrite
		e[0x11] = 5                                     // SD card
		e[0x18] = 1                                     // Recycling
		writeFakeResp(conn, 0, 1, 0, buf)

	case hik8000.CmdReboot:
		s.mu.Lock()
		s.rebootCount++
		s.mu.Unlock()
		writeFakeResp(conn, 0, 1, 0, nil)

	case hik8000.CmdFormatDisk:
		if len(payload) < 4 {
			writeFakeResp(conn, 0, 14, 0, nil)
			return
		}
		diskNo := binary.BigEndian.Uint32(payload[0:4])
		s.mu.Lock()
		s.formatDisks = append(s.formatDisks, diskNo)
		s.mu.Unlock()
		writeFakeResp(conn, 0, 1, 0, nil)
		writeChunk := func(status uint32, body []byte) {
			hdr := make([]byte, 8+len(body))
			binary.BigEndian.PutUint32(hdr[0:4], uint32(8+len(body)))
			binary.BigEndian.PutUint32(hdr[4:8], status)
			copy(hdr[8:], body)
			_, _ = conn.Write(hdr)
		}
		var prog [8]byte
		binary.BigEndian.PutUint32(prog[0:4], diskNo)
		binary.BigEndian.PutUint32(prog[4:8], 50)
		writeChunk(hik8000.ChunkFormatInProgress, prog[:])
		binary.BigEndian.PutUint32(prog[4:8], 100)
		writeChunk(hik8000.ChunkFormatInProgress, prog[:])
		writeChunk(hik8000.ChunkFormatSuccess, nil)

	case hik8000.CmdGetNetCfgV30:
		s.mu.Lock()
		out := append([]byte(nil), s.netBuf[:]...)
		s.mu.Unlock()
		writeFakeResp(conn, 0, 1, 0, out)

	case hik8000.CmdSetNetCfgV30:
		if len(payload) < hik8000.NetCfgV30Size {
			writeFakeResp(conn, 0, 14, 0, nil)
			return
		}
		s.netSetCalls.Add(1)
		s.mu.Lock()
		copy(s.netBuf[:], payload[:hik8000.NetCfgV30Size])
		drop := s.dropOnNetSet
		s.mu.Unlock()
		if drop {
			_ = conn.Close()
			return
		}
		writeFakeResp(conn, 0, 1, 0, nil)

	case hik8000.CmdGetWiFiCfg:
		if s.noWiFi {
			writeFakeResp(conn, 0, 13, 0, nil)
			return
		}
		s.mu.Lock()
		out := append([]byte(nil), s.wifiBuf[:]...)
		s.mu.Unlock()
		writeFakeResp(conn, 0, 1, 0, out)

	case hik8000.CmdSetWiFiCfg:
		if s.noWiFi {
			writeFakeResp(conn, 0, 13, 0, nil)
			return
		}
		if len(payload) < hik8000.WiFiCfgSize {
			writeFakeResp(conn, 0, 14, 0, nil)
			return
		}
		s.mu.Lock()
		copy(s.wifiBuf[:], payload[:hik8000.WiFiCfgSize])
		drop := s.dropOnWiFiSet
		s.mu.Unlock()
		if drop {
			_ = conn.Close()
			return
		}
		writeFakeResp(conn, 0, 1, 0, nil)

	case hik8000.CmdGetAPInfoList:
		if s.noWiFi {
			writeFakeResp(conn, 0, 13, 0, nil)
			return
		}
		s.mu.Lock()
		out := append([]byte(nil), s.apListBuf[:]...)
		s.mu.Unlock()
		writeFakeResp(conn, 0, 1, 0, out)

	case hik8000.CmdGetWiFiStatus:
		if s.noWiFi {
			writeFakeResp(conn, 0, 13, 0, nil)
			return
		}
		ch := binary.BigEndian.Uint32(payload[0:4])
		if s.wifiStatusCh0 && ch == 1 {
			writeFakeResp(conn, 0, 7, 0, nil) // channel error -> force ch=0 fallback
			return
		}
		buf := make([]byte, hik8000.WiFiStatusSize)
		// EZVIZ BE16(256)+pad header quirk
		buf[0], buf[1], buf[2], buf[3] = 0x01, 0x00, 0x00, 0x00
		buf[0x04] = hik8000.WiFiStatusConnected
		writeFakeResp(conn, 0, 1, 0, buf)

	default:
		writeFakeResp(conn, 0, 13, 0, nil)
	}
}

func withHik8000FallbackPort(t *testing.T, plainPort, tlsPort int) {
	t.Helper()
	hik8000TestMu.Lock()
	origPlain, origTLS, origDial := hik8000FallbackPort, hik8000FallbackTLSPort, hik8000CustomDialFunc
	hik8000FallbackPort = plainPort
	hik8000FallbackTLSPort = tlsPort
	hik8000CustomDialFunc = nil
	hik8000TestMu.Unlock()
	t.Cleanup(func() {
		hik8000TestMu.Lock()
		hik8000FallbackPort = origPlain
		hik8000FallbackTLSPort = origTLS
		hik8000CustomDialFunc = origDial
		hik8000TestMu.Unlock()
	})
}

func TestHikAutoFallbackHTTP404ToPort8000(t *testing.T) {
	// HTTP server answers 404 (just like EZVIZ H6c or ISAPI-disabled device).
	httpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "not found", http.StatusNotFound)
	}))
	defer httpSrv.Close()
	_, httpPortStr, _ := net.SplitHostPort(httpSrv.Listener.Addr().String())
	httpPort, _ := strconv.Atoi(httpPortStr)

	sdkSrv := startFakeHik8000Server(t, false, "CS-H6c-R105-1J5WF0120241012CCWR000000001", "CS-H6c-R105-1J5WF")
	withHik8000FallbackPort(t, sdkSrv.port, sdkSrv.port)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	cam, err := Open(ctx, config.Device{
		Host:     "127.0.0.1",
		Port:     httpPort,
		Vendor:   config.VendorHikvision,
		Username: "admin",
		Password: sdkSrv.password,
	}, 3*time.Second)
	if err != nil {
		t.Fatalf("Open with HTTP 404 should auto-fallback to hik8000: %v", err)
	}
	defer cam.Close()

	streams, err := cam.Probe(ctx)
	if err != nil {
		t.Fatalf("Probe over hik8000 fallback failed: %v", err)
	}
	if len(streams) != 2 {
		t.Fatalf("expected 2 streams (main+sub), got %d: %+v", len(streams), streams)
	}
	// Verify EZVIZ CS-H6c exact mappings: 169 -> 2880x1616, 3 -> 768x432
	if streams[0].Width != 2880 || streams[0].Height != 1616 || streams[0].Compression != "H.265" || streams[0].AudioCodec != "AAC" || !streams[0].AudioEnable || streams[0].BitrateKbps != 1792 || streams[0].GOP != 60 {
		t.Fatalf("unexpected Main stream: %+v", streams[0])
	}
	if streams[1].Width != 768 || streams[1].Height != 432 || streams[1].FPS != 10 || streams[1].BitrateKbps != 768 || streams[1].GOP != 40 {
		t.Fatalf("unexpected Sub stream: %+v", streams[1])
	}
	// STDXMLConfig should be probed only once and cached as unsupported.
	if got := sdkSrv.stdXMLCalls.Load(); got != 1 {
		t.Fatalf("expected lazy STDXMLConfig probe count == 1, got %d", got)
	}
}

func TestHikAutoFallbackHTTP403AndConnRefusedToPort8000(t *testing.T) {
	sdkSrv := startFakeHik8000Server(t, false, "CS-H6c-R105-1J5WF0120241012CCWR000000001", "CS-H6c-R105-1J5WF")
	withHik8000FallbackPort(t, sdkSrv.port, sdkSrv.port)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// 1. HTTP 403 Forbidden -> falls back to Port 8000.
	http403 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "forbidden", http.StatusForbidden)
	}))
	defer http403.Close()
	_, p403Str, _ := net.SplitHostPort(http403.Listener.Addr().String())
	p403, _ := strconv.Atoi(p403Str)

	cam403, err := Open(ctx, config.Device{
		Host: "127.0.0.1", Port: p403, Vendor: config.VendorHikvision, Username: "admin", Password: sdkSrv.password,
	}, 3*time.Second)
	if err != nil {
		t.Fatalf("Open with HTTP 403 should fall back to hik8000: %v", err)
	}
	if streams, err := cam403.Probe(ctx); err != nil || len(streams) != 2 {
		cam403.Close()
		t.Fatalf("Probe after HTTP 403 fallback = (%+v, %v)", streams, err)
	}
	cam403.Close()

	// 2. HTTP connection refused (closed ephemeral port) -> falls back to Port 8000.
	closedLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("ephemeral listen: %v", err)
	}
	_, closedPortStr, _ := net.SplitHostPort(closedLn.Addr().String())
	closedPort, _ := strconv.Atoi(closedPortStr)
	_ = closedLn.Close()

	camRefused, err := Open(ctx, config.Device{
		Host: "127.0.0.1", Port: closedPort, Vendor: config.VendorHikvision, Username: "admin", Password: sdkSrv.password,
	}, 3*time.Second)
	if err != nil {
		t.Fatalf("Open with HTTP connection refused should fall back to hik8000: %v", err)
	}
	if streams, err := camRefused.Probe(ctx); err != nil || len(streams) != 2 {
		camRefused.Close()
		t.Fatalf("Probe after HTTP refused fallback = (%+v, %v)", streams, err)
	}
	camRefused.Close()
}

func TestHikNoFallbackOnHTTP401Unauthorized(t *testing.T) {
	httpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("WWW-Authenticate", `Digest realm="hik", nonce="deadbeef", qop="auth"`)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	}))
	defer httpSrv.Close()
	_, httpPortStr, _ := net.SplitHostPort(httpSrv.Listener.Addr().String())
	httpPort, _ := strconv.Atoi(httpPortStr)

	sdkSrv := startFakeHik8000Server(t, false, "CS-H6c-R105-1J5WF0120241012CCWR000000001", "CS-H6c-R105-1J5WF")
	withHik8000FallbackPort(t, sdkSrv.port, sdkSrv.port)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	badCred := "bad-" + "auth-fixture"
	cam, err := Open(ctx, config.Device{
		Host:     "127.0.0.1",
		Port:     httpPort,
		Vendor:   config.VendorHikvision,
		Username: "admin",
		Password: badCred,
	}, 3*time.Second)
	if err == nil {
		cam.Close()
		t.Fatal("expected HTTP 401 Unauthorized error, got nil")
	}
	if !errors.Is(err, isapi.ErrUnauthorized) {
		t.Fatalf("expected errors.Is(err, isapi.ErrUnauthorized), got: %v", err)
	}
	if got := sdkSrv.conns.Load(); got != 0 {
		t.Fatalf("HTTP 401 MUST NOT fall back to hik8000 Port 8000, but saw %d connections", got)
	}
}

func TestHik8000BinaryFullCapabilitySuiteAndCompressReadback(t *testing.T) {
	sdkSrv := startFakeHik8000Server(t, false, "CS-H6c-R105-1J5WF0120241012CCWR000000001", "CS-H6c-R105-1J5WF")
	withHik8000FallbackPort(t, sdkSrv.port, sdkSrv.port)

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()

	cam, err := Open(ctx, config.Device{
		Host:     "127.0.0.1",
		Port:     8000,
		Vendor:   config.VendorHikvision,
		Username: "admin",
		Password: sdkSrv.password,
	}, 3*time.Second)
	if err != nil {
		t.Fatalf("Open port 8000: %v", err)
	}
	defer cam.Close()

	// 1. DeviceIdentity (SerialNumber)
	id, ok := cam.(DeviceIdentity)
	if !ok {
		t.Fatal("hikCamera must implement DeviceIdentity")
	}
	if sn, err := id.GetSerialNumber(ctx); err != nil || sn != sdkSrv.serial {
		t.Fatalf("GetSerialNumber = (%q, %v), want %q", sn, err, sdkSrv.serial)
	}

	// 2. Apply CompressCfg setters with mandatory read-back verification
	steps := cam.Apply(ctx, Profile{
		Channel:       0,
		Streams:       []int{StreamMain},
		SetCodec:      true,
		Codec:         "H.264",
		SetResolution: true,
		Width:         1920,
		Height:        1080,
		SetFPS:        true,
		FPS:           20,
		SetSmartCodec: true,
		SmartCodec:    true,
		SetGOP:        true,
		GOP:           50,
		SetBitrate:    true,
		Bitrate:       2048,
		BitrateMode:   "CBR",
		SetAudioAAC:   true,
	}, nil)
	for _, st := range steps {
		if !st.OK {
			t.Errorf("Apply step %q failed: detail=%q err=%q", st.Step, st.Detail, st.Err)
		}
	}
	// Verify read-back via Probe
	streams, err := cam.Probe(ctx)
	if err != nil {
		t.Fatalf("Probe after Apply: %v", err)
	}
	main := streams[0]
	if main.Compression != "H.264" || main.Width != 1920 || main.Height != 1080 || main.FPS != 20 || !main.SmartCodec || main.GOP != 50 || main.BitrateKbps != 2048 || main.BitrateMode != "CBR" || !main.AudioEnable || main.AudioCodec != "AAC" {
		t.Fatalf("CompressCfg read-back mismatch: %+v", main)
	}

	// 3. Snapshot (CaptureJPEG 0x30009)
	jpeg, err := cam.Snapshot(ctx, 0, 0)
	if err != nil || !isValidJPEG(jpeg) {
		t.Fatalf("Snapshot binary CaptureJPEG failed: len=%d err=%v", len(jpeg), err)
	}

	// 4. ChannelInfo / SetChannelName / SetOSDLines (PicCfg RMW preserving Raw bytes)
	origMotion := append([]byte(nil), sdkSrv.picBuf[0x260:0x460]...)
	name, lines, enabled, supported, err := cam.ChannelInfo(ctx, 0)
	if err != nil || name != "EZVIZ" || !supported || len(lines) != 1 || enabled[0] {
		t.Fatalf("ChannelInfo = (%q, %v, %v, %v, %v)", name, lines, enabled, supported, err)
	}
	if err := cam.SetChannelName(ctx, 0, "Quay Thu Ngan"); err != nil {
		t.Fatalf("SetChannelName: %v", err)
	}
	applied, err := cam.SetOSDLines(ctx, 0, []string{"Ban 01"}, []bool{true})
	if err != nil || applied != 1 {
		t.Fatalf("SetOSDLines = (%d, %v)", applied, err)
	}
	name2, _, enabled2, _, err := cam.ChannelInfo(ctx, 0)
	if err != nil || name2 != "Ban 01" || !enabled2[0] {
		t.Fatalf("ChannelInfo read-back = (%q, %v, %v)", name2, enabled2, err)
	}
	if !bytes.Equal(sdkSrv.picBuf[0x260:0x460], origMotion) {
		t.Fatal("PicCfg RMW corrupted untouched motion-grid raw bytes!")
	}

	// 5. PTZMove (start/stop with speed, Zoom, Preset)
	ptz, ok := cam.(PTZControl)
	if !ok {
		t.Fatal("hikCamera must implement PTZControl")
	}
	if err := ptz.PTZMove(ctx, 0, "Up", 5, true); err != nil {
		t.Fatalf("PTZMove Up start: %v", err)
	}
	if err := ptz.PTZMove(ctx, 0, "Up", 5, false); err != nil {
		t.Fatalf("PTZMove Up stop: %v", err)
	}
	if err := ptz.PTZMove(ctx, 0, "ZoomTele", 0, true); err != nil {
		t.Fatalf("PTZMove ZoomTele: %v", err)
	}
	if err := ptz.PTZMove(ctx, 0, "GotoPreset:3", 0, true); err != nil {
		t.Fatalf("PTZMove GotoPreset: %v", err)
	}
	sdkSrv.mu.Lock()
	ptzGot := append([]string(nil), sdkSrv.ptzLog...)
	sdkSrv.mu.Unlock()
	if len(ptzGot) != 4 ||
		!strings.Contains(ptzGot[0], "0x30203:ch=1:cmd=0x15:speed=5") ||
		!strings.Contains(ptzGot[1], "0x30203:ch=1:cmd=0xffffffea:speed=5") ||
		!strings.Contains(ptzGot[2], "0x30200:ch=1:cmd=0xb") ||
		!strings.Contains(ptzGot[3], "0x30200:ch=1:cmd=0x27:arg=3") {
		t.Fatalf("unexpected PTZ command sequence: %v", ptzGot)
	}

	// 6. PictureSettings (GetVideoEffect / SetVideoEffect + read-back)
	ps, ok := cam.(PictureSettings)
	if !ok {
		t.Fatal("hikCamera must implement PictureSettings")
	}
	col, _, err := ps.GetPicture(ctx, 0)
	if err != nil || col["Brightness"] != 100 || col["Contrast"] != 110 {
		t.Fatalf("GetPicture = (%v, %v)", col, err)
	}
	col2, _, err := ps.SetPicture(ctx, 0, map[string]any{"Brightness": 180, "Saturation": 140}, nil)
	if err != nil || col2["Brightness"] != 180 || col2["Contrast"] != 110 || col2["Saturation"] != 140 || col2["Hue"] != 130 {
		t.Fatalf("SetPicture read-back = (%v, %v)", col2, err)
	}
	if caps, err := ps.GetPictureCaps(ctx, 0); err != nil || caps["Flip"] != "false" {
		t.Fatalf("GetPictureCaps = (%v, %v)", caps, err)
	}

	// 7. DeviceTimeConfig (GetTime/SetTime + GetNTP/SetNTP)
	tc, ok := cam.(DeviceTimeConfig)
	if !ok {
		t.Fatal("hikCamera must implement DeviceTimeConfig")
	}
	tcfg, err := tc.GetTimeConfig(ctx)
	if err != nil || tcfg.CurrentTime != "2026-12-05 02:16:42" || !tcfg.NTPEnable || tcfg.NTPAddress != "0.amazon.pool.ntp.org" || tcfg.TimeZone != 7 {
		t.Fatalf("GetTimeConfig = (%+v, %v)", tcfg, err)
	}
	if err := tc.SetTimeConfig(ctx, dahua.TimeConfig{
		CurrentTime:  "2026-12-05 10:20:30",
		NTPEnable:    true,
		NTPAddress:   "time.google.com",
		NTPPort:      123,
		UpdatePeriod: 30,
		TimeZone:     7,
	}); err != nil {
		t.Fatalf("SetTimeConfig: %v", err)
	}
	tcfg2, err := tc.GetTimeConfig(ctx)
	if err != nil || tcfg2.CurrentTime != "2026-12-05 10:20:30" || tcfg2.NTPAddress != "time.google.com" || tcfg2.UpdatePeriod != 30 {
		t.Fatalf("GetTimeConfig after set = (%+v, %v)", tcfg2, err)
	}
	// HTML <input type="datetime-local" step="1"> omits :00 when seconds == 0.
	if err := tc.SetTimeConfig(ctx, dahua.TimeConfig{
		CurrentTime: "2026-12-05 10:20",
		NTPEnable:   true,
	}); err != nil {
		t.Fatalf("SetTimeConfig without seconds: %v", err)
	}
	tcfg3, err := tc.GetTimeConfig(ctx)
	if err != nil || tcfg3.CurrentTime != "2026-12-05 10:20:00" {
		t.Fatalf("GetTimeConfig after minute-precision set = (%+v, %v)", tcfg3, err)
	}
	if parsed, err := parseDeviceDateTime("2026-12-05T10:20"); err != nil || parsed.Hour() != 10 || parsed.Minute() != 20 || parsed.Second() != 0 {
		t.Fatalf("parseDeviceDateTime ISO minute-precision = (%v, %v)", parsed, err)
	}

	// 8. StorageManager (GetHDCfg 0x111050)
	sm, ok := cam.(StorageManager)
	if !ok {
		t.Fatal("hikCamera must implement StorageManager")
	}
	devs, err := sm.GetStorageInfo(ctx)
	if err != nil || len(devs) != 1 || devs[0].Name != "SD-0" || devs[0].State != "Success" || !dahua.HasUsableStorage(devs) {
		t.Fatalf("GetStorageInfo = (%+v, %v)", devs, err)
	}
	// ErrNoDisk returns empty slice without error
	sdkSrv.noDisk = true
	if emptyDevs, err := sm.GetStorageInfo(ctx); err != nil || len(emptyDevs) != 0 {
		t.Fatalf("GetStorageInfo noDisk = (%+v, %v), want empty nil err", emptyDevs, err)
	}

	// 9. Reboot (0x30900)
	rb, ok := cam.(Rebooter)
	if !ok {
		t.Fatal("hikCamera must implement Rebooter")
	}
	if err := rb.Reboot(ctx); err != nil {
		t.Fatalf("Reboot: %v", err)
	}
	sdkSrv.mu.Lock()
	reboots := sdkSrv.rebootCount
	sdkSrv.mu.Unlock()
	if reboots != 1 {
		t.Fatalf("expected rebootCount == 1, got %d", reboots)
	}

	// STDXMLConfig was cached after the very first probe
	if calls := sdkSrv.stdXMLCalls.Load(); calls != 1 {
		t.Fatalf("expected STDXMLConfig probed exactly once across all operations, got %d", calls)
	}
}

func TestHik8000STDXMLSupportedAndSnapshotFallback(t *testing.T) {
	sdkSrv := startFakeHik8000Server(t, true, "DS-7108NI-Q120240101CCRR123456789", "DS-7108NI-Q1/M")
	sdkSrv.stdXMLSnapFail = true
	withHik8000FallbackPort(t, sdkSrv.port, sdkSrv.port)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	cam, err := Open(ctx, config.Device{
		Host:     "127.0.0.1",
		Port:     8000,
		Vendor:   config.VendorHikvision,
		Username: "admin",
		Password: sdkSrv.password,
	}, 3*time.Second)
	if err != nil {
		t.Fatalf("Open port 8000 STDXML: %v", err)
	}
	defer cam.Close()

	// Probe should use STDXMLConfig XML path (returning STDXML-Cam 1920x1080)
	streams, err := cam.Probe(ctx)
	if err != nil || len(streams) != 1 || streams[0].Name != "STDXML-Cam" || streams[0].Width != 1920 {
		t.Fatalf("STDXML Probe = (%+v, %v)", streams, err)
	}

	// Snapshot should gracefully fall back to CaptureJPEG (0x30009) when STDXML snapshot fails!
	jpeg, err := cam.Snapshot(ctx, 0, 0)
	if err != nil || !isValidJPEG(jpeg) {
		t.Fatalf("Snapshot fallback to CaptureJPEG failed: len=%d err=%v", len(jpeg), err)
	}
}

func TestHikHTTPOnlyReturnsCleanErrUnsupported(t *testing.T) {
	httpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ISAPI/System/deviceInfo":
			_, _ = w.Write([]byte(`<DeviceInfo><model>DS-2CD2143G0-I</model><serialNumber>HIK-HTTP-SN-001</serialNumber></DeviceInfo>`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer httpSrv.Close()
	_, httpPortStr, _ := net.SplitHostPort(httpSrv.Listener.Addr().String())
	httpPort, _ := strconv.Atoi(httpPortStr)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	cam, err := Open(ctx, config.Device{
		Host:     "127.0.0.1",
		Port:     httpPort,
		Vendor:   config.VendorHikvision,
		Username: "admin",
		Password: "pw",
	}, 3*time.Second)
	if err != nil {
		t.Fatalf("Open HTTP Hikvision: %v", err)
	}
	defer cam.Close()

	if sn, err := cam.(DeviceIdentity).GetSerialNumber(ctx); err != nil || sn != "HIK-HTTP-SN-001" {
		t.Fatalf("HTTP GetSerialNumber = (%q, %v)", sn, err)
	}
	if err := cam.(PTZControl).PTZMove(ctx, 0, "Up", 5, true); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("HTTP PTZMove err = %v, want ErrUnsupported", err)
	}
	if _, _, err := cam.(PictureSettings).GetPicture(ctx, 0); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("HTTP GetPicture err = %v, want ErrUnsupported", err)
	}
	if _, _, err := cam.(PictureSettings).SetPicture(ctx, 0, nil, nil); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("HTTP SetPicture err = %v, want ErrUnsupported", err)
	}
	if _, err := cam.(PictureSettings).GetPictureCaps(ctx, 0); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("HTTP GetPictureCaps err = %v, want ErrUnsupported", err)
	}
	if _, err := cam.(DeviceTimeConfig).GetTimeConfig(ctx); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("HTTP GetTimeConfig err = %v, want ErrUnsupported", err)
	}
	if err := cam.(DeviceTimeConfig).SetTimeConfig(ctx, dahua.TimeConfig{}); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("HTTP SetTimeConfig err = %v, want ErrUnsupported", err)
	}
	if _, err := cam.(NetworkSettings).GetWiFiConfig(ctx); !errors.Is(err, errHikWiFiUnsupported) || !errors.Is(err, ErrUnsupported) {
		t.Fatalf("HTTP GetWiFiConfig err = %v, want errHikWiFiUnsupported/ErrUnsupported", err)
	}
	if err := cam.(NetworkSettings).SetWiFiConfig(ctx, "wlan0", "Lab", "Secret1234", ""); !errors.Is(err, errHikWiFiUnsupported) || !errors.Is(err, ErrUnsupported) {
		t.Fatalf("HTTP SetWiFiConfig err = %v, want errHikWiFiUnsupported/ErrUnsupported", err)
	}
	if _, err := cam.(NetworkSettings).ScanWiFi(ctx); !errors.Is(err, errHikWiFiUnsupported) || !errors.Is(err, ErrUnsupported) {
		t.Fatalf("HTTP ScanWiFi err = %v, want errHikWiFiUnsupported/ErrUnsupported", err)
	}
}

func TestHik8000BinaryNetworkAndWiFiSuite(t *testing.T) {
	sdkSrv := startFakeHik8000Server(t, false, "CS-H6c-TEST-NET-0001", "CS-H6c-R105-1J5WF")
	sdkSrv.wifiStatusCh0 = true // verify ch=1 -> ch=0 fallback on GetWiFiStatus
	withHik8000FallbackPort(t, sdkSrv.port, sdkSrv.port)

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()

	cam, err := Open(ctx, config.Device{
		Host: "127.0.0.1", Port: 8000, Vendor: config.VendorHikvision, Username: "admin", Password: sdkSrv.password,
	}, 3*time.Second)
	if err != nil {
		t.Fatalf("Open port 8000: %v", err)
	}
	defer cam.Close()

	ns, ok := cam.(NetworkSettings)
	if !ok {
		t.Fatal("hikCamera must implement NetworkSettings")
	}

	// 1. GetNetworkConfig (binary GET_NETCFG_V30)
	netCfg, err := ns.GetNetworkConfig(ctx)
	if err != nil {
		t.Fatalf("GetNetworkConfig: %v", err)
	}
	if netCfg.DefaultInterface != "1" {
		t.Fatalf("DefaultInterface = %q, want \"1\"", netCfg.DefaultInterface)
	}
	nic := netCfg.Interfaces["1"]
	if nic == nil || nic["IPAddress"] != "192.168.1.230" || nic["SubnetMask"] != "255.255.255.0" ||
		nic["DefaultGateway"] != "192.168.1.1" || nic["DhcpEnable"] != true ||
		nic["PhysicalAddress"] != "02:00:5e:aa:bb:cc" || nic["MTU"] != 1500 {
		t.Fatalf("GetNetworkConfig nic1 = %+v", nic)
	}

	// 2. Invalid IPv4 / non-contiguous subnet mask / unknown iface MUST fail before touching network!
	badCases := []struct {
		name, iface, ip, mask, gw string
		dns                       []string
	}{
		{"bad iface", "eth9", "192.168.1.50", "255.255.255.0", "192.168.1.1", nil},
		{"bad ip", "1", "192.168.1.999", "255.255.255.0", "192.168.1.1", nil},
		{"zero ip", "1", "0.0.0.0", "255.255.255.0", "192.168.1.1", nil},
		{"non-contiguous mask", "1", "192.168.1.50", "255.0.255.0", "192.168.1.1", nil},
		{"bad gw", "1", "192.168.1.50", "255.255.255.0", "bad-gw", nil},
		{"bad dns", "1", "192.168.1.50", "255.255.255.0", "192.168.1.1", []string{"1.1.1.bad"}},
	}
	for _, tc := range badCases {
		if err := ns.SetStaticIP(ctx, tc.iface, false, tc.ip, tc.mask, tc.gw, tc.dns); err == nil {
			t.Errorf("SetStaticIP(%s) = nil, want validation error", tc.name)
		}
	}
	if got := sdkSrv.netSetCalls.Load(); got != 0 {
		t.Fatalf("invalid SetStaticIP inputs MUST NOT reach device, got %d SET calls", got)
	}

	// 3. Static IP write + RMW preservation (wDVRPort=8000, wHttpPortNo=80, wMTU=1500, MAC, tail)
	origTail := append([]byte(nil), sdkSrv.netBuf[0x1D4:hik8000.NetCfgV30Size]...)
	if err := ns.SetStaticIP(ctx, "1", false, "192.168.1.88", "255.255.255.0", "192.168.1.1", []string{"1.1.1.1", "8.8.8.8"}); err != nil {
		t.Fatalf("SetStaticIP static: %v", err)
	}
	afterStatic, err := ns.GetNetworkConfig(ctx)
	if err != nil {
		t.Fatalf("GetNetworkConfig after static: %v", err)
	}
	nicAfter := afterStatic.Interfaces["1"]
	if nicAfter["DhcpEnable"] != false || nicAfter["IPAddress"] != "192.168.1.88" || nicAfter["SubnetMask"] != "255.255.255.0" || nicAfter["DefaultGateway"] != "192.168.1.1" {
		t.Fatalf("GetNetworkConfig after static = %+v", nicAfter)
	}
	sdkSrv.mu.Lock()
	if binary.BigEndian.Uint16(sdkSrv.netBuf[0x038:0x03A]) != 8000 ||
		binary.BigEndian.Uint16(sdkSrv.netBuf[0x03A:0x03C]) != 1500 ||
		binary.BigEndian.Uint16(sdkSrv.netBuf[0x14E:0x150]) != 80 ||
		!bytes.Equal(sdkSrv.netBuf[0x1D4:hik8000.NetCfgV30Size], origTail) {
		sdkSrv.mu.Unlock()
		t.Fatal("SetStaticIP RMW clobbered DVRPort/HTTPPort/MTU/tail bytes!")
	}
	sdkSrv.mu.Unlock()

	// 4. DHCP toggle + graceful socket drop handling on IP change
	sdkSrv.mu.Lock()
	sdkSrv.dropOnNetSet = true
	sdkSrv.mu.Unlock()
	if err := ns.SetStaticIP(ctx, "eth0", true, "", "", "", nil); err != nil {
		t.Fatalf("SetStaticIP DHCP with post-write socket drop should succeed gracefully, got: %v", err)
	}
	sdkSrv.mu.Lock()
	sdkSrv.dropOnNetSet = false
	if sdkSrv.netBuf[0x0D2] != hik8000.DHCPEnabled {
		sdkSrv.mu.Unlock()
		t.Fatalf("expected DHCP enabled on wire, got %d", sdkSrv.netBuf[0x0D2])
	}
	sdkSrv.mu.Unlock()

	// 5. GetWiFiConfig (must NOT expose PSK in JSON!)
	wifiMap, err := ns.GetWiFiConfig(ctx)
	if err != nil {
		t.Fatalf("GetWiFiConfig: %v", err)
	}
	rawJSON, _ := json.Marshal(wifiMap)
	if strings.Contains(string(rawJSON), "SyntheticWifiPass#1") {
		t.Fatal("GetWiFiConfig JSON leaked Wi-Fi PSK!")
	}
	wlan := wifiMap["wlan0"]
	if wlan == nil || wlan["SSID"] != "Lab-WiFi-5G" || wlan["Enable"] != true ||
		wlan["Encryption"] != "WPA2-PSK" || wlan["Connected"] != true || wlan["Status"] != 1 ||
		wlan["IPAddress"] != "192.168.1.230" || wlan["PhysicalAddress"] != "02:00:5e:aa:bb:cc" {
		t.Fatalf("GetWiFiConfig wlan0 = %+v", wlan)
	}

	// 6. SetWiFiConfig preserving existing PSK when password == ""
	if err := ns.SetWiFiConfig(ctx, "wlan0", "Lab-WiFi-5G", "", ""); err != nil {
		t.Fatalf("SetWiFiConfig keep PSK: %v", err)
	}
	sdkSrv.mu.Lock()
	if !bytes.Contains(sdkSrv.wifiBuf[0x5C:0x9B], []byte("SyntheticWifiPass#1")) {
		sdkSrv.mu.Unlock()
		t.Fatal("SetWiFiConfig with empty password clobbered existing PSK!")
	}
	sdkSrv.mu.Unlock()

	// 7. SetWiFiConfig with new SSID + password + post-write socket drop
	sdkSrv.mu.Lock()
	sdkSrv.dropOnWiFiSet = true
	sdkSrv.mu.Unlock()
	if err := ns.SetWiFiConfig(ctx, "wlan0", "Lab-New-AP", "NewLabPass2026!", "WPA2-PSK"); err != nil {
		t.Fatalf("SetWiFiConfig with post-write drop: %v", err)
	}
	sdkSrv.mu.Lock()
	sdkSrv.dropOnWiFiSet = false
	if !bytes.HasPrefix(sdkSrv.wifiBuf[0x30:0x50], []byte("Lab-New-AP\x00")) ||
		!bytes.HasPrefix(sdkSrv.wifiBuf[0x5C:0x9B], []byte("NewLabPass2026!\x00")) {
		sdkSrv.mu.Unlock()
		t.Fatal("SetWiFiConfig did not write new SSID/PSK cleanly")
	}
	// Regression: existing Hex PSK (byKeyType=1) must reset to WiFiKeyASCII(0) when saving an ASCII passphrase.
	clear(sdkSrv.wifiBuf[0x58:0xEC])
	binary.BigEndian.PutUint32(sdkSrv.wifiBuf[0x54:0x58], hik8000.WiFiSecurityWPA2PSK)
	binary.BigEndian.PutUint32(sdkSrv.wifiBuf[0x58:0x5C], 64)
	copy(sdkSrv.wifiBuf[0x9C:0xE0], strings.Repeat("a1b2c3d4", 8))
	sdkSrv.wifiBuf[0x9B] = hik8000.WiFiEncryptAES
	sdkSrv.wifiBuf[0xE0] = hik8000.WiFiKeyHex
	sdkSrv.mu.Unlock()

	if err := ns.SetWiFiConfig(ctx, "wlan0", "Lab-ASCII-AP", "AsciiPass2026!", ""); err != nil {
		t.Fatalf("SetWiFiConfig Hex->ASCII transition failed: %v", err)
	}
	sdkSrv.mu.Lock()
	if sdkSrv.wifiBuf[0xE0] != hik8000.WiFiKeyASCII ||
		binary.BigEndian.Uint32(sdkSrv.wifiBuf[0x58:0x5C]) != uint32(len("AsciiPass2026!")) ||
		!bytes.HasPrefix(sdkSrv.wifiBuf[0x5C:0x9B], []byte("AsciiPass2026!\x00")) ||
		!bytes.Equal(sdkSrv.wifiBuf[0x9C:0xE0], make([]byte, 0x44)) {
		sdkSrv.mu.Unlock()
		t.Fatal("SetWiFiConfig Hex->ASCII did not reset byKeyType=0 and write ASCII passphrase cleanly")
	}
	sdkSrv.mu.Unlock()

	// 8. ScanWiFi: deduped by SSID (keeping strongest signal), sorted descending, empty SSID skipped
	aps, err := ns.ScanWiFi(ctx)
	if err != nil {
		t.Fatalf("ScanWiFi: %v", err)
	}
	if len(aps) != 2 {
		t.Fatalf("ScanWiFi len = %d, want 2 (deduped + hidden skipped): %+v", len(aps), aps)
	}
	if aps[0].SSID != "Lab-WiFi-5G" || aps[0].LinkQuality != 94 || aps[0].AuthMode != "WPA2-PSK" {
		t.Errorf("ScanWiFi[0] = %+v, want Lab-WiFi-5G 94%% WPA2-PSK", aps[0])
	}
	if aps[1].SSID != "Lab-WiFi-2G" || aps[1].LinkQuality != 42 || aps[1].AuthMode != "WPA-PSK" {
		t.Errorf("ScanWiFi[1] = %+v, want Lab-WiFi-2G 42%% WPA-PSK", aps[1])
	}

	// 9. Wired-only Port 8000 camera returning status=13 on Wi-Fi maps cleanly to ErrUnsupported
	sdkSrv.noWiFi = true
	if _, err := ns.GetWiFiConfig(ctx); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("wired-only GetWiFiConfig err = %v, want ErrUnsupported", err)
	}
	if _, err := ns.ScanWiFi(ctx); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("wired-only ScanWiFi err = %v, want ErrUnsupported", err)
	}
}

func TestHik8000STDXMLNetworkFallbackToBinary(t *testing.T) {
	sdkSrv := startFakeHik8000Server(t, true, "DS-7108NI-Q1-TEST-01", "DS-7108NI-Q1/M")
	withHik8000FallbackPort(t, sdkSrv.port, sdkSrv.port)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	cam, err := Open(ctx, config.Device{
		Host: "127.0.0.1", Port: 8000, Vendor: config.VendorHikvision, Username: "admin", Password: sdkSrv.password,
	}, 3*time.Second)
	if err != nil {
		t.Fatalf("Open STDXML: %v", err)
	}
	defer cam.Close()

	ns := cam.(NetworkSettings)

	// 1. When STDXML /ISAPI/System/Network/interfaces succeeds, use XML path (192.168.50.10).
	xmlCfg, err := ns.GetNetworkConfig(ctx)
	if err != nil || xmlCfg.Interfaces["1"]["IPAddress"] != "192.168.50.10" {
		t.Fatalf("STDXML GetNetworkConfig = (%+v, %v), want 192.168.50.10", xmlCfg, err)
	}

	// 2. When STDXML returns status=13 NOSUPPORT for network, automatically fall back to binary GET_NETCFG_V30 (192.168.1.230)!
	sdkSrv.stdXMLNetFail = true
	binCfg, err := ns.GetNetworkConfig(ctx)
	if err != nil || binCfg.Interfaces["1"]["IPAddress"] != "192.168.1.230" {
		t.Fatalf("STDXML->binary fallback GetNetworkConfig = (%+v, %v), want 192.168.1.230", binCfg, err)
	}
	if err := ns.SetStaticIP(ctx, "1", false, "192.168.1.77", "255.255.255.0", "192.168.1.1", []string{"8.8.8.8"}); err != nil {
		t.Fatalf("STDXML->binary fallback SetStaticIP: %v", err)
	}
	binCfg2, err := ns.GetNetworkConfig(ctx)
	if err != nil || binCfg2.Interfaces["1"]["IPAddress"] != "192.168.1.77" {
		t.Fatalf("after fallback SetStaticIP = (%+v, %v), want 192.168.1.77", binCfg2, err)
	}
}

func TestHik8000HybridLinkedIPCIgnoresNVRChannel(t *testing.T) {
	// Standalone 1-channel EZVIZ IPC linked to a separate NVR (NVRID != "", NVRChannel == 12)
	// must probe/query channel 1 on itself, NOT channel 12 (which belongs to the NVR).
	sdkSrv := startFakeHik8000Server(t, false, "CS-H8c-R100-TEST-00001", "CS-H8c-R100-1K2WKFL")
	withHik8000FallbackPort(t, sdkSrv.port, sdkSrv.port)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	cam, err := Open(ctx, config.Device{
		Host:       "127.0.0.1",
		Port:       8000,
		Vendor:     config.VendorHikvision,
		Username:   "admin",
		Password:   sdkSrv.password,
		NVRID:      "192.168.1.245:89",
		NVRChannel: 12,
	}, 3*time.Second)
	if err != nil {
		t.Fatalf("Open hybrid-linked EZVIZ IPC: %v", err)
	}
	defer cam.Close()

	hc := cam.(*hikCamera)
	if got := hc.resolveChannel1(0); got != 1 {
		t.Fatalf("resolveChannel1(0) with NVRID set = %d, want 1", got)
	}
	if chans := hc.binaryChannels(ctx); len(chans) == 0 || chans[0] != 1 {
		t.Fatalf("binaryChannels with NVRID set = %v, want [1]", chans)
	}
	streams, err := cam.Probe(ctx)
	if err != nil || len(streams) == 0 || streams[0].Channel != 1 {
		t.Fatalf("Probe on hybrid-linked EZVIZ IPC = (%+v, %v), want channel 1 streams", streams, err)
	}

	// Direct NVR channel entry (NVRID == "", NVRChannel == 12) must still resolve to channel 12.
	hcDirect := &hikCamera{device: config.Device{NVRChannel: 12}}
	if got := hcDirect.resolveChannel1(0); got != 12 {
		t.Fatalf("resolveChannel1(0) direct NVR entry = %d, want 12", got)
	}
	if chans := hcDirect.binaryChannels(ctx); len(chans) != 1 || chans[0] != 12 {
		t.Fatalf("binaryChannels direct NVR entry = %v, want [12]", chans)
	}
}

// --- EZVIZ Port 8000 SD-card recording search & playback (binary mode) ---

func startEZVIZRecordingFixture(t *testing.T) (*hik8000test.Server, *hik8000test.Fixture) {
	t.Helper()
	fx, err := hik8000test.GeneratePS(t.TempDir(), hik8000test.VideoH265, 3, 20)
	if err != nil {
		if errors.Is(err, hik8000test.ErrNoFFmpeg) {
			t.Skipf("ffmpeg unavailable: %v", err)
		}
		t.Fatalf("GeneratePS: %v", err)
	}
	srv, err := hik8000test.NewServer()
	if err != nil {
		t.Fatalf("fake EZVIZ: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	srv.IMKH = fx.IMKH
	srv.Clip = fx.PS
	srv.ChunkSize = 9000
	day := time.Date(2026, 12, 5, 0, 0, 0, 0, time.Local)
	srv.Files = []hik8000test.FileEntry{
		{Name: "ch01_00000000145000013", Start: day.Add(9*time.Hour + 30*time.Minute + 53*time.Second), End: day.Add(9*time.Hour + 51*time.Minute + 39*time.Second), Size: 265819823},
		{Name: "ch01_00000000189000600", Start: day.Add(9*time.Hour + 51*time.Minute + 40*time.Second), End: day.Add(10*time.Hour + 15*time.Minute), Size: 50331648, StreamType: 0},
		{Name: "ch01_00000000200000013", Start: day.Add(20 * time.Hour), End: day.Add(20*time.Hour + 10*time.Minute), Size: 1000},
	}
	withHik8000FallbackPort(t, srv.Port(), srv.Port())
	return srv, fx
}

func probeStreams(t *testing.T, path string) (video, audio map[string]string) {
	t.Helper()
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe unavailable")
	}
	out, err := exec.Command("ffprobe", "-v", "error", "-show_entries", "stream=codec_type,codec_name,codec_tag_string,width,height", "-of", "json", path).Output()
	if err != nil {
		t.Fatalf("ffprobe: %v", err)
	}
	var p struct {
		Streams []map[string]any `json:"streams"`
	}
	if err := json.Unmarshal(out, &p); err != nil {
		t.Fatalf("ffprobe json: %v", err)
	}
	for _, s := range p.Streams {
		m := map[string]string{}
		for k, v := range s {
			m[k] = fmt.Sprint(v)
		}
		switch m["codec_type"] {
		case "video":
			video = m
		case "audio":
			audio = m
		}
	}
	return video, audio
}

func TestHik8000EZVIZFindRecordingsStreamNativeAndPlayback(t *testing.T) {
	srv, fx := startEZVIZRecordingFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	cam, err := Open(ctx, config.Device{Host: "127.0.0.1", Port: 8000, Vendor: config.VendorHikvision, Username: srv.Username, Password: srv.Password}, 5*time.Second)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer cam.Close()
	rec, ok := cam.(Recorder)
	if !ok {
		t.Fatal("hikCamera must implement Recorder")
	}
	if bp, ok := cam.(BinaryPlayback); !ok || !bp.HasBinaryPlayback() {
		t.Fatal("Port 8000 hikCamera must report binary playback")
	}

	// 1. FindRecordings over FindFile_V30 (ISAPI search is unavailable on EZVIZ).
	day := time.Date(2026, 12, 5, 0, 0, 0, 0, time.Local)
	list, err := rec.FindRecordings(ctx, 0, day.Add(9*time.Hour), day.Add(12*time.Hour))
	if err != nil {
		t.Fatalf("FindRecordings: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("expected 2 overlapping segments, got %d: %+v", len(list), list)
	}
	r0 := list[0]
	if r0.Channel != 0 || r0.StartTime != "2026-12-05 09:30:53" || r0.EndTime != "2026-12-05 09:51:39" ||
		r0.Duration != 1246 || r0.Length != 265819823 || r0.FilePath != "ch01_00000000145000013" ||
		r0.Type != "ps" || r0.VideoStream != "Main" || len(r0.Events) != 1 || r0.Events[0] != "Event" {
		t.Fatalf("unexpected first recording: %+v", r0)
	}
	if list[1].Events[0] != "Scheduled" {
		t.Fatalf("expected scheduled type for suffix 00, got %+v", list[1])
	}
	if got := srv.STDXMLProbes.Load(); got != 1 {
		t.Fatalf("STDXMLConfig should be probed once, got %d", got)
	}
	reqs := srv.TimeRequests()
	if len(reqs) != 1 || reqs[0].Channel != 1 || reqs[0].Start != [6]uint32{2026, 12, 5, 9, 0, 0} {
		t.Fatalf("unexpected FindFile request (channel/wall clock): %+v", reqs)
	}

	clipStart := day.Add(9*time.Hour + 33*time.Minute + 11*time.Second)
	clipEnd := clipStart.Add(15 * time.Second)

	// 2. StreamNative -> range-exact IMKH + MPEG-PS via GetFileByTime.
	var native bytes.Buffer
	if err := rec.StreamNative(ctx, &native, 0, clipStart, clipEnd); err != nil {
		t.Fatalf("StreamNative: %v", err)
	}
	if !bytes.Equal(native.Bytes(), append(append([]byte(nil), fx.IMKH...), fx.PS...)) {
		t.Fatalf("StreamNative output mismatch: %d bytes", native.Len())
	}

	// 3. StreamPlayback -> pure-Go fMP4 (hvc1 + mp4a), decodable with 0 errors.
	mp4Path := filepath.Join(t.TempDir(), "playback.mp4")
	f, err := os.Create(mp4Path)
	if err != nil {
		t.Fatal(err)
	}
	perr := rec.StreamPlayback(ctx, f, 0, clipStart, clipEnd)
	_ = f.Close()
	if perr != nil {
		t.Fatalf("StreamPlayback: %v", perr)
	}
	head := make([]byte, 8)
	if fh, err := os.Open(mp4Path); err == nil {
		_, _ = io.ReadFull(fh, head)
		_ = fh.Close()
	}
	if string(head[4:8]) != "ftyp" {
		t.Fatalf("fMP4 must start with ftyp, got %q", head[4:8])
	}
	v, a := probeStreams(t, mp4Path)
	if v["codec_name"] != "hevc" || v["codec_tag_string"] != "hvc1" || v["width"] != "320" || v["height"] != "240" {
		t.Fatalf("unexpected video stream: %v", v)
	}
	if a["codec_name"] != "aac" {
		t.Fatalf("unexpected audio stream: %v", a)
	}
	if out, err := exec.Command("ffmpeg", "-nostdin", "-v", "error", "-i", mp4Path, "-f", "null", "-").CombinedOutput(); err != nil || strings.TrimSpace(string(out)) != "" {
		t.Fatalf("ffmpeg decode errors: %v %s", err, out)
	}

	// 4. StreamPlaybackFast uses the same ~8x Port 8000 path (no RTSP).
	var fast bytes.Buffer
	if err := rec.StreamPlaybackFast(ctx, &fast, 0, clipStart, clipEnd); err != nil {
		t.Fatalf("StreamPlaybackFast: %v", err)
	}
	if fast.Len() < 1024 || string(fast.Bytes()[4:8]) != "ftyp" {
		t.Fatalf("StreamPlaybackFast produced %d bytes", fast.Len())
	}

	for _, r := range srv.TimeRequests()[1:] {
		if r.Cmd != 0x00030102 || r.Download != 1 || r.Channel != 1 ||
			r.Start != [6]uint32{2026, 12, 5, 9, 33, 11} || r.End != [6]uint32{2026, 12, 5, 9, 33, 26} {
			t.Fatalf("unexpected GetFileByTime request: %+v", r)
		}
	}
	deadline := time.Now().Add(3 * time.Second)
	for srv.PlayStops.Load() < 3 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if srv.PlayStarts.Load() != 3 || srv.PlayStops.Load() != 3 {
		t.Fatalf("PLAYSTART/PLAYSTOP = %d/%d, want 3/3", srv.PlayStarts.Load(), srv.PlayStops.Load())
	}
}

func TestHik8000EZVIZPlaybackErrorsSurface(t *testing.T) {
	srv, _ := startEZVIZRecordingFixture(t)
	srv.PlaybackStatus = 13
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cam, err := Open(ctx, config.Device{Host: "127.0.0.1", Port: 8000, Vendor: config.VendorHikvision, Username: srv.Username, Password: srv.Password}, 5*time.Second)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer cam.Close()
	rec := cam.(Recorder)
	start := time.Date(2026, 12, 5, 9, 33, 11, 0, time.Local)
	// Port 8000 configured: NOSUPPORT must surface (never fall back to HTTP ISAPI on :8000).
	if err := rec.StreamNative(ctx, io.Discard, 0, start, start.Add(10*time.Second)); !errors.Is(err, hik8000.ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported from StreamNative, got %v", err)
	}
	if err := rec.StreamPlayback(ctx, io.Discard, 0, start, start.Add(10*time.Second)); !errors.Is(err, hik8000.ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported from StreamPlayback, got %v", err)
	}
	srv.FindV30Status = 12 // NET_DVR_NODISK -> empty list, no error
	if list, err := rec.FindRecordings(ctx, 0, start, start.Add(time.Hour)); err != nil || len(list) != 0 {
		t.Fatalf("no-disk FindRecordings = (%v, %v), want empty", list, err)
	}
}

func TestResolveBinaryDiskNoExactHDNo(t *testing.T) {
	hdCfg := &hik8000.HDCfg{
		HDCount: 3,
		Disks: []hik8000.HDInfo{
			{HDNo: 0, CapacityMB: 60906, Status: 0, Type: 5},
			{HDNo: 1, CapacityMB: 476940, Status: 0, Type: 0},
			{HDNo: 2, CapacityMB: 0, Status: 14, Type: 0}, // non-existent local slot
		},
	}

	cases := []struct {
		name    string
		isEZVIZ bool
		want    uint32
		wantErr bool
	}{
		{name: "SD-0", isEZVIZ: true, want: 0},
		{name: "sd-0", isEZVIZ: true, want: 0},
		{name: "0", isEZVIZ: true, want: 0},
		{name: "HDD-1", isEZVIZ: false, want: 1},
		{name: "SD-1", isEZVIZ: true, want: 1},
		{name: "HDD-2", isEZVIZ: false, wantErr: true}, // status 14 absent
		{name: "SD-9", isEZVIZ: true, wantErr: true},
		{name: "", isEZVIZ: true, wantErr: true},
	}
	for _, tc := range cases {
		got, err := resolveBinaryDiskNo(tc.name, hdCfg, tc.isEZVIZ)
		if tc.wantErr {
			if err == nil {
				t.Errorf("resolveBinaryDiskNo(%q) = %d, want error", tc.name, got)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Errorf("resolveBinaryDiskNo(%q) = (%d, %v), want (%d, nil)", tc.name, got, err, tc.want)
		}
	}
}

func TestHikCameraFormatStorageBinaryAndISAPI(t *testing.T) {
	t.Run("BinaryPort8000_EZVIZ_SD0", func(t *testing.T) {
		sdkSrv := startFakeHik8000Server(t, false, "CS-TY1-R101-1G2WF0120240101AAWR999999999", "CS-TY1-R101-1G2WF")
		withHik8000FallbackPort(t, sdkSrv.port, sdkSrv.port)

		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		cam, err := Open(ctx, config.Device{
			Host:     "127.0.0.1",
			Port:     8000,
			Vendor:   config.VendorHikvision,
			Username: sdkSrv.username,
			Password: sdkSrv.password,
		}, 5*time.Second)
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		defer cam.Close()

		sm := cam.(StorageManager)
		devs, err := sm.GetStorageInfo(ctx)
		if err != nil || len(devs) != 1 || devs[0].Name != "SD-0" {
			t.Fatalf("GetStorageInfo = (%+v, %v), want SD-0", devs, err)
		}
		if err := sm.FormatStorage(ctx, "SD-0"); err != nil {
			t.Fatalf("FormatStorage(SD-0): %v", err)
		}
		if err := sm.FormatStorage(ctx, "SD-9"); err == nil {
			t.Fatalf("FormatStorage(SD-9) succeeded, want not-found error")
		}

		sdkSrv.mu.Lock()
		gotDisks := append([]uint32(nil), sdkSrv.formatDisks...)
		sdkSrv.mu.Unlock()
		if len(gotDisks) != 1 || gotDisks[0] != 0 {
			t.Fatalf("formatted diskNos = %v, want [0] (exact HDNo)", gotDisks)
		}
	})

	t.Run("HTTP_ISAPI_FormatHDD", func(t *testing.T) {
		var (
			mu      sync.Mutex
			putPath string
			polls   int
		)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/xml")
			switch {
			case r.URL.Path == "/ISAPI/System/deviceInfo" && r.Method == http.MethodGet:
				_, _ = w.Write([]byte(`<DeviceInfo><deviceName>DS-NVR</deviceName><model>DS-7632</model><serialNumber>DS-7632-001</serialNumber></DeviceInfo>`))
			case r.URL.Path == "/ISAPI/ContentMgmt/Storage" && r.Method == http.MethodGet:
				_, _ = w.Write([]byte(`<Storage><hddList><hdd><id>1</id><hddName>hdd1</hddName><hddType>SATA</hddType><status>unformatted</status><capacity>100000</capacity><freeSpace>0</freeSpace><property>RW</property></hdd></hddList></Storage>`))
			case r.URL.Path == "/ISAPI/ContentMgmt/Storage/hdd/1/format" && r.Method == http.MethodPut:
				mu.Lock()
				putPath = r.URL.Path
				mu.Unlock()
				_, _ = w.Write([]byte(`<ResponseStatus><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>`))
			case r.URL.Path == "/ISAPI/ContentMgmt/Storage/hdd/1/formatStatus" && r.Method == http.MethodGet:
				mu.Lock()
				polls++
				mu.Unlock()
				_, _ = w.Write([]byte(`<formatStatus><formatting>false</formatting><percent>100</percent></formatStatus>`))
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		host, portStr, _ := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
		port, _ := strconv.Atoi(portStr)

		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		cam, err := Open(ctx, config.Device{
			Host:     host,
			Port:     port,
			Vendor:   config.VendorHikvision,
			Username: "admin",
			Password: "secret",
		}, 5*time.Second)
		if err != nil {
			t.Fatalf("Open HTTP ISAPI: %v", err)
		}
		defer cam.Close()

		sm := cam.(StorageManager)
		if err := sm.FormatStorage(ctx, "hdd1"); err != nil {
			t.Fatalf("FormatStorage(hdd1): %v", err)
		}
		mu.Lock()
		defer mu.Unlock()
		if putPath != "/ISAPI/ContentMgmt/Storage/hdd/1/format" || polls != 1 {
			t.Fatalf("putPath=%q polls=%d, want /ISAPI/ContentMgmt/Storage/hdd/1/format & 1", putPath, polls)
		}
	})
}

func TestHik8000EZVIZFindRecordingsFiltersPre2000Stub(t *testing.T) {
	loc := time.Local
	makeEntry := func(name string, start, end time.Time, size uint32) []byte {
		e := make([]byte, 0x50)
		copy(e[0x00:0x20], name)
		binary.BigEndian.PutUint32(e[0x20:0x24], hik8000.PseudoUnixFromWallClock(start))
		binary.BigEndian.PutUint32(e[0x24:0x28], hik8000.PseudoUnixFromWallClock(end))
		binary.BigEndian.PutUint32(e[0x28:0x2C], size)
		return e
	}
	batch := make([]byte, 4)
	binary.BigEndian.PutUint32(batch[0:4], 2)
	batch = append(batch, makeEntry("ch0001_0000000000100",
		time.Date(1970, 1, 1, 0, 0, 26, 0, loc),
		time.Date(2026, 12, 6, 0, 0, 5, 0, loc), 276995)...)
	batch = append(batch, makeEntry("ch0001_0000000000213",
		time.Date(2026, 12, 6, 8, 0, 0, 0, loc),
		time.Date(2026, 12, 6, 8, 15, 0, 0, loc), 8388608)...)

	srv, err := hik8000test.NewServer()
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	srv.Username = "admin"
	srv.Password = "secret"
	srv.FindScript = []hik8000test.Chunk{
		{Status: hik8000test.ChunkFileData, Body: batch},
		{Status: hik8000test.ChunkSearchFinished},
	}
	withHik8000FallbackPort(t, srv.Port(), srv.Port())

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cam, err := Open(ctx, config.Device{
		Host:     "127.0.0.1",
		Port:     8000,
		Vendor:   config.VendorHikvision,
		Username: srv.Username,
		Password: srv.Password,
	}, 5*time.Second)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer cam.Close()

	day := time.Date(2026, 12, 6, 0, 0, 0, 0, loc)
	list, err := cam.(Recorder).FindRecordings(ctx, 0, day, day.Add(24*time.Hour))
	if err != nil {
		t.Fatalf("FindRecordings: %v", err)
	}
	if len(list) != 1 || list[0].StartTime != "2026-12-06 08:00:00" {
		t.Fatalf("FindRecordings = %+v, want single 2026-12-06 08:00:00 recording", list)
	}
}
