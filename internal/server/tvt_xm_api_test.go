package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/camera"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/discovery"
)

const (
	testTVTServerUser = "admin"
	testTVTServerCred = "fixture-srv-tvt-01"
	testXMServerCred  = "fixture-srv-xm-01"
)

// mockTVTXMCamera implements camera.Camera plus all optional iVMS & SmartPSS
// interfaces so server handler wiring (probe serial persistence, PTZ 1..255,
// 403 ErrAuthorityDenied, 501 ErrUnsupported) can be tested deterministically
// without coupling to concrete vendor dialers.
type mockTVTXMCamera struct {
	mu           sync.Mutex
	vendor       config.Vendor
	serial       string
	errToReturn  error
	kickErr      error
	lastPTZCode  string
	lastPTZSpeed int
	lastPTZStart bool
}

func (m *mockTVTXMCamera) Probe(context.Context) ([]camera.StreamInfo, error) {
	return []camera.StreamInfo{{
		Channel:     1,
		Stream:      0,
		Width:       2560,
		Height:      1440,
		FPS:         25,
		Compression: "H.265",
	}}, nil
}

func (m *mockTVTXMCamera) Apply(context.Context, camera.Profile, func(camera.StepResult)) []camera.StepResult {
	return nil
}

func (m *mockTVTXMCamera) ChangePassword(context.Context, string, string) error { return m.errToReturn }
func (m *mockTVTXMCamera) Snapshot(context.Context, int, int) ([]byte, error)   { return []byte("jpeg"), nil }
func (m *mockTVTXMCamera) ChannelInfo(context.Context, int) (string, []string, []bool, bool, error) {
	return "Ch1", nil, nil, false, m.errToReturn
}
func (m *mockTVTXMCamera) SetChannelName(context.Context, int, string) error { return m.errToReturn }
func (m *mockTVTXMCamera) SetOSDLines(context.Context, int, []string, []bool) (int, error) {
	return 0, m.errToReturn
}
func (m *mockTVTXMCamera) Close() error { return nil }

func (m *mockTVTXMCamera) GetSerialNumber(context.Context) (string, error) {
	if m.errToReturn != nil {
		return "", m.errToReturn
	}
	return m.serial, nil
}

func (m *mockTVTXMCamera) PTZMove(_ context.Context, _ int, code string, speed int, start bool) error {
	m.mu.Lock()
	m.lastPTZCode = code
	m.lastPTZSpeed = speed
	m.lastPTZStart = start
	m.mu.Unlock()
	return m.errToReturn
}

func (m *mockTVTXMCamera) GetPTZPresets(context.Context, int) ([]camera.PTZPresetInfo, error) {
	if m.errToReturn != nil {
		return nil, m.errToReturn
	}
	return []camera.PTZPresetInfo{{Index: 1, Name: "Preset 1", Enabled: true}}, nil
}

func (m *mockTVTXMCamera) GetRecordSchedule(context.Context, int) (camera.RecordScheduleInfo, error) {
	if m.errToReturn != nil {
		return camera.RecordScheduleInfo{}, m.errToReturn
	}
	return camera.RecordScheduleInfo{Enabled: true, Mode: "continuous"}, nil
}

func (m *mockTVTXMCamera) SetRecordSchedule(context.Context, int, camera.RecordScheduleUpdate) (camera.RecordScheduleInfo, error) {
	if m.errToReturn != nil {
		return camera.RecordScheduleInfo{}, m.errToReturn
	}
	return camera.RecordScheduleInfo{Enabled: true, Mode: "continuous"}, nil
}

func (m *mockTVTXMCamera) SetStorageProperty(context.Context, int, int, *bool) error {
	return m.errToReturn
}

func (m *mockTVTXMCamera) GetHikAudio(context.Context, int) (camera.HikAudioConfig, error) {
	if m.errToReturn != nil {
		return camera.HikAudioConfig{}, m.errToReturn
	}
	return camera.HikAudioConfig{Vendor: string(m.vendor), MainAudioEnabled: true, MainAudioCodec: "G.711A", MicVolume: 75, SpeakerVolume: 70}, nil
}

func (m *mockTVTXMCamera) SetHikAudio(context.Context, int, camera.HikAudioUpdate) (camera.HikAudioConfig, error) {
	if m.errToReturn != nil {
		return camera.HikAudioConfig{}, m.errToReturn
	}
	return camera.HikAudioConfig{Vendor: string(m.vendor), MainAudioEnabled: true}, nil
}

func (m *mockTVTXMCamera) GetOSDConfig(context.Context, int) (camera.OSDConfigInfo, error) {
	if m.errToReturn != nil {
		return camera.OSDConfigInfo{}, m.errToReturn
	}
	return camera.OSDConfigInfo{ChannelName: "Ch1", ShowName: true, ShowDateTime: true}, nil
}

func (m *mockTVTXMCamera) SetOSDConfig(context.Context, int, camera.OSDConfigUpdate) (camera.OSDConfigInfo, error) {
	if m.errToReturn != nil {
		return camera.OSDConfigInfo{}, m.errToReturn
	}
	return camera.OSDConfigInfo{ChannelName: "Ch1", ShowName: true}, nil
}

func (m *mockTVTXMCamera) GetPrivacyMask(context.Context, int) (camera.PrivacyMaskConfig, error) {
	if m.errToReturn != nil {
		return camera.PrivacyMaskConfig{}, m.errToReturn
	}
	return camera.PrivacyMaskConfig{Enabled: true, MaxZones: 4, CanvasW: 704, CanvasH: 576}, nil
}

func (m *mockTVTXMCamera) SetPrivacyMask(context.Context, int, camera.PrivacyMaskUpdate) (camera.PrivacyMaskConfig, error) {
	if m.errToReturn != nil {
		return camera.PrivacyMaskConfig{}, m.errToReturn
	}
	return camera.PrivacyMaskConfig{Enabled: true, MaxZones: 4, CanvasW: 704, CanvasH: 576}, nil
}

func (m *mockTVTXMCamera) GetMotionConfig(context.Context, int) (camera.MotionConfigInfo, error) {
	if m.errToReturn != nil {
		return camera.MotionConfigInfo{}, m.errToReturn
	}
	return camera.MotionConfigInfo{Enabled: true, Sensitivity: 3, FullScreen: true}, nil
}

func (m *mockTVTXMCamera) SetMotionConfig(context.Context, int, camera.MotionConfigUpdate) (camera.MotionConfigInfo, error) {
	if m.errToReturn != nil {
		return camera.MotionConfigInfo{}, m.errToReturn
	}
	return camera.MotionConfigInfo{Enabled: true, Sensitivity: 4}, nil
}

func (m *mockTVTXMCamera) GetExceptions(context.Context) (camera.ExceptionsConfig, error) {
	if m.errToReturn != nil {
		return camera.ExceptionsConfig{}, m.errToReturn
	}
	return camera.ExceptionsConfig{Items: []camera.ExceptionItem{{Key: "diskFull", AudibleWarning: true}}}, nil
}

func (m *mockTVTXMCamera) SetExceptions(context.Context, camera.ExceptionsUpdate) (camera.ExceptionsConfig, error) {
	if m.errToReturn != nil {
		return camera.ExceptionsConfig{}, m.errToReturn
	}
	return camera.ExceptionsConfig{}, nil
}

func (m *mockTVTXMCamera) GetEzvizCloud(context.Context) (camera.EzvizCloudInfo, error) {
	if m.errToReturn != nil {
		return camera.EzvizCloudInfo{}, m.errToReturn
	}
	return camera.EzvizCloudInfo{Enabled: true, Online: true, CloudType: string(m.vendor) + "_p2p"}, nil
}

func (m *mockTVTXMCamera) SetEzvizCloud(context.Context, camera.EzvizCloudUpdate) (camera.EzvizCloudInfo, error) {
	if m.errToReturn != nil {
		return camera.EzvizCloudInfo{}, m.errToReturn
	}
	return camera.EzvizCloudInfo{Enabled: true}, nil
}

func (m *mockTVTXMCamera) GetNetworkAdvanced(context.Context) (camera.NetworkAdvancedInfo, error) {
	if m.errToReturn != nil {
		return camera.NetworkAdvancedInfo{}, m.errToReturn
	}
	return camera.NetworkAdvancedInfo{RTSPPort: 554, HTTPPort: 80, SDKPort: 34567, MTU: 1500}, nil
}

func (m *mockTVTXMCamera) SetNetworkAdvanced(context.Context, camera.NetworkAdvancedUpdate) (camera.NetworkAdvancedInfo, bool, error) {
	if m.errToReturn != nil {
		return camera.NetworkAdvancedInfo{}, false, m.errToReturn
	}
	return camera.NetworkAdvancedInfo{RTSPPort: 554, HTTPPort: 80}, false, nil
}

func (m *mockTVTXMCamera) GetSecurityConfig(context.Context) (camera.SecurityConfigInfo, error) {
	if m.errToReturn != nil {
		return camera.SecurityConfigInfo{}, m.errToReturn
	}
	return camera.SecurityConfigInfo{DeviceName: "NVR", LoginLockEnabled: true}, nil
}

func (m *mockTVTXMCamera) SetSecurityConfig(context.Context, camera.SecurityConfigUpdate) (camera.SecurityConfigInfo, error) {
	if m.errToReturn != nil {
		return camera.SecurityConfigInfo{}, m.errToReturn
	}
	return camera.SecurityConfigInfo{DeviceName: "NVR"}, nil
}

func (m *mockTVTXMCamera) GetDeviceCapabilities(context.Context) (camera.DeviceCapabilitiesInfo, error) {
	if m.errToReturn != nil {
		return camera.DeviceCapabilitiesInfo{}, m.errToReturn
	}
	return camera.DeviceCapabilitiesInfo{Vendor: string(m.vendor), PTZSupported: true, MaxPresets: 255, MaxPTZSpeed: 8}, nil
}

func (m *mockTVTXMCamera) GetHDDHealth(context.Context) ([]camera.HDDHealthInfo, error) {
	if m.errToReturn != nil {
		return nil, m.errToReturn
	}
	return []camera.HDDHealthInfo{{Name: "SATA-1", CapacityMB: 4000000, TemperatureC: 42, Health: "healthy", SmartSupported: m.vendor == config.VendorTVT}}, nil
}

func (m *mockTVTXMCamera) GetSystemTelemetry(context.Context) (camera.SystemTelemetryInfo, error) {
	if m.errToReturn != nil {
		return camera.SystemTelemetryInfo{}, m.errToReturn
	}
	return camera.SystemTelemetryInfo{SerialNumber: m.serial, DeviceType: "NVR", UptimeSeconds: 7200}, nil
}

func (m *mockTVTXMCamera) GetSMD(context.Context, int) (camera.SMDConfigInfo, error) {
	if m.errToReturn != nil {
		return camera.SMDConfigInfo{}, m.errToReturn
	}
	return camera.SMDConfigInfo{Enabled: true, Sensitivity: "Middle", Human: true, Vehicle: true, Supported: true}, nil
}

func (m *mockTVTXMCamera) SetSMD(context.Context, int, camera.SMDConfigUpdate) (camera.SMDConfigInfo, error) {
	if m.errToReturn != nil {
		return camera.SMDConfigInfo{}, m.errToReturn
	}
	return camera.SMDConfigInfo{Enabled: true, Supported: true}, nil
}

func (m *mockTVTXMCamera) GetDeterrence(context.Context, int) (camera.DeterrenceInfo, error) {
	if m.errToReturn != nil {
		return camera.DeterrenceInfo{}, m.errToReturn
	}
	return camera.DeterrenceInfo{Supported: true, SupportedLight: true, SupportedSpeaker: true}, nil
}

func (m *mockTVTXMCamera) TriggerDeterrence(context.Context, int, string, bool) (camera.DeterrenceInfo, error) {
	if m.errToReturn != nil {
		return camera.DeterrenceInfo{}, m.errToReturn
	}
	return camera.DeterrenceInfo{Supported: true, SupportedLight: true, LightOn: true}, nil
}

func (m *mockTVTXMCamera) GetImouPTZExtras(context.Context, int) (camera.ImouPTZExtrasInfo, error) {
	if m.errToReturn != nil {
		return camera.ImouPTZExtrasInfo{}, m.errToReturn
	}
	return camera.ImouPTZExtrasInfo{SupportedSmartTrack: true, SmartTrack: true}, nil
}

func (m *mockTVTXMCamera) SetImouPTZExtras(context.Context, int, camera.ImouPTZExtrasUpdate) (camera.ImouPTZExtrasInfo, error) {
	if m.errToReturn != nil {
		return camera.ImouPTZExtrasInfo{}, m.errToReturn
	}
	return camera.ImouPTZExtrasInfo{SupportedSmartTrack: true, SmartTrack: true}, nil
}

func (m *mockTVTXMCamera) GetNVRChannelsLive(context.Context) (camera.NVRChannelsLiveInfo, error) {
	if m.errToReturn != nil {
		return camera.NVRChannelsLiveInfo{}, m.errToReturn
	}
	return camera.NVRChannelsLiveInfo{
		TotalChannels:  16,
		ActiveChannels: 1,
		Channels:       []camera.NVRChannelLiveInfo{{Channel: 0, Name: "Ch1", Status: "Connected", Online: true}},
	}, nil
}

func (m *mockTVTXMCamera) DiscoverNVRCameras(context.Context, string, string, int) ([]camera.NVRDiscoveredCamera, error) {
	if m.errToReturn != nil {
		return nil, m.errToReturn
	}
	return []camera.NVRDiscoveredCamera{{IP: "192.168.1.99", Port: 80, Vendor: string(m.vendor)}}, nil
}

func (m *mockTVTXMCamera) ManageNVRChannel(context.Context, camera.NVRChannelManageRequest) error {
	return m.errToReturn
}

func (m *mockTVTXMCamera) QueryDeviceLogs(context.Context, time.Time, time.Time, int) ([]camera.DeviceLogItem, error) {
	if m.errToReturn != nil {
		return nil, m.errToReturn
	}
	return []camera.DeviceLogItem{{Time: "2026-12-07 10:00:00", Type: "LogIn", User: "admin"}}, nil
}

func (m *mockTVTXMCamera) GetUsersAndSessions(context.Context) (camera.UsersSessionsInfo, error) {
	if m.errToReturn != nil {
		return camera.UsersSessionsInfo{}, m.errToReturn
	}
	return camera.UsersSessionsInfo{
		Users:  []dahua.DeviceUserInfo{{Name: "admin", Group: "admin", Reserved: true}},
		Groups: []dahua.DeviceUserGroup{{Name: "admin"}},
	}, nil
}

func (m *mockTVTXMCamera) KickSession(context.Context, int64) error {
	if m.kickErr != nil {
		return m.kickErr
	}
	return m.errToReturn
}

func (m *mockTVTXMCamera) ManageUser(context.Context, camera.ManageUserRequest) error {
	return m.errToReturn
}

func (m *mockTVTXMCamera) ExportConfigBackup(context.Context) (camera.ConfigBackupInfo, error) {
	if m.errToReturn != nil {
		return camera.ConfigBackupInfo{}, m.errToReturn
	}
	return camera.ConfigBackupInfo{Format: "json", SizeBytes: 1024, SHA256: strings.Repeat("a", 64), Sections: []string{"Network"}}, nil
}

func (m *mockTVTXMCamera) RestoreConfigSafe(context.Context, []string) ([]string, error) {
	if m.errToReturn != nil {
		return nil, m.errToReturn
	}
	return []string{"Network", "User"}, nil
}

func (m *mockTVTXMCamera) GetPicture(context.Context, int) (map[string]any, map[string]any, error) {
	if m.errToReturn != nil {
		return nil, nil, m.errToReturn
	}
	return map[string]any{"Brightness": 50}, map[string]any{}, nil
}

func (m *mockTVTXMCamera) SetPicture(context.Context, int, map[string]any, map[string]any) (map[string]any, map[string]any, error) {
	if m.errToReturn != nil {
		return nil, nil, m.errToReturn
	}
	return map[string]any{"Brightness": 50}, map[string]any{}, nil
}

func (m *mockTVTXMCamera) GetPictureCaps(context.Context, int) (map[string]any, error) {
	if m.errToReturn != nil {
		return nil, m.errToReturn
	}
	return map[string]any{"Brightness": true}, nil
}

func (m *mockTVTXMCamera) GetStorageInfo(context.Context) ([]dahua.StorageDevice, error) {
	if m.errToReturn != nil {
		return nil, m.errToReturn
	}
	return []dahua.StorageDevice{{Name: "Disk-0", State: "Success"}}, nil
}

func (m *mockTVTXMCamera) FormatStorage(context.Context, string) error { return m.errToReturn }

func (m *mockTVTXMCamera) GetAutoReboot(context.Context) (dahua.AutoReboot, error) {
	if m.errToReturn != nil {
		return dahua.AutoReboot{}, m.errToReturn
	}
	return dahua.AutoReboot{Enable: true, Day: 3, Hour: 2}, nil
}

func (m *mockTVTXMCamera) SetAutoReboot(context.Context, dahua.AutoReboot) error { return m.errToReturn }

func (m *mockTVTXMCamera) GetTimeConfig(context.Context) (dahua.TimeConfig, error) {
	if m.errToReturn != nil {
		return dahua.TimeConfig{}, m.errToReturn
	}
	return dahua.TimeConfig{CurrentTime: "2026-12-07 12:00:00"}, nil
}

func (m *mockTVTXMCamera) SetTimeConfig(context.Context, dahua.TimeConfig) error { return m.errToReturn }

func (m *mockTVTXMCamera) GetNetworkConfig(context.Context) (dahua.NetworkConfig, error) {
	if m.errToReturn != nil {
		return dahua.NetworkConfig{}, m.errToReturn
	}
	return dahua.NetworkConfig{DefaultInterface: "eth0"}, nil
}

func (m *mockTVTXMCamera) SetStaticIP(context.Context, string, bool, string, string, string, []string) error {
	return m.errToReturn
}

func (m *mockTVTXMCamera) GetWiFiConfig(context.Context) (map[string]map[string]any, error) {
	if m.errToReturn != nil {
		return nil, m.errToReturn
	}
	return map[string]map[string]any{}, nil
}

func (m *mockTVTXMCamera) SetWiFiConfig(context.Context, string, string, string, string) error {
	return m.errToReturn
}

func (m *mockTVTXMCamera) ScanWiFi(context.Context) ([]dahua.WiFiAP, error) {
	if m.errToReturn != nil {
		return nil, m.errToReturn
	}
	return nil, nil
}

func newTVTXMTestServer(t *testing.T, devices []config.Device, opener func(context.Context, config.Device, time.Duration) (camera.Camera, error)) (*Server, *config.Inventory, http.Handler, *http.Cookie) {
	t.Helper()
	inv, err := config.LoadInventory(filepath.Join(t.TempDir(), "cameras.yaml"))
	if err != nil {
		t.Fatalf("LoadInventory: %v", err)
	}
	for _, d := range devices {
		if err := inv.Upsert(d); err != nil {
			t.Fatalf("Upsert(%s): %v", d.ID, err)
		}
	}
	cfg := config.Default()
	cfg.CamerasFile = filepath.Join(t.TempDir(), "server-cameras.yaml")
	srv, err := New(cfg, inv)
	if err != nil {
		t.Fatalf("New server: %v", err)
	}
	t.Cleanup(srv.Close)

	prevOpen := openCamera
	openCamera = opener
	t.Cleanup(func() { openCamera = prevOpen })

	cookie := &http.Cookie{Name: sessionCookie, Value: srv.session.create("admin")}
	return srv, inv, srv.Handler(), cookie
}

func TestTVTAndXiongmaiProbeSerialPersistence(t *testing.T) {
	stubs := map[string]*mockTVTXMCamera{
		"tvt-nvr": {vendor: config.VendorTVT, serial: "TVT-CEL-NVR0816-001"},
		"xm-nvr":  {vendor: config.VendorXiongmai, serial: "XM-NBD80N32RA-002"},
	}
	_, inv, h, cookie := newTVTXMTestServer(t, []config.Device{
		{ID: "tvt-nvr", Name: "TVT Celestial 16ch", Host: "192.168.1.210", Port: 80, Vendor: config.VendorTVT, Username: testTVTServerUser, Password: testTVTServerCred, IsNVR: true},
		{ID: "xm-nvr", Name: "XMEye 4.2 32ch", Host: "192.168.1.211", Port: 34567, Vendor: config.VendorXiongmai, Username: testTVTServerUser, Password: testXMServerCred, IsNVR: true},
	}, func(_ context.Context, d config.Device, _ time.Duration) (camera.Camera, error) {
		st, ok := stubs[d.ID]
		if !ok {
			return nil, fmt.Errorf("unexpected device %s", d.ID)
		}
		return st, nil
	})

	for id, wantSerial := range map[string]string{
		"tvt-nvr": "TVT-CEL-NVR0816-001",
		"xm-nvr":  "XM-NBD80N32RA-002",
	} {
		rec := doIVMSJSONReq(t, h, http.MethodPost, "/api/probe", map[string]any{"id": id}, cookie)
		if rec.Code != http.StatusOK {
			t.Fatalf("POST /api/probe (%s) = %d: %s", id, rec.Code, rec.Body.String())
		}
		var out struct {
			SerialNumber string `json:"serialNumber"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode probe response (%s): %v", id, err)
		}
		if out.SerialNumber != wantSerial {
			t.Errorf("%s probe response serialNumber = %q, want %q", id, out.SerialNumber, wantSerial)
		}
		saved, ok := inv.Get(id)
		if !ok || saved.SerialNumber != wantSerial {
			t.Errorf("%s inventory SerialNumber = %q (ok=%v), want %q", id, saved.SerialNumber, ok, wantSerial)
		}
	}
}

func TestTVTAndXiongmaiPTZPreset255Validation(t *testing.T) {
	stubs := map[string]*mockTVTXMCamera{
		"tvt-ptz": {vendor: config.VendorTVT},
		"xm-ptz":  {vendor: config.VendorXiongmai},
	}
	_, _, h, cookie := newTVTXMTestServer(t, []config.Device{
		{ID: "tvt-ptz", Name: "TVT PTZ", Host: "192.168.1.212", Port: 80, Vendor: config.VendorTVT, Username: testTVTServerUser, Password: testTVTServerCred},
		{ID: "xm-ptz", Name: "XM PTZ", Host: "192.168.1.213", Port: 34567, Vendor: config.VendorXiongmai, Username: testTVTServerUser, Password: testXMServerCred},
	}, func(_ context.Context, d config.Device, _ time.Duration) (camera.Camera, error) {
		return stubs[d.ID], nil
	})

	for _, id := range []string{"tvt-ptz", "xm-ptz"} {
		// Preset 255 MUST succeed on TVT and Xiongmai.
		okRec := doIVMSJSONReq(t, h, http.MethodPost, "/api/ptz", map[string]any{
			"id":     id,
			"code":   "GotoPreset",
			"preset": 255,
		}, cookie)
		if okRec.Code != http.StatusOK {
			t.Fatalf("%s preset 255 = %d, want 200: %s", id, okRec.Code, okRec.Body.String())
		}
		st := stubs[id]
		st.mu.Lock()
		gotCode, gotSpeed, gotStart := st.lastPTZCode, st.lastPTZSpeed, st.lastPTZStart
		st.mu.Unlock()
		if gotCode != "GotoPreset" || gotSpeed != 255 || !gotStart {
			t.Errorf("%s PTZMove got (%q, %d, %v), want (GotoPreset, 255, true)", id, gotCode, gotSpeed, gotStart)
		}

		// Preset 256 MUST fail with 400 Bad Request mentioning 1 and 255.
		badRec := doIVMSJSONReq(t, h, http.MethodPost, "/api/ptz", map[string]any{
			"id":     id,
			"code":   "SetPreset",
			"preset": 256,
		}, cookie)
		if badRec.Code != http.StatusBadRequest {
			t.Fatalf("%s preset 256 = %d, want 400: %s", id, badRec.Code, badRec.Body.String())
		}
		if !strings.Contains(badRec.Body.String(), "between 1 and 255") {
			t.Errorf("%s preset 256 body = %s, want 'between 1 and 255'", id, badRec.Body.String())
		}
	}
}

func TestScanXiongmaiMethodFilter(t *testing.T) {
	_, _, h, cookie := newTVTXMTestServer(t, nil, func(context.Context, config.Device, time.Duration) (camera.Camera, error) {
		return nil, fmt.Errorf("should not dial camera during scan")
	})

	prevScan := runDiscoveryScan
	runDiscoveryScan = func(context.Context, time.Duration) ([]discovery.Result, error) {
		return []discovery.Result{
			{IP: "192.168.1.20", Port: 37777, Vendor: "dahua", Model: "IPC-HDW", Via: "dahua"},
			{IP: "192.168.1.42", Port: 34567, Vendor: "xiongmai", Model: "NBD80N32RA-KL-V3", MAC: "00:12:17:aa:bb:cc", Via: "xiongmai"},
			{IP: "192.168.1.80", Port: 80, Vendor: "tvt", Model: "NVR-0816B2-16P", Via: "onvif"},
		}, nil
	}
	t.Cleanup(func() { runDiscoveryScan = prevScan })

	rec := doIVMSJSONReq(t, h, http.MethodPost, "/api/scan", map[string]any{"method": "xiongmai"}, cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/scan method=xiongmai = %d: %s", rec.Code, rec.Body.String())
	}
	var got []discovery.Result
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode scan results: %v", err)
	}
	if len(got) != 1 || got[0].IP != "192.168.1.42" || got[0].Via != "xiongmai" || got[0].Port != 34567 {
		t.Fatalf("xiongmai scan results = %+v, want single 192.168.1.42:34567 via xiongmai", got)
	}

	// Invalid method error message must advertise xiongmai.
	badRec := doIVMSJSONReq(t, h, http.MethodPost, "/api/scan", map[string]any{"method": "unknown-proto"}, cookie)
	if badRec.Code != http.StatusBadRequest || !strings.Contains(badRec.Body.String(), "xiongmai") {
		t.Errorf("invalid scan method = %d %s, want 400 listing xiongmai", badRec.Code, badRec.Body.String())
	}
}

func TestTVTAndXiongmaiErrorMapping403And501(t *testing.T) {
	stubs := map[string]*mockTVTXMCamera{
		"tvt-403": {
			vendor:      config.VendorTVT,
			errToReturn: fmt.Errorf("tvt nvms xml required: %w", camera.ErrAuthorityDenied),
		},
		"xm-501": {
			vendor:      config.VendorXiongmai,
			errToReturn: fmt.Errorf("xiongmai table ret=607: %w", camera.ErrUnsupported),
		},
		"tvt-nokick": {
			vendor:  config.VendorTVT,
			serial:  "TVT-OK-01",
			kickErr: fmt.Errorf("tvt kick unsupported: %w", camera.ErrUnsupported),
		},
	}

	_, _, h, cookie := newTVTXMTestServer(t, []config.Device{
		{ID: "tvt-403", Name: "TVT ONVIF Only", Host: "192.168.1.214", Port: 80, Vendor: config.VendorTVT, Username: "rtsp", Password: testTVTServerCred},
		{ID: "xm-501", Name: "XM NVR", Host: "192.168.1.215", Port: 34567, Vendor: config.VendorXiongmai, Username: testTVTServerUser, Password: testXMServerCred},
		{ID: "tvt-nokick", Name: "TVT Admin", Host: "192.168.1.216", Port: 80, Vendor: config.VendorTVT, Username: testTVTServerUser, Password: testTVTServerCred},
	}, func(_ context.Context, d config.Device, _ time.Duration) (camera.Camera, error) {
		return stubs[d.ID], nil
	})

	getEndpoints := []string{
		"/api/picture",
		"/api/storage",
		"/api/autoreboot",
		"/api/device-time",
		"/api/network",
		"/api/record-schedule",
		"/api/audio",
		"/api/osd-config",
		"/api/privacy-mask",
		"/api/motion",
		"/api/exceptions",
		"/api/ezviz-cloud",
		"/api/network-advanced",
		"/api/security",
		"/api/storage/smart",
		"/api/system/telemetry",
		"/api/smd",
		"/api/deterrence",
		"/api/ptz/imou-extras",
		"/api/nvr/channels/live",
		"/api/device-logs",
		"/api/users-sessions",
	}

	for _, ep := range getEndpoints {
		rec403 := doIVMSJSONReq(t, h, http.MethodGet, ep+"?id=tvt-403", nil, cookie)
		if rec403.Code != http.StatusForbidden {
			t.Errorf("GET %s (tvt-403) = %d, want 403 Forbidden: %s", ep, rec403.Code, rec403.Body.String())
		}
		rec501 := doIVMSJSONReq(t, h, http.MethodGet, ep+"?id=xm-501", nil, cookie)
		if rec501.Code != http.StatusNotImplemented {
			t.Errorf("GET %s (xm-501) = %d, want 501 Not Implemented: %s", ep, rec501.Code, rec501.Body.String())
		}
		rec200 := doIVMSJSONReq(t, h, http.MethodGet, ep+"?id=tvt-nokick", nil, cookie)
		if rec200.Code != http.StatusOK {
			t.Errorf("GET %s (tvt-nokick) = %d, want 200 OK: %s", ep, rec200.Code, rec200.Body.String())
		}
	}

	// KickSession returns 501 cleanly when unsupported on TVT/Xiongmai.
	kickRec := doIVMSJSONReq(t, h, http.MethodPost, "/api/users-sessions/kick", map[string]any{
		"id":        "tvt-nokick",
		"sessionId": 42,
	}, cookie)
	if kickRec.Code != http.StatusNotImplemented {
		t.Errorf("POST /api/users-sessions/kick = %d, want 501: %s", kickRec.Code, kickRec.Body.String())
	}

	// Config Backup / Safe Restore map ErrAuthorityDenied -> 403 cleanly.
	bkpRec := doIVMSJSONReq(t, h, http.MethodPost, "/api/config/backup", map[string]any{"id": "tvt-403"}, cookie)
	if bkpRec.Code != http.StatusForbidden {
		t.Errorf("POST /api/config/backup (tvt-403) = %d, want 403: %s", bkpRec.Code, bkpRec.Body.String())
	}
	resRec := doIVMSJSONReq(t, h, http.MethodPost, "/api/config/restore-safe", map[string]any{
		"id":      "tvt-403",
		"confirm": "RESTORE_EXCEPT_NETWORK",
	}, cookie)
	if resRec.Code != http.StatusForbidden {
		t.Errorf("POST /api/config/restore-safe (tvt-403) = %d, want 403: %s", resRec.Code, resRec.Body.String())
	}
}
