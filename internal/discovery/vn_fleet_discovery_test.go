package discovery

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/onvif"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/tiandy"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/tplink"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/uniview"
)

func TestONVIFScopesAndUnknownXAddrFallback(t *testing.T) {
	cases := []struct {
		name       string
		xaddr      string
		scopes     []string
		wantVendor string
		wantPort   int
	}{
		{
			name:       "tiandy_tc_c_not_stolen_by_tplink",
			xaddr:      "http://192.168.1.30/onvif/device_service",
			scopes:     []string{"onvif://www.onvif.org/hardware/TC-C130N", "onvif://www.onvif.org/location/city/tianjin"},
			wantVendor: "tiandy",
			wantPort:   80,
		},
		{
			name:       "tiandy_nvr_tc_r",
			xaddr:      "http://192.168.1.31:8081/onvif/device_service",
			scopes:     []string{"onvif://www.onvif.org/hardware/TC-R3440"},
			wantVendor: "tiandy",
			wantPort:   80,
		},
		{
			name:       "uniview_ipc",
			xaddr:      "http://192.168.1.40/onvif/device_service",
			scopes:     []string{"onvif://www.onvif.org/name/Uniview%20IPC2124LR3-PF40"},
			wantVendor: "uniview",
			wantPort:   80,
		},
		{
			name:       "uniarch_uac",
			xaddr:      "http://192.168.1.41/onvif/device_service",
			scopes:     []string{"onvif://www.onvif.org/hardware/UAC-B112-F28"},
			wantVendor: "uniview",
			wantPort:   80,
		},
		{
			name:       "uniview_unv_token",
			xaddr:      "http://192.168.1.42/onvif/device_service",
			scopes:     []string{"onvif://www.onvif.org/name/UNV%20NVR302-16S2"},
			wantVendor: "uniview",
			wantPort:   80,
		},
		{
			name:       "tplink_tapo_port_2020",
			xaddr:      "http://192.168.1.50:2020/onvif/device_service",
			scopes:     []string{"onvif://www.onvif.org/name/Tapo%20C200", "onvif://www.onvif.org/hardware/C200"},
			wantVendor: "tplink",
			wantPort:   2020,
		},
		{
			name:       "tplink_vigi_port_80_defaults_443",
			xaddr:      "http://192.168.1.51/onvif/device_service",
			scopes:     []string{"onvif://www.onvif.org/name/TP-Link%20VIGI%20C340", "onvif://www.onvif.org/hardware/C340"},
			wantVendor: "tplink",
			wantPort:   443,
		},
		{
			name:       "tplink_vigi_nvr",
			xaddr:      "http://192.168.1.52/onvif/device_service",
			scopes:     []string{"onvif://www.onvif.org/hardware/NVR1008H"},
			wantVendor: "tplink",
			wantPort:   443,
		},
		{
			name:       "generic_onvif_herospeed",
			xaddr:      "http://192.168.1.60/onvif/device_service",
			scopes:     []string{"onvif://www.onvif.org/name/HeroSpeed%20IPC"},
			wantVendor: "onvif",
			wantPort:   80,
		},
		{
			name:       "generic_onvif_unknown_oem_custom_port",
			xaddr:      "http://192.168.1.61:8080/onvif/device_service",
			scopes:     []string{"onvif://www.onvif.org/hardware/IP_Camera"},
			wantVendor: "onvif",
			wantPort:   8080,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := buildONVIFResult([]string{tc.xaddr}, tc.scopes, "127.0.0.1")
			if res.Vendor != tc.wantVendor || res.Port != tc.wantPort {
				t.Fatalf("buildONVIFResult = vendor:%q port:%d, want vendor:%q port:%d",
					res.Vendor, res.Port, tc.wantVendor, tc.wantPort)
			}
		})
	}
}

func TestEnrichmentOrderTiandyBeforeSeetongUniviewTPLinkONVIFLast(t *testing.T) {
	prevTiandy := tiandyProbeHTTPBanner
	prevSeetongHTTP := seetongProbeHTTPBanner
	prevSeetongTCP := seetongProbeTCPPort
	prevUniview := univiewProbeLAPIHTTP
	prevTPLink := tplinkProbeStokHTTPS
	prevONVIF := onvifProbeHTTP
	t.Cleanup(func() {
		tiandyProbeHTTPBanner = prevTiandy
		seetongProbeHTTPBanner = prevSeetongHTTP
		seetongProbeTCPPort = prevSeetongTCP
		univiewProbeLAPIHTTP = prevUniview
		tplinkProbeStokHTTPS = prevTPLink
		onvifProbeHTTP = prevONVIF
	})

	// 1. Tiandy responds on .10; Seetong responds on .11; Uniview on .12; TP-Link on .13 (443) and .14 (2020); Generic ONVIF on .15.
	tiandyProbeHTTPBanner = func(_ context.Context, host string, port int, _ time.Duration, _ ...func(context.Context, string, string) (net.Conn, error)) (tiandy.ProbeInfo, error) {
		if host == "192.0.2.10" {
			return tiandy.ProbeInfo{IsTiandy: true, Vendor: "Tiandy", AuthMode: "digest", Port: port}, nil
		}
		return tiandy.ProbeInfo{Port: port}, nil
	}
	seetongProbeHTTPBanner = func(_ context.Context, baseURL string) bool {
		return baseURL == "http://192.0.2.11:80"
	}
	seetongProbeTCPPort = func(_ context.Context, _ string, _ int) bool { return false }
	univiewProbeLAPIHTTP = func(_ context.Context, host string, _ int, _ time.Duration, _ ...func(context.Context, string, string) (net.Conn, error)) (uniview.ProbeInfo, error) {
		if host == "192.0.2.12" {
			return uniview.ProbeInfo{IsUniview: true, Model: "IPC2124LR3", DeviceName: "Gate-UNV", MAC: "AA:BB:CC:11:22:33"}, nil
		}
		return uniview.ProbeInfo{}, nil
	}
	tplinkProbeStokHTTPS = func(_ context.Context, host string, port int, _ time.Duration) (*tplink.StokProbeResult, error) {
		if (host == "192.0.2.13" && port == 443) || (host == "192.0.2.14" && port == 443) {
			return &tplink.StokProbeResult{Host: host, Port: port, IsTPLink: true, ErrorCode: -40413}, nil
		}
		return &tplink.StokProbeResult{Host: host, Port: port}, nil
	}
	onvifProbeHTTP = func(_ context.Context, host string, _ int, _ time.Duration, _ ...func(context.Context, string, string) (net.Conn, error)) (onvif.ProbeResult, error) {
		// Even if ALL hosts speak ONVIF, enrichPort80ONVIF runs LAST and must only claim .15!
		return onvif.ProbeResult{IsONVIF: true, Endpoint: "/onvif/device_service"}, nil
	}

	results := []Result{
		{IP: "192.0.2.10", Port: 80, Via: "nmap"},
		{IP: "192.0.2.11", Port: 80, Via: "nmap"},
		{IP: "192.0.2.12", Port: 80, Via: "nmap"},
		{IP: "192.0.2.13", Port: 443, Via: "nmap"},
		{IP: "192.0.2.14", Port: 2020, Via: "nmap"},
		{IP: "192.0.2.15", Port: 80, Via: "nmap"},
	}
	ctx := context.Background()
	enrichPort80Tiandy(ctx, results)
	enrichPort80Seetong(ctx, results)
	enrichPort80Uniview(ctx, results)
	enrichPort443TPLink(ctx, results)
	enrichPort80ONVIF(ctx, results)

	want := []struct {
		vendor string
		port   int
	}{
		{"tiandy", 80},
		{"seetong", 8091},
		{"uniview", 80},
		{"tplink", 443},
		{"tplink", 443},
		{"onvif", 80},
	}
	for i, w := range want {
		if results[i].Vendor != w.vendor || results[i].Port != w.port {
			t.Errorf("results[%d] (%s) = vendor:%q port:%d, want vendor:%q port:%d",
				i, results[i].IP, results[i].Vendor, results[i].Port, w.vendor, w.port)
		}
	}
	if results[2].Model != "IPC2124LR3" || results[2].Name != "Gate-UNV" || results[2].MAC != "aa:bb:cc:11:22:33" {
		t.Errorf("Uniview enrichment metadata mismatch: %+v", results[2])
	}
}

func TestScanTPLinkUDP20002Hook(t *testing.T) {
	prev := tplinkDiscoverUDP20002
	t.Cleanup(func() { tplinkDiscoverUDP20002 = prev })
	tplinkDiscoverUDP20002 = func(_ context.Context, _ time.Duration) ([]tplink.DiscoveredDevice, error) {
		return []tplink.DiscoveredDevice{
			{IP: "192.168.1.88", MAC: "AA-BB-CC-DD-EE-01", Model: "Tapo C210", Port: 443},
			{IP: "192.168.1.89", MAC: "AA-BB-CC-DD-EE-02", Model: "VIGI NVR1008H", Port: 0, IsNVR: true},
		}, nil
	}
	res, err := scanTPLink(context.Background(), time.Second)
	if err != nil {
		t.Fatalf("scanTPLink: %v", err)
	}
	if len(res) != 2 {
		t.Fatalf("len(res) = %d, want 2", len(res))
	}
	if res[0].Vendor != "tplink" || res[0].Via != "tplink" || res[0].Port != 443 || res[0].Model != "Tapo C210" {
		t.Errorf("unexpected res[0]: %+v", res[0])
	}
	if res[1].Vendor != "tplink" || res[1].Port != 443 || res[1].Model != "VIGI NVR1008H" {
		t.Errorf("unexpected res[1]: %+v", res[1])
	}
}

func TestEnrichPort80TiandyLiveHTTPRejectsSeetong(t *testing.T) {
	// Verify real tiandy.ProbeHTTPBanner rejects Server: TpseeCAM over HTTP.
	seetongSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Server", "TpseeCAM")
		w.WriteHeader(http.StatusNotFound)
	}))
	defer seetongSrv.Close()
	u, _ := url.Parse(seetongSrv.URL)
	p, _ := strconv.Atoi(u.Port())
	info, err := tiandy.ProbeHTTPBanner(context.Background(), u.Hostname(), p, 2*time.Second)
	if err != nil {
		t.Fatalf("ProbeHTTPBanner: %v", err)
	}
	if info.IsTiandy {
		t.Fatalf("Seetong Server: TpseeCAM must NOT be classified as Tiandy: %+v", info)
	}
}

func TestDedupeNmapResultsPerIP(t *testing.T) {
	in := []Result{
		// 1. Tiandy: port 80 (HTTP-verified) + port 3001 (SDK) -> keep single port 80.
		{IP: "10.1.1.219", Port: 3001, Vendor: "tiandy", Via: "nmap"},
		{IP: "10.1.1.219", Port: 80, Vendor: "tiandy", Via: "nmap"},
		// 2. Seetong: duplicate 8091 (from port-80 enrichment + native 8091) -> keep single 8091.
		{IP: "192.168.1.212", Port: 8091, Vendor: "seetong", Via: "nmap"},
		{IP: "192.168.1.212", Port: 8091, Vendor: "seetong", Via: "nmap"},
		// 3. Generic ONVIF HeroSpeed: port 80 (onvif) + untyped 443 -> keep single onvif:80.
		{IP: "192.168.77.146", Port: 80, Vendor: "onvif", Via: "nmap"},
		{IP: "192.168.77.146", Port: 443, Vendor: "", Via: "nmap"},
		// 4. Hikvision: port 80 (onvif) + port 8000 (hikvision) + untyped 443 -> keep single hikvision:8000.
		{IP: "192.168.77.205", Port: 80, Vendor: "onvif", Via: "nmap"},
		{IP: "192.168.77.205", Port: 443, Vendor: "", Via: "nmap"},
		{IP: "192.168.77.205", Port: 8000, Vendor: "hikvision", Via: "nmap"},
		// 5. Tiandy with compat port 8000 open: actively HTTP-verified tiandy:80 beats port-only hikvision:8000.
		{IP: "192.168.1.181", Port: 8000, Vendor: "hikvision", Via: "nmap"},
		{IP: "192.168.1.181", Port: 80, Vendor: "tiandy", Via: "nmap"},
		{IP: "192.168.1.181", Port: 3001, Vendor: "tiandy", Via: "nmap"},
		// 6. Dahua: 37777 + 37778 + untyped 80 -> keep single dahua:37777.
		{IP: "10.1.1.200", Port: 80, Vendor: "", Via: "nmap"},
		{IP: "10.1.1.200", Port: 37778, Vendor: "dahua", Via: "nmap"},
		{IP: "10.1.1.200", Port: 37777, Vendor: "dahua", Via: "nmap"},
		// 7. Uniview metadata merge across same-vendor 80 + 443.
		{IP: "192.168.1.40", Port: 443, Vendor: "uniview", MAC: "aa:bb:cc:11:22:33", Via: "nmap"},
		{IP: "192.168.1.40", Port: 80, Vendor: "uniview", Model: "IPC2124", Via: "nmap"},
	}

	got := dedupeNmapResults(in)
	want := []Result{
		{IP: "10.1.1.219", Port: 80, Vendor: "tiandy", Via: "nmap"},
		{IP: "192.168.1.212", Port: 8091, Vendor: "seetong", Via: "nmap"},
		{IP: "192.168.77.146", Port: 80, Vendor: "onvif", Via: "nmap"},
		{IP: "192.168.77.205", Port: 8000, Vendor: "hikvision", Via: "nmap"},
		{IP: "192.168.1.181", Port: 80, Vendor: "tiandy", Via: "nmap"},
		{IP: "10.1.1.200", Port: 37777, Vendor: "dahua", Via: "nmap"},
		{IP: "192.168.1.40", Port: 80, Vendor: "uniview", Model: "IPC2124", MAC: "aa:bb:cc:11:22:33", Via: "nmap"},
	}
	if len(got) != len(want) {
		t.Fatalf("dedupeNmapResults returned %d rows, want %d:\n%+v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("got[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}
}
