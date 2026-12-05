package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"sync"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/camera"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/hik8000"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/isapi"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/livehub"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/tvt"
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

	scaleCapAt           time.Time
	maxLosslessRTSPScale float64

	portsAt       time.Time
	rtspPort      int
	devManagePort int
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

func (b *nvrBridge) resolveHikPorts(ctx context.Context, d config.Device) (rtspPort, devManagePort int) {
	if b.hostCaps != nil {
		if rp, dm, ok := b.hostCaps.getPorts(d.Host); ok {
			if rp <= 0 {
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
			if rp <= 0 {
				rp = 554
			}
			if b.hostCaps != nil {
				b.hostCaps.setPorts(d.Host, rp, dm)
			}
			b.rtspPortMu.Lock()
			b.rtspPorts[d.Host] = rp
			b.rtspPortMu.Unlock()
			return rp, dm
		}
	}
	b.rtspPortMu.Lock()
	rp := b.rtspPorts[d.Host]
	b.rtspPortMu.Unlock()
	if rp <= 0 {
		rp = 554
	}
	return rp, 0
}

// --- Stream Demuxer Frame Readers ---

// mpegPSFrameReader streams raw Hikvision IMKH + MPEG-PS bytes (from ISAPI
// OpenDownloadTimeRange) directly through hik8000.MPEGPSDemuxer with zero disk
// buffering and stops cleanly once unwrapped video duration exceeds clipDur+2s.
type mpegPSFrameReader struct {
	rc            io.ReadCloser
	demux         *hik8000.MPEGPSDemuxer
	transport     string
	clipDurMs     int64
	headerChecked bool
	headerBuf     []byte
	readBuf       []byte
	pending       []dahua.MediaFrame
	eof           bool
	hasFirstVideo bool
	firstVideoMs  int64
	closeOnce     sync.Once
}

func newMPEGPSFrameReader(rc io.ReadCloser, channel1 uint8, clipDurMs int64, transport string) *mpegPSFrameReader {
	return &mpegPSFrameReader{
		rc:        rc,
		demux:     hik8000.NewMPEGPSDemuxer(nil, channel1),
		transport: transport,
		clipDurMs: clipDurMs,
		readBuf:   make([]byte, 32*1024),
	}
}

func (r *mpegPSFrameReader) Transport() string { return r.transport }
func (r *mpegPSFrameReader) SpeedX() float64   { return 0 }

func (r *mpegPSFrameReader) Close() error {
	var err error
	r.closeOnce.Do(func() {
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

		stopCancel := context.AfterFunc(ctx, func() { _ = r.Close() })
		n, readErr := r.rc.Read(r.readBuf)
		stopCancel()

		if n > 0 {
			chunk := r.readBuf[:n]
			if !r.headerChecked {
				r.headerBuf = append(r.headerBuf, chunk...)
				if len(r.headerBuf) < 40 && readErr == nil {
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
	if r.clipDurMs <= 0 || f.Kind != dahua.FrameVideo {
		return false
	}
	if !r.hasFirstVideo {
		r.hasFirstVideo = true
		r.firstVideoMs = f.TimestampMs
		return false
	}
	return f.TimestampMs-r.firstVideoMs >= r.clipDurMs+2000
}

// dhavFrameReader streams raw Dahua DHAV (.dav) bytes from loadfile.cgi or
// DVRIP 0xbb directly through dahua.DHAVDemuxer with zero disk temp files.
type dhavFrameReader struct {
	rc            io.ReadCloser
	cancelFn      func()
	demux         *dahua.DHAVDemuxer
	transport     string
	clipDurMs     int64
	readBuf       []byte
	pending       []dahua.MediaFrame
	eof           bool
	hasFirstVideo bool
	firstVideoMs  int64
	closeOnce     sync.Once
}

func newDHAVFrameReader(rc io.ReadCloser, cancelFn func(), clipDurMs int64, transport string) *dhavFrameReader {
	return &dhavFrameReader{
		rc:        rc,
		cancelFn:  cancelFn,
		demux:     dahua.NewDHAVDemuxer(),
		transport: transport,
		clipDurMs: clipDurMs,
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
			if r.clipDurMs > 0 && f.Kind == dahua.FrameVideo {
				if !r.hasFirstVideo {
					r.hasFirstVideo = true
					r.firstVideoMs = f.TimestampMs
				} else if f.TimestampMs-r.firstVideoMs >= r.clipDurMs+2000 {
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

		stopCancel := context.AfterFunc(ctx, func() { _ = r.Close() })
		n, readErr := r.rc.Read(r.readBuf)
		stopCancel()

		if n > 0 {
			frames, derr := r.demux.Feed(r.readBuf[:n])
			r.pending = append(r.pending, frames...)
			if derr != nil {
				_ = r.Close()
				return dahua.MediaFrame{}, derr
			}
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
		if errors.Is(err, io.EOF) {
			_ = r.Close()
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
		probeBuf, hitEOF, trickPlay, probeErr := probeRTSPCadence(ctx, reader)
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

func probeRTSPCadence(ctx context.Context, r *rtspPlaybackFrameReader) (buf []dahua.MediaFrame, hitEOF bool, trickPlay bool, err error) {
	const (
		approvePFrames    = 5
		maxProbeFrames    = 120
		maxTrickPlayIDRs  = 3
		minHealthyFPS     = 5.0
	)
	var (
		idrsSeen          int
		pFramesTotal      int
		pFramesInCurGOP   int
		consecKeyOnlyGOPs int
		videoFrames       int
		hasFirstVideo     bool
		firstVideoMs      int64
		lastVideoMs       int64
	)

	for len(buf) < maxProbeFrames {
		f, rerr := r.ReadFrame(ctx)
		if rerr != nil {
			if errors.Is(rerr, io.EOF) {
				if videoFrames == 0 {
					return nil, true, false, fmt.Errorf("rtsp playback ended with 0 video frames")
				}
				return buf, true, false, nil
			}
			return nil, false, false, rerr
		}
		buf = append(buf, f)

		if f.Kind != dahua.FrameVideo {
			continue
		}
		videoFrames++
		if !hasFirstVideo {
			hasFirstVideo = true
			firstVideoMs = f.TimestampMs
		}
		lastVideoMs = f.TimestampMs
		elapsedSec := float64(lastVideoMs-firstVideoMs) / 1000.0

		if f.IsKeyframe {
			if idrsSeen > 0 {
				if pFramesInCurGOP == 0 {
					consecKeyOnlyGOPs++
				} else {
					consecKeyOnlyGOPs = 0
				}
			}
			idrsSeen++
			pFramesInCurGOP = 0

			if consecKeyOnlyGOPs >= maxTrickPlayIDRs-1 && idrsSeen >= maxTrickPlayIDRs {
				// 3+ consecutive IDRs with 0 P-frames between them: check FPS to
				// avoid false positives on true all-I-frame cameras (>=5 fps).
				if elapsedSec <= 0 || float64(videoFrames)/elapsedSec < minHealthyFPS {
					return nil, false, true, nil
				}
			}
			if idrsSeen >= maxTrickPlayIDRs && elapsedSec >= 2.0 {
				if float64(videoFrames)/elapsedSec < minHealthyFPS {
					return nil, false, true, nil
				}
				// Survived 3 GOPs with healthy FPS -> approved!
				return buf, false, false, nil
			}
		} else {
			pFramesTotal++
			pFramesInCurGOP++
			if pFramesTotal >= approvePFrames {
				if elapsedSec < 0.5 || float64(videoFrames)/elapsedSec >= minHealthyFPS {
					return buf, false, false, nil
				}
			}
		}
	}
	return buf, false, false, nil
}

// --- Vendor Ingest Lane Builder ---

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

		// Standalone [Cam-SD] or Port 8000/8443 devices (e.g. EZVIZ CS-H6c):
		// prioritize pure-Go Binary SDK (Lane C) first, then RTSP (Lane B).
		if tgt.IsCamSD || d.Port == 8000 || d.Port == 8443 {
			lanes = append(lanes, ingestLane{
				name: "hik8000",
				open: func(ctx context.Context) (clipFrameReader, error) {
					return b.openHik8000CameraLane(ctx, tgt, start, end, clipDurMs)
				},
			})
			if d.Port != 8000 && d.Port != 8443 {
				lanes = append(lanes, ingestLane{
					name: "hik-rtsp",
					open: func(ctx context.Context) (clipFrameReader, error) {
						rtspPort, _ := b.resolveHikPorts(ctx, d)
						u := buildHikRTSPURL(d.Host, rtspPort, d.Username, d.Password, hikCh, start, end)
						return b.openHikAdaptiveRTSP(ctx, d, u, durSec)
					},
				})
			}
			return lanes
		}

		// Hikvision NVR over HTTP:
		// Lane A: Streaming ISAPI DownloadTimeRange (skipped if cached HTTP 400 failed)
		if b.hostCaps == nil || !b.hostCaps.isISAPITimeRangeFailed(d.Host) {
			lanes = append(lanes, ingestLane{
				name: "isapi-download",
				open: func(ctx context.Context) (clipFrameReader, error) {
					httpPort := d.Port
					if httpPort <= 0 {
						httpPort = 80
					}
					cl := isapi.NewWithDialer(d.Host, httpPort, false, d.Username, d.Password, 15*time.Second, b.s.dialContextForDevice(d, 15*time.Second))
					rc, err := cl.OpenDownloadTimeRange(ctx, d.Host, httpPort, hikCh*100+1, start, end)
					if err != nil {
						var he *isapi.HTTPStatusError
						if errors.As(err, &he) {
							switch he.StatusCode {
							case 400, 403, 404, 405, 501:
								if b.hostCaps != nil {
									b.hostCaps.markISAPITimeRangeFailed(d.Host)
								}
							}
						}
						return nil, err
					}
					return newMPEGPSFrameReader(rc, uint8(hikCh), clipDurMs, "isapi-download"), nil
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
				return b.openHik8000DirectLane(ctx, d, devPort, hikCh, start, end, clipDurMs)
			},
		})
		return lanes

	case config.VendorDahua:
		var lanes []ingestLane
		if !tgt.IsCamSD {
			lanes = append(lanes,
				ingestLane{
					name: "dahua-cgi",
					open: func(ctx context.Context) (clipFrameReader, error) {
						rc, err := dahua.OpenDavCGI(b.s.proxyContextForDevice(ctx, d), d.Host, d.Port, d.Username, d.Password, tgt.Channel, start, end)
						if err != nil {
							return nil, err
						}
						return newDHAVFrameReader(rc, nil, clipDurMs, "dahua-cgi"), nil
					},
				},
				ingestLane{
					name: "dahua-dvrip",
					open: func(ctx context.Context) (clipFrameReader, error) {
						return b.openDahuaDVRIPLane(ctx, d, tgt.Channel, start, end, clipDurMs)
					},
				},
			)
		}
		lanes = append(lanes, ingestLane{
			name: "dahua-rtsp",
			open: func(ctx context.Context) (clipFrameReader, error) {
				u := buildDahuaRTSPURL(d.Host, d.Username, d.Password, tgt.Channel, start, end)
				src, err := livehub.NewRTSPSource(ctx, u, livehub.RTSPOptions{
					DialTimeout:       8 * time.Second,
					HandshakeTimeout:  10 * time.Second,
					ReadTimeout:       12 * time.Second,
					AudioAACOnly:      true,
					PlayRateControlNo: true,
					DialContext:       b.s.dialContextForDevice(d, 8*time.Second),
				})
				if err != nil {
					return nil, err
				}
				tr := "rtsp-1x"
				sp := 1.0
				if src.UsedRateControlNo() {
					tr = "rtsp-fast"
					sp = 7.0
				}
				return newRTSPPlaybackFrameReader(src, durSec, tr, sp), nil
			},
		})
		return lanes

	case config.VendorTiandy:
		return []ingestLane{{
			name: "tiandy-rtsp",
			open: func(ctx context.Context) (clipFrameReader, error) {
				u := buildTiandyRTSPPlaybackURL(d.Host, d.Username, d.Password, tgt.Channel, start, end)
				return b.openPlainRTSPLane(ctx, d, u, durSec)
			},
		}}

	case config.VendorRaysharp:
		return []ingestLane{{
			name: "raysharp-rtsp",
			open: func(ctx context.Context) (clipFrameReader, error) {
				u := buildRaysharpRTSPPlaybackURL(d.Host, d.Username, d.Password, tgt.Channel, start, end)
				return b.openPlainRTSPLane(ctx, d, u, durSec)
			},
		}}

	case config.VendorTVT:
		return []ingestLane{{
			name: "tvt-rtsp",
			open: func(ctx context.Context) (clipFrameReader, error) {
				u := tvt.BuildRTSPPlaybackURL(d.Host, tvt.DefaultRTSPPort, d.Username, d.Password, tgt.Channel, start, end, time.Local)
				return b.openPlainRTSPLane(ctx, d, u, durSec)
			},
		}}

	default:
		return nil
	}
}

func buildTiandyRTSPPlaybackURL(host, user, pass string, channel0Based int, start, end time.Time) string {
	const f = "2006_01_02_15_04_05"
	u := url.URL{
		Scheme: "rtsp",
		User:   url.UserPassword(user, pass),
		Host:   fmt.Sprintf("%s:554", host),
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

func (b *nvrBridge) openHik8000DirectLane(ctx context.Context, d config.Device, port, hikCh int, start, end time.Time, clipDurMs int64) (clipFrameReader, error) {
	dialFn := b.s.dialContextForDevice(d, 10*time.Second)
	cli, err := hik8000.Dial(ctx, hik8000.Options{
		Host:     d.Host,
		Port:     port,
		Username: d.Username,
		Password: d.Password,
		Timeout:  10 * time.Second,
		DialFunc: hik8000.WrapDialContext(dialFn),
	})
	if err != nil {
		return nil, err
	}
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

func (b *nvrBridge) openDahuaDVRIPLane(ctx context.Context, d config.Device, channel int, start, end time.Time, clipDurMs int64) (clipFrameReader, error) {
	pipeCtx, cancel := context.WithCancel(b.s.proxyContextForDevice(ctx, d))
	pr, pw := io.Pipe()
	opts := b.s.dahuaDialOptions(d, 15*time.Second)
	go func() {
		err := dahua.StreamDavWithOptions(pipeCtx, pw, d.Host, d.Port, d.Username, d.Password, channel, start, end, opts)
		if err != nil {
			_ = pw.CloseWithError(err)
			return
		}
		_ = pw.Close()
	}()
	return newDHAVFrameReader(pr, cancel, clipDurMs, "dahua-dvrip"), nil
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
