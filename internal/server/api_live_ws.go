package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/camera"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/hik8000"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/livehub"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/proxy"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/seetong"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/tiandy"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/tplink"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/tvt"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/uniview"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/xiongmai"
)

const (
	liveWSWriteTimeout          = 10 * time.Second
	liveWSStatsInterval         = 2 * time.Second
	liveWSPingInterval          = 20 * time.Second
	liveWSSessionTimeout        = 10 * time.Minute
	liveWSMaxReadBytes          = 4096
	defaultLiveRTSPPort         = 554
	dahuaDVRIPPrimaryMaxTimeout = 5 * time.Second
	hikPrimaryMaxTimeout        = 5 * time.Second
	tiandyPrimaryMaxTimeout     = 5 * time.Second
	xiongmaiPrimaryMaxTimeout   = 5 * time.Second
)

type liveSourceOpeners struct {
	openDahua    func(ctx context.Context, dev config.Device, ch, stream int, opts dahua.DialOptions) (livehub.StreamSource, error)
	openHik8000  func(ctx context.Context, opts hik8000.Options, ch, stream int) (livehub.StreamSource, error)
	openTiandy   func(ctx context.Context, opts tiandy.RealPlayOptions, ch, stream int) (livehub.StreamSource, error)
	openXiongmai func(ctx context.Context, opts xiongmai.RealPlayOptions, ch, stream int) (livehub.StreamSource, error)
	openSeetong  func(ctx context.Context, opts livehub.SeetongSourceOptions) (livehub.StreamSource, error)
	openRaysharp func(ctx context.Context, opts livehub.RaysharpSourceOptions) (livehub.StreamSource, error)
	openTVT      func(ctx context.Context, opts livehub.TVTSourceOptions) (livehub.StreamSource, error)
	openTPLink   func(ctx context.Context, opts livehub.TPLinkSourceOptions) (livehub.StreamSource, error)
	openUniview  func(ctx context.Context, opts livehub.UniviewSourceOptions) (livehub.StreamSource, error)
	openONVIF    func(ctx context.Context, opts livehub.ONVIFSourceOptions) (livehub.StreamSource, error)
	openRTSP     func(ctx context.Context, rawURL string, opts livehub.RTSPOptions) (livehub.StreamSource, error)
	proxyConfig  func() proxy.Config
}

func primaryAttemptContext(ctx context.Context, maxTimeout time.Duration) (context.Context, context.CancelFunc) {
	if dl, ok := ctx.Deadline(); ok {
		if rem := time.Until(dl); rem > 2*time.Second {
			half := rem / 2
			if half > maxTimeout {
				half = maxTimeout
			}
			return context.WithTimeout(ctx, half)
		}
		return ctx, nil
	}
	return context.WithTimeout(ctx, maxTimeout)
}

func hik8000LiveOptions(dev config.Device) hik8000.Options {
	return hik8000.Options{
		Host:     dev.Host,
		Port:     hik8000.DefaultPort,
		TLSPort:  hik8000.DefaultTLSPort,
		UseTLS:   dev.Port == hik8000.DefaultTLSPort,
		AutoTLS:  true,
		Username: dev.Username,
		Password: dev.Password,
	}
}

func isLiveDeviceNVR(dev config.Device, channel0 int) bool {
	ch1 := channel0 + 1
	if ch1 < 1 {
		ch1 = 1
	}
	return dev.IsNVR || (dev.NVRID == "" && dev.NVRChannel > 1) || ch1 > 1
}

// buildVendorRTSPURL builds the verified RTSP live URL for all 10 supported camera
// vendors using 0-based channel0 and 0-based stream (0=Main/HD, 1=Sub1/SD, 2=Sub2).
// Matches the exact canonical paths used by internal/{dahua,hik,tiandy,raysharp,xiongmai,tvt,seetong,uniview,tplink,onvif}
// and internal/shinobi/sync.go.
func buildVendorRTSPURL(dev config.Device, channel0, stream int) (string, error) {
	host := strings.TrimSpace(dev.Host)
	if host == "" {
		return "", errors.New("live: device host is empty")
	}
	ch1 := channel0 + 1
	if ch1 < 1 {
		ch1 = 1
	}
	if stream < 0 || stream > 2 {
		stream = 0
	}

	isNVR := isLiveDeviceNVR(dev, channel0)

	var pathAndQuery string
	switch dev.Vendor {
	case config.VendorDahua:
		// Verified: internal/dahua/snapshot.go & internal/shinobi/sync.go
		pathAndQuery = fmt.Sprintf("/cam/realmonitor?channel=%d&subtype=%d", ch1, stream)
	case config.VendorHikvision:
		// Verified: internal/isapi/isapi.go channelID(ch1, stream) & internal/shinobi/sync.go
		pathAndQuery = fmt.Sprintf("/Streaming/Channels/%d", ch1*100+stream+1)
	case config.VendorTiandy:
		// Verified: internal/tiandy/discovery.go BuildRTSPLivePath (IPC /1/1?... vs NVR /cam/realmonitor)
		pathAndQuery = tiandy.BuildRTSPLivePath(isNVR, ch1, stream)
	case config.VendorRaysharp:
		// Verified: internal/raysharp/system.go LiveRTSPURL
		pathAndQuery = fmt.Sprintf("/rtsp/streaming?channel=%d&subtype=%d", ch1, stream)
	case config.VendorXiongmai:
		// Verified: internal/xiongmai/client.go BuildRTSPPath (0=main, 1=sub)
		xmStream := 0
		if stream > 0 {
			xmStream = 1
		}
		pathAndQuery = xiongmai.BuildRTSPPath(dev.Username, dev.Password, ch1, xmStream)
	case config.VendorTVT:
		// Verified: internal/tvt/client.go BuildRTSPLivePath (0=main, >0=sub)
		pathAndQuery = tvt.BuildRTSPLivePath(ch1, stream)
	case config.VendorSeetong:
		// Verified: internal/seetong/client.go BuildRTSPURL (/mpeg4 main, /mpeg4cif sub + MD5 query auth)
		st := 0
		if stream > 0 {
			st = 1
		}
		rtspPort := defaultLiveRTSPPort
		if dev.RTSPPort > 0 && dev.RTSPPort <= 65535 {
			rtspPort = dev.RTSPPort
		}
		return seetong.BuildRTSPURL(host, rtspPort, dev.Username, dev.Password, st), nil
	case config.VendorUniview:
		// Verified: internal/uniview/discovery.go BuildRTSPLivePath (/media/video1..3 IPC, /unicast/cN/sS/live NVR)
		pathAndQuery = uniview.BuildRTSPLivePath(isNVR, ch1, stream)
	case config.VendorTPLink:
		// Verified: internal/tplink/discovery.go BuildRTSPLivePath (/stream1..2 IPC, /live/N/[12]/avm NVR)
		pathAndQuery = tplink.BuildRTSPLivePath(isNVR, ch1, stream)
	case config.VendorONVIF:
		// Static fallback when dynamic ONVIF GetStreamUri is unavailable.
		pathAndQuery = "/0"
	default:
		return "", fmt.Errorf("%w: %s", livehub.ErrUnsupportedVendor, dev.Vendor)
	}

	rtspPort := defaultLiveRTSPPort
	if dev.RTSPPort > 0 && dev.RTSPPort <= 65535 {
		rtspPort = dev.RTSPPort
	}
	u := &url.URL{
		Scheme: "rtsp",
		Host:   net.JoinHostPort(host, strconv.Itoa(rtspPort)),
	}
	if dev.Username != "" && dev.Password != "" {
		u.User = url.UserPassword(dev.Username, dev.Password)
	} else if dev.Username != "" {
		u.User = url.User(dev.Username)
	}
	return u.String() + pathAndQuery, nil
}

// resolveVendorLiveRTSPURL returns the live RTSP URL for dev, querying dynamic
// ONVIF StreamURI (via camera.StreamURIProvider) for Generic ONVIF devices with
// automatic fallback to "/0" if the SOAP call fails.
func resolveVendorLiveRTSPURL(ctx context.Context, dev config.Device, channel0, stream int) (string, error) {
	if dev.Vendor == config.VendorONVIF && ctx != nil {
		probeCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
		cam, err := openCamera(probeCtx, dev, 4*time.Second)
		if err == nil {
			defer cam.Close()
			if sp, ok := cam.(camera.StreamURIProvider); ok {
				if rawURI, uerr := sp.StreamURI(probeCtx, channel0, stream); uerr == nil && strings.TrimSpace(rawURI) != "" {
					cancel()
					return attachRTSPCreds(rawURI, dev.Username, dev.Password), nil
				}
			}
		}
		cancel()
	}
	return buildVendorRTSPURL(dev, channel0, stream)
}

func attachRTSPCreds(rawURI, user, pass string) string {
	u, err := url.Parse(strings.TrimSpace(rawURI))
	if err != nil {
		return strings.TrimSpace(rawURI)
	}
	if u.User == nil && user != "" {
		if pass != "" {
			u.User = url.UserPassword(user, pass)
		} else {
			u.User = url.User(user)
		}
	}
	return u.String()
}

func (s *Server) newLiveSourceFactory() livehub.SourceFactory {
	return newMultiVendorLiveSourceFactory(s.inv, dahua.DialOptions{}, s.liveSource, liveSourceOpeners{
		proxyConfig: s.proxyConfig,
	})
}

func newMultiVendorLiveSourceFactory(
	inv *config.Inventory,
	dialOpts dahua.DialOptions,
	resolve livehub.ResolveSourceFunc,
	openers liveSourceOpeners,
) livehub.SourceFactory {
	if openers.openDahua == nil {
		openers.openDahua = livehub.NewDahuaSource
	}
	if openers.openHik8000 == nil {
		openers.openHik8000 = livehub.NewHik8000Source
	}
	if openers.openTiandy == nil {
		openers.openTiandy = livehub.NewTiandySource
	}
	if openers.openXiongmai == nil {
		openers.openXiongmai = livehub.NewXiongmaiSource
	}
	if openers.openSeetong == nil {
		openers.openSeetong = livehub.NewSeetongSource
	}
	if openers.openRaysharp == nil {
		openers.openRaysharp = livehub.NewRaysharpSource
	}
	if openers.openTVT == nil {
		openers.openTVT = livehub.NewTVTSource
	}
	if openers.openTPLink == nil {
		openers.openTPLink = livehub.NewTPLinkSource
	}
	if openers.openUniview == nil {
		openers.openUniview = livehub.NewUniviewSource
	}
	if openers.openONVIF == nil {
		openers.openONVIF = livehub.NewONVIFSource
	}
	if openers.openRTSP == nil {
		openers.openRTSP = func(ctx context.Context, rawURL string, opts livehub.RTSPOptions) (livehub.StreamSource, error) {
			return livehub.NewRTSPSource(ctx, rawURL, opts)
		}
	}

	openOne := func(ctx context.Context, dev config.Device, ch, stream int) (livehub.StreamSource, error) {
		globalProxy := proxy.EffectiveConfig(ctx)
		if openers.proxyConfig != nil {
			globalProxy = openers.proxyConfig()
		}
		rd := proxy.NewRouterDialer(globalProxy, dev.Proxy, 8*time.Second)

		devDialOpts := dialOpts
		if devDialOpts.Dial == nil {
			if pURL, useProxy, err := rd.Resolve(dev.Host); useProxy {
				devDialOpts.Proxied = true
				if err == nil {
					devDialOpts.ProxyKey = proxy.KeyHash(pURL)
				}
			}
			devDialOpts.Dial = rd.DialContext
		}
		rtspOpts := livehub.RTSPOptions{
			Username:    dev.Username,
			Password:    dev.Password,
			DialContext: rd.DialContext,
		}
		isNVR := isLiveDeviceNVR(dev, ch)
		useHTTPS := dev.Port == 443 || dev.Port == 8443
		switch dev.Vendor {
		case config.VendorDahua:
			// Primary: pure-Go Dahua DVRIP RealPlay (37777 / 8888 fallback).
			dvripCtx, dvripCancel := primaryAttemptContext(ctx, dahuaDVRIPPrimaryMaxTimeout)
			src, dvripErr := openers.openDahua(dvripCtx, dev, ch, stream, devDialOpts)
			if dvripCancel != nil {
				dvripCancel()
			}
			if dvripErr == nil {
				return src, nil
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if errors.Is(dvripErr, dahua.ErrAuthFailed) || errors.Is(dvripErr, dahua.ErrAccountLocked) {
				return nil, dvripErr
			}

			// Automatic fallback: Dahua TCP-interleaved RTSP on port 554.
			rtspURL, urlErr := buildVendorRTSPURL(dev, ch, stream)
			if urlErr != nil {
				return nil, dvripErr
			}
			rtspSrc, rtspErr := openers.openRTSP(ctx, rtspURL, rtspOpts)
			if rtspErr == nil {
				log.Printf("live-ws %s (%s): DVRIP RealPlay failed, using RTSP fallback", dev.ID, dev.Host)
				return rtspSrc, nil
			}
			return nil, fmt.Errorf("dahua live failed (dvrip: %v; rtsp: %w)", dvripErr, rtspErr)

		case config.VendorHikvision:
			hikOpts := hik8000LiveOptions(dev)
			hikOpts.DialFunc = hik8000.WrapDialContext(rd.DialContext)
			if dev.Port == hik8000.DefaultPort || dev.Port == hik8000.DefaultTLSPort {
				// Port 8000/8443 configured: prefer pure-Go hik8000 RealPlay, fall back to RTSP 554.
				pCtx, pCancel := primaryAttemptContext(ctx, hikPrimaryMaxTimeout)
				src, hikErr := openers.openHik8000(pCtx, hikOpts, ch, stream)
				if pCancel != nil {
					pCancel()
				}
				if hikErr == nil {
					return src, nil
				}
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				if errors.Is(hikErr, hik8000.ErrAuthFailed) || errors.Is(hikErr, hik8000.ErrUserLocked) {
					return nil, hikErr
				}
				rtspURL, urlErr := buildVendorRTSPURL(dev, ch, stream)
				if urlErr != nil {
					return nil, hikErr
				}
				rtspSrc, rtspErr := openers.openRTSP(ctx, rtspURL, rtspOpts)
				if rtspErr == nil {
					log.Printf("live-ws %s (%s): hik8000 RealPlay failed, using RTSP fallback", dev.ID, dev.Host)
					return rtspSrc, nil
				}
				return nil, fmt.Errorf("hikvision live failed (hik8000: %v; rtsp: %w)", hikErr, rtspErr)
			}

			// Non-8000/8443 port (e.g. port 80 on existing EZVIZ configs): try RTSP first,
			// automatically fall back to pure-Go hik8000 RealPlay on port 8000 (AutoTLS: true).
			rtspURL, urlErr := buildVendorRTSPURL(dev, ch, stream)
			var rtspErr error
			if urlErr == nil {
				pCtx, pCancel := primaryAttemptContext(ctx, hikPrimaryMaxTimeout)
				rtspSrc, err := openers.openRTSP(pCtx, rtspURL, rtspOpts)
				if pCancel != nil {
					pCancel()
				}
				if err == nil {
					return rtspSrc, nil
				}
				rtspErr = err
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
			} else {
				rtspErr = urlErr
			}
			hikSrc, hikErr := openers.openHik8000(ctx, hikOpts, ch, stream)
			if hikErr == nil {
				log.Printf("live-ws %s (%s): RTSP failed, using hik8000 Port 8000 fallback", dev.ID, dev.Host)
				return hikSrc, nil
			}
			return nil, fmt.Errorf("hikvision live failed (rtsp: %v; hik8000: %w)", rtspErr, hikErr)

		case config.VendorTiandy:
			// Primary: pure-Go Tiandy NVSS binary RealPlay over TCP 3001 -> 3000.
			// Use Port=0 unless explicitly configured to 3000/3001 so HTTP :80/:8081
			// configs automatically probe native TCP 3001 -> 3000.
			tdPort := 0
			if dev.Port == tiandy.DefaultSDKPort || dev.Port == tiandy.FallbackSDKPort {
				tdPort = dev.Port
			}
			tdOpts := tiandy.RealPlayOptions{
				Host:        dev.Host,
				Port:        tdPort,
				Username:    dev.Username,
				Password:    dev.Password,
				DialContext: rd.DialContext,
			}
			pCtx, pCancel := primaryAttemptContext(ctx, tiandyPrimaryMaxTimeout)
			src, tdErr := openers.openTiandy(pCtx, tdOpts, ch, stream)
			if pCancel != nil {
				pCancel()
			}
			if tdErr == nil {
				return src, nil
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if errors.Is(tdErr, tiandy.ErrAuthFailed) || errors.Is(tdErr, tiandy.ErrAccountLocked) {
				return nil, tdErr
			}

			// Automatic fallback: Tiandy TCP-interleaved RTSP on port 554.
			rtspURL, urlErr := buildVendorRTSPURL(dev, ch, stream)
			if urlErr != nil {
				return nil, tdErr
			}
			rtspSrc, rtspErr := openers.openRTSP(ctx, rtspURL, rtspOpts)
			if rtspErr == nil {
				log.Printf("live-ws %s (%s): Tiandy NVSS RealPlay failed, using RTSP fallback", dev.ID, dev.Host)
				return rtspSrc, nil
			}
			return nil, fmt.Errorf("tiandy live failed (nvss: %v; rtsp: %w)", tdErr, rtspErr)

		case config.VendorXiongmai:
			// Primary: pure-Go Xiongmai Sofia binary TCP :34567 RealPlay.
			// Map HTTP/RTSP ports automatically to Sofia :34567 while preserving custom Sofia ports.
			xmPort := dev.Port
			if xmPort <= 0 || xmPort == 80 || xmPort == 443 || xmPort == 8080 || xmPort == defaultLiveRTSPPort {
				xmPort = xiongmai.DefaultSofiaPort
			}
			xmOpts := xiongmai.RealPlayOptions{
				Host:        dev.Host,
				Port:        xmPort,
				Username:    dev.Username,
				Password:    dev.Password,
				DialContext: rd.DialContext,
			}
			pCtx, pCancel := primaryAttemptContext(ctx, xiongmaiPrimaryMaxTimeout)
			src, xmErr := openers.openXiongmai(pCtx, xmOpts, ch, stream)
			if pCancel != nil {
				pCancel()
			}
			if xmErr == nil {
				return src, nil
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if errors.Is(xmErr, xiongmai.ErrAuthFailed) || errors.Is(xmErr, xiongmai.ErrAccountLocked) {
				return nil, xmErr
			}

			// Automatic fallback: Xiongmai TCP-interleaved RTSP on port 554.
			rtspURL, urlErr := buildVendorRTSPURL(dev, ch, stream)
			if urlErr != nil {
				return nil, xmErr
			}
			rtspSrc, rtspErr := openers.openRTSP(ctx, rtspURL, rtspOpts)
			if rtspErr == nil {
				log.Printf("live-ws %s (%s): Xiongmai Sofia RealPlay failed, using RTSP fallback", dev.ID, dev.Host)
				return rtspSrc, nil
			}
			return nil, fmt.Errorf("xiongmai live failed (sofia: %v; rtsp: %w)", xmErr, rtspErr)

		case config.VendorSeetong:
			// Native TPS TCP :555 primary -> automatic RTSP fallback + :8091 CTRL 1032 MakeKeyFrame.
			return openers.openSeetong(ctx, livehub.SeetongSourceOptions{
				Host:           dev.Host,
				Port:           dev.Port,
				RTSPPort:       dev.RTSPPort,
				User:           dev.Username,
				Password:       dev.Password,
				Channel:        ch,
				Stream:         stream,
				DialContext:    rd.DialContext,
				RTSPClientOpts: rtspOpts,
			})

		case config.VendorRaysharp:
			// Native HTTP chunked /live.mp4 primary -> automatic RTSP fallback.
			return openers.openRaysharp(ctx, livehub.RaysharpSourceOptions{
				Host:           dev.Host,
				Port:           dev.Port,
				UseHTTPS:       useHTTPS,
				RTSPPort:       dev.RTSPPort,
				User:           dev.Username,
				Password:       dev.Password,
				Channel:        ch,
				Stream:         stream,
				IsNVR:          isNVR,
				DialContext:    rd.DialContext,
				RTSPClientOpts: rtspOpts,
			})

		case config.VendorTVT:
			// Native NVMS-9000 WebSocket primary -> automatic RTSP + ONVIF SetSynchronizationPoint fallback.
			return openers.openTVT(ctx, livehub.TVTSourceOptions{
				Host:           dev.Host,
				Port:           dev.Port,
				UseHTTPS:       useHTTPS,
				RTSPPort:       dev.RTSPPort,
				User:           dev.Username,
				Password:       dev.Password,
				Channel:        ch,
				Stream:         stream,
				DialContext:    rd.DialContext,
				RTSPClientOpts: rtspOpts,
			})

		case config.VendorTPLink:
			// Native TCP :8800 multipart MPEG-TS primary -> automatic RTSP + ONVIF SyncPoint fallback.
			return openers.openTPLink(ctx, livehub.TPLinkSourceOptions{
				Host:           dev.Host,
				Port:           dev.Port,
				RTSPPort:       dev.RTSPPort,
				User:           dev.Username,
				Password:       dev.Password,
				Channel:        ch,
				Stream:         stream,
				IsNVR:          isNVR,
				DialContext:    rd.DialContext,
				RTSPClientOpts: rtspOpts,
			})

		case config.VendorUniview:
			// LAPI LiveStream URI probe + TCP-interleaved RTSP + LAPI ForceIFrame.
			return openers.openUniview(ctx, livehub.UniviewSourceOptions{
				Host:           dev.Host,
				Port:           dev.Port,
				UseHTTPS:       useHTTPS,
				RTSPPort:       dev.RTSPPort,
				User:           dev.Username,
				Password:       dev.Password,
				Channel:        ch,
				Stream:         stream,
				IsNVR:          isNVR,
				DialContext:    rd.DialContext,
				RTSPClientOpts: rtspOpts,
			})

		case config.VendorONVIF:
			// ONVIF GetStreamUri (preserving dual-protocol ports like :80) + RTSP + SetSynchronizationPoint.
			return openers.openONVIF(ctx, livehub.ONVIFSourceOptions{
				Host:           dev.Host,
				Port:           dev.Port,
				UseHTTPS:       useHTTPS,
				RTSPPort:       dev.RTSPPort,
				User:           dev.Username,
				Password:       dev.Password,
				Channel:        ch,
				Stream:         stream,
				DialContext:    rd.DialContext,
				RTSPClientOpts: rtspOpts,
			})

		default:
			return nil, fmt.Errorf("%w: %s", livehub.ErrUnsupportedVendor, dev.Vendor)
		}
	}

	return func(ctx context.Context, key livehub.StreamKey) (livehub.StreamSource, error) {
		if inv == nil {
			return nil, livehub.ErrDeviceNotFound
		}
		origDev, ok := inv.Get(key.DeviceID)
		if !ok {
			return nil, fmt.Errorf("%w: %s", livehub.ErrDeviceNotFound, key.DeviceID)
		}

		dev, ch := origDev, key.Channel
		// Virtual NVR channel entries share the linked NVR's own host IP (e.g.
		// Xiongmai/TVT per-channel rows with host == nvr.Host and nvrChannel > 0).
		// Route directly to the parent NVR on NVRChannel-1 instead of probing
		// the NVR IP as a standalone channel 0 device.
		if origDev.NVRID != "" && origDev.NVRID != origDev.ID && origDev.NVRChannel > 0 {
			if nvr, ok := inv.Get(origDev.NVRID); ok && strings.EqualFold(strings.TrimSpace(origDev.Host), strings.TrimSpace(nvr.Host)) {
				dev = nvr
				if ch == 0 {
					ch = origDev.NVRChannel - 1
				}
			}
		}
		if dev.ID == origDev.ID && resolve != nil {
			dev, ch = resolve(origDev, key.Channel)
		}
		if dev.ID == origDev.ID && dev.NVRID == "" && ch == 0 && dev.NVRChannel > 1 {
			ch = dev.NVRChannel - 1
		}
		if ch < 0 {
			ch = 0
		}

		src, err := openOne(ctx, dev, ch, key.Stream)
		if err == nil {
			return src, nil
		}

		// Runtime NVR fallback if direct camera failed and camera has a linked NVR.
		if ctx.Err() == nil && origDev.NVRID != "" && origDev.NVRID != origDev.ID && dev.ID == origDev.ID {
			if nvr, ok := inv.Get(origDev.NVRID); ok {
				nvrCh := origDev.NVRChannel - 1
				if nvrCh < 0 {
					nvrCh = 0
				}
				if nvrSrc, nvrErr := openOne(ctx, nvr, nvrCh, key.Stream); nvrErr == nil {
					return nvrSrc, nil
				}
			}
		}

		return nil, err
	}
}

type liveWSClientCmd struct {
	Cmd    string `json:"cmd"`
	Stream int    `json:"stream"`
}

// isAllowedWSOrigin defends /api/live/ws against Cross-Site WebSocket Hijacking
// (CSWSH) while remaining 100% compatible with direct LAN access, FRPC HTTP
// vhosts (X-Forwarded-Host), and 2-hop Yamux Fleet Proxy SSO requests where
// req.Host was rewritten to 127.0.0.1:2028 by inut-bida-agent.
func isAllowedWSOrigin(r *http.Request) bool {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	if strings.EqualFold(u.Host, r.Host) {
		return true
	}
	if xfh := strings.TrimSpace(r.Header.Get("X-Forwarded-Host")); xfh != "" {
		first := strings.TrimSpace(strings.Split(xfh, ",")[0])
		if first != "" && strings.EqualFold(u.Host, first) {
			return true
		}
	}
	if isValidStaffProxyRequest(r) {
		return true
	}
	return false
}

// handleLiveWS serves GET /api/live/ws?id=&channel=0&stream=1&mode=fmp4|raw.
// It multiplexes live fMP4 (Tier 1) or raw WebCodecs (Tier 2) frames from the
// shared livehub onto a single WebSocket, supporting seamless SD<->HD stream
// switching over JSON text control frames without reconnecting.
func (s *Server) handleLiveWS(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if !isAllowedWSOrigin(r) {
		writeErr(w, http.StatusForbidden, "origin not allowed")
		return
	}

	q := r.URL.Query()
	id := strings.TrimSpace(q.Get("id"))
	if id == "" {
		writeErr(w, http.StatusBadRequest, "missing device id")
		return
	}
	if _, found := s.inv.Get(id); !found {
		writeErr(w, http.StatusNotFound, "device not found")
		return
	}
	channel := atoiDefault(q.Get("channel"), 0)
	if channel < 0 {
		writeErr(w, http.StatusBadRequest, "invalid channel")
		return
	}
	stream := atoiDefault(q.Get("stream"), 1) // Sub1 SD default
	if stream < 0 || stream > 2 {
		writeErr(w, http.StatusBadRequest, "invalid stream (must be 0, 1, or 2)")
		return
	}
	mode := livehub.ModeFMP4
	if strings.EqualFold(strings.TrimSpace(q.Get("mode")), "raw") {
		mode = livehub.ModeRaw
	}

	if s.liveHub == nil {
		writeErr(w, http.StatusServiceUnavailable, "live hub unavailable")
		return
	}

	// Origin has already been explicitly verified by isAllowedWSOrigin above.
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: true,
	})
	if err != nil {
		return
	}
	conn.SetReadLimit(liveWSMaxReadBytes)

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	key := livehub.StreamKey{
		DeviceID: id,
		Channel:  channel,
		Stream:   stream,
	}

	sub, err := s.liveHub.Subscribe(ctx, key, mode)
	if err != nil {
		code := liveWSErrorCode(err)
		_ = writeLiveWSJSON(ctx, conn, map[string]string{
			"type":    "error",
			"code":    code,
			"message": err.Error(),
		})
		_ = conn.Close(websocket.StatusPolicyViolation, code)
		return
	}
	defer func() {
		if sub != nil {
			sub.Close()
		}
	}()

	cmdCh := make(chan liveWSClientCmd, 8)
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		for {
			typ, data, rerr := conn.Read(ctx)
			if rerr != nil {
				cancel()
				return
			}
			if typ != websocket.MessageText {
				continue
			}
			var cmd liveWSClientCmd
			if json.Unmarshal(data, &cmd) != nil {
				continue
			}
			select {
			case cmdCh <- cmd:
			case <-ctx.Done():
				return
			}
		}
	}()

	statsTicker := time.NewTicker(liveWSStatsInterval)
	defer statsTicker.Stop()
	pingTicker := time.NewTicker(liveWSPingInterval)
	defer pingTicker.Stop()
	sessionTimer := time.NewTimer(liveWSSessionTimeout)
	defer sessionTimer.Stop()

	closeStatus := websocket.StatusNormalClosure
	closeReason := "done"

	for {
		select {
		case <-ctx.Done():
			_ = conn.Close(closeStatus, closeReason)
			<-readDone
			return

		case <-sessionTimer.C:
			_ = writeLiveWSJSON(ctx, conn, map[string]string{
				"type":    "error",
				"code":    "session_timeout",
				"message": "live session timeout",
			})
			_ = conn.Close(websocket.StatusNormalClosure, "session_timeout")
			cancel()
			<-readDone
			return

		case <-pingTicker.C:
			pctx, pcancel := context.WithTimeout(ctx, 5*time.Second)
			perr := conn.Ping(pctx)
			pcancel()
			if perr != nil {
				_ = conn.Close(websocket.StatusGoingAway, "ping_timeout")
				cancel()
				<-readDone
				return
			}

		case <-statsTicker.C:
			st := sub.Stats()
			if werr := writeLiveWSJSON(ctx, conn, map[string]any{
				"type":    "stats",
				"fps":     math.Round(st.FPS*10) / 10,
				"kbps":    math.Round(st.Kbps),
				"viewers": st.Viewers,
				"dropped": st.Dropped,
				"stream":  st.Stream,
			}); werr != nil {
				cancel()
				<-readDone
				return
			}

		case cmd := <-cmdCh:
			switch cmd.Cmd {
			case "switch_stream":
				if cmd.Stream < 0 || cmd.Stream > 2 {
					continue
				}
				if cmd.Stream == key.Stream {
					sub.RequestKeyFrame()
					continue
				}
				newKey := livehub.StreamKey{
					DeviceID: key.DeviceID,
					Channel:  key.Channel,
					Stream:   cmd.Stream,
				}
				oldSub := sub
				sub = nil
				oldSub.Close()

				newSub, serr := s.liveHub.Subscribe(ctx, newKey, mode)
				if serr != nil {
					code := liveWSErrorCode(serr)
					_ = writeLiveWSJSON(ctx, conn, map[string]string{
						"type":    "error",
						"code":    code,
						"message": serr.Error(),
					})
					_ = conn.Close(websocket.StatusTryAgainLater, code)
					cancel()
					<-readDone
					return
				}
				key = newKey
				sub = newSub

			case "keyframe":
				sub.RequestKeyFrame()

			case "extend":
				if !sessionTimer.Stop() {
					select {
					case <-sessionTimer.C:
					default:
					}
				}
				sessionTimer.Reset(liveWSSessionTimeout)
			}

		case pkt, ok := <-sub.Packets():
			if !ok {
				_ = conn.Close(websocket.StatusNormalClosure, "stream_ended")
				cancel()
				<-readDone
				return
			}
			msgType := websocket.MessageBinary
			if pkt.IsText {
				msgType = websocket.MessageText
			}
			wctx, wcancel := context.WithTimeout(ctx, liveWSWriteTimeout)
			werr := conn.Write(wctx, msgType, pkt.Payload)
			wcancel()
			if werr != nil {
				if ctx.Err() == nil {
					log.Printf("live-ws %s ch%d s%d: write error: %v", key.DeviceID, key.Channel, key.Stream, werr)
				}
				cancel()
				<-readDone
				return
			}
		}
	}
}

func writeLiveWSJSON(ctx context.Context, conn *websocket.Conn, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	wctx, cancel := context.WithTimeout(ctx, liveWSWriteTimeout)
	defer cancel()
	return conn.Write(wctx, websocket.MessageText, b)
}

func liveWSErrorCode(err error) string {
	switch {
	case errors.Is(err, livehub.ErrUnsupportedVendor):
		return "unsupported_vendor"
	case errors.Is(err, livehub.ErrDeviceNotFound):
		return "device_not_found"
	case errors.Is(err, livehub.ErrTooManyStreams):
		return "too_many_streams"
	case errors.Is(err, livehub.ErrTooManyViewers):
		return "too_many_viewers"
	case errors.Is(err, livehub.ErrHubClosed):
		return "server_closing"
	default:
		return "upstream_error"
	}
}
