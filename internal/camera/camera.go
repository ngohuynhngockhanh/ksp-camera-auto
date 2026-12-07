// Package camera provides a vendor-agnostic layer over the per-vendor camera
// clients (dahua, and later hikvision). The bulk orchestrator and web API talk
// only to this package, never to a vendor package directly.
package camera

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/hik"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/hik8000"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/proxy"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/raysharp"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/seetong"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/tiandy"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/tvt"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/xiongmai"
)

// Stream selects an encoded stream. Values match dahua.Stream: 0=main,
// 1=sub1, 2=sub2.
type Stream = int

const (
	StreamMain Stream = iota
	StreamSub1
	StreamSub2
)

// kbvisionFallbackPort is the DVRIP port some KBVision (Dahua OEM) devices
// use instead of the 37777 default. See Open()'s VendorDahua case.
const kbvisionFallbackPort = 8888

// OnDahuaPortFallback, when set, is called after a Dahua device could only be
// reached on the KBVision fallback port (8888) instead of its configured port.
// The server wires this to hard-set the working port in the saved inventory so
// every later connection (snapshot, playback, .dav download) goes straight to
// the right port.
var OnDahuaPortFallback func(deviceID string, port int)

// Profile describes which encode settings to apply to a set of streams. A
// field is only applied when its "Set*" flag is true, so a Profile can carry
// a partial change (e.g. resolution only, leaving audio untouched).
type Profile struct {
	SetResolution bool `json:"setResolution"`
	Width         int  `json:"width"`
	Height        int  `json:"height"`

	SetCodec     bool   `json:"setCodec"`
	Codec        string `json:"codec"`        // Dahua compression value: H.265, H.264, H.264H, H.264B, MJPG
	CodecProfile string `json:"codecProfile"` // optional: Main/High/Baseline

	SetSmartCodec bool `json:"setSmartCodec"`
	SmartCodec    bool `json:"smartCodec"`

	SetAudioAAC bool `json:"setAudioAAC"`

	// OSD installs the free-text on-screen overlay (Dahua/KBVision CustomTitle
	// slot 0). These devices render ONE CustomTitle text whose on-screen lines
	// are separated by '|' and always carry 4 sub-fields — the factory-empty
	// value is "|||". OSDLines are the visible lines (padded/truncated to 4);
	// "{name}" in a line expands per camera to its inventory name. Applying
	// also resets the remaining CustomTitle slots to factory-empty/disabled so
	// the install result is deterministic across a mixed fleet.
	SetOSD   bool     `json:"setOsd"`
	OSDLines []string `json:"osdLines"`

	SetGOP bool `json:"setGop"`
	GOP    int  `json:"gop"` // I-frame interval, frames

	SetFPS bool `json:"setFps"`
	FPS    int  `json:"fps"`

	SetBitrate  bool   `json:"setBitrate"`
	Bitrate     int    `json:"bitrate"`     // Kbps
	BitrateMode string `json:"bitrateMode"` // "" = keep current, "CBR", "VBR"

	Streams  []int `json:"streams"`  // which streams to touch; defaults to [main]
	Channel  int   `json:"channel"`  // single channel (back-compat); 0-based
	Channels []int `json:"channels"` // multiple channels (NVR); 0-based; wins over Channel
}

// channelsList returns the 0-based channels to apply to: Channels if set,
// otherwise the single Channel. Used to drive NVR multi-channel bulk apply.
func (p Profile) channelsList() []int {
	if len(p.Channels) > 0 {
		return p.Channels
	}
	return []int{p.Channel}
}

// streams returns p.Streams, defaulting to [main] when empty.
func (p Profile) streams() []int {
	if len(p.Streams) == 0 {
		return []int{StreamMain}
	}
	return p.Streams
}

// StreamInfo mirrors dahua.StreamInfo but stays vendor-neutral so it can be
// reused once Hikvision support lands.
type StreamInfo struct {
	Channel     int    `json:"channel"`
	Stream      int    `json:"stream"`
	Width       int    `json:"width"`
	Height      int    `json:"height"`
	FPS         int    `json:"fps"`
	Compression string `json:"compression"`
	Profile     string `json:"profile"`
	AudioCodec  string `json:"audioCodec"`
	AudioEnable bool   `json:"audioEnable"`
	SmartCodec  bool   `json:"smartCodec"`

	GOP         int    `json:"gop"`
	BitrateKbps int    `json:"bitrateKbps"`
	BitrateMode string `json:"bitrateMode"`

	// Name is the device's own channel name (not our inventory label).
	// OSDLines is the on-screen custom-title text overlay, when the device
	// exposes it. Both are populated once per channel (not duplicated per
	// network call) and best-effort: left empty if the vendor/firmware
	// doesn't support them. For Hikvision, Probe leaves OSDLines empty even
	// on supported devices — reading it costs one extra request per channel,
	// which Probe skips to stay cheap on large NVRs; use ChannelInfo to fetch
	// it for one channel on demand (e.g. when a user opens its edit panel).
	Name     string   `json:"name,omitempty"`
	OSDLines []string `json:"osdLines,omitempty"`
}

// StepResult records the outcome of one applied action (e.g. "set resolution
// on sub1"), so the UI can show a per-step audit trail rather than just a
// single pass/fail per device.
type StepResult struct {
	Step   string `json:"step"`
	Detail string `json:"detail"`
	OK     bool   `json:"ok"`
	Err    string `json:"err,omitempty"`
}

// FPSCapability is the safe frame-rate ceiling for one channel/stream.
// Source is "capability" when read from the device and "fallback" when the
// vendor capability endpoint was unavailable or inconsistent.
type FPSCapability struct {
	CurrentFPS int    `json:"currentFps"`
	MaxFPS     int    `json:"maxFps"`
	Source     string `json:"source"`
}

// FPSSettings is implemented by cameras whose encode stream FPS can be read,
// bounded, and changed. Capability failures are intentionally converted into
// a safe fallback rather than returned to the UI.
type FPSSettings interface {
	GetFPSCapability(ctx context.Context, channel, stream, width, height int, codec string) (FPSCapability, error)
}

// DeviceIdentity is implemented by cameras that can read a stable hardware
// serial number from the authenticated device session.
type DeviceIdentity interface {
	GetSerialNumber(ctx context.Context) (string, error)
}

// Camera is the vendor-agnostic control surface the orchestrator drives.
type Camera interface {
	// Probe reads back current encode settings for the requested streams.
	Probe(ctx context.Context) ([]StreamInfo, error)
	// Apply pushes profile's settings to the device. emit is called with each
	// StepResult as it completes, so callers can stream progress live; the
	// full slice is also returned. emit may be nil.
	Apply(ctx context.Context, profile Profile, emit func(StepResult)) []StepResult
	// ChangePassword sets the device's account password (and username where the
	// vendor supports it). Dahua changes the logged-in account's password.
	ChangePassword(ctx context.Context, newUser, newPass string) error
	// Snapshot fetches a single JPEG frame for one channel/stream. Dahua has
	// no per-stream snapshot selector, so it ignores stream and always
	// returns whatever its snapshot pipeline serves.
	Snapshot(ctx context.Context, channel, stream int) ([]byte, error)
	// ChannelInfo reads back the device's own name and OSD text lines (plus
	// each line's on-screen enable state) for one channel. osdSupported is
	// false (with a nil error) when the vendor/firmware doesn't expose OSD
	// text at all, so callers can show "not supported" instead of an error.
	ChannelInfo(ctx context.Context, channel int) (name string, osdLines []string, osdEnabled []bool, osdSupported bool, err error)
	// SetChannelName writes the device's own channel name (distinct from our
	// inventory label, which /api/cameras already covers).
	SetChannelName(ctx context.Context, channel int, name string) error
	// SetOSDLines writes free-text OSD lines and each line's on-screen enable
	// state for a channel, applying as many as the device has slots for
	// (returned as applied). enabled[i] wins when present; a shorter/nil
	// enabled falls back to enabling exactly the lines getting non-empty
	// text. Returns an error wrapping ErrOSDUnsupported-equivalent state as
	// osdSupported=false would from ChannelInfo — callers should check
	// ChannelInfo first.
	SetOSDLines(ctx context.Context, channel int, lines []string, enabled []bool) (applied int, err error)
	Close() error
}

// PictureSettings is implemented by cameras that support color/picture/ISP
// tuning (brightness/contrast/saturation/sharpness/hue, flip/mirror,
// day/night, WDR/BLC/HLC/SmartIR, white balance, noise reduction, exposure).
// Implemented by dahuaCamera, hikCamera (Hikvision/EZVIZ via Port 8000
// CCDParamCfg, ISAPI /ISAPI/Image/channels/{ch}, or legacy VideoEffect
// fallback), and raysharpCamera. Callers type-assert:
//
//	ps, ok := cam.(camera.PictureSettings)
type PictureSettings interface {
	// GetPicture reads back channel's current color+options config exactly
	// as the device returns it (see dahua.GetPicture for why this is a raw
	// map rather than a hand-typed struct).
	GetPicture(ctx context.Context, channel int) (color, options map[string]any, err error)
	// SetPicture merges colorChanges/optionsChanges into channel's config
	// and returns the post-write, live device state, so callers can report
	// which fields actually took (the device may clamp or ignore some).
	SetPicture(ctx context.Context, channel int, colorChanges, optionsChanges map[string]any) (color, options map[string]any, err error)
	// GetPictureCaps reads channel's video-input capability flags, so the UI
	// can disable controls the device doesn't support.
	GetPictureCaps(ctx context.Context, channel int) (map[string]any, error)
}

// NetworkSettings is implemented by cameras that support reading/writing
// device-level network config (static IP, DHCP, Wi-Fi, AP scan), including
// Dahua/KBVision, Hikvision/EZVIZ (ISAPI & pure-Go Port 8000/8443), Tiandy,
// Raysharp, and Xiongmai. This is a genuinely high-risk surface — a bad IP/mask
// or wrong Wi-Fi credential can make the device unreachable — so callers must
// type-assert (`ns, ok := cam.(camera.NetworkSettings)`) and should always
// read current config back after a write to confirm it applied as expected.
type NetworkSettings interface {
	GetNetworkConfig(ctx context.Context) (dahua.NetworkConfig, error)
	// SetStaticIP writes one interface's IP config. Implementations validate
	// ip/mask/gateway/dns as strict IPv4 before touching the device.
	SetStaticIP(ctx context.Context, iface string, dhcpEnable bool, ip, mask, gateway string, dns []string) error
	GetWiFiConfig(ctx context.Context) (map[string]map[string]any, error)
	SetWiFiConfig(ctx context.Context, iface, ssid, password, encryption string) error
	// ScanWiFi triggers a live access-point scan.
	ScanWiFi(ctx context.Context) ([]dahua.WiFiAP, error)
}

// Rebooter is implemented by cameras that support a remote reboot. Both
// dahuaCamera (DVRIP magicBox.reboot) and hikCamera (ISAPI /System/reboot)
// implement it; callers type-assert.
type Rebooter interface {
	Reboot(ctx context.Context) error
}

// StorageManager is implemented by cameras that expose on-device storage
// (SD card / NVR HDD bay) info and formatting. Both dahuaCamera (DVRIP
// storage.getDeviceAllInfo) and hikCamera (ISAPI /ContentMgmt/Storage and
// pure-Go Port 8000/8443 GetHDCfg + FormatDisk) implement it; callers
// type-assert. Formatting erases all recordings, so the UI must require
// explicit confirmation before calling Format.
type StorageManager interface {
	GetStorageInfo(ctx context.Context) ([]dahua.StorageDevice, error)
	FormatStorage(ctx context.Context, name string) error
}

// RemoteDeviceLister is implemented by an NVR that can report the camera
// connected to each of its channels (Dahua RemoteDevice config / Hik ISAPI
// InputProxy channels). Both dahuaCamera and hikCamera implement it; callers
// type-assert. Used to auto-map cameras to NVR channels.
type RemoteDeviceLister interface {
	GetRemoteDevices(ctx context.Context) ([]dahua.RemoteChannel, error)
}

// AutoRebootConfig is implemented by cameras that expose a scheduled
// auto-reboot (Dahua's AutoMaintain table). Dahua-only.
type AutoRebootConfig interface {
	GetAutoReboot(ctx context.Context) (dahua.AutoReboot, error)
	SetAutoReboot(ctx context.Context, ar dahua.AutoReboot) error
}

type DeviceTimeConfig interface {
	GetTimeConfig(ctx context.Context) (dahua.TimeConfig, error)
	SetTimeConfig(ctx context.Context, cfg dahua.TimeConfig) error
}

// NVRHealthConfig exposes Dahua recording switches and uptime for the health
// watchdog. It is kept separate from Recorder because ordinary cameras and
// non-Dahua recorders do not necessarily expose these configuration tables.
type NVRHealthConfig interface {
	GetRecordState(ctx context.Context, channelCount int) ([]dahua.RecordChannelState, error)
	EnableTimingRecord(ctx context.Context, channels []int) error
	RestartRecording(ctx context.Context, channels []int) error
	GetUptime(ctx context.Context) (time.Duration, error)
}

// Recorder is implemented by cameras that expose recorded footage: a timeline
// listing of stored segments, and a streamed remux of an arbitrary time range.
// Dahua-only (mediaFileFind + RTSP playback). callers type-assert.
type Recorder interface {
	// FindRecordings lists stored segments on a channel between start and end
	// (device-local times).
	FindRecordings(ctx context.Context, channel int, start, end time.Time) ([]dahua.Recording, error)
	// StreamPlayback writes the [start,end] recording for a channel to w as a
	// fragmented MP4, streamed with no on-box buffering (see
	// dahua.StreamPlayback).
	StreamPlayback(ctx context.Context, w io.Writer, channel int, start, end time.Time) error
	// StreamNative writes the [start,end] recording for a channel to w in the
	// vendor's most-original format: Dahua = byte-exact .dav (DHAV) over DVRIP,
	// Hikvision = byte-exact IMKH over ISAPI download, Tiandy = MKV with both
	// bitstreams stream-copied off RTSP (its firmware exposes no byte-download
	// API at all). The serving layer picks the file extension per vendor.
	StreamNative(ctx context.Context, w io.Writer, channel int, start, end time.Time) error
	// StreamPlaybackFast writes the [start,end] recording to w as MP4, but much
	// faster than StreamPlayback for NVRs that pace RTSP at ~1x (Hik/Tiandy):
	// it fetches sub-range chunks over parallel RTSP sessions and concatenates
	// them (see internal/mediaexport). Dahua, whose RTSP playback is already
	// faster-than-realtime, just aliases StreamPlayback.
	StreamPlaybackFast(ctx context.Context, w io.Writer, channel int, start, end time.Time) error
}

// BinaryPlayback is implemented by Recorders that can export recordings over a
// vendor binary SDK port (Hikvision/EZVIZ Port 8000/8443 GetFileByTime) when
// HasBinaryPlayback reports true. In that mode StreamNative writes range-exact
// IMKH + MPEG-PS and StreamPlayback writes pure-Go fragmented MP4, so callers
// (the NVR/Cam-SD bridge) can skip RTSP playback, which EZVIZ firmware breaks.
type BinaryPlayback interface {
	HasBinaryPlayback() bool
}

// BinaryFramePlayback extends BinaryPlayback with direct frame-by-frame pure-Go
// VOD playback (e.g. Hikvision Port 8000/8443 GetFileByTime) yielding normalized
// dahua.MediaFrame values without intermediate disk files or ffmpeg.
type BinaryFramePlayback interface {
	BinaryPlayback
	OpenPlaybackFrames(ctx context.Context, channel int, start, end time.Time) (hik8000.FrameReader, io.Closer, error)
}

// PTZControl is implemented by cameras that support live pan/tilt/zoom.
// Only dahuaCamera implements it (Dahua HTTP CGI); callers type-assert.
type PTZControl interface {
	// PTZMove issues one PTZ command. start=true begins motion for code,
	// start=false stops it — a UI pad calls start on press and stop on
	// release. speed is the pan/tilt speed (1-8; ignored for zoom/focus).
	PTZMove(ctx context.Context, channel int, code string, speed int, start bool) error
}

// AIConfig is implemented by cameras/NVRs that expose edge AI & Smart Event
// capabilities (FaceDetection, HumanVehicle, LicensePlate, LineCrossing,
// Intrusion, Alarm Linkage, and webhook push configuration).
type AIConfig interface {
	GetChnSmart(ctx context.Context) ([]raysharp.ChannelSmartSummary, error)
	GetAISetting(ctx context.Context, channel int, ability string) (data map[string]any, rng map[string]any, err error)
	SetAISetting(ctx context.Context, channel int, ability string, changes map[string]any) (map[string]any, error)
	GetAIAlarmLinkage(ctx context.Context, channel int, ability string) (map[string]any, error)
	SetAIAlarmLinkage(ctx context.Context, channel int, ability string, changes map[string]any) (map[string]any, error)
	ConfigureEventPush(ctx context.Context, enable bool, targetHost string, targetPort int, targetPath string) error
}

// RawRPC is implemented by cameras/NVRs that allow direct pass-through RPC/API
// invocation (e.g. Raysharp's 200+ /API/<Path> JSON endpoints).
type RawRPC interface {
	CallRaw(ctx context.Context, apiPath string, reqData any) (map[string]any, error)
}

// Open dials the device according to its configured vendor and returns a
// Camera implementation.
//
// Hikvision devices are controlled over ISAPI (HTTP), using the payload and
// transport layer in internal/isapi via the internal/hik adapter. Note that
// this is plain HTTP, not HTTPS: Device carries no per-device TLS flag yet,
// and ISAPI over HTTP is what Hikvision cameras serve by default. Unlike
// dahua.Dial, hik.Dial never touches the network -- it just builds the HTTP
// client -- so Open() always succeeds for a well-formed Device and any
// connectivity/credential problem surfaces from the first Probe/Apply call
// instead. The user's actual hardware also exposes a proprietary binary
// protocol on port 8000; that transport is a separate, later milestone (M6)
// and is not implemented here.
func dahuaDialOptionsForDevice(globalCfg proxy.Config, d config.Device, timeout time.Duration) dahua.DialOptions {
	rd := proxy.NewRouterDialer(globalCfg, d.Proxy, timeout)
	pURL, useProxy, err := rd.Resolve(d.Host)
	var proxyKey [32]byte
	if useProxy && err == nil {
		proxyKey = proxy.KeyHash(pURL)
	}
	return dahua.DialOptions{
		Dial:     rd.DialContext,
		Proxied:  useProxy,
		ProxyKey: proxyKey,
		Timeout:  timeout,
	}
}

func Open(ctx context.Context, d config.Device, timeout time.Duration) (Camera, error) {
	globalCfg := proxy.EffectiveConfig(ctx)
	rd := proxy.NewRouterDialer(globalCfg, d.Proxy, timeout)
	ctx = proxy.WithContext(ctx, globalCfg, d.Proxy)

	switch d.Vendor {
	case config.VendorDahua:
		dialOpts := dahuaDialOptionsForDevice(globalCfg, d, timeout)
		cl, err := dahua.DialWithOptions(ctx, d.Host, d.Port, d.Username, d.Password, dialOpts)
		if shouldTryDahuaFallback(d.Port, err) {
			// KBVision (a Dahua OEM) sometimes serves DVRIP on 8888 instead of
			// the configured port. Only a TCP-unreachable error permits this
			// retry: authentication/protocol failures prove the configured port
			// answered and must never rewrite 37777 to an inaccurate 8888.
			fallbackAddr := fmt.Sprintf("%s:%d", d.Host, kbvisionFallbackPort)
			cl2, err2 := dahua.DialWithOptions(ctx, d.Host, kbvisionFallbackPort, d.Username, d.Password, dialOpts)
			if err2 == nil {
				cl, err = cl2, nil
				d.Port = kbvisionFallbackPort // this session's helpers dial the working port too
				if OnDahuaPortFallback != nil {
					OnDahuaPortFallback(d.ID, kbvisionFallbackPort)
				}
			} else if errors.Is(err2, dahua.ErrAuthFailed) || errors.Is(err2, dahua.ErrAccountLocked) {
				return nil, fmt.Errorf("dahua dial %s: %w", fallbackAddr, err2)
			}
		}
		if err != nil {
			return nil, fmt.Errorf("dahua dial %s: %w", d.Addr(), err)
		}
		return &dahuaCamera{client: cl, device: d, timeout: timeout, globalProxy: globalCfg, dialOpts: dialOpts}, nil
	case config.VendorHikvision:
		return openHikCamera(ctx, d, timeout)
	case config.VendorTiandy:
		// Tiandy has two planes: RTSP media (playback/snapshot, tiandy.Client)
		// and config over its Hikvision-compatible ISAPI with CGI session auth
		// (tiandy.NewISAPIClient), which we drive through a hikCamera so the
		// whole internal/hik config surface is reused. Neither constructor
		// touches the network, so Open always succeeds (errors surface on first
		// real call), matching hik.Dial.
		cl := tiandy.New(d.Host, d.Username, d.Password, timeout)
		cl.SetDialContext(rd.DialContext)
		return &tiandyCamera{
			client:  cl,
			cfg:     &hikCamera{client: hik.NewWithClient(tiandy.NewISAPIClientWithDialer(d.Host, d.Username, d.Password, timeout, rd.DialContext), nil), device: d, timeout: timeout, globalProxy: globalCfg},
			device:  d,
			timeout: timeout,
		}, nil
	case config.VendorRaysharp:
		cl := raysharp.New(d.Host, d.Port, d.Username, d.Password, timeout)
		cl.SetDialContext(rd.DialContext)
		return &raysharpCamera{client: cl, device: d, timeout: timeout}, nil
	case config.VendorXiongmai:
		cl := xiongmai.New(d.Host, d.Port, d.Username, d.Password, timeout)
		cl.SetDialContext(rd.DialContext)
		return &xiongmaiCamera{client: cl, device: d, timeout: timeout}, nil
	case config.VendorTVT:
		cl := tvt.New(d.Host, d.Port, d.Username, d.Password, timeout)
		cl.SetDialContext(rd.DialContext)
		return &tvtCamera{client: cl, device: d, timeout: timeout}, nil
	case config.VendorSeetong:
		port := d.Port
		if port <= 0 {
			port = seetong.DefaultPort
		}
		cl := seetong.New(d.Host, port, d.Username, d.Password, timeout)
		if d.RTSPPort > 0 && d.RTSPPort <= 65535 {
			cl.SetRTSPPort(d.RTSPPort)
		}
		cl.SetDialContext(rd.DialContext)
		return &seetongCamera{client: cl, device: d, timeout: timeout}, nil
	default:
		return nil, fmt.Errorf("unknown vendor %q", d.Vendor)
	}
}

func shouldTryDahuaFallback(port int, err error) bool {
	return err != nil && port != kbvisionFallbackPort && errors.Is(err, dahua.ErrDialUnreachable)
}

// dahuaCamera adapts *dahua.Client to the Camera interface. device/timeout
// are kept alongside the DVRIP client so Snapshot can open a separate plain
// HTTP+Digest connection (Dahua's snapshot.cgi is not reachable over the
// DVRIP session) without re-deriving credentials from anywhere else.
type dahuaCamera struct {
	client      *dahua.Client
	device      config.Device
	timeout     time.Duration
	globalProxy proxy.Config
	dialOpts    dahua.DialOptions
}

func (d *dahuaCamera) proxyCtx(ctx context.Context) context.Context {
	return proxy.WithContext(ctx, d.globalProxy, d.device.Proxy)
}

func (d *dahuaCamera) GetSerialNumber(ctx context.Context) (string, error) {
	return d.client.GetSerialNumber()
}

func (d *dahuaCamera) Close() error { return d.client.Close() }

func (d *dahuaCamera) ChangePassword(ctx context.Context, newUser, newPass string) error {
	return d.client.SetPassword(newPass)
}

// Snapshot fetches a single JPEG frame via Dahua's HTTP CGI (a separate
// connection from the DVRIP session, see dahua.GetSnapshot); stream is
// ignored (snapshot.cgi has no sub-stream selector).
func (d *dahuaCamera) Snapshot(ctx context.Context, channel, stream int) ([]byte, error) {
	return dahua.GetSnapshot(d.proxyCtx(ctx), d.device.Host, d.device.Port, d.device.Username, d.device.Password, channel, d.timeout)
}

// ChannelInfo reads back the channel's own name and OSD lines + enable state.
func (d *dahuaCamera) ChannelInfo(ctx context.Context, channel int) (string, []string, []bool, bool, error) {
	name, err := d.client.GetChannelTitle(channel)
	if err != nil {
		return "", nil, nil, false, err
	}
	lines, enabled, err := d.client.GetOSDLines(channel)
	if err != nil {
		if errors.Is(err, dahua.ErrOSDUnsupported) {
			return name, nil, nil, false, nil
		}
		return name, nil, nil, false, err
	}
	return name, lines, enabled, true, nil
}

// SetChannelName writes the device's own channel name.
func (d *dahuaCamera) SetChannelName(ctx context.Context, channel int, name string) error {
	return d.client.SetChannelTitle(channel, name)
}

// Reboot restarts the device via DVRIP magicBox.reboot.
func (d *dahuaCamera) Reboot(ctx context.Context) error { return d.client.Reboot() }

// FindRecordings lists stored recording segments on a channel over a range.
func (d *dahuaCamera) FindRecordings(ctx context.Context, channel int, start, end time.Time) ([]dahua.Recording, error) {
	return d.client.FindRecordings(channel, start, end)
}

func (d *dahuaCamera) resolveRTSPPort() int {
	if d.device.RTSPPort > 0 && d.device.RTSPPort <= 65535 {
		return d.device.RTSPPort
	}
	if d.client != nil {
		if p, err := d.client.GetRTSPPort(); err == nil && p > 0 && p <= 65535 {
			return p
		}
	}
	return 554
}

// StreamPlayback streams a channel's [start,end] recording to w as MP4.
func (d *dahuaCamera) StreamPlayback(ctx context.Context, w io.Writer, channel int, start, end time.Time) error {
	return dahua.StreamPlaybackPort(d.proxyCtx(ctx), w, d.device.Host, d.resolveRTSPPort(), d.device.Username, d.device.Password, channel, start, end)
}

// StreamPlaybackFast: Dahua RTSP playback is already faster-than-realtime
// (~400x), so the fast path is just the normal one.
func (d *dahuaCamera) StreamPlaybackFast(ctx context.Context, w io.Writer, channel int, start, end time.Time) error {
	return dahua.StreamPlaybackPort(d.proxyCtx(ctx), w, d.device.Host, d.resolveRTSPPort(), d.device.Username, d.device.Password, channel, start, end)
}

// StreamNative streams a channel's [start,end] recording to w as native .dav.
func (d *dahuaCamera) StreamNative(ctx context.Context, w io.Writer, channel int, start, end time.Time) error {
	opts := d.dialOpts
	if opts.Timeout < 15*time.Second {
		opts.Timeout = 15 * time.Second
	}
	return dahua.StreamDavWithOptions(d.proxyCtx(ctx), w, d.device.Host, d.device.Port, d.device.Username, d.device.Password, channel, start, end, opts)
}

// GetStorageInfo reads the device's SD-card / storage status.
func (d *dahuaCamera) GetStorageInfo(ctx context.Context) ([]dahua.StorageDevice, error) {
	return d.client.GetStorageInfo()
}

// FormatStorage formats one storage device by name — ERASES ALL DATA.
func (d *dahuaCamera) FormatStorage(ctx context.Context, name string) error {
	return d.client.FormatStorage(name)
}

// GetRemoteDevices lists the camera connected to each NVR channel.
func (d *dahuaCamera) GetRemoteDevices(ctx context.Context) ([]dahua.RemoteChannel, error) {
	return d.client.GetRemoteDevices()
}

// GetAutoReboot reads the scheduled auto-reboot (AutoMaintain).
func (d *dahuaCamera) GetAutoReboot(ctx context.Context) (dahua.AutoReboot, error) {
	return d.client.GetAutoReboot()
}

// SetAutoReboot writes the scheduled auto-reboot (AutoMaintain).
func (d *dahuaCamera) SetAutoReboot(ctx context.Context, ar dahua.AutoReboot) error {
	return d.client.SetAutoReboot(ar)
}

func (d *dahuaCamera) GetTimeConfig(ctx context.Context) (dahua.TimeConfig, error) {
	if d.client != nil {
		return d.client.GetTimeConfig(d.proxyCtx(ctx))
	}
	return dahua.GetTimeConfig(d.proxyCtx(ctx), d.device.Host, d.device.Username, d.device.Password)
}

func (d *dahuaCamera) SetTimeConfig(ctx context.Context, cfg dahua.TimeConfig) error {
	if d.client != nil {
		return d.client.SetTimeConfig(d.proxyCtx(ctx), cfg)
	}
	return dahua.SetTimeConfig(d.proxyCtx(ctx), d.device.Host, d.device.Username, d.device.Password, cfg)
}

func (d *dahuaCamera) GetRecordState(ctx context.Context, channelCount int) ([]dahua.RecordChannelState, error) {
	return d.client.GetRecordState(channelCount)
}

func (d *dahuaCamera) EnableTimingRecord(ctx context.Context, channels []int) error {
	return d.client.EnableTimingRecord(channels)
}

func (d *dahuaCamera) RestartRecording(ctx context.Context, channels []int) error {
	return d.client.RestartRecording(channels)
}

func (d *dahuaCamera) GetUptime(ctx context.Context) (time.Duration, error) {
	seconds, err := d.client.Uptime()
	return time.Duration(seconds) * time.Second, err
}

// SetOSDLines writes free-text OSD lines and enable state for a channel.
func (d *dahuaCamera) SetOSDLines(ctx context.Context, channel int, lines []string, enabled []bool) (int, error) {
	return d.client.SetOSDLines(channel, lines, enabled)
}

// GetPicture reads back the channel's current color+options config.
func (d *dahuaCamera) GetPicture(ctx context.Context, channel int) (map[string]any, map[string]any, error) {
	return d.client.GetPicture(channel)
}

// SetPicture merges colorChanges/optionsChanges into the channel's config
// and returns the post-write, live device state.
func (d *dahuaCamera) SetPicture(ctx context.Context, channel int, colorChanges, optionsChanges map[string]any) (map[string]any, map[string]any, error) {
	return d.client.SetPicture(channel, colorChanges, optionsChanges)
}

// GetPictureCaps reads the channel's video-input capability flags over the
// active DVRIP session first (Zero-:80), falling back to dynamic Web.Port CGI
// only when DVRIP does not expose devVideoInput.getCapsEx/getCaps.
func (d *dahuaCamera) GetPictureCaps(ctx context.Context, channel int) (map[string]any, error) {
	if d.client != nil {
		if caps, err := d.client.GetVideoInputCaps(channel); err == nil {
			return caps, nil
		}
	}
	return dahua.GetVideoInputCapsWithOptions(d.proxyCtx(ctx), d.device.Host, d.device.Port, d.device.Username, d.device.Password, channel, d.dialOpts)
}

// GetNetworkConfig reads the device's static IP / DHCP config for every
// interface.
func (d *dahuaCamera) GetNetworkConfig(ctx context.Context) (dahua.NetworkConfig, error) {
	return d.client.GetNetworkConfig()
}

// SetStaticIP writes one interface's IP configuration.
func (d *dahuaCamera) SetStaticIP(ctx context.Context, iface string, dhcpEnable bool, ip, mask, gateway string, dns []string) error {
	return d.client.SetStaticIP(iface, dhcpEnable, ip, mask, gateway, dns)
}

// GetWiFiConfig reads the device's Wi-Fi (WLan) config for every interface.
func (d *dahuaCamera) GetWiFiConfig(ctx context.Context) (map[string]map[string]any, error) {
	return d.client.GetWiFiConfig()
}

// SetWiFiConfig writes one Wi-Fi interface's SSID/password.
func (d *dahuaCamera) SetWiFiConfig(ctx context.Context, iface, ssid, password, encryption string) error {
	return d.client.SetWiFiConfig(iface, ssid, password, encryption)
}

// ScanWiFi triggers a live access-point scan. Prefers the DVRIP-native
// netApp.scanWLanDevices (rides the existing session, works on NAT'd/DVRIP-only
// cameras where CGI port 80 is unreachable), falling back to the HTTP CGI scan
// for firmware that doesn't expose the RPC — mirroring the PTZ DVRIP-then-CGI
// strategy.
func (d *dahuaCamera) ScanWiFi(ctx context.Context) ([]dahua.WiFiAP, error) {
	// The DVRIP scan (netApp.scanWLanDevices) is the real path on these cams, but
	// a Wi-Fi radio scan is flaky: it can fail transiently when a scan is already
	// running, the radio is warming up, or several DVRIP sessions hit the camera
	// back-to-back (opening the network tab fires network+wifi reads first). One
	// retry after a short pause clears almost all of those.
	aps, rpcErr := d.client.ScanWiFiRPC("")
	if rpcErr != nil {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(1500 * time.Millisecond):
		}
		aps, rpcErr = d.client.ScanWiFiRPC("")
	}
	if rpcErr == nil {
		return aps, nil
	}
	// CGI (port 80) is unreachable on many of these firmwares, so don't let its
	// bare "EOF" mask the real DVRIP error — surface both when everything fails.
	cgiAps, cgiErr := dahua.ScanWiFi(d.proxyCtx(ctx), d.device.Host, d.device.Username, d.device.Password, d.timeout)
	if cgiErr == nil {
		return cgiAps, nil
	}
	return nil, fmt.Errorf("dvrip: %v; cgi: %v", rpcErr, cgiErr)
}

// PTZMove issues one PTZ command, preferring the DVRIP JSON-RPC session (the
// same one already open) since modern Dahua firmware tends to reject the HTTP
// CGI (ptz.cgi) with "Bad Request" — the same pattern seen with snapshot.cgi.
// Falls back to CGI when DVRIP can't express the move (focus/iris, which have
// no continuous-move RPC here) or errors.
func (d *dahuaCamera) PTZMove(ctx context.Context, channel int, code string, speed int, start bool) error {
	err := d.client.PTZControl(channel, code, speed, start)
	if err == nil {
		return nil
	}
	if strings.Contains(err.Error(), "invalid PTZ preset") || strings.Contains(err.Error(), "unknown PTZ code") {
		return fmt.Errorf("%v: %w", err, ErrInvalidParam)
	}
	// DVRIP errored — try CGI as a last resort (dead on cams with no :80).
	cgiErr := dahua.PTZMove(d.proxyCtx(ctx), d.device.Host, d.device.Username, d.device.Password, channel, code, speed, start, d.timeout)
	if cgiErr == nil {
		return nil
	}
	return fmt.Errorf("dvrip: %v; cgi: %v", err, cgiErr)
}

// Probe reads back stream info. For NVR channel devices, it probes the specific NVRChannel.
func (d *dahuaCamera) Probe(ctx context.Context) ([]StreamInfo, error) {
	if d.device.NVRChannel > 0 && d.device.NVRID == "" {
		ch := d.device.NVRChannel - 1
		var out []StreamInfo
		for _, s := range []dahua.Stream{dahua.StreamMain, dahua.StreamSub1, dahua.StreamSub2} {
			info, err := d.client.GetStreamInfo(ch, s)
			if err == nil {
				si := toStreamInfo(info)
				si.Channel = ch + 1
				out = append(out, si)
			}
		}
		if len(out) > 0 {
			return out, nil
		}
	}
	infos, err := d.client.ProbeAll()
	if err != nil {
		return nil, err
	}
	out := make([]StreamInfo, 0, len(infos))
	for _, i := range infos {
		out = append(out, toStreamInfo(i))
	}
	return out, nil
}

func safeFPSCapability(current, advertised int, capErr error) FPSCapability {
	if capErr == nil && advertised > 0 && advertised >= current {
		return FPSCapability{CurrentFPS: current, MaxFPS: advertised, Source: "capability"}
	}
	fallback := current
	if fallback < 20 {
		fallback = 20
	}
	return FPSCapability{CurrentFPS: current, MaxFPS: fallback, Source: "fallback"}
}

func (d *dahuaCamera) GetFPSCapability(ctx context.Context, channel, stream, width, height int, codec string) (FPSCapability, error) {
	info, err := d.client.GetStreamInfo(channel, dahua.Stream(stream))
	if err != nil {
		return FPSCapability{}, err
	}
	max, capErr := d.client.GetMaxFPS(channel, dahua.Stream(stream), width, height, codec)
	return safeFPSCapability(info.FPS, max, capErr), nil
}

// Apply pushes profile's settings to the device, one StepResult per action,
// calling emit as each step completes so the caller can stream progress live
// (emit may be nil). It never returns early on a per-step failure: every
// requested action is attempted so the caller sees the full picture. For
// each requested stream the order is codec -> resolution -> GOP -> bitrate ->
// audio AAC, then smart codec is applied once per channel.
func (d *dahuaCamera) Apply(ctx context.Context, profile Profile, emit func(StepResult)) []StepResult {
	var steps []StepResult
	add := func(step StepResult) {
		steps = append(steps, step)
		if emit != nil {
			emit(step)
		}
	}
	for _, ch := range profile.channelsList() {
		for _, s := range profile.streams() {
			ds := dahua.Stream(s)
			streamName := fmt.Sprintf("K%d %s", ch+1, streamLabel(s))

			if profile.SetCodec {
				add(d.applyCodec(ch, ds, streamName, profile.Codec, profile.CodecProfile))
			}
			if profile.SetResolution {
				add(d.applyResolution(ch, ds, streamName, profile.Width, profile.Height))
			}
			if profile.SetFPS {
				add(d.applyFPS(ch, ds, streamName, profile.FPS))
			}
			if profile.SetGOP {
				add(d.applyGOP(ch, ds, streamName, profile.GOP))
			}
			if profile.SetBitrate {
				add(d.applyBitrate(ch, ds, streamName, profile.Bitrate, profile.BitrateMode))
			}
			if profile.SetAudioAAC {
				add(d.applyAudioAAC(ch, ds, streamName))
			}
		}

		if profile.SetSmartCodec {
			st := d.applySmartCodec(ch, profile.SmartCodec)
			st.Step = fmt.Sprintf("smart codec K%d", ch+1)
			add(st)
		}

		if profile.SetOSD {
			add(d.applyOSD(ch, profile.OSDLines))
		}
	}

	return steps
}

// osdEmptyText is the factory-empty CustomTitle text on these devices: 4
// blank sub-fields joined by '|'.
const osdEmptyText = "|||"

// osdSlotText joins the visible OSD lines into one CustomTitle text,
// expanding "{name}" to the camera's inventory name and normalizing to the
// device's fixed 4-sub-field format ("a|b||").
func osdSlotText(lines []string, camName string) string {
	sub := make([]string, 4)
	for i := 0; i < len(lines) && i < 4; i++ {
		sub[i] = strings.ReplaceAll(lines[i], "{name}", camName)
	}
	return strings.Join(sub, "|")
}

// applyOSD installs the overlay text into CustomTitle slots 0 AND 1 with
// IDENTICAL text, then reads back to verify. The mirroring is load-bearing:
// slots 0/1 are the same logical overlay on the main and sub stream, and
// this firmware (KBVision H5AE, verified live 2026-07-21) silently discards
// the entire VideoWidget write when their texts differ — result=true, no
// change. Slots 2-3 are cleared and disabled.
func (d *dahuaCamera) applyOSD(ch int, lines []string) StepResult {
	step := StepResult{Step: fmt.Sprintf("OSD K%d", ch+1)}
	// {name} prefers the probed channel/OSD title (e.g. "Ban 14") over the
	// imported inventory label (e.g. "Camera13") — the on-screen text should
	// match what staff call the table, not Shinobi's monitor id.
	camName := d.device.ChannelName
	if camName == "" {
		camName = d.device.Name
	}
	text := osdSlotText(lines, camName)
	on := text != osdEmptyText
	slots := []string{text, text, "", ""}
	enabled := []bool{on, on, false, false}
	if _, err := d.client.SetOSDLines(ch, slots, enabled); err != nil {
		step.Err = err.Error()
		return step
	}
	got, _, err := d.client.GetOSDLines(ch)
	if err != nil {
		step.Err = fmt.Sprintf("đã ghi nhưng đọc lại lỗi: %v", err)
		return step
	}
	if len(got) < 2 || got[0] != text || got[1] != text {
		readBack := ""
		if len(got) > 0 {
			readBack = got[0]
		}
		step.Detail = fmt.Sprintf("OSD không đổi được (đọc lại: %q)", readBack)
		return step
	}
	step.OK = true
	step.Detail = fmt.Sprintf("OSD %q OK", text)
	return step
}

func (d *dahuaCamera) applyCodec(ch int, s dahua.Stream, streamName string, compression, codecProfile string) StepResult {
	step := StepResult{Step: fmt.Sprintf("codec %s", streamName), Detail: compression}
	if err := d.client.SetCodec(ch, s, compression, codecProfile); err != nil {
		step.Err = err.Error()
		return step
	}
	// The device silently ignores unsupported codecs (returns ok but doesn't
	// change), so a read-back is mandatory here, not best-effort.
	info, err := d.client.GetStreamInfo(ch, s)
	if err != nil {
		step.Err = err.Error()
		return step
	}
	step.OK = info.Compression == compression
	if !step.OK {
		step.Detail = fmt.Sprintf("codec không đổi được (cam không hỗ trợ?) — hiện tại: %s", info.Compression)
		return step
	}
	if codecProfile != "" && info.Profile != codecProfile {
		step.OK = false
		step.Detail = fmt.Sprintf("%s OK nhưng profile không đổi được (hiện tại: %s)", compression, info.Profile)
		return step
	}
	step.Detail = fmt.Sprintf("codec %s OK", compression)
	return step
}

func (d *dahuaCamera) applyResolution(ch int, s dahua.Stream, streamName string, w, h int) StepResult {
	step := StepResult{Step: fmt.Sprintf("resolution %s", streamName), Detail: fmt.Sprintf("%dx%d", w, h)}
	if err := d.client.SetResolution(ch, s, w, h); err != nil {
		step.Err = err.Error()
		return step
	}
	info, err := d.client.GetStreamInfo(ch, s)
	if err != nil {
		step.Err = err.Error()
		return step
	}
	step.OK = info.Width == w && info.Height == h
	if !step.OK {
		step.Detail = fmt.Sprintf("độ phân giải không đổi được (đọc lại: %dx%d)", info.Width, info.Height)
		return step
	}
	step.Detail = fmt.Sprintf("độ phân giải %dx%d OK", w, h)
	return step
}

func (d *dahuaCamera) applyFPS(ch int, s dahua.Stream, streamName string, requested int) StepResult {
	step := StepResult{Step: fmt.Sprintf("FPS %s", streamName), Detail: fmt.Sprintf("%d fps", requested)}
	before, err := d.client.GetStreamInfo(ch, s)
	if err != nil {
		step.Err = err.Error()
		return step
	}
	max, capErr := d.client.GetMaxFPS(ch, s, before.Width, before.Height, before.Compression)
	cap := safeFPSCapability(before.FPS, max, capErr)
	target := requested
	if target > cap.MaxFPS {
		target = cap.MaxFPS
	}
	if target <= 0 {
		step.Err = "FPS phải lớn hơn 0"
		return step
	}
	if err := d.client.SetFPS(ch, s, target); err != nil {
		step.Err = err.Error()
		return step
	}
	if before.FPS == target {
		step.OK = true
		step.Detail = fmt.Sprintf("FPS đã đúng %d (max %d, %s)", target, cap.MaxFPS, cap.Source)
		return step
	}
	after, err := d.client.GetStreamInfo(ch, s)
	if err != nil {
		step.Err = err.Error()
		return step
	}
	if after.FPS == target {
		step.OK = true
		step.Detail = fmt.Sprintf("FPS %d OK (max %d, %s)", target, cap.MaxFPS, cap.Source)
	} else if after.FPS != before.FPS {
		step.OK = true
		step.Detail = fmt.Sprintf("yêu cầu %d, thiết bị nhận %d fps", target, after.FPS)
	} else {
		step.Detail = fmt.Sprintf("FPS không đổi được (đọc lại: %d)", after.FPS)
	}
	return step
}

func (d *dahuaCamera) applyAudioAAC(ch int, s dahua.Stream, streamName string) StepResult {
	step := StepResult{Step: fmt.Sprintf("audio AAC %s", streamName)}
	if err := d.client.SetAudioAAC(ch, s); err != nil {
		step.Err = err.Error()
		return step
	}
	step.OK = true
	step.Detail = "AAC bật"
	return step
}

func (d *dahuaCamera) applyGOP(ch int, s dahua.Stream, streamName string, gop int) StepResult {
	step := StepResult{Step: fmt.Sprintf("GOP %s", streamName), Detail: fmt.Sprintf("%d", gop)}
	before, err := d.client.GetStreamInfo(ch, s)
	if err != nil {
		step.Err = err.Error()
		return step
	}
	if err := d.client.SetGOP(ch, s, gop); err != nil {
		step.Err = err.Error()
		return step
	}
	if before.GOP == gop {
		step.OK = true
		step.Detail = fmt.Sprintf("GOP đã đúng %d", gop)
		return step
	}
	if err := d.client.SetGOP(ch, s, gop); err != nil {
		step.Err = err.Error()
		return step
	}
	after, err := d.client.GetStreamInfo(ch, s)
	if err != nil {
		step.Err = err.Error()
		return step
	}
	switch {
	case after.GOP == gop:
		step.OK = true
		step.Detail = fmt.Sprintf("GOP %d OK", gop)
	case after.GOP != before.GOP:
		step.OK = true
		step.Detail = fmt.Sprintf("yêu cầu GOP %d, thiết bị kẹp còn %d", gop, after.GOP)
	default:
		step.Detail = fmt.Sprintf("GOP không đổi được (đọc lại: %d)", after.GOP)
	}
	return step
}

func (d *dahuaCamera) applyBitrate(ch int, s dahua.Stream, streamName string, kbps int, mode string) StepResult {
	label := fmt.Sprintf("%d Kbps", kbps)
	if mode != "" {
		label += " " + mode
	}
	step := StepResult{Step: fmt.Sprintf("bitrate %s", streamName), Detail: label}
	before, err := d.client.GetStreamInfo(ch, s)
	if err != nil {
		step.Err = err.Error()
		return step
	}
	modeOK := mode == "" || before.BitRateControl == mode
	if err := d.client.SetBitrate(ch, s, kbps, mode); err != nil {
		step.Err = err.Error()
		return step
	}
	if before.BitRate == kbps && modeOK {
		step.OK = true
		step.Detail = fmt.Sprintf("bitrate đã đúng %s", label)
		return step
	}
	after, err := d.client.GetStreamInfo(ch, s)
	if err != nil {
		step.Err = err.Error()
		return step
	}
	afterModeOK := mode == "" || after.BitRateControl == mode
	switch {
	case after.BitRate == kbps && afterModeOK:
		step.OK = true
		step.Detail = fmt.Sprintf("bitrate %s OK", label)
	case after.BitRate != before.BitRate || after.BitRateControl != before.BitRateControl:
		step.OK = true
		step.Detail = fmt.Sprintf("yêu cầu %s, thiết bị nhận %d Kbps %s", label, after.BitRate, after.BitRateControl)
	default:
		step.Detail = fmt.Sprintf("bitrate không đổi được (đọc lại: %d Kbps %s)", after.BitRate, after.BitRateControl)
	}
	return step
}

func (d *dahuaCamera) applySmartCodec(ch int, on bool) StepResult {
	step := StepResult{Step: "smart codec", Detail: onOff(on)}
	if err := d.client.SetSmartCodec(ch, on); err != nil {
		step.Err = err.Error()
		return step
	}
	step.OK = true
	return step
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

func onOff(b bool) string {
	if b {
		return "bật"
	}
	return "tắt"
}

func streamLabel(s int) string {
	switch s {
	case StreamMain:
		return "main"
	case StreamSub1:
		return "sub1"
	case StreamSub2:
		return "sub2"
	default:
		return fmt.Sprintf("stream%d", s)
	}
}

func toStreamInfo(i dahua.StreamInfo) StreamInfo {
	return StreamInfo{
		Channel:     i.Channel,
		Stream:      int(i.Stream),
		Width:       i.Width,
		Height:      i.Height,
		FPS:         i.FPS,
		Compression: i.Compression,
		Profile:     i.Profile,
		AudioCodec:  i.AudioCodec,
		AudioEnable: i.AudioEnable,
		SmartCodec:  i.SmartCodec,
		GOP:         i.GOP,
		BitrateKbps: i.BitRate,
		BitrateMode: i.BitRateControl,
		Name:        i.Name,
		OSDLines:    i.OSDLines,
	}
}

// hikCamera adapts Hikvision/EZVIZ devices to the Camera interface over:
//   - HTTP ISAPI (port 80 / custom HTTP port), OR
//   - pure-Go Port 8000/8443 (internal/hik8000) with lazy STDXMLConfig probing
//     and automatic fallback to Legacy Binary commands when STDXMLConfig returns
//     NET_DVR_NOSUPPORT (e.g. EZVIZ CS-H6c).
//
// Channel numbering: Profile.Channel is 0-based (matching the Dahua
// convention, so the zero value targets a single-channel device's only
// stream), while Hikvision's native ISAPI/SDK channel numbers are 1-based (101 =
// channel 1 main stream). isapiChannel converts between the two at the
// boundary; every hik.Client / hik8000 call below uses the converted value.
type hikCamera struct {
	client      *hik.Client
	sdk         *hik8000.Client // non-nil when backed by pure-Go Port 8000/8443
	device      config.Device
	timeout     time.Duration
	globalProxy proxy.Config

	xmlMu        sync.Mutex
	xmlProbed    bool
	xmlSupported bool

	devCfgMu     sync.Mutex
	devCfgLoaded bool
	devCfg       *hik8000.DeviceCfgV40
	isEZVIZ      bool

	picMu        sync.Mutex
	picMode      int // 0=unknown, 1=ccd, 2=isapi, 3=videoEffect
	picISAPICaps map[string]any
}

func (h *hikCamera) Close() error {
	var firstErr error
	if h.client != nil {
		if err := h.client.Close(); err != nil {
			firstErr = err
		}
	}
	if h.sdk != nil {
		if err := h.sdk.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (h *hikCamera) ChangePassword(ctx context.Context, newUser, newPass string) error {
	if h.useBinary(ctx) {
		return fmt.Errorf("hik8000: password change requires ISAPI/STDXMLConfig: %w", ErrUnsupported)
	}
	return h.client.SetPassword(ctx, newUser, newPass)
}

// Snapshot fetches a single JPEG frame for one channel/stream via ISAPI or
// Port 8000 CaptureJPEG (0x30009). When connected over Port 8000 with
// STDXMLConfig, CaptureJPEG also serves as an automatic fallback if ISAPI
// snapshot fails.
func (h *hikCamera) Snapshot(ctx context.Context, channel, stream int) ([]byte, error) {
	ch := h.resolveChannel1(channel)
	if h.sdk != nil {
		if h.supportsSTDXML(ctx) {
			if data, err := h.client.GetSnapshot(ctx, ch, stream); err == nil && isValidJPEG(data) {
				return data, nil
			}
		}
		return h.sdk.CaptureJPEG(ctx, ch, hik8000.PicSizeAuto, hik8000.PicQualityBest)
	}
	return h.client.GetSnapshot(ctx, ch, stream)
}

// ChannelInfo reads back the channel's own name and OSD overlay lines +
// enable state.
func (h *hikCamera) ChannelInfo(ctx context.Context, channel int) (string, []string, []bool, bool, error) {
	ch := h.resolveChannel1(channel)
	if h.useBinary(ctx) {
		pic, err := h.sdk.GetPicCfg(ctx, ch)
		if err != nil {
			return "", nil, nil, false, err
		}
		return pic.ChanName, []string{pic.ChanName}, []bool{pic.ShowChanName != 0}, true, nil
	}
	name, err := h.client.GetChannelName(ctx, ch)
	if err != nil {
		return "", nil, nil, false, err
	}
	lines, enabled, err := h.client.GetOverlayText(ctx, ch)
	if err != nil {
		if errors.Is(err, hik.ErrOverlayUnsupported) {
			return name, nil, nil, false, nil
		}
		return name, nil, nil, false, err
	}
	return name, lines, enabled, true, nil
}

// SetChannelName writes the device's own channel name.
func (h *hikCamera) SetChannelName(ctx context.Context, channel int, name string) error {
	ch := h.resolveChannel1(channel)
	if h.useBinary(ctx) {
		pic, err := h.sdk.GetPicCfg(ctx, ch)
		if err != nil {
			return err
		}
		pic.ChanName = name
		return h.sdk.SetPicCfg(ctx, ch, pic)
	}
	return h.client.SetChannelName(ctx, ch, name)
}

// SetOSDLines writes free-text OSD overlay lines and enable state for a
// channel.
func (h *hikCamera) SetOSDLines(ctx context.Context, channel int, lines []string, enabled []bool) (int, error) {
	ch := h.resolveChannel1(channel)
	if h.useBinary(ctx) {
		pic, err := h.sdk.GetPicCfg(ctx, ch)
		if err != nil {
			return 0, err
		}
		if len(lines) == 0 {
			return 0, nil
		}
		on := strings.TrimSpace(lines[0]) != ""
		if len(enabled) > 0 {
			on = enabled[0]
		}
		if lines[0] != "" {
			pic.ChanName = lines[0]
		}
		if on {
			pic.ShowChanName = 1
		} else {
			pic.ShowChanName = 0
		}
		if err := h.sdk.SetPicCfg(ctx, ch, pic); err != nil {
			return 0, err
		}
		return 1, nil
	}
	return h.client.SetOverlayText(ctx, ch, lines, enabled)
}

// FindRecordings lists stored recording segments on a channel over a range
// via ISAPI content search (see hik.Client.FindRecordings), or — on pure-Go
// Port 8000/8443 sessions without STDXMLConfig (EZVIZ CS-H6c) or when ISAPI
// search is unsupported — via binary FindFile_V30 (0x111040).
func (h *hikCamera) FindRecordings(ctx context.Context, channel int, start, end time.Time) ([]dahua.Recording, error) {
	if h.sdk != nil {
		if h.useBinary(ctx) {
			return h.binaryFindRecordings(ctx, channel, start, end)
		}
		list, err := h.client.FindRecordings(ctx, h.resolveChannel1(channel), start, end)
		if err == nil {
			return list, nil
		}
		if isHikSearchUnsupported(err) {
			return h.binaryFindRecordings(ctx, channel, start, end)
		}
		return nil, err
	}
	return h.client.FindRecordings(ctx, h.resolveChannel1(channel), start, end)
}

// StreamPlayback streams a channel's [start,end] recording to w as a
// fragmented MP4. Over HTTP ISAPI / STDXMLConfig it remuxes Hikvision RTSP
// playback-by-time (see hik.StreamPlayback). On binary-mode Port 8000/8443
// sessions (EZVIZ, whose RTSP /Streaming/tracks returns an audio-only SDP) it
// pulls GetFileByTime (0x30102) and remuxes in pure Go (hvc1/avc1 + mp4a) —
// accurate to the requested range, browser-playable, no ffmpeg.
func (h *hikCamera) proxyCtx(ctx context.Context) context.Context {
	return proxy.WithContext(ctx, h.globalProxy, h.device.Proxy)
}

func (h *hikCamera) StreamPlayback(ctx context.Context, w io.Writer, channel int, start, end time.Time) error {
	if h.useBinary(ctx) {
		return h.binaryStreamFMP4(ctx, w, channel, start, end)
	}
	return hik.StreamPlayback(h.proxyCtx(ctx), w, h.device.Host, h.device.Port, h.device.Username, h.device.Password, isapiChannel(channel), start, end)
}

// StreamPlaybackFast exports the range as MP4 via parallel RTSP chunks (~5×),
// or via the ~8× realtime Port 8000 GetFileByTime path in binary mode.
func (h *hikCamera) StreamPlaybackFast(ctx context.Context, w io.Writer, channel int, start, end time.Time) error {
	if h.useBinary(ctx) {
		return h.binaryStreamFMP4(ctx, w, channel, start, end)
	}
	return hik.StreamPlaybackFast(h.proxyCtx(ctx), w, h.device.Host, h.device.Port, h.device.Username, h.device.Password, isapiChannel(channel), start, end)
}

// StreamNative streams a channel's [start,end] recording to w as Hikvision's
// native proprietary container (magic "IMKH" — the Hik analog of Dahua's
// .dav). Over HTTP ISAPI it is segment-coarse (see hik.StreamNative); over
// Port 8000/8443 it is range-exact GetFileByTime (IMKH header + raw MPEG-PS).
func (h *hikCamera) StreamNative(ctx context.Context, w io.Writer, channel int, start, end time.Time) error {
	if h.sdk != nil {
		_, err := h.sdk.DownloadByTime(ctx, w, h.resolveChannel1(channel), start, end, h.binaryPlaybackOptions())
		if err == nil || !errors.Is(err, hik8000.ErrUnsupported) || isHik8000Port(h.device.Port) {
			return err
		}
		// Device rejected the binary download before any byte was written:
		// fall back to the HTTP ISAPI download on non-8000 configured ports.
	}
	return hik.StreamNative(h.proxyCtx(ctx), w, h.device.Host, h.device.Port, h.device.Username, h.device.Password, isapiChannel(channel), start, end)
}

// isapiChannel converts a vendor-neutral (0-based) Profile.Channel to
// Hikvision's native (1-based) channel number.
func isapiChannel(profileChannel int) int { return profileChannel + 1 }

// GetStorageInfo reads the NVR's HDD bays via ISAPI
// (/ISAPI/ContentMgmt/Storage), mapped onto the shared dahua.StorageDevice
// shape (see hik.Client.GetStorageInfo) — so the NVR scan flow's
// dahua.HasUsableStorage check and the web UI's storage view work unchanged
// for a Hikvision NVR.
func (h *hikCamera) GetStorageInfo(ctx context.Context) ([]dahua.StorageDevice, error) {
	if h.sdk != nil {
		if h.supportsSTDXML(ctx) {
			if devs, err := h.client.GetStorageInfo(ctx); err == nil {
				return devs, nil
			}
		}
		return h.binaryGetStorageInfo(ctx)
	}
	return h.client.GetStorageInfo(ctx)
}

// FormatStorage formats a storage disk / SD card on Hikvision or EZVIZ.
// Over binary-mode Port 8000/8443 (e.g. EZVIZ without STDXMLConfig), it calls
// NET_DVR_FormatDisk(_V50) directly. Over ISAPI (HTTP :80 or Port 8000
// STDXMLConfig), it tries PUT /ISAPI/ContentMgmt/Storage/hdd/<id>/format +
// formatStatus polling first and falls back to binary FormatDisk when a Port
// 8000 session is active.
func (h *hikCamera) FormatStorage(ctx context.Context, name string) error {
	if h.sdk != nil {
		if h.useBinary(ctx) {
			return h.binaryFormatStorage(ctx, name)
		}
		err := h.client.FormatStorage(ctx, name)
		if err == nil || ctx.Err() != nil {
			return err
		}
		if binErr := h.binaryFormatStorage(ctx, name); binErr == nil {
			return nil
		}
		return err
	}
	return h.client.FormatStorage(ctx, name)
}

// GetRemoteDevices lists the camera connected to each NVR channel via ISAPI
// (/ISAPI/ContentMgmt/InputProxy/channels), mapped onto the shared
// dahua.RemoteChannel shape (see hik.Client.GetRemoteDevices) — so the NVR
// scan flow (channel -> inventory camera matching) works unchanged for a
// Hikvision NVR.
func (h *hikCamera) GetRemoteDevices(ctx context.Context) ([]dahua.RemoteChannel, error) {
	if h.useBinary(ctx) {
		return nil, fmt.Errorf("hik8000: remote devices require ISAPI/STDXMLConfig: %w", ErrUnsupported)
	}
	return h.client.GetRemoteDevices(ctx)
}

// errHikWiFiUnsupported is returned by hikCamera's Wi-Fi methods when
// connected over HTTP ISAPI only (sdk == nil, including Tiandy's ISAPI config
// plane). Pure-Go Port 8000/8443 sessions support full Wi-Fi config & AP scan
// via 0x20140/0x20141/0x20142/0x20145.
var errHikWiFiUnsupported = fmt.Errorf("cấu hình SSID/mật khẩu Wi-Fi chỉ hỗ trợ qua cổng 8000/8443 cho Hikvision/EZVIZ (HTTP ISAPI chỉ hỗ trợ đặt IP tĩnh): %w", ErrUnsupported)

// isapiGetNetworkConfig reads every interface's static IP / DHCP config over
// ISAPI and maps it into the shared NetworkConfig shape.
func (h *hikCamera) isapiGetNetworkConfig(ctx context.Context) (dahua.NetworkConfig, error) {
	ifaces, err := h.client.GetNetworkInterfaces(ctx)
	if err != nil {
		return dahua.NetworkConfig{}, err
	}
	cfg := dahua.NetworkConfig{Interfaces: map[string]map[string]any{}}
	for i, ni := range ifaces {
		if i == 0 {
			cfg.DefaultInterface = ni.ID
		}
		dns := make([]any, len(ni.DNS))
		for j, d := range ni.DNS {
			dns[j] = d
		}
		cfg.Interfaces[ni.ID] = map[string]any{
			"DhcpEnable":      ni.DhcpEnable,
			"IPAddress":       ni.IPAddress,
			"SubnetMask":      ni.SubnetMask,
			"DefaultGateway":  ni.DefaultGateway,
			"DnsServers":      dns,
			"PhysicalAddress": ni.MAC,
			"MTU":             ni.MTU,
		}
	}
	return cfg, nil
}

// Reboot restarts the device via ISAPI /System/reboot or Port 8000 0x30900.
func (h *hikCamera) Reboot(ctx context.Context) error {
	if h.sdk != nil {
		if h.supportsSTDXML(ctx) {
			if err := h.client.Reboot(ctx); err == nil {
				return nil
			}
		}
		return h.sdk.Reboot(ctx)
	}
	return h.client.Reboot(ctx)
}

// Probe reads back stream info. For NVR channel devices, it probes the specific NVRChannel.
func (h *hikCamera) Probe(ctx context.Context) ([]StreamInfo, error) {
	if h.useBinary(ctx) {
		return h.binaryProbe(ctx)
	}
	if h.device.NVRChannel > 0 && h.device.NVRID == "" {
		ch := h.device.NVRChannel
		var out []StreamInfo
		for s := 0; s < 3; s++ {
			info, err := h.client.GetStreamInfo(ctx, ch, s)
			if err == nil {
				out = append(out, hikToStreamInfo(info))
			}
		}
		if len(out) > 0 {
			return out, nil
		}
	}
	infos, err := h.client.ProbeAll(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]StreamInfo, 0, len(infos))
	for _, i := range infos {
		out = append(out, hikToStreamInfo(i))
	}
	return out, nil
}

func (h *hikCamera) GetFPSCapability(ctx context.Context, channel, stream, width, height int, codec string) (FPSCapability, error) {
	ch := h.resolveChannel1(channel)
	info, err := h.getStreamInfo(ctx, ch, stream)
	if err != nil {
		return FPSCapability{}, err
	}
	max, capErr := h.getMaxFPS(ctx, ch, stream, width, height, hikCodec(codec))
	return safeFPSCapability(info.FPS, max, capErr), nil
}

// Apply pushes profile's settings to the device, one StepResult per action,
// calling emit as each step completes (emit may be nil). It never returns
// early on a per-step failure: every requested action is attempted so the
// caller sees the full picture. For each requested stream the order is
// codec -> resolution -> smart codec -> GOP -> bitrate -> audio AAC. Smart
// codec runs before GOP/bitrate so the bitrate step's smart-average branch
// observes the stream's final smart-codec state.
//
// Unlike Dahua's SmartEncode (a single per-physical-channel switch), ISAPI's
// smartCodec toggle is a resource on each compound streaming-channel id
// (e.g. /ISAPI/Streaming/channels/101/smartCodec), so it is applied once per
// requested stream here rather than once per profile.
func (h *hikCamera) Apply(ctx context.Context, profile Profile, emit func(StepResult)) []StepResult {
	var steps []StepResult
	add := func(step StepResult) {
		steps = append(steps, step)
		if emit != nil {
			emit(step)
		}
	}
	for _, pc := range profile.channelsList() {
		ch := isapiChannel(pc)
		for _, s := range profile.streams() {
			streamName := fmt.Sprintf("K%d %s", pc+1, streamLabel(s))

			if profile.SetCodec {
				add(h.applyCodec(ctx, ch, s, streamName, profile.Codec))
			}
			if profile.SetResolution {
				add(h.applyResolution(ctx, ch, s, streamName, profile.Width, profile.Height))
			}
			if profile.SetFPS {
				add(h.applyFPS(ctx, ch, s, streamName, profile.FPS))
			}
			if profile.SetSmartCodec {
				add(h.applySmartCodec(ctx, ch, s, streamName, profile.SmartCodec))
			}
			if profile.SetGOP {
				add(h.applyGOP(ctx, ch, s, streamName, profile.GOP))
			}
			if profile.SetBitrate {
				add(h.applyBitrate(ctx, ch, s, streamName, profile.Bitrate, profile.BitrateMode))
			}
			if profile.SetAudioAAC {
				add(h.applyAudioAAC(ctx, ch, s, streamName))
			}
		}

		if profile.SetOSD {
			add(h.applyOSD(ctx, pc, profile.OSDLines))
		}
	}

	return steps
}

// hikCodec maps the vendor-neutral (Dahua-flavored) Profile.Codec value to a
// Hikvision videoCodecType. Dahua encodes H.264 profile into the compression
// string itself (H.264H = High, H.264B = Baseline); ISAPI has no
// videoCodecType equivalent for that distinction (profile is a separate
// field this milestone doesn't touch), so both collapse to plain H.264.
func hikCodec(profileCodec string) string {
	switch profileCodec {
	case "H.265":
		return isapiCodecH265
	case "H.264", "H.264H", "H.264B":
		return isapiCodecH264
	case "MJPG":
		return isapiCodecMJPEG
	default:
		return profileCodec
	}
}

func (h *hikCamera) applyCodec(ctx context.Context, ch, s int, streamName, profileCodec string) StepResult {
	codec := hikCodec(profileCodec)
	step := StepResult{Step: fmt.Sprintf("codec %s", streamName), Detail: codec}
	if err := h.setCodec(ctx, ch, s, codec); err != nil {
		step.Err = err.Error()
		return step
	}
	// Mirror Dahua's behavior: unsupported codecs can be silently ignored by
	// the device, so a read-back is mandatory here, not best-effort.
	info, err := h.getStreamInfo(ctx, ch, s)
	if err != nil {
		step.Err = err.Error()
		return step
	}
	step.OK = info.Codec == codec
	if !step.OK {
		step.Detail = fmt.Sprintf("codec không đổi được (cam không hỗ trợ?) — hiện tại: %s", info.Codec)
		return step
	}
	step.Detail = fmt.Sprintf("codec %s OK", codec)
	return step
}

func (h *hikCamera) applyResolution(ctx context.Context, ch, s int, streamName string, w, h2 int) StepResult {
	step := StepResult{Step: fmt.Sprintf("resolution %s", streamName), Detail: fmt.Sprintf("%dx%d", w, h2)}
	if err := h.setResolution(ctx, ch, s, w, h2); err != nil {
		step.Err = err.Error()
		return step
	}
	info, err := h.getStreamInfo(ctx, ch, s)
	if err != nil {
		step.Err = err.Error()
		return step
	}
	step.OK = info.Width == w && info.Height == h2
	if !step.OK {
		step.Detail = fmt.Sprintf("độ phân giải không đổi được (đọc lại: %dx%d)", info.Width, info.Height)
		return step
	}
	step.Detail = fmt.Sprintf("độ phân giải %dx%d OK", w, h2)
	return step
}

func (h *hikCamera) applyFPS(ctx context.Context, ch, s int, streamName string, requested int) StepResult {
	step := StepResult{Step: fmt.Sprintf("FPS %s", streamName), Detail: fmt.Sprintf("%d fps", requested)}
	before, err := h.getStreamInfo(ctx, ch, s)
	if err != nil {
		step.Err = err.Error()
		return step
	}
	max, capErr := h.getMaxFPS(ctx, ch, s, before.Width, before.Height, before.Codec)
	cap := safeFPSCapability(before.FPS, max, capErr)
	target := requested
	if target > cap.MaxFPS {
		target = cap.MaxFPS
	}
	if target <= 0 {
		step.Err = "FPS phải lớn hơn 0"
		return step
	}
	if before.FPS == target {
		step.OK = true
		step.Detail = fmt.Sprintf("FPS đã đúng %d (max %d, %s)", target, cap.MaxFPS, cap.Source)
		return step
	}
	if err := h.setFPS(ctx, ch, s, target); err != nil {
		step.Err = err.Error()
		return step
	}
	after, err := h.getStreamInfo(ctx, ch, s)
	if err != nil {
		step.Err = err.Error()
		return step
	}
	if after.FPS == target {
		step.OK = true
		step.Detail = fmt.Sprintf("FPS %d OK (max %d, %s)", target, cap.MaxFPS, cap.Source)
	} else if after.FPS != before.FPS {
		step.OK = true
		step.Detail = fmt.Sprintf("yêu cầu %d, thiết bị nhận %d fps", target, after.FPS)
	} else {
		step.Detail = fmt.Sprintf("FPS không đổi được (đọc lại: %d)", after.FPS)
	}
	return step
}

func (h *hikCamera) applyAudioAAC(ctx context.Context, ch, s int, streamName string) StepResult {
	step := StepResult{Step: fmt.Sprintf("audio AAC %s", streamName)}
	if err := h.setAudioAAC(ctx, ch, s); err != nil {
		step.Err = err.Error()
		return step
	}
	if h.useBinary(ctx) {
		after, err := h.getStreamInfo(ctx, ch, s)
		if err != nil {
			step.Err = err.Error()
			return step
		}
		if !after.AudioEnable || !strings.EqualFold(after.AudioCodec, "AAC") {
			step.Detail = fmt.Sprintf("audio không đổi được sang AAC (đọc lại: enable=%v codec=%s)", after.AudioEnable, after.AudioCodec)
			return step
		}
	}
	step.OK = true
	step.Detail = "AAC bật"
	return step
}

// applyGOP uses tolerance ±1 frame on the read-back equality check, to absorb
// any rounding the device applies internally.
func (h *hikCamera) applyGOP(ctx context.Context, ch, s int, streamName string, gop int) StepResult {
	step := StepResult{Step: fmt.Sprintf("GOP %s", streamName), Detail: fmt.Sprintf("%d", gop)}
	before, err := h.getStreamInfo(ctx, ch, s)
	if err != nil {
		step.Err = err.Error()
		return step
	}
	if abs(before.GOP-gop) <= 1 {
		step.OK = true
		step.Detail = fmt.Sprintf("GOP đã đúng %d", gop)
		return step
	}
	if err := h.setGOP(ctx, ch, s, gop); err != nil {
		step.Err = err.Error()
		return step
	}
	after, err := h.getStreamInfo(ctx, ch, s)
	if err != nil {
		step.Err = err.Error()
		return step
	}
	switch {
	case abs(after.GOP-gop) <= 1:
		step.OK = true
		step.Detail = fmt.Sprintf("GOP %d OK", gop)
	case after.GOP != before.GOP:
		step.OK = true
		step.Detail = fmt.Sprintf("yêu cầu GOP %d, thiết bị kẹp còn %d", gop, after.GOP)
	default:
		step.Detail = fmt.Sprintf("GOP không đổi được (đọc lại: %d)", after.GOP)
	}
	return step
}

func (h *hikCamera) applyBitrate(ctx context.Context, ch, s int, streamName string, kbps int, mode string) StepResult {
	label := fmt.Sprintf("%d Kbps", kbps)
	if mode != "" {
		label += " " + mode
	}
	step := StepResult{Step: fmt.Sprintf("bitrate %s", streamName), Detail: label}
	before, err := h.getStreamInfo(ctx, ch, s)
	if err != nil {
		step.Err = err.Error()
		return step
	}
	modeOK := mode == "" || before.BitrateMode == mode
	if before.BitrateKbps == kbps && modeOK {
		step.OK = true
		step.Detail = fmt.Sprintf("bitrate đã đúng %s", label)
		return step
	}
	if err := h.setBitrate(ctx, ch, s, kbps, mode); err != nil {
		step.Err = err.Error()
		return step
	}
	after, err := h.getStreamInfo(ctx, ch, s)
	if err != nil {
		step.Err = err.Error()
		return step
	}
	afterModeOK := mode == "" || after.BitrateMode == mode
	switch {
	case after.BitrateKbps == kbps && afterModeOK:
		step.OK = true
		step.Detail = fmt.Sprintf("bitrate %s OK", label)
	case after.BitrateKbps != before.BitrateKbps || after.BitrateMode != before.BitrateMode:
		step.OK = true
		step.Detail = fmt.Sprintf("yêu cầu %s, thiết bị nhận %d Kbps %s", label, after.BitrateKbps, after.BitrateMode)
	default:
		step.Detail = fmt.Sprintf("bitrate không đổi được (đọc lại: %d Kbps %s)", after.BitrateKbps, after.BitrateMode)
	}
	return step
}

func (h *hikCamera) applySmartCodec(ctx context.Context, ch, s int, streamName string, on bool) StepResult {
	step := StepResult{Step: fmt.Sprintf("smart codec %s", streamName), Detail: onOff(on)}
	if err := h.setSmartCodec(ctx, ch, s, on); err != nil {
		step.Err = err.Error()
		return step
	}
	if h.useBinary(ctx) {
		after, err := h.getStreamInfo(ctx, ch, s)
		if err != nil {
			step.Err = err.Error()
			return step
		}
		if after.SmartCodec != on {
			step.Detail = fmt.Sprintf("smart codec không đổi được (đọc lại: %s)", onOff(after.SmartCodec))
			return step
		}
	}
	step.OK = true
	return step
}

// isapiCodecH264/H265/MJPEG mirror the isapi package's Codec* constants.
// They're redeclared here (rather than importing internal/isapi's constants
// directly into hikCodec's callers) purely so this file's vendor-facing
// vocabulary stays self-contained and greppable; the values must stay in
// sync with internal/isapi.CodecH264/CodecH265/CodecMJPEG.
const (
	isapiCodecH264  = "H.264"
	isapiCodecH265  = "H.265"
	isapiCodecMJPEG = "MJPEG"
)

func hikToStreamInfo(i hik.StreamInfo) StreamInfo {
	return StreamInfo{
		Channel:     i.Channel,
		Stream:      i.Stream,
		Width:       i.Width,
		Height:      i.Height,
		FPS:         i.FPS,
		Compression: i.Codec,
		AudioCodec:  i.AudioCodec,
		AudioEnable: i.AudioEnable,
		SmartCodec:  i.SmartCodec,
		GOP:         i.GOP,
		BitrateKbps: i.BitrateKbps,
		BitrateMode: i.BitrateMode,
		Name:        i.Name,
	}
}

// tiandyCamera adapts a Tiandy device to the Camera interface across two planes:
// the RTSP media plane (playback/snapshot, tiandy.Client) and the config plane
// (a hikCamera driving Tiandy's Hikvision-compatible ISAPI over CGI session
// auth — see tiandy.NewISAPIClient). Config methods (Probe/Apply, password,
// OSD/channel-name, network, storage, reboot, remote devices) delegate to cfg
// and thus reuse internal/hik + internal/isapi verbatim; only the recorded-
// video methods use RTSP, because Tiandy playback is Dahua-format RTSP, not the
// Hik RTSP the ISAPI Recorder would produce.
//
// Channel numbering: Profile.Channel is 0-based; the RTSP path converts to
// Tiandy's native 1-based channel (tiandyChannel), and the ISAPI path uses
// hik's own isapiChannel (also +1), so the two agree.
type tiandyCamera struct {
	client  *tiandy.Client // RTSP media plane (playback, snapshot)
	cfg     *hikCamera     // config plane over Tiandy's session-authed ISAPI
	device  config.Device
	timeout time.Duration
}

func (t *tiandyCamera) GetFPSCapability(ctx context.Context, channel, stream, width, height int, codec string) (FPSCapability, error) {
	return t.cfg.GetFPSCapability(ctx, channel, stream, width, height, codec)
}

func (t *tiandyCamera) Close() error {
	_ = t.cfg.Close()
	return t.client.Close()
}

// --- Config plane: delegate to the ISAPI-backed hikCamera ---

// Probe enumerates the NVR's channels so "Xem tất cả kênh" shows every camera.
// Two reasons this can't delegate to hikCamera.Probe/ProbeAll: (a) Tiandy
// doesn't serve the /ISAPI/Streaming/channels collection ProbeAll relies on
// (statusCode 4); (b) isapi.GetStreamInfo would stamp a 0-based Channel, but the
// whole UI (viewAllChannels dedupes by channel, labels "K{channel}") assumes the
// 1-based convention ProbeAll produces — a 0-based value leaks as "-1"/"K0" and
// breaks the per-channel edit calls. So we source the channel list from
// GetRemoteDevices (one call) and stamp 1-based channels.
func (t *tiandyCamera) Probe(ctx context.Context) ([]StreamInfo, error) {
	if rcs, err := t.cfg.GetRemoteDevices(ctx); err == nil && len(rcs) > 0 {
		out := make([]StreamInfo, 0, len(rcs))
		for _, rc := range rcs {
			if rc.Address == "" { // empty NVR slot (no camera)
				continue
			}
			out = append(out, StreamInfo{Channel: rc.Channel + 1, Name: rc.Name}) // rc.Channel is 0-based
		}
		if len(out) > 0 {
			return out, nil
		}
	}
	// Fallback (single camera, or NVR channel list unavailable): the default
	// channel's three streams, stamped 1-based.
	out := make([]StreamInfo, 0, 3)
	var firstErr error
	for st := 0; st < 3; st++ {
		si, err := t.cfg.client.GetStreamInfo(ctx, 0, st)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		s := hikToStreamInfo(si)
		s.Channel = 1
		out = append(out, s)
	}
	if len(out) == 0 {
		return nil, firstErr
	}
	return out, nil
}

func (t *tiandyCamera) Apply(ctx context.Context, profile Profile, emit func(StepResult)) []StepResult {
	return t.cfg.Apply(ctx, profile, emit)
}

func (t *tiandyCamera) ChangePassword(ctx context.Context, newUser, newPass string) error {
	return t.cfg.ChangePassword(ctx, newUser, newPass)
}

func (t *tiandyCamera) ChannelInfo(ctx context.Context, channel int) (string, []string, []bool, bool, error) {
	return t.cfg.ChannelInfo(ctx, channel)
}

func (t *tiandyCamera) SetChannelName(ctx context.Context, channel int, name string) error {
	return t.cfg.SetChannelName(ctx, channel, name)
}

func (t *tiandyCamera) SetOSDLines(ctx context.Context, channel int, lines []string, enabled []bool) (int, error) {
	return t.cfg.SetOSDLines(ctx, channel, lines, enabled)
}

// GetNetworkConfig / SetStaticIP read and write the NVR's IP config over ISAPI
// (the network-interface collection quirk is handled in the session transport).
func (t *tiandyCamera) GetNetworkConfig(ctx context.Context) (dahua.NetworkConfig, error) {
	return t.cfg.GetNetworkConfig(ctx)
}

func (t *tiandyCamera) SetStaticIP(ctx context.Context, iface string, dhcpEnable bool, ip, mask, gateway string, dns []string) error {
	return t.cfg.SetStaticIP(ctx, iface, dhcpEnable, ip, mask, gateway, dns)
}

func (t *tiandyCamera) GetWiFiConfig(ctx context.Context) (map[string]map[string]any, error) {
	return t.cfg.GetWiFiConfig(ctx)
}

func (t *tiandyCamera) SetWiFiConfig(ctx context.Context, iface, ssid, password, encryption string) error {
	return t.cfg.SetWiFiConfig(ctx, iface, ssid, password, encryption)
}

func (t *tiandyCamera) ScanWiFi(ctx context.Context) ([]dahua.WiFiAP, error) {
	return t.cfg.ScanWiFi(ctx)
}

// Reboot, storage and NVR remote-device listing all ride the ISAPI config plane.
func (t *tiandyCamera) Reboot(ctx context.Context) error { return t.cfg.Reboot(ctx) }

func (t *tiandyCamera) GetStorageInfo(ctx context.Context) ([]dahua.StorageDevice, error) {
	return t.cfg.GetStorageInfo(ctx)
}

func (t *tiandyCamera) FormatStorage(ctx context.Context, name string) error {
	return t.cfg.FormatStorage(ctx, name)
}

func (t *tiandyCamera) GetRemoteDevices(ctx context.Context) ([]dahua.RemoteChannel, error) {
	return t.cfg.GetRemoteDevices(ctx)
}

// --- Media plane: RTSP (Tiandy is Dahua-format here, not Hik) ---

// Snapshot grabs a JPEG frame off the Tiandy sub-stream over RTSP.
func (t *tiandyCamera) Snapshot(ctx context.Context, channel, stream int) ([]byte, error) {
	return t.client.Snapshot(ctx, channel, stream)
}

// FindRecordings returns Tiandy's (synthetic) recording index for the window —
// see tiandy.Client.FindRecordings for why it degrades.
func (t *tiandyCamera) FindRecordings(ctx context.Context, channel int, start, end time.Time) ([]dahua.Recording, error) {
	return t.client.FindRecordingsContext(ctx, channel, start, end)
}

// StreamPlayback streams a channel's [start,end] recording to w as a fragmented
// MP4, remuxed from Tiandy RTSP playback-by-time (HEVC retagged hvc1 + AAC).
func (t *tiandyCamera) StreamPlayback(ctx context.Context, w io.Writer, channel int, start, end time.Time) error {
	return t.client.StreamPlayback(ctx, w, channel, start, end)
}

// StreamPlaybackFast exports the range as MP4 via parallel RTSP chunks (~5×).
func (t *tiandyCamera) StreamPlaybackFast(ctx context.Context, w io.Writer, channel int, start, end time.Time) error {
	return t.client.StreamPlaybackFast(ctx, w, channel, start, end)
}

// StreamNative exports the range as an MKV with the recorded bitstreams
// copied untouched — Tiandy's firmware has no byte-download API (ISAPI
// ContentMgmt/search+download both notSupport, probed live), so this is the
// most-original file a pure-Go path can produce. See tiandy.Client.StreamNative.
func (t *tiandyCamera) StreamNative(ctx context.Context, w io.Writer, channel int, start, end time.Time) error {
	return t.client.StreamNative(ctx, w, channel, start, end)
}
