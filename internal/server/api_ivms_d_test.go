package server

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/md5"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/camera"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/hik8000"
)

const (
	testIVMSDServerCred  = "UnitTestCred#SrvD1"
	testIVMSDServerVerif = "K9P3X7"
)

type fakeServerIVMSDHik struct {
	ln   net.Listener
	addr string
	cred string

	mu sync.Mutex

	// Phase A/B/C buffers so full server.Handler() RBAC checks hit live GET 200 on all 10 routes.
	recordBuf     [hik8000.RecordCfgV30Size]byte
	hdCfgBuf      [hik8000.HDCfgSize]byte
	quotaBuf      [hik8000.DiskQuotaCfgSize]byte
	workStateBuf  [hik8000.WorkStateV30Size]byte
	compressBuf   [0x74]byte
	audioInBuf    [hik8000.AudioInputCfgSize]byte
	audioOutBuf   [hik8000.AudioOutVolumeCfgSize]byte
	talkCodecBuf  [hik8000.AudioTalkCodecCfgSize]byte
	alarmSoundBuf [hik8000.AlarmSoundModeCfgSize]byte
	picBuf        [hik8000.PicCfgV30Size]byte
	logoBuf       [hik8000.LogoOverlayCfgSize]byte

	// Phase D buffers
	excBuf    [hik8000.ExceptionCfgV30Size]byte
	ezvizBuf  [hik8000.EzvizAccessCfgSize]byte
	rtspBuf   [hik8000.RTSPCfgSize]byte
	netBuf    [hik8000.NetCfgV30Size]byte
	natBuf    [hik8000.NATCfgSize]byte
	wifiBuf   [hik8000.WiFiCfgSize]byte
	secBuf    [hik8000.SecurityCfgSize]byte
	devCfgBuf [hik8000.DeviceCfgV40Size]byte
	zoneBuf   [hik8000.ZoneAndDSTCfgSize]byte
	timeBuf   [24]byte
	ntpBuf    [0x50]byte

	lastPTZCmd    uint32
	lastPTZPreset uint32
}

func startFakeServerIVMSDHik(t *testing.T) *fakeServerIVMSDHik {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen fake ivms-d hik: %v", err)
	}
	s := &fakeServerIVMSDHik{
		ln:   ln,
		addr: ln.Addr().String(),
		cred: testIVMSDServerCred,
	}

	// Phase A/B/C minimal valid buffers
	binary.BigEndian.PutUint32(s.recordBuf[0:4], hik8000.RecordCfgV30Size)
	binary.BigEndian.PutUint32(s.recordBuf[4:8], 1)
	binary.BigEndian.PutUint32(s.hdCfgBuf[0:4], hik8000.HDCfgSize)
	binary.BigEndian.PutUint32(s.hdCfgBuf[4:8], 1)
	binary.BigEndian.PutUint32(s.quotaBuf[0:4], hik8000.DiskQuotaCfgSize)
	s.quotaBuf[4] = hik8000.DiskQuotaByRatio
	s.quotaBuf[0x34] = hik8000.DiskQuotaByRatio
	binary.BigEndian.PutUint32(s.compressBuf[0:4], 0x74)
	s.compressBuf[4] = hik8000.StreamTypeWireVideoAndAudio
	s.compressBuf[4+0x11] = hik8000.AudioEncAAC
	binary.BigEndian.PutUint16(s.audioOutBuf[0:2], hik8000.AudioOutVolumeCfgSize)
	s.audioOutBuf[4] = 65
	binary.BigEndian.PutUint16(s.alarmSoundBuf[0:2], hik8000.AlarmSoundModeCfgSize)
	binary.BigEndian.PutUint32(s.picBuf[0:4], hik8000.PicCfgV30Size)
	copy(s.picBuf[0x04:0x24], "Lobby")
	binary.BigEndian.PutUint32(s.logoBuf[0:4], hik8000.LogoOverlayCfgSize)

	// Phase D buffers
	binary.BigEndian.PutUint32(s.excBuf[0:4], hik8000.ExceptionCfgV30Size)
	off1 := 4 + hik8000.ExceptionSlotDiskError*20
	binary.BigEndian.PutUint32(s.excBuf[off1:off1+4], hik8000.ExceptionHandleAudioWarning|hik8000.ExceptionHandleNotifyCenter)

	binary.BigEndian.PutUint16(s.ezvizBuf[0:2], hik8000.EzvizAccessCfgSize)
	s.ezvizBuf[0x04] = 1
	s.ezvizBuf[0x05] = hik8000.EzvizStatusOnline
	copy(s.ezvizBuf[0x07:0x47], "litedev.vn.ezvizlife.com")
	copy(s.ezvizBuf[0x48:0x68], testIVMSDServerVerif)
	s.ezvizBuf[0x68] = hik8000.EzvizNetModeAuto

	binary.BigEndian.PutUint32(s.rtspBuf[0:4], hik8000.RTSPCfgSize)
	binary.BigEndian.PutUint16(s.rtspBuf[0x04:0x06], 554)

	binary.BigEndian.PutUint32(s.netBuf[0:4], hik8000.NetCfgV30Size)
	s.netBuf[0x04], s.netBuf[0x05], s.netBuf[0x06], s.netBuf[0x07] = 230, 1, 168, 192
	binary.BigEndian.PutUint16(s.netBuf[0x38:0x3A], 8000)
	binary.BigEndian.PutUint16(s.netBuf[0x3A:0x3C], 1500)
	binary.BigEndian.PutUint16(s.netBuf[0x14E:0x150], 80)

	binary.BigEndian.PutUint32(s.natBuf[0:4], hik8000.NATCfgSize)
	binary.BigEndian.PutUint16(s.natBuf[0x04:0x06], 1)
	binary.BigEndian.PutUint16(s.natBuf[0x06:0x08], 1)

	binary.BigEndian.PutUint32(s.wifiBuf[0:4], hik8000.WiFiCfgSize)
	s.wifiBuf[0x12] = 0
	copy(s.wifiBuf[0x30:0x50], "Club-WiFi")
	binary.BigEndian.PutUint32(s.wifiBuf[0x54:0x58], hik8000.WiFiSecurityWPA2PSK)

	binary.BigEndian.PutUint16(s.secBuf[0:2], hik8000.SecurityCfgSize)
	s.secBuf[0x07] = hik8000.SecurityWebAuthBasic
	s.secBuf[0x0B] = 0 // LoginLock enabled (inverted wire polarity)

	binary.BigEndian.PutUint32(s.devCfgBuf[0:4], hik8000.DeviceCfgV40Size)
	copy(s.devCfgBuf[0x04:0x24], "EZVIZ-SRV-D")
	binary.BigEndian.PutUint32(s.devCfgBuf[0x28:0x2C], 1)

	binary.BigEndian.PutUint32(s.zoneBuf[0:4], hik8000.ZoneAndDSTCfgSize)
	binary.BigEndian.PutUint32(s.zoneBuf[0x04:0x08], 26)
	binary.BigEndian.PutUint32(s.zoneBuf[0x14:0x18], 0)
	s.zoneBuf[0x18] = 60

	// DeviceTime 2026-12-07 10:15:00
	binary.BigEndian.PutUint32(s.timeBuf[0:4], 2026)
	binary.BigEndian.PutUint32(s.timeBuf[4:8], 12)
	binary.BigEndian.PutUint32(s.timeBuf[8:12], 7)
	binary.BigEndian.PutUint32(s.timeBuf[12:16], 10)
	binary.BigEndian.PutUint32(s.timeBuf[16:20], 15)
	binary.BigEndian.PutUint32(s.timeBuf[20:24], 0)

	// NTP
	copy(s.ntpBuf[0:0x40], "pool.ntp.org")
	binary.BigEndian.PutUint16(s.ntpBuf[0x40:0x42], 60)
	s.ntpBuf[0x42] = 1
	s.ntpBuf[0x43] = 7
	binary.BigEndian.PutUint16(s.ntpBuf[0x46:0x48], 123)

	go s.serve()
	t.Cleanup(func() { _ = ln.Close() })
	return s
}

func (s *fakeServerIVMSDHik) serve() {
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		go s.handleConn(conn)
	}
}

func (s *fakeServerIVMSDHik) handleConn(conn net.Conn) {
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
		const chal = "SrvIVMSDChallenge1234567890123"
		const salt = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
		chalBlob := append([]byte(base64.StdEncoding.EncodeToString([]byte(chal))), []byte(salt)...)
		writeSrvHikResp(conn, 0x1000, 0x01000064, 0, chalBlob)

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
		h := sha256.Sum256([]byte("admin" + salt + s.cred))
		pwHex := hex.EncodeToString(h[:])
		want := make([]byte, 48)
		hu := hmac.New(md5.New, []byte(chal))
		hu.Write([]byte("admin"))
		copy(want[0:16], hu.Sum(nil))
		hp := hmac.New(md5.New, []byte(chal))
		hp.Write([]byte(pwHex))
		copy(want[32:48], hp.Sum(nil))
		if !bytes.Equal(f2[hdrLen:], want) {
			writeSrvHikResp(conn, 0, 3, 0, nil)
			return
		}
		devInfo := make([]byte, 0x64)
		binary.BigEndian.PutUint32(devInfo[0:4], 0x7001)
		copy(devInfo[0x04:0x34], "CS-H6c-R105-SRVDTEST001")
		devInfo[0x34] = 31
		devInfo[0x35] = 1
		devInfo[0x36] = 1
		writeSrvHikResp(conn, 0, 1, 0x05003d16, devInfo)
		return
	}

	hdrLen := 32
	if frame[5] == 1 {
		hdrLen = 48
	}
	payload := frame[hdrLen:]

	s.mu.Lock()
	defer s.mu.Unlock()

	switch cmd {
	case hik8000.CmdLogout:
		writeSrvHikResp(conn, 0, 1, 0, nil)
	case hik8000.CmdGetRecordCfgV30:
		writeSrvHikResp(conn, 0, 1, 0, append([]byte(nil), s.recordBuf[:]...))
	case hik8000.CmdGetHDCfg:
		writeSrvHikResp(conn, 0, 1, 0, append([]byte(nil), s.hdCfgBuf[:]...))
	case hik8000.CmdGetDiskQuotaCfg:
		writeSrvHikResp(conn, 0, 1, 0, append([]byte(nil), s.quotaBuf[:]...))
	case hik8000.CmdGetWorkStateV30:
		writeSrvHikResp(conn, 0, 1, 0, append([]byte(nil), s.workStateBuf[:]...))
	case hik8000.CmdGetCompressCfgV30:
		writeSrvHikResp(conn, 0, 1, 0, append([]byte(nil), s.compressBuf[:]...))
	case hik8000.CmdGetAudioInput:
		writeSrvHikResp(conn, 0, 1, 0, append([]byte(nil), s.audioInBuf[:]...))
	case hik8000.CmdGetAudioOutVolume:
		writeSrvHikResp(conn, 0, 1, 0, append([]byte(nil), s.audioOutBuf[:]...))
	case hik8000.CmdGetCompressCfgAud:
		writeSrvHikResp(conn, 0, 1, 0, append([]byte(nil), s.talkCodecBuf[:]...))
	case hik8000.CmdGetAlarmSoundMode:
		writeSrvHikResp(conn, 0, 1, 0, append([]byte(nil), s.alarmSoundBuf[:]...))
	case hik8000.CmdGetPicCfgV30:
		writeSrvHikResp(conn, 0, 1, 0, append([]byte(nil), s.picBuf[:]...))
	case hik8000.CmdGetLogoOverlay:
		writeSrvHikResp(conn, 0, 1, 0, append([]byte(nil), s.logoBuf[:]...))
	case hik8000.CmdGetExceptionCfgV30:
		writeSrvHikResp(conn, 0, 1, 0, append([]byte(nil), s.excBuf[:]...))
	case hik8000.CmdSetExceptionCfgV30:
		copy(s.excBuf[:], payload)
		writeSrvHikResp(conn, 0, 1, 0, nil)
	case hik8000.CmdGetEzvizAccessCfg:
		writeSrvHikResp(conn, 0, 1, 0, append([]byte(nil), s.ezvizBuf[:]...))
	case hik8000.CmdSetEzvizAccessCfg:
		copy(s.ezvizBuf[:], payload[4:])
		writeSrvHikResp(conn, 0, 1, 0, nil)
	case hik8000.CmdGetRTSPCfg:
		writeSrvHikResp(conn, 0, 1, 0, append([]byte(nil), s.rtspBuf[:]...))
	case hik8000.CmdSetRTSPCfg:
		copy(s.rtspBuf[:], payload)
		writeSrvHikResp(conn, 0, 1, 0, nil)
	case hik8000.CmdGetNetCfgV30:
		writeSrvHikResp(conn, 0, 1, 0, append([]byte(nil), s.netBuf[:]...))
	case hik8000.CmdSetNetCfgV30:
		copy(s.netBuf[:], payload)
		writeSrvHikResp(conn, 0, 1, 0, nil)
	case hik8000.CmdGetNATCfg:
		writeSrvHikResp(conn, 0, 1, 0, append([]byte(nil), s.natBuf[:]...))
	case hik8000.CmdSetNATCfg:
		copy(s.natBuf[:], payload)
		writeSrvHikResp(conn, 0, 1, 0, nil)
	case hik8000.CmdGetWiFiCfg:
		writeSrvHikResp(conn, 0, 1, 0, append([]byte(nil), s.wifiBuf[:]...))
	case hik8000.CmdSetWiFiCfg:
		copy(s.wifiBuf[:], payload)
		writeSrvHikResp(conn, 0, 1, 0, nil)
	case hik8000.CmdGetSecurityCfg:
		if len(payload) < 4 || binary.BigEndian.Uint32(payload[0:4]) < 1 {
			writeSrvHikResp(conn, 0, 7, 0, nil)
			return
		}
		writeSrvHikResp(conn, 0, 1, 0, append([]byte(nil), s.secBuf[:]...))
	case hik8000.CmdSetSecurityCfg:
		if len(payload) < 4+hik8000.SecurityCfgSize || binary.BigEndian.Uint32(payload[0:4]) < 1 {
			writeSrvHikResp(conn, 0, 7, 0, nil)
			return
		}
		copy(s.secBuf[:], payload[4:])
		writeSrvHikResp(conn, 0, 1, 0, nil)
	case hik8000.CmdGetDeviceCfgV40:
		writeSrvHikResp(conn, 0, 1, 0, append([]byte(nil), s.devCfgBuf[:]...))
	case hik8000.CmdSetDeviceCfgV40:
		copy(s.devCfgBuf[:], payload)
		writeSrvHikResp(conn, 0, 1, 0, nil)
	case hik8000.CmdGetZoneAndDST:
		writeSrvHikResp(conn, 0, 1, 0, append([]byte(nil), s.zoneBuf[:]...))
	case hik8000.CmdSetZoneAndDST:
		copy(s.zoneBuf[:], payload)
		writeSrvHikResp(conn, 0, 1, 0, nil)
	case hik8000.CmdGetTime:
		writeSrvHikResp(conn, 0, 1, 0, append([]byte(nil), s.timeBuf[:]...))
	case hik8000.CmdSetTime:
		copy(s.timeBuf[:], payload)
		writeSrvHikResp(conn, 0, 1, 0, nil)
	case hik8000.CmdGetNTP:
		writeSrvHikResp(conn, 0, 1, 0, append([]byte(nil), s.ntpBuf[:]...))
	case hik8000.CmdSetNTP:
		copy(s.ntpBuf[:], payload)
		writeSrvHikResp(conn, 0, 1, 0, nil)
	case hik8000.CmdPTZControl:
		if len(payload) >= 12 {
			s.lastPTZCmd = binary.BigEndian.Uint32(payload[4:8])
			s.lastPTZPreset = binary.BigEndian.Uint32(payload[8:12])
		}
		writeSrvHikResp(conn, 0, 1, 0, nil)
	case hik8000.CmdGetDeviceAbility:
		aType := binary.BigEndian.Uint32(payload[0:4])
		switch aType {
		case hik8000.AbilitySoftHardware:
			writeSrvHikResp(conn, 0, 1, 0, []byte(`<BasicCapability><SoftwareCapability><ShelterSupport>1</ShelterSupport><LogoOverlay>1</LogoOverlay><QuotaRatio>1</QuotaRatio><PTZSupport>1</PTZSupport></SoftwareCapability></BasicCapability>`))
		case hik8000.AbilityEncodeAllV20:
			writeSrvHikResp(conn, 0, 1, 0, []byte(`<AudioVideoCompressInfo><VideoEncodeType opt="1,10"/><MainAudioEncodeType opt="1,2,7"/><MainChannel><VideoResolutionList><VideoResolutionEntry><Index>169</Index><Name>2880*1616</Name></VideoResolutionEntry></VideoResolutionList></MainChannel></AudioVideoCompressInfo>`))
		case hik8000.AbilityIPCFrontParam:
			writeSrvHikResp(conn, 0, 1, 0, []byte(`<CAMERAPARA><WDR><WDREnabled opt="0,1"/></WDR><LightInhibit><LightInhibitEnable opt="0,1"/></LightInhibit><SmartIR><SmartIREnable opt="0,1"/></SmartIR></CAMERAPARA>`))
		case hik8000.AbilityDeviceInfo:
			if strings.Contains(string(payload[4:]), "PTZAbility") {
				writeSrvHikResp(conn, 0, 1, 0, []byte(`<PTZAbility><PTZChannel><maxPresetNum>32</maxPresetNum></PTZChannel></PTZAbility>`))
			} else {
				writeSrvHikResp(conn, 0, 1, 0, []byte(`<EventAbility><EventChannel><MotionDetection/></EventChannel></EventAbility>`))
			}
		default:
			writeSrvHikResp(conn, 0, 13, 0, nil)
		}
	default:
		writeSrvHikResp(conn, 0, 13, 0, nil)
	}
}

func newIVMSDTestServer(t *testing.T, fake *fakeServerIVMSDHik) (*Server, http.Handler, *http.Cookie, *http.Cookie) {
	t.Helper()
	restore := camera.SetHik8000DialFuncForTest(func(ctx context.Context, _ string, _ bool) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "tcp", fake.addr)
	})
	t.Cleanup(restore)

	inv, err := config.LoadInventory(filepath.Join(t.TempDir(), "cameras.yaml"))
	if err != nil {
		t.Fatalf("LoadInventory: %v", err)
	}
	if err := inv.Upsert(config.Device{
		ID: "ezviz-d1", Name: "EZVIZ Phase D", Host: "127.0.0.1", Port: 8000,
		Vendor: config.VendorHikvision, Username: "admin", Password: testIVMSDServerCred,
	}); err != nil {
		t.Fatalf("Upsert: %v", err)
	}

	cfg := config.Default()
	cfg.CamerasFile = filepath.Join(t.TempDir(), "server-cameras.yaml")
	srv, err := New(cfg, inv)
	if err != nil {
		t.Fatalf("New server: %v", err)
	}
	t.Cleanup(srv.Close)

	adminCookie := &http.Cookie{Name: sessionCookie, Value: srv.session.create("admin")}
	viewerCookie := &http.Cookie{Name: sessionCookie, Value: srv.session.create("viewer")}
	return srv, srv.Handler(), adminCookie, viewerCookie
}

func TestIVMSD_AllPhaseDRoutes_And_Extensions(t *testing.T) {
	fake := startFakeServerIVMSDHik(t)
	_, h, adminCookie, _ := newIVMSDTestServer(t, fake)

	// 1. GET & POST /api/exceptions
	rec := doIVMSJSONReq(t, h, http.MethodGet, "/api/exceptions?id=ezviz-d1", nil, adminCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/exceptions = %d: %s", rec.Code, rec.Body.String())
	}
	postExc := doIVMSJSONReq(t, h, http.MethodPost, "/api/exceptions", map[string]any{
		"id": "ezviz-d1",
		"items": []map[string]any{
			{"key": "diskError", "audibleWarning": false, "notifyCenter": true, "email": true},
		},
	}, adminCookie)
	if postExc.Code != http.StatusOK || !strings.Contains(postExc.Body.String(), `"email":true`) {
		t.Fatalf("POST /api/exceptions = %d: %s", postExc.Code, postExc.Body.String())
	}

	// 2. GET & POST /api/ezviz-cloud (zero verifCode leak!)
	rec = doIVMSJSONReq(t, h, http.MethodGet, "/api/ezviz-cloud?id=ezviz-d1", nil, adminCookie)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), testIVMSDServerVerif) || !strings.Contains(rec.Body.String(), `"hasVerifCode":true`) {
		t.Fatalf("GET /api/ezviz-cloud = %d: %s", rec.Code, rec.Body.String())
	}
	postCloud := doIVMSJSONReq(t, h, http.MethodPost, "/api/ezviz-cloud", map[string]any{
		"id": "ezviz-d1", "enabled": false, "domain": "lan.local",
	}, adminCookie)
	if postCloud.Code != http.StatusOK || strings.Contains(postCloud.Body.String(), testIVMSDServerVerif) || !strings.Contains(postCloud.Body.String(), `"enabled":false`) {
		t.Fatalf("POST /api/ezviz-cloud = %d: %s", postCloud.Code, postCloud.Body.String())
	}

	// 3. GET & POST /api/network-advanced (MTU-only -> rebootRecommended=false; port change -> rebootRecommended=true)
	rec = doIVMSJSONReq(t, h, http.MethodGet, "/api/network-advanced?id=ezviz-d1", nil, adminCookie)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"rtspPort":554`) {
		t.Fatalf("GET /api/network-advanced = %d: %s", rec.Code, rec.Body.String())
	}
	postMTU := doIVMSJSONReq(t, h, http.MethodPost, "/api/network-advanced", map[string]any{
		"id": "ezviz-d1", "mtu": 1460, "upnpEnabled": false,
	}, adminCookie)
	if postMTU.Code != http.StatusOK || !strings.Contains(postMTU.Body.String(), `"rebootRecommended":false`) {
		t.Fatalf("POST /api/network-advanced(MTU) = %d: %s", postMTU.Code, postMTU.Body.String())
	}
	postPort := doIVMSJSONReq(t, h, http.MethodPost, "/api/network-advanced", map[string]any{
		"id": "ezviz-d1", "rtspPort": 1554,
	}, adminCookie)
	if postPort.Code != http.StatusOK || !strings.Contains(postPort.Body.String(), `"rebootRecommended":true`) || !strings.Contains(postPort.Body.String(), `"rtspPort":1554`) {
		t.Fatalf("POST /api/network-advanced(port) = %d: %s", postPort.Code, postPort.Body.String())
	}

	// 4. GET & POST /api/security
	rec = doIVMSJSONReq(t, h, http.MethodGet, "/api/security?id=ezviz-d1", nil, adminCookie)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"loginLockEnabled":true`) {
		t.Fatalf("GET /api/security = %d: %s", rec.Code, rec.Body.String())
	}
	postSec := doIVMSJSONReq(t, h, http.MethodPost, "/api/security", map[string]any{
		"id": "ezviz-d1", "deviceName": "Gate-01", "webAuth": 0, "antiAttackEnabled": true,
	}, adminCookie)
	if postSec.Code != http.StatusOK || !strings.Contains(postSec.Body.String(), `"deviceName":"Gate-01"`) || !strings.Contains(postSec.Body.String(), `"antiAttackEnabled":true`) {
		t.Fatalf("POST /api/security = %d: %s", postSec.Code, postSec.Body.String())
	}

	// 5. GET /api/capabilities
	rec = doIVMSJSONReq(t, h, http.MethodGet, "/api/capabilities?id=ezviz-d1", nil, adminCookie)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"maxPresets":32`) || !strings.Contains(rec.Body.String(), `"2880x1616"`) {
		t.Fatalf("GET /api/capabilities = %d: %s", rec.Code, rec.Body.String())
	}

	// 6. Extended GET/POST /api/device-time with ZONEANDDST
	rec = doIVMSJSONReq(t, h, http.MethodGet, "/api/device-time?id=ezviz-d1", nil, adminCookie)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"timezoneIndex":26`) || !strings.Contains(rec.Body.String(), `"dstBiasMin":60`) {
		t.Fatalf("GET /api/device-time = %d: %s", rec.Code, rec.Body.String())
	}
	postTime := doIVMSJSONReq(t, h, http.MethodPost, "/api/device-time", map[string]any{
		"id": "ezviz-d1", "timezoneIndex": 28, "dstEnabled": true, "dstBiasMin": 30,
	}, adminCookie)
	if postTime.Code != http.StatusOK || !strings.Contains(postTime.Body.String(), `"timezoneIndex":28`) || !strings.Contains(postTime.Body.String(), `"dstEnabled":true`) {
		t.Fatalf("POST /api/device-time = %d: %s", postTime.Code, postTime.Body.String())
	}

	// 7. Extended POST /api/wifi with disable=true (CloseWiFi)
	postWifiOff := doIVMSJSONReq(t, h, http.MethodPost, "/api/wifi", map[string]any{
		"id": "ezviz-d1", "disable": true,
	}, adminCookie)
	if postWifiOff.Code != http.StatusOK || !strings.Contains(postWifiOff.Body.String(), `"ok":true`) {
		t.Fatalf("POST /api/wifi(disable) = %d: %s", postWifiOff.Code, postWifiOff.Body.String())
	}
	fake.mu.Lock()
	closed := fake.wifiBuf[0x12]
	fake.mu.Unlock()
	if closed != 1 {
		t.Fatalf("expected CloseWiFi wire byte=1, got %d", closed)
	}

	// 8. Extended POST /api/ptz with preset=7 (and omitted start defaulting to true)
	postPTZ := doIVMSJSONReq(t, h, http.MethodPost, "/api/ptz", map[string]any{
		"id": "ezviz-d1", "channel": 0, "code": "GotoPreset", "preset": 7,
	}, adminCookie)
	if postPTZ.Code != http.StatusOK {
		t.Fatalf("POST /api/ptz(preset=7) = %d: %s", postPTZ.Code, postPTZ.Body.String())
	}
	fake.mu.Lock()
	ptzCmd, ptzPreset := fake.lastPTZCmd, fake.lastPTZPreset
	fake.mu.Unlock()
	if ptzCmd != hik8000.PTZGotoPreset || ptzPreset != 7 {
		t.Fatalf("PTZ preset wire = (cmd=%d, preset=%d), want (%d, 7)", ptzCmd, ptzPreset, hik8000.PTZGotoPreset)
	}
}

func TestIVMS_FullServer_RBAC_ViewerGetAllowed_PostAdminOnly(t *testing.T) {
	fake := startFakeServerIVMSDHik(t)
	_, h, _, viewerCookie := newIVMSDTestServer(t, fake)

	viewerGetRoutes := []string{
		"/api/record-schedule?id=ezviz-d1",
		"/api/audio?id=ezviz-d1",
		"/api/osd-config?id=ezviz-d1",
		"/api/privacy-mask?id=ezviz-d1",
		"/api/motion?id=ezviz-d1",
		"/api/exceptions?id=ezviz-d1",
		"/api/ezviz-cloud?id=ezviz-d1",
		"/api/network-advanced?id=ezviz-d1",
		"/api/security?id=ezviz-d1",
		"/api/capabilities?id=ezviz-d1",
	}
	for _, path := range viewerGetRoutes {
		rec := doIVMSJSONReq(t, h, http.MethodGet, path, nil, viewerCookie)
		if rec.Code != http.StatusOK {
			t.Errorf("viewer GET %s = %d (want 200): %s", path, rec.Code, rec.Body.String())
		}
		// Unauthenticated MUST get 401
		unauth := doIVMSJSONReq(t, h, http.MethodGet, path, nil, nil)
		if unauth.Code != http.StatusUnauthorized {
			t.Errorf("unauth GET %s = %d (want 401)", path, unauth.Code)
		}
	}

	adminOnlyPostRoutes := []string{
		"/api/record-schedule",
		"/api/storage/property",
		"/api/audio",
		"/api/osd-config",
		"/api/privacy-mask",
		"/api/motion",
		"/api/exceptions",
		"/api/ezviz-cloud",
		"/api/network-advanced",
		"/api/security",
	}
	for _, path := range adminOnlyPostRoutes {
		rec := doIVMSJSONReq(t, h, http.MethodPost, path, map[string]any{"id": "ezviz-d1"}, viewerCookie)
		if rec.Code != http.StatusForbidden {
			t.Errorf("viewer POST %s = %d (want 403 Forbidden)", path, rec.Code)
		}
	}
}
