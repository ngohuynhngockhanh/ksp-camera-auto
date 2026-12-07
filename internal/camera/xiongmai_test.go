package camera

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/xiongmai"
)

const (
	testXMFixtureCred        = "UnitTestXMFix#01"
	testXMFixtureNewUserCred = "UnitTestXMUser#02"
	testXMFixtureWiFiKey     = "WiFiKeyShouldNotLeak#03"
	testXMFixtureRemoteCred  = "RemoteCamCredMustNotLeak#04"
	testXMFixtureLeakHash    = "SECRET_HASH_MUST_NOT_LEAK_XM"
)

// Compile-time assertions verifying all 22 Wave 2A interfaces (+ 13 core interfaces)
// on *xiongmaiCamera, and explicitly excluding ImouPTZExtrasManager.
var (
	// Core + PictureSettings (14)
	_ Camera             = (*xiongmaiCamera)(nil)
	_ FPSSettings        = (*xiongmaiCamera)(nil)
	_ DeviceIdentity     = (*xiongmaiCamera)(nil)
	_ PictureSettings    = (*xiongmaiCamera)(nil)
	_ NetworkSettings    = (*xiongmaiCamera)(nil)
	_ Rebooter           = (*xiongmaiCamera)(nil)
	_ StorageManager     = (*xiongmaiCamera)(nil)
	_ RemoteDeviceLister = (*xiongmaiCamera)(nil)
	_ AutoRebootConfig   = (*xiongmaiCamera)(nil)
	_ DeviceTimeConfig   = (*xiongmaiCamera)(nil)
	_ NVRHealthConfig    = (*xiongmaiCamera)(nil)
	_ Recorder           = (*xiongmaiCamera)(nil)
	_ PTZControl         = (*xiongmaiCamera)(nil)
	_ RawRPC             = (*xiongmaiCamera)(nil)

	// Shared camera_ivms_types.go interfaces (12)
	_ RecordScheduleManager  = (*xiongmaiCamera)(nil)
	_ StorageWorkModeManager = (*xiongmaiCamera)(nil)
	_ HikAudioManager        = (*xiongmaiCamera)(nil)
	_ OSDConfigManager       = (*xiongmaiCamera)(nil)
	_ PrivacyMaskManager     = (*xiongmaiCamera)(nil)
	_ MotionManager          = (*xiongmaiCamera)(nil)
	_ ExceptionManager       = (*xiongmaiCamera)(nil)
	_ EzvizCloudManager      = (*xiongmaiCamera)(nil)
	_ NetworkAdvancedManager = (*xiongmaiCamera)(nil)
	_ SecurityManager        = (*xiongmaiCamera)(nil)
	_ ZoneDSTManager         = (*xiongmaiCamera)(nil)
	_ CapabilitiesManager    = (*xiongmaiCamera)(nil)

	// SmartPSS / NVR Superpower interfaces (9)
	_ PTZPresetManager           = (*xiongmaiCamera)(nil)
	_ HDDHealthDevice            = (*xiongmaiCamera)(nil)
	_ SystemTelemetryDevice      = (*xiongmaiCamera)(nil)
	_ SMDManager                 = (*xiongmaiCamera)(nil)
	_ DeterrenceManager          = (*xiongmaiCamera)(nil)
	_ NVRChannelManager          = (*xiongmaiCamera)(nil)
	_ DeviceLogReader            = (*xiongmaiCamera)(nil)
	_ UsersSessionsManager       = (*xiongmaiCamera)(nil)
	_ ConfigBackupRestoreManager = (*xiongmaiCamera)(nil)
)

func TestXiongmaiInterfaceExclusionImou(t *testing.T) {
	var cam Camera = &xiongmaiCamera{}
	if _, ok := cam.(ImouPTZExtrasManager); ok {
		t.Fatalf("xiongmaiCamera must NOT implement ImouPTZExtrasManager")
	}
}

// ============================================================================
// Pure-Go Mock Sofia TCP Server (:34567 protocol)
// ============================================================================

type fakeXMSofiaServer struct {
	ln   net.Listener
	host string
	port int

	mu sync.Mutex

	configs          map[string]any
	infos            map[string]any
	abilities        map[string]any
	retOverrides     map[string]int
	users            []map[string]any
	groups           []map[string]any
	authorities      []string
	logs             []map[string]any
	exportRaw        []byte
	exportRet        int
	usersRet         int
	groupsRet        int
	authoritiesRet   int
	addUserRet       int
	deleteUserRet    int
	defaultConfigRet int

	lastPTZ          map[string]any
	lastStorageOp    map[string]any
	lastDefaultOpts  map[string]bool
	addedUsers       []map[string]any
	deletedUserNames []string
}

func startFakeXMSofiaServer(t *testing.T, isNVR bool) *fakeXMSofiaServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen fake sofia: %v", err)
	}
	h, pStr, _ := net.SplitHostPort(ln.Addr().String())
	p, _ := strconv.Atoi(pStr)

	s := &fakeXMSofiaServer{
		ln:               ln,
		host:             h,
		port:             p,
		configs:          map[string]any{},
		infos:            map[string]any{},
		abilities:        map[string]any{},
		retOverrides:     map[string]int{},
		exportRet:        xiongmai.RetOK,
		usersRet:         xiongmai.RetOK,
		groupsRet:        xiongmai.RetOK,
		authoritiesRet:   xiongmai.RetOK,
		addUserRet:       xiongmai.RetOK,
		deleteUserRet:    xiongmai.RetOK,
		defaultConfigRet: xiongmai.RetOK,
		exportRaw:        []byte("XM-SOFIA-BIN-BACKUP-OPAQUE-BYTES"),
	}
	s.seed(isNVR)
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go s.serveConn(c)
		}
	}()
	return s
}

func (s *fakeXMSofiaServer) seed(isNVR bool) {
	mask7 := make([]any, 7)
	ts7 := make([]any, 7)
	for d := 0; d < 7; d++ {
		mask7[d] = []any{"0x00000007", "0x00000000", "0x00000000", "0x00000000", "0x00000000", "0x00000000"}
		ts7[d] = []any{"1 00:00:00-24:00:00", "0 00:00:00-24:00:00", "0 00:00:00-24:00:00", "0 00:00:00-24:00:00", "0 00:00:00-24:00:00", "0 00:00:00-24:00:00"}
	}

	motionRegion := make([]any, 32)
	for i := range motionRegion {
		motionRegion[i] = "0x00000000"
	}
	if isNVR {
		// 16x12 top-left quadrant (rows 0..5, cols 0..7 = 0x000000FF)
		for r := 0; r < 6; r++ {
			motionRegion[r] = "0x000000FF"
		}
	} else {
		// 22x18 full screen (rows 0..17, cols 0..21 = 0x003FFFFF)
		for r := 0; r < 18; r++ {
			motionRegion[r] = "0x003FFFFF"
		}
	}

	sysInfo := map[string]any{
		"SerialNo":        "XM-IPC-SN-001",
		"SoftWareVersion": "V5.00.R02.00070793.10010.140300",
		"HardWare":        "IPC_NT98520_50N20-4L",
		"DeviceModel":     "IPC-5MP-XM",
		"BuildTime":       "2025-06-15 10:00:00",
		"VideoInChannel":  1,
		"DigChannel":      0,
		"AudioInChannel":  1,
		"DeviceRunTime":   125, // 125 min = 7500 sec
	}
	if isNVR {
		sysInfo["SerialNo"] = "XM-NVR-SN-42"
		sysInfo["HardWare"] = "NBD80N32RA-KL-V3"
		sysInfo["DeviceModel"] = "NVR-32CH-XM"
		sysInfo["VideoInChannel"] = 0
		sysInfo["DigChannel"] = 4
		sysInfo["DeviceRunTime"] = 240 // 240 min = 14400 sec
	}
	s.infos["SystemInfo"] = sysInfo

	s.infos["WorkState"] = map[string]any{
		"ChannelState": []any{
			map[string]any{"Bitrate": 2048, "Record": true},
			map[string]any{"Bitrate": 1024, "Record": false},
			map[string]any{"Bitrate": 0, "Record": false},
			map[string]any{"Bitrate": 0, "Record": false},
		},
		"AlarmState": map[string]any{
			"AlarmIn": "0x00000000", "AlarmOut": "0x00000000",
			"VideoBlind": "0x00000000", "VideoLoss": "0x00000000", "VideoMotion": "0x00000001",
		},
	}

	s.infos["StorageInfo"] = []any{
		map[string]any{
			"PlysicalNo":   0,
			"PartNumber":   1,
			"ModelNumber":  "ST4000VX007",
			"SerialNumber": "HDD-XM-0001",
			"Partition": []any{
				map[string]any{
					"DirverType":    0, // ReadWrite (live firmware typo!)
					"IsCurrent":     true,
					"LogicSerialNo": 0,
					"Status":        0,
					"TotalSpace":    "0x00010000", // 65536 MB
					"RemainSpace":   "0x00004000", // 16384 MB
					"OldStartTime":  "2026-11-01 00:00:00",
					"OldEndTime":    "2026-11-15 23:59:59",
					"NewStartTime":  "2026-12-01 00:00:00",
					"NewEndTime":    "2026-12-07 06:00:00",
				},
			},
		},
		map[string]any{
			"PlysicalNo":   1,
			"PartNumber":   1,
			"ModelNumber":  "WD20PURZ",
			"SerialNumber": "HDD-XM-0002",
			"Partition": []any{
				map[string]any{
					"DirverType":    1, // ReadOnly
					"IsCurrent":     false,
					"LogicSerialNo": 1,
					"Status":        2,            // Error status
					"TotalSpace":    "0x00008000", // 32768 MB
					"RemainSpace":   "0x00000000", // 0 MB
					"OldStartTime":  "2026-10-01 00:00:00",
					"NewEndTime":    "2026-10-31 23:59:59",
				},
			},
		},
	}

	s.configs["AVEnc.VideoColor.[0]"] = []any{
		map[string]any{
			"Enable":      true,
			"TimeSection": "0 00:00:00-24:00:00",
			"VideoColorParam": map[string]any{
				"Acutance":     50,
				"Brightness":   48,
				"Contrast":     52,
				"Gain":         40,
				"Hue":          50,
				"Saturation":   55,
				"Whitebalance": 50,
			},
		},
		map[string]any{
			"Enable":      false,
			"TimeSection": "0 18:00:00-23:59:59",
			"VideoColorParam": map[string]any{
				"Acutance": 35, "Brightness": 42, "Contrast": 44, "Gain": 60, "Hue": 50, "Saturation": 45, "Whitebalance": 50,
			},
		},
	}

	if isNVR {
		s.retOverrides["Camera.Param.[0]"] = xiongmai.RetConfigNotFound
		s.retOverrides["Camera.Param"] = xiongmai.RetConfigNotFound
		s.retOverrides["Camera.ParamEx.[0]"] = xiongmai.RetConfigNotFound
		s.retOverrides["Camera.ParamEx"] = xiongmai.RetConfigNotFound
		s.retOverrides["Camera.WhiteLight.[0]"] = xiongmai.RetConfigNotFound
		s.retOverrides["Camera.WhiteLight"] = xiongmai.RetConfigNotFound
		s.retOverrides["Camera.ClearFog.[0]"] = xiongmai.RetConfigNotFound
		s.retOverrides["Camera.ClearFog"] = xiongmai.RetConfigNotFound
		s.retOverrides["NetWork.Wifi"] = xiongmai.RetConfigNotFound
		s.retOverrides["Uart.PTZPreset.[0]"] = xiongmai.RetConfigNotFound
		s.retOverrides["Uart.PTZPreset"] = xiongmai.RetConfigNotFound
		s.retOverrides["Detect.HumanDetection.[0]"] = xiongmai.RetConfigNotFound
		s.retOverrides["Detect.HumanDetection"] = xiongmai.RetConfigNotFound
		s.configs["Detect.Analyze.[0]"] = map[string]any{
			"Enable": true,
			"Level":  4,
			"RuleConfig": map[string]any{
				"PEARule": map[string]any{
					"PerimeterRule": map[string]any{
						"TypeHuman":   true,
						"TypeVehicle": false,
					},
				},
			},
		}
		s.configs["Detect.CarShapeDetection.[0]"] = map[string]any{
			"Enable": false,
			"Level":  3,
		}
	} else {
		s.configs["Camera.Param.[0]"] = map[string]any{
			"DayNightColor": 0,
			"PictureFlip":   "0x00000000",
			"PictureMirror": "0x00000000",
			"WhiteBalance":  0,
			"RejectFlicker": 0,
			"BackLight":     0,
			"EsShutter":     "0x00000002",
			"IRcutMode":     0,
			"ExposureParam": map[string]any{"Level": 0, "LeastTime": "0x00000100", "MostTime": "0x00010000"},
		}
		s.configs["Camera.ParamEx.[0]"] = map[string]any{
			"BroadTrends":        map[string]any{"AutoGain": 50, "Mode": 1},
			"CoridorMode":        0,
			"PreventOverExpo":    true,
			"LightRestrainLevel": 0,
		}
		s.configs["Camera.WhiteLight.[0]"] = map[string]any{
			"WorkMode":      "Close",
			"MoveTrigLight": map[string]any{"Duration": 30, "Level": 3},
		}
		s.configs["Camera.ClearFog.[0]"] = map[string]any{
			"enable": false,
			"level":  50,
		}
		s.configs["NetWork.Wifi"] = map[string]any{
			"Enable":     true,
			"SSID":       "KSP-Office-WiFi",
			"Auth":       "WPA2PSK",
			"EncrypType": "AES",
			"Keys":       testXMFixtureWiFiKey,
			"HostIP":     "0x6401A8C0",
			"Submask":    "0x00FFFFFF",
			"GateWay":    "0x0101A8C0",
			"Channel":    6,
		}
		s.configs["Uart.PTZPreset.[0]"] = []any{
			map[string]any{"Id": 5, "PresetName": "Gate", "Speed": 4, "StayTime": 10, "Enable": true},
			map[string]any{"Id": 1, "PresetName": "Home", "Speed": 5, "StayTime": 5, "Enable": true},
		}
		s.configs["Detect.HumanDetection.[0]"] = map[string]any{
			"Enable":      true,
			"Sensitivity": 3,
			"PedRule": []any{
				map[string]any{"Enable": true},
			},
		}
		s.retOverrides["Detect.CarShapeDetection.[0]"] = xiongmai.RetConfigNotFound
		s.retOverrides["Detect.CarShapeDetection"] = xiongmai.RetConfigNotFound
	}

	s.configs["Record.[0]"] = map[string]any{
		"RecordMode":   "ConfigRecord",
		"PacketLength": 60,
		"PreRecord":    5,
		"Redundancy":   false,
		"Mask":         mask7,
		"TimeSection":  ts7,
	}
	s.configs["fVideo.Volume.[0]"] = []any{
		map[string]any{"AudioMode": "Single", "LeftVolume": 72, "RightVolume": 65},
	}
	s.configs["fVideo.AudioInFormat.[0]"] = map[string]any{
		"BitRate": 64, "EncodeType": "G711_ALAW", "SampleBit": 8, "SampleRate": 8000,
	}
	s.configs["AVEnc.Encode"] = []any{
		map[string]any{
			"MainFormat": map[string]any{
				"AudioEnable": true,
				"Audio":       map[string]any{"Compression": "G711_ALAW"},
				"Video":       map[string]any{"Compression": "H.265", "Resolution": "1080P", "FPS": 25, "GOP": 2, "BitRate": 2048, "BitRateControl": "CBR"},
			},
			"ExtraFormat": map[string]any{
				"AudioEnable": false,
				"Audio":       map[string]any{"Compression": "G711_ALAW"},
				"Video":       map[string]any{"Compression": "H.264", "Resolution": "D1", "FPS": 15, "GOP": 2, "BitRate": 512, "BitRateControl": "CBR"},
			},
		},
	}
	s.configs["ChannelTitle"] = []any{"Gate Cam", "Yard Cam", "Lobby", "Storage"}
	s.configs["AVEnc.VideoWidget.[0]"] = map[string]any{
		"ChannelTitle": map[string]any{"Name": "Gate Cam"},
		"ChannelTitleAttribute": map[string]any{
			"BackColor": "0x00000000", "EncodeBlend": true, "FrontColor": "0xFFFFFFFF",
			"PreviewBlend": true, "RelativePos": []any{512, 512, 2000, 1000},
		},
		"TimeTitleAttribute": map[string]any{
			"BackColor": "0x00000000", "EncodeBlend": true, "FrontColor": "0xFFFFFFFF",
			"PreviewBlend": true, "RelativePos": []any{4096, 256, 7000, 800},
		},
		"Covers": []any{
			map[string]any{
				"BackColor": "0x00000000", "EncodeBlend": true, "FrontColor": "0x00000000",
				"PreviewBlend": true, "RelativePos": []any{1164, 1422, 3491, 3556},
			},
			map[string]any{
				"BackColor": "0x00000000", "EncodeBlend": false, "FrontColor": "0x00000000",
				"PreviewBlend": false, "RelativePos": []any{0, 0, 0, 0},
			},
			map[string]any{
				"BackColor": "0x00000000", "EncodeBlend": false, "FrontColor": "0x00000000",
				"PreviewBlend": false, "RelativePos": []any{0, 0, 0, 0},
			},
			map[string]any{
				"BackColor": "0x00000000", "EncodeBlend": false, "FrontColor": "0x00000000",
				"PreviewBlend": false, "RelativePos": []any{0, 0, 0, 0},
			},
		},
	}

	s.configs["Detect.MotionDetect.[0]"] = map[string]any{
		"Enable": true,
		"Level":  4, // canonical 3
		"Region": motionRegion,
		"EventHandler": map[string]any{
			"RecordEnable":   true,
			"BeepEnable":     false,
			"TipEnable":      true,
			"MailEnable":     false,
			"MessageEnable":  true,
			"AlarmOutEnable": false,
			"LogEnable":      false,
			"VoiceEnable":    false,
			"TimeSection":    ts7,
		},
	}

	s.configs["Storage.StorageLowSpace"] = map[string]any{
		"Enable": true, "LowerLimit": 10,
		"EventHandler": map[string]any{"TipEnable": true, "BeepEnable": true, "MessageEnable": true, "AlarmOutEnable": false, "MailEnable": false, "LogEnable": true},
	}
	s.configs["Storage.StorageFailure"] = map[string]any{
		"Enable":       true,
		"EventHandler": map[string]any{"TipEnable": true, "BeepEnable": false, "MessageEnable": true, "AlarmOutEnable": false, "MailEnable": true, "LogEnable": true},
	}
	s.configs["Storage.StorageNotExist"] = map[string]any{
		"Enable":       true,
		"EventHandler": map[string]any{"TipEnable": true, "BeepEnable": false, "MessageEnable": false, "AlarmOutEnable": false, "MailEnable": false, "LogEnable": true},
	}
	s.configs["Alarm.NetAbort"] = map[string]any{
		"Enable":       true,
		"EventHandler": map[string]any{"TipEnable": false, "BeepEnable": true, "MessageEnable": false, "AlarmOutEnable": false, "MailEnable": false, "LogEnable": true},
	}
	s.configs["Alarm.NetIPConflict"] = map[string]any{
		"Enable":       true,
		"EventHandler": map[string]any{"TipEnable": true, "BeepEnable": true, "MessageEnable": true, "AlarmOutEnable": true, "MailEnable": true, "LogEnable": true},
	}

	s.configs["NetWork.Nat"] = map[string]any{
		"NatEnable": true,
		"Addr":      "p2p.xmeye.net",
		"Port":      15000,
		"XMeyeMTU":  1400,
	}
	s.configs["Status.NatInfo"] = map[string]any{
		"NatStatus":  "Conneted", // deliberate live firmware typo!
		"NaInfoCode": "0x00000000",
	}

	s.configs["NetWork.NetCommon"] = map[string]any{
		"HostName":   "XMEye-Device",
		"HostIP":     "0x6401A8C0",
		"Submask":    "0x00FFFFFF",
		"GateWay":    "0x0101A8C0",
		"MAC":        "00:12:17:AA:BB:CC",
		"HttpPort":   80,
		"TCPPort":    34567,
		"UDPPort":    34568,
		"SSLPort":    8443,
		"TCPMaxConn": 10,
	}
	s.configs["NetWork.Upnp"] = map[string]any{
		"Enable":     true,
		"HTTPPort":   8080,
		"MediaPort":  34567,
		"MobilePort": 34599,
		"State":      true,
	}
	s.configs["NetWork.RTSP"] = map[string]any{
		"IsServer": true,
		"Server":   map[string]any{"Port": 554},
	}

	s.configs["General.General"] = map[string]any{
		"MachineName": "XM-Control-Box",
		"OverWrite":   "OverWrite",
		"FontSize":    24,
		"AutoLogout":  10,
	}
	s.configs["NetWork.NetIPFilter"] = map[string]any{
		"Enable":  true,
		"Banned":  []any{"0x0A01A8C0", "0x00000000"},
		"Trusted": []any{"0x00000000"},
	}
	s.configs["System.TimeZone"] = map[string]any{
		"FirstUserTimeZone": false,
		"timeMin":           -420, // UTC+07:00
	}
	s.configs["General.Location"] = map[string]any{
		"DSTRule":       "Off",
		"DSTStart":      map[string]any{"Year": 2000, "Month": 3, "Week": 0, "Day": 1, "Hour": 2, "Minute": 0},
		"DSTEnd":        map[string]any{"Year": 2000, "Month": 10, "Week": 0, "Day": 1, "Hour": 2, "Minute": 0},
		"DateFormat":    "YYMMDD",
		"DateSeparator": "-",
		"TimeFormat":    "24",
		"Language":      "English",
		"VideoFormat":   "PAL",
	}
	s.configs["General.AutoMaintain"] = map[string]any{
		"AutoRebootDay":       "Tuesday", // short weekday name from live firmware!
		"AutoRebootHour":      3,
		"AutoRebootMinute":    15,
		"AutoDeleteFilesDays": 7,
	}

	s.configs["NetWork.ChnStatus"] = []any{
		map[string]any{"Status": "Connected", "ChnName": "Gate Cam", "CurRes": "1080P", "MaxRes": "4K"},
		map[string]any{"Status": "Offline", "ChnName": "Yard Cam", "CurRes": "", "MaxRes": "1080P"},
		map[string]any{"Status": "NoConfig", "ChnName": "", "CurRes": "", "MaxRes": ""},
		map[string]any{"Status": "NoConfig", "ChnName": "", "CurRes": "", "MaxRes": ""},
	}
	s.configs["NetWork.RemoteDeviceV3"] = []any{
		map[string]any{
			"Enable":       true,
			"SingleConnId": "0x00000001",
			"Decoder": []any{
				map[string]any{
					"IPAddress":  "192.168.1.51",
					"Port":       34567,
					"Protocol":   "NETIP",
					"UserName":   "admin",
					"PassWord":   testXMFixtureRemoteCred,
					"Channel":    0,
					"Enable":     true,
					"DevType":    "IPC",
					"StreamType": "Main",
				},
			},
		},
		map[string]any{
			"Enable":       true,
			"SingleConnId": "0x00000001",
			"Decoder": []any{
				map[string]any{
					"IPAddress": "192.168.1.52",
					"Port":      80,
					"Protocol":  "ONVIF",
					"UserName":  "camop",
					"PassWord":  testXMFixtureRemoteCred,
					"Channel":   0,
					"Enable":    true,
				},
			},
		},
		map[string]any{"Enable": false, "SingleConnId": "0x00000000", "Decoder": []any{}},
		map[string]any{"Enable": false, "SingleConnId": "0x00000000", "Decoder": []any{}},
	}
	s.retOverrides["NetWork.RemoteDeviceV3.[0]"] = xiongmai.RetConfigNotFound
	s.retOverrides["NetWork.RemoteDeviceV3.[1]"] = xiongmai.RetConfigNotFound
	s.retOverrides["NetWork.RemoteDeviceV3.[2]"] = xiongmai.RetConfigNotFound
	s.retOverrides["NetWork.RemoteDeviceV3.[3]"] = xiongmai.RetConfigNotFound

	// Abilities (1360 — NO "Ability." prefix)
	s.abilities["SystemFunction"] = map[string]any{
		"AlarmFunction": map[string]any{
			"MotionDetect":      true,
			"BlindDetect":       true,
			"LossDetect":        isNVR,
			"HumanDection":      true,
			"CarShapeDetection": isNVR,
			"FaceDetect":        false,
		},
		"OtherFunction": map[string]any{
			"SupportPCSetDoubleLight": !isNVR,
			"SupportAlarmVoiceTips":   !isNVR,
			"SupportTimeZone":         true,
			"SupportSetVolume":        true,
			"SupportNVR":              isNVR,
			"SupportShowH265X":        true,
		},
		"NetServerFunction": map[string]any{
			"NetWifi":     !isNVR,
			"NetUPNP":     true,
			"NetRTSP":     true,
			"NetNat":      true,
			"NetIPFilter": true,
		},
	}
	s.abilities["EncodeCapability"] = map[string]any{
		"CompressionMask": "0x00000180", // H.264 (1<<7) | H.265 (1<<8)
	}
	s.abilities["BlindCapability"] = map[string]any{
		"BlindCoverNum": 4,
	}
	if isNVR {
		s.abilities["MotionArea"] = map[string]any{"GridColumn": 16, "GridRow": 12}
		s.retOverrides["ability:Camera"] = xiongmai.RetUnknownErr
		s.retOverrides["ability:DeviceDesc"] = xiongmai.RetUnknownErr
	} else {
		s.abilities["MotionArea"] = map[string]any{"GridColumn": 22, "GridRow": 18}
		s.abilities["Camera"] = map[string]any{"SupportIntellDoubleLight": 1, "SupportWDR": 1}
		s.abilities["DeviceDesc"] = map[string]any{"Enable": true}
	}
	s.abilities["TalkAudioFormat"] = []any{
		map[string]any{"BitRate": 64, "EncodeType": "G711_ALAW", "SampleBit": 8, "SampleRate": 8000},
		map[string]any{"BitRate": 64, "EncodeType": "G711_ULAW", "SampleBit": 8, "SampleRate": 8000},
	}
	s.abilities["PTZProtocol"] = []any{
		map[string]any{"Name": "PELCOD"},
		map[string]any{"Name": "PELCOP"},
	}

	s.users = []map[string]any{
		{
			"Name":          "admin",
			"Group":         "admin",
			"Password":      testXMFixtureLeakHash, // MUST NEVER leak!
			"Memo":          "root admin",
			"AuthorityList": []any{"ShutDown", "Monitor", "StorageManager"},
			"Reserved":      true,
			"Sharable":      true,
			"NoMD5":         false,
		},
	}
	s.groups = []map[string]any{
		{"Name": "admin", "Memo": "Administrators", "AuthorityList": []any{"ShutDown", "Monitor"}},
		{"Name": "user", "Memo": "Operators", "AuthorityList": []any{"Monitor"}},
	}
	s.authorities = []string{"ShutDown", "Monitor", "StorageManager"}

	// Seed 133 log entries to test 2-page OPLogQuery pagination (128 + 5).
	s.logs = make([]map[string]any, 133)
	for i := range s.logs {
		s.logs[i] = map[string]any{
			"Position": i,
			"Time":     fmt.Sprintf("2026-12-07 01:%02d:%02d", i/60, i%60),
			"Type":     "LogIn",
			"User":     "admin",
			"Data":     fmt.Sprintf("192.168.1.%d", (i%200)+1),
		}
	}
}

func (s *fakeXMSofiaServer) serveConn(conn net.Conn) {
	defer conn.Close()
	hdr := make([]byte, 20)
	for {
		if _, err := io.ReadFull(conn, hdr); err != nil {
			return
		}
		sid := binary.LittleEndian.Uint32(hdr[4:8])
		seq := binary.LittleEndian.Uint32(hdr[8:12])
		msgID := binary.LittleEndian.Uint16(hdr[14:16])
		dataLen := binary.LittleEndian.Uint32(hdr[16:20])
		body := make([]byte, dataLen)
		if dataLen > 0 {
			if _, err := io.ReadFull(conn, body); err != nil {
				return
			}
		}
		trimmed := bytes.TrimRight(body, "\x00\r\n ")
		var req map[string]any
		if len(trimmed) > 0 {
			_ = json.Unmarshal(trimmed, &req)
		}

		// Multi-packet ConfigExport (1542 -> 1543)
		if msgID == 1542 {
			s.mu.Lock()
			ret := s.exportRet
			raw := append([]byte(nil), s.exportRaw...)
			s.mu.Unlock()
			if ret != xiongmai.RetOK {
				s.writeSofiaJSON(conn, sid, seq, 1543, map[string]any{"Ret": ret, "Name": "ConfigExport"})
				continue
			}
			half := len(raw) / 2
			s.writeSofiaRaw(conn, sid, seq, 1543, 2, 0, raw[:half])
			s.writeSofiaRaw(conn, sid, seq, 1543, 2, 1, raw[half:])
			continue
		}

		rspID, rspBody := s.handleMsg(msgID, req)
		s.writeSofiaJSON(conn, sid, seq, rspID, rspBody)
	}
}

func (s *fakeXMSofiaServer) writeSofiaJSON(conn net.Conn, sid, seq uint32, msgID uint16, payload map[string]any) {
	b, _ := json.Marshal(payload)
	b = append(b, '\n', 0)
	s.writeSofiaRaw(conn, sid, seq, msgID, 0, 0, b)
}

func (s *fakeXMSofiaServer) writeSofiaRaw(conn net.Conn, sid, seq uint32, msgID uint16, totalPkt, curPkt byte, data []byte) {
	var hdr [20]byte
	hdr[0] = 0xFF
	hdr[1] = 0x01
	binary.LittleEndian.PutUint32(hdr[4:8], sid)
	binary.LittleEndian.PutUint32(hdr[8:12], seq)
	hdr[12] = totalPkt
	hdr[13] = curPkt
	binary.LittleEndian.PutUint16(hdr[14:16], msgID)
	binary.LittleEndian.PutUint32(hdr[16:20], uint32(len(data)))
	_, _ = conn.Write(hdr[:])
	if len(data) > 0 {
		_, _ = conn.Write(data)
	}
}

func deepCloneTestAny(v any) any {
	b, err := json.Marshal(v)
	if err != nil {
		return v
	}
	var out any
	if err := json.Unmarshal(b, &out); err != nil {
		return v
	}
	return out
}

func (s *fakeXMSofiaServer) handleMsg(msgID uint16, req map[string]any) (uint16, map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()

	name, _ := req["Name"].(string)
	switch msgID {
	case 1000: // Login
		return 1001, map[string]any{
			"Ret":           xiongmai.RetOK,
			"SessionID":     "0x00000042",
			"ChannelNum":    4,
			"ExtraChannel":  0,
			"DeviceType":    "NVR",
			"AliveInterval": 20,
		}
	case 1002: // Logout
		return 1003, map[string]any{"Ret": xiongmai.RetOK}
	case 1020: // GetInfo
		if ov, ok := s.retOverrides["info:"+name]; ok {
			return 1021, map[string]any{"Ret": ov, "Name": name}
		}
		if ov, ok := s.retOverrides[name]; ok {
			return 1021, map[string]any{"Ret": ov, "Name": name}
		}
		val, ok := s.infos[name]
		if !ok {
			return 1021, map[string]any{"Ret": xiongmai.RetConfigNotFound, "Name": name}
		}
		return 1021, map[string]any{"Ret": xiongmai.RetOK, "Name": name, name: deepCloneTestAny(val)}
	case 1360: // GetAbility
		if ov, ok := s.retOverrides["ability:"+name]; ok {
			return 1361, map[string]any{"Ret": ov, "Name": name}
		}
		val, ok := s.abilities[name]
		if !ok {
			return 1361, map[string]any{"Ret": xiongmai.RetConfigNotFound, "Name": name}
		}
		return 1361, map[string]any{"Ret": xiongmai.RetOK, "Name": name, name: deepCloneTestAny(val)}
	case 1042: // GetConfig
		if ov, ok := s.retOverrides[name]; ok {
			return 1043, map[string]any{"Ret": ov, "Name": name}
		}
		val, ok := s.configs[name]
		if !ok {
			return 1043, map[string]any{"Ret": xiongmai.RetConfigNotFound, "Name": name}
		}
		return 1043, map[string]any{"Ret": xiongmai.RetOK, "Name": name, name: deepCloneTestAny(val)}
	case 1040: // SetConfig
		if ov, ok := s.retOverrides["set:"+name]; ok {
			return 1041, map[string]any{"Ret": ov, "Name": name}
		}
		if ov, ok := s.retOverrides[name]; ok {
			return 1041, map[string]any{"Ret": ov, "Name": name}
		}
		s.configs[name] = deepCloneTestAny(req[name])
		return 1041, map[string]any{"Ret": xiongmai.RetOK, "Name": name}
	case 1400: // PTZ
		if ov, ok := s.retOverrides["OPPTZControl"]; ok {
			return 1401, map[string]any{"Ret": ov}
		}
		if p, ok := req["OPPTZControl"].(map[string]any); ok {
			s.lastPTZ = deepCloneTestAny(p).(map[string]any)
		}
		return 1401, map[string]any{"Ret": xiongmai.RetOK}
	case 1442: // OPLogQuery
		if ov, ok := s.retOverrides["OPLogQuery"]; ok {
			return 1443, map[string]any{"Ret": ov}
		}
		q, _ := req["OPLogQuery"].(map[string]any)
		pos := 0
		if f, ok := q["LogPosition"].(float64); ok {
			pos = int(f)
		}
		if pos >= len(s.logs) {
			return 1443, map[string]any{"Ret": xiongmai.RetOK, "OPLogQuery": []any{}}
		}
		end := pos + 128
		if end > len(s.logs) {
			end = len(s.logs)
		}
		page := make([]any, 0, end-pos)
		for _, entry := range s.logs[pos:end] {
			page = append(page, deepCloneTestAny(entry))
		}
		return 1443, map[string]any{"Ret": xiongmai.RetOK, "OPLogQuery": page}
	case 1450: // MsgSysManagerReq (OPDefaultConfig, OPStorageManager, OPMachine)
		switch name {
		case "OPStorageManager":
			if ov, ok := s.retOverrides["OPStorageManager"]; ok {
				return 1451, map[string]any{"Ret": ov, "Name": name}
			}
			if p, ok := req["OPStorageManager"].(map[string]any); ok {
				s.lastStorageOp = deepCloneTestAny(p).(map[string]any)
			}
			return 1451, map[string]any{"Ret": xiongmai.RetOK, "Name": name}
		case "OPDefaultConfig":
			if s.defaultConfigRet != xiongmai.RetOK {
				return 1451, map[string]any{"Ret": s.defaultConfigRet, "Name": name}
			}
			if raw, ok := req["OPDefaultConfig"].(map[string]any); ok {
				opts := map[string]bool{}
				for k, v := range raw {
					if b, ok := v.(bool); ok {
						opts[k] = b
					}
				}
				s.lastDefaultOpts = opts
			}
			return 1451, map[string]any{"Ret": xiongmai.RetOK, "Name": name}
		default:
			return 1451, map[string]any{"Ret": xiongmai.RetOK, "Name": name}
		}
	case 1470: // AuthorityList
		if s.authoritiesRet != xiongmai.RetOK {
			return 1471, map[string]any{"Ret": s.authoritiesRet}
		}
		return 1471, map[string]any{"Ret": xiongmai.RetOK, "AuthorityList": deepCloneTestAny(s.authorities)}
	case 1472: // Users
		if s.usersRet != xiongmai.RetOK {
			return 1473, map[string]any{"Ret": s.usersRet}
		}
		return 1473, map[string]any{"Ret": xiongmai.RetOK, "Users": deepCloneTestAny(s.users)}
	case 1474: // Groups
		if s.groupsRet != xiongmai.RetOK {
			return 1475, map[string]any{"Ret": s.groupsRet}
		}
		return 1475, map[string]any{"Ret": xiongmai.RetOK, "Groups": deepCloneTestAny(s.groups)}
	case 1486: // AddUser
		if s.addUserRet != xiongmai.RetOK {
			return 1487, map[string]any{"Ret": s.addUserRet}
		}
		if u, ok := req["User"].(map[string]any); ok {
			uClone := deepCloneTestAny(u).(map[string]any)
			s.addedUsers = append(s.addedUsers, uClone)
			s.users = append(s.users, uClone)
		}
		return 1487, map[string]any{"Ret": xiongmai.RetOK}
	case 1488: // DeleteUser
		if s.deleteUserRet != xiongmai.RetOK {
			return 1489, map[string]any{"Ret": s.deleteUserRet}
		}
		delName := name
		if delName == "" {
			delName, _ = req["UserName"].(string)
		}
		s.deletedUserNames = append(s.deletedUserNames, delName)
		filtered := s.users[:0]
		for _, u := range s.users {
			if u["Name"] != delName {
				filtered = append(filtered, u)
			}
		}
		s.users = filtered
		return 1489, map[string]any{"Ret": xiongmai.RetOK}
	default:
		return msgID + 1, map[string]any{"Ret": xiongmai.RetOK}
	}
}

func newTestXiongmaiCamera(t *testing.T, srv *fakeXMSofiaServer, isNVR bool) *xiongmaiCamera {
	t.Helper()
	tr := xiongmai.NewSofiaTCPTransport(srv.host, srv.port, "admin", testXMFixtureCred, 5*time.Second)
	cl := xiongmai.NewWithTransport(srv.host, srv.port, "admin", testXMFixtureCred, 5*time.Second, tr)
	t.Cleanup(func() { _ = cl.Close() })
	return &xiongmaiCamera{
		client: cl,
		device: config.Device{
			ID:       "xm-test-1",
			Name:     "XM Test Unit",
			Host:     srv.host,
			Port:     srv.port,
			Vendor:   config.VendorXiongmai,
			Username: "admin",
			Password: testXMFixtureCred,
			IsNVR:    isNVR,
		},
		timeout: 5 * time.Second,
	}
}

func xmTestBoolPtr(v bool) *bool       { return &v }
func xmTestIntPtr(v int) *int          { return &v }
func xmTestStringPtr(v string) *string { return &v }

// ============================================================================
// 1. Core Enhancements: PictureSettings, Wi-Fi (Zero Secret Leak), PTZ Presets, AutoReboot
// ============================================================================

func TestXiongmaiPictureSettingsIPCAndNVR607(t *testing.T) {
	ctx := context.Background()

	// --- Pure NVR: Camera.* returns Ret=607 -> clean degradation on GET, ErrUnsupported on IPC-only SET ---
	nvrSrv := startFakeXMSofiaServer(t, true)
	nvrCam := newTestXiongmaiCamera(t, nvrSrv, true)

	col, opts, err := nvrCam.GetPicture(ctx, 0)
	if err != nil {
		t.Fatalf("NVR GetPicture: %v", err)
	}
	if col["Brightness"] != 48 || col["Sharpness"] != 50 {
		t.Fatalf("NVR GetPicture color = %+v", col)
	}
	if len(opts) != 0 {
		t.Fatalf("expected empty IPC options on pure NVR, got %+v", opts)
	}

	colAfter, _, err := nvrCam.SetPicture(ctx, 0, map[string]any{"Brightness": 62, "Sharpness": 70}, nil)
	if err != nil || colAfter["Brightness"] != 62 || colAfter["Acutance"] != 70 {
		t.Fatalf("NVR SetPicture color = %+v, err=%v", colAfter, err)
	}

	// Writing IPC-only option on pure NVR -> ErrUnsupported (HTTP 501).
	if _, _, err := nvrCam.SetPicture(ctx, 0, nil, map[string]any{"Flip": true}); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported for IPC option on pure NVR, got %v", err)
	}

	nvrCaps, err := nvrCam.GetPictureCaps(ctx, 0)
	if err != nil {
		t.Fatalf("NVR GetPictureCaps: %v", err)
	}
	if nvrCaps["CameraParam"] != false || nvrCaps["WhiteLight"] != false {
		t.Fatalf("expected CameraParam/WhiteLight false on pure NVR, got %+v", nvrCaps)
	}

	// --- IPC: full Camera.Param / ParamEx / WhiteLight / ClearFog ---
	ipcSrv := startFakeXMSofiaServer(t, false)
	ipcCam := newTestXiongmaiCamera(t, ipcSrv, false)

	_, ipcOpts, err := ipcCam.SetPicture(ctx, 0,
		map[string]any{"Contrast": 66},
		map[string]any{"Flip": true, "WDREnable": 1, "WhiteLightWorkMode": "Auto"},
	)
	if err != nil {
		t.Fatalf("IPC SetPicture: %v", err)
	}
	if ipcOpts["Flip"] != true || ipcOpts["WDREnable"] != 1 || ipcOpts["WhiteLightWorkMode"] != "Auto" {
		t.Fatalf("IPC SetPicture options = %+v", ipcOpts)
	}
	ipcCaps, err := ipcCam.GetPictureCaps(ctx, 0)
	if err != nil || ipcCaps["CameraParam"] != true || ipcCaps["WDR"] != true || ipcCaps["WhiteLight"] != true {
		t.Fatalf("IPC GetPictureCaps = %+v, err=%v", ipcCaps, err)
	}

	// Ret=107 -> ErrAuthorityDenied (HTTP 403)
	ipcSrv.mu.Lock()
	ipcSrv.retOverrides["AVEnc.VideoColor.[0]"] = xiongmai.RetNoPower
	ipcSrv.mu.Unlock()
	if _, _, err := ipcCam.GetPicture(ctx, 0); !errors.Is(err, ErrAuthorityDenied) {
		t.Fatalf("expected ErrAuthorityDenied on Ret=107, got %v", err)
	}
	if _, _, err := ipcCam.GetPicture(ctx, -1); !errors.Is(err, ErrInvalidParam) {
		t.Fatalf("expected ErrInvalidParam on negative channel, got %v", err)
	}
}

func TestXiongmaiWiFiZeroSecretLeakAndNVR607(t *testing.T) {
	ctx := context.Background()

	ipcSrv := startFakeXMSofiaServer(t, false)
	ipcCam := newTestXiongmaiCamera(t, ipcSrv, false)

	wifiMap, err := ipcCam.GetWiFiConfig(ctx)
	if err != nil {
		t.Fatalf("IPC GetWiFiConfig: %v", err)
	}
	rawJSON, _ := json.Marshal(wifiMap)
	if strings.Contains(string(rawJSON), testXMFixtureWiFiKey) || strings.Contains(string(rawJSON), `"Keys"`) {
		t.Fatalf("Wi-Fi passphrase leaked in GetWiFiConfig JSON: %s", string(rawJSON))
	}
	w0 := wifiMap["wlan0"]
	if w0["SSID"] != "KSP-Office-WiFi" || w0["HasPassword"] != true || w0["Encryption"] != "WPA2PSK" {
		t.Fatalf("GetWiFiConfig wlan0 = %+v", w0)
	}

	// Update SSID without passing a passphrase -> preserves stored Keys on device.
	if err := ipcCam.SetWiFiConfig(ctx, "wlan0", "KSP-New-SSID", "", "WPA2-PSK"); err != nil {
		t.Fatalf("SetWiFiConfig: %v", err)
	}
	ipcSrv.mu.Lock()
	storedWifi := ipcSrv.configs["NetWork.Wifi"].(map[string]any)
	ipcSrv.mu.Unlock()
	if storedWifi["SSID"] != "KSP-New-SSID" || storedWifi["Keys"] != testXMFixtureWiFiKey {
		t.Fatalf("expected SSID updated and Keys preserved, got %+v", storedWifi)
	}

	// Validation: empty SSID -> ErrInvalidParam.
	if err := ipcCam.SetWiFiConfig(ctx, "wlan0", "   ", "", ""); !errors.Is(err, ErrInvalidParam) {
		t.Fatalf("expected ErrInvalidParam on empty SSID, got %v", err)
	}

	// Pure NVR without NetWork.Wifi (Ret=607) -> ErrUnsupported (HTTP 501).
	nvrSrv := startFakeXMSofiaServer(t, true)
	nvrCam := newTestXiongmaiCamera(t, nvrSrv, true)
	if _, err := nvrCam.GetWiFiConfig(ctx); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported on NVR GetWiFiConfig, got %v", err)
	}
}

func TestXiongmaiPTZPresetsAndAutoRebootTuesday(t *testing.T) {
	ctx := context.Background()
	srv := startFakeXMSofiaServer(t, false)
	cam := newTestXiongmaiCamera(t, srv, false)

	// PTZ presets via speed arg and Code:N syntax (1..255).
	for _, tc := range []struct {
		code       string
		speed      int
		wantCmd    string
		wantPreset int
	}{
		{"GotoPreset", 12, "GotoPreset", 12},
		{"SetPreset:1", 0, "SetPreset", 1},
		{"ClearPreset:255", 0, "ClearPreset", 255},
	} {
		if err := cam.PTZMove(ctx, 0, tc.code, tc.speed, true); err != nil {
			t.Fatalf("PTZMove(%s, %d): %v", tc.code, tc.speed, err)
		}
		srv.mu.Lock()
		gotCmd := srv.lastPTZ["Command"]
		gotParam := srv.lastPTZ["Parameter"].(map[string]any)
		srv.mu.Unlock()
		if gotCmd != tc.wantCmd || int(gotParam["Preset"].(float64)) != tc.wantPreset {
			t.Fatalf("PTZMove(%s) got cmd=%v preset=%v, want %s/%d", tc.code, gotCmd, gotParam["Preset"], tc.wantCmd, tc.wantPreset)
		}
	}

	// Invalid preset numbers -> ErrInvalidParam (HTTP 400).
	for _, bad := range []struct {
		code  string
		speed int
	}{
		{"GotoPreset", 0},
		{"GotoPreset", 256},
		{"SetPreset:0", 5},
		{"ClearPreset:abc", 1},
		{"", 4},
	} {
		if err := cam.PTZMove(ctx, 0, bad.code, bad.speed, true); !errors.Is(err, ErrInvalidParam) {
			t.Fatalf("expected ErrInvalidParam for PTZMove(%q, %d), got %v", bad.code, bad.speed, err)
		}
	}

	// AutoReboot with short weekday "Tuesday" (live Xiongmai format) + preservation of AutoDeleteFilesDays.
	ar, err := cam.GetAutoReboot(ctx)
	if err != nil {
		t.Fatalf("GetAutoReboot: %v", err)
	}
	if !ar.Enable || ar.Day != 3 || ar.Hour != 3 || ar.Minute != 15 {
		t.Fatalf("GetAutoReboot = %+v (want Enable=true Day=3 Tuesday 03:15)", ar)
	}
	if err := cam.SetAutoReboot(ctx, dahua.AutoReboot{Enable: true, Day: 5, Hour: 4, Minute: 30}); err != nil {
		t.Fatalf("SetAutoReboot: %v", err)
	}
	srv.mu.Lock()
	am := srv.configs["General.AutoMaintain"].(map[string]any)
	srv.mu.Unlock()
	if am["AutoRebootDay"] != "Thursday" || int(am["AutoDeleteFilesDays"].(float64)) != 7 {
		t.Fatalf("SetAutoReboot did not preserve short weekday style / AutoDeleteFilesDays: %+v", am)
	}
	if err := cam.SetAutoReboot(ctx, dahua.AutoReboot{Enable: true, Day: 9, Hour: 3}); !errors.Is(err, ErrInvalidParam) {
		t.Fatalf("expected ErrInvalidParam on invalid auto-reboot day, got %v", err)
	}
}

// ============================================================================
// 2. All 12 Shared iVMS Interfaces (xiongmai_ivms.go)
// ============================================================================

func TestXiongmaiIVMSAll12Interfaces(t *testing.T) {
	ctx := context.Background()
	nvrSrv := startFakeXMSofiaServer(t, true)
	nvrCam := newTestXiongmaiCamera(t, nvrSrv, true)

	// 1. RecordScheduleManager
	rs, err := nvrCam.GetRecordSchedule(ctx, 0)
	if err != nil {
		t.Fatalf("GetRecordSchedule: %v", err)
	}
	if !rs.Enabled || rs.Mode != "continuous" || !rs.RecycleRecord || rs.PacketLength != 60 ||
		!rs.WorkState.Recording || rs.WorkState.BitrateKbps != 2048 || rs.WorkState.DiskVolumeMB != 98304 {
		t.Fatalf("GetRecordSchedule unexpected: %+v", rs)
	}
	rsAfter, err := nvrCam.SetRecordSchedule(ctx, 0, RecordScheduleUpdate{
		Mode:          xmTestStringPtr("event"),
		RecycleRecord: xmTestBoolPtr(false),
		PacketLength:  xmTestIntPtr(30),
		PreRecord:     xmTestIntPtr(2), // index 2 -> 10s
	})
	if err != nil {
		t.Fatalf("SetRecordSchedule: %v", err)
	}
	if rsAfter.Mode != "event" || rsAfter.RecycleRecord || rsAfter.PacketLength != 30 || rsAfter.PreRecord != 2 {
		t.Fatalf("SetRecordSchedule read-back = %+v", rsAfter)
	}
	if _, err := nvrCam.SetRecordSchedule(ctx, 0, RecordScheduleUpdate{Mode: xmTestStringPtr("bogus")}); !errors.Is(err, ErrInvalidParam) {
		t.Fatalf("expected ErrInvalidParam on bogus record mode, got %v", err)
	}
	if err := nvrCam.SetStorageProperty(ctx, 0, 2, xmTestBoolPtr(true)); err != nil {
		t.Fatalf("SetStorageProperty: %v", err)
	}

	// 2. StorageWorkModeManager
	for _, tc := range []struct {
		disk     string
		mode     string
		wantType string
		wantPhys int
	}{
		{"Disk-0", "readonly", "ReadOnly", 0},
		{"Disk-1", "redundant", "Redundant", 1},
		{"Disk-0", "readwrite", "ReadWrite", 0},
	} {
		if err := nvrCam.SetStorageWorkMode(ctx, tc.disk, tc.mode); err != nil {
			t.Fatalf("SetStorageWorkMode(%s, %s): %v", tc.disk, tc.mode, err)
		}
		nvrSrv.mu.Lock()
		op := nvrSrv.lastStorageOp
		nvrSrv.mu.Unlock()
		if op["Action"] != "SetType" || op["Type"] != tc.wantType || int(op["SerialNo"].(float64)) != tc.wantPhys {
			t.Fatalf("OPStorageManager = %+v, want SetType/%s SerialNo=%d", op, tc.wantType, tc.wantPhys)
		}
	}
	if err := nvrCam.SetStorageWorkMode(ctx, "Disk-0", "invalid"); !errors.Is(err, ErrInvalidParam) {
		t.Fatalf("expected ErrInvalidParam on invalid workMode, got %v", err)
	}
	if err := nvrCam.SetStorageWorkMode(ctx, "", "readwrite"); !errors.Is(err, ErrInvalidParam) {
		t.Fatalf("expected ErrInvalidParam on empty diskName, got %v", err)
	}

	// 3. HikAudioManager
	aud, err := nvrCam.GetHikAudio(ctx, 0)
	if err != nil {
		t.Fatalf("GetHikAudio: %v", err)
	}
	if aud.Vendor != "xiongmai" || !aud.MainAudioEnabled || aud.MicVolume != 72 || aud.SpeakerVolume != 65 || aud.TalkCodec != "G.711A" {
		t.Fatalf("GetHikAudio = %+v", aud)
	}
	audAfter, err := nvrCam.SetHikAudio(ctx, 0, HikAudioUpdate{
		MicVolume:       xmTestIntPtr(88),
		SpeakerVolume:   xmTestIntPtr(44),
		SubAudioEnabled: xmTestBoolPtr(true),
	})
	if err != nil {
		t.Fatalf("SetHikAudio: %v", err)
	}
	if audAfter.MicVolume != 88 || audAfter.SpeakerVolume != 44 || !audAfter.SubAudioEnabled {
		t.Fatalf("SetHikAudio read-back = %+v", audAfter)
	}
	if _, err := nvrCam.SetHikAudio(ctx, 0, HikAudioUpdate{MicVolume: xmTestIntPtr(105)}); !errors.Is(err, ErrInvalidParam) {
		t.Fatalf("expected ErrInvalidParam on volume > 100, got %v", err)
	}

	// 4. OSDConfigManager
	osd, err := nvrCam.GetOSDConfig(ctx, 0)
	if err != nil {
		t.Fatalf("GetOSDConfig: %v", err)
	}
	if osd.ChannelName != "Gate Cam" || !osd.ShowName || !osd.ShowDateTime || osd.FontSize != 24 || osd.OSDType != 0 || osd.Hour12 {
		t.Fatalf("GetOSDConfig = %+v", osd)
	}
	osdAfter, err := nvrCam.SetOSDConfig(ctx, 0, OSDConfigUpdate{
		ChannelName: xmTestStringPtr("Front Gate"),
		OSDType:     xmTestIntPtr(5), // DD/MM/YYYY
		Hour12:      xmTestBoolPtr(true),
		FontSize:    xmTestIntPtr(32),
	})
	if err != nil {
		t.Fatalf("SetOSDConfig: %v", err)
	}
	if osdAfter.ChannelName != "Front Gate" || osdAfter.OSDType != 5 || !osdAfter.Hour12 || osdAfter.FontSize != 32 {
		t.Fatalf("SetOSDConfig read-back = %+v", osdAfter)
	}

	// 5. PrivacyMaskManager (0..8192 <-> 704x576)
	pm, err := nvrCam.GetPrivacyMask(ctx, 0)
	if err != nil {
		t.Fatalf("GetPrivacyMask: %v", err)
	}
	if !pm.Enabled || pm.MaxZones != 4 || pm.CanvasW != 704 || pm.CanvasH != 576 || len(pm.Zones) != 1 {
		t.Fatalf("GetPrivacyMask = %+v", pm)
	}
	wantZones := []PrivacyMaskZone{{X: 100, Y: 100, W: 200, H: 150}}
	pmAfter, err := nvrCam.SetPrivacyMask(ctx, 0, PrivacyMaskUpdate{Enabled: xmTestBoolPtr(true), Zones: &wantZones})
	if err != nil {
		t.Fatalf("SetPrivacyMask: %v", err)
	}
	if len(pmAfter.Zones) != 1 || pmAfter.Zones[0].X != 100 || pmAfter.Zones[0].Y != 100 || pmAfter.Zones[0].W != 200 || pmAfter.Zones[0].H != 150 {
		t.Fatalf("SetPrivacyMask 704x576<->8192 round-trip mismatch: %+v", pmAfter)
	}
	// Disable omitting Zones -> CoversNum=0; re-enable omitting Zones -> restores zone & CoversNum=1.
	pmDis, err := nvrCam.SetPrivacyMask(ctx, 0, PrivacyMaskUpdate{Enabled: xmTestBoolPtr(false)})
	if err != nil || pmDis.Enabled || len(pmDis.Zones) != 0 {
		t.Fatalf("SetPrivacyMask(false): %+v err=%v", pmDis, err)
	}
	pmRe, err := nvrCam.SetPrivacyMask(ctx, 0, PrivacyMaskUpdate{Enabled: xmTestBoolPtr(true)})
	if err != nil || !pmRe.Enabled || len(pmRe.Zones) != 1 || pmRe.Zones[0].X != 100 {
		t.Fatalf("SetPrivacyMask(re-enable): %+v err=%v", pmRe, err)
	}
	badZones := []PrivacyMaskZone{{X: 700, Y: 10, W: 50, H: 50}}
	if _, err := nvrCam.SetPrivacyMask(ctx, 0, PrivacyMaskUpdate{Zones: &badZones}); !errors.Is(err, ErrInvalidParam) {
		t.Fatalf("expected ErrInvalidParam on out-of-bounds privacy mask, got %v", err)
	}

	// 6. MotionManager (NVR 16x12 resampled to 22x18 + EventHandler)
	mot, err := nvrCam.GetMotionConfig(ctx, 0)
	if err != nil {
		t.Fatalf("GetMotionConfig (16x12 NVR): %v", err)
	}
	if !mot.Enabled || mot.Sensitivity != 3 || len(mot.Grid) != 18 || len(mot.Grid[0]) != 22 || mot.FullScreen || mot.CellCount == 0 {
		t.Fatalf("GetMotionConfig unexpected: enabled=%v sens=%d dims=%dx%d full=%v cells=%d",
			mot.Enabled, mot.Sensitivity, len(mot.Grid), len(mot.Grid[0]), mot.FullScreen, mot.CellCount)
	}
	if !mot.Grid[0][0] || mot.Grid[17][21] {
		t.Fatalf("expected top-left quadrant resampled to 22x18 (grid[0][0]=true, grid[17][21]=false)")
	}
	motAfter, err := nvrCam.SetMotionConfig(ctx, 0, MotionConfigUpdate{
		Sensitivity:    xmTestIntPtr(5), // -> Xiongmai Level 6
		FullScreen:     xmTestBoolPtr(true),
		AudibleWarning: xmTestBoolPtr(true),
		EmailWarning:   xmTestBoolPtr(true),
	})
	if err != nil {
		t.Fatalf("SetMotionConfig: %v", err)
	}
	if motAfter.Sensitivity != 5 || !motAfter.FullScreen || motAfter.CellCount != 22*18 || !motAfter.AudibleWarning || !motAfter.EmailWarning {
		t.Fatalf("SetMotionConfig read-back = %+v", motAfter)
	}
	if _, err := nvrCam.SetMotionConfig(ctx, 0, MotionConfigUpdate{Sensitivity: xmTestIntPtr(9)}); !errors.Is(err, ErrInvalidParam) {
		t.Fatalf("expected ErrInvalidParam on sensitivity > 5, got %v", err)
	}

	// 7. ExceptionManager (all 5 tables incl. Alarm.NetIPConflict + partial 107 degradation)
	ex, err := nvrCam.GetExceptions(ctx)
	if err != nil {
		t.Fatalf("GetExceptions: %v", err)
	}
	if len(ex.Items) != 5 {
		t.Fatalf("expected 5 exception items, got %d: %+v", len(ex.Items), ex.Items)
	}
	foundIPConflict := false
	for _, it := range ex.Items {
		if it.Key == "ipConflict" && it.MonitorWarning && it.AudibleWarning && it.NotifyCenter && it.AlarmOut && it.Email {
			foundIPConflict = true
		}
	}
	if !foundIPConflict {
		t.Fatalf("Alarm.NetIPConflict not mapped accurately: %+v", ex.Items)
	}
	exAfter, err := nvrCam.SetExceptions(ctx, ExceptionsUpdate{
		Items: []ExceptionItem{{Key: "ipConflict", MonitorWarning: true, AudibleWarning: false, NotifyCenter: true, AlarmOut: false, Email: false}},
	})
	if err != nil {
		t.Fatalf("SetExceptions: %v", err)
	}
	for _, it := range exAfter.Items {
		if it.Key == "ipConflict" && (it.AudibleWarning || it.AlarmOut || !it.MonitorWarning) {
			t.Fatalf("SetExceptions ipConflict did not update: %+v", it)
		}
	}
	// Partial Ret=107 on 2 of 5 tables degrades cleanly and returns remaining 3 items!
	nvrSrv.mu.Lock()
	nvrSrv.retOverrides["Alarm.NetAbort"] = xiongmai.RetNoPower
	nvrSrv.retOverrides["Alarm.NetIPConflict"] = xiongmai.RetNoPower
	nvrSrv.mu.Unlock()
	exPartial, err := nvrCam.GetExceptions(ctx)
	if err != nil || len(exPartial.Items) != 3 {
		t.Fatalf("expected 3 readable exception items on partial Ret=107, got len=%d err=%v", len(exPartial.Items), err)
	}
	// Restore overrides for subsequent tests.
	nvrSrv.mu.Lock()
	delete(nvrSrv.retOverrides, "Alarm.NetAbort")
	delete(nvrSrv.retOverrides, "Alarm.NetIPConflict")
	nvrSrv.mu.Unlock()

	// 8. EzvizCloudManager (CloudType: "xmeye_p2p", handles live typo "Conneted" AND "Connected")
	cloud, err := nvrCam.GetEzvizCloud(ctx)
	if err != nil {
		t.Fatalf("GetEzvizCloud (Conneted): %v", err)
	}
	if !cloud.Enabled || !cloud.Online || cloud.DevStatus != 1 || cloud.CloudType != "xmeye_p2p" || cloud.Domain != "p2p.xmeye.net" {
		t.Fatalf("GetEzvizCloud = %+v", cloud)
	}
	// Also test properly spelled "Connected"
	nvrSrv.mu.Lock()
	nvrSrv.configs["Status.NatInfo"].(map[string]any)["NatStatus"] = "Connected"
	nvrSrv.mu.Unlock()
	cloud2, err := nvrCam.SetEzvizCloud(ctx, EzvizCloudUpdate{Enabled: xmTestBoolPtr(false)})
	if err != nil || cloud2.Enabled || !cloud2.Online || cloud2.CloudType != "xmeye_p2p" {
		t.Fatalf("SetEzvizCloud = %+v, err=%v", cloud2, err)
	}

	// 9. NetworkAdvancedManager (NetCommon + NetWork.Upnp + NetWork.RTSP + XMeyeMTU)
	netAdv, err := nvrCam.GetNetworkAdvanced(ctx)
	if err != nil {
		t.Fatalf("GetNetworkAdvanced: %v", err)
	}
	if netAdv.HTTPPort != 80 || netAdv.SDKPort != 34567 || netAdv.RTSPPort != 554 || netAdv.MTU != 1400 || !netAdv.UPnPEnabled || !netAdv.UPnPWorking {
		t.Fatalf("GetNetworkAdvanced = %+v", netAdv)
	}
	netAdvAfter, rebootRec, err := nvrCam.SetNetworkAdvanced(ctx, NetworkAdvancedUpdate{
		HTTPPort:    xmTestIntPtr(8088),
		UPnPEnabled: xmTestBoolPtr(false),
		MTU:         xmTestIntPtr(1380),
	})
	if err != nil {
		t.Fatalf("SetNetworkAdvanced: %v", err)
	}
	if !rebootRec || netAdvAfter.HTTPPort != 8088 || netAdvAfter.UPnPEnabled || netAdvAfter.MTU != 1380 {
		t.Fatalf("SetNetworkAdvanced = %+v, rebootRec=%v", netAdvAfter, rebootRec)
	}
	if _, _, err := nvrCam.SetNetworkAdvanced(ctx, NetworkAdvancedUpdate{MTU: xmTestIntPtr(200)}); !errors.Is(err, ErrInvalidParam) {
		t.Fatalf("expected ErrInvalidParam on MTU < 576, got %v", err)
	}

	// 10. SecurityManager (General.General + NetWork.NetIPFilter)
	sec, err := nvrCam.GetSecurityConfig(ctx)
	if err != nil {
		t.Fatalf("GetSecurityConfig: %v", err)
	}
	if sec.DeviceName != "XM-Control-Box" || !sec.RecycleRecord || sec.AccessFilterEnabled == nil || !*sec.AccessFilterEnabled {
		t.Fatalf("GetSecurityConfig = %+v", sec)
	}
	secAfter, err := nvrCam.SetSecurityConfig(ctx, SecurityConfigUpdate{
		DeviceName:          xmTestStringPtr("XM-Box-Hardened"),
		AccessFilterEnabled: xmTestBoolPtr(false),
	})
	if err != nil || secAfter.DeviceName != "XM-Box-Hardened" || *secAfter.AccessFilterEnabled {
		t.Fatalf("SetSecurityConfig = %+v, err=%v", secAfter, err)
	}

	// 11. ZoneDSTManager (System.TimeZone.timeMin + General.Location)
	zd, err := nvrCam.GetZoneAndDST(ctx)
	if err != nil {
		t.Fatalf("GetZoneAndDST: %v", err)
	}
	if zd.TimezoneIndex != -420 || zd.DSTEnabled || zd.BeginPoint == nil || zd.BeginPoint.Month != 3 {
		t.Fatalf("GetZoneAndDST = %+v", zd)
	}
	zdAfter, err := nvrCam.SetZoneAndDST(ctx, ZoneAndDSTUpdate{
		TimezoneIndex: xmTestIntPtr(-480), // UTC+08:00
		DSTEnabled:    xmTestBoolPtr(true),
		BeginPoint:    &DSTTimePointInfo{Month: 4, WeekNo: 1, WeekDate: 0, Hour: 2, Minute: 0},
	})
	if err != nil || zdAfter.TimezoneIndex != -480 || !zdAfter.DSTEnabled || zdAfter.DSTBiasMin != 60 || zdAfter.BeginPoint.Month != 4 {
		t.Fatalf("SetZoneAndDST = %+v, err=%v", zdAfter, err)
	}
	if _, err := nvrCam.SetZoneAndDST(ctx, ZoneAndDSTUpdate{TimezoneIndex: xmTestIntPtr(9999)}); !errors.Is(err, ErrInvalidParam) {
		t.Fatalf("expected ErrInvalidParam on out-of-range timezoneIndex, got %v", err)
	}

	// 12. CapabilitiesManager (NVR vs IPC flags)
	nvrCaps, err := nvrCam.GetDeviceCapabilities(ctx)
	if err != nil {
		t.Fatalf("NVR GetDeviceCapabilities: %v", err)
	}
	if nvrCaps.Vendor != "xiongmai" || nvrCaps.MaxPresets != 255 || nvrCaps.MaxPTZSpeed != 8 ||
		nvrCaps.SupportsSMART || !nvrCaps.SupportsNVRChannels || nvrCaps.SupportsDeterrenceLight ||
		nvrCaps.SupportsDeterrenceSpeaker || !nvrCaps.SupportsSMD || !nvrCaps.SupportsAuditLogs ||
		!nvrCaps.SupportsUsersSessions || !nvrCaps.SupportsRecordSchedule || !nvrCaps.SupportsSecurity || !nvrCaps.SupportsExceptions {
		t.Fatalf("NVR GetDeviceCapabilities mismatch: %+v", nvrCaps)
	}

	ipcSrv := startFakeXMSofiaServer(t, false)
	ipcCam := newTestXiongmaiCamera(t, ipcSrv, false)
	ipcCaps, err := ipcCam.GetDeviceCapabilities(ctx)
	if err != nil {
		t.Fatalf("IPC GetDeviceCapabilities: %v", err)
	}
	if ipcCaps.Vendor != "xiongmai" || ipcCaps.MaxPresets != 255 || ipcCaps.MaxPTZSpeed != 8 ||
		ipcCaps.SupportsSMART || ipcCaps.SupportsNVRChannels || !ipcCaps.SupportsDeterrenceLight ||
		!ipcCaps.SupportsDeterrenceSpeaker || !ipcCaps.SupportsSMD || !ipcCaps.HasWDR || !ipcCaps.HasPrivacyMask {
		t.Fatalf("IPC GetDeviceCapabilities mismatch: %+v", ipcCaps)
	}
}

// ============================================================================
// 3. All 9 SmartPSS / NVR Superpower Interfaces (xiongmai_smartpss.go)
// ============================================================================

func TestXiongmaiSmartPSSAll9Interfaces(t *testing.T) {
	ctx := context.Background()

	nvrSrv := startFakeXMSofiaServer(t, true)
	nvrCam := newTestXiongmaiCamera(t, nvrSrv, true)

	ipcSrv := startFakeXMSofiaServer(t, false)
	ipcCam := newTestXiongmaiCamera(t, ipcSrv, false)

	// 1. PTZPresetManager: IPC returns sorted presets; NVR Ret=607 returns clean empty slice; Ret=107 -> ErrAuthorityDenied.
	ipcPresets, err := ipcCam.GetPTZPresets(ctx, 0)
	if err != nil || len(ipcPresets) != 2 || ipcPresets[0].Index != 1 || ipcPresets[1].Index != 5 {
		t.Fatalf("IPC GetPTZPresets = %+v, err=%v", ipcPresets, err)
	}
	nvrPresets, err := nvrCam.GetPTZPresets(ctx, 0)
	if err != nil || len(nvrPresets) != 0 {
		t.Fatalf("NVR GetPTZPresets (Ret=607) expected empty slice + nil err, got %+v, err=%v", nvrPresets, err)
	}
	ipcSrv.mu.Lock()
	ipcSrv.retOverrides["Uart.PTZPreset.[0]"] = xiongmai.RetNoPower
	ipcSrv.mu.Unlock()
	if _, err := ipcCam.GetPTZPresets(ctx, 0); !errors.Is(err, ErrAuthorityDenied) {
		t.Fatalf("expected ErrAuthorityDenied on PTZPresets Ret=107, got %v", err)
	}

	// 2. HDDHealthDevice (honest SmartSupported: false, Status, DirverType, capacity, free, timestamps)
	disks, err := nvrCam.GetHDDHealth(ctx)
	if err != nil || len(disks) != 2 {
		t.Fatalf("GetHDDHealth = %+v, err=%v", disks, err)
	}
	if disks[0].SmartSupported || disks[0].WorkGroup != "ReadWrite" || disks[0].CapacityMB != 65536 ||
		disks[0].UsedMB != 49152 || disks[0].Health != "healthy" ||
		!strings.Contains(disks[0].HealthReason, "free=16384MB") ||
		!strings.Contains(disks[0].HealthReason, "2026-11-01") {
		t.Fatalf("Disk 0 HDDHealth mismatch: %+v", disks[0])
	}
	if disks[1].SmartSupported || disks[1].WorkGroup != "ReadOnly" || disks[1].Health != "critical" ||
		!strings.Contains(disks[1].HealthReason, "status=2") {
		t.Fatalf("Disk 1 HDDHealth mismatch: %+v", disks[1])
	}

	// 3. SystemTelemetryDevice (DeviceRunTime*60 uptime, model, serial, firmware; CPU/RAM=0)
	tel, err := nvrCam.GetSystemTelemetry(ctx)
	if err != nil {
		t.Fatalf("GetSystemTelemetry: %v", err)
	}
	if tel.UptimeSeconds != 240*60 || tel.SerialNumber != "XM-NVR-SN-42" || tel.DeviceType != "NVR-32CH-XM" ||
		tel.Processor != "NBD80N32RA-KL-V3" || !strings.HasPrefix(tel.FirmwareVersion, "V5.00.") ||
		tel.CPUUsagePercent != 0 || tel.MemoryTotalMB != 0 || tel.MemoryFreeMB != 0 || tel.MemoryUsedPercent != 0 {
		t.Fatalf("GetSystemTelemetry = %+v", tel)
	}

	// 4. SMDManager: IPC (HumanDetection) AND NVR (Analyze PEARule + CarShapeDetection)
	ipcSMD, err := ipcCam.GetSMD(ctx, 0)
	if err != nil || !ipcSMD.Supported || !ipcSMD.Enabled || !ipcSMD.Human || ipcSMD.TableName != "Detect.HumanDetection" {
		t.Fatalf("IPC GetSMD = %+v, err=%v", ipcSMD, err)
	}
	ipcSMDAfter, err := ipcCam.SetSMD(ctx, 0, SMDConfigUpdate{Sensitivity: xmTestStringPtr("High"), Enabled: xmTestBoolPtr(false)})
	if err != nil || ipcSMDAfter.Enabled || ipcSMDAfter.Sensitivity != "High" {
		t.Fatalf("IPC SetSMD = %+v, err=%v", ipcSMDAfter, err)
	}

	nvrSMD, err := nvrCam.GetSMD(ctx, 0)
	if err != nil || !nvrSMD.Supported || !nvrSMD.Human || nvrSMD.Vehicle || !strings.Contains(nvrSMD.TableName, "Detect.Analyze") {
		t.Fatalf("NVR GetSMD = %+v, err=%v", nvrSMD, err)
	}
	nvrSMDAfter, err := nvrCam.SetSMD(ctx, 0, SMDConfigUpdate{Vehicle: xmTestBoolPtr(true), Sensitivity: xmTestStringPtr("Low")})
	if err != nil || !nvrSMDAfter.Vehicle || nvrSMDAfter.Sensitivity != "Low" {
		t.Fatalf("NVR SetSMD = %+v, err=%v", nvrSMDAfter, err)
	}
	if _, err := nvrCam.SetSMD(ctx, 0, SMDConfigUpdate{Sensitivity: xmTestStringPtr("Turbo")}); !errors.Is(err, ErrInvalidParam) {
		t.Fatalf("expected ErrInvalidParam on invalid SMD sensitivity, got %v", err)
	}

	// 5. DeterrenceManager: IPC supports light ("white_light") & speaker; pure NVR returns honest ErrUnsupported!
	if _, err := nvrCam.GetDeterrence(ctx, 0); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported on pure NVR GetDeterrence, got %v", err)
	}
	if _, err := nvrCam.TriggerDeterrence(ctx, 0, "white_light", true); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported on pure NVR TriggerDeterrence, got %v", err)
	}
	ipcDet, err := ipcCam.GetDeterrence(ctx, 0)
	if err != nil || !ipcDet.Supported || !ipcDet.SupportedLight || !ipcDet.SupportedSpeaker || ipcDet.LightOn {
		t.Fatalf("IPC GetDeterrence = %+v, err=%v", ipcDet, err)
	}
	ipcDetAfter, err := ipcCam.TriggerDeterrence(ctx, 0, "white_light", true)
	if err != nil || !ipcDetAfter.LightOn {
		t.Fatalf("IPC TriggerDeterrence(white_light, true) = %+v, err=%v", ipcDetAfter, err)
	}
	ipcDetSpk, err := ipcCam.TriggerDeterrence(ctx, 0, "speaker", true)
	if err != nil || !ipcDetSpk.SpeakerOn {
		t.Fatalf("IPC TriggerDeterrence(speaker, true) = %+v, err=%v", ipcDetSpk, err)
	}
	if _, err := ipcCam.TriggerDeterrence(ctx, 0, "laser", true); !errors.Is(err, ErrInvalidParam) {
		t.Fatalf("expected ErrInvalidParam on unknown deterrence target, got %v", err)
	}

	// 6. NVRChannelManager: Live Channels (ZERO passwords!), LAN UDP :34569 Discovery, Add/Update/Delete
	live, err := nvrCam.GetNVRChannelsLive(ctx)
	if err != nil {
		t.Fatalf("GetNVRChannelsLive: %v", err)
	}
	liveJSON, _ := json.Marshal(live)
	if strings.Contains(string(liveJSON), testXMFixtureRemoteCred) {
		t.Fatalf("remote camera credential leaked in GetNVRChannelsLive JSON: %s", string(liveJSON))
	}
	if live.TotalChannels != 4 || live.ActiveChannels != 1 || len(live.Channels) != 4 ||
		live.Channels[0].Status != "Connected" || !live.Channels[0].Online || live.Channels[0].BitRateKbps != 2048 ||
		live.Channels[1].Status != "Disconnected" || live.Channels[2].Status != "Unconfigured" {
		t.Fatalf("GetNVRChannelsLive unexpected: %+v", live)
	}

	// Mock LAN UDP :34569 discovery deterministically.
	origDiscover := discoverXiongmaiUDP
	t.Cleanup(func() { discoverXiongmaiUDP = origDiscover })
	discoverXiongmaiUDP = func(_ context.Context, _ time.Duration) ([]xiongmai.DiscoveredDevice, error) {
		return []xiongmai.DiscoveredDevice{
			{IP: "192.168.1.50", TCPPort: 34567, HTTPPort: 80, MAC: "00:12:17:01:02:03", SerialNo: "XM-CAM-50", DeviceModel: "IPC"},
			{IP: "192.168.1.99", TCPPort: 34567, HTTPPort: 80, MAC: "00:12:17:01:02:04", SerialNo: "XM-CAM-99", DeviceModel: "IPC"},
		}, nil
	}
	discAll, err := nvrCam.DiscoverNVRCameras(ctx, "", "", 1)
	if err != nil || len(discAll) != 2 || discAll[0].Vendor != "xiongmai" || discAll[0].Protocol != "NETIP" {
		t.Fatalf("DiscoverNVRCameras(all) = %+v, err=%v", discAll, err)
	}
	discRange, err := nvrCam.DiscoverNVRCameras(ctx, "192.168.1.40", "192.168.1.60", 1)
	if err != nil || len(discRange) != 1 || discRange[0].IP != "192.168.1.50" {
		t.Fatalf("DiscoverNVRCameras(range) = %+v, err=%v", discRange, err)
	}
	if _, err := nvrCam.DiscoverNVRCameras(ctx, "bad-ip", "192.168.1.60", 1); !errors.Is(err, ErrInvalidParam) {
		t.Fatalf("expected ErrInvalidParam on invalid IPv4 range, got %v", err)
	}

	// ManageNVRChannel: add -> update (blank password preserves existing!) -> delete
	if err := nvrCam.ManageNVRChannel(ctx, NVRChannelManageRequest{
		Action: "add", Channel: 2, Name: "New Cam", IP: "192.168.1.55", Port: 34567, Protocol: "NETIP",
		Username: "admin", Password: testXMFixtureRemoteCred,
	}); err != nil {
		t.Fatalf("ManageNVRChannel(add): %v", err)
	}
	if err := nvrCam.ManageNVRChannel(ctx, NVRChannelManageRequest{
		Action: "update", Channel: 2, IP: "192.168.1.56", // blank password preserves existing
	}); err != nil {
		t.Fatalf("ManageNVRChannel(update): %v", err)
	}
	nvrSrv.mu.Lock()
	remArr := nvrSrv.configs["NetWork.RemoteDeviceV3"].([]any)
	ch2Dec := remArr[2].(map[string]any)["Decoder"].([]any)[0].(map[string]any)
	nvrSrv.mu.Unlock()
	if ch2Dec["IPAddress"] != "192.168.1.56" || ch2Dec["PassWord"] != testXMFixtureRemoteCred {
		t.Fatalf("update did not preserve credential or update IP: %+v", ch2Dec)
	}
	if err := nvrCam.ManageNVRChannel(ctx, NVRChannelManageRequest{Action: "delete", Channel: 2}); err != nil {
		t.Fatalf("ManageNVRChannel(delete): %v", err)
	}
	nvrSrv.mu.Lock()
	ch2Slot := nvrSrv.configs["NetWork.RemoteDeviceV3"].([]any)[2].(map[string]any)
	nvrSrv.mu.Unlock()
	if ch2Slot["Enable"] != false || ch2Slot["SingleConnId"] != "0x00000000" {
		t.Fatalf("delete did not clear slot cleanly: %+v", ch2Slot)
	}
	if err := nvrCam.ManageNVRChannel(ctx, NVRChannelManageRequest{Action: "add", Channel: 2, IP: "not-an-ip"}); !errors.Is(err, ErrInvalidParam) {
		t.Fatalf("expected ErrInvalidParam on invalid IPv4 add, got %v", err)
	}

	// 7. DeviceLogReader (paginated OPLogQuery: 128 + 5 = 133 entries)
	start := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 12, 7, 23, 59, 59, 0, time.UTC)
	logs, err := nvrCam.QueryDeviceLogs(ctx, start, end, 200)
	if err != nil || len(logs) != 133 || logs[0].Type != "LogIn" || logs[132].ID != 132 {
		t.Fatalf("QueryDeviceLogs got len=%d err=%v", len(logs), err)
	}
	if _, err := nvrCam.QueryDeviceLogs(ctx, end, start, 10); !errors.Is(err, ErrInvalidParam) {
		t.Fatalf("expected ErrInvalidParam when end < start, got %v", err)
	}

	// 8. UsersSessionsManager (ZERO password hashes, graceful 107 degradation, create/delete, KickSession -> ErrUnsupported)
	us, err := nvrCam.GetUsersAndSessions(ctx)
	if err != nil {
		t.Fatalf("GetUsersAndSessions: %v", err)
	}
	usJSON, _ := json.Marshal(us)
	if strings.Contains(string(usJSON), testXMFixtureLeakHash) {
		t.Fatalf("password hash leaked in UsersSessionsInfo JSON: %s", string(usJSON))
	}
	if us.AuthorityLimited || len(us.Users) != 1 || us.Users[0].Name != "admin" || len(us.Groups) != 2 || len(us.Sessions) != 0 {
		t.Fatalf("GetUsersAndSessions = %+v", us)
	}
	if err := nvrCam.ManageUser(ctx, ManageUserRequest{
		Action: "create", Name: "operator1", Password: testXMFixtureNewUserCred, Group: "user", Memo: "shift op",
	}); err != nil {
		t.Fatalf("ManageUser(create): %v", err)
	}
	if err := nvrCam.ManageUser(ctx, ManageUserRequest{Action: "delete", Name: "operator1"}); err != nil {
		t.Fatalf("ManageUser(delete): %v", err)
	}
	if err := nvrCam.KickSession(ctx, 1); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported from KickSession, got %v", err)
	}
	if err := nvrCam.ManageUser(ctx, ManageUserRequest{Action: "create", Name: "nopass"}); !errors.Is(err, ErrInvalidParam) {
		t.Fatalf("expected ErrInvalidParam when creating user without password, got %v", err)
	}

	// Graceful Ret=107 on GetUsersAndSessions -> AuthorityLimited: true, nil error!
	nvrSrv.mu.Lock()
	nvrSrv.usersRet = xiongmai.RetNoPower
	nvrSrv.groupsRet = xiongmai.RetNoPower
	nvrSrv.addUserRet = xiongmai.RetNoPower
	nvrSrv.mu.Unlock()
	usLim, err := nvrCam.GetUsersAndSessions(ctx)
	if err != nil || !usLim.AuthorityLimited || len(usLim.DeniedMethods) < 2 {
		t.Fatalf("expected graceful AuthorityLimited on Ret=107, got %+v err=%v", usLim, err)
	}
	if err := nvrCam.ManageUser(ctx, ManageUserRequest{Action: "create", Name: "denied", Password: testXMFixtureNewUserCred}); !errors.Is(err, ErrAuthorityDenied) {
		t.Fatalf("expected ErrAuthorityDenied on AddUser Ret=107, got %v", err)
	}

	// 9. ConfigBackupRestoreManager (Sofia 1542 -> sofia-bin, Ret=107 -> json-bundle fallback, Safe Restore preserving network)
	bkpBin, err := nvrCam.ExportConfigBackup(ctx)
	if err != nil {
		t.Fatalf("ExportConfigBackup(sofia-bin): %v", err)
	}
	bkpBinJSON, _ := json.Marshal(bkpBin)
	if strings.Contains(string(bkpBinJSON), "XM-SOFIA-BIN-BACKUP-OPAQUE-BYTES") {
		t.Fatalf("raw backup bytes leaked into ConfigBackupInfo JSON: %s", string(bkpBinJSON))
	}
	if bkpBin.Format != "sofia-bin" || bkpBin.SizeBytes != len(nvrSrv.exportRaw) || len(bkpBin.SHA256) != 64 {
		t.Fatalf("ExportConfigBackup(sofia-bin) = %+v", bkpBin)
	}

	// Ret=107 on ConfigExport 1542 -> automatic sanitized json-bundle fallback!
	nvrSrv.mu.Lock()
	nvrSrv.exportRet = xiongmai.RetNoPower
	nvrSrv.mu.Unlock()
	bkpJSON, err := nvrCam.ExportConfigBackup(ctx)
	if err != nil || bkpJSON.Format != "json-bundle" || bkpJSON.SizeBytes == 0 || len(bkpJSON.Sections) == 0 {
		t.Fatalf("ExportConfigBackup(json-bundle fallback) = %+v, err=%v", bkpJSON, err)
	}

	preserved, err := nvrCam.RestoreConfigSafe(ctx, []string{"Record"})
	if err != nil {
		t.Fatalf("RestoreConfigSafe: %v", err)
	}
	nvrSrv.mu.Lock()
	defOpts := nvrSrv.lastDefaultOpts
	nvrSrv.mu.Unlock()
	if defOpts["NetCommon"] || defOpts["NetServer"] || defOpts["Account"] || defOpts["Record"] || !defOpts["Encode"] {
		t.Fatalf("RestoreConfigSafe OPDefaultConfig invariant violated: opts=%+v preserved=%v", defOpts, preserved)
	}
}

func TestXiongmaiEdgeCasesAndErrorMapping(t *testing.T) {
	ctx := context.Background()

	// 1. IPC 22x18 motion grid round-trip + invalid grid -> ErrInvalidParam
	ipcSrv := startFakeXMSofiaServer(t, false)
	ipcCam := newTestXiongmaiCamera(t, ipcSrv, false)

	customGrid := make([][]bool, 18)
	for r := range customGrid {
		customGrid[r] = make([]bool, 22)
	}
	customGrid[2][5] = true
	customGrid[15][20] = true
	mot, err := ipcCam.SetMotionConfig(ctx, 0, MotionConfigUpdate{
		Grid:        customGrid,
		Sensitivity: xmTestIntPtr(0), // -> Xiongmai Level 1
	})
	if err != nil {
		t.Fatalf("IPC SetMotionConfig(22x18): %v", err)
	}
	if mot.Sensitivity != 0 || mot.CellCount != 2 || !mot.Grid[2][5] || !mot.Grid[15][20] {
		t.Fatalf("IPC 22x18 round-trip mismatch: sens=%d cells=%d", mot.Sensitivity, mot.CellCount)
	}
	if _, err := ipcCam.SetMotionConfig(ctx, 0, MotionConfigUpdate{Grid: [][]bool{{true}}}); !errors.Is(err, ErrInvalidParam) {
		t.Fatalf("expected ErrInvalidParam on 1x1 motion grid, got %v", err)
	}

	// 2. Custom RecordSchedule Days (Mon=0 -> XM day 1, Sun=6 -> XM day 0) + "off" mode
	recCustom, err := ipcCam.SetRecordSchedule(ctx, 0, RecordScheduleUpdate{
		Days: []RecordDayInfo{
			{Day: 0, Segments: []RecordSegmentInfo{{StartH: 8, StartM: 0, StopH: 18, StopM: 0, RecordType: 0}}},
			{Day: 6, AllDay: true, RecordType: 1},
		},
	})
	if err != nil {
		t.Fatalf("SetRecordSchedule(custom Days): %v", err)
	}
	if recCustom.Mode != "custom" || len(recCustom.Days[0].Segments) != 1 || recCustom.Days[0].Segments[0].StartH != 8 ||
		!recCustom.Days[6].AllDay || recCustom.Days[6].RecordType != 1 {
		t.Fatalf("SetRecordSchedule custom days mismatch: %+v", recCustom)
	}
	recOff, err := ipcCam.SetRecordSchedule(ctx, 0, RecordScheduleUpdate{Mode: xmTestStringPtr("off")})
	if err != nil || recOff.Enabled || recOff.Mode != "off" {
		t.Fatalf("SetRecordSchedule(off) = %+v, err=%v", recOff, err)
	}

	// 3. SetZoneAndDST signed hour offset (+7 -> -420)
	zd7, err := ipcCam.SetZoneAndDST(ctx, ZoneAndDSTUpdate{TimezoneIndex: xmTestIntPtr(7)})
	if err != nil || zd7.TimezoneIndex != -420 {
		t.Fatalf("SetZoneAndDST(+7) = %+v, err=%v", zd7, err)
	}

	// 4. Total Ret=107 across all 5 exception tables -> ErrAuthorityDenied (HTTP 403)
	ipcSrv.mu.Lock()
	for _, tbl := range []string{
		xiongmai.TableStorageLowSpace,
		xiongmai.TableStorageFailure,
		xiongmai.TableStorageNotExist,
		xiongmai.TableAlarmNetAbort,
		xiongmai.TableAlarmIPConflict,
	} {
		ipcSrv.retOverrides[tbl] = xiongmai.RetNoPower
	}
	ipcSrv.mu.Unlock()
	if _, err := ipcCam.GetExceptions(ctx); !errors.Is(err, ErrAuthorityDenied) {
		t.Fatalf("expected ErrAuthorityDenied when all 5 exception tables return Ret=107, got %v", err)
	}

	// 5. SetStaticIP invalid IPv4 -> ErrInvalidParam
	if err := ipcCam.SetStaticIP(ctx, "eth0", false, "999.1.1.1", "255.255.255.0", "192.168.1.1", nil); !errors.Is(err, ErrInvalidParam) {
		t.Fatalf("expected ErrInvalidParam on invalid static IP, got %v", err)
	}

	// 6. NVR child channel resolution (NVRChannel=2 -> 0-based channel 1)
	ipcSrv.mu.Lock()
	ipcSrv.configs["AVEnc.VideoColor.[1]"] = []any{
		map[string]any{
			"Enable": true, "TimeSection": "0 00:00:00-24:00:00",
			"VideoColorParam": map[string]any{"Brightness": 77, "Contrast": 50, "Saturation": 50, "Hue": 50, "Acutance": 50},
		},
	}
	ipcSrv.mu.Unlock()
	childCam := newTestXiongmaiCamera(t, ipcSrv, false)
	childCam.device.NVRChannel = 2
	col1, _, err := childCam.GetPicture(ctx, 0)
	if err != nil || col1["Brightness"] != 77 {
		t.Fatalf("child NVRChannel=2 GetPicture(0) = %+v, err=%v", col1, err)
	}

	// 7. Linked-NVR standalone IPC (NVRID != "", NVRChannel == 4) must stay on channel 0.
	linkedCam := &xiongmaiCamera{device: config.Device{NVRID: "192.168.1.138:80", NVRChannel: 4}}
	if got := linkedCam.resolveChannel(0); got != 0 {
		t.Fatalf("linked IPC resolveChannel(0) = %d, want 0", got)
	}
}
