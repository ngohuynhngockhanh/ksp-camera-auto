package camera

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/tplink"
)

const (
	wireTestUser = "admin"
	wireTestCred = "fixture-wire-cred-01"
)

func TestOpenFactoryAllFiveWave1Vendors(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		vendor   config.Vendor
		port     int
		wantType func(Camera) bool
	}{
		{config.VendorTiandy, 80, func(c Camera) bool { _, ok := c.(*tiandyAdapter); return ok }},
		{config.VendorRaysharp, 80, func(c Camera) bool { _, ok := c.(*raysharpCamera); return ok }},
		{config.VendorUniview, 80, func(c Camera) bool { _, ok := c.(*univiewCamera); return ok }},
		{config.VendorTPLink, 443, func(c Camera) bool { _, ok := c.(*tplinkCamera); return ok }},
		{config.VendorONVIF, 80, func(c Camera) bool {
			_, isONVIF := c.(*onvifCamera)
			_, isURI := c.(StreamURIProvider)
			return isONVIF && isURI
		}},
	}
	for _, tc := range cases {
		t.Run(string(tc.vendor), func(t *testing.T) {
			dev := config.Device{
				ID:       "wire-" + string(tc.vendor),
				Host:     "192.0.2.50",
				Port:     tc.port,
				Vendor:   tc.vendor,
				Username: wireTestUser,
			}
			dev.Password = wireTestCred
			cam, err := Open(ctx, dev, 3*time.Second)
			if err != nil {
				t.Fatalf("Open(%s): %v", tc.vendor, err)
			}
			defer cam.Close()
			if !tc.wantType(cam) {
				t.Fatalf("Open(%s) returned unexpected concrete type %T", tc.vendor, cam)
			}
		})
	}
}

func TestTPLinkONVIFBridgeViaOpenAndPlane2Fallback(t *testing.T) {
	// Plane 1 rejects credentials with -40401 so tplink.Client activates Plane 2
	// using the shared *onvif.Client bridge registered in init().
	stokSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"error_code": -40401})
	}))
	defer stokSrv.Close()

	var onvifSrv *httptest.Server
	onvifSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		body := string(raw)
		w.Header().Set("Content-Type", "application/soap+xml; charset=utf-8")
		switch {
		case strings.Contains(body, "GetSystemDateAndTime"):
			_, _ = w.Write([]byte(`<s:Envelope><s:Body><tds:GetSystemDateAndTimeResponse><tds:SystemDateAndTime><tt:DateTimeType>NTP</tt:DateTimeType><tt:DaylightSavings>false</tt:DaylightSavings><tt:TimeZone><tt:TZ>ICT-7</tt:TZ></tt:TimeZone><tt:UTCDateTime><tt:Time><tt:Hour>10</tt:Hour><tt:Minute>0</tt:Minute><tt:Second>0</tt:Second></tt:Time><tt:Date><tt:Year>2026</tt:Year><tt:Month>6</tt:Month><tt:Day>1</tt:Day></tt:Date></tt:UTCDateTime></tds:SystemDateAndTime></tds:GetSystemDateAndTimeResponse></s:Body></s:Envelope>`))
		case strings.Contains(body, "GetServices"):
			_, _ = w.Write([]byte(`<s:Envelope><s:Body><tds:GetServicesResponse>` +
				`<tds:Service><tds:Namespace>http://www.onvif.org/ver10/media/wsdl</tds:Namespace><tds:XAddr>` + onvifSrv.URL + `/onvif/media</tds:XAddr></tds:Service>` +
				`<tds:Service><tds:Namespace>http://www.onvif.org/ver20/imaging/wsdl</tds:Namespace><tds:XAddr>` + onvifSrv.URL + `/onvif/imaging</tds:XAddr></tds:Service>` +
				`<tds:Service><tds:Namespace>http://www.onvif.org/ver20/ptz/wsdl</tds:Namespace><tds:XAddr>` + onvifSrv.URL + `/onvif/ptz</tds:XAddr></tds:Service>` +
				`</tds:GetServicesResponse></s:Body></s:Envelope>`))
		case strings.Contains(body, "GetDeviceInformation"):
			_, _ = w.Write([]byte(`<s:Envelope><s:Body><tds:GetDeviceInformationResponse><tds:Manufacturer>TP-Link</tds:Manufacturer><tds:Model>VIGI C340</tds:Model><tds:FirmwareVersion>2.0.1</tds:FirmwareVersion><tds:SerialNumber>VIGI-BRIDGE-01</tds:SerialNumber><tds:HardwareId>2.0</tds:HardwareId></tds:GetDeviceInformationResponse></s:Body></s:Envelope>`))
		case strings.Contains(body, "GetProfiles"):
			_, _ = w.Write([]byte(`<s:Envelope><s:Body><trt:GetProfilesResponse><trt:Profiles token="main_p1"><tt:Name>main</tt:Name><tt:VideoSourceConfiguration token="vsc1"><tt:SourceToken>vs1</tt:SourceToken></tt:VideoSourceConfiguration><tt:VideoEncoderConfiguration token="vec1"><tt:Encoding>H265</tt:Encoding><tt:Resolution><tt:Width>2560</tt:Width><tt:Height>1440</tt:Height></tt:Resolution><tt:RateControl><tt:FrameRateLimit>20</tt:FrameRateLimit><tt:BitrateLimit>2048</tt:BitrateLimit></tt:RateControl></tt:VideoEncoderConfiguration></trt:Profiles></trt:GetProfilesResponse></s:Body></s:Envelope>`))
		case strings.Contains(body, "GetImagingSettings"):
			_, _ = w.Write([]byte(`<s:Envelope><s:Body><timg:GetImagingSettingsResponse><timg:ImagingSettings><tt:Brightness>62</tt:Brightness><tt:Contrast>55</tt:Contrast><tt:ColorSaturation>50</tt:ColorSaturation><tt:Sharpness>48</tt:Sharpness><tt:IrCutFilter>AUTO</tt:IrCutFilter></timg:ImagingSettings></timg:GetImagingSettingsResponse></s:Body></s:Envelope>`))
		case strings.Contains(body, "GetPresets"):
			_, _ = w.Write([]byte(`<s:Envelope><s:Body><tptz:GetPresetsResponse><tptz:Preset token="3"><tt:Name>Lobby</tt:Name></tptz:Preset></tptz:GetPresetsResponse></s:Body></s:Envelope>`))
		case strings.Contains(body, "GetUsers"):
			_, _ = w.Write([]byte(`<s:Envelope><s:Body><tds:GetUsersResponse><tds:User><tt:Username>camop</tt:Username><tt:UserLevel>Operator</tt:UserLevel></tds:User></tds:GetUsersResponse></s:Body></s:Envelope>`))
		default:
			_, _ = w.Write([]byte(`<s:Envelope><s:Body/></s:Envelope>`))
		}
	}))
	defer onvifSrv.Close()

	parseHP := func(raw string) (string, int) {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatalf("url.Parse(%q): %v", raw, err)
		}
		p, _ := strconv.Atoi(u.Port())
		return u.Hostname(), p
	}
	stokHost, stokPort := parseHP(stokSrv.URL)
	_, onvifPort := parseHP(onvifSrv.URL)

	dev := config.Device{
		ID:       "tp-bridge-1",
		Host:     stokHost,
		Port:     stokPort,
		Vendor:   config.VendorTPLink,
		Username: wireTestUser,
	}
	dev.Password = wireTestCred
	cam, err := Open(context.Background(), dev, 5*time.Second)
	if err != nil {
		t.Fatalf("Open(VendorTPLink): %v", err)
	}
	defer cam.Close()
	tpCam := cam.(*tplinkCamera)
	tpCam.client.SetONVIFPort(onvifPort)

	ctx := context.Background()
	sn, err := tpCam.GetSerialNumber(ctx)
	if err != nil || sn != "VIGI-BRIDGE-01" {
		t.Fatalf("GetSerialNumber via shared ONVIF bridge = (%q, %v)", sn, err)
	}
	streams, err := tpCam.Probe(ctx)
	if err != nil || len(streams) != 1 || streams[0].Width != 2560 || streams[0].Compression != "H.265" {
		t.Fatalf("Probe via shared ONVIF bridge = (%+v, %v)", streams, err)
	}
	presets, err := tpCam.GetPTZPresets(ctx, 0)
	if err != nil || len(presets) != 1 || presets[0].Name != "Lobby" {
		t.Fatalf("GetPTZPresets via shared ONVIF bridge = (%+v, %v)", presets, err)
	}
	us, err := tpCam.GetUsersAndSessions(ctx)
	if err != nil || len(us.Users) != 1 || us.Users[0].Name != "camop" {
		t.Fatalf("GetUsersAndSessions via shared ONVIF bridge = (%+v, %v)", us, err)
	}

	// Verify direct bridge error sentinel mapping.
	if err := mapONVIFToTPLinkErr(errors.New("plain")); err == nil {
		t.Fatal("expected non-nil passthrough error")
	}
	if !errors.Is(mapONVIFToTPLinkErr(tplink.ErrUnsupported), tplink.ErrUnsupported) {
		t.Fatal("expected sentinel preservation")
	}
}
