package camera

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/seetong"
)

const (
	testSeetongUser        = "admin"
	testFixtureCred        = "fixture-seetong-cred-01"
	testFixtureUpdatedCred = "fixture-seetong-cred-02"
	testFixtureP2PCred     = "fixture-p2p-secret-88"
)

func seetongBoolPtr(v bool) *bool    { return &v }
func seetongIntPtr(v int) *int       { return &v }
func seetongStrPtr(v string) *string { return &v }

func seetongXMLKV(k, v string) string {
	return k + `="` + seetong.EscapeXMLAttr(v) + `"`
}

type mockSeetongCamServer struct {
	t  *testing.T
	ln net.Listener

	mu           sync.Mutex
	validUser    string
	validCred    string
	videoXML     string
	audioXML     string
	lanXML       string
	streamAccXML string
	p2pXML       string
	timeXML      string
	liveTimeStr  string
	maintainXML  string
	usersXML     string
	motionXML    string
	versionXML   string
	serialXML    string
	capsXML      string
	devTypeXML   string
	mediaCapXML  string
	storageFlag  int
	storageXML   string

	lastSet523 string
	lastSet524 string
	lastSet525 string
	lastSet529 string
	lastSet522 string
	lastSet527 string
	lastSet325 string
	lastSet620 string
	lastSet335 string
	lastSet222 string
	lastCtrl05 string
	lastSet228 string
	lastSet223 string
	lastSet822 string
	lastPTZ    string
	rebooted   bool
}

func newMockSeetongCamServer(t *testing.T, model string) *mockSeetongCamServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen mock seetong: %v", err)
	}

	s := &mockSeetongCamServer{
		t:           t,
		ln:          ln,
		validUser:   testSeetongUser,
		validCred:   testFixtureCred,
		liveTimeStr: "2026-12-07 11:05:00",
		storageFlag: -1,
		storageXML:  `<StorageInfo Error="NO_LOCAL_STOARGE"/>`,
	}

	if model == "TR38Y51" {
		s.versionXML = `<VersionInfo KernelVersion="Linux 5.10.221 armv7l" FileSystemVersion="V1.0.3.201 build 2025-09-29 19:14:30" DeviceIdentify="TR38Y51-ONVIF-P2P" FileSystemIdentify="HI3516CV610_TR38Y51_" HardVersion="V1.0"/>`
		s.serialXML = `<SerialInfo SerialNumber="0CCCE5AAAA853ED4"/>`
		s.capsXML = `<SystemConfig SystemConfigString="NO_LOCAL_STOARGE,no_record,no_picture_capture,no_ddns,no_platform,no_log,wdr"/>`
		s.devTypeXML = `<DeviceType IPC_Type="101" DevType="4"/>`
		s.mediaCapXML = `<VideoCap EncodeFormat="H264,H265,H265+" MainBitRate="500-8000" SubBitRate="50-2000" CapListV2="2560X1440:7-25,2304X1296:7-25,1080P:7-25,960P:7-25,720P:7-25|800X448:7-25,D1:7-25,VGA:7-25,640X360:7-25,CIF:7-25"/>` +
			`<AudioCap EncodeType="G.711" SampleRate="8000" BitRate="64000" Channel="1"/>`
		s.videoXML = `<Video>` +
			`<Encode>` +
			`<EncodeConfig Stream="1" Resolution="2560X1440" EncodeFormat="H265" BitRateControl="CBR" Initquant="50" BitRate="2048" FrameRate="25"/>` +
			`<EncodeConfig Stream="2" Resolution="800X448" EncodeFormat="H265" BitRateControl="CBR" Initquant="50" BitRate="512" FrameRate="25"/>` +
			`<AdvanceEncodeConfig EncodeProfile="Main" WDRMode="1" H265plus="0" H265subplus="0"/>` +
			`</Encode>` +
			`<Capture Brightness="128" Contrast="128" Saturation="128" Sharpness="128" BackLight="0" DayNight="AUTO" WhiteBalance="AUTO" TVSystem="50Hz" HFlip="0" VFlip="0" Rotation="0" TNF="50" SNF="50" LDC="0"/>` +
			`<Overlay Enable="1" Transparency="0"><TimeOverlay Enable="1" PosX="16" PosY="16" Format="YYYY-MM-DD" WeekDisplayEn="1"/><TitleOverlay Enable="1" PosX="16" PosY="520" Title="43616d6572613031"/></Overlay>` +
			`<Mask Enable="0"><MainStream><Area1 PosX="10" PosY="20" Width="100" Height="80"/><Area2 PosX="0" PosY="0" Width="0" Height="0"/><Area3 PosX="0" PosY="0" Width="0" Height="0"/><Area4 PosX="0" PosY="0" Width="0" Height="0"/></MainStream><SubStream><Area1 PosX="10" PosY="20" Width="100" Height="80"/><Area2 PosX="0" PosY="0" Width="0" Height="0"/><Area3 PosX="0" PosY="0" Width="0" Height="0"/><Area4 PosX="0" PosY="0" Width="0" Height="0"/></SubStream></Mask>` +
			`</Video>`
	} else {
		s.versionXML = `<VersionInfo KernelVersion="Linux 4.19.91 armv7l" FileSystemVersion="V1.0.1.203 build 2024-03-04 17:59:14" DeviceIdentify="TR38Y22-ONVIF-P2P" FileSystemIdentify="NT9856X_TR38Y22_" HardVersion="V1.0"/>`
		s.serialXML = `<SerialInfo SerialNumber="0C02AFE9E70D3AD4"/>`
		s.capsXML = `<SystemConfig SystemConfigString="NO_LOCAL_STOARGE,no_record,no_picture_capture,no_ddns,no_platform,no_log,double_light"/>`
		s.devTypeXML = `<DeviceType IPC_Type="101" DevType="4"/>`
		s.mediaCapXML = `<VideoCap EncodeFormat="H264,H265,H265+" MainBitRate="500-8000" SubBitRate="50-2000" CapListV2="2560X1440:7-20,2304X1296:7-20,1080P:7-30,960P:7-30,720P:7-30|D1:7-20,448P:7-20,VGA:7-20,640X360:7-20,CIF:7-20"/>` +
			`<AudioCap EncodeType="G.711" SampleRate="8000" BitRate="64000" Channel="1"/>`
		s.videoXML = `<Video>` +
			`<Encode>` +
			`<EncodeConfig Stream="1" Resolution="2560X1440" EncodeFormat="H265" BitRateControl="CBR" Initquant="40" BitRate="2048" FrameRate="20"/>` +
			`<EncodeConfig Stream="2" Resolution="448P" EncodeFormat="H265" BitRateControl="CBR" Initquant="40" BitRate="512" FrameRate="20"/>` +
			`<AdvanceEncodeConfig EncodeProfile="Main" WDRMode="0" H265plus="0" H265subplus="0"/>` +
			`</Encode>` +
			`<Capture Brightness="128" Contrast="153" Saturation="102" Sharpness="128" BackLight="1" DayNight="AUTO" WhiteBalance="AUTO" TVSystem="50Hz" HFlip="0" VFlip="1" Rotation="0" TNF="40" SNF="35" LDC="0"/>` +
			`<Overlay Enable="1" Transparency="10"><TimeOverlay Enable="1" PosX="16" PosY="16" Format="YYYY-MM-DD" WeekDisplayEn="1"/><TitleOverlay Enable="1" PosX="16" PosY="520" Title="42c3a06e203031"/></Overlay>` +
			`<Mask Enable="1"><MainStream Area1PosX="364" Area1PosY="250" Area1Width="436" Area1Height="225" Area2PosX="0" Area2PosY="0" Area2Width="0" Area2Height="0" Area3PosX="0" Area3PosY="0" Area3Width="0" Area3Height="0" Area4PosX="0" Area4PosY="0" Area4Width="0" Area4Height="0"/><SubStream Area1PosX="114" Area1PosY="78" Area1Width="136" Area1Height="70" Area2PosX="0" Area2PosY="0" Area2Width="0" Area2Height="0" Area3PosX="0" Area3PosY="0" Area3Width="0" Area3Height="0" Area4PosX="0" Area4PosY="0" Area4Width="0" Area4Height="0"/></Mask>` +
			`</Video>`
	}

	s.audioXML = `<Audio><Capture Volume="80"/><Encode Enable="1" SampleRate="8000" EncodeType="G.711" BitRate="64000"/><Play Volume="90"/></Audio>`
	s.lanXML = `<LANConfig MacAddress="00:11:22:33:44:55" DHCP="0" IPAddress="192.168.1.181" Netmask="255.255.255.0" Gateway="192.168.1.1" DNS1="8.8.8.8" DNS2="1.1.1.1" MTU="1470"/>`
	s.streamAccXML = `<MediaStreamConfig><StreamAccess Auth="1" VideoPort="554" RTPOverRTSP="1" PTZPort="8091" WEBPort="80" RTSPClientNumber="8" RTPPacketSize="8192"/></MediaStreamConfig>`
	s.p2pXML = `<P2PConfig Enable="1" SyncTime="1" User="33292698" ` + seetongXMLKV("Passwd", testFixtureP2PCred) + `/>`
	s.timeXML = `<TimeConfig TimeMode="NTP" TimeZone="1140" Time="2026-12-07 11:00:00"><NTPConfig ServerIP="pool.ntp.org" ServerPort="123" RefreshInterval="3600"/><DST Enable="0" StartTime="03-01" EndTime="10-01" Delta="60"/></TimeConfig>`
	s.maintainXML = `<MaintainConfig Enable="1" Day="7" Time="03:30:00"/>`
	s.usersXML = `<UserConfig><Account Username="` + testSeetongUser + `" ` + seetongXMLKV("Password", testFixtureCred) + ` Group="Administrator" Status="1"/></UserConfig>`
	s.motionXML = `<MotionDetectAlarm Enable="1" SoundAlarm="0" LightAlarm="1" BlockCount="262147" BlockConfig="111110011111" Sensitivity="60" AlarmThreshold="30"/>`

	go s.serve()
	t.Cleanup(func() { _ = ln.Close() })
	return s
}

func (s *mockSeetongCamServer) device() config.Device {
	addr := s.ln.Addr().(*net.TCPAddr)
	return config.Device{
		ID:       fmt.Sprintf("%s:%d", addr.IP.String(), addr.Port),
		Name:     "Seetong Mock",
		Host:     addr.IP.String(),
		Port:     addr.Port,
		Vendor:   config.VendorSeetong,
		Username: testSeetongUser,
		Password: testFixtureCred,
	}
}

func (s *mockSeetongCamServer) serve() {
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		go s.handleConn(conn)
	}
}

func (s *mockSeetongCamServer) handleConn(conn net.Conn) {
	defer conn.Close()
	const sessionID = "SES-CAM-MOCK"

	for {
		raw, err := seetong.ReadFrame(conn)
		if err != nil {
			return
		}
		env, err := seetong.DecodeEnvelope(raw)
		if err != nil {
			return
		}

		s.mu.Lock()
		if env.Header.MsgType == seetong.MsgTypeUserAuth {
			bodyStr := string(env.Body.InnerXML)
			wantUser := `Username="` + s.validUser + `"`
			wantCred := seetongXMLKV("Password", s.validCred)
			ok := strings.Contains(bodyStr, wantUser) && strings.Contains(bodyStr, wantCred)
			s.mu.Unlock()
			if ok {
				reply := seetong.BuildEnvelope(seetong.MsgTypeUserAuth, seetong.CodeUserAuth, 0, 0, sessionID,
					`<USER_AUTH_RESPONSE Sessionid="`+sessionID+`" Group="Administrator"/>`)
				_ = seetong.WriteFrame(conn, reply)
			} else {
				reply := seetong.BuildEnvelope(seetong.MsgTypeUserAuth, seetong.CodeUserAuth, 0, -1, "",
					`<USER_AUTH_RESPONSE Result="fail"/>`)
				_ = seetong.WriteFrame(conn, reply)
			}
			continue
		}

		body := ""
		flag := 0
		in := string(env.Body.InnerXML)
		switch env.Header.MsgType {
		case seetong.MsgTypeConfigGet:
			switch env.Header.MsgCode {
			case seetong.CodeGetMediaAll:
				body = `<MediaConfig>` + s.videoXML + s.audioXML + `</MediaConfig>`
			case seetong.CodeGetVideo:
				body = s.videoXML
			case seetong.CodeGetAudio:
				body = s.audioXML
			case seetong.CodeGetLAN, seetong.CodeGetNetworkAll:
				body = s.lanXML
			case seetong.CodeGetStreamAcc:
				body = s.streamAccXML
			case seetong.CodeGetP2P:
				body = s.p2pXML
			case seetong.CodeGetTime:
				body = s.timeXML
			case seetong.CodeGetMaintain:
				body = s.maintainXML
			case seetong.CodeGetUsers:
				body = s.usersXML
			case seetong.CodeGetMotion, seetong.CodeGetAlarmAll:
				body = s.motionXML
			default:
				flag = -1
			}
		case seetong.MsgTypeConfigSet:
			switch env.Header.MsgCode {
			case seetong.CodeSetVideoEncode:
				s.lastSet523 = in
				s.replaceVideoSection("Encode", in)
			case seetong.CodeSetVideoCap:
				s.lastSet524 = in
				s.replaceVideoSection("Capture", in)
			case seetong.CodeSetOverlay:
				s.lastSet525 = in
				s.replaceVideoSection("Overlay", in)
			case seetong.CodeSetMask:
				s.lastSet529 = in
				s.replaceVideoSection("Mask", in)
			case seetong.CodeSetAudioEncode:
				s.lastSet522 = in
				s.audioXML = `<Audio><Capture Volume="80"/>` + in + `<Play Volume="90"/></Audio>`
			case seetong.CodeSetAudioCap:
				s.lastSet527 = in
				s.audioXML = `<Audio>` + in + `<Encode Enable="1" SampleRate="8000" EncodeType="G.711" BitRate="64000"/><Play Volume="90"/></Audio>`
			case seetong.CodeSetLAN:
				s.lastSet325 = in
				s.lanXML = in
			case seetong.CodeSetStreamAcc:
				s.lastSet620 = in
				s.streamAccXML = `<MediaStreamConfig>` + in + `</MediaStreamConfig>`
			case seetong.CodeSetP2P:
				s.lastSet335 = in
				s.p2pXML = in
			case seetong.CodeSetTime:
				s.lastSet222 = in
				s.timeXML = in
			case seetong.CodeSetMaintain:
				s.lastSet228 = in
				s.maintainXML = in
			case seetong.CodeSetUsers:
				s.lastSet223 = in
				s.usersXML = in
			case seetong.CodeSetMotion:
				s.lastSet822 = in
				s.motionXML = in
			default:
				flag = -1
			}
		case seetong.MsgTypeControl:
			switch env.Header.MsgCode {
			case seetong.CodeCtrlVersionInfo:
				body = s.versionXML
			case seetong.CodeCtrlSerialNumber:
				body = s.serialXML
			case seetong.CodeCtrlCapabilities:
				body = s.capsXML
			case seetong.CodeCtrlDeviceType:
				body = s.devTypeXML
			case seetong.CodeCtrlMediaCap:
				body = s.mediaCapXML
			case seetong.CodeCtrlGetTime:
				body = `<TimeInfo Time="` + s.liveTimeStr + `" TimeZone="1140"/>`
			case seetong.CodeCtrlSetTime:
				s.lastCtrl05 = in
			case seetong.CodeCtrlReboot:
				s.rebooted = true
			case seetong.CodeCtrlStorageInfo:
				flag = s.storageFlag
				body = s.storageXML
			default:
				flag = -1
			}
		case seetong.MsgTypePTZ:
			s.lastPTZ = in
		default:
			flag = -1
		}
		s.mu.Unlock()

		reply := seetong.BuildEnvelope(env.Header.MsgType, env.Header.MsgCode, 0, flag, sessionID, body)
		if err := seetong.WriteFrame(conn, reply); err != nil {
			return
		}
	}
}

func (s *mockSeetongCamServer) replaceVideoSection(tag, replacement string) {
	openTag := "<" + tag
	closeTag := "</" + tag + ">"
	start := strings.Index(s.videoXML, openTag)
	if start < 0 {
		return
	}
	if end := strings.Index(s.videoXML[start:], closeTag); end >= 0 {
		s.videoXML = s.videoXML[:start] + replacement + s.videoXML[start+end+len(closeTag):]
		return
	}
	if selfEnd := strings.Index(s.videoXML[start:], "/>"); selfEnd >= 0 {
		s.videoXML = s.videoXML[:start] + replacement + s.videoXML[start+selfEnd+2:]
	}
}

func TestSeetongCameraInterfaceConformance(t *testing.T) {
	srv := newMockSeetongCamServer(t, "TR38Y22")
	cam, err := Open(context.Background(), srv.device(), 5*time.Second)
	if err != nil {
		t.Fatalf("Open seetong: %v", err)
	}
	defer cam.Close()

	// Supported interfaces (all 18):
	if _, ok := cam.(FPSSettings); !ok {
		t.Error("expected FPSSettings")
	}
	if _, ok := cam.(DeviceIdentity); !ok {
		t.Error("expected DeviceIdentity")
	}
	if _, ok := cam.(PictureSettings); !ok {
		t.Error("expected PictureSettings")
	}
	if _, ok := cam.(NetworkSettings); !ok {
		t.Error("expected NetworkSettings")
	}
	if _, ok := cam.(Rebooter); !ok {
		t.Error("expected Rebooter")
	}
	if _, ok := cam.(AutoRebootConfig); !ok {
		t.Error("expected AutoRebootConfig")
	}
	if _, ok := cam.(DeviceTimeConfig); !ok {
		t.Error("expected DeviceTimeConfig")
	}
	if _, ok := cam.(PTZControl); !ok {
		t.Error("expected PTZControl")
	}
	if _, ok := cam.(StorageManager); !ok {
		t.Error("expected StorageManager")
	}
	if _, ok := cam.(HikAudioManager); !ok {
		t.Error("expected HikAudioManager")
	}
	if _, ok := cam.(OSDConfigManager); !ok {
		t.Error("expected OSDConfigManager")
	}
	if _, ok := cam.(PrivacyMaskManager); !ok {
		t.Error("expected PrivacyMaskManager")
	}
	if _, ok := cam.(MotionManager); !ok {
		t.Error("expected MotionManager")
	}
	if _, ok := cam.(EzvizCloudManager); !ok {
		t.Error("expected EzvizCloudManager")
	}
	if _, ok := cam.(NetworkAdvancedManager); !ok {
		t.Error("expected NetworkAdvancedManager")
	}
	if _, ok := cam.(ZoneDSTManager); !ok {
		t.Error("expected ZoneDSTManager")
	}
	if _, ok := cam.(CapabilitiesManager); !ok {
		t.Error("expected CapabilitiesManager")
	}

	// Unsupported interfaces MUST NOT be implemented on Seetong IPCs:
	if _, ok := cam.(RecordScheduleManager); ok {
		t.Error("seetongCamera must NOT implement RecordScheduleManager")
	}
	if _, ok := cam.(StorageWorkModeManager); ok {
		t.Error("seetongCamera must NOT implement StorageWorkModeManager")
	}
	if _, ok := cam.(ExceptionManager); ok {
		t.Error("seetongCamera must NOT implement ExceptionManager")
	}
	if _, ok := cam.(SecurityManager); ok {
		t.Error("seetongCamera must NOT implement SecurityManager")
	}
}

func TestSeetongProbeApplyAndFPSCeilings(t *testing.T) {
	ctx := context.Background()

	// 1. TR38Y22: 4MP -> 20fps ceiling, 1080p -> 30fps ceiling
	srv22 := newMockSeetongCamServer(t, "TR38Y22")
	cam22, err := Open(ctx, srv22.device(), 5*time.Second)
	if err != nil {
		t.Fatalf("Open TR38Y22: %v", err)
	}
	defer cam22.Close()

	streams, err := cam22.Probe(ctx)
	if err != nil {
		t.Fatalf("Probe TR38Y22: %v", err)
	}
	if len(streams) != 2 {
		t.Fatalf("Probe TR38Y22 streams = %d, want 2", len(streams))
	}
	if sc, ok := cam22.(*seetongCamera); !ok || sc.Model() != "TR38Y22" {
		t.Errorf("Model = %q, want TR38Y22", sc.Model())
	}
	mainSt, subSt := streams[0], streams[1]
	if mainSt.Width != 2560 || mainSt.Height != 1440 || mainSt.FPS != 20 || mainSt.Compression != "H.265" || mainSt.BitrateKbps != 2048 {
		t.Errorf("unexpected Main stream: %+v", mainSt)
	}
	if subSt.Width != 800 || subSt.Height != 448 || subSt.FPS != 20 {
		t.Errorf("unexpected Sub stream: %+v", subSt)
	}
	if mainSt.Name != "Bàn 01" {
		t.Errorf("Channel Name = %q, want %q", mainSt.Name, "Bàn 01")
	}

	fps22 := cam22.(FPSSettings)
	cap4mp, err := fps22.GetFPSCapability(ctx, 0, 0, 2560, 1440, "H.265")
	if err != nil {
		t.Fatalf("GetFPSCapability 4MP: %v", err)
	}
	if cap4mp.MaxFPS != 20 || cap4mp.Source != "capability" {
		t.Errorf("TR38Y22 4MP cap = %+v, want MaxFPS=20 capability", cap4mp)
	}
	cap1080, err := fps22.GetFPSCapability(ctx, 0, 0, 1920, 1080, "H.265")
	if err != nil {
		t.Fatalf("GetFPSCapability 1080p: %v", err)
	}
	if cap1080.MaxFPS != 30 || cap1080.Source != "capability" {
		t.Errorf("TR38Y22 1080p cap = %+v, want MaxFPS=30 capability", cap1080)
	}

	// Apply SmartCodec (H.265+) + 1080p@25fps + OSD title + audio G.711 no-op
	steps := cam22.Apply(ctx, Profile{
		SetResolution: true,
		Width:         1920,
		Height:        1080,
		SetCodec:      true,
		Codec:         "H.265",
		SetSmartCodec: true,
		SmartCodec:    true,
		SetFPS:        true,
		FPS:           25,
		SetGOP:        true,
		GOP:           50,
		SetBitrate:    true,
		Bitrate:       2560,
		BitrateMode:   "CBR",
		SetAudioAAC:   true,
		SetOSD:        true,
		OSDLines:      []string{"Bàn VIP 02"},
	}, nil)
	for _, st := range steps {
		if !st.OK {
			t.Fatalf("Apply step %q failed: %s", st.Step, st.Err)
		}
	}
	srv22.mu.Lock()
	set523 := srv22.lastSet523
	set525 := srv22.lastSet525
	srv22.mu.Unlock()
	if !strings.Contains(set523, `H265plus="1"`) || !strings.Contains(set523, `FrameRate="25"`) || !strings.Contains(set523, `BitRate="2560"`) {
		t.Errorf("unexpected SET 523 payload: %s", set523)
	}
	if !strings.Contains(set525, seetong.EncodeTitleHex("Bàn VIP 02")) {
		t.Errorf("SET 525 missing encoded title: %s", set525)
	}

	// ChannelInfo / SetChannelName / SetOSDLines
	if err := cam22.SetChannelName(ctx, 0, "Cổng Chính"); err != nil {
		t.Fatalf("SetChannelName: %v", err)
	}
	chName, chLines, chEnabled, osdSup, err := cam22.ChannelInfo(ctx, 0)
	if err != nil || !osdSup || chName != "Cổng Chính" || len(chLines) != 1 || chLines[0] != "Cổng Chính" || len(chEnabled) != 1 || !chEnabled[0] {
		t.Errorf("ChannelInfo = (%q, %v, %v, %v, %v)", chName, chLines, chEnabled, osdSup, err)
	}

	// 2. TR38Y51: 4MP -> 25fps ceiling
	srv51 := newMockSeetongCamServer(t, "TR38Y51")
	cam51, err := Open(ctx, srv51.device(), 5*time.Second)
	if err != nil {
		t.Fatalf("Open TR38Y51: %v", err)
	}
	defer cam51.Close()

	streams51, err := cam51.Probe(ctx)
	if err != nil {
		t.Fatalf("Probe TR38Y51: %v", err)
	}
	if len(streams51) < 1 || streams51[0].FPS != 25 {
		t.Errorf("unexpected TR38Y51 probe: streams=%+v", streams51)
	}
	if sc51, ok := cam51.(*seetongCamera); !ok || sc51.Model() != "TR38Y51" {
		t.Errorf("Model = %q, want TR38Y51", sc51.Model())
	}
	cap51, err := cam51.(FPSSettings).GetFPSCapability(ctx, 0, 0, 2560, 1440, "H.265")
	if err != nil {
		t.Fatalf("GetFPSCapability TR38Y51: %v", err)
	}
	if cap51.MaxFPS != 25 || cap51.Source != "capability" {
		t.Errorf("TR38Y51 4MP cap = %+v, want MaxFPS=25 capability", cap51)
	}
}

func TestSeetongAllSupportedInterfaces(t *testing.T) {
	ctx := context.Background()
	srv := newMockSeetongCamServer(t, "TR38Y22")
	cam, err := Open(ctx, srv.device(), 5*time.Second)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer cam.Close()

	// DeviceIdentity
	sn, err := cam.(DeviceIdentity).GetSerialNumber(ctx)
	if err != nil || sn != "0C02AFE9E70D3AD4" {
		t.Fatalf("GetSerialNumber = %q, %v", sn, err)
	}

	// PictureSettings (0..255 <-> 0..100 scaling + WDR/Flip/Mirror/DayNight)
	ps := cam.(PictureSettings)
	col, opts, err := ps.GetPicture(ctx, 0)
	if err != nil {
		t.Fatalf("GetPicture: %v", err)
	}
	if col["Brightness"] != 50 || col["Contrast"] != 60 || col["Saturation"] != 40 || opts["Flip"] != true || opts["Mirror"] != false {
		t.Errorf("unexpected scaled picture config: col=%+v opts=%+v", col, opts)
	}
	picCaps, err := ps.GetPictureCaps(ctx, 0)
	if err != nil || picCaps["colorMax"] != 100 || picCaps["Flip"] != "true" || picCaps["Mirror"] != "true" {
		t.Errorf("unexpected picture caps: %+v, err=%v", picCaps, err)
	}
	if _, _, err := ps.SetPicture(ctx, 0,
		map[string]any{"Brightness": 80},
		map[string]any{"Flip": false, "Mirror": true, "WDREnable": true, "DayNightColor": 2},
	); err != nil {
		t.Fatalf("SetPicture: %v", err)
	}
	srv.mu.Lock()
	if !strings.Contains(srv.lastSet524, `Brightness="204"`) || !strings.Contains(srv.lastSet524, `HFlip="1"`) || !strings.Contains(srv.lastSet524, `VFlip="0"`) {
		t.Errorf("unexpected SET 524: %s", srv.lastSet524)
	}
	if !strings.Contains(srv.lastSet523, `WDRMode="1"`) {
		t.Errorf("expected WDRMode=1 in SET 523: %s", srv.lastSet523)
	}
	srv.mu.Unlock()

	// NetworkSettings
	ns := cam.(NetworkSettings)
	netCfg, err := ns.GetNetworkConfig(ctx)
	if err != nil || netCfg.DefaultInterface != "eth0" || netCfg.Interfaces["eth0"]["IPAddress"] != "192.168.1.181" {
		t.Errorf("GetNetworkConfig = %+v, err=%v", netCfg, err)
	}
	if aps, err := ns.ScanWiFi(ctx); err != nil || len(aps) != 0 {
		t.Errorf("ScanWiFi = %v, %v; want empty slice", aps, err)
	}
	if err := ns.SetStaticIP(ctx, "eth0", false, "192.168.1.182", "255.255.255.0", "192.168.1.1", []string{"8.8.8.8"}); err != nil {
		t.Fatalf("SetStaticIP: %v", err)
	}

	// AutoRebootConfig (Day 0 <-> 7 mapping)
	ar := cam.(AutoRebootConfig)
	arCfg, err := ar.GetAutoReboot(ctx)
	if err != nil || !arCfg.Enable || arCfg.Day != 0 || arCfg.Hour != 3 || arCfg.Minute != 30 {
		t.Errorf("GetAutoReboot = %+v, err=%v", arCfg, err)
	}
	if err := ar.SetAutoReboot(ctx, dahua.AutoReboot{Enable: true, Day: 0, Hour: 4, Minute: 15}); err != nil {
		t.Fatalf("SetAutoReboot: %v", err)
	}
	srv.mu.Lock()
	if !strings.Contains(srv.lastSet228, `Day="7"`) || !strings.Contains(srv.lastSet228, `Time="04:15:00"`) {
		t.Errorf("unexpected SET 228: %s", srv.lastSet228)
	}
	srv.mu.Unlock()

	// DeviceTimeConfig + ZoneDSTManager
	tc := cam.(DeviceTimeConfig)
	tCfg, err := tc.GetTimeConfig(ctx)
	if err != nil || !tCfg.NTPEnable || tCfg.NTPAddress != "pool.ntp.org" || tCfg.UpdatePeriod != 60 {
		t.Errorf("GetTimeConfig = %+v, err=%v", tCfg, err)
	}
	zm := cam.(ZoneDSTManager)
	zd, err := zm.GetZoneAndDST(ctx)
	if err != nil || zd.TimezoneIndex != 1140 || zd.DSTEnabled {
		t.Errorf("GetZoneAndDST = %+v, err=%v", zd, err)
	}
	if _, err := zm.SetZoneAndDST(ctx, ZoneAndDSTUpdate{TimezoneIndex: seetongIntPtr(8), DSTEnabled: seetongBoolPtr(true)}); err != nil {
		t.Fatalf("SetZoneAndDST: %v", err)
	}
	srv.mu.Lock()
	if !strings.Contains(srv.lastSet222, `TimeZone="1200"`) {
		t.Errorf("expected TimeZone=1200 in SET 222: %s", srv.lastSet222)
	}
	srv.mu.Unlock()

	// StorageManager (NO_LOCAL_STOARGE -> [] cleanly; Format -> ErrUnsupported)
	sm := cam.(StorageManager)
	disks, err := sm.GetStorageInfo(ctx)
	if err != nil || disks == nil || len(disks) != 0 {
		t.Errorf("GetStorageInfo = %#v, err=%v; want non-nil empty slice", disks, err)
	}
	if err := sm.FormatStorage(ctx, "sd0"); !errors.Is(err, ErrUnsupported) {
		t.Errorf("FormatStorage err = %v, want ErrUnsupported", err)
	}

	// PTZControl
	ptz := cam.(PTZControl)
	if err := ptz.PTZMove(ctx, 0, "Left", 4, true); err != nil {
		t.Fatalf("PTZMove Left: %v", err)
	}
	if err := ptz.PTZMove(ctx, 0, "GotoPreset", 12, true); err != nil {
		t.Fatalf("PTZMove GotoPreset: %v", err)
	}
	if err := ptz.PTZMove(ctx, 0, "InvalidMoveXYZ", 1, true); !errors.Is(err, ErrInvalidParam) {
		t.Errorf("invalid PTZ code err = %v, want ErrInvalidParam", err)
	}

	// HikAudioManager
	am := cam.(HikAudioManager)
	aud, err := am.GetHikAudio(ctx, 0)
	if err != nil || !aud.MainAudioEnabled || aud.MicVolume != 80 || aud.SpeakerVolume != 90 {
		t.Errorf("GetHikAudio = %+v, err=%v", aud, err)
	}
	if _, err := am.SetHikAudio(ctx, 0, HikAudioUpdate{MainAudioEnabled: seetongBoolPtr(false), MicVolume: seetongIntPtr(65)}); err != nil {
		t.Fatalf("SetHikAudio: %v", err)
	}

	// OSDConfigManager
	om := cam.(OSDConfigManager)
	osdCfg, err := om.GetOSDConfig(ctx, 0)
	if err != nil || osdCfg.ChannelName != "Bàn 01" || !osdCfg.ShowDateTime || !osdCfg.ShowWeek {
		t.Errorf("GetOSDConfig = %+v, err=%v", osdCfg, err)
	}
	if _, err := om.SetOSDConfig(ctx, 0, OSDConfigUpdate{ChannelName: seetongStrPtr("Sảnh Chính")}); err != nil {
		t.Fatalf("SetOSDConfig: %v", err)
	}

	// PrivacyMaskManager (native 2560x1440 / 800x448 pixel wire <-> canonical 704x576 PAL)
	pm := cam.(PrivacyMaskManager)
	mask, err := pm.GetPrivacyMask(ctx, 0)
	if err != nil || !mask.Enabled || len(mask.Zones) != 1 || mask.Zones[0].X != 100 || mask.Zones[0].Y != 100 || mask.Zones[0].W != 120 || mask.Zones[0].H != 90 {
		t.Errorf("GetPrivacyMask = %+v, err=%v", mask, err)
	}
	// Disable clears all 4 slots and reads back disabled/empty.
	maskOff, err := pm.SetPrivacyMask(ctx, 0, PrivacyMaskUpdate{Enabled: seetongBoolPtr(false)})
	if err != nil || maskOff.Enabled || len(maskOff.Zones) != 0 {
		t.Fatalf("SetPrivacyMask(false): %+v err=%v", maskOff, err)
	}
	// Passing non-empty Zones with Enabled=nil while currently disabled must auto-enable
	// (live Seetong firmware has no separate master Enable switch) and scale to 2560x1440 / 800x448!
	newZones := []PrivacyMaskZone{{X: 141, Y: 58, W: 211, H: 115}, {X: 422, Y: 346, W: 176, H: 115}}
	maskOn, err := pm.SetPrivacyMask(ctx, 0, PrivacyMaskUpdate{Zones: &newZones})
	if err != nil || !maskOn.Enabled || len(maskOn.Zones) != 2 ||
		maskOn.Zones[0] != newZones[0] || maskOn.Zones[1] != newZones[1] {
		t.Fatalf("SetPrivacyMask(Zones-only from disabled): %+v err=%v", maskOn, err)
	}
	srv.mu.Lock()
	lastMaskWire := srv.lastSet529
	srv.mu.Unlock()
	if !strings.Contains(lastMaskWire, `<MainStream Area1PosX="513" Area1PosY="145" Area1Width="767" Area1Height="288" Area2PosX="1535" Area2PosY="865" Area2Width="640" Area2Height="288" Area3PosX="0"`) ||
		!strings.Contains(lastMaskWire, `<SubStream Area1PosX="160" Area1PosY="45" Area1Width="240" Area1Height="90"`) {
		t.Fatalf("Seetong SET 529 wire scaling mismatch: %s", lastMaskWire)
	}
	// Explicit empty Zones clears all 4 slots cleanly.
	emptyZones := []PrivacyMaskZone{}
	maskClr, err := pm.SetPrivacyMask(ctx, 0, PrivacyMaskUpdate{Zones: &emptyZones})
	if err != nil || maskClr.Enabled || len(maskClr.Zones) != 0 {
		t.Fatalf("SetPrivacyMask(empty): %+v err=%v", maskClr, err)
	}

	// MotionManager (4x3 <-> 22x18 grid)
	mm := cam.(MotionManager)
	mot, err := mm.GetMotionConfig(ctx, 0)
	if err != nil || !mot.Enabled || len(mot.Grid) != 18 || len(mot.Grid[0]) != 22 {
		t.Errorf("GetMotionConfig = %+v, err=%v", mot, err)
	}
	if _, err := mm.SetMotionConfig(ctx, 0, MotionConfigUpdate{Enabled: seetongBoolPtr(true), Sensitivity: seetongIntPtr(4)}); err != nil {
		t.Fatalf("SetMotionConfig: %v", err)
	}

	// EzvizCloudManager (ZERO Passwd leakage!)
	cm := cam.(EzvizCloudManager)
	cloud, err := cm.GetEzvizCloud(ctx)
	if err != nil || !cloud.Enabled || cloud.Domain != "33292698" || cloud.CloudType != "seetong" || !cloud.HasVerifCode {
		t.Errorf("GetEzvizCloud = %+v, err=%v", cloud, err)
	}
	rawCloud, _ := json.Marshal(cloud)
	if strings.Contains(string(rawCloud), testFixtureP2PCred) {
		t.Fatalf("P2P secret leaked in EzvizCloudInfo JSON: %s", string(rawCloud))
	}
	if _, err := cm.SetEzvizCloud(ctx, EzvizCloudUpdate{Enabled: seetongBoolPtr(false)}); err != nil {
		t.Fatalf("SetEzvizCloud: %v", err)
	}

	// NetworkAdvancedManager
	nam := cam.(NetworkAdvancedManager)
	netAdv, err := nam.GetNetworkAdvanced(ctx)
	if err != nil || netAdv.HTTPPort != 80 || netAdv.RTSPPort != 554 || netAdv.SDKPort != 8091 || netAdv.MTU != 1470 {
		t.Errorf("GetNetworkAdvanced = %+v, err=%v", netAdv, err)
	}
	_, rebootRec, err := nam.SetNetworkAdvanced(ctx, NetworkAdvancedUpdate{RTSPPort: seetongIntPtr(8554), MTU: seetongIntPtr(1450)})
	if err != nil || !rebootRec {
		t.Errorf("SetNetworkAdvanced rebootRec=%v err=%v", rebootRec, err)
	}

	// CapabilitiesManager
	caps, err := cam.(CapabilitiesManager).GetDeviceCapabilities(ctx)
	if err != nil {
		t.Fatalf("GetDeviceCapabilities: %v", err)
	}
	if caps.Vendor != "seetong" || !caps.HasPrivacyMask || !caps.PTZSupported || caps.MaxPresets != 255 || len(caps.VideoCodecs) < 3 {
		t.Errorf("unexpected supported capability flags: %+v", caps)
	}
	if caps.SupportsRecordSchedule || caps.SupportsSecurity || caps.SupportsExceptions || caps.SupportsSMART {
		t.Errorf("expected unsupported flags to be false on Seetong IPC: %+v", caps)
	}

	// ChangePassword + Reboot
	if err := cam.ChangePassword(ctx, testSeetongUser, testFixtureUpdatedCred); err != nil {
		t.Fatalf("ChangePassword: %v", err)
	}
	if err := cam.(Rebooter).Reboot(ctx); err != nil {
		t.Fatalf("Reboot: %v", err)
	}
	srv.mu.Lock()
	if !srv.rebooted {
		t.Error("expected mock server reboot flag to be set")
	}
	srv.mu.Unlock()
}
