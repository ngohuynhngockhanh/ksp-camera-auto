package seetong

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Test fixture credentials (synthetic placeholders; never real device credentials).
const (
	sampleUser        = "admin"
	sampleCred        = "fixture-demo-cred-01"
	sampleUpdatedCred = "fixture-demo-cred-02"
	sampleGuestCred   = "fixture-guest-cred-99"
	sampleP2PCred     = "fixture-p2p-secret-77"
)

func boolPtr(v bool) *bool     { return &v }
func intPtr(v int) *int        { return &v }
func strPtr(v string) *string  { return &v }
func xmlKV(k, v string) string { return k + `="` + EscapeXMLAttr(v) + `"` }

// mockSeetongServer simulates a live Seetong/Topsee TCP 8091 comm_server
// supporting both TR38Y22 and TR38Y51 fixtures, unsolicited pre-auth alarms,
// connection drops (to exercise auto-reconnect), and full stateful RMW.
type mockSeetongServer struct {
	t  *testing.T
	ln net.Listener

	mu               sync.Mutex
	connCount        atomic.Int32
	pushPreAuthAlarm bool
	pushHeartbeat    bool
	dropAfterFirst   bool
	droppedOnce      bool
	encryptNext      bool
	rejectGet500     bool
	rejectSet223Echo bool

	validUser string
	validCred string

	videoXML     string
	audioXML     string
	lanXML       string
	streamAccXML string
	p2pXML       string
	timeXML      string
	liveTimeStr  string
	liveTimeXML  string
	maintainXML  string
	usersXML     string
	motionXML    string
	versionXML   string
	serialXML    string
	capsXML      string
	devTypeXML   string
	mediaCapXML  string
	uptimeXML    string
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
	subscribed bool
}

func newMockSeetongServer(t *testing.T, model string) *mockSeetongServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen mock tcp 8091: %v", err)
	}

	s := &mockSeetongServer{
		t:           t,
		ln:          ln,
		validUser:   sampleUser,
		validCred:   sampleCred,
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
			`<AudioCap EncodeType="G.711" SampleRate="8000" BitRate="64000" Channel="1"/>` +
			`<VideoBestParameter><Param Stream="1" Resolution="2560X1440" BitRate="3072" FrameRate="25" EncodeFormat="H265"/></VideoBestParameter>`
		s.videoXML = `<Video>` +
			`<Encode>` +
			`<EncodeConfig Stream="1" Resolution="2560X1440" EncodeFormat="H265" BitRateControl="CBR" Initquant="40" BitRate="2048" FrameRate="20" VendorKeep="yes"/>` +
			`<EncodeConfig Stream="2" Resolution="800X448" EncodeFormat="H265" BitRateControl="CBR" Initquant="40" BitRate="512" FrameRate="20" SubKeep="ok"/>` +
			`<AdvanceEncodeConfig EncodeProfile="Main" WDRMode="1" H265plus="0" H265subplus="0" IvpAdvanceIsp="0" ExtraAdv="preserve"/>` +
			`</Encode>` +
			`<Capture Brightness="128" Contrast="128" Saturation="128" Sharpness="128" BackLight="0" DayNight="AUTO" WhiteBalance="AUTO" TVSystem="50Hz" HFlip="0" VFlip="0" Rotation="0" TNF="50" SNF="50" LDC="0" PreventOverexposure="1" IrcutMode="AUTO" DelayValue="5" Sensitivity="3" NightStartTime="18:00" NightEndTime="06:00" KeepColor="0" LightBoardMode="AUTO" LightBoardBrigh="80" KeepCap="1"/>` +
			`<Overlay Enable="1" Transparency="0" CustomOvl="keep"><TimeOverlay Enable="1" PosX="16" PosY="16" Format="YYYY-MM-DD" WeekDisplayEn="1"/><TitleOverlay Enable="1" PosX="16" PosY="520" Title="43616d6572613031"/></Overlay>` +
			`<Mask Enable="0" CustomMask="keep"><MainStream><Area1 PosX="10" PosY="20" Width="100" Height="80"/><Area2 PosX="0" PosY="0" Width="0" Height="0"/><Area3 PosX="0" PosY="0" Width="0" Height="0"/><Area4 PosX="0" PosY="0" Width="0" Height="0"/></MainStream><SubStream><Area1 PosX="10" PosY="20" Width="100" Height="80"/><Area2 PosX="0" PosY="0" Width="0" Height="0"/><Area3 PosX="0" PosY="0" Width="0" Height="0"/><Area4 PosX="0" PosY="0" Width="0" Height="0"/></SubStream></Mask>` +
			`</Video>`
	} else {
		// Default: TR38Y22 Novatek NT9856x
		s.versionXML = `<VersionInfo KernelVersion="Linux 4.19.91 armv7l" FileSystemVersion="V1.0.1.203 build 2024-03-04 17:59:14" DeviceIdentify="TR38Y22-ONVIF-P2P" FileSystemIdentify="NT9856X_TR38Y22_" HardVersion="V1.0"/>`
		s.serialXML = `<SerialInfo SerialNumber="0C02AFE9E70D3AD4"/>`
		s.capsXML = `<SystemConfig SystemConfigString="NO_LOCAL_STOARGE,no_record,no_picture_capture,no_ddns,no_platform,no_log,double_light"/>`
		s.devTypeXML = `<DeviceType IPC_Type="101" DevType="4"/>`
		s.mediaCapXML = `<VideoCap EncodeFormat="H264,H265,H265+" MainBitRate="500-8000" SubBitRate="50-2000" CapListV2="2560X1440:7-20,2304X1296:7-20,1080P:7-30,960P:7-30,720P:7-30|D1:7-20,448P:7-20,VGA:7-20,640X360:7-20,CIF:7-20"/>` +
			`<AudioCap EncodeType="G.711" SampleRate="8000" BitRate="64000" Channel="1"/>` +
			`<VideoBestParameter><Param Stream="1" Resolution="2560X1440" BitRate="2560" FrameRate="20" EncodeFormat="H265"/></VideoBestParameter>`
		s.videoXML = `<Video>` +
			`<Encode>` +
			`<EncodeConfig Stream="1" Resolution="2560X1440" EncodeFormat="H265" BitRateControl="CBR" Initquant="40" BitRate="2048" FrameRate="20" VendorKeep="yes"/>` +
			`<EncodeConfig Stream="2" Resolution="448P" EncodeFormat="H265" BitRateControl="CBR" Initquant="40" BitRate="512" FrameRate="20" SubKeep="ok"/>` +
			`<AdvanceEncodeConfig EncodeProfile="Main" WDRMode="0" H265plus="0" H265subplus="0" IvpAdvanceIsp="1" ExtraAdv="preserve"/>` +
			`</Encode>` +
			`<Capture Brightness="128" Contrast="130" Saturation="125" Sharpness="140" BackLight="1" DayNight="AUTO" WhiteBalance="AUTO" TVSystem="50Hz" HFlip="0" VFlip="0" Rotation="0" TNF="40" SNF="35" LDC="0" PreventOverexposure="1" IrcutMode="AUTO" IrcutDelayValue="5" IrcutSensitivity="3" IrcutNightStartTime="18:30" IrcutNightEndTime="05:30" IrcutKeepColor="0" LightBoardMode="SMART" LightBoardBrigh="75" KeepCap="1"/>` +
			`<LightConfig Mode="SMART" Strength="60" Duration="30"/>` +
			`<AdvacedMediaConfig><AEConfig Mode="0"/><ExposureConfig Shutter="1/25"/><AWBConfig Mode="AUTO"/><DRCConfig Enable="1"/><DenoiseConfig Level="3"/><ColorStyle Style="Standard"/><LDCConfig Enable="0"/><StarlightConfig Enable="1"/><DefogConfig Enable="1"/><DoubleLight Enable="1"/></AdvacedMediaConfig>` +
			`<Overlay Enable="1" Transparency="10" CustomOvl="keep"><TimeOverlay Enable="1" PosX="16" PosY="16" Format="YYYY-MM-DD" WeekDisplayEn="1"/><TitleOverlay Enable="1" PosX="16" PosY="520" Title="42c3a06e203031"/></Overlay>` +
			`<Mask Enable="1" CustomMask="keep"><MainStream><Area1 PosX="100" PosY="100" Width="120" Height="90"/><Area2 PosX="0" PosY="0" Width="0" Height="0"/><Area3 PosX="0" PosY="0" Width="0" Height="0"/><Area4 PosX="0" PosY="0" Width="0" Height="0"/></MainStream><SubStream><Area1 PosX="100" PosY="100" Width="120" Height="90"/><Area2 PosX="0" PosY="0" Width="0" Height="0"/><Area3 PosX="0" PosY="0" Width="0" Height="0"/><Area4 PosX="0" PosY="0" Width="0" Height="0"/></SubStream></Mask>` +
			`</Video>`
	}

	s.audioXML = `<Audio><Capture Volume="80" MicKeep="1"/><Encode Enable="1" SampleRate="8000" EncodeType="G.711" BitRate="64000" EncKeep="1"/><Play Volume="90"/></Audio>`
	s.lanXML = `<LANConfig MacAddress="00:11:22:33:44:55" DHCP="0" IPAddress="192.168.1.181" Netmask="255.255.255.0" Gateway="192.168.1.1" DNS1="8.8.8.8" DNS2="1.1.1.1" MTU="1470" AllNetConnectEnable="1" LanExtra="stay"/>`
	s.streamAccXML = `<MediaStreamConfig><StreamAccess Auth="1" VideoPort="554" RTPOverRTSP="1" PTZPort="8091" WEBPort="80" RTSPClientNumber="8" RTPPacketSize="8192" StreamExtra="keep"/></MediaStreamConfig>`
	s.p2pXML = `<P2PConfig Enable="1" SyncTime="1" User="33292698" ` + xmlKV("Passwd", sampleP2PCred) + ` P2PExtra="stay"/>`
	s.timeXML = `<TimeConfig TimeMode="NTP" TimeZone="1140" Time="2026-12-07 11:00:00" TimeExtra="keep"><NTPConfig ServerIP="pool.ntp.org" ServerPort="123" RefreshInterval="3600"/><DST Enable="0" StartTime="03-01" EndTime="10-01" Delta="60"/></TimeConfig>`
	s.maintainXML = `<MaintainConfig Enable="1" Day="7" Time="03:30:00" MaintExtra="stay"/>`
	s.usersXML = `<UserConfig>` +
		`<Account Username="` + sampleUser + `" ` + xmlKV("Password", sampleCred) + ` Group="Administrator" Status="1" Perm="all"/>` +
		`<Account Username="viewer" ` + xmlKV("Password", sampleGuestCred) + ` Group="Guest" Status="1" Perm="ro"/>` +
		`</UserConfig>`
	s.motionXML = `<MotionDetectAlarm Enable="1" SoundAlarm="0" LightAlarm="1" BlockCount="262147" BlockConfig="111110011111" Sensitivity="60" AlarmThreshold="30" DayNightSwitch="1" MotionExtra="keep">` +
		`<EnableTimeList><Day Id="0" Start="00:00" End="23:59"/></EnableTimeList>` +
		`<AlarmAction Record="0" Email="1" Push="1"/>` +
		`</MotionDetectAlarm>`
	s.uptimeXML = `<SystemStatus MAX_UPTIME="93600" TSENSOR="72.5"/>`

	go s.serve()
	t.Cleanup(func() { _ = ln.Close() })
	return s
}

func (s *mockSeetongServer) hostPort() (string, int) {
	addr := s.ln.Addr().(*net.TCPAddr)
	return addr.IP.String(), addr.Port
}

func (s *mockSeetongServer) serve() {
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		s.connCount.Add(1)
		go s.handleConn(conn)
	}
}

func (s *mockSeetongServer) handleConn(conn net.Conn) {
	defer conn.Close()
	sessionID := "SES-MOCK-8091"
	rpcCount := 0

	for {
		raw, err := ReadFrame(conn)
		if err != nil {
			return
		}
		env, err := DecodeEnvelope(raw)
		if err != nil {
			return
		}

		s.mu.Lock()
		if s.encryptNext {
			s.encryptNext = false
			s.mu.Unlock()
			var hdr [8]byte
			copy(hdr[0:4], EncryptedFrameMagic[:])
			binary.LittleEndian.PutUint32(hdr[4:8], 16)
			_, _ = conn.Write(hdr[:])
			return
		}

		// Handle login
		if env.Header.MsgType == MsgTypeUserAuth {
			if s.pushPreAuthAlarm {
				alarm := BuildEnvelope(MsgTypeAlarmReport, CodeReportAlarm, 0, 0, "", `<ALARM_INFO Alarm_code="40" Alarm_data="HumanFormAlarmOn" Time="2026-12-07 11:00:01"/>`)
				_ = WriteFrame(conn, alarm)
			}
			if s.pushHeartbeat {
				hb := BuildEnvelope(MsgTypeHeartbeat, "0", 0, 0, "", `<HEARTBEAT/>`)
				_ = WriteFrame(conn, hb)
			}
			nodes, _ := parseXMLFragment(env.Body.InnerXML)
			param := findElem(nodes, "USER_AUTH_PARAM")
			u := ""
			p := ""
			if param != nil {
				u = param.AttrOr("Username", "")
				p = param.AttrOr("Password", "")
			}
			valid := u == s.validUser && p == s.validCred
			s.mu.Unlock()

			if valid {
				reply := BuildEnvelope(MsgTypeUserAuth, CodeUserAuth, 0, 0, sessionID,
					`<USER_AUTH_RESPONSE Sessionid="`+sessionID+`" Group="Administrator"/>`)
				_ = WriteFrame(conn, reply)
			} else {
				reply := BuildEnvelope(MsgTypeUserAuth, CodeUserAuth, 0, -1, "",
					`<USER_AUTH_RESPONSE Result="fail"/>`)
				_ = WriteFrame(conn, reply)
			}
			continue
		}

		// Simulate connection drop after first post-login RPC when testing auto-reconnect.
		if s.dropAfterFirst && !s.droppedOnce && rpcCount == 1 {
			s.droppedOnce = true
			s.mu.Unlock()
			return
		}
		rpcCount++

		// Optionally push unsolicited heartbeat before reply.
		if s.pushHeartbeat {
			hb := BuildEnvelope(MsgTypeHeartbeat, "0", 0, 0, sessionID, `<HEARTBEAT/>`)
			_ = WriteFrame(conn, hb)
		}

		body := ""
		flag := 0
		switch env.Header.MsgType {
		case MsgTypeConfigGet:
			switch env.Header.MsgCode {
			case CodeGetMediaAll:
				if s.rejectGet500 {
					flag = -1
				} else {
					body = `<MediaConfig>` + s.videoXML + s.audioXML + `</MediaConfig>`
				}
			case CodeGetVideo:
				body = s.videoXML
			case CodeGetAudio:
				body = s.audioXML
			case CodeGetLAN, CodeGetNetworkAll:
				body = s.lanXML
			case CodeGetStreamAcc:
				body = s.streamAccXML
			case CodeGetP2P:
				body = s.p2pXML
			case CodeGetTime:
				body = s.timeXML
			case CodeGetMaintain:
				body = s.maintainXML
			case CodeGetUsers:
				body = s.usersXML
			case CodeGetMotion, CodeGetAlarmAll:
				body = s.motionXML
			case CodeGetUptimeTemp:
				body = s.uptimeXML
			default:
				flag = -1
			}
		case MsgTypeConfigSet:
			in := string(env.Body.InnerXML)
			switch env.Header.MsgCode {
			case CodeSetVideoEncode:
				s.lastSet523 = in
			case CodeSetVideoCap:
				s.lastSet524 = in
			case CodeSetOverlay:
				s.lastSet525 = in
			case CodeSetMask:
				s.lastSet529 = in
			case CodeSetAudioEncode:
				s.lastSet522 = in
			case CodeSetAudioCap:
				s.lastSet527 = in
			case CodeSetLAN:
				s.lastSet325 = in
			case CodeSetStreamAcc:
				s.lastSet620 = in
			case CodeSetP2P:
				s.lastSet335 = in
			case CodeSetTime:
				s.lastSet222 = in
			case CodeSetMaintain:
				s.lastSet228 = in
			case CodeSetUsers:
				if s.rejectSet223Echo {
					flag = -1
					body = in // hostile camera echoing submitted credential
					break
				}
				s.lastSet223 = in
				s.usersXML = in
				// Reflect updated admin credential in mock login verifier.
				if nodes, perr := parseXMLFragment([]byte(in)); perr == nil {
					for _, acc := range findAllElems(nodes, "Account") {
						if acc.AttrOr("Username", "") == s.validUser {
							s.validCred = acc.AttrOr("Password", s.validCred)
						}
					}
				}
			case CodeSetMotion:
				s.lastSet822 = in
			default:
				flag = -1
			}
		case MsgTypeControl:
			in := string(env.Body.InnerXML)
			switch env.Header.MsgCode {
			case CodeCtrlVersionInfo:
				body = s.versionXML
			case CodeCtrlSerialNumber:
				body = s.serialXML
			case CodeCtrlCapabilities:
				body = s.capsXML
			case CodeCtrlDeviceType:
				body = s.devTypeXML
			case CodeCtrlMediaCap:
				body = s.mediaCapXML
			case CodeCtrlGetTime:
				if s.liveTimeXML != "" {
					body = s.liveTimeXML
				} else {
					body = `<TimeInfo Time="` + s.liveTimeStr + `" TimeZone="1140"/>`
				}
			case CodeCtrlSetTime:
				s.lastCtrl05 = in
			case CodeCtrlReboot:
				s.rebooted = true
			case CodeCtrlStorageInfo:
				flag = s.storageFlag
				body = s.storageXML
			default:
				flag = -1
			}
		case MsgTypePTZ:
			s.lastPTZ = string(env.Body.InnerXML)
		case MsgTypeAlarm:
			if env.Header.MsgCode == CodeAlarmSubscribe {
				s.subscribed = true
			}
		default:
			flag = -1
		}
		s.mu.Unlock()

		// Simulate GB2312 declaration header emitted by live cameras.
		reply := []byte(`<?xml version="1.0" encoding="GB2312"?>`)
		reply = append(reply, BuildEnvelope(env.Header.MsgType, env.Header.MsgCode, 0, flag, sessionID, body)...)
		if err := WriteFrame(conn, reply); err != nil {
			return
		}
	}
}

func TestWireFramingAndEncryptedRejection(t *testing.T) {
	// Valid 58 91 58 51 round-trip.
	var buf bytes.Buffer
	payload := BuildEnvelope(MsgTypeControl, CodeCtrlSerialNumber, 0, 0, "S1", `<REQUEST_PARAM ChannelId=""/>`)
	if err := WriteFrame(&buf, payload); err != nil {
		t.Fatalf("WriteFrame: %v", err)
	}
	rawBytes := buf.Bytes()
	if !bytes.Equal(rawBytes[:4], FrameMagic[:]) {
		t.Fatalf("magic = % X, want % X", rawBytes[:4], FrameMagic)
	}
	if gotLen := binary.LittleEndian.Uint32(rawBytes[4:8]); int(gotLen) != len(payload) {
		t.Fatalf("len = %d, want %d", gotLen, len(payload))
	}
	got, err := ReadFrame(&buf)
	if err != nil {
		t.Fatalf("ReadFrame: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("round-trip mismatch")
	}

	// Encrypted TPE frame (57 81 59 52) cleanly rejected with ErrEncryptedFrame.
	var encBuf bytes.Buffer
	encBuf.Write(EncryptedFrameMagic[:])
	_ = binary.Write(&encBuf, binary.LittleEndian, uint32(128))
	if _, err := ReadFrame(&encBuf); !errors.Is(err, ErrEncryptedFrame) {
		t.Fatalf("want ErrEncryptedFrame, got %v", err)
	}

	// Invalid magic cleanly rejected with ErrInvalidMagic.
	var badBuf bytes.Buffer
	badBuf.Write([]byte{0xDE, 0xAD, 0xBE, 0xEF, 0x04, 0x00, 0x00, 0x00})
	if _, err := ReadFrame(&badBuf); !errors.Is(err, ErrInvalidMagic) {
		t.Fatalf("want ErrInvalidMagic, got %v", err)
	}

	// Oversized frame > 4 MiB rejected with ErrFrameTooLarge.
	var bigBuf bytes.Buffer
	bigBuf.Write(FrameMagic[:])
	_ = binary.Write(&bigBuf, binary.LittleEndian, uint32(MaxFrameSize+1))
	if _, err := ReadFrame(&bigBuf); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("want ErrFrameTooLarge, got %v", err)
	}

	// GB2312 declaration + raw non-UTF-8 bytes + trailing NULs decode cleanly.
	gbXML := append([]byte(`<?xml version="1.0" encoding="GB2312"?><XML_TOPSEE><MESSAGE_HEADER Msg_type="SYSTEM_CONTROL_MESSAGE" Msg_code="1019" Msg_channel="0" Msg_flag="0" Sessionid="S1"/><MESSAGE_BODY><SerialInfo SerialNumber="0C02AFE9E70D3AD4" Vendor="`),
		0xC4, 0xE3, 0xBA, 0xC3) // raw GB2312 bytes
	gbXML = append(gbXML, []byte(`"/></MESSAGE_BODY></XML_TOPSEE>`+"\x00\x00")...)
	env, err := DecodeEnvelope(gbXML)
	if err != nil {
		t.Fatalf("DecodeEnvelope GB2312: %v", err)
	}
	if env.Header.MsgCode != "1019" {
		t.Fatalf("MsgCode = %q, want 1019", env.Header.MsgCode)
	}
}

func TestCodecsAndConverters(t *testing.T) {
	// Hex OSD title codec (ASCII, UTF-8, uppercase, NUL-padded, plain fallback).
	if h := EncodeTitleHex("Camera01"); h != "43616d6572613031" {
		t.Fatalf("EncodeTitleHex = %q", h)
	}
	if s := DecodeTitleHex("43616d6572613031"); s != "Camera01" {
		t.Fatalf("DecodeTitleHex lowercase = %q", s)
	}
	if s := DecodeTitleHex("43414D30310000"); s != "CAM01" {
		t.Fatalf("DecodeTitleHex uppercase+NUL = %q", s)
	}
	vietHex := EncodeTitleHex("Bàn 01 - VIP")
	if s := DecodeTitleHex(vietHex); s != "Bàn 01 - VIP" {
		t.Fatalf("DecodeTitleHex UTF-8 = %q", s)
	}
	if s := DecodeTitleHex("Plain Camera Name"); s != "Plain Camera Name" {
		t.Fatalf("DecodeTitleHex plain fallback = %q", s)
	}
	if s := DecodeTitleHex("0000"); s != "" {
		t.Fatalf("DecodeTitleHex all-zero = %q, want empty", s)
	}

	// TimeZone 720 + offsetMin (UTC+7 = 1140).
	if tz := OffsetMinutesToSeetongTZ(420); tz != 1140 {
		t.Fatalf("UTC+7 tz = %d, want 1140", tz)
	}
	if off := SeetongTZToOffsetMinutes(1140); off != 420 {
		t.Fatalf("1140 offset = %d, want 420", off)
	}
	if tz := OffsetMinutesToSeetongTZ(-300); tz != 420 {
		t.Fatalf("UTC-5 tz = %d, want 420", tz)
	}

	// Motion BlockCount 4x3 = 262147, 22x18 = 1441810.
	if bc := EncodeMotionBlockCount(4, 3); bc != 262147 {
		t.Fatalf("4x3 BlockCount = %d, want 262147", bc)
	}
	if cols, rows := DecodeMotionBlockCount(262147); cols != 4 || rows != 3 {
		t.Fatalf("DecodeMotionBlockCount(262147) = %dx%d", cols, rows)
	}
	if bc := EncodeMotionBlockCount(22, 18); bc != 1441810 {
		t.Fatalf("22x18 BlockCount = %d, want 1441810", bc)
	}
	grid := DecodeMotionGrid("111100001010", 4, 3)
	if !grid[0][0] || grid[1][0] || !grid[2][2] {
		t.Fatalf("unexpected decoded 4x3 grid: %v", grid)
	}
	if enc := EncodeMotionGrid(grid); enc != "111100001010" {
		t.Fatalf("EncodeMotionGrid = %q", enc)
	}
	scaled := ScaleMotionGrid(grid, 22, 18)
	if len(scaled) != 18 || len(scaled[0]) != 22 || !scaled[0][0] || scaled[8][0] {
		t.Fatalf("unexpected scaled 22x18 grid")
	}

	// Initquant <-> GOP.
	if GOPFromInitquant(40) != 40 || InitquantFromGOP(80) != 80 || InitquantFromGOP(999) != 250 {
		t.Fatalf("Initquant/GOP helpers unexpected")
	}
}

func TestLoginPreAuthAlarmAndReconnect(t *testing.T) {
	srv := newMockSeetongServer(t, "TR38Y22")
	srv.pushPreAuthAlarm = true
	srv.pushHeartbeat = true
	srv.dropAfterFirst = true

	host, port := srv.hostPort()
	c := New(host, port, sampleUser, sampleCred, 5*time.Second)
	defer c.Close()

	var gotAlarms []AlarmReport
	var alarmMu sync.Mutex
	c.SetAlarmHandler(func(a AlarmReport) {
		alarmMu.Lock()
		gotAlarms = append(gotAlarms, a)
		alarmMu.Unlock()
	})

	ctx := context.Background()
	ver, err := c.GetVersionInfo(ctx)
	if err != nil {
		t.Fatalf("GetVersionInfo with pre-auth alarm: %v", err)
	}
	if ver.FileSystemIdentify != "NT9856X_TR38Y22_" {
		t.Fatalf("FileSystemIdentify = %q", ver.FileSystemIdentify)
	}
	if c.UserGroup() != "Administrator" {
		t.Fatalf("UserGroup = %q", c.UserGroup())
	}

	alarmMu.Lock()
	if len(gotAlarms) == 0 || !gotAlarms[0].IsHumanForm() || !gotAlarms[0].IsActive() {
		t.Fatalf("expected pre-auth HumanFormAlarmOn callback, got %+v", gotAlarms)
	}
	alarmMu.Unlock()

	// Next call triggers simulated EOF on connection #1 and MUST transparently
	// auto-reconnect once on connection #2 and succeed!
	sn, err := c.GetSerialNumber(ctx)
	if err != nil {
		t.Fatalf("GetSerialNumber after EOF auto-reconnect: %v", err)
	}
	if sn != "0C02AFE9E70D3AD4" {
		t.Fatalf("SerialNumber = %q", sn)
	}
	if srv.connCount.Load() != 2 {
		t.Fatalf("expected 2 connections after 1 auto-reconnect, got %d", srv.connCount.Load())
	}

	// Wrong credentials return ErrAuthFailed cleanly.
	badClient := New(host, port, sampleUser, "wrong-cred-999", 5*time.Second)
	defer badClient.Close()
	if err := badClient.Connect(ctx); !errors.Is(err, ErrAuthFailed) {
		t.Fatalf("want ErrAuthFailed, got %v", err)
	}

	// Encrypted TPE response classifies cleanly as ErrEncryptedFrame without retry loop.
	srv.mu.Lock()
	srv.encryptNext = true
	srv.mu.Unlock()
	if _, err := c.GetSerialNumber(ctx); !errors.Is(err, ErrEncryptedFrame) {
		t.Fatalf("want ErrEncryptedFrame, got %v", err)
	}
}

func TestMediaEncodeCapabilitiesAndAudio(t *testing.T) {
	ctx := context.Background()

	// Verify TR38Y22 & TR38Y51 capability fixtures.
	for _, tc := range []struct {
		model     string
		fps4MP    int
		fps1080P  int
		hasAdvISP bool
	}{
		{"TR38Y22", 20, 30, true},
		{"TR38Y51", 25, 25, false},
	} {
		t.Run(tc.model, func(t *testing.T) {
			srv := newMockSeetongServer(t, tc.model)
			host, port := srv.hostPort()
			c := New(host, port, sampleUser, sampleCred, 5*time.Second)
			defer c.Close()

			capRes, err := c.GetMediaCapability(ctx)
			if err != nil {
				t.Fatalf("GetMediaCapability: %v", err)
			}
			if fps, ok := capRes.MaxFPSForResolution(0, 2560, 1440); !ok || fps != tc.fps4MP {
				t.Fatalf("%s 4MP maxFPS = (%d, %v), want (%d, true)", tc.model, fps, ok, tc.fps4MP)
			}
			if fps, ok := capRes.MaxFPSForResolution(0, 1920, 1080); !ok || fps != tc.fps1080P {
				t.Fatalf("%s 1080P maxFPS = (%d, %v), want (%d, true)", tc.model, fps, ok, tc.fps1080P)
			}
			if len(capRes.Audio.Codecs) == 0 || capRes.Audio.Codecs[0] != "G.711" {
				t.Fatalf("%s AudioCap = %+v", tc.model, capRes.Audio)
			}
			if len(capRes.BestParams) == 0 {
				t.Fatalf("%s BestParams empty", tc.model)
			}

			picCaps, err := c.GetPictureCaps(ctx)
			if err != nil {
				t.Fatalf("GetPictureCaps: %v", err)
			}
			if picCaps.HasAdvancedMedia != tc.hasAdvISP {
				t.Fatalf("%s HasAdvancedMedia = %v, want %v", tc.model, picCaps.HasAdvancedMedia, tc.hasAdvISP)
			}
		})
	}

	// Stateful encode RMW (H264 / H265 / H265+) + Audio RMW.
	srv := newMockSeetongServer(t, "TR38Y22")
	host, port := srv.hostPort()
	c := New(host, port, sampleUser, sampleCred, 5*time.Second)
	defer c.Close()

	mc, err := c.GetMediaConfig(ctx)
	if err != nil {
		t.Fatalf("GetMediaConfig: %v", err)
	}
	if len(mc.Encode.Streams) != 2 || mc.Audio == nil || mc.OSD == nil || mc.Mask == nil || mc.Picture == nil {
		t.Fatalf("incomplete MediaConfig: %+v", mc)
	}

	// Enable H.265 + SmartCodec -> EncodeFormat="H265+" + H265plus="1", keeping sub stream intact.
	updated, err := c.SetVideoEncode(ctx, 0, VideoEncodeUpdate{
		Resolution:   strPtr("1080P"),
		EncodeFormat: strPtr("H.265"),
		SmartCodec:   boolPtr(true),
		GOP:          intPtr(60),
		BitRate:      intPtr(3072),
		FrameRate:    intPtr(25),
	})
	if err != nil {
		t.Fatalf("SetVideoEncode H265+: %v", err)
	}
	mainSt, ok := updated.StreamByIndex(0)
	if !ok || mainSt.EncodeFormat != "H265+" || !mainSt.SmartCodec || mainSt.GOP != 60 || !updated.Advance.H265Plus {
		t.Fatalf("unexpected H265+ result: %+v", updated)
	}
	srv.mu.Lock()
	sent523 := srv.lastSet523
	srv.mu.Unlock()
	if !strings.Contains(sent523, `EncodeFormat="H265+"`) ||
		!strings.Contains(sent523, `H265plus="1"`) ||
		!strings.Contains(sent523, `SubKeep="ok"`) ||
		!strings.Contains(sent523, `ExtraAdv="preserve"`) {
		t.Fatalf("SET 523 lost sibling stream or unknown attrs: %s", sent523)
	}

	// Switch sub stream to H264 -> clears H265subplus.
	updatedSub, err := c.SetVideoEncode(ctx, 1, VideoEncodeUpdate{
		EncodeFormat: strPtr("H.264"),
		BitRate:      intPtr(768),
	})
	if err != nil {
		t.Fatalf("SetVideoEncode sub H264: %v", err)
	}
	if subSt, _ := updatedSub.StreamByIndex(1); subSt.EncodeFormat != "H264" || subSt.BitRate != 768 {
		t.Fatalf("unexpected sub stream result: %+v", subSt)
	}

	// Audio GET 502 + SET 522/527 RMW.
	aud, err := c.GetAudio(ctx)
	if err != nil {
		t.Fatalf("GetAudio: %v", err)
	}
	if !aud.Enable || aud.CaptureVolume != 80 || aud.PlayVolume != 90 {
		t.Fatalf("unexpected audio: %+v", aud)
	}
	aud2, err := c.SetAudio(ctx, AudioUpdate{
		Enable:        boolPtr(false),
		CaptureVolume: intPtr(65),
		PlayVolume:    intPtr(75),
	})
	if err != nil {
		t.Fatalf("SetAudio: %v", err)
	}
	if aud2.Enable || aud2.CaptureVolume != 65 || aud2.PlayVolume != 75 {
		t.Fatalf("unexpected updated audio: %+v", aud2)
	}
	srv.mu.Lock()
	s522, s527 := srv.lastSet522, srv.lastSet527
	srv.mu.Unlock()
	if !strings.Contains(s522, `EncKeep="1"`) || !strings.Contains(s527, `MicKeep="1"`) {
		t.Fatalf("audio RMW dropped attributes: 522=%s 527=%s", s522, s527)
	}
}

func TestPictureOSDAndPrivacyMask(t *testing.T) {
	ctx := context.Background()
	srv := newMockSeetongServer(t, "TR38Y22")
	host, port := srv.hostPort()
	c := New(host, port, sampleUser, sampleCred, 5*time.Second)
	defer c.Close()

	// Picture GET + SET RMW including TR38Y22 LightConfig & AdvacedMediaConfig.
	pic, err := c.GetPicture(ctx)
	if err != nil {
		t.Fatalf("GetPicture: %v", err)
	}
	if pic.LightConfig == nil || pic.AdvancedMedia == nil || pic.LightBoardBrigh != 75 {
		t.Fatalf("unexpected TR38Y22 picture: %+v", pic)
	}
	pic2, err := c.SetPicture(ctx, PictureUpdate{
		Brightness:    intPtr(150),
		HFlip:         boolPtr(true),
		Rotation:      intPtr(180),
		LightAttrs:    map[string]string{"Strength": "90"},
		AdvancedAttrs: map[string]map[string]string{"DefogConfig": {"Enable": "0"}},
	})
	if err != nil {
		t.Fatalf("SetPicture: %v", err)
	}
	if pic2.Brightness != 150 || !pic2.HFlip || pic2.Rotation != 180 {
		t.Fatalf("unexpected updated picture: %+v", pic2)
	}
	srv.mu.Lock()
	s524 := srv.lastSet524
	srv.mu.Unlock()
	if !strings.Contains(s524, `KeepCap="1"`) || !strings.Contains(s524, `Strength="90"`) || !strings.Contains(s524, `<AdvacedMediaConfig`) {
		t.Fatalf("SET 524 lost attributes/elements: %s", s524)
	}
	if _, err := c.SetPicture(ctx, PictureUpdate{Brightness: intPtr(300)}); !errors.Is(err, ErrInvalidParam) {
		t.Fatalf("expected ErrInvalidParam on brightness=300, got %v", err)
	}

	// OSD GET + SET hex RMW.
	osd, err := c.GetOSD(ctx)
	if err != nil {
		t.Fatalf("GetOSD: %v", err)
	}
	if osd.Title.Title != "Bàn 01" {
		t.Fatalf("decoded OSD title = %q, want %q", osd.Title.Title, "Bàn 01")
	}
	osd2, err := c.SetOSD(ctx, OSDUpdate{
		Title:         strPtr("Table 09"),
		WeekDisplayEn: boolPtr(false),
	})
	if err != nil {
		t.Fatalf("SetOSD: %v", err)
	}
	if osd2.Title.Title != "Table 09" || osd2.Title.TitleHex != EncodeTitleHex("Table 09") {
		t.Fatalf("unexpected updated OSD: %+v", osd2)
	}
	srv.mu.Lock()
	s525 := srv.lastSet525
	srv.mu.Unlock()
	if !strings.Contains(s525, `CustomOvl="keep"`) || !strings.Contains(s525, `Title="`+EncodeTitleHex("Table 09")+`"`) {
		t.Fatalf("SET 525 malformed: %s", s525)
	}

	// Privacy mask GET + SET (4 zones on 704x576) + normalized 0..1000 helpers.
	mask, err := c.GetPrivacyMask(ctx)
	if err != nil {
		t.Fatalf("GetPrivacyMask: %v", err)
	}
	if !mask.Enabled || len(mask.MainZones) != 1 {
		t.Fatalf("unexpected initial mask: %+v", mask)
	}
	z := DenormalizeMaskZone(500, 500, 250, 250)
	nx, ny, nw, nh := NormalizeMaskZone(z)
	if nx < 495 || nx > 505 || ny < 495 || ny > 505 || nw < 245 || nw > 255 || nh < 245 || nh > 255 {
		t.Fatalf("mask normalize round-trip drifted: (%d,%d,%d,%d)", nx, ny, nw, nh)
	}
	mask2, err := c.SetPrivacyMask(ctx, true, []PrivacyMaskZone{
		{X: 10, Y: 20, W: 100, H: 80},
		{X: 200, Y: 100, W: 150, H: 120},
	})
	if err != nil {
		t.Fatalf("SetPrivacyMask: %v", err)
	}
	if len(mask2.MainZones) != 2 || len(mask2.SubZones) != 2 {
		t.Fatalf("unexpected updated mask: %+v", mask2)
	}
	if _, err := c.SetPrivacyMask(ctx, true, []PrivacyMaskZone{{X: 700, Y: 0, W: 50, H: 50}}); !errors.Is(err, ErrInvalidParam) {
		t.Fatalf("expected ErrInvalidParam for out-of-bounds mask, got %v", err)
	}
}

func TestNetworkStreamAccessAndP2PRedaction(t *testing.T) {
	ctx := context.Background()
	srv := newMockSeetongServer(t, "TR38Y22")
	host, port := srv.hostPort()
	c := New(host, port, sampleUser, sampleCred, 5*time.Second)
	defer c.Close()

	// LAN GET + SET partial merge + strict IPv4 validation.
	lan, err := c.GetNetworkConfig(ctx)
	if err != nil {
		t.Fatalf("GetNetworkConfig: %v", err)
	}
	if lan.IPAddress != "192.168.1.181" || lan.MTU != 1470 {
		t.Fatalf("unexpected LANConfig: %+v", lan)
	}
	if _, err := c.SetLANConfig(ctx, LANUpdate{IPAddress: strPtr("999.1.1.1")}); !errors.Is(err, ErrInvalidParam) {
		t.Fatalf("expected ErrInvalidParam on bad IPv4, got %v", err)
	}
	if _, err := c.SetLANConfig(ctx, LANUpdate{Netmask: strPtr("255.0.255.0")}); !errors.Is(err, ErrInvalidParam) {
		t.Fatalf("expected ErrInvalidParam on non-contiguous netmask, got %v", err)
	}
	lan2, err := c.SetLANConfig(ctx, LANUpdate{IPAddress: strPtr("192.168.1.190"), MTU: intPtr(1450)})
	if err != nil {
		t.Fatalf("SetLANConfig: %v", err)
	}
	if lan2.IPAddress != "192.168.1.190" || lan2.Gateway != "192.168.1.1" || lan2.MTU != 1450 {
		t.Fatalf("LAN partial merge broke fields: %+v", lan2)
	}
	srv.mu.Lock()
	s325 := srv.lastSet325
	srv.mu.Unlock()
	if !strings.Contains(s325, `LanExtra="stay"`) {
		t.Fatalf("SET 325 lost unknown attr: %s", s325)
	}

	// StreamAccess GET 600 + SET 620.
	sa, err := c.GetStreamAccess(ctx)
	if err != nil {
		t.Fatalf("GetStreamAccess: %v", err)
	}
	if sa.VideoPort != 554 || sa.PTZPort != 8091 || sa.WEBPort != 80 {
		t.Fatalf("unexpected StreamAccess: %+v", sa)
	}
	sa2, err := c.SetStreamAccess(ctx, StreamAccessUpdate{RTSPClientNumber: intPtr(12)})
	if err != nil {
		t.Fatalf("SetStreamAccess: %v", err)
	}
	if sa2.RTSPClientNumber != 12 || sa2.VideoPort != 554 {
		t.Fatalf("unexpected updated StreamAccess: %+v", sa2)
	}

	// P2P GET 315 + SET 335: ZERO raw password exposure in JSON!
	p2p, err := c.GetP2PConfig(ctx)
	if err != nil {
		t.Fatalf("GetP2PConfig: %v", err)
	}
	if !p2p.Enable || !p2p.HasPassword || p2p.User != "33292698" {
		t.Fatalf("unexpected P2PConfig: %+v", p2p)
	}
	rawJSON, err := json.Marshal(p2p)
	if err != nil {
		t.Fatalf("json.Marshal(p2p): %v", err)
	}
	if strings.Contains(string(rawJSON), sampleP2PCred) || strings.Contains(strings.ToLower(string(rawJSON)), "passwd") {
		t.Fatalf("SECURITY VIOLATION: P2P JSON leaked secret: %s", string(rawJSON))
	}
	// Updating Enable without Passwd preserves existing Passwd on wire.
	if _, err := c.SetP2PConfig(ctx, P2PUpdate{Enable: boolPtr(false)}); err != nil {
		t.Fatalf("SetP2PConfig: %v", err)
	}
	srv.mu.Lock()
	s335 := srv.lastSet335
	srv.mu.Unlock()
	if !strings.Contains(s335, `Enable="0"`) || !strings.Contains(s335, sampleP2PCred) || !strings.Contains(s335, `P2PExtra="stay"`) {
		t.Fatalf("SET 335 did not preserve Passwd/extra attrs: %s", s335)
	}
}

func TestSystemTimeMaintainUsersStorageAndReboot(t *testing.T) {
	ctx := context.Background()
	srv := newMockSeetongServer(t, "TR38Y51")
	host, port := srv.hostPort()
	c := New(host, port, sampleUser, sampleCred, 5*time.Second)
	defer c.Close()

	// Capabilities (1020 + 1030 + 1031) & UptimeTemp (207).
	caps, err := c.GetCapabilities(ctx)
	if err != nil {
		t.Fatalf("GetCapabilities: %v", err)
	}
	if !caps.NoLocalStorage || !caps.NoPictureCapture || caps.IPCType != 101 || caps.DevType != 4 || caps.Media == nil {
		t.Fatalf("unexpected DeviceCapabilities: %+v", caps)
	}
	ut, err := c.GetUptimeTemp(ctx)
	if err != nil {
		t.Fatalf("GetUptimeTemp: %v", err)
	}
	if ut.UptimeSeconds != 93600 || !ut.HasTemperature || ut.TemperatureC != 72.5 {
		t.Fatalf("unexpected UptimeTemp: %+v", ut)
	}

	// TimeConfig GET (202 + 1048) & SET (222 + 1005 with TimeZone=1140).
	tc, err := c.GetTimeConfig(ctx)
	if err != nil {
		t.Fatalf("GetTimeConfig: %v", err)
	}
	if tc.TimeZone != 1140 || tc.OffsetMinutes != 420 || tc.Time != "2026-12-07 11:05:00" {
		t.Fatalf("unexpected TimeConfig: %+v", tc)
	}
	tc2, err := c.SetTimeConfig(ctx, TimeUpdate{
		TimeMode:      strPtr("NTP"),
		OffsetMinutes: intPtr(420), // UTC+7 -> 1140
		Time:          strPtr("2026-12-07 12:00:00"),
		NTPServer:     strPtr("time.google.com"),
	})
	if err != nil {
		t.Fatalf("SetTimeConfig: %v", err)
	}
	if tc2.TimeZone != 1140 || tc2.NTPServer != "time.google.com" {
		t.Fatalf("unexpected updated TimeConfig: %+v", tc2)
	}
	srv.mu.Lock()
	s222, c1005 := srv.lastSet222, srv.lastCtrl05
	srv.mu.Unlock()
	if !strings.Contains(s222, `TimeZone="1140"`) || !strings.Contains(s222, `TimeExtra="keep"`) || !strings.Contains(c1005, `TimeZone="1140"`) {
		t.Fatalf("SET 222 / CTRL 1005 unexpected: 222=%s 1005=%s", s222, c1005)
	}

	// MaintainConfig GET 206 + SET 228.
	m, err := c.GetMaintain(ctx)
	if err != nil {
		t.Fatalf("GetMaintain: %v", err)
	}
	if !m.Enable || m.Day != 7 || m.Time != "03:30:00" {
		t.Fatalf("unexpected MaintainConfig: %+v", m)
	}
	m2, err := c.SetMaintain(ctx, MaintainConfig{Enable: true, Day: 1, Time: "04:00:00"})
	if err != nil {
		t.Fatalf("SetMaintain: %v", err)
	}
	if m2.Day != 1 || m2.Time != "04:00:00" {
		t.Fatalf("unexpected updated MaintainConfig: %+v", m2)
	}

	// GetUsers redacts passwords completely; ChangePassword preserves other accounts.
	users, err := c.GetUsers(ctx)
	if err != nil {
		t.Fatalf("GetUsers: %v", err)
	}
	if len(users) != 2 || !users[0].HasPassword {
		t.Fatalf("unexpected users: %+v", users)
	}
	usersJSON, _ := json.Marshal(users)
	if strings.Contains(string(usersJSON), sampleCred) || strings.Contains(string(usersJSON), sampleGuestCred) {
		t.Fatalf("SECURITY VIOLATION: GetUsers leaked credential: %s", string(usersJSON))
	}
	if err := c.ChangePassword(ctx, sampleUser, sampleUpdatedCred); err != nil {
		t.Fatalf("ChangePassword: %v", err)
	}
	srv.mu.Lock()
	s223 := srv.lastSet223
	srv.mu.Unlock()
	if !strings.Contains(s223, `Username="viewer"`) || !strings.Contains(s223, sampleGuestCred) || !strings.Contains(s223, `Perm="all"`) {
		t.Fatalf("SET 223 did not preserve sibling account/attrs: %s", s223)
	}
	// Verify client updated its own stored credential and can fresh-login cleanly!
	if err := c.Login(ctx); err != nil {
		t.Fatalf("Login after ChangePassword failed: %v", err)
	}

	// GetStorageInfo: NO_LOCAL_STOARGE (-1) -> clean empty non-nil slice.
	stEmpty, err := c.GetStorageInfo(ctx)
	if err != nil {
		t.Fatalf("GetStorageInfo(-1): %v", err)
	}
	if stEmpty == nil || len(stEmpty) != 0 {
		t.Fatalf("expected non-nil empty storage slice, got %#v", stEmpty)
	}

	// GetStorageInfo: mounted SD card fixture.
	srv.mu.Lock()
	srv.storageFlag = 0
	srv.storageXML = `<StorageInfo><DeviceInfo DevName="/dev/mmcblk0p1" Mounted="1" Total="60906" Used="15226" Free="45680" Percent="25"/></StorageInfo>`
	srv.mu.Unlock()
	stSD, err := c.GetStorageInfo(ctx)
	if err != nil {
		t.Fatalf("GetStorageInfo(SD): %v", err)
	}
	if len(stSD) != 1 || stSD[0].DevName != "/dev/mmcblk0p1" || !stSD[0].Mounted || stSD[0].Total != 60906 || stSD[0].Percent != 25 {
		t.Fatalf("unexpected SD StorageInfo: %+v", stSD)
	}

	// Reboot CTRL 1007.
	if err := c.Reboot(ctx); err != nil {
		t.Fatalf("Reboot: %v", err)
	}
	srv.mu.Lock()
	rebooted := srv.rebooted
	srv.mu.Unlock()
	if !rebooted {
		t.Fatalf("mock did not receive CTRL 1007 reboot")
	}
}

func TestMotionAlarmsAndPTZ(t *testing.T) {
	ctx := context.Background()
	srv := newMockSeetongServer(t, "TR38Y22")
	host, port := srv.hostPort()
	c := New(host, port, sampleUser, sampleCred, 5*time.Second)
	defer c.Close()

	// Motion GET 802 + SET 822 preserving EnableTimeList & AlarmAction.
	mot, err := c.GetMotionConfig(ctx)
	if err != nil {
		t.Fatalf("GetMotionConfig: %v", err)
	}
	if !mot.Enable || mot.GridCols != 4 || mot.GridRows != 3 || mot.Sensitivity != 60 {
		t.Fatalf("unexpected MotionConfig: %+v", mot)
	}
	newGrid := [][]bool{
		{true, false, true, false},
		{false, true, false, true},
		{true, true, true, true},
	}
	mot2, err := c.SetMotionConfig(ctx, MotionUpdate{
		SoundAlarm:  boolPtr(true),
		Sensitivity: intPtr(80),
		Grid:        newGrid,
	})
	if err != nil {
		t.Fatalf("SetMotionConfig: %v", err)
	}
	if !mot2.SoundAlarm || mot2.Sensitivity != 80 || mot2.BlockConfig != "101001011111" {
		t.Fatalf("unexpected updated MotionConfig: %+v", mot2)
	}
	srv.mu.Lock()
	s822 := srv.lastSet822
	srv.mu.Unlock()
	if !strings.Contains(s822, `<EnableTimeList>`) || !strings.Contains(s822, `<AlarmAction `) || !strings.Contains(s822, `MotionExtra="keep"`) {
		t.Fatalf("SET 822 dropped schedule/action children: %s", s822)
	}

	// SubscribeAlarms + ParseAlarmReport.
	if err := c.SubscribeAlarms(ctx); err != nil {
		t.Fatalf("SubscribeAlarms: %v", err)
	}
	repOn, err := ParseAlarmReport(BuildEnvelope(MsgTypeAlarmReport, CodeReportAlarm, 0, 0, "", `<ALARM_INFO Alarm_code="40" Alarm_data="HumanFormAlarmOn"/>`))
	if err != nil || !repOn.IsHumanForm() || !repOn.IsActive() {
		t.Fatalf("ParseAlarmReport(On) = %+v, err=%v", repOn, err)
	}
	repOff, err := ParseAlarmReport([]byte(`<ALARM_INFO Alarm_code="40" Alarm_data="HumanFormAlarmOff"/>`))
	if err != nil || !repOff.IsHumanForm() || repOff.IsActive() {
		t.Fatalf("ParseAlarmReport(Off) = %+v, err=%v", repOff, err)
	}

	// PTZMove commands & aliases.
	if err := c.PTZMove(ctx, "LeftUp", 6, 5); err != nil {
		t.Fatalf("PTZMove LeftUp: %v", err)
	}
	srv.mu.Lock()
	ptz := srv.lastPTZ
	srv.mu.Unlock()
	if ptz != `<xml><cmd>left_up</cmd><panspeed>6</panspeed><tiltspeed>5</tiltspeed></xml>` {
		t.Fatalf("unexpected PTZ XML: %s", ptz)
	}
	if err := c.PTZMove(ctx, "callpreset", 12, 0); err != nil {
		t.Fatalf("PTZMove callpreset: %v", err)
	}
	srv.mu.Lock()
	ptz = srv.lastPTZ
	srv.mu.Unlock()
	if ptz != `<xml><cmd>callpreset</cmd><panspeed>12</panspeed><tiltspeed>0</tiltspeed></xml>` {
		t.Fatalf("unexpected preset PTZ XML: %s", ptz)
	}
	if err := c.PTZMove(ctx, "stop", 4, 4); err != nil {
		t.Fatalf("PTZMove stop: %v", err)
	}
	if err := c.PTZMove(ctx, "unknown_cmd", 4, 4); !errors.Is(err, ErrInvalidParam) {
		t.Fatalf("expected ErrInvalidParam on unknown PTZ cmd, got %v", err)
	}
}

func TestRTSPPathHTTPBannerSnapshotAndDiscovery(t *testing.T) {
	// BuildRTSPPath MD5 verification.
	sum := md5.Sum([]byte(sampleCred))
	wantMD5 := hex.EncodeToString(sum[:])
	mainPath := BuildRTSPPath(sampleUser, sampleCred, 0)
	subPath := BuildRTSPPath(sampleUser, sampleCred, 1)
	if mainPath != fmt.Sprintf("/mpeg4?username=%s&password=%s", sampleUser, wantMD5) {
		t.Fatalf("main RTSP path = %q", mainPath)
	}
	if subPath != fmt.Sprintf("/mpeg4cif?username=%s&password=%s", sampleUser, wantMD5) {
		t.Fatalf("sub RTSP path = %q", subPath)
	}

	// ProbeHTTPBanner matches Server: TpseeCAM even on 404 (TR38Y51 stripped UI).
	tsOK := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Server", "TpseeCAM")
		w.WriteHeader(http.StatusNotFound)
	}))
	defer tsOK.Close()
	if !ProbeHTTPBanner(context.Background(), tsOK.URL) {
		t.Fatalf("ProbeHTTPBanner failed on Server: TpseeCAM (404)")
	}

	tsOther := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Server", "nginx/1.24")
		w.WriteHeader(http.StatusOK)
	}))
	defer tsOther.Close()
	if ProbeHTTPBanner(context.Background(), tsOther.URL) {
		t.Fatalf("ProbeHTTPBanner falsely matched nginx")
	}

	// Snapshot fallback (/mpeg4cif -> /mpeg4) & stderr credential redaction.
	c := New("192.168.1.181", DefaultPort, sampleUser, sampleCred, 3*time.Second)
	var triedURLs []string
	c.snapshotFunc = func(ctx context.Context, host, rtspURL string) ([]byte, error) {
		triedURLs = append(triedURLs, rtspURL)
		if strings.Contains(rtspURL, "/mpeg4cif") {
			return nil, fmt.Errorf("sub stream failed: %s", sanitizeSnapshotStderr([]byte("error opening "+rtspURL), 200))
		}
		return []byte{0xFF, 0xD8, 0xFF, 0xD9}, nil
	}
	jpeg, err := c.Snapshot(context.Background(), 0, 0)
	if err != nil || len(jpeg) != 4 {
		t.Fatalf("Snapshot fallback failed: len=%d err=%v", len(jpeg), err)
	}
	if len(triedURLs) != 2 || !strings.Contains(triedURLs[0], "/mpeg4cif") || !strings.Contains(triedURLs[1], "/mpeg4?") {
		t.Fatalf("unexpected snapshot stream sequence: %v", triedURLs)
	}
	redacted := sanitizeSnapshotStderr([]byte("rtsp://192.168.1.181:554"+subPath+" Connection refused"), 300)
	if strings.Contains(redacted, wantMD5) || strings.Contains(redacted, sampleUser) {
		t.Fatalf("SECURITY VIOLATION: snapshot stderr leaked credentials: %s", redacted)
	}

	// UDP 3001 ParseSearchReply: TR38Y22 raw XML, TR38Y51 framed XML, and echo rejection.
	replyTR38Y22 := BuildEnvelope(MsgTypeSearchIPC, CodeSearchReply, 0, 0, "",
		`<DeviceInfo DeviceType="IPC" DeviceModule="TR38Y22" SerialNumber="0C02AFE9E70D3AD4" DevID="33292698" OsdStr="43616d6572613031" FileSystemVersion="V1.0.1.203 build 2024-03-04 17:59:14"/>`+
			`<LANConfig MacAddress="AA:BB:CC:DD:EE:01" IPAddress="192.168.1.150" Netmask="255.255.255.0" Gateway="192.168.1.1"/>`+
			`<StreamAccess PTZPort="8091" WEBPort="80" VideoPort="554"/>`)
	dev1, err := ParseSearchReply(replyTR38Y22)
	if err != nil {
		t.Fatalf("ParseSearchReply(TR38Y22): %v", err)
	}
	if dev1.IP != "192.168.1.150" || dev1.MAC != "aa:bb:cc:dd:ee:01" ||
		dev1.DeviceModule != "TR38Y22" || dev1.SerialNumber != "0C02AFE9E70D3AD4" ||
		dev1.DevID != "33292698" || dev1.PTZPort != 8091 || dev1.WEBPort != 80 ||
		dev1.OSDTitle != "Camera01" {
		t.Fatalf("unexpected TR38Y22 search reply: %+v", dev1)
	}

	// Binary-framed TR38Y51 reply (empty DevID).
	replyTR38Y51Body := BuildEnvelope(MsgTypeSearchIPC, CodeSearchReply, 0, 0, "",
		`<DeviceInfo DeviceType="IPC" DeviceModule="TR38Y51" SerialNumber="0CCCE5AAAA853ED4" DevID="" OsdStr="42616e203035" FileSystemVersion="V1.0.3.201 build 2025-09-29 19:14:30"/>`+
			`<LANConfig MacAddress="AA:BB:CC:DD:EE:02" IPAddress="192.168.1.205"/>`+
			`<StreamAccess PTZPort="8091" WEBPort="80"/>`)
	var framedBuf bytes.Buffer
	_ = WriteFrame(&framedBuf, replyTR38Y51Body)
	dev2, err := ParseSearchReply(framedBuf.Bytes())
	if err != nil {
		t.Fatalf("ParseSearchReply(TR38Y51 framed): %v", err)
	}
	if dev2.DeviceModule != "TR38Y51" || dev2.DevID != "" || dev2.OSDTitle != "Ban 05" || dev2.IP != "192.168.1.205" {
		t.Fatalf("unexpected TR38Y51 search reply: %+v", dev2)
	}

	// Echoed Msg_code="1" search probe must be rejected cleanly.
	if _, err := ParseSearchReply(BuildSearchPacket()); err == nil {
		t.Fatalf("expected ParseSearchReply to ignore echoed Msg_code=1 probe")
	}
}

func TestConcurrentRPCSerializationAndDialContext(t *testing.T) {
	srv := newMockSeetongServer(t, "TR38Y22")
	srv.pushHeartbeat = true
	host, port := srv.hostPort()

	c := New(host, port, sampleUser, sampleCred, 5*time.Second)
	defer c.Close()

	var dialHits atomic.Int32
	c.SetDialContext(func(ctx context.Context, network, addr string) (net.Conn, error) {
		dialHits.Add(1)
		var d net.Dialer
		return d.DialContext(ctx, network, addr)
	})

	ctx := context.Background()
	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			switch idx % 4 {
			case 0:
				if _, err := c.GetVersionInfo(ctx); err != nil {
					errs <- err
				}
			case 1:
				if _, err := c.GetSerialNumber(ctx); err != nil {
					errs <- err
				}
			case 2:
				if _, err := c.GetMediaConfig(ctx); err != nil {
					errs <- err
				}
			case 3:
				if _, err := c.GetUptimeTemp(ctx); err != nil {
					errs <- err
				}
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent RPC error: %v", err)
	}
	if dialHits.Load() != 1 {
		t.Fatalf("expected single shared TCP 8091 session (1 dial), got %d", dialHits.Load())
	}
}

func TestEdgeCasesFallbackCapFormatsAndCredRedaction(t *testing.T) {
	ctx := context.Background()
	srv := newMockSeetongServer(t, "TR38Y22")
	srv.rejectGet500 = true
	host, port := srv.hostPort()

	c := New(host, port, sampleUser, sampleCred, 5*time.Second)
	defer c.Close()

	// GET 500 fails (-1) -> GetMediaConfig cleanly falls back to GET 501 + GET 502.
	mc, err := c.GetMediaConfig(ctx)
	if err != nil {
		t.Fatalf("GetMediaConfig fallback 501+502: %v", err)
	}
	if len(mc.Encode.Streams) != 2 || mc.Audio == nil {
		t.Fatalf("fallback MediaConfig incomplete: %+v", mc)
	}

	// Sub-stream SmartCodec=true sets EncodeFormat="H265+" and H265subplus="1".
	subPlus, err := c.SetVideoEncode(ctx, 1, VideoEncodeUpdate{
		EncodeFormat: strPtr("H.265"),
		SmartCodec:   boolPtr(true),
	})
	if err != nil {
		t.Fatalf("SetVideoEncode sub SmartCodec: %v", err)
	}
	if !subPlus.Advance.H265SubPlus {
		t.Fatalf("expected H265SubPlus=true, got %+v", subPlus.Advance)
	}

	// Hostile SET 223 error echoing body must NEVER leak new credential in error string.
	srv.mu.Lock()
	srv.rejectSet223Echo = true
	srv.mu.Unlock()
	err = c.ChangePassword(ctx, sampleUser, sampleUpdatedCred)
	if err == nil {
		t.Fatalf("expected error on rejected SET 223")
	}
	if strings.Contains(err.Error(), sampleUpdatedCred) {
		t.Fatalf("SECURITY VIOLATION: ChangePassword error leaked credential: %v", err)
	}

	// Alternative dual-stream CapList matrix format ("2560X1440+448P:20,20;1080P+D1:30,25").
	altCap, err := ParseMediaCapability([]byte(
		`<VideoCap EncodeFormat="H264,H265,H265+" CapList="2560X1440+448P:20,20;1080P+D1:30,25"/>` +
			`<AudioCap EncodeType="G.711" SampleRate="8000" BitRate="64000" Channel="1"/>`,
	))
	if err != nil {
		t.Fatalf("ParseMediaCapability dual-stream matrix: %v", err)
	}
	if fps, ok := altCap.MaxFPSForResolution(0, 1920, 1080); !ok || fps != 30 {
		t.Fatalf("dual-stream 1080P maxFPS = (%d, %v), want (30, true)", fps, ok)
	}
	if fps, ok := altCap.MaxFPSForResolution(1, 704, 576); !ok || fps != 25 {
		t.Fatalf("dual-stream D1 maxFPS = (%d, %v), want (25, true)", fps, ok)
	}
}

// Live-captured wire XML fixtures from real TR38Y22 (NT9856x) and TR38Y51
// (Hi3516CV610) hardware — zero credentials or secrets.
const (
	liveTR38Y22MediaCapXML = `<RESPONSE_PARAM>` +
		`<VideoCap CapList="2560X1440,H265,0,3000,500,8000,20,7,20,1,1;2304X1296,H265,0,2500,500,8000,20,7,20,1,0;1080P,H265,0,2000,500,8000,25,7,30,1,0;960P,H265,0,2000,200,8000,25,7,30,1,0;720P,H265,0,1500,100,6000,25,7,30,1,0;2560X1440,H264,0,3000,500,8000,20,7,20,1,0;2304X1296,H264,0,2500,500,8000,20,7,20,1,0;1080P,H264,0,2000,500,8000,25,7,30,1,0;960P,H264,0,2000,200,8000,25,7,30,1,0;720P,H264,0,1500,100,6000,25,7,30,1,0;2560X1440,H265+,0,3000,500,8000,20,7,20,1,0;2304X1296,H265+,0,2500,500,8000,20,7,20,1,0;1080P,H265+,0,2000,500,8000,25,7,30,1,0;960P,H265+,0,2000,200,8000,25,7,30,1,0;720P,H265+,0,1500,100,5000,25,7,30,1,0;D1,H265,1,500,50,2000,20,7,30,0,0;448P,H265,1,500,50,2000,20,7,30,0,0;VGA,H265,1,500,50,2000,20,7,30,0,0;640X360,H265,1,500,50,2000,20,7,30,0,1;CIF,H265,1,200,50,2000,20,7,30,0,0;D1,H264,1,500,50,2000,20,7,30,0,0;448P,H264,1,500,50,2000,20,7,30,0,0;VGA,H264,1,500,50,2000,20,7,30,0,0;640X360,H264,1,500,50,2000,20,7,30,0,0;CIF,H264,1,200,50,2000,20,7,30,0,0;D1,H265+,1,500,50,2000,20,7,30,0,0;448P,H265+,1,500,50,2000,20,7,30,0,0;VGA,H265+,1,500,50,2000,20,7,30,0,0;640X360,H265+,1,500,50,2000,20,7,30,0,0;CIF,H265+,1,200,50,2000,20,7,30,0,0;" ` +
		`CapListV2="1,2560X1440,H265,0,3000,500,8000,20,7,20,1,1,VBR,40,+20+21+22+23;2,2304X1296,H265,0,2500,500,8000,20,7,20,1,0,VBR,40,+20+21+22+23;3,1080P,H265,0,2000,500,8000,25,7,30,1,0,VBR,50,+20+21+22+23;4,960P,H265,0,2000,200,8000,25,7,30,1,0,VBR,50,+20+21+22+23;5,720P,H265,0,1500,100,6000,25,7,30,1,0,VBR,50,+20+21+22+23;6,2560X1440,H264,0,3000,500,8000,20,7,20,1,0,VBR,40,+25+26+27+28;7,2304X1296,H264,0,2500,500,8000,20,7,20,1,0,VBR,40,+25+26+27+28;8,1080P,H264,0,2000,500,8000,25,7,30,1,0,VBR,50,+25+26+27+28;9,960P,H264,0,2000,200,8000,25,7,30,1,0,VBR,50,+25+26+27+28;10,720P,H264,0,1500,100,6000,25,7,30,1,0,VBR,50,+25+26+27+28;11,2560X1440,H265+,0,3000,500,8000,20,7,20,1,0,VBR,40,+30+31+32+33;12,2304X1296,H265+,0,2500,500,8000,20,7,20,1,0,VBR,40,+30+31+32+33;13,1080P,H265+,0,2000,500,8000,25,7,30,1,0,VBR,50,+30+31+32+33;14,960P,H265+,0,2000,200,8000,25,7,30,1,0,VBR,50,+30+31+32+33;15,720P,H265+,0,1500,100,5000,25,7,30,1,0,VBR,50,+30+31+32+33;20,D1,H265,1,500,50,2000,20,7,30,0,0,VBR,40,NULL;21,448P,H265,1,500,50,2000,20,7,30,0,0,VBR,40,NULL;22,VGA,H265,1,500,50,2000,20,7,30,0,0,VBR,40,NULL;23,640X360,H265,1,500,50,2000,20,7,30,0,1,VBR,40,NULL;24,CIF,H265,1,200,50,2000,20,7,30,0,0,VBR,40,NULL;25,D1,H264,1,500,50,2000,20,7,30,0,0,VBR,40,NULL;26,448P,H264,1,500,50,2000,20,7,30,0,0,VBR,40,NULL;27,VGA,H264,1,500,50,2000,20,7,30,0,0,VBR,40,NULL;28,640X360,H264,1,500,50,2000,20,7,30,0,0,VBR,40,NULL;29,CIF,H264,1,200,50,2000,20,7,30,0,0,VBR,40,NULL;30,D1,H265+,1,500,50,2000,20,7,30,0,0,VBR,40,NULL;31,448P,H265+,1,500,50,2000,20,7,30,0,0,VBR,40,NULL;32,VGA,H265+,1,500,50,2000,20,7,30,0,0,VBR,40,NULL;33,640X360,H265+,1,500,50,2000,20,7,30,0,0,VBR,40,NULL;34,CIF,H265+,1,200,50,2000,20,7,30,0,0,VBR,40,NULL;"/>` +
		`<AudioCap CapList="G.711,1,16,8,64,1;"/>` +
		`<VideoBestParameter CapList="0,H265+,2560X1440,VBR,80,3000,20;1,H265+,448P,VBR,80,500,20;"/>` +
		`</RESPONSE_PARAM>`

	liveTR38Y51MediaCapXML = `<RESPONSE_PARAM>` +
		`<VideoCap CapList="2560X1440,H265,0,3000,500,8000,20,7,25,1,0;2304X1296,H265,0,2500,500,8000,20,7,25,1,0;1080P,H265,0,2000,500,8000,20,7,25,1,0;960P,H265,0,2000,200,8000,20,7,25,1,0;720P,H265,0,1500,100,6000,20,7,25,1,0;2560X1440,H264,0,3000,500,8000,20,7,25,1,0;2304X1296,H264,0,2500,500,8000,20,7,25,1,0;1080P,H264,0,2000,500,8000,20,7,25,1,0;960P,H264,0,2000,200,8000,20,7,25,1,0;720P,H264,0,1500,100,6000,20,7,25,1,0;2560X1440,H265+,0,3000,500,8000,20,7,25,1,1;2304X1296,H265+,0,2500,500,8000,20,7,25,1,0;1080P,H265+,0,2000,500,8000,20,7,25,1,0;960P,H265+,0,2000,200,8000,20,7,25,1,0;720P,H265+,0,1500,100,5000,20,7,25,1,0;448P,H265,1,500,50,2000,20,7,25,0,0;VGA,H265,1,500,50,2000,20,7,25,0,0;640X360,H265,1,500,50,2000,20,7,25,0,0;CIF,H265,1,200,50,2000,20,7,25,0,0;448P,H264,1,500,50,2000,20,7,25,0,0;VGA,H264,1,500,50,2000,20,7,25,0,0;640X360,H264,1,500,50,2000,20,7,25,0,0;CIF,H264,1,200,50,2000,20,7,25,0,0;448P,H265+,1,500,50,2000,20,7,25,0,1;VGA,H265+,1,500,50,2000,20,7,25,0,0;640X360,H265+,1,500,50,2000,20,7,25,0,0;CIF,H265+,1,200,50,2000,20,7,25,0,0;" ` +
		`CapListV2="1,2560X1440,H265,0,3000,500,8000,20,7,25,1,0,VBR,80,+20+21+22+23;2,2304X1296,H265,0,2500,500,8000,20,7,25,1,0,VBR,80,+20+21+22+23;3,1080P,H265,0,2000,500,8000,20,7,25,1,0,VBR,80,+20+21+22+23;4,960P,H265,0,2000,200,8000,20,7,25,1,0,VBR,80,+20+21+22+23;5,720P,H265,0,1500,100,6000,20,7,25,1,0,VBR,80,+20+21+22+23;6,2560X1440,H264,0,3000,500,8000,20,7,25,1,0,VBR,80,+25+26+27+28;7,2304X1296,H264,0,2500,500,8000,20,7,25,1,0,VBR,80,+25+26+27+28;8,1080P,H264,0,2000,500,8000,20,7,25,1,0,VBR,80,+25+26+27+28;9,960P,H264,0,2000,200,8000,20,7,25,1,0,VBR,80,+25+26+27+28;10,720P,H264,0,1500,100,6000,20,7,25,1,0,VBR,80,+25+26+27+28;11,2560X1440,H265+,0,3000,500,8000,20,7,25,1,1,VBR,80,+30+31+32+33;12,2304X1296,H265+,0,2500,500,8000,20,7,25,1,0,VBR,80,+30+31+32+33;13,1080P,H265+,0,2000,500,8000,20,7,25,1,0,VBR,80,+30+31+32+33;14,960P,H265+,0,2000,200,8000,20,7,25,1,0,VBR,80,+30+31+32+33;15,720P,H265+,0,1500,100,5000,20,7,25,1,0,VBR,80,+30+31+32+33;21,448P,H265,1,500,50,2000,20,7,25,0,0,VBR,80,NULL;22,VGA,H265,1,500,50,2000,20,7,25,0,0,VBR,80,NULL;23,640X360,H265,1,500,50,2000,20,7,25,0,0,VBR,80,NULL;24,CIF,H265,1,200,50,2000,20,7,25,0,0,VBR,80,NULL;26,448P,H264,1,500,50,2000,20,7,25,0,0,VBR,80,NULL;27,VGA,H264,1,500,50,2000,20,7,25,0,0,VBR,80,NULL;28,640X360,H264,1,500,50,2000,20,7,25,0,0,VBR,80,NULL;29,CIF,H264,1,200,50,2000,20,7,25,0,0,VBR,80,NULL;31,448P,H265+,1,500,50,2000,20,7,25,0,1,VBR,80,NULL;32,VGA,H265+,1,500,50,2000,20,7,25,0,0,VBR,80,NULL;33,640X360,H265+,1,500,50,2000,20,7,25,0,0,VBR,80,NULL;34,CIF,H265+,1,200,50,2000,20,7,25,0,0,VBR,80,NULL;"/>` +
		`<AudioCap CapList="G.711,1,16,8,64,1;"/>` +
		`<VideoBestParameter CapList="0,H265+,2560X1440,VBR,80,3000,20;1,H265+,448P,VBR,80,500,20;"/>` +
		`</RESPONSE_PARAM>`

	liveFlatMaskZeroXML = `<Mask>` +
		`<MainStream Area1PosX="0" Area1PosY="0" Area1Width="0" Area1Height="0" Area2PosX="0" Area2PosY="0" Area2Width="0" Area2Height="0" Area3PosX="0" Area3PosY="0" Area3Width="0" Area3Height="0" Area4PosX="0" Area4PosY="0" Area4Width="0" Area4Height="0"/>` +
		`<SubStream Area1PosX="0" Area1PosY="0" Area1Width="0" Area1Height="0" Area2PosX="0" Area2PosY="0" Area2Width="0" Area2Height="0" Area3PosX="0" Area3PosY="0" Area3Width="0" Area3Height="0" Area4PosX="0" Area4PosY="0" Area4Width="0" Area4Height="0"/>` +
		`</Mask>`

	// Native 2560x1440 MainStream / 640x360 SubStream pixel coordinates matching
	// canonical 704x576 PAL zones (64,48,160,120) and (320,240,100,80).
	liveFlatMaskActiveXML = `<Mask>` +
		`<MainStream Area1PosX="233" Area1PosY="120" Area1Width="582" Area1Height="300" Area2PosX="0" Area2PosY="0" Area2Width="0" Area2Height="0" Area3PosX="1164" Area3PosY="600" Area3Width="363" Area3Height="200" Area4PosX="0" Area4PosY="0" Area4Width="0" Area4Height="0"/>` +
		`<SubStream Area1PosX="58" Area1PosY="30" Area1Width="146" Area1Height="75" Area2PosX="0" Area2PosY="0" Area2Width="0" Area2Height="0" Area3PosX="291" Area3PosY="150" Area3Width="91" Area3Height="50" Area4PosX="0" Area4PosY="0" Area4Width="0" Area4Height="0"/>` +
		`</Mask>`

	liveTR38Y22SysConfigXML = `<RESPONSE_PARAM SystemConfigString=" + audio_support + no_picture_capture + no_record + front_replay + media_capabiltiy + profile_setting + system_maitain + linkdown_record + LONG_TITLE + timezone_halfhour + MEDIA_ADVANCE_CONFIG_SUPPORT + dst_support + no_adsl + no_platform + no_ddns + no_videolostalarm + no_log + WITHOUT_ACTIVE_IRCUT + fw_update_v1 + ALL_NET_CONNECT + new_time_synchronize + NETWORK_MTU_ADD + RTP_PACKET_SIZE_ADD + p2p_cfg_support + p2p_function_config + no_udp_transport + MOTION_DETECT_22X18_BLOCK_ADD + SUPPORT_GB28181 + NO_LOCAL_STOARGE + TransparentUploadAudioFile + H265PLUS_ADD + H265SUBPLUS_ADD + RESTORE_WITHOUT_IP + week_display + video_defog + IRCut_Delag_Time + SUPPORT_SCHEDULE_CAPTURE + LightAudioAlarmCtrl"/>`
	liveTR38Y51SysConfigXML = `<RESPONSE_PARAM SystemConfigString=" + audio_support + no_picture_capture + no_record + front_replay + media_capabiltiy + profile_setting + system_maitain + linkdown_record + LONG_TITLE + timezone_halfhour + MEDIA_ADVANCE_CONFIG_SUPPORT + dst_support + no_adsl + no_platform + no_ddns + no_videolostalarm + no_log + WITHOUT_ACTIVE_IRCUT + fw_update_v1 + ALL_NET_CONNECT + new_time_synchronize + NETWORK_MTU_ADD + RTP_PACKET_SIZE_ADD + p2p_cfg_support + p2p_function_config + no_udp_transport + MOTION_DETECT_22X18_BLOCK_ADD + SUPPORT_GB28181 + EXPSOURE_SEMIAUTO_MODE + NO_LOCAL_STOARGE + TransparentUploadAudioFile + H265PLUS_ADD + H265SUBPLUS_ADD + RESTORE_WITHOUT_IP + week_display + video_defog + IRCut_Delag_Time + SUPPORT_SCHEDULE_CAPTURE + LightAudioAlarmCtrl" />`
)

func TestLiveWireFixturesMediaCapTR38Y22AndTR38Y51(t *testing.T) {
	// Bug #1: real TR38Y22 & TR38Y51 CTRL 1031 wire XML (both CapListV2 and CapList-only).
	for _, tc := range []struct {
		name         string
		xml          string
		wantMainCnt  int
		wantSubCnt   int
		want4MPFPS   int
		want1080FPS  int
		wantSubFPS   int
		wantMainMax  int
		wantMainDefB int
		wantSubDefB  int
	}{
		{
			name:         "TR38Y22_CapListV2",
			xml:          liveTR38Y22MediaCapXML,
			wantMainCnt:  5,
			wantSubCnt:   5,
			want4MPFPS:   20,
			want1080FPS:  30,
			wantSubFPS:   30,
			wantMainMax:  30,
			wantMainDefB: 3000,
			wantSubDefB:  500,
		},
		{
			name:         "TR38Y51_CapListV2",
			xml:          liveTR38Y51MediaCapXML,
			wantMainCnt:  5,
			wantSubCnt:   4,
			want4MPFPS:   25,
			want1080FPS:  25,
			wantSubFPS:   25,
			wantMainMax:  25,
			wantMainDefB: 3000,
			wantSubDefB:  500,
		},
		{
			name: "TR38Y22_CapList_11col_only",
			xml: `<RESPONSE_PARAM>` +
				`<VideoCap CapList="2560X1440,H265,0,3000,500,8000,20,7,20,1,1;1080P,H264,0,2000,500,8000,25,7,30,1,0;720P,H265+,0,1500,100,5000,25,7,30,1,0;D1,H265,1,500,50,2000,20,7,30,0,0;640X360,H265+,1,500,50,2000,20,7,30,0,1;"/>` +
				`<AudioCap CapList="G.711,1,16,8,64,1;"/>` +
				`<VideoBestParameter CapList="0,H265+,2560X1440,VBR,80,3000,20;1,H265+,448P,VBR,80,500,20;"/>` +
				`</RESPONSE_PARAM>`,
			wantMainCnt:  3,
			wantSubCnt:   2,
			want4MPFPS:   20,
			want1080FPS:  30,
			wantSubFPS:   30,
			wantMainMax:  30,
			wantMainDefB: 3000,
			wantSubDefB:  500,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mc, err := ParseMediaCapability([]byte(tc.xml))
			if err != nil {
				t.Fatalf("ParseMediaCapability: %v", err)
			}
			if len(mc.Main.Resolutions) != tc.wantMainCnt {
				t.Fatalf("Main resolutions = %d (%+v), want %d", len(mc.Main.Resolutions), mc.Main.Resolutions, tc.wantMainCnt)
			}
			if len(mc.Sub.Resolutions) != tc.wantSubCnt {
				t.Fatalf("Sub resolutions = %d (%+v), want %d", len(mc.Sub.Resolutions), mc.Sub.Resolutions, tc.wantSubCnt)
			}
			// Ensure zero cross-stream leakage (main has only >=720p, sub has only <720p).
			for _, r := range mc.Main.Resolutions {
				if r.Width < 1280 {
					t.Fatalf("sub-stream resolution leaked into Main: %+v", r)
				}
				if r.MinBitrate <= 0 || r.MaxBitrate <= 0 || r.DefaultBitrate <= 0 || r.MinFPS != 7 || r.MaxFPS <= 0 || r.DefaultFPS <= 0 {
					t.Fatalf("Main resolution missing bounds/defaults: %+v", r)
				}
			}
			for _, r := range mc.Sub.Resolutions {
				if r.Width >= 1280 {
					t.Fatalf("main-stream resolution leaked into Sub: %+v", r)
				}
				if r.MinBitrate != 50 || r.MaxBitrate != 2000 || r.DefaultBitrate <= 0 || r.MinFPS != 7 || r.MaxFPS != tc.wantSubFPS || r.DefaultFPS != 20 {
					t.Fatalf("Sub resolution bounds unexpected: %+v", r)
				}
			}

			if mc.Main.MinFPS != 7 || mc.Main.MaxFPS != tc.wantMainMax || mc.Main.DefaultFPS != 20 {
				t.Fatalf("Main FPS bounds = (%d..%d, def=%d)", mc.Main.MinFPS, mc.Main.MaxFPS, mc.Main.DefaultFPS)
			}
			if mc.Main.MinBitrate != 100 || mc.Main.MaxBitrate != 8000 || mc.Main.DefaultBitrate != tc.wantMainDefB {
				t.Fatalf("Main Bitrate bounds = (%d..%d, def=%d)", mc.Main.MinBitrate, mc.Main.MaxBitrate, mc.Main.DefaultBitrate)
			}
			if mc.Sub.MinBitrate != 50 || mc.Sub.MaxBitrate != 2000 || mc.Sub.DefaultBitrate != tc.wantSubDefB {
				t.Fatalf("Sub Bitrate bounds = (%d..%d, def=%d)", mc.Sub.MinBitrate, mc.Sub.MaxBitrate, mc.Sub.DefaultBitrate)
			}

			// Verify codecs on Main (H265, H264, H265+).
			for _, wantCodec := range []string{"H265", "H264", "H265+"} {
				found := false
				for _, c := range mc.Main.Codecs {
					if c == wantCodec {
						found = true
						break
					}
				}
				if !found {
					t.Fatalf("Main.Codecs = %v, missing %q", mc.Main.Codecs, wantCodec)
				}
			}

			if fps, ok := mc.MaxFPSForResolution(0, 2560, 1440); !ok || fps != tc.want4MPFPS {
				t.Fatalf("MaxFPSForResolution(main, 2560x1440) = (%d, %v), want (%d, true)", fps, ok, tc.want4MPFPS)
			}
			if fps, ok := mc.MaxFPSForResolution(0, 1920, 1080); !ok || fps != tc.want1080FPS {
				t.Fatalf("MaxFPSForResolution(main, 1920x1080) = (%d, %v), want (%d, true)", fps, ok, tc.want1080FPS)
			}
			if fps, ok := mc.MaxFPSForResolution(1, 640, 360); !ok || fps != tc.wantSubFPS {
				t.Fatalf("MaxFPSForResolution(sub, 640x360) = (%d, %v), want (%d, true)", fps, ok, tc.wantSubFPS)
			}

			// AudioCap CSV: G.711, 1 ch, 8000 Hz, 64000 bps.
			if len(mc.Audio.Codecs) != 1 || mc.Audio.Codecs[0] != "G.711" ||
				mc.Audio.Channels != 1 ||
				len(mc.Audio.SampleRates) != 1 || mc.Audio.SampleRates[0] != 8000 ||
				len(mc.Audio.BitRates) != 1 || mc.Audio.BitRates[0] != 64000 {
				t.Fatalf("AudioCap mismatch: %+v", mc.Audio)
			}

			// VideoBestParameter CSV: 2 entries (stream 0 + stream 1).
			if len(mc.BestParams) != 2 {
				t.Fatalf("BestParams = %+v, want 2 entries", mc.BestParams)
			}
			bp0, bp1 := mc.BestParams[0], mc.BestParams[1]
			if bp0.Stream != 0 || bp0.Codec != "H265+" || bp0.Resolution != "2560X1440" ||
				bp0.Width != 2560 || bp0.Height != 1440 || bp0.BitRateControl != "VBR" ||
				bp0.Initquant != 80 || bp0.BitRate != 3000 || bp0.FrameRate != 20 {
				t.Fatalf("BestParams[0] mismatch: %+v", bp0)
			}
			if bp1.Stream != 1 || bp1.Codec != "H265+" || bp1.Resolution != "448P" ||
				bp1.Width != 800 || bp1.Height != 448 || bp1.BitRateControl != "VBR" ||
				bp1.Initquant != 80 || bp1.BitRate != 500 || bp1.FrameRate != 20 {
				t.Fatalf("BestParams[1] mismatch: %+v", bp1)
			}
		})
	}
}

func TestLiveWireFixturesPrivacyMaskTimeFlagsAndMaintain(t *testing.T) {
	ctx := context.Background()
	srv := newMockSeetongServer(t, "TR38Y22")

	// Replace mock fixtures with exact live wire captures for Bugs #2, #3 + Quirks #4, #6.
	srv.mu.Lock()
	srv.mediaCapXML = liveTR38Y22MediaCapXML
	srv.capsXML = liveTR38Y22SysConfigXML
	srv.liveTimeXML = `<RESPONSE_PARAM TimeZone="1140" Year="2026" Month="12" Day="7" Hour="11" Minute="24" Second="42" />`
	srv.maintainXML = `<MaintainConfig Enable="0" Day="0" Time=" 0: 0: 0" MaintExtra="stay"/>`
	srv.videoXML = `<Video><Encode><EncodeConfig Stream="1" Resolution="2560X1440" EncodeFormat="H265" BitRateControl="VBR" Initquant="40" BitRate="3000" FrameRate="20"/></Encode>` +
		liveFlatMaskZeroXML + `</Video>`
	srv.mu.Unlock()

	host, port := srv.hostPort()
	c := New(host, port, sampleUser, sampleCred, 5*time.Second)
	defer c.Close()

	// Bug #2a: All-zero flat <Mask> without Enable -> Enabled=false, 0 zones.
	mask0, err := c.GetPrivacyMask(ctx)
	if err != nil {
		t.Fatalf("GetPrivacyMask(zero): %v", err)
	}
	if mask0.Enabled || len(mask0.MainZones) != 0 || len(mask0.SubZones) != 0 {
		t.Fatalf("expected disabled empty mask, got %+v", mask0)
	}

	// Bug #2b: Active flat <Mask> without Enable -> derives Enabled=true, parses Area1 + Area3,
	// and scales native 2560x1440 MainStream / 640x360 SubStream pixels -> canonical 704x576 PAL.
	srv.mu.Lock()
	srv.videoXML = `<Video><Encode><EncodeConfig Stream="1" Resolution="2560X1440" EncodeFormat="H265" BitRateControl="VBR" Initquant="40" BitRate="3000" FrameRate="20"/><EncodeConfig Stream="2" Resolution="640X360" EncodeFormat="H265" BitRateControl="VBR" Initquant="40" BitRate="500" FrameRate="20"/></Encode>` +
		liveFlatMaskActiveXML + `</Video>`
	srv.mu.Unlock()

	maskActive, err := c.GetPrivacyMask(ctx)
	if err != nil {
		t.Fatalf("GetPrivacyMask(active): %v", err)
	}
	if !maskActive.Enabled || maskActive.NativeCanvasW != 2560 || maskActive.NativeCanvasH != 1440 ||
		len(maskActive.MainZones) != 2 || len(maskActive.SubZones) != 2 {
		t.Fatalf("expected enabled 2-zone flat mask (2560x1440 native), got %+v", maskActive)
	}
	if maskActive.MainZones[0] != (PrivacyMaskZone{X: 64, Y: 48, W: 160, H: 120}) ||
		maskActive.MainZones[1] != (PrivacyMaskZone{X: 320, Y: 240, W: 100, H: 80}) {
		t.Fatalf("flat mask zones mismatch: %+v", maskActive.MainZones)
	}

	// Bug #2c: SetPrivacyMask(true, ...) emits flat Area1PosX..Area4Height scaled to native
	// MainStream (2560x1440) and SubStream (640x360) pixels (zero <Area1> child tags).
	// PAL (141, 58, 211, 115) = [20..50% X, 10..30% Y] -> Main (513, 145, 767, 288), Sub (128, 36, 192, 72).
	maskSet, err := c.SetPrivacyMask(ctx, true, []PrivacyMaskZone{
		{X: 141, Y: 58, W: 211, H: 115},
	})
	if err != nil {
		t.Fatalf("SetPrivacyMask(true): %v", err)
	}
	if !maskSet.Enabled || len(maskSet.MainZones) != 1 || len(maskSet.SubZones) != 1 ||
		maskSet.MainZones[0] != (PrivacyMaskZone{X: 141, Y: 58, W: 211, H: 115}) {
		t.Fatalf("unexpected SetPrivacyMask(true) round-trip return: %+v", maskSet)
	}
	srv.mu.Lock()
	sent529On := srv.lastSet529
	srv.mu.Unlock()
	if !strings.Contains(sent529On, `<MainStream Area1PosX="513" Area1PosY="145" Area1Width="767" Area1Height="288"`) ||
		!strings.Contains(sent529On, `<SubStream Area1PosX="128" Area1PosY="36" Area1Width="192" Area1Height="72"`) ||
		!strings.Contains(sent529On, `Area2Width="0"`) ||
		!strings.Contains(sent529On, `Area4Height="0"`) ||
		strings.Contains(sent529On, `<Area1`) {
		t.Fatalf("SET 529 did not emit native-scaled flat attributes cleanly: %s", sent529On)
	}

	// Verify fallback to 704x576 identity when <Encode> is absent, and lossless 1920x1080 scaling.
	srv.mu.Lock()
	srv.videoXML = `<Video>` + liveFlatMaskZeroXML + `</Video>`
	srv.mu.Unlock()
	maskFallback, err := c.SetPrivacyMask(ctx, true, []PrivacyMaskZone{{X: 16, Y: 32, W: 128, H: 96}})
	if err != nil || !maskFallback.Enabled || maskFallback.NativeCanvasW != 704 || maskFallback.NativeCanvasH != 576 ||
		maskFallback.MainZones[0] != (PrivacyMaskZone{X: 16, Y: 32, W: 128, H: 96}) {
		t.Fatalf("fallback 704x576 identity failed: %+v err=%v", maskFallback, err)
	}
	srv.mu.Lock()
	sent529Fallback := srv.lastSet529
	srv.mu.Unlock()
	if !strings.Contains(sent529Fallback, `Area1PosX="16" Area1PosY="32" Area1Width="128" Area1Height="96"`) {
		t.Fatalf("fallback SET 529 expected identity 704x576 attrs: %s", sent529Fallback)
	}

	// Restore 2560x1440 videoXML for disable check.
	srv.mu.Lock()
	srv.videoXML = `<Video><Encode><EncodeConfig Stream="1" Resolution="2560X1440" EncodeFormat="H265" BitRateControl="VBR" Initquant="40" BitRate="3000" FrameRate="20"/><EncodeConfig Stream="2" Resolution="800X448" EncodeFormat="H265" BitRateControl="VBR" Initquant="40" BitRate="500" FrameRate="20"/></Encode>` +
		liveFlatMaskActiveXML + `</Video>`
	srv.mu.Unlock()

	// Bug #2d: SetPrivacyMask(false, nil) zeroes all 4 flat areas on both MainStream & SubStream.
	maskOff, err := c.SetPrivacyMask(ctx, false, nil)
	if err != nil {
		t.Fatalf("SetPrivacyMask(false, nil): %v", err)
	}
	if maskOff.Enabled || len(maskOff.MainZones) != 0 || len(maskOff.SubZones) != 0 {
		t.Fatalf("expected disabled empty mask after disable, got %+v", maskOff)
	}
	srv.mu.Lock()
	sent529Off := srv.lastSet529
	srv.mu.Unlock()
	if strings.Count(sent529Off, `Width="0"`) != 8 || strings.Count(sent529Off, `Height="0"`) != 8 ||
		strings.Count(sent529Off, `PosX="0"`) != 8 || strings.Count(sent529Off, `PosY="0"`) != 8 {
		t.Fatalf("SET 529 disable did not zero all 4 flat areas on both streams: %s", sent529Off)
	}

	// Bug #3: CTRL 1048 split Year/Month/Day/Hour/Minute/Second overrides GET 202 Time.
	tc, err := c.GetTimeConfig(ctx)
	if err != nil {
		t.Fatalf("GetTimeConfig(split CTRL 1048): %v", err)
	}
	if tc.Time != "2026-12-07 11:24:42" || tc.TimeZone != 1140 || tc.OffsetMinutes != 420 {
		t.Fatalf("GetTimeConfig split attrs mismatch: %+v", tc)
	}
	// Single-digit zero-padding check.
	srv.mu.Lock()
	srv.liveTimeXML = `<RESPONSE_PARAM TimeZone="1140" Year="2026" Month="1" Day="5" Hour="3" Minute="4" Second="9" />`
	srv.mu.Unlock()
	tcPad, err := c.GetTimeConfig(ctx)
	if err != nil {
		t.Fatalf("GetTimeConfig(padded): %v", err)
	}
	if tcPad.Time != "2026-01-05 03:04:09" {
		t.Fatalf("GetTimeConfig zero-padding mismatch: %q", tcPad.Time)
	}

	// Quirk #4: SystemConfigString " + " delimiter produces ZERO stray "+" key.
	caps, err := c.GetCapabilities(ctx)
	if err != nil {
		t.Fatalf("GetCapabilities(live TR38Y22): %v", err)
	}
	if caps.Flags["+"] {
		t.Fatalf("Quirk #4 regression: stray '+' key present in Flags: %v", caps.Flags)
	}
	if !caps.NoLocalStorage || !caps.NoPictureCapture || !caps.HasFlag("audio_support") || !caps.HasFlag("video_defog") {
		t.Fatalf("TR38Y22 live capability flags missing expected entries: %+v", caps)
	}
	if len(caps.Flags) != 38 {
		t.Fatalf("TR38Y22 flag count = %d, want 38", len(caps.Flags))
	}
	tr51Flags := parseSystemConfigFlags(extractSystemConfigString([]byte(liveTR38Y51SysConfigXML)))
	if tr51Flags["+"] || len(tr51Flags) != 39 || !tr51Flags["expsoure_semiauto_mode"] {
		t.Fatalf("TR38Y51 live flags unexpected (len=%d, hasPlus=%v)", len(tr51Flags), tr51Flags["+"])
	}

	// Quirk #6: GET 206 space-padded Time=" 0: 0: 0" normalized cleanly + SetMaintain RMW.
	maint, err := c.GetMaintain(ctx)
	if err != nil {
		t.Fatalf("GetMaintain(space-padded): %v", err)
	}
	if maint.Enable || maint.Day != 0 || maint.Time != "00:00:00" {
		t.Fatalf("GetMaintain space-padded time mismatch: %+v", maint)
	}
	maint2, err := c.SetMaintain(ctx, MaintainConfig{Enable: true, Day: 7, Time: " 3: 5: 0"})
	if err != nil {
		t.Fatalf("SetMaintain(space-padded input): %v", err)
	}
	if !maint2.Enable || maint2.Day != 7 || maint2.Time != "03:05:00" {
		t.Fatalf("SetMaintain normalized output mismatch: %+v", maint2)
	}
	srv.mu.Lock()
	sent228 := srv.lastSet228
	srv.mu.Unlock()
	if !strings.Contains(sent228, `Time="03:05:00"`) || !strings.Contains(sent228, `MaintExtra="stay"`) {
		t.Fatalf("SET 228 lost RMW attr or failed to normalize time: %s", sent228)
	}
}
