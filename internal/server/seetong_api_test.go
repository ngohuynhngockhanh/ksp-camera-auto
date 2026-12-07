package server

import (
	"encoding/json"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/camera"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/seetong"
)

const (
	testSrvSeetongUser    = "admin"
	testSrvSeetongCred    = "fixture-srv-seetong-01"
	testSrvSeetongP2PCred = "fixture-srv-p2p-secret"
)

type fakeServerSeetong struct {
	ln   net.Listener
	host string
	port int

	mu          sync.Mutex
	lastPTZBody string
}

func startFakeServerSeetong(t *testing.T) *fakeServerSeetong {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen fake seetong: %v", err)
	}
	addr := ln.Addr().(*net.TCPAddr)
	s := &fakeServerSeetong{
		ln:   ln,
		host: addr.IP.String(),
		port: addr.Port,
	}
	go s.serve()
	t.Cleanup(func() { _ = ln.Close() })
	return s
}

func (s *fakeServerSeetong) serve() {
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		go s.handleConn(conn)
	}
}

func (s *fakeServerSeetong) handleConn(conn net.Conn) {
	defer conn.Close()
	const sessionID = "SES-SRV-SEETONG"

	videoXML := `<Video>` +
		`<Encode>` +
		`<EncodeConfig Stream="1" Resolution="2560X1440" EncodeFormat="H265" BitRateControl="CBR" Initquant="40" BitRate="2048" FrameRate="20"/>` +
		`<EncodeConfig Stream="2" Resolution="448P" EncodeFormat="H265" BitRateControl="CBR" Initquant="40" BitRate="512" FrameRate="20"/>` +
		`<AdvanceEncodeConfig EncodeProfile="Main" WDRMode="0" H265plus="0" H265subplus="0"/>` +
		`</Encode>` +
		`<Capture Brightness="128" Contrast="128" Saturation="128" Sharpness="128" BackLight="0" DayNight="AUTO" WhiteBalance="AUTO" TVSystem="50Hz" HFlip="0" VFlip="0" Rotation="0" TNF="40" SNF="35" LDC="0"/>` +
		`<Overlay Enable="1" Transparency="0"><TimeOverlay Enable="1" PosX="16" PosY="16" Format="YYYY-MM-DD" WeekDisplayEn="1"/><TitleOverlay Enable="1" PosX="16" PosY="520" Title="43616d6572613031"/></Overlay>` +
		`<Mask Enable="1"><MainStream><Area1 PosX="10" PosY="20" Width="100" Height="80"/><Area2 PosX="0" PosY="0" Width="0" Height="0"/><Area3 PosX="0" PosY="0" Width="0" Height="0"/><Area4 PosX="0" PosY="0" Width="0" Height="0"/></MainStream><SubStream><Area1 PosX="10" PosY="20" Width="100" Height="80"/><Area2 PosX="0" PosY="0" Width="0" Height="0"/><Area3 PosX="0" PosY="0" Width="0" Height="0"/><Area4 PosX="0" PosY="0" Width="0" Height="0"/></SubStream></Mask>` +
		`</Video>`
	audioXML := `<Audio><Capture Volume="75"/><Encode Enable="1" SampleRate="8000" EncodeType="G.711" BitRate="64000"/><Play Volume="85"/></Audio>`
	lanXML := `<LANConfig MacAddress="00:11:22:33:44:55" DHCP="0" IPAddress="192.168.1.181" Netmask="255.255.255.0" Gateway="192.168.1.1" DNS1="8.8.8.8" DNS2="1.1.1.1" MTU="1470"/>`
	streamXML := `<MediaStreamConfig><StreamAccess Auth="1" VideoPort="554" RTPOverRTSP="1" PTZPort="8091" WEBPort="80"/></MediaStreamConfig>`
	p2pXML := `<P2PConfig Enable="1" SyncTime="1" User="33292698" Passwd="` + testSrvSeetongP2PCred + `"/>`
	timeXML := `<TimeConfig TimeMode="NTP" TimeZone="1140" Time="2026-12-07 11:00:00"><NTPConfig ServerIP="pool.ntp.org" ServerPort="123" RefreshInterval="3600"/><DST Enable="0" StartTime="03-01" EndTime="10-01" Delta="60"/></TimeConfig>`
	maintXML := `<MaintainConfig Enable="1" Day="7" Time="03:30:00"/>`
	motionXML := `<MotionDetectAlarm Enable="1" SoundAlarm="0" LightAlarm="1" BlockCount="262147" BlockConfig="111110011111" Sensitivity="60"/>`
	verXML := `<VersionInfo KernelVersion="Linux 4.19.91" FileSystemVersion="V1.0.1.203" DeviceIdentify="TR38Y22-ONVIF-P2P" HardVersion="V1.0"/>`
	snXML := `<SerialInfo SerialNumber="0C02AFE9E70D3AD4"/>`
	capsXML := `<SystemConfig SystemConfigString="NO_LOCAL_STOARGE,no_record,no_picture_capture,double_light"/>`
	mediaCapXML := `<VideoCap EncodeFormat="H264,H265,H265+" MainBitRate="500-8000" SubBitRate="50-2000" CapListV2="2560X1440:7-20,1080P:7-30|448P:7-20"/><AudioCap EncodeType="G.711" SampleRate="8000" BitRate="64000" Channel="1"/>`

	for {
		raw, err := seetong.ReadFrame(conn)
		if err != nil {
			return
		}
		env, err := seetong.DecodeEnvelope(raw)
		if err != nil {
			return
		}
		if env.Header.MsgType == seetong.MsgTypeUserAuth {
			reply := seetong.BuildEnvelope(seetong.MsgTypeUserAuth, seetong.CodeUserAuth, 0, 0, sessionID,
				`<USER_AUTH_RESPONSE Sessionid="`+sessionID+`" Group="Administrator"/>`)
			_ = seetong.WriteFrame(conn, reply)
			continue
		}
		body := ""
		flag := 0
		switch env.Header.MsgType {
		case seetong.MsgTypeConfigGet:
			switch env.Header.MsgCode {
			case seetong.CodeGetMediaAll:
				body = `<MediaConfig>` + videoXML + audioXML + `</MediaConfig>`
			case seetong.CodeGetVideo:
				body = videoXML
			case seetong.CodeGetAudio:
				body = audioXML
			case seetong.CodeGetLAN, seetong.CodeGetNetworkAll:
				body = lanXML
			case seetong.CodeGetStreamAcc:
				body = streamXML
			case seetong.CodeGetP2P:
				body = p2pXML
			case seetong.CodeGetTime:
				body = timeXML
			case seetong.CodeGetMaintain:
				body = maintXML
			case seetong.CodeGetMotion, seetong.CodeGetAlarmAll:
				body = motionXML
			default:
				flag = -1
			}
		case seetong.MsgTypeControl:
			switch env.Header.MsgCode {
			case seetong.CodeCtrlVersionInfo:
				body = verXML
			case seetong.CodeCtrlSerialNumber:
				body = snXML
			case seetong.CodeCtrlCapabilities:
				body = capsXML
			case seetong.CodeCtrlMediaCap:
				body = mediaCapXML
			case seetong.CodeCtrlGetTime:
				body = `<TimeInfo Time="2026-12-07 11:05:00" TimeZone="1140"/>`
			case seetong.CodeCtrlStorageInfo:
				flag = -1
				body = `<StorageInfo Error="NO_LOCAL_STOARGE"/>`
			default:
				flag = -1
			}
		case seetong.MsgTypePTZ:
			s.mu.Lock()
			s.lastPTZBody = string(env.Body.InnerXML)
			s.mu.Unlock()
		}
		reply := seetong.BuildEnvelope(env.Header.MsgType, env.Header.MsgCode, 0, flag, sessionID, body)
		if err := seetong.WriteFrame(conn, reply); err != nil {
			return
		}
	}
}

func TestSeetongRTSPURLAndRescueDetection(t *testing.T) {
	dev := config.Device{
		Host:     "192.168.1.181",
		Port:     8091,
		Vendor:   config.VendorSeetong,
		Username: testSrvSeetongUser,
		Password: testSrvSeetongCred,
	}
	mainURL, err := buildVendorRTSPURL(dev, 0, 0)
	if err != nil {
		t.Fatalf("buildVendorRTSPURL main: %v", err)
	}
	wantMain := seetong.BuildRTSPURL("192.168.1.181", 554, testSrvSeetongUser, testSrvSeetongCred, 0)
	if mainURL != wantMain {
		t.Errorf("mainURL = %q, want %q", mainURL, wantMain)
	}
	subURL, err := buildVendorRTSPURL(dev, 0, 1)
	if err != nil {
		t.Fatalf("buildVendorRTSPURL sub: %v", err)
	}
	wantSub := seetong.BuildRTSPURL("192.168.1.181", 554, testSrvSeetongUser, testSrvSeetongCred, 1)
	if subURL != wantSub {
		t.Errorf("subURL = %q, want %q", subURL, wantSub)
	}

	vendor, _, host, user, _, rtspPort := extractRTSPChannelAndVendor(mainURL, "")
	if vendor != config.VendorSeetong || host != "192.168.1.181" || user != testSrvSeetongUser || rtspPort != 554 {
		t.Errorf("extractRTSPChannelAndVendor = (%q, %q, %q, %d), want seetong", vendor, host, user, rtspPort)
	}
}

func TestSeetongServerEndpointsAnd501Guards(t *testing.T) {
	fake := startFakeServerSeetong(t)

	inv, err := config.LoadInventory(filepath.Join(t.TempDir(), "cameras.yaml"))
	if err != nil {
		t.Fatalf("LoadInventory: %v", err)
	}
	if err := inv.Upsert(config.Device{
		ID:       "seetong-1",
		Name:     "Seetong Live Test",
		Host:     fake.host,
		Port:     fake.port,
		Vendor:   config.VendorSeetong,
		Username: testSrvSeetongUser,
		Password: testSrvSeetongCred,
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

	h := srv.Handler()
	adminCookie := &http.Cookie{Name: sessionCookie, Value: srv.session.create("admin")}

	// 1. Upsert camera with vendor="seetong" and port=0 defaults to 8091.
	upRec := doIVMSJSONReq(t, h, http.MethodPost, "/api/cameras", map[string]any{
		"host":     "192.168.1.188",
		"vendor":   "seetong",
		"name":     "Luxury AutoPort",
		"username": testSrvSeetongUser,
	}, adminCookie)
	if upRec.Code != http.StatusOK {
		t.Fatalf("POST /api/cameras seetong = %d: %s", upRec.Code, upRec.Body.String())
	}
	saved, ok := inv.FindByHost("192.168.1.188", 8091)
	if !ok || saved.Vendor != config.VendorSeetong || saved.Port != 8091 {
		t.Fatalf("upserted seetong camera missing default 8091: ok=%v dev=%+v", ok, saved)
	}

	// 2. Supported endpoints return 200 OK.
	capRec := doIVMSJSONReq(t, h, http.MethodGet, "/api/capabilities?id=seetong-1", nil, adminCookie)
	if capRec.Code != http.StatusOK {
		t.Fatalf("GET /api/capabilities = %d: %s", capRec.Code, capRec.Body.String())
	}
	var caps camera.DeviceCapabilitiesInfo
	if err := json.Unmarshal(capRec.Body.Bytes(), &caps); err != nil {
		t.Fatalf("decode capabilities: %v", err)
	}
	if caps.Vendor != "seetong" || caps.SupportsRecordSchedule || caps.SupportsSecurity || caps.SupportsExceptions || caps.SupportsSMART {
		t.Errorf("unexpected capabilities JSON: %+v", caps)
	}

	for _, ep := range []string{
		"/api/audio?id=seetong-1",
		"/api/osd-config?id=seetong-1",
		"/api/privacy-mask?id=seetong-1",
		"/api/motion?id=seetong-1",
		"/api/network-advanced?id=seetong-1",
		"/api/device-time?id=seetong-1",
		"/api/autoreboot?id=seetong-1",
		"/api/picture?id=seetong-1",
		"/api/storage?id=seetong-1",
	} {
		rec := doIVMSJSONReq(t, h, http.MethodGet, ep, nil, adminCookie)
		if rec.Code != http.StatusOK {
			t.Errorf("GET %s = %d, want 200: %s", ep, rec.Code, rec.Body.String())
		}
	}

	// Cloud P2P MUST return 200 and NEVER leak P2P Passwd.
	cloudRec := doIVMSJSONReq(t, h, http.MethodGet, "/api/cloud-p2p?id=seetong-1", nil, adminCookie)
	if cloudRec.Code != http.StatusOK {
		t.Fatalf("GET /api/cloud-p2p = %d: %s", cloudRec.Code, cloudRec.Body.String())
	}
	if strings.Contains(cloudRec.Body.String(), testSrvSeetongP2PCred) {
		t.Fatalf("P2P secret leaked by /api/cloud-p2p: %s", cloudRec.Body.String())
	}

	// PTZ preset > 32 (up to 255) succeeds on Seetong.
	ptzRec := doIVMSJSONReq(t, h, http.MethodPost, "/api/ptz", map[string]any{
		"id":     "seetong-1",
		"code":   "GotoPreset",
		"preset": 120,
	}, adminCookie)
	if ptzRec.Code != http.StatusOK {
		t.Fatalf("POST /api/ptz preset 120 = %d: %s", ptzRec.Code, ptzRec.Body.String())
	}

	// 3. Unsupported endpoints on Seetong return graceful 501 Not Implemented.
	unsupportedGets := []string{
		"/api/record-schedule?id=seetong-1",
		"/api/exceptions?id=seetong-1",
		"/api/security?id=seetong-1",
		"/api/storage/smart?id=seetong-1",
	}
	for _, ep := range unsupportedGets {
		rec := doIVMSJSONReq(t, h, http.MethodGet, ep, nil, adminCookie)
		if rec.Code != http.StatusNotImplemented {
			t.Errorf("GET %s = %d, want 501 Not Implemented: %s", ep, rec.Code, rec.Body.String())
		}
	}

	unsupportedPosts := []struct {
		ep   string
		body map[string]any
	}{
		{"/api/record-schedule", map[string]any{"id": "seetong-1", "enabled": true}},
		{"/api/storage/property", map[string]any{"id": "seetong-1", "hdNo": 0, "attr": 0}},
		{"/api/storage/mode", map[string]any{"id": "seetong-1", "name": "sd0", "workMode": "ReadWrite"}},
		{"/api/exceptions", map[string]any{"id": "seetong-1", "items": []any{}}},
		{"/api/security", map[string]any{"id": "seetong-1", "deviceName": "X"}},
		{"/api/storage", map[string]any{"id": "seetong-1", "name": "sd0"}},
	}
	for _, tc := range unsupportedPosts {
		rec := doIVMSJSONReq(t, h, http.MethodPost, tc.ep, tc.body, adminCookie)
		if rec.Code != http.StatusNotImplemented {
			t.Errorf("POST %s = %d, want 501 Not Implemented: %s", tc.ep, rec.Code, rec.Body.String())
		}
	}
}
