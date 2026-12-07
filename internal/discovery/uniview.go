package discovery

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/uniview"
)

// Injectable hook so unit tests can exercise Uniview LAPI port-80/443 enrichment
// deterministically without touching the LAN.
var univiewProbeLAPIHTTP = uniview.ProbeLAPIHTTP

// enrichPort80Uniview probes discovered port-80/443 hosts whose Vendor is still
// empty via Uniview's unauthenticated /LAPI/V1.0/System/DeviceBasicInfo probe.
func enrichPort80Uniview(ctx context.Context, results []Result) {
	if ctx == nil {
		ctx = context.Background()
	}
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)

	for i := range results {
		if (results[i].Port != 80 && results[i].Port != 443) || results[i].Vendor != "" || results[i].IP == "" {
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
			info, err := univiewProbeLAPIHTTP(probeCtx, ip, results[idx].Port, 1500*time.Millisecond)
			if err != nil || !info.IsUniview {
				return
			}
			results[idx].Vendor = "uniview"
			if results[idx].Model == "" && strings.TrimSpace(info.Model) != "" {
				results[idx].Model = strings.TrimSpace(info.Model)
			}
			if results[idx].Name == "" && strings.TrimSpace(info.DeviceName) != "" {
				results[idx].Name = strings.TrimSpace(info.DeviceName)
			}
			if results[idx].MAC == "" && strings.TrimSpace(info.MAC) != "" {
				results[idx].MAC = strings.ToLower(strings.TrimSpace(info.MAC))
			}
		}()
	}
	wg.Wait()
}
