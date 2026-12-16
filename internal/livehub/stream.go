package livehub

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/fmp4"
)

const maxGOPPackets = 64

type gopEntry struct {
	isKeyframe bool
	isVideo    bool
	fmp4Pkt    *Packet // nil for G.711 sidecar or non-fMP4 entries
	rawPkt     *Packet
	sidecarPkt *Packet // G.711A/U sent to both modes
	byteLen    int
}

type viewer struct {
	id          uint64
	mode        ViewerMode
	ch          chan Packet
	awaitingKey bool
	closed      bool
	dropped     atomic.Uint64
}

type liveStream struct {
	hub *Hub
	key StreamKey

	dialDone chan struct{}
	dialErr  error

	source StreamSource
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu         sync.Mutex
	viewers    map[uint64]*viewer
	idleTimer  *time.Timer
	idleSince  time.Time
	fatalErr   error
	stopped    bool
	lastKeyReq time.Time
	keyReqCh   chan struct{}

	// Muxer & cached startup state (owned by pump goroutine; snapshots guarded by mu)
	muxer       *fmp4.Muxer
	sps         []byte
	pps         []byte
	vps         []byte
	audioKind   dahua.CodecType
	audioSR     int
	audioCh     int
	lastVideoMS int64
	hasVideoMS  bool
	basePTSMs   int64
	basePTSSet  bool

	metaPkt      *Packet
	initFMP4Pkt  *Packet
	rawConfigPkt *Packet
	gop          []gopEntry
	gopBytes     int
	gopTruncated bool

	// Rolling throughput telemetry (guarded by mu)
	statWindowStart time.Time
	statFrames      uint64
	statBytes       uint64
	currentFPS      float64
	currentKbps     float64
}

func newLiveStream(h *Hub, key StreamKey) *liveStream {
	ctx, cancel := context.WithCancel(h.ctx)
	return &liveStream{
		hub:             h,
		key:             key,
		dialDone:        make(chan struct{}),
		ctx:             ctx,
		cancel:          cancel,
		viewers:         make(map[uint64]*viewer),
		keyReqCh:        make(chan struct{}, 1),
		muxer:           fmp4.NewMuxer(),
		statWindowStart: time.Now(),
	}
}

func (s *liveStream) maxGOPBytes() int {
	if s.key.Stream >= 1 && s.hub.cfg.MaxSubGOPBytes > 0 {
		return s.hub.cfg.MaxSubGOPBytes
	}
	return s.hub.cfg.MaxGOPBytes
}

func (s *liveStream) start() {
	s.wg.Add(2)
	go s.pumpLoop()
	go s.keyFrameLoop()
}

func (s *liveStream) stop() {
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		s.wg.Wait()
		return
	}
	s.stopped = true
	if s.idleTimer != nil {
		s.idleTimer.Stop()
		s.idleTimer = nil
	}
	s.idleSince = time.Time{}
	for id, v := range s.viewers {
		if !v.closed {
			v.closed = true
			close(v.ch)
		}
		delete(s.viewers, id)
	}
	src := s.source
	s.mu.Unlock()

	s.cancel()
	if src != nil {
		_ = src.Close()
	}
	s.wg.Wait()
}

func (s *liveStream) attachViewer(v *viewer) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return false
	}
	if s.idleTimer != nil {
		s.idleTimer.Stop()
		s.idleTimer = nil
	}
	s.idleSince = time.Time{}

	s.viewers[v.id] = v

	// Replay cached metadata + init/config + latest unbroken GOP (starting cleanly at IDR).
	if s.metaPkt != nil {
		s.deliverLocked(v, *s.metaPkt, false)
	}
	if v.mode == ModeRaw {
		if s.rawConfigPkt != nil {
			s.deliverLocked(v, *s.rawConfigPkt, false)
		}
	} else {
		if s.initFMP4Pkt != nil {
			s.deliverLocked(v, *s.initFMP4Pkt, false)
		}
	}

	if len(s.gop) > 0 && !s.gopTruncated && len(s.gop)+8 <= cap(v.ch) {
		for _, entry := range s.gop {
			if entry.sidecarPkt != nil {
				s.deliverLocked(v, *entry.sidecarPkt, false)
				continue
			}
			if v.mode == ModeRaw && entry.rawPkt != nil {
				s.deliverLocked(v, *entry.rawPkt, entry.isVideo)
			} else if v.mode == ModeFMP4 && entry.fmp4Pkt != nil {
				s.deliverLocked(v, *entry.fmp4Pkt, entry.isVideo)
			}
		}
	} else {
		// No complete unbroken GOP cached (or GOP exceeded buffer); wait for next IDR keyframe.
		v.awaitingKey = true
	}

	s.scheduleKeyFrameLocked()
	return true
}

func (s *liveStream) detachViewer(id uint64) (remaining int, removed bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.viewers[id]
	if !ok {
		return len(s.viewers), false
	}
	if !v.closed {
		v.closed = true
		close(v.ch)
	}
	delete(s.viewers, id)
	return len(s.viewers), true
}

func (s *liveStream) viewerCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.viewers)
}

func (s *liveStream) requestKeyFrame() {
	s.mu.Lock()
	s.scheduleKeyFrameLocked()
	s.mu.Unlock()
}

func (s *liveStream) scheduleKeyFrameLocked() {
	if s.stopped {
		return
	}
	now := time.Now()
	if !s.lastKeyReq.IsZero() && now.Sub(s.lastKeyReq) < s.hub.cfg.KeyFrameCooldown {
		return
	}
	s.lastKeyReq = now
	select {
	case s.keyReqCh <- struct{}{}:
	default:
	}
}

func (s *liveStream) keyFrameLoop() {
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

func (s *liveStream) pumpLoop() {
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
			s.handleUpstreamError(err)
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

func (s *liveStream) getFatalErr() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.fatalErr
}

func (s *liveStream) handleUpstreamError(err error) {
	code := "stream_error"
	switch {
	case errors.Is(err, io.EOF):
		code = "stream_eof"
	case errors.Is(err, dahua.ErrEncryptedStream):
		code = "encrypted_stream"
	case errors.Is(err, dahua.ErrChannelOffline):
		code = "channel_offline"
	case errors.Is(err, dahua.ErrNoPermission):
		code = "no_permission"
	}
	payload, _ := json.Marshal(map[string]string{
		"type":    "error",
		"code":    code,
		"message": err.Error(),
	})
	errPkt := Packet{IsText: true, IsControl: true, Payload: payload}

	s.mu.Lock()
	if s.fatalErr == nil {
		s.fatalErr = err
	}
	for _, v := range s.viewers {
		s.deliverLocked(v, errPkt, false)
	}
	s.mu.Unlock()

	s.hub.removeDeadStream(s)
}

func (s *liveStream) handleVideoFrame(frame dahua.MediaFrame) {
	if len(frame.Payload) == 0 {
		return
	}
	codec := frame.Codec
	if codec == dahua.CodecUnknown {
		if vps, sps, _ := fmp4.ExtractH265ParamSets(frame.Payload); len(vps) > 0 && len(sps) > 0 {
			codec = dahua.CodecH265
		} else if sps, pps := fmp4.ExtractH264ParamSets(frame.Payload); len(sps) > 0 && len(pps) > 0 {
			codec = dahua.CodecH264
		}
	}

	reconfigured := false
	switch codec {
	case dahua.CodecH264:
		if sps, pps := fmp4.ExtractH264ParamSets(frame.Payload); len(sps) > 0 && len(pps) > 0 {
			if !s.muxer.Ready() || !fmp4.SameH264SPSDecoderConfig(s.sps, sps) || !bytes.Equal(s.pps, pps) {
				spss, ppss := fmp4.ExtractAllH264ParamSets(frame.Payload)
				if err := s.muxer.ConfigureVideoH264Multi(spss, ppss, frame.FPS); err == nil {
					s.sps = sps
					s.pps = pps
					s.vps = nil
					reconfigured = true
				}
			}
		}
	case dahua.CodecH265:
		if vps, sps, pps := fmp4.ExtractH265ParamSets(frame.Payload); len(vps) > 0 && len(sps) > 0 && len(pps) > 0 {
			if !s.muxer.Ready() || !bytes.Equal(s.vps, vps) || !fmp4.SameH265SPSDecoderConfig(s.sps, sps) || !bytes.Equal(s.pps, pps) {
				vpss, spss, ppss := fmp4.ExtractAllH265ParamSets(frame.Payload)
				if err := s.muxer.ConfigureVideoH265Multi(vpss, spss, ppss, frame.FPS); err == nil {
					s.vps = vps
					s.sps = sps
					s.pps = pps
					reconfigured = true
				}
			}
		}
	default:
		return
	}

	if !s.muxer.Ready() {
		return
	}

	var durMs int64
	if s.hasVideoMS {
		d := frame.TimestampMs - s.lastVideoMS
		if d >= 10 && d <= 500 {
			durMs = d
		}
	}
	s.lastVideoMS = frame.TimestampMs
	s.hasVideoMS = true

	fmp4Chunk, sample, isKey, err := s.muxer.VideoSegment(frame.Payload, frame.TimestampMs, durMs, frame.IsKeyframe)
	if err != nil {
		return
	}

	ptsUs := s.relativePTSUs(frame.TimestampMs)
	fmp4Pkt := Packet{
		IsKeyframe: isKey,
		Payload:    makeTagPayload(TagFMP4Chunk, fmp4Chunk),
	}
	rawTag := TagRawVideoDelta
	if isKey {
		rawTag = TagRawVideoKey
	}
	rawPkt := Packet{
		IsKeyframe: isKey,
		Payload:    makeTagPTSPayload(rawTag, ptsUs, sample),
	}

	var newMeta, newInit, newRawCfg *Packet
	if reconfigured {
		newMeta, newInit, newRawCfg = s.buildConfigPackets()
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return
	}

	if reconfigured {
		s.metaPkt = newMeta
		s.initFMP4Pkt = newInit
		s.rawConfigPkt = newRawCfg
		s.broadcastConfigLocked(newMeta, newInit, newRawCfg)
	}

	// Update GOP cache starting at latest IDR keyframe (strictly bounded <= MaxGOPBytes).
	// If a long GOP (e.g. 200-frame 8s HD GOP) exceeds bounds, mark gopTruncated and
	// clear the partial prefix so late joiners wait cleanly for a fresh IDR rather
	// than receiving a torn half-GOP with missing mid-GOP P-frames.
	entryBytes := len(fmp4Pkt.Payload) + len(rawPkt.Payload)
	if isKey {
		s.gop = s.gop[:0]
		s.gopBytes = 0
		s.gopTruncated = false
	}
	if isKey || (len(s.gop) > 0 && !s.gopTruncated) {
		if len(s.gop) < maxGOPPackets && s.gopBytes+entryBytes <= s.maxGOPBytes() {
			fp := fmp4Pkt
			rp := rawPkt
			s.gop = append(s.gop, gopEntry{
				isKeyframe: isKey,
				isVideo:    true,
				fmp4Pkt:    &fp,
				rawPkt:     &rp,
				byteLen:    entryBytes,
			})
			s.gopBytes += entryBytes
		} else {
			s.gop = s.gop[:0]
			s.gopBytes = 0
			s.gopTruncated = true
		}
	}

	s.recordStatsLocked(true, len(sample))

	for _, v := range s.viewers {
		if v.mode == ModeRaw {
			s.deliverLocked(v, rawPkt, true)
		} else {
			s.deliverLocked(v, fmp4Pkt, true)
		}
	}
}

func (s *liveStream) handleAudioFrame(frame dahua.MediaFrame) {
	if len(frame.Payload) == 0 {
		return
	}
	ptsUs := s.relativePTSUs(frame.TimestampMs)

	switch frame.Codec {
	case dahua.CodecG711A, dahua.CodecG711U:
		tag := TagG711A
		if frame.Codec == dahua.CodecG711U {
			tag = TagG711U
		}
		metaChanged := false
		if s.audioKind != frame.Codec {
			s.audioKind = frame.Codec
			s.audioSR = frame.SampleRate
			if s.audioSR <= 0 {
				s.audioSR = 8000
			}
			s.audioCh = frame.Channels
			if s.audioCh <= 0 {
				s.audioCh = 1
			}
			metaChanged = s.muxer.Ready()
		}

		pkt := Packet{Payload: makeTagPTSPayload(tag, ptsUs, frame.Payload)}
		var newMeta, newInit, newRawCfg *Packet
		if metaChanged {
			newMeta, newInit, newRawCfg = s.buildConfigPackets()
		}

		s.mu.Lock()
		defer s.mu.Unlock()
		if s.stopped {
			return
		}
		if metaChanged && newMeta != nil {
			s.metaPkt = newMeta
			s.rawConfigPkt = newRawCfg
			for _, v := range s.viewers {
				s.deliverLocked(v, *newMeta, false)
			}
		}
		_ = newInit
		s.recordStatsLocked(false, len(frame.Payload))
		for _, v := range s.viewers {
			s.deliverLocked(v, pkt, false)
		}

	case dahua.CodecAAC:
		_, adtsInfo, stripped := fmp4.StripADTS(frame.Payload)
		sr := frame.SampleRate
		ch := frame.Channels
		objType := 2
		if stripped {
			if adtsInfo.SampleRate > 0 {
				sr = adtsInfo.SampleRate
			}
			if adtsInfo.Channels > 0 {
				ch = adtsInfo.Channels
			}
			if adtsInfo.ObjectType > 0 {
				objType = adtsInfo.ObjectType
			}
		}
		if sr <= 0 {
			sr = 16000
		}
		if ch <= 0 {
			ch = 1
		}

		audioAdded := false
		if !s.muxer.TrackInfo().HasAudio {
			if err := s.muxer.ConfigureAudioAAC(fmp4.AudioConfig{
				SampleRate: sr,
				Channels:   ch,
				ObjectType: objType,
			}); err != nil {
				return
			}
			s.audioKind = dahua.CodecAAC
			s.audioSR = sr
			s.audioCh = ch
			audioAdded = s.muxer.Ready()
		}

		if !s.muxer.Ready() {
			return
		}

		fmp4Chunk, rawAAC, err := s.muxer.AudioSegment(frame.Payload, frame.TimestampMs)
		if err != nil {
			return
		}
		fmp4Pkt := Packet{Payload: makeTagPayload(TagFMP4Chunk, fmp4Chunk)}
		rawPkt := Packet{Payload: makeTagPTSPayload(TagRawAAC, ptsUs, rawAAC)}

		var newMeta, newInit, newRawCfg *Packet
		if audioAdded {
			newMeta, newInit, newRawCfg = s.buildConfigPackets()
		}

		s.mu.Lock()
		defer s.mu.Unlock()
		if s.stopped {
			return
		}

		if audioAdded {
			s.metaPkt = newMeta
			s.initFMP4Pkt = newInit
			s.rawConfigPkt = newRawCfg
			s.broadcastConfigLocked(newMeta, newInit, newRawCfg)
			// Replay cached video IDR/GOP after upgraded 2-track init segment so
			// MSE viewers restarting SourceBuffer immediately decode from IDR.
			if !s.gopTruncated {
				for _, entry := range s.gop {
					if entry.fmp4Pkt != nil {
						for _, v := range s.viewers {
							if v.mode == ModeFMP4 {
								s.deliverLocked(v, *entry.fmp4Pkt, entry.isVideo)
							}
						}
					}
				}
			}
		}

		entryBytes := len(fmp4Pkt.Payload) + len(rawPkt.Payload)
		if len(s.gop) > 0 && !s.gopTruncated && len(s.gop) < maxGOPPackets && s.gopBytes+entryBytes <= s.maxGOPBytes() {
			fp := fmp4Pkt
			rp := rawPkt
			s.gop = append(s.gop, gopEntry{
				fmp4Pkt: &fp,
				rawPkt:  &rp,
				byteLen: entryBytes,
			})
			s.gopBytes += entryBytes
		}

		s.recordStatsLocked(false, len(rawAAC))
		for _, v := range s.viewers {
			if v.mode == ModeRaw {
				s.deliverLocked(v, rawPkt, false)
			} else {
				s.deliverLocked(v, fmp4Pkt, false)
			}
		}
	}
}

func (s *liveStream) buildConfigPackets() (metaPkt, initFMP4Pkt, rawCfgPkt *Packet) {
	ti := s.muxer.TrackInfo()
	initBytes, err := s.muxer.InitSegment()
	if err != nil {
		return nil, nil, nil
	}

	audioCodec := ""
	audioMIME := ""
	sr := s.audioSR
	ch := s.audioCh
	if ti.HasAudio {
		audioCodec = "AAC"
		audioMIME = ti.AudioCodec
		sr = ti.SampleRate
		ch = ti.Channels
	} else if s.audioKind == dahua.CodecG711A || s.audioKind == dahua.CodecG711U {
		audioCodec = s.audioKind.String()
	}

	var transport string
	if tr, ok := s.source.(TransportReporter); ok {
		transport = tr.Transport()
	} else if _, ok := s.source.(*dahua.RealPlaySession); ok {
		transport = "dvrip"
	}

	meta := StreamMeta{
		Type:        "meta",
		Codec:       ti.VideoCodec.String(),
		CodecString: ti.CodecString,
		Width:       ti.Width,
		Height:      ti.Height,
		FPS:         ti.FPS,
		AudioCodec:  audioCodec,
		AudioMIME:   audioMIME,
		SampleRate:  sr,
		Channels:    ch,
		Stream:      s.key.Stream,
		Channel:     s.key.Channel,
		Transport:   transport,
	}
	metaJSON, _ := json.Marshal(meta)
	metaPkt = &Packet{IsText: true, IsControl: true, Payload: metaJSON}

	initFMP4Pkt = &Packet{IsControl: true, Payload: makeTagPayload(TagFMP4Init, initBytes)}

	rawCfg := RawConfig{
		VideoCodec:        ti.CodecString,
		DescriptionBase64: base64.StdEncoding.EncodeToString(ti.VideoConfig),
		Width:             ti.Width,
		Height:            ti.Height,
		AudioCodec:        audioMIME,
		SampleRate:        sr,
		Channels:          ch,
	}
	rawJSON, _ := json.Marshal(rawCfg)
	rawCfgPkt = &Packet{IsControl: true, Payload: makeTagPayload(TagRawConfig, rawJSON)}
	return metaPkt, initFMP4Pkt, rawCfgPkt
}

func (s *liveStream) broadcastConfigLocked(metaPkt, initFMP4Pkt, rawCfgPkt *Packet) {
	for _, v := range s.viewers {
		if metaPkt != nil {
			s.deliverLocked(v, *metaPkt, false)
		}
		if v.mode == ModeRaw {
			if rawCfgPkt != nil {
				s.deliverLocked(v, *rawCfgPkt, false)
			}
		} else if initFMP4Pkt != nil {
			s.deliverLocked(v, *initFMP4Pkt, false)
		}
	}
}

func (s *liveStream) deliverLocked(v *viewer, pkt Packet, isVideo bool) {
	if v.closed {
		return
	}
	if !pkt.IsControl && v.awaitingKey {
		if !isVideo || !pkt.IsKeyframe {
			v.dropped.Add(1)
			return
		}
		v.awaitingKey = false
	}

	select {
	case v.ch <- pkt:
	default:
		if pkt.IsControl {
			// Control packets (meta / init / fatal error) must not be silently lost
			// behind stale media frames: evict one queued item and retry once.
			select {
			case evicted := <-v.ch:
				if !evicted.IsControl {
					v.dropped.Add(1)
					if len(evicted.Payload) > 0 && evicted.Payload[0] != TagG711A && evicted.Payload[0] != TagG711U && evicted.Payload[0] != TagRawAAC {
						v.awaitingKey = true
					}
				}
			default:
			}
			select {
			case v.ch <- pkt:
				return
			default:
			}
		}
		// Viewer queue full: never stall upstream or other viewers.
		// Dropping a sidecar/audio packet must NEVER trigger awaitingKey and drop
		// subsequent video frames for an entire 2-8s GOP!
		v.dropped.Add(1)
		if !pkt.IsControl && isVideo {
			if !v.awaitingKey {
				v.awaitingKey = true
				s.scheduleKeyFrameLocked()
			}
		}
	}
}

func (s *liveStream) relativePTSUs(tsMs int64) uint64 {
	if !s.basePTSSet {
		s.basePTSSet = true
		s.basePTSMs = tsMs
	}
	diff := tsMs - s.basePTSMs
	if diff < 0 {
		diff = 0
	}
	return uint64(diff) * 1000
}

func (s *liveStream) recordStatsLocked(isVideo bool, nBytes int) {
	if isVideo {
		s.statFrames++
	}
	s.statBytes += uint64(nBytes)
	elapsed := time.Since(s.statWindowStart).Seconds()
	if elapsed >= 1.0 {
		s.currentFPS = float64(s.statFrames) / elapsed
		s.currentKbps = (float64(s.statBytes) * 8.0) / (elapsed * 1000.0)
		s.statWindowStart = time.Now()
		s.statFrames = 0
		s.statBytes = 0
	}
}

func (s *liveStream) stats(v *viewer) StreamStats {
	s.mu.Lock()
	fps := s.currentFPS
	kbps := s.currentKbps
	vc := len(s.viewers)
	stream := s.key.Stream
	s.mu.Unlock()
	var dropped uint64
	if v != nil {
		dropped = v.dropped.Load()
	}
	return StreamStats{
		FPS:     fps,
		Kbps:    kbps,
		Viewers: vc,
		Dropped: dropped,
		Stream:  stream,
	}
}

func makeTagPayload(tag byte, data []byte) []byte {
	out := make([]byte, 1+len(data))
	out[0] = tag
	copy(out[1:], data)
	return out
}

func makeTagPTSPayload(tag byte, ptsUs uint64, data []byte) []byte {
	out := make([]byte, 9+len(data))
	out[0] = tag
	binary.BigEndian.PutUint64(out[1:9], ptsUs)
	copy(out[9:], data)
	return out
}
