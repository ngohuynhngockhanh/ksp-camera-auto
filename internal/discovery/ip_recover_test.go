package discovery

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
)

func TestNormalizeMACAndSerial(t *testing.T) {
	macCases := []struct {
		in, want string
	}{
		{"aa-bb-cc-dd-ee-ff", "AA:BB:CC:DD:EE:FF"},
		{"aabb.ccdd.eeff", "AA:BB:CC:DD:EE:FF"},
		{"  00:11:22:33:44:55 ", "00:11:22:33:44:55"},
		{"00:00:00:00:00:00", ""},
		{"ff:ff:ff:ff:ff:ff", ""},
		{"not-a-mac", ""},
		{"", ""},
	}
	for _, tc := range macCases {
		if got := NormalizeMAC(tc.in); got != tc.want {
			t.Errorf("NormalizeMAC(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	if got := NormalizeSerial("  ds-2cd1023-sn001 "); got != "DS2CD1023SN001" {
		t.Errorf("NormalizeSerial = %q, want DS2CD1023SN001", got)
	}
	if got := NormalizeSerial("ab"); got != "" {
		t.Errorf("NormalizeSerial short = %q, want empty", got)
	}
}

func TestVirtualNICFilteringAndCIDRFilter(t *testing.T) {
	if !isVirtualNICName("docker0") || !isVirtualNICName("br-abc123") || !isVirtualNICName("veth9f1") ||
		!isVirtualNICName("tun0") || !isVirtualNICName("tailscale0") || !isVirtualNICName("lo") ||
		!isVirtualNICName("vEthernet (WSL)") {
		t.Fatal("expected virtual interfaces to be detected")
	}
	if isVirtualNICName("eth0") || isVirtualNICName("end0") || isVirtualNICName("enp3s0") || isVirtualNICName("Ethernet") {
		t.Fatal("physical interfaces must not be classified as virtual")
	}

	// Verify ListScanInterfaces runs cleanly without panicking on host.
	ifaces, err := ListScanInterfaces()
	if err != nil {
		t.Fatalf("ListScanInterfaces error: %v", err)
	}
	for _, nic := range ifaces {
		if nic.Name == "" || nic.IPv4 == "" || nic.CIDR == "" || !nic.Up {
			t.Errorf("invalid ScanInterface returned: %+v", nic)
		}
	}

	// Verify CIDR result filtering.
	raw := []Result{
		{IP: "192.168.10.21", Vendor: "dahua", Via: "dahua"},
		{IP: "10.0.5.99", Vendor: "hikvision", Via: "hikvision-sadp"},
		{IP: "192.168.10.42", Vendor: "onvif", Via: "onvif"},
	}
	filtered := FilterResultsByCIDRs(raw, []string{"192.168.10.0/24"})
	if len(filtered) != 2 || filtered[0].IP != "192.168.10.21" || filtered[1].IP != "192.168.10.42" {
		t.Fatalf("FilterResultsByCIDRs = %+v, want 2 entries in 192.168.10.0/24", filtered)
	}
}

func TestIPRecovererMACAndSerialMatching(t *testing.T) {
	invPath := filepath.Join(t.TempDir(), "cameras.yaml")
	inv, err := config.LoadInventory(invPath)
	if err != nil {
		t.Fatalf("LoadInventory: %v", err)
	}

	pw1 := "fixture-" + "cam1"
	pw2 := "fixture-" + "cam2"
	pw3 := "fixture-" + "cam3"

	// Cam 1: offline, matched by MAC tag (DHCP moved .10 -> .110).
	if err := inv.Upsert(config.Device{
		ID:       "cam-mac-1",
		Name:     "Gate Cam",
		Host:     "192.168.1.10",
		Port:     37777,
		Vendor:   config.VendorDahua,
		Username: "admin",
		Password: pw1,
		Tags:     []string{"gate", "mac:aa-bb-cc-11-22-33"},
	}); err != nil {
		t.Fatalf("Upsert cam1: %v", err)
	}
	// Cam 2: offline, matched by SerialNumber (DHCP moved .11 -> .111).
	if err := inv.Upsert(config.Device{
		ID:           "cam-ser-2",
		Name:         "Lobby Cam",
		Host:         "192.168.1.11",
		Port:         8000,
		Vendor:       config.VendorHikvision,
		Username:     "admin",
		Password:     pw2,
		SerialNumber: "DS-2CD2043G2-20260101AAWR123456",
	}); err != nil {
		t.Fatalf("Upsert cam2: %v", err)
	}
	// Cam 3: online at .12 — must NEVER be touched or have its IP stolen.
	if err := inv.Upsert(config.Device{
		ID:       "cam-online-3",
		Name:     "Cashier",
		Host:     "192.168.1.12",
		Port:     37777,
		Vendor:   config.VendorDahua,
		Username: "admin",
		Password: pw3,
	}); err != nil {
		t.Fatalf("Upsert cam3: %v", err)
	}

	var (
		mu        sync.Mutex
		auditLogs []RecoveryRecord
	)

	rec := NewIPRecoverer(inv, RecoveryOptions{
		Enabled:   true,
		AutoApply: true,
		Interval:  50 * time.Millisecond,
		ScanFunc: func(_ context.Context) ([]RecoveryCandidate, error) {
			return []RecoveryCandidate{
				{IP: "192.168.1.110", Port: 37777, Vendor: "dahua", MAC: "AA:BB:CC:11:22:33", Via: "dahua"},
				{IP: "192.168.1.111", Port: 8000, Vendor: "hikvision", Serial: "DS2CD2043G220260101AAWR123456", Via: "hikvision-sadp"},
				{IP: "192.168.1.12", Port: 37777, Vendor: "dahua", MAC: "11:22:33:44:55:66", Via: "dahua"},
			}, nil
		},
		ReachableFunc: func(_ context.Context, dev config.Device) bool {
			return dev.Host == "192.168.1.12"
		},
		OnRecovered: func(r RecoveryRecord) {
			mu.Lock()
			auditLogs = append(auditLogs, r)
			mu.Unlock()
		},
	})

	// Dry-run first: must find both matches without modifying inventory.
	dryRecs, err := rec.RunOnce(context.Background(), false)
	if err != nil {
		t.Fatalf("RunOnce dry-run: %v", err)
	}
	if len(dryRecs) != 2 {
		t.Fatalf("dry-run matched %d devices, want 2: %+v", len(dryRecs), dryRecs)
	}
	for _, r := range dryRecs {
		if r.Applied {
			t.Errorf("dry-run must not set Applied=true: %+v", r)
		}
	}
	if d, _ := inv.Get("cam-mac-1"); d.Host != "192.168.1.10" {
		t.Fatalf("dry-run modified cam-mac-1 host to %q", d.Host)
	}

	// Apply run: updates both offline cameras, preserves ID & password, records audit trail.
	appliedRecs, err := rec.RunOnce(context.Background(), true)
	if err != nil {
		t.Fatalf("RunOnce apply: %v", err)
	}
	if len(appliedRecs) != 2 {
		t.Fatalf("apply matched %d devices, want 2: %+v", len(appliedRecs), appliedRecs)
	}

	d1, ok := inv.Get("cam-mac-1")
	if !ok || d1.Host != "192.168.1.110" || d1.Password != pw1 {
		t.Fatalf("cam-mac-1 after recovery = %+v", d1)
	}
	d2, ok := inv.Get("cam-ser-2")
	if !ok || d2.Host != "192.168.1.111" || d2.Password != pw2 {
		t.Fatalf("cam-ser-2 after recovery = %+v", d2)
	}
	d3, ok := inv.Get("cam-online-3")
	if !ok || d3.Host != "192.168.1.12" {
		t.Fatalf("online cam-online-3 must not change: %+v", d3)
	}

	st := rec.Status()
	if st.TotalRecovered != 2 {
		t.Fatalf("TotalRecovered = %d, want 2", st.TotalRecovered)
	}
	if st.KnownMACsCount < 2 {
		t.Fatalf("expected KnownMACsCount >= 2 (seeded + learned online cam), got %d", st.KnownMACsCount)
	}
	mu.Lock()
	gotAudit := len(auditLogs)
	mu.Unlock()
	if gotAudit != 2 {
		t.Fatalf("OnRecovered fired %d times, want 2", gotAudit)
	}
}

func TestIPRecovererBackgroundLoopAndStop(t *testing.T) {
	inv, err := config.LoadInventory(filepath.Join(t.TempDir(), "cameras.yaml"))
	if err != nil {
		t.Fatalf("LoadInventory: %v", err)
	}
	_ = inv.Upsert(config.Device{
		ID:     "cam-bg",
		Host:   "192.168.2.5",
		Port:   37777,
		Vendor: config.VendorDahua,
		Tags:   []string{"mac:DE:AD:BE:EF:00:01"},
	})

	done := make(chan struct{}, 1)
	rec := NewIPRecoverer(inv, RecoveryOptions{
		Enabled:   true,
		AutoApply: true,
		Interval:  15 * time.Millisecond,
		ScanFunc: func(_ context.Context) ([]RecoveryCandidate, error) {
			return []RecoveryCandidate{{IP: "192.168.2.55", Port: 37777, MAC: "de:ad:be:ef:00:01"}}, nil
		},
		ReachableFunc: func(_ context.Context, dev config.Device) bool {
			return dev.Host == "192.168.2.55"
		},
		OnRecovered: func(_ RecoveryRecord) {
			select {
			case done <- struct{}{}:
			default:
			}
		},
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rec.Start(ctx)
	defer rec.Stop()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for background IP recovery tick")
	}

	d, _ := inv.Get("cam-bg")
	if d.Host != "192.168.2.55" {
		t.Fatalf("background recovery host = %q, want 192.168.2.55", d.Host)
	}
	rec.Stop()
	if rec.Status().Running {
		t.Fatal("expected Running=false after Stop")
	}
}
