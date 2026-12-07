package discovery

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/seetong"
)

func TestScanSeetongMapping(t *testing.T) {
	orig := seetongDiscoverUDP
	t.Cleanup(func() { seetongDiscoverUDP = orig })

	seetongDiscoverUDP = func(ctx context.Context, timeout time.Duration) ([]seetong.DiscoveredDevice, error) {
		return []seetong.DiscoveredDevice{
			{
				IP:           "192.168.1.181",
				MAC:          "AA:BB:CC:DD:EE:FF",
				DeviceModule: "TR38Y22",
				PTZPort:      8091,
				OSDTitle:     "Bàn 01",
			},
			{
				IP:         "192.168.1.182",
				MAC:        "11:22:33:44:55:66",
				DeviceType: "TR38Y51",
				PTZPort:    0, // defaults to 8091
			},
			{
				IP: "", // skipped
			},
		}, nil
	}

	res, err := scanSeetong(context.Background(), time.Second)
	if err != nil {
		t.Fatalf("scanSeetong: %v", err)
	}
	if len(res) != 2 {
		t.Fatalf("len = %d, want 2: %+v", len(res), res)
	}
	if res[0].IP != "192.168.1.181" || res[0].Port != 8091 || res[0].Vendor != "seetong" ||
		res[0].Model != "TR38Y22" || res[0].MAC != "aa:bb:cc:dd:ee:ff" || res[0].Name != "Bàn 01" || res[0].Via != "seetong" {
		t.Errorf("unexpected res[0]: %+v", res[0])
	}
	if res[1].IP != "192.168.1.182" || res[1].Port != 8091 || res[1].Vendor != "seetong" || res[1].Model != "TR38Y51" {
		t.Errorf("unexpected res[1]: %+v", res[1])
	}
}

func TestEnrichPort80Seetong(t *testing.T) {
	origBanner := seetongProbeHTTPBanner
	origTCP := seetongProbeTCPPort
	t.Cleanup(func() {
		seetongProbeHTTPBanner = origBanner
		seetongProbeTCPPort = origTCP
	})

	seetongProbeHTTPBanner = func(ctx context.Context, baseURL string) bool {
		return strings.Contains(baseURL, "192.168.1.10")
	}
	seetongProbeTCPPort = func(ctx context.Context, ip string, port int) bool {
		return ip == "192.168.1.11" && port == 8091
	}

	results := []Result{
		{IP: "192.168.1.10", Port: 80, Vendor: "", Via: "nmap"},           // matched via TpseeCAM HTTP banner
		{IP: "192.168.1.11", Port: 80, Vendor: "", Via: "nmap"},           // matched via TCP 8091 probe
		{IP: "192.168.1.12", Port: 80, Vendor: "", Via: "nmap"},           // non-Seetong
		{IP: "192.168.1.13", Port: 80, Vendor: "hikvision", Via: "nmap"},  // already identified
		{IP: "192.168.1.14", Port: 8000, Vendor: "hikvision", Via: "nmap"},
	}

	enrichPort80Seetong(context.Background(), results)

	if results[0].Vendor != "seetong" || results[0].Port != 8091 {
		t.Errorf("results[0] banner match = %+v, want seetong:8091", results[0])
	}
	if results[1].Vendor != "seetong" || results[1].Port != 8091 {
		t.Errorf("results[1] tcp 8091 match = %+v, want seetong:8091", results[1])
	}
	if results[2].Vendor != "" || results[2].Port != 80 {
		t.Errorf("results[2] non-seetong modified: %+v", results[2])
	}
	if results[3].Vendor != "hikvision" || results[3].Port != 80 {
		t.Errorf("results[3] already-labeled modified: %+v", results[3])
	}
}

func TestSeetongHTTPBannerLiveProbe(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Server", "TpseeCAM")
		w.WriteHeader(http.StatusNotFound) // TR38Y51 stripped web UI returns 404 with Server: TpseeCAM
	}))
	defer ts.Close()

	if !seetong.ProbeHTTPBanner(context.Background(), ts.URL) {
		t.Fatalf("expected ProbeHTTPBanner(%s) = true for 404 TpseeCAM", ts.URL)
	}
}

func TestSeetongONVIFAndNmapHints(t *testing.T) {
	for _, txt := range []string{
		"onvif://www.onvif.org/hardware/TR38Y22",
		"TR38Y51-ONVIF-P2P",
		"Seetong IPC",
		"Topsee Camera",
		"TpseeCAM",
		"DM36x_IPNC",
		"onvif_ipnc",
	} {
		if got := vendorFromText(txt); got != "seetong" {
			t.Errorf("vendorFromText(%q) = %q, want seetong", txt, got)
		}
	}

	if got := onvifPortForVendor("seetong"); got != 8091 {
		t.Errorf("onvifPortForVendor(seetong) = %d, want 8091", got)
	}
	if got := vendorForPort(8091); got != "seetong" {
		t.Errorf("vendorForPort(8091) = %q, want seetong", got)
	}
	if !strings.Contains(","+nmapPorts+",", ",8091,") {
		t.Errorf("nmapPorts %q does not include 8091", nmapPorts)
	}

	nmapOut := `Nmap scan report for 192.168.1.181
Host is up (0.00050s latency).
PORT     STATE SERVICE
8091/tcp open  unknown
`
	parsed := parseNmapOutput(nmapOut)
	if len(parsed) != 1 || parsed[0].IP != "192.168.1.181" || parsed[0].Port != 8091 || parsed[0].Vendor != "seetong" {
		t.Fatalf("parseNmapOutput 8091 = %+v", parsed)
	}
}

func TestScanWaitsForSeetongGoroutine(t *testing.T) {
	orig := seetongDiscoverUDP
	t.Cleanup(func() { seetongDiscoverUDP = orig })

	seetongDiscoverUDP = func(ctx context.Context, timeout time.Duration) ([]seetong.DiscoveredDevice, error) {
		time.Sleep(20 * time.Millisecond)
		return []seetong.DiscoveredDevice{
			{IP: "192.0.2.99", DeviceModule: "TR38Y22", PTZPort: 8091, MAC: "aa:bb:cc:dd:ee:01"},
		}, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	res, err := Scan(ctx, 100*time.Millisecond)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	found := false
	for _, r := range res {
		if r.IP == "192.0.2.99" && r.Vendor == "seetong" && r.Port == 8091 && r.Via == "seetong" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("Scan did not wait for/return Seetong result; got %+v", res)
	}
}
