package uniview

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
)

// fakeUniviewServer emulates both a Standalone Uniview IPC (ch=0) and a Uniview
// NVR (ch=1..N) over LAPI V1.0 with configurable Digest algorithm (MD5/SHA-256).
type fakeUniviewServer struct {
	mu               sync.Mutex
	isNVR            bool
	model            string
	alg              string
	realm            string
	nonce            string
	triGuard         bool
	fallbackRecPath  bool
	factoryModes     []int
	lastPTZ          map[string]int
	lastEZCloudPut   map[string]any
	streams          map[int][]map[string]any
	osd              map[int]map[string]any
	presets          map[int][]map[string]any
	users            []map[string]any
	channels         []map[string]any
	containers       []map[string]any
	formattedID      int
	reboots          int
	stream0Snap404   bool
	b64Snapshot      bool
	diagFallbackStat bool
}

func newFakeUniviewServer(isNVR bool, alg string) *fakeUniviewServer {
	model := "IPC2124LE-ADF28KM-G"
	if isNVR {
		model = "NVR302-16S2"
	}
	s := &fakeUniviewServer{
		isNVR:    isNVR,
		model:    model,
		alg:      alg,
		realm:    "UNV-LAPI",
		nonce:    "unvnonce42",
		triGuard: true,
		streams:  map[int][]map[string]any{},
		osd:      map[int]map[string]any{},
		presets:  map[int][]map[string]any{},
		users: []map[string]any{
			{"ID": 1, "Name": "admin", "Level": 0, "Enabled": true, "Memo": "root"},
			{"ID": 2, "Name": "operator", "Level": 1, "Enabled": true, "Memo": "ops"},
		},
		containers: []map[string]any{
			{
				"ID": 1, "Name": "HDD1", "Type": 0, "Status": "Normal", "Property": 0,
				"GroupID": 1, "UsageType": 0, "TotalCapacityMB": 4096000, "FreeCapacityMB": 1024000,
				"Model": "WD40PURZ", "SerialNumber": "WD-SN001", "FirmwareVersion": "80.00A80",
			},
		},
	}
	chIDs := []int{0}
	if isNVR {
		chIDs = []int{1, 2}
		s.channels = []map[string]any{
			{"ID": 1, "Name": "Front Gate", "Address": "192.168.1.51", "Port": 80, "HTTPPort": 80, "RTSPPort": 554, "Protocol": "UNIVIEW", "Vendor": "Uniview", "DeviceModel": "IPC2124", "Username": "admin", "Enabled": true, "PoE": true, "Status": "Online", "BitRate": 4096},
			{"ID": 2, "Name": "Back Yard", "Address": "192.168.1.52", "Port": 80, "HTTPPort": 80, "RTSPPort": 554, "Protocol": "UNIVIEW", "Vendor": "Uniview", "DeviceModel": "IPC3614", "Username": "admin", "Enabled": true, "PoE": false, "Status": "Offline", "BitRate": 2048},
		}
	}
	for _, ch := range chIDs {
		s.streams[ch] = []map[string]any{
			{
				"ID": 0, "StreamType": 1, "Enabled": true, "EncodeFormat": 2, "EncodeProfile": "Main",
				"Resolution": "2560x1440", "FrameRate": 25, "BitRate": 4096, "BitRateType": 0,
				"IFrameInterval": 50, "UCode": 2,
			},
			{
				"ID": 1, "StreamType": 2, "Enabled": true, "EncodeFormat": "H.264", "EncodeProfile": "High",
				"Resolution": map[string]any{"Width": 704, "Height": 576}, "FrameRate": 15, "BitRate": 512, "BitRateType": 1,
				"IFrameInterval": 30, "UCode": 0,
			},
		}
		s.osd[ch] = map[string]any{
			"DateFormat": "YYYY-MM-DD",
			"TimeFormat": "24H",
			"ShowWeek":   true,
			"FontSize":   24,
			"ContentList": []map[string]any{
				{"ID": 0, "Type": "DateTime", "Enabled": true, "X": 500, "Y": 500},
				{"ID": 1, "Type": "ChannelName", "Enabled": true, "Text": fmt.Sprintf("Cam-%d", ch), "X": 500, "Y": 9000},
				{"ID": 2, "Type": "Custom", "Enabled": true, "Text": "Line 1", "X": 200, "Y": 1200},
			},
		}
		s.presets[ch] = []map[string]any{
			{"ID": 1, "Name": "Home", "Pan": 10.5, "Tilt": 5.0, "Zoom": 1.0, "Enabled": true},
			{"ID": 2, "Name": "Gate", "Pan": 120.0, "Tilt": -10.0, "Zoom": 2.5, "Enabled": true},
		}
	}
	return s
}

func writeLAPI(w http.ResponseWriter, code int, msg string, data any) {
	w.Header().Set("Content-Type", "application/json")
	resp := map[string]any{
		"Response": map[string]any{
			"ResponseCode":   code,
			"ResponseString": msg,
			"StatusCode":     code,
			"StatusString":   msg,
			"Data":           data,
		},
	}
	_ = json.NewEncoder(w).Encode(resp)
}

func (f *fakeUniviewServer) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		if !verifyDigestHeader(auth, r.Method, r.URL.RequestURI(), testFixtureUser, testFixtureCred, f.nonce, f.realm, f.alg) {
			w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Digest realm="%s", nonce="%s", algorithm=%s, qop="auth"`, f.realm, f.nonce, f.alg))
			w.WriteHeader(http.StatusUnauthorized)
			writeLAPI(w, 401, "Unauthorized", nil)
			return
		}

		f.mu.Lock()
		defer f.mu.Unlock()

		p := r.URL.Path
		switch {
		case p == "/LAPI/V1.0/System/DeviceBasicInfo":
			writeLAPI(w, 0, "Succeed", map[string]any{
				"Manufacturer":    "Uniview",
				"DeviceModel":     f.model,
				"DeviceName":      "Lab-" + f.model,
				"SerialNumber":    "210235UNV0001",
				"FirmwareVersion": "IPC_Q1212-B0018P01",
				"HardwareVersion": "HW-V2",
				"MAC":             "48:EA:63:11:22:33",
			})
			return

		case p == "/LAPI/V1.0/System/Capabilities":
			writeLAPI(w, 0, "Succeed", map[string]any{
				"MaxChannels":     16,
				"PTZ":             true,
				"MaxPresets":      255,
				"WiFi":            !f.isNVR,
				"Audio":           true,
				"WDR":             true,
				"HLC":             true,
				"SmartIR":         true,
				"PrivacyMask":     true,
				"UMD":             true,
				"SMART":           true,
				"Deterrence":      f.triGuard,
				"AutoTracking":    true,
				"EZCloud":         true,
			})
			return

		case p == "/LAPI/V1.0/System/DiagnoseInfo":
			if f.diagFallbackStat {
				w.WriteHeader(http.StatusNotFound)
				writeLAPI(w, 404, "Not Exist", nil)
				return
			}
			writeLAPI(w, 0, "Succeed", map[string]any{
				"CPUUsage":      37,
				"MemoryTotalKB": 1048576,
				"MemoryFreeKB":  524288,
				"UptimeSeconds": 86400,
			})
			return

		case p == "/LAPI/V1.0/System/Status":
			writeLAPI(w, 0, "Succeed", map[string]any{
				"CPUUsage":      22,
				"MemoryTotalMB": 512,
				"MemoryFreeMB":  256,
				"UptimeSeconds": 43200,
			})
			return

		case p == "/LAPI/V1.0/System/Reboot":
			f.reboots++
			writeLAPI(w, 0, "Succeed", nil)
			return

		case p == "/LAPI/V1.0/System/FactoryDefault":
			var body struct {
				Mode int `json:"Mode"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			f.factoryModes = append(f.factoryModes, body.Mode)
			writeLAPI(w, 0, "Succeed", nil)
			return

		case p == "/LAPI/V1.0/System/Config/Export":
			w.Header().Set("Content-Disposition", `attachment; filename="unv-backup.json"`)
			writeLAPI(w, 0, "Succeed", map[string]any{
				"Network": map[string]any{"IP": "192.168.1.50"},
				"Media":   map[string]any{"Streams": 2},
			})
			return

		case p == "/LAPI/V1.0/System/Security/Users":
			if r.Method == http.MethodGet {
				writeLAPI(w, 0, "Succeed", map[string]any{"Num": len(f.users), "UserList": f.users})
				return
			}
			if r.Method == http.MethodPost {
				var u map[string]any
				_ = json.NewDecoder(r.Body).Decode(&u)
				u["ID"] = len(f.users) + 1
				delete(u, "Password")
				f.users = append(f.users, u)
				writeLAPI(w, 0, "Succeed", nil)
				return
			}

		case strings.HasPrefix(p, "/LAPI/V1.0/System/Security/Users/"):
			if r.Method == http.MethodPut || r.Method == http.MethodDelete {
				writeLAPI(w, 0, "Succeed", nil)
				return
			}

		case p == "/LAPI/V1.0/System/Log/Query":
			writeLAPI(w, 0, "Succeed", map[string]any{
				"Total": 1,
				"LogList": []map[string]any{
					{"ID": 10, "Time": "2026-12-07 10:00:00", "MainType": "Operation", "SubType": "Login", "User": "admin", "RemoteIP": "192.168.1.10", "Detail": "LAPI login"},
				},
			})
			return

		case p == "/LAPI/V1.0/Network/EZCloud":
			if r.Method == http.MethodGet {
				writeLAPI(w, 0, "Succeed", map[string]any{
					"Enabled":       true,
					"Online":        true,
					"Status":        1,
					"ServerAddress": "en.ezcloud.uniview.com",
					"Bound":         true,
					"RegisterCode":  "fixture-bind-secret-never-echo",
				})
				return
			}
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			f.lastEZCloudPut = body
			writeLAPI(w, 0, "Succeed", nil)
			return

		case p == "/LAPI/V1.0/Storage/Containers/DetailInfos":
			if r.Method == http.MethodGet {
				writeLAPI(w, 0, "Succeed", map[string]any{
					"Num":               len(f.containers),
					"Overwrite":         true,
					"ContainerInfoList": f.containers,
				})
				return
			}
			writeLAPI(w, 0, "Succeed", nil)
			return

		case strings.HasPrefix(p, "/LAPI/V1.0/Storage/Containers/") && strings.HasSuffix(p, "/Format"):
			idStr := strings.TrimSuffix(strings.TrimPrefix(p, "/LAPI/V1.0/Storage/Containers/"), "/Format")
			f.formattedID, _ = strconv.Atoi(idStr)
			writeLAPI(w, 0, "Succeed", nil)
			return

		case p == "/LAPI/V1.0/Storage/SMART":
			writeLAPI(w, 0, "Succeed", map[string]any{
				"SMARTList": []map[string]any{
					{
						"ID": 1, "Name": "HDD1", "Model": "WD40PURZ", "Serial": "WD-SN001", "Firmware": "80.00A80",
						"TemperatureC": 41, "PowerOnHours": 4200, "ReallocatedSectors": 0, "PendingSectors": 0,
						"UncorrectableSectors": 0, "CRCErrors": 0,
						"Attributes": []map[string]any{
							{"ID": 194, "Name": "Temperature", "Value": 109, "Worst": 95, "Threshold": 0, "Raw": 41},
						},
					},
					{
						"ID": 2, "Name": "HDD2", "Model": "ST4000VX007", "TemperatureC": 57, "PowerOnHours": 18000,
						"ReallocatedSectors": 4,
					},
					{
						"ID": 3, "Name": "HDD3", "Model": "ST4000VX007", "TemperatureC": 63, "UncorrectableSectors": 2,
					},
				},
			})
			return

		case p == "/LAPI/V1.0/Channels/System/ChannelDetailInfos":
			if !f.isNVR {
				w.WriteHeader(http.StatusNotFound)
				writeLAPI(w, 404, "Not Support", nil)
				return
			}
			if r.Method == http.MethodGet {
				writeLAPI(w, 0, "Succeed", map[string]any{"Num": len(f.channels), "DetailInfos": f.channels})
				return
			}
			if r.Method == http.MethodPost {
				var item map[string]any
				_ = json.NewDecoder(r.Body).Decode(&item)
				delete(item, "Password")
				f.channels = append(f.channels, item)
				writeLAPI(w, 0, "Succeed", nil)
				return
			}

		case strings.HasPrefix(p, "/LAPI/V1.0/Channels/System/ChannelDetailInfos/"):
			writeLAPI(w, 0, "Succeed", nil)
			return

		case p == "/LAPI/V1.0/Channels/System/SearchDevices":
			writeLAPI(w, 0, "Succeed", map[string]any{
				"DeviceList": []map[string]any{
					{"IP": "192.168.1.77", "Port": 80, "HTTPPort": 80, "RTSPPort": 554, "Vendor": "Uniview", "DeviceModel": "IPC2124", "MAC": "48:EA:63:AA:BB:CC", "SerialNumber": "SN-77", "Protocol": "UNIVIEW", "Initialized": true},
				},
			})
			return
		}

		// Channel-scoped endpoints: /LAPI/V1.0/Channels/<ch>/...
		if strings.HasPrefix(p, "/LAPI/V1.0/Channels/") {
			rest := strings.TrimPrefix(p, "/LAPI/V1.0/Channels/")
			slash := strings.IndexByte(rest, '/')
			if slash <= 0 {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			chID, err := strconv.Atoi(rest[:slash])
			if err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			suffix := rest[slash:]
			// Enforce IPC=0 vs NVR=1..N strictly!
			if !f.isNVR && chID != 0 {
				w.WriteHeader(http.StatusNotFound)
				writeLAPI(w, 404, "Not Exist", nil)
				return
			}
			if f.isNVR && chID < 1 {
				w.WriteHeader(http.StatusNotFound)
				writeLAPI(w, 404, "Not Exist", nil)
				return
			}

			switch {
			case suffix == "/Media/Video/Streams/DetailInfos":
				if r.Method == http.MethodGet {
					writeLAPI(w, 0, "Succeed", map[string]any{
						"Num":                 len(f.streams[chID]),
						"VideoStreamInfoList": f.streams[chID],
					})
					return
				}
				var body struct {
					VideoStreamInfoList []map[string]any `json:"VideoStreamInfoList"`
				}
				_ = json.NewDecoder(r.Body).Decode(&body)
				f.streams[chID] = body.VideoStreamInfoList
				writeLAPI(w, 0, "Succeed", nil)
				return

			case suffix == "/Media/Video/Streams/Capability":
				writeLAPI(w, 0, "Succeed", map[string]any{
					"SupportsUCode": true,
					"StreamCapList": []map[string]any{
						{
							"ID":               0,
							"EncodeFormatList": []any{0, 2},
							"ResolutionList":   []string{"2560x1440", "1920x1080"},
							"MaxFrameRate":     25,
							"MinBitRate":       256,
							"MaxBitRate":       8192,
							"UCodeList":        []int{0, 1, 2},
						},
					},
				})
				return

			case suffix == "/Media/Video/Streams/0/Snapshot":
				if f.stream0Snap404 {
					w.WriteHeader(http.StatusNotFound)
					writeLAPI(w, 404, "Not Support", nil)
					return
				}
				jpg := []byte{0xff, 0xd8, 0xff, 0xe0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00, 0xff, 0xd9}
				if f.b64Snapshot {
					writeLAPI(w, 0, "Succeed", map[string]any{"Picture": base64.StdEncoding.EncodeToString(jpg)})
					return
				}
				w.Header().Set("Content-Type", "image/jpeg")
				_, _ = w.Write(jpg)
				return

			case suffix == "/Media/Video/Streams/1/Snapshot":
				w.Header().Set("Content-Type", "image/jpeg")
				_, _ = w.Write([]byte{0xff, 0xd8, 0xff, 0xe0, 0x01, 0x02, 0xff, 0xd9})
				return

			case suffix == "/Media/OSD":
				if r.Method == http.MethodGet {
					writeLAPI(w, 0, "Succeed", f.osd[chID])
					return
				}
				var body map[string]any
				_ = json.NewDecoder(r.Body).Decode(&body)
				f.osd[chID] = body
				writeLAPI(w, 0, "Succeed", nil)
				return

			case suffix == "/Record/Schedule":
				if f.fallbackRecPath {
					w.WriteHeader(http.StatusNotFound)
					writeLAPI(w, 404, "Not Exist", nil)
					return
				}
				writeLAPI(w, 0, "Succeed", map[string]any{
					"Enabled":       true,
					"RecycleRecord": true,
					"DayList": []map[string]any{
						{"Day": 0, "TimeList": []map[string]any{{"BeginTime": "00:00:00", "EndTime": "24:00:00", "RecordType": 0}}},
					},
				})
				return

			case suffix == "/Storage/Schedule/Record":
				writeLAPI(w, 0, "Succeed", map[string]any{
					"Enabled":       true,
					"RecycleRecord": true,
					"DayList": []map[string]any{
						{"Day": 0, "TimeList": []map[string]any{{"BeginTime": "00:00:00", "EndTime": "24:00:00", "RecordType": 1}}},
					},
				})
				return

			case suffix == "/Record/Query":
				writeLAPI(w, 0, "Succeed", map[string]any{
					"Num": 1,
					"RecordList": []map[string]any{
						{"BeginTime": 1700000000, "EndTime": 1700003600, "RecordType": "Schedule", "StreamType": 0, "FileSize": 104857600, "FilePath": "/rec/001.mp4"},
					},
				})
				return

			case suffix == "/PTZ/PTZCtrl":
				var body map[string]int
				_ = json.NewDecoder(r.Body).Decode(&body)
				f.lastPTZ = body
				writeLAPI(w, 0, "Succeed", nil)
				return

			case suffix == "/PTZ/Presets":
				writeLAPI(w, 0, "Succeed", map[string]any{"Num": len(f.presets[chID]), "PresetList": f.presets[chID]})
				return

			case strings.HasPrefix(suffix, "/PTZ/Presets/"):
				writeLAPI(w, 0, "Succeed", nil)
				return

			case suffix == "/Alarm/WhiteLight":
				if !f.triGuard {
					w.WriteHeader(http.StatusNotFound)
					writeLAPI(w, 404, "Not Support", nil)
					return
				}
				writeLAPI(w, 0, "Succeed", map[string]any{"Enabled": true, "LightOn": true})
				return

			case suffix == "/Alarm/SoundLightAlarm":
				if !f.triGuard {
					w.WriteHeader(http.StatusNotFound)
					writeLAPI(w, 404, "Not Support", nil)
					return
				}
				writeLAPI(w, 0, "Succeed", map[string]any{"Enabled": true, "SoundEnabled": false, "LightEnabled": true})
				return
			}
		}

		w.WriteHeader(http.StatusNotFound)
		writeLAPI(w, 404, "Not Exist", nil)
	})
}

func startFakeClient(t *testing.T, f *fakeUniviewServer) (*Client, func()) {
	t.Helper()
	srv := httptest.NewServer(f.handler())
	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())
	cl := New(u.Hostname(), port, testFixtureUser, testFixtureCred, 5*time.Second)
	return cl, func() {
		_ = cl.Close()
		srv.Close()
	}
}

func TestClient_IPCCh0_And_NVRCh1ToN_AutoDetect(t *testing.T) {
	ctx := context.Background()

	// 1. Standalone IPC (ch=0, MD5 Digest).
	ipcFake := newFakeUniviewServer(false, "MD5")
	ipcCl, ipcClose := startFakeClient(t, ipcFake)
	defer ipcClose()

	if base := ipcCl.ResolveChannelBase(ctx); base != 0 {
		t.Fatalf("IPC chBase=%d, want 0", base)
	}
	streams, err := ipcCl.ProbeAll(ctx)
	if err != nil {
		t.Fatalf("IPC ProbeAll: %v", err)
	}
	if len(streams) != 2 || streams[0].Compression != "H.265" || streams[0].Width != 2560 || !streams[0].SmartCodec || streams[0].UCode != 2 {
		t.Fatalf("unexpected IPC main stream: %+v", streams)
	}
	if streams[1].Compression != "H.264" || streams[1].Width != 704 || streams[1].BitRateControl != "VBR" {
		t.Fatalf("unexpected IPC sub stream: %+v", streams[1])
	}

	// 2. NVR (ch=1..N, SHA-256 Digest).
	nvrFake := newFakeUniviewServer(true, "SHA-256")
	nvrCl, nvrClose := startFakeClient(t, nvrFake)
	defer nvrClose()

	if base := nvrCl.ResolveChannelBase(ctx); base != 1 {
		t.Fatalf("NVR chBase=%d, want 1", base)
	}
	nvrStreams, err := nvrCl.ProbeAll(ctx)
	if err != nil {
		t.Fatalf("NVR ProbeAll: %v", err)
	}
	if len(nvrStreams) != 4 || nvrStreams[0].Channel != 1 || nvrStreams[2].Channel != 2 {
		t.Fatalf("unexpected NVR streams: %+v", nvrStreams)
	}

	// 3. One-shot 0 -> 1 fallback when DeviceModel has no "NVR" prefix and ChannelDetailInfos is 404.
	var fbHitCh1 bool
	fbSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/LAPI/V1.0/System/DeviceBasicInfo":
			writeLAPI(w, 0, "Succeed", map[string]any{"DeviceModel": "CUSTOM-OEM-BOX"})
		case "/LAPI/V1.0/Channels/System/ChannelDetailInfos":
			w.WriteHeader(http.StatusNotFound)
			writeLAPI(w, 404, "Not Exist", nil)
		case "/LAPI/V1.0/Channels/0/Media/Video/Streams/DetailInfos":
			w.WriteHeader(http.StatusNotFound)
			writeLAPI(w, 404, "Not Exist", nil)
		case "/LAPI/V1.0/Channels/1/Media/Video/Streams/DetailInfos":
			fbHitCh1 = true
			writeLAPI(w, 0, "Succeed", map[string]any{
				"VideoStreamInfoList": []map[string]any{{"ID": 0, "EncodeFormat": 2, "Resolution": "1920x1080", "FrameRate": 20}},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer fbSrv.Close()
	fu, _ := url.Parse(fbSrv.URL)
	fport, _ := strconv.Atoi(fu.Port())
	fbCl := New(fu.Hostname(), fport, "", "", 5*time.Second)
	defer fbCl.Close()

	gotStreams, err := fbCl.GetVideoStreams(ctx, 0)
	if err != nil {
		t.Fatalf("0->1 fallback GetVideoStreams: %v", err)
	}
	if !fbHitCh1 || fbCl.ChannelBase() != 1 || len(gotStreams) != 1 {
		t.Fatalf("expected 0->1 fallback and cached chBase=1, hit=%v base=%d streams=%+v", fbHitCh1, fbCl.ChannelBase(), gotStreams)
	}
}

func TestClient_ErrorMappingMatrix(t *testing.T) {
	cases := []struct {
		name     string
		httpCode int
		lapiCode int
		msg      string
		want     error
	}{
		{"http 401", 401, 401, "Unauthorized", ErrAuthFailed},
		{"http 403", 403, 403, "Forbidden", ErrAuthorityDenied},
		{"lapi 1020", 200, 1020, "No Permission", ErrAuthorityDenied},
		{"http 404", 404, 404, "Not Exist", ErrUnsupported},
		{"http 405", 405, 405, "Method Not Allowed", ErrUnsupported},
		{"http 501", 501, 501, "Not Support", ErrUnsupported},
		{"lapi 1003", 200, 1003, "Not Support", ErrUnsupported},
		{"http 400", 400, 400, "Invalid Param", ErrInvalidParam},
		{"lapi 1002", 200, 1002, "Param Error", ErrInvalidParam},
		{"lapi 1004", 200, 1004, "Illegal Param", ErrInvalidParam},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.httpCode)
				writeLAPI(w, tc.lapiCode, tc.msg, nil)
			}))
			defer srv.Close()
			u, _ := url.Parse(srv.URL)
			port, _ := strconv.Atoi(u.Port())
			cl := New(u.Hostname(), port, "", "", 5*time.Second)
			defer cl.Close()

			_, err := cl.GetDeviceBasicInfo(context.Background())
			if !errors.Is(err, tc.want) {
				t.Fatalf("err=%v, want %v", err, tc.want)
			}
		})
	}
}

func TestClient_SafetyInvariants_And_Subsystems(t *testing.T) {
	ctx := context.Background()
	f := newFakeUniviewServer(true, "SHA-256")
	cl, cleanup := startFakeClient(t, f)
	defer cleanup()

	// 1. FactoryDefaultSafe MUST emit {"Mode": 1}, NEVER Mode:0!
	if err := cl.FactoryDefaultSafe(ctx); err != nil {
		t.Fatalf("FactoryDefaultSafe: %v", err)
	}
	if len(f.factoryModes) != 1 || f.factoryModes[0] != 1 {
		t.Fatalf("FactoryDefault sent modes=%v, MUST be [1]", f.factoryModes)
	}

	// 2. EZCloud NEVER echoes raw RegisterCode.
	ez, err := cl.GetEZCloud(ctx)
	if err != nil {
		t.Fatalf("GetEZCloud: %v", err)
	}
	if !ez.Enabled || !ez.Online || !ez.HasRegisterCode {
		t.Fatalf("unexpected EZCloud: %+v", ez)
	}
	ezJSON, _ := json.Marshal(ez)
	if strings.Contains(string(ezJSON), "fixture-bind-secret") {
		t.Fatalf("EZCloud leaked register code: %s", string(ezJSON))
	}

	// 3. ConfigBackup exports metadata ONLY (SHA256 + SizeBytes + Sections).
	bk, err := cl.ExportConfigBackup(ctx)
	if err != nil {
		t.Fatalf("ExportConfigBackup: %v", err)
	}
	if bk.SizeBytes <= 0 || len(bk.SHA256) != 64 || bk.FileName != "unv-backup.json" {
		t.Fatalf("unexpected backup meta: %+v", bk)
	}

	// 4. SMART classifications: healthy (41C), warning (57C + 4 reallocated), critical (63C + 2 uncorrectable).
	disks, err := cl.GetStorageSMART(ctx)
	if err != nil {
		t.Fatalf("GetStorageSMART: %v", err)
	}
	if len(disks) != 3 {
		t.Fatalf("expected 3 SMART disks, got %d", len(disks))
	}
	if disks[0].Health != dahua.HDDHealthHealthy || disks[1].Health != dahua.HDDHealthWarning || disks[2].Health != dahua.HDDHealthCritical {
		t.Fatalf("unexpected SMART healths: %q, %q, %q", disks[0].Health, disks[1].Health, disks[2].Health)
	}

	// 5. Snapshot raw JPEG + stream 0->1 fallback + base64 JSON snapshot.
	jpg, err := cl.Snapshot(ctx, 0, 0)
	if err != nil || len(jpg) < 4 || jpg[0] != 0xff || jpg[1] != 0xd8 {
		t.Fatalf("Snapshot raw failed: len=%d err=%v", len(jpg), err)
	}
	f.mu.Lock()
	f.b64Snapshot = true
	f.mu.Unlock()
	jpgB64, err := cl.Snapshot(ctx, 0, 0)
	if err != nil || len(jpgB64) < 4 || jpgB64[0] != 0xff || jpgB64[1] != 0xd8 {
		t.Fatalf("Snapshot base64 failed: len=%d err=%v", len(jpgB64), err)
	}
	f.mu.Lock()
	f.b64Snapshot = false
	f.stream0Snap404 = true
	f.mu.Unlock()
	jpgFb, err := cl.Snapshot(ctx, 0, 0)
	if err != nil || len(jpgFb) < 4 || jpgFb[0] != 0xff || jpgFb[1] != 0xd8 {
		t.Fatalf("Snapshot 0->1 fallback failed: len=%d err=%v", len(jpgFb), err)
	}

	// 6. Record/Schedule auto-fallback to /Storage/Schedule/Record.
	f.mu.Lock()
	f.fallbackRecPath = true
	f.mu.Unlock()
	sched, err := cl.GetRecordSchedule(ctx, 0)
	if err != nil || !sched.Enabled || len(sched.Days[0].Segments) != 1 || sched.Days[0].Segments[0].RecordType != 1 {
		t.Fatalf("RecordSchedule fallback failed: %+v err=%v", sched, err)
	}

	// 7. DiagnoseInfo fallback to /System/Status.
	f.mu.Lock()
	f.diagFallbackStat = true
	f.mu.Unlock()
	diag, err := cl.GetDiagnoseInfo(ctx)
	if err != nil || diag.CPUUsagePercent != 22 || diag.MemoryTotalMB != 512 {
		t.Fatalf("DiagnoseInfo fallback failed: %+v err=%v", diag, err)
	}

	// 8. PTZCtrl opcodes + Presets.
	if err := cl.PTZCtrl(ctx, 0, PTZCmdUp, 6, 6, 0); err != nil {
		t.Fatalf("PTZCtrl Up: %v", err)
	}
	if f.lastPTZ["PTZCmd"] != PTZCmdUp || f.lastPTZ["Para1"] != 6 {
		t.Fatalf("unexpected PTZ payload: %+v", f.lastPTZ)
	}
	presets, err := cl.GetPTZPresets(ctx, 0)
	if err != nil || len(presets) != 2 || presets[1].Name != "Gate" {
		t.Fatalf("GetPTZPresets: %+v err=%v", presets, err)
	}

	// 9. Record/Query.
	recs, err := cl.FindRecordings(ctx, 0, time.Unix(1700000000, 0), time.Unix(1700007200, 0))
	if err != nil || len(recs) != 1 || recs[0].Duration != 3600 {
		t.Fatalf("FindRecordings: %+v err=%v", recs, err)
	}

	// 10. Format storage by name.
	if err := cl.FormatStorage(ctx, "HDD1"); err != nil || f.formattedID != 1 {
		t.Fatalf("FormatStorage: err=%v id=%d", err, f.formattedID)
	}
}

func TestClient_TLSAutoHTTPS(t *testing.T) {
	f := newFakeUniviewServer(false, "SHA-256")
	tlsSrv := httptest.NewTLSServer(f.handler())
	defer tlsSrv.Close()

	u, _ := url.Parse(tlsSrv.URL)
	port, _ := strconv.Atoi(u.Port())
	cl := New(u.Hostname(), port, testFixtureUser, testFixtureCred, 5*time.Second)
	cl.SetUseHTTPS(true)
	defer cl.Close()

	sn, err := cl.GetSerialNumber(context.Background())
	if err != nil || sn != "210235UNV0001" {
		t.Fatalf("TLS GetSerialNumber: sn=%q err=%v", sn, err)
	}
}

func TestDiscovery_ProbeLAPIHTTP_And_RTSPHelpers(t *testing.T) {
	ctx := context.Background()

	// 1. ProbeLAPIHTTP on 401 Uniview Digest server.
	unvSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/LAPI/V1.0/System/DeviceBasicInfo" {
			w.Header().Set("WWW-Authenticate", `Digest realm="UNV-IPC", nonce="12345", algorithm=SHA-256, qop="auth"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`<html><title>Uniview IPC</title></html>`))
	}))
	defer unvSrv.Close()
	uu, _ := url.Parse(unvSrv.URL)
	uport, _ := strconv.Atoi(uu.Port())
	info, err := ProbeLAPIHTTP(ctx, uu.Hostname(), uport, 3*time.Second)
	if err != nil || !info.IsUniview || !info.AuthRequired || info.AuthAlgorithm != "SHA-256" {
		t.Fatalf("ProbeLAPIHTTP uniview: %+v err=%v", info, err)
	}

	// 2. ProbeLAPIHTTP rejects Hikvision Digest realm.
	hikSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("WWW-Authenticate", `Digest realm="Hikvision DS-2CD2143", nonce="999", qop="auth"`)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer hikSrv.Close()
	hu, _ := url.Parse(hikSrv.URL)
	hport, _ := strconv.Atoi(hu.Port())
	hikInfo, err := ProbeLAPIHTTP(ctx, hu.Hostname(), hport, 3*time.Second)
	if err != nil || hikInfo.IsUniview {
		t.Fatalf("ProbeLAPIHTTP should reject Hikvision, got %+v err=%v", hikInfo, err)
	}

	// 3. RTSP live/playback path builders & parsers.
	if got := BuildRTSPLivePath(false, 1, 0); got != "/media/video1" {
		t.Fatalf("IPC main path = %q", got)
	}
	if got := BuildRTSPLivePath(false, 1, 1); got != "/media/video2" {
		t.Fatalf("IPC sub path = %q", got)
	}
	if got := BuildRTSPLivePath(true, 4, 0); got != "/unicast/c4/s0/live" {
		t.Fatalf("NVR ch4 main path = %q", got)
	}
	if got := BuildRTSPLivePath(true, 4, 1); got != "/unicast/c4/s1/live" {
		t.Fatalf("NVR ch4 sub path = %q", got)
	}
	replay := BuildRTSPPlaybackURL("192.168.1.50", 554, "admin", "fix@123", 3, time.Unix(1700000000, 0), time.Unix(1700000600, 0))
	if !strings.Contains(replay, "/c3/b1700000000/e1700000600/replay") || !strings.Contains(replay, "admin:fix%40123@192.168.1.50:554") {
		t.Fatalf("unexpected replay URL: %q", replay)
	}

	for _, p := range []string{"/media/video1", "/media/video2", "/unicast/c8/s0/live", "/c2/b1700000000/e1700003600/replay"} {
		if !IsUniviewRTSPPath(p) {
			t.Fatalf("expected IsUniviewRTSPPath(%q)=true", p)
		}
	}
	if IsUniviewRTSPPath("/cam/realmonitor?channel=1&subtype=0") {
		t.Fatal("Dahua path falsely detected as Uniview")
	}
	if ch, ok := ParseChannelFromRTSP("rtsp://192.168.1.50:554/unicast/c12/s1/live", ""); !ok || ch != 12 {
		t.Fatalf("ParseChannelFromRTSP NVR = (%d,%v), want (12,true)", ch, ok)
	}
	if ch, ok := ParseChannelFromRTSP("", "/media/video1"); !ok || ch != 1 {
		t.Fatalf("ParseChannelFromRTSP IPC = (%d,%v), want (1,true)", ch, ok)
	}
}
