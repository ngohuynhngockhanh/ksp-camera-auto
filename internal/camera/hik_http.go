//go:build !hiksdk

package camera

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/hik"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/hik8000"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/isapi"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/proxy"
)

// hik8000TestConfig allows unit tests in package camera to override the default
// Port 8000 / TLS 8443 fallback targets and dialer without touching production
// ports. Always guarded by hik8000TestMu.
var (
	hik8000TestMu          sync.RWMutex
	hik8000FallbackPort    = hik8000.DefaultPort
	hik8000FallbackTLSPort = hik8000.DefaultTLSPort
	hik8000CustomDialFunc  hik8000.DialFunc
)

func getHik8000FallbackConfig() (plainPort, tlsPort int, dialFn hik8000.DialFunc) {
	hik8000TestMu.RLock()
	defer hik8000TestMu.RUnlock()
	return hik8000FallbackPort, hik8000FallbackTLSPort, hik8000CustomDialFunc
}

// SetHik8000DialFuncForTest installs a custom Port 8000/8443 dialer used by
// openHikCamera (e.g. to redirect "host:8000" to a loopback fake device in
// tests of other packages) and returns a func restoring the previous one.
// Production code must never call it.
func SetHik8000DialFuncForTest(fn hik8000.DialFunc) (restore func()) {
	hik8000TestMu.Lock()
	prev := hik8000CustomDialFunc
	hik8000CustomDialFunc = fn
	hik8000TestMu.Unlock()
	return func() {
		hik8000TestMu.Lock()
		hik8000CustomDialFunc = prev
		hik8000TestMu.Unlock()
	}
}

// openHikCamera (default pure-Go CGO_ENABLED=0 build) implements runtime
// auto-negotiation for Hikvision and EZVIZ devices:
//   - Port 8000 or 8443: connects directly via pure-Go hik8000.Dial (AutoTLS=true;
//     UseTLS=true when configured port is 8443).
//   - Any other port (e.g. 80): probes HTTP ISAPI (/ISAPI/System/deviceInfo)
//     first. If HTTP fails with 404/403/5xx or connection-refused/unreachable
//     (NEVER on 401 Unauthorized!), automatically falls back to pure-Go
//     hik8000.Dial on port 8000 (AutoTLS=true, TLSPort=8443).
func openHikCamera(ctx context.Context, d config.Device, timeout time.Duration) (*hikCamera, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if timeout <= 0 {
		timeout = 8 * time.Second
	}
	fbPort, fbTLSPort, dialFn := getHik8000FallbackConfig()
	globalCfg := proxy.EffectiveConfig(ctx)
	rd := proxy.NewRouterDialer(globalCfg, d.Proxy, timeout)
	if dialFn == nil {
		dialFn = hik8000.WrapDialContext(rd.DialContext)
	}

	if d.Port == hik8000.DefaultPort || d.Port == hik8000.DefaultTLSPort {
		opts := hik8000.Options{
			Host:     d.Host,
			Port:     fbPort,
			TLSPort:  fbTLSPort,
			UseTLS:   d.Port == hik8000.DefaultTLSPort,
			AutoTLS:  true,
			Username: d.Username,
			Password: d.Password,
			Timeout:  timeout,
			DialFunc: dialFn,
		}
		sdkCli, err := hik8000.Dial(ctx, opts)
		if err != nil {
			return nil, fmt.Errorf("hik8000 dial %s:%d: %w", d.Host, d.Port, err)
		}
		hc := newHik8000Camera(sdkCli, d, timeout)
		hc.globalProxy = globalCfg
		return hc, nil
	}

	httpPort := d.Port
	if httpPort <= 0 {
		httpPort = 80
	}
	httpCli := hik.DialWithDialer(d.Host, httpPort, httpPort == 443, d.Username, d.Password, timeout, rd.DialContext)

	probeTimeout := timeout
	if probeTimeout > 4*time.Second {
		probeTimeout = 4 * time.Second
	}
	probeCtx, cancel := context.WithTimeout(ctx, probeTimeout)
	_, httpErr := httpCli.GetDeviceInfo(probeCtx)
	cancel()

	if httpErr == nil {
		return &hikCamera{client: httpCli, device: d, timeout: timeout, globalProxy: globalCfg}, nil
	}
	if errors.Is(httpErr, isapi.ErrUnauthorized) {
		return nil, fmt.Errorf("hik isapi %s:%d: %w", d.Host, httpPort, httpErr)
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if !shouldFallbackToHik8000(httpErr) {
		return &hikCamera{client: httpCli, device: d, timeout: timeout, globalProxy: globalCfg}, nil
	}

	sdkCli, sdkErr := hik8000.Dial(ctx, hik8000.Options{
		Host:     d.Host,
		Port:     fbPort,
		TLSPort:  fbTLSPort,
		AutoTLS:  true,
		Username: d.Username,
		Password: d.Password,
		Timeout:  timeout,
		DialFunc: dialFn,
	})
	if sdkErr == nil {
		hc := newHik8000Camera(sdkCli, d, timeout)
		hc.globalProxy = globalCfg
		return hc, nil
	}
	if errors.Is(sdkErr, hik8000.ErrAuthFailed) || errors.Is(sdkErr, hik8000.ErrUserLocked) {
		return nil, fmt.Errorf("hik8000 %s:%d: %w", d.Host, fbPort, sdkErr)
	}
	return nil, fmt.Errorf("hik %s:%d: http isapi failed (%v) and port %d fallback failed (%w)", d.Host, httpPort, httpErr, fbPort, sdkErr)
}

func shouldFallbackToHik8000(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, isapi.ErrUnauthorized) {
		return false
	}
	var httpErr *isapi.HTTPStatusError
	if errors.As(err, &httpErr) {
		switch httpErr.StatusCode {
		case http.StatusUnauthorized:
			return false
		case http.StatusForbidden, http.StatusNotFound, http.StatusMethodNotAllowed,
			http.StatusNotImplemented, http.StatusBadGateway, http.StatusServiceUnavailable:
			return true
		default:
			return httpErr.StatusCode >= 500
		}
	}
	// Connection refused, unreachable, EOF, timeout, reset, etc.
	return true
}
