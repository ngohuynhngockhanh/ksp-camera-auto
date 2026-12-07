package hik8000

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/md5"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"math/big"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/isapi"
)

type mockHikConfig struct {
	username       string
	password       string
	requireRSA2048 bool
	step1Base64    bool // Status 100 instead of 99
	salted         bool
	sha256Mode     bool
	support2       byte
	support4       byte
	support6       byte
	support7       byte
	supportExt0    byte
	supportExt8    byte
	userIndexSeed  uint32
	encryptReply   bool
	useTLS         bool
	step1Tick      uint32
	devVersion     uint32
	serial         string
}

type mockHikServer struct {
	cfg      mockHikConfig
	ln       net.Listener
	port     int
	salt64   string
	chal     string
	sessionK [16]byte
	userID   uint32
	mac      [6]byte

	mu            sync.Mutex
	lastCmd       uint32
	lastCmdEnc    bool
	lastHdrLen    uint32
	lastPayload   []byte
	picBuf        [PicCfgV30Size]byte
	compressBuf   []byte
	videoEffect   VideoEffect
	deviceTime    DeviceTime
	ntpCfg        NTPCfg
	ptzLog        []string
	keyframeCount int
	rebootCount   int
	logoutCount   int
	xmlHandler    func(cmd uint32, reqLine string, body []byte) (status uint32, resp []byte)
	realPlayFn    func(conn net.Conn, cmd uint32, ch int)
	cmdHandler    func(conn net.Conn, cmd uint32, encrypted bool, payload []byte) (handled bool, status uint32, resp []byte)
}

func startMockHikServer(t *testing.T, cfg mockHikConfig) *mockHikServer {
	t.Helper()
	if cfg.username == "" {
		cfg.username = "admin"
	}
	if cfg.password == "" {
		cfg.password = "ABCDEF"
	}
	if cfg.step1Tick == 0 {
		cfg.step1Tick = 0x100000
	}
	if cfg.devVersion == 0 {
		cfg.devVersion = 0x05030800
	}
	if cfg.serial == "" {
		cfg.serial = "CS-H6c-R105-1J5WF0120240424CCWR123456789"
	}

	var ln net.Listener
	var err error
	if cfg.useTLS {
		cert := generateSelfSignedCert(t)
		ln, err = tls.Listen("tcp", "127.0.0.1:0", &tls.Config{
			Certificates: []tls.Certificate{cert},
			MinVersion:   tls.VersionTLS12,
		})
	} else {
		ln, err = net.Listen("tcp", "127.0.0.1:0")
	}
	if err != nil {
		t.Fatalf("listen mock hik server: %v", err)
	}

	_, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(portStr)

	s := &mockHikServer{
		cfg:    cfg,
		ln:     ln,
		port:   port,
		salt64: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		chal:   "HikChallengeKey1234567890abcdef",
		videoEffect: VideoEffect{
			Brightness: 128,
			Contrast:   128,
			Saturation: 128,
			Hue:        128,
		},
		deviceTime: DeviceTime{Year: 2026, Month: 12, Day: 4, Hour: 18, Minute: 30, Second: 45},
		ntpCfg: NTPCfg{
			Server:          "pool.ntp.org",
			Interval:        60,
			Enable:          true,
			TimeDifferenceH: 7,
			TimeDifferenceM: 0,
			Port:            123,
		},
	}
	copy(s.sessionK[:], s.chal)
	// Seed PicCfgV30 with non-zero motion grid bytes to verify read-modify-write preservation.
	binary.BigEndian.PutUint32(s.picBuf[0:4], PicCfgV30Size)
	copy(s.picBuf[0x04:0x24], "Camera01")
	binary.BigEndian.PutUint32(s.picBuf[0x24:0x28], 2) // PAL
	for i := 0x260; i < 0x560; i++ {
		s.picBuf[i] = byte((i * 19) & 0xFF)
	}
	// Seed CompressCfgV30.
	s.compressBuf = marshalCompressCfgV30(&CompressCfgV30{
		Main:  CompressionInfoV30{StreamType: 1, Resolution: 27, VideoBitrate: 0x80000000 | 2048000, VideoFrameRate: 17, IntervalFrameI: 50, VideoEncType: 10, AudioEncType: 7},
		Event: CompressionInfoV30{StreamType: 0x81, Resolution: 27},
		Sub:   CompressionInfoV30{StreamType: 0, Resolution: 16, VideoBitrate: 15, VideoFrameRate: 14, IntervalFrameI: 25, VideoEncType: 1, AudioEncType: 2},
	})

	go s.serve()
	t.Cleanup(func() { _ = ln.Close() })
	return s
}

func generateSelfSignedCert(t *testing.T) tls.Certificate {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "127.0.0.1"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{
		Certificate: [][]byte{der},
		PrivateKey:  priv,
	}
}

func (s *mockHikServer) serve() {
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		go s.handleConn(conn)
	}
}

func writeMockResp(conn net.Conn, checkSum, rawStatus, flags uint32, ext []byte, payload []byte) error {
	total := uint32(16 + len(ext) + len(payload))
	hdr := make([]byte, 16)
	binary.BigEndian.PutUint32(hdr[0:4], total)
	binary.BigEndian.PutUint32(hdr[4:8], checkSum)
	binary.BigEndian.PutUint32(hdr[8:12], rawStatus)
	binary.BigEndian.PutUint32(hdr[12:16], flags)
	buf := make([]byte, 0, total)
	buf = append(buf, hdr...)
	buf = append(buf, ext...)
	buf = append(buf, payload...)
	_, err := conn.Write(buf)
	return err
}

func (s *mockHikServer) handleConn(conn net.Conn) {
	defer func() { _ = conn.Close() }()

	// Read first 16 bytes to inspect length and command.
	var peek [16]byte
	if _, err := io.ReadFull(conn, peek[:]); err != nil {
		return
	}
	totalLen := binary.BigEndian.Uint32(peek[0:4])
	cmd := binary.BigEndian.Uint32(peek[0x0C:0x10])

	if cmd == CmdLogin {
		s.handleLogin(conn, peek, totalLen)
		return
	}
	s.handleCommand(conn, peek, totalLen, cmd)
}

func (s *mockHikServer) handleLogin(conn net.Conn, peek [16]byte, totalLen uint32) {
	rest := make([]byte, int(totalLen)-16)
	if _, err := io.ReadFull(conn, rest); err != nil {
		return
	}
	frame := append(peek[:], rest...)
	hdrLen := 36
	if frame[5] == 1 {
		hdrLen = 52
	}
	var mac [6]byte
	copy(mac[:], frame[0x1C:0x22])
	payload := frame[hdrLen:]
	flags := frame[0x22]

	// If RSA-2048 required and client sent RSA-1024, reply 0x514 + payload[0]=0x02.
	var pubKey *rsa.PublicKey
	if s.cfg.requireRSA2048 && (flags&0x08) == 0 {
		_ = writeMockResp(conn, 0, 0x514, 0, nil, []byte{0x02, 0, 0, 0})
		// Read RSA-2048 retry on the SAME socket.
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
		if f2[0x22]&0x08 == 0 {
			_ = writeMockResp(conn, 0, 14, 0, nil, nil)
			return
		}
		p2Payload := f2[hdrLen:]
		if len(p2Payload) < 0x34 || binary.BigEndian.Uint32(p2Payload[0x30:0x34]) != 2 {
			_ = writeMockResp(conn, 0, 14, 0, nil, nil)
			return
		}
		var err error
		pubKey, err = x509.ParsePKCS1PublicKey(p2Payload[0x34:])
		if err != nil {
			_ = writeMockResp(conn, 0, 14, 0, nil, nil)
			return
		}
	} else {
		var err error
		pubKey, err = x509.ParsePKCS1PublicKey(payload[0x30:])
		if err != nil {
			_ = writeMockResp(conn, 0, 14, 0, nil, nil)
			return
		}
	}

	var step1Status uint32 = 99
	var chalBlob []byte
	if s.cfg.step1Base64 {
		step1Status = 100
		chalBlob = []byte(base64.StdEncoding.EncodeToString([]byte(s.chal)))
	} else {
		var err error
		chalBlob, err = rsa.EncryptPKCS1v15(rand.Reader, pubKey, []byte(s.chal))
		if err != nil {
			return
		}
	}

	var topByte uint32
	if s.cfg.salted {
		topByte |= 0x01
		chalBlob = append(chalBlob, []byte(s.salt64)...)
	}
	if s.cfg.sha256Mode {
		topByte |= 0x02
	}
	rawStatus := (topByte << 24) | step1Status
	_ = writeMockResp(conn, s.cfg.step1Tick, rawStatus, 0, nil, chalBlob)

	// Read Step 2 on SAME socket.
	var p3 [16]byte
	if _, err := io.ReadFull(conn, p3[:]); err != nil {
		return
	}
	l3 := binary.BigEndian.Uint32(p3[0:4])
	r3 := make([]byte, int(l3)-16)
	if _, err := io.ReadFull(conn, r3); err != nil {
		return
	}
	f3 := append(p3[:], r3...)
	if s.cfg.step1Base64 && f3[4] != ifVerModern {
		_ = writeMockResp(conn, 0, 155, 0, nil, nil)
		return
	}
	authPayload := f3[hdrLen:]

	// Compute expected auth payload.
	pwInput := s.cfg.password
	if s.cfg.salted {
		h := sha256.Sum256([]byte(s.cfg.username + s.salt64 + s.cfg.password))
		pwInput = hex.EncodeToString(h[:])
	}
	var wantAuth []byte
	if s.cfg.sha256Mode {
		wantAuth = make([]byte, 64)
		hu := hmac.New(sha256.New, []byte(s.chal))
		hu.Write([]byte(s.cfg.username))
		copy(wantAuth[0:32], hu.Sum(nil))
		hp := hmac.New(sha256.New, []byte(s.chal))
		hp.Write([]byte(pwInput))
		copy(wantAuth[32:64], hp.Sum(nil))
	} else {
		wantAuth = make([]byte, 48)
		hu := hmac.New(md5.New, []byte(s.chal))
		hu.Write([]byte(s.cfg.username))
		copy(wantAuth[0:16], hu.Sum(nil))
		hp := hmac.New(md5.New, []byte(s.chal))
		hp.Write([]byte(pwInput))
		copy(wantAuth[32:48], hp.Sum(nil))
	}
	if !bytes.Equal(authPayload, wantAuth) {
		_ = writeMockResp(conn, 0, 3, 0, nil, nil) // NET_DVR_PASSWORD_ERROR
		return
	}

	// Build DeviceInfo reply.
	uid := uint32(0x1001)
	if (s.cfg.support4 & 0x40) != 0 {
		uid = expectedUserIndex(s.cfg.step1Tick, mac)
	}
	s.mu.Lock()
	s.userID = uid
	s.mac = mac
	s.mu.Unlock()

	devInfo := make([]byte, 0x7C)
	binary.BigEndian.PutUint32(devInfo[0x00:0x04], uid)
	copy(devInfo[0x04:0x34], s.cfg.serial)
	devInfo[0x34] = 0 // use wDevType @ 0x42
	devInfo[0x35] = 1 // 1 analog chan
	devInfo[0x36] = 1 // startChan=1
	devInfo[0x39] = 1 // 1 disk
	devInfo[0x3B] = 1 // 1 audio
	devInfo[0x41] = s.cfg.support2
	binary.BigEndian.PutUint16(devInfo[0x42:0x44], 0x2266)
	devInfo[0x49] = s.cfg.support4
	devInfo[0x4F] = s.cfg.support6
	devInfo[0x50] = s.cfg.support7
	binary.BigEndian.PutUint16(devInfo[0x54:0x56], 512)
	devInfo[0x56] = 1
	devInfo[0x5C] = s.cfg.supportExt0
	devInfo[0x64] = s.cfg.supportExt8

	_ = writeMockResp(conn, s.cfg.userIndexSeed, 1, s.cfg.devVersion, nil, devInfo)
}

func (s *mockHikServer) handleCommand(conn net.Conn, peek [16]byte, totalLen uint32, cmd uint32) {
	hdrLen := 32
	if peek[5] == 1 {
		hdrLen = 48
	}
	// SET_TIMECFG quirk: if encrypted, wire bytes may exceed header dwLength (0x20+0x18).
	remLen := int(totalLen) - 16
	if remLen < hdrLen-16 {
		return
	}
	rest := make([]byte, remLen)
	if _, err := io.ReadFull(conn, rest); err != nil {
		return
	}
	frame := append(peek[:], rest...)
	flag2 := frame[0x07]
	encrypted := (flag2 & 0x01) != 0
	uid := binary.BigEndian.Uint32(frame[0x14:0x18])
	payload := frame[hdrLen:]

	s.mu.Lock()
	wantUID := s.userID
	s.lastCmd = cmd
	s.lastCmdEnc = encrypted
	s.lastHdrLen = totalLen
	s.mu.Unlock()

	if uid != wantUID {
		_ = writeMockResp(conn, 0, 30, 0, nil, nil)
		return
	}
	if encrypted && len(payload) > 0 {
		dec := append([]byte(nil), payload...)
		decryptMessageECBInPlace(dec, s.sessionK)
		payload = dec
	}

	s.mu.Lock()
	s.lastPayload = append([]byte(nil), payload...)
	s.mu.Unlock()

	sendResp := func(status uint32, body []byte) {
		var flags uint32
		wire := body
		if s.cfg.encryptReply && len(body) > 0 {
			wire = encryptMessageECB(body, s.sessionK)
			flags |= 0x01000000
		}
		_ = writeMockResp(conn, 0, status, flags, nil, wire)
	}

	switch cmd {
	case CmdKeepAlive:
		sendResp(1, nil)

	case CmdLogout:
		s.mu.Lock()
		s.logoutCount++
		s.mu.Unlock()
		sendResp(1, nil)

	case CmdSTDXMLGet, CmdSTDXMLPut, CmdSTDXMLPost, CmdSTDXMLDelete:
		if len(payload) < 20 {
			sendResp(14, nil)
			return
		}
		urlLen := binary.BigEndian.Uint32(payload[12:16])
		urlStr := string(payload[20 : 20+urlLen])
		var reqBody []byte
		off := 20 + int(urlLen)
		if off+12 <= len(payload) {
			bLen := binary.BigEndian.Uint32(payload[off+4 : off+8])
			if bLen > 0 && off+12+int(bLen) <= len(payload) {
				reqBody = payload[off+12 : off+12+int(bLen)]
			}
		}
		var st uint32 = 1
		var respBody []byte
		if s.xmlHandler != nil {
			st, respBody = s.xmlHandler(cmd, urlStr, reqBody)
		} else {
			respBody = []byte("<DeviceInfo><model>CS-H6c-R105-1J5WF</model></DeviceInfo>")
		}
		seg := make([]byte, 12+len(respBody))
		binary.BigEndian.PutUint32(seg[0:4], uint32(12+len(respBody)))
		binary.BigEndian.PutUint32(seg[4:8], uint32(len(respBody)))
		seg[8] = 1
		copy(seg[12:], respBody)
		sendResp(st, seg)

	case CmdGetDeviceCfgV40:
		buf := make([]byte, 0xB4)
		binary.BigEndian.PutUint32(buf[0x00:0x04], 0xB4)
		copy(buf[0x04:0x24], "EZVIZ-H6c-Test")
		copy(buf[0x2C:0x5C], s.cfg.serial)
		binary.BigEndian.PutUint32(buf[0x5C:0x60], (5<<24)|(3<<16)|8)
		binary.BigEndian.PutUint32(buf[0x60:0x64], (24<<16)|(4<<8)|24)
		binary.BigEndian.PutUint32(buf[0x68:0x6C], (24<<16)|(4<<8)|24)
		buf[0x7B] = 0 // byDVRType == 0 -> use wDevType at 0x8A..0x8B
		buf[0x7C] = 1
		buf[0x7D] = 1
		binary.BigEndian.PutUint16(buf[0x8A:0x8C], 0x051F)
		copy(buf[0x8C:0xA4], "CS-H6c-R105-1J5WF")
		buf[0xA4] = 0x3A                                   // bySupport2
		copy(buf[0xA5:0xAA], []byte{1, 2, 3, 4, 5})        // 5 alarm bytes
		buf[0xAA] = 0x02                                   // byHighIPChanNum
		buf[0xAB] = 0x01                                   // byEnableRemotePowerOn
		binary.BigEndian.PutUint16(buf[0xAC:0xAE], 0x0307) // wDevClass
		sendResp(1, buf)

	case CmdGetCompressCfgV30:
		s.mu.Lock()
		cp := append([]byte(nil), s.compressBuf...)
		s.mu.Unlock()
		sendResp(1, cp)

	case CmdSetCompressCfgV30:
		if len(payload) < 4+compressCfgV30Size {
			sendResp(14, nil)
			return
		}
		s.mu.Lock()
		s.compressBuf = append([]byte(nil), payload[4:4+compressCfgV30Size]...)
		s.mu.Unlock()
		sendResp(1, nil)

	case CmdGetPicCfgV30:
		s.mu.Lock()
		cp := append([]byte(nil), s.picBuf[:]...)
		s.mu.Unlock()
		sendResp(1, cp)

	case CmdSetPicCfgV30:
		if len(payload) < 4+PicCfgV30Size {
			sendResp(14, nil)
			return
		}
		s.mu.Lock()
		copy(s.picBuf[:], payload[4:4+PicCfgV30Size])
		s.mu.Unlock()
		sendResp(1, nil)

	case CmdCaptureJPEG:
		jpeg := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00, 0xFF, 0xD9}
		sendResp(1, jpeg)

	case CmdPTZControl, CmdPTZControlSpeed:
		ch := binary.BigEndian.Uint32(payload[0:4])
		ptzCmd := binary.BigEndian.Uint32(payload[4:8])
		var extra uint32
		if len(payload) >= 12 {
			extra = binary.BigEndian.Uint32(payload[8:12])
		}
		s.mu.Lock()
		s.ptzLog = append(s.ptzLog, strconv.FormatUint(uint64(cmd), 16)+":"+strconv.FormatUint(uint64(ch), 10)+":"+strconv.FormatUint(uint64(ptzCmd), 16)+":"+strconv.FormatUint(uint64(extra), 10))
		s.mu.Unlock()
		sendResp(1, nil)

	case CmdGetVideoEffect:
		s.mu.Lock()
		e := s.videoEffect
		s.mu.Unlock()
		sendResp(1, []byte{e.Brightness, e.Contrast, e.Saturation, e.Hue})

	case CmdSetVideoEffect:
		s.mu.Lock()
		s.videoEffect = VideoEffect{Brightness: payload[4], Contrast: payload[5], Saturation: payload[6], Hue: payload[7]}
		s.mu.Unlock()
		sendResp(1, nil)

	case CmdGetTime:
		s.mu.Lock()
		dt := s.deviceTime
		s.mu.Unlock()
		sendResp(1, marshalDeviceTime(dt))

	case CmdSetTime:
		dt, err := parseDeviceTime(payload)
		if err != nil {
			sendResp(14, nil)
			return
		}
		s.mu.Lock()
		s.deviceTime = dt
		s.mu.Unlock()
		sendResp(1, nil)

	case CmdGetNTP:
		s.mu.Lock()
		n := s.ntpCfg
		s.mu.Unlock()
		sendResp(1, marshalNTPCfg(&n))

	case CmdSetNTP:
		n, err := parseNTPCfg(payload)
		if err != nil {
			sendResp(14, nil)
			return
		}
		s.mu.Lock()
		s.ntpCfg = *n
		s.mu.Unlock()
		sendResp(1, nil)

	case CmdReboot:
		s.mu.Lock()
		s.rebootCount++
		s.mu.Unlock()
		sendResp(1, nil)

	case CmdGetHDCfg:
		buf := make([]byte, 0x1298)
		binary.BigEndian.PutUint32(buf[0:4], 0x1298)
		binary.BigEndian.PutUint32(buf[4:8], 1)
		e := buf[8 : 8+0x90]
		binary.BigEndian.PutUint32(e[0x00:0x04], 1)
		binary.BigEndian.PutUint32(e[0x04:0x08], 60906) // 64GB SD
		binary.BigEndian.PutUint32(e[0x08:0x0C], 12345)
		binary.BigEndian.PutUint32(e[0x0C:0x10], 0) // Normal
		e[0x11] = 5                                 // SD card
		sendResp(1, buf)

	case CmdMakeKeyFrameMain, CmdMakeKeyFrameSub:
		s.mu.Lock()
		s.keyframeCount++
		s.mu.Unlock()
		sendResp(1, nil)

	case CmdRealPlayMain, CmdRealPlaySub, CmdRealPlayMulti:
		if s.realPlayFn != nil {
			ch := int(binary.BigEndian.Uint32(payload[0:4]))
			if cmd == CmdRealPlayMulti && len(payload) >= 8 {
				ch = int(binary.BigEndian.Uint32(payload[4:8]))
			}
			s.realPlayFn(conn, cmd, ch)
		} else {
			sendResp(13, nil)
		}

	default:
		if s.cmdHandler != nil {
			if handled, st, body := s.cmdHandler(conn, cmd, encrypted, payload); handled {
				if st != 0 {
					sendResp(st, body)
				}
				return
			}
		}
		sendResp(13, nil)
	}
}

func TestLoginVariantsAndAuthErrors(t *testing.T) {
	cases := []struct {
		name string
		cfg  mockHikConfig
	}{
		{
			name: "RSA1024_Unsalted_HMACMD5",
			cfg:  mockHikConfig{salted: false, sha256Mode: false},
		},
		{
			name: "RSA2048Retry_Salted_HMACSHA256_UserIndex_MsgEncrypt_MSTick",
			cfg: mockHikConfig{
				requireRSA2048: true,
				salted:         true,
				sha256Mode:     true,
				support4:       0x40,
				support7:       0x80,
				supportExt0:    0x01,
				userIndexSeed:  0xCAFEBABE,
				encryptReply:   true,
			},
		},
		{
			name: "Status100_Base64_Salted_HMACSHA256",
			cfg: mockHikConfig{
				step1Base64: true,
				salted:      true,
				sha256Mode:  true,
			},
		},
		{
			name: "SDKOverTLS_RSA2048_Salted_SHA256",
			cfg: mockHikConfig{
				useTLS:         true,
				requireRSA2048: true,
				salted:         true,
				sha256Mode:     true,
				support7:       0x80,
				encryptReply:   true,
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := startMockHikServer(t, tc.cfg)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()

			opts := Options{
				Host:     "127.0.0.1",
				Port:     srv.port,
				TLSPort:  srv.port,
				UseTLS:   tc.cfg.useTLS,
				Username: "admin",
				Password: "ABCDEF",
				Timeout:  3 * time.Second,
			}
			c, err := Dial(ctx, opts)
			if err != nil {
				t.Fatalf("Dial failed: %v", err)
			}
			defer func() { _ = c.Close() }()

			li := c.LoginInfo()
			if tc.cfg.requireRSA2048 && li.RSABits != 2048 {
				t.Fatalf("expected RSA-2048, got %d", li.RSABits)
			}
			if li.Salted != tc.cfg.salted || li.SHA256Mode != tc.cfg.sha256Mode {
				t.Fatalf("login flags mismatch: %+v", li)
			}
			if (tc.cfg.support4&0x40) != 0 && (!li.UserIndexMatch || li.UserIndexSeed != tc.cfg.userIndexSeed) {
				t.Fatalf("userIndexSeed mismatch: %+v", li)
			}
			if li.MsgEncrypt != ((tc.cfg.support7 & 0x80) != 0) {
				t.Fatalf("msgEncrypt mismatch: %+v", li)
			}
			if li.MSTick != ((tc.cfg.supportExt0 & 0x01) != 0) {
				t.Fatalf("msTick mismatch: %+v", li)
			}

			// Verify post-login command works (including encrypted response decryption).
			if err := c.KeepAlive(ctx); err != nil {
				t.Fatalf("KeepAlive failed: %v", err)
			}
			body, err := c.STDXMLConfig(ctx, "GET", "/ISAPI/System/deviceInfo", nil)
			if err != nil {
				t.Fatalf("STDXMLConfig failed: %v", err)
			}
			if !strings.Contains(string(body), "CS-H6c-R105-1J5WF") {
				t.Fatalf("unexpected STDXML body: %q", string(body))
			}

			// Verify wrong password returns ErrAuthFailed.
			badOpts := opts
			badOpts.Password = "WRONG!"
			_, err = Dial(ctx, badOpts)
			if !errors.Is(err, ErrAuthFailed) {
				t.Fatalf("expected ErrAuthFailed, got %v", err)
			}
		})
	}
}

func TestAutoTLSFallbackAndNoRetryOnAuthError(t *testing.T) {
	// Start TLS-only server; point plain Port at an unused closed port.
	tlsSrv := startMockHikServer(t, mockHikConfig{useTLS: true, salted: true, sha256Mode: true})
	closedLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, closedPortStr, _ := net.SplitHostPort(closedLn.Addr().String())
	closedPort, _ := strconv.Atoi(closedPortStr)
	_ = closedLn.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	c, err := Dial(ctx, Options{
		Host:     "127.0.0.1",
		Port:     closedPort,
		TLSPort:  tlsSrv.port,
		AutoTLS:  true,
		Username: "admin",
		Password: "ABCDEF",
		Timeout:  2 * time.Second,
	})
	if err != nil {
		t.Fatalf("AutoTLS fallback failed: %v", err)
	}
	if !c.LoginInfo().UsedTLS {
		t.Fatal("expected AutoTLS to fall back to TLS")
	}
	_ = c.Close()

	// Verify AutoTLS does NOT retry TLS when plain TCP rejects password!
	plainSrv := startMockHikServer(t, mockHikConfig{useTLS: false, salted: true, sha256Mode: true})
	tlsDialed := false
	_, err = Dial(ctx, Options{
		Host:     "127.0.0.1",
		Port:     plainSrv.port,
		TLSPort:  tlsSrv.port,
		AutoTLS:  true,
		Username: "admin",
		Password: "WRONG",
		DialFunc: func(ctx context.Context, addr string, useTLS bool) (net.Conn, error) {
			if useTLS {
				tlsDialed = true
			}
			return defaultDialConn(ctx, addr, useTLS, 2*time.Second)
		},
	})
	if !errors.Is(err, ErrAuthFailed) {
		t.Fatalf("expected ErrAuthFailed, got %v", err)
	}
	if tlsDialed {
		t.Fatal("AutoTLS must NEVER retry TLS after ErrAuthFailed (lockout prevention)")
	}
}

func TestSTDXMLAndISAPITransport(t *testing.T) {
	srv := startMockHikServer(t, mockHikConfig{
		salted:       true,
		sha256Mode:   true,
		support7:     0x80,
		encryptReply: true,
	})
	srv.xmlHandler = func(cmd uint32, reqLine string, body []byte) (uint32, []byte) {
		switch {
		case cmd == CmdSTDXMLGet && reqLine == "GET /ISAPI/Streaming/channels/101\r\n":
			return 1, []byte(`<StreamingChannel><id>101</id><enabled>true</enabled><Video><enabled>true</enabled><videoCodecType>H.265</videoCodecType><videoResolutionWidth>2560</videoResolutionWidth><videoResolutionHeight>1440</videoResolutionHeight></Video></StreamingChannel>`)
		case cmd == CmdSTDXMLPut && strings.Contains(reqLine, "identityKey="):
			return 1, []byte(`<ResponseStatus><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>`)
		case cmd == CmdSTDXMLDelete:
			return 13, []byte(`<ResponseStatus><statusCode>4</statusCode><statusString>Invalid Operation</statusString><subStatusCode>notSupport</subStatusCode></ResponseStatus>`)
		default:
			return 1, []byte(`<ResponseStatus><statusCode>1</statusCode></ResponseStatus>`)
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := Dial(ctx, Options{Host: "127.0.0.1", Port: srv.port, Username: "admin", Password: "ABCDEF"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()

	// Drive internal/isapi.Client directly via hik8000.Client (isapi.Transport)!
	ic := isapi.NewWithTransport(c)
	sc, err := ic.GetStreamChannel(ctx, 101)
	if err != nil {
		t.Fatalf("isapi.GetStreamChannel over hik8000 failed: %v", err)
	}
	if sc.Video == nil || sc.Video.VideoCodecType != "H.265" || sc.Video.VideoResolutionWidth != 2560 {
		t.Fatalf("unexpected StreamingChannel: %+v", sc)
	}

	// Verify identityKey= triggers outgoing AES-128-ECB encryption (header byte 0x07 |= 0x01).
	_, err = c.STDXMLConfig(ctx, "PUT", "/ISAPI/Security/users/1?identityKey=abc", []byte("<User/>"))
	if err != nil {
		t.Fatalf("PUT identityKey failed: %v", err)
	}
	srv.mu.Lock()
	wasEnc := srv.lastCmdEnc
	srv.mu.Unlock()
	if !wasEnc {
		t.Fatal("expected identityKey= request to set AES encrypt header bit")
	}

	// Verify non-OK STDXML still returns decrypted <ResponseStatus> XML body!
	errBody, err := c.STDXMLConfig(ctx, "DELETE", "/ISAPI/System/unsupported", nil)
	if !errors.Is(err, ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported, got %v", err)
	}
	if !strings.Contains(string(errBody), "<subStatusCode>notSupport</subStatusCode>") {
		t.Fatalf("expected <ResponseStatus> body on error, got %q", string(errBody))
	}
}

func TestBinaryConfigRoundtrips(t *testing.T) {
	srv := startMockHikServer(t, mockHikConfig{salted: true, sha256Mode: true})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	c, err := Dial(ctx, Options{Host: "127.0.0.1", Port: srv.port, Username: "admin", Password: "ABCDEF"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()

	// 1. GetDeviceCfg (including tail offsets 0x8A, 0xA4, 0xAA, 0xAB, 0xAC:0xAE + DVRType guard)
	dcfg, err := c.GetDeviceCfg(ctx)
	if err != nil {
		t.Fatalf("GetDeviceCfg: %v", err)
	}
	if dcfg.DeviceName != "EZVIZ-H6c-Test" || dcfg.DevTypeName != "CS-H6c-R105-1J5WF" ||
		FormatSoftwareVersion(dcfg.SoftwareVersion) != "V5.3.8" || FormatBuildDate(dcfg.DSPSoftwareBuildDate) != "2024-04-24" {
		t.Fatalf("unexpected DeviceCfgV40: %+v", dcfg)
	}
	if dcfg.DevType != 0x051F || dcfg.Support2 != 0x3A || dcfg.HighIPChanNum != 0x02 ||
		dcfg.EnableRemotePowerOn != 0x01 || dcfg.DevClass != 0x0307 {
		t.Fatalf("unexpected DeviceCfgV40 tail fields: devType=0x%04x s2=0x%02x highIP=%d remotePwr=%d devClass=0x%04x",
			dcfg.DevType, dcfg.Support2, dcfg.HighIPChanNum, dcfg.EnableRemotePowerOn, dcfg.DevClass)
	}
	// Verify byDVRType != 0 takes precedence over wDevType (matching g_fConDeviceV40Stru).
	legacyBuf := make([]byte, 0xB4)
	legacyBuf[0x7B] = 0x1F
	binary.BigEndian.PutUint16(legacyBuf[0x8A:0x8C], 0x9999)
	legacyCfg, err := parseDeviceCfgV40(legacyBuf)
	if err != nil || legacyCfg.DevType != 0x001F {
		t.Fatalf("expected DVRType=0x1F to take precedence over wDevType, got %+v err=%v", legacyCfg, err)
	}

	// 2. GetCompressCfg / SetCompressCfg + byStreamType host(0/1) <-> wire(1/3) remap!
	ccfg, err := c.GetCompressCfg(ctx, 1)
	if err != nil {
		t.Fatalf("GetCompressCfg: %v", err)
	}
	if ccfg.Main.StreamType != 1 || ccfg.Sub.StreamType != 0 || ccfg.Event.StreamType != 0x81 {
		t.Fatalf("unexpected StreamType remap: main=%d sub=%d event=0x%x", ccfg.Main.StreamType, ccfg.Sub.StreamType, ccfg.Event.StreamType)
	}
	ccfg.Sub.StreamType = 1 // host 1 -> wire 3
	ccfg.Main.IntervalFrameI = 100
	if err := c.SetCompressCfg(ctx, 1, ccfg); err != nil {
		t.Fatalf("SetCompressCfg: %v", err)
	}
	srv.mu.Lock()
	wireSubStreamType := srv.compressBuf[0x58]
	wireEventStreamType := srv.compressBuf[0x3C]
	srv.mu.Unlock()
	if wireSubStreamType != 3 {
		t.Fatalf("expected wire sub byStreamType=3 (host 1), got %d", wireSubStreamType)
	}
	if wireEventStreamType != 0x83 {
		t.Fatalf("expected wire event byStreamType=0x83 (host 0x81), got 0x%x", wireEventStreamType)
	}

	// 3. GetPicCfg / SetPicCfg read-modify-write preserving motion grid bytes + coordinate clamp.
	pcfg, err := c.GetPicCfg(ctx, 1)
	if err != nil {
		t.Fatalf("GetPicCfg: %v", err)
	}
	if pcfg.ChanName != "Camera01" {
		t.Fatalf("unexpected ChanName %q", pcfg.ChanName)
	}
	origMotion := append([]byte(nil), pcfg.Raw[0x260:0x560]...)
	pcfg.ChanName = "Ban 8"
	pcfg.ShowChanName = 1
	pcfg.NameTopLeftX = 999 // must clamp to 704
	pcfg.NameTopLeftY = 999 // must clamp to 576
	pcfg.ShowOSD = 1
	if err := c.SetPicCfg(ctx, 1, pcfg); err != nil {
		t.Fatalf("SetPicCfg: %v", err)
	}
	pcfg2, err := c.GetPicCfg(ctx, 1)
	if err != nil {
		t.Fatalf("GetPicCfg after Set: %v", err)
	}
	if pcfg2.ChanName != "Ban 8" || pcfg2.NameTopLeftX != 704 || pcfg2.NameTopLeftY != 576 {
		t.Fatalf("unexpected updated PicCfg: %+v", pcfg2)
	}
	if !bytes.Equal(pcfg2.Raw[0x260:0x560], origMotion) {
		t.Fatal("SetPicCfg clobbered motion grid bytes!")
	}

	// 4. CaptureJPEG
	jpg, err := c.CaptureJPEG(ctx, 1, PicSizeAuto, PicQualityBest)
	if err != nil || len(jpg) < 4 || jpg[0] != 0xFF || jpg[1] != 0xD8 {
		t.Fatalf("CaptureJPEG failed: len=%d err=%v", len(jpg), err)
	}

	// 5. PTZControl + PTZPreset
	if err := c.PTZControl(ctx, 1, PTZPanLeft, false, 0); err != nil {
		t.Fatalf("PTZControl no speed: %v", err)
	}
	if err := c.PTZControl(ctx, 1, PTZPanLeft, true, 9); err != nil { // speed 9 -> clamps to 7, stop -> ^23
		t.Fatalf("PTZControl stop with speed: %v", err)
	}
	if err := c.PTZPreset(ctx, 1, PTZGotoPreset, 3); err != nil {
		t.Fatalf("PTZPreset: %v", err)
	}
	srv.mu.Lock()
	ptzLog := append([]string(nil), srv.ptzLog...)
	srv.mu.Unlock()
	if len(ptzLog) != 3 || ptzLog[0] != "30200:1:17:0" || ptzLog[1] != "30203:1:ffffffe8:7" || ptzLog[2] != "30200:1:27:3" {
		t.Fatalf("unexpected PTZ wire log: %v", ptzLog)
	}

	// 6. VideoEffect + LUT
	ve, err := c.GetVideoEffect(ctx, 1)
	if err != nil || ve.Brightness != 128 {
		t.Fatalf("GetVideoEffect: %+v err=%v", ve, err)
	}
	if VideoEffectLevelToWire(6) != 128 || VideoEffectWireToLevel(128) != 6 {
		t.Fatal("VideoEffect LUT mismatch")
	}
	if err := c.SetVideoEffect(ctx, 1, VideoEffect{Brightness: 160, Contrast: 100, Saturation: 128, Hue: 128}); err != nil {
		t.Fatalf("SetVideoEffect: %v", err)
	}
	ve2, _ := c.GetVideoEffect(ctx, 1)
	if ve2.Brightness != 160 || ve2.Contrast != 100 {
		t.Fatalf("VideoEffect roundtrip mismatch: %+v", ve2)
	}

	// 7. Time (with dwLength == 0x38 quirk) & NTP
	tm, err := c.GetTime(ctx)
	if err != nil || tm.Year != 2026 || tm.Month != 12 {
		t.Fatalf("GetTime: %+v err=%v", tm, err)
	}
	wantTm := DeviceTime{Year: 2026, Month: 12, Day: 5, Hour: 9, Minute: 15, Second: 0}
	if err := c.SetTime(ctx, wantTm); err != nil {
		t.Fatalf("SetTime: %v", err)
	}
	srv.mu.Lock()
	setTimeHdrLen := srv.lastHdrLen
	srv.mu.Unlock()
	if setTimeHdrLen != 0x38 {
		t.Fatalf("expected SET_TIMECFG header dwLength=0x38, got 0x%x", setTimeHdrLen)
	}
	tm2, _ := c.GetTime(ctx)
	if tm2 != wantTm {
		t.Fatalf("SetTime roundtrip mismatch: %+v", tm2)
	}

	ntp, err := c.GetNTP(ctx)
	if err != nil || ntp.Server != "pool.ntp.org" || ntp.TimeDifferenceH != 7 {
		t.Fatalf("GetNTP: %+v err=%v", ntp, err)
	}
	ntp.Server = "time.google.com"
	if err := c.SetNTP(ctx, ntp); err != nil {
		t.Fatalf("SetNTP: %v", err)
	}
	ntp2, _ := c.GetNTP(ctx)
	if ntp2.Server != "time.google.com" {
		t.Fatalf("SetNTP roundtrip mismatch: %+v", ntp2)
	}

	// 8. GetHDCfg, MakeKeyFrame, Reboot, Logout
	hd, err := c.GetHDCfg(ctx)
	if err != nil || len(hd.Disks) != 1 || hd.Disks[0].CapacityMB != 60906 || hd.Disks[0].Type != 5 {
		t.Fatalf("GetHDCfg: %+v err=%v", hd, err)
	}
	if err := c.MakeKeyFrame(ctx, 1, 0); err != nil {
		t.Fatalf("MakeKeyFrame main: %v", err)
	}
	if err := c.MakeKeyFrame(ctx, 1, 1); err != nil {
		t.Fatalf("MakeKeyFrame sub: %v", err)
	}
	if err := c.Reboot(ctx); err != nil {
		t.Fatalf("Reboot: %v", err)
	}
	if err := c.Close(); err != nil {
		t.Fatalf("Close/Logout: %v", err)
	}
	srv.mu.Lock()
	kf, rb, lo := srv.keyframeCount, srv.rebootCount, srv.logoutCount
	srv.mu.Unlock()
	if kf != 2 || rb != 1 || lo != 1 {
		t.Fatalf("expected kf=2 rb=1 lo=1, got kf=%d rb=%d lo=%d", kf, rb, lo)
	}
}

func TestExtendedResponseHeaderParsing(t *testing.T) {
	c1, c2 := net.Pipe()
	defer func() { _ = c1.Close(); _ = c2.Close() }()

	go func() {
		ext := make([]byte, 12)
		ext[0] = 12 // extLen
		binary.BigEndian.PutUint32(ext[4:8], 0xAABBCCDD)
		binary.BigEndian.PutUint32(ext[8:12], 0x11223344)
		_ = writeMockResp(c2, 0, 0x8000000D, 0, ext, []byte("err-body"))
	}()

	rf, err := readRespFrame(context.Background(), c1, time.Now().Add(2*time.Second), 1024)
	if err != nil {
		t.Fatalf("readRespFrame ext header: %v", err)
	}
	if rf.Status != 13 || rf.ExtLen != 12 || rf.SubErr1 != 0xAABBCCDD || rf.SubErr2 != 0x11223344 || string(rf.Payload) != "err-body" {
		t.Fatalf("unexpected ext respFrame: %+v", rf)
	}
}
