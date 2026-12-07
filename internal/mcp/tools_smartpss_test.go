package mcp

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
)

const (
	testMCPSmartPSSDahuaCred = "UnitTestMCPDahua#77"
	testMCPSmartPSSAddCred   = "UnitTestMCPChan#88"
	testMCPSmartPSSLeakHash  = "MCP_SECRET_HASH_NO_LEAK_777"
)

type fakeMCPDVRIP struct {
	ln   net.Listener
	host string
	port int

	mu                   sync.Mutex
	authorityDenyTables  map[string]bool
	authorityDenyMethods map[string]bool
	lastPTZCode          string
	lastPTZArg2          int
	kickedSession        int64
	lightState           string
	speakerState         string
	smartTrack           bool
	lensMask             bool
	tables               map[string]any
}

func startFakeMCPDVRIP(t *testing.T) *fakeMCPDVRIP {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen fake mcp dvrip: %v", err)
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

	s := &fakeMCPDVRIP{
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
			"Record":            []any{map[string]any{"Enable": true, "PreRecord": float64(5), "TimeSection": ts}},
			"RecordMode":        []any{map[string]any{"Mode": float64(1)}},
			"StorageGroup":      []any{map[string]any{"Name": "ReadWrite", "OverWrite": true}},
			"MediaGlobal":       map[string]any{"PacketLength": float64(30)},
			"Encode":            []any{map[string]any{"MainFormat": []any{map[string]any{"AudioEnable": true, "Audio": map[string]any{"Compression": "AAC"}}}, "ExtraFormat": []any{map[string]any{"AudioEnable": false, "Audio": map[string]any{"Compression": "G.711A"}}}}},
			"AudioInputVolume":  []any{float64(70)},
			"AudioOutputVolume": []any{float64(60)},
			"AudioInDenoise":    []any{map[string]any{"enable": true}},
			"AudioInput":        []any{map[string]any{"AudioSource": "Mic"}},
			"AudioDetect":       []any{map[string]any{"Enable": true, "AnomalyDetect": false, "AnomalySensitive": float64(50)}},
			"ChannelTitle":      []any{map[string]any{"Name": "Cua Kho"}},
			"VideoWidget":       []any{map[string]any{"ChannelTitle": map[string]any{"EncodeBlend": true, "Rect": []any{float64(400), float64(7000), float64(2400), float64(7600)}}, "TimeTitle": map[string]any{"EncodeBlend": true, "Rect": []any{float64(5200), float64(300), float64(7800), float64(900)}}, "FontSize": float64(32), "Covers": []any{map[string]any{"EncodeBlend": true, "Rect": []any{float64(1000), float64(1000), float64(2000), float64(2000)}}}}},
			"VideoWaterMark":    []any{map[string]any{"Enable": true, "String": "MCP-WM"}},
			"Locales":           map[string]any{"TimeFormat": "yyyy-MM-dd HH:mm:ss", "DSTEnable": false, "DSTBias": float64(60)},
			"NTP":               map[string]any{"Enable": true, "Address": "0.vn.pool.ntp.org", "Port": float64(123), "UpdatePeriod": float64(60), "TimeZone": float64(12)},
			"MotionDetect":      []any{map[string]any{"Enable": true, "Level": float64(4), "MotionDetectWindow": []any{map[string]any{"Sensitive": float64(80), "Region": region}}, "EventHandler": map[string]any{"RecordEnable": true, "LogEnable": true, "TimeSection": ts}}},
			"SmartMotionDetect": []any{map[string]any{"Enable": true, "Sensitivity": "High", "ObjectTypes": map[string]any{"Human": true, "Vehicle": true, "Animal": false}}},
			"StorageLowSpace":   map[string]any{"Enable": true, "EventHandler": map[string]any{"LogEnable": true}},
			"StorageFailure":    map[string]any{"Enable": true, "EventHandler": map[string]any{"LogEnable": true}},
			"NetAbort":          map[string]any{"Enable": true, "EventHandler": map[string]any{"LogEnable": true}},
			"IPConflict":        map[string]any{"Enable": true, "EventHandler": map[string]any{"LogEnable": true}},
			"LoginFailureAlarm": map[string]any{"Enable": true, "EventHandler": map[string]any{"LogEnable": true}},
			"VSP_PaaS":          map[string]any{"Enable": true, "Online": true, "Type": "easy4ip", "RsServerIP": "devaccess.easy4ipcloud.com"},
			"DVRIP":             map[string]any{"TCPPort": float64(37777)},
			"Web":               map[string]any{"Port": float64(80), "Enable": true},
			"RTSP":              map[string]any{"Port": float64(554), "Enable": true},
			"Network":           map[string]any{"DefaultInterface": "eth0", "eth0": map[string]any{"IPAddress": "192.168.1.250", "MTU": float64(1500)}},
			"UPnP":              map[string]any{"Enable": true},
			"General":           map[string]any{"MachineName": "MCP-NVR", "LockLoginEnable": true},
			"VSP_ONVIF":         map[string]any{"ServiceStart": true},
			"VSP_CGI":           map[string]any{"ServiceStart": false},
			"SSHD":              map[string]any{"Enable": false},
			"Telnet":            map[string]any{"Enable": false},
			"AccessFilter":      map[string]any{"Enable": false},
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

func cloneMCPAny(v any) any {
	b, _ := json.Marshal(v)
	var out any
	_ = json.Unmarshal(b, &out)
	return out
}

func (s *fakeMCPDVRIP) serveConn(c net.Conn) {
	defer c.Close()
	const sessID = uint32(0x40506070)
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
			body := []byte("Realm:Login to FAKE_MCP\r\nRandom:99887766\r\n\r\n")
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

func (s *fakeMCPDVRIP) handleRPC(method string, object int64, params map[string]any) (any, any, any) {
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
				return true, map[string]any{"table": cloneMCPAny(arr[idx])}, nil
			}
			return false, nil, map[string]any{"code": 268959744, "message": "bad idx"}
		}
		return true, map[string]any{"table": cloneMCPAny(tbl)}, nil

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
				arr[idx] = cloneMCPAny(params["table"])
				s.tables[base] = arr
				return true, nil, nil
			}
		}
		s.tables[base] = cloneMCPAny(params["table"])
		return true, nil, nil

	case "global.getCurrentTime":
		return true, map[string]any{"time": "2026-12-07 13:00:00"}, nil
	case "StorageDeviceManager.getDeviceInfos":
		return true, map[string]any{"infos": []any{
			map[string]any{"Name": "/dev/sda", "Module": "WD20PURZ", "SerialNo": "WD-MCP-1", "BUS": "SATA", "State": "Normal", "Capacity": float64(2 * 1024 * 1024 * 1024 * 1024)},
		}}, nil
	case "storage.getDeviceAllInfo":
		return true, map[string]any{"info": []any{
			map[string]any{"Name": "/dev/sda", "State": "Success", "Detail": []any{map[string]any{"Type": "ReadWrite", "TotalBytes": float64(2 * 1024 * 1024 * 1024 * 1024), "UsedBytes": float64(100 * 1024 * 1024 * 1024)}}},
		}}, nil
	case "devStorage.factory.instance":
		return float64(905), nil, nil
	case "devStorage.getSmartValue":
		return true, map[string]any{"info": []any{
			map[string]any{"ID": float64(194), "Name": "Temperature_Celsius", "RawValue": float64(57)},
			map[string]any{"ID": float64(9), "Name": "Power_On_Hours", "RawValue": float64(800)},
		}}, nil
	case "devStorage.destroy":
		return true, nil, nil
	case "recordManager.getStateAll":
		return true, map[string]any{"states": []any{map[string]any{"Main": map[string]any{"State": true}}}}, nil
	case "encode.getCaps":
		return true, map[string]any{"caps": map[string]any{}}, nil
	case "devVideoInput.getCapsEx":
		return true, map[string]any{"caps": map[string]any{"WideDynamicRange": true}}, nil
	case "devAudioEncode.getTypes":
		return true, map[string]any{"types": []any{"AAC", "G.711A"}}, nil
	case "magicBox.getCPUUsage":
		return true, map[string]any{"usage": float64(28)}, nil
	case "magicBox.getMemoryInfo":
		return true, map[string]any{"total": float64(512 * 1024 * 1024), "free": float64(300 * 1024 * 1024)}, nil
	case "magicBox.getSystemInfoNew":
		return true, map[string]any{"deviceType": "DHI-NVR2108", "serialNumber": "SN-MCP-99"}, nil
	case "magicBox.getSoftwareVersion":
		return true, map[string]any{"version": map[string]any{"Version": "V4.002.50"}}, nil
	case "magicBox.getUpTime":
		return true, map[string]any{"time": float64(7200)}, nil
	case "ptz.factory.instance":
		return float64(505), nil, nil
	case "ptz.start":
		s.lastPTZCode, _ = params["code"].(string)
		if v, ok := params["arg2"].(float64); ok {
			s.lastPTZArg2 = int(v)
		}
		return true, nil, nil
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
				"DeviceInfo": map[string]any{"Name": "NVR-Ch1", "Address": "192.168.1.60", "Port": float64(37777), "ProtocolType": "Private", "Vendor": "Dahua", "UserName": "admin", "Password": testMCPSmartPSSLeakHash},
			},
		}}, nil
	case "LogicDeviceManager.getCameraState":
		return true, map[string]any{"states": []any{map[string]any{"channel": float64(0), "connectionState": "Connected"}}}, nil
	case "LogicDeviceManager.getVideoInputChannels":
		return true, map[string]any{"channelCountInfo": map[string]any{"CurLocal": float64(0), "CurRemote": float64(1), "MaxTotal": float64(8)}}, nil
	case "LogicDeviceManager.addCamera", "LogicDeviceManager.setCamera", "LogicDeviceManager.deleteCameraByGroup":
		return true, nil, nil
	case "deviceDiscovery.factory.instance":
		return float64(605), nil, nil
	case "deviceDiscovery.ipScan":
		return true, map[string]any{"devices": []any{map[string]any{"Address": "192.168.1.77", "Port": float64(37777), "Vendor": "Imou", "DeviceType": "IPC-A32EP"}}}, nil
	case "deviceDiscovery.destroy":
		return true, nil, nil
	case "log.getCaps":
		return true, map[string]any{"caps": map[string]any{"MaxSize": float64(200)}}, nil
	case "log.factory.instance":
		return float64(805), nil, nil
	case "log.startFind":
		return true, map[string]any{"token": float64(1)}, nil
	case "log.getCount":
		return true, map[string]any{"count": float64(1)}, nil
	case "log.doFind":
		return true, map[string]any{"found": float64(1), "items": []any{
			map[string]any{"Id": float64(1), "Time": "2026-12-07 12:30:00", "Type": "Config", "User": "admin", "Detail": map[string]any{"Table": "Record", "Password": testMCPSmartPSSLeakHash}},
		}}, nil
	case "log.stopFind", "log.destroy":
		return true, nil, nil
	case "userManager.getUserInfoAll":
		return true, map[string]any{"users": []any{map[string]any{"Id": float64(1), "Name": "admin", "Group": "admin", "Password": testMCPSmartPSSLeakHash}}}, nil
	case "userManager.getGroupInfoAll":
		return true, map[string]any{"groups": []any{map[string]any{"Name": "admin"}}}, nil
	case "userManager.getActiveUserInfoAll":
		return true, map[string]any{"users": []any{map[string]any{"Id": float64(888), "Name": "admin", "ClientAddress": "192.168.1.9", "ClientType": "DVRIP", "LoginTime": "2026-12-07 12:00:00"}}}, nil
	case "userManager.kickOut":
		if id, ok := params["id"].(float64); ok {
			s.kickedSession = int64(id)
		}
		return true, nil, nil
	}
	return false, nil, map[string]any{"code": 268959744, "message": "unknown " + method}
}

func newMCPSmartPSSTestEnv(t *testing.T, fake *fakeMCPDVRIP) *Server {
	t.Helper()
	cfg := config.Default()
	cfg.Defaults.TimeoutSeconds = 5
	inv, err := config.LoadInventory(t.TempDir() + "/cameras.yaml")
	if err != nil {
		t.Fatalf("LoadInventory: %v", err)
	}
	if err := inv.Upsert(config.Device{
		ID:       "dahua-mcp-1",
		Name:     "Dahua MCP NVR",
		Vendor:   config.VendorDahua,
		Host:     fake.host,
		Port:     fake.port,
		Username: "admin",
		Password: testMCPSmartPSSDahuaCred,
		IsNVR:    true,
	}); err != nil {
		t.Fatalf("Upsert: %v", err)
	}
	return NewServer(&cfg, inv, nil)
}

func TestMCPSmartPSS_All14NewTools_And_SharedIVMSOnDahua(t *testing.T) {
	fake := startFakeMCPDVRIP(t)
	srv := newMCPSmartPSSTestEnv(t, fake)

	// 1. kspcam_get_hdd_smart
	out := callMCPToolOK(t, srv, "kspcam_get_hdd_smart", map[string]any{"id": "dahua-mcp-1"})
	if !strings.Contains(out, `"temperatureC":57`) || !strings.Contains(out, `"health":"warning"`) {
		t.Fatalf("kspcam_get_hdd_smart unexpected output: %s", out)
	}

	// 2. kspcam_get_system_telemetry
	out = callMCPToolOK(t, srv, "kspcam_get_system_telemetry", map[string]any{"id": "dahua-mcp-1"})
	if !strings.Contains(out, `"cpuUsagePercent":28`) || !strings.Contains(out, `"firmwareVersion":"V4.002.50"`) {
		t.Fatalf("kspcam_get_system_telemetry unexpected output: %s", out)
	}

	// 3 & 4. kspcam_get_smd + kspcam_set_smd
	out = callMCPToolOK(t, srv, "kspcam_get_smd", map[string]any{"id": "dahua-mcp-1", "channel": 0})
	if !strings.Contains(out, `"supported":true`) || !strings.Contains(out, `"human":true`) {
		t.Fatalf("kspcam_get_smd unexpected output: %s", out)
	}
	out = callMCPToolOK(t, srv, "kspcam_set_smd", map[string]any{"id": "dahua-mcp-1", "channel": 0, "sensitivity": "Low", "animal": true})
	if !strings.Contains(out, `"animal":true`) || !strings.Contains(out, `"Low"`) {
		t.Fatalf("kspcam_set_smd unexpected output: %s", out)
	}

	// 5 & 6. kspcam_get_deterrence + kspcam_trigger_deterrence
	out = callMCPToolOK(t, srv, "kspcam_get_deterrence", map[string]any{"id": "dahua-mcp-1", "channel": 0})
	if !strings.Contains(out, `"supportedLight":true`) || !strings.Contains(out, `"supportedSpeaker":true`) {
		t.Fatalf("kspcam_get_deterrence unexpected output: %s", out)
	}
	out = callMCPToolOK(t, srv, "kspcam_trigger_deterrence", map[string]any{"id": "dahua-mcp-1", "channel": 0, "target": "white_light", "enable": true})
	if !strings.Contains(out, `"lightOn":true`) {
		t.Fatalf("kspcam_trigger_deterrence unexpected output: %s", out)
	}

	// 7 & 8. kspcam_get_imou_ptz_extras + kspcam_set_imou_ptz_extras
	out = callMCPToolOK(t, srv, "kspcam_get_imou_ptz_extras", map[string]any{"id": "dahua-mcp-1", "channel": 0})
	if !strings.Contains(out, `"supportedSmartTrack":true`) || !strings.Contains(out, `"smartTrack":true`) {
		t.Fatalf("kspcam_get_imou_ptz_extras unexpected output: %s", out)
	}
	out = callMCPToolOK(t, srv, "kspcam_set_imou_ptz_extras", map[string]any{"id": "dahua-mcp-1", "channel": 0, "lensMask": true})
	if !strings.Contains(out, `"lensMask":true`) {
		t.Fatalf("kspcam_set_imou_ptz_extras unexpected output: %s", out)
	}

	// 9, 10, 11. NVR channels live + discover + manage (ZERO secret leaks!)
	out = callMCPToolOK(t, srv, "kspcam_get_nvr_channels_live", map[string]any{"id": "dahua-mcp-1"})
	if !strings.Contains(out, `"totalChannels":8`) || strings.Contains(out, testMCPSmartPSSLeakHash) {
		t.Fatalf("kspcam_get_nvr_channels_live unexpected/leaked: %s", out)
	}
	out = callMCPToolOK(t, srv, "kspcam_discover_nvr_lan", map[string]any{"id": "dahua-mcp-1", "ipBegin": "192.168.1.1", "ipEnd": "192.168.1.254"})
	if !strings.Contains(out, `"192.168.1.77"`) {
		t.Fatalf("kspcam_discover_nvr_lan unexpected output: %s", out)
	}
	out = callMCPToolOK(t, srv, "kspcam_manage_nvr_channel", map[string]any{
		"id": "dahua-mcp-1", "action": "add", "channel": 1, "ip": "192.168.1.77", "username": "admin", "password": testMCPSmartPSSAddCred,
	})
	if strings.Contains(out, testMCPSmartPSSAddCred) {
		t.Fatalf("kspcam_manage_nvr_channel echoed secret: %s", out)
	}

	// 12. kspcam_query_device_logs (ZERO secret leaks!)
	out = callMCPToolOK(t, srv, "kspcam_query_device_logs", map[string]any{"id": "dahua-mcp-1", "limit": 20})
	if !strings.Contains(out, `"total":1`) || strings.Contains(out, testMCPSmartPSSLeakHash) {
		t.Fatalf("kspcam_query_device_logs unexpected/leaked: %s", out)
	}

	// 13 & 14. kspcam_get_users_sessions + kspcam_kick_session (ZERO password hashes!)
	out = callMCPToolOK(t, srv, "kspcam_get_users_sessions", map[string]any{"id": "dahua-mcp-1"})
	if !strings.Contains(out, `"sessions"`) || strings.Contains(out, testMCPSmartPSSLeakHash) {
		t.Fatalf("kspcam_get_users_sessions unexpected/leaked: %s", out)
	}
	callMCPToolOK(t, srv, "kspcam_kick_session", map[string]any{"id": "dahua-mcp-1", "sessionId": 888})
	fake.mu.Lock()
	if fake.kickedSession != 888 {
		t.Fatalf("expected kickedSession=888, got %d", fake.kickedSession)
	}
	fake.mu.Unlock()

	// Verify shared iVMS MCP tools ALSO work cleanly on Dahua!
	callMCPToolOK(t, srv, "kspcam_get_record_schedule", map[string]any{"id": "dahua-mcp-1"})
	callMCPToolOK(t, srv, "kspcam_get_audio", map[string]any{"id": "dahua-mcp-1"})
	callMCPToolOK(t, srv, "kspcam_get_osd_config", map[string]any{"id": "dahua-mcp-1"})
	callMCPToolOK(t, srv, "kspcam_get_privacy_mask", map[string]any{"id": "dahua-mcp-1"})
	callMCPToolOK(t, srv, "kspcam_get_motion", map[string]any{"id": "dahua-mcp-1"})
	callMCPToolOK(t, srv, "kspcam_get_exceptions", map[string]any{"id": "dahua-mcp-1"})
	callMCPToolOK(t, srv, "kspcam_get_ezviz_cloud", map[string]any{"id": "dahua-mcp-1"})
	callMCPToolOK(t, srv, "kspcam_get_network_advanced", map[string]any{"id": "dahua-mcp-1"})
	callMCPToolOK(t, srv, "kspcam_get_security", map[string]any{"id": "dahua-mcp-1"})
	callMCPToolOK(t, srv, "kspcam_get_capabilities", map[string]any{"id": "dahua-mcp-1"})
	callMCPToolOK(t, srv, "kspcam_get_device_time", map[string]any{"id": "dahua-mcp-1"})

	// Dahua PTZ preset 200 succeeds via kspcam_ptz_preset!
	callMCPToolOK(t, srv, "kspcam_ptz_preset", map[string]any{"id": "dahua-mcp-1", "code": "GotoPreset", "preset": 200})
	fake.mu.Lock()
	if fake.lastPTZCode != "GotoPreset" || fake.lastPTZArg2 != 200 {
		t.Fatalf("Dahua PTZ preset 200 = (%q, %d), want (GotoPreset, 200)", fake.lastPTZCode, fake.lastPTZArg2)
	}
	fake.mu.Unlock()
}

func TestMCPSmartPSS_ValidationAndAuthority285278249(t *testing.T) {
	fake := startFakeMCPDVRIP(t)
	fake.mu.Lock()
	fake.authorityDenyTables["SSHD"] = true
	fake.authorityDenyMethods["userManager.getUserInfoAll"] = true
	fake.mu.Unlock()

	srv := newMCPSmartPSSTestEnv(t, fake)

	// Graceful 285278249 degradation on GET tools
	out := callMCPToolOK(t, srv, "kspcam_get_users_sessions", map[string]any{"id": "dahua-mcp-1"})
	if !strings.Contains(out, `"authorityLimited":true`) {
		t.Fatalf("expected authorityLimited=true, got %s", out)
	}
	out = callMCPToolOK(t, srv, "kspcam_get_security", map[string]any{"id": "dahua-mcp-1"})
	if !strings.Contains(out, `"authorityLimited":true`) {
		t.Fatalf("expected authorityLimited=true on security, got %s", out)
	}

	// Input validation error guards
	badCalls := []struct {
		name string
		args string
	}{
		{"kspcam_kick_session", `{"id":"dahua-mcp-1","sessionId":0}`},
		{"kspcam_trigger_deterrence", `{"id":"dahua-mcp-1","target":"white_light"}`},
		{"kspcam_set_imou_ptz_extras", `{"id":"dahua-mcp-1"}`},
		{"kspcam_manage_nvr_channel", `{"id":"dahua-mcp-1","action":"wipe","channel":0}`},
		{"kspcam_query_device_logs", `{"id":"dahua-mcp-1","start":"not-a-time"}`},
		{"kspcam_ptz_preset", `{"id":"dahua-mcp-1","code":"GotoPreset","preset":301}`},
	}
	for _, bc := range badCalls {
		res, err := srv.Registry().Call(context.Background(), bc.name, []byte(bc.args))
		if err == nil || !res.IsError {
			t.Errorf("%s(%s) expected error, got res=%+v err=%v", bc.name, bc.args, res, err)
		}
	}
}
