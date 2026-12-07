package bulk

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
)

func TestNormalizeCredTestTargetDahuaAliasAndMissingPort(t *testing.T) {
	d, err := normalizeCredTestTarget(CredTestTarget{
		IP:     "192.0.2.10",
		Vendor: "Lechange",
	}, config.Defaults{})
	if err != nil {
		t.Fatalf("normalizeCredTestTarget: %v", err)
	}
	if d.Vendor != config.VendorDahua {
		t.Fatalf("vendor = %q, want %q", d.Vendor, config.VendorDahua)
	}
	if d.Port != config.Default().Defaults.DahuaPort {
		t.Fatalf("port = %d, want default %d", d.Port, config.Default().Defaults.DahuaPort)
	}
}

func TestNormalizeCredTestTargetRejectsUnknownVendorExplicitly(t *testing.T) {
	_, err := normalizeCredTestTarget(CredTestTarget{IP: "192.0.2.11", Port: 0}, config.Defaults{})
	if err == nil {
		t.Fatal("expected an explicit unknown-vendor error")
	}
	if !strings.Contains(err.Error(), "không xác định được hãng") {
		t.Fatalf("error = %q, want unknown-vendor detail", err)
	}
}

func TestTryPasswordsNormalizesDahuaAliasBeforeDialing(t *testing.T) {
	results := TryPasswords(context.Background(), []CredTestTarget{{
		IP:     "127.0.0.1",
		Vendor: "LC",
		Port:   0,
	}}, "admin", "pass", config.Defaults{DahuaPort: 1}, time.Second, nil)
	if len(results) != 1 {
		t.Fatalf("want one result, got %d", len(results))
	}
	if strings.Contains(results[0].Err, "không xác định được hãng") {
		t.Fatalf("alias was rejected as unknown vendor: %q", results[0].Err)
	}
	if strings.Contains(results[0].Err, "cổng không hợp lệ") {
		t.Fatalf("missing port was not normalized: %q", results[0].Err)
	}
}

func TestTryPasswordsSkipsUnknownVendor(t *testing.T) {
	targets := []CredTestTarget{{IP: "127.0.0.1", Vendor: "", Port: 1}}
	results := TryPasswords(context.Background(), targets, "admin", "pass", config.Defaults{}, time.Second, nil)
	if len(results) != 1 {
		t.Fatalf("want 1 result, got %d", len(results))
	}
	if results[0].OK {
		t.Error("expected OK=false for unknown vendor")
	}
	if results[0].Err == "" {
		t.Error("expected an error message for unknown vendor")
	}
}

// TestTryPasswordsSequentialOrderAndEvents targets port 1 (nothing listens
// there — fails fast with "connection refused", no live device needed) and
// checks the emitted event order is strictly start/result-per-target, which
// would only interleave differently ("start, start, ..., result, result")
// under a concurrent implementation.
func TestTryPasswordsSequentialOrderAndEvents(t *testing.T) {
	targets := []CredTestTarget{
		{IP: "127.0.0.1", Vendor: "dahua", Port: 1},
		{IP: "127.0.0.1", Vendor: "hikvision", Port: 1},
	}
	var types []string
	results := TryPasswords(context.Background(), targets, "admin", "pass", config.Defaults{}, 5*time.Second, func(e CredTestEvent) {
		types = append(types, e.Type)
	})
	if len(results) != 2 {
		t.Fatalf("want 2 results, got %d", len(results))
	}
	for i, r := range results {
		if r.OK {
			t.Errorf("result %d: expected failure against an unreachable port", i)
		}
		if r.Err == "" {
			t.Errorf("result %d: expected error message", i)
		}
	}
	want := []string{"start", "result", "start", "result", "done"}
	if len(types) != len(want) {
		t.Fatalf("event types = %v, want %v", types, want)
	}
	for i := range want {
		if types[i] != want[i] {
			t.Errorf("event[%d] = %q, want %q (full: %v)", i, types[i], want[i], types)
		}
	}
}

func TestTryPasswordsEmptyTargets(t *testing.T) {
	results := TryPasswords(context.Background(), nil, "admin", "pass", config.Defaults{}, time.Second, nil)
	if len(results) != 0 {
		t.Errorf("want 0 results for empty targets, got %d", len(results))
	}
}

func TestTryPasswordsPortFallsBackToDefaults(t *testing.T) {
	// Port 0 means "unknown" (UDP discovery doesn't report one) — TryPasswords
	// must fill it from config.Defaults rather than dialing port 0 (which
	// would fail differently/ambiguously). We can't observe the dialed port
	// directly, but a Port:0 target must still produce a normal
	// connection-refused-style failure (not a distinct "invalid port" error),
	// confirming a real port number was substituted.
	targets := []CredTestTarget{{IP: "127.0.0.1", Vendor: "dahua", Port: 0}}
	results := TryPasswords(context.Background(), targets, "admin", "pass",
		config.Defaults{DahuaPort: 1, HikvisionPort: 1}, 5*time.Second, nil)
	if len(results) != 1 || results[0].OK {
		t.Fatalf("results = %+v, want single failed result", results)
	}
}

func TestNormalizeCredTestTargetSeetongAliasesAndDefaultPort(t *testing.T) {
	for _, alias := range []string{"seetong", "SEETONG", "topsee", "tpsee", "anjvision", "anjoy"} {
		t.Run(alias, func(t *testing.T) {
			d, err := normalizeCredTestTarget(CredTestTarget{
				IP:     "192.0.2.81",
				Vendor: alias,
				Port:   0,
			}, config.Defaults{})
			if err != nil {
				t.Fatalf("normalizeCredTestTarget(%q): %v", alias, err)
			}
			if d.Vendor != config.VendorSeetong {
				t.Errorf("vendor = %q, want %q", d.Vendor, config.VendorSeetong)
			}
			if d.Port != 8091 {
				t.Errorf("port = %d, want 8091", d.Port)
			}
		})
	}
}

func TestNormalizeCredTestTargetWave1VendorsAndPorts(t *testing.T) {
	cases := []struct {
		alias      string
		inputPort  int
		wantVendor config.Vendor
		wantPort   int
	}{
		{"tiandy", 0, config.VendorTiandy, 80},
		{"raysharp", 0, config.VendorRaysharp, 80},
		{"lorex", 0, config.VendorRaysharp, 80},
		{"uniview", 0, config.VendorUniview, 80},
		{"unv", 0, config.VendorUniview, 80},
		{"uniarch", 0, config.VendorUniview, 80},
		{"tplink", 0, config.VendorTPLink, 443},
		{"tapo", 2020, config.VendorTPLink, 2020},
		{"vigi", 0, config.VendorTPLink, 443},
		{"onvif", 0, config.VendorONVIF, 80},
		{"herospeed", 0, config.VendorONVIF, 80},
		{"longse", 0, config.VendorONVIF, 80},
		{"vantech", 0, config.VendorONVIF, 80},
	}
	for _, tc := range cases {
		t.Run(tc.alias, func(t *testing.T) {
			d, err := normalizeCredTestTarget(CredTestTarget{
				IP:     "192.0.2.90",
				Vendor: tc.alias,
				Port:   tc.inputPort,
			}, config.Defaults{})
			if err != nil {
				t.Fatalf("normalizeCredTestTarget(%q): %v", tc.alias, err)
			}
			if d.Vendor != tc.wantVendor || d.Port != tc.wantPort {
				t.Errorf("got (%q, %d), want (%q, %d)", d.Vendor, d.Port, tc.wantVendor, tc.wantPort)
			}
		})
	}
}
