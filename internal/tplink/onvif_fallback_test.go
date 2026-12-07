package tplink

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
)

// stubONVIFBackend implements ONVIFBackend for deterministic Plane 2 testing.
type stubONVIFBackend struct {
	onGetDeviceInfo func() (DeviceInfo, error)
	streams         []StreamInfo
	presets         []PTZPreset
	users           []ONVIFUser
	imaging         ONVIFImagingSettings
	lastMove        [3]float64
	stopped         bool
	rebooted        bool
}

func (s *stubONVIFBackend) GetDeviceInfo(_ context.Context) (DeviceInfo, error) {
	if s.onGetDeviceInfo != nil {
		return s.onGetDeviceInfo()
	}
	return DeviceInfo{
		Name:            "Tapo-ONVIF",
		Manufacturer:    "TP-Link",
		Model:           "Tapo C200",
		FirmwareVersion: "1.3.12",
		SerialNumber:    "ONVIF-SN-200",
		HardwareVersion: "3.0",
	}, nil
}

func (s *stubONVIFBackend) GetServices(_ context.Context) ([]ONVIFService, error) {
	return []ONVIFService{
		{Namespace: "http://www.onvif.org/ver20/ptz/wsdl", XAddr: "http://127.0.0.1:2020/onvif/service"},
	}, nil
}

func (s *stubONVIFBackend) ProbeStreams(_ context.Context) ([]StreamInfo, error) {
	if len(s.streams) > 0 {
		return s.streams, nil
	}
	return []StreamInfo{
		{Channel: 1, Stream: 0, Width: 1920, Height: 1080, FPS: 15, Compression: "H.264", BitRate: 1024},
		{Channel: 1, Stream: 1, Width: 640, Height: 360, FPS: 15, Compression: "H.264", BitRate: 256},
	}, nil
}

func (s *stubONVIFBackend) GetStreamInfo(ctx context.Context, channel, stream int) (StreamInfo, error) {
	list, _ := s.ProbeStreams(ctx)
	for _, item := range list {
		if item.Channel == channel+1 && item.Stream == stream {
			return item, nil
		}
	}
	return list[0], nil
}

func (s *stubONVIFBackend) SetVideoEncoder(_ context.Context, _, _ int, _ ONVIFVideoEncoderUpdate) error {
	return nil
}

func (s *stubONVIFBackend) GetVideoEncoderOptions(_ context.Context, _, _ int) (ONVIFVideoEncoderOptions, error) {
	return ONVIFVideoEncoderOptions{
		MaxFPS:      20,
		Resolutions: []ONVIFResolution{{Width: 1920, Height: 1080}, {Width: 640, Height: 360}},
		Codecs:      []string{"H.264"},
	}, nil
}

func (s *stubONVIFBackend) GetSnapshot(_ context.Context, _, _ int) ([]byte, error) {
	jpg := make([]byte, 256)
	jpg[0], jpg[1], jpg[2], jpg[3] = 0xff, 0xd8, 0xff, 0xe0
	jpg[254], jpg[255] = 0xff, 0xd9
	return jpg, nil
}

func (s *stubONVIFBackend) GetImaging(_ context.Context, _ int) (ONVIFImagingSettings, error) {
	if !s.imaging.HasBrightness {
		return ONVIFImagingSettings{
			HasBrightness:      true,
			Brightness:         55,
			HasContrast:        true,
			Contrast:           50,
			HasColorSaturation: true,
			ColorSaturation:    48,
			IrCutFilter:        "AUTO",
		}, nil
	}
	return s.imaging, nil
}

func (s *stubONVIFBackend) SetImaging(_ context.Context, _ int, upd ONVIFImagingUpdate) error {
	if upd.Brightness != nil {
		s.imaging.HasBrightness = true
		s.imaging.Brightness = *upd.Brightness
	}
	if upd.IrCutFilter != nil {
		s.imaging.IrCutFilter = *upd.IrCutFilter
	}
	return nil
}

func (s *stubONVIFBackend) GetImagingOptions(_ context.Context, _ int) (ONVIFImagingOptions, error) {
	r := &ONVIFFloatRange{Min: 0, Max: 100}
	return ONVIFImagingOptions{Brightness: r, Contrast: r, IrCutFilterModes: []string{"ON", "OFF", "AUTO"}, WDRModes: []string{"OFF", "ON"}}, nil
}

func (s *stubONVIFBackend) GetAudioEncoder(_ context.Context, _ int) (ONVIFAudioEncoder, error) {
	return ONVIFAudioEncoder{Token: "aud0", Encoding: "G711", SampleRate: 8000}, nil
}

func (s *stubONVIFBackend) SetAudioEncoder(_ context.Context, _ int, _ ONVIFAudioEncoderUpdate) error {
	return nil
}

func (s *stubONVIFBackend) GetAudioEncoderOptions(_ context.Context, _ int) ([]ONVIFAudioEncoderOption, error) {
	return []ONVIFAudioEncoderOption{{Encoding: "G711", SampleRates: []int{8000}}}, nil
}

func (s *stubONVIFBackend) GetChannelOSD(_ context.Context, _ int) (ONVIFChannelOSD, error) {
	return ONVIFChannelOSD{Plain: &ONVIFOSDItem{PlainText: "Tapo-ONVIF"}}, nil
}

func (s *stubONVIFBackend) SetChannelOSD(_ context.Context, _ int, _ ONVIFOSDUpdate) error {
	return nil
}

func (s *stubONVIFBackend) GetNetworkInterfaces(_ context.Context) ([]ONVIFNetworkInterface, error) {
	return []ONVIFNetworkInterface{{Token: "eth0", Name: "eth0", DHCP: true, Address: "192.168.1.90", SubnetMask: "255.255.255.0", MTU: 1500, HwAddress: "AA:BB:CC:DD:EE:FF"}}, nil
}

func (s *stubONVIFBackend) SetNetworkInterface(_ context.Context, _ ONVIFNetworkInterfaceUpdate) (bool, error) {
	return false, nil
}

func (s *stubONVIFBackend) GetDNS(_ context.Context) ([]string, error)            { return []string{"8.8.8.8"}, nil }
func (s *stubONVIFBackend) SetDNS(_ context.Context, _ []string) error            { return nil }
func (s *stubONVIFBackend) GetDefaultGateway(_ context.Context) ([]string, error) { return []string{"192.168.1.1"}, nil }
func (s *stubONVIFBackend) SetDefaultGateway(_ context.Context, _ []string) error { return nil }

func (s *stubONVIFBackend) GetNetworkProtocols(_ context.Context) ([]ONVIFNetworkProtocol, error) {
	return []ONVIFNetworkProtocol{
		{Name: "HTTP", Enabled: true, Port: 2020},
		{Name: "RTSP", Enabled: true, Port: 554},
	}, nil
}

func (s *stubONVIFBackend) SetNetworkProtocols(_ context.Context, _ []ONVIFNetworkProtocol) error {
	return nil
}

func (s *stubONVIFBackend) GetSystemDateAndTime(_ context.Context) (ONVIFDateTime, error) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	return ONVIFDateTime{DateTimeType: "NTP", POSIXTZ: "ICT-7", OffsetMinutes: 420, UTCTime: now, LocalTime: now.Add(7 * time.Hour)}, nil
}

func (s *stubONVIFBackend) SetSystemDateAndTime(_ context.Context, _ ONVIFDateTimeUpdate) error {
	return nil
}

func (s *stubONVIFBackend) GetNTP(_ context.Context) ([]string, error) { return []string{"pool.ntp.org"}, nil }
func (s *stubONVIFBackend) SetNTP(_ context.Context, _ []string) error { return nil }
func (s *stubONVIFBackend) Reboot(_ context.Context) error             { s.rebooted = true; return nil }
func (s *stubONVIFBackend) PTZContinuousMove(_ context.Context, _ int, pan, tilt, zoom float64) error {
	s.lastMove = [3]float64{pan, tilt, zoom}
	return nil
}
func (s *stubONVIFBackend) PTZStop(_ context.Context, _ int) error { s.stopped = true; return nil }
func (s *stubONVIFBackend) GetPTZPresets(_ context.Context, _ int) ([]PTZPreset, error) {
	if len(s.presets) > 0 {
		return s.presets, nil
	}
	return []PTZPreset{{Index: 1, Token: "1", Name: "Front Door"}}, nil
}
func (s *stubONVIFBackend) GotoPTZPreset(_ context.Context, _ int, _ string) error { return nil }
func (s *stubONVIFBackend) SetPTZPreset(_ context.Context, _ int, tok, _ string) (string, error) {
	return tok, nil
}
func (s *stubONVIFBackend) RemovePTZPreset(_ context.Context, _ int, _ string) error { return nil }
func (s *stubONVIFBackend) GetUsers(_ context.Context) ([]ONVIFUser, error) {
	if len(s.users) > 0 {
		return s.users, nil
	}
	return []ONVIFUser{{Username: "camacct", UserLevel: "Administrator"}}, nil
}
func (s *stubONVIFBackend) CreateUsers(_ context.Context, users []ONVIFUser) error {
	s.users = append(s.users, users...)
	return nil
}
func (s *stubONVIFBackend) SetUsers(_ context.Context, _ []ONVIFUser) error    { return nil }
func (s *stubONVIFBackend) DeleteUsers(_ context.Context, _ []string) error    { return nil }
func (s *stubONVIFBackend) GetHostname(_ context.Context) (string, error)      { return "tapo-cam", nil }
func (s *stubONVIFBackend) FindRecordings(_ context.Context, _ int, _, _ time.Time) ([]dahua.Recording, error) {
	return nil, ErrUnsupported
}
func (s *stubONVIFBackend) GetRemoteDevices(_ context.Context) ([]dahua.RemoteChannel, error) {
	return []dahua.RemoteChannel{{Channel: 0, Address: "192.168.1.90", Port: 2020, Name: "Tapo-ONVIF", Enable: true}}, nil
}
func (s *stubONVIFBackend) Close() error { return nil }

func TestPlane2ONVIFFallbackOnStokRejectAndFactoryPlugin(t *testing.T) {
	// Plane 1 rejects credentials (-40401, e.g. user supplied Tapo local Camera Account).
	stokSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"error_code": -40401})
	}))
	t.Cleanup(stokSrv.Close)

	stub := &stubONVIFBackend{}
	var factoryCalled bool
	RegisterONVIFBackendFactory(func(cfg ONVIFBackendConfig) (ONVIFBackend, error) {
		factoryCalled = true
		return stub, nil
	})
	t.Cleanup(func() { RegisterONVIFBackendFactory(nil) })

	host, port := parseServerHostPort(t, stokSrv)
	cl := New(host, port, "camacct", clientTestCred, 5*time.Second)
	t.Cleanup(func() { _ = cl.Close() })

	info, err := cl.GetDeviceInfo(context.Background())
	if err != nil {
		t.Fatalf("Plane 2 fallback GetDeviceInfo failed: %v", err)
	}
	if !factoryCalled || !cl.IsONVIFOnly() || cl.Plane() != PlaneONVIF {
		t.Fatalf("expected PlaneONVIF via registered factory, got called=%v plane=%v", factoryCalled, cl.Plane())
	}
	if info.Model != "Tapo C200" || info.SerialNumber != "ONVIF-SN-200" {
		t.Fatalf("unexpected ONVIF DeviceInfo: %+v", info)
	}

	// Verify PTZ & Presets work over Plane 2.
	if err := cl.PTZMove(context.Background(), 0, 0.5, -0.25, 0); err != nil {
		t.Fatalf("ONVIF PTZMove: %v", err)
	}
	if stub.lastMove[0] != 0.5 || stub.lastMove[1] != -0.25 {
		t.Fatalf("unexpected move velocity: %+v", stub.lastMove)
	}
	if err := cl.PTZStop(context.Background(), 0); err != nil || !stub.stopped {
		t.Fatalf("ONVIF PTZStop failed: %v", err)
	}
	presets, err := cl.GetPTZPresets(context.Background(), 0)
	if err != nil || len(presets) != 1 || presets[0].Name != "Front Door" {
		t.Fatalf("ONVIF GetPTZPresets: %+v err=%v", presets, err)
	}

	// Verify stok-only operations fail cleanly with ErrAuthorityDenied on Plane 2.
	if _, err := cl.GetStorageInfo(context.Background()); !errors.Is(err, ErrAuthorityDenied) {
		t.Fatalf("expected ErrAuthorityDenied on Plane 2 storage, got %v", err)
	}
}

func TestBuiltinONVIFSOAPFallbackServer(t *testing.T) {
	var sawWSSE bool
	var sawMove bool
	var sawReboot bool

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/snap.jpg" {
			jpg := make([]byte, 256)
			jpg[0], jpg[1], jpg[2], jpg[3] = 0xff, 0xd8, 0xff, 0xe0
			jpg[254], jpg[255] = 0xff, 0xd9
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write(jpg)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		body := string(raw)
		if strings.Contains(body, "PasswordDigest") {
			sawWSSE = true
		}
		w.Header().Set("Content-Type", "application/soap+xml; charset=utf-8")
		switch {
		case strings.Contains(body, "GetSystemDateAndTime"):
			_, _ = w.Write([]byte(`<s:Envelope><s:Body><tds:GetSystemDateAndTimeResponse><tds:SystemDateAndTime><tt:DateTimeType>NTP</tt:DateTimeType><tt:DaylightSavings>false</tt:DaylightSavings><tt:TimeZone><tt:TZ>ICT-7</tt:TZ></tt:TimeZone><tt:UTCDateTime><tt:Time><tt:Hour>10</tt:Hour><tt:Minute>0</tt:Minute><tt:Second>0</tt:Second></tt:Time><tt:Date><tt:Year>2026</tt:Year><tt:Month>6</tt:Month><tt:Day>1</tt:Day></tt:Date></tt:UTCDateTime><tt:LocalDateTime><tt:Time><tt:Hour>17</tt:Hour><tt:Minute>0</tt:Minute><tt:Second>0</tt:Second></tt:Time><tt:Date><tt:Year>2026</tt:Year><tt:Month>6</tt:Month><tt:Day>1</tt:Day></tt:Date></tt:LocalDateTime></tds:SystemDateAndTime></tds:GetSystemDateAndTimeResponse></s:Body></s:Envelope>`))
		case strings.Contains(body, "GetDeviceInformation"):
			_, _ = w.Write([]byte(`<s:Envelope><s:Body><tds:GetDeviceInformationResponse><tds:Manufacturer>TP-Link</tds:Manufacturer><tds:Model>Tapo C520WS</tds:Model><tds:FirmwareVersion>1.2.4</tds:FirmwareVersion><tds:SerialNumber>SN-520WS</tds:SerialNumber><tds:HardwareId>1.0</tds:HardwareId></tds:GetDeviceInformationResponse></s:Body></s:Envelope>`))
		case strings.Contains(body, "GetServices"):
			_, _ = w.Write([]byte(`<s:Envelope><s:Body><tds:GetServicesResponse><tds:Service><tds:Namespace>http://www.onvif.org/ver10/media/wsdl</tds:Namespace><tds:XAddr>` + srv.URL + `/onvif/service</tds:XAddr></tds:Service><tds:Service><tds:Namespace>http://www.onvif.org/ver20/ptz/wsdl</tds:Namespace><tds:XAddr>` + srv.URL + `/onvif/service</tds:XAddr></tds:Service></tds:GetServicesResponse></s:Body></s:Envelope>`))
		case strings.Contains(body, "GetProfiles"):
			_, _ = w.Write([]byte(`<s:Envelope><s:Body><trt:GetProfilesResponse><trt:Profiles token="profile_1"><tt:Name>mainStream</tt:Name><tt:VideoSourceConfiguration><tt:SourceToken>vs_1</tt:SourceToken></tt:VideoSourceConfiguration><tt:VideoEncoderConfiguration token="ve_1"><tt:Encoding>H264</tt:Encoding><tt:Resolution><tt:Width>2560</tt:Width><tt:Height>1440</tt:Height></tt:Resolution><tt:RateControl><tt:FrameRateLimit>20</tt:FrameRateLimit><tt:BitrateLimit>2048</tt:BitrateLimit></tt:RateControl></tt:VideoEncoderConfiguration></trt:Profiles></trt:GetProfilesResponse></s:Body></s:Envelope>`))
		case strings.Contains(body, "GetSnapshotUri"):
			_, _ = w.Write([]byte(`<s:Envelope><s:Body><trt:GetSnapshotUriResponse><trt:MediaUri><tt:Uri>` + srv.URL + `/snap.jpg</tt:Uri></trt:MediaUri></trt:GetSnapshotUriResponse></s:Body></s:Envelope>`))
		case strings.Contains(body, "ContinuousMove"):
			sawMove = true
			_, _ = w.Write([]byte(`<s:Envelope><s:Body><tptz:ContinuousMoveResponse/></s:Body></s:Envelope>`))
		case strings.Contains(body, "GetPresets"):
			_, _ = w.Write([]byte(`<s:Envelope><s:Body><tptz:GetPresetsResponse><tptz:Preset token="1"><tt:Name>Porch</tt:Name></tptz:Preset></tptz:GetPresetsResponse></s:Body></s:Envelope>`))
		case strings.Contains(body, "GetNetworkInterfaces"):
			_, _ = w.Write([]byte(`<s:Envelope><s:Body><tds:GetNetworkInterfacesResponse><tds:NetworkInterfaces token="wlan0"><tt:Enabled>true</tt:Enabled><tt:Info><tt:Name>wlan0</tt:Name><tt:HwAddress>10:20:30:40:50:60</tt:HwAddress><tt:MTU>1500</tt:MTU></tt:Info><tt:IPv4><tt:Config><tt:Manual><tt:Address>192.168.1.44</tt:Address><tt:PrefixLength>24</tt:PrefixLength></tt:Manual><tt:DHCP>false</tt:DHCP></tt:Config></tt:IPv4></tds:NetworkInterfaces></tds:GetNetworkInterfacesResponse></s:Body></s:Envelope>`))
		case strings.Contains(body, "SystemReboot"):
			sawReboot = true
			_, _ = w.Write([]byte(`<s:Envelope><s:Body><tds:SystemRebootResponse><tds:Message>Rebooting</tds:Message></tds:SystemRebootResponse></s:Body></s:Envelope>`))
		default:
			_, _ = w.Write([]byte(`<s:Envelope><s:Body/></s:Envelope>`))
		}
	}))
	t.Cleanup(srv.Close)

	host, port := parseServerHostPort(t, srv)
	// Point Client to an unreachable HTTPS port so it falls back to builtinONVIFBackend on srv's port.
	cl := New(host, 1, clientTestUser, clientTestCred, 3*time.Second)
	cl.SetONVIFPort(port)
	t.Cleanup(func() { _ = cl.Close() })

	info, err := cl.GetDeviceInfo(context.Background())
	if err != nil {
		t.Fatalf("builtin ONVIF GetDeviceInfo: %v", err)
	}
	if !cl.IsONVIFOnly() || !sawWSSE || info.Model != "Tapo C520WS" || info.SerialNumber != "SN-520WS" {
		t.Fatalf("unexpected builtin ONVIF result: onvifOnly=%v wsse=%v info=%+v", cl.IsONVIFOnly(), sawWSSE, info)
	}
	streams, err := cl.ProbeAll(context.Background())
	if err != nil || len(streams) != 1 || streams[0].Width != 2560 || streams[0].Height != 1440 {
		t.Fatalf("builtin ONVIF ProbeAll: %+v err=%v", streams, err)
	}
	jpg, err := cl.Snapshot(context.Background(), 0, 0)
	if err != nil || len(jpg) != 256 || jpg[0] != 0xff || jpg[1] != 0xd8 {
		t.Fatalf("builtin ONVIF Snapshot: len=%d err=%v", len(jpg), err)
	}
	if err := cl.PTZMove(context.Background(), 0, 0.5, 0, 0); err != nil || !sawMove {
		t.Fatalf("builtin ONVIF PTZMove: %v", err)
	}
	presets, err := cl.GetPTZPresets(context.Background(), 0)
	if err != nil || len(presets) != 1 || presets[0].Name != "Porch" {
		t.Fatalf("builtin ONVIF GetPTZPresets: %+v err=%v", presets, err)
	}
	if err := cl.Reboot(context.Background()); err != nil || !sawReboot {
		t.Fatalf("builtin ONVIF Reboot: %v", err)
	}
}
