package mcp

import (
	"context"
	"encoding/json"
	"net"
	"strings"
	"testing"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/seetong"
)

const (
	testMCPSeetongUser    = "admin"
	testMCPSeetongCred    = "fixture-mcp-seetong-01"
	testMCPSeetongP2PCred = "fixture-mcp-p2p-secret"
)

func startFakeMCPSeetong(t *testing.T) (string, int) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen fake mcp seetong: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go serveFakeMCPSeetongConn(conn)
		}
	}()

	addr := ln.Addr().(*net.TCPAddr)
	return addr.IP.String(), addr.Port
}

func serveFakeMCPSeetongConn(conn net.Conn) {
	defer conn.Close()
	const sessionID = "SES-MCP-SEETONG"

	videoXML := `<Video>` +
		`<Encode>` +
		`<EncodeConfig Stream="1" Resolution="2560X1440" EncodeFormat="H265" BitRateControl="CBR" Initquant="40" BitRate="2048" FrameRate="20"/>` +
		`<EncodeConfig Stream="2" Resolution="448P" EncodeFormat="H265" BitRateControl="CBR" Initquant="40" BitRate="512" FrameRate="20"/>` +
		`<AdvanceEncodeConfig EncodeProfile="Main" WDRMode="1" H265plus="0" H265subplus="0"/>` +
		`</Encode>` +
		`<Capture Brightness="128" Contrast="128" Saturation="128" Sharpness="128" BackLight="0" DayNight="AUTO" WhiteBalance="AUTO" TVSystem="50Hz" HFlip="0" VFlip="0" Rotation="0" TNF="40" SNF="35" LDC="0"/>` +
		`<Overlay Enable="1" Transparency="0"><TimeOverlay Enable="1" PosX="16" PosY="16" Format="YYYY-MM-DD" WeekDisplayEn="1"/><TitleOverlay Enable="1" PosX="16" PosY="520" Title="43616d6572613031"/></Overlay>` +
		`<Mask Enable="1"><MainStream><Area1 PosX="10" PosY="20" Width="100" Height="80"/><Area2 PosX="0" PosY="0" Width="0" Height="0"/><Area3 PosX="0" PosY="0" Width="0" Height="0"/><Area4 PosX="0" PosY="0" Width="0" Height="0"/></MainStream><SubStream><Area1 PosX="10" PosY="20" Width="100" Height="80"/><Area2 PosX="0" PosY="0" Width="0" Height="0"/><Area3 PosX="0" PosY="0" Width="0" Height="0"/><Area4 PosX="0" PosY="0" Width="0" Height="0"/></SubStream></Mask>` +
		`</Video>`
	audioXML := `<Audio><Capture Volume="80"/><Encode Enable="1" SampleRate="8000" EncodeType="G.711" BitRate="64000"/><Play Volume="90"/></Audio>`
	lanXML := `<LANConfig MacAddress="00:11:22:33:44:55" DHCP="0" IPAddress="192.168.1.181" Netmask="255.255.255.0" Gateway="192.168.1.1" DNS1="8.8.8.8" DNS2="1.1.1.1" MTU="1470"/>`
	streamXML := `<MediaStreamConfig><StreamAccess Auth="1" VideoPort="554" RTPOverRTSP="1" PTZPort="8091" WEBPort="80"/></MediaStreamConfig>`
	p2pXML := `<P2PConfig Enable="1" SyncTime="1" User="33292698" Passwd="` + testMCPSeetongP2PCred + `"/>`
	timeXML := `<TimeConfig TimeMode="NTP" TimeZone="1140" Time="2026-12-07 11:00:00"><NTPConfig ServerIP="pool.ntp.org" ServerPort="123" RefreshInterval="3600"/><DST Enable="0" StartTime="03-01" EndTime="10-01" Delta="60"/></TimeConfig>`
	motionXML := `<MotionDetectAlarm Enable="1" SoundAlarm="0" LightAlarm="1" BlockCount="262147" BlockConfig="111110011111" Sensitivity="60"/>`
	verXML := `<VersionInfo KernelVersion="Linux 4.19.91" FileSystemVersion="V1.0.1.203" DeviceIdentify="TR38Y22-ONVIF-P2P" HardVersion="V1.0"/>`
	snXML := `<SerialInfo SerialNumber="0C02AFE9E70D3AD4"/>`
	capsXML := `<SystemConfig SystemConfigString="NO_LOCAL_STOARGE,no_record,no_picture_capture,wdr"/>`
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
		}
		reply := seetong.BuildEnvelope(env.Header.MsgType, env.Header.MsgCode, 0, flag, sessionID, body)
		if err := seetong.WriteFrame(conn, reply); err != nil {
			return
		}
	}
}

func TestTools_SeetongEndToEndAndSchemas(t *testing.T) {
	host, port := startFakeMCPSeetong(t)
	_, _, srv := newTestSetup(t)

	// 1. Verify "seetong" is listed in vendor/method enums without altering tool count.
	tools := srv.Registry().List()
	checkedSchemas := 0
	for _, tool := range tools {
		if tool.Name == "kspcam_list_cameras" || tool.Name == "kspcam_upsert_camera" ||
			tool.Name == "kspcam_scan_lan" || tool.Name == "kspcam_try_password" {
			raw, _ := json.Marshal(tool.InputSchema)
			if !strings.Contains(string(raw), `"seetong"`) {
				t.Errorf("tool %s input schema missing \"seetong\": %s", tool.Name, string(raw))
			}
			checkedSchemas++
		}
	}
	if checkedSchemas != 4 {
		t.Fatalf("expected 4 schemas checked, got %d", checkedSchemas)
	}

	// 2. Upsert & list Seetong camera via MCP.
	callMCPToolOK(t, srv, "kspcam_upsert_camera", map[string]any{
		"id":       "seetong-mcp-1",
		"name":     "Seetong MCP Cam",
		"host":     host,
		"port":     port,
		"vendor":   "seetong",
		"username": testMCPSeetongUser,
		"password": testMCPSeetongCred,
	})
	listOut := callMCPToolOK(t, srv, "kspcam_list_cameras", map[string]any{"vendor": "seetong"})
	if !strings.Contains(listOut, `"seetong-mcp-1"`) {
		t.Fatalf("kspcam_list_cameras missing seetong-mcp-1: %s", listOut)
	}

	// 3. Probe, Capabilities, Picture, and supported iVMS tools.
	probeOut := callMCPToolOK(t, srv, "kspcam_probe_camera", map[string]any{"id": "seetong-mcp-1"})
	if !strings.Contains(probeOut, `"0C02AFE9E70D3AD4"`) || !strings.Contains(probeOut, `"H.265"`) {
		t.Errorf("kspcam_probe_camera unexpected: %s", probeOut)
	}
	capsOut := callMCPToolOK(t, srv, "kspcam_get_capabilities", map[string]any{"id": "seetong-mcp-1"})
	if !strings.Contains(capsOut, `"vendor":"seetong"`) || !strings.Contains(capsOut, `"H.265+"`) || !strings.Contains(capsOut, `"supportsRecordSchedule":false`) {
		t.Errorf("kspcam_get_capabilities unexpected: %s", capsOut)
	}
	callMCPToolOK(t, srv, "kspcam_get_picture", map[string]any{"id": "seetong-mcp-1"})
	callMCPToolOK(t, srv, "kspcam_get_audio", map[string]any{"id": "seetong-mcp-1"})
	callMCPToolOK(t, srv, "kspcam_get_osd_config", map[string]any{"id": "seetong-mcp-1"})
	callMCPToolOK(t, srv, "kspcam_get_privacy_mask", map[string]any{"id": "seetong-mcp-1"})
	callMCPToolOK(t, srv, "kspcam_get_motion", map[string]any{"id": "seetong-mcp-1"})
	callMCPToolOK(t, srv, "kspcam_get_network_advanced", map[string]any{"id": "seetong-mcp-1"})
	callMCPToolOK(t, srv, "kspcam_get_device_time", map[string]any{"id": "seetong-mcp-1"})
	callMCPToolOK(t, srv, "kspcam_get_storage", map[string]any{"id": "seetong-mcp-1"})
	callMCPToolOK(t, srv, "kspcam_ptz_preset", map[string]any{"id": "seetong-mcp-1", "code": "GotoPreset", "preset": 120})

	cloudOut := callMCPToolOK(t, srv, "kspcam_get_ezviz_cloud", map[string]any{"id": "seetong-mcp-1"})
	if !strings.Contains(cloudOut, `"33292698"`) {
		t.Errorf("kspcam_get_ezviz_cloud unexpected: %s", cloudOut)
	}
	if strings.Contains(cloudOut, testMCPSeetongP2PCred) {
		t.Fatalf("P2P secret leaked in MCP tool output: %s", cloudOut)
	}

	// 4. Unsupported iVMS tools return clean error on Seetong.
	for _, toolName := range []string{"kspcam_get_record_schedule", "kspcam_get_exceptions", "kspcam_get_security"} {
		res, err := srv.Registry().Call(context.Background(), toolName, []byte(`{"id":"seetong-mcp-1"}`))
		if err == nil || !res.IsError {
			t.Errorf("expected error for unsupported tool %s on Seetong, got err=%v isError=%v", toolName, err, res.IsError)
		}
	}
}
