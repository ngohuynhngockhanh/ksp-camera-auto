package camera

import (
	"context"
	"errors"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/seetong"
)

type mockSeetongAIServer struct {
	ln    net.Listener
	model string

	mu          sync.Mutex
	totalConns  atomic.Int32
	activeConns atomic.Int32
	subscribes  atomic.Int32

	videoXML       string
	capsXML        string
	mediaCapXML    string
	versionXML     string
	lightXML       string
	perimXML       string
	vehPerimXML    string
	vehDetXML      string
	vehDetFlag     int
	humanDetXML    string
	lightAudioXML  string
	smartDetXML    string
	alarmAllXML    string
	lastSetCodes   []string
	lastSetPayload map[string]string
}

func newMockSeetongAIServer(t *testing.T, model string) *mockSeetongAIServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen mock seetong AI: %v", err)
	}
	s := &mockSeetongAIServer{
		ln:             ln,
		model:          model,
		lastSetPayload: make(map[string]string),
	}

	s.videoXML = `<Video><Encode><EncodeConfig Stream="1" Resolution="2560X1440" EncodeFormat="H265" BitRateControl="CBR" Initquant="40" BitRate="2048" FrameRate="20"/></Encode><Capture Brightness="128" Contrast="128" Saturation="128" Sharpness="128" PreventOverexposure="1"/></Video>`
	s.mediaCapXML = `<VideoCap EncodeFormat="H264,H265,H265+" MainBitRate="500-8000" SubBitRate="50-2000" CapListV2="2560X1440:7-20|448P:7-20"/><AudioCap EncodeType="G.711" SampleRate="8000" BitRate="64000" Channel="1"/>`

	if model == "TR38Y51" {
		s.versionXML = `<VersionInfo DeviceIdentify="TR38Y51-ONVIF-P2P" FileSystemVersion="V1.0.3.201"/>`
		s.capsXML = `<SystemConfig SystemConfigString="NO_LOCAL_STOARGE,no_record,wdr,LightAudioAlarmCtrl"/>`
		s.lightXML = "<LightConfig\r\nLightMode=\"2\"\r\nLightCtrl=\"0\"\r\nLightVal=\"80\">\r\n</LightConfig>"
		s.perimXML = `<SmartConfig>` +
			`<RegionDetection Enable="1" DetectionAttr="0" DetectionSens="25" DefDetectionSensRange="1,100" ShowAlarmCount="1" ShowAlarmLine="1" VideoResolution="1600*900" MaxCoordinateCapability="4" LineCoordinatesNum="4" LineCoordinates="[5,4],[1594,4],[1594,895],[5,895]," LightAlarmEnable="1" Lightduration="30" LightScheduleMode="1" LightAlarmPeriodNum="1" LightAlarmPeriod="[00:00:00-23:59:59]" EmailAlarmEnable="1" Emailduration="5" EmailScheduleMode="1" EmailAlarmPeriodNum="1" EmailAlarmPeriod="[00:00:00-23:59:59]" AudioAlarmEnable="1" AudioAlarmTimes="5" AudioScheduleMode="1" AudioAlarmPeriodNum="1" AudioAlarmPeriod="[00:00:00-23:59:59]" TrackEnable="0" DefTrackEnable="0"/>` +
			`<CrossBoundaryDetection Enable="0" DetectionAttr="0" DetectionSens="25" DefDetectionSensRange="1,100" ShowAlarmCount="1" ShowAlarmLine="1" VideoResolution="1600*900" MaxCoordinateCapability="2" LineCoordinatesNum="2" LineCoordinates="[800,4],[800,900]," LightAlarmEnable="1" Lightduration="30" LightScheduleMode="1" LightAlarmPeriodNum="1" LightAlarmPeriod="[00:00:00-23:59:59]" EmailAlarmEnable="0" Emailduration="0" EmailScheduleMode="0" EmailAlarmPeriodNum="0" EmailAlarmPeriod="" AudioAlarmEnable="1" AudioAlarmTimes="5" AudioScheduleMode="1" AudioAlarmPeriodNum="1" AudioAlarmPeriod="[00:00:00-23:59:59]" TrackEnable="0" DefTrackEnable="0"/>` +
			`</SmartConfig>`
		s.vehPerimXML = `<SmartConfig></SmartConfig>`
		s.vehDetFlag = -1
		s.humanDetXML = `<SmartConfig>` +
			`<HumanFormDetection Enable="1" ShowAlarmCount="1" DetectionSens="25" LightAlarmEnable="1" Lightduration="30" LightScheduleMode="1" LightAlarmPeriodNum="1" LightAlarmPeriod="[00:00:00-23:59:59]," AudioAlarmEnable="0" AudioAlarmTimes="5" AudioScheduleMode="1" AudioAlarmPeriodNum="1" AudioAlarmPeriod="[00:00:00-23:59:59]," AudioAlarmFileSize="128"/>` +
			`<HumanDetectAlarmPushTime OfflinePush="0" ScheduleMode="2" AlarmStartTime="00:00:00" AlarmEndTime="23:59:59" AlarmStartTime1="00:00:00" AlarmEndTime1="00:00:00" AlarmStartTime2="00:00:00" AlarmEndTime2="00:00:00" AlarmStartTime3="00:00:00" AlarmEndTime3="00:00:00"/>` +
			`</SmartConfig>`
		s.lightAudioXML = `<LightAudioAlarm LightAudioAlarmEnable="1"/>`
	} else {
		// TR38Y22 with literal malformed GET 1300 '>'
		s.versionXML = `<VersionInfo DeviceIdentify="TR38Y22-ONVIF-P2P" FileSystemVersion="V1.0.1.203"/>`
		s.capsXML = `<SystemConfig SystemConfigString="NO_LOCAL_STOARGE,no_record,double_light,LightAudioAlarmCtrl"/>`
		s.lightXML = "<LightConfig\r\nLightMode=\"2\"\r\nLightCtrl=\"0\"\r\nLightVal=\"100\">\r\nLightModeRange=\"0,1,2\">\r\n</LightConfig>"
		s.perimXML = `<SmartConfig>` +
			`<RegionDetection Enable="1" DetectionAttr="0" DetectionSens="25" DefDetectionSensRange="1,100" ShowAlarmCount="1" ShowAlarmLine="1" VideoResolution="1600*900" MaxCoordinateCapability="4" LineCoordinatesNum="4" LineCoordinates="[5,4],[1594,4],[1594,895],[5,895]," LightAlarmEnable="1" Lightduration="30" LightScheduleMode="1" LightAlarmPeriodNum="1" LightAlarmPeriod="[00:00:00-23:59:59]" EmailAlarmEnable="1" Emailduration="5" EmailScheduleMode="1" EmailAlarmPeriodNum="1" EmailAlarmPeriod="[00:00:00-23:59:59]" AudioAlarmEnable="1" AudioAlarmTimes="5" AudioScheduleMode="1" AudioAlarmPeriodNum="1" AudioAlarmPeriod="[00:00:00-23:59:59]"/>` +
			`<CrossBoundaryDetection Enable="0" DetectionAttr="0" DetectionSens="25" DefDetectionSensRange="1,100" ShowAlarmCount="1" ShowAlarmLine="1" VideoResolution="1600*900" MaxCoordinateCapability="2" LineCoordinatesNum="2" LineCoordinates="[800,4],[800,900]," LightAlarmEnable="1" Lightduration="30" LightScheduleMode="1" LightAlarmPeriodNum="1" LightAlarmPeriod="[00:00:00-23:59:59]" EmailAlarmEnable="0" Emailduration="0" EmailScheduleMode="0" EmailAlarmPeriodNum="0" EmailAlarmPeriod="" AudioAlarmEnable="1" AudioAlarmTimes="5" AudioScheduleMode="1" AudioAlarmPeriodNum="1" AudioAlarmPeriod="[00:00:00-23:59:59]"/>` +
			`</SmartConfig>`
		s.vehPerimXML = `<SmartConfig>` +
			`<VehicleRegion Enable="0" DetectionAttr="0" DetectionSens="25" ShowAlarmCount="0" ShowAlarmLine="0" VideoResolution="" MaxCoordinateCapability="4" LineCoordinatesNum="0" LineCoordinates="" LightAlarmEnable="0" Lightduration="5" LightScheduleMode="0" LightAlarmPeriodNum="0" LightAlarmPeriod="" EmailAlarmEnable="0" Emailduration="0" EmailScheduleMode="0" EmailAlarmPeriodNum="0" EmailAlarmPeriod="" AudioAlarmEnable="0" AudioAlarmTimes="5" AudioScheduleMode="0" AudioAlarmPeriodNum="0" AudioAlarmPeriod=""/>` +
			`<VehicleCrossBoundary Enable="0" DetectionAttr="0" DetectionSens="25" ShowAlarmCount="0" ShowAlarmLine="0" VideoResolution="" MaxCoordinateCapability="2" LineCoordinatesNum="0" LineCoordinates="" LightAlarmEnable="0" Lightduration="5" LightScheduleMode="0" LightAlarmPeriodNum="0" LightAlarmPeriod="" EmailAlarmEnable="0" Emailduration="0" EmailScheduleMode="0" EmailAlarmPeriodNum="0" EmailAlarmPeriod="" AudioAlarmEnable="0" AudioAlarmTimes="5" AudioScheduleMode="0" AudioAlarmPeriodNum="0" AudioAlarmPeriod=""/>` +
			`</SmartConfig>`
		s.vehDetFlag = 0
		s.vehDetXML = `<SmartConfig>` +
			`<VehicleDetection Enable="0" ShowAlarmCount="1" DetectionSens="25" LightAlarmEnable="0" Lightduration="5" LightScheduleMode="1" LightAlarmPeriodNum="1" LightAlarmPeriod="[00:00:00-23:59:59]," AudioAlarmEnable="0" AudioAlarmTimes="5" AudioScheduleMode="0" AudioAlarmPeriodNum="1" AudioAlarmPeriod="[00:00:00-23:59:59]," AudioAlarmFileSize="128"/>` +
			`<VehicleShapeAlarmPushTime OfflinePush="0" ScheduleMode="2" AlarmStartTime="00:00:00" AlarmEndTime="23:59:59" AlarmStartTime1="00:00:00" AlarmEndTime1="00:00:00" AlarmStartTime2="00:00:00" AlarmEndTime2="00:00:00" AlarmStartTime3="00:00:00" AlarmEndTime3="00:00:00"/>` +
			`</SmartConfig>`
		s.humanDetXML = `<SmartConfig>` +
			`<HumanFormDetection Enable="1" ShowAlarmCount="1" DetectionSens="22" LightAlarmEnable="0" Lightduration="5" LightScheduleMode="1" LightAlarmPeriodNum="1" LightAlarmPeriod="[00:00:00-23:59:59]," AudioAlarmEnable="0" AudioAlarmTimes="5" AudioScheduleMode="0" AudioAlarmPeriodNum="1" AudioAlarmPeriod="[00:00:00-23:59:59]," AudioAlarmFileSize="128"/>` +
			`<HumanDetectAlarmPushTime OfflinePush="0" ScheduleMode="2" AlarmStartTime="00:00:00" AlarmEndTime="23:59:59" AlarmStartTime1="00:00:00" AlarmEndTime1="00:00:00" AlarmStartTime2="00:00:00" AlarmEndTime2="00:00:00" AlarmStartTime3="00:00:00" AlarmEndTime3="00:00:00"/>` +
			`</SmartConfig>`
		s.lightAudioXML = `<LightAudioAlarm LightAudioAlarmEnable="0"/>`
	}

	s.smartDetXML = `<SmartDetection RegionDetectionEnable="1" CrossBoundaryDetectionEnable="0"/>`
	s.alarmAllXML = `<AlarmConfig>` +
		`<OFFLINE_MSG_PUSH Enable="1"/>` +
		`<IotDriveAway IotAlarmTime="60" IotAlarmLightEnable="1" IotAlarmSoundEnable="1"/>` +
		`<IotDefense DefenseSet="1"/>` +
		`<MotionDetectAlarm Enable="1" Sensitivity="60" BlockCount="262147" BlockConfig="111111111111"/>` +
		`</AlarmConfig>`

	go s.serve()
	t.Cleanup(func() { _ = ln.Close() })
	return s
}

func (s *mockSeetongAIServer) device() config.Device {
	addr := s.ln.Addr().(*net.TCPAddr)
	return config.Device{
		ID:       "seetong-ai-" + strings.ToLower(s.model),
		Name:     "Seetong " + s.model,
		Host:     addr.IP.String(),
		Port:     addr.Port,
		Vendor:   config.VendorSeetong,
		Username: testSeetongUser,
		Password: testFixtureCred,
	}
}

func (s *mockSeetongAIServer) serve() {
	for {
		c, err := s.ln.Accept()
		if err != nil {
			return
		}
		s.totalConns.Add(1)
		s.activeConns.Add(1)
		go s.handleConn(c)
	}
}

func (s *mockSeetongAIServer) handleConn(c net.Conn) {
	defer func() {
		_ = c.Close()
		s.activeConns.Add(-1)
	}()
	const sid = "SES-CAM-AI"
	for {
		raw, err := seetong.ReadFrame(c)
		if err != nil {
			return
		}
		env, err := seetong.DecodeEnvelope(raw)
		if err != nil {
			return
		}
		if env.Header.MsgType == seetong.MsgTypeHeartbeat {
			continue
		}
		if env.Header.MsgType == seetong.MsgTypeUserAuth {
			_ = seetong.WriteFrame(c, seetong.BuildEnvelope(seetong.MsgTypeUserAuth, seetong.CodeUserAuth, 0, 0, sid,
				`<USER_AUTH_RESPONSE Sessionid="`+sid+`" Group="Administrator"/>`))
			continue
		}

		body := ""
		flag := 0
		s.mu.Lock()
		switch env.Header.MsgType {
		case seetong.MsgTypeAlarm:
			if env.Header.MsgCode == seetong.CodeAlarmSubscribe {
				s.subscribes.Add(1)
				body = `<ALARM_SUBSCRIBE Result="0"/>`
			}
		case seetong.MsgTypeControl:
			switch env.Header.MsgCode {
			case seetong.CodeCtrlCapabilities:
				body = s.capsXML
			case seetong.CodeCtrlMediaCap:
				body = s.mediaCapXML
			case seetong.CodeCtrlVersionInfo:
				body = s.versionXML
			case seetong.CodeCtrlDeviceType:
				body = `<DeviceType IPC_Type="101" DevType="4"/>`
			default:
				flag = -1
			}
		case seetong.MsgTypeConfigGet:
			switch env.Header.MsgCode {
			case seetong.CodeGetVideo:
				body = s.videoXML
			case seetong.CodeGetLightConfig:
				body = s.lightXML
			case seetong.CodeGetSmartPerimeter:
				body = s.perimXML
			case seetong.CodeGetVehiclePerimeter:
				body = s.vehPerimXML
			case seetong.CodeGetVehicleDetect:
				flag = s.vehDetFlag
				body = s.vehDetXML
			case seetong.CodeGetHumanFormDetect:
				body = s.humanDetXML
			case seetong.CodeGetLightAudioAlarm:
				body = s.lightAudioXML
			case seetong.CodeGetSmartDetection:
				body = s.smartDetXML
			case seetong.CodeGetAlarmAll:
				body = s.alarmAllXML
			default:
				flag = -1
			}
		case seetong.MsgTypeConfigSet:
			in := string(env.Body.InnerXML)
			s.lastSetCodes = append(s.lastSetCodes, env.Header.MsgCode)
			s.lastSetPayload[env.Header.MsgCode] = in
			switch env.Header.MsgCode {
			case seetong.CodeSetLightConfig:
				s.lightXML = in
			case seetong.CodeSetSmartPerimeter:
				s.perimXML = in
			case seetong.CodeSetVehiclePerimeter:
				if s.model == "TR38Y51" {
					flag = -1
				} else {
					s.vehPerimXML = in
				}
			case seetong.CodeSetVehicleDetect:
				if s.model == "TR38Y51" {
					flag = -1
				} else {
					s.vehDetXML = in
				}
			case seetong.CodeSetHumanFormDetect:
				s.humanDetXML = in
			case seetong.CodeSetLightAudioAlarm:
				s.lightAudioXML = in
			case seetong.CodeSetSmartDetection:
				s.smartDetXML = in
			case seetong.CodeSetAlarmAll:
				s.alarmAllXML = in
			default:
				flag = -1
			}
		default:
			flag = -1
		}
		s.mu.Unlock()

		if err := seetong.WriteFrame(c, seetong.BuildEnvelope(env.Header.MsgType, env.Header.MsgCode, 0, flag, sid, body)); err != nil {
			return
		}
	}
}

func containsStr(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}

func TestSeetongTR38Y22VsTR38Y51CapabilitiesSMDAndDeterrence(t *testing.T) {
	ctx := context.Background()

	// === 1. TR38Y22 (Human + Vehicle + Light/Speaker, NO TrackEnable) ===
	srv22 := newMockSeetongAIServer(t, "TR38Y22")
	cam22, err := Open(ctx, srv22.device(), 5*time.Second)
	if err != nil {
		t.Fatalf("Open TR38Y22: %v", err)
	}
	defer cam22.Close()

	// Verify all 4 new interfaces are implemented.
	if _, ok := cam22.(SMDManager); !ok {
		t.Fatal("seetongCamera must implement SMDManager")
	}
	if _, ok := cam22.(DeterrenceManager); !ok {
		t.Fatal("seetongCamera must implement DeterrenceManager")
	}
	if _, ok := cam22.(ImouPTZExtrasManager); !ok {
		t.Fatal("seetongCamera must implement ImouPTZExtrasManager")
	}
	if _, ok := cam22.(AIConfig); !ok {
		t.Fatal("seetongCamera must implement AIConfig")
	}

	caps22, err := cam22.(CapabilitiesManager).GetDeviceCapabilities(ctx)
	if err != nil {
		t.Fatalf("TR38Y22 GetDeviceCapabilities: %v", err)
	}
	if !caps22.SupportsSMD || !caps22.SupportsDeterrenceLight || !caps22.SupportsDeterrenceSpeaker {
		t.Errorf("TR38Y22 expected SMD & Deterrence light/speaker true: %+v", caps22)
	}
	if caps22.SupportsImouSmartTrack {
		t.Errorf("TR38Y22 must report SupportsImouSmartTrack=false")
	}
	for _, ev := range []string{"MotionDetect", "HumanForm", "RegionDetection", "CrossBoundary", "VehicleDetect", "VehicleRegion", "VehicleCrossBoundary"} {
		if !containsStr(caps22.EventTypes, ev) {
			t.Errorf("TR38Y22 EventTypes missing %q: %v", ev, caps22.EventTypes)
		}
	}

	// SMD on TR38Y22: preserves exact sensitivity (22) when Low bucket unchanged, enables Vehicle!
	smd22, err := cam22.(SMDManager).GetSMD(ctx, 0)
	if err != nil || !smd22.Supported || !smd22.Human || smd22.Vehicle || smd22.Sensitivity != "Low" {
		t.Fatalf("TR38Y22 GetSMD = %+v, err=%v", smd22, err)
	}
	smd22, err = cam22.(SMDManager).SetSMD(ctx, 0, SMDConfigUpdate{
		Sensitivity: seetongStrPtr("Low"), // same bucket -> preserves exact 22
		Vehicle:     seetongBoolPtr(true),
	})
	if err != nil || !smd22.Vehicle || smd22.Sensitivity != "Low" {
		t.Fatalf("TR38Y22 SetSMD(Vehicle=true) = %+v, err=%v", smd22, err)
	}
	// Verify human sens remained 22 via GetAISetting
	hfData, _, err := cam22.(AIConfig).GetAISetting(ctx, 0, SeetongRuleHumanForm)
	if err != nil || hfData["sensitivity"] != 22 {
		t.Fatalf("expected exact DetectionSens=22 preserved, got %+v (err=%v)", hfData["sensitivity"], err)
	}
	// Now bump sensitivity to High -> writes 80
	smd22, err = cam22.(SMDManager).SetSMD(ctx, 0, SMDConfigUpdate{Sensitivity: seetongStrPtr("High")})
	if err != nil || smd22.Sensitivity != "High" {
		t.Fatalf("TR38Y22 SetSMD(High) = %+v, err=%v", smd22, err)
	}
	if _, err := cam22.(SMDManager).SetSMD(ctx, 0, SMDConfigUpdate{Sensitivity: seetongStrPtr("extreme")}); !errors.Is(err, ErrInvalidParam) {
		t.Errorf("want ErrInvalidParam for invalid SMD sensitivity, got %v", err)
	}

	// Deterrence on TR38Y22
	det22, err := cam22.(DeterrenceManager).GetDeterrence(ctx, 0)
	if err != nil || !det22.Supported || !det22.SupportedLight || !det22.SupportedSpeaker || det22.LightOn || det22.SpeakerOn {
		t.Fatalf("TR38Y22 GetDeterrence = %+v, err=%v", det22, err)
	}
	det22, err = cam22.(DeterrenceManager).TriggerDeterrence(ctx, 0, "white_light", true)
	if err != nil || !det22.LightOn {
		t.Fatalf("TR38Y22 TriggerDeterrence(white_light,true) = %+v, err=%v", det22, err)
	}
	det22, err = cam22.(DeterrenceManager).TriggerDeterrence(ctx, 0, "speaker", true)
	if err != nil || !det22.SpeakerOn {
		t.Fatalf("TR38Y22 TriggerDeterrence(speaker,true) = %+v, err=%v", det22, err)
	}
	if _, err := cam22.(DeterrenceManager).TriggerDeterrence(ctx, 0, "laser", true); !errors.Is(err, ErrInvalidParam) {
		t.Errorf("want ErrInvalidParam for invalid deterrence target, got %v", err)
	}

	// ImouPTZExtras on TR38Y22 -> TrackEnable unsupported
	ex22, err := cam22.(ImouPTZExtrasManager).GetImouPTZExtras(ctx, 0)
	if err != nil || ex22.SupportedSmartTrack || ex22.SupportedLensMask {
		t.Fatalf("TR38Y22 GetImouPTZExtras = %+v, err=%v", ex22, err)
	}
	if _, err := cam22.(ImouPTZExtrasManager).SetImouPTZExtras(ctx, 0, ImouPTZExtrasUpdate{SmartTrack: seetongBoolPtr(true)}); !errors.Is(err, ErrUnsupported) {
		t.Errorf("TR38Y22 SetImouPTZExtras(SmartTrack) = %v, want ErrUnsupported", err)
	}

	// === 2. TR38Y51 (Human only, NO Vehicle, HAS TrackEnable) ===
	srv51 := newMockSeetongAIServer(t, "TR38Y51")
	cam51, err := Open(ctx, srv51.device(), 5*time.Second)
	if err != nil {
		t.Fatalf("Open TR38Y51: %v", err)
	}
	defer cam51.Close()

	caps51, err := cam51.(CapabilitiesManager).GetDeviceCapabilities(ctx)
	if err != nil {
		t.Fatalf("TR38Y51 GetDeviceCapabilities: %v", err)
	}
	if !caps51.SupportsSMD || !caps51.SupportsDeterrenceLight || !caps51.SupportsDeterrenceSpeaker || !caps51.SupportsImouSmartTrack {
		t.Errorf("TR38Y51 expected SMD, Deterrence, and SmartTrack true: %+v", caps51)
	}
	if containsStr(caps51.EventTypes, "VehicleDetect") || containsStr(caps51.EventTypes, "VehicleRegion") {
		t.Errorf("TR38Y51 must NOT advertise Vehicle events: %v", caps51.EventTypes)
	}

	// TR38Y51 SMD rejects enabling Vehicle with ErrUnsupported
	if _, err := cam51.(SMDManager).SetSMD(ctx, 0, SMDConfigUpdate{Vehicle: seetongBoolPtr(true)}); !errors.Is(err, ErrUnsupported) {
		t.Errorf("TR38Y51 SetSMD(Vehicle=true) = %v, want ErrUnsupported", err)
	}

	// TR38Y51 SmartTrack toggles cleanly via 1402/1403
	ex51, err := cam51.(ImouPTZExtrasManager).GetImouPTZExtras(ctx, 0)
	if err != nil || !ex51.SupportedSmartTrack || ex51.SmartTrack {
		t.Fatalf("TR38Y51 GetImouPTZExtras = %+v, err=%v", ex51, err)
	}
	ex51, err = cam51.(ImouPTZExtrasManager).SetImouPTZExtras(ctx, 0, ImouPTZExtrasUpdate{SmartTrack: seetongBoolPtr(true)})
	if err != nil || !ex51.SmartTrack {
		t.Fatalf("TR38Y51 SetImouPTZExtras(true) = %+v, err=%v", ex51, err)
	}
}

func TestSeetongAIConfigRulesNormalizedCoordsAndSharedPoolReuse(t *testing.T) {
	ctx := context.Background()
	srv := newMockSeetongAIServer(t, "TR38Y22")
	dev := srv.device()

	// 1. Start a live EventBus-style shared alarm subscriber FIRST on DefaultSharedPool!
	subCtx, subCancel := context.WithCancel(ctx)
	defer subCancel()
	subDone := make(chan error, 1)
	go func() {
		subDone <- seetong.SubscribeAlarmsShared(subCtx, dev.Host, dev.Port, dev.Username, dev.Password, nil, func(ev seetong.AlarmEvent) {})
	}()

	deadline := time.Now().Add(2 * time.Second)
	for srv.subscribes.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if srv.subscribes.Load() != 1 {
		t.Fatalf("expected SubscribeAlarmsShared to subscribe once")
	}

	// 2. Open via camera.Open() — MUST transparently reuse the EXACT SAME :8091 socket!
	cam, err := Open(ctx, dev, 5*time.Second)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	ai := cam.(AIConfig)

	// GetChnSmart enumerates all 7 rules on TR38Y22
	chns, err := ai.GetChnSmart(ctx)
	if err != nil || len(chns) != 1 || len(chns[0].Abilities) != 7 {
		t.Fatalf("GetChnSmart TR38Y22 = %+v, err=%v", chns, err)
	}

	// RegionDetection: set normalized 0..1000 polygon -> stored as 1600x900 on wire!
	updated, err := ai.SetAISetting(ctx, 0, SeetongRuleRegionDetection, map[string]any{
		"enable":        true,
		"sensitivity":   70,
		"showAlarmLine": true,
		"points": []any{
			map[string]any{"x": 100, "y": 100},
			map[string]any{"x": 900, "y": 100},
			map[string]any{"x": 900, "y": 900},
			map[string]any{"x": 100, "y": 900},
		},
	})
	if err != nil {
		t.Fatalf("SetAISetting(region_detection): %v", err)
	}
	if updated["sensitivity"] != 70 {
		t.Errorf("updated sensitivity = %v, want 70", updated["sensitivity"])
	}
	srv.mu.Lock()
	wire1403 := srv.lastSetPayload[seetong.CodeSetSmartPerimeter]
	srv.mu.Unlock()
	if !strings.Contains(wire1403, `LineCoordinates="[160,90],[1440,90],[1440,810],[160,810],"`) {
		t.Errorf("expected 0..1000 -> 1600x900 scaled polygon on wire, got: %s", wire1403)
	}

	// CrossBoundary via friendly alias "LineCrossing"
	cbData, err := ai.SetAISetting(ctx, 0, "LineCrossing", map[string]any{
		"switch": true,
		"points": []any{
			map[string]any{"x": 500, "y": 0},
			map[string]any{"x": 500, "y": 1000},
		},
	})
	if err != nil || cbData["enable"] != true {
		t.Fatalf("SetAISetting(LineCrossing) = %+v, err=%v", cbData, err)
	}
	nativePts := cbData["nativePoints"].([]map[string]int)
	if len(nativePts) != 2 || nativePts[0]["x"] != 800 || nativePts[0]["y"] != 0 || nativePts[1]["x"] != 800 || nativePts[1]["y"] != 900 {
		t.Errorf("unexpected cross_boundary nativePoints: %+v", nativePts)
	}

	// Alarm Linkage RMW preserves coordinates & updates light/audio/email
	link, err := ai.SetAIAlarmLinkage(ctx, 0, SeetongRuleRegionDetection, map[string]any{
		"lightAlarmEnable": false,
		"lightDuration":    15,
		"audioAlarmTimes":  8,
		"emailAlarmEnable": false,
		"enable":           false, // MUST be ignored by SetAIAlarmLinkage filter!
	})
	if err != nil || link["lightAlarmEnable"] != false || link["lightDuration"] != 15 || link["audioAlarmTimes"] != 8 {
		t.Fatalf("SetAIAlarmLinkage = %+v, err=%v", link, err)
	}
	regAfter, _, err := ai.GetAISetting(ctx, 0, SeetongRuleRegionDetection)
	if err != nil || regAfter["enable"] != true {
		t.Fatalf("SetAIAlarmLinkage must not alter rule enable state: %+v", regAfter)
	}

	// IoT Defense rule (800/820 + 1492/1493)
	defData, err := ai.SetAISetting(ctx, 0, SeetongRuleIotDefense, map[string]any{
		"enable":                false,
		"driveAwayTime":         30,
		"lightAudioAlarmEnable": true,
	})
	if err != nil || defData["enable"] != false || defData["driveAwayTime"] != 30 || defData["lightAudioAlarmEnable"] != true {
		t.Fatalf("SetAISetting(iot_defense) = %+v, err=%v", defData, err)
	}

	// ConfigureEventPush returns ErrUnsupported cleanly
	if err := ai.ConfigureEventPush(ctx, true, "192.168.1.10", 2028, "/api/events/webhook/seetong"); !errors.Is(err, ErrUnsupported) {
		t.Errorf("ConfigureEventPush err = %v, want ErrUnsupported", err)
	}

	// Verify STRICTLY ONE TCP :8091 connection was used across BOTH SubscribeAlarmsShared AND camera.Open()!
	if got := srv.totalConns.Load(); got != 1 {
		t.Fatalf("expected camera.Open() to share single :8091 TCP session with SubscribeAlarmsShared, got %d conns", got)
	}

	// Closing cam keeps the subscriber's socket alive; cancelling subscriber closes it cleanly.
	_ = cam.Close()
	time.Sleep(20 * time.Millisecond)
	if srv.activeConns.Load() != 1 {
		t.Fatalf("expected socket to stay open while subscriber active, activeConns=%d", srv.activeConns.Load())
	}
	subCancel()
	<-subDone
	deadline = time.Now().Add(2 * time.Second)
	for srv.activeConns.Load() > 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if srv.activeConns.Load() != 0 {
		t.Fatalf("expected 0 active conns after both cam and subscriber closed, got %d", srv.activeConns.Load())
	}
}
