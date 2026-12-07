package discovery

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/xiongmai"
)

// Injectable hook so unit tests can exercise Xiongmai UDP discovery deterministically.
var xiongmaiDiscoverUDP = xiongmai.DiscoverUDP

// scanXiongmai broadcasts a Sofia NetIP search packet (MsgID 1530) on UDP 34569
// via xiongmai.DiscoverUDP (binding :34569 so MsgID 1531 broadcast replies are
// received) to discover local L2 Xiongmai / XMEye / iCSee / Vitacam devices.
func scanXiongmai(ctx context.Context, timeout time.Duration) ([]Result, error) {
	devs, err := xiongmaiDiscoverUDP(ctx, timeout)
	if err != nil {
		return nil, err
	}
	results := make([]Result, 0, len(devs))
	for _, dev := range devs {
		ip := strings.TrimSpace(dev.IP)
		if ip == "" {
			continue
		}
		port := dev.TCPPort
		if port <= 0 {
			port = xiongmai.DefaultSofiaPort
		}
		model := strings.TrimSpace(dev.DeviceModel)
		if model == "" {
			model = xiongmai.DeviceTypeName(dev.DeviceType)
		}
		results = append(results, Result{
			IP:     ip,
			Port:   port,
			Vendor: "xiongmai",
			Model:  model,
			MAC:    strings.ToLower(strings.TrimSpace(dev.MAC)),
			Name:   strings.TrimSpace(dev.HostName),
			Via:    "xiongmai",
		})
	}
	return results, nil
}

// enrichPort80Xiongmai probes discovered port-80 hosts whose Vendor is empty
// against POST /cgi-bin/login.cgi {"Name":"GetPreLoginInfo"} so CGI-capable
// Xiongmai NVRs/HVRs are accurately labeled even if TCP 34567 was filtered.
func enrichPort80Xiongmai(ctx context.Context, results []Result) {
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
			baseURL := fmt.Sprintf("http://%s:80", results[idx].IP)
			info, err := xiongmai.ProbePreLoginCGI(ctx, baseURL, 1500*time.Millisecond)
			if err != nil || info == nil {
				return
			}
			results[idx].Vendor = "xiongmai"
			if info.TCPPort > 0 {
				results[idx].Port = info.TCPPort
			}
		}()
	}
	wg.Wait()
}
