package livehub

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
)

const (
	testH265KeyB64 = "AAAAAUABDAH//wFgAAADAJAAAAMAAAMAPJKAkAAAAAFCAQEBYAAAAwCQAAADAAADADygCggLn3lkqSTK8BaAgAAAAwCAAAAMhAAAAAFEAcFytGJAAAAAASgBrx1lqiD3z4D/8cwfyYR9+La6+s1htePBAi3gqBeWA0xOGp7QkwAAAwAkwAAUwAAAAwAAAwAKCA=="
	testH265PB64   = "AAAAAQIB0Al+EMY62nD5iTrzkhnLlK0ugA=="
	testADTS0B64   = "//FgQAOf/N4CAExhdmM2MC4zMS4xMDIAAjBADg=="
)

func mustDecodeB64(t *testing.T, s string) []byte {
	t.Helper()
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		t.Fatalf("decode base64: %v", err)
	}
	return b
}

type mockSource struct {
	frames     chan dahua.MediaFrame
	closed     chan struct{}
	closeOnce  sync.Once
	keyReqs    atomic.Int32
	closeCount atomic.Int32
}

func newMockSource() *mockSource {
	return &mockSource{
		frames: make(chan dahua.MediaFrame, 64),
		closed: make(chan struct{}),
	}
}

func (m *mockSource) ReadFrame(ctx context.Context) (dahua.MediaFrame, error) {
	select {
	case <-ctx.Done():
		return dahua.MediaFrame{}, ctx.Err()
	case <-m.closed:
		return dahua.MediaFrame{}, context.Canceled
	case f, ok := <-m.frames:
		if !ok {
			return dahua.MediaFrame{}, context.Canceled
		}
		return f, nil
	}
}

func (m *mockSource) MakeKeyFrame() error {
	m.keyReqs.Add(1)
	return nil
}

func (m *mockSource) Close() error {
	m.closeOnce.Do(func() {
		m.closeCount.Add(1)
		close(m.closed)
	})
	return nil
}

func waitPacket(t *testing.T, ch <-chan Packet) Packet {
	t.Helper()
	select {
	case p, ok := <-ch:
		if !ok {
			t.Fatal("subscription channel closed unexpectedly")
		}
		return p
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for packet")
		return Packet{}
	}
}

func TestFanOutSingleUpstreamAndGOPReplay(t *testing.T) {
	h265Key := mustDecodeB64(t, testH265KeyB64)
	h265P := mustDecodeB64(t, testH265PB64)
	adts := mustDecodeB64(t, testADTS0B64)

	var dialCount atomic.Int32
	src := newMockSource()

	hub := New(func(ctx context.Context, key StreamKey) (StreamSource, error) {
		dialCount.Add(1)
		return src, nil
	}, Config{
		MaxStreams:       4,
		MaxTotalViewers:  16,
		IdleGrace:        200 * time.Millisecond,
		KeyFrameCooldown: 2 * time.Second,
	})
	defer hub.Close()

	key := StreamKey{DeviceID: "cam-1", Channel: 0, Stream: 1}

	// 5 concurrent subscribers share 1 upstream camera connection.
	var wg sync.WaitGroup
	subs := make([]*Subscription, 5)
	errs := make([]error, 5)
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			mode := ModeFMP4
			if idx == 4 {
				mode = ModeRaw
			}
			subs[idx], errs[idx] = hub.Subscribe(context.Background(), key, mode)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("sub %d failed: %v", i, err)
		}
	}
	if got := dialCount.Load(); got != 1 {
		t.Fatalf("expected exactly 1 upstream dial for 5 viewers, got %d", got)
	}

	// Wait briefly for MakeKeyFrame debounce to settle; 5 rapid joins -> 1 keyframe request.
	time.Sleep(30 * time.Millisecond)
	if kr := src.keyReqs.Load(); kr != 1 {
		t.Fatalf("expected rate-limited 1 MakeKeyFrame call, got %d", kr)
	}

	// Push AAC first (so init segment immediately has both H.265 + AAC tracks), then IDR + P.
	src.frames <- dahua.MediaFrame{Kind: dahua.FrameAudio, Codec: dahua.CodecAAC, SampleRate: 16000, Channels: 1, TimestampMs: 1000, Payload: adts}
	src.frames <- dahua.MediaFrame{Kind: dahua.FrameVideo, Codec: dahua.CodecH265, IsKeyframe: true, FPS: 25, TimestampMs: 1000, Payload: h265Key}
	src.frames <- dahua.MediaFrame{Kind: dahua.FrameVideo, Codec: dahua.CodecH265, IsKeyframe: false, FPS: 25, TimestampMs: 1040, Payload: h265P}
	src.frames <- dahua.MediaFrame{Kind: dahua.FrameAudio, Codec: dahua.CodecAAC, SampleRate: 16000, Channels: 1, TimestampMs: 1064, Payload: adts}

	// Verify fMP4 viewer 0 receives: meta (text), 0x01 init, 0x02 IDR, 0x02 P, 0x02 AAC.
	pMeta := waitPacket(t, subs[0].Packets())
	if !pMeta.IsText {
		t.Fatalf("expected meta text packet first, got binary tag 0x%02x", pMeta.Payload[0])
	}
	var meta StreamMeta
	if err := json.Unmarshal(pMeta.Payload, &meta); err != nil {
		t.Fatalf("unmarshal meta: %v", err)
	}
	if meta.Codec != "H.265" || meta.Width != 320 || meta.Height != 180 || meta.AudioCodec != "AAC" {
		t.Fatalf("unexpected meta: %+v", meta)
	}

	pInit := waitPacket(t, subs[0].Packets())
	if pInit.IsText || pInit.Payload[0] != TagFMP4Init {
		t.Fatalf("expected TagFMP4Init (0x01), got text=%v tag=0x%02x", pInit.IsText, pInit.Payload[0])
	}
	pKey := waitPacket(t, subs[0].Packets())
	if pKey.Payload[0] != TagFMP4Chunk || !pKey.IsKeyframe {
		t.Fatalf("expected keyframe TagFMP4Chunk, got tag=0x%02x key=%v", pKey.Payload[0], pKey.IsKeyframe)
	}
	pDelta := waitPacket(t, subs[0].Packets())
	if pDelta.Payload[0] != TagFMP4Chunk || pDelta.IsKeyframe {
		t.Fatalf("expected delta TagFMP4Chunk, got tag=0x%02x key=%v", pDelta.Payload[0], pDelta.IsKeyframe)
	}
	pAudio := waitPacket(t, subs[0].Packets())
	if pAudio.Payload[0] != TagFMP4Chunk {
		t.Fatalf("expected audio TagFMP4Chunk, got tag=0x%02x", pAudio.Payload[0])
	}

	// Verify Raw WebCodecs viewer 4 receives: meta, 0x10 RawConfig, 0x11 Key, 0x12 Delta, 0x13 RawAAC.
	_ = waitPacket(t, subs[4].Packets()) // meta
	pRawCfg := waitPacket(t, subs[4].Packets())
	if pRawCfg.Payload[0] != TagRawConfig {
		t.Fatalf("expected TagRawConfig (0x10), got 0x%02x", pRawCfg.Payload[0])
	}
	var rc RawConfig
	if err := json.Unmarshal(pRawCfg.Payload[1:], &rc); err != nil || rc.DescriptionBase64 == "" || rc.Width != 320 {
		t.Fatalf("invalid raw config: %+v err=%v", rc, err)
	}
	if pk := waitPacket(t, subs[4].Packets()); pk.Payload[0] != TagRawVideoKey {
		t.Fatalf("expected TagRawVideoKey (0x11), got 0x%02x", pk.Payload[0])
	}
	if pd := waitPacket(t, subs[4].Packets()); pd.Payload[0] != TagRawVideoDelta {
		t.Fatalf("expected TagRawVideoDelta (0x12), got 0x%02x", pd.Payload[0])
	}
	if pa := waitPacket(t, subs[4].Packets()); pa.Payload[0] != TagRawAAC {
		t.Fatalf("expected TagRawAAC (0x13), got 0x%02x", pa.Payload[0])
	}

	// Late joiner (viewer 6) MUST immediately receive cached meta + init + GOP without any new upstream frames!
	lateSub, err := hub.Subscribe(context.Background(), key, ModeFMP4)
	if err != nil {
		t.Fatalf("late subscribe: %v", err)
	}
	if !waitPacket(t, lateSub.Packets()).IsText {
		t.Fatal("late joiner missing cached meta")
	}
	if p := waitPacket(t, lateSub.Packets()); p.Payload[0] != TagFMP4Init {
		t.Fatalf("late joiner missing cached 0x01 init, got 0x%02x", p.Payload[0])
	}
	if p := waitPacket(t, lateSub.Packets()); p.Payload[0] != TagFMP4Chunk || !p.IsKeyframe {
		t.Fatalf("late joiner missing cached IDR frame, got tag=0x%02x key=%v", p.Payload[0], p.IsKeyframe)
	}

	for _, s := range subs {
		s.Close()
	}
	lateSub.Close()
}

func TestSlowViewerDoesNotStallFastViewerAndResumesOnIDR(t *testing.T) {
	h265Key := mustDecodeB64(t, testH265KeyB64)
	h265P := mustDecodeB64(t, testH265PB64)

	src := newMockSource()
	hub := New(func(ctx context.Context, key StreamKey) (StreamSource, error) {
		return src, nil
	}, Config{
		ViewerQueueSize: 4,
		IdleGrace:       50 * time.Millisecond,
	})
	defer hub.Close()

	key := StreamKey{DeviceID: "cam-slow", Channel: 0, Stream: 1}
	fastSub, err := hub.Subscribe(context.Background(), key, ModeFMP4)
	if err != nil {
		t.Fatalf("fast sub: %v", err)
	}
	defer fastSub.Close()

	slowSub, err := hub.Subscribe(context.Background(), key, ModeFMP4)
	if err != nil {
		t.Fatalf("slow sub: %v", err)
	}
	defer slowSub.Close()

	// Drain fast viewer concurrently while slow viewer reads NOTHING.
	fastAck := make(chan struct{}, 32)
	var fastCount atomic.Int32
	doneFast := make(chan struct{})
	go func() {
		defer close(doneFast)
		for p := range fastSub.Packets() {
			if !p.IsText && p.Payload[0] == TagFMP4Chunk {
				fastCount.Add(1)
				fastAck <- struct{}{}
			}
		}
	}()

	// Send 1 IDR + 18 P-frames, confirming fast viewer receives every single frame
	// immediately even while slow viewer's 4-slot queue is completely full.
	src.frames <- dahua.MediaFrame{Kind: dahua.FrameVideo, Codec: dahua.CodecH265, IsKeyframe: true, FPS: 25, TimestampMs: 0, Payload: h265Key}
	select {
	case <-fastAck:
	case <-time.After(time.Second):
		t.Fatal("fast viewer stalled on IDR")
	}
	for i := 1; i <= 18; i++ {
		src.frames <- dahua.MediaFrame{Kind: dahua.FrameVideo, Codec: dahua.CodecH265, IsKeyframe: false, FPS: 25, TimestampMs: int64(i * 40), Payload: h265P}
		select {
		case <-fastAck:
		case <-time.After(time.Second):
			t.Fatalf("fast viewer stalled on P-frame %d", i)
		}
	}
	if got := fastCount.Load(); got != 19 {
		t.Fatalf("fast viewer expected 19 chunks without stalling, got %d", got)
	}
	if slowSub.Stats().Dropped == 0 {
		t.Fatal("expected slow viewer to have dropped packets while queue was full")
	}

	// Now drain slow viewer's stale buffer and send a fresh IDR -> slow viewer must cleanly resume!
	for len(slowSub.Packets()) > 0 {
		<-slowSub.Packets()
	}
	src.frames <- dahua.MediaFrame{Kind: dahua.FrameVideo, Codec: dahua.CodecH265, IsKeyframe: false, FPS: 25, TimestampMs: 760, Payload: h265P}
	src.frames <- dahua.MediaFrame{Kind: dahua.FrameVideo, Codec: dahua.CodecH265, IsKeyframe: true, FPS: 25, TimestampMs: 800, Payload: h265Key}

	resumed := waitPacket(t, slowSub.Packets())
	if !resumed.IsKeyframe {
		t.Fatalf("slow viewer should drop P-frame and resume cleanly on next IDR keyframe")
	}

	fastSub.Close()
	<-doneFast
}

func TestIdleGracePeriodAndRejoin(t *testing.T) {
	src := newMockSource()
	var dials atomic.Int32
	hub := New(func(ctx context.Context, key StreamKey) (StreamSource, error) {
		dials.Add(1)
		return src, nil
	}, Config{
		IdleGrace: 120 * time.Millisecond,
	})
	defer hub.Close()

	key := StreamKey{DeviceID: "cam-idle", Channel: 0, Stream: 1}
	sub1, err := hub.Subscribe(context.Background(), key, ModeFMP4)
	if err != nil {
		t.Fatalf("sub1: %v", err)
	}
	sub1.Close()

	// Rejoin within grace period -> MUST reuse existing upstream session!
	time.Sleep(40 * time.Millisecond)
	sub2, err := hub.Subscribe(context.Background(), key, ModeFMP4)
	if err != nil {
		t.Fatalf("sub2: %v", err)
	}
	if dials.Load() != 1 || src.closeCount.Load() != 0 {
		t.Fatalf("expected reuse during idle grace: dials=%d closes=%d", dials.Load(), src.closeCount.Load())
	}

	// Disconnect and wait past idle grace -> upstream MUST close cleanly.
	sub2.Close()
	deadline := time.Now().Add(1 * time.Second)
	for src.closeCount.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(15 * time.Millisecond)
	}
	if src.closeCount.Load() != 1 {
		t.Fatalf("expected upstream source.Close() after idle grace, got %d", src.closeCount.Load())
	}
	if st := hub.Stats(); st.ActiveStreams != 0 || st.TotalViewers != 0 {
		t.Fatalf("expected 0 active streams/viewers after idle reap, got %+v", st)
	}
}

func TestRAMAwareCapsAndLimits(t *testing.T) {
	if got := parseMemInfoMB([]byte("MemTotal:        1024000 kB\n")); got != 1000 {
		t.Fatalf("parseMemInfoMB(1GB) = %d, want 1000", got)
	}
	if got := defaultMaxStreamsForRAM(512); got != 4 {
		t.Fatalf("512MB box max streams = %d, want 4", got)
	}
	if got := defaultMaxStreamsForRAM(1024); got != 8 {
		t.Fatalf("1GB box max streams = %d, want 8", got)
	}
	if got := defaultMaxStreamsForRAM(1350); got != 8 {
		t.Fatalf("1350MB box max streams = %d, want 8", got)
	}
	if got := defaultMaxStreamsForRAM(2048); got != 12 {
		t.Fatalf("2GB box max streams = %d, want 12", got)
	}

	hub := New(func(ctx context.Context, key StreamKey) (StreamSource, error) {
		return newMockSource(), nil
	}, Config{
		MaxStreams:          2,
		MaxViewersPerStream: 2,
		MaxTotalViewers:     3,
		IdleGrace:           time.Second,
	})
	defer hub.Close()

	s1, err := hub.Subscribe(context.Background(), StreamKey{DeviceID: "c1"}, ModeFMP4)
	if err != nil {
		t.Fatalf("c1: %v", err)
	}
	defer s1.Close()
	s2, err := hub.Subscribe(context.Background(), StreamKey{DeviceID: "c2"}, ModeFMP4)
	if err != nil {
		t.Fatalf("c2: %v", err)
	}
	defer s2.Close()

	// 3rd distinct stream exceeds MaxStreams=2.
	if _, err := hub.Subscribe(context.Background(), StreamKey{DeviceID: "c3"}, ModeFMP4); !errors.Is(err, ErrTooManyStreams) {
		t.Fatalf("expected ErrTooManyStreams, got %v", err)
	}

	// 2nd viewer on c1 succeeds (total=3).
	s1b, err := hub.Subscribe(context.Background(), StreamKey{DeviceID: "c1"}, ModeFMP4)
	if err != nil {
		t.Fatalf("c1 second viewer: %v", err)
	}
	defer s1b.Close()

	// 4th viewer exceeds MaxTotalViewers=3.
	if _, err := hub.Subscribe(context.Background(), StreamKey{DeviceID: "c2"}, ModeFMP4); !errors.Is(err, ErrTooManyViewers) {
		t.Fatalf("expected ErrTooManyViewers, got %v", err)
	}
}

func TestDahuaSourceFactoryVendorValidation(t *testing.T) {
	inv, err := config.LoadInventory(filepath.Join(t.TempDir(), "cameras.yaml"))
	if err != nil {
		t.Fatalf("LoadInventory: %v", err)
	}
	_ = inv.Upsert(config.Device{ID: "hik-1", Host: "192.168.1.20", Port: 80, Vendor: config.VendorHikvision})

	factory := NewDahuaSourceFactory(inv, dahua.DialOptions{}, nil)
	if _, err := factory(context.Background(), StreamKey{DeviceID: "missing"}); !errors.Is(err, ErrDeviceNotFound) {
		t.Fatalf("missing device: got %v, want ErrDeviceNotFound", err)
	}
	if _, err := factory(context.Background(), StreamKey{DeviceID: "hik-1"}); !errors.Is(err, ErrUnsupportedVendor) {
		t.Fatalf("hikvision device: got %v, want ErrUnsupportedVendor", err)
	}
}

func TestLateAACUpgradeAndG711SidecarAndHubClose(t *testing.T) {
	h265Key := mustDecodeB64(t, testH265KeyB64)
	adts := mustDecodeB64(t, testADTS0B64)

	// 1. Late AAC discovery upgrades init segment cleanly from 1-track to 2-track.
	srcAAC := newMockSource()
	hub := New(func(ctx context.Context, key StreamKey) (StreamSource, error) {
		if key.DeviceID == "cam-g711" {
			return newMockSource(), nil
		}
		return srcAAC, nil
	}, Config{IdleGrace: time.Second})

	sub, err := hub.Subscribe(context.Background(), StreamKey{DeviceID: "cam-late-aac", Stream: 1}, ModeFMP4)
	if err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	srcAAC.frames <- dahua.MediaFrame{Kind: dahua.FrameVideo, Codec: dahua.CodecH265, IsKeyframe: true, FPS: 25, TimestampMs: 500, Payload: h265Key}

	// First meta (video-only) + init + IDR
	_ = waitPacket(t, sub.Packets()) // meta 1
	init1 := waitPacket(t, sub.Packets())
	if init1.Payload[0] != TagFMP4Init {
		t.Fatalf("expected initial 0x01 init, got 0x%02x", init1.Payload[0])
	}
	_ = waitPacket(t, sub.Packets()) // video IDR

	// Now AAC arrives later -> expect upgraded meta + larger 2-track 0x01 init + replayed IDR + AAC chunk.
	srcAAC.frames <- dahua.MediaFrame{Kind: dahua.FrameAudio, Codec: dahua.CodecAAC, SampleRate: 16000, Channels: 1, TimestampMs: 520, Payload: adts}
	meta2Pkt := waitPacket(t, sub.Packets())
	var meta2 StreamMeta
	if err := json.Unmarshal(meta2Pkt.Payload, &meta2); err != nil || meta2.AudioCodec != "AAC" {
		t.Fatalf("expected upgraded meta with AAC, got %s (err=%v)", meta2Pkt.Payload, err)
	}
	init2 := waitPacket(t, sub.Packets())
	if init2.Payload[0] != TagFMP4Init || len(init2.Payload) <= len(init1.Payload) {
		t.Fatalf("expected larger 2-track init segment: len1=%d len2=%d", len(init1.Payload), len(init2.Payload))
	}

	// 2. G.711A sidecar forwarding (0x03 + 8B ptsUs + raw bytes)
	srcG711 := newMockSource()
	hub2 := New(func(ctx context.Context, key StreamKey) (StreamSource, error) {
		return srcG711, nil
	}, Config{IdleGrace: time.Second})
	subG, err := hub2.Subscribe(context.Background(), StreamKey{DeviceID: "cam-g711", Stream: 1}, ModeFMP4)
	if err != nil {
		t.Fatalf("subG: %v", err)
	}
	srcG711.frames <- dahua.MediaFrame{Kind: dahua.FrameVideo, Codec: dahua.CodecH265, IsKeyframe: true, FPS: 25, TimestampMs: 100, Payload: h265Key}
	_ = waitPacket(t, subG.Packets()) // meta
	_ = waitPacket(t, subG.Packets()) // init
	_ = waitPacket(t, subG.Packets()) // IDR

	g711Data := []byte{0xD5, 0xD5, 0x55, 0xAA, 0x11, 0x22, 0x33, 0x44}
	srcG711.frames <- dahua.MediaFrame{Kind: dahua.FrameAudio, Codec: dahua.CodecG711A, SampleRate: 8000, Channels: 1, TimestampMs: 140, Payload: g711Data}
	_ = waitPacket(t, subG.Packets()) // updated meta with G.711A
	gPkt := waitPacket(t, subG.Packets())
	if gPkt.IsText || gPkt.Payload[0] != TagG711A || len(gPkt.Payload) != 9+len(g711Data) {
		t.Fatalf("expected 0x03 G.711A packet len %d, got tag=0x%02x len=%d", 9+len(g711Data), gPkt.Payload[0], len(gPkt.Payload))
	}

	// 3. Hub.Close() cleanly shuts down all streams and closes viewer channels.
	hub.Close()
	hub2.Close()
	if srcAAC.closeCount.Load() != 1 || srcG711.closeCount.Load() != 1 {
		t.Fatalf("expected Hub.Close to close all sources: aac=%d g711=%d", srcAAC.closeCount.Load(), srcG711.closeCount.Load())
	}
}

func TestIdleStreamEvictedOnMaxStreamsPressure(t *testing.T) {
	src1 := newMockSource()
	src2 := newMockSource()
	src3 := newMockSource()

	hub := New(func(ctx context.Context, key StreamKey) (StreamSource, error) {
		switch key.DeviceID {
		case "c1":
			return src1, nil
		case "c2":
			return src2, nil
		default:
			return src3, nil
		}
	}, Config{
		MaxStreams: 2,
		IdleGrace:  5 * time.Second, // long grace; must be evicted immediately on MaxStreams pressure
	})
	defer hub.Close()

	s1, err := hub.Subscribe(context.Background(), StreamKey{DeviceID: "c1", Stream: 1}, ModeFMP4)
	if err != nil {
		t.Fatalf("c1: %v", err)
	}
	s2, err := hub.Subscribe(context.Background(), StreamKey{DeviceID: "c2", Stream: 1}, ModeFMP4)
	if err != nil {
		t.Fatalf("c2: %v", err)
	}
	defer s2.Close()

	// Both active -> 3rd stream rejected with ErrTooManyStreams.
	if _, err := hub.Subscribe(context.Background(), StreamKey{DeviceID: "c3", Stream: 0}, ModeFMP4); !errors.Is(err, ErrTooManyStreams) {
		t.Fatalf("expected ErrTooManyStreams when all slots active, got %v", err)
	}

	// Disconnect s1 (enters 5s IdleGrace), then immediately switch to c3 (SD->HD pattern).
	s1.Close()
	s3, err := hub.Subscribe(context.Background(), StreamKey{DeviceID: "c3", Stream: 0}, ModeFMP4)
	if err != nil {
		t.Fatalf("expected idle stream eviction to allow c3 immediately, got %v", err)
	}
	defer s3.Close()

	deadline := time.Now().Add(time.Second)
	for src1.closeCount.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if src1.closeCount.Load() != 1 {
		t.Fatalf("expected evicted idle source c1 to be closed, closeCount=%d", src1.closeCount.Load())
	}
}

type failingSource struct {
	err        error
	closeCount atomic.Int32
}

func (f *failingSource) ReadFrame(ctx context.Context) (dahua.MediaFrame, error) {
	return dahua.MediaFrame{}, f.err
}
func (f *failingSource) MakeKeyFrame() error { return nil }
func (f *failingSource) Close() error        { f.closeCount.Add(1); return nil }

func TestInstantFailSourceDoesNotSpinLoop(t *testing.T) {
	var dials atomic.Int32
	hub := New(func(ctx context.Context, key StreamKey) (StreamSource, error) {
		dials.Add(1)
		return &failingSource{err: dahua.ErrChannelOffline}, nil
	}, Config{IdleGrace: time.Second})
	defer hub.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	sub, err := hub.Subscribe(ctx, StreamKey{DeviceID: "cam-offline", Stream: 1}, ModeFMP4)
	if err == nil {
		// If Subscribe attached just before pumpLoop exited, channel must close promptly with error packet.
		defer sub.Close()
		select {
		case pkt, ok := <-sub.Packets():
			if ok && !pkt.IsText {
				t.Fatalf("expected error text packet or closed channel, got binary tag 0x%02x", pkt.Payload[0])
			}
		case <-time.After(time.Second):
			t.Fatal("timed out waiting for failing stream teardown")
		}
	} else if !errors.Is(err, dahua.ErrChannelOffline) {
		t.Fatalf("expected dahua.ErrChannelOffline, got %v", err)
	}

	if got := dials.Load(); got != 1 {
		t.Fatalf("expected exactly 1 upstream dial (no spin loop!), got %d", got)
	}
}

func TestSubStream4x4CapacityAndMainStreamCap(t *testing.T) {
	if got := defaultMaxSubStreamsForRAM(512); got != 10 {
		t.Fatalf("512MB box max sub-streams = %d, want 10", got)
	}
	if got := defaultMaxSubStreamsForRAM(1024); got != 20 {
		t.Fatalf("1GB box max sub-streams = %d, want 20", got)
	}
	if got := defaultMaxSubStreamsForRAM(2048); got != 32 {
		t.Fatalf("2GB box max sub-streams = %d, want 32", got)
	}

	hub := New(func(ctx context.Context, key StreamKey) (StreamSource, error) {
		return newMockSource(), nil
	}, Config{
		MaxStreams:      4,
		MaxSubStreams:   18,
		MaxTotalViewers: 40,
		IdleGrace:       time.Second,
	})
	defer hub.Close()

	// All 16 Sub-Streams (4x4 grid) MUST succeed simultaneously.
	subs := make([]*Subscription, 0, 16)
	for i := 1; i <= 16; i++ {
		sub, err := hub.Subscribe(context.Background(), StreamKey{
			DeviceID: fmt.Sprintf("cam-%02d", i),
			Stream:   1,
		}, ModeFMP4)
		if err != nil {
			t.Fatalf("4x4 sub-stream cam-%02d failed: %v", i, err)
		}
		subs = append(subs, sub)
	}
	defer func() {
		for _, s := range subs {
			s.Close()
		}
	}()

	// Opening heavy Main-Streams (Stream == 0) is STILL capped at MaxStreams=4.
	// Since 16 sub-streams are active and MaxSubStreams=18, up to 2 main streams fit
	// or if MaxStreams=2 is exceeded we get ErrTooManyStreams once activeMain >= MaxStreams.
	// Here let's verify activeMain cap with a dedicated Hub where MaxStreams=2, MaxSubStreams=18.
	st := hub.Stats()
	if st.ActiveStreams != 16 || st.MaxStreams != 4 || st.MaxSubStreams != 18 {
		t.Fatalf("unexpected stats after 16 sub-streams: %+v", st)
	}

	hub2 := New(func(ctx context.Context, key StreamKey) (StreamSource, error) {
		return newMockSource(), nil
	}, Config{
		MaxStreams:      2,
		MaxSubStreams:   18,
		MaxTotalViewers: 40,
		IdleGrace:       time.Second,
	})
	defer hub2.Close()

	var mSubs []*Subscription
	for i := 1; i <= 2; i++ {
		s, err := hub2.Subscribe(context.Background(), StreamKey{DeviceID: fmt.Sprintf("hd-%d", i), Stream: 0}, ModeFMP4)
		if err != nil {
			t.Fatalf("hd-%d: %v", i, err)
		}
		mSubs = append(mSubs, s)
	}
	defer func() {
		for _, s := range mSubs {
			s.Close()
		}
	}()
	if _, err := hub2.Subscribe(context.Background(), StreamKey{DeviceID: "hd-3", Stream: 0}, ModeFMP4); !errors.Is(err, ErrTooManyStreams) {
		t.Fatalf("expected 3rd Main-Stream to return ErrTooManyStreams, got %v", err)
	}
	// Sub-stream (Stream: 1) STILL succeeds cleanly even when Main-Streams are at cap!
	subAfterMainCap, err := hub2.Subscribe(context.Background(), StreamKey{DeviceID: "sd-1", Stream: 1}, ModeFMP4)
	if err != nil {
		t.Fatalf("expected sub-stream to succeed while main streams at cap, got %v", err)
	}
	subAfterMainCap.Close()
}
