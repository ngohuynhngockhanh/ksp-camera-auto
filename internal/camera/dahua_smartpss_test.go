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
)

const (
	testDahuaFixtureCred = "UnitTestDahuaFix#01"
	testDahuaNewUserCred = "UnitTestUserFix#02"
	testDahuaLeakMarker  = "SECRET_HASH_SHOULD_NEVER_LEAK_XYZ"
)

type fakeSmartPSSDVRIP struct {
	ln   net.Listener
	host string
	port int

	mu sync.Mutex

	authorityDenyTables  map[string]bool
	authorityDenyMethods map[string]bool
	noMotionTable        bool
	deterrenceLight      bool
	deterrenceSpeaker    bool
	lightState           string
	speakerState         string
	smartTrackSupported  bool
	smartTrack           bool
	lensMaskSupported    bool
	lensMask             bool
	lastPTZCode          string
	lastPTZArg2          int
	lastWorkModeDisk     string
	lastWorkModeVal      string
	kickedSessions       []int64
	createdUsers         []string
	deletedUsers         []string
	addedNVRChannels     []int
	updatedNVRChannels   []int
	deletedNVRChannels   []int
	restoredTables       []string

	tables map[string]any
}

func startFakeSmartPSSDVRIP(t *testing.T) *fakeSmartPSSDVRIP {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen fake dvrip: %v", err)
	}
	h, pStr, _ := net.SplitHostPort(ln.Addr().String())
	p, _ := strconv.Atoi(pStr)

	s := &fakeSmartPSSDVRIP{
		ln:                   ln,
		host:                 h,
		port:                 p,
		authorityDenyTables:  map[string]bool{},
		authorityDenyMethods: map[string]bool{},
		deterrenceLight:      true,
		deterrenceSpeaker:    true,
		lightState:           "Off",
		speakerState:         "Off",
		smartTrackSupported:  true,
		smartTrack:           true,
		lensMaskSupported:    true,
		lensMask:             false,
		tables:               seedFakeDahuaTables(),
	}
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

func seedFakeDahuaTables() map[string]any {
	ts := make([]any, 7)
	for d := 0; d < 7; d++ {
		ts[d] = []any{
			"1 00:00:00-24:00:00",
			"0 00:00:00-24:00:00",
			"0 00:00:00-24:00:00",
			"0 00:00:00-24:00:00",
			"0 00:00:00-24:00:00",
			"0 00:00:00-24:00:00",
		}
	}
	region := make([]any, 18)
	for i := range region {
		region[i] = float64(dahua.MotionRowFullMask)
	}
	return map[string]any{
		"Record": []any{
			map[string]any{
				"Enable": true, "PreRecord": float64(5), "MaxRecordTime": float64(300),
				"Redundancy": false, "Stream": float64(0), "Format": "dav",
				"TimeSection": ts,
			},
		},
		"RecordMode": []any{
			map[string]any{"Mode": float64(1), "ModeExtra1": float64(0)},
		},
		"StorageGroup": []any{
			map[string]any{"Name": "ReadWrite", "OverWrite": true, "FileHoldTime": float64(0)},
		},
		"MediaGlobal": map[string]any{"PacketLength": float64(30)},
		"StorageChannelQuota": []any{
			map[string]any{"Channel": float64(0), "Days": float64(30), "PicRatio": float64(10), "RecRatio": float64(90)},
		},
		"Encode": []any{
			map[string]any{
				"MainFormat": []any{
					map[string]any{
						"AudioEnable": true,
						"Audio":       map[string]any{"Compression": "AAC", "Frequency": float64(16000), "Bitrate": float64(64)},
						"Video":       map[string]any{"Compression": "H.265", "Width": float64(1920), "Height": float64(1080)},
					},
				},
				"ExtraFormat": []any{
					map[string]any{
						"AudioEnable": false,
						"Audio":       map[string]any{"Compression": "G.711A", "Frequency": float64(8000), "Bitrate": float64(64)},
						"Video":       map[string]any{"Compression": "H.264", "Width": float64(704), "Height": float64(576)},
					},
				},
			},
		},
		"AudioInputVolume":  []any{float64(75)},
		"AudioOutputVolume": []any{float64(60)},
		"AudioInDenoise":    []any{map[string]any{"enable": true}},
		"AudioInput":        []any{map[string]any{"AudioSource": "Mic"}},
		"AudioDetect":       []any{map[string]any{"Enable": true, "AnomalyDetect": true, "AnomalySensitive": float64(55)}},
		"ChannelTitle":      []any{map[string]any{"Name": "Cong Chinh"}},
		"VideoWidget": []any{
			map[string]any{
				"ChannelTitle": map[string]any{"EncodeBlend": true, "PreviewBlend": true, "Rect": []any{float64(400), float64(7000), float64(2400), float64(7600)}},
				"TimeTitle":    map[string]any{"EncodeBlend": true, "PreviewBlend": true, "ShowWeek": true, "Rect": []any{float64(5200), float64(300), float64(7800), float64(900)}},
				"FontSize":     float64(32),
				"Covers": []any{
					map[string]any{"EncodeBlend": true, "PreviewBlend": true, "Rect": []any{float64(1024), float64(1024), float64(3072), float64(3072)}},
					map[string]any{"EncodeBlend": false, "PreviewBlend": false, "Rect": []any{float64(0), float64(0), float64(0), float64(0)}},
					map[string]any{"EncodeBlend": false, "PreviewBlend": false, "Rect": []any{float64(0), float64(0), float64(0), float64(0)}},
					map[string]any{"EncodeBlend": false, "PreviewBlend": false, "Rect": []any{float64(0), float64(0), float64(0), float64(0)}},
				},
			},
		},
		"VideoWaterMark": []any{map[string]any{"Enable": true, "String": "INUT-VERIFIED"}},
		"Locales": map[string]any{
			"TimeFormat": "dd-MM-yyyy HH:mm:ss",
			"DSTEnable":  false,
			"DSTBias":    float64(60),
		},
		"NTP": map[string]any{
			"Enable": true, "Address": "0.vn.pool.ntp.org", "Port": float64(123),
			"UpdatePeriod": float64(60), "TimeZone": float64(12), "TimeZoneDesc": "Bangkok",
		},
		"MotionDetect": []any{
			map[string]any{
				"Enable": true, "Level": float64(4),
				"MotionDetectWindow": []any{
					map[string]any{"Sensitive": float64(80), "Threshold": float64(10), "Region": region},
				},
				"EventHandler": map[string]any{
					"RecordEnable": true, "LogEnable": true, "BeepEnable": false,
					"MailEnable": false, "VoiceEnable": true, "TimeSection": ts,
				},
			},
		},
		"SmartMotionDetect": []any{
			map[string]any{
				"Enable": true, "Sensitivity": "High",
				"ObjectTypes": map[string]any{"Human": true, "Vehicle": true, "Animal": false},
			},
		},
		"StorageLowSpace":   map[string]any{"Enable": true, "EventHandler": map[string]any{"BeepEnable": true, "LogEnable": true, "MailEnable": false, "AlarmOutEnable": false, "TipEnable": true}},
		"StorageFailure":    map[string]any{"Enable": true, "EventHandler": map[string]any{"BeepEnable": true, "LogEnable": true, "MailEnable": true, "AlarmOutEnable": false, "TipEnable": true}},
		"NetAbort":          map[string]any{"Enable": true, "EventHandler": map[string]any{"BeepEnable": false, "LogEnable": true, "MailEnable": false, "AlarmOutEnable": false, "TipEnable": false}},
		"IPConflict":        map[string]any{"Enable": true, "EventHandler": map[string]any{"BeepEnable": false, "LogEnable": true, "MailEnable": false, "AlarmOutEnable": false, "TipEnable": true}},
		"LoginFailureAlarm": map[string]any{"Enable": true, "EventHandler": map[string]any{"BeepEnable": false, "LogEnable": true, "MailEnable": true, "AlarmOutEnable": true, "TipEnable": false}},
		"VSP_PaaS":          map[string]any{"Enable": true, "Online": true, "DevBind": true, "Type": "easy4ip", "RsServerIP": "devaccess.easy4ipcloud.com", "TimeSync": true},
		"T2UServer":         map[string]any{"Enable": true},
		"DVRIP":             map[string]any{"TCPPort": float64(37777), "UDPPort": float64(37778), "MaxConnections": float64(20)},
		"Web":               map[string]any{"Port": float64(81), "Enable": true},
		"Https":             map[string]any{"Port": float64(443), "Enable": true},
		"RTSP":              map[string]any{"Port": float64(554), "Enable": true},
		"Network": map[string]any{
			"DefaultInterface": "eth0",
			"eth0":             map[string]any{"IPAddress": "192.168.1.250", "SubnetMask": "255.255.255.0", "DefaultGateway": "192.168.1.1", "MTU": float64(1500)},
		},
		"UPnP":         map[string]any{"Enable": true},
		"General":      map[string]any{"MachineName": "NVR-SMARTPSS", "LockLoginEnable": true, "LockLoginTimes": float64(5), "LoginFailLockTime": float64(300)},
		"VSP_ONVIF":    map[string]any{"ServiceStart": true},
		"VSP_CGI":      map[string]any{"ServiceStart": false},
		"SSHD":         map[string]any{"Enable": false},
		"Telnet":       map[string]any{"Enable": false},
		"AccessFilter": map[string]any{"Enable": false, "Type": "WhiteList"},
	}
}

func cloneJSONAny(v any) any {
	b, _ := json.Marshal(v)
	var out any
	_ = json.Unmarshal(b, &out)
	return out
}

func (s *fakeSmartPSSDVRIP) serveConn(c net.Conn) {
	defer c.Close()
	const sessID = uint32(0x20304050)
	hdr := make([]byte, 32)
	for {
		if _, err := io.ReadFull(c, hdr); err != nil {
			return
		}
		chunkLen := binary.LittleEndian.Uint32(hdr[4:8])
		payload := make([]byte, chunkLen)
		if chunkLen > 0 {
			if _, err := io.ReadFull(c, payload); err != nil {
				return
			}
		}
		switch {
		case hdr[0] == 0xa0 && hdr[1] == 0x01:
			body := []byte("Realm:Login to FAKE_SMARTPSS\r\nRandom:12345678\r\n\r\n")
			rh := make([]byte, 32)
			binary.BigEndian.PutUint32(rh[0:4], 0xb0000000)
			binary.LittleEndian.PutUint32(rh[4:8], uint32(len(body)))
			_, _ = c.Write(append(rh, body...))
		case hdr[0] == 0xa0 && hdr[1] == 0x05:
			rh := make([]byte, 32)
			binary.BigEndian.PutUint32(rh[0:4], 0xb0000000)
			rh[9] = 0x08
			binary.LittleEndian.PutUint32(rh[16:20], sessID)
			_, _ = c.Write(rh)
		case hdr[0] == 0xf6:
			var req struct {
				ID     int            `json:"id"`
				Method string         `json:"method"`
				Object int64          `json:"object"`
				Params map[string]any `json:"params"`
			}
			_ = json.Unmarshal(bytes.TrimRight(payload, "\x00"), &req)
			res, rp, rerr := s.handleRPC(req.Method, req.Object, req.Params)
			env := map[string]any{"id": req.ID, "session": sessID, "result": res}
			if rp != nil {
				env["params"] = rp
			}
			if rerr != nil {
				env["error"] = rerr
			}
			b, _ := json.Marshal(env)
			rh := make([]byte, 32)
			binary.BigEndian.PutUint32(rh[0:4], 0xf6000000)
			binary.LittleEndian.PutUint32(rh[4:8], uint32(len(b)))
			binary.LittleEndian.PutUint32(rh[8:12], uint32(req.ID))
			binary.LittleEndian.PutUint32(rh[16:20], uint32(len(b)))
			binary.LittleEndian.PutUint32(rh[24:28], sessID)
			_, _ = c.Write(append(rh, b...))
		}
	}
}

func (s *fakeSmartPSSDVRIP) handleRPC(method string, object int64, params map[string]any) (any, any, any) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.authorityDenyMethods[method] {
		return false, nil, map[string]any{"code": dahua.DVRIPCodeAuthorityDenied, "message": "Authority:check failure"}
	}

	switch method {
	case "configManager.getConfig":
		name, _ := params["name"].(string)
		base := name
		idx := -1
		if lb := strings.IndexByte(name, '['); lb > 0 && strings.HasSuffix(name, "]") {
			base = name[:lb]
			if n, err := strconv.Atoi(name[lb+1 : len(name)-1]); err == nil {
				idx = n
			}
		}
		if s.authorityDenyTables[base] {
			return false, nil, map[string]any{"code": dahua.DVRIPCodeAuthorityDenied, "message": "Authority:check failure"}
		}
		if base == "MotionDetect" && s.noMotionTable {
			return false, nil, map[string]any{"code": 268959744, "message": "not supported"}
		}
		if base == "LeSmartTrack" {
			if !s.smartTrackSupported {
				return false, nil, map[string]any{"code": 268959744, "message": "unsupported"}
			}
			if idx >= 0 {
				return true, map[string]any{"table": map[string]any{"Enable": s.smartTrack}}, nil
			}
			return true, map[string]any{"table": []any{map[string]any{"Enable": s.smartTrack}}}, nil
		}
		if base == "LeLensMask" {
			if !s.lensMaskSupported {
				return false, nil, map[string]any{"code": 268959744, "message": "unsupported"}
			}
			return true, map[string]any{"table": map[string]any{"Enable": s.lensMask}}, nil
		}
		tbl, ok := s.tables[base]
		if !ok {
			return false, nil, map[string]any{"code": 268959744, "message": "table not found"}
		}
		if idx >= 0 {
			if arr, isArr := tbl.([]any); isArr && idx < len(arr) {
				return true, map[string]any{"table": cloneJSONAny(arr[idx])}, nil
			}
			return false, nil, map[string]any{"code": 268959744, "message": "index out of range"}
		}
		return true, map[string]any{"table": cloneJSONAny(tbl)}, nil

	case "configManager.setConfig":
		name, _ := params["name"].(string)
		base := name
		idx := -1
		if lb := strings.IndexByte(name, '['); lb > 0 && strings.HasSuffix(name, "]") {
			base = name[:lb]
			if n, err := strconv.Atoi(name[lb+1 : len(name)-1]); err == nil {
				idx = n
			}
		}
		if s.authorityDenyTables[base] {
			return false, nil, map[string]any{"code": dahua.DVRIPCodeAuthorityDenied, "message": "Authority:check failure"}
		}
		if base == "LeSmartTrack" {
			if !s.smartTrackSupported {
				return false, nil, map[string]any{"code": 268959744, "message": "unsupported"}
			}
			if m, ok := params["table"].(map[string]any); ok {
				s.smartTrack, _ = m["Enable"].(bool)
			}
			return true, nil, nil
		}
		if base == "LeLensMask" {
			if !s.lensMaskSupported {
				return false, nil, map[string]any{"code": 268959744, "message": "unsupported"}
			}
			if m, ok := params["table"].(map[string]any); ok {
				s.lensMask, _ = m["Enable"].(bool)
			}
			return true, nil, nil
		}
		if idx >= 0 {
			if arr, ok := s.tables[base].([]any); ok && idx < len(arr) {
				arr[idx] = cloneJSONAny(params["table"])
				s.tables[base] = arr
				return true, nil, nil
			}
			return false, nil, map[string]any{"code": 268959744, "message": "bad index"}
		}
		s.tables[base] = cloneJSONAny(params["table"])
		return true, nil, nil

	case "global.getCurrentTime":
		return true, map[string]any{"time": "2026-12-07 11:30:00"}, nil
	case "global.setCurrentTime":
		return true, nil, nil

	case "devVideoInput.getCapsEx":
		return true, map[string]any{"caps": map[string]any{"Backlight": true, "WideDynamicRange": true, "SmartIR": true, "Flip": true}}, nil

	case "encode.getCaps":
		return true, map[string]any{"caps": map[string]any{
			"MainFormat": []any{map[string]any{
				"Video": map[string]any{
					"CompressionTypes": []any{"H.265", "H.264"},
					"ResolutionTypes":  []any{"1080P", "720P"},
				},
			}},
		}}, nil
	case "devAudioEncode.getTypes":
		return true, map[string]any{"types": []any{"AAC", "G.711A", "G.711Mu"}}, nil

	case "recordManager.getStateAll":
		return true, map[string]any{"states": []any{map[string]any{"Main": map[string]any{"State": true, "Flags": []any{"Timing"}}}}}, nil

	case "storage.getDeviceAllInfo":
		return true, map[string]any{"info": []any{
			map[string]any{
				"Name": "/dev/sda", "State": "Success",
				"Detail": []any{map[string]any{"Type": "ReadWrite", "TotalBytes": float64(4 * 1024 * 1024 * 1024 * 1024), "UsedBytes": float64(1 * 1024 * 1024 * 1024 * 1024)}},
			},
			map[string]any{
				"Name": "/dev/mmcblk0", "State": "Success",
				"CIDInfo": map[string]any{"ProductName": "SD64G", "Manufacturer": "SanDisk", "Serial": "SD-9988"},
				"Detail":  []any{map[string]any{"Type": "ReadWrite", "TotalBytes": float64(64 * 1024 * 1024 * 1024), "UsedBytes": float64(16 * 1024 * 1024 * 1024)}},
			},
		}}, nil

	case "StorageDeviceManager.getDeviceInfos":
		return true, map[string]any{"infos": []any{
			map[string]any{
				"Name": "/dev/sda", "Module": "WD40PURZ-85TTDY0", "Firmware": "80.00A80",
				"SerialNo": "WD-WCC7K123", "BUS": "SATA", "WorkGroup": "ReadWrite",
				"State": "Normal", "Capacity": float64(4 * 1024 * 1024 * 1024 * 1024),
			},
		}}, nil

	case "StorageDeviceManager.setWorkMode":
		s.lastWorkModeDisk, _ = params["name"].(string)
		s.lastWorkModeVal, _ = params["workMode"].(string)
		return true, nil, nil

	case "devStorage.factory.instance":
		return float64(701), nil, nil
	case "devStorage.getSmartValue":
		return true, map[string]any{"info": []any{
			map[string]any{"ID": float64(5), "Name": "Reallocated_Sector_Ct", "Value": float64(98), "Worst": float64(98), "Threshold": float64(140), "RawValue": float64(2)},
			map[string]any{"ID": float64(9), "Name": "Power_On_Hours", "Value": float64(90), "Worst": float64(90), "Threshold": float64(0), "RawValue": float64(12345)},
			map[string]any{"ID": float64(194), "Name": "Temperature_Celsius", "Value": float64(38), "Worst": float64(30), "Threshold": float64(0), "RawValue": float64(62)},
			map[string]any{"ID": float64(197), "Name": "Current_Pending_Sector", "Value": float64(100), "Worst": float64(100), "Threshold": float64(0), "RawValue": float64(1)},
			map[string]any{"ID": float64(199), "Name": "UDMA_CRC_Error_Count", "Value": float64(200), "Worst": float64(200), "Threshold": float64(0), "RawValue": float64(3)},
		}}, nil
	case "devStorage.getDeviceInfo":
		return true, map[string]any{"info": map[string]any{"ProductName": "SD64G"}}, nil
	case "devStorage.destroy":
		return true, nil, nil

	case "ptz.factory.instance":
		return float64(501), nil, nil
	case "ptz.start":
		s.lastPTZCode, _ = params["code"].(string)
		if v, ok := params["arg2"].(float64); ok {
			s.lastPTZArg2 = int(v)
		}
		return true, nil, nil
	case "ptz.getPresets":
		return true, map[string]any{"presets": []any{
			map[string]any{"Index": float64(1), "Name": "Cong", "Enable": true},
			map[string]any{"Index": float64(250), "Name": "Kho", "Enable": true},
		}}, nil
	case "ptz.destroy":
		return true, nil, nil

	case "CoaxialControlIO.getCaps":
		sp := 0
		if s.deterrenceSpeaker {
			sp = 1
		}
		lt := 0
		if s.deterrenceLight {
			lt = 1
		}
		return true, map[string]any{"caps": map[string]any{"SupportControlSpeaker": float64(sp), "SupportControlLight": float64(lt)}}, nil
	case "CoaxialControlIO.getStatus":
		return true, map[string]any{"status": map[string]any{"Speaker": s.speakerState, "WhiteLight": s.lightState}}, nil
	case "CoaxialControlIO.control":
		if infos, ok := params["info"].([]any); ok && len(infos) > 0 {
			if m, ok := infos[0].(map[string]any); ok {
				tCode, _ := m["Type"].(float64)
				ioCode, _ := m["IO"].(float64)
				st := "Off"
				if ioCode == 1 {
					st = "On"
				}
				if tCode == 1 {
					s.lightState = st
				} else if tCode == 2 {
					s.speakerState = st
				}
			}
		}
		return true, nil, nil

	case "netApp.getUPnPStatus":
		return true, map[string]any{"status": map[string]any{
			"Working": true, "InnerIP": "192.168.1.250", "OuterIP": "14.161.10.2",
			"PortMap": []any{map[string]any{"ServiceName": "DVRIP", "Protocol": "TCP", "InnerPort": float64(37777), "OuterPort": float64(37777), "Status": "Success"}},
		}}, nil

	case "magicBox.getCPUUsage":
		return true, map[string]any{"usage": float64(37)}, nil
	case "magicBox.getMemoryInfo":
		return true, map[string]any{"total": float64(512 * 1024 * 1024), "free": float64(256 * 1024 * 1024)}, nil
	case "magicBox.getSystemInfoNew":
		return true, map[string]any{"processor": "NT98336", "deviceType": "DHI-NVR4232-4KS3", "serialNumber": "9K03329PAZ001", "hasRTC": true}, nil
	case "magicBox.getSoftwareVersion":
		return true, map[string]any{"version": map[string]any{"Version": "V4.003.0000000.5", "BuildDate": "2026-08-01"}}, nil
	case "magicBox.getUpTime":
		return true, map[string]any{"time": float64(86400)}, nil
	case "magicBox.getSerialNo":
		return true, map[string]any{"sn": "9K03329PAZ001"}, nil

	case "LogicDeviceManager.getCameraAll":
		return true, map[string]any{"camera": []any{
			map[string]any{
				"UniqueChannel": float64(0), "DeviceID": "uuid:System_CONFIG_NETCAMERA_INFO_0", "Enable": true,
				"DeviceInfo": map[string]any{
					"Name": "Cam Cong", "Address": "192.168.1.101", "Port": float64(37777),
					"ProtocolType": "Private", "Vendor": "Dahua", "UserName": "admin",
					"Password": testDahuaLeakMarker,
				},
			},
			map[string]any{
				"UniqueChannel": float64(1), "DeviceID": "uuid:System_CONFIG_NETCAMERA_INFO_1", "Enable": true,
				"DeviceInfo": map[string]any{
					"Name": "Cam Kho", "Address": "192.168.1.102", "Port": float64(37777),
					"ProtocolType": "ONVIF", "Vendor": "Imou", "UserName": "admin",
				},
			},
		}}, nil
	case "LogicDeviceManager.getCameraState":
		return true, map[string]any{"states": []any{
			map[string]any{"channel": float64(0), "connectionState": "Connected"},
			map[string]any{"channel": float64(1), "connectionState": "Disconnected"},
		}}, nil
	case "LogicDeviceManager.getVideoInputChannels":
		return true, map[string]any{"channelCountInfo": map[string]any{"CurLocal": float64(0), "CurRemote": float64(2), "MaxTotal": float64(32)}}, nil
	case "LogicDeviceManager.addCamera":
		if cams, ok := params["cameras"].([]any); ok && len(cams) > 0 {
			if m, ok := cams[0].(map[string]any); ok {
				if ch, ok := m["Channel"].(float64); ok {
					s.addedNVRChannels = append(s.addedNVRChannels, int(ch))
				}
			}
		}
		return true, nil, nil
	case "LogicDeviceManager.setCamera":
		if cams, ok := params["cameras"].([]any); ok && len(cams) > 0 {
			if m, ok := cams[0].(map[string]any); ok {
				if ch, ok := m["Channel"].(float64); ok {
					s.updatedNVRChannels = append(s.updatedNVRChannels, int(ch))
				}
			}
		}
		return true, nil, nil
	case "LogicDeviceManager.deleteCameraByGroup":
		if chs, ok := params["uniqueChannels"].([]any); ok {
			for _, v := range chs {
				if f, ok := v.(float64); ok {
					s.deletedNVRChannels = append(s.deletedNVRChannels, int(f))
				}
			}
		}
		return true, nil, nil

	case "deviceDiscovery.factory.instance":
		return float64(601), nil, nil
	case "deviceDiscovery.ipScan":
		return true, map[string]any{"devices": []any{
			map[string]any{"Address": "192.168.1.155", "Port": float64(37777), "Vendor": "Dahua", "DeviceType": "IPC-HDW2441T", "MAC": "aa:bb:cc:dd:ee:ff", "SerialNo": "SN-LAN-1", "ProtocolType": "Private", "Initialized": true},
		}}, nil
	case "deviceDiscovery.destroy":
		return true, nil, nil

	case "log.getCaps":
		return true, map[string]any{"caps": map[string]any{"MaxSize": float64(1000)}}, nil
	case "log.factory.instance":
		return float64(801), nil, nil
	case "log.startFind":
		return true, map[string]any{"token": float64(1)}, nil
	case "log.getCount":
		return true, map[string]any{"count": float64(2)}, nil
	case "log.doFind":
		return true, map[string]any{"found": float64(2), "items": []any{
			map[string]any{"Id": float64(1), "Time": "2026-12-07 10:00:00", "Type": "Login", "User": "admin", "Detail": map[string]any{"IP": "192.168.1.50", "Password": testDahuaLeakMarker}},
			map[string]any{"Id": float64(2), "Time": "2026-12-07 10:05:00", "Type": "SaveConfig", "User": "admin", "Detail": "Record updated"},
		}}, nil
	case "log.stopFind", "log.destroy":
		return true, nil, nil

	case "userManager.getUserInfoAll":
		return true, map[string]any{"users": []any{
			map[string]any{"Id": float64(1), "Name": "admin", "Group": "admin", "Password": testDahuaLeakMarker, "Reserved": true},
			map[string]any{"Id": float64(2), "Name": "operator", "Group": "user", "Password": testDahuaLeakMarker, "Memo": "Ops"},
		}}, nil
	case "userManager.getGroupInfoAll":
		return true, map[string]any{"groups": []any{
			map[string]any{"Name": "admin", "Memo": "Administrators", "AuthorityList": []any{"Config", "Playback"}},
			map[string]any{"Name": "user", "Memo": "Operators", "AuthorityList": []any{"Monitor"}},
		}}, nil
	case "userManager.getActiveUserInfoAll":
		return true, map[string]any{"users": []any{
			map[string]any{"Id": float64(9001), "Name": "admin", "Group": "admin", "ClientAddress": "192.168.1.50", "ClientType": "DVRIP", "LoginTime": "2026-12-07 09:00:00"},
		}}, nil
	case "userManager.kickOut":
		if id, ok := params["id"].(float64); ok {
			s.kickedSessions = append(s.kickedSessions, int64(id))
		}
		return true, nil, nil
	case "userManager.addUser":
		if u, ok := params["user"].(map[string]any); ok {
			if n, ok := u["Name"].(string); ok {
				s.createdUsers = append(s.createdUsers, n)
			}
		}
		return true, nil, nil
	case "userManager.deleteUser":
		if n, ok := params["name"].(string); ok {
			s.deletedUsers = append(s.deletedUsers, n)
		}
		return true, nil, nil

	case "configManager.exportPackConfig":
		return true, map[string]any{
			"fileName": "backup_nvr.cfg",
			"data":     fmt.Sprintf(`{"Network":{},"Record":{},"Password":%q}`, testDahuaLeakMarker),
		}, nil
	case "configManager.restoreExcept":
		if arr, ok := params["names"].([]any); ok {
			s.restoredTables = nil
			for _, v := range arr {
				if str, ok := v.(string); ok {
					s.restoredTables = append(s.restoredTables, str)
				}
			}
		}
		return true, nil, nil
	}
	return false, nil, map[string]any{"code": 268959744, "message": "unknown method " + method}
}

func openFakeDahuaCamera(t *testing.T, s *fakeSmartPSSDVRIP) Camera {
	t.Helper()
	dev := config.Device{
		ID:       "dahua-test-1",
		Name:     "Dahua NVR Test",
		Vendor:   config.VendorDahua,
		Host:     s.host,
		Port:     s.port,
		Username: "admin",
		Password: testDahuaFixtureCred,
		IsNVR:    true,
	}
	cam, err := Open(context.Background(), dev, 5*time.Second)
	if err != nil {
		t.Fatalf("Open fake dahua: %v", err)
	}
	t.Cleanup(func() { _ = cam.Close() })
	return cam
}

func TestDahuaSmartPSS_Shared12Interfaces_And_Zero80(t *testing.T) {
	srv := startFakeSmartPSSDVRIP(t)
	cam := openFakeDahuaCamera(t, srv)
	ctx := context.Background()

	// 1. Zero-:80 TimeConfig + ZoneDSTManager
	tc := cam.(DeviceTimeConfig)
	tcfg, err := tc.GetTimeConfig(ctx)
	if err != nil || tcfg.CurrentTime != "2026-12-07 11:30:00" || !tcfg.NTPEnable {
		t.Fatalf("GetTimeConfig Zero-80 = %+v, err=%v", tcfg, err)
	}
	if err := tc.SetTimeConfig(ctx, tcfg); err != nil {
		t.Fatalf("SetTimeConfig Zero-80: %v", err)
	}
	zm := cam.(ZoneDSTManager)
	z, err := zm.GetZoneAndDST(ctx)
	if err != nil || z.TimezoneIndex != 12 {
		t.Fatalf("GetZoneAndDST = %+v, err=%v", z, err)
	}
	dstOn := true
	tz := 13
	z2, err := zm.SetZoneAndDST(ctx, ZoneAndDSTUpdate{TimezoneIndex: &tz, DSTEnabled: &dstOn})
	if err != nil || !z2.DSTEnabled || z2.TimezoneIndex != 13 {
		t.Fatalf("SetZoneAndDST = %+v, err=%v", z2, err)
	}

	// Zero-:80 PictureCaps
	ps := cam.(PictureSettings)
	capsMap, err := ps.GetPictureCaps(ctx, 0)
	if err != nil || capsMap["WideDynamicRange"] != true {
		t.Fatalf("GetPictureCaps Zero-80 = %+v, err=%v", capsMap, err)
	}

	// 2. RecordScheduleManager + StorageWorkModeManager
	rm := cam.(RecordScheduleManager)
	sched, err := rm.GetRecordSchedule(ctx, 0)
	if err != nil || !sched.Enabled || sched.Mode != "continuous" || !sched.RecycleRecord || sched.PacketLength != 30 {
		t.Fatalf("GetRecordSchedule = %+v, err=%v", sched, err)
	}
	evMode := "event"
	pkt := 15
	sched2, err := rm.SetRecordSchedule(ctx, 0, RecordScheduleUpdate{Mode: &evMode, PacketLength: &pkt})
	if err != nil || sched2.Mode != "event" || sched2.PacketLength != 15 {
		t.Fatalf("SetRecordSchedule = %+v, err=%v", sched2, err)
	}
	recy := false
	if err := rm.SetStorageProperty(ctx, 0, 2, &recy); err != nil {
		t.Fatalf("SetStorageProperty: %v", err)
	}
	srv.mu.Lock()
	if srv.lastWorkModeDisk != "/dev/sda" || srv.lastWorkModeVal != "ReadOnly" {
		t.Fatalf("workMode = (%q, %q), want (/dev/sda, ReadOnly)", srv.lastWorkModeDisk, srv.lastWorkModeVal)
	}
	srv.mu.Unlock()
	if err := cam.(StorageWorkModeManager).SetStorageWorkMode(ctx, "/dev/sda", "Redundant"); err != nil {
		t.Fatalf("SetStorageWorkMode: %v", err)
	}

	// 3. HikAudioManager (Dahua extensions)
	am := cam.(HikAudioManager)
	aud, err := am.GetHikAudio(ctx, 0)
	if err != nil || aud.Vendor != "dahua" || !aud.MainAudioEnabled || aud.NoiseReduction == nil || !*aud.NoiseReduction || aud.InputType != "Mic" || aud.AudioDetectEnabled == nil || !*aud.AudioDetectEnabled {
		t.Fatalf("GetHikAudio = %+v, err=%v", aud, err)
	}
	lineIn := "LineIn"
	nrOff := false
	anSens := 77
	aud2, err := am.SetHikAudio(ctx, 0, HikAudioUpdate{NoiseReduction: &nrOff, InputType: &lineIn, AnomalySensitive: &anSens})
	if err != nil || aud2.InputType != "LineIn" || aud2.NoiseReduction == nil || *aud2.NoiseReduction || aud2.AnomalySensitive == nil || *aud2.AnomalySensitive != 77 {
		t.Fatalf("SetHikAudio = %+v, err=%v", aud2, err)
	}

	// 4. OSDConfigManager (Watermark + FontSize)
	om := cam.(OSDConfigManager)
	osd, err := om.GetOSDConfig(ctx, 0)
	if err != nil || osd.ChannelName != "Cong Chinh" || osd.WatermarkEnabled == nil || !*osd.WatermarkEnabled || osd.WatermarkText != "INUT-VERIFIED" || osd.FontSize != 32 {
		t.Fatalf("GetOSDConfig = %+v, err=%v", osd, err)
	}
	newWM := "SMARTPSS-OK"
	newFS := 48
	osd2, err := om.SetOSDConfig(ctx, 0, OSDConfigUpdate{WatermarkText: &newWM, FontSize: &newFS})
	if err != nil || osd2.WatermarkText != "SMARTPSS-OK" || osd2.FontSize != 48 {
		t.Fatalf("SetOSDConfig = %+v, err=%v", osd2, err)
	}

	// 5. PrivacyMaskManager (704x576 <-> 8192)
	pm := cam.(PrivacyMaskManager)
	pmCfg, err := pm.GetPrivacyMask(ctx, 0)
	if err != nil || !pmCfg.Enabled || pmCfg.CanvasW != 704 || len(pmCfg.Zones) != 1 {
		t.Fatalf("GetPrivacyMask = %+v, err=%v", pmCfg, err)
	}
	newZones := []PrivacyMaskZone{{X: 100, Y: 100, W: 200, H: 150}}
	pm2, err := pm.SetPrivacyMask(ctx, 0, PrivacyMaskUpdate{Zones: &newZones})
	if err != nil || len(pm2.Zones) != 1 || pm2.Zones[0].W < 195 || pm2.Zones[0].W > 205 {
		t.Fatalf("SetPrivacyMask = %+v, err=%v", pm2, err)
	}

	// 6. MotionManager (18x22 grid)
	mm := cam.(MotionManager)
	mot, err := mm.GetMotionConfig(ctx, 0)
	if err != nil || !mot.Enabled || mot.CellCount != 396 || len(mot.Grid) != 18 || len(mot.Grid[0]) != 22 {
		t.Fatalf("GetMotionConfig = %+v, err=%v", mot, err)
	}
	sens3 := 3
	mot2, err := mm.SetMotionConfig(ctx, 0, MotionConfigUpdate{Sensitivity: &sens3})
	if err != nil || mot2.Sensitivity != 3 {
		t.Fatalf("SetMotionConfig = %+v, err=%v", mot2, err)
	}

	// 7. ExceptionManager
	em := cam.(ExceptionManager)
	exc, err := em.GetExceptions(ctx)
	if err != nil || len(exc.Items) != 5 {
		t.Fatalf("GetExceptions = %+v, err=%v", exc, err)
	}
	if _, err := em.SetExceptions(ctx, ExceptionsUpdate{Items: []ExceptionItem{{Key: "diskFull", AudibleWarning: false, NotifyCenter: true}}}); err != nil {
		t.Fatalf("SetExceptions: %v", err)
	}

	// 8. EzvizCloudManager (Dahua Cloud/P2P)
	cm := cam.(EzvizCloudManager)
	cl, err := cm.GetEzvizCloud(ctx)
	if err != nil || !cl.Enabled || !cl.Online || cl.CloudType != "easy4ip" {
		t.Fatalf("GetEzvizCloud = %+v, err=%v", cl, err)
	}
	clOff := false
	cl2, err := cm.SetEzvizCloud(ctx, EzvizCloudUpdate{Enabled: &clOff})
	if err != nil || cl2.Enabled {
		t.Fatalf("SetEzvizCloud = %+v, err=%v", cl2, err)
	}

	// 9. NetworkAdvancedManager
	nm := cam.(NetworkAdvancedManager)
	netAdv, err := nm.GetNetworkAdvanced(ctx)
	if err != nil || netAdv.DVRIPPort != 37777 || netAdv.HTTPPort != 81 || netAdv.MTU != 1500 || len(netAdv.UPnPMappings) != 1 {
		t.Fatalf("GetNetworkAdvanced = %+v, err=%v", netAdv, err)
	}
	newPort := 37779
	netAdv2, rebootRec, err := nm.SetNetworkAdvanced(ctx, NetworkAdvancedUpdate{DVRIPPort: &newPort})
	if err != nil || !rebootRec || netAdv2.DVRIPPort != 37779 {
		t.Fatalf("SetNetworkAdvanced = %+v, reboot=%v, err=%v", netAdv2, rebootRec, err)
	}

	// 10. SecurityManager
	sm := cam.(SecurityManager)
	sec, err := sm.GetSecurityConfig(ctx)
	if err != nil || sec.DeviceName != "NVR-SMARTPSS" || sec.ONVIFEnabled == nil || !*sec.ONVIFEnabled || sec.SSHEnabled {
		t.Fatalf("GetSecurityConfig = %+v, err=%v", sec, err)
	}
	cgiOn := true
	sec2, err := sm.SetSecurityConfig(ctx, SecurityConfigUpdate{CGIEnabled: &cgiOn})
	if err != nil || sec2.CGIEnabled == nil || !*sec2.CGIEnabled {
		t.Fatalf("SetSecurityConfig = %+v, err=%v", sec2, err)
	}

	// 11. CapabilitiesManager
	capMgr := cam.(CapabilitiesManager)
	caps, err := capMgr.GetDeviceCapabilities(ctx)
	if err != nil || caps.Vendor != "dahua" || caps.MaxPresets != 300 || caps.MaxPTZSpeed != 8 ||
		!caps.SupportsDeterrenceLight || !caps.SupportsDeterrenceSpeaker || !caps.SupportsSMD ||
		!caps.SupportsImouSmartTrack || !caps.SupportsImouLensMask || !caps.SupportsSMART || !caps.SupportsNVRChannels {
		t.Fatalf("GetDeviceCapabilities = %+v, err=%v", caps, err)
	}

	// 12. PTZPresetManager + PTZMove 1..300
	presets, err := cam.(PTZPresetManager).GetPTZPresets(ctx, 0)
	if err != nil || len(presets) != 2 || presets[1].Index != 250 {
		t.Fatalf("GetPTZPresets = %+v, err=%v", presets, err)
	}
	if err := cam.(PTZControl).PTZMove(ctx, 0, "GotoPreset", 250, true); err != nil {
		t.Fatalf("PTZMove preset 250: %v", err)
	}
	srv.mu.Lock()
	if srv.lastPTZCode != "GotoPreset" || srv.lastPTZArg2 != 250 {
		t.Fatalf("PTZ wire = (%q, %d), want (GotoPreset, 250)", srv.lastPTZCode, srv.lastPTZArg2)
	}
	srv.mu.Unlock()
}

func TestDahuaSmartPSS_New10SmartPSSInterfaces_And_ZeroSecrets(t *testing.T) {
	srv := startFakeSmartPSSDVRIP(t)
	cam := openFakeDahuaCamera(t, srv)
	ctx := context.Background()

	// 1. HDDHealthDevice (SATA 62°C critical + SD CID)
	disks, err := cam.(HDDHealthDevice).GetHDDHealth(ctx)
	if err != nil || len(disks) != 2 {
		t.Fatalf("GetHDDHealth = %+v, err=%v", disks, err)
	}
	if disks[0].TemperatureC != 62 || disks[0].Health != "critical" || disks[0].ReallocatedSectors != 2 || disks[0].CRCErrors != 3 {
		t.Fatalf("disk[0] = %+v, want 62C critical", disks[0])
	}
	if !disks[1].IsSD || disks[1].SDCID == nil || disks[1].SDCID.Serial != "SD-9988" {
		t.Fatalf("disk[1] = %+v, want SD with CID", disks[1])
	}

	// 2. SystemTelemetryDevice
	tel, err := cam.(SystemTelemetryDevice).GetSystemTelemetry(ctx)
	if err != nil || tel.CPUUsagePercent != 37 || tel.MemoryTotalMB != 512 || tel.MemoryUsedPercent != 50.0 ||
		tel.UptimeSeconds != 86400 || tel.FirmwareVersion != "V4.003.0000000.5" || tel.SerialNumber != "9K03329PAZ001" {
		t.Fatalf("GetSystemTelemetry = %+v, err=%v", tel, err)
	}

	// 3. SMDManager
	smdMgr := cam.(SMDManager)
	smd, err := smdMgr.GetSMD(ctx, 0)
	if err != nil || !smd.Supported || !smd.Enabled || !smd.Human || !smd.Vehicle || smd.Animal {
		t.Fatalf("GetSMD = %+v, err=%v", smd, err)
	}
	an := true
	low := "Low"
	smd2, err := smdMgr.SetSMD(ctx, 0, SMDConfigUpdate{Animal: &an, Sensitivity: &low})
	if err != nil || !smd2.Animal || smd2.Sensitivity != "Low" {
		t.Fatalf("SetSMD = %+v, err=%v", smd2, err)
	}

	// 4. DeterrenceManager (underscore "white_light" + "speaker")
	detMgr := cam.(DeterrenceManager)
	det, err := detMgr.TriggerDeterrence(ctx, 0, "white_light", true)
	if err != nil || !det.LightOn || det.SpeakerOn {
		t.Fatalf("TriggerDeterrence white_light = %+v, err=%v", det, err)
	}
	det2, err := detMgr.TriggerDeterrence(ctx, 0, "speaker", true)
	if err != nil || !det2.SpeakerOn {
		t.Fatalf("TriggerDeterrence speaker = %+v, err=%v", det2, err)
	}
	if _, err := detMgr.TriggerDeterrence(ctx, 0, "laser", true); !errors.Is(err, ErrInvalidParam) {
		t.Fatalf("expected ErrInvalidParam for invalid deterrence target, got %v", err)
	}

	// 5. ImouPTZExtrasManager
	imouMgr := cam.(ImouPTZExtrasManager)
	ex, err := imouMgr.GetImouPTZExtras(ctx, 0)
	if err != nil || !ex.SupportedSmartTrack || !ex.SmartTrack || !ex.SupportedLensMask || ex.LensMask {
		t.Fatalf("GetImouPTZExtras = %+v, err=%v", ex, err)
	}
	lmOn := true
	ex2, err := imouMgr.SetImouPTZExtras(ctx, 0, ImouPTZExtrasUpdate{LensMask: &lmOn})
	if err != nil || !ex2.LensMask {
		t.Fatalf("SetImouPTZExtras = %+v, err=%v", ex2, err)
	}

	// 6. NVRChannelManager (live + discover + manage, zero password leak)
	nvrMgr := cam.(NVRChannelManager)
	live, err := nvrMgr.GetNVRChannelsLive(ctx)
	if err != nil || live.TotalChannels != 32 || live.ActiveChannels != 1 || len(live.Channels) != 2 {
		t.Fatalf("GetNVRChannelsLive = %+v, err=%v", live, err)
	}
	liveJSON, _ := json.Marshal(live)
	if strings.Contains(string(liveJSON), testDahuaLeakMarker) {
		t.Fatalf("NVR channels live leaked credential: %s", liveJSON)
	}
	found, err := nvrMgr.DiscoverNVRCameras(ctx, "192.168.1.1", "192.168.1.254", 5)
	if err != nil || len(found) != 1 || found[0].IP != "192.168.1.155" {
		t.Fatalf("DiscoverNVRCameras = %+v, err=%v", found, err)
	}
	if err := nvrMgr.ManageNVRChannel(ctx, NVRChannelManageRequest{Action: "add", Channel: 2, IP: "192.168.1.155", Username: "admin", Password: testDahuaNewUserCred}); err != nil {
		t.Fatalf("ManageNVRChannel add: %v", err)
	}
	if err := nvrMgr.ManageNVRChannel(ctx, NVRChannelManageRequest{Action: "update", Channel: 2, Name: "Cam Moi"}); err != nil {
		t.Fatalf("ManageNVRChannel update: %v", err)
	}
	if err := nvrMgr.ManageNVRChannel(ctx, NVRChannelManageRequest{Action: "delete", Channel: 2}); err != nil {
		t.Fatalf("ManageNVRChannel delete: %v", err)
	}

	// 7. DeviceLogReader (scrubbed detail)
	logs, err := cam.(DeviceLogReader).QueryDeviceLogs(ctx, time.Now().Add(-time.Hour), time.Now(), 50)
	if err != nil || len(logs) != 2 {
		t.Fatalf("QueryDeviceLogs = %+v, err=%v", logs, err)
	}
	logsJSON, _ := json.Marshal(logs)
	if strings.Contains(string(logsJSON), testDahuaLeakMarker) {
		t.Fatalf("device logs leaked credential: %s", logsJSON)
	}

	// 8. UsersSessionsManager (zero password hashes)
	usMgr := cam.(UsersSessionsManager)
	snap, err := usMgr.GetUsersAndSessions(ctx)
	if err != nil || len(snap.Users) != 2 || len(snap.Groups) != 2 || len(snap.Sessions) != 1 {
		t.Fatalf("GetUsersAndSessions = %+v, err=%v", snap, err)
	}
	snapJSON, _ := json.Marshal(snap)
	if strings.Contains(string(snapJSON), testDahuaLeakMarker) {
		t.Fatalf("users/sessions leaked password hash: %s", snapJSON)
	}
	if err := usMgr.KickSession(ctx, 9001); err != nil {
		t.Fatalf("KickSession: %v", err)
	}
	if err := usMgr.ManageUser(ctx, ManageUserRequest{Action: "create", Name: "viewer2", Password: testDahuaNewUserCred, Group: "user"}); err != nil {
		t.Fatalf("ManageUser create: %v", err)
	}
	if err := usMgr.ManageUser(ctx, ManageUserRequest{Action: "delete", Name: "viewer2"}); err != nil {
		t.Fatalf("ManageUser delete: %v", err)
	}

	// 9. ConfigBackupRestoreManager (metadata only, zero raw payload leak)
	cbMgr := cam.(ConfigBackupRestoreManager)
	meta, err := cbMgr.ExportConfigBackup(ctx)
	if err != nil || meta.SizeBytes <= 0 || len(meta.SHA256) != 64 {
		t.Fatalf("ExportConfigBackup = %+v, err=%v", meta, err)
	}
	metaJSON, _ := json.Marshal(meta)
	if strings.Contains(string(metaJSON), testDahuaLeakMarker) {
		t.Fatalf("backup metadata leaked raw credential: %s", metaJSON)
	}
	preserved, err := cbMgr.RestoreConfigSafe(ctx, nil)
	if err != nil || len(preserved) != len(dahua.DefaultRestorePreserveTables) {
		t.Fatalf("RestoreConfigSafe = %v, err=%v", preserved, err)
	}
}

func TestDahuaSmartPSS_AuthorityDenied285278249_GracefulDegradation(t *testing.T) {
	srv := startFakeSmartPSSDVRIP(t)
	srv.mu.Lock()
	srv.authorityDenyTables["SSHD"] = true
	srv.authorityDenyTables["AccessFilter"] = true
	srv.authorityDenyMethods["userManager.getUserInfoAll"] = true
	srv.authorityDenyMethods["userManager.kickOut"] = true
	srv.mu.Unlock()

	cam := openFakeDahuaCamera(t, srv)
	ctx := context.Background()

	sec, err := cam.(SecurityManager).GetSecurityConfig(ctx)
	if err != nil {
		t.Fatalf("GetSecurityConfig should degrade gracefully on 285278249, got err: %v", err)
	}
	if !sec.AuthorityLimited || len(sec.DeniedTables) != 2 {
		t.Fatalf("expected AuthorityLimited=true with 2 denied tables, got %+v", sec)
	}
	sshOn := true
	if _, err := cam.(SecurityManager).SetSecurityConfig(ctx, SecurityConfigUpdate{SSHEnabled: &sshOn}); !errors.Is(err, ErrAuthorityDenied) {
		t.Fatalf("expected ErrAuthorityDenied on write to 285278249 table, got %v", err)
	}

	us, err := cam.(UsersSessionsManager).GetUsersAndSessions(ctx)
	if err != nil || !us.AuthorityLimited || len(us.Sessions) != 1 {
		t.Fatalf("GetUsersAndSessions should degrade gracefully on 285278249, got %+v err=%v", us, err)
	}
	if err := cam.(UsersSessionsManager).KickSession(ctx, 9001); !errors.Is(err, ErrAuthorityDenied) {
		t.Fatalf("expected ErrAuthorityDenied on kickOut 285278249, got %v", err)
	}
}

func TestDahuaSmartPSS_PrivacyMask_ToggleShrinkAndAuthorityDenied(t *testing.T) {
	srv := startFakeSmartPSSDVRIP(t)
	cam := openFakeDahuaCamera(t, srv)
	ctx := context.Background()
	pm := cam.(PrivacyMaskManager)

	// 1. Set 2 edge-exact zones on 704x576 canvas (including flush bottom-right corner).
	en := true
	two := []PrivacyMaskZone{
		{X: 0, Y: 0, W: 352, H: 288},
		{X: 352, Y: 288, W: 352, H: 288},
	}
	res2, err := pm.SetPrivacyMask(ctx, 0, PrivacyMaskUpdate{Enabled: &en, Zones: &two})
	if err != nil || !res2.Enabled || len(res2.Zones) != 2 {
		t.Fatalf("SetPrivacyMask 2 zones = %+v, err=%v", res2, err)
	}
	if res2.Zones[0] != two[0] || res2.Zones[1] != two[1] {
		t.Fatalf("edge-exact 704x576<->8192 round-trip mismatch: got %+v, want %+v", res2.Zones, two)
	}

	// 2. Toggle OFF without zones -> then toggle ON without zones -> must restore both zones!
	off := false
	resOff, err := pm.SetPrivacyMask(ctx, 0, PrivacyMaskUpdate{Enabled: &off})
	if err != nil || resOff.Enabled || len(resOff.Zones) != 0 {
		t.Fatalf("SetPrivacyMask toggle OFF = %+v, err=%v", resOff, err)
	}
	resOn, err := pm.SetPrivacyMask(ctx, 0, PrivacyMaskUpdate{Enabled: &en})
	if err != nil || !resOn.Enabled || len(resOn.Zones) != 2 || resOn.Zones[0] != two[0] || resOn.Zones[1] != two[1] {
		t.Fatalf("SetPrivacyMask toggle back ON lost zones: got %+v, want %+v", resOn, two)
	}

	// 3. Shrink 2 -> 1 -> 0 zones.
	one := []PrivacyMaskZone{{X: 0, Y: 0, W: 352, H: 288}}
	res1, err := pm.SetPrivacyMask(ctx, 0, PrivacyMaskUpdate{Enabled: &en, Zones: &one})
	if err != nil || !res1.Enabled || len(res1.Zones) != 1 || res1.Zones[0] != one[0] {
		t.Fatalf("SetPrivacyMask shrink 2->1 = %+v, err=%v", res1, err)
	}
	empty := []PrivacyMaskZone{}
	res0, err := pm.SetPrivacyMask(ctx, 0, PrivacyMaskUpdate{Enabled: &off, Zones: &empty})
	if err != nil || res0.Enabled || len(res0.Zones) != 0 {
		t.Fatalf("SetPrivacyMask clear 1->0 = %+v, err=%v", res0, err)
	}

	// 4. Authority denied (code 285278249) on VideoWidget maps to ErrAuthorityDenied (HTTP 403).
	srv.mu.Lock()
	srv.authorityDenyTables["VideoWidget"] = true
	srv.mu.Unlock()
	if _, err := pm.GetPrivacyMask(ctx, 0); !errors.Is(err, ErrAuthorityDenied) {
		t.Fatalf("expected ErrAuthorityDenied on VideoWidget 285278249, got %v", err)
	}
}
