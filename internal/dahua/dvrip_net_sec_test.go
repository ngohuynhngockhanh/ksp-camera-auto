package dahua

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"sync"
	"testing"
	"time"
)

const nvrsysTestFixtureCred = "fixture-cred-9x"

type nvrsysMockReq struct {
	ID     int             `json:"id"`
	Method string          `json:"method"`
	Object int64           `json:"object"`
	Params json.RawMessage `json:"params"`
}

type nvrsysMockHandler func(req nvrsysMockReq) (result any, params any, rpcErr any)

type nvrsysMockServer struct {
	ln      net.Listener
	mu      sync.Mutex
	handler nvrsysMockHandler
	calls   []nvrsysMockReq
}

func startNVRSysMockServer(t *testing.T, h nvrsysMockHandler) (*nvrsysMockServer, *Client) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	srv := &nvrsysMockServer{ln: ln, handler: h}
	t.Cleanup(func() { _ = ln.Close() })
	go srv.serve()

	cli, err := Dial(ln.Addr().String(), "admin", nvrsysTestFixtureCred, 3*time.Second)
	if err != nil {
		t.Fatalf("Dial mock server: %v", err)
	}
	t.Cleanup(func() { _ = cli.Close() })
	return srv, cli
}

func (s *nvrsysMockServer) serve() {
	for {
		c, err := s.ln.Accept()
		if err != nil {
			return
		}
		go s.handle(c)
	}
}

func (s *nvrsysMockServer) handle(c net.Conn) {
	defer c.Close()
	hdr := make([]byte, headerLen)
	const sessID = uint32(0x2468ace0)

	for {
		if _, err := io.ReadFull(c, hdr); err != nil {
			return
		}
		magic := binary.BigEndian.Uint32(hdr[0:4])
		chunkLen := binary.LittleEndian.Uint32(hdr[4:8])
		payload := make([]byte, chunkLen)
		if chunkLen > 0 {
			if _, err := io.ReadFull(c, payload); err != nil {
				return
			}
		}

		switch magic {
		case 0xa0010000:
			body := []byte("Realm:Login to MOCKNVRSYS\r\nRandom:99887766\r\n\r\n")
			rh := make([]byte, headerLen)
			binary.BigEndian.PutUint32(rh[0:4], 0xb0000000)
			binary.LittleEndian.PutUint32(rh[4:8], uint32(len(body)))
			_, _ = c.Write(append(rh, body...))
		case 0xa0050000:
			rh := make([]byte, headerLen)
			binary.BigEndian.PutUint32(rh[0:4], 0xb0000000)
			rh[9] = 0x08
			binary.LittleEndian.PutUint32(rh[16:20], sessID)
			_, _ = c.Write(rh)
		case 0xf6000000:
			var req nvrsysMockReq
			_ = json.Unmarshal(bytesTrimNull(payload), &req)

			s.mu.Lock()
			s.calls = append(s.calls, req)
			h := s.handler
			s.mu.Unlock()

			res, params, rpcErr := h(req)
			env := map[string]any{
				"id":      req.ID,
				"session": sessID,
				"result":  res,
			}
			if params != nil {
				env["params"] = params
			}
			if rpcErr != nil {
				env["error"] = rpcErr
			}
			body, _ := json.Marshal(env)
			rh := make([]byte, headerLen)
			binary.BigEndian.PutUint32(rh[0:4], 0xf6000000)
			binary.LittleEndian.PutUint32(rh[4:8], uint32(len(body)))
			binary.LittleEndian.PutUint32(rh[8:12], uint32(req.ID))
			binary.LittleEndian.PutUint32(rh[16:20], uint32(len(body)))
			binary.LittleEndian.PutUint32(rh[24:28], sessID)
			if _, err := c.Write(append(rh, body...)); err != nil {
				return
			}
		}
	}
}

func (s *nvrsysMockServer) recordedMethods() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, len(s.calls))
	for i, c := range s.calls {
		out[i] = c.Method
	}
	return out
}

func nvrsysBoolPtr(b bool) *bool    { return &b }
func nvrsysIntPtr(v int) *int       { return &v }
func nvrsysStrPtr(s string) *string { return &s }

func nvrsysDeepCloneMap(src map[string]any) map[string]any {
	raw, _ := json.Marshal(src)
	var dst map[string]any
	_ = json.Unmarshal(raw, &dst)
	return dst
}

func TestGetAndSetCloudP2P(t *testing.T) {
	var mu sync.Mutex
	tables := map[string]map[string]any{
		"VSP_PaaS": {
			"Enable":     true,
			"Online":     true,
			"DevBind":    true,
			"Type":       "easy4ip",
			"RsServerIP": "devaccess.easy4ipcloud.com",
			"TimeSync":   true,
			"UUID":       "keep-me-lossless",
		},
		"T2UServer": {
			"Enable": false,
			"Port":   8800,
		},
	}

	_, cli := startNVRSysMockServer(t, func(req nvrsysMockReq) (any, any, any) {
		mu.Lock()
		defer mu.Unlock()
		switch req.Method {
		case "configManager.getConfig":
			var p struct {
				Name string `json:"name"`
			}
			_ = json.Unmarshal(req.Params, &p)
			if tbl, ok := tables[p.Name]; ok {
				return true, map[string]any{"table": nvrsysDeepCloneMap(tbl)}, nil
			}
			return false, nil, map[string]any{"code": 268632064, "message": "not found"}
		case "configManager.setConfig":
			var p struct {
				Name  string         `json:"name"`
				Table map[string]any `json:"table"`
			}
			_ = json.Unmarshal(req.Params, &p)
			tables[p.Name] = nvrsysDeepCloneMap(p.Table)
			return true, nil, nil
		}
		return false, nil, map[string]any{"code": 1, "message": "unexpected"}
	})

	ctx := context.Background()
	got, err := cli.GetCloudP2P(ctx)
	if err != nil {
		t.Fatalf("GetCloudP2P: %v", err)
	}
	if !got.Enable || !got.Online || !got.DevBind || got.Type != "easy4ip" ||
		got.RsServerIP != "devaccess.easy4ipcloud.com" || !got.TimeSync || got.T2UEnable ||
		!got.HasVSPPaaS || !got.HasT2UServer {
		t.Fatalf("unexpected GetCloudP2P result: %+v", got)
	}

	// Update VSP_PaaS + T2UServer cleanly and verify untouched keys survive.
	updated, err := cli.SetCloudP2P(ctx, CloudP2PUpdate{
		Enable:     nvrsysBoolPtr(false),
		Type:       nvrsysStrPtr("lechange"),
		RsServerIP: nvrsysStrPtr("cloud.imoulife.com"),
		TimeSync:   nvrsysBoolPtr(false),
		T2UEnable:  nvrsysBoolPtr(true),
	})
	if err != nil {
		t.Fatalf("SetCloudP2P: %v", err)
	}
	if updated.Enable || updated.Type != "lechange" || updated.RsServerIP != "cloud.imoulife.com" ||
		updated.TimeSync || !updated.T2UEnable {
		t.Fatalf("unexpected updated CloudP2P: %+v", updated)
	}

	mu.Lock()
	if tables["VSP_PaaS"]["UUID"] != "keep-me-lossless" {
		t.Errorf("VSP_PaaS.UUID clobbered: %v", tables["VSP_PaaS"]["UUID"])
	}
	if anyInt(tables["T2UServer"]["Port"]) != 8800 {
		t.Errorf("T2UServer.Port clobbered: %v", tables["T2UServer"]["Port"])
	}
	mu.Unlock()

	// Reject invalid Cloud Type.
	if _, err := cli.SetCloudP2P(ctx, CloudP2PUpdate{Type: nvrsysStrPtr("unknowncloud")}); err == nil {
		t.Fatalf("expected validation error for invalid cloud type")
	}
}

func TestCloudP2P_T2UFallbackWhenVSPMissing(t *testing.T) {
	var mu sync.Mutex
	t2u := map[string]any{"Enable": false}

	_, cli := startNVRSysMockServer(t, func(req nvrsysMockReq) (any, any, any) {
		mu.Lock()
		defer mu.Unlock()
		switch req.Method {
		case "configManager.getConfig":
			var p struct {
				Name string `json:"name"`
			}
			_ = json.Unmarshal(req.Params, &p)
			if p.Name == "T2UServer" {
				return true, map[string]any{"table": nvrsysDeepCloneMap(t2u)}, nil
			}
			return false, nil, map[string]any{"code": 268632064, "message": "table not found"}
		case "configManager.setConfig":
			var p struct {
				Name  string         `json:"name"`
				Table map[string]any `json:"table"`
			}
			_ = json.Unmarshal(req.Params, &p)
			if p.Name == "T2UServer" {
				t2u = nvrsysDeepCloneMap(p.Table)
				return true, nil, nil
			}
		}
		return false, nil, map[string]any{"code": 1, "message": "unsupported"}
	})

	got, err := cli.SetCloudP2P(context.Background(), CloudP2PUpdate{Enable: nvrsysBoolPtr(true)})
	if err != nil {
		t.Fatalf("SetCloudP2P T2U fallback: %v", err)
	}
	if !got.T2UEnable || !got.Enable || got.HasVSPPaaS || !got.HasT2UServer {
		t.Fatalf("unexpected fallback result: %+v", got)
	}
}

func TestGetAndSetNetworkAdvancedDVRIP(t *testing.T) {
	var mu sync.Mutex
	tables := map[string]map[string]any{
		"DVRIP": {"TCPPort": 37777, "UDPPort": 37778, "MaxConnections": 10},
		"Web":   {"Enable": true, "Port": 81},
		"Https": {"Enable": false, "Port": 443},
		"RTSP":  {"Enable": true, "Port": 554},
		"Network": {
			"DefaultInterface": "eth0",
			"eth0": map[string]any{
				"IPAddress":      "192.168.1.190",
				"SubnetMask":     "255.255.255.0",
				"DefaultGateway": "192.168.1.1",
				"MTU":            1500,
			},
		},
		"UPnP": {"Enable": true, "Mode": "Manual"},
	}

	_, cli := startNVRSysMockServer(t, func(req nvrsysMockReq) (any, any, any) {
		mu.Lock()
		defer mu.Unlock()
		switch req.Method {
		case "configManager.getConfig":
			var p struct {
				Name string `json:"name"`
			}
			_ = json.Unmarshal(req.Params, &p)
			if tbl, ok := tables[p.Name]; ok {
				return true, map[string]any{"table": nvrsysDeepCloneMap(tbl)}, nil
			}
		case "configManager.setConfig":
			var p struct {
				Name  string         `json:"name"`
				Table map[string]any `json:"table"`
			}
			_ = json.Unmarshal(req.Params, &p)
			tables[p.Name] = nvrsysDeepCloneMap(p.Table)
			return true, nil, nil
		case "netApp.getUPnPStatus":
			return true, map[string]any{
				"working": true,
				"innerIP": "192.168.1.190",
				"outerIP": "203.0.113.55",
				"portMap": []map[string]any{
					{"ServiceName": "TCP", "Protocol": "TCP", "InnerPort": 37777, "OuterPort": 37777, "Status": "OK"},
				},
			}, nil
		}
		return false, nil, map[string]any{"code": 1, "message": "not found"}
	})

	ctx := context.Background()
	got, err := cli.GetNetworkAdvancedDVRIP(ctx)
	if err != nil {
		t.Fatalf("GetNetworkAdvancedDVRIP: %v", err)
	}
	if got.TCPPort != 37777 || got.WebPort != 81 || !got.WebEnable || got.HTTPSPort != 443 ||
		got.HTTPSEnable || got.RTSPPort != 554 || !got.RTSPEnable || got.DefaultInterface != "eth0" ||
		got.MTU != 1500 || !got.UPnPEnable || !got.UPnPWorking || got.UPnPOuterIP != "203.0.113.55" ||
		len(got.UPnPMappings) != 1 || got.UPnPMappings[0].OuterPort != 37777 {
		t.Fatalf("unexpected NetworkAdvancedDVRIP: %+v", got)
	}

	// Non-port update: RebootRecommended should remain false and IP/Gateway untouched.
	upd1, err := cli.SetNetworkAdvancedDVRIP(ctx, NetworkAdvancedDVRIPUpdate{
		MTU:        nvrsysIntPtr(1400),
		UPnPEnable: nvrsysBoolPtr(false),
	})
	if err != nil {
		t.Fatalf("SetNetworkAdvancedDVRIP MTU/UPnP: %v", err)
	}
	if upd1.MTU != 1400 || upd1.UPnPEnable || upd1.RebootRecommended {
		t.Fatalf("unexpected upd1: %+v", upd1)
	}
	mu.Lock()
	eth0 := tables["Network"]["eth0"].(map[string]any)
	if eth0["IPAddress"] != "192.168.1.190" || tables["UPnP"]["Mode"] != "Manual" {
		t.Errorf("lossless RMW failed: eth0=%v upnp=%v", eth0, tables["UPnP"])
	}
	mu.Unlock()

	// Port update: RebootRecommended should become true.
	upd2, err := cli.SetNetworkAdvancedDVRIP(ctx, NetworkAdvancedDVRIPUpdate{
		WebPort:     nvrsysIntPtr(8081),
		HTTPSPort:   nvrsysIntPtr(8443),
		HTTPSEnable: nvrsysBoolPtr(true),
		RTSPPort:    nvrsysIntPtr(8554),
	})
	if err != nil {
		t.Fatalf("SetNetworkAdvancedDVRIP ports: %v", err)
	}
	if upd2.WebPort != 8081 || upd2.HTTPSPort != 8443 || !upd2.HTTPSEnable || upd2.RTSPPort != 8554 || !upd2.RebootRecommended {
		t.Fatalf("unexpected upd2: %+v", upd2)
	}

	// Validation errors.
	if _, err := cli.SetNetworkAdvancedDVRIP(ctx, NetworkAdvancedDVRIPUpdate{RTSPPort: nvrsysIntPtr(70000)}); err == nil {
		t.Error("expected error for invalid RTSP port")
	}
	if _, err := cli.SetNetworkAdvancedDVRIP(ctx, NetworkAdvancedDVRIPUpdate{MTU: nvrsysIntPtr(200)}); err == nil {
		t.Error("expected error for invalid MTU")
	}
}

func TestGetAndSetSecurityDVRIP_AuthorityDegradation(t *testing.T) {
	var mu sync.Mutex
	isNonAdmin := true
	tables := map[string]map[string]any{
		"General": {
			"MachineName":       "NVR-Main",
			"LockLoginEnable":   true,
			"LockLoginTimes":    5,
			"LoginFailLockTime": 1800,
			"LocalNo":           8,
		},
		"VSP_ONVIF":    {"ServiceStart": true},
		"VSP_CGI":      {"ServiceStart": true},
		"SSHD":         {"Enable": false},
		"Telnet":       {"Enable": false},
		"AccessFilter": {"Enable": true, "Type": "WhiteList"},
	}

	_, cli := startNVRSysMockServer(t, func(req nvrsysMockReq) (any, any, any) {
		mu.Lock()
		defer mu.Unlock()
		switch req.Method {
		case "configManager.getConfig":
			var p struct {
				Name string `json:"name"`
			}
			_ = json.Unmarshal(req.Params, &p)
			if isNonAdmin && (p.Name == "SSHD" || p.Name == "Telnet" || p.Name == "AccessFilter") {
				return false, nil, map[string]any{"code": DVRIPCodeAuthorityDenied, "message": "Authority:check failure"}
			}
			if tbl, ok := tables[p.Name]; ok {
				return true, map[string]any{"table": nvrsysDeepCloneMap(tbl)}, nil
			}
		case "configManager.setConfig":
			var p struct {
				Name  string         `json:"name"`
				Table map[string]any `json:"table"`
			}
			_ = json.Unmarshal(req.Params, &p)
			if isNonAdmin {
				return false, nil, map[string]any{"code": DVRIPCodeAuthorityDenied, "message": "Authority:check failure"}
			}
			tables[p.Name] = nvrsysDeepCloneMap(p.Table)
			return true, nil, nil
		}
		return false, nil, map[string]any{"code": 1, "message": "unexpected"}
	})

	ctx := context.Background()

	// Non-admin GET gracefully degrades on 285278249 instead of failing.
	sec, err := cli.GetSecurityDVRIP(ctx)
	if err != nil {
		t.Fatalf("GetSecurityDVRIP non-admin should degrade gracefully, got error: %v", err)
	}
	if sec.MachineName != "NVR-Main" || !sec.LockLoginEnable || sec.LockLoginTimes != 5 ||
		sec.LoginFailLockTime != 1800 || !sec.ONVIFEnable || !sec.CGIEnable {
		t.Fatalf("unexpected readable security fields: %+v", sec)
	}
	if !sec.AuthorityLimited || len(sec.DeniedTables) != 3 {
		t.Fatalf("expected AuthorityLimited=true and 3 denied tables, got: %+v", sec)
	}

	// Non-admin SET must return ErrDVRIPAuthorityDenied.
	if _, err := cli.SetSecurityDVRIP(ctx, SecurityDVRIPUpdate{ONVIFEnable: nvrsysBoolPtr(false)}); !errors.Is(err, ErrDVRIPAuthorityDenied) {
		t.Fatalf("expected ErrDVRIPAuthorityDenied on non-admin write, got: %v", err)
	}

	// Switch to admin and verify full RMW write & readback.
	mu.Lock()
	isNonAdmin = false
	mu.Unlock()

	updated, err := cli.SetSecurityDVRIP(ctx, SecurityDVRIPUpdate{
		MachineName:        nvrsysStrPtr("NVR-Hardened"),
		LockLoginTimes:     nvrsysIntPtr(3),
		LoginFailLockTime:  nvrsysIntPtr(900),
		ONVIFEnable:        nvrsysBoolPtr(false),
		CGIEnable:          nvrsysBoolPtr(false),
		SSHEnable:          nvrsysBoolPtr(false),
		TelnetEnable:       nvrsysBoolPtr(false),
		AccessFilterEnable: nvrsysBoolPtr(true),
	})
	if err != nil {
		t.Fatalf("SetSecurityDVRIP admin: %v", err)
	}
	if updated.MachineName != "NVR-Hardened" || updated.LockLoginTimes != 3 ||
		updated.LoginFailLockTime != 900 || updated.ONVIFEnable || updated.CGIEnable ||
		!updated.AccessFilterEnable || updated.AccessFilterType != "WhiteList" || updated.AuthorityLimited {
		t.Fatalf("unexpected updated SecurityDVRIP: %+v", updated)
	}

	mu.Lock()
	if anyInt(tables["General"]["LocalNo"]) != 8 {
		t.Errorf("General.LocalNo clobbered: %v", tables["General"]["LocalNo"])
	}
	mu.Unlock()

	// Validation error checks.
	if _, err := cli.SetSecurityDVRIP(ctx, SecurityDVRIPUpdate{LockLoginTimes: nvrsysIntPtr(0)}); err == nil {
		t.Error("expected error for LockLoginTimes=0")
	}
	if _, err := cli.SetSecurityDVRIP(ctx, SecurityDVRIPUpdate{LoginFailLockTime: nvrsysIntPtr(5)}); err == nil {
		t.Error("expected error for LoginFailLockTime=5")
	}
}

func TestGetSystemTelemetry(t *testing.T) {
	_, cli := startNVRSysMockServer(t, func(req nvrsysMockReq) (any, any, any) {
		switch req.Method {
		case "magicBox.getCPUUsage":
			return true, map[string]any{"usage": 69}, nil
		case "magicBox.getMemoryInfo":
			// 554 MB total, 101 MB free in bytes (matching live 4.20 NVR).
			return true, map[string]any{"total": 580911104, "free": 105906176}, nil
		case "magicBox.getSystemInfoNew":
			return true, map[string]any{
				"processor":       "SSC377DE",
				"deviceType":      "DHI-NVR4232-4KS3",
				"hardwareVersion": "1.00",
				"serialNumber":    "SN1234567890",
				"hasRTC":          true,
			}, nil
		}
		return false, nil, map[string]any{"code": 1, "message": "not found"}
	})

	tel, err := cli.GetSystemTelemetry(context.Background())
	if err != nil {
		t.Fatalf("GetSystemTelemetry: %v", err)
	}
	if !tel.HasCPUUsage || tel.CPUUsagePercent != 69 {
		t.Errorf("CPU = %d (has=%v), want 69", tel.CPUUsagePercent, tel.HasCPUUsage)
	}
	if !tel.HasMemoryInfo || tel.MemoryTotalMB != 554 || tel.MemoryFreeMB != 101 || tel.MemoryUsedMB != 453 {
		t.Errorf("Memory = total:%d free:%d used:%d, want 554/101/453", tel.MemoryTotalMB, tel.MemoryFreeMB, tel.MemoryUsedMB)
	}
	if tel.Processor != "SSC377DE" || tel.DeviceType != "DHI-NVR4232-4KS3" || !tel.HasRTC {
		t.Errorf("SysInfo = %+v", tel)
	}

	// Verify canceled context returns immediately.
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := cli.GetSystemTelemetry(cctx); !errors.Is(err, context.Canceled) {
		t.Errorf("expected context.Canceled, got: %v", err)
	}
}

func TestGetSystemTelemetry_KiBAndFallback(t *testing.T) {
	_, cli := startNVRSysMockServer(t, func(req nvrsysMockReq) (any, any, any) {
		switch req.Method {
		case "magicBox.getCPUUsage":
			return 43, nil, nil
		case "magicBox.getMemoryInfo":
			// KiB variant: 567296 KiB = 554 MB, 103424 KiB = 101 MB
			return true, map[string]any{"Total": 567296, "Free": 103424}, nil
		case "magicBox.getSystemInfoNew":
			return false, nil, map[string]any{"code": 268632064, "message": "InterfaceNotFound"}
		case "magicBox.getSystemInfo":
			return true, map[string]any{"processor": "SSC335", "hasRTC": true}, nil
		}
		return false, nil, nil
	})

	tel, err := cli.GetSystemTelemetry(context.Background())
	if err != nil {
		t.Fatalf("GetSystemTelemetry fallback: %v", err)
	}
	if tel.CPUUsagePercent != 43 || tel.MemoryTotalMB != 554 || tel.MemoryFreeMB != 101 ||
		tel.Processor != "SSC335" || !tel.HasRTC {
		t.Fatalf("unexpected telemetry: %+v", tel)
	}
}

func TestNetworkAdvanced_UPnPFallbackAndIfaceSelection(t *testing.T) {
	_, cli := startNVRSysMockServer(t, func(req nvrsysMockReq) (any, any, any) {
		switch req.Method {
		case "configManager.getConfig":
			var p struct {
				Name string `json:"name"`
			}
			_ = json.Unmarshal(req.Params, &p)
			switch p.Name {
			case "DVRIP":
				return true, map[string]any{"table": map[string]any{"TCPPort": 8888}}, nil
			case "Web":
				return true, map[string]any{"table": map[string]any{"Port": 80}}, nil
			case "RTSP":
				return true, map[string]any{"table": map[string]any{"Port": 554}}, nil
			case "Network":
				return true, map[string]any{"table": map[string]any{
					"eth2": map[string]any{"MTU": 1460},
				}}, nil
			case "UPnP":
				return true, map[string]any{"table": map[string]any{"Enable": true}}, nil
			default:
				return false, nil, map[string]any{"code": 268632064, "message": "not found"}
			}
		case "netApp.getUPnPStatus":
			return false, nil, map[string]any{"code": 268632064, "message": "InterfaceNotFound"}
		case "UPnPPortmap.getUPnPStatus":
			return true, map[string]any{
				"status": map[string]any{
					"Working": true,
					"OuterIP": "198.51.100.9",
				},
			}, nil
		}
		return false, nil, nil
	})

	got, err := cli.GetNetworkAdvancedDVRIP(context.Background())
	if err != nil {
		t.Fatalf("GetNetworkAdvancedDVRIP fallback: %v", err)
	}
	if got.TCPPort != 8888 || !got.WebEnable || !got.RTSPEnable || got.DefaultInterface != "eth2" ||
		got.MTU != 1460 || !got.UPnPWorking || got.UPnPOuterIP != "198.51.100.9" {
		t.Fatalf("unexpected fallback NetworkAdvancedDVRIP: %+v", got)
	}
}

func TestSecurityAndTelemetry_AllAuthorityDeniedAndNilClient(t *testing.T) {
	_, cli := startNVRSysMockServer(t, func(req nvrsysMockReq) (any, any, any) {
		return false, nil, map[string]any{"code": DVRIPCodeAuthorityDenied, "message": "Authority:check failure"}
	})

	sec, err := cli.GetSecurityDVRIP(context.Background())
	if err != nil {
		t.Fatalf("GetSecurityDVRIP all-denied should degrade gracefully, got: %v", err)
	}
	if !sec.AuthorityLimited || len(sec.DeniedTables) != 6 {
		t.Fatalf("expected 6 denied tables, got: %+v", sec)
	}

	tel, err := cli.GetSystemTelemetry(context.Background())
	if err != nil {
		t.Fatalf("GetSystemTelemetry all-denied should degrade gracefully, got: %v", err)
	}
	if !tel.AuthorityLimited {
		t.Fatalf("expected AuthorityLimited=true, got: %+v", tel)
	}

	var nilCli *Client
	if _, err := nilCli.GetCloudP2P(context.Background()); err == nil {
		t.Error("expected error on nil client")
	}
}
