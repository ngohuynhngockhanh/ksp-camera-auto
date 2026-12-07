package discovery

import (
	"context"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/proxy"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/seetong"
)

// Injectable hooks so unit tests can exercise Seetong discovery and port-80
// enrichment deterministically without touching the real LAN.
var (
	seetongDiscoverUDP     = seetong.DiscoverUDP
	seetongProbeHTTPBanner = seetong.ProbeHTTPBanner
	seetongProbeTCPPort    = probeSeetongTCPPort
)

// scanSeetong broadcasts a Topsee/Seetong SYSTEM_SEARCHIPC_MESSAGE (Msg_code="1")
// probe on UDP 3001 and converts replies into discovery.Result entries.
func scanSeetong(ctx context.Context, timeout time.Duration) ([]Result, error) {
	devs, err := seetongDiscoverUDP(ctx, timeout)
	if err != nil {
		return nil, err
	}
	results := make([]Result, 0, len(devs))
	for _, dev := range devs {
		ip := strings.TrimSpace(dev.IP)
		if ip == "" {
			continue
		}
		port := dev.PTZPort
		if port <= 0 {
			port = seetong.DefaultPort
		}
		model := strings.TrimSpace(dev.DeviceModule)
		if model == "" {
			model = strings.TrimSpace(dev.DeviceType)
		}
		results = append(results, Result{
			IP:     ip,
			Port:   port,
			Vendor: "seetong",
			Model:  model,
			MAC:    strings.ToLower(strings.TrimSpace(dev.MAC)),
			Name:   strings.TrimSpace(dev.OSDTitle),
			Via:    "seetong",
		})
	}
	return results, nil
}

// enrichPort80Seetong probes discovered port-80 hosts whose Vendor is still
// empty for either the "Server: TpseeCAM" HTTP banner or an open Seetong
// control port (TCP 8091), labeling matched hosts as vendor "seetong" on 8091.
func enrichPort80Seetong(ctx context.Context, results []Result) {
	if ctx == nil {
		ctx = context.Background()
	}
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)

	for i := range results {
		if results[i].Port != 80 || results[i].Vendor != "" || results[i].IP == "" {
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
			baseURL := "http://" + net.JoinHostPort(ip, "80")
			if seetongProbeHTTPBanner(probeCtx, baseURL) || seetongProbeTCPPort(probeCtx, ip, seetong.DefaultPort) {
				results[idx].Vendor = "seetong"
				results[idx].Port = seetong.DefaultPort
			}
		}()
	}
	wg.Wait()
}

func probeSeetongTCPPort(ctx context.Context, ip string, port int) bool {
	if strings.TrimSpace(ip) == "" || port <= 0 {
		return false
	}
	timeout := 1200 * time.Millisecond
	if dl, ok := ctx.Deadline(); ok {
		if rem := time.Until(dl); rem > 0 && rem < timeout {
			timeout = rem
		}
	}
	dialCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	dialFn := proxy.DialContextWithTimeoutFunc(timeout)
	conn, err := dialFn(dialCtx, "tcp", net.JoinHostPort(ip, strconv.Itoa(port)))
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}
