package seetong

import (
	"context"
	"errors"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestAlarmReportFlagLevelAbsTimeAndClearEdge(t *testing.T) {
	// 1. Live TR38Y22/TR38Y51 motion clear edge: Alarm_flag="0" MUST return IsActive()==false!
	clearXML := []byte(`<?xml version="1.0" encoding="GB2312"?>
<XML_TOPSEE>
  <MESSAGE_HEADER Msg_type="ALARM_REPORT_MESSAGE" Msg_code="CMD_REPORT_ALARM" Msg_channel="0" Msg_flag="0" Sessionid="S1"/>
  <MESSAGE_BODY>
    <ALARM_INFO Alarm_code="14" Alarm_flag="0" Alarm_level="1" Alarm_data="motion detect" Alarm_absTime="1796695805"/>
    <ALARM_TIME Year="2026" Month="12" Day="8" Hour="2" Minute="10" Second="5"/>
  </MESSAGE_BODY>
</XML_TOPSEE>`)
	rep, err := ParseAlarmReport(clearXML)
	if err != nil {
		t.Fatalf("ParseAlarmReport clear: %v", err)
	}
	if !rep.IsMotion() {
		t.Errorf("expected IsMotion()=true, got false")
	}
	if rep.IsActive() {
		t.Errorf("expected IsActive()=false on Alarm_flag=\"0\", got true")
	}
	if rep.State != "end" || rep.NormalizedState() != "end" {
		t.Errorf("State = %q / %q, want end", rep.State, rep.NormalizedState())
	}
	if rep.AlarmFlag != "0" || rep.AlarmLevel != "1" || rep.AlarmAbsTime != "1796695805" {
		t.Errorf("unexpected fields: flag=%q level=%q absTime=%q", rep.AlarmFlag, rep.AlarmLevel, rep.AlarmAbsTime)
	}
	if rep.AlarmTime != "2026-12-08 02:10:05" || rep.Timestamp != "2026-12-08 02:10:05" {
		t.Errorf("AlarmTime/Timestamp = %q / %q", rep.AlarmTime, rep.Timestamp)
	}
	if rep.CanonicalEventType() != "motion" {
		t.Errorf("CanonicalEventType = %q, want motion", rep.CanonicalEventType())
	}

	// 2. Motion active edge: Alarm_flag="1" -> IsActive()==true, State=="start"
	startXML := []byte(`<ALARM_INFO Alarm_code="14" Alarm_flag="1" Alarm_level="2" Alarm_data="motion detect" Alarm_absTime="2026-12-08 02:10:01"/><ALARM_TIME Time="2026-12-08 02:10:01"/>`)
	rep2, err := ParseAlarmReport(startXML)
	if err != nil {
		t.Fatalf("ParseAlarmReport start: %v", err)
	}
	if !rep2.IsActive() || rep2.State != "start" || rep2.AlarmLevel != "2" {
		t.Errorf("unexpected active motion report: %+v", rep2)
	}

	// 3. HumanFormAlarmOn vs HumanFormAlarmOff (code 40)
	humanOn, err := ParseAlarmReport([]byte(`<ALARM_INFO Alarm_code="40" Alarm_flag="1" Alarm_data="HumanFormAlarmOn"/>`))
	if err != nil || !humanOn.IsHumanForm() || !humanOn.IsActive() || humanOn.CanonicalEventType() != "human" {
		t.Errorf("humanOn = %+v, err=%v", humanOn, err)
	}
	humanOff, err := ParseAlarmReport([]byte(`<ALARM_INFO Alarm_code="40" Alarm_flag="1" Alarm_data="HumanFormAlarmOff"/>`))
	if err != nil || !humanOff.IsHumanForm() || humanOff.IsActive() || humanOff.State != "end" {
		t.Errorf("humanOff must be inactive even if Alarm_flag=\"1\": %+v, err=%v", humanOff, err)
	}

	// 4. Perimeter intrusion, cross-boundary tripwire, vehicle classification
	for _, tc := range []struct {
		data string
		want string
	}{
		{"RegionDetectionAlarmOn", "intrusion"},
		{"CrossBoundaryAlarmOn", "line_cross"},
		{"VehicleDetectAlarmOn", "vehicle"},
	} {
		r, err := ParseAlarmReport([]byte(`<ALARM_INFO Alarm_code="41" Alarm_flag="1" Alarm_data="` + tc.data + `"/>`))
		if err != nil {
			t.Fatalf("ParseAlarmReport(%s): %v", tc.data, err)
		}
		if got := r.CanonicalEventType(); got != tc.want {
			t.Errorf("CanonicalEventType(%s) = %q, want %q", tc.data, got, tc.want)
		}
	}
}

func TestSanitizeMalformedTR38Y22LightConfigXML(t *testing.T) {
	// Literal live TR38Y22 GET 1300 response with stray '>' before LightModeRange=
	raw := []byte("<LightConfig\r\nLightMode=\"2\"\r\nLightCtrl=\"0\"\r\nLightVal=\"100\">\r\nLightModeRange=\"0,1,2\">\r\n</LightConfig>")
	sanitized := SanitizeLightConfigXML(raw)

	nodes, err := parseXMLFragment(sanitized)
	if err != nil {
		t.Fatalf("parseXMLFragment after sanitize failed: %v (xml=%s)", err, string(sanitized))
	}
	el := findElem(nodes, "LightConfig")
	if el == nil {
		t.Fatalf("missing <LightConfig>")
	}
	cfg := parseLightControlElem(el)
	if cfg.LightMode != 2 || cfg.LightCtrl || cfg.LightVal != 100 || cfg.RawModeRange != "0,1,2" || len(cfg.LightModeRange) != 3 {
		t.Fatalf("unexpected parsed LightControlConfig: %+v", cfg)
	}

	// Clean TR38Y51 response passes untouched.
	raw51 := []byte("<LightConfig\r\nLightMode=\"2\"\r\nLightCtrl=\"1\"\r\nLightVal=\"80\">\r\n</LightConfig>")
	nodes51, err := parseXMLFragment(SanitizeLightConfigXML(raw51))
	if err != nil {
		t.Fatalf("TR38Y51 parseXMLFragment: %v", err)
	}
	cfg51 := parseLightControlElem(findElem(nodes51, "LightConfig"))
	if cfg51.LightMode != 2 || !cfg51.LightCtrl || cfg51.LightVal != 80 || len(cfg51.LightModeRange) != 0 {
		t.Fatalf("unexpected TR38Y51 LightControlConfig: %+v", cfg51)
	}
}

func TestSmartCoordinatesAndPeriods(t *testing.T) {
	pts := ParseLineCoordinates("[5,4],[1594,4],[1594,895],[5,895],")
	if len(pts) != 4 || pts[0] != (SmartPoint{5, 4}) || pts[2] != (SmartPoint{1594, 895}) {
		t.Fatalf("ParseLineCoordinates = %+v", pts)
	}
	if wire := FormatLineCoordinates(pts); wire != "[5,4],[1594,4],[1594,895],[5,895]," {
		t.Fatalf("FormatLineCoordinates = %q", wire)
	}

	// Out-of-bounds clamping to [0..1600]x[0..900]
	clamped := ParseLineCoordinates("[-20,1200],[2500,-5]")
	if len(clamped) != 2 || clamped[0] != (SmartPoint{0, 900}) || clamped[1] != (SmartPoint{1600, 0}) {
		t.Fatalf("clamped = %+v", clamped)
	}
	if wire := FormatLineCoordinates([]SmartPoint{{-10, 9999}, {1700, -1}}); wire != "[0,900],[1600,0]," {
		t.Fatalf("clamped wire = %q", wire)
	}

	// Normalized 0..1000 <-> 1600x900 round-trip
	nx, ny := NormalizeSmartPoint(SmartPoint{800, 450})
	if nx != 500 || ny != 500 {
		t.Fatalf("NormalizeSmartPoint(800,450) = (%d,%d), want (500,500)", nx, ny)
	}
	if back := DenormalizeSmartPoint(500, 500); back != (SmartPoint{800, 450}) {
		t.Fatalf("DenormalizeSmartPoint(500,500) = %+v, want {800 450}", back)
	}

	// Period list with and without trailing comma
	p1 := ParsePeriodList("[00:00:00-23:59:59],")
	if len(p1) != 1 || p1[0] != "00:00:00-23:59:59" {
		t.Fatalf("ParsePeriodList = %v", p1)
	}
	if s := FormatPeriodList(p1, true); s != "[00:00:00-23:59:59]," {
		t.Fatalf("FormatPeriodList trailing=true = %q", s)
	}
	if s := FormatPeriodList(p1, false); s != "[00:00:00-23:59:59]" {
		t.Fatalf("FormatPeriodList trailing=false = %q", s)
	}
}

type mockSmartServer struct {
	ln    net.Listener
	model string

	mu sync.Mutex

	lightXML     string
	perimXML     string
	vehPerimXML  string
	vehDetXML    string
	vehDetFlag   int
	humanDetXML  string
	lightAudioXL string
	smartDetXML  string
	alarmAllXML  string

	lastSet map[string]string
}

func newMockSmartServer(t *testing.T, model string) *mockSmartServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	s := &mockSmartServer{
		ln:      ln,
		model:   model,
		lastSet: make(map[string]string),
	}

	if model == "TR38Y51" {
		s.lightXML = "<LightConfig\r\nLightMode=\"2\"\r\nLightCtrl=\"0\"\r\nLightVal=\"80\">\r\n</LightConfig>"
		s.perimXML = `<SmartConfig>` +
			`<RegionDetection Enable="1" DetectionAttr="0" DetectionSens="25" DefDetectionSensRange="1,100" ShowAlarmCount="1" ShowAlarmLine="1" VideoResolution="1600*900" MaxCoordinateCapability="4" LineCoordinatesNum="4" LineCoordinates="[5,4],[1594,4],[1594,895],[5,895]," LightAlarmEnable="1" Lightduration="30" LightScheduleMode="1" LightAlarmPeriodNum="1" LightAlarmPeriod="[00:00:00-23:59:59]" EmailAlarmEnable="1" Emailduration="5" EmailScheduleMode="1" EmailAlarmPeriodNum="1" EmailAlarmPeriod="[00:00:00-23:59:59]" AudioAlarmEnable="1" AudioAlarmTimes="5" AudioScheduleMode="1" AudioAlarmPeriodNum="1" AudioAlarmPeriod="[00:00:00-23:59:59]" TrackEnable="0" DefTrackEnable="0" DefEnable="1" DefDetectionSens="25"/>` +
			`<CrossBoundaryDetection Enable="0" DetectionAttr="0" DetectionSens="25" DefDetectionSensRange="1,100" ShowAlarmCount="1" ShowAlarmLine="1" VideoResolution="1600*900" MaxCoordinateCapability="2" LineCoordinatesNum="2" LineCoordinates="[800,4],[800,900]," LightAlarmEnable="1" Lightduration="30" LightScheduleMode="1" LightAlarmPeriodNum="1" LightAlarmPeriod="[00:00:00-23:59:59]" EmailAlarmEnable="0" Emailduration="0" EmailScheduleMode="0" EmailAlarmPeriodNum="0" EmailAlarmPeriod="" AudioAlarmEnable="1" AudioAlarmTimes="5" AudioScheduleMode="1" AudioAlarmPeriodNum="1" AudioAlarmPeriod="[00:00:00-23:59:59]" TrackEnable="0" DefTrackEnable="0" DefEnable="1"/>` +
			`</SmartConfig>`
		s.vehPerimXML = `<SmartConfig></SmartConfig>`
		s.vehDetFlag = -1
		s.humanDetXML = `<SmartConfig>` +
			`<HumanFormDetection Enable="1" ShowAlarmCount="1" DetectionSens="25" DefDetectionSensRange="1,100" LightAlarmEnable="1" Lightduration="30" DefLightdurationRange="1,60" LightScheduleMode="1" LightAlarmPeriodNum="1" LightAlarmPeriod="[00:00:00-23:59:59]," AudioAlarmEnable="0" AudioAlarmTimes="5" DefAudioAlarmTimesRange="1,10" AudioScheduleMode="1" AudioAlarmPeriodNum="1" AudioAlarmPeriod="[00:00:00-23:59:59]," AudioAlarmFileSize="128"/>` +
			`<HumanDetectAlarmPushTime OfflinePush="0" ScheduleMode="2" AlarmStartTime="00:00:00" AlarmEndTime="23:59:59" AlarmStartTime1="00:00:00" AlarmEndTime1="00:00:00" AlarmStartTime2="00:00:00" AlarmEndTime2="00:00:00" AlarmStartTime3="00:00:00" AlarmEndTime3="00:00:00"/>` +
			`</SmartConfig>`
		s.lightAudioXL = `<LightAudioAlarm LightAudioAlarmEnable="1"/>`
	} else {
		// TR38Y22 with literal malformed GET 1300 '>'
		s.lightXML = "<LightConfig\r\nLightMode=\"2\"\r\nLightCtrl=\"0\"\r\nLightVal=\"100\">\r\nLightModeRange=\"0,1,2\">\r\n</LightConfig>"
		s.perimXML = `<SmartConfig>` +
			`<RegionDetection Enable="1" DetectionAttr="0" DetectionSens="25" DefDetectionSensRange="1,100" ShowAlarmCount="1" ShowAlarmLine="1" VideoResolution="1600*900" MaxCoordinateCapability="4" LineCoordinatesNum="4" LineCoordinates="[5,4],[1594,4],[1594,895],[5,895]," LightAlarmEnable="1" Lightduration="30" LightScheduleMode="1" LightAlarmPeriodNum="1" LightAlarmPeriod="[00:00:00-23:59:59]" EmailAlarmEnable="1" Emailduration="5" EmailScheduleMode="1" EmailAlarmPeriodNum="1" EmailAlarmPeriod="[00:00:00-23:59:59]" AudioAlarmEnable="1" AudioAlarmTimes="5" AudioScheduleMode="1" AudioAlarmPeriodNum="1" AudioAlarmPeriod="[00:00:00-23:59:59]" DefEnable="1" DefDetectionSens="25" VendorKeep="stay"/>` +
			`<CrossBoundaryDetection Enable="0" DetectionAttr="0" DetectionSens="25" DefDetectionSensRange="1,100" ShowAlarmCount="1" ShowAlarmLine="1" VideoResolution="1600*900" MaxCoordinateCapability="2" LineCoordinatesNum="2" LineCoordinates="[800,4],[800,900]," LightAlarmEnable="1" Lightduration="30" LightScheduleMode="1" LightAlarmPeriodNum="1" LightAlarmPeriod="[00:00:00-23:59:59]" EmailAlarmEnable="0" Emailduration="0" EmailScheduleMode="0" EmailAlarmPeriodNum="0" EmailAlarmPeriod="" AudioAlarmEnable="1" AudioAlarmTimes="5" AudioScheduleMode="1" AudioAlarmPeriodNum="1" AudioAlarmPeriod="[00:00:00-23:59:59]" DefEnable="1"/>` +
			`</SmartConfig>`
		s.vehPerimXML = `<SmartConfig>` +
			`<VehicleRegion Enable="0" DetectionAttr="0" DetectionSens="25" DefDetectionSensRange="1,100" ShowAlarmCount="0" ShowAlarmLine="0" VideoResolution="" MaxCoordinateCapability="4" LineCoordinatesNum="0" LineCoordinates="" LightAlarmEnable="0" Lightduration="5" LightScheduleMode="0" LightAlarmPeriodNum="0" LightAlarmPeriod="" EmailAlarmEnable="0" Emailduration="0" EmailScheduleMode="0" EmailAlarmPeriodNum="0" EmailAlarmPeriod="" AudioAlarmEnable="0" AudioAlarmTimes="5" AudioScheduleMode="0" AudioAlarmPeriodNum="0" AudioAlarmPeriod="" DefEnable="1"/>` +
			`<VehicleCrossBoundary Enable="0" DetectionAttr="0" DetectionSens="25" DefDetectionSensRange="1,100" ShowAlarmCount="0" ShowAlarmLine="0" VideoResolution="" MaxCoordinateCapability="2" LineCoordinatesNum="0" LineCoordinates="" LightAlarmEnable="0" Lightduration="5" LightScheduleMode="0" LightAlarmPeriodNum="0" LightAlarmPeriod="" EmailAlarmEnable="0" Emailduration="0" EmailScheduleMode="0" EmailAlarmPeriodNum="0" EmailAlarmPeriod="" AudioAlarmEnable="0" AudioAlarmTimes="5" AudioScheduleMode="0" AudioAlarmPeriodNum="0" AudioAlarmPeriod="" DefEnable="1"/>` +
			`</SmartConfig>`
		s.vehDetFlag = 0
		s.vehDetXML = `<SmartConfig>` +
			`<VehicleDetection Enable="0" ShowAlarmCount="1" DetectionSens="25" DefDetectionSensRange="1,100" LightAlarmEnable="0" Lightduration="5" DefLightdurationRange="1,60" LightScheduleMode="1" LightAlarmPeriodNum="1" LightAlarmPeriod="[00:00:00-23:59:59]," AudioAlarmEnable="0" AudioAlarmTimes="5" DefAudioAlarmTimesRange="1,10" AudioScheduleMode="0" AudioAlarmPeriodNum="1" AudioAlarmPeriod="[00:00:00-23:59:59]," AudioAlarmFileSize="128" DefEnable="1" DefDetectionSens="25"/>` +
			`<VehicleShapeAlarmPushTime OfflinePush="0" ScheduleMode="2" AlarmStartTime="00:00:00" AlarmEndTime="23:59:59" AlarmStartTime1="00:00:00" AlarmEndTime1="00:00:00" AlarmStartTime2="00:00:00" AlarmEndTime2="00:00:00" AlarmStartTime3="00:00:00" AlarmEndTime3="00:00:00"/>` +
			`</SmartConfig>`
		s.humanDetXML = `<SmartConfig>` +
			`<HumanFormDetection Enable="1" ShowAlarmCount="1" DetectionSens="25" DefDetectionSensRange="1,100" LightAlarmEnable="0" Lightduration="5" DefLightdurationRange="1,60" LightScheduleMode="1" LightAlarmPeriodNum="1" LightAlarmPeriod="[00:00:00-23:59:59]," AudioAlarmEnable="0" AudioAlarmTimes="5" DefAudioAlarmTimesRange="1,10" AudioScheduleMode="0" AudioAlarmPeriodNum="1" AudioAlarmPeriod="[00:00:00-23:59:59]," AudioAlarmFileSize="128" DefEnable="1" DefDetectionSens="25" VendorAttr="keepme"/>` +
			`<HumanDetectAlarmPushTime OfflinePush="0" ScheduleMode="2" AlarmStartTime="00:00:00" AlarmEndTime="23:59:59" AlarmStartTime1="00:00:00" AlarmEndTime1="00:00:00" AlarmStartTime2="00:00:00" AlarmEndTime2="00:00:00" AlarmStartTime3="00:00:00" AlarmEndTime3="00:00:00"/>` +
			`</SmartConfig>`
		s.lightAudioXL = `<LightAudioAlarm LightAudioAlarmEnable="0"/>`
	}

	s.smartDetXML = `<SmartDetection RegionDetectionEnable="1" CrossBoundaryDetectionEnable="0"/>`
	s.alarmAllXML = `<AlarmConfig>` +
		`<OFFLINE_MSG_PUSH Enable="1"/>` +
		`<IotDriveAway IotAlarmTime="60" IotAlarmLightEnable="1" IotAlarmSoundEnable="1"/>` +
		`<IotDefense DefenseSet="1"/>` +
		`<MotionDetectAlarm Enable="1" Sensitivity="80" BlockCount="262147" BlockConfig="111111111111"><EnableTimeList><Workday Day="7"/></EnableTimeList></MotionDetectAlarm>` +
		`<EmailConfig SMTPServer="mail.example.invalid" Port="25"/>` +
		`</AlarmConfig>`

	go s.serve()
	t.Cleanup(func() { _ = ln.Close() })
	return s
}

func (s *mockSmartServer) serve() {
	for {
		c, err := s.ln.Accept()
		if err != nil {
			return
		}
		go s.handleConn(c)
	}
}

func (s *mockSmartServer) handleConn(c net.Conn) {
	defer c.Close()
	const sid = "SES-SMART-TEST"
	for {
		raw, err := ReadFrame(c)
		if err != nil {
			return
		}
		env, err := DecodeEnvelope(raw)
		if err != nil {
			return
		}
		if env.Header.MsgType == MsgTypeUserAuth {
			_ = WriteFrame(c, BuildEnvelope(MsgTypeUserAuth, CodeUserAuth, 0, 0, sid,
				`<USER_AUTH_RESPONSE Sessionid="`+sid+`" Group="Administrator"/>`))
			continue
		}

		body := ""
		flag := 0
		s.mu.Lock()
		switch env.Header.MsgType {
		case MsgTypeConfigGet:
			switch env.Header.MsgCode {
			case CodeGetLightConfig:
				body = s.lightXML
			case CodeGetSmartPerimeter:
				body = s.perimXML
			case CodeGetVehiclePerimeter:
				body = s.vehPerimXML
			case CodeGetVehicleDetect:
				flag = s.vehDetFlag
				body = s.vehDetXML
			case CodeGetHumanFormDetect:
				body = s.humanDetXML
			case CodeGetLightAudioAlarm:
				body = s.lightAudioXL
			case CodeGetSmartDetection:
				body = s.smartDetXML
			case CodeGetAlarmAll:
				body = s.alarmAllXML
			default:
				flag = -1
			}
		case MsgTypeConfigSet:
			in := string(env.Body.InnerXML)
			switch env.Header.MsgCode {
			case CodeSetLightConfig:
				s.lastSet[CodeSetLightConfig] = in
				s.lightXML = in
			case CodeSetSmartPerimeter:
				s.lastSet[CodeSetSmartPerimeter] = in
				s.perimXML = in
			case CodeSetVehiclePerimeter:
				if s.model == "TR38Y51" {
					flag = -1
				} else {
					s.lastSet[CodeSetVehiclePerimeter] = in
					s.vehPerimXML = in
				}
			case CodeSetVehicleDetect:
				if s.model == "TR38Y51" {
					flag = -1
				} else {
					s.lastSet[CodeSetVehicleDetect] = in
					s.vehDetXML = in
				}
			case CodeSetHumanFormDetect:
				s.lastSet[CodeSetHumanFormDetect] = in
				s.humanDetXML = in
			case CodeSetLightAudioAlarm:
				s.lastSet[CodeSetLightAudioAlarm] = in
				s.lightAudioXL = in
			case CodeSetSmartDetection:
				s.lastSet[CodeSetSmartDetection] = in
				s.smartDetXML = in
			case CodeSetAlarmAll:
				s.lastSet[CodeSetAlarmAll] = in
				s.alarmAllXML = in
			default:
				// Explicitly reject unverified 1418/1416-on-vehicle just like real hardware!
				flag = -1
			}
		default:
			flag = -1
		}
		s.mu.Unlock()

		if err := WriteFrame(c, BuildEnvelope(env.Header.MsgType, env.Header.MsgCode, 0, flag, sid, body)); err != nil {
			return
		}
	}
}

func TestSmartAIAndDeterrenceLosslessRMWTR38Y22AndTR38Y51(t *testing.T) {
	ctx := context.Background()

	// --- TR38Y22 ---
	srv22 := newMockSmartServer(t, "TR38Y22")
	addr22 := srv22.ln.Addr().(*net.TCPAddr)
	pool := NewSharedPool()
	defer pool.Close()

	c22 := pool.NewClient(addr22.IP.String(), addr22.Port, sampleUser, sampleCred, 5*time.Second)
	defer c22.Close()

	// 1. LightConfig 1300/1301 (malformed '>' sanitized, clean XML written back)
	lc, err := c22.GetLightConfig(ctx)
	if err != nil {
		t.Fatalf("TR38Y22 GetLightConfig: %v", err)
	}
	if lc.LightMode != 2 || lc.LightCtrl || lc.LightVal != 100 || len(lc.LightModeRange) != 3 {
		t.Fatalf("TR38Y22 LightConfig = %+v", lc)
	}
	lc2, err := c22.SetLightConfig(ctx, LightControlUpdate{LightCtrl: boolPtr(true), LightVal: intPtr(75)})
	if err != nil || !lc2.LightCtrl || lc2.LightVal != 75 || lc2.RawModeRange != "0,1,2" {
		t.Fatalf("TR38Y22 SetLightConfig = %+v, err=%v", lc2, err)
	}
	srv22.mu.Lock()
	wire1301 := srv22.lastSet[CodeSetLightConfig]
	srv22.mu.Unlock()
	if !strings.Contains(wire1301, `LightModeRange="0,1,2"`) || strings.Contains(wire1301, `> LightModeRange`) {
		t.Errorf("SET 1301 wire XML unexpected: %s", wire1301)
	}

	// 2. HumanFormDetection 1417 -> SET 1416 (verified GET-1!), lossless RMW preserving Def* + VendorAttr
	hf, err := c22.SetHumanFormDetection(ctx, SmartObjectDetectUpdate{
		DetectionSens:    intPtr(68),
		LightAlarmEnable: boolPtr(true),
		LightDuration:    intPtr(20),
		AudioAlarmEnable: boolPtr(true),
		AudioAlarmTimes:  intPtr(3),
		OfflinePush:      boolPtr(true),
	})
	if err != nil {
		t.Fatalf("TR38Y22 SetHumanFormDetection: %v", err)
	}
	if hf.DetectionSens != 68 || !hf.LightAlarmEnable || hf.LightDuration != 20 || !hf.AudioAlarmEnable || hf.AudioAlarmTimes != 3 || !hf.PushTime.OfflinePush {
		t.Fatalf("unexpected hf after RMW: %+v", hf)
	}
	srv22.mu.Lock()
	wire1416 := srv22.lastSet[CodeSetHumanFormDetect]
	srv22.mu.Unlock()
	if !strings.Contains(wire1416, `VendorAttr="keepme"`) || !strings.Contains(wire1416, `DefDetectionSens="25"`) {
		t.Errorf("SET 1416 lost unknown/Def attributes: %s", wire1416)
	}

	// 3. VehicleDetection 1415 -> SET 1414 (verified GET-1!) on TR38Y22
	vd, err := c22.SetVehicleDetection(ctx, SmartObjectDetectUpdate{Enable: boolPtr(true), DetectionSens: intPtr(55)})
	if err != nil || !vd.Enable || vd.DetectionSens != 55 {
		t.Fatalf("TR38Y22 SetVehicleDetection = %+v, err=%v", vd, err)
	}

	// 4. SmartPerimeter 1402 -> SET 1403 with 1600x900 polygon + tripwire clamping & lossless RMW
	poly := []SmartPoint{{-10, 10}, {1700, 10}, {1500, 950}, {100, 800}}
	line := []SmartPoint{{400, 0}, {1200, 900}}
	sp, err := c22.SetSmartPerimeter(ctx, SmartPerimeterUpdate{
		Region:        &PerimeterRuleUpdate{DetectionSens: intPtr(45), Points: &poly},
		CrossBoundary: &PerimeterRuleUpdate{Enable: boolPtr(true), Points: &line},
	})
	if err != nil {
		t.Fatalf("TR38Y22 SetSmartPerimeter: %v", err)
	}
	if sp.Region.DetectionSens != 45 || len(sp.Region.Points) != 4 || sp.Region.Points[0] != (SmartPoint{0, 10}) || sp.Region.Points[1] != (SmartPoint{1600, 10}) || sp.Region.Points[2] != (SmartPoint{1500, 900}) {
		t.Fatalf("unexpected region after RMW: %+v", sp.Region)
	}
	if !sp.CrossBoundary.Enable || len(sp.CrossBoundary.Points) != 2 || sp.CrossBoundary.Points[0] != (SmartPoint{400, 0}) {
		t.Fatalf("unexpected crossBoundary after RMW: %+v", sp.CrossBoundary)
	}
	srv22.mu.Lock()
	wire1403 := srv22.lastSet[CodeSetSmartPerimeter]
	srv22.mu.Unlock()
	if !strings.Contains(wire1403, `VendorKeep="stay"`) || !strings.Contains(wire1403, `LineCoordinates="[0,10],[1600,10],[1500,900],[100,800],"`) {
		t.Errorf("SET 1403 wire XML unexpected: %s", wire1403)
	}

	// 5. VehiclePerimeter 1412 -> SET 1413 on TR38Y22
	vp, err := c22.SetVehiclePerimeter(ctx, SmartPerimeterUpdate{
		Region: &PerimeterRuleUpdate{Enable: boolPtr(true), DetectionSens: intPtr(60), Points: &poly},
	})
	if err != nil || !vp.Region.Enable || vp.Region.DetectionSens != 60 {
		t.Fatalf("TR38Y22 SetVehiclePerimeter = %+v, err=%v", vp, err)
	}

	// 6. LightAudioAlarm 1492/1493 + SmartDetection 1498/1499 + AlarmConfig 800/820
	la, err := c22.SetLightAudioAlarm(ctx, true)
	if err != nil || !la.Enable {
		t.Fatalf("SetLightAudioAlarm: %+v, err=%v", la, err)
	}
	sd, err := c22.SetSmartDetection(ctx, boolPtr(true), boolPtr(true))
	if err != nil || !sd.RegionDetectionEnable || !sd.CrossBoundaryDetectionEnable {
		t.Fatalf("SetSmartDetection: %+v, err=%v", sd, err)
	}
	ac, err := c22.SetAlarmConfig(ctx, AlarmGlobalUpdate{IotDefense: boolPtr(false), DriveAwayTime: intPtr(45), DriveAwaySound: boolPtr(false)})
	if err != nil || ac.IotDefense || ac.IotDriveAway.AlarmTime != 45 || ac.IotDriveAway.SoundEnable || !ac.IotDriveAway.LightEnable {
		t.Fatalf("SetAlarmConfig: %+v, err=%v", ac, err)
	}
	srv22.mu.Lock()
	wire820 := srv22.lastSet[CodeSetAlarmAll]
	srv22.mu.Unlock()
	if !strings.Contains(wire820, `<MotionDetectAlarm`) || !strings.Contains(wire820, `<EmailConfig`) {
		t.Errorf("SET 820 must preserve sibling MotionDetectAlarm and EmailConfig: %s", wire820)
	}

	// --- TR38Y51 ---
	srv51 := newMockSmartServer(t, "TR38Y51")
	addr51 := srv51.ln.Addr().(*net.TCPAddr)
	c51 := pool.NewClient(addr51.IP.String(), addr51.Port, sampleUser, sampleCred, 5*time.Second)
	defer c51.Close()

	// VehicleDetection & VehiclePerimeter MUST return ErrUnsupported on TR38Y51.
	if _, err := c51.GetVehicleDetection(ctx); !errors.Is(err, ErrUnsupported) {
		t.Errorf("TR38Y51 GetVehicleDetection err = %v, want ErrUnsupported", err)
	}
	if _, err := c51.SetVehicleDetection(ctx, SmartObjectDetectUpdate{Enable: boolPtr(true)}); !errors.Is(err, ErrUnsupported) {
		t.Errorf("TR38Y51 SetVehicleDetection err = %v, want ErrUnsupported", err)
	}
	if _, err := c51.GetVehiclePerimeter(ctx); !errors.Is(err, ErrUnsupported) {
		t.Errorf("TR38Y51 GetVehiclePerimeter err = %v, want ErrUnsupported", err)
	}

	// TR38Y51 SmartPerimeter exposes TrackEnable and toggles cleanly.
	sp51, err := c51.GetSmartPerimeter(ctx)
	if err != nil || !sp51.Region.HasTrackEnable || sp51.Region.TrackEnable {
		t.Fatalf("TR38Y51 GetSmartPerimeter = %+v, err=%v", sp51, err)
	}
	sp51, err = c51.SetSmartPerimeter(ctx, SmartPerimeterUpdate{
		Region: &PerimeterRuleUpdate{TrackEnable: boolPtr(true)},
	})
	if err != nil || !sp51.Region.TrackEnable {
		t.Fatalf("TR38Y51 SetSmartPerimeter(TrackEnable=true) = %+v, err=%v", sp51, err)
	}

	// Validation errors return ErrInvalidParam without sending bad wire mutations.
	if _, err := c51.SetHumanFormDetection(ctx, SmartObjectDetectUpdate{DetectionSens: intPtr(101)}); !errors.Is(err, ErrInvalidParam) {
		t.Errorf("want ErrInvalidParam for sens=101, got %v", err)
	}
	if _, err := c51.SetLightConfig(ctx, LightControlUpdate{LightVal: intPtr(150)}); !errors.Is(err, ErrInvalidParam) {
		t.Errorf("want ErrInvalidParam for lightVal=150, got %v", err)
	}
	badLine := []SmartPoint{{100, 100}, {200, 200}, {300, 300}}
	if _, err := c51.SetSmartPerimeter(ctx, SmartPerimeterUpdate{CrossBoundary: &PerimeterRuleUpdate{Points: &badLine}}); !errors.Is(err, ErrInvalidParam) {
		t.Errorf("want ErrInvalidParam for 3-pt tripwire, got %v", err)
	}
}
