package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/camera"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
)

const (
	testMCPTVTUser = "admin"
	testMCPTVTCred = "fixture-mcp-tvt-01"
	testMCPXMCred  = "fixture-mcp-xm-01"
)

type mockMCPTVTXMCamera struct {
	mu           sync.Mutex
	vendor       config.Vendor
	errToReturn  error
	kickErr      error
	lastPTZCode  string
	lastPTZSpeed int
	lastPTZStart bool
}

func (m *mockMCPTVTXMCamera) Probe(context.Context) ([]camera.StreamInfo, error) {
	return []camera.StreamInfo{{Channel: 1, Stream: 0, Width: 1920, Height: 1080, FPS: 25, Compression: "H.265"}}, nil
}
func (m *mockMCPTVTXMCamera) Apply(context.Context, camera.Profile, func(camera.StepResult)) []camera.StepResult {
	return nil
}
func (m *mockMCPTVTXMCamera) ChangePassword(context.Context, string, string) error { return m.errToReturn }
func (m *mockMCPTVTXMCamera) Snapshot(context.Context, int, int) ([]byte, error)   { return []byte("jpg"), nil }
func (m *mockMCPTVTXMCamera) ChannelInfo(context.Context, int) (string, []string, []bool, bool, error) {
	return "Ch1", nil, nil, false, m.errToReturn
}
func (m *mockMCPTVTXMCamera) SetChannelName(context.Context, int, string) error { return m.errToReturn }
func (m *mockMCPTVTXMCamera) SetOSDLines(context.Context, int, []string, []bool) (int, error) {
	return 0, m.errToReturn
}
func (m *mockMCPTVTXMCamera) Close() error { return nil }

func (m *mockMCPTVTXMCamera) PTZMove(_ context.Context, _ int, code string, speed int, start bool) error {
	m.mu.Lock()
	m.lastPTZCode = code
	m.lastPTZSpeed = speed
	m.lastPTZStart = start
	m.mu.Unlock()
	return m.errToReturn
}

func (m *mockMCPTVTXMCamera) GetHDDHealth(context.Context) ([]camera.HDDHealthInfo, error) {
	if m.errToReturn != nil {
		return nil, m.errToReturn
	}
	return []camera.HDDHealthInfo{{
		Name:           "SATA-1",
		CapacityMB:     3815447,
		TemperatureC:   42,
		Health:         "healthy",
		SmartSupported: m.vendor == config.VendorTVT,
	}}, nil
}

func (m *mockMCPTVTXMCamera) GetSystemTelemetry(context.Context) (camera.SystemTelemetryInfo, error) {
	if m.errToReturn != nil {
		return camera.SystemTelemetryInfo{}, m.errToReturn
	}
	return camera.SystemTelemetryInfo{DeviceType: string(m.vendor) + "-NVR", UptimeSeconds: 3600}, nil
}

func (m *mockMCPTVTXMCamera) GetSMD(context.Context, int) (camera.SMDConfigInfo, error) {
	if m.errToReturn != nil {
		return camera.SMDConfigInfo{}, m.errToReturn
	}
	return camera.SMDConfigInfo{Enabled: true, Sensitivity: "Middle", Human: true, Vehicle: true, Supported: true}, nil
}

func (m *mockMCPTVTXMCamera) SetSMD(context.Context, int, camera.SMDConfigUpdate) (camera.SMDConfigInfo, error) {
	if m.errToReturn != nil {
		return camera.SMDConfigInfo{}, m.errToReturn
	}
	return camera.SMDConfigInfo{Enabled: true, Supported: true}, nil
}

func (m *mockMCPTVTXMCamera) GetNVRChannelsLive(context.Context) (camera.NVRChannelsLiveInfo, error) {
	if m.errToReturn != nil {
		return camera.NVRChannelsLiveInfo{}, m.errToReturn
	}
	return camera.NVRChannelsLiveInfo{TotalChannels: 16, ActiveChannels: 1, Channels: []camera.NVRChannelLiveInfo{{Channel: 0, Status: "Connected", Online: true}}}, nil
}

func (m *mockMCPTVTXMCamera) DiscoverNVRCameras(context.Context, string, string, int) ([]camera.NVRDiscoveredCamera, error) {
	return nil, m.errToReturn
}

func (m *mockMCPTVTXMCamera) ManageNVRChannel(context.Context, camera.NVRChannelManageRequest) error {
	return m.errToReturn
}

func (m *mockMCPTVTXMCamera) QueryDeviceLogs(context.Context, time.Time, time.Time, int) ([]camera.DeviceLogItem, error) {
	if m.errToReturn != nil {
		return nil, m.errToReturn
	}
	return []camera.DeviceLogItem{{Time: "2026-12-07 10:00:00", Type: "LogIn", User: "admin"}}, nil
}

func (m *mockMCPTVTXMCamera) GetUsersAndSessions(context.Context) (camera.UsersSessionsInfo, error) {
	if m.errToReturn != nil {
		return camera.UsersSessionsInfo{}, m.errToReturn
	}
	return camera.UsersSessionsInfo{
		AuthorityLimited: m.vendor == config.VendorXiongmai,
		Users:            []dahua.DeviceUserInfo{{Name: "admin", Group: "admin", Reserved: true}},
		Groups:           []dahua.DeviceUserGroup{{Name: "admin"}},
	}, nil
}

func (m *mockMCPTVTXMCamera) KickSession(context.Context, int64) error {
	if m.kickErr != nil {
		return m.kickErr
	}
	return m.errToReturn
}

func (m *mockMCPTVTXMCamera) ManageUser(context.Context, camera.ManageUserRequest) error {
	return m.errToReturn
}

func (m *mockMCPTVTXMCamera) GetDeviceCapabilities(context.Context) (camera.DeviceCapabilitiesInfo, error) {
	if m.errToReturn != nil {
		return camera.DeviceCapabilitiesInfo{}, m.errToReturn
	}
	return camera.DeviceCapabilitiesInfo{Vendor: string(m.vendor), PTZSupported: true, MaxPresets: 255, MaxPTZSpeed: 8}, nil
}

func (m *mockMCPTVTXMCamera) GetEzvizCloud(context.Context) (camera.EzvizCloudInfo, error) {
	if m.errToReturn != nil {
		return camera.EzvizCloudInfo{}, m.errToReturn
	}
	return camera.EzvizCloudInfo{Enabled: true, Online: true, CloudType: string(m.vendor) + "_p2p"}, nil
}

func (m *mockMCPTVTXMCamera) SetEzvizCloud(context.Context, camera.EzvizCloudUpdate) (camera.EzvizCloudInfo, error) {
	if m.errToReturn != nil {
		return camera.EzvizCloudInfo{}, m.errToReturn
	}
	return camera.EzvizCloudInfo{Enabled: true}, nil
}

func TestTools_TVTAndXiongmaiPTZPreset255Validation(t *testing.T) {
	_, inv, srv := newTestSetup(t)

	stubs := map[string]*mockMCPTVTXMCamera{
		"tvt-mcp-1": {vendor: config.VendorTVT},
		"xm-mcp-1":  {vendor: config.VendorXiongmai},
	}
	for id, v := range map[string]config.Vendor{
		"tvt-mcp-1": config.VendorTVT,
		"xm-mcp-1":  config.VendorXiongmai,
	} {
		port := 80
		cred := testMCPTVTCred
		if v == config.VendorXiongmai {
			port = 34567
			cred = testMCPXMCred
		}
		if err := inv.Upsert(config.Device{
			ID:       id,
			Name:     id,
			Host:     "192.168.1.220",
			Port:     port,
			Vendor:   v,
			Username: testMCPTVTUser,
			Password: cred,
		}); err != nil {
			t.Fatalf("Upsert(%s): %v", id, err)
		}
	}

	prevOpen := mcpOpenCamera
	mcpOpenCamera = func(_ context.Context, d config.Device, _ time.Duration) (camera.Camera, error) {
		st, ok := stubs[d.ID]
		if !ok {
			return nil, fmt.Errorf("unexpected id %s", d.ID)
		}
		return st, nil
	}
	t.Cleanup(func() { mcpOpenCamera = prevOpen })

	for _, id := range []string{"tvt-mcp-1", "xm-mcp-1"} {
		out := callMCPToolOK(t, srv, "kspcam_ptz_preset", map[string]any{
			"id":     id,
			"code":   "GotoPreset",
			"preset": 255,
		})
		if !strings.Contains(out, `"preset":255`) {
			t.Errorf("%s kspcam_ptz_preset(255) = %s, want preset 255", id, out)
		}
		st := stubs[id]
		st.mu.Lock()
		gotCode, gotSpeed, gotStart := st.lastPTZCode, st.lastPTZSpeed, st.lastPTZStart
		st.mu.Unlock()
		if gotCode != "GotoPreset" || gotSpeed != 255 || !gotStart {
			t.Errorf("%s PTZMove = (%q, %d, %v), want (GotoPreset, 255, true)", id, gotCode, gotSpeed, gotStart)
		}

		// Preset 256 MUST be rejected cleanly by validation.
		rawArgs, _ := json.Marshal(map[string]any{"id": id, "code": "SetPreset", "preset": 256})
		res, err := srv.Registry().Call(context.Background(), "kspcam_ptz_preset", rawArgs)
		if err == nil || !res.IsError || !strings.Contains(err.Error(), "between 1 and 255") {
			t.Errorf("%s kspcam_ptz_preset(256) got err=%v isError=%v, want between 1 and 255 error", id, err, res.IsError)
		}
	}
}

func TestTools_TVTAndXiongmaiDispatchAndErrorMapping(t *testing.T) {
	_, inv, srv := newTestSetup(t)

	stubs := map[string]*mockMCPTVTXMCamera{
		"tvt-full": {
			vendor:  config.VendorTVT,
			kickErr: fmt.Errorf("tvt kick unsupported: %w", camera.ErrUnsupported),
		},
		"tvt-onvif-403": {
			vendor:      config.VendorTVT,
			errToReturn: fmt.Errorf("tvt nvms xml admin required: %w", camera.ErrAuthorityDenied),
		},
		"xm-nvr-42": {
			vendor:  config.VendorXiongmai,
			kickErr: fmt.Errorf("xiongmai kick unsupported: %w", camera.ErrUnsupported),
		},
	}
	for id, dev := range map[string]config.Device{
		"tvt-full":      {ID: "tvt-full", Name: "TVT Admin", Host: "192.168.1.221", Port: 80, Vendor: config.VendorTVT, Username: testMCPTVTUser, Password: testMCPTVTCred, IsNVR: true},
		"tvt-onvif-403": {ID: "tvt-onvif-403", Name: "TVT ONVIF", Host: "192.168.1.222", Port: 80, Vendor: config.VendorTVT, Username: "rtsp", Password: testMCPTVTCred, IsNVR: true},
		"xm-nvr-42":     {ID: "xm-nvr-42", Name: "XMEye 4.2", Host: "192.168.1.223", Port: 34567, Vendor: config.VendorXiongmai, Username: testMCPTVTUser, Password: testMCPXMCred, IsNVR: true},
	} {
		if err := inv.Upsert(dev); err != nil {
			t.Fatalf("Upsert(%s): %v", id, err)
		}
	}

	prevOpen := mcpOpenCamera
	mcpOpenCamera = func(_ context.Context, d config.Device, _ time.Duration) (camera.Camera, error) {
		return stubs[d.ID], nil
	}
	t.Cleanup(func() { mcpOpenCamera = prevOpen })

	// 1. Full TVT and XMEye SmartPSS/iVMS tool dispatch.
	for _, id := range []string{"tvt-full", "xm-nvr-42"} {
		callMCPToolOK(t, srv, "kspcam_get_hdd_smart", map[string]any{"id": id})
		callMCPToolOK(t, srv, "kspcam_get_system_telemetry", map[string]any{"id": id})
		callMCPToolOK(t, srv, "kspcam_get_smd", map[string]any{"id": id})
		callMCPToolOK(t, srv, "kspcam_get_nvr_channels_live", map[string]any{"id": id})
		callMCPToolOK(t, srv, "kspcam_query_device_logs", map[string]any{"id": id})
		callMCPToolOK(t, srv, "kspcam_get_users_sessions", map[string]any{"id": id})
		callMCPToolOK(t, srv, "kspcam_get_ezviz_cloud", map[string]any{"id": id})
		callMCPToolOK(t, srv, "kspcam_get_capabilities", map[string]any{"id": id})

		// Kick session returns clean IsError on ErrUnsupported.
		kickArgs, _ := json.Marshal(map[string]any{"id": id, "sessionId": 10})
		res, err := srv.Registry().Call(context.Background(), "kspcam_kick_session", kickArgs)
		if err == nil || !res.IsError {
			t.Errorf("%s kspcam_kick_session expected error on ErrUnsupported, got err=%v isError=%v", id, err, res.IsError)
		}
	}

	// 2. ONVIF-only TVT account surfaces ErrAuthorityDenied cleanly.
	for _, toolName := range []string{
		"kspcam_get_hdd_smart",
		"kspcam_get_smd",
		"kspcam_query_device_logs",
		"kspcam_get_ezviz_cloud",
	} {
		args, _ := json.Marshal(map[string]any{"id": "tvt-onvif-403"})
		res, err := srv.Registry().Call(context.Background(), toolName, args)
		if err == nil || !res.IsError || !strings.Contains(err.Error(), "lacks required privileges") {
			t.Errorf("tvt-onvif-403 %s expected ErrAuthorityDenied, got err=%v isError=%v", toolName, err, res.IsError)
		}
	}
}
