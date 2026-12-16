package livehub

import (
	"context"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	microRAMThresholdMB int64 = 512
	lowRAMThresholdMB   int64 = 1350
)

// DetectRAMMB reads MemTotal from /proc/meminfo in megabytes, returning 2048
// as a safe fallback on non-Linux or restricted environments.
func DetectRAMMB() int64 {
	b, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 2048
	}
	return parseMemInfoMB(b)
}

func parseMemInfoMB(data []byte) int64 {
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "MemTotal:") {
			fields := strings.Fields(line)
			if len(fields) >= 2 {
				if kb, err := strconv.ParseInt(fields[1], 10, 64); err == nil && kb > 0 {
					return kb / 1024
				}
			}
		}
	}
	return 2048
}

func defaultMaxStreamsForRAM(ramMB int64) int {
	if ramMB <= microRAMThresholdMB {
		return 4
	}
	if ramMB <= lowRAMThresholdMB {
		return 8
	}
	return 12
}

func defaultMaxSubStreamsForRAM(ramMB int64) int {
	if ramMB <= microRAMThresholdMB {
		return 10
	}
	if ramMB <= lowRAMThresholdMB {
		return 20
	}
	return 32
}

func normalizeConfig(cfg Config) Config {
	autoStreams := cfg.MaxStreams <= 0
	var ramMB int64
	if autoStreams {
		ramMB = DetectRAMMB()
		cfg.MaxStreams = defaultMaxStreamsForRAM(ramMB)
	}
	if cfg.MaxSubStreams <= 0 {
		if autoStreams {
			cfg.MaxSubStreams = defaultMaxSubStreamsForRAM(ramMB)
		} else {
			cfg.MaxSubStreams = cfg.MaxStreams
		}
	}
	if cfg.MaxTotalViewers <= 0 {
		cfg.MaxTotalViewers = 64
	}
	if cfg.MaxViewersPerStream <= 0 {
		cfg.MaxViewersPerStream = 8
	}
	if cfg.ViewerQueueSize <= 0 {
		cfg.ViewerQueueSize = 192
	}
	if cfg.MaxGOPBytes <= 0 {
		cfg.MaxGOPBytes = 512 << 10
	}
	if cfg.MaxSubGOPBytes <= 0 {
		cfg.MaxSubGOPBytes = 128 << 10
	}
	if cfg.MaxSubGOPBytes > cfg.MaxGOPBytes {
		cfg.MaxSubGOPBytes = cfg.MaxGOPBytes
	}
	if cfg.IdleGrace <= 0 {
		cfg.IdleGrace = 5 * time.Second
	}
	if cfg.KeyFrameCooldown <= 0 {
		cfg.KeyFrameCooldown = 2 * time.Second
	}
	if cfg.DialTimeout <= 0 {
		cfg.DialTimeout = 12 * time.Second
	}
	return cfg
}

// Hub coordinates fan-out live camera streams across multiple WebSocket viewers.
type Hub struct {
	factory SourceFactory
	cfg     Config

	ctx    context.Context
	cancel context.CancelFunc

	mu           sync.Mutex
	streams      map[StreamKey]*liveStream
	totalViewers int
	closed       bool
	nextViewerID atomic.Uint64
	evictWG      sync.WaitGroup
}

// New creates a new LiveHub using factory to open upstream StreamSources.
func New(factory SourceFactory, cfg Config) *Hub {
	ctx, cancel := context.WithCancel(context.Background())
	return &Hub{
		factory: factory,
		cfg:     normalizeConfig(cfg),
		ctx:     ctx,
		cancel:  cancel,
		streams: make(map[StreamKey]*liveStream),
	}
}

// Subscription represents one viewer attached to a Hub stream.
type Subscription struct {
	hub       *Hub
	stream    *liveStream
	viewer    *viewer
	closeOnce sync.Once
}

// Packets returns the bounded receive-only channel of WebSocket-ready packets.
// The channel closes when the viewer unsubscribes, the upstream stream ends,
// or the Hub closes.
func (s *Subscription) Packets() <-chan Packet {
	return s.viewer.ch
}

// Key returns the subscribed StreamKey.
func (s *Subscription) Key() StreamKey {
	return s.stream.key
}

// RequestKeyFrame asks the upstream stream to emit an IDR keyframe (rate-limited).
func (s *Subscription) RequestKeyFrame() {
	s.stream.requestKeyFrame()
}

// Stats returns live throughput and dropped-packet metrics for this subscription.
func (s *Subscription) Stats() StreamStats {
	return s.stream.stats(s.viewer)
}

// Close detaches this viewer from the stream. If this was the last viewer, the
// upstream stream enters its idle grace period before closing.
func (s *Subscription) Close() {
	s.closeOnce.Do(func() {
		s.hub.unsubscribe(s.stream, s.viewer.id)
	})
}

// Subscribe attaches a viewer to key in mode ("fmp4" or "raw"), starting a
// single shared upstream camera session if one is not already active.
func (h *Hub) Subscribe(ctx context.Context, key StreamKey, mode ViewerMode) (*Subscription, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if mode != ModeRaw {
		mode = ModeFMP4
	}
	if h.factory == nil {
		return nil, ErrUnsupportedVendor
	}

	const maxAttempts = 2
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}

		h.mu.Lock()
		if h.closed {
			h.mu.Unlock()
			return nil, ErrHubClosed
		}
		if h.totalViewers >= h.cfg.MaxTotalViewers {
			h.mu.Unlock()
			return nil, ErrTooManyViewers
		}

		st, exists := h.streams[key]
		if !exists {
			maxTotal := h.cfg.MaxStreams
			if h.cfg.MaxSubStreams > maxTotal {
				maxTotal = h.cfg.MaxSubStreams
			}
			activeMain := h.countMainStreamsLocked()
			subOverCap := key.Stream >= 1 && len(h.streams) >= h.cfg.MaxSubStreams
			mainOverCap := key.Stream == 0 && (activeMain >= h.cfg.MaxStreams || len(h.streams) >= maxTotal)
			if subOverCap || mainOverCap {
				requireMain := key.Stream == 0 && activeMain >= h.cfg.MaxStreams
				evicted := h.evictOldestIdleLocked(requireMain)
				if evicted != nil {
					h.evictWG.Add(1)
					go func(victim *liveStream) {
						defer h.evictWG.Done()
						victim.stop()
					}(evicted)
				} else {
					h.mu.Unlock()
					return nil, ErrTooManyStreams
				}
			}
			st = newLiveStream(h, key)
			h.streams[key] = st
			h.mu.Unlock()

			// Dial upstream in a background goroutine so caller ctx cancellation
			// returns immediately without breaking other concurrent joiners.
			go func(target *liveStream) {
				dialCtx, dialCancel := context.WithTimeout(h.ctx, h.cfg.DialTimeout)
				src, err := h.factory(dialCtx, key)
				dialCancel()

				h.mu.Lock()
				if err != nil {
					target.dialErr = err
					if h.streams[key] == target {
						delete(h.streams, key)
					}
					close(target.dialDone)
					h.mu.Unlock()
					target.cancel()
					return
				}
				if h.closed {
					target.dialErr = ErrHubClosed
					if h.streams[key] == target {
						delete(h.streams, key)
					}
					close(target.dialDone)
					h.mu.Unlock()
					_ = src.Close()
					target.cancel()
					return
				}
				target.source = src
				target.start()
				// If all initial waiters cancelled before dial finished, schedule idle reap.
				target.mu.Lock()
				if len(target.viewers) == 0 && target.idleTimer == nil {
					target.idleSince = time.Now()
					target.idleTimer = time.AfterFunc(h.cfg.IdleGrace, func() {
						h.reapIdleStream(target)
					})
				}
				target.mu.Unlock()
				close(target.dialDone)
				h.mu.Unlock()
			}(st)

			select {
			case <-st.dialDone:
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-h.ctx.Done():
				return nil, ErrHubClosed
			}
			h.mu.Lock()
			if h.closed {
				h.mu.Unlock()
				return nil, ErrHubClosed
			}
			if st.dialErr != nil {
				err := st.dialErr
				h.mu.Unlock()
				return nil, err
			}
			if h.streams[key] != st {
				h.mu.Unlock()
				if ferr := st.getFatalErr(); ferr != nil {
					return nil, ferr
				}
				continue
			}
		} else {
			h.mu.Unlock()
			select {
			case <-st.dialDone:
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-h.ctx.Done():
				return nil, ErrHubClosed
			}
			h.mu.Lock()
			if h.closed {
				h.mu.Unlock()
				return nil, ErrHubClosed
			}
			if st.dialErr != nil {
				err := st.dialErr
				h.mu.Unlock()
				return nil, err
			}
			if h.streams[key] != st {
				h.mu.Unlock()
				if ferr := st.getFatalErr(); ferr != nil {
					return nil, ferr
				}
				continue
			}
		}

		// h.mu is held here and st is active.
		if h.totalViewers >= h.cfg.MaxTotalViewers || st.viewerCount() >= h.cfg.MaxViewersPerStream {
			h.mu.Unlock()
			return nil, ErrTooManyViewers
		}
		v := &viewer{
			id:   h.nextViewerID.Add(1),
			mode: mode,
			ch:   make(chan Packet, h.cfg.ViewerQueueSize),
		}
		if !st.attachViewer(v) {
			if h.streams[key] == st {
				delete(h.streams, key)
			}
			h.mu.Unlock()
			if ferr := st.getFatalErr(); ferr != nil {
				return nil, ferr
			}
			continue
		}
		h.totalViewers++
		h.mu.Unlock()

		return &Subscription{
			hub:    h,
			stream: st,
			viewer: v,
		}, nil
	}
	return nil, context.Canceled
}

func (h *Hub) countMainStreamsLocked() int {
	n := 0
	for k := range h.streams {
		if k.Stream == 0 {
			n++
		}
	}
	return n
}

// evictOldestIdleLocked removes and returns the oldest 0-viewer stream currently
// sitting in IdleGrace so a new stream (e.g. SD->HD switch at MaxStreams) can
// take its slot immediately. When requireMain is true, only idle HD main streams
// (Stream == 0) qualify so evicting a sub-stream never leaves active main >= MaxStreams.
// Caller must hold h.mu.
func (h *Hub) evictOldestIdleLocked(requireMain bool) *liveStream {
	var victim *liveStream
	var oldest time.Time
	for _, cand := range h.streams {
		if requireMain && cand.key.Stream != 0 {
			continue
		}
		select {
		case <-cand.dialDone:
		default:
			continue // still dialing
		}
		cand.mu.Lock()
		isIdle := !cand.stopped && len(cand.viewers) == 0 && cand.idleTimer != nil
		since := cand.idleSince
		cand.mu.Unlock()
		if !isIdle {
			continue
		}
		if victim == nil || since.Before(oldest) {
			victim = cand
			oldest = since
		}
	}
	if victim == nil {
		return nil
	}
	victim.mu.Lock()
	if victim.idleTimer != nil {
		victim.idleTimer.Stop()
		victim.idleTimer = nil
	}
	victim.mu.Unlock()
	delete(h.streams, victim.key)
	return victim
}

func (h *Hub) unsubscribe(st *liveStream, viewerID uint64) {
	h.mu.Lock()
	remaining, removed := st.detachViewer(viewerID)
	if removed && h.totalViewers > 0 {
		h.totalViewers--
	}
	if remaining == 0 && !h.closed && h.streams[st.key] == st {
		st.mu.Lock()
		if !st.stopped && len(st.viewers) == 0 && st.idleTimer == nil {
			st.idleSince = time.Now()
			st.idleTimer = time.AfterFunc(h.cfg.IdleGrace, func() {
				h.reapIdleStream(st)
			})
		}
		st.mu.Unlock()
	}
	h.mu.Unlock()
}

func (h *Hub) reapIdleStream(st *liveStream) {
	h.mu.Lock()
	if h.closed || h.streams[st.key] != st {
		h.mu.Unlock()
		return
	}
	st.mu.Lock()
	stillIdle := !st.stopped && len(st.viewers) == 0
	if stillIdle {
		st.idleTimer = nil
	}
	st.mu.Unlock()
	if !stillIdle {
		h.mu.Unlock()
		return
	}
	delete(h.streams, st.key)
	h.mu.Unlock()

	st.stop()
}

func (h *Hub) removeDeadStream(st *liveStream) {
	h.mu.Lock()
	if h.streams[st.key] == st {
		delete(h.streams, st.key)
	}
	st.mu.Lock()
	lost := len(st.viewers)
	if !st.stopped {
		st.stopped = true
		if st.idleTimer != nil {
			st.idleTimer.Stop()
			st.idleTimer = nil
		}
		for id, v := range st.viewers {
			if !v.closed {
				v.closed = true
				close(v.ch)
			}
			delete(st.viewers, id)
		}
	}
	st.mu.Unlock()
	if lost > 0 {
		h.totalViewers -= lost
		if h.totalViewers < 0 {
			h.totalViewers = 0
		}
	}
	h.mu.Unlock()
	st.cancel()
}

// Stats returns a snapshot of active stream and viewer counts.
func (h *Hub) Stats() HubStats {
	h.mu.Lock()
	defer h.mu.Unlock()
	return HubStats{
		ActiveStreams: len(h.streams),
		TotalViewers:  h.totalViewers,
		MaxStreams:    h.cfg.MaxStreams,
		MaxSubStreams: h.cfg.MaxSubStreams,
		MaxViewers:    h.cfg.MaxTotalViewers,
	}
}

// Close shuts down all active upstream streams and disconnects all viewers cleanly.
func (h *Hub) Close() {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	h.closed = true
	h.cancel()
	active := make([]*liveStream, 0, len(h.streams))
	for k, st := range h.streams {
		active = append(active, st)
		delete(h.streams, k)
	}
	h.totalViewers = 0
	h.mu.Unlock()

	for _, st := range active {
		<-st.dialDone
		st.stop()
	}
	h.evictWG.Wait()
}
