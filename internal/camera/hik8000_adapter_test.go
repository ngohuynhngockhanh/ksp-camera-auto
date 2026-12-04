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
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/hik8000"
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
	noDisk          bool

	mu          sync.Mutex
	conns       atomic.Int32
	stdXMLCalls atomic.Int32
	compress    [0x74]byte
	picBuf      [hik8000.PicCfgV30Size]byte
	effect      hik8000.VideoEffect
	devTime     hik8000.DeviceTime
	ntpBuf      [0x50]byte
	ptzLog      []string
	rebootCount int
	logoutCount int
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
}
