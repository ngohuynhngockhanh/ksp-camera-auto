package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/camera"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/hik8000"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/isapi"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/livehub"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/onvif"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/shinobi"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/tplink"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/tvt"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/uniview"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/xiongmai"
)

var errPureGoIngestUnsupported = errors.New("bridge hls: pure-Go ingest unsupported for vendor")

// clipFrameReader is the normalized pure-Go frame source consumed by ClipSession.
// Every lane yields Annex-B video frames (with parameter sets on keyframes) and
// optional AAC audio frames with monotonic TimestampMs.
type clipFrameReader interface {
	ReadFrame(ctx context.Context) (dahua.MediaFrame, error)
	Close() error
	Transport() string
	SpeedX() float64
}

type ingestLane struct {
	name string
	open func(ctx context.Context) (clipFrameReader, error)
}

// --- Per-host Capability Cache (30-min TTL) ---

const hostCapsTTL = 30 * time.Minute

type hostCapEntry struct {
	isapiFailedAt        time.Time
	isapiTimeRangeFailed bool

	preferHik8000At time.Time
	preferHik8000   bool

	scaleCapAt           time.Time
	maxLosslessRTSPScale float64

	portsAt       time.Time
	rtspPort      int
	devManagePort int

	dahuaCGIFailedAt time.Time
	dahuaCGIFailed   bool

	dahuaDVRIPFailedAt time.Time
	dahuaDVRIPFailed   bool

	dahuaRTSPModeAt  time.Time
	dahuaRTSPModeSet bool
	dahuaRTSPMode    dahuaRTSPMode

	dahuaDVRIPPortAt time.Time
	dahuaDVRIPPort   int

	tvtLocAt time.Time
	tvtLoc   *time.Location
}

type hostCapsCache struct {
	mu      sync.RWMutex
	entries map[string]*hostCapEntry
}

func newHostCapsCache() *hostCapsCache {
	return &hostCapsCache{entries: make(map[string]*hostCapEntry)}
}

func (c *hostCapsCache) isISAPITimeRangeFailed(host string) bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	e := c.entries[host]
	if e == nil || !e.isapiTimeRangeFailed {
		return false
	}
	return time.Since(e.isapiFailedAt) < hostCapsTTL
}

func (c *hostCapsCache) markISAPITimeRangeFailed(host string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e := c.entries[host]
	if e == nil {
		e = &hostCapEntry{}
		c.entries[host] = e
	}
	e.isapiTimeRangeFailed = true
	e.isapiFailedAt = time.Now()
}

func (c *hostCapsCache) maxLosslessScale(host string) float64 {
	c.mu.RLock()
	defer c.mu.RUnlock()
	e := c.entries[host]
	if e == nil || e.maxLosslessRTSPScale <= 0 {
		return 0
	}
	if time.Since(e.scaleCapAt) >= hostCapsTTL {
		return 0
	}
	return e.maxLosslessRTSPScale
}

func (c *hostCapsCache) setMaxLosslessScale(host string, maxScale float64) {
	if maxScale <= 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	e := c.entries[host]
	if e == nil {
		e = &hostCapEntry{}
		c.entries[host] = e
	}
	e.maxLosslessRTSPScale = maxScale
	e.scaleCapAt = time.Now()
}

func (c *hostCapsCache) getPorts(host string) (rtspPort, devManagePort int, ok bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	e := c.entries[host]
	if e == nil || e.portsAt.IsZero() || time.Since(e.portsAt) >= hostCapsTTL {
		return 0, 0, false
	}
	return e.rtspPort, e.devManagePort, true
}

func (c *hostCapsCache) setPorts(host string, rtspPort, devManagePort int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e := c.entries[host]
	if e == nil {
		e = &hostCapEntry{}
		c.entries[host] = e
	}
	e.rtspPort = rtspPort
	e.devManagePort = devManagePort
	e.portsAt = time.Now()
}

func (c *hostCapsCache) setRTSPPort(host string, rtspPort int) {
	if rtspPort <= 0 || rtspPort > 65535 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	e := c.entries[host]
	if e == nil {
		e = &hostCapEntry{}
		c.entries[host] = e
	}
	e.rtspPort = rtspPort
	e.portsAt = time.Now()
}

func (c *hostCapsCache) clearPorts(host string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e := c.entries[host]; e != nil {
		e.portsAt = time.Time{}
		e.rtspPort = 0
		e.devManagePort = 0
	}
}

func (c *hostCapsCache) isPreferHik8000(host string) bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	e := c.entries[host]
	if e == nil || !e.preferHik8000 {
		return false
	}
	return time.Since(e.preferHik8000At) < hostCapsTTL
}

func (c *hostCapsCache) markPreferHik8000(host string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e := c.entries[host]
	if e == nil {
		e = &hostCapEntry{}
		c.entries[host] = e
	}
	e.preferHik8000 = true
	e.preferHik8000At = time.Now()
}

func (c *hostCapsCache) isDahuaCGIFailed(host string) bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	e := c.entries[host]
	if e == nil || !e.dahuaCGIFailed {
		return false
	}
	return time.Since(e.dahuaCGIFailedAt) < hostCapsTTL
}

func (c *hostCapsCache) markDahuaCGIFailed(host string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e := c.entries[host]
	if e == nil {
		e = &hostCapEntry{}
		c.entries[host] = e
	}
	e.dahuaCGIFailed = true
	e.dahuaCGIFailedAt = time.Now()
}

func (c *hostCapsCache) isDahuaDVRIPFailed(host string) bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	e := c.entries[host]
	if e == nil || !e.dahuaDVRIPFailed {
		return false
	}
	return time.Since(e.dahuaDVRIPFailedAt) < hostCapsTTL
}

func (c *hostCapsCache) markDahuaDVRIPFailed(host string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e := c.entries[host]
	if e == nil {
		e = &hostCapEntry{}
		c.entries[host] = e
	}
	e.dahuaDVRIPFailed = true
	e.dahuaDVRIPFailedAt = time.Now()
}

type dahuaRTSPMode struct {
	kind  string  // "scale", "speed", "rc", "plain"
	value float64 // e.g. 8.0, 4.0, 2.0 for scale/speed
}

func (c *hostCapsCache) getDahuaRTSPMode(host string) (dahuaRTSPMode, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	e := c.entries[host]
	if e == nil || !e.dahuaRTSPModeSet || time.Since(e.dahuaRTSPModeAt) >= hostCapsTTL {
		return dahuaRTSPMode{}, false
	}
	return e.dahuaRTSPMode, true
}

func (c *hostCapsCache) setDahuaRTSPMode(host string, m dahuaRTSPMode) {
	if m.kind == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	e := c.entries[host]
	if e == nil {
		e = &hostCapEntry{}
		c.entries[host] = e
	}
	e.dahuaRTSPMode = m
	e.dahuaRTSPModeSet = true
	e.dahuaRTSPModeAt = time.Now()
}

func (c *hostCapsCache) getDahuaDVRIPPort(host string) int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	e := c.entries[host]
	if e == nil || e.dahuaDVRIPPort <= 0 || time.Since(e.dahuaDVRIPPortAt) >= hostCapsTTL {
		return 0
	}
	return e.dahuaDVRIPPort
}

func (c *hostCapsCache) setDahuaDVRIPPort(host string, port int) {
	if port <= 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	e := c.entries[host]
	if e == nil {
		e = &hostCapEntry{}
		c.entries[host] = e
	}
	e.dahuaDVRIPPort = port
	e.dahuaDVRIPPortAt = time.Now()
}

func (c *hostCapsCache) getTVTLocation(host string) (*time.Location, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	e := c.entries[host]
	if e == nil || e.tvtLoc == nil || time.Since(e.tvtLocAt) >= hostCapsTTL {
		return nil, false
	}
	return e.tvtLoc, true
}

func (c *hostCapsCache) setTVTLocation(host string, loc *time.Location) {
	if loc == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	e := c.entries[host]
	if e == nil {
		e = &hostCapEntry{}
		c.entries[host] = e
	}
	e.tvtLoc = loc
	e.tvtLocAt = time.Now()
}

func (b *nvrBridge) resolveTVTTimezone(ctx context.Context, d config.Device) *time.Location {
	if b.hostCaps != nil {
		if loc, ok := b.hostCaps.getTVTLocation(d.Host); ok {
			return loc
		}
	}
	tctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	cl := tvt.New(d.Host, d.Port, d.Username, d.Password, 4*time.Second)
	cl.SetDialContext(b.s.dialContextForDevice(d, 4*time.Second))
	defer cl.Close()
	loc := cl.GetNVRTimezoneLocation(tctx)
	if loc == nil {
		return time.Local
	}
	if b.hostCaps != nil {
		b.hostCaps.setTVTLocation(d.Host, loc)
	}
	return loc
}

const (
	shinobiRTSPPortsTTL    = 5 * time.Minute
	shinobiRTSPPortsErrTTL = 1 * time.Minute
)

func (b *nvrBridge) invalidateRTSPPort(host string) {
	if b.hostCaps != nil {
		b.hostCaps.clearPorts(host)
	}
	b.rtspPortMu.Lock()
	delete(b.rtspPorts, host)
	b.shinobiPortsAt = time.Time{}
	b.rtspPortMu.Unlock()
}

func (b *nvrBridge) lookupShinobiRTSPPort(ctx context.Context, host string) int {
	host = strings.TrimSpace(host)
	if host == "" || b.s == nil || b.s.shinobi == nil {
		return 0
	}
	b.rtspPortMu.Lock()
	ttl := shinobiRTSPPortsTTL
	if b.shinobiPortsErr {
		ttl = shinobiRTSPPortsErrTTL
	}
	if !b.shinobiPortsAt.IsZero() && time.Since(b.shinobiPortsAt) < ttl {
		rp := b.shinobiPorts[host]
		if rp > 0 {
			if b.rtspPorts == nil {
				b.rtspPorts = make(map[string]int)
			}
			b.rtspPorts[host] = rp
		}
		b.rtspPortMu.Unlock()
		if rp > 0 && b.hostCaps != nil {
			b.hostCaps.setRTSPPort(host, rp)
		}
		return rp
	}
	b.rtspPortMu.Unlock()

	sctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	mons, err := b.s.shinobi.ListMonitors(sctx)
	if err != nil {
		b.rtspPortMu.Lock()
		b.shinobiPortsAt = time.Now()
		b.shinobiPortsErr = true
		rp := b.shinobiPorts[host]
		b.rtspPortMu.Unlock()
		return rp
	}

	active := make(map[string]int, len(mons))
	stopped := make(map[string]int)
	for _, m := range mons {
		mh, rp := shinobi.ExtractMonitorHostAndRTSPPort(m)
		if mh == "" || rp <= 0 {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(m.Mode), "stop") {
			if _, exists := stopped[mh]; !exists {
				stopped[mh] = rp
			}
			continue
		}
		if prev, exists := active[mh]; !exists || (prev == 554 && rp != 554) {
			active[mh] = rp
		}
	}
	merged := make(map[string]int, len(active)+len(stopped))
	for h, p := range stopped {
		merged[h] = p
	}
	for h, p := range active {
		merged[h] = p
	}

	b.rtspPortMu.Lock()
	b.shinobiPorts = merged
	b.shinobiPortsAt = time.Now()
	b.shinobiPortsErr = false
	rp := merged[host]
	if rp > 0 {
		if b.rtspPorts == nil {
			b.rtspPorts = make(map[string]int)
		}
		b.rtspPorts[host] = rp
	}
	b.rtspPortMu.Unlock()
	if rp > 0 && b.hostCaps != nil {
		b.hostCaps.setRTSPPort(host, rp)
	}
	return rp
}

// resolveConfiguredRTSPPort resolves a device's custom RTSP port from:
//  1. Explicit config.Device.RTSPPort (cameras.yaml)
//  2. Cached hostCaps / b.rtspPorts[d.Host]
//  3. Local Shinobi monitor RTSP URLs (rtsp://user:pass@host:PORT/...)
//
// Returns 0 when none of those sources specifies a port.
func (b *nvrBridge) resolveConfiguredRTSPPort(ctx context.Context, d config.Device) int {
	if d.RTSPPort > 0 && d.RTSPPort <= 65535 {
		return d.RTSPPort
	}
	if b.hostCaps != nil {
		if rp, _, ok := b.hostCaps.getPorts(d.Host); ok && rp > 0 && rp <= 65535 {
			return rp
		}
	}
	b.rtspPortMu.Lock()
	rp := b.rtspPorts[d.Host]
	b.rtspPortMu.Unlock()
	if rp > 0 && rp <= 65535 {
		return rp
	}
	if rp := b.lookupShinobiRTSPPort(ctx, d.Host); rp > 0 && rp <= 65535 {
		return rp
	}
	return 0
}

// resolveDahuaRTSPPort resolves the RTSP port for a Dahua/Imou device from
// device.RTSPPort, cached b.rtspPorts/hostCaps, Shinobi monitor URLs, or
// DVRIP configManager.getConfig("RTSP"), falling back to 554.
func (b *nvrBridge) resolveDahuaRTSPPort(ctx context.Context, d config.Device) int {
	if rp := b.resolveConfiguredRTSPPort(ctx, d); rp > 0 {
		return rp
	}
	if b.s != nil && strings.TrimSpace(d.Host) != "" {
		pctx, cancel := context.WithTimeout(b.s.proxyContextForDevice(ctx, d), 3*time.Second)
		defer cancel()
		dvripPort := b.resolveDahuaDVRIPPort(d)
		opts := b.s.dahuaDialOptions(d, 3*time.Second)
		cl, err := dahua.DialWithOptions(pctx, d.Host, dvripPort, d.Username, d.Password, opts)
		if err != nil && dvripPort != 8888 && errors.Is(err, dahua.ErrDialUnreachable) && pctx.Err() == nil {
			cl, err = dahua.DialWithOptions(pctx, d.Host, 8888, d.Username, d.Password, opts)
			if err == nil && b.hostCaps != nil {
				b.hostCaps.setDahuaDVRIPPort(d.Host, 8888)
			}
		}
		if err == nil {
			rp, rerr := cl.GetRTSPPort()
			_ = cl.Close()
			if rerr == nil && rp > 0 && rp <= 65535 {
				if b.hostCaps != nil {
					b.hostCaps.setRTSPPort(d.Host, rp)
				}
				b.rtspPortMu.Lock()
				if b.rtspPorts == nil {
					b.rtspPorts = make(map[string]int)
				}
				b.rtspPorts[d.Host] = rp
				b.rtspPortMu.Unlock()
				return rp
			}
		}
	}
	return 554
}

func (b *nvrBridge) resolveHikPorts(ctx context.Context, d config.Device) (rtspPort, devManagePort int) {
	explicitRP := 0
	if d.RTSPPort > 0 && d.RTSPPort <= 65535 {
		explicitRP = d.RTSPPort
	}
	if b.hostCaps != nil {
		if rp, dm, ok := b.hostCaps.getPorts(d.Host); ok {
			if explicitRP > 0 {
				rp = explicitRP
			} else if rp <= 0 {
				rp = 554
			}
			return rp, dm
		}
	}
	if d.Port > 0 && d.Port != 8000 && d.Port != 8443 {
		pctx, cancel := context.WithTimeout(ctx, 4*time.Second)
		defer cancel()
		cl := isapi.NewWithDialer(d.Host, d.Port, false, d.Username, d.Password, 4*time.Second, b.s.dialContextForDevice(d, 4*time.Second))
		if rp, dm, err := cl.GetAdminAccessPorts(pctx); err == nil && (rp > 0 || dm > 0) {
			if explicitRP > 0 {
				rp = explicitRP
			} else if rp <= 0 {
				rp = 554
			}
			if b.hostCaps != nil {
				b.hostCaps.setPorts(d.Host, rp, dm)
			}
			b.rtspPortMu.Lock()
			if b.rtspPorts == nil {
				b.rtspPorts = make(map[string]int)
			}
			b.rtspPorts[d.Host] = rp
			b.rtspPortMu.Unlock()
			return rp, dm
		}
	}
	if explicitRP > 0 {
		return explicitRP, 0
	}
	b.rtspPortMu.Lock()
	rp := b.rtspPorts[d.Host]
	b.rtspPortMu.Unlock()
	if rp <= 0 {
		rp = b.lookupShinobiRTSPPort(ctx, d.Host)
	}
	if rp <= 0 {
		rp = 554
	}
	return rp, 0
}

// --- Stream Demuxer Frame Readers ---

const (
	// Post-first-frame per-read idle EOF thresholds for HTTP/pipe streaming
	// frame readers (dahua-cgi loadfile.cgi, isapi-download, dahua-dvrip).
	//
	// Before the first video frame arrives, no idle timer is armed so cold NVR
	// HDD seeks or skipped recycled DHFS clusters cannot trigger premature EOF.
	// Once at least one video frame has been emitted:
	//  - Live-tail clips (end within 2m of now) cap silence at 4s so an NVR that
	//    blocks on an open .dav / ISAPI recording at the write head closes
	//    cleanly as io.EOF instead of stalling up to clipIngestTimeout (4m).
	//  - Historical clips cap mid-stream silence at 12s (generous for hourly
	//    file-boundary seeks while still recovering from hung transfers).
	liveTailIdleWindow = 2 * time.Minute
	liveTailReadIdle   = 4 * time.Second
	historicalReadIdle = 12 * time.Second
)

func postFirstFrameReadIdle(end time.Time) time.Duration {
	if !end.IsZero() && time.Since(end) < liveTailIdleWindow {
		return liveTailReadIdle
	}
	return historicalReadIdle
}

// readChunkWithIdle reads up to len(buf) bytes from rc while honoring ctx
// cancellation and (when readIdle > 0, i.e. after the first video frame has
// been decoded) closing via closeFn after readIdle of silence.
//
// When the idle timer fires before ctx is canceled, closeFn is guaranteed to
// have completed (via its sync.Once) before returning idleEOF == true, ensuring
// the underlying HTTP connection and any semaphores are released cleanly.
func readChunkWithIdle(
	ctx context.Context,
	rc io.Reader,
	buf []byte,
	readIdle time.Duration,
	closeFn func() error,
) (n int, readErr error, idleEOF bool) {
	var readDone atomic.Bool
	var idleTimer *time.Timer
	if readIdle > 0 {
		idleTimer = time.AfterFunc(readIdle, func() {
			if readDone.CompareAndSwap(false, true) {
				_ = closeFn()
			}
		})
	}
	stopCancel := context.AfterFunc(ctx, func() { _ = closeFn() })
	n, readErr = rc.Read(buf)
	stopped := stopCancel()
	if idleTimer != nil {
		if !readDone.CompareAndSwap(false, true) {
			idleEOF = true
		}
		idleTimer.Stop()
	}
	if !stopped && ctx.Err() != nil {
		_ = closeFn()
		return 0, ctx.Err(), false
	}
	if idleEOF {
		_ = closeFn()
		if ctx.Err() != nil {
			return 0, ctx.Err(), false
		}
	}
	return n, readErr, idleEOF
}

// mpegPSFrameReader streams raw Hikvision IMKH + MPEG-PS bytes (from ISAPI
// OpenDownloadTimeRange) directly through hik8000.MPEGPSDemuxer with zero disk
// buffering and stops cleanly once unwrapped video duration exceeds clipDur+2s
// or when the NVR stops producing bytes after the first video frame (open-file
// live tail write head).
type mpegPSFrameReader struct {
	rc            io.ReadCloser
	cancelFn      func()
	demux         *hik8000.MPEGPSDemuxer
	transport     string
	clipDurMs     int64
	readIdle      time.Duration
	headerChecked bool
	headerBuf     []byte
	readBuf       []byte
	pending       []dahua.MediaFrame
	eof           bool
	hasFirstVideo bool
	firstVideoMs  int64
	closeOnce     sync.Once
}

func newMPEGPSFrameReader(rc io.ReadCloser, cancelFn func(), channel1 uint8, end time.Time, clipDurMs int64, transport string) *mpegPSFrameReader {
	return &mpegPSFrameReader{
		rc:        rc,
		cancelFn:  cancelFn,
		demux:     hik8000.NewMPEGPSDemuxer(nil, channel1),
		transport: transport,
		clipDurMs: clipDurMs,
		readIdle:  postFirstFrameReadIdle(end),
		readBuf:   make([]byte, 32*1024),
	}
}

func (r *mpegPSFrameReader) Transport() string { return r.transport }
func (r *mpegPSFrameReader) SpeedX() float64   { return 0 }

func (r *mpegPSFrameReader) Close() error {
	var err error
	r.closeOnce.Do(func() {
		if r.cancelFn != nil {
			r.cancelFn()
		}
		if r.rc != nil {
			err = r.rc.Close()
		}
	})
	return err
}

func (r *mpegPSFrameReader) ReadFrame(ctx context.Context) (dahua.MediaFrame, error) {
	for {
		if len(r.pending) > 0 {
			f := r.pending[0]
			r.pending = r.pending[1:]
			if r.checkDurationStop(f) {
				_ = r.Close()
				r.eof = true
				r.pending = nil
				return dahua.MediaFrame{}, io.EOF
			}
			return f, nil
		}
		if r.eof {
			return dahua.MediaFrame{}, io.EOF
		}
		if err := ctx.Err(); err != nil {
			_ = r.Close()
			return dahua.MediaFrame{}, err
		}

		var idle time.Duration
		if r.hasFirstVideo {
			idle = r.readIdle
		}
		n, readErr, idleEOF := readChunkWithIdle(ctx, r.rc, r.readBuf, idle, r.Close)
		if !idleEOF && ctx.Err() != nil {
			_ = r.Close()
			return dahua.MediaFrame{}, ctx.Err()
		}

		if n > 0 {
			chunk := r.readBuf[:n]
			if !r.headerChecked {
				r.headerBuf = append(r.headerBuf, chunk...)
				if len(r.headerBuf) < 40 && readErr == nil && !idleEOF {
					continue
				}
				r.headerChecked = true
				feed := r.headerBuf
				r.headerBuf = nil
				if len(feed) >= 40 && feed[0] == 'I' && feed[1] == 'M' && feed[2] == 'K' && feed[3] == 'H' {
					if hdr, err := hik8000.ParseIMKHHeader(feed[:40]); err == nil {
						r.demux.ApplyIMKH(hdr)
						feed = feed[40:]
					}
				}
				if len(feed) > 0 {
					frames, derr := r.demux.Feed(feed)
					r.pending = append(r.pending, frames...)
					if derr != nil {
						_ = r.Close()
						return dahua.MediaFrame{}, derr
					}
				}
			} else {
				frames, derr := r.demux.Feed(chunk)
				r.pending = append(r.pending, frames...)
				if derr != nil {
					_ = r.Close()
					return dahua.MediaFrame{}, derr
				}
			}
		}

		if idleEOF {
			log.Printf("bridge hls: %s post-first-frame read idle (%s) -> clean EOF", r.transport, r.readIdle)
			r.eof = true
			_ = r.Close()
			if flushed, ferr := r.demux.Flush(); ferr == nil && len(flushed) > 0 {
				r.pending = append(r.pending, flushed...)
			}
			continue
		}

		if readErr != nil {
			if ctx.Err() != nil {
				_ = r.Close()
				return dahua.MediaFrame{}, ctx.Err()
			}
			r.eof = true
			_ = r.Close()
			if errors.Is(readErr, io.EOF) {
				if flushed, ferr := r.demux.Flush(); ferr == nil && len(flushed) > 0 {
					r.pending = append(r.pending, flushed...)
				}
				continue
			}
			if len(r.pending) > 0 {
				continue
			}
			return dahua.MediaFrame{}, readErr
		}
	}
}

func (r *mpegPSFrameReader) checkDurationStop(f dahua.MediaFrame) bool {
	if f.Kind != dahua.FrameVideo {
		return false
	}
	if !r.hasFirstVideo {
		r.hasFirstVideo = true
		r.firstVideoMs = f.TimestampMs
		return false
	}
	return r.clipDurMs > 0 && f.TimestampMs-r.firstVideoMs >= r.clipDurMs+2000
}

// dhavFrameReader streams raw Dahua DHAV (.dav) bytes from loadfile.cgi or
// DVRIP 0xbb directly through dahua.DHAVDemuxer with zero disk temp files.
type dhavFrameReader struct {
	rc            io.ReadCloser
	cancelFn      func()
	demux         *dahua.DHAVDemuxer
	transport     string
	clipDurMs     int64
	readIdle      time.Duration
	readBuf       []byte
	pending       []dahua.MediaFrame
	eof           bool
	hasFirstVideo bool
	firstVideoMs  int64
	closeOnce     sync.Once
}

func newDHAVFrameReader(rc io.ReadCloser, cancelFn func(), start, end time.Time, clipDurMs int64, transport string) *dhavFrameReader {
	demux := dahua.NewDHAVDemuxer()
	if !start.IsZero() && !end.IsZero() {
		// Drop stale DHFS recycled ring-buffer clusters emitted at hourly .dav
		// boundaries (e.g. 18-day-old overwritten blocks) while tolerating ±12h
		// of NVR/box clock or timezone skew.
		const epochSlackSec = 12 * 3600
		minEp := dahua.WallClockEpochSec(start)
		maxEp := dahua.WallClockEpochSec(end)
		if minEp > epochSlackSec {
			minEp -= epochSlackSec
		} else if minEp > 0 {
			minEp = 1
		}
		if maxEp > 0 {
			maxEp += epochSlackSec
			demux.SetEpochWindow(minEp, maxEp)
		}
	}
	return &dhavFrameReader{
		rc:        rc,
		cancelFn:  cancelFn,
		demux:     demux,
		transport: transport,
		clipDurMs: clipDurMs,
		readIdle:  postFirstFrameReadIdle(end),
		readBuf:   make([]byte, 32*1024),
	}
}

func (r *dhavFrameReader) Transport() string { return r.transport }
func (r *dhavFrameReader) SpeedX() float64   { return 0 }

func (r *dhavFrameReader) Close() error {
	var err error
	r.closeOnce.Do(func() {
		if r.cancelFn != nil {
			r.cancelFn()
		}
		if r.rc != nil {
			err = r.rc.Close()
		}
	})
	return err
}

func (r *dhavFrameReader) ReadFrame(ctx context.Context) (dahua.MediaFrame, error) {
	for {
		if len(r.pending) > 0 {
			f := r.pending[0]
			r.pending = r.pending[1:]
			if f.Kind == dahua.FrameVideo {
				if !r.hasFirstVideo {
					r.hasFirstVideo = true
					r.firstVideoMs = f.TimestampMs
				} else if r.clipDurMs > 0 && f.TimestampMs-r.firstVideoMs >= r.clipDurMs+2000 {
					_ = r.Close()
					r.eof = true
					r.pending = nil
					return dahua.MediaFrame{}, io.EOF
				}
			}
			return f, nil
		}
		if r.eof {
			return dahua.MediaFrame{}, io.EOF
		}
		if err := ctx.Err(); err != nil {
			_ = r.Close()
			return dahua.MediaFrame{}, err
		}

		var idle time.Duration
		if r.hasFirstVideo {
			idle = r.readIdle
		}
		n, readErr, idleEOF := readChunkWithIdle(ctx, r.rc, r.readBuf, idle, r.Close)
		if !idleEOF && ctx.Err() != nil {
			_ = r.Close()
			return dahua.MediaFrame{}, ctx.Err()
		}

		if n > 0 {
			frames, derr := r.demux.Feed(r.readBuf[:n])
			r.pending = append(r.pending, frames...)
			if derr != nil {
				_ = r.Close()
				return dahua.MediaFrame{}, derr
			}
		}
		if idleEOF {
			log.Printf("bridge hls: %s post-first-frame read idle (%s) -> clean EOF", r.transport, r.readIdle)
			r.eof = true
			_ = r.Close()
			continue
		}
		if readErr != nil {
			if ctx.Err() != nil {
				_ = r.Close()
				return dahua.MediaFrame{}, ctx.Err()
			}
			r.eof = true
			_ = r.Close()
			if errors.Is(readErr, io.EOF) || len(r.pending) > 0 {
				continue
			}
			return dahua.MediaFrame{}, readErr
		}
	}
}

// hik8000FrameReader wraps a pure-Go Port 8000/8443/8009 PlaybackSession.
type hik8000FrameReader struct {
	src           hik8000.FrameReader
	closers       []io.Closer
	clipDurMs     int64
	hasFirstVideo bool
	firstVideoMs  int64
	closeOnce     sync.Once
}

func (r *hik8000FrameReader) Transport() string { return "hik8000" }
func (r *hik8000FrameReader) SpeedX() float64   { return 0 }

func (r *hik8000FrameReader) Close() error {
	var firstErr error
	r.closeOnce.Do(func() {
		for _, c := range r.closers {
			if c != nil {
				if err := c.Close(); err != nil && firstErr == nil {
					firstErr = err
				}
			}
		}
	})
	return firstErr
}

func (r *hik8000FrameReader) ReadFrame(ctx context.Context) (dahua.MediaFrame, error) {
	f, err := r.src.ReadFrame(ctx)
	if err != nil {
		if errors.Is(err, io.EOF) || (errors.Is(err, hik8000.ErrPlaybackTruncated) && r.hasFirstVideo) {
			_ = r.Close()
			return dahua.MediaFrame{}, io.EOF
		}
		return dahua.MediaFrame{}, err
	}
	if r.clipDurMs > 0 && f.Kind == dahua.FrameVideo {
		if !r.hasFirstVideo {
			r.hasFirstVideo = true
			r.firstVideoMs = f.TimestampMs
		} else if f.TimestampMs-r.firstVideoMs >= r.clipDurMs+2000 {
			_ = r.Close()
			return dahua.MediaFrame{}, io.EOF
		}
	}
	return f, nil
}

// rtspPlaybackFrameReader wraps livehub.RTSPSource with zero-tail-latency EOF
// (stops cleanly and sends TEARDOWN as soon as unwrapped media duration reaches
// clipDurSec - 0.25, or read idle >= 1.2s after reaching clipDurSec - 4.0).
type rtspPlaybackFrameReader struct {
	src           *livehub.RTSPSource
	clipDurSec    float64
	transport     string
	speedX        float64
	hasFirstVideo bool
	firstVideoMs  int64
	lastVideoMs   int64
	reachedEnd    bool
	closeOnce     sync.Once
}

func newRTSPPlaybackFrameReader(src *livehub.RTSPSource, clipDurSec float64, transport string, speedX float64) *rtspPlaybackFrameReader {
	return &rtspPlaybackFrameReader{
		src:        src,
		clipDurSec: clipDurSec,
		transport:  transport,
		speedX:     speedX,
	}
}

func (r *rtspPlaybackFrameReader) Transport() string { return r.transport }
func (r *rtspPlaybackFrameReader) SpeedX() float64   { return r.speedX }

func (r *rtspPlaybackFrameReader) Close() error {
	var err error
	r.closeOnce.Do(func() {
		if r.src != nil {
			err = r.src.Close()
		}
	})
	return err
}

func (r *rtspPlaybackFrameReader) mediaDurSec() float64 {
	if !r.hasFirstVideo {
		return 0
	}
	return float64(r.lastVideoMs-r.firstVideoMs) / 1000.0
}

func (r *rtspPlaybackFrameReader) ReadFrame(ctx context.Context) (dahua.MediaFrame, error) {
	if r.reachedEnd {
		return dahua.MediaFrame{}, io.EOF
	}
	mediaSec := r.mediaDurSec()
	if r.clipDurSec > 1.0 && r.hasFirstVideo && mediaSec >= r.clipDurSec-0.25 {
		r.reachedEnd = true
		_ = r.Close()
		return dahua.MediaFrame{}, io.EOF
	}

	readCtx := ctx
	var cancel context.CancelFunc
	nearEnd := false
	if r.hasFirstVideo && r.clipDurSec > 0 {
		if (r.clipDurSec > 4.0 && mediaSec >= r.clipDurSec-4.0) ||
			(r.clipDurSec <= 4.0 && mediaSec >= r.clipDurSec*0.75) {
			nearEnd = true
			readCtx, cancel = context.WithTimeout(ctx, 1200*time.Millisecond)
		}
	}
	f, err := r.src.ReadFrame(readCtx)
	if cancel != nil {
		cancel()
	}
	if err != nil {
		if nearEnd && ctx.Err() == nil && errors.Is(err, context.DeadlineExceeded) {
			r.reachedEnd = true
			_ = r.Close()
			return dahua.MediaFrame{}, io.EOF
		}
		if errors.Is(err, io.EOF) {
			r.reachedEnd = true
			_ = r.Close()
			return dahua.MediaFrame{}, io.EOF
		}
		return dahua.MediaFrame{}, err
	}

	if f.Kind == dahua.FrameVideo {
		if !r.hasFirstVideo {
			r.hasFirstVideo = true
			r.firstVideoMs = f.TimestampMs
		}
		r.lastVideoMs = f.TimestampMs
	}
	return f, nil
}

// prefetchedFrameReader drains pre-buffered frames from the cadence safety
// probe before delegating seamlessly to the underlying clipFrameReader.
type prefetchedFrameReader struct {
	buf   []dahua.MediaFrame
	eof   bool
	inner clipFrameReader
}

func (p *prefetchedFrameReader) Transport() string { return p.inner.Transport() }
func (p *prefetchedFrameReader) SpeedX() float64   { return p.inner.SpeedX() }
func (p *prefetchedFrameReader) Close() error      { return p.inner.Close() }

func (p *prefetchedFrameReader) ReadFrame(ctx context.Context) (dahua.MediaFrame, error) {
	if len(p.buf) > 0 {
		f := p.buf[0]
		p.buf = p.buf[1:]
		return f, nil
	}
	if p.eof {
		return dahua.MediaFrame{}, io.EOF
	}
	return p.inner.ReadFrame(ctx)
}

// --- Adaptive-Scale Hikvision RTSP Playback with P-Frame Cadence Safety Check ---

var defaultHikScaleLadder = []float64{16.0, 8.0, 4.0, 2.0, 1.0}

func buildHikScaleLadder(maxScale float64) []float64 {
	if maxScale <= 0 {
		return append([]float64(nil), defaultHikScaleLadder...)
	}
	out := make([]float64, 0, len(defaultHikScaleLadder))
	for _, sc := range defaultHikScaleLadder {
		if sc <= maxScale+0.01 {
			out = append(out, sc)
		}
	}
	if len(out) == 0 {
		return []float64{1.0}
	}
	return out
}

func (b *nvrBridge) openHikAdaptiveRTSP(ctx context.Context, d config.Device, rtspURL string, clipDurSec float64) (clipFrameReader, error) {
	maxScale := 0.0
	if b.hostCaps != nil {
		maxScale = b.hostCaps.maxLosslessScale(d.Host)
	}
	dialFn := b.s.dialContextForDevice(d, 8*time.Second)

	for attempt := 0; attempt < 3; attempt++ {
		ladder := buildHikScaleLadder(maxScale)
		src, err := livehub.NewRTSPSource(ctx, rtspURL, livehub.RTSPOptions{
			DialTimeout:       8 * time.Second,
			HandshakeTimeout:  10 * time.Second,
			ReadTimeout:       12 * time.Second,
			AudioAACOnly:      true,
			PlayScaleLadder:   ladder,
			PlayRateControlNo: true,
			DialContext:       dialFn,
		})
		if err != nil {
			return nil, err
		}

		negScale := src.NegotiatedScale()
		usedRC := src.UsedRateControlNo()
		if src.ScaleRejectedPermanent() && b.hostCaps != nil {
			if negScale < ladder[0] {
				b.hostCaps.setMaxLosslessScale(d.Host, negScale)
			}
		}

		transportName := fmt.Sprintf("rtsp-%.0fx", negScale)
		speed := negScale
		if usedRC {
			transportName = "rtsp-fast"
			speed = 8.0
		}
		reader := newRTSPPlaybackFrameReader(src, clipDurSec, transportName, speed)

		// At 1.0x normal speed, no trick-play P-frame dropping is possible.
		if negScale <= 1.01 && !usedRC {
			return reader, nil
		}

		// P-frame Cadence Safety Check (first 2-3 GOPs):
		// On lossless NVRs (like DS-7616NXI-K1 at 16x), the first 5 P-frames
		// arrive within ~15-30ms of IDR #0, immediately approving the stream
		// with zero added latency. On older firmware that enters I-frame-only
		// trick play (>=3 consecutive IDRs with 0 P-frames or effective FPS < 5),
		// record lower maxLosslessRTSPScale and cleanly restart at 2.0 -> 1.0!
		probeBuf, hitEOF, trickPlay, _, probeErr := probeRTSPCadence(ctx, reader, false)
		if probeErr != nil {
			_ = reader.Close()
			return nil, probeErr
		}
		if !trickPlay {
			return &prefetchedFrameReader{buf: probeBuf, eof: hitEOF, inner: reader}, nil
		}

		_ = reader.Close()
		nextCap := 1.0
		if negScale > 2.01 {
			nextCap = 2.0
		}
		maxScale = nextCap
		if b.hostCaps != nil {
			b.hostCaps.setMaxLosslessScale(d.Host, nextCap)
		}
	}
	return nil, fmt.Errorf("bridge hls: hikvision adaptive RTSP exhausted cadence retries")
}

func probeRTSPCadence(ctx context.Context, r *rtspPlaybackFrameReader, checkSpeed bool) (buf []dahua.MediaFrame, hitEOF bool, trickPlay bool, slowIgnored bool, err error) {
	const (
		approvePFrames    = 3
		maxProbeFrames    = 180
		maxTrickPlayIDRs  = 3
		minHealthyFPS     = 5.0
		maxKeyOnlyDeltaMs = 1500
		speedMinMediaSec  = 0.90
		speedMinWallSec   = 0.75
		speedMinRatio     = 1.45
	)
	probeCtx, probeCancel := context.WithTimeout(ctx, 8*time.Second)
	defer probeCancel()

	var (
		idrsSeen          int
		pFramesTotal      int
		pFramesInCurGOP   int
		consecKeyOnlyGOPs int
		videoFrames       int
		hasFirstVideo     bool
		firstVideoMs      int64
		firstVideoWall    time.Time
		lastVideoMs       int64
		hasPrevKey        bool
		prevKeyMs         int64
	)

	for len(buf) < maxProbeFrames {
		f, rerr := r.ReadFrame(probeCtx)
		if rerr != nil {
			if errors.Is(rerr, io.EOF) {
				if videoFrames == 0 {
					return nil, true, false, false, fmt.Errorf("rtsp playback ended with 0 video frames")
				}
				return buf, true, false, false, nil
			}
			return nil, false, false, false, rerr
		}
		buf = append(buf, f)

		if f.Kind != dahua.FrameVideo {
			continue
		}
		videoFrames++
		if !hasFirstVideo {
			hasFirstVideo = true
			firstVideoMs = f.TimestampMs
			firstVideoWall = time.Now()
		}
		lastVideoMs = f.TimestampMs
		elapsedSec := float64(lastVideoMs-firstVideoMs) / 1000.0

		if f.IsKeyframe {
			if hasPrevKey {
				keyDeltaMs := f.TimestampMs - prevKeyMs
				if pFramesInCurGOP == 0 {
					// Two consecutive keyframes separated by >= 1.5s with ZERO
					// P-frames in between is unambiguously I-frame-only trick play
					// (e.g. Imou IPC-SD sending 1 IDR every 5-6s under Rate-Control: no).
					if keyDeltaMs >= maxKeyOnlyDeltaMs {
						return nil, false, true, false, nil
					}
					consecKeyOnlyGOPs++
				} else {
					consecKeyOnlyGOPs = 0
				}
			}
			hasPrevKey = true
			prevKeyMs = f.TimestampMs
			idrsSeen++
			pFramesInCurGOP = 0

			if consecKeyOnlyGOPs >= maxTrickPlayIDRs-1 && idrsSeen >= maxTrickPlayIDRs {
				// 3+ consecutive IDRs with 0 P-frames between them: check FPS to
				// avoid false positives on true all-I-frame cameras (>=5 fps).
				if elapsedSec <= 0 || float64(videoFrames)/elapsedSec < minHealthyFPS {
					return nil, false, true, false, nil
				}
			}
			if idrsSeen >= maxTrickPlayIDRs && elapsedSec >= 2.0 {
				if float64(videoFrames)/elapsedSec < minHealthyFPS {
					return nil, false, true, false, nil
				}
				if !checkSpeed {
					return buf, false, false, false, nil
				}
			}
		} else {
			pFramesTotal++
			pFramesInCurGOP++
			if pFramesTotal >= approvePFrames {
				healthyFPS := elapsedSec < 0.5 || float64(videoFrames)/elapsedSec >= minHealthyFPS
				if !checkSpeed {
					if healthyFPS {
						return buf, false, false, false, nil
					}
				} else if healthyFPS {
					wallSec := time.Since(firstVideoWall).Seconds()
					if elapsedSec >= speedMinMediaSec {
						if wallSec < 0.05 || elapsedSec/wallSec >= speedMinRatio {
							return buf, false, false, false, nil
						}
						return buf, false, false, true, nil
					}
					if wallSec >= speedMinWallSec {
						if elapsedSec/wallSec < speedMinRatio {
							return buf, false, false, true, nil
						}
					}
				}
			}
		}
	}
	if checkSpeed && hasFirstVideo {
		elapsedSec := float64(lastVideoMs-firstVideoMs) / 1000.0
		wallSec := time.Since(firstVideoWall).Seconds()
		if wallSec >= speedMinWallSec && elapsedSec/wallSec < speedMinRatio {
			return buf, false, false, true, nil
		}
	}
	return buf, false, false, false, nil
}

// --- Vendor Ingest Lane Builder ---

func isHikHTTPTransportUnreachable(ctx context.Context, err error) bool {
	if err == nil || (ctx != nil && ctx.Err() != nil) {
		return false
	}
	if errors.Is(err, isapi.ErrUnauthorized) {
		return false
	}
	var he *isapi.HTTPStatusError
	if errors.As(err, &he) {
		return false
	}
	if errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.EHOSTUNREACH) || errors.Is(err, syscall.ENETUNREACH) {
		return true
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return true
	}
	return false
}

const dahuaCGILiveTailWindow = 90 * time.Second

func isLiveTailClipEnd(end time.Time, window time.Duration) bool {
	return !end.IsZero() && time.Since(end) < window
}

// isDahuaCGIStrictPermanentFail reports errors that prove HTTP CGI is
// unavailable/unsupported on a host regardless of whether the requested clip
// touches an open live-tail .dav file (closed/unreachable port, auth rejection,
// or unsupported HTTP method/endpoint).
func isDahuaCGIStrictPermanentFail(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.EHOSTUNREACH) || errors.Is(err, syscall.ENETUNREACH) {
		return true
	}
	s := err.Error()
	for _, code := range []string{"HTTP 401", "HTTP 403", "HTTP 405", "HTTP 501"} {
		if strings.Contains(s, code) {
			return true
		}
	}
	return false
}

func isDahuaCGIPermanentFail(err error) bool {
	if err == nil {
		return false
	}
	if isDahuaCGIStrictPermanentFail(err) {
		return true
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return true
	}
	s := err.Error()
	for _, code := range []string{"HTTP 400", "HTTP 404"} {
		if strings.Contains(s, code) {
			return true
		}
	}
	return false
}

// shouldMarkDahuaCGIFailed decides whether a dahua-cgi open error should
// blacklist the entire host for hostCapsTTL (30m). For live-tail clips
// (time.Since(end) < 90s), transient HTTP 400/404 and net.Error/header timeouts
// commonly occur while an NVR is still writing the active .dav file and MUST
// NOT blacklist the whole NVR — fall through to dahua-dvrip for that clip only.
func shouldMarkDahuaCGIFailed(err error, end time.Time) bool {
	if err == nil {
		return false
	}
	if isLiveTailClipEnd(end, dahuaCGILiveTailWindow) {
		return isDahuaCGIStrictPermanentFail(err)
	}
	return isDahuaCGIPermanentFail(err)
}

func shouldCacheDahuaDVRIPFailure(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) {
		return false
	}
	if strings.Contains(strings.ToLower(err.Error()), "no recording in range") {
		return false
	}
	return true
}

func (b *nvrBridge) openHikISAPIDownloadLane(ctx context.Context, d config.Device, hikCh int, start, end time.Time, clipDurMs int64, dialTimeout time.Duration, markClosedAsHik8000 bool) (clipFrameReader, error) {
	httpPort := d.Port
	if httpPort <= 0 {
		httpPort = 80
	}
	cl := isapi.NewWithDialer(d.Host, httpPort, false, d.Username, d.Password, dialTimeout, b.s.dialContextForDevice(d, dialTimeout))
	reqCtx, reqCancel := context.WithCancel(ctx)
	rc, err := cl.OpenDownloadTimeRange(reqCtx, d.Host, httpPort, hikCh*100+1, start, end)
	if err != nil {
		reqCancel()
		var he *isapi.HTTPStatusError
		if errors.As(err, &he) {
			switch he.StatusCode {
			case 400, 403, 404, 405, 501:
				if b.hostCaps != nil {
					b.hostCaps.markISAPITimeRangeFailed(d.Host)
				}
			}
		} else if markClosedAsHik8000 && b.hostCaps != nil && isHikHTTPTransportUnreachable(ctx, err) {
			b.hostCaps.markPreferHik8000(d.Host)
		}
		return nil, err
	}
	return newMPEGPSFrameReader(rc, reqCancel, uint8(hikCh), end, clipDurMs, "isapi-download"), nil
}

func (b *nvrBridge) openDahuaCGILane(ctx context.Context, d config.Device, channel int, start, end time.Time, clipDurMs int64, isCamSD bool) (clipFrameReader, error) {
	dialTimeout, headerTimeout := 5*time.Second, 8*time.Second
	if isCamSD {
		// Imou / Dahua standalone IPCs frequently accept TCP SYN/ACK on :80 then
		// blackhole GET requests; cap both dial and header waits to 3s and cache
		// failures for 30m so subsequent clips pay 0ms.
		dialTimeout, headerTimeout = 3*time.Second, 3*time.Second
	}
	reqCtx, reqCancel := context.WithCancel(b.s.proxyContextForDevice(ctx, d))
	rc, err := dahua.OpenDavCGIWithTimeouts(reqCtx, d.Host, d.Port, d.Username, d.Password, channel, start, end, dialTimeout, headerTimeout)
	if err != nil {
		reqCancel()
		if b.hostCaps != nil && ctx.Err() == nil {
			if shouldMarkDahuaCGIFailed(err, end) {
				b.hostCaps.markDahuaCGIFailed(d.Host)
			} else if isLiveTailClipEnd(end, dahuaCGILiveTailWindow) && isDahuaCGIPermanentFail(err) {
				log.Printf("bridge hls: dahua-cgi live-tail transient failure on %s ch=%d (end=%s): %v — skipping 30m host blacklist, falling through", d.Host, channel, end.Format("15:04:05"), err)
			}
		}
		return nil, err
	}
	return newDHAVFrameReader(rc, reqCancel, start, end, clipDurMs, "dahua-cgi"), nil
}

func (b *nvrBridge) buildIngestLanes(tgt resolvedBridgeTarget, start, end time.Time) []ingestLane {
	d := tgt.Source
	durSec := end.Sub(start).Seconds()
	clipDurMs := end.Sub(start).Milliseconds()
	if clipDurMs <= 0 {
		clipDurMs = 1000
	}

	if b.hlsIngestOverride != nil {
		return []ingestLane{{
			name: "test-override",
			open: func(ctx context.Context) (clipFrameReader, error) {
				return b.hlsIngestOverride(ctx, tgt, start, end)
			},
		}}
	}

	switch d.Vendor {
	case config.VendorHikvision:
		hikCh := tgt.Channel + 1
		var lanes []ingestLane

		// Explicit Port 8000/8443 devices (e.g. EZVIZ CS-H6c): go directly to pure-Go
		// Binary SDK (GetFileByTime, ~8x) without touching closed port 80 or broken RTSP.
		if d.Port == hik8000.DefaultPort || d.Port == hik8000.DefaultTLSPort {
			return []ingestLane{{
				name: "hik8000",
				open: func(ctx context.Context) (clipFrameReader, error) {
					return b.openHik8000CameraLane(ctx, tgt, start, end, clipDurMs)
				},
			}}
		}

		// Standalone [Cam-SD] Hikvision/EZVIZ configured with HTTP port (e.g. :80):
		//  - If hostCaps already learned HTTP port is closed/unreachable, jump straight
		//    to Port 8000 SDK (0ms hang on closed port 80!).
		//  - Otherwise try fast-dial ISAPI download (3s connect cap), then direct Port 8000
		//    SDK (protects Shinobi live RTSP on single-slot Cam-SD), then adaptive RTSP.
		if tgt.IsCamSD {
			preferSDK := b.hostCaps != nil && b.hostCaps.isPreferHik8000(d.Host)
			if !preferSDK && (b.hostCaps == nil || !b.hostCaps.isISAPITimeRangeFailed(d.Host)) {
				lanes = append(lanes, ingestLane{
					name: "isapi-download",
					open: func(ctx context.Context) (clipFrameReader, error) {
						return b.openHikISAPIDownloadLane(ctx, d, hikCh, start, end, clipDurMs, 3*time.Second, true)
					},
				})
			}
			lanes = append(lanes, ingestLane{
				name: "hik8000",
				open: func(ctx context.Context) (clipFrameReader, error) {
					sdkTgt := tgt
					sdkTgt.Source.Port = hik8000.DefaultPort
					return b.openHik8000CameraLane(ctx, sdkTgt, start, end, clipDurMs)
				},
			})
			lanes = append(lanes, ingestLane{
				name: "hik-rtsp",
				open: func(ctx context.Context) (clipFrameReader, error) {
					rtspPort, _ := b.resolveHikPorts(ctx, d)
					u := buildHikRTSPURL(d.Host, rtspPort, d.Username, d.Password, hikCh, start, end)
					return b.openHikAdaptiveRTSP(ctx, d, u, durSec)
				},
			})
			return lanes
		}

		// Hikvision NVR over HTTP:
		// Lane A: Streaming ISAPI DownloadTimeRange (skipped if cached HTTP 400 failed)
		if b.hostCaps == nil || !b.hostCaps.isISAPITimeRangeFailed(d.Host) {
			lanes = append(lanes, ingestLane{
				name: "isapi-download",
				open: func(ctx context.Context) (clipFrameReader, error) {
					return b.openHikISAPIDownloadLane(ctx, d, hikCh, start, end, clipDurMs, 15*time.Second, false)
				},
			})
		}

		// Lane B: Pure-Go Adaptive-Scale RTSP Playback (Primary for DS-7616NXI-K1!)
		lanes = append(lanes, ingestLane{
			name: "hik-rtsp",
			open: func(ctx context.Context) (clipFrameReader, error) {
				rtspPort, _ := b.resolveHikPorts(ctx, d)
				u := buildHikRTSPURL(d.Host, rtspPort, d.Username, d.Password, hikCh, start, end)
				return b.openHikAdaptiveRTSP(ctx, d, u, durSec)
			},
		})

		// Lane C: Pure-Go Binary SDK (auto-discovered DEV_MANAGE port e.g. 8009, or 8000)
		lanes = append(lanes, ingestLane{
			name: "hik8000-sdk",
			open: func(ctx context.Context) (clipFrameReader, error) {
				_, devPort := b.resolveHikPorts(ctx, d)
				if devPort <= 0 {
					devPort = hik8000.DefaultPort
				}
				return b.openHik8000DirectLane(ctx, d, devPort, tgt.Channel, start, end, clipDurMs)
			},
		})
		return lanes

	case config.VendorDahua:
		var lanes []ingestLane
		if !tgt.IsCamSD {
			if b.hostCaps == nil || !b.hostCaps.isDahuaCGIFailed(d.Host) {
				lanes = append(lanes, ingestLane{
					name: "dahua-cgi",
					open: func(ctx context.Context) (clipFrameReader, error) {
						return b.openDahuaCGILane(ctx, d, tgt.Channel, start, end, clipDurMs, false)
					},
				})
			}
			if b.hostCaps == nil || !b.hostCaps.isDahuaDVRIPFailed(d.Host) {
				lanes = append(lanes, ingestLane{
					name: "dahua-dvrip",
					open: func(ctx context.Context) (clipFrameReader, error) {
						return b.openDahuaDVRIPLane(ctx, d, tgt.Channel, start, end, clipDurMs, 6*time.Second, true)
					},
				})
			}
		}
		// Standalone Dahua/Imou [Cam-SD]: go straight to cadence-checked RTSP
		// (Rate-Control: no -> Scale 8x/4x/2x -> plain 1x) because DVRIP 0xbb on
		// Imou/Dahua IPC-SD frequently drops/truncates mid-clip or burns 5s timing
		// out; fall back to fast-timeout dahua-cgi (3s cap) only if RTSP fails.
		lanes = append(lanes, ingestLane{
			name: "dahua-rtsp",
			open: func(ctx context.Context) (clipFrameReader, error) {
				return b.openChainedDahuaRTSPLane(ctx, d, tgt.Channel, start, end, durSec, tgt.IsCamSD)
			},
		})
		if tgt.IsCamSD && (b.hostCaps == nil || !b.hostCaps.isDahuaCGIFailed(d.Host)) {
			lanes = append(lanes, ingestLane{
				name: "dahua-cgi",
				open: func(ctx context.Context) (clipFrameReader, error) {
					return b.openDahuaCGILane(ctx, d, tgt.Channel, start, end, clipDurMs, true)
				},
			})
		}
		return lanes

	case config.VendorXiongmai:
		return []ingestLane{{
			name: "xiongmai-stream",
			open: func(ctx context.Context) (clipFrameReader, error) {
				return b.openXiongmaiFrameLane(ctx, d, tgt.Channel, start, end, clipDurMs)
			},
		}}

	case config.VendorTiandy:
		return []ingestLane{{
			name: "tiandy-rtsp",
			open: func(ctx context.Context) (clipFrameReader, error) {
				rtspPort := b.resolveConfiguredRTSPPort(ctx, d)
				u := buildTiandyRTSPPlaybackURL(d.Host, rtspPort, d.Username, d.Password, tgt.Channel, start, end)
				return b.openPlainRTSPLane(ctx, d, u, durSec)
			},
		}}

	case config.VendorRaysharp:
		return []ingestLane{{
			name: "raysharp-rtsp",
			open: func(ctx context.Context) (clipFrameReader, error) {
				rtspPort := b.resolveConfiguredRTSPPort(ctx, d)
				u := buildRaysharpRTSPPlaybackURL(d.Host, rtspPort, d.Username, d.Password, tgt.Channel, start, end)
				return b.openPlainRTSPLane(ctx, d, u, durSec)
			},
		}}

	case config.VendorTVT:
		return []ingestLane{{
			name: "tvt-rtsp",
			open: func(ctx context.Context) (clipFrameReader, error) {
				loc := b.resolveTVTTimezone(ctx, d)
				rtspPort := b.resolveConfiguredRTSPPort(ctx, d)
				if rtspPort <= 0 {
					rtspPort = tvt.DefaultRTSPPort
				}
				u := tvt.BuildRTSPPlaybackURL(d.Host, rtspPort, d.Username, d.Password, tgt.Channel, start, end, loc)
				return b.openPlainRTSPLane(ctx, d, u, durSec)
			},
		}}

	case config.VendorUniview:
		return []ingestLane{{
			name: "uniview-rtsp",
			open: func(ctx context.Context) (clipFrameReader, error) {
				rtspPort := b.resolveConfiguredRTSPPort(ctx, d)
				if rtspPort <= 0 {
					rtspPort = uniview.DefaultRTSPPort
				}
				lapiCh := tgt.Channel
				if d.IsNVR || d.NVRChannel > 0 || tgt.Channel > 0 {
					lapiCh = tgt.Channel + 1
				}
				u := uniview.BuildRTSPPlaybackURL(d.Host, rtspPort, d.Username, d.Password, lapiCh, start, end)
				return b.openPlainRTSPLane(ctx, d, u, durSec)
			},
		}}

	case config.VendorTPLink:
		return []ingestLane{{
			name: "tplink-rtsp",
			open: func(ctx context.Context) (clipFrameReader, error) {
				rtspPort := b.resolveConfiguredRTSPPort(ctx, d)
				if rtspPort <= 0 {
					rtspPort = tplink.DefaultRTSPPort
				}
				u := tplink.BuildRTSPPlaybackURL(d.Host, rtspPort, d.Username, d.Password, tgt.Channel, 0, start, end)
				return b.openPlainRTSPLane(ctx, d, u, durSec)
			},
		}}

	case config.VendorONVIF:
		return []ingestLane{{
			name: "onvif-rtsp",
			open: func(ctx context.Context) (clipFrameReader, error) {
				port := d.Port
				if port <= 0 {
					port = onvif.DefaultPort
				}
				cl := onvif.New(d.Host, port, d.Username, d.Password, 15*time.Second)
				if d.RTSPPort > 0 && d.RTSPPort <= 65535 {
					cl.SetRTSPPort(d.RTSPPort)
				}
				if b.s != nil {
					cl.SetDialContext(b.s.dialContextForDevice(d, 15*time.Second))
				}
				defer cl.Close()
				u, err := cl.GetAuthenticatedReplayUri(ctx, tgt.Channel)
				if err != nil {
					return nil, err
				}
				return b.openPlainRTSPLane(ctx, d, u, durSec)
			},
		}}

	default:
		return nil
	}
}

func buildTiandyRTSPPlaybackURL(host string, rtspPort int, user, pass string, channel0Based int, start, end time.Time) string {
	if rtspPort <= 0 || rtspPort > 65535 {
		rtspPort = 554
	}
	const f = "2006_01_02_15_04_05"
	u := url.URL{
		Scheme: "rtsp",
		User:   url.UserPassword(user, pass),
		Host:   net.JoinHostPort(host, strconv.Itoa(rtspPort)),
		Path:   "/cam/playback",
	}
	u.RawQuery = fmt.Sprintf("channel=%d&starttime=%s&endtime=%s", channel0Based+1, start.Format(f), end.Format(f))
	return u.String()
}

func (b *nvrBridge) openPlainRTSPLane(ctx context.Context, d config.Device, rtspURL string, durSec float64) (clipFrameReader, error) {
	src, err := livehub.NewRTSPSource(ctx, rtspURL, livehub.RTSPOptions{
		DialTimeout:      8 * time.Second,
		HandshakeTimeout: 10 * time.Second,
		ReadTimeout:      12 * time.Second,
		AudioAACOnly:     true,
		DialContext:      b.s.dialContextForDevice(d, 8*time.Second),
	})
	if err != nil {
		return nil, err
	}
	return newRTSPPlaybackFrameReader(src, durSec, "rtsp-1x", 1.0), nil
}

// chainedDahuaRTSPReader wraps Dahua/Imou RTSP playback (Rate-Control: no) and
// transparently opens continuation sessions whenever a camera terminates early
// at an onboard SD-card segment seam (e.g., 1-3 min Imou/Dahua .dav files) or
// hits Dahua's ~30-60s fast-session drop timeout, stitching continuous monotonic
// TimestampMs across boundaries.
type chainedDahuaRTSPReader struct {
	openSeg          func(ctx context.Context, segStart, segEnd time.Time) (*rtspPlaybackFrameReader, error)
	clipStart        time.Time
	clipEnd          time.Time
	lastSegStart     time.Time
	clipDurSec       float64
	mu               sync.Mutex
	cur              *rtspPlaybackFrameReader
	prefetched       []dahua.MediaFrame
	prefetchedEOF    bool
	transport        string
	speedX           float64
	segCount         int
	hasFirstVideo    bool
	lastVideoMs      int64
	frameStepMs      int64
	segHasFirstVideo bool
	segFirstVideoMs  int64
	segBaseOffsetMs  int64
	reachedEnd       bool
	closeOnce        sync.Once
}

const maxDahuaRTSPContinuations = 8

func newChainedDahuaRTSPReader(
	first *rtspPlaybackFrameReader,
	clipStart, clipEnd time.Time,
	clipDurSec float64,
	openSeg func(ctx context.Context, segStart, segEnd time.Time) (*rtspPlaybackFrameReader, error),
) *chainedDahuaRTSPReader {
	return newChainedDahuaRTSPReaderWithPrefetch(first, nil, false, clipStart, clipEnd, clipDurSec, openSeg)
}

func newChainedDahuaRTSPReaderWithPrefetch(
	first *rtspPlaybackFrameReader,
	prefetched []dahua.MediaFrame,
	prefetchedEOF bool,
	clipStart, clipEnd time.Time,
	clipDurSec float64,
	openSeg func(ctx context.Context, segStart, segEnd time.Time) (*rtspPlaybackFrameReader, error),
) *chainedDahuaRTSPReader {
	return &chainedDahuaRTSPReader{
		openSeg:       openSeg,
		clipStart:     clipStart,
		clipEnd:       clipEnd,
		lastSegStart:  clipStart,
		clipDurSec:    clipDurSec,
		cur:           first,
		prefetched:    prefetched,
		prefetchedEOF: prefetchedEOF,
		transport:     first.Transport(),
		speedX:        first.SpeedX(),
		frameStepMs:   40,
		segCount:      1,
	}
}

func (r *chainedDahuaRTSPReader) Transport() string { return r.transport }
func (r *chainedDahuaRTSPReader) SpeedX() float64   { return r.speedX }

func (r *chainedDahuaRTSPReader) Close() error {
	var err error
	r.closeOnce.Do(func() {
		r.mu.Lock()
		cur := r.cur
		r.cur = nil
		r.mu.Unlock()
		if cur != nil {
			err = cur.Close()
		}
	})
	return err
}

func (r *chainedDahuaRTSPReader) ReadFrame(ctx context.Context) (dahua.MediaFrame, error) {
	for {
		r.mu.Lock()
		cur := r.cur
		r.mu.Unlock()
		if r.reachedEnd || (cur == nil && len(r.prefetched) == 0 && !r.prefetchedEOF) {
			return dahua.MediaFrame{}, io.EOF
		}

		var (
			f   dahua.MediaFrame
			err error
		)
		if len(r.prefetched) > 0 {
			f = r.prefetched[0]
			r.prefetched = r.prefetched[1:]
		} else if r.prefetchedEOF {
			r.prefetchedEOF = false
			err = io.EOF
		} else {
			f, err = cur.ReadFrame(ctx)
		}
		if err == nil {
			if f.Kind == dahua.FrameVideo {
				if !r.segHasFirstVideo {
					r.segHasFirstVideo = true
					r.segFirstVideoMs = f.TimestampMs
				}
				relMs := f.TimestampMs - r.segFirstVideoMs
				if relMs < 0 {
					relMs = 0
				}
				outMs := r.segBaseOffsetMs + relMs
				if r.hasFirstVideo {
					step := r.frameStepMs
					if step < 33 || step > 100 {
						step = 40
					}
					delta := outMs - r.lastVideoMs
					if delta < step/2 {
						// Burst/duplicate RTP timestamp: advance by observed frameStepMs
						// instead of +1ms so fMP4/MP4 never emits 1ms micro-durations.
						outMs = r.lastVideoMs + step
					} else if delta >= 20 && delta <= 200 {
						obs := delta
						if obs < 33 {
							obs = 33
						} else if obs > 100 {
							obs = 100
						}
						r.frameStepMs = obs
					}
				}
				r.hasFirstVideo = true
				r.lastVideoMs = outMs
				f.TimestampMs = outMs
				if r.clipDurSec > 1.0 && float64(outMs)/1000.0 >= r.clipDurSec-0.25 {
					r.reachedEnd = true
					if cur != nil {
						_ = cur.Close()
					}
				}
			} else if r.segHasFirstVideo {
				relMs := f.TimestampMs - r.segFirstVideoMs
				if relMs < 0 {
					relMs = 0
				}
				f.TimestampMs = r.segBaseOffsetMs + relMs
			} else {
				f.TimestampMs = r.segBaseOffsetMs
			}
			return f, nil
		}

		if ctx.Err() != nil {
			if cur != nil {
				_ = cur.Close()
			}
			return dahua.MediaFrame{}, ctx.Err()
		}

		emittedSec := float64(r.lastVideoMs) / 1000.0
		canContinue := r.hasFirstVideo && r.segHasFirstVideo && r.segCount < maxDahuaRTSPContinuations &&
			r.clipDurSec > 2.0 && emittedSec < r.clipDurSec-1.0
		if cur != nil {
			_ = cur.Close()
		}
		r.mu.Lock()
		if r.cur == cur {
			r.cur = nil
		}
		r.mu.Unlock()

		if !canContinue {
			if r.hasFirstVideo {
				r.reachedEnd = true
				return dahua.MediaFrame{}, io.EOF
			}
			return dahua.MediaFrame{}, err
		}

		nextStart := r.clipStart.Add(time.Duration(r.lastVideoMs) * time.Millisecond).Truncate(time.Second)
		if !nextStart.After(r.lastSegStart) {
			nextStart = r.lastSegStart.Add(time.Second)
		}
		if !nextStart.Before(r.clipEnd.Add(-1000 * time.Millisecond)) {
			r.reachedEnd = true
			return dahua.MediaFrame{}, io.EOF
		}

		nextCur, oerr := r.openSeg(ctx, nextStart, r.clipEnd)
		if oerr != nil {
			// Already emitted valid video frames: finish cleanly with buffered portion.
			r.reachedEnd = true
			return dahua.MediaFrame{}, io.EOF
		}
		r.segCount++
		r.lastSegStart = nextStart
		r.mu.Lock()
		r.cur = nextCur
		r.mu.Unlock()
		step := r.frameStepMs
		if step < 33 || step > 100 {
			step = 40
		}
		r.segBaseOffsetMs = r.lastVideoMs + step
		r.segHasFirstVideo = false
		r.segFirstVideoMs = 0
	}
}

func (b *nvrBridge) openChainedDahuaRTSPLane(ctx context.Context, d config.Device, channel int, start, end time.Time, durSec float64, isCamSD bool) (clipFrameReader, error) {
	rtspPort := b.resolveDahuaRTSPPort(ctx, d)
	urlForSeg := func(segStart, segEnd time.Time) string {
		return buildDahuaRTSPURL(d.Host, rtspPort, d.Username, d.Password, channel, segStart, segEnd)
	}
	r, err := b.openChainedDahuaRTSPWithURL(ctx, d, urlForSeg, start, end, durSec, isCamSD)
	if err != nil && errors.Is(err, syscall.ECONNREFUSED) && d.RTSPPort <= 0 {
		b.invalidateRTSPPort(d.Host)
	}
	return r, err
}

func (b *nvrBridge) openChainedDahuaRTSPWithURL(
	ctx context.Context,
	d config.Device,
	urlForSeg func(segStart, segEnd time.Time) string,
	start, end time.Time,
	durSec float64,
	isCamSD bool,
) (clipFrameReader, error) {
	dialFn := b.s.dialContextForDevice(d, 8*time.Second)

	openMode := func(sctx context.Context, segStart, segEnd time.Time, m dahuaRTSPMode, allowPlainFallback bool) (*rtspPlaybackFrameReader, dahuaRTSPMode, error) {
		opts := livehub.RTSPOptions{
			DialTimeout:         8 * time.Second,
			HandshakeTimeout:    10 * time.Second,
			ReadTimeout:         12 * time.Second,
			AudioAACOnly:        true,
			PlayNoPlainFallback: !allowPlainFallback,
			DialContext:         dialFn,
		}
		switch m.kind {
		case "scale":
			opts.PlayScaleLadder = []float64{m.value}
		case "speed":
			opts.PlaySpeed = m.value
		case "rc":
			opts.PlayRateControlNo = true
		}
		src, err := livehub.NewRTSPSource(sctx, urlForSeg(segStart, segEnd), opts)
		if err != nil {
			return nil, dahuaRTSPMode{}, err
		}
		eff := dahuaRTSPMode{kind: "plain"}
		tr := "rtsp-1x"
		sp := 1.0
		if src.UsedRateControlNo() {
			eff = dahuaRTSPMode{kind: "rc"}
			tr = "rtsp-fast"
			sp = 7.0
		} else if ns := src.NegotiatedSpeed(); ns > 1.01 {
			eff = dahuaRTSPMode{kind: "speed", value: ns}
			tr = fmt.Sprintf("rtsp-speed-%.0fx", ns)
			sp = ns
		} else if ns := src.NegotiatedScale(); ns > 1.01 {
			eff = dahuaRTSPMode{kind: "scale", value: ns}
			tr = fmt.Sprintf("rtsp-%.0fx", ns)
			sp = ns
		}
		segDur := segEnd.Sub(segStart).Seconds()
		if segDur <= 0 {
			segDur = 1.0
		}
		return newRTSPPlaybackFrameReader(src, segDur, tr, sp), eff, nil
	}

	makeContOpener := func(m dahuaRTSPMode) func(context.Context, time.Time, time.Time) (*rtspPlaybackFrameReader, error) {
		return func(sctx context.Context, segStart, segEnd time.Time) (*rtspPlaybackFrameReader, error) {
			r, _, err := openMode(sctx, segStart, segEnd, m, true)
			return r, err
		}
	}

	// Fast-path: reuse cached per-host winning Dahua/Imou RTSP mode (30m TTL)
	// with 0ms wasted probing on clip #2..N!
	if b.hostCaps != nil {
		if cached, ok := b.hostCaps.getDahuaRTSPMode(d.Host); ok {
			r, eff, err := openMode(ctx, start, end, cached, true)
			if err == nil {
				return newChainedDahuaRTSPReader(r, start, end, durSec, makeContOpener(eff)), nil
			}
			// Cached mode failed handshake -> fall through to full probe below.
		}
	}

	// Ordered adaptive probe sequence:
	//  - Cam-SD starts at Scale: 4.0 (proven 3x+ lossless on Imou; skips ignored/
	//    slideshow 8.0), then Scale: 2.0 (only if 4.0 was rejected/slideshow),
	//    then RFC 2326 Speed: 4.0 (for x-Accept-Dynamic-Rate: 1 IPCs that ignore
	//    Scale), then Rate-Control: no, then plain 1x.
	//  - NVR tries Scale: 8.0 first before 4.0.
	// Every accelerated mode runs probeRTSPCadence(..., checkSpeed=true) to reject
	// BOTH I-frame-only slideshows AND silently-ignored headers pacing <1.45x!
	var candidates []dahuaRTSPMode
	if !isCamSD {
		candidates = append(candidates, dahuaRTSPMode{kind: "scale", value: 8.0})
	}
	candidates = append(candidates,
		dahuaRTSPMode{kind: "scale", value: 4.0},
		dahuaRTSPMode{kind: "scale", value: 2.0},
		dahuaRTSPMode{kind: "speed", value: 4.0},
		dahuaRTSPMode{kind: "rc"},
		dahuaRTSPMode{kind: "plain"},
	)

	var lastErr error
	skipScale2 := false
	for idx, cand := range candidates {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if skipScale2 && cand.kind == "scale" && cand.value <= 2.01 {
			continue
		}
		isLastPlain := cand.kind == "plain"
		first, eff, err := openMode(ctx, start, end, cand, isLastPlain)
		if err != nil {
			lastErr = err
			continue
		}
		if eff.kind == "plain" {
			if b.hostCaps != nil {
				b.hostCaps.setDahuaRTSPMode(d.Host, eff)
			}
			return newChainedDahuaRTSPReader(first, start, end, durSec, makeContOpener(eff)), nil
		}

		probeBuf, hitEOF, trickPlay, slowIgnored, probeErr := probeRTSPCadence(ctx, first, true)
		if probeErr != nil {
			_ = first.Close()
			lastErr = probeErr
			continue
		}
		if !trickPlay && !slowIgnored {
			// Verified lossless AND genuinely accelerated (>=1.45x)!
			if b.hostCaps != nil {
				b.hostCaps.setDahuaRTSPMode(d.Host, eff)
			}
			return newChainedDahuaRTSPReaderWithPrefetch(first, probeBuf, hitEOF, start, end, durSec, makeContOpener(eff)), nil
		}
		if slowIgnored && !trickPlay {
			// Camera returned 200 OK with lossless I+P frames, but silently ignored
			// the fast header and paced at ~1.0x realtime.
			if cand.kind == "scale" && cand.value <= 4.01 {
				// No point testing Scale: 2.0 when Scale: 4.0 was silently ignored.
				skipScale2 = true
			}
			// Check if any accelerated candidate remains after idx; if only "plain"
			// remains, KEEP this already-open lossless 1x session (zero wasted GOP!)
			// and cache "plain" for future clips!
			hasMoreFast := false
			for j := idx + 1; j < len(candidates); j++ {
				if candidates[j].kind == "plain" {
					continue
				}
				if skipScale2 && candidates[j].kind == "scale" && candidates[j].value <= 2.01 {
					continue
				}
				hasMoreFast = true
				break
			}
			if !hasMoreFast {
				plainMode := dahuaRTSPMode{kind: "plain"}
				if b.hostCaps != nil {
					b.hostCaps.setDahuaRTSPMode(d.Host, plainMode)
				}
				first.transport = "rtsp-1x"
				first.speedX = 1.0
				return newChainedDahuaRTSPReaderWithPrefetch(first, probeBuf, hitEOF, start, end, durSec, makeContOpener(plainMode)), nil
			}
		}
		_ = first.Close()
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, fmt.Errorf("bridge hls: dahua adaptive RTSP exhausted cadence retries")
}

func (b *nvrBridge) openHik8000CameraLane(ctx context.Context, tgt resolvedBridgeTarget, start, end time.Time, clipDurMs int64) (clipFrameReader, error) {
	d := tgt.Source
	cam, err := camera.Open(b.s.proxyContextForDevice(ctx, d), d, bridgeHik8000Timeout)
	if err != nil {
		return nil, err
	}
	bfp, ok := cam.(camera.BinaryFramePlayback)
	if !ok || !bfp.HasBinaryPlayback() {
		_ = cam.Close()
		return nil, errNoBinaryPlayback
	}
	fr, sessCloser, err := bfp.OpenPlaybackFrames(ctx, tgt.Channel, start, end)
	if err != nil {
		_ = cam.Close()
		return nil, err
	}
	return &hik8000FrameReader{
		src:       fr,
		closers:   []io.Closer{sessCloser, cam},
		clipDurMs: clipDurMs,
	}, nil
}

func resolveHik8000Channel(info hik8000.DeviceInfo, ch0 int) int {
	if ch0 < 0 {
		ch0 = 0
	}
	if info.AnalogChanNum == 0 && info.IPChanNum > 0 && info.StartDChan > 0 {
		return int(info.StartDChan) + ch0
	}
	if info.StartChan > 0 {
		return int(info.StartChan) + ch0
	}
	return ch0 + 1
}

func (b *nvrBridge) openHik8000DirectLane(ctx context.Context, d config.Device, port, ch0 int, start, end time.Time, clipDurMs int64) (clipFrameReader, error) {
	dialFn := b.s.dialContextForDevice(d, 10*time.Second)
	cli, err := hik8000.Dial(ctx, hik8000.Options{
		Host:     d.Host,
		Port:     port,
		TLSPort:  hik8000.DefaultTLSPort,
		UseTLS:   port == hik8000.DefaultTLSPort,
		AutoTLS:  true,
		Username: d.Username,
		Password: d.Password,
		Timeout:  10 * time.Second,
		DialFunc: hik8000.WrapDialContext(dialFn),
	})
	if err != nil {
		return nil, err
	}
	hikCh := resolveHik8000Channel(cli.DeviceInfo(), ch0)
	sess, err := cli.OpenPlaybackByTime(ctx, hikCh, start, end, hik8000.PlaybackOptions{
		Download:     true,
		StreamSecret: d.Password,
	})
	if err != nil {
		_ = cli.Close()
		return nil, err
	}
	return &hik8000FrameReader{
		src:       sess,
		closers:   []io.Closer{sess, cli},
		clipDurMs: clipDurMs,
	}, nil
}

type countingPipeWriter struct {
	w io.Writer
	n int64
}

func (c *countingPipeWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

func (b *nvrBridge) resolveDahuaDVRIPPort(d config.Device) int {
	if b.hostCaps != nil {
		if cached := b.hostCaps.getDahuaDVRIPPort(d.Host); cached > 0 {
			return cached
		}
	}
	if d.Port <= 0 || d.Port == 80 || d.Port == 443 || d.Port == 554 {
		return 37777
	}
	return d.Port
}

func (b *nvrBridge) openDahuaDVRIPLane(
	ctx context.Context,
	d config.Device,
	channel int,
	start, end time.Time,
	clipDurMs int64,
	firstFrameTimeout time.Duration,
	cacheFailOnZeroFrames bool,
) (clipFrameReader, error) {
	if firstFrameTimeout <= 0 {
		firstFrameTimeout = 6 * time.Second
	}
	dialTimeout := firstFrameTimeout / 2
	if dialTimeout < 2*time.Second {
		dialTimeout = 2 * time.Second
	}
	if dialTimeout > 4*time.Second {
		dialTimeout = 4 * time.Second
	}
	pipeCtx, cancel := context.WithCancel(b.s.proxyContextForDevice(ctx, d))
	pr, pw := io.Pipe()
	opts := b.s.dahuaDialOptions(d, dialTimeout)
	dvripPort := b.resolveDahuaDVRIPPort(d)
	go func() {
		cw := &countingPipeWriter{w: pw}
		err := dahua.StreamDavWithOptions(pipeCtx, cw, d.Host, dvripPort, d.Username, d.Password, channel, start, end, opts)
		if err != nil && cw.n == 0 && dvripPort != 8888 && errors.Is(err, dahua.ErrDialUnreachable) && pipeCtx.Err() == nil {
			// KBVision OEM NVRs configured on HTTP :80 or default :37777 often serve DVRIP on :8888.
			cw2 := &countingPipeWriter{w: pw}
			err2 := dahua.StreamDavWithOptions(pipeCtx, cw2, d.Host, 8888, d.Username, d.Password, channel, start, end, opts)
			if err2 == nil || cw2.n > 0 {
				if b.hostCaps != nil {
					b.hostCaps.setDahuaDVRIPPort(d.Host, 8888)
				}
				err = err2
			}
		}
		if err != nil {
			_ = pw.CloseWithError(err)
			return
		}
		_ = pw.Close()
	}()

	dr := newDHAVFrameReader(pr, cancel, start, end, clipDurMs, "dahua-dvrip")
	probeCtx, probeCancel := context.WithTimeout(ctx, firstFrameTimeout)
	defer probeCancel()

	var buf []dahua.MediaFrame
	const maxLeadingNonVideo = 64
	for len(buf) < maxLeadingNonVideo {
		f, err := dr.ReadFrame(probeCtx)
		if err != nil {
			_ = dr.Close()
			if cacheFailOnZeroFrames && b.hostCaps != nil && ctx.Err() == nil && shouldCacheDahuaDVRIPFailure(err) {
				b.hostCaps.markDahuaDVRIPFailed(d.Host)
			}
			return nil, fmt.Errorf("dahua-dvrip first frame: %w", err)
		}
		if probeCtx.Err() != nil {
			_ = dr.Close()
			if cacheFailOnZeroFrames && b.hostCaps != nil && ctx.Err() == nil {
				b.hostCaps.markDahuaDVRIPFailed(d.Host)
			}
			return nil, fmt.Errorf("dahua-dvrip first frame: %w", probeCtx.Err())
		}
		buf = append(buf, f)
		if f.Kind == dahua.FrameVideo {
			return &prefetchedFrameReader{buf: buf, inner: dr}, nil
		}
	}
	_ = dr.Close()
	if cacheFailOnZeroFrames && b.hostCaps != nil && ctx.Err() == nil {
		b.hostCaps.markDahuaDVRIPFailed(d.Host)
	}
	return nil, fmt.Errorf("dahua-dvrip: no video frame within %d leading frames", maxLeadingNonVideo)
}

// xiongmaiFrameReader streams demuxed H.264/H.265 frames directly from Xiongmai
// HTTP CGI WebSocket (/websocket-bin/Type=HttpPlayBack) or Sofia TCP (:34567)
// into ClipSessionManager with zero ffmpeg and zero disk temp files.
type xiongmaiFrameReader struct {
	framesCh      chan dahua.MediaFrame
	doneCh        chan error
	cancel        context.CancelFunc
	transport     string
	clipDurMs     int64
	hasFirstVideo bool
	firstVideoMs  int64
	eof           bool
	closeOnce     sync.Once
}

func (r *xiongmaiFrameReader) Transport() string { return r.transport }
func (r *xiongmaiFrameReader) SpeedX() float64   { return 0 }

func (r *xiongmaiFrameReader) Close() error {
	r.closeOnce.Do(func() {
		if r.cancel != nil {
			r.cancel()
		}
	})
	return nil
}

func (r *xiongmaiFrameReader) ReadFrame(ctx context.Context) (dahua.MediaFrame, error) {
	if r.eof {
		return dahua.MediaFrame{}, io.EOF
	}
	select {
	case f, ok := <-r.framesCh:
		if !ok {
			r.eof = true
			if err := <-r.doneCh; err != nil && !r.hasFirstVideo {
				return dahua.MediaFrame{}, err
			}
			return dahua.MediaFrame{}, io.EOF
		}
		if r.clipDurMs > 0 && f.Kind == dahua.FrameVideo {
			if !r.hasFirstVideo {
				r.hasFirstVideo = true
				r.firstVideoMs = f.TimestampMs
			} else if f.TimestampMs-r.firstVideoMs >= r.clipDurMs+2000 {
				r.eof = true
				_ = r.Close()
				return dahua.MediaFrame{}, io.EOF
			}
		}
		return f, nil
	case <-ctx.Done():
		_ = r.Close()
		return dahua.MediaFrame{}, ctx.Err()
	}
}

func (b *nvrBridge) openXiongmaiFrameLane(ctx context.Context, d config.Device, channel int, start, end time.Time, clipDurMs int64) (clipFrameReader, error) {
	cl := xiongmai.New(d.Host, d.Port, d.Username, d.Password, 20*time.Second)
	cl.SetDialContext(b.s.dialContextForDevice(d, 20*time.Second))

	tr, err := cl.Transport(ctx)
	if err != nil {
		_ = cl.Close()
		return nil, err
	}
	trName := "xiongmai-" + tr.Name()

	streamCtx, cancel := context.WithCancel(b.s.proxyContextForDevice(ctx, d))
	framesCh := make(chan dahua.MediaFrame, 64)
	doneCh := make(chan error, 1)

	go func() {
		defer close(framesCh)
		defer cl.Close()
		serr := cl.StreamFrames(streamCtx, channel, start, end, func(f dahua.MediaFrame) error {
			select {
			case framesCh <- f:
				return nil
			case <-streamCtx.Done():
				return streamCtx.Err()
			}
		})
		doneCh <- serr
	}()

	return &xiongmaiFrameReader{
		framesCh:  framesCh,
		doneCh:    doneCh,
		cancel:    cancel,
		transport: trName,
		clipDurMs: clipDurMs,
	}, nil
}

func hasVideoParamSets(f dahua.MediaFrame) bool {
	if f.Kind != dahua.FrameVideo || len(f.Payload) == 0 {
		return false
	}
	switch f.Codec {
	case dahua.CodecH265:
		vps, sps, pps := dahua.ExtractH265Params(f.Payload)
		return vps != nil && sps != nil && pps != nil
	case dahua.CodecH264:
		sps, pps := dahua.ExtractH264Params(f.Payload)
		return sps != nil && pps != nil
	default:
		return false
	}
}

func prependCachedParamSets(f dahua.MediaFrame, vps, sps, pps []byte) dahua.MediaFrame {
	var out []byte
	sc := []byte{0x00, 0x00, 0x00, 0x01}
	switch f.Codec {
	case dahua.CodecH265:
		if len(vps) == 0 || len(sps) == 0 || len(pps) == 0 {
			return f
		}
		out = make([]byte, 0, len(vps)+len(sps)+len(pps)+12+len(f.Payload))
		out = append(out, sc...)
		out = append(out, vps...)
		out = append(out, sc...)
		out = append(out, sps...)
		out = append(out, sc...)
		out = append(out, pps...)
		out = append(out, f.Payload...)
	case dahua.CodecH264:
		if len(sps) == 0 || len(pps) == 0 {
			return f
		}
		out = make([]byte, 0, len(sps)+len(pps)+8+len(f.Payload))
		out = append(out, sc...)
		out = append(out, sps...)
		out = append(out, sc...)
		out = append(out, pps...)
		out = append(out, f.Payload...)
	default:
		return f
	}
	f.Payload = out
	return f
}
