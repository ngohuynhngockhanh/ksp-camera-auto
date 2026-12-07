package discovery

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/tplink"
)

// Injectable hooks so unit tests can exercise TP-Link UDP 20002 discovery and
// HTTPS/HTTP stok enrichment deterministically without touching the LAN.
var (
	tplinkDiscoverUDP20002 = tplink.DiscoverUDP20002
	tplinkProbeStokHTTPS   = tplink.ProbeStokHTTPS
)

// scanTPLink broadcasts a TP-Link Tapo/VIGI UDP 20002 binary discovery probe
// and converts responding devices into discovery.Result entries.
func scanTPLink(ctx context.Context, timeout time.Duration) ([]Result, error) {
	devs, err := tplinkDiscoverUDP20002(ctx, timeout)
	if err != nil {
		return nil, err
	}
	results := make([]Result, 0, len(devs))
	for _, dev := range devs {
		ip := strings.TrimSpace(dev.IP)
		if ip == "" {
			continue
		}
		port := dev.Port
		if port <= 0 {
			port = tplink.DefaultHTTPSPort
		}
		model := strings.TrimSpace(dev.Model)
		name := model
		if name == "" {
			name = strings.TrimSpace(dev.DeviceType)
		}
		results = append(results, Result{
			IP:     ip,
			Port:   port,
			Vendor: "tplink",
			Model:  model,
			MAC:    strings.ToLower(strings.TrimSpace(dev.MAC)),
			Name:   name,
			Via:    "tplink",
		})
	}
	return results, nil
}

// enrichPort443TPLink probes discovered port-443, port-80, and port-2020 hosts
// whose Vendor is still empty via TP-Link's unauthenticated stok JSON-RPC login
// handshake probe.
func enrichPort443TPLink(ctx context.Context, results []Result) {
	if ctx == nil {
		ctx = context.Background()
	}
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)

	for i := range results {
		p := results[i].Port
		if (p != 443 && p != 80 && p != 2020) || results[i].Vendor != "" || results[i].IP == "" {
			continue
		}
		idx := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}

			probeCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
			defer cancel()

			ip := strings.TrimSpace(results[idx].IP)
			probePort := results[idx].Port
			if probePort == tplink.DefaultONVIFPort {
				// Port 2020 is Tapo/VIGI ONVIF; check whether stok HTTPS :443 answers on the same host.
				probePort = tplink.DefaultHTTPSPort
			}
			res, err := tplinkProbeStokHTTPS(probeCtx, ip, probePort, 1500*time.Millisecond)
			if err != nil || res == nil || !res.IsTPLink {
				return
			}
			results[idx].Vendor = "tplink"
			if results[idx].Port == tplink.DefaultONVIFPort {
				results[idx].Port = probePort
			}
		}()
	}
	wg.Wait()
}
