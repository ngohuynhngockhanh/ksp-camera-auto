package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/camera"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/discovery"
	"io"
)

const (
	testVNFleetUser = "admin"
	testVNFleetCred = "fixture-vnfleet-srv-01"
)

type mockVNFleetCamera struct {
	mu          sync.Mutex
	vendor      config.Vendor
	serial      string
	model       string
	streamURI   string
	streamErr   error
	recErr      error
	remErr      error
	lastPTZCode string
	lastPreset  int
}

func (m *mockVNFleetCamera) Probe(context.Context) ([]camera.StreamInfo, error) {
	return []camera.StreamInfo{{Channel: 1, Stream: 0, Width: 2560, Height: 1440, FPS: 20, Compression: "H.265"}}, nil
}
func (m *mockVNFleetCamera) Apply(context.Context, camera.Profile, func(camera.StepResult)) []camera.StepResult {
	return nil
}
func (m *mockVNFleetCamera) ChangePassword(context.Context, string, string) error { return nil }
func (m *mockVNFleetCamera) Snapshot(context.Context, int, int) ([]byte, error) {
	return []byte{0xff, 0xd8, 0xff}, nil
}
func (m *mockVNFleetCamera) ChannelInfo(context.Context, int) (string, []string, []bool, bool, error) {
	return "Ch1", nil, nil, false, nil
}
func (m *mockVNFleetCamera) SetChannelName(context.Context, int, string) error { return nil }
func (m *mockVNFleetCamera) SetOSDLines(context.Context, int, []string, []bool) (int, error) {
	return 0, nil
}
func (m *mockVNFleetCamera) Close() error { return nil }

func (m *mockVNFleetCamera) GetSerialNumber(context.Context) (string, error) {
	return m.serial, nil
}

func (m *mockVNFleetCamera) GetSystemTelemetry(context.Context) (camera.SystemTelemetryInfo, error) {
	return camera.SystemTelemetryInfo{
		SerialNumber:  m.serial,
		DeviceType:    m.model,
		UptimeSeconds: 3600,
	}, nil
}

func (m *mockVNFleetCamera) PTZMove(_ context.Context, _ int, code string, speed int, _ bool) error {
	m.mu.Lock()
	m.lastPTZCode = code
	m.lastPreset = speed
	m.mu.Unlock()
	return nil
}

func (m *mockVNFleetCamera) StreamURI(_ context.Context, _, _ int) (string, error) {
	if m.streamErr != nil {
		return "", m.streamErr
	}
	return m.streamURI, nil
}

func (m *mockVNFleetCamera) FindRecordings(_ context.Context, _ int, _, _ time.Time) ([]dahua.Recording, error) {
	if m.recErr != nil {
		return nil, m.recErr
	}
	return []dahua.Recording{}, nil
}

func (m *mockVNFleetCamera) StreamPlayback(context.Context, io.Writer, int, time.Time, time.Time) error {
	return m.recErr
}

func (m *mockVNFleetCamera) StreamNative(context.Context, io.Writer, int, time.Time, time.Time) error {
	return m.recErr
}

func (m *mockVNFleetCamera) StreamPlaybackFast(context.Context, io.Writer, int, time.Time, time.Time) error {
	return m.recErr
}

func (m *mockVNFleetCamera) GetRemoteDevices(context.Context) ([]dahua.RemoteChannel, error) {
	if m.remErr != nil {
		return nil, m.remErr
	}
	return []dahua.RemoteChannel{}, nil
}

var (
	_ camera.Recorder           = (*mockVNFleetCamera)(nil)
	_ camera.RemoteDeviceLister = (*mockVNFleetCamera)(nil)
)

func TestVNFleetUpsertDefaultPortsAllFiveVendors(t *testing.T) {
	_, inv, h, cookie := newTVTXMTestServer(t, nil, nil)

	cases := []struct {
		vendor   config.Vendor
		host     string
		wantPort int
	}{
		{config.VendorTiandy, "192.168.10.30", 80},
		{config.VendorRaysharp, "192.168.10.31", 80},
		{config.VendorUniview, "192.168.10.32", 80},
		{config.VendorTPLink, "192.168.10.33", 443},
		{config.VendorONVIF, "192.168.10.34", 80},
	}
	for _, tc := range cases {
		body := map[string]any{
			"name":     "Cam " + string(tc.vendor),
			"host":     tc.host,
			"port":     0,
			"vendor":   string(tc.vendor),
			"username": testVNFleetUser,
		}
		body["password"] = testVNFleetCred
		rec := doIVMSJSONReq(t, h, http.MethodPost, "/api/cameras", body, cookie)
		if rec.Code != http.StatusOK {
			t.Fatalf("POST /api/cameras (%s) = %d: %s", tc.vendor, rec.Code, rec.Body.String())
		}
		saved, ok := inv.FindByHost(tc.host, tc.wantPort)
		if !ok || saved.Vendor != tc.vendor || saved.Port != tc.wantPort {
			t.Errorf("%s saved = (ok=%v, vendor=%q, port=%d), want (%q, %d)",
				tc.vendor, ok, saved.Vendor, saved.Port, tc.vendor, tc.wantPort)
		}
	}

	badRec := doIVMSJSONReq(t, h, http.MethodPost, "/api/cameras", map[string]any{
		"host":   "192.168.10.99",
		"vendor": "not-a-vendor",
	}, cookie)
	if badRec.Code != http.StatusBadRequest || !strings.Contains(badRec.Body.String(), "uniview") ||
		!strings.Contains(badRec.Body.String(), "tplink") || !strings.Contains(badRec.Body.String(), "onvif") {
		t.Errorf("invalid vendor = %d %s, want 400 listing new vendors", badRec.Code, badRec.Body.String())
	}
}

func TestVNFleetProbePersistsSerialAndModel(t *testing.T) {
	stubs := map[string]*mockVNFleetCamera{
		"td-1":  {vendor: config.VendorTiandy, serial: "TD-SN-130N", model: "TC-C130N"},
		"rs-1":  {vendor: config.VendorRaysharp, serial: "RS-SN-N10256", model: "N10256N"},
		"unv-1": {vendor: config.VendorUniview, serial: "UNV-SN-2124", model: "IPC2124LR3"},
		"tp-1":  {vendor: config.VendorTPLink, serial: "TP-SN-C340", model: "VIGI C340"},
		"ov-1":  {vendor: config.VendorONVIF, serial: "HS-SN-9001", model: "HeroSpeed-IPC"},
	}
	seed := []config.Device{
		{ID: "td-1", Name: "Tiandy", Host: "192.168.11.1", Port: 80, Vendor: config.VendorTiandy, Username: testVNFleetUser},
		{ID: "rs-1", Name: "Raysharp", Host: "192.168.11.2", Port: 80, Vendor: config.VendorRaysharp, Username: testVNFleetUser},
		{ID: "unv-1", Name: "Uniview", Host: "192.168.11.3", Port: 80, Vendor: config.VendorUniview, Username: testVNFleetUser},
		{ID: "tp-1", Name: "TPLink", Host: "192.168.11.4", Port: 443, Vendor: config.VendorTPLink, Username: testVNFleetUser},
		{ID: "ov-1", Name: "ONVIF", Host: "192.168.11.5", Port: 80, Vendor: config.VendorONVIF, Username: testVNFleetUser},
	}
	for i := range seed {
		seed[i].Password = testVNFleetCred
	}

	_, inv, h, cookie := newTVTXMTestServer(t, seed, func(_ context.Context, d config.Device, _ time.Duration) (camera.Camera, error) {
		st, ok := stubs[d.ID]
		if !ok {
			return nil, fmt.Errorf("unexpected id %s", d.ID)
		}
		return st, nil
	})

	for id, st := range stubs {
		rec := doIVMSJSONReq(t, h, http.MethodPost, "/api/probe", map[string]any{"id": id}, cookie)
		if rec.Code != http.StatusOK {
			t.Fatalf("POST /api/probe (%s) = %d: %s", id, rec.Code, rec.Body.String())
		}
		var out probeView
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode probeView (%s): %v", id, err)
		}
		if out.SerialNumber != st.serial || out.Model != st.model {
			t.Errorf("%s probeView = (serial:%q, model:%q), want (%q, %q)", id, out.SerialNumber, out.Model, st.serial, st.model)
		}
		saved, ok := inv.Get(id)
		if !ok || saved.SerialNumber != st.serial || saved.Model != st.model {
			t.Errorf("%s inventory = (ok=%v, serial:%q, model:%q), want (%q, %q)", id, ok, saved.SerialNumber, saved.Model, st.serial, st.model)
		}
	}

	// GET /api/cameras must expose persisted model and serialNumber.
	listRec := doIVMSJSONReq(t, h, http.MethodGet, "/api/cameras", nil, cookie)
	if listRec.Code != http.StatusOK {
		t.Fatalf("GET /api/cameras = %d", listRec.Code)
	}
	bodyStr := listRec.Body.String()
	for _, want := range []string{"TC-C130N", "N10256N", "IPC2124LR3", "VIGI C340", "HeroSpeed-IPC"} {
		if !strings.Contains(bodyStr, want) {
			t.Errorf("GET /api/cameras missing persisted model %q", want)
		}
	}
}

func TestVNFleetPTZMaxPresetLimits(t *testing.T) {
	stubs := map[string]*mockVNFleetCamera{
		"td-ptz":  {vendor: config.VendorTiandy},
		"rs-ptz":  {vendor: config.VendorRaysharp},
		"unv-ptz": {vendor: config.VendorUniview},
		"tp-ptz":  {vendor: config.VendorTPLink},
		"ov-ptz":  {vendor: config.VendorONVIF},
	}
	seed := []config.Device{
		{ID: "td-ptz", Host: "192.168.12.1", Port: 80, Vendor: config.VendorTiandy, Username: testVNFleetUser},
		{ID: "rs-ptz", Host: "192.168.12.2", Port: 80, Vendor: config.VendorRaysharp, Username: testVNFleetUser},
		{ID: "unv-ptz", Host: "192.168.12.3", Port: 80, Vendor: config.VendorUniview, Username: testVNFleetUser},
		{ID: "tp-ptz", Host: "192.168.12.4", Port: 443, Vendor: config.VendorTPLink, Username: testVNFleetUser},
		{ID: "ov-ptz", Host: "192.168.12.5", Port: 80, Vendor: config.VendorONVIF, Username: testVNFleetUser},
	}
	for i := range seed {
		seed[i].Password = testVNFleetCred
	}
	_, _, h, cookie := newTVTXMTestServer(t, seed, func(_ context.Context, d config.Device, _ time.Duration) (camera.Camera, error) {
		return stubs[d.ID], nil
	})

	limits := map[string]int{
		"td-ptz":  256,
		"rs-ptz":  255,
		"unv-ptz": 255,
		"tp-ptz":  255,
		"ov-ptz":  255,
	}
	for id, maxP := range limits {
		okRec := doIVMSJSONReq(t, h, http.MethodPost, "/api/ptz", map[string]any{
			"id":     id,
			"code":   "GotoPreset",
			"preset": maxP,
		}, cookie)
		if okRec.Code != http.StatusOK {
			t.Errorf("%s preset %d = %d: %s, want 200", id, maxP, okRec.Code, okRec.Body.String())
		}
		badRec := doIVMSJSONReq(t, h, http.MethodPost, "/api/ptz", map[string]any{
			"id":     id,
			"code":   "GotoPreset",
			"preset": maxP + 1,
		}, cookie)
		if badRec.Code != http.StatusBadRequest {
			t.Errorf("%s preset %d = %d, want 400", id, maxP+1, badRec.Code)
		}
	}
}

func TestVNFleetScanTPLinkMethodFilter(t *testing.T) {
	_, _, h, cookie := newTVTXMTestServer(t, nil, nil)
	prevScan := runDiscoveryScan
	runDiscoveryScan = func(_ context.Context, _ time.Duration) ([]discovery.Result, error) {
		return []discovery.Result{
			{IP: "192.168.1.88", Port: 443, Vendor: "tplink", Model: "Tapo C210", Via: "tplink"},
			{IP: "192.168.1.90", Port: 80, Vendor: "onvif", Model: "HeroSpeed", Via: "onvif"},
		}, nil
	}
	t.Cleanup(func() { runDiscoveryScan = prevScan })

	rec := doIVMSJSONReq(t, h, http.MethodPost, "/api/scan", map[string]any{"method": "tplink"}, cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/scan (tplink) = %d: %s", rec.Code, rec.Body.String())
	}
	var got []discovery.Result
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode scan results: %v", err)
	}
	if len(got) != 1 || got[0].IP != "192.168.1.88" || got[0].Via != "tplink" || got[0].Port != 443 {
		t.Fatalf("unexpected tplink scan results: %+v", got)
	}

	badRec := doIVMSJSONReq(t, h, http.MethodPost, "/api/scan", map[string]any{"method": "bogus"}, cookie)
	if badRec.Code != http.StatusBadRequest || !strings.Contains(badRec.Body.String(), "tplink") {
		t.Errorf("invalid scan method = %d %s, want 400 mentioning tplink", badRec.Code, badRec.Body.String())
	}
}

func TestVNFleetONVIFDynamicStreamURIResolutionAndFallback(t *testing.T) {
	prevOpen := openCamera
	t.Cleanup(func() { openCamera = prevOpen })

	dev := config.Device{
		ID:       "ov-dyn",
		Host:     "192.168.77.146",
		Port:     80,
		Vendor:   config.VendorONVIF,
		Username: testVNFleetUser,
	}
	dev.Password = testVNFleetCred

	// 1. Dynamic StreamURI succeeds (e.g. HeroSpeed :80 RTSP mux).
	openCamera = func(_ context.Context, _ config.Device, _ time.Duration) (camera.Camera, error) {
		return &mockVNFleetCamera{vendor: config.VendorONVIF, streamURI: "rtsp://192.168.77.146:80/0"}, nil
	}
	got, err := resolveVendorLiveRTSPURL(context.Background(), dev, 0, 0)
	if err != nil {
		t.Fatalf("resolveVendorLiveRTSPURL dynamic: %v", err)
	}
	wantDyn := "rtsp://" + testVNFleetUser + ":" + testVNFleetCred + "@192.168.77.146:80/0"
	if got != wantDyn {
		t.Errorf("dynamic ONVIF RTSP = %q, want %q", got, wantDyn)
	}

	// 2. Dynamic StreamURI fails -> clean fallback to /0 on default :554.
	openCamera = func(_ context.Context, _ config.Device, _ time.Duration) (camera.Camera, error) {
		return &mockVNFleetCamera{vendor: config.VendorONVIF, streamErr: errors.New("soap timeout")}, nil
	}
	fb, err := resolveVendorLiveRTSPURL(context.Background(), dev, 0, 0)
	if err != nil {
		t.Fatalf("resolveVendorLiveRTSPURL fallback: %v", err)
	}
	wantFB := "rtsp://" + testVNFleetUser + ":" + testVNFleetCred + "@192.168.77.146:554/0"
	if fb != wantFB {
		t.Errorf("fallback ONVIF RTSP = %q, want %q", fb, wantFB)
	}
}

func TestVNFleetRescueInferFiveVendors(t *testing.T) {
	cases := []struct {
		name       string
		autoHost   string
		wantVendor config.Vendor
		wantCh     int
	}{
		{"tiandy_ipc", "rtsp://admin:cred@192.168.1.30:554/1/1?transmode=unicast&profile=vaom", config.VendorTiandy, 1},
		{"uniview_nvr", "rtsp://admin:cred@192.168.1.40:554/unicast/c4/s0/live", config.VendorUniview, 4},
		{"tplink_nvr", "rtsp://admin:cred@192.168.1.50:554/live/3/1/avm", config.VendorTPLink, 3},
		{"tplink_ipc", "rtsp://admin:cred@192.168.1.51:554/stream1", config.VendorTPLink, 0},
		{"onvif_generic", "rtsp://admin:cred@192.168.1.60:80/onvif1", config.VendorONVIF, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v, ch, _, _, _, _ := extractRTSPChannelAndVendor(tc.autoHost, "")
			if v != tc.wantVendor || ch != tc.wantCh {
				t.Errorf("extractRTSPChannelAndVendor = (%q, %d), want (%q, %d)", v, ch, tc.wantVendor, tc.wantCh)
			}
		})
	}
}

func TestHandleRecordingsAndNVRChannelsErrorMapping(t *testing.T) {
	mock := &mockVNFleetCamera{vendor: config.VendorRaysharp}
	dev := config.Device{
		ID:       "rs-err-map",
		Name:     "Raysharp ErrMap",
		Host:     "192.168.1.10",
		Port:     80,
		Vendor:   config.VendorRaysharp,
		Username: testVNFleetUser,
	}
	dev.Password = testVNFleetCred
	_, _, h, cookie := newTVTXMTestServer(t, []config.Device{dev}, func(_ context.Context, _ config.Device, _ time.Duration) (camera.Camera, error) {
		return mock, nil
	})

	q := "/api/recordings?id=rs-err-map&start=2026-12-07T00:00:00&end=2026-12-07T02:00:00"

	mock.recErr = camera.ErrUnsupported
	rec := doIVMSJSONReq(t, h, http.MethodGet, q, nil, cookie)
	if rec.Code != http.StatusNotImplemented {
		t.Fatalf("GET /api/recordings with ErrUnsupported = %d (%s), want 501", rec.Code, rec.Body.String())
	}

	mock.recErr = camera.ErrAuthorityDenied
	rec = doIVMSJSONReq(t, h, http.MethodGet, q, nil, cookie)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("GET /api/recordings with ErrAuthorityDenied = %d (%s), want 403", rec.Code, rec.Body.String())
	}

	mock.remErr = camera.ErrUnsupported
	rec = doIVMSJSONReq(t, h, http.MethodGet, "/api/nvr/channels?id=rs-err-map", nil, cookie)
	if rec.Code != http.StatusNotImplemented {
		t.Fatalf("GET /api/nvr/channels with ErrUnsupported = %d (%s), want 501", rec.Code, rec.Body.String())
	}
}
