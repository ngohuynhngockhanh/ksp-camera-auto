package dahua

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
)

func TestGetNVRChannelsLive_MergesStateCountAndRedactsSecrets(t *testing.T) {
	_, cli := startNVRSysMockServer(t, func(req nvrsysMockReq) (any, any, any) {
		switch req.Method {
		case "LogicDeviceManager.getCameraAll":
			return true, map[string]any{
				"camera": []map[string]any{
					{
						"Channel":  1,
						"DeviceID": "uuid:System_CONFIG_NETCAMERA_INFO_1",
						"Enable":   true,
						"DeviceInfo": map[string]any{
							"Address":            "192.168.1.209",
							"Port":               37777,
							"HttpPort":           80,
							"RtspPort":           554,
							"ProtocolType":       "ONVIF",
							"DeviceType":         "IPC-HDW",
							"Vendor":             "Dahua",
							"Enable":             true,
							"PoE":                true,
							"PoEPort":            2,
							"AudioInputChannels": 1,
							"UserName":           "admin",
							"Password":           nvrsysTestFixtureCred,
						},
					},
					{
						"Channel":  0,
						"DeviceID": "uuid:System_CONFIG_NETCAMERA_INFO_0",
						"Enable":   true,
						"DeviceInfo": map[string]any{
							"Address":            "192.168.1.208",
							"Port":               37777,
							"HttpPort":           80,
							"RtspPort":           554,
							"ProtocolType":       "Private",
							"DeviceType":         "DH-IPC-HFW1439TL1-A-IL",
							"Vendor":             "Dahua",
							"Enable":             true,
							"PoE":                false,
							"PoEPort":            0,
							"AudioInputChannels": 1,
							"UserName":           "admin",
							"Password":           nvrsysTestFixtureCred,
						},
					},
				},
			}, nil
		case "LogicDeviceManager.getCameraState":
			var p struct {
				UniqueChannels []int `json:"uniqueChannels"`
			}
			_ = json.Unmarshal(req.Params, &p)
			if len(p.UniqueChannels) != 1 || p.UniqueChannels[0] != -1 {
				return false, nil, map[string]any{"code": DVRIPCodeInvalidParam, "message": "expected [-1]"}
			}
			return true, map[string]any{
				"states": []map[string]any{
					{"channel": 0, "connectionState": "Connected"},
					{"channel": 1, "connectionState": "Disconnected"},
					{"channel": 2, "connectionState": "Unconfigured"},
				},
			}, nil
		case "LogicDeviceManager.getVideoInputChannels":
			return true, map[string]any{
				"channelCountInfo": map[string]any{
					"CurLocal":  0,
					"CurRemote": 32,
					"MaxTotal":  32,
				},
			}, nil
		}
		return false, nil, map[string]any{"code": 1, "message": "unexpected"}
	})

	channels, err := cli.GetNVRChannelsLive(context.Background())
	if err != nil {
		t.Fatalf("GetNVRChannelsLive: %v", err)
	}
	if len(channels) != 3 {
		t.Fatalf("len(channels) = %d, want 3", len(channels))
	}

	// Sorted by channel ascending.
	ch0, ch1, ch2 := channels[0], channels[1], channels[2]
	if ch0.Channel != 0 || ch0.Address != "192.168.1.208" || ch0.Port != 37777 ||
		ch0.HttpPort != 80 || ch0.RtspPort != 554 || ch0.ProtocolType != "Private" ||
		ch0.DeviceType != "DH-IPC-HFW1439TL1-A-IL" || ch0.Vendor != "Dahua" ||
		ch0.UserName != "admin" || !ch0.Enable || ch0.PoE ||
		ch0.ConnectionState != "Connected" || ch0.CurLocal != 0 || ch0.CurRemote != 32 || ch0.MaxTotal != 32 {
		t.Fatalf("unexpected ch0: %+v", ch0)
	}
	if ch1.Channel != 1 || !ch1.PoE || ch1.PoEPort != 2 || ch1.ConnectionState != "Disconnected" {
		t.Fatalf("unexpected ch1: %+v", ch1)
	}
	if ch2.Channel != 2 || ch2.Address != "" || ch2.ConnectionState != "Unconfigured" || ch2.MaxTotal != 32 {
		t.Fatalf("unexpected ch2: %+v", ch2)
	}

	// Security invariant: JSON serialization must NEVER contain the device credential.
	blob, err := json.Marshal(channels)
	if err != nil {
		t.Fatalf("marshal channels: %v", err)
	}
	if strings.Contains(string(blob), nvrsysTestFixtureCred) {
		t.Fatalf("security violation: fixture credential leaked in NVRChannelState JSON")
	}
}

func TestNVRCameraCRUD_LogicDeviceManagerAndFallback(t *testing.T) {
	var mu sync.Mutex
	useFallback := false
	addedCount := 0
	updatedCount := 0
	deletedCh := -1
	remoteTable := map[string]any{
		"uuid:System_CONFIG_NETCAMERA_INFO_0": map[string]any{
			"Address": "192.168.1.208",
			"Port":    37777,
			"Name":    "Cam0",
			"Enable":  true,
		},
	}

	_, cli := startNVRSysMockServer(t, func(req nvrsysMockReq) (any, any, any) {
		mu.Lock()
		defer mu.Unlock()
		switch req.Method {
		case "LogicDeviceManager.getCameraAll":
			return true, map[string]any{
				"camera": []map[string]any{
					{
						"Channel":  0,
						"DeviceID": "uuid:System_CONFIG_NETCAMERA_INFO_0",
						"Enable":   true,
						"DeviceInfo": map[string]any{
							"Address":      "192.168.1.208",
							"Port":         37777,
							"HttpPort":     80,
							"RtspPort":     554,
							"ProtocolType": "Private",
							"Vendor":       "Dahua",
							"UserName":     "admin",
							"Enable":       true,
						},
					},
				},
			}, nil
		case "LogicDeviceManager.addCamera":
			if useFallback {
				return false, nil, map[string]any{"code": 268632064, "message": "not supported"}
			}
			addedCount++
			return true, nil, nil
		case "LogicDeviceManager.setCamera":
			if useFallback {
				return false, nil, map[string]any{"code": 268632064, "message": "not supported"}
			}
			var p struct {
				Cameras []map[string]any `json:"cameras"`
			}
			_ = json.Unmarshal(req.Params, &p)
			if len(p.Cameras) == 1 {
				dev := p.Cameras[0]["DeviceInfo"].(map[string]any)
				// Ensure lossless merge kept Address from getCameraAll when omitted.
				if dev["Address"] != "192.168.1.208" {
					return false, nil, map[string]any{"code": DVRIPCodeInvalidParam, "message": "missing merged address"}
				}
			}
			updatedCount++
			return true, nil, nil
		case "LogicDeviceManager.deleteCameraByGroup":
			if useFallback {
				return false, nil, map[string]any{"code": 268632064, "message": "not supported"}
			}
			var p struct {
				UniqueChannels []int `json:"uniqueChannels"`
			}
			_ = json.Unmarshal(req.Params, &p)
			if len(p.UniqueChannels) == 1 {
				deletedCh = p.UniqueChannels[0]
			}
			return true, nil, nil
		case "configManager.getConfig":
			var p struct {
				Name string `json:"name"`
			}
			_ = json.Unmarshal(req.Params, &p)
			if p.Name == "RemoteDevice" {
				return true, map[string]any{"table": nvrsysDeepCloneMap(remoteTable)}, nil
			}
		case "configManager.setConfig":
			var p struct {
				Name  string         `json:"name"`
				Table map[string]any `json:"table"`
			}
			_ = json.Unmarshal(req.Params, &p)
			if p.Name == "RemoteDevice" {
				remoteTable = nvrsysDeepCloneMap(p.Table)
				return true, nil, nil
			}
		}
		return false, nil, map[string]any{"code": 1, "message": "unexpected"}
	})

	ctx := context.Background()

	// Primary LogicDeviceManager CRUD path.
	if err := cli.AddNVRCamera(ctx, NVRCameraSpec{
		Channel:  3,
		Address:  "192.168.1.211",
		UserName: "admin",
		Password: nvrsysTestFixtureCred,
		Enable:   true,
	}); err != nil {
		t.Fatalf("AddNVRCamera primary: %v", err)
	}
	if err := cli.UpdateNVRCamera(ctx, 0, NVRCameraSpec{
		Name:   "Gate-Cam",
		Enable: true,
	}); err != nil {
		t.Fatalf("UpdateNVRCamera primary: %v", err)
	}
	if err := cli.DeleteNVRCamera(ctx, 3); err != nil {
		t.Fatalf("DeleteNVRCamera primary: %v", err)
	}

	mu.Lock()
	if addedCount != 1 || updatedCount != 1 || deletedCh != 3 {
		t.Fatalf("primary CRUD counts: added=%d updated=%d deletedCh=%d", addedCount, updatedCount, deletedCh)
	}
	useFallback = true
	mu.Unlock()

	// RemoteDevice fallback path for Add, Update, Delete.
	if err := cli.AddNVRCamera(ctx, NVRCameraSpec{
		Channel:  4,
		Address:  "192.168.1.212",
		Port:     37777,
		UserName: "admin",
		Password: nvrsysTestFixtureCred,
		Enable:   true,
	}); err != nil {
		t.Fatalf("AddNVRCamera fallback: %v", err)
	}
	if err := cli.UpdateNVRCamera(ctx, 4, NVRCameraSpec{
		Name:   "Backyard",
		Enable: false,
	}); err != nil {
		t.Fatalf("UpdateNVRCamera fallback: %v", err)
	}
	mu.Lock()
	slot4, ok := remoteTable["uuid:System_CONFIG_NETCAMERA_INFO_4"].(map[string]any)
	if !ok || slot4["Address"] != "192.168.1.212" || slot4["Name"] != "Backyard" || nvrsysBool(slot4["Enable"]) {
		t.Fatalf("fallback slot4 mismatch: %v", slot4)
	}
	mu.Unlock()

	if err := cli.DeleteNVRCamera(ctx, 4); err != nil {
		t.Fatalf("DeleteNVRCamera fallback: %v", err)
	}
	mu.Lock()
	if _, exists := remoteTable["uuid:System_CONFIG_NETCAMERA_INFO_4"]; exists {
		t.Fatalf("expected slot 4 to be removed from RemoteDevice table")
	}
	mu.Unlock()

	// Validation errors.
	if err := cli.AddNVRCamera(ctx, NVRCameraSpec{Channel: 1, Address: "not-an-ip"}); err == nil {
		t.Error("expected error for invalid IP")
	}
	if err := cli.DeleteNVRCamera(ctx, -1); err == nil {
		t.Error("expected error for negative channel")
	}
}

func TestNVRCameraCRUD_AuthorityDeniedNotMaskedByFallback(t *testing.T) {
	_, cli := startNVRSysMockServer(t, func(req nvrsysMockReq) (any, any, any) {
		return false, nil, map[string]any{"code": DVRIPCodeAuthorityDenied, "message": "Authority:check failure"}
	})

	ctx := context.Background()
	if err := cli.AddNVRCamera(ctx, NVRCameraSpec{Channel: 0, Address: "192.168.1.50"}); !errors.Is(err, ErrDVRIPAuthorityDenied) {
		t.Fatalf("expected ErrDVRIPAuthorityDenied on add, got: %v", err)
	}
	if err := cli.DeleteNVRCamera(ctx, 0); !errors.Is(err, ErrDVRIPAuthorityDenied) {
		t.Fatalf("expected ErrDVRIPAuthorityDenied on delete, got: %v", err)
	}
}

func TestScanNVRNetwork_FactoryLifecycleAndDirectFallback(t *testing.T) {
	var mu sync.Mutex
	destroyed := false
	seenBegin := ""
	seenEnd := ""

	_, cli := startNVRSysMockServer(t, func(req nvrsysMockReq) (any, any, any) {
		mu.Lock()
		defer mu.Unlock()
		switch req.Method {
		case "configManager.getConfig":
			return true, map[string]any{
				"table": map[string]any{
					"DefaultInterface": "eth0",
					"eth0":             map[string]any{"IPAddress": "192.168.1.190"},
				},
			}, nil
		case "deviceDiscovery.factory.instance":
			return 42, nil, nil
		case "deviceDiscovery.ipScan":
			if req.Object != 42 {
				return false, nil, map[string]any{"code": 1, "message": "wrong object"}
			}
			var p struct {
				IPBegin string `json:"ipBegin"`
				IPEnd   string `json:"ipEnd"`
			}
			_ = json.Unmarshal(req.Params, &p)
			seenBegin, seenEnd = p.IPBegin, p.IPEnd
			return true, map[string]any{
				"devices": []map[string]any{
					{
						"IPv4Address": map[string]any{"IPAddress": "192.168.1.210"},
						"Port":        37777,
						"HttpPort":    80,
						"Mac":         "aa:bb:cc:dd:ee:02",
						"DeviceType":  "IPC-HFW",
						"Vendor":      "Dahua",
						"SerialNo":    "SN002",
						"Initialized": true,
					},
					{
						"Address":      "192.168.1.208",
						"Port":         37777,
						"HttpPort":     80,
						"RtspPort":     554,
						"MAC":          "aa:bb:cc:dd:ee:01",
						"DeviceType":   "DH-IPC-HFW1439TL1-A-IL",
						"Vendor":       "Dahua",
						"SerialNo":     "SN001",
						"ProtocolType": "Private",
						"Init":         true,
					},
				},
			}, nil
		case "deviceDiscovery.destroy":
			if req.Object == 42 {
				destroyed = true
			}
			return true, nil, nil
		}
		return false, nil, map[string]any{"code": 1, "message": "unexpected"}
	})

	devs, err := cli.ScanNVRNetwork(context.Background())
	if err != nil {
		t.Fatalf("ScanNVRNetwork: %v", err)
	}
	if len(devs) != 2 {
		t.Fatalf("len(devs) = %d, want 2", len(devs))
	}
	if devs[0].Address != "192.168.1.208" || devs[1].Address != "192.168.1.210" || !devs[0].Initialized {
		t.Fatalf("unexpected discovered devices: %+v", devs)
	}

	mu.Lock()
	if !destroyed {
		t.Error("expected deviceDiscovery.destroy to be called")
	}
	if seenBegin != "192.168.1.1" || seenEnd != "192.168.1.254" {
		t.Errorf("derived scan range = %s..%s, want 192.168.1.1..192.168.1.254", seenBegin, seenEnd)
	}
	mu.Unlock()

	// Invalid explicit range rejected.
	if _, err := cli.ScanNVRNetworkRange(context.Background(), "bad", "192.168.1.20", 3); err == nil {
		t.Error("expected validation error for bad scan range")
	}
}

func TestGetNVRChannelsLive_RemoteDeviceFallbackAndXVRCount(t *testing.T) {
	_, cli := startNVRSysMockServer(t, func(req nvrsysMockReq) (any, any, any) {
		switch req.Method {
		case "LogicDeviceManager.getCameraAll":
			return false, nil, map[string]any{"code": 268632064, "message": "not supported"}
		case "configManager.getConfig":
			return true, map[string]any{
				"table": map[string]any{
					"uuid:System_CONFIG_NETCAMERA_INFO_0": map[string]any{
						"Address": "192.168.1.208",
						"Port":    37777,
						"Name":    "Front",
						"Enable":  true,
					},
				},
			}, nil
		case "LogicDeviceManager.getCameraState":
			return false, nil, map[string]any{"code": 268632064, "message": "not supported"}
		case "LogicDeviceManager.getVideoInputChannels":
			return true, map[string]any{
				"channelCountInfo": map[string]any{
					"CurLocal":  9,
					"CurRemote": 9,
					"MaxTotal":  18,
				},
			}, nil
		}
		return false, nil, nil
	})

	ctx := context.Background()
	cnt, err := cli.GetNVRChannelCount(ctx)
	if err != nil {
		t.Fatalf("GetNVRChannelCount: %v", err)
	}
	if cnt.CurLocal != 9 || cnt.CurRemote != 9 || cnt.MaxTotal != 18 {
		t.Fatalf("unexpected XVR count: %+v", cnt)
	}

	chs, err := cli.GetNVRChannelsLive(ctx)
	if err != nil {
		t.Fatalf("GetNVRChannelsLive RemoteDevice fallback: %v", err)
	}
	if len(chs) != 1 || chs[0].Address != "192.168.1.208" || chs[0].ConnectionState != "Disconnected" ||
		chs[0].CurLocal != 9 || chs[0].CurRemote != 9 || chs[0].MaxTotal != 18 {
		t.Fatalf("unexpected fallback channels: %+v", chs)
	}
}

func TestScanNVRNetworkRange_DirectFallback(t *testing.T) {
	_, cli := startNVRSysMockServer(t, func(req nvrsysMockReq) (any, any, any) {
		switch req.Method {
		case "deviceDiscovery.factory.instance":
			return false, nil, map[string]any{"code": 268632064, "message": "no factory"}
		case "deviceDiscovery.ipScan":
			return true, map[string]any{
				"list": []map[string]any{
					{"IP": "192.168.1.99", "TCPPort": 37777, "Model": "IPC-GK2C", "Manufacturer": "LC"},
				},
			}, nil
		}
		return false, nil, nil
	})

	devs, err := cli.ScanNVRNetworkRange(context.Background(), "192.168.1.1", "192.168.1.254", 3)
	if err != nil {
		t.Fatalf("ScanNVRNetworkRange direct fallback: %v", err)
	}
	if len(devs) != 1 || devs[0].Address != "192.168.1.99" || devs[0].Port != 37777 || devs[0].Vendor != "LC" {
		t.Fatalf("unexpected direct scan result: %+v", devs)
	}
}
