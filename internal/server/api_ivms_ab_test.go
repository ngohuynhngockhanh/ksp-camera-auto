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
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/camera"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/hik8000"
)

const testIVMSAPICred = "UnitTestCred#SrvAB1"

type fakeServerIVMSHik struct {
	ln   net.Listener
	addr string
	cred string

	mu            sync.Mutex
	rejectQuota   bool
	rejectLogo    bool
	recordBuf     [hik8000.RecordCfgV30Size]byte
	devCfgBuf     [hik8000.DeviceCfgV40Size]byte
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
}

func writeSrvHikResp(conn net.Conn, flag, status, bodyExtra uint32, payload []byte) {
	total := 16 + len(payload)
	buf := make([]byte, total)
	binary.BigEndian.PutUint32(buf[0:4], uint32(total))
	binary.BigEndian.PutUint32(buf[4:8], flag)
	binary.BigEndian.PutUint32(buf[8:12], status)
	binary.BigEndian.PutUint32(buf[12:16], bodyExtra)
	copy(buf[16:], payload)
	_, _ = conn.Write(buf)
}

func startFakeServerIVMSHik(t *testing.T) *fakeServerIVMSHik {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen fake hik8000: %v", err)
	}
	s := &fakeServerIVMSHik{
		ln:   ln,
		addr: ln.Addr().String(),
		cred: testIVMSAPICred,
	}

	// Seed RecordCfgV30 (event mode)
	binary.BigEndian.PutUint32(s.recordBuf[0x00:0x04], hik8000.RecordCfgV30Size)
	binary.BigEndian.PutUint32(s.recordBuf[0x04:0x08], 1)
	for d := 0; d < 7; d++ {
		segOff := 0x24 + (d*8)*8
		s.recordBuf[segOff+2] = 24
		s.recordBuf[segOff+4] = hik8000.RecordSchedTypeEZVIZEvent
	}
	binary.BigEndian.PutUint32(s.recordBuf[0x1E4:0x1E8], hik8000.RecordDelay30s)
	binary.BigEndian.PutUint32(s.recordBuf[0x1E8:0x1EC], hik8000.PreRecord5s)
	s.recordBuf[0x1F1] = 1 // AudioRec

	// Seed DeviceCfgV40
	binary.BigEndian.PutUint32(s.devCfgBuf[0x00:0x04], hik8000.DeviceCfgV40Size)
	copy(s.devCfgBuf[0x04:0x24], "EZVIZ-API-CAM")
	binary.BigEndian.PutUint32(s.devCfgBuf[0x28:0x2C], 1)

	// Seed HDCfg
	binary.BigEndian.PutUint32(s.hdCfgBuf[0x00:0x04], hik8000.HDCfgSize)
	binary.BigEndian.PutUint32(s.hdCfgBuf[0x04:0x08], 1)
	e0 := s.hdCfgBuf[0x08 : 0x08+0x90]
	binary.BigEndian.PutUint32(e0[0x00:0x04], 0)
	binary.BigEndian.PutUint32(e0[0x04:0x08], 60906)
	binary.BigEndian.PutUint32(e0[0x08:0x0C], 4096)
	e0[0x10] = hik8000.HDAttrReadWrite
	e0[0x18] = 1

	// Seed DiskQuotaCfg
	binary.BigEndian.PutUint32(s.quotaBuf[0x00:0x04], hik8000.DiskQuotaCfgSize)
	s.quotaBuf[0x04+0x00] = hik8000.DiskQuotaByRatio
	s.quotaBuf[0x04+0x18] = 5
	s.quotaBuf[0x34+0x00] = hik8000.DiskQuotaByRatio
	s.quotaBuf[0x34+0x18] = 95

	// Seed WorkStateV30
	binary.BigEndian.PutUint32(s.workStateBuf[0x04:0x08], 60906)
	binary.BigEndian.PutUint32(s.workStateBuf[0x08:0x0C], 4096)
	ch0 := s.workStateBuf[0x190 : 0x190+0xAC]
	ch0[0x00] = 1
	ch0[0x01] = 0
	binary.BigEndian.PutUint32(ch0[0x04:0x08], 1500000)
	binary.BigEndian.PutUint32(ch0[0x08:0x0C], 1)

	// Seed CompressCfgV30
	binary.BigEndian.PutUint32(s.compressBuf[0x00:0x04], 0x74)
	s.compressBuf[0x04+0x00] = hik8000.StreamTypeWireVideoAndAudio
	s.compressBuf[0x04+0x10] = 10
	s.compressBuf[0x04+0x11] = hik8000.AudioEncAAC
	s.compressBuf[0x58+0x00] = hik8000.StreamTypeWireVideoOnly
	s.compressBuf[0x58+0x10] = 10
	s.compressBuf[0x58+0x11] = hik8000.AudioEncG711U

	// Seed Audio configs
	s.audioInBuf[0] = hik8000.AudioInputMicIn
	s.audioInBuf[1] = 80
	s.audioInBuf[2] = 1
	binary.BigEndian.PutUint16(s.audioOutBuf[0:2], hik8000.AudioOutVolumeCfgSize)
	s.audioOutBuf[4] = 70
	s.talkCodecBuf[0] = hik8000.AudioEncG711U
	binary.BigEndian.PutUint16(s.alarmSoundBuf[0:2], hik8000.AlarmSoundModeCfgSize)
	binary.BigEndian.PutUint32(s.alarmSoundBuf[4:8], 1)
	binary.BigEndian.PutUint32(s.alarmSoundBuf[8:12], hik8000.AlarmSoundModeAlarm)

	// Seed PicCfgV30 + LogoOverlayCfg
	binary.BigEndian.PutUint32(s.picBuf[0x00:0x04], hik8000.PicCfgV30Size)
	copy(s.picBuf[0x04:0x24], "LivingRoom")
	binary.BigEndian.PutUint32(s.picBuf[0x68:0x6C], 1)
	binary.BigEndian.PutUint16(s.picBuf[0x6C:0x6E], 400)
	binary.BigEndian.PutUint16(s.picBuf[0x6E:0x70], 500)
	s.picBuf[0x560] = 2
	s.picBuf[0x561] = 1
	binary.BigEndian.PutUint32(s.picBuf[0x564:0x568], hik8000.MotionHandleNotifyCenter)
	binary.BigEndian.PutUint32(s.picBuf[0x768:0x76C], 0)
	binary.BigEndian.PutUint32(s.picBuf[0x78C:0x790], 1)
	s.picBuf[0x796] = 4

	binary.BigEndian.PutUint32(s.logoBuf[0x00:0x04], hik8000.LogoOverlayCfgSize)
	s.logoBuf[0x04] = 1
	binary.BigEndian.PutUint32(s.logoBuf[0x08:0x0C], 500)
	binary.BigEndian.PutUint32(s.logoBuf[0x0C:0x10], 500)
	binary.BigEndian.PutUint16(s.logoBuf[0x10:0x12], 100)
	binary.BigEndian.PutUint16(s.logoBuf[0x12:0x14], 32)
	copy(s.logoBuf[0x14:0x24], "EZVIZ")

	go s.serve()
	t.Cleanup(func() { _ = ln.Close() })
	return s
}

func (s *fakeServerIVMSHik) serve() {
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		go s.handleConn(conn)
	}
}

func (s *fakeServerIVMSHik) handleConn(conn net.Conn) {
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
		const chal = "SrvIVMSABChallenge123456789012"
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
		binary.BigEndian.PutUint32(devInfo[0x00:0x04], 0x5001)
		copy(devInfo[0x04:0x34], "CS-H6c-R105-SRVTEST0001")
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
	case hik8000.CmdSetRecordCfgV30:
		copy(s.recordBuf[:], payload[4:])
		writeSrvHikResp(conn, 0, 1, 0, nil)
	case hik8000.CmdGetDeviceCfgV40:
		writeSrvHikResp(conn, 0, 1, 0, append([]byte(nil), s.devCfgBuf[:]...))
	case hik8000.CmdSetDeviceCfgV40:
		copy(s.devCfgBuf[:], payload)
		writeSrvHikResp(conn, 0, 1, 0, nil)
	case hik8000.CmdGetHDCfg:
		writeSrvHikResp(conn, 0, 1, 0, append([]byte(nil), s.hdCfgBuf[:]...))
	case hik8000.CmdSetHDCfg:
		copy(s.hdCfgBuf[:], payload)
		writeSrvHikResp(conn, 0, 1, 0, nil)
	case hik8000.CmdGetDiskQuotaCfg:
		if s.rejectQuota {
			writeSrvHikResp(conn, 0, 13, 0, nil)
			return
		}
		writeSrvHikResp(conn, 0, 1, 0, append([]byte(nil), s.quotaBuf[:]...))
	case hik8000.CmdSetDiskQuotaCfg:
		if s.rejectQuota {
			writeSrvHikResp(conn, 0, 13, 0, nil)
			return
		}
		copy(s.quotaBuf[:], payload[4:])
		writeSrvHikResp(conn, 0, 1, 0, nil)
	case hik8000.CmdGetWorkStateV30:
		writeSrvHikResp(conn, 0, 1, 0, append([]byte(nil), s.workStateBuf[:]...))
	case hik8000.CmdGetCompressCfgV30:
		writeSrvHikResp(conn, 0, 1, 0, append([]byte(nil), s.compressBuf[:]...))
	case hik8000.CmdSetCompressCfgV30:
		copy(s.compressBuf[:], payload[4:])
		writeSrvHikResp(conn, 0, 1, 0, nil)
	case hik8000.CmdGetAudioInput:
		writeSrvHikResp(conn, 0, 1, 0, append([]byte(nil), s.audioInBuf[:]...))
	case hik8000.CmdSetAudioInput:
		copy(s.audioInBuf[:], payload[4:])
		writeSrvHikResp(conn, 0, 1, 0, nil)
	case hik8000.CmdGetAudioOutVolume:
		writeSrvHikResp(conn, 0, 1, 0, append([]byte(nil), s.audioOutBuf[:]...))
	case hik8000.CmdSetAudioOutVolume:
		copy(s.audioOutBuf[:], payload[4:])
		writeSrvHikResp(conn, 0, 1, 0, nil)
	case hik8000.CmdGetCompressCfgAud:
		writeSrvHikResp(conn, 0, 1, 0, append([]byte(nil), s.talkCodecBuf[:]...))
	case hik8000.CmdSetCompressCfgAud:
		copy(s.talkCodecBuf[:], payload)
		writeSrvHikResp(conn, 0, 1, 0, nil)
	case hik8000.CmdGetAlarmSoundMode:
		writeSrvHikResp(conn, 0, 1, 0, append([]byte(nil), s.alarmSoundBuf[:]...))
	case hik8000.CmdSetAlarmSoundMode:
		copy(s.alarmSoundBuf[:], payload[4:])
		writeSrvHikResp(conn, 0, 1, 0, nil)
	case hik8000.CmdGetPicCfgV30:
		writeSrvHikResp(conn, 0, 1, 0, append([]byte(nil), s.picBuf[:]...))
	case hik8000.CmdSetPicCfgV30:
		copy(s.picBuf[:], payload[4:])
		writeSrvHikResp(conn, 0, 1, 0, nil)
	case hik8000.CmdGetLogoOverlay:
		if s.rejectLogo {
			writeSrvHikResp(conn, 0, 13, 0, nil)
			return
		}
		writeSrvHikResp(conn, 0, 1, 0, append([]byte(nil), s.logoBuf[:]...))
	case hik8000.CmdSetLogoOverlay:
		if s.rejectLogo {
			writeSrvHikResp(conn, 0, 13, 0, nil)
			return
		}
		copy(s.logoBuf[:], payload[4:])
		writeSrvHikResp(conn, 0, 1, 0, nil)
	default:
		writeSrvHikResp(conn, 0, 13, 0, nil)
	}
}

func newIVMSABTestServer(t *testing.T, fake *fakeServerIVMSHik) (*Server, *http.ServeMux, *http.Cookie, *http.Cookie) {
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
		ID: "ezviz-1", Name: "EZVIZ Test", Host: "127.0.0.1", Port: 8000,
		Vendor: config.VendorHikvision, Username: "admin", Password: testIVMSAPICred,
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

	mux := http.NewServeMux()
	srv.registerIVMSABRoutes(mux)

	adminCookie := &http.Cookie{Name: sessionCookie, Value: srv.session.create("admin")}
	viewerCookie := &http.Cookie{Name: sessionCookie, Value: srv.session.create("viewer")}
	return srv, mux, adminCookie, viewerCookie
}

func doIVMSJSONReq(t *testing.T, h http.Handler, method, target string, body any, cookie *http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		rdr = bytes.NewReader(raw)
	}
	req := httptest.NewRequest(method, target, rdr)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if cookie != nil {
		req.AddCookie(cookie)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestIVMSAB_RecordScheduleAndStorageProperty_HTTPContract(t *testing.T) {
	fake := startFakeServerIVMSHik(t)
	_, mux, adminCookie, _ := newIVMSABTestServer(t, fake)

	// 1. GET /api/record-schedule
	rec := doIVMSJSONReq(t, mux, http.MethodGet, "/api/record-schedule?id=ezviz-1&channel=0", nil, adminCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/record-schedule status=%d body=%s", rec.Code, rec.Body.String())
	}
	var got camera.RecordScheduleInfo
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal GET schedule: %v", err)
	}
	if !got.Enabled || got.Mode != "event" || !got.RecycleRecord || got.DeviceName != "EZVIZ-API-CAM" ||
		!got.Quota.Supported || got.Quota.PicRatio != 5 || got.Quota.RecRatio != 95 ||
		!got.WorkState.Recording || got.WorkState.BitrateKbps != 1500 || len(got.Days) != 7 {
		t.Fatalf("GET /api/record-schedule mismatch: %+v", got)
	}

	// 2. POST /api/record-schedule
	postRec := doIVMSJSONReq(t, mux, http.MethodPost, "/api/record-schedule", map[string]any{
		"id": "ezviz-1", "channel": 0, "mode": "continuous",
		"audioRec": false, "preRecord": 4, "recordDelay": 3,
		"recycleRecord": false, "picRatio": 15, "recRatio": 85,
	}, adminCookie)
	if postRec.Code != http.StatusOK {
		t.Fatalf("POST /api/record-schedule status=%d body=%s", postRec.Code, postRec.Body.String())
	}
	var postBody struct {
		OK       bool                      `json:"ok"`
		Schedule camera.RecordScheduleInfo `json:"schedule"`
	}
	if err := json.Unmarshal(postRec.Body.Bytes(), &postBody); err != nil {
		t.Fatalf("unmarshal POST schedule: %v", err)
	}
	if !postBody.OK || postBody.Schedule.Mode != "continuous" || postBody.Schedule.AudioRec ||
		postBody.Schedule.PreRecord != 4 || postBody.Schedule.RecycleRecord ||
		postBody.Schedule.Quota.PicRatio != 15 || postBody.Schedule.Quota.RecRatio != 85 {
		t.Fatalf("POST /api/record-schedule mismatch: %+v", postBody)
	}

	// 3. POST /api/storage/property
	propRec := doIVMSJSONReq(t, mux, http.MethodPost, "/api/storage/property", map[string]any{
		"id": "ezviz-1", "hdNo": 0, "attr": 2, "recycle": false,
	}, adminCookie)
	if propRec.Code != http.StatusOK {
		t.Fatalf("POST /api/storage/property status=%d body=%s", propRec.Code, propRec.Body.String())
	}
	var propBody map[string]bool
	if err := json.Unmarshal(propRec.Body.Bytes(), &propBody); err != nil || !propBody["ok"] {
		t.Fatalf("POST /api/storage/property unexpected body: %s", propRec.Body.String())
	}
	fake.mu.Lock()
	if fake.hdCfgBuf[0x08+0x10] != hik8000.HDAttrReadOnly || fake.hdCfgBuf[0x08+0x18] != 0 {
		t.Fatalf("HDCfg not updated: attr=%d rec=%d", fake.hdCfgBuf[0x08+0x10], fake.hdCfgBuf[0x08+0x18])
	}
	fake.mu.Unlock()
}

func TestIVMSAB_HikAudioFallback_HTTPContract(t *testing.T) {
	fake := startFakeServerIVMSHik(t)
	srv, mux, adminCookie, _ := newIVMSABTestServer(t, fake)

	// 1. GET /api/audio through mux
	rec := doIVMSJSONReq(t, mux, http.MethodGet, "/api/audio?id=ezviz-1&channel=0", nil, adminCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/audio status=%d body=%s", rec.Code, rec.Body.String())
	}
	var got camera.HikAudioConfig
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal GET audio: %v", err)
	}
	if got.Vendor != "hikvision" || !got.MainAudioEnabled || got.MainAudioCodec != "AAC" ||
		got.SubAudioEnabled || got.MicVolume != 80 || got.SpeakerVolume != 70 ||
		got.TalkCodec != "G.711U" || got.AlarmSoundMode != 1 || len(got.SupportedAudioCodecs) != 3 {
		t.Fatalf("GET /api/audio mismatch: %+v", got)
	}

	// 2. Direct standalone call to handleHikAudioFallback (simulating delegation from api.go)
	raw, _ := json.Marshal(map[string]any{
		"id": "ezviz-1", "channel": 0,
		"subAudioEnabled": true, "subAudioCodec": "AAC",
		"micVolume": 90, "speakerVolume": 50, "talkCodec": "G.711A", "alarmSoundMode": 2,
	})
	postReq := httptest.NewRequest(http.MethodPost, "/api/audio", bytes.NewReader(raw))
	postRec := httptest.NewRecorder()
	srv.handleHikAudioFallback(postRec, postReq)
	if postRec.Code != http.StatusOK {
		t.Fatalf("POST /api/audio status=%d body=%s", postRec.Code, postRec.Body.String())
	}
	var postBody struct {
		OK    bool                  `json:"ok"`
		Audio camera.HikAudioConfig `json:"audio"`
	}
	if err := json.Unmarshal(postRec.Body.Bytes(), &postBody); err != nil {
		t.Fatalf("unmarshal POST audio: %v", err)
	}
	if !postBody.OK || !postBody.Audio.SubAudioEnabled || postBody.Audio.SubAudioCodec != "AAC" ||
		postBody.Audio.MicVolume != 90 || postBody.Audio.SpeakerVolume != 50 ||
		postBody.Audio.TalkCodec != "G.711A" || postBody.Audio.AlarmSoundMode != 2 {
		t.Fatalf("POST /api/audio mismatch: %+v", postBody)
	}
}

func TestIVMSAB_OSD_PrivacyMask_Motion_HTTPContract(t *testing.T) {
	fake := startFakeServerIVMSHik(t)
	_, mux, adminCookie, _ := newIVMSABTestServer(t, fake)

	// 1. GET & POST /api/osd-config
	osdGet := doIVMSJSONReq(t, mux, http.MethodGet, "/api/osd-config?id=ezviz-1&channel=0", nil, adminCookie)
	if osdGet.Code != http.StatusOK {
		t.Fatalf("GET /api/osd-config status=%d body=%s", osdGet.Code, osdGet.Body.String())
	}
	var osdInfo camera.OSDConfigInfo
	if err := json.Unmarshal(osdGet.Body.Bytes(), &osdInfo); err != nil {
		t.Fatalf("unmarshal GET osd: %v", err)
	}
	if osdInfo.ChannelName != "LivingRoom" || !osdInfo.LogoOverlay.Supported || !osdInfo.LogoOverlay.Enabled {
		t.Fatalf("GET /api/osd-config mismatch: %+v", osdInfo)
	}

	osdPost := doIVMSJSONReq(t, mux, http.MethodPost, "/api/osd-config", map[string]any{
		"id": "ezviz-1", "channel": 0, "channelName": "Lobby", "osdType": 4, "showWeek": true, "hour12": true, "logoOverlayEnabled": false,
	}, adminCookie)
	if osdPost.Code != http.StatusOK {
		t.Fatalf("POST /api/osd-config status=%d body=%s", osdPost.Code, osdPost.Body.String())
	}
	var osdPostBody struct {
		OK  bool                 `json:"ok"`
		OSD camera.OSDConfigInfo `json:"osd"`
	}
	if err := json.Unmarshal(osdPost.Body.Bytes(), &osdPostBody); err != nil {
		t.Fatalf("unmarshal POST osd: %v", err)
	}
	if !osdPostBody.OK || osdPostBody.OSD.ChannelName != "Lobby" || osdPostBody.OSD.OSDType != 4 ||
		!osdPostBody.OSD.ShowWeek || !osdPostBody.OSD.Hour12 || osdPostBody.OSD.LogoOverlay.Enabled {
		t.Fatalf("POST /api/osd-config mismatch: %+v", osdPostBody)
	}

	// 2. GET & POST /api/privacy-mask
	pmPost := doIVMSJSONReq(t, mux, http.MethodPost, "/api/privacy-mask", map[string]any{
		"id": "ezviz-1", "channel": 0, "enabled": true,
		"zones": []map[string]int{{"x": 20, "y": 30, "w": 120, "h": 90}},
	}, adminCookie)
	if pmPost.Code != http.StatusOK {
		t.Fatalf("POST /api/privacy-mask status=%d body=%s", pmPost.Code, pmPost.Body.String())
	}
	var pmPostBody struct {
		OK          bool                     `json:"ok"`
		PrivacyMask camera.PrivacyMaskConfig `json:"privacyMask"`
	}
	if err := json.Unmarshal(pmPost.Body.Bytes(), &pmPostBody); err != nil {
		t.Fatalf("unmarshal POST privacy-mask: %v", err)
	}
	if !pmPostBody.OK || !pmPostBody.PrivacyMask.Enabled || pmPostBody.PrivacyMask.MaxZones != 4 ||
		pmPostBody.PrivacyMask.CanvasW != 704 || pmPostBody.PrivacyMask.CanvasH != 576 ||
		len(pmPostBody.PrivacyMask.Zones) != 1 || pmPostBody.PrivacyMask.Zones[0].W != 120 {
		t.Fatalf("POST /api/privacy-mask mismatch: %+v", pmPostBody)
	}

	pmGet := doIVMSJSONReq(t, mux, http.MethodGet, "/api/privacy-mask?id=ezviz-1&channel=0", nil, adminCookie)
	if pmGet.Code != http.StatusOK {
		t.Fatalf("GET /api/privacy-mask status=%d body=%s", pmGet.Code, pmGet.Body.String())
	}

	// 3. GET & POST /api/motion
	motPost := doIVMSJSONReq(t, mux, http.MethodPost, "/api/motion", map[string]any{
		"id": "ezviz-1", "channel": 0, "enabled": true, "sensitivity": 4,
		"fullScreen": true, "recordTrigger": true, "notifyCenter": true,
		"audibleWarning": true, "monitorWarning": false, "emailWarning": true, "schedule24x7": true,
	}, adminCookie)
	if motPost.Code != http.StatusOK {
		t.Fatalf("POST /api/motion status=%d body=%s", motPost.Code, motPost.Body.String())
	}
	var motPostBody struct {
		OK     bool                    `json:"ok"`
		Motion camera.MotionConfigInfo `json:"motion"`
	}
	if err := json.Unmarshal(motPost.Body.Bytes(), &motPostBody); err != nil {
		t.Fatalf("unmarshal POST motion: %v", err)
	}
	if !motPostBody.OK || !motPostBody.Motion.Enabled || motPostBody.Motion.Sensitivity != 4 ||
		!motPostBody.Motion.FullScreen || motPostBody.Motion.CellCount != 396 ||
		len(motPostBody.Motion.Grid) != 18 || len(motPostBody.Motion.Grid[0]) != 22 ||
		!motPostBody.Motion.RecordTrigger || !motPostBody.Motion.NotifyCenter ||
		!motPostBody.Motion.AudibleWarning || !motPostBody.Motion.EmailWarning || !motPostBody.Motion.Schedule24x7 {
		t.Fatalf("POST /api/motion mismatch: %+v", motPostBody)
	}

	motGet := doIVMSJSONReq(t, mux, http.MethodGet, "/api/motion?id=ezviz-1&channel=0", nil, adminCookie)
	if motGet.Code != http.StatusOK {
		t.Fatalf("GET /api/motion status=%d body=%s", motGet.Code, motGet.Body.String())
	}
}

func TestIVMSAB_AuthErrorsAndPartialTolerance(t *testing.T) {
	fake := startFakeServerIVMSHik(t)
	fake.rejectQuota = true
	fake.rejectLogo = true
	_, mux, adminCookie, viewerCookie := newIVMSABTestServer(t, fake)

	// 1. Unauthenticated -> 401
	unauth := doIVMSJSONReq(t, mux, http.MethodGet, "/api/record-schedule?id=ezviz-1", nil, nil)
	if unauth.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 unauthenticated, got %d", unauth.Code)
	}

	// 2. Viewer cannot POST -> 403
	for _, ep := range []string{"/api/record-schedule", "/api/storage/property", "/api/audio", "/api/osd-config", "/api/privacy-mask", "/api/motion"} {
		forb := doIVMSJSONReq(t, mux, http.MethodPost, ep, map[string]any{"id": "ezviz-1"}, viewerCookie)
		if forb.Code != http.StatusForbidden {
			t.Fatalf("expected 403 viewer POST %s, got %d", ep, forb.Code)
		}
	}

	// 3. Unknown device -> 404
	notFound := doIVMSJSONReq(t, mux, http.MethodGet, "/api/motion?id=missing-cam", nil, adminCookie)
	if notFound.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown device, got %d", notFound.Code)
	}

	// 4. Wrong method -> 405
	badMethod := doIVMSJSONReq(t, mux, http.MethodGet, "/api/storage/property?id=ezviz-1", nil, adminCookie)
	if badMethod.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 GET /api/storage/property, got %d", badMethod.Code)
	}

	// 5. Validation errors -> 400
	badParam := doIVMSJSONReq(t, mux, http.MethodPost, "/api/motion", map[string]any{"id": "ezviz-1", "sensitivity": 9}, adminCookie)
	if badParam.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 invalid sensitivity, got %d body=%s", badParam.Code, badParam.Body.String())
	}

	// 6. Partial tolerance: quota & logo NOSUPPORT still return 200 with supported=false
	rsGet := doIVMSJSONReq(t, mux, http.MethodGet, "/api/record-schedule?id=ezviz-1", nil, adminCookie)
	if rsGet.Code != http.StatusOK {
		t.Fatalf("expected 200 partial record-schedule, got %d", rsGet.Code)
	}
	var rs camera.RecordScheduleInfo
	_ = json.Unmarshal(rsGet.Body.Bytes(), &rs)
	if rs.Quota.Supported {
		t.Fatal("expected quota.supported=false")
	}

	osdGet := doIVMSJSONReq(t, mux, http.MethodGet, "/api/osd-config?id=ezviz-1", nil, adminCookie)
	if osdGet.Code != http.StatusOK {
		t.Fatalf("expected 200 partial osd-config, got %d", osdGet.Code)
	}
	var osd camera.OSDConfigInfo
	_ = json.Unmarshal(osdGet.Body.Bytes(), &osd)
	if osd.LogoOverlay.Supported {
		t.Fatal("expected logoOverlay.supported=false")
	}

	// Explicit SET of unsupported logoOverlayEnabled returns 501 Not Implemented
	osdUnsupported := doIVMSJSONReq(t, mux, http.MethodPost, "/api/osd-config", map[string]any{
		"id": "ezviz-1", "logoOverlayEnabled": false,
	}, adminCookie)
	if osdUnsupported.Code != http.StatusNotImplemented {
		t.Fatalf("expected 501 for unsupported logoOverlayEnabled SET, got %d body=%s", osdUnsupported.Code, osdUnsupported.Body.String())
	}
}
