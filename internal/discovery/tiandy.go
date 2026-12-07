package discovery

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/tiandy"
)

// Injectable hook so unit tests can exercise Tiandy port-80/8081 enrichment
// deterministically without touching the LAN.
var tiandyProbeHTTPBanner = tiandy.ProbeHTTPBanner

// enrichPort80Tiandy probes discovered HTTP hosts (port 80 or legacy 8081)
// whose Vendor is still empty via Tiandy's unauthenticated HTTP banner and
// SessionCheck/Digest realm="CGI" endpoints. MUST run BEFORE enrichPort80Seetong
// so Seetong (Server: TpseeCAM) and Tiandy (NVSS/CGI) never misclassify each other.
func enrichPort80Tiandy(ctx context.Context, results []Result) {
	if ctx == nil {
		ctx = context.Background()
	}
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)

	for i := range results {
		if (results[i].Port != 80 && results[i].Port != 8081) || results[i].Vendor != "" || results[i].IP == "" {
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
			info, err := tiandyProbeHTTPBanner(probeCtx, ip, results[idx].Port, 1500*time.Millisecond)
			if err != nil || !info.IsTiandy {
				return
			}
			results[idx].Vendor = "tiandy"
		}()
	}
	wg.Wait()
}
