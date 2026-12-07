package camera

import (
	"context"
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

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/uniview"
)

const (
	unvTestUser        = "admin"
	unvTestCred        = "unv-fixture-auth-01"
	unvTestNextCred    = "unv-fixture-auth-02"
	unvTestBindFixture = "unv-fixture-bind-999"
)

// mockUniviewDevice simulates a full-featured Uniview LAPI V1.0 IPC (ch=0) or
// NVR (ch=1..N) covering every endpoint consumed by all 35 camera interfaces.
type mockUniviewDevice struct {
	mu           sync.Mutex
	isNVR        bool
	triGuard     bool
	wifiSupport  bool
	factoryModes []int
	lastPTZCmd   int
	lastPTZPara1 int
	streams      map[int][]map[string]any
	audioStream  map[string]any
	audioInput   map[string]any
	audioOutput  map[string]any
	imgEnhance   map[string]any
	imgExposure  map[string]any
	imgWB        map[string]any
	imgIRCut     map[string]any
	imgRot       map[string]any
	imgWDR       map[string]any
	osd          map[string]any
	privacyMask  map[string]any
	motion       map[string]any
	umd          map[string]any
	exceptions   []map[string]any
	netIfaces    []map[string]any
	ports        map[string]any
	upnp         map[string]any
	ezcloud      map[string]any
	ipFilter     map[string]any
	secAccess    map[string]any
	wifi         map[string]any
	sysTime      map[string]any
	ntp          map[string]any
	dst          map[string]any
	autoMaint    map[string]any
	recSched     map[string]any
	containers   []map[string]any
	channels     []map[string]any
	users        []map[string]any
	deterLight   bool
	deterSpeaker bool
	autoTrack    bool
	reboots      int
}

func newMockUniviewDevice(isNVR bool) *mockUniviewDevice {
	chKey := 0
	if isNVR {
		chKey = 1
	}
	return &mockUniviewDevice{
		isNVR:       isNVR,
		triGuard:    !isNVR,
		wifiSupport: !isNVR,
		streams: map[int][]map[string]any{
			chKey: {
				{"ID": 0, "StreamType": 1, "Enabled": true, "EncodeFormat": 0, "EncodeProfile": "High", "Resolution": "1920x1080", "FrameRate": 20, "BitRate": 2048, "BitRateType": 0, "IFrameInterval": 40, "UCode": 0},
				{"ID": 1, "StreamType": 2, "Enabled": true, "EncodeFormat": 0, "Resolution": "704x576", "FrameRate": 15, "BitRate": 512, "BitRateType": 1, "IFrameInterval": 30, "UCode": 0},
			},
		},
		audioStream: map[string]any{"Enabled": true, "EncodeFormat": "G.711U", "SampleRate": 8000},
		audioInput:  map[string]any{"InputType": "Mic", "InputGain": 65, "NoiseSuppression": true},
		audioOutput: map[string]any{"OutputGain": 70},
		imgEnhance:  map[string]any{"Brightness": 128, "Contrast": 128, "Saturation": 128, "Sharpness": 120, "Hue": 128, "NoiseReduce2D": 40, "NoiseReduce3D": 50, "DefogEnabled": false, "DefogLevel": 0},
		imgExposure: map[string]any{"ExposureMode": "Auto", "Shutter": "1/25", "Gain": 30, "AntiFlicker": "50Hz", "BacklightMode": "Off", "BLCLevel": 0, "HLCLevel": 0},
		imgWB:       map[string]any{"Mode": "Auto", "RedGain": 128, "BlueGain": 128},
		imgIRCut:    map[string]any{"Mode": "Auto", "SmartIR": true, "SmartIRLevel": 50, "Sensitivity": 3},
		imgRot:      map[string]any{"Flip": false, "Mirror": false, "Rotation": 0},
		imgWDR:      map[string]any{"Enabled": true, "Mode": "On", "Level": 55},
		osd: map[string]any{
			"DateFormat": "YYYY-MM-DD", "TimeFormat": "24H", "ShowWeek": true, "FontSize": 24,
			"ContentList": []map[string]any{
				{"ID": 0, "Type": "DateTime", "Enabled": true, "X": 500, "Y": 500},
				{"ID": 1, "Type": "ChannelName", "Enabled": true, "Text": "Lobby", "X": 500, "Y": 9000},
				{"ID": 2, "Type": "Custom", "Enabled": true, "Text": "Overlay A", "X": 200, "Y": 1200},
			},
		},
		privacyMask: map[string]any{
			"Enabled": true, "MaxZones": 4,
			"MaskAreaList": []map[string]any{
				{"ID": 1, "Enabled": true, "X": 1000, "Y": 2000, "Width": 3000, "Height": 2500},
			},
		},
		motion: map[string]any{
			"Enabled": true, "Sensitivity": 60,
			"DetectGrid": []string{"1111111111111111111111", "0000000000000000000000"},
			"Plan":       map[string]any{"Enabled": true, "Schedule24x7": true},
			"Linkage":    map[string]any{"RecordTrigger": true, "NotifyCenter": true, "AudibleWarning": false, "MonitorWarning": true, "EmailWarning": false},
		},
		umd: map[string]any{
			"Enabled": true, "Sensitivity": 50, "HumanEnabled": true, "MotorVehicleEnabled": true, "NonMotorVehicleEnabled": false,
		},
		exceptions: []map[string]any{
			{"Type": "DiskFull", "Enabled": true, "MonitorWarning": true, "AudibleWarning": true, "NotifyCenter": true, "AlarmOut": false, "Email": true},
			{"Type": "NICBroken", "Enabled": true, "MonitorWarning": true, "AudibleWarning": false, "NotifyCenter": false, "AlarmOut": false, "Email": false},
		},
		netIfaces: []map[string]any{
			{"ID": "eth0", "Name": "eth0", "Enabled": true, "DHCPEnable": false, "IPAddress": "192.168.1.50", "SubnetMask": "255.255.255.0", "Gateway": "192.168.1.1", "DNS1": "8.8.8.8", "DNS2": "1.1.1.1", "MTU": 1500, "MAC": "48:EA:63:01:02:03"},
		},
		ports: map[string]any{"HTTP": 80, "HTTPS": 443, "RTSP": 554, "Server": 8000, "WebEnabled": true, "HTTPSEnabled": true, "RTSPEnabled": true},
		upnp: map[string]any{
			"Enabled": true, "Mode": 0, "InnerIP": "192.168.1.50", "OuterIP": "203.0.113.10",
			"PortList": []map[string]any{{"ServiceName": "HTTP", "Protocol": "TCP", "InnerPort": 80, "OuterPort": 8080, "Status": "Valid"}},
		},
		ezcloud: map[string]any{
			"Enabled": true, "Online": true, "Status": 1, "ServerAddress": "en.ezcloud.uniview.com", "Bound": true, "RegisterCode": unvTestBindFixture,
		},
		ipFilter:  map[string]any{"Enabled": true, "FilterType": "allow", "IPList": []string{"192.168.1.0/24"}},
		secAccess: map[string]any{"LoginLockEnabled": true, "MaxFailTimes": 5, "LockDuration": 1800, "TelnetEnabled": false, "SSHEnabled": false, "ONVIFEnabled": true, "WebAuthMode": 1, "RTSPAuthMode": 2, "StreamEncryptEnabled": false},
		wifi:      map[string]any{"Enabled": true, "Interface": "wlan0", "SSID": "Office-WiFi", "Encryption": "WPA2-PSK", "Connected": true, "IPAddress": "192.168.1.90", "SignalStrength": 82},
		sysTime:   map[string]any{"TimeZone": "UTC+07:00", "LocalTime": "2026-12-07 14:30:00", "TimeMode": 1},
		ntp:       map[string]any{"Enabled": true, "Address": "pool.ntp.org", "Port": 123, "Interval": 60},
		dst:       map[string]any{"Enabled": false, "Offset": 60},
		autoMaint: map[string]any{"Enabled": true, "Mode": 0, "DayOfWeek": 0, "Time": "03:30"},
		recSched: map[string]any{
			"Enabled": true, "AudioRec": true, "PreRecord": 1, "RecordDelay": 2, "StreamType": 0, "RecycleRecord": true,
			"DayList": []map[string]any{
				{"Day": 0, "TimeList": []map[string]any{{"BeginTime": "00:00:00", "EndTime": "24:00:00", "RecordType": 0}}},
				{"Day": 1, "TimeList": []map[string]any{{"BeginTime": "00:00:00", "EndTime": "24:00:00", "RecordType": 0}}},
				{"Day": 2, "TimeList": []map[string]any{{"BeginTime": "00:00:00", "EndTime": "24:00:00", "RecordType": 0}}},
				{"Day": 3, "TimeList": []map[string]any{{"BeginTime": "00:00:00", "EndTime": "24:00:00", "RecordType": 0}}},
				{"Day": 4, "TimeList": []map[string]any{{"BeginTime": "00:00:00", "EndTime": "24:00:00", "RecordType": 0}}},
				{"Day": 5, "TimeList": []map[string]any{{"BeginTime": "00:00:00", "EndTime": "24:00:00", "RecordType": 0}}},
				{"Day": 6, "TimeList": []map[string]any{{"BeginTime": "00:00:00", "EndTime": "24:00:00", "RecordType": 0}}},
			},
		},
		containers: []map[string]any{
			{"ID": 1, "Name": "HDD1", "Type": 0, "Status": "Normal", "Property": 0, "GroupID": 1, "TotalCapacityMB": 2048000, "FreeCapacityMB": 512000, "Model": "WD20PURZ", "SerialNumber": "WD-2001", "FirmwareVersion": "80.00A80"},
		},
		channels: []map[string]any{
			{"ID": 1, "Name": "Ch1 Gate", "Address": "192.168.1.61", "Port": 80, "HTTPPort": 80, "RTSPPort": 554, "Protocol": "UNIVIEW", "Vendor": "Uniview", "DeviceModel": "IPC2124", "Username": "admin", "Enabled": true, "PoE": true, "Status": "Online", "BitRate": 4096},
		},
		users: []map[string]any{
			{"ID": 1, "Name": "admin", "Level": 0, "Enabled": true},
			{"ID": 2, "Name": "viewer", "Level": 2, "Enabled": true},
		},
	}
}

func writeMockLAPI(w http.ResponseWriter, code int, msg string, data any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"Response": map[string]any{
			"ResponseCode":   code,
			"ResponseString": msg,
			"StatusCode":     code,
			"StatusString":   msg,
			"Data":           data,
		},
	})
}

func (m *mockUniviewDevice) serve() *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		defer m.mu.Unlock()
		p := r.URL.Path

		switch {
		case p == "/LAPI/V1.0/System/DeviceBasicInfo":
			model := "IPC2124LE-ADF28KM-G"
			if m.isNVR {
				model = "NVR302-16S2"
			}
			writeMockLAPI(w, 0, "Succeed", map[string]any{
				"Manufacturer": "Uniview", "DeviceModel": model, "DeviceName": "Unit-" + model,
				"SerialNumber": "UNV-SN-9000", "FirmwareVersion": "V3.20.01", "HardwareVersion": "ARM64", "MAC": "48:EA:63:01:02:03",
			})
			return
		case p == "/LAPI/V1.0/System/Capabilities":
			writeMockLAPI(w, 0, "Succeed", map[string]any{
				"MaxChannels": 16, "PTZ": true, "MaxPresets": 255, "WiFi": m.wifiSupport, "Audio": true,
				"WDR": true, "HLC": true, "SmartIR": true, "PrivacyMask": true, "UMD": true,
				"SMART": true, "Deterrence": m.triGuard, "AutoTracking": true, "EZCloud": true,
			})
			return
		case p == "/LAPI/V1.0/System/DiagnoseInfo":
			writeMockLAPI(w, 0, "Succeed", map[string]any{"CPUUsage": 28, "MemoryTotalMB": 1024, "MemoryFreeMB": 640, "UptimeSeconds": 7200})
			return
		case p == "/LAPI/V1.0/System/Time":
			if r.Method == http.MethodGet {
				writeMockLAPI(w, 0, "Succeed", m.sysTime)
				return
			}
			_ = json.NewDecoder(r.Body).Decode(&m.sysTime)
			writeMockLAPI(w, 0, "Succeed", nil)
			return
		case p == "/LAPI/V1.0/System/Time/NTP":
			if r.Method == http.MethodGet {
				writeMockLAPI(w, 0, "Succeed", m.ntp)
				return
			}
			_ = json.NewDecoder(r.Body).Decode(&m.ntp)
			writeMockLAPI(w, 0, "Succeed", nil)
			return
		case p == "/LAPI/V1.0/System/Time/DST":
			if r.Method == http.MethodGet {
				writeMockLAPI(w, 0, "Succeed", m.dst)
				return
			}
			_ = json.NewDecoder(r.Body).Decode(&m.dst)
			writeMockLAPI(w, 0, "Succeed", nil)
			return
		case p == "/LAPI/V1.0/System/Reboot":
			m.reboots++
			writeMockLAPI(w, 0, "Succeed", nil)
			return
		case p == "/LAPI/V1.0/System/AutoMaintain":
			if r.Method == http.MethodGet {
				writeMockLAPI(w, 0, "Succeed", m.autoMaint)
				return
			}
			_ = json.NewDecoder(r.Body).Decode(&m.autoMaint)
			writeMockLAPI(w, 0, "Succeed", nil)
			return
		case p == "/LAPI/V1.0/System/Security/Users":
			if r.Method == http.MethodGet {
				writeMockLAPI(w, 0, "Succeed", map[string]any{"Num": len(m.users), "UserList": m.users})
				return
			}
			var u map[string]any
			_ = json.NewDecoder(r.Body).Decode(&u)
			u["ID"] = len(m.users) + 1
			delete(u, "Password")
			m.users = append(m.users, u)
			writeMockLAPI(w, 0, "Succeed", nil)
			return
		case strings.HasPrefix(p, "/LAPI/V1.0/System/Security/Users/"):
			writeMockLAPI(w, 0, "Succeed", nil)
			return
		case p == "/LAPI/V1.0/System/Log/Query":
			writeMockLAPI(w, 0, "Succeed", map[string]any{
				"LogList": []map[string]any{
					{"ID": 1, "Time": "2026-12-07 12:00:00", "MainType": "System", "SubType": "Boot", "User": "admin", "RemoteIP": "127.0.0.1", "Detail": "System booted"},
				},
			})
			return
		case p == "/LAPI/V1.0/System/Config/Export":
			writeMockLAPI(w, 0, "Succeed", map[string]any{"Network": map[string]any{}, "System": map[string]any{}})
			return
		case p == "/LAPI/V1.0/System/FactoryDefault":
			var body struct {
				Mode int `json:"Mode"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			m.factoryModes = append(m.factoryModes, body.Mode)
			writeMockLAPI(w, 0, "Succeed", nil)
			return
		case p == "/LAPI/V1.0/System/Event/Exception":
			if r.Method == http.MethodGet {
				writeMockLAPI(w, 0, "Succeed", map[string]any{"ExceptionList": m.exceptions})
				return
			}
			var body struct {
				ExceptionList []map[string]any `json:"ExceptionList"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			m.exceptions = body.ExceptionList
			writeMockLAPI(w, 0, "Succeed", nil)
			return
		case p == "/LAPI/V1.0/Network/Interfaces":
			if r.Method == http.MethodGet {
				writeMockLAPI(w, 0, "Succeed", map[string]any{"InterfaceList": m.netIfaces})
				return
			}
			var iface map[string]any
			_ = json.NewDecoder(r.Body).Decode(&iface)
			m.netIfaces = []map[string]any{iface}
			writeMockLAPI(w, 0, "Succeed", nil)
			return
		case p == "/LAPI/V1.0/Network/Ports":
			if r.Method == http.MethodGet {
				writeMockLAPI(w, 0, "Succeed", m.ports)
				return
			}
			_ = json.NewDecoder(r.Body).Decode(&m.ports)
			writeMockLAPI(w, 0, "Succeed", nil)
			return
		case p == "/LAPI/V1.0/Network/UPnP":
			if r.Method == http.MethodGet {
				writeMockLAPI(w, 0, "Succeed", m.upnp)
				return
			}
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			m.upnp["Enabled"] = body["Enabled"]
			writeMockLAPI(w, 0, "Succeed", nil)
			return
		case p == "/LAPI/V1.0/Network/EZCloud":
			if r.Method == http.MethodGet {
				writeMockLAPI(w, 0, "Succeed", m.ezcloud)
				return
			}
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			for k, v := range body {
				m.ezcloud[k] = v
			}
			writeMockLAPI(w, 0, "Succeed", nil)
			return
		case p == "/LAPI/V1.0/System/Security/IPFilter":
			if r.Method == http.MethodGet {
				writeMockLAPI(w, 0, "Succeed", m.ipFilter)
				return
			}
			_ = json.NewDecoder(r.Body).Decode(&m.ipFilter)
			writeMockLAPI(w, 0, "Succeed", nil)
			return
		case p == "/LAPI/V1.0/System/Security/AccessControl":
			if r.Method == http.MethodGet {
				writeMockLAPI(w, 0, "Succeed", m.secAccess)
				return
			}
			_ = json.NewDecoder(r.Body).Decode(&m.secAccess)
			writeMockLAPI(w, 0, "Succeed", nil)
			return
		case p == "/LAPI/V1.0/Network/WiFi":
			if !m.wifiSupport {
				w.WriteHeader(http.StatusNotFound)
				writeMockLAPI(w, 404, "Not Support", nil)
				return
			}
			if r.Method == http.MethodGet {
				writeMockLAPI(w, 0, "Succeed", m.wifi)
				return
			}
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			for k, v := range body {
				m.wifi[k] = v
			}
			writeMockLAPI(w, 0, "Succeed", nil)
			return
		case p == "/LAPI/V1.0/Network/WiFi/APList":
			if !m.wifiSupport {
				w.WriteHeader(http.StatusNotFound)
				writeMockLAPI(w, 404, "Not Support", nil)
				return
			}
			writeMockLAPI(w, 0, "Succeed", map[string]any{
				"APList": []map[string]any{{"SSID": "Lab-5G", "BSSID": "00:11:22:33:44:55", "AuthMode": "WPA2-PSK", "SignalStrength": 90}},
			})
			return
		case p == "/LAPI/V1.0/Storage/Containers/DetailInfos":
			if r.Method == http.MethodGet {
				writeMockLAPI(w, 0, "Succeed", map[string]any{"Num": len(m.containers), "Overwrite": true, "ContainerInfoList": m.containers})
				return
			}
			writeMockLAPI(w, 0, "Succeed", nil)
			return
		case strings.HasPrefix(p, "/LAPI/V1.0/Storage/Containers/") && strings.HasSuffix(p, "/Format"):
			writeMockLAPI(w, 0, "Succeed", nil)
			return
		case p == "/LAPI/V1.0/Storage/SMART":
			writeMockLAPI(w, 0, "Succeed", map[string]any{
				"SMARTList": []map[string]any{
					{"ID": 1, "Name": "HDD1", "Model": "WD20PURZ", "Serial": "WD-2001", "TemperatureC": 42, "PowerOnHours": 1000},
				},
			})
			return
		case p == "/LAPI/V1.0/Channels/System/ChannelDetailInfos":
			if !m.isNVR {
				w.WriteHeader(http.StatusNotFound)
				writeMockLAPI(w, 404, "Not Support", nil)
				return
			}
			if r.Method == http.MethodGet {
				writeMockLAPI(w, 0, "Succeed", map[string]any{"Num": len(m.channels), "DetailInfos": m.channels})
				return
			}
			var item map[string]any
			_ = json.NewDecoder(r.Body).Decode(&item)
			delete(item, "Password")
			m.channels = append(m.channels, item)
			writeMockLAPI(w, 0, "Succeed", nil)
			return
		case strings.HasPrefix(p, "/LAPI/V1.0/Channels/System/ChannelDetailInfos/"):
			writeMockLAPI(w, 0, "Succeed", nil)
			return
		case p == "/LAPI/V1.0/Channels/System/SearchDevices":
			writeMockLAPI(w, 0, "Succeed", map[string]any{
				"DeviceList": []map[string]any{
					{"IP": "192.168.1.88", "Port": 80, "HTTPPort": 80, "RTSPPort": 554, "Vendor": "Uniview", "DeviceModel": "IPC3614", "MAC": "48:EA:63:88:88:88", "Initialized": true},
				},
			})
			return
		}

		// Channel routes: enforce ch=0 on IPC, ch>=1 on NVR.
		if strings.HasPrefix(p, "/LAPI/V1.0/Channels/") {
			rest := strings.TrimPrefix(p, "/LAPI/V1.0/Channels/")
			slash := strings.IndexByte(rest, '/')
			chID, _ := strconv.Atoi(rest[:slash])
			suffix := rest[slash:]
			if (!m.isNVR && chID != 0) || (m.isNVR && chID < 1) {
				w.WriteHeader(http.StatusNotFound)
				writeMockLAPI(w, 404, "Not Exist", nil)
				return
			}
			switch {
			case suffix == "/Media/Video/Streams/DetailInfos":
				if r.Method == http.MethodGet {
					writeMockLAPI(w, 0, "Succeed", map[string]any{"VideoStreamInfoList": m.streams[chID]})
					return
				}
				var body struct {
					VideoStreamInfoList []map[string]any `json:"VideoStreamInfoList"`
				}
				_ = json.NewDecoder(r.Body).Decode(&body)
				m.streams[chID] = body.VideoStreamInfoList
				writeMockLAPI(w, 0, "Succeed", nil)
				return
			case suffix == "/Media/Video/Streams/Capability":
				writeMockLAPI(w, 0, "Succeed", map[string]any{
					"SupportsUCode": true,
					"StreamCapList": []map[string]any{
						{"ID": 0, "EncodeFormatList": []any{0, 2}, "ResolutionList": []string{"2560x1440", "1920x1080"}, "MaxFrameRate": 25},
					},
				})
				return
			case suffix == "/Media/Video/Streams/0/Snapshot":
				w.Header().Set("Content-Type", "image/jpeg")
				_, _ = w.Write([]byte{0xff, 0xd8, 0xff, 0xe0, 0x00, 0x10, 0xff, 0xd9})
				return
			case suffix == "/Media/Audio/Streams/0":
				if r.Method == http.MethodGet {
					writeMockLAPI(w, 0, "Succeed", m.audioStream)
					return
				}
				_ = json.NewDecoder(r.Body).Decode(&m.audioStream)
				writeMockLAPI(w, 0, "Succeed", nil)
				return
			case suffix == "/Media/Audio/Input":
				if r.Method == http.MethodGet {
					writeMockLAPI(w, 0, "Succeed", m.audioInput)
					return
				}
				_ = json.NewDecoder(r.Body).Decode(&m.audioInput)
				writeMockLAPI(w, 0, "Succeed", nil)
				return
			case suffix == "/Media/Audio/Output":
				if r.Method == http.MethodGet {
					writeMockLAPI(w, 0, "Succeed", m.audioOutput)
					return
				}
				_ = json.NewDecoder(r.Body).Decode(&m.audioOutput)
				writeMockLAPI(w, 0, "Succeed", nil)
				return
			case suffix == "/Media/Video/Image/Enhance":
				if r.Method == http.MethodGet {
					writeMockLAPI(w, 0, "Succeed", m.imgEnhance)
					return
				}
				_ = json.NewDecoder(r.Body).Decode(&m.imgEnhance)
				writeMockLAPI(w, 0, "Succeed", nil)
				return
			case suffix == "/Media/Video/Image/Exposure":
				if r.Method == http.MethodGet {
					writeMockLAPI(w, 0, "Succeed", m.imgExposure)
					return
				}
				_ = json.NewDecoder(r.Body).Decode(&m.imgExposure)
				writeMockLAPI(w, 0, "Succeed", nil)
				return
			case suffix == "/Media/Video/Image/WhiteBalance":
				if r.Method == http.MethodGet {
					writeMockLAPI(w, 0, "Succeed", m.imgWB)
					return
				}
				_ = json.NewDecoder(r.Body).Decode(&m.imgWB)
				writeMockLAPI(w, 0, "Succeed", nil)
				return
			case suffix == "/Media/Video/Image/IRCut":
				if r.Method == http.MethodGet {
					writeMockLAPI(w, 0, "Succeed", m.imgIRCut)
					return
				}
				_ = json.NewDecoder(r.Body).Decode(&m.imgIRCut)
				writeMockLAPI(w, 0, "Succeed", nil)
				return
			case suffix == "/Media/Video/Image/Rotation":
				if r.Method == http.MethodGet {
					writeMockLAPI(w, 0, "Succeed", m.imgRot)
					return
				}
				_ = json.NewDecoder(r.Body).Decode(&m.imgRot)
				writeMockLAPI(w, 0, "Succeed", nil)
				return
			case suffix == "/Media/Video/Image/WDR":
				if r.Method == http.MethodGet {
					writeMockLAPI(w, 0, "Succeed", m.imgWDR)
					return
				}
				_ = json.NewDecoder(r.Body).Decode(&m.imgWDR)
				writeMockLAPI(w, 0, "Succeed", nil)
				return
			case suffix == "/Media/OSD":
				if r.Method == http.MethodGet {
					writeMockLAPI(w, 0, "Succeed", m.osd)
					return
				}
				_ = json.NewDecoder(r.Body).Decode(&m.osd)
				writeMockLAPI(w, 0, "Succeed", nil)
				return
			case suffix == "/Media/PrivacyMask":
				if r.Method == http.MethodGet {
					writeMockLAPI(w, 0, "Succeed", m.privacyMask)
					return
				}
				_ = json.NewDecoder(r.Body).Decode(&m.privacyMask)
				writeMockLAPI(w, 0, "Succeed", nil)
				return
			case suffix == "/Event/MotionDetection":
				if r.Method == http.MethodGet {
					writeMockLAPI(w, 0, "Succeed", m.motion)
					return
				}
				_ = json.NewDecoder(r.Body).Decode(&m.motion)
				writeMockLAPI(w, 0, "Succeed", nil)
				return
			case suffix == "/Smart/UltraMotionDetection":
				if r.Method == http.MethodGet {
					writeMockLAPI(w, 0, "Succeed", m.umd)
					return
				}
				_ = json.NewDecoder(r.Body).Decode(&m.umd)
				writeMockLAPI(w, 0, "Succeed", nil)
				return
			case suffix == "/Alarm/WhiteLight":
				if !m.triGuard {
					w.WriteHeader(http.StatusNotFound)
					writeMockLAPI(w, 404, "Not Support", nil)
					return
				}
				if r.Method == http.MethodGet {
					writeMockLAPI(w, 0, "Succeed", map[string]any{"Enabled": m.deterLight, "LightOn": m.deterLight})
					return
				}
				var body struct {
					Enabled bool `json:"Enabled"`
				}
				_ = json.NewDecoder(r.Body).Decode(&body)
				m.deterLight = body.Enabled
				writeMockLAPI(w, 0, "Succeed", nil)
				return
			case suffix == "/Alarm/SoundLightAlarm":
				if !m.triGuard {
					w.WriteHeader(http.StatusNotFound)
					writeMockLAPI(w, 404, "Not Support", nil)
					return
				}
				if r.Method == http.MethodGet {
					writeMockLAPI(w, 0, "Succeed", map[string]any{"Enabled": m.deterSpeaker, "SoundEnabled": m.deterSpeaker, "LightEnabled": m.deterLight})
					return
				}
				var body struct {
					SoundEnabled bool `json:"SoundEnabled"`
				}
				_ = json.NewDecoder(r.Body).Decode(&body)
				m.deterSpeaker = body.SoundEnabled
				writeMockLAPI(w, 0, "Succeed", nil)
				return
			case suffix == "/Record/Schedule":
				if r.Method == http.MethodGet {
					writeMockLAPI(w, 0, "Succeed", m.recSched)
					return
				}
				_ = json.NewDecoder(r.Body).Decode(&m.recSched)
				writeMockLAPI(w, 0, "Succeed", nil)
				return
			case suffix == "/Record/Query":
				writeMockLAPI(w, 0, "Succeed", map[string]any{
					"RecordList": []map[string]any{
						{"BeginTime": 1700000000, "EndTime": 1700001800, "RecordType": "Schedule", "StreamType": 0, "FileSize": 52428800},
					},
				})
				return
			case suffix == "/PTZ/PTZCtrl":
				var body struct {
					PTZCmd int `json:"PTZCmd"`
					Para1  int `json:"Para1"`
				}
				_ = json.NewDecoder(r.Body).Decode(&body)
				m.lastPTZCmd = body.PTZCmd
				m.lastPTZPara1 = body.Para1
				writeMockLAPI(w, 0, "Succeed", nil)
				return
			case suffix == "/PTZ/Presets":
				writeMockLAPI(w, 0, "Succeed", map[string]any{
					"PresetList": []map[string]any{{"ID": 1, "Name": "Door", "Pan": 15, "Tilt": 5, "Zoom": 1, "Enabled": true}},
				})
				return
			case strings.HasPrefix(suffix, "/PTZ/Presets/"):
				writeMockLAPI(w, 0, "Succeed", nil)
				return
			case suffix == "/PTZ/AutoTracking":
				if r.Method == http.MethodGet {
					writeMockLAPI(w, 0, "Succeed", map[string]any{"Enabled": m.autoTrack})
					return
				}
				var body struct {
					Enabled bool `json:"Enabled"`
				}
				_ = json.NewDecoder(r.Body).Decode(&body)
				m.autoTrack = body.Enabled
				writeMockLAPI(w, 0, "Succeed", nil)
				return
			}
		}

		w.WriteHeader(http.StatusNotFound)
		writeMockLAPI(w, 404, "Not Exist", nil)
	}))
}

func openMockUniviewCamera(t *testing.T, srv *httptest.Server, isNVR bool) *univiewCamera {
	t.Helper()
	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())
	dev := config.Device{
		ID:       fmt.Sprintf("%s:%d", u.Hostname(), port),
		Name:     "Uniview-Test",
		Host:     u.Hostname(),
		Port:     port,
		Username: unvTestUser,
		Password: unvTestCred,
		IsNVR:    isNVR,
	}
	cam, err := openUniview(context.Background(), dev, 5*time.Second)
	if err != nil {
		t.Fatalf("openUniview: %v", err)
	}
	t.Cleanup(func() { _ = cam.Close() })
	return cam.(*univiewCamera)
}

func TestUniviewCamera_All35InterfaceAssertionsAndIPCFullSuite(t *testing.T) {
	ctx := context.Background()
	mock := newMockUniviewDevice(false)
	srv := mock.serve()
	defer srv.Close()

	var cam Camera = openMockUniviewCamera(t, srv, false)

	// Runtime assertions verifying ALL 35 interfaces are satisfied by openUniview().
	if _, ok := cam.(FPSSettings); !ok {
		t.Fatal("missing FPSSettings")
	}
	if _, ok := cam.(DeviceIdentity); !ok {
		t.Fatal("missing DeviceIdentity")
	}
	if _, ok := cam.(Rebooter); !ok {
		t.Fatal("missing Rebooter")
	}
	if _, ok := cam.(StorageManager); !ok {
		t.Fatal("missing StorageManager")
	}
	if _, ok := cam.(RemoteDeviceLister); !ok {
		t.Fatal("missing RemoteDeviceLister")
	}
	if _, ok := cam.(Recorder); !ok {
		t.Fatal("missing Recorder")
	}
	if _, ok := cam.(PictureSettings); !ok {
		t.Fatal("missing PictureSettings")
	}
	if _, ok := cam.(NetworkSettings); !ok {
		t.Fatal("missing NetworkSettings")
	}
	if _, ok := cam.(WiFiDisabler); !ok {
		t.Fatal("missing WiFiDisabler")
	}
	if _, ok := cam.(AutoRebootConfig); !ok {
		t.Fatal("missing AutoRebootConfig")
	}
	if _, ok := cam.(DeviceTimeConfig); !ok {
		t.Fatal("missing DeviceTimeConfig")
	}
	if _, ok := cam.(PTZControl); !ok {
		t.Fatal("missing PTZControl")
	}
	if _, ok := cam.(RecordScheduleManager); !ok {
		t.Fatal("missing RecordScheduleManager")
	}
	if _, ok := cam.(StorageWorkModeManager); !ok {
		t.Fatal("missing StorageWorkModeManager")
	}
	if _, ok := cam.(HikAudioManager); !ok {
		t.Fatal("missing HikAudioManager")
	}
	if _, ok := cam.(OSDConfigManager); !ok {
		t.Fatal("missing OSDConfigManager")
	}
	if _, ok := cam.(PrivacyMaskManager); !ok {
		t.Fatal("missing PrivacyMaskManager")
	}
	if _, ok := cam.(MotionManager); !ok {
		t.Fatal("missing MotionManager")
	}
	if _, ok := cam.(ExceptionManager); !ok {
		t.Fatal("missing ExceptionManager")
	}
	if _, ok := cam.(EzvizCloudManager); !ok {
		t.Fatal("missing EzvizCloudManager")
	}
	if _, ok := cam.(NetworkAdvancedManager); !ok {
		t.Fatal("missing NetworkAdvancedManager")
	}
	if _, ok := cam.(SecurityManager); !ok {
		t.Fatal("missing SecurityManager")
	}
	if _, ok := cam.(ZoneDSTManager); !ok {
		t.Fatal("missing ZoneDSTManager")
	}
	if _, ok := cam.(CapabilitiesManager); !ok {
		t.Fatal("missing CapabilitiesManager")
	}
	if _, ok := cam.(PTZPresetManager); !ok {
		t.Fatal("missing PTZPresetManager")
	}
	if _, ok := cam.(HDDHealthDevice); !ok {
		t.Fatal("missing HDDHealthDevice")
	}
	if _, ok := cam.(SystemTelemetryDevice); !ok {
		t.Fatal("missing SystemTelemetryDevice")
	}
	if _, ok := cam.(SMDManager); !ok {
		t.Fatal("missing SMDManager")
	}
	if _, ok := cam.(DeterrenceManager); !ok {
		t.Fatal("missing DeterrenceManager")
	}
	if _, ok := cam.(ImouPTZExtrasManager); !ok {
		t.Fatal("missing ImouPTZExtrasManager")
	}
	if _, ok := cam.(NVRChannelManager); !ok {
		t.Fatal("missing NVRChannelManager")
	}
	if _, ok := cam.(DeviceLogReader); !ok {
		t.Fatal("missing DeviceLogReader")
	}
	if _, ok := cam.(UsersSessionsManager); !ok {
		t.Fatal("missing UsersSessionsManager")
	}
	if _, ok := cam.(ConfigBackupRestoreManager); !ok {
		t.Fatal("missing ConfigBackupRestoreManager")
	}

	u := cam.(*univiewCamera)

	// 1. Identity & Probe & FPS & Apply (Codec H.265, Res 2560x1440, FPS clamped 30->25, GOP, Bitrate, UCode, AudioAAC, OSD).
	if sn, err := u.GetSerialNumber(ctx); err != nil || sn != "UNV-SN-9000" {
		t.Fatalf("GetSerialNumber = (%q, %v)", sn, err)
	}
	streams, err := u.Probe(ctx)
	if err != nil || len(streams) != 2 {
		t.Fatalf("Probe: %+v err=%v", streams, err)
	}
	fpsCap, err := u.GetFPSCapability(ctx, 0, 0, 2560, 1440, "H.265")
	if err != nil || fpsCap.MaxFPS != 25 || fpsCap.Source != "capability" {
		t.Fatalf("GetFPSCapability: %+v err=%v", fpsCap, err)
	}
	steps := u.Apply(ctx, Profile{
		SetCodec: true, Codec: "H.265",
		SetResolution: true, Width: 2560, Height: 1440,
		SetFPS: true, FPS: 30, // clamps to 25
		SetGOP: true, GOP: 50,
		SetBitrate: true, Bitrate: 3072, BitrateMode: "VBR",
		SetSmartCodec: true, SmartCodec: true,
		SetAudioAAC: true,
		SetOSD:      true, OSDLines: []string{"{name} Main"},
	}, nil)
	for _, st := range steps {
		if !st.OK {
			t.Fatalf("Apply step %q failed: %s", st.Step, st.Err)
		}
	}
	afterStreams, _ := u.Probe(ctx)
	if afterStreams[0].Compression != "H.265" || afterStreams[0].FPS != 25 || !afterStreams[0].SmartCodec {
		t.Fatalf("post-Apply stream mismatch: %+v", afterStreams[0])
	}

	// 2. Snapshot, ChannelInfo, SetChannelName, SetOSDLines, OSDConfig.
	if jpg, err := u.Snapshot(ctx, 0, 0); err != nil || len(jpg) < 4 || jpg[0] != 0xff || jpg[1] != 0xd8 {
		t.Fatalf("Snapshot: len=%d err=%v", len(jpg), err)
	}
	if err := u.SetChannelName(ctx, 0, "Front Door"); err != nil {
		t.Fatalf("SetChannelName: %v", err)
	}
	name, _, _, osdSup, err := u.ChannelInfo(ctx, 0)
	if err != nil || !osdSup || name != "Front Door" {
		t.Fatalf("ChannelInfo: name=%q sup=%v err=%v", name, osdSup, err)
	}
	nx, ny := 100, 200
	osdAfter, err := u.SetOSDConfig(ctx, 0, OSDConfigUpdate{NameX: &nx, NameY: &ny})
	if err != nil || osdAfter.NameX < 98 || osdAfter.NameX > 102 {
		t.Fatalf("SetOSDConfig roundtrip: %+v err=%v", osdAfter, err)
	}

	// 3. PictureSettings.
	col, opts, err := u.SetPicture(ctx, 0, map[string]any{"Brightness": 150}, map[string]any{"Flip": true, "WDREnable": 1, "WDRLevel": 80, "DayNightColor": 2})
	if err != nil || col["Brightness"] != 150 || opts["Flip"] != true || opts["DayNightColor"] != 2 {
		t.Fatalf("SetPicture: col=%v opts=%v err=%v", col, opts, err)
	}
	capsMap, err := u.GetPictureCaps(ctx, 0)
	if err != nil || capsMap["WDREnable"] != "true" {
		t.Fatalf("GetPictureCaps: %v err=%v", capsMap, err)
	}

	// 4. Network, Wi-Fi, DisableWiFi, NetworkAdvanced (rebootRecommended=true on port change).
	if err := u.SetStaticIP(ctx, "eth0", false, "not-an-ip", "255.255.255.0", "", nil); !errors.Is(err, ErrInvalidParam) {
		t.Fatalf("expected ErrInvalidParam for bad IP, got %v", err)
	}
	if err := u.SetStaticIP(ctx, "eth0", false, "192.168.1.55", "255.255.255.0", "192.168.1.1", []string{"8.8.8.8"}); err != nil {
		t.Fatalf("SetStaticIP: %v", err)
	}
	if _, err := u.GetWiFiConfig(ctx); err != nil {
		t.Fatalf("GetWiFiConfig: %v", err)
	}
	if err := u.SetWiFiConfig(ctx, "wlan0", "Lab-5G", unvTestCred, "WPA2-PSK"); err != nil {
		t.Fatalf("SetWiFiConfig: %v", err)
	}
	if aps, err := u.ScanWiFi(ctx); err != nil || len(aps) != 1 {
		t.Fatalf("ScanWiFi: %+v err=%v", aps, err)
	}
	if err := u.DisableWiFi(ctx); err != nil {
		t.Fatalf("DisableWiFi: %v", err)
	}
	newRTSP := 8554
	adv, rbRec, err := u.SetNetworkAdvanced(ctx, NetworkAdvancedUpdate{RTSPPort: &newRTSP})
	if err != nil || !rbRec || adv.RTSPPort != 8554 {
		t.Fatalf("SetNetworkAdvanced: adv=%+v rb=%v err=%v", adv, rbRec, err)
	}

	// 5. Audio, PrivacyMask, Motion, Exceptions, EZCloud (ZERO secret echo!), Security, Time/ZoneDST, AutoReboot, Capabilities.
	micVol := 80
	aud, err := u.SetHikAudio(ctx, 0, HikAudioUpdate{MicVolume: &micVol})
	if err != nil || aud.Vendor != "uniview" || aud.MicVolume != 80 {
		t.Fatalf("SetHikAudio: %+v err=%v", aud, err)
	}
	pmEn := true
	pmZones := []PrivacyMaskZone{{X: 100, Y: 100, W: 200, H: 150}}
	pm, err := u.SetPrivacyMask(ctx, 0, PrivacyMaskUpdate{Enabled: &pmEn, Zones: &pmZones})
	if err != nil || len(pm.Zones) != 1 || pm.CanvasW != 704 {
		t.Fatalf("SetPrivacyMask: %+v err=%v", pm, err)
	}
	// Accept native 0..10000 coordinates and scale losslessly back to 704x576.
	nativeZones := []PrivacyMaskZone{{X: 2500, Y: 2500, W: 5000, H: 5000}}
	pmNat, err := u.SetPrivacyMask(ctx, 0, PrivacyMaskUpdate{Enabled: &pmEn, Zones: &nativeZones})
	if err != nil || len(pmNat.Zones) != 1 || pmNat.Zones[0] != (PrivacyMaskZone{X: 176, Y: 144, W: 352, H: 288}) {
		t.Fatalf("SetPrivacyMask(native 10000): %+v err=%v", pmNat, err)
	}
	// Reject out-of-bounds (>10000) privacy zone.
	badZones := []PrivacyMaskZone{{X: 9000, Y: 100, W: 2000, H: 100}}
	if _, err := u.SetPrivacyMask(ctx, 0, PrivacyMaskUpdate{Zones: &badZones}); !errors.Is(err, ErrInvalidParam) {
		t.Fatalf("expected ErrInvalidParam on out-of-bounds mask, got %v", err)
	}
	sens := 4
	fs := true
	mot, err := u.SetMotionConfig(ctx, 0, MotionConfigUpdate{Sensitivity: &sens, FullScreen: &fs})
	if err != nil || !mot.FullScreen || mot.Sensitivity != 4 || mot.CellCount != 18*22 {
		t.Fatalf("SetMotionConfig: %+v err=%v", mot, err)
	}
	excs, err := u.SetExceptions(ctx, ExceptionsUpdate{Items: []ExceptionItem{{Key: "diskFull", Email: true}}})
	if err != nil || len(excs.Items) != 1 || excs.Items[0].Key != "diskFull" {
		t.Fatalf("SetExceptions: %+v err=%v", excs, err)
	}
	ez, err := u.GetEzvizCloud(ctx)
	if err != nil || ez.CloudType != "ezcloud" || !ez.HasVerifCode {
		t.Fatalf("GetEzvizCloud: %+v err=%v", ez, err)
	}
	ezRaw, _ := json.Marshal(ez)
	if strings.Contains(string(ezRaw), unvTestBindFixture) {
		t.Fatalf("EZCloud JSON leaked bind code: %s", string(ezRaw))
	}
	ll := true
	sec, err := u.SetSecurityConfig(ctx, SecurityConfigUpdate{LoginLockEnabled: &ll})
	if err != nil || !sec.LoginLockEnabled {
		t.Fatalf("SetSecurityConfig: %+v err=%v", sec, err)
	}
	tz := 8
	zd, err := u.SetZoneAndDST(ctx, ZoneAndDSTUpdate{TimezoneIndex: &tz})
	if err != nil || zd.TimezoneIndex != 8 {
		t.Fatalf("SetZoneAndDST: %+v err=%v", zd, err)
	}
	if err := u.SetTimeConfig(ctx, dahua.TimeConfig{NTPEnable: true, NTPAddress: "time.cloudflare.com", TimeZone: 7}); err != nil {
		t.Fatalf("SetTimeConfig: %v", err)
	}
	if err := u.SetAutoReboot(ctx, dahua.AutoReboot{Enable: true, Day: 0, Hour: 4, Minute: 15}); err != nil {
		t.Fatalf("SetAutoReboot: %v", err)
	}
	devCaps, err := u.GetDeviceCapabilities(ctx)
	if err != nil || devCaps.Vendor != "uniview" || !devCaps.PTZSupported || !devCaps.SupportsSMD {
		t.Fatalf("GetDeviceCapabilities: %+v err=%v", devCaps, err)
	}

	// 6. SmartPSS superpowers: PTZ + Presets, SMART, Telemetry, SMD, Deterrence, ImouPTZExtras, Logs, Users/KickSession, Backup/SafeRestore, Storage/Schedule, Reboot.
	if err := u.PTZMove(ctx, 0, "Up", 8, true); err != nil || mock.lastPTZCmd != uniview.PTZCmdUp || mock.lastPTZPara1 != 9 {
		t.Fatalf("PTZMove Up: cmd=0x%x p1=%d err=%v", mock.lastPTZCmd, mock.lastPTZPara1, err)
	}
	if err := u.PTZMove(ctx, 0, "GotoPreset:1", 0, true); err != nil || mock.lastPTZCmd != uniview.PTZCmdGotoPreset || mock.lastPTZPara1 != 1 {
		t.Fatalf("PTZMove GotoPreset: cmd=0x%x p1=%d err=%v", mock.lastPTZCmd, mock.lastPTZPara1, err)
	}
	if err := u.PTZMove(ctx, 0, "Up", 0, false); err != nil || mock.lastPTZCmd != uniview.PTZCmdStop {
		t.Fatalf("PTZMove Stop: cmd=0x%x err=%v", mock.lastPTZCmd, err)
	}
	if presets, err := u.GetPTZPresets(ctx, 0); err != nil || len(presets) != 1 {
		t.Fatalf("GetPTZPresets: %+v err=%v", presets, err)
	}
	if hdds, err := u.GetHDDHealth(ctx); err != nil || len(hdds) != 1 || hdds[0].Health != dahua.HDDHealthHealthy {
		t.Fatalf("GetHDDHealth: %+v err=%v", hdds, err)
	}
	if tel, err := u.GetSystemTelemetry(ctx); err != nil || tel.CPUUsagePercent != 28 || tel.UptimeSeconds != 7200 {
		t.Fatalf("GetSystemTelemetry: %+v err=%v", tel, err)
	}
	hi := "High"
	if smd, err := u.SetSMD(ctx, 0, SMDConfigUpdate{Sensitivity: &hi}); err != nil || smd.Sensitivity != "High" {
		t.Fatalf("SetSMD: %+v err=%v", smd, err)
	}
	if det, err := u.TriggerDeterrence(ctx, 0, "white_light", true); err != nil || !det.LightOn {
		t.Fatalf("TriggerDeterrence: %+v err=%v", det, err)
	}
	stOn := true
	if ex, err := u.SetImouPTZExtras(ctx, 0, ImouPTZExtrasUpdate{SmartTrack: &stOn}); err != nil || !ex.SmartTrack {
		t.Fatalf("SetImouPTZExtras(SmartTrack): %+v err=%v", ex, err)
	}
	lmOn := true
	if _, err := u.SetImouPTZExtras(ctx, 0, ImouPTZExtrasUpdate{LensMask: &lmOn}); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("SetImouPTZExtras(LensMask) err=%v, want ErrUnsupported", err)
	}
	if logs, err := u.QueryDeviceLogs(ctx, time.Time{}, time.Time{}, 50); err != nil || len(logs) != 1 {
		t.Fatalf("QueryDeviceLogs: %+v err=%v", logs, err)
	}
	us, err := u.GetUsersAndSessions(ctx)
	if err != nil || len(us.Users) != 2 {
		t.Fatalf("GetUsersAndSessions: %+v err=%v", us, err)
	}
	if err := u.KickSession(ctx, 1); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("KickSession err=%v, want ErrUnsupported", err)
	}
	if err := u.ManageUser(ctx, ManageUserRequest{Action: "create", Name: "ops2", Password: unvTestNextCred, Group: "Operator"}); err != nil {
		t.Fatalf("ManageUser create: %v", err)
	}
	if err := u.ChangePassword(ctx, "admin", unvTestNextCred); err != nil {
		t.Fatalf("ChangePassword: %v", err)
	}
	if bk, err := u.ExportConfigBackup(ctx); err != nil || len(bk.SHA256) != 64 || bk.SizeBytes == 0 {
		t.Fatalf("ExportConfigBackup: %+v err=%v", bk, err)
	}
	preserved, err := u.RestoreConfigSafe(ctx, []string{"Time"})
	if err != nil || len(preserved) < 2 {
		t.Fatalf("RestoreConfigSafe: %v err=%v", preserved, err)
	}
	if len(mock.factoryModes) != 1 || mock.factoryModes[0] != 1 {
		t.Fatalf("RestoreConfigSafe sent FactoryDefault modes=%v, MUST be [1]", mock.factoryModes)
	}
	evMode := "event"
	if rs, err := u.SetRecordSchedule(ctx, 0, RecordScheduleUpdate{Mode: &evMode}); err != nil || rs.Mode != "event" {
		t.Fatalf("SetRecordSchedule: %+v err=%v", rs, err)
	}
	if err := u.SetStorageWorkMode(ctx, "HDD1", "Redundant"); err != nil {
		t.Fatalf("SetStorageWorkMode: %v", err)
	}
	if err := u.SetStorageProperty(ctx, 0, 2, nil); err != nil {
		t.Fatalf("SetStorageProperty: %v", err)
	}
	if recs, err := u.FindRecordings(ctx, 0, time.Unix(1700000000, 0), time.Unix(1700003600, 0)); err != nil || len(recs) != 1 {
		t.Fatalf("FindRecordings: %+v err=%v", recs, err)
	}
	if err := u.Reboot(ctx); err != nil || mock.reboots != 1 {
		t.Fatalf("Reboot: count=%d err=%v", mock.reboots, err)
	}
}

func TestUniviewCamera_NVRChannelCRUD_And_NonTriGuard_ErrUnsupported(t *testing.T) {
	ctx := context.Background()
	mock := newMockUniviewDevice(true)
	srv := mock.serve()
	defer srv.Close()

	u := openMockUniviewCamera(t, srv, true)

	// NVR live roster & zero password exposure.
	live, err := u.GetNVRChannelsLive(ctx)
	if err != nil || live.TotalChannels != 1 || live.ActiveChannels != 1 {
		t.Fatalf("GetNVRChannelsLive: %+v err=%v", live, err)
	}
	liveJSON, _ := json.Marshal(live)
	if strings.Contains(strings.ToLower(string(liveJSON)), "password") {
		t.Fatalf("NVRChannelsLive leaked password field: %s", string(liveJSON))
	}

	// NVR LAN camera discovery + Add/Update/Delete channel.
	disc, err := u.DiscoverNVRCameras(ctx, "192.168.1.1", "192.168.1.254", 3)
	if err != nil || len(disc) != 1 || disc[0].IP != "192.168.1.88" {
		t.Fatalf("DiscoverNVRCameras: %+v err=%v", disc, err)
	}
	if err := u.ManageNVRChannel(ctx, NVRChannelManageRequest{
		Action: "add", Channel: 1, Name: "Garage", IP: "192.168.1.62", Port: 80, Username: "admin", Password: unvTestCred,
	}); err != nil {
		t.Fatalf("ManageNVRChannel add: %v", err)
	}
	if err := u.ManageNVRChannel(ctx, NVRChannelManageRequest{Action: "update", Channel: 1, Name: "Garage-2"}); err != nil {
		t.Fatalf("ManageNVRChannel update: %v", err)
	}
	if err := u.ManageNVRChannel(ctx, NVRChannelManageRequest{Action: "delete", Channel: 1}); err != nil {
		t.Fatalf("ManageNVRChannel delete: %v", err)
	}

	// Non-Tri-Guard wired NVR cleanly returns ErrUnsupported on Deterrence & Wi-Fi!
	if _, err := u.GetDeterrence(ctx, 0); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("NVR GetDeterrence err=%v, want ErrUnsupported", err)
	}
	if _, err := u.GetWiFiConfig(ctx); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("NVR GetWiFiConfig err=%v, want ErrUnsupported", err)
	}

	// Sentinel error mapping sanity check.
	if !errors.Is(wrapUniviewErr("op", uniview.ErrAuthorityDenied), ErrAuthorityDenied) {
		t.Fatal("ErrAuthorityDenied wrap failed")
	}
	if !errors.Is(wrapUniviewErr("op", uniview.ErrInvalidParam), ErrInvalidParam) {
		t.Fatal("ErrInvalidParam wrap failed")
	}
	if !errors.Is(wrapUniviewErr("op", uniview.ErrUnsupported), ErrUnsupported) {
		t.Fatal("ErrUnsupported wrap failed")
	}
}

func TestUniviewLinkedNVRIPCIgnoresNVRChannel(t *testing.T) {
	ctx := context.Background()
	mock := newMockUniviewDevice(false)
	srv := mock.serve()
	defer srv.Close()

	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())
	dev := config.Device{
		ID:         "uniview-linked-ipc",
		Name:       "Linked Uniview IPC",
		Vendor:     config.VendorUniview,
		Host:       u.Hostname(),
		Port:       port,
		Username:   unvTestUser,
		NVRID:      "192.168.1.138:80",
		NVRChannel: 4,
	}
	dev.Password = unvTestCred
	rawCam, err := openUniview(ctx, dev, 5*time.Second)
	if err != nil {
		t.Fatalf("openUniview: %v", err)
	}
	defer rawCam.Close()
	cam := rawCam.(*univiewCamera)

	if cam.client.IsNVR() {
		t.Fatal("linked IPC must NOT set NVR hint on uniview client")
	}
	if got := cam.resolveChannel(0); got != 0 {
		t.Fatalf("linked IPC resolveChannel(0) = %d, want 0", got)
	}
	streams, err := cam.Probe(ctx)
	if err != nil || len(streams) == 0 || streams[0].Channel != 1 {
		t.Fatalf("linked IPC Probe = (%+v, %v), want channel 1 streams", streams, err)
	}

	// Direct NVR sub-channel entry (NVRID == "", NVRChannel == 4) still targets channel 3.
	direct := &univiewCamera{device: config.Device{NVRChannel: 4}}
	if got := direct.resolveChannel(0); got != 3 {
		t.Fatalf("direct NVR sub-channel resolveChannel(0) = %d, want 3", got)
	}
}

func TestUniviewPrivacyMask_Scaling_SlotDeletion_Toggle_And_PartialPatchRescue(t *testing.T) {
	ctx := context.Background()

	// 1. Edge scaling: 9995+5=10000 must NEVER overflow 704x576.
	edge := univiewRectToCanon(9995, 9995, 5, 5)
	if edge.X+edge.W > 704 || edge.Y+edge.H > 576 || edge.W < 1 || edge.H < 1 {
		t.Fatalf("univiewRectToCanon edge overflow: %+v", edge)
	}

	// 2. Partial-patch firmware that ignores shrinking Num on PUT until explicit disabled
	// zero-rect slots are written for removed IDs!
	var (
		mu       sync.Mutex
		enabled  = true
		putCalls int
		slotMap  = map[int]map[string]any{
			1: {"ID": 1, "Enabled": true, "TopLeft": map[string]any{"X": 0, "Y": 0}, "BotRight": map[string]any{"X": 2500, "Y": 2500}},
			2: {"ID": 2, "Enabled": true, "TopLeft": map[string]any{"X": 5000, "Y": 5000}, "BotRight": map[string]any{"X": 7500, "Y": 7500}},
		}
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/LAPI/V1.0/System/DeviceBasicInfo":
			writeMockLAPI(w, 0, "Succeed", map[string]any{"DeviceModel": "IPC2124LE", "DeviceType": "IPC", "SerialNumber": "UNV-PM-1"})
		case "/LAPI/V1.0/Channels/0/Media/PrivacyMask":
			w.WriteHeader(http.StatusNotFound)
			writeMockLAPI(w, 1003, "Not Support", nil)
		case "/LAPI/V1.0/Channels/0/Media/Video/PrivacyMask":
			if r.Method == http.MethodGet {
				list := make([]map[string]any, 0, len(slotMap))
				for id := 1; id <= 4; id++ {
					if m, ok := slotMap[id]; ok {
						list = append(list, m)
					}
				}
				writeMockLAPI(w, 0, "Succeed", map[string]any{
					"Enabled":   enabled,
					"MaxZones":  4,
					"Nums":      len(list),
					"CoverList": list,
				})
				return
			}
			putCalls++
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if en, ok := body["Enabled"].(bool); ok {
				enabled = en
			}
			// Simulate ID-merge firmware: only updates IDs explicitly sent in CoverList.
			if cl, ok := body["CoverList"].([]any); ok {
				for _, raw := range cl {
					if m, ok := raw.(map[string]any); ok {
						id := int(m["ID"].(float64))
						en, _ := m["Enabled"].(bool)
						wVal, _ := m["Width"].(float64)
						if !en && wVal == 0 {
							delete(slotMap, id)
						} else {
							slotMap[id] = m
						}
					}
				}
			}
			writeMockLAPI(w, 0, "Succeed", nil)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())
	dev := config.Device{ID: "unv-pm", Name: "UNV PM", Vendor: config.VendorUniview, Host: u.Hostname(), Port: port, Username: unvTestUser}
	dev.Password = unvTestCred
	rawCam, err := openUniview(ctx, dev, 5*time.Second)
	if err != nil {
		t.Fatalf("openUniview: %v", err)
	}
	defer rawCam.Close()
	cam := rawCam.(*univiewCamera)

	// Toggle off without Zones preserves both zones on read-back!
	enFalse := false
	pmOff, err := cam.SetPrivacyMask(ctx, 0, PrivacyMaskUpdate{Enabled: &enFalse})
	if err != nil || pmOff.Enabled || len(pmOff.Zones) != 2 {
		t.Fatalf("disable toggle must preserve 2 zones, got (%+v, %v)", pmOff, err)
	}

	// Re-enable without Zones restores both active zones!
	enTrue := true
	pmOn, err := cam.SetPrivacyMask(ctx, 0, PrivacyMaskUpdate{Enabled: &enTrue})
	if err != nil || !pmOn.Enabled || len(pmOn.Zones) != 2 {
		t.Fatalf("re-enable toggle must restore 2 zones, got (%+v, %v)", pmOn, err)
	}

	// Shrink from 2 -> 1 while enabled: read-back rescue detects stale active slot 2
	// and sends an explicit disabled zero-rect slot for ID 2!
	one := []PrivacyMaskZone{{X: 0, Y: 0, W: 176, H: 144}}
	pmOne, err := cam.SetPrivacyMask(ctx, 0, PrivacyMaskUpdate{Enabled: &enTrue, Zones: &one})
	if err != nil || !pmOne.Enabled || len(pmOne.Zones) != 1 || pmOne.Zones[0] != one[0] {
		t.Fatalf("shrink 2->1 with partial-patch rescue failed: (%+v, %v)", pmOne, err)
	}
	mu.Lock()
	if len(slotMap) != 1 || putCalls != 4 {
		mu.Unlock()
		t.Fatalf("expected 4 PUTs (off, on, shrink, rescue-clear) and 1 remaining slot (slots=%d puts=%d)", len(slotMap), putCalls)
	}
	mu.Unlock()
}
