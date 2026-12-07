package xiongmai

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
)

const (
	testFixtureUser = "admin"
	testFixtureCred = "xmFixtureCred#2026"
	testRemoteCred  = "remoteCamSecretFixture"
	testWifiCred    = "wifiKeyFixture99"
)

// mockXMState holds mutable NVR/IPC config tables shared by both the mock Sofia
// TCP :34567 server and mock HTTP CGI :80 server for deterministic -race tests.
type mockXMState struct {
	mu sync.Mutex

	loginDeny107       bool
	denyUsers107       bool
	denyConfigExport   bool
	rawExportBlob      []byte
	useEveryDayStyle   bool
	natStatusValue     string
	cameraAbility101   bool
	netAbility103      bool
	totalLogs          int
	lastPTZ            map[string]any
	lastStorageOP      map[string]any
	lastDefaultOpts    map[string]any
	lastTimeSet        string
	createdUsers       []map[string]any
	deletedUsers       []string
	queriedAbilities   []string
	queriedConfigNames []string
	configs            map[string]any
	users              []map[string]any
	groups             []map[string]any
	authorities        []string
}

func newMockNVRState() *mockXMState {
	banned := make([]any, 64)
	trusted := make([]any, 64)
	for i := range 64 {
		banned[i] = "0x00000000"
		trusted[i] = "0x00000000"
	}
	banned[0] = "0x6401A8C0"  // 192.168.1.100
	trusted[0] = "0x0201A8C0" // 192.168.1.2

	return &mockXMState{
		natStatusValue:   "Conneted", // live Xiongmai firmware typo!
		cameraAbility101: true,       // pure NVR returns 101 on Camera & DeviceDesc
		totalLogs:        153,        // 128 (page 1) + 25 (page 2)
		rawExportBlob:    []byte("PK\x03\x04XMEYE-BINARY-CONFIG-EXPORT-PAYLOAD-0123456789"),
		configs: map[string]any{
			"General.General": map[string]any{
				"MachineName": "Dragon Billiards Club",
				"OverWrite":   "OverWrite",
				"FontSize":    24,
				"AutoLogout":  10,
				"HddNum":      1,
			},
			"General.Location": map[string]any{
				"DSTRule":       "Off",
				"DSTStart":      map[string]any{"Year": 2000, "Month": 3, "Week": 0, "Day": 1, "Hour": 2, "Minute": 0},
				"DSTEnd":        map[string]any{"Year": 2000, "Month": 10, "Week": 0, "Day": 1, "Hour": 2, "Minute": 0},
				"DateFormat":    "YYMMDD",
				"DateSeparator": "-",
				"TimeFormat":    "24",
				"Language":      "English",
				"VideoFormat":   "PAL",
			},
			"General.AutoMaintain": map[string]any{
				"AutoRebootDay":       "Tuesday",
				"AutoRebootHour":      2,
				"AutoDeleteFilesDays": 14,
			},
			"System.TimeZone": map[string]any{
				"FirstUserTimeZone": false,
				"timeMin":           -420,
			},
			"NetWork.NetNTP": map[string]any{
				"Enable":       true,
				"TimeZone":     14,
				"UpdatePeriod": 60,
				"Server": map[string]any{
					"Name": "0.vn.pool.ntp.org",
					"Port": 123,
				},
			},
			"NetWork.NetCommon": map[string]any{
				"HostName":   "Dragon Billiards Club",
				"HostIP":     "0x5D01A8C0",
				"Submask":    "0x00FFFFFF",
				"GateWay":    "0x0101A8C0",
				"MAC":        "00:12:42:86:3f:f9",
				"HttpPort":   80,
				"TCPPort":    34567,
				"UDPPort":    34568,
				"SSLPort":    8443,
				"TCPMaxConn": 10,
			},
			"NetWork.Upnp": map[string]any{
				"Enable":     true,
				"HTTPPort":   80,
				"MediaPort":  34567,
				"MobilePort": 34599,
				"State":      true,
			},
			"NetWork.RTSP": map[string]any{
				"IsServer": true,
				"Server":   map[string]any{"Port": 554},
			},
			"NetWork.Nat": map[string]any{
				"NatEnable": true,
				"Addr":      "pub.xmeye.net",
				"Port":      8765,
				"XMeyeMTU":  1280,
			},
			"Status.NatInfo": map[string]any{
				"NaInfoCode": "2:001242863ff9",
				"NatStatus":  "Conneted",
			},
			"NetWork.NetIPFilter": map[string]any{
				"Enable":  true,
				"Banned":  banned,
				"Trusted": trusted,
			},
			"NetWork.Wifi": map[string]any{
				"Enable":     true,
				"SSID":       "DragonClub-5G",
				"Auth":       "WPA2PSK",
				"EncrypType": "AES",
				"Keys":       testWifiCred,
				"HostIP":     "0x6501A8C0",
				"Submask":    "0x00FFFFFF",
				"GateWay":    "0x0101A8C0",
				"Channel":    6,
			},
			"Alarm.NetIPConflict": map[string]any{
				"Enable": true,
				"EventHandler": map[string]any{
					"TipEnable":  true,
					"BeepEnable": true,
				},
			},
			"ChannelTitle": []any{"BAN 1", "BAN 2", "D03"},
			"NetWork.ChnStatus": []any{
				map[string]any{"ChnName": "D01", "Status": "Connected", "CurRes": "1080P/720P", "MaxRes": "5M"},
				map[string]any{"ChnName": "D02", "Status": "Offline", "CurRes": "1080P/D1", "MaxRes": "5M"},
				map[string]any{"ChnName": "D03", "Status": "NoConfig", "CurRes": "Unknown", "MaxRes": "5M"},
			},
			"NetWork.RemoteDeviceV3": []any{
				map[string]any{
					"Enable":       true,
					"SingleConnId": "0x00000001",
					"Decoder": []any{
						map[string]any{
							"IPAddress": "192.168.1.94",
							"Port":      34567,
							"Protocol":  "NETIP",
							"UserName":  "nvruser",
							"PassWord":  testRemoteCred,
							"MacAddr":   "00:12:43:87:2f:e5",
							"SerialNo":  "88fdae56c511eb7awujd",
							"Channel":   0,
							"Enable":    true,
						},
					},
				},
				map[string]any{
					"Enable":       true,
					"SingleConnId": "0x00000001",
					"Decoder": []any{
						map[string]any{
							"IPAddress": "192.168.1.106",
							"Port":      34567,
							"Protocol":  "NETIP",
							"UserName":  "admin",
							"PassWord":  testRemoteCred,
							"Channel":   0,
							"Enable":    true,
						},
					},
				},
				map[string]any{
					"Enable":       false,
					"SingleConnId": "0x00000000",
					"Decoder":      []any{},
				},
			},
		},
		users: []map[string]any{
			{
				"Name":          "admin",
				"Group":         "admin",
				"Memo":          "primary admin",
				"Password":      "6QNMIQGe",
				"AuthorityList": []any{"ShutDown", "ChannelTitle", "StorageManager"},
				"Reserved":      true,
				"Sharable":      true,
				"NoMD5":         false,
			},
			{
				"Name":          "operator",
				"Group":         "user",
				"Memo":          "shift viewer",
				"Password":      "HASHEDSECRET",
				"AuthorityList": []any{"Monitor_01"},
				"Reserved":      false,
				"Sharable":      true,
				"NoMD5":         false,
			},
		},
		groups: []map[string]any{
			{"Name": "admin", "Memo": "administrators", "AuthorityList": []any{"ShutDown", "Account"}},
			{"Name": "user", "Memo": "operators", "AuthorityList": []any{"Monitor_01"}},
		},
		authorities: []string{"ShutDown", "ChannelTitle", "StorageManager", "Account", "Monitor_01"},
	}
}

func cloneJSONAny(v any) any {
	raw, _ := json.Marshal(v)
	var out any
	_ = json.Unmarshal(raw, &out)
	return out
}

func (s *mockXMState) handleGetInfoLocked(name string) map[string]any {
	switch name {
	case "SystemInfo":
		return map[string]any{
			"Name": "SystemInfo", "Ret": RetOK,
			"SystemInfo": map[string]any{
				"SerialNo":        "e7fdf3b5f6fc610ajuga",
				"HardWare":        "NBD80N32RA-KL-V3",
				"SoftWareVersion": "V4.03.R11.H778024R.12201.140000.0000000",
				"BuildTime":       "2024-03-26 18:38:24",
				"VideoInChannel":  0,
				"DigChannel":      3,
				"AudioInChannel":  0,
				"DeviceRunTime":   "0x0000012C",
			},
		}
	case "WorkState":
		return map[string]any{
			"Name": "WorkState", "Ret": RetOK,
			"WorkState": map[string]any{
				"ChannelState": []any{
					map[string]any{"Bitrate": 1372, "Record": true},
					map[string]any{"Bitrate": 0, "Record": false},
					map[string]any{"Bitrate": 0, "Record": false},
				},
				"AlarmState": map[string]any{
					"AlarmIn":     "0x00000000",
					"AlarmOut":    "0x00000001",
					"VideoBlind":  "0x00000000",
					"VideoLoss":   "0x00000002",
					"VideoMotion": "0x00000005",
				},
			},
		}
	case "StorageInfo":
		return map[string]any{
			"Name": "StorageInfo", "Ret": RetOK,
			"StorageInfo": []any{
				map[string]any{
					"PlysicalNo":   0,
					"PartNumber":   1,
					"ModelNumber":  "ST2000VX015",
					"SerialNumber": "W12345678",
					"Partition": []any{
						map[string]any{
							"DirverType":    1, // ReadOnly via firmware typo!
							"IsCurrent":     true,
							"LogicSerialNo": 0,
							"Status":        0,
							"TotalSpace":    "0x001D1C11", // 1,907,729 MB
							"RemainSpace":   "0x00050000", // 327,680 MB
							"OldStartTime":  "2026-11-01 00:00:00",
							"OldEndTime":    "2026-12-07 12:00:00",
							"NewStartTime":  "2026-12-07 12:00:01",
							"NewEndTime":    "2026-12-07 13:10:00",
						},
					},
				},
				map[string]any{
					"PlysicalNo":   1,
					"PartNumber":   1,
					"ModelNumber":  "WD10PURZ",
					"SerialNumber": "WD-998877",
					"Partition": []any{
						map[string]any{
							"DirverType":    2, // Redundant
							"IsCurrent":     false,
							"LogicSerialNo": 1,
							"Status":        1, // Error status
							"TotalSpace":    "0x000E8E00",
							"RemainSpace":   "0x00000000",
						},
					},
				},
			},
		}
	default:
		return map[string]any{"Name": name, "Ret": RetConfigNotFound}
	}
}

func (s *mockXMState) handleGetAbilityLocked(name string) map[string]any {
	s.queriedAbilities = append(s.queriedAbilities, name)
	switch name {
	case "SystemFunction":
		return map[string]any{
			"Name": name, "Ret": RetOK,
			name: map[string]any{
				"AlarmFunction": map[string]any{
					"MotionDetect":       true,
					"BlindDetect":        true,
					"LossDetect":         true,
					"HumanDectionNVRNew": true,
					"CarShapeDetection":  true,
					"FaceDetect":         false,
				},
				"NetServerFunction": map[string]any{
					"NetNat":      true,
					"NetUPNP":     true,
					"NetRTSP":     true,
					"NetIPFilter": true,
					"NetWifi":     false,
				},
				"OtherFunction": map[string]any{
					"SupportPCSetDoubleLight": true,
					"SupportAlarmVoiceTips":   true,
					"SupportShowH265X":        true,
					"SupportTimeZone":         true,
					"SupportSetVolume":        true,
					"SupportNVR":              true,
				},
			},
		}
	case "EncodeCapability":
		return map[string]any{
			"Name": name, "Ret": RetOK,
			name: map[string]any{"CompressionMask": "0x00000180"},
		}
	case "BlindCapability":
		return map[string]any{
			"Name": name, "Ret": RetOK,
			name: map[string]any{"BlindCoverNum": 4},
		}
	case "MotionArea":
		return map[string]any{
			"Name": name, "Ret": RetOK,
			name: map[string]any{"GridColumn": 16, "GridRow": 12},
		}
	case "TalkAudioFormat":
		return map[string]any{
			"Name": name, "Ret": RetOK,
			name: []any{map[string]any{"EncodeType": "G711_ALAW"}},
		}
	case "PTZProtocol":
		return map[string]any{
			"Name": name, "Ret": RetOK,
			name: []any{map[string]any{"Name": "PELCOD"}, map[string]any{"Name": "PELCOP"}},
		}
	case "NetAbility":
		if s.netAbility103 {
			return map[string]any{"Name": name, "Ret": RetInvalidReq}
		}
		return map[string]any{
			"Name": name, "Ret": RetOK,
			name: map[string]any{"MaxBandWidth": 160},
		}
	case "Camera":
		if s.cameraAbility101 {
			return map[string]any{"Name": name, "Ret": RetUnknownErr}
		}
		return map[string]any{
			"Name": name, "Ret": RetOK,
			name: map[string]any{"SupportIntellDoubleLight": 1, "SupportWDR": 1},
		}
	case "DeviceDesc":
		if s.cameraAbility101 {
			return map[string]any{"Name": name, "Ret": RetUnknownErr}
		}
		return map[string]any{
			"Name": name, "Ret": RetOK,
			name: map[string]any{"Model": "IPC_NT98520_50N20-4L"},
		}
	default:
		return map[string]any{"Name": name, "Ret": RetConfigNotFound}
	}
}

func (s *mockXMState) handleGetConfigLocked(name string) map[string]any {
	s.queriedConfigNames = append(s.queriedConfigNames, name)
	if name == "Status.NatInfo" {
		return map[string]any{
			"Name": name, "Ret": RetOK,
			name: map[string]any{
				"NaInfoCode": "2:001242863ff9",
				"NatStatus":  s.natStatusValue,
			},
		}
	}
	if strings.HasPrefix(name, "NetWork.RemoteDeviceV3.[") && strings.HasSuffix(name, "]") {
		idxStr := strings.TrimSuffix(strings.TrimPrefix(name, "NetWork.RemoteDeviceV3.["), "]")
		var idx int
		if _, err := fmt.Sscanf(idxStr, "%d", &idx); err == nil {
			if arr, ok := s.configs["NetWork.RemoteDeviceV3"].([]any); ok && idx >= 0 && idx < len(arr) {
				return map[string]any{"Name": name, "Ret": RetOK, name: cloneJSONAny(arr[idx])}
			}
		}
		return map[string]any{"Name": name, "Ret": RetConfigNotFound}
	}
	if val, ok := s.configs[name]; ok {
		return map[string]any{"Name": name, "Ret": RetOK, name: cloneJSONAny(val)}
	}
	return map[string]any{"Name": name, "Ret": RetConfigNotFound}
}

func (s *mockXMState) handleSetConfigLocked(name string, payload any) map[string]any {
	if strings.HasPrefix(name, "NetWork.RemoteDeviceV3.[") && strings.HasSuffix(name, "]") {
		idxStr := strings.TrimSuffix(strings.TrimPrefix(name, "NetWork.RemoteDeviceV3.["), "]")
		var idx int
		if _, err := fmt.Sscanf(idxStr, "%d", &idx); err == nil {
			if arr, ok := s.configs["NetWork.RemoteDeviceV3"].([]any); ok && idx >= 0 && idx < len(arr) {
				arr[idx] = cloneJSONAny(payload)
				return map[string]any{"Name": name, "Ret": RetOK}
			}
		}
		return map[string]any{"Name": name, "Ret": RetConfigNotFound}
	}
	s.configs[name] = cloneJSONAny(payload)
	return map[string]any{"Name": name, "Ret": RetOK}
}

func (s *mockXMState) handleQueryLogsLocked(req map[string]any) map[string]any {
	param, _ := req["OPLogQuery"].(map[string]any)
	pos := intFieldAny(param, "LogPosition")
	if pos < 0 || pos >= s.totalLogs {
		return map[string]any{"Name": "OPLogQuery", "Ret": RetNotFoundFile}
	}
	rem := s.totalLogs - pos
	if rem > xmLogPageSize {
		rem = xmLogPageSize
	}
	items := make([]map[string]any, 0, rem)
	for i := range rem {
		p := pos + i
		items = append(items, map[string]any{
			"Position": p,
			"Time":     fmt.Sprintf("2026-12-06 %02d:%02d:00", (p/60)%24, p%60),
			"Type":     "LogIn",
			"User":     "admin",
			"Data":     fmt.Sprintf(".tcp:192.168.1.%d", (p%200)+10),
		})
	}
	return map[string]any{"Name": "OPLogQuery", "Ret": RetOK, "OPLogQuery": items}
}

func startMockSofiaExtServer(t *testing.T, st *mockXMState) (string, int, func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen sofia mock: %v", err)
	}
	addr := ln.Addr().(*net.TCPAddr)

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				for {
					hdr, err := readSofiaHeader(c)
					if err != nil {
						return
					}
					body := make([]byte, hdr.DataLength)
					if hdr.DataLength > 0 {
						if _, err := io.ReadFull(c, body); err != nil {
							return
						}
					}
					var req map[string]any
					_ = json.Unmarshal(bytes.TrimRight(body, "\x00\r\n "), &req)

					rspMsg := hdr.MessageID + 1
					var resp map[string]any

					st.mu.Lock()
					switch hdr.MessageID {
					case MsgLoginReq:
						if st.loginDeny107 {
							resp = map[string]any{"Ret": RetNoPower}
						} else if req["UserName"] == testFixtureUser && req["PassWord"] == MD5_8(testFixtureCred) {
							resp = map[string]any{
								"Ret":        RetOK,
								"SessionID":  "0x00000042",
								"ChannelNum": 3,
								"DeviceType": "HVR",
							}
						} else {
							resp = map[string]any{"Ret": RetBadPassword}
						}
					case MsgSysInfoReq:
						resp = st.handleGetInfoLocked(stringFieldAny(req, "Name"))
					case MsgAbilityGet:
						resp = st.handleGetAbilityLocked(stringFieldAny(req, "Name"))
					case MsgConfigGet, MsgChannelTitleGet:
						resp = st.handleGetConfigLocked(stringFieldAny(req, "Name"))
					case MsgConfigSet, MsgChannelTitleSet:
						name := stringFieldAny(req, "Name")
						resp = st.handleSetConfigLocked(name, req[name])
					case MsgPTZReq:
						st.lastPTZ, _ = cloneJSONAny(req["OPPTZControl"]).(map[string]any)
						resp = map[string]any{"Name": "OPPTZControl", "Ret": RetOK}
					case MsgTimeQueryReq:
						name := stringFieldAny(req, "Name")
						if name == "OPTimeQuery" {
							resp = map[string]any{"Name": name, "Ret": RetOK, "OPTimeQuery": "2026-12-07 13:15:00"}
						} else {
							st.lastTimeSet = stringFieldAny(req, name)
							resp = map[string]any{"Name": name, "Ret": RetOK}
						}
					case MsgSysManagerReq:
						name := stringFieldAny(req, "Name")
						switch name {
						case "OPStorageManager":
							st.lastStorageOP, _ = cloneJSONAny(req[name]).(map[string]any)
						case "OPDefaultConfig":
							st.lastDefaultOpts, _ = cloneJSONAny(req[name]).(map[string]any)
						}
						resp = map[string]any{"Name": name, "Ret": RetOK}
					case MsgLogQueryReq:
						resp = st.handleQueryLogsLocked(req)
					case MsgAuthorityListReq:
						if st.denyUsers107 {
							resp = map[string]any{"Ret": RetNoPower}
						} else {
							resp = map[string]any{"Name": "FullAuthorityList", "Ret": RetOK, "AuthorityList": st.authorities}
						}
					case MsgUsersGetReq:
						if st.denyUsers107 {
							resp = map[string]any{"Ret": RetNoPower}
						} else {
							resp = map[string]any{"Name": "Users", "Ret": RetOK, "Users": cloneJSONAny(st.users)}
						}
					case MsgGroupsGetReq:
						if st.denyUsers107 {
							resp = map[string]any{"Ret": RetNoPower}
						} else {
							resp = map[string]any{"Name": "Groups", "Ret": RetOK, "Groups": cloneJSONAny(st.groups)}
						}
					case MsgAddUserReq:
						if u, ok := req["User"].(map[string]any); ok {
							st.createdUsers = append(st.createdUsers, cloneJSONAny(u).(map[string]any))
						}
						resp = map[string]any{"Ret": RetOK}
					case MsgDeleteUserReq:
						st.deletedUsers = append(st.deletedUsers, stringFieldAny(req, "Name"))
						resp = map[string]any{"Ret": RetOK}
					case MsgConfigExportReq:
						if st.denyConfigExport {
							resp = map[string]any{"Name": "ConfigExport", "Ret": RetNoPower}
						} else {
							blob := append([]byte(nil), st.rawExportBlob...)
							st.mu.Unlock()
							// Emit 2-fragment Sofia binary response to verify multi-packet reassembly.
							mid := len(blob) / 2
							p1 := encodeSofiaPacket(0x42, hdr.SequenceNumber, MsgConfigExportRsp, blob[:mid])
							p1[12] = 2
							p1[13] = 0
							p2 := encodeSofiaPacket(0x42, hdr.SequenceNumber, MsgConfigExportRsp, blob[mid:])
							p2[12] = 2
							p2[13] = 1
							_, _ = c.Write(p1)
							_, _ = c.Write(p2)
							continue
						}
					case MsgLogoutReq:
						st.mu.Unlock()
						return
					default:
						resp = map[string]any{"Ret": RetOK}
					}
					st.mu.Unlock()

					rawOut, _ := json.Marshal(resp)
					_, _ = c.Write(encodeSofiaPacket(0x42, hdr.SequenceNumber, rspMsg, append(rawOut, '\n', 0x00)))
				}
			}(conn)
		}
	}()

	return addr.IP.String(), addr.Port, func() { _ = ln.Close() }
}

func startMockCGIExtServer(t *testing.T, st *mockXMState) (string, int, func()) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req map[string]any
		_ = json.Unmarshal(bytes.TrimRight(body, "\x00\r\n "), &req)
		name := stringFieldAny(req, "Name")

		st.mu.Lock()
		defer st.mu.Unlock()

		var resp map[string]any
		switch r.URL.Path {
		case "/cgi-bin/resetpwd.cgi":
			resp = map[string]any{"Ret": RetNoSupport}
		case "/cgi-bin/login.cgi":
			switch name {
			case "GetSalt":
				resp = map[string]any{
					"Ret":                 RetOK,
					"Salt":                "salt1234",
					"LoginEncryptionType": "MD5_8",
					"DataEncryptionType":  "NONE",
				}
			case "Login":
				if st.loginDeny107 {
					resp = map[string]any{"Ret": RetNoPower}
				} else if req["User"] == testFixtureUser {
					resp = map[string]any{"Ret": RetOK, "SessionID": "0x00000055", "ChannelNum": 3, "DeviceType": "HVR"}
				} else {
					resp = map[string]any{"Ret": RetBadPassword}
				}
			default:
				resp = map[string]any{"Ret": RetOK}
			}
		case "/cgi-bin/getinfo.cgi":
			resp = st.handleGetInfoLocked(name)
		case "/cgi-bin/getability.cgi":
			resp = st.handleGetAbilityLocked(name)
		case "/cgi-bin/getconfig.cgi":
			resp = st.handleGetConfigLocked(name)
		case "/cgi-bin/setconfig.cgi":
			resp = st.handleSetConfigLocked(name, req[name])
		case "/cgi-bin/opptz.cgi":
			st.lastPTZ, _ = cloneJSONAny(req["OPPTZControl"]).(map[string]any)
			resp = map[string]any{"Name": "OPPTZControl", "Ret": RetOK}
		case "/cgi-bin/opdev.cgi":
			switch name {
			case "OPTimeQuery":
				resp = map[string]any{"Name": name, "Ret": RetOK, "OPTimeQuery": "2026-12-07 13:15:00"}
			case "OPTimeSetting":
				st.lastTimeSet = stringFieldAny(req, name)
				resp = map[string]any{"Name": name, "Ret": RetOK}
			case "OPStorageManager":
				st.lastStorageOP, _ = cloneJSONAny(req[name]).(map[string]any)
				resp = map[string]any{"Name": name, "Ret": RetOK}
			case "OPDefaultConfig":
				st.lastDefaultOpts, _ = cloneJSONAny(req[name]).(map[string]any)
				resp = map[string]any{"Name": name, "Ret": RetOK}
			default:
				resp = map[string]any{"Name": name, "Ret": RetOK}
			}
		case "/cgi-bin/getlog.cgi":
			resp = st.handleQueryLogsLocked(req)
		case "/cgi-bin/usermanager.cgi":
			switch name {
			case "GetAllUser":
				if st.denyUsers107 {
					resp = map[string]any{"Ret": RetNoPower}
				} else {
					resp = map[string]any{"Name": name, "Ret": RetOK, "Users": cloneJSONAny(st.users)}
				}
			case "GetAllGroup":
				if st.denyUsers107 {
					resp = map[string]any{"Ret": RetNoPower}
				} else {
					resp = map[string]any{"Name": name, "Ret": RetOK, "Groups": cloneJSONAny(st.groups)}
				}
			case "GetAllAuthority":
				if st.denyUsers107 {
					resp = map[string]any{"Ret": RetNoPower}
				} else {
					resp = map[string]any{"Name": name, "Ret": RetOK, "AuthorityList": st.authorities}
				}
			case "AddUser":
				if u, ok := req["User"].(map[string]any); ok {
					st.createdUsers = append(st.createdUsers, cloneJSONAny(u).(map[string]any))
				}
				resp = map[string]any{"Ret": RetOK}
			case "DeleteUser":
				st.deletedUsers = append(st.deletedUsers, stringFieldAny(req, "UserName"))
				resp = map[string]any{"Ret": RetOK}
			default:
				resp = map[string]any{"Ret": RetConfigNotFound}
			}
		default:
			resp = map[string]any{"Ret": RetConfigNotFound}
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	u := srv.Listener.Addr().(*net.TCPAddr)
	return u.IP.String(), u.Port, srv.Close
}

func TestRetErrorClassification607And107(t *testing.T) {
	// 607 & 609 must both classify as ErrUnsupported.
	err607 := &RetError{Op: "GetConfig(Camera.Param.[0])", Ret: RetConfigNotFound}
	if !errors.Is(err607, ErrUnsupported) {
		t.Fatalf("Ret 607 must match ErrUnsupported, got %v", err607)
	}
	err609 := &RetError{Op: "GetConfig(Missing)", Ret: RetConfigNotExist}
	if !errors.Is(err609, ErrUnsupported) {
		t.Fatalf("Ret 609 must match ErrUnsupported, got %v", err609)
	}

	// Post-login 107 MUST map to ErrAuthorityDenied and NOT ErrAuthFailed.
	post107 := &RetError{Op: "GetUsers", Ret: RetNoPower}
	if !errors.Is(post107, ErrAuthorityDenied) {
		t.Fatalf("post-login Ret 107 must match ErrAuthorityDenied")
	}
	if errors.Is(post107, ErrAuthFailed) {
		t.Fatalf("post-login Ret 107 must NOT match ErrAuthFailed")
	}

	// Login-stage 107 MUST keep ErrAuthFailed semantics and NOT ErrAuthorityDenied.
	for _, op := range []string{"login", "CgiLogin"} {
		login107 := &RetError{Op: op, Ret: RetNoPower}
		if !errors.Is(login107, ErrAuthFailed) {
			t.Fatalf("login op %q Ret 107 must match ErrAuthFailed", op)
		}
		if errors.Is(login107, ErrAuthorityDenied) {
			t.Fatalf("login op %q Ret 107 must NOT match ErrAuthorityDenied", op)
		}
	}

	// Live transport check: login-stage 107 over Sofia TCP and CGI maps to ErrAuthFailed.
	stSofia := newMockNVRState()
	stSofia.loginDeny107 = true
	h1, p1, close1 := startMockSofiaExtServer(t, stSofia)
	defer close1()
	cl1 := NewWithTransport(h1, p1, testFixtureUser, testFixtureCred, 5*time.Second,
		NewSofiaTCPTransport(h1, p1, testFixtureUser, testFixtureCred, 5*time.Second))
	defer cl1.Close()
	if _, err := cl1.GetSystemInfo(context.Background()); !errors.Is(err, ErrAuthFailed) || errors.Is(err, ErrAuthorityDenied) {
		t.Fatalf("Sofia login 107 = %v, want ErrAuthFailed (not ErrAuthorityDenied)", err)
	}

	stCGI := newMockNVRState()
	stCGI.loginDeny107 = true
	h2, p2, close2 := startMockCGIExtServer(t, stCGI)
	defer close2()
	cl2 := NewWithTransport(h2, p2, testFixtureUser, testFixtureCred, 5*time.Second,
		NewCGITransport(h2, p2, testFixtureUser, testFixtureCred, 5*time.Second))
	defer cl2.Close()
	if _, err := cl2.GetSystemInfo(context.Background()); !errors.Is(err, ErrAuthFailed) || errors.Is(err, ErrAuthorityDenied) {
		t.Fatalf("CGI login 107 = %v, want ErrAuthFailed (not ErrAuthorityDenied)", err)
	}
}

func TestSystemFixesAutoRebootStoragePTZAndTimeZone(t *testing.T) {
	ctx := context.Background()
	st := newMockNVRState()
	host, port, closeFn := startMockSofiaExtServer(t, st)
	defer closeFn()

	cl := NewWithTransport(host, port, testFixtureUser, testFixtureCred, 5*time.Second,
		NewSofiaTCPTransport(host, port, testFixtureUser, testFixtureCred, 5*time.Second))
	defer cl.Close()

	// 1. AutoReboot: short weekday "Tuesday" + preserve AutoDeleteFilesDays
	ar, err := cl.GetAutoReboot(ctx)
	if err != nil {
		t.Fatalf("GetAutoReboot(Tuesday): %v", err)
	}
	if !ar.Enable || ar.Day != 3 || ar.Hour != 2 {
		t.Fatalf("GetAutoReboot(Tuesday) = %+v, want Enable=true Day=3 Hour=2", ar)
	}
	if err := cl.SetAutoReboot(ctx, dahua.AutoReboot{Enable: true, Day: 5, Hour: 4, Minute: 0}); err != nil {
		t.Fatalf("SetAutoReboot(short style): %v", err)
	}
	st.mu.Lock()
	amShort := st.configs["General.AutoMaintain"].(map[string]any)
	gotShortDay := stringFieldAny(amShort, "AutoRebootDay")
	gotDeleteDays := intFieldAny(amShort, "AutoDeleteFilesDays")
	st.mu.Unlock()
	if gotShortDay != "Thursday" || gotDeleteDays != 14 {
		t.Fatalf("short style write = (day=%q, deleteDays=%d), want (Thursday, 14)", gotShortDay, gotDeleteDays)
	}

	// Switch mock to legacy "EveryTuesday" style and verify Every* prefix preservation.
	st.mu.Lock()
	st.configs["General.AutoMaintain"] = map[string]any{
		"AutoRebootDay":       "EveryTuesday",
		"AutoRebootHour":      3,
		"AutoRebootMinute":    30,
		"AutoDeleteFilesDays": 7,
	}
	st.mu.Unlock()
	arEvery, err := cl.GetAutoReboot(ctx)
	if err != nil || !arEvery.Enable || arEvery.Day != 3 || arEvery.Hour != 3 || arEvery.Minute != 30 {
		t.Fatalf("GetAutoReboot(EveryTuesday) = %+v, err=%v", arEvery, err)
	}
	if err := cl.SetAutoReboot(ctx, dahua.AutoReboot{Enable: true, Day: 6, Hour: 5, Minute: 15}); err != nil {
		t.Fatalf("SetAutoReboot(Every style): %v", err)
	}
	st.mu.Lock()
	amEvery := st.configs["General.AutoMaintain"].(map[string]any)
	gotEveryDay := stringFieldAny(amEvery, "AutoRebootDay")
	gotEveryDelete := intFieldAny(amEvery, "AutoDeleteFilesDays")
	st.mu.Unlock()
	if gotEveryDay != "EveryFriday" || gotEveryDelete != 7 {
		t.Fatalf("Every style write = (day=%q, deleteDays=%d), want (EveryFriday, 7)", gotEveryDay, gotEveryDelete)
	}
	// Everyday (Day=0, Enable=true) and Never (Enable=false)
	if err := cl.SetAutoReboot(ctx, dahua.AutoReboot{Enable: true, Day: 0, Hour: 1}); err != nil {
		t.Fatalf("SetAutoReboot(Everyday): %v", err)
	}
	arDaily, err := cl.GetAutoReboot(ctx)
	if err != nil || !arDaily.Enable || arDaily.Day != 0 {
		t.Fatalf("GetAutoReboot(Everyday) = %+v, err=%v", arDaily, err)
	}
	if err := cl.SetAutoReboot(ctx, dahua.AutoReboot{Enable: false, Day: 0, Hour: 1}); err != nil {
		t.Fatalf("SetAutoReboot(Never): %v", err)
	}
	arOff, err := cl.GetAutoReboot(ctx)
	if err != nil || arOff.Enable {
		t.Fatalf("GetAutoReboot(Never) = %+v, err=%v", arOff, err)
	}

	// 2. StorageInfo DirverType typo + timestamps + GetDiskHealth + SetStorageWorkMode
	devs, err := cl.GetStorageInfo(ctx)
	if err != nil || len(devs) != 2 {
		t.Fatalf("GetStorageInfo = %+v, err=%v", devs, err)
	}
	if devs[0].Details[0].Type != "ReadOnly" || devs[1].Details[0].Type != "Redundant" || !devs[1].Details[0].IsError {
		t.Fatalf("GetStorageInfo DirverType parse failed: %+v", devs)
	}

	health, err := cl.GetDiskHealth(ctx)
	if err != nil || len(health) != 2 {
		t.Fatalf("GetDiskHealth = %+v, err=%v", health, err)
	}
	if health[0].SmartSupported || health[0].Model != "ST2000VX015" || health[0].Serial != "W12345678" ||
		health[0].WorkMode != "ReadOnly" || health[0].Health != "healthy" || !health[0].IsCurrent ||
		health[0].NewStartTime != "2026-12-07 12:00:01" || health[0].CapacityMB != 1907729 {
		t.Fatalf("GetDiskHealth[0] = %+v", health[0])
	}
	if health[1].SmartSupported || health[1].Health != "critical" || health[1].WorkMode != "Redundant" {
		t.Fatalf("GetDiskHealth[1] = %+v", health[1])
	}

	if err := cl.SetStorageWorkMode(ctx, 0, 0, "Redundant"); err != nil {
		t.Fatalf("SetStorageWorkMode: %v", err)
	}
	st.mu.Lock()
	sop := st.lastStorageOP
	st.mu.Unlock()
	if stringFieldAny(sop, "Action") != "SetType" || stringFieldAny(sop, "Type") != "Redundant" ||
		intFieldAny(sop, "SerialNo") != 0 || intFieldAny(sop, "PartNo") != 0 {
		t.Fatalf("OPStorageManager SetType payload = %+v", sop)
	}

	// 3. PTZMove presets (1..255) & directional commands
	if err := cl.PTZMove(ctx, 2, "GotoPreset", 18, true); err != nil {
		t.Fatalf("PTZMove GotoPreset: %v", err)
	}
	st.mu.Lock()
	ptzParam, _ := st.lastPTZ["Parameter"].(map[string]any)
	cmd1 := stringFieldAny(st.lastPTZ, "Command")
	preset1 := intFieldAny(ptzParam, "Preset")
	st.mu.Unlock()
	if cmd1 != "GotoPreset" || preset1 != 18 {
		t.Fatalf("GotoPreset wire = (cmd=%q, preset=%d), want (GotoPreset, 18)", cmd1, preset1)
	}

	if err := cl.PTZMove(ctx, 1, "SetPreset:42", 0, true); err != nil {
		t.Fatalf("PTZMove SetPreset:42: %v", err)
	}
	st.mu.Lock()
	ptzParam, _ = st.lastPTZ["Parameter"].(map[string]any)
	if stringFieldAny(st.lastPTZ, "Command") != "SetPreset" || intFieldAny(ptzParam, "Preset") != 42 {
		st.mu.Unlock()
		t.Fatalf("SetPreset:42 wire = %+v", st.lastPTZ)
	}
	st.mu.Unlock()

	if err := cl.PTZMove(ctx, 1, "ClearPreset", 255, true); err != nil {
		t.Fatalf("PTZMove ClearPreset 255: %v", err)
	}
	if err := cl.PTZMove(ctx, 1, "GotoPreset", 256, true); err == nil {
		t.Fatalf("expected error for preset 256 > 255")
	}
	if err := cl.PTZMove(ctx, 0, "Up", 6, true); err != nil {
		t.Fatalf("PTZMove Up: %v", err)
	}
	st.mu.Lock()
	ptzParam, _ = st.lastPTZ["Parameter"].(map[string]any)
	if stringFieldAny(st.lastPTZ, "Command") != "DirectionUp" || intFieldAny(ptzParam, "Preset") != 65535 || intFieldAny(ptzParam, "Step") != 6 {
		st.mu.Unlock()
		t.Fatalf("DirectionUp wire = %+v", st.lastPTZ)
	}
	st.mu.Unlock()

	// 4. TimeConfig with System.TimeZone.timeMin=-420
	tc, err := cl.GetTimeConfig(ctx)
	if err != nil {
		t.Fatalf("GetTimeConfig: %v", err)
	}
	if tc.TimeZone != -420 || tc.TimeZoneDesc != "UTC+07:00" || tc.NTPPort != 123 || tc.UpdatePeriod != 60 || tc.CurrentTime != "2026-12-07 13:15:00" {
		t.Fatalf("GetTimeConfig = %+v", tc)
	}
	if err := cl.SetTimeConfig(ctx, dahua.TimeConfig{
		NTPEnable:    true,
		NTPAddress:   "time.google.com",
		NTPPort:      123,
		UpdatePeriod: 30,
		TimeZoneDesc: "UTC-05:00",
		CurrentTime:  "2026-12-07T14:00:00",
	}); err != nil {
		t.Fatalf("SetTimeConfig: %v", err)
	}
	tcAfter, err := cl.GetTimeConfig(ctx)
	if err != nil || tcAfter.TimeZone != 300 || tcAfter.TimeZoneDesc != "UTC-05:00" || tcAfter.NTPAddress != "time.google.com" {
		t.Fatalf("GetTimeConfig after Set = %+v, err=%v", tcAfter, err)
	}
	st.mu.Lock()
	gotTimeSet := st.lastTimeSet
	st.mu.Unlock()
	if gotTimeSet != "2026-12-07 14:00:00" {
		t.Fatalf("OPTimeSetting = %q, want 2026-12-07 14:00:00", gotTimeSet)
	}
}

func TestSystemNetExtDualTransportSofiaAndCGI(t *testing.T) {
	modes := []string{"sofia", "cgi"}
	for _, mode := range modes {
		t.Run(mode, func(t *testing.T) {
			ctx := context.Background()
			st := newMockNVRState()

			var cl *Client
			var closeFn func()
			if mode == "sofia" {
				h, p, cf := startMockSofiaExtServer(t, st)
				closeFn = cf
				cl = NewWithTransport(h, p, testFixtureUser, testFixtureCred, 5*time.Second,
					NewSofiaTCPTransport(h, p, testFixtureUser, testFixtureCred, 5*time.Second))
			} else {
				h, p, cf := startMockCGIExtServer(t, st)
				closeFn = cf
				cl = NewWithTransport(h, p, testFixtureUser, testFixtureCred, 5*time.Second,
					NewCGITransport(h, p, testFixtureUser, testFixtureCred, 5*time.Second))
			}
			defer closeFn()
			defer cl.Close()

			// 1. Zone & DST
			zd, err := cl.GetZoneAndDST(ctx)
			if err != nil || zd.TimeMin != -420 || zd.DateFormat != "YYMMDD" || zd.DSTEnabled {
				t.Fatalf("GetZoneAndDST = %+v, err=%v", zd, err)
			}
			newMin := -480
			dstOn := true
			df := "DDMMYY"
			zdAfter, err := cl.SetZoneAndDST(ctx, ZoneAndDSTUpdate{
				TimeMin:    &newMin,
				DSTEnabled: &dstOn,
				DateFormat: &df,
				DSTStart:   &DSTPoint{Month: 4, Week: 1, Day: 0, Hour: 2, Minute: 0},
			})
			if err != nil || zdAfter.TimeMin != -480 || !zdAfter.DSTEnabled || zdAfter.DateFormat != "DDMMYY" || zdAfter.Language != "English" {
				t.Fatalf("SetZoneAndDST = %+v, err=%v", zdAfter, err)
			}

			// 2. Cloud P2P — handles BOTH "Conneted" typo AND "Connected"!
			p2p, err := cl.GetCloudP2P(ctx)
			if err != nil || !p2p.Enabled || !p2p.Online || p2p.NatStatus != "Conneted" || p2p.XMeyeMTU != 1280 {
				t.Fatalf("GetCloudP2P(Conneted) = %+v, err=%v", p2p, err)
			}
			st.mu.Lock()
			st.natStatusValue = "Connected"
			st.mu.Unlock()
			p2p2, err := cl.GetCloudP2P(ctx)
			if err != nil || !p2p2.Online {
				t.Fatalf("GetCloudP2P(Connected) = %+v, err=%v", p2p2, err)
			}
			mtu := 1400
			p2pSet, err := cl.SetCloudP2P(ctx, CloudP2PUpdate{XMeyeMTU: &mtu})
			if err != nil || p2pSet.XMeyeMTU != 1400 {
				t.Fatalf("SetCloudP2P = %+v, err=%v", p2pSet, err)
			}

			// 3. NetworkAdvanced (verifying exact casing NetWork.Upnp)
			na, err := cl.GetNetworkAdvanced(ctx)
			if err != nil || !na.UPnPEnabled || na.RTSPPort != 554 || na.TCPPort != 34567 || na.MTU != 1400 {
				t.Fatalf("GetNetworkAdvanced = %+v, err=%v", na, err)
			}
			st.mu.Lock()
			hasExactUpnp := slices.Contains(st.queriedConfigNames, "NetWork.Upnp")
			hasWrongUpnp := slices.Contains(st.queriedConfigNames, "NetWork.UPNP")
			st.mu.Unlock()
			if !hasExactUpnp || hasWrongUpnp {
				t.Fatalf("expected exact NetWork.Upnp query (got exact=%v wrong=%v)", hasExactUpnp, hasWrongUpnp)
			}
			newHTTP := 8080
			upnpOff := false
			naAfter, rebootRec, err := cl.SetNetworkAdvanced(ctx, NetworkAdvancedUpdate{HTTPPort: &newHTTP, UPnPEnabled: &upnpOff})
			if err != nil || !rebootRec || naAfter.HTTPPort != 8080 || naAfter.UPnPEnabled {
				t.Fatalf("SetNetworkAdvanced = (%+v, reboot=%v, err=%v)", naAfter, rebootRec, err)
			}

			// 4. Security (General.General + NetWork.NetIPFilter hex LE IPs)
			sec, err := cl.GetSecurity(ctx)
			if err != nil || !sec.IPFilterEnabled || !slices.Equal(sec.BannedIPs, []string{"192.168.1.100"}) ||
				!slices.Equal(sec.TrustedIPs, []string{"192.168.1.2"}) {
				t.Fatalf("GetSecurity = %+v, err=%v", sec, err)
			}
			newBanned := []string{"192.168.1.200", "10.0.0.5"}
			recycleOff := false
			secAfter, err := cl.SetSecurity(ctx, SecurityUpdate{BannedIPs: &newBanned, RecycleRecord: &recycleOff})
			if err != nil || secAfter.RecycleRecord || !slices.Equal(secAfter.BannedIPs, newBanned) {
				t.Fatalf("SetSecurity = %+v, err=%v", secAfter, err)
			}

			// 5. Wi-Fi (NEVER echo Keys on GET; preserve Keys on nil Password)
			wifi, err := cl.GetWiFi(ctx)
			if err != nil || !wifi.Enable || wifi.SSID != "DragonClub-5G" || !wifi.HasPassword || wifi.HostIP != "192.168.1.101" {
				t.Fatalf("GetWiFi = %+v, err=%v", wifi, err)
			}
			wifiJSON, _ := json.Marshal(wifi)
			if strings.Contains(string(wifiJSON), testWifiCred) {
				t.Fatalf("GetWiFi leaked wifi credential in JSON: %s", wifiJSON)
			}
			newSSID := "DragonClub-Main"
			wifiAfter, err := cl.SetWiFi(ctx, WiFiUpdate{SSID: &newSSID})
			if err != nil || wifiAfter.SSID != newSSID || !wifiAfter.HasPassword {
				t.Fatalf("SetWiFi = %+v, err=%v", wifiAfter, err)
			}
			st.mu.Lock()
			keptKey := stringFieldAny(st.configs["NetWork.Wifi"].(map[string]any), "Keys")
			st.mu.Unlock()
			if keptKey != testWifiCred {
				t.Fatalf("SetWiFi clobbered existing Keys when Password was nil")
			}

			// 6. WorkState & Capabilities (1360 without Ability. prefix)
			ws, err := cl.GetWorkState(ctx)
			if err != nil || len(ws.Channels) != 3 || ws.Channels[0].BitrateKbps != 1372 || !ws.Channels[0].Recording || ws.Alarm.VideoMotion != 5 {
				t.Fatalf("GetWorkState = %+v, err=%v", ws, err)
			}
			caps, err := cl.GetCapabilities(ctx)
			if err != nil {
				t.Fatalf("GetCapabilities: %v", err)
			}
			if caps.BlindCoverNum != 4 || caps.MotionGridCols != 16 || caps.MotionGridRows != 12 ||
				!caps.HasHumanDetect || !caps.HasCarDetect || !caps.HasNVR ||
				!slices.Contains(caps.VideoCodecs, "H.264") || !slices.Contains(caps.VideoCodecs, "H.265") ||
				!slices.Contains(caps.TalkAudioFormats, "G.711A") || !slices.Contains(caps.PTZProtocols, "PELCOD") {
				t.Fatalf("GetCapabilities mismatch: %+v", caps)
			}
			st.mu.Lock()
			for _, ab := range st.queriedAbilities {
				if strings.HasPrefix(ab, "Ability.") {
					st.mu.Unlock()
					t.Fatalf("GetCapabilities must NOT use Ability. prefix, queried %q", ab)
				}
			}
			st.mu.Unlock()

			// 7. NVR Channels Live & ManageNVRChannel (zero password leak, blank preserves password, delete zeroes SingleConnId)
			nvrCh, err := cl.GetNVRChannelsLive(ctx)
			if err != nil || nvrCh.TotalChannels != 3 || nvrCh.ActiveChannels != 1 || nvrCh.Channels[0].IP != "192.168.1.94" ||
				nvrCh.Channels[0].BitrateKbps != 1372 || !nvrCh.Channels[0].Recording || nvrCh.Channels[0].Name != "BAN 1" {
				t.Fatalf("GetNVRChannelsLive = %+v, err=%v", nvrCh, err)
			}
			nvrJSON, _ := json.Marshal(nvrCh)
			if strings.Contains(string(nvrJSON), testRemoteCred) {
				t.Fatalf("GetNVRChannelsLive leaked remote credential: %s", nvrJSON)
			}
			// Update ch0 IP without Password -> must preserve existing PassWord!
			if err := cl.ManageNVRChannel(ctx, NVRChannelManageRequest{
				Action:  "update",
				Channel: 0,
				IP:      "192.168.1.194",
			}); err != nil {
				t.Fatalf("ManageNVRChannel update: %v", err)
			}
			st.mu.Lock()
			ch0Slot := st.configs["NetWork.RemoteDeviceV3"].([]any)[0].(map[string]any)
			ch0Dec := ch0Slot["Decoder"].([]any)[0].(map[string]any)
			gotIP := stringFieldAny(ch0Dec, "IPAddress")
			gotRemoteCred := stringFieldAny(ch0Dec, "PassWord")
			st.mu.Unlock()
			if gotIP != "192.168.1.194" || gotRemoteCred != testRemoteCred {
				t.Fatalf("ManageNVRChannel update = (ip=%q, credPreserved=%v)", gotIP, gotRemoteCred == testRemoteCred)
			}
			// Add ch2
			if err := cl.ManageNVRChannel(ctx, NVRChannelManageRequest{
				Action:   "add",
				Channel:  2,
				Name:     "VIP 4",
				IP:       "192.168.1.120",
				Port:     34567,
				Protocol: "NETIP",
				Username: "admin",
				Password: testRemoteCred,
			}); err != nil {
				t.Fatalf("ManageNVRChannel add: %v", err)
			}
			// Delete ch1 -> Enable=false, SingleConnId="0x00000000"
			if err := cl.ManageNVRChannel(ctx, NVRChannelManageRequest{Action: "delete", Channel: 1}); err != nil {
				t.Fatalf("ManageNVRChannel delete: %v", err)
			}
			st.mu.Lock()
			ch1Slot := st.configs["NetWork.RemoteDeviceV3"].([]any)[1].(map[string]any)
			if boolFieldAny(ch1Slot, "Enable") || stringFieldAny(ch1Slot, "SingleConnId") != "0x00000000" {
				st.mu.Unlock()
				t.Fatalf("ManageNVRChannel delete did not clear slot: %+v", ch1Slot)
			}
			st.mu.Unlock()

			// 8. Paginated OPLogQuery (128 + 25 = 153)
			logs, err := cl.QueryDeviceLogs(ctx, time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC), time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC), 200)
			if err != nil || len(logs) != 153 || logs[0].Position != 0 || logs[152].Position != 152 {
				t.Fatalf("QueryDeviceLogs = len %d, err=%v", len(logs), err)
			}

			// 9. Users & Groups (normal + zero hashes + create/delete + 107 graceful degradation)
			ug, err := cl.GetUsersAndGroups(ctx)
			if err != nil || ug.AuthorityLimited || len(ug.Users) != 2 || len(ug.Groups) != 2 || len(ug.AuthorityList) != 5 {
				t.Fatalf("GetUsersAndGroups = %+v, err=%v", ug, err)
			}
			ugJSON, _ := json.Marshal(ug)
			if strings.Contains(string(ugJSON), "6QNMIQGe") || strings.Contains(string(ugJSON), "HASHEDSECRET") {
				t.Fatalf("GetUsersAndGroups serialized password hash: %s", ugJSON)
			}
			if err := cl.CreateDeviceUser(ctx, AddUserRequest{Name: "viewer1", Password: testFixtureCred, Group: "user"}); err != nil {
				t.Fatalf("CreateDeviceUser: %v", err)
			}
			if err := cl.DeleteDeviceUser(ctx, "viewer1"); err != nil {
				t.Fatalf("DeleteDeviceUser: %v", err)
			}
			st.mu.Lock()
			if len(st.createdUsers) != 1 || stringFieldAny(st.createdUsers[0], "Password") != MD5_8(testFixtureCred) ||
				!slices.Equal(st.deletedUsers, []string{"viewer1"}) {
				st.mu.Unlock()
				t.Fatalf("user mutations mismatch: created=%+v deleted=%+v", st.createdUsers, st.deletedUsers)
			}
			st.denyUsers107 = true
			st.mu.Unlock()

			ugLimited, err := cl.GetUsersAndGroups(ctx)
			if err != nil || !ugLimited.AuthorityLimited || len(ugLimited.DeniedMethods) != 3 {
				t.Fatalf("GetUsersAndGroups(107) = %+v, err=%v", ugLimited, err)
			}

			// 10. ExportConfigBackup
			bk, err := cl.ExportConfigBackup(ctx)
			if err != nil {
				t.Fatalf("ExportConfigBackup: %v", err)
			}
			bkJSON, _ := json.Marshal(bk)
			if strings.Contains(string(bkJSON), "OpaquePayload") || strings.Contains(string(bkJSON), "XMEYE-BINARY") {
				t.Fatalf("ConfigBackup leaked OpaquePayload in JSON: %s", bkJSON)
			}
			if mode == "sofia" {
				wantSum := sha256.Sum256(st.rawExportBlob)
				if bk.Format != "sofia-bin" || bk.SizeBytes != len(st.rawExportBlob) || bk.SHA256 != hex.EncodeToString(wantSum[:]) {
					t.Fatalf("Sofia native ConfigBackup = %+v", bk)
				}
				// Now simulate Ret=107 on Sofia 1542 -> must fall back cleanly to sanitized JSON bundle!
				st.mu.Lock()
				st.denyConfigExport = true
				st.mu.Unlock()
				bk, err = cl.ExportConfigBackup(ctx)
				if err != nil {
					t.Fatalf("Sofia 107 fallback ExportConfigBackup: %v", err)
				}
			}
			if bk.Format != "json-bundle" || bk.SizeBytes <= 0 || len(bk.SHA256) != 64 {
				t.Fatalf("fallback ConfigBackup = %+v", bk)
			}
			if !slices.Contains(bk.Sections, "Alarm.NetIPConflict") || !slices.Contains(bk.Sections, "NetWork.Upnp") {
				t.Fatalf("fallback ConfigBackup missing live-verified tables: %v", bk.Sections)
			}
			// Verify secrets were stripped from the fallback bundle!
			if bytes.Contains(bk.OpaquePayload, []byte(testWifiCred)) || bytes.Contains(bk.OpaquePayload, []byte(testRemoteCred)) {
				t.Fatalf("fallback ConfigBackup bundle leaked secrets!")
			}

			// 11. RestoreConfigSafe (MUST keep NetCommon:false, NetServer:false)
			preserved, err := cl.RestoreConfigSafe(ctx)
			if err != nil {
				t.Fatalf("RestoreConfigSafe: %v", err)
			}
			if !slices.Contains(preserved, "NetCommon") || !slices.Contains(preserved, "NetServer") {
				t.Fatalf("RestoreConfigSafe preserved = %v, want NetCommon and NetServer", preserved)
			}
			st.mu.Lock()
			defOpts := st.lastDefaultOpts
			st.mu.Unlock()
			if boolFieldAny(defOpts, "NetCommon") || boolFieldAny(defOpts, "NetServer") || !boolFieldAny(defOpts, "General") {
				t.Fatalf("OPDefaultConfig wire opts = %+v, want NetCommon=false NetServer=false General=true", defOpts)
			}
		})
	}
}

func TestDiscoverUDPPacketAndParser(t *testing.T) {
	probe := BuildDiscoverPacket()
	if len(probe) != sofiaHeaderLen || probe[0] != 0xFF || binary.LittleEndian.Uint16(probe[14:16]) != MsgIPSearchReq {
		t.Fatalf("BuildDiscoverPacket = %x, want 20-byte Sofia MsgID 1530", probe)
	}

	// Echoed 1530 probe must be rejected by ParseDiscoverReply.
	if _, err := ParseDiscoverReply(probe, "192.168.1.1"); err == nil {
		t.Fatalf("expected echoed MsgID 1530 probe to be rejected")
	}

	// Live 4.2 NVR 1531 reply format (DeviceType:4, ChannelNum:32, SN, Version, HostIP hex LE).
	nvrBody := []byte(`{
		"Name":"NetWork.NetCommon",
		"Ret":100,
		"NetWork.NetCommon":{
			"BuildDate":"2024-03-26 18:38:24",
			"ChannelNum":32,
			"DeviceType":4,
			"GateWay":"0x0101A8C0",
			"HostIP":"0x5D01A8C0",
			"HostName":"Dragon Billiards Club",
			"HttpPort":80,
			"MAC":"00:12:42:86:3F:F9",
			"SN":"e7fdf3b5f6fc610ajuga",
			"SSLPort":8443,
			"Submask":"0x00FFFFFF",
			"TCPPort":34567,
			"UDPPort":34568,
			"Version":"V4.03.R11.H778024R.12201.140000.0000000"
		}
	}`)
	pkt := encodeSofiaPacket(0, 0, MsgIPSearchRsp, append(nvrBody, '\n', 0x00))
	dev, err := ParseDiscoverReply(pkt, "")
	if err != nil {
		t.Fatalf("ParseDiscoverReply(NVR): %v", err)
	}
	if dev.IP != "192.168.1.93" || dev.Gateway != "192.168.1.1" || dev.Submask != "255.255.255.0" ||
		dev.TCPPort != 34567 || dev.HTTPPort != 80 || dev.MAC != "00:12:42:86:3f:f9" ||
		dev.HostName != "Dragon Billiards Club" || dev.SerialNo != "e7fdf3b5f6fc610ajuga" ||
		dev.DeviceType != 4 || dev.ChannelNum != 32 || dev.Version != "V4.03.R11.H778024R.12201.140000.0000000" {
		t.Fatalf("ParseDiscoverReply(NVR) mismatch: %+v", dev)
	}

	// IPC 1531 reply with zero HostIP falls back cleanly to UDP source IP.
	ipcBody := []byte(`{"NetWork.NetCommon":{"HostIP":"0x00000000","MAC":"00:12:43:87:2f:e5","DeviceType":0,"ChannelNum":1,"SerialNo":"88fdae56c511eb7awujd","HostName":"BAN 5"}}`)
	ipcPkt := encodeSofiaPacket(0, 0, MsgIPSearchRsp, ipcBody)
	ipcDev, err := ParseDiscoverReply(ipcPkt, "192.168.1.94")
	if err != nil {
		t.Fatalf("ParseDiscoverReply(IPC): %v", err)
	}
	if ipcDev.IP != "192.168.1.94" || ipcDev.TCPPort != DefaultSofiaPort || ipcDev.DeviceModel != "IPC" || ipcDev.SerialNo != "88fdae56c511eb7awujd" {
		t.Fatalf("ParseDiscoverReply(IPC) mismatch: %+v", ipcDev)
	}
}

func TestIPCCapabilitiesSnapshotModeAndSafeRestoreOverrides(t *testing.T) {
	ctx := context.Background()
	st := newMockNVRState()
	st.cameraAbility101 = false
	st.netAbility103 = true
	h, p, closeFn := startMockSofiaExtServer(t, st)
	defer closeFn()

	cl := NewWithTransport(h, p, testFixtureUser, testFixtureCred, 5*time.Second,
		NewSofiaTCPTransport(h, p, testFixtureUser, testFixtureCred, 5*time.Second))
	defer cl.Close()

	caps, err := cl.GetCapabilities(ctx)
	if err != nil {
		t.Fatalf("GetCapabilities(IPC): %v", err)
	}
	if !caps.SupportIntellDoubleLight || !caps.HasWDR || caps.CameraAbility == nil || caps.DeviceDesc == nil || caps.NetAbility != nil {
		t.Fatalf("IPC capabilities mismatch: %+v", caps)
	}

	if err := cl.SetStorageWorkMode(ctx, 0, 1, "Snapshot"); err != nil {
		t.Fatalf("SetStorageWorkMode(Snapshot): %v", err)
	}
	st.mu.Lock()
	sop := st.lastStorageOP
	st.mu.Unlock()
	if stringFieldAny(sop, "Type") != "SnapShot" || intFieldAny(sop, "PartNo") != 1 {
		t.Fatalf("Snapshot workMode wire = %+v", sop)
	}
	if storageWorkModeFromDriverType(3) != "Snapshot" || storageWorkModeFromDriverType(0) != "ReadWrite" {
		t.Fatalf("storageWorkModeFromDriverType mapping mismatch")
	}

	preserved, err := cl.RestoreConfigSafe(ctx, "General", "Record")
	if err != nil {
		t.Fatalf("RestoreConfigSafe(extra): %v", err)
	}
	for _, want := range []string{"Account", "General", "NetCommon", "NetServer", "Record"} {
		if !slices.Contains(preserved, want) {
			t.Fatalf("RestoreConfigSafe preserved=%v missing %q", preserved, want)
		}
	}
	st.mu.Lock()
	defOpts := st.lastDefaultOpts
	st.mu.Unlock()
	if boolFieldAny(defOpts, "General") || boolFieldAny(defOpts, "Record") || boolFieldAny(defOpts, "NetCommon") || boolFieldAny(defOpts, "NetServer") {
		t.Fatalf("OPDefaultConfig override opts = %+v", defOpts)
	}
}
