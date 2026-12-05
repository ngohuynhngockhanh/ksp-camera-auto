package livehub

import (
	"context"
	"errors"
	"fmt"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/camera"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/proxy"
)

const kbvisionFallbackPort = 8888

// ResolveSourceFunc optionally redirects an offline camera to its linked NVR
// channel (matching server.liveSource).
type ResolveSourceFunc func(cam config.Device, reqChannel int) (config.Device, int)

// NewDahuaSourceFactory returns a SourceFactory backed by pure-Go Dahua DVRIP
// RealPlay (internal/dahua.OpenRealPlay). Non-Dahua vendors cleanly return
// ErrUnsupportedVendor so clients fall back to MJPEG until Phase 3 adds RTSP.
func NewDahuaSourceFactory(inv *config.Inventory, dialOpts dahua.DialOptions, resolve ResolveSourceFunc) SourceFactory {
	return func(ctx context.Context, key StreamKey) (StreamSource, error) {
		if inv == nil {
			return nil, ErrDeviceNotFound
		}
		origDev, ok := inv.Get(key.DeviceID)
		if !ok {
			return nil, fmt.Errorf("%w: %s", ErrDeviceNotFound, key.DeviceID)
		}

		dev, ch := origDev, key.Channel
		if resolve != nil {
			dev, ch = resolve(origDev, key.Channel)
		}
		if dev.Vendor != config.VendorDahua {
			return nil, fmt.Errorf("%w: %s", ErrUnsupportedVendor, dev.Vendor)
		}

		sess, err := openDahuaWithPortFallback(ctx, dev, ch, key.Stream, dialOpts)
		if err == nil {
			return sess, nil
		}

		// Runtime NVR fallback if direct camera RealPlay failed and camera has a linked NVR.
		if origDev.NVRID != "" && origDev.NVRID != origDev.ID && dev.ID == origDev.ID {
			if nvr, ok := inv.Get(origDev.NVRID); ok && nvr.Vendor == config.VendorDahua {
				nvrCh := origDev.NVRChannel - 1
				if nvrCh < 0 {
					nvrCh = 0
				}
				if nvrSess, nvrErr := openDahuaWithPortFallback(ctx, nvr, nvrCh, key.Stream, dialOpts); nvrErr == nil {
					return nvrSess, nil
				}
			}
		}

		return nil, err
	}
}

// NewDahuaSource opens a live Dahua/KBVision DVRIP RealPlay StreamSource for
// dev on 0-based channel and stream (0=Main, 1=Sub1, 2=Sub2), automatically
// falling back from configured port 37777 to KBVision port 8888 if unreachable.
func NewDahuaSource(ctx context.Context, dev config.Device, channel, stream int, dialOpts dahua.DialOptions) (StreamSource, error) {
	return openDahuaWithPortFallback(ctx, dev, channel, stream, dialOpts)
}

func openDahuaWithPortFallback(ctx context.Context, dev config.Device, ch, stream int, dialOpts dahua.DialOptions) (*dahua.RealPlaySession, error) {
	port := dev.Port
	if port <= 0 {
		port = 37777
	}
	if dialOpts.Dial == nil {
		rd := proxy.NewRouterDialer(proxy.EffectiveConfig(ctx), dev.Proxy, dialOpts.Timeout)
		if pURL, useProxy, err := rd.Resolve(dev.Host); useProxy {
			dialOpts.Proxied = true
			if err == nil {
				dialOpts.ProxyKey = proxy.KeyHash(pURL)
			}
		}
		dialOpts.Dial = rd.DialContext
	}
	sess, err := dahua.OpenRealPlay(ctx, dev.Host, port, dev.Username, dev.Password, ch, stream, dialOpts)
	if err == nil {
		return sess, nil
	}
	// KBVision OEM devices configured on 37777 often listen on 8888 instead.
	if port == 37777 && errors.Is(err, dahua.ErrDialUnreachable) && ctx.Err() == nil {
		fbSess, fbErr := dahua.OpenRealPlay(ctx, dev.Host, kbvisionFallbackPort, dev.Username, dev.Password, ch, stream, dialOpts)
		if fbErr == nil {
			if camera.OnDahuaPortFallback != nil && dev.ID != "" {
				camera.OnDahuaPortFallback(dev.ID, kbvisionFallbackPort)
			}
			return fbSess, nil
		}
		if errors.Is(fbErr, dahua.ErrAuthFailed) || errors.Is(fbErr, dahua.ErrAccountLocked) {
			return nil, fbErr
		}
	}
	return nil, err
}
