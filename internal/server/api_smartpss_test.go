package server

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/camera"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/nvrhealth"
)

const (
	testSmartPSSAdminCred    = "UnitTestSrvAdmin#11"
	testSmartPSSViewerCred   = "UnitTestSrvViewer#22"
	testSmartPSSDahuaCred    = "UnitTestDahuaSrv#33"
	testSmartPSSCreateCred   = "UnitTestNewAcct#44"
	testSmartPSSLeakSentinel = "SENTINEL_HASH_MUST_NEVER_APPEAR_999"
)

type fakeSrvDVRIP struct {
	ln   net.Listener
	host string
	port int

	mu                   sync.Mutex
	authorityDenyTables  map[string]bool
	authorityDenyMethods map[string]bool
	restoreCalled        bool
	restoredTables       []string
	lastPTZCode          string
	lastPTZArg1          int
	lastPTZArg2          int
	lastPTZChannel       int
	lastPTZInstanceCh    int
	lastPresetsChannel   int
	lightState           string
	speakerState         string
	smartTrack           bool
	lensMask             bool
	tables               map[string]any
}

func startFakeSrvDVRIP(t *testing.T) *fakeSrvDVRIP {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen fake srv dvrip: %v", err)
	}
	h, pStr, _ := net.SplitHostPort(ln.Addr().String())
	p, _ := strconv.Atoi(pStr)

	ts := make([]any, 7)
	for d := 0; d < 7; d++ {
		ts[d] = []any{"1 00:00:00-24:00:00", "0 00:00:00-24:00:00", "0 00:00:00-24:00:00", "0 00:00:00-24:00:00", "0 00:00:00-24:00:00", "0 00:00:00-24:00:00"}
	}
	region := make([]any, 18)
	for i := range region {
		region[i] = float64(dahua.MotionRowFullMask)
	}

	s := &fakeSrvDVRIP{
		ln:                   ln,
		host:                 h,
		port:                 p,
		authorityDenyTables:  map[string]bool{},
		authorityDenyMethods: map[string]bool{},
		lightState:           "Off",
		speakerState:         "Off",
		smartTrack:           true,
		lensMask:             false,
		tables: map[string]any{
			"Record":       []any{map[string]any{"Enable": true, "PreRecord": float64(5), "MaxRecordTime": float64(300), "Redundancy": false, "Stream": float64(0), "TimeSection": ts}},
			"RecordMode":   []any{map[string]any{"Mode": float64(1)}},
			"StorageGroup": []any{map[string]any{"Name": "ReadWrite", "OverWrite": true}},
			"MediaGlobal":  map[string]any{"PacketLength": float64(30)},
			"Encode": []any{map[string]any{
				"MainFormat":  []any{map[string]any{"AudioEnable": true, "Audio": map[string]any{"Compression": "AAC", "Frequency": float64(16000), "Bitrate": float64(64)}, "Video": map[string]any{"Compression": "H.265"}}},
				"ExtraFormat": []any{map[string]any{"AudioEnable": false, "Audio": map[string]any{"Compression": "G.711A", "Frequency": float64(8000), "Bitrate": float64(64)}, "Video": map[string]any{"Compression": "H.264"}}},
			}},
			"AudioInputVolume":  []any{float64(80)},
			"AudioOutputVolume": []any{float64(65)},
			"AudioInDenoise":    []any{map[string]any{"enable": true}},
			"AudioInput":        []any{map[string]any{"AudioSource": "Mic"}},
			"AudioDetect":       []any{map[string]any{"Enable": true, "AnomalyDetect": true, "AnomalySensitive": float64(60)}},
			"ChannelTitle":      []any{map[string]any{"Name": "Sanh Chinh"}},
			"VideoWidget": []any{map[string]any{
				"ChannelTitle": map[string]any{"EncodeBlend": true, "PreviewBlend": true, "Rect": []any{float64(400), float64(7000), float64(2400), float64(7600)}},
				"TimeTitle":    map[string]any{"EncodeBlend": true, "PreviewBlend": true, "ShowWeek": true, "Rect": []any{float64(5200), float64(300), float64(7800), float64(900)}},
				"FontSize":     float64(32),
				"Covers": []any{
					map[string]any{"EncodeBlend": true, "PreviewBlend": true, "Rect": []any{float64(1024), float64(1024), float64(2048), float64(2048)}},
					map[string]any{"EncodeBlend": false, "PreviewBlend": false, "Rect": []any{float64(0), float64(0), float64(0), float64(0)}},
					map[string]any{"EncodeBlend": false, "PreviewBlend": false, "Rect": []any{float64(0), float64(0), float64(0), float64(0)}},
					map[string]any{"EncodeBlend": false, "PreviewBlend": false, "Rect": []any{float64(0), float64(0), float64(0), float64(0)}},
				},
			}},
			"VideoWaterMark":    []any{map[string]any{"Enable": true, "String": "INUT-NVR"}},
			"Locales":           map[string]any{"TimeFormat": "dd-MM-yyyy HH:mm:ss", "DSTEnable": false, "DSTBias": float64(60)},
			"NTP":               map[string]any{"Enable": true, "Address": "0.vn.pool.ntp.org", "Port": float64(123), "UpdatePeriod": float64(60), "TimeZone": float64(12), "TimeZoneDesc": "Bangkok"},
			"MotionDetect":      []any{map[string]any{"Enable": true, "Level": float64(4), "MotionDetectWindow": []any{map[string]any{"Sensitive": float64(80), "Threshold": float64(10), "Region": region}}, "EventHandler": map[string]any{"RecordEnable": true, "LogEnable": true, "TimeSection": ts}}},
			"SmartMotionDetect": []any{map[string]any{"Enable": true, "Sensitivity": "Middle", "ObjectTypes": map[string]any{"Human": true, "Vehicle": false, "Animal": false}}},
			"StorageLowSpace":   map[string]any{"Enable": true, "EventHandler": map[string]any{"BeepEnable": true, "LogEnable": true}},
			"StorageFailure":    map[string]any{"Enable": true, "EventHandler": map[string]any{"BeepEnable": true, "LogEnable": true}},
			"NetAbort":          map[string]any{"Enable": true, "EventHandler": map[string]any{"LogEnable": true}},
			"IPConflict":        map[string]any{"Enable": true, "EventHandler": map[string]any{"LogEnable": true}},
			"LoginFailureAlarm": map[string]any{"Enable": true, "EventHandler": map[string]any{"LogEnable": true}},
			"VSP_PaaS":          map[string]any{"Enable": true, "Online": true, "DevBind": true, "Type": "easy4ip", "RsServerIP": "devaccess.easy4ipcloud.com", "TimeSync": true},
			"T2UServer":         map[string]any{"Enable": true},
			"DVRIP":             map[string]any{"TCPPort": float64(37777)},
			"Web":               map[string]any{"Port": float64(81), "Enable": true},
			"Https":             map[string]any{"Port": float64(443), "Enable": true},
			"RTSP":              map[string]any{"Port": float64(554), "Enable": true},
			"Network":           map[string]any{"DefaultInterface": "eth0", "eth0": map[string]any{"IPAddress": "192.168.1.200", "MTU": float64(1500)}},
			"UPnP":              map[string]any{"Enable": true},
			"General":           map[string]any{"MachineName": "DHI-NVR4232", "LockLoginEnable": true, "LockLoginTimes": float64(5), "LoginFailLockTime": float64(300)},
			"VSP_ONVIF":         map[string]any{"ServiceStart": true},
			"VSP_CGI":           map[string]any{"ServiceStart": false},
			"SSHD":              map[string]any{"Enable": false},
			"Telnet":            map[string]any{"Enable": false},
			"AccessFilter":      map[string]any{"Enable": false, "Type": "WhiteList"},
		},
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

func cloneSrvAny(v any) any {
	b, _ := json.Marshal(v)
	var out any
	_ = json.Unmarshal(b, &out)
	return out
}

func (s *fakeSrvDVRIP) serveConn(c net.Conn) {
	defer c.Close()
	const sessID = uint32(0x30405060)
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
			body := []byte("Realm:Login to FAKE_SRV\r\nRandom:22334455\r\n\r\n")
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

func (s *fakeSrvDVRIP) handleRPC(method string, object int64, params map[string]any) (any, any, any) {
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
		if base == "LeSmartTrack" {
			return true, map[string]any{"table": map[string]any{"Enable": s.smartTrack}}, nil
		}
		if base == "LeLensMask" {
			return true, map[string]any{"table": map[string]any{"Enable": s.lensMask}}, nil
		}
		tbl, ok := s.tables[base]
		if !ok {
			return false, nil, map[string]any{"code": 268959744, "message": "not found"}
		}
		if idx >= 0 {
			if arr, ok := tbl.([]any); ok && idx < len(arr) {
				return true, map[string]any{"table": cloneSrvAny(arr[idx])}, nil
			}
			return false, nil, map[string]any{"code": 268959744, "message": "bad idx"}
		}
		return true, map[string]any{"table": cloneSrvAny(tbl)}, nil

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
			if m, ok := params["table"].(map[string]any); ok {
				s.smartTrack, _ = m["Enable"].(bool)
			}
			return true, nil, nil
		}
		if base == "LeLensMask" {
			if m, ok := params["table"].(map[string]any); ok {
				s.lensMask, _ = m["Enable"].(bool)
			}
			return true, nil, nil
		}
		if idx >= 0 {
			if arr, ok := s.tables[base].([]any); ok && idx < len(arr) {
				arr[idx] = cloneSrvAny(params["table"])
				s.tables[base] = arr
				return true, nil, nil
			}
			return false, nil, map[string]any{"code": 268959744, "message": "bad idx"}
		}
		s.tables[base] = cloneSrvAny(params["table"])
		return true, nil, nil

	case "global.getCurrentTime":
		return true, map[string]any{"time": "2026-12-07 12:00:00"}, nil
	case "global.setCurrentTime":
		return true, nil, nil
	case "StorageDeviceManager.getDeviceInfos":
		return true, map[string]any{"infos": []any{
			map[string]any{"Name": "/dev/sda", "Module": "ST4000VX016", "SerialNo": "ZGY8811", "BUS": "SATA", "WorkGroup": "ReadWrite", "State": "Normal", "Capacity": float64(4 * 1024 * 1024 * 1024 * 1024)},
		}}, nil
	case "StorageDeviceManager.setWorkMode":
		return true, nil, nil
	case "storage.getDeviceAllInfo":
		return true, map[string]any{"info": []any{
			map[string]any{"Name": "/dev/sda", "State": "Success", "Detail": []any{map[string]any{"Type": "ReadWrite", "TotalBytes": float64(4 * 1024 * 1024 * 1024 * 1024), "UsedBytes": float64(512 * 1024 * 1024 * 1024)}}},
		}}, nil
	case "devStorage.factory.instance":
		return float64(901), nil, nil
	case "devStorage.getSmartValue":
		return true, map[string]any{"info": []any{
			map[string]any{"ID": float64(9), "Name": "Power_On_Hours", "RawValue": float64(4200)},
			map[string]any{"ID": float64(194), "Name": "Temperature_Celsius", "RawValue": float64(62)},
			map[string]any{"ID": float64(5), "Name": "Reallocated_Sector_Ct", "RawValue": float64(1)},
		}}, nil
	case "devStorage.destroy":
		return true, nil, nil
	case "recordManager.getStateAll":
		return true, map[string]any{"states": []any{map[string]any{"Main": map[string]any{"State": true}}}}, nil
	case "encode.getCaps":
		return true, map[string]any{"caps": map[string]any{"MainFormat": []any{map[string]any{"Video": map[string]any{"CompressionTypes": []any{"H.265"}, "ResolutionTypes": []any{"1080P"}}}}}}, nil
	case "devVideoInput.getCapsEx":
		return true, map[string]any{"caps": map[string]any{"WideDynamicRange": true}}, nil
	case "devAudioEncode.getTypes":
		return true, map[string]any{"types": []any{"AAC", "G.711A"}}, nil
	case "magicBox.getCPUUsage":
		return true, map[string]any{"usage": float64(42)}, nil
	case "magicBox.getMemoryInfo":
		return true, map[string]any{"total": float64(1024 * 1024 * 1024), "free": float64(256 * 1024 * 1024)}, nil
	case "magicBox.getSystemInfoNew":
		return true, map[string]any{"deviceType": "DHI-NVR4232-4KS3", "serialNumber": "SN-SRV-001"}, nil
	case "magicBox.getSoftwareVersion":
		return true, map[string]any{"version": map[string]any{"Version": "V4.003.100"}}, nil
	case "magicBox.getUpTime":
		return true, map[string]any{"time": float64(36000)}, nil
	case "ptz.factory.instance":
		if v, ok := params["channel"].(float64); ok {
			s.lastPTZInstanceCh = int(v)
		}
		return float64(502), nil, nil
	case "ptz.start":
		s.lastPTZCode, _ = params["code"].(string)
		if v, ok := params["channel"].(float64); ok {
			s.lastPTZChannel = int(v)
		}
		if v, ok := params["arg1"].(float64); ok {
			s.lastPTZArg1 = int(v)
		}
		if v, ok := params["arg2"].(float64); ok {
			s.lastPTZArg2 = int(v)
		}
		return true, nil, nil
	case "ptz.getPresets":
		if v, ok := params["channel"].(float64); ok {
			s.lastPresetsChannel = int(v)
		}
		return true, map[string]any{"presets": []any{map[string]any{"Index": float64(1), "Name": "Home", "Enable": true}}}, nil
	case "ptz.destroy":
		return true, nil, nil
	case "CoaxialControlIO.getCaps":
		return true, map[string]any{"caps": map[string]any{"SupportControlSpeaker": float64(1), "SupportControlLight": float64(1)}}, nil
	case "CoaxialControlIO.getStatus":
		return true, map[string]any{"status": map[string]any{"Speaker": s.speakerState, "WhiteLight": s.lightState}}, nil
	case "CoaxialControlIO.control":
		if infos, ok := params["info"].([]any); ok && len(infos) > 0 {
			if m, ok := infos[0].(map[string]any); ok {
				st := "Off"
				if m["IO"].(float64) == 1 {
					st = "On"
				}
				if m["Type"].(float64) == 1 {
					s.lightState = st
				} else {
					s.speakerState = st
				}
			}
		}
		return true, nil, nil
	case "LogicDeviceManager.getCameraAll":
		return true, map[string]any{"camera": []any{
			map[string]any{
				"UniqueChannel": float64(0), "Enable": true,
				"DeviceInfo": map[string]any{"Name": "C1", "Address": "192.168.1.10", "Port": float64(37777), "ProtocolType": "Private", "Vendor": "Dahua", "UserName": "admin", "Password": testSmartPSSLeakSentinel},
			},
		}}, nil
	case "LogicDeviceManager.getCameraState":
		return true, map[string]any{"states": []any{map[string]any{"channel": float64(0), "connectionState": "Connected"}}}, nil
	case "LogicDeviceManager.getVideoInputChannels":
		return true, map[string]any{"channelCountInfo": map[string]any{"CurLocal": float64(0), "CurRemote": float64(1), "MaxTotal": float64(16)}}, nil
	case "LogicDeviceManager.addCamera", "LogicDeviceManager.setCamera", "LogicDeviceManager.deleteCameraByGroup":
		return true, nil, nil
	case "deviceDiscovery.factory.instance":
		return float64(602), nil, nil
	case "deviceDiscovery.ipScan":
		return true, map[string]any{"devices": []any{map[string]any{"Address": "192.168.1.99", "Port": float64(37777), "Vendor": "Dahua", "DeviceType": "IPC-HFW", "ProtocolType": "Private"}}}, nil
	case "deviceDiscovery.destroy":
		return true, nil, nil
	case "log.getCaps":
		return true, map[string]any{"caps": map[string]any{"MaxSize": float64(500)}}, nil
	case "log.factory.instance":
		return float64(802), nil, nil
	case "log.startFind":
		return true, map[string]any{"token": float64(1)}, nil
	case "log.getCount":
		return true, map[string]any{"count": float64(1)}, nil
	case "log.doFind":
		return true, map[string]any{"found": float64(1), "items": []any{
			map[string]any{"Id": float64(1), "Time": "2026-12-07 11:00:00", "Type": "Login", "User": "admin", "Detail": map[string]any{"IP": "192.168.1.2", "Password": testSmartPSSLeakSentinel}},
		}}, nil
	case "log.stopFind", "log.destroy":
		return true, nil, nil
	case "userManager.getUserInfoAll":
		return true, map[string]any{"users": []any{map[string]any{"Id": float64(1), "Name": "admin", "Group": "admin", "Password": testSmartPSSLeakSentinel}}}, nil
	case "userManager.getGroupInfoAll":
		return true, map[string]any{"groups": []any{map[string]any{"Name": "admin"}}}, nil
	case "userManager.getActiveUserInfoAll":
		return true, map[string]any{"users": []any{map[string]any{"Id": float64(777), "Name": "admin", "ClientAddress": "192.168.1.5", "ClientType": "DVRIP", "LoginTime": "2026-12-07 11:00:00"}}}, nil
	case "userManager.kickOut", "userManager.addUser", "userManager.deleteUser":
		return true, nil, nil
	case "configManager.exportPackConfig":
		return true, map[string]any{"fileName": "nvr.pack", "data": fmt.Sprintf(`{"Network":{},"Password":%q}`, testSmartPSSLeakSentinel)}, nil
	case "configManager.restoreExcept":
		s.restoreCalled = true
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
	return false, nil, map[string]any{"code": 268959744, "message": "unsupported " + method}
}

func newSmartPSSTestServer(t *testing.T, fake *fakeSrvDVRIP) *Server {
	t.Helper()
	dir := t.TempDir()
	inv, err := config.LoadInventory(filepath.Join(dir, "cameras.yaml"))
	if err != nil {
		t.Fatalf("LoadInventory: %v", err)
	}
	if err := inv.Upsert(config.Device{
		ID:       "dahua-nvr-1",
		Name:     "Dahua NVR",
		Vendor:   config.VendorDahua,
		Host:     fake.host,
		Port:     fake.port,
		Username: "admin",
		Password: testSmartPSSDahuaCred,
		IsNVR:    true,
	}); err != nil {
		t.Fatalf("Upsert: %v", err)
	}
	cfg := config.Default()
	cfg.ConfigPath = filepath.Join(dir, "config.yaml")
	cfg.CamerasFile = filepath.Join(dir, "cameras.yaml")
	cfg.Server.Username = "admin"
	cfg.Server.Password = testSmartPSSAdminCred
	cfg.Server.ViewerUsername = "viewer"
	cfg.Server.ViewerPassword = testSmartPSSViewerCred
	cfg.Defaults.TimeoutSeconds = 5
	cfg.Scheduler.Enabled = false

	srv, err := New(cfg, inv)
	if err != nil {
		t.Fatalf("New server: %v", err)
	}
	t.Cleanup(func() { srv.Close() })
	return srv
}

func doSmartPSSReq(t *testing.T, h http.Handler, role, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		r = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, path, r)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	switch role {
	case "admin":
		req.SetBasicAuth("admin", testSmartPSSAdminCred)
	case "viewer":
		req.SetBasicAuth("viewer", testSmartPSSViewerCred)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestSmartPSSAPI_RBAC_Matrix(t *testing.T) {
	fake := startFakeSrvDVRIP(t)
	srv := newSmartPSSTestServer(t, fake)
	h := srv.Handler()

	// 1. Unauthenticated -> 401
	rec := doSmartPSSReq(t, h, "", http.MethodGet, "/api/storage/smart?id=dahua-nvr-1", nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth GET /api/storage/smart = %d, want 401", rec.Code)
	}

	// 2. Viewer allowed GET read-only routes -> 200
	viewerGetPaths := []string{
		"/api/storage/smart?id=dahua-nvr-1",
		"/api/system/telemetry?id=dahua-nvr-1",
		"/api/nvr/channels/live?id=dahua-nvr-1",
		"/api/ptz/presets?id=dahua-nvr-1&channel=0",
		"/api/cloud-p2p?id=dahua-nvr-1",
		"/api/record-schedule?id=dahua-nvr-1&channel=0",
		"/api/audio?id=dahua-nvr-1&channel=0",
		"/api/osd-config?id=dahua-nvr-1&channel=0",
		"/api/privacy-mask?id=dahua-nvr-1&channel=0",
		"/api/motion?id=dahua-nvr-1&channel=0",
		"/api/exceptions?id=dahua-nvr-1",
		"/api/network-advanced?id=dahua-nvr-1",
		"/api/security?id=dahua-nvr-1",
		"/api/capabilities?id=dahua-nvr-1",
	}
	for _, p := range viewerGetPaths {
		r := doSmartPSSReq(t, h, "viewer", http.MethodGet, p, nil)
		if r.Code != http.StatusOK {
			t.Errorf("viewer GET %s = %d (%s), want 200", p, r.Code, r.Body.String())
		}
	}

	// 3. Viewer forbidden on Admin-only SmartPSS routes -> 403
	viewerDenied := []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodGet, "/api/smd?id=dahua-nvr-1&channel=0", nil},
		{http.MethodPost, "/api/smd", map[string]any{"id": "dahua-nvr-1", "enabled": true}},
		{http.MethodGet, "/api/deterrence?id=dahua-nvr-1&channel=0", nil},
		{http.MethodPost, "/api/deterrence", map[string]any{"id": "dahua-nvr-1", "target": "white_light", "enable": true}},
		{http.MethodGet, "/api/ptz/imou-extras?id=dahua-nvr-1&channel=0", nil},
		{http.MethodPost, "/api/ptz/imou-extras", map[string]any{"id": "dahua-nvr-1", "smartTrack": true}},
		{http.MethodPost, "/api/nvr/channels/discover", map[string]any{"id": "dahua-nvr-1"}},
		{http.MethodPost, "/api/nvr/channels/manage", map[string]any{"id": "dahua-nvr-1", "action": "delete", "channel": 0}},
		{http.MethodGet, "/api/device-logs?id=dahua-nvr-1", nil},
		{http.MethodGet, "/api/users-sessions?id=dahua-nvr-1", nil},
		{http.MethodPost, "/api/users-sessions/kick", map[string]any{"id": "dahua-nvr-1", "sessionId": 777}},
		{http.MethodPost, "/api/users-sessions/user", map[string]any{"id": "dahua-nvr-1", "action": "delete", "name": "op"}},
		{http.MethodPost, "/api/config/backup", map[string]any{"id": "dahua-nvr-1"}},
		{http.MethodPost, "/api/config/restore-safe", map[string]any{"id": "dahua-nvr-1", "confirm": "RESTORE_EXCEPT_NETWORK"}},
		{http.MethodPost, "/api/cloud-p2p", map[string]any{"id": "dahua-nvr-1", "enabled": false}},
		{http.MethodPost, "/api/storage/mode", map[string]any{"id": "dahua-nvr-1", "name": "/dev/sda", "workMode": "ReadOnly"}},
	}
	for _, tc := range viewerDenied {
		r := doSmartPSSReq(t, h, "viewer", tc.method, tc.path, tc.body)
		if r.Code != http.StatusForbidden {
			t.Errorf("viewer %s %s = %d, want 403", tc.method, tc.path, r.Code)
		}
	}
}

func TestSmartPSSAPI_AllEndpoints_ConfirmGuard_And_ZeroSecrets(t *testing.T) {
	fake := startFakeSrvDVRIP(t)
	srv := newSmartPSSTestServer(t, fake)
	h := srv.Handler()

	// 1. /api/storage/smart
	rec := doSmartPSSReq(t, h, "admin", http.MethodGet, "/api/storage/smart?id=dahua-nvr-1", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"temperatureC":62`) || !strings.Contains(rec.Body.String(), `"health":"critical"`) {
		t.Fatalf("GET /api/storage/smart = %d %s", rec.Code, rec.Body.String())
	}

	// 2. /api/system/telemetry
	rec = doSmartPSSReq(t, h, "admin", http.MethodGet, "/api/system/telemetry?id=dahua-nvr-1", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"cpuUsagePercent":42`) || !strings.Contains(rec.Body.String(), `"memoryUsedPercent":75`) {
		t.Fatalf("GET /api/system/telemetry = %d %s", rec.Code, rec.Body.String())
	}

	// 3. /api/smd GET & POST
	rec = doSmartPSSReq(t, h, "admin", http.MethodGet, "/api/smd?id=dahua-nvr-1&channel=0", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"supported":true`) {
		t.Fatalf("GET /api/smd = %d %s", rec.Code, rec.Body.String())
	}
	rec = doSmartPSSReq(t, h, "admin", http.MethodPost, "/api/smd", map[string]any{"id": "dahua-nvr-1", "channel": 0, "sensitivity": "High", "vehicle": true})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"vehicle":true`) {
		t.Fatalf("POST /api/smd = %d %s", rec.Code, rec.Body.String())
	}

	// 4. /api/deterrence GET & POST (white_light underscore)
	rec = doSmartPSSReq(t, h, "admin", http.MethodPost, "/api/deterrence", map[string]any{"id": "dahua-nvr-1", "channel": 0, "target": "white_light", "enable": true})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"lightOn":true`) {
		t.Fatalf("POST /api/deterrence = %d %s", rec.Code, rec.Body.String())
	}

	// 5. /api/ptz/imou-extras GET & POST + /api/ptz preset 250
	rec = doSmartPSSReq(t, h, "admin", http.MethodPost, "/api/ptz/imou-extras", map[string]any{"id": "dahua-nvr-1", "channel": 0, "lensMask": true})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"lensMask":true`) {
		t.Fatalf("POST /api/ptz/imou-extras = %d %s", rec.Code, rec.Body.String())
	}
	rec = doSmartPSSReq(t, h, "admin", http.MethodPost, "/api/ptz", map[string]any{"id": "dahua-nvr-1", "channel": 0, "code": "GotoPreset", "preset": 250})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/ptz preset 250 = %d %s", rec.Code, rec.Body.String())
	}
	fake.mu.Lock()
	if fake.lastPTZCode != "GotoPreset" || fake.lastPTZArg2 != 250 {
		t.Fatalf("PTZ preset 250 not forwarded: (%q, %d)", fake.lastPTZCode, fake.lastPTZArg2)
	}
	fake.mu.Unlock()

	// 6. /api/nvr/channels/live + discover + manage (ZERO secret leaks!)
	rec = doSmartPSSReq(t, h, "admin", http.MethodGet, "/api/nvr/channels/live?id=dahua-nvr-1", nil)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), testSmartPSSLeakSentinel) {
		t.Fatalf("GET /api/nvr/channels/live = %d %s", rec.Code, rec.Body.String())
	}
	rec = doSmartPSSReq(t, h, "admin", http.MethodPost, "/api/nvr/channels/discover", map[string]any{"id": "dahua-nvr-1"})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"192.168.1.99"`) {
		t.Fatalf("POST /api/nvr/channels/discover = %d %s", rec.Code, rec.Body.String())
	}
	rec = doSmartPSSReq(t, h, "admin", http.MethodPost, "/api/nvr/channels/manage", map[string]any{
		"id": "dahua-nvr-1", "action": "add", "channel": 1, "ip": "192.168.1.99", "username": "admin", "password": testSmartPSSCreateCred,
	})
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), testSmartPSSCreateCred) {
		t.Fatalf("POST /api/nvr/channels/manage = %d %s", rec.Code, rec.Body.String())
	}

	// 7. /api/device-logs (ZERO secret leaks!)
	rec = doSmartPSSReq(t, h, "admin", http.MethodGet, "/api/device-logs?id=dahua-nvr-1&limit=50", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"total":1`) || strings.Contains(rec.Body.String(), testSmartPSSLeakSentinel) {
		t.Fatalf("GET /api/device-logs = %d %s", rec.Code, rec.Body.String())
	}

	// 8. /api/users-sessions + kick + user (ZERO password hashes!)
	rec = doSmartPSSReq(t, h, "admin", http.MethodGet, "/api/users-sessions?id=dahua-nvr-1", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"sessions"`) || strings.Contains(rec.Body.String(), testSmartPSSLeakSentinel) {
		t.Fatalf("GET /api/users-sessions = %d %s", rec.Code, rec.Body.String())
	}
	rec = doSmartPSSReq(t, h, "admin", http.MethodPost, "/api/users-sessions/kick", map[string]any{"id": "dahua-nvr-1", "sessionId": 777})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/users-sessions/kick = %d %s", rec.Code, rec.Body.String())
	}
	rec = doSmartPSSReq(t, h, "admin", http.MethodPost, "/api/users-sessions/user", map[string]any{
		"id": "dahua-nvr-1", "action": "create", "name": "ops1", "password": testSmartPSSCreateCred, "group": "user",
	})
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), testSmartPSSCreateCred) {
		t.Fatalf("POST /api/users-sessions/user = %d %s", rec.Code, rec.Body.String())
	}

	// 9. /api/config/backup (metadata only, ZERO raw payload leak!)
	rec = doSmartPSSReq(t, h, "admin", http.MethodPost, "/api/config/backup", map[string]any{"id": "dahua-nvr-1"})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"sha256"`) || strings.Contains(rec.Body.String(), testSmartPSSLeakSentinel) {
		t.Fatalf("POST /api/config/backup = %d %s", rec.Code, rec.Body.String())
	}

	// 10. /api/config/restore-safe mandatory confirmation guard!
	for _, badConfirm := range []string{"", "YES", "RESTORE", "restore_except_network"} {
		r := doSmartPSSReq(t, h, "admin", http.MethodPost, "/api/config/restore-safe", map[string]any{"id": "dahua-nvr-1", "confirm": badConfirm})
		if r.Code != http.StatusBadRequest {
			t.Fatalf("restore-safe with confirm=%q returned %d, want 400", badConfirm, r.Code)
		}
	}
	fake.mu.Lock()
	if fake.restoreCalled {
		t.Fatal("restoreExcept must NOT be called before valid confirmation token")
	}
	fake.mu.Unlock()

	rec = doSmartPSSReq(t, h, "admin", http.MethodPost, "/api/config/restore-safe", map[string]any{
		"id": "dahua-nvr-1", "confirm": "RESTORE_EXCEPT_NETWORK",
	})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"preservedTables"`) {
		t.Fatalf("POST /api/config/restore-safe confirmed = %d %s", rec.Code, rec.Body.String())
	}

	// 11. /api/storage/mode alias + /api/device-time Zero-80 with DST
	rec = doSmartPSSReq(t, h, "admin", http.MethodPost, "/api/storage/mode", map[string]any{
		"id": "dahua-nvr-1", "name": "/dev/sda", "workMode": "ReadOnly",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/storage/mode = %d %s", rec.Code, rec.Body.String())
	}
	rec = doSmartPSSReq(t, h, "admin", http.MethodGet, "/api/device-time?id=dahua-nvr-1", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"timezoneIndex":12`) {
		t.Fatalf("GET /api/device-time = %d %s", rec.Code, rec.Body.String())
	}
}

func TestSmartPSSAPI_AuthorityDenied285278249(t *testing.T) {
	fake := startFakeSrvDVRIP(t)
	fake.mu.Lock()
	fake.authorityDenyTables["SSHD"] = true
	fake.authorityDenyMethods["userManager.getUserInfoAll"] = true
	fake.authorityDenyMethods["userManager.kickOut"] = true
	fake.mu.Unlock()

	srv := newSmartPSSTestServer(t, fake)
	h := srv.Handler()

	// GET degrades gracefully -> 200 with authorityLimited=true
	rec := doSmartPSSReq(t, h, "admin", http.MethodGet, "/api/security?id=dahua-nvr-1", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"authorityLimited":true`) {
		t.Fatalf("GET /api/security 285278249 = %d %s", rec.Code, rec.Body.String())
	}
	rec = doSmartPSSReq(t, h, "admin", http.MethodGet, "/api/users-sessions?id=dahua-nvr-1", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"authorityLimited":true`) {
		t.Fatalf("GET /api/users-sessions 285278249 = %d %s", rec.Code, rec.Body.String())
	}

	// Write denied by device -> 403 Forbidden
	rec = doSmartPSSReq(t, h, "admin", http.MethodPost, "/api/users-sessions/kick", map[string]any{"id": "dahua-nvr-1", "sessionId": 777})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("POST /api/users-sessions/kick 285278249 = %d, want 403", rec.Code)
	}
}

func TestNVRHealth_DiskSMARTAlerts(t *testing.T) {
	// 1. Cool & clean disk -> 0 alerts, stays healthy
	alerts, warn, crit := evaluateDiskHealthAlerts([]camera.HDDHealthInfo{
		{Name: "/dev/sda", TemperatureC: 42, Health: "healthy"},
	})
	if len(alerts) != 0 || warn || crit {
		t.Fatalf("cool disk got alerts=%v warn=%v crit=%v", alerts, warn, crit)
	}

	// 2. Warm disk (56°C) -> warning alert, elevates healthy -> warning
	alerts, warn, crit = evaluateDiskHealthAlerts([]camera.HDDHealthInfo{
		{Name: "/dev/sda", TemperatureC: 56, Health: "warning"},
	})
	if len(alerts) == 0 || !warn || crit {
		t.Fatalf("56C disk got alerts=%v warn=%v crit=%v", alerts, warn, crit)
	}
	rep := nvrHealthReport{Status: nvrhealth.StatusHealthy, DiskAlerts: alerts}
	applyDiskHealthToReport(&rep, warn, crit)
	if rep.Status != nvrhealth.StatusWarning {
		t.Fatalf("expected StatusWarning for 56C disk, got %s", rep.Status)
	}

	// 3. Overheating disk (62°C + reallocated sectors + CRC) -> critical alert, elevates -> critical
	alerts, warn, crit = evaluateDiskHealthAlerts([]camera.HDDHealthInfo{
		{Name: "/dev/sda", TemperatureC: 62, ReallocatedSectors: 3, CRCErrors: 5, Health: "critical"},
	})
	if len(alerts) < 3 || !crit {
		t.Fatalf("62C+bad disk got alerts=%v warn=%v crit=%v", alerts, warn, crit)
	}
	rep2 := nvrHealthReport{Status: nvrhealth.StatusHealthy, DiskAlerts: alerts}
	applyDiskHealthToReport(&rep2, warn, crit)
	if rep2.Status != nvrhealth.StatusCritical {
		t.Fatalf("expected StatusCritical for 62C disk, got %s", rep2.Status)
	}
}
