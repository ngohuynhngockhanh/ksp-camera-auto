package uniview

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestClient_SystemNetworkMediaEvents_FullCoverage(t *testing.T) {
	ctx := context.Background()
	var loginLockHits atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		switch {
		case p == "/LAPI/V1.0/System/DeviceBasicInfo":
			writeLAPI(w, 0, "Succeed", map[string]any{"DeviceModel": "IPC3614LE", "SerialNumber": "SN-FULL"})
		case p == "/LAPI/V1.0/System/Time":
			if r.Method == http.MethodGet {
				writeLAPI(w, 0, "Succeed", map[string]any{"TimeZone": "UTC+07:00", "LocalTime": "2026-12-07 09:00:00", "TimeMode": 1})
				return
			}
			writeLAPI(w, 0, "Succeed", nil)
		case p == "/LAPI/V1.0/System/Time/NTP":
			if r.Method == http.MethodGet {
				writeLAPI(w, 0, "Succeed", map[string]any{"Enabled": true, "Address": "pool.ntp.org", "Port": 123, "Interval": 60})
				return
			}
			writeLAPI(w, 0, "Succeed", nil)
		case p == "/LAPI/V1.0/System/Time/DST":
			if r.Method == http.MethodGet {
				writeLAPI(w, 0, "Succeed", map[string]any{
					"Enabled": true, "Offset": 60,
					"StartTime": map[string]any{"Month": 3, "Week": 2, "DayOfWeek": 0, "Hour": 2, "Minute": 0},
					"EndTime":   map[string]any{"Month": 11, "Week": 1, "DayOfWeek": 0, "Hour": 2, "Minute": 0},
				})
				return
			}
			writeLAPI(w, 0, "Succeed", nil)
		case p == "/LAPI/V1.0/Network/Interfaces":
			if r.Method == http.MethodGet {
				// Test single-object IPC response format with nested IPv4.
				writeLAPI(w, 0, "Succeed", map[string]any{
					"ID": "eth0", "Name": "eth0", "MTU": 1500, "MAC": "48:EA:63:10:20:30",
					"IPv4": map[string]any{"AddressType": 0, "IPAddress": "192.168.1.40", "SubnetMask": "255.255.255.0", "DefaultGateway": "192.168.1.1", "DNS1": "8.8.8.8"},
				})
				return
			}
			writeLAPI(w, 0, "Succeed", nil)
		case p == "/LAPI/V1.0/Network/Ports":
			if r.Method == http.MethodGet {
				writeLAPI(w, 0, "Succeed", map[string]any{"HTTP": 80, "HTTPS": 443, "RTSP": 554, "Server": 8000, "WebEnabled": true})
				return
			}
			writeLAPI(w, 0, "Succeed", nil)
		case p == "/LAPI/V1.0/Network/UPnP":
			if r.Method == http.MethodGet {
				writeLAPI(w, 0, "Succeed", map[string]any{
					"Enabled": true, "Mode": 0, "InnerIP": "192.168.1.40", "OuterIP": "198.51.100.5",
					"PortList": []map[string]any{{"ServiceName": "RTSP", "Protocol": "TCP", "InnerPort": 554, "OuterPort": 1554, "Status": "Valid"}},
				})
				return
			}
			writeLAPI(w, 0, "Succeed", nil)
		case p == "/LAPI/V1.0/Network/WiFi":
			if r.Method == http.MethodGet {
				writeLAPI(w, 0, "Succeed", map[string]any{"Enabled": true, "SSID": "UNV-WiFi", "Encryption": "WPA2-PSK", "Connected": true, "SignalStrength": 75})
				return
			}
			writeLAPI(w, 0, "Succeed", nil)
		case p == "/LAPI/V1.0/Network/WiFi/APList":
			writeLAPI(w, 0, "Succeed", map[string]any{
				"APList": []map[string]any{{"SSID": "UNV-WiFi", "BSSID": "AA:BB:CC:DD:EE:FF", "AuthMode": "WPA2-PSK", "SignalStrength": 80}},
			})
		case p == "/LAPI/V1.0/System/Security/IPFilter":
			if r.Method == http.MethodGet {
				writeLAPI(w, 0, "Succeed", map[string]any{"Enabled": true, "FilterType": "0", "IPList": []string{"10.0.0.0/8"}})
				return
			}
			writeLAPI(w, 0, "Succeed", nil)
		case p == "/LAPI/V1.0/System/Security/AccessControl":
			w.WriteHeader(http.StatusNotFound)
			writeLAPI(w, 404, "Not Exist", nil)
		case p == "/LAPI/V1.0/System/Security/LoginLock":
			loginLockHits.Add(1)
			if r.Method == http.MethodGet {
				writeLAPI(w, 0, "Succeed", map[string]any{"IllegalLoginLock": true, "MaxFailTimes": 5, "LockDuration": 1800})
				return
			}
			writeLAPI(w, 0, "Succeed", nil)
		case p == "/LAPI/V1.0/System/Event/Exception":
			if r.Method == http.MethodGet {
				writeLAPI(w, 0, "Succeed", map[string]any{
					"ExceptionList": []map[string]any{{"Type": "DiskFull", "Enabled": true, "Email": true}},
				})
				return
			}
			writeLAPI(w, 0, "Succeed", nil)
		case p == "/LAPI/V1.0/Channels/0/Media/Audio/Streams/0":
			if r.Method == http.MethodGet {
				writeLAPI(w, 0, "Succeed", map[string]any{"Enabled": true, "EncodeFormat": 2, "SampleRate": 16000})
				return
			}
			writeLAPI(w, 0, "Succeed", nil)
		case p == "/LAPI/V1.0/Channels/0/Media/Audio/Input":
			if r.Method == http.MethodGet {
				writeLAPI(w, 0, "Succeed", map[string]any{"InputType": "LineIn", "InputGain": 60, "NoiseSuppression": true})
				return
			}
			writeLAPI(w, 0, "Succeed", nil)
		case p == "/LAPI/V1.0/Channels/0/Media/Audio/Output":
			if r.Method == http.MethodGet {
				writeLAPI(w, 0, "Succeed", map[string]any{"OutputGain": 85})
				return
			}
			writeLAPI(w, 0, "Succeed", nil)
		case p == "/LAPI/V1.0/Channels/0/Media/Video/Image/Enhance":
			if r.Method == http.MethodGet {
				writeLAPI(w, 0, "Succeed", map[string]any{"Brightness": 130, "Contrast": 125, "Saturation": 120, "Sharpness": 115, "Hue": 128, "DNR2D": 30, "DNR3D": 40, "DefogMode": 1, "DefogLevel": 50})
				return
			}
			writeLAPI(w, 0, "Succeed", nil)
		case p == "/LAPI/V1.0/Channels/0/Media/Video/Image/Exposure":
			// Simulate partial 404 in ImageBundle (Exposure unsupported on budget IPC).
			w.WriteHeader(http.StatusNotFound)
			writeLAPI(w, 404, "Not Support", nil)
		case p == "/LAPI/V1.0/Channels/0/Media/Video/Image/WhiteBalance":
			writeLAPI(w, 0, "Succeed", map[string]any{"Mode": "Auto", "RedGain": 120, "BlueGain": 130})
		case p == "/LAPI/V1.0/Channels/0/Media/Video/Image/IRCut":
			writeLAPI(w, 0, "Succeed", map[string]any{"Mode": "Auto", "SmartIR": true, "SmartIRLevel": 60})
		case p == "/LAPI/V1.0/Channels/0/Media/Video/Image/Rotation":
			writeLAPI(w, 0, "Succeed", map[string]any{"Flip": true, "Mirror": false, "CorridorMode": 1})
		case p == "/LAPI/V1.0/Channels/0/Media/Video/Image/WDR":
			writeLAPI(w, 0, "Succeed", map[string]any{"Mode": "On", "Level": 70})
		case p == "/LAPI/V1.0/Channels/0/Media/PrivacyMask":
			if r.Method == http.MethodGet {
				writeLAPI(w, 0, "Succeed", map[string]any{
					"Enabled": true, "MaxZones": 4,
					"MaskAreaList": []map[string]any{
						{"ID": 1, "Enabled": true, "TopLeft": map[string]any{"X": 1000, "Y": 1000}, "BottomRight": map[string]any{"X": 4000, "Y": 3500}},
					},
				})
				return
			}
			writeLAPI(w, 0, "Succeed", nil)
		case p == "/LAPI/V1.0/Channels/0/Event/MotionDetection":
			if r.Method == http.MethodGet {
				writeLAPI(w, 0, "Succeed", map[string]any{
					"Enabled": true, "Sensitivity": 80, "DetectGrid": []string{"1111", "0000"},
					"Linkage": map[string]any{"Record": true, "UploadCenter": true, "Buzzer": true, "SendEmail": true},
				})
				return
			}
			writeLAPI(w, 0, "Succeed", nil)
		case p == "/LAPI/V1.0/Channels/0/Smart/UltraMotionDetection":
			if r.Method == http.MethodGet {
				writeLAPI(w, 0, "Succeed", map[string]any{"Enabled": true, "Sensitivity": 75, "HumanEnabled": true, "MotorVehicleEnabled": true, "NonMotorVehicleEnabled": true})
				return
			}
			writeLAPI(w, 0, "Succeed", nil)
		case p == "/LAPI/V1.0/Channels/0/PTZ/AutoTracking":
			if r.Method == http.MethodGet {
				writeLAPI(w, 0, "Succeed", map[string]any{"Enabled": true})
				return
			}
			writeLAPI(w, 0, "Succeed", nil)
		case p == "/LAPI/V1.0/Channels/System/ChannelDetailInfos":
			w.WriteHeader(http.StatusNotFound)
			writeLAPI(w, 404, "Not Support", nil)
		default:
			w.WriteHeader(http.StatusNotFound)
			writeLAPI(w, 404, "Not Exist", nil)
		}
	}))
	defer srv.Close()

	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())
	cl := New(u.Hostname(), port, "", "", 5*time.Second)
	defer cl.Close()

	// Exercise SetDialContext custom dialer.
	var customDialUsed atomic.Bool
	cl.SetDialContext(func(ctx context.Context, network, addr string) (net.Conn, error) {
		customDialUsed.Store(true)
		var d net.Dialer
		return d.DialContext(ctx, network, addr)
	})

	if tc, err := cl.GetTime(ctx); err != nil || tc.TimeZone != "UTC+07:00" {
		t.Fatalf("GetTime: %+v err=%v", tc, err)
	}
	if !customDialUsed.Load() {
		t.Fatal("expected custom DialContext to be invoked")
	}
	if err := cl.SetTime(ctx, SystemTimeConfig{TimeZone: "UTC+07:00", LocalTime: "2026-12-07 09:05:00", TimeMode: 0}); err != nil {
		t.Fatalf("SetTime: %v", err)
	}
	if ntp, err := cl.GetNTP(ctx); err != nil || !bool(ntp.Enabled) || ntp.Address != "pool.ntp.org" {
		t.Fatalf("GetNTP: %+v err=%v", ntp, err)
	}
	if err := cl.SetNTP(ctx, NTPConfig{Enabled: true, Address: "time.google.com", Port: 123, Interval: 30}); err != nil {
		t.Fatalf("SetNTP: %v", err)
	}
	if dst, err := cl.GetDST(ctx); err != nil || !bool(dst.Enabled) || dst.StartTime == nil || int(dst.StartTime.Month) != 3 {
		t.Fatalf("GetDST: %+v err=%v", dst, err)
	}
	if err := cl.SetDST(ctx, DSTConfig{Enabled: false, Offset: 60}); err != nil {
		t.Fatalf("SetDST: %v", err)
	}

	// Single-object Network/Interfaces + IPv4 validation.
	ifaces, err := cl.GetNetworkInterfaces(ctx)
	if err != nil || len(ifaces) != 1 || ifaces[0].IPAddress != "192.168.1.40" {
		t.Fatalf("GetNetworkInterfaces: %+v err=%v", ifaces, err)
	}
	if err := cl.SetNetworkInterface(ctx, NetworkInterface{DHCPEnable: false, IPAddress: "999.999.1.1", SubnetMask: "255.255.255.0"}); !errors.Is(err, ErrInvalidParam) {
		t.Fatalf("expected ErrInvalidParam on bad IPv4, got %v", err)
	}
	if err := cl.SetNetworkInterface(ctx, ifaces[0]); err != nil {
		t.Fatalf("SetNetworkInterface: %v", err)
	}

	if ports, err := cl.GetPorts(ctx); err != nil || ports.RTSPPort != 554 {
		t.Fatalf("GetPorts: %+v err=%v", ports, err)
	}
	if err := cl.SetPorts(ctx, NetworkPorts{HTTPPort: 80, HTTPSPort: 443, RTSPPort: 554, ServerPort: 8000}); err != nil {
		t.Fatalf("SetPorts: %v", err)
	}
	if upnp, err := cl.GetUPnP(ctx); err != nil || !upnp.Enabled || len(upnp.Ports) != 1 {
		t.Fatalf("GetUPnP: %+v err=%v", upnp, err)
	}
	if err := cl.SetUPnP(ctx, UPnPConfig{Enabled: false}); err != nil {
		t.Fatalf("SetUPnP: %v", err)
	}
	if wifi, err := cl.GetWiFi(ctx); err != nil || wifi.SSID != "UNV-WiFi" {
		t.Fatalf("GetWiFi: %+v err=%v", wifi, err)
	}
	if err := cl.SetWiFi(ctx, true, "wlan0", "UNV-WiFi", testFixtureCred, "WPA2-PSK"); err != nil {
		t.Fatalf("SetWiFi: %v", err)
	}
	if aps, err := cl.ScanWiFi(ctx); err != nil || len(aps) != 1 {
		t.Fatalf("ScanWiFi: %+v err=%v", aps, err)
	}

	// IPFilter + AccessControl -> LoginLock fallback.
	if ipf, err := cl.GetIPFilter(ctx); err != nil || ipf.FilterType != "allow" {
		t.Fatalf("GetIPFilter: %+v err=%v", ipf, err)
	}
	if err := cl.SetIPFilter(ctx, IPFilterConfig{Enabled: true, FilterType: "allow", IPList: []string{"10.0.0.0/8"}}); err != nil {
		t.Fatalf("SetIPFilter: %v", err)
	}
	if acc, err := cl.GetSecurityAccess(ctx); err != nil || !acc.LoginLockEnabled || loginLockHits.Load() < 1 {
		t.Fatalf("GetSecurityAccess fallback: %+v hits=%d err=%v", acc, loginLockHits.Load(), err)
	}
	if err := cl.SetSecurityAccess(ctx, SecurityAccessConfig{LoginLockEnabled: true, MaxFailTimes: 5, LockDurationSec: 1800}); err != nil {
		t.Fatalf("SetSecurityAccess fallback: %v", err)
	}

	// Audio Stream/Input/Output.
	if aud, err := cl.GetAudioStream(ctx, 0); err != nil || aud.EncodeFormat != "AAC" {
		t.Fatalf("GetAudioStream: %+v err=%v", aud, err)
	}
	if err := cl.SetAudioStream(ctx, 0, AudioStreamConfig{Enabled: true, EncodeFormat: "AAC", SampleRate: 16000}); err != nil {
		t.Fatalf("SetAudioStream: %v", err)
	}
	if in, err := cl.GetAudioInput(ctx, 0); err != nil || in.InputType != "LineIn" || in.InputGain != 60 {
		t.Fatalf("GetAudioInput: %+v err=%v", in, err)
	}
	if err := cl.SetAudioInput(ctx, 0, AudioInputConfig{InputType: "Mic", InputGain: 70, NoiseSuppression: true}); err != nil {
		t.Fatalf("SetAudioInput: %v", err)
	}
	if out, err := cl.GetAudioOutput(ctx, 0); err != nil || out.OutputGain != 85 {
		t.Fatalf("GetAudioOutput: %+v err=%v", out, err)
	}
	if err := cl.SetAudioOutput(ctx, 0, AudioOutputConfig{OutputGain: 80}); err != nil {
		t.Fatalf("SetAudioOutput: %v", err)
	}

	// ImageBundle graceful partial 404 (Exposure=nil, other 5 populated).
	bundle, err := cl.GetImageBundle(ctx, 0)
	if err != nil || bundle.Enhance == nil || bundle.Exposure != nil || bundle.Rotation == nil || bundle.Rotation.Rotation != 90 || bundle.WDR == nil || !bundle.WDR.Enabled {
		t.Fatalf("GetImageBundle partial: %+v err=%v", bundle, err)
	}

	// PrivacyMask TopLeft/BottomRight parsing.
	pm, err := cl.GetPrivacyMask(ctx, 0)
	if err != nil || len(pm.Areas) != 1 || pm.Areas[0].Width != 3000 || pm.Areas[0].Height != 2500 {
		t.Fatalf("GetPrivacyMask TopLeft/BottomRight: %+v err=%v", pm, err)
	}
	if err := cl.SetPrivacyMask(ctx, 0, pm); err != nil {
		t.Fatalf("SetPrivacyMask: %v", err)
	}

	// Motion, UMD, Exceptions, AutoTracking.
	if mot, err := cl.GetMotionDetection(ctx, 0); err != nil || !mot.Linkage.RecordTrigger || !mot.Linkage.EmailWarning {
		t.Fatalf("GetMotionDetection: %+v err=%v", mot, err)
	}
	if umd, err := cl.GetUMD(ctx, 0); err != nil || !umd.HumanEnabled || !umd.NonMotorVehicleEnabled {
		t.Fatalf("GetUMD: %+v err=%v", umd, err)
	}
	if excs, err := cl.GetExceptions(ctx); err != nil || len(excs) != 1 || !excs[0].Email {
		t.Fatalf("GetExceptions: %+v err=%v", excs, err)
	}
	if at, err := cl.GetAutoTracking(ctx, 0); err != nil || !at {
		t.Fatalf("GetAutoTracking: %v err=%v", at, err)
	}
	if err := cl.SetAutoTracking(ctx, 0, false); err != nil {
		t.Fatalf("SetAutoTracking: %v", err)
	}
}

func TestClient_FlexDecoders_And_DeterrenceUnsupported(t *testing.T) {
	var raw struct {
		A FlexInt        `json:"a"`
		B FlexInt64      `json:"b"`
		C FlexBool       `json:"c"`
		D FlexBool       `json:"d"`
		E FlexResolution `json:"e"`
		F FlexResolution `json:"f"`
	}
	payload := `{"a":"42","b":1234567890.0,"c":"1","d":0,"e":"1920*1080","f":{"Width":"2560","Height":"1440"}}`
	if err := json.Unmarshal([]byte(payload), &raw); err != nil {
		t.Fatalf("Flex unmarshal: %v", err)
	}
	if int(raw.A) != 42 || int64(raw.B) != 1234567890 || !bool(raw.C) || bool(raw.D) ||
		raw.E.Width != 1920 || raw.E.Height != 1080 || raw.F.Width != 2560 || raw.F.Height != 1440 {
		t.Fatalf("unexpected Flex values: %+v", raw)
	}

	// Non-Tri-Guard returns ErrUnsupported cleanly.
	f := newFakeUniviewServer(false, "MD5")
	f.triGuard = false
	cl, cleanup := startFakeClient(t, f)
	defer cleanup()
	if _, err := cl.GetDeterrence(context.Background(), 0); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("non-Tri-Guard GetDeterrence err=%v, want ErrUnsupported", err)
	}
	if err := cl.SetDeterrence(context.Background(), 0, "invalid_target", true); !errors.Is(err, ErrInvalidParam) {
		t.Fatalf("invalid deterrence target err=%v, want ErrInvalidParam", err)
	}
	// Check URL builder helper.
	liveURL := BuildRTSPLiveURL("192.168.1.50", 554, "admin", "p@ss", true, 2, 1)
	if !strings.Contains(liveURL, "admin:p%40ss@192.168.1.50:554/unicast/c2/s1/live") {
		t.Fatalf("unexpected live URL: %q", liveURL)
	}
}

func TestClient_PrivacyMask_VideoFallback_CoverList_BotRight_And_NVRChannel(t *testing.T) {
	var (
		mu             sync.Mutex
		oldPathHits    int
		videoPathHits  int
		lastPutPath    string
		lastPutPayload map[string]any
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		switch {
		case p == "/LAPI/V1.0/System/DeviceBasicInfo":
			writeLAPI(w, 0, "Succeed", map[string]any{"DeviceModel": "NVR302-16S2", "DeviceType": "NVR", "SerialNumber": "UNV-NVR-PM"})
		case strings.HasSuffix(p, "/Media/PrivacyMask"):
			mu.Lock()
			oldPathHits++
			mu.Unlock()
			w.WriteHeader(http.StatusNotFound)
			writeLAPI(w, 1003, "Not Support", nil)
		case strings.HasSuffix(p, "/Media/Video/PrivacyMask"):
			mu.Lock()
			videoPathHits++
			if r.Method == http.MethodPut {
				lastPutPath = p
				_ = json.NewDecoder(r.Body).Decode(&lastPutPayload)
				mu.Unlock()
				writeLAPI(w, 0, "Succeed", nil)
				return
			}
			mu.Unlock()
			writeLAPI(w, 0, "Succeed", map[string]any{
				"PrivacyMask": map[string]any{
					"Enable": 1,
					"MaxNum": 4,
					"Nums":   1,
					"CoverList": []map[string]any{
						{
							"Index":    1,
							"Enable":   1,
							"TopLeft":  map[string]any{"X": 1000, "Y": 2000},
							"BotRight": map[string]any{"X": 4000, "Y": 5500},
						},
					},
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	u, _ := url.Parse(srv.URL)
	h, ps, _ := net.SplitHostPort(u.Host)
	port, _ := strconv.Atoi(ps)
	cl := New(h, port, testFixtureUser, testFixtureCred, 5*time.Second)
	cl.SetNVRHint(true)
	defer cl.Close()
	ctx := context.Background()

	// NVR ch0=1 resolves to /LAPI/V1.0/Channels/2/Media/Video/PrivacyMask after /Media/PrivacyMask 404.
	pm, err := cl.GetPrivacyMask(ctx, 1)
	if err != nil {
		t.Fatalf("GetPrivacyMask fallback: %v", err)
	}
	if !pm.Enabled || pm.MaxZones != 4 || pm.EndpointPath != "/Media/Video/PrivacyMask" ||
		pm.ListKey != "CoverList" || pm.NumKey != "Nums" || pm.CornerKey != "BotRight" || !pm.Nested ||
		len(pm.Areas) != 1 || pm.Areas[0].X != 1000 || pm.Areas[0].Y != 2000 || pm.Areas[0].Width != 3000 || pm.Areas[0].Height != 3500 {
		t.Fatalf("unexpected decoded CoverList/BotRight PrivacyMask: %+v", pm)
	}

	// Second GET uses cached /Media/Video/PrivacyMask directly (no second 404 on /Media/PrivacyMask).
	if _, err := cl.GetPrivacyMask(ctx, 1); err != nil {
		t.Fatalf("second GetPrivacyMask: %v", err)
	}
	mu.Lock()
	oHits, vHits := oldPathHits, videoPathHits
	mu.Unlock()
	if oHits != 1 || vHits != 2 {
		t.Fatalf("expected cached fallback path (old=%d video=%d), want old=1 video=2", oHits, vHits)
	}

	// PUT emits nested PrivacyMask with CoverList, Nums, BotRight on /Channels/2/Media/Video/PrivacyMask.
	if err := cl.SetPrivacyMask(ctx, 1, pm); err != nil {
		t.Fatalf("SetPrivacyMask: %v", err)
	}
	mu.Lock()
	putPath := lastPutPath
	putBody := lastPutPayload
	mu.Unlock()
	if putPath != "/LAPI/V1.0/Channels/2/Media/Video/PrivacyMask" {
		t.Fatalf("PUT path = %q, want /LAPI/V1.0/Channels/2/Media/Video/PrivacyMask", putPath)
	}
	inner, ok := putBody["PrivacyMask"].(map[string]any)
	if !ok {
		t.Fatalf("expected nested PrivacyMask payload, got %+v", putBody)
	}
	if _, hasNums := inner["Nums"]; !hasNums {
		t.Fatalf("expected Nums key in PUT payload: %+v", inner)
	}
	list, ok := inner["CoverList"].([]any)
	if !ok || len(list) != 1 {
		t.Fatalf("expected CoverList in PUT payload: %+v", inner)
	}
	item0, _ := list[0].(map[string]any)
	br, ok := item0["BotRight"].(map[string]any)
	if !ok || br["X"] != float64(4000) || br["Y"] != float64(5500) {
		t.Fatalf("expected BotRight {4000,5500}, got %+v", item0)
	}
}
