package server

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/camera"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/fmp4"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/hik8000"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/livehub"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/mpegts"
)

const (
	defaultBridgeMaxLiveStreams   = 64
	defaultBridgeFirstIDRTimeout  = 15 * time.Second
	defaultBridgeDialTimeout      = 12 * time.Second
	defaultBridgeKeyFrameCooldown = 2 * time.Second
	defaultBridgeWriteTimeout     = 15 * time.Second
	bridgeSubQueueSize            = 128
	bridgeMaxGOPFrames            = 60
	bridgeMaxGOPBytes             = 1536 << 10 // 1.5 MiB unbroken GOP cache
	bridgeMaxSingleIDRBytes       = 2 << 20    // 2 MiB single-IDR cache cap
	bridgeFMP4AudioPeekWindow     = 250 * time.Millisecond
)

var (
	errBridgeTooManyStreams = errors.New("bridge: maximum concurrent live streams reached")
	errBridgeHubClosed      = errors.New("bridge: live stream hub is closed")
)

type bridgeFrame struct {
	frame      dahua.MediaFrame
	videoCodec mpegts.VideoCodec
	isIDR      bool
	vps        []byte
	sps        []byte
	pps        []byte
}

func (bf bridgeFrame) hasValidParamSets() bool {
	switch bf.videoCodec {
	case mpegts.VideoH264:
		return len(bf.sps) > 0 && len(bf.pps) > 0
	case mpegts.VideoH265:
		return len(bf.vps) > 0 && len(bf.sps) > 0 && len(bf.pps) > 0
	default:
		return false
	}
}

type bridgeSubscriber struct {
	id           uint64
	audioEnabled bool
	ch           chan bridgeFrame
	awaitingKey  bool
	closed       bool
}

type bridgeStreamSub struct {
	hub       *bridgeStreamHub
	stream    *bridgeLiveStream
	sub       *bridgeSubscriber
	closeOnce sync.Once
}

func (s *bridgeStreamSub) Frames() <-chan bridgeFrame {
	return s.sub.ch
}

func (s *bridgeStreamSub) Err() error {
	return s.stream.getFatalErr()
}

func (s *bridgeStreamSub) ObservedAAC() (ok bool, sampleRate, channels int) {
	return s.stream.observedAAC()
}

func (s *bridgeStreamSub) Close() {
	s.closeOnce.Do(func() {
		s.hub.unsubscribe(s.stream, s.sub.id)
	})
}

type bridgeLiveStream struct {
	hub *bridgeStreamHub
	key livehub.StreamKey
	dev config.Device

	dialDone    chan struct{}
	dialErr     error
	dialWaiters int // guarded by hub.mu

	source livehub.StreamSource
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu         sync.Mutex
	subs       map[uint64]*bridgeSubscriber
	fatalErr   error
	stopped    bool
	lastKeyReq time.Time
	keyReqCh   chan struct{}

	// Cached elementary stream metadata & unbroken GOP starting at latest IDR.
	videoCodec mpegts.VideoCodec
	vps        []byte
	sps        []byte
	pps        []byte
	sawAAC     bool
	aacSR      int
	aacCh      int
	gop        []bridgeFrame
	gopBytes   int
	gopValid   bool
}

type bridgeStreamSourceOpener func(ctx context.Context, dev config.Device, ch, stream int) (livehub.StreamSource, error)

// bridgeStreamHub manages 24/7, zero-transcode live streams for
// GET /api/v1/bridge/stream. Unlike the WebSocket UI livehub, it has no 4-stream
// RAM cap, no 10-minute session timeout, and immediately tears down the upstream
// session when the last subscriber disconnects.
type bridgeStreamHub struct {
	s                *Server
	maxStreams       int
	firstIDRTimeout  time.Duration
	dialTimeout      time.Duration
	keyFrameCooldown time.Duration
	dahuaPool        *dahua.RealPlayPool
	openSource       bridgeStreamSourceOpener

	ctx    context.Context
	cancel context.CancelFunc

	mu        sync.Mutex
	streams   map[livehub.StreamKey]*bridgeLiveStream
	closed    bool
	nextSubID atomic.Uint64
	activeWG  sync.WaitGroup
}

func newBridgeStreamHub(s *Server, maxStreams int) *bridgeStreamHub {
	if maxStreams <= 0 {
		maxStreams = defaultBridgeMaxLiveStreams
	}
	ctx, cancel := context.WithCancel(context.Background())
	h := &bridgeStreamHub{
		s:                s,
		maxStreams:       maxStreams,
		firstIDRTimeout:  defaultBridgeFirstIDRTimeout,
		dialTimeout:      defaultBridgeDialTimeout,
		keyFrameCooldown: defaultBridgeKeyFrameCooldown,
		dahuaPool:        dahua.NewRealPlayPool(),
		ctx:              ctx,
		cancel:           cancel,
		streams:          make(map[livehub.StreamKey]*bridgeLiveStream),
	}
	h.openSource = h.defaultOpenSource
	return h
}

func (h *bridgeStreamHub) defaultOpenSource(ctx context.Context, dev config.Device, ch, stream int) (livehub.StreamSource, error) {
	switch dev.Vendor {
	case config.VendorDahua:
		// Native Dahua/KBVision DVRIP RealPlay (NO RTSP!). Shares one control
		// login per NVR across concurrent Path A channels with automatic
		// Path B (0x11) and KBVision port 8888 fallback.
		var dialOpts dahua.DialOptions
		if h.s != nil {
			dialOpts = h.s.dahuaDialOptions(dev, h.dialTimeout)
		}
		sess, usedPort, err := h.dahuaPool.Open(ctx, dev.Host, dev.Port, dev.Username, dev.Password, ch, stream, dialOpts)
		if err != nil {
			return nil, err
		}
		if dev.Port == 37777 && usedPort == 8888 && camera.OnDahuaPortFallback != nil && dev.ID != "" {
			camera.OnDahuaPortFallback(dev.ID, usedPort)
		}
		return sess, nil

	case config.VendorHikvision:
		rtspOpts := livehub.RTSPOptions{Username: dev.Username, Password: dev.Password}
		hikOpts := hik8000LiveOptions(dev)
		if h.s != nil {
			rtspOpts = h.s.rtspOptionsForDevice(dev)
			hikOpts = h.s.hik8000LiveOptionsForDevice(dev)
		}
		if dev.Port == hik8000.DefaultPort || dev.Port == hik8000.DefaultTLSPort {
			pCtx, pCancel := primaryAttemptContext(ctx, hikPrimaryMaxTimeout)
			src, hikErr := livehub.NewHik8000Source(pCtx, hikOpts, ch, stream)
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
			rtspSrc, rtspErr := livehub.NewRTSPSource(ctx, rtspURL, rtspOpts)
			if rtspErr == nil {
				return rtspSrc, nil
			}
			return nil, fmt.Errorf("hikvision live failed (hik8000: %w; rtsp: %w)", hikErr, rtspErr)
		}
		rtspURL, urlErr := buildVendorRTSPURL(dev, ch, stream)
		var rtspErr error
		if urlErr == nil {
			pCtx, pCancel := primaryAttemptContext(ctx, hikPrimaryMaxTimeout)
			rtspSrc, err := livehub.NewRTSPSource(pCtx, rtspURL, rtspOpts)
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
		hikSrc, hikErr := livehub.NewHik8000Source(ctx, hikOpts, ch, stream)
		if hikErr == nil {
			return hikSrc, nil
		}
		return nil, fmt.Errorf("hikvision live failed (rtsp: %w; hik8000: %w)", rtspErr, hikErr)

	case config.VendorTiandy, config.VendorRaysharp, config.VendorXiongmai, config.VendorTVT, config.VendorSeetong,
		config.VendorUniview, config.VendorTPLink, config.VendorONVIF:
		rtspURL, err := resolveVendorLiveRTSPURL(ctx, dev, ch, stream)
		if err != nil {
			return nil, err
		}
		rtspOpts := livehub.RTSPOptions{
			Username: dev.Username,
			Password: dev.Password,
		}
		if h.s != nil {
			rtspOpts = h.s.rtspOptionsForDevice(dev)
		}
		return livehub.NewRTSPSource(ctx, rtspURL, rtspOpts)

	default:
		return nil, fmt.Errorf("%w: %s", livehub.ErrUnsupportedVendor, dev.Vendor)
	}
}

func (h *bridgeStreamHub) Stats() (activeStreams, maxStreams int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.streams), h.maxStreams
}

func (h *bridgeStreamHub) Close() {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	h.closed = true
	h.cancel()
	active := make([]*bridgeLiveStream, 0, len(h.streams))
	for k, st := range h.streams {
		active = append(active, st)
		delete(h.streams, k)
	}
	h.mu.Unlock()

	for _, st := range active {
		<-st.dialDone
		st.stop()
	}
	h.activeWG.Wait()
	if h.dahuaPool != nil {
		h.dahuaPool.Close()
	}
}

func (h *bridgeStreamHub) Subscribe(
	ctx context.Context,
	dev config.Device,
	channel, stream int,
	audioEnabled bool,
) (*bridgeStreamSub, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	key := livehub.StreamKey{
		DeviceID: dev.ID,
		Channel:  channel,
		Stream:   stream,
	}

	const maxAttempts = 2
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}

		h.mu.Lock()
		if h.closed {
			h.mu.Unlock()
			return nil, errBridgeHubClosed
		}

		st, exists := h.streams[key]
		countedWaiter := false
		if !exists {
			if len(h.streams) >= h.maxStreams {
				h.mu.Unlock()
				return nil, errBridgeTooManyStreams
			}
			st = newBridgeLiveStream(h, key, dev)
			st.dialWaiters = 1
			countedWaiter = true
			h.streams[key] = st
			h.activeWG.Add(1)
			h.mu.Unlock()

			go h.dialStream(st)
		} else {
			select {
			case <-st.dialDone:
			default:
				st.dialWaiters++
				countedWaiter = true
			}
			h.mu.Unlock()
		}

		// Wait for upstream dial to finish (or caller cancellation).
		dialFinished := false
		select {
		case <-st.dialDone:
			dialFinished = true
		case <-ctx.Done():
		case <-h.ctx.Done():
		}

		h.mu.Lock()
		if !dialFinished {
			if countedWaiter && st.dialWaiters > 0 {
				st.dialWaiters--
			}
			// If dial actually raced and finished right now with 0 subscribers
			// and 0 remaining waiters, tear it down immediately!
			var orphan *bridgeLiveStream
			select {
			case <-st.dialDone:
				if st.dialErr == nil && h.streams[key] == st && st.dialWaiters == 0 && st.subCount() == 0 {
					delete(h.streams, key)
					orphan = st
				}
			default:
			}
			h.mu.Unlock()
			if orphan != nil {
				orphan.stop()
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, errBridgeHubClosed
		}

		if countedWaiter && st.dialWaiters > 0 {
			st.dialWaiters--
		}
		if h.closed {
			h.mu.Unlock()
			return nil, errBridgeHubClosed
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

		sub := &bridgeSubscriber{
			id:           h.nextSubID.Add(1),
			audioEnabled: audioEnabled,
			ch:           make(chan bridgeFrame, bridgeSubQueueSize),
		}
		if !st.attachSub(sub) {
			if h.streams[key] == st {
				delete(h.streams, key)
			}
			h.mu.Unlock()
			if ferr := st.getFatalErr(); ferr != nil {
				return nil, ferr
			}
			continue
		}
		h.mu.Unlock()

		return &bridgeStreamSub{
			hub:    h,
			stream: st,
			sub:    sub,
		}, nil
	}
	return nil, context.Canceled
}

func (h *bridgeStreamHub) dialStream(target *bridgeLiveStream) {
	defer h.activeWG.Done()
	dialCtx, dialCancel := context.WithTimeout(h.ctx, h.dialTimeout)
	src, err := h.openSource(dialCtx, target.dev, target.key.Channel, target.key.Stream)
	dialCancel()

	h.mu.Lock()
	if err != nil {
		target.dialErr = err
		if h.streams[target.key] == target {
			delete(h.streams, target.key)
		}
		close(target.dialDone)
		h.mu.Unlock()
		target.cancel()
		return
	}
	if h.closed || target.dialWaiters == 0 {
		// Hub closed or all waiting subscribers disconnected while dialing:
		// immediately release upstream source with zero leak.
		target.dialErr = context.Canceled
		if h.closed {
			target.dialErr = errBridgeHubClosed
		}
		if h.streams[target.key] == target {
			delete(h.streams, target.key)
		}
		close(target.dialDone)
		h.mu.Unlock()
		_ = src.Close()
		target.cancel()
		return
	}
	target.source = src
	target.start()
	close(target.dialDone)
	h.mu.Unlock()
}

func (h *bridgeStreamHub) unsubscribe(st *bridgeLiveStream, subID uint64) {
	h.mu.Lock()
	remaining, _ := st.detachSub(subID)
	shouldStop := false
	if remaining == 0 && st.dialWaiters == 0 && h.streams[st.key] == st {
		delete(h.streams, st.key)
		shouldStop = true
	}
	h.mu.Unlock()

	if shouldStop {
		st.stop()
	}
}

func (h *bridgeStreamHub) removeDeadStream(st *bridgeLiveStream) {
	h.mu.Lock()
	if h.streams[st.key] == st {
		delete(h.streams, st.key)
	}
	st.mu.Lock()
	if !st.stopped {
		st.stopped = true
		for id, sub := range st.subs {
			if !sub.closed {
				sub.closed = true
				close(sub.ch)
			}
			delete(st.subs, id)
		}
	}
	st.mu.Unlock()
	h.mu.Unlock()
	st.cancel()
}

func newBridgeLiveStream(h *bridgeStreamHub, key livehub.StreamKey, dev config.Device) *bridgeLiveStream {
	ctx, cancel := context.WithCancel(h.ctx)
	return &bridgeLiveStream{
		hub:      h,
		key:      key,
		dev:      dev,
		dialDone: make(chan struct{}),
		ctx:      ctx,
		cancel:   cancel,
		subs:     make(map[uint64]*bridgeSubscriber),
		keyReqCh: make(chan struct{}, 1),
	}
}

func (s *bridgeLiveStream) start() {
	s.hub.activeWG.Add(2)
	s.wg.Add(2)
	go s.pumpLoop()
	go s.keyFrameLoop()
}

func (s *bridgeLiveStream) stop() {
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		s.wg.Wait()
		return
	}
	s.stopped = true
	for id, sub := range s.subs {
		if !sub.closed {
			sub.closed = true
			close(sub.ch)
		}
		delete(s.subs, id)
	}
	src := s.source
	s.mu.Unlock()

	s.cancel()
	if src != nil {
		_ = src.Close()
	}
	s.wg.Wait()
}

func (s *bridgeLiveStream) subCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.subs)
}

func (s *bridgeLiveStream) attachSub(sub *bridgeSubscriber) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return false
	}
	s.subs[sub.id] = sub

	if s.gopValid && len(s.gop) > 0 {
		for _, bf := range s.gop {
			if bf.frame.Kind == dahua.FrameAudio && !sub.audioEnabled {
				continue
			}
			s.deliverLocked(sub, bf)
		}
	} else {
		sub.awaitingKey = true
		s.scheduleKeyFrameLocked()
	}
	return true
}

func (s *bridgeLiveStream) detachSub(id uint64) (remaining int, removed bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sub, ok := s.subs[id]
	if !ok {
		return len(s.subs), false
	}
	if !sub.closed {
		sub.closed = true
		close(sub.ch)
	}
	delete(s.subs, id)
	return len(s.subs), true
}

func (s *bridgeLiveStream) observedAAC() (bool, int, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sawAAC, s.aacSR, s.aacCh
}

func (s *bridgeLiveStream) getFatalErr() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.fatalErr
}

func (s *bridgeLiveStream) scheduleKeyFrameLocked() {
	if s.stopped {
		return
	}
	now := time.Now()
	if !s.lastKeyReq.IsZero() && now.Sub(s.lastKeyReq) < s.hub.keyFrameCooldown {
		return
	}
	s.lastKeyReq = now
	select {
	case s.keyReqCh <- struct{}{}:
	default:
	}
}

func (s *bridgeLiveStream) keyFrameLoop() {
	defer s.hub.activeWG.Done()
	defer s.wg.Done()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-s.keyReqCh:
			if s.source != nil {
				_ = s.source.MakeKeyFrame()
			}
		}
	}
}

func (s *bridgeLiveStream) pumpLoop() {
	defer s.hub.activeWG.Done()
	defer s.wg.Done()
	defer func() {
		if s.source != nil {
			_ = s.source.Close()
		}
	}()

	for {
		frame, err := s.source.ReadFrame(s.ctx)
		if err != nil {
			if s.ctx.Err() != nil {
				return
			}
			s.mu.Lock()
			if s.fatalErr == nil {
				s.fatalErr = err
			}
			s.mu.Unlock()
			s.hub.removeDeadStream(s)
			return
		}
		switch frame.Kind {
		case dahua.FrameVideo:
			s.handleVideoFrame(frame)
		case dahua.FrameAudio:
			s.handleAudioFrame(frame)
		}
	}
}

func (s *bridgeLiveStream) handleVideoFrame(frame dahua.MediaFrame) {
	if len(frame.Payload) == 0 {
		return
	}
	nalus := mpegts.SplitAnnexB(frame.Payload)
	if len(nalus) == 0 {
		return
	}

	var vc mpegts.VideoCodec
	switch frame.Codec {
	case dahua.CodecH264:
		vc = mpegts.VideoH264
	case dahua.CodecH265:
		vc = mpegts.VideoH265
	case dahua.CodecUnknown:
		vc = mpegts.InferVideoCodec(nalus)
		if vc == mpegts.VideoNone {
			vc = s.videoCodec
		}
	default:
		return
	}
	if vc == mpegts.VideoNone {
		return
	}

	var (
		hasVCL bool
		isIRAP bool
	)
	if s.videoCodec != mpegts.VideoNone && s.videoCodec != vc {
		s.vps, s.sps, s.pps = nil, nil, nil
		s.mu.Lock()
		s.gop = nil
		s.gopBytes = 0
		s.gopValid = false
		s.mu.Unlock()
	}
	s.videoCodec = vc

	if vc == mpegts.VideoH265 {
		for _, nalu := range nalus {
			if len(nalu) < 2 {
				continue
			}
			nt := (nalu[0] >> 1) & 0x3F
			switch nt {
			case 32:
				if !bytes.Equal(s.vps, nalu) {
					s.vps = append([]byte(nil), nalu...)
				}
			case 33:
				if !bytes.Equal(s.sps, nalu) {
					s.sps = append([]byte(nil), nalu...)
				}
			case 34:
				if !bytes.Equal(s.pps, nalu) {
					s.pps = append([]byte(nil), nalu...)
				}
			default:
				if nt <= 31 {
					hasVCL = true
					if nt >= 16 && nt <= 21 {
						isIRAP = true
					}
				}
			}
		}
	} else {
		for _, nalu := range nalus {
			if len(nalu) == 0 {
				continue
			}
			nt := nalu[0] & 0x1F
			switch nt {
			case 7:
				if !bytes.Equal(s.sps, nalu) {
					s.sps = append([]byte(nil), nalu...)
				}
			case 8:
				if !bytes.Equal(s.pps, nalu) {
					s.pps = append([]byte(nil), nalu...)
				}
			default:
				if nt >= 1 && nt <= 5 {
					hasVCL = true
					if nt == 5 {
						isIRAP = true
					}
				}
			}
		}
	}

	// Parameter-set-only packet: cache updated, wait for VCL slice.
	if !hasVCL {
		return
	}

	bf := bridgeFrame{
		frame:      frame,
		videoCodec: vc,
		isIDR:      frame.IsKeyframe || isIRAP,
		vps:        s.vps,
		sps:        s.sps,
		pps:        s.pps,
	}
	if !bf.hasValidParamSets() {
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return
	}

	if bf.isIDR {
		s.gop = s.gop[:0]
		s.gopBytes = 0
		s.gopValid = false
		if len(frame.Payload) <= bridgeMaxSingleIDRBytes {
			s.gop = append(s.gop, bf)
			s.gopBytes = len(frame.Payload)
			s.gopValid = true
		}
	} else if s.gopValid {
		if len(s.gop) < bridgeMaxGOPFrames && s.gopBytes+len(frame.Payload) <= bridgeMaxGOPBytes {
			s.gop = append(s.gop, bf)
			s.gopBytes += len(frame.Payload)
		} else {
			// Exceeded GOP cache budget: clear so new subscribers wait cleanly for next IDR.
			s.gop = s.gop[:0]
			s.gopBytes = 0
			s.gopValid = false
		}
	}

	for _, sub := range s.subs {
		s.deliverLocked(sub, bf)
	}
}

func (s *bridgeLiveStream) handleAudioFrame(frame dahua.MediaFrame) {
	// Cleanly drop G.711A/U/PCM/G.726 so FFmpeg -c:v copy never fails on
	// unsupported audio codecs in MPEG-TS / MP4.
	if frame.Codec != dahua.CodecAAC || len(frame.Payload) == 0 {
		return
	}

	sr := frame.SampleRate
	ch := frame.Channels
	if _, info, stripped := fmp4.StripADTS(frame.Payload); stripped {
		if info.SampleRate > 0 {
			sr = info.SampleRate
		}
		if info.Channels > 0 {
			ch = info.Channels
		}
	}
	if sr <= 0 {
		sr = 16000
	}
	if ch <= 0 {
		ch = 1
	}
	frame.SampleRate = sr
	frame.Channels = ch

	bf := bridgeFrame{frame: frame}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return
	}
	s.sawAAC = true
	s.aacSR = sr
	s.aacCh = ch

	if s.gopValid && len(s.gop) < bridgeMaxGOPFrames && s.gopBytes+len(frame.Payload) <= bridgeMaxGOPBytes {
		s.gop = append(s.gop, bf)
		s.gopBytes += len(frame.Payload)
	}

	for _, sub := range s.subs {
		if !sub.audioEnabled {
			continue
		}
		s.deliverLocked(sub, bf)
	}
}

func (s *bridgeLiveStream) deliverLocked(sub *bridgeSubscriber, bf bridgeFrame) {
	if sub.closed {
		return
	}
	if sub.awaitingKey {
		if bf.frame.Kind != dahua.FrameVideo || !bf.isIDR || !bf.hasValidParamSets() {
			return
		}
		sub.awaitingKey = false
	}
	select {
	case sub.ch <- bf:
	default:
		// Slow subscriber: drop and resync cleanly on next IDR without stalling upstream.
		sub.awaitingKey = true
	}
}

func parseBridgeChannelQuery(r *http.Request) (ch int, explicit bool, err error) {
	q := r.URL.Query()
	raw := strings.TrimSpace(q.Get("channel"))
	if raw == "" {
		raw = strings.TrimSpace(q.Get("ch"))
	}
	if raw == "" {
		return 0, false, nil
	}
	v, convErr := strconv.Atoi(raw)
	if convErr != nil || v < 0 {
		return 0, false, fmt.Errorf("invalid channel %q (must be >= 0)", raw)
	}
	return v, true, nil
}

func parseBridgeAudioQuery(raw string) (bool, error) {
	v := strings.ToLower(strings.TrimSpace(raw))
	switch v {
	case "", "1", "true", "yes":
		return true, nil
	case "0", "false", "no":
		return false, nil
	default:
		return false, fmt.Errorf("invalid audio %q (must be 0 or 1)", raw)
	}
}

func bridgeStreamErrorHTTPStatus(err error, dev config.Device, extraProxyURLs ...string) (int, string) {
	switch {
	case errors.Is(err, dahua.ErrAuthFailed),
		errors.Is(err, dahua.ErrAccountLocked),
		errors.Is(err, hik8000.ErrAuthFailed),
		errors.Is(err, hik8000.ErrUserLocked):
		return http.StatusForbidden, sanitizeBridgeError(err, dev, extraProxyURLs...)
	case errors.Is(err, dahua.ErrNoPermission):
		return http.StatusForbidden, "no permission for channel"
	case errors.Is(err, dahua.ErrNetForbidden):
		return http.StatusForbidden, "network live stream forbidden"
	case errors.Is(err, dahua.ErrChannelOffline):
		return http.StatusServiceUnavailable, "channel offline"
	case errors.Is(err, dahua.ErrInsufficientRes),
		errors.Is(err, dahua.ErrPreempted),
		errors.Is(err, dahua.ErrUserAlreadyLoggedIn),
		errors.Is(err, errBridgeTooManyStreams):
		return http.StatusServiceUnavailable, sanitizeBridgeError(err, dev, extraProxyURLs...)
	case errors.Is(err, context.DeadlineExceeded):
		return http.StatusGatewayTimeout, "upstream stream timeout"
	case errors.Is(err, errBridgeHubClosed):
		return http.StatusServiceUnavailable, "bridge shutting down"
	default:
		if err == nil {
			return http.StatusBadGateway, "upstream stream ended before first keyframe"
		}
		return http.StatusBadGateway, sanitizeBridgeError(err, dev, extraProxyURLs...)
	}
}

// handleBridgeStream serves GET /api/v1/bridge/stream:
// 24/7 zero-transcode MPEG-TS (default) or fMP4 live stream bridge for
// go-shinobi-ksp (-c:v copy) over native Dahua/KBVision DVRIP, Hikvision 8000,
// or RTSP sources.
func (s *Server) handleBridgeStream(w http.ResponseWriter, r *http.Request) {
	if !s.authorizeBridge(r) {
		writeErr(w, http.StatusUnauthorized, "unauthorized bridge key")
		return
	}
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if s.bridgeStream == nil {
		writeErr(w, http.StatusServiceUnavailable, "bridge live hub unavailable")
		return
	}

	q := r.URL.Query()
	idParam := strings.TrimSpace(q.Get("id"))
	midParam := strings.TrimSpace(q.Get("mid"))
	if idParam == "" && midParam == "" {
		writeErr(w, http.StatusBadRequest, "missing device id or mid")
		return
	}

	reqCh, hasExplicitCh, err := parseBridgeChannelQuery(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}

	streamIdx := 0
	if stRaw := strings.TrimSpace(q.Get("stream")); stRaw != "" {
		v, convErr := strconv.Atoi(stRaw)
		if convErr != nil || v < 0 || v > 3 {
			writeErr(w, http.StatusBadRequest, "invalid stream (must be 0..3)")
			return
		}
		streamIdx = v
	}

	format := strings.ToLower(strings.TrimSpace(q.Get("format")))
	if format == "" {
		format = "mpegts"
	}
	if format != "mpegts" && format != "fmp4" {
		writeErr(w, http.StatusBadRequest, "invalid format (must be mpegts or fmp4)")
		return
	}

	audioEnabled, err := parseBridgeAudioQuery(q.Get("audio"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}

	tgt, ok := s.resolveBridgeTarget(idParam, midParam, reqCh, hasExplicitCh)
	if !ok {
		writeErr(w, http.StatusNotFound, "camera/monitor not found in kspcam inventory")
		return
	}

	startTimeout := s.bridgeStream.firstIDRTimeout
	if startTimeout <= 0 {
		startTimeout = defaultBridgeFirstIDRTimeout
	}
	startCtx, startCancel := context.WithTimeout(r.Context(), startTimeout)

	sub, err := s.bridgeStream.Subscribe(startCtx, tgt.Source, tgt.Channel, streamIdx, audioEnabled)
	if err != nil {
		startCancel()
		if r.Context().Err() != nil {
			return
		}
		code, msg := bridgeStreamErrorHTTPStatus(err, tgt.Source, s.proxyConfig().URL)
		writeErr(w, code, msg)
		return
	}
	defer sub.Close()

	// Wait for the FIRST valid IDR keyframe (with SPS/PPS/VPS) BEFORE writing HTTP 200
	// so permission/offline/timeout errors return exact HTTP status codes.
	var (
		firstIDR bridgeFrame
		gotIDR   bool
		sawAAC   bool
		aacSR    int
		aacCh    int
	)
	for !gotIDR {
		select {
		case <-startCtx.Done():
			startCancel()
			if r.Context().Err() != nil {
				return
			}
			writeErr(w, http.StatusGatewayTimeout, "timeout waiting for first video keyframe")
			return

		case bf, open := <-sub.Frames():
			if !open {
				startCancel()
				if r.Context().Err() != nil {
					return
				}
				code, msg := bridgeStreamErrorHTTPStatus(sub.Err(), tgt.Source, s.proxyConfig().URL)
				writeErr(w, code, msg)
				return
			}
			if bf.frame.Kind == dahua.FrameAudio && bf.frame.Codec == dahua.CodecAAC {
				sawAAC = true
				aacSR = bf.frame.SampleRate
				aacCh = bf.frame.Channels
				continue
			}
			if bf.frame.Kind == dahua.FrameVideo && bf.isIDR && bf.hasValidParamSets() {
				firstIDR = bf
				gotIDR = true
			}
		}
	}
	startCancel()

	if obsAAC, obsSR, obsCh := sub.ObservedAAC(); obsAAC {
		sawAAC = true
		if obsSR > 0 {
			aacSR = obsSR
		}
		if obsCh > 0 {
			aacCh = obsCh
		}
	}

	rc := http.NewResponseController(w)
	flusher, _ := w.(http.Flusher)

	if format == "fmp4" {
		s.serveBridgeStreamFMP4(w, r, rc, flusher, tgt.Source, sub, firstIDR, audioEnabled, sawAAC, aacSR, aacCh)
		return
	}
	s.serveBridgeStreamMPEGTS(w, r, rc, flusher, sub, firstIDR, audioEnabled, sawAAC)
}

func (s *Server) serveBridgeStreamMPEGTS(
	w http.ResponseWriter,
	r *http.Request,
	rc *http.ResponseController,
	flusher http.Flusher,
	sub *bridgeStreamSub,
	firstIDR bridgeFrame,
	audioEnabled bool,
	sawAAC bool,
) {
	var outBuf bytes.Buffer
	tsMux := mpegts.NewMuxer(&outBuf, mpegts.Config{
		AudioEnabled: audioEnabled,
		DefaultFPS:   firstIDR.frame.FPS,
	})
	tsMux.SetVideoParams(firstIDR.videoCodec, firstIDR.vps, firstIDR.sps, firstIDR.pps)
	if audioEnabled && sawAAC {
		tsMux.EnableAudioAAC()
	}

	if err := tsMux.WriteVideo(firstIDR.videoCodec, firstIDR.frame.Payload, firstIDR.frame.TimestampMs, true); err != nil {
		writeErr(w, http.StatusBadGateway, "failed to mux first keyframe")
		return
	}

	w.Header().Set("Content-Type", "video/mp2t")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Kspcam-Video-Codec", firstIDR.videoCodec.String())
	w.WriteHeader(http.StatusOK)

	writeAndFlush := func() bool {
		if outBuf.Len() == 0 {
			return true
		}
		_ = rc.SetWriteDeadline(time.Now().Add(defaultBridgeWriteTimeout))
		_, werr := w.Write(outBuf.Bytes())
		outBuf.Reset()
		if werr != nil {
			return false
		}
		if flusher != nil {
			flusher.Flush()
		}
		return true
	}

	if !writeAndFlush() {
		return
	}

	// 24/7 continuous live loop — ends cleanly (EOF) on client disconnect or upstream close.
	for {
		select {
		case <-r.Context().Done():
			return
		case bf, open := <-sub.Frames():
			if !open {
				return
			}
			switch bf.frame.Kind {
			case dahua.FrameVideo:
				tsMux.SetVideoParams(bf.videoCodec, bf.vps, bf.sps, bf.pps)
				if err := tsMux.WriteVideo(bf.videoCodec, bf.frame.Payload, bf.frame.TimestampMs, bf.isIDR); err != nil {
					return
				}
				if !writeAndFlush() {
					return
				}
			case dahua.FrameAudio:
				if !audioEnabled || bf.frame.Codec != dahua.CodecAAC {
					continue
				}
				if err := tsMux.WriteAudioAAC(bf.frame.Payload, bf.frame.TimestampMs, bf.frame.SampleRate, bf.frame.Channels); err != nil {
					return
				}
				if !writeAndFlush() {
					return
				}
			}
		}
	}
}

func (s *Server) serveBridgeStreamFMP4(
	w http.ResponseWriter,
	r *http.Request,
	rc *http.ResponseController,
	flusher http.Flusher,
	dev config.Device,
	sub *bridgeStreamSub,
	firstIDR bridgeFrame,
	audioEnabled bool,
	sawAAC bool,
	aacSR int,
	aacCh int,
) {
	fm := fmp4.NewMuxer()
	var cfgErr error
	if firstIDR.videoCodec == mpegts.VideoH265 {
		cfgErr = fm.ConfigureVideoH265(firstIDR.vps, firstIDR.sps, firstIDR.pps, firstIDR.frame.FPS)
	} else {
		cfgErr = fm.ConfigureVideoH264(firstIDR.sps, firstIDR.pps, firstIDR.frame.FPS)
	}
	if cfgErr != nil {
		writeErr(w, http.StatusBadGateway, "failed to configure fMP4 video track")
		return
	}

	// If audio is enabled but no AAC arrived before the first IDR, peek briefly
	// (<=250ms) so ftyp+moov includes the audio track upfront without emitting
	// a second ftyp+moov mid-HTTP-stream.
	var buffered []bridgeFrame
	if audioEnabled && !sawAAC {
		peekTimer := time.NewTimer(bridgeFMP4AudioPeekWindow)
		peekDone := false
		for !peekDone {
			select {
			case <-r.Context().Done():
				peekTimer.Stop()
				return
			case <-peekTimer.C:
				peekDone = true
			case bf, open := <-sub.Frames():
				if !open {
					peekTimer.Stop()
					code, msg := bridgeStreamErrorHTTPStatus(sub.Err(), dev, s.proxyConfig().URL)
					writeErr(w, code, msg)
					return
				}
				buffered = append(buffered, bf)
				if bf.frame.Kind == dahua.FrameAudio && bf.frame.Codec == dahua.CodecAAC {
					sawAAC = true
					aacSR = bf.frame.SampleRate
					aacCh = bf.frame.Channels
					peekDone = true
				}
			}
		}
		peekTimer.Stop()
	}

	audioConfigured := false
	if audioEnabled && sawAAC {
		if aacSR <= 0 {
			aacSR = 16000
		}
		if aacCh <= 0 {
			aacCh = 1
		}
		if fm.ConfigureAudioAAC(fmp4.AudioConfig{SampleRate: aacSR, Channels: aacCh, ObjectType: 2}) == nil {
			audioConfigured = true
		}
	}

	initSeg, err := fm.InitSegment()
	if err != nil {
		writeErr(w, http.StatusBadGateway, "failed to build fMP4 init segment")
		return
	}

	firstChunk, _, _, err := fm.VideoSegment(firstIDR.frame.Payload, firstIDR.frame.TimestampMs, 0, true)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "failed to mux first fMP4 video segment")
		return
	}

	w.Header().Set("Content-Type", "video/mp4")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Kspcam-Video-Codec", firstIDR.videoCodec.String())
	w.WriteHeader(http.StatusOK)

	writeBytes := func(p []byte) bool {
		if len(p) == 0 {
			return true
		}
		_ = rc.SetWriteDeadline(time.Now().Add(defaultBridgeWriteTimeout))
		if _, werr := w.Write(p); werr != nil {
			return false
		}
		if flusher != nil {
			flusher.Flush()
		}
		return true
	}

	if !writeBytes(initSeg) || !writeBytes(firstChunk) {
		return
	}

	lastVideoMs := firstIDR.frame.TimestampMs
	initSPS, initPPS, initVPS := firstIDR.sps, firstIDR.pps, firstIDR.vps

	emitFrame := func(bf bridgeFrame) bool {
		switch bf.frame.Kind {
		case dahua.FrameVideo:
			// If SPS/PPS/VPS changes mid-stream, cleanly close (EOF) so client
			// reconnects with a fresh ftyp+moov instead of corrupting the stream.
			if bf.videoCodec != firstIDR.videoCodec ||
				!bytes.Equal(bf.sps, initSPS) ||
				!bytes.Equal(bf.pps, initPPS) ||
				!bytes.Equal(bf.vps, initVPS) {
				return false
			}
			var durMs int64
			if d := bf.frame.TimestampMs - lastVideoMs; d >= 10 && d <= 500 {
				durMs = d
			}
			lastVideoMs = bf.frame.TimestampMs
			chunk, _, _, merr := fm.VideoSegment(bf.frame.Payload, bf.frame.TimestampMs, durMs, bf.isIDR)
			if merr != nil {
				return true
			}
			return writeBytes(chunk)

		case dahua.FrameAudio:
			if !audioConfigured || bf.frame.Codec != dahua.CodecAAC {
				return true
			}
			chunk, _, merr := fm.AudioSegment(bf.frame.Payload, bf.frame.TimestampMs)
			if merr != nil {
				return true
			}
			return writeBytes(chunk)
		}
		return true
	}

	for _, bf := range buffered {
		if !emitFrame(bf) {
			return
		}
	}

	for {
		select {
		case <-r.Context().Done():
			return
		case bf, open := <-sub.Frames():
			if !open {
				return
			}
			if !emitFrame(bf) {
				return
			}
		}
	}
}
