package livehub

import (
	"bufio"
	"bytes"
	"context"
	"crypto/md5"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"io"
	"net"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/tiandy"
)

const (
	tiandyLiveTestUser = "admin"
	tiandyLiveTestCred = "tiandy-livehub-fixture-cred"
)

func setTiandyRealPlayTestCred(o *tiandy.RealPlayOptions, cred string) {
	o.Password = cred
}

func startMockTiandyNVSSServer(t *testing.T, streamBytes []byte) (string, int, *atomic.Int32, *atomic.Int32, func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	host, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(portStr)

	rawKey := []byte{0x0E, 0x95, 0x16, 0x6B, 0x17, 0x0F, 0x0F, 0x0F}
	b64Key := base64.StdEncoding.EncodeToString(rawKey)
	uSum := md5.Sum(append([]byte(strings.ToLower(tiandyLiveTestUser)), rawKey...))
	pSum := md5.Sum(append([]byte(tiandyLiveTestCred), rawKey...))
	wantHU := base64.StdEncoding.EncodeToString(uSum[:])
	wantHP := base64.StdEncoding.EncodeToString(pSum[:])

	var forceIFrames atomic.Int32
	var connectedRealChan atomic.Int32
	connectedRealChan.Store(-1)

	encodeCmd := func(seq uint16, fields []string) []byte {
		var payload []byte
		if len(fields) > 0 {
			payload = []byte(strings.Join(fields, "\t") + "\n\n\n")
		}
		pkt := make([]byte, 20+len(payload))
		binary.LittleEndian.PutUint32(pkt[0:4], 0xF5EAF5F1)
		binary.LittleEndian.PutUint16(pkt[4:6], seq)
		binary.LittleEndian.PutUint16(pkt[6:8], uint16(len(pkt)))
		binary.LittleEndian.PutUint32(pkt[16:20], uint32(len(payload)))
		copy(pkt[20:], payload)
		return pkt
	}
	encodeData := func(raw []byte) []byte {
		body := make([]byte, 8+len(raw))
		copy(body[0:4], []byte{'N', 'V', 'S', 0x00})
		copy(body[4:8], []byte{1, 0, 0, 127})
		copy(body[8:], raw)
		pkt := make([]byte, 20+len(body))
		binary.LittleEndian.PutUint32(pkt[0:4], 0xF9EAF5F1)
		binary.LittleEndian.PutUint32(pkt[4:8], 1)
		binary.LittleEndian.PutUint16(pkt[14:16], uint16(len(pkt)))
		binary.LittleEndian.PutUint32(pkt[16:20], 1)
		copy(pkt[20:], body)
		return pkt
	}

	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				br := bufio.NewReader(conn)
				var hdr [20]byte
				for {
					if _, err := io.ReadFull(br, hdr[:]); err != nil {
						return
					}
					if binary.LittleEndian.Uint32(hdr[0:4]) != 0xF5EAF5F1 {
						return
					}
					totalLen := int(binary.LittleEndian.Uint16(hdr[6:8]))
					if totalLen < 20 {
						return
					}
					plen := totalLen - 20
					if plen == 0 {
						_, _ = conn.Write(encodeCmd(0, nil))
						continue
					}
					body := make([]byte, plen)
					if _, err := io.ReadFull(br, body); err != nil {
						return
					}
					for _, seg := range strings.Split(string(body), "\n\n\n") {
						seg = strings.TrimSpace(seg)
						if seg == "" {
							continue
						}
						parts := strings.Split(seg, "\t")
						switch {
						case len(parts) >= 11 && parts[2] == "USER" && parts[3] == "LOGON" && parts[9] == "805306367":
							_, _ = conn.Write(encodeCmd(1, []string{host, "IP", "INNER", "USER", "LOGONFAILED", "3", "1", "1", b64Key, "0", "0"}))
							return
						case len(parts) >= 11 && parts[2] == "USER" && parts[3] == "LOGON" && parts[9] == "1":
							if parts[4] != wantHU || parts[5] != wantHP {
								_, _ = conn.Write(encodeCmd(1, []string{host, "IP", "INNER", "USER", "LOGONFAILED", "1", "1", "1", b64Key, "0", "0"}))
								return
							}
							_, _ = conn.Write(encodeCmd(2, []string{"INNER", "PARAGET", "NVSTYPE", "1"}))
							_, _ = conn.Write(encodeCmd(3, []string{"INNER", "PARAGET", "AUDIOCODER", "1"}))
							_, _ = conn.Write(encodeCmd(4, []string{host, "IP", "INNER", "PARAGET", "VENCTYPE", "1", "1"}))
							_, _ = conn.Write(encodeCmd(5, []string{"INNER", "CMDID", "77"}))
							_, _ = conn.Write(encodeCmd(6, []string{"INNER", "LOGON", "FINISHED"}))
						case len(parts) >= 7 && parts[2] == "INNER" && parts[3] == "CONNECT":
							rc, _ := strconv.Atoi(parts[4])
							connectedRealChan.Store(int32(rc))
							if _, err := conn.Write(encodeData(streamBytes)); err != nil {
								return
							}
							// Continue streaming periodic frames (like a real 25fps camera) until
							// client disconnects so Hub subscribers attaching after dial still
							// receive live G.711A sidecar frames deterministically under CPU load.
							done := make(chan struct{})
							defer close(done)
							go func() {
								tkr := time.NewTicker(40 * time.Millisecond)
								defer tkr.Stop()
								for {
									select {
									case <-done:
										return
									case <-tkr.C:
										if _, err := conn.Write(encodeData(streamBytes)); err != nil {
											return
										}
									}
								}
							}()
							_, _ = io.Copy(io.Discard, br)
							return
						case len(parts) >= 7 && parts[1] == "PROXY" && parts[2] == "CMD" && parts[3] == "FORCE_IFRAME":
							forceIFrames.Add(1)
						}
					}
				}
			}(c)
		}
	}()

	return host, port, &forceIFrames, &connectedRealChan, func() { _ = ln.Close() }
}

func buildTiandyTestFrameBytes(frameType byte, frameNo, tsMs uint32, video, hisiAudio []byte) []byte {
	var acnt, afsz uint16
	if len(hisiAudio) > 0 {
		acnt = 1
		afsz = uint16(len(hisiAudio))
	}
	fsize := uint32(32 + len(video) + len(hisiAudio))
	out := make([]byte, fsize)
	copy(out[0:4], []byte{0x00, 0x00, 0x00, 0x02})
	binary.LittleEndian.PutUint32(out[4:8], fsize)
	out[8] = frameType
	binary.LittleEndian.PutUint32(out[12:16], frameNo)
	binary.LittleEndian.PutUint32(out[16:20], tsMs)
	binary.LittleEndian.PutUint32(out[20:24], uint32(len(video)))
	binary.LittleEndian.PutUint16(out[24:26], acnt)
	binary.LittleEndian.PutUint16(out[26:28], afsz)
	binary.LittleEndian.PutUint16(out[28:30], 1)
	copy(out[32:], video)
	copy(out[32+len(video):], hisiAudio)
	return out
}

func TestNewTiandySourceStreamsFramesForwardsKeyFrameAndHubIntegration(t *testing.T) {
	// Valid minimal H.264 Annex-B SPS + PPS + IDR + P-frame + 320B G.711A with Hisilicon 4B header.
	sps := []byte{0x00, 0x00, 0x00, 0x01, 0x67, 0x42, 0xC0, 0x1E, 0xD9, 0x00, 0xA0, 0x47, 0xFE, 0x6A, 0x02, 0x02, 0x02, 0x80, 0x00, 0x00, 0x03, 0x00, 0x80, 0x00}
	pps := []byte{0x00, 0x00, 0x00, 0x01, 0x68, 0xCE, 0x3C, 0x80}
	idr := append([]byte{0x00, 0x00, 0x00, 0x01, 0x65}, bytes.Repeat([]byte{0x33}, 32)...)
	pframe := append([]byte{0x00, 0x00, 0x00, 0x01, 0x41}, bytes.Repeat([]byte{0x44}, 16)...)
	keyPayload := append(append(append([]byte(nil), sps...), pps...), idr...)

	pcm := bytes.Repeat([]byte{0xD5}, 320)
	hisiAudio := make([]byte, 4+len(pcm))
	hisiAudio[0] = 0x00
	hisiAudio[1] = 0x01
	binary.LittleEndian.PutUint16(hisiAudio[2:4], uint16(len(pcm)/2))
	copy(hisiAudio[4:], pcm)

	streamBytes := append(
		buildTiandyTestFrameBytes(0, 1, 1000, keyPayload, hisiAudio),
		buildTiandyTestFrameBytes(1, 2, 1040, pframe, nil)...,
	)

	host, port, forceIFrames, realChan, stopSrv := startMockTiandyNVSSServer(t, streamBytes)
	defer stopSrv()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	opts := tiandy.RealPlayOptions{
		Host:     host,
		Port:     port,
		Username: tiandyLiveTestUser,
		Timeout:  3 * time.Second,
	}
	setTiandyRealPlayTestCred(&opts, tiandyLiveTestCred)

	// 1. Direct StreamSource unit check.
	src, err := NewTiandySource(ctx, opts, 0, 1)
	if err != nil {
		t.Fatalf("NewTiandySource: %v", err)
	}
	if got := realChan.Load(); got != 1 {
		t.Fatalf("expected wire realChan=1 (ch=0, sub=1), got %d", got)
	}

	f0, err := src.ReadFrame(ctx)
	if err != nil {
		t.Fatalf("ReadFrame video keyframe: %v", err)
	}
	if f0.Kind != dahua.FrameVideo || f0.Codec != dahua.CodecH264 || !f0.IsKeyframe {
		t.Fatalf("unexpected video frame: kind=%v codec=%v key=%v", f0.Kind, f0.Codec, f0.IsKeyframe)
	}
	f1, err := src.ReadFrame(ctx)
	if err != nil {
		t.Fatalf("ReadFrame audio: %v", err)
	}
	if f1.Kind != dahua.FrameAudio || f1.Codec != dahua.CodecG711A || !bytes.Equal(f1.Payload, pcm) {
		t.Fatalf("unexpected audio frame: kind=%v codec=%v len=%d", f1.Kind, f1.Codec, len(f1.Payload))
	}
	f2, err := src.ReadFrame(ctx)
	if err != nil {
		t.Fatalf("ReadFrame P-frame: %v", err)
	}
	if f2.Kind != dahua.FrameVideo || f2.IsKeyframe {
		t.Fatalf("unexpected P-frame: kind=%v key=%v", f2.Kind, f2.IsKeyframe)
	}

	if err := src.MakeKeyFrame(); err != nil {
		t.Fatalf("MakeKeyFrame: %v", err)
	}
	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) && forceIFrames.Load() < 2 {
		time.Sleep(10 * time.Millisecond)
	}
	if got := forceIFrames.Load(); got < 2 {
		t.Fatalf("expected >= 2 FORCE_IFRAME calls (connect + MakeKeyFrame), got %d", got)
	}
	if err := src.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// 2. End-to-end Hub fan-out test (fMP4 init + moof/mdat chunk + G.711A sidecar).
	hub := New(func(ctx context.Context, key StreamKey) (StreamSource, error) {
		return NewTiandySource(ctx, opts, key.Channel, key.Stream)
	}, Config{IdleGrace: 50 * time.Millisecond})
	defer hub.Close()

	sub, err := hub.Subscribe(ctx, StreamKey{DeviceID: "tiandy-219", Channel: 0, Stream: 1}, ModeFMP4)
	if err != nil {
		t.Fatalf("Hub.Subscribe: %v", err)
	}
	defer sub.Close()

	var sawInit, sawChunk, sawG711A bool
	waitEnd := time.Now().Add(3 * time.Second)
	for !(sawInit && sawChunk && sawG711A) && time.Now().Before(waitEnd) {
		select {
		case pkt, ok := <-sub.Packets():
			if !ok {
				t.Fatalf("viewer channel closed prematurely (init=%v chunk=%v g711a=%v)", sawInit, sawChunk, sawG711A)
			}
			if pkt.IsText || len(pkt.Payload) == 0 {
				continue
			}
			switch pkt.Payload[0] {
			case TagFMP4Init:
				sawInit = true
			case TagFMP4Chunk:
				sawChunk = true
			case TagG711A:
				sawG711A = true
			}
		case <-time.After(500 * time.Millisecond):
			t.Fatalf("timed out waiting for Hub packets (init=%v chunk=%v g711a=%v)", sawInit, sawChunk, sawG711A)
		}
	}
}

func TestTiandyMidStreamSPSVUIToggleSuppressesDuplicateInit(t *testing.T) {
	mustHex := func(s string) []byte {
		b, err := hex.DecodeString(s)
		if err != nil {
			t.Fatalf("hex: %v", err)
		}
		return b
	}
	sc := []byte{0x00, 0x00, 0x00, 0x01}
	vps := mustHex("40010c01ffff01600000030000030000030000030096ac09")
	sps25 := mustHex("42010101600000030000030000030000030096a00582009058dae49326b96700800001f4800030e084")
	sps24 := mustHex("42010101600000030000030000030000030096a00582009058dae49326b96700800001f480002eec04")
	pps := mustHex("4401e076b02640")
	idr := []byte{0x26, 0x01, 0xAF, 0x11, 0x22, 0x33, 0x44}
	pSlice := []byte{0x02, 0x01, 0xD0, 0x00, 0x55, 0x66}

	// Different resolution 640x360 TC-C14XN param sets MUST trigger a genuine reconfigure.
	vpsAlt := mustHex("40010c01ffff016000000300b0000003000003003fac0c000003000800000300a2a8")
	spsAlt := mustHex("420101016000000300b0000003000003003fa005020169636bb932fcd4040404100000030020000003028a10")
	ppsAlt := mustHex("4401c0f2b03b34")

	joinAnnexB := func(nalus ...[]byte) []byte {
		var out []byte
		for _, n := range nalus {
			out = append(out, sc...)
			out = append(out, n...)
		}
		return out
	}

	idr25 := joinAnnexB(vps, sps25, pps, idr)
	pFrame := joinAnnexB(pSlice)
	idr24 := joinAnnexB(vps, sps24, pps, idr)
	idrAlt := joinAnnexB(vpsAlt, spsAlt, ppsAlt, idr)

	src := newMockSource()
	hub := New(func(ctx context.Context, key StreamKey) (StreamSource, error) {
		return src, nil
	}, Config{IdleGrace: 50 * time.Millisecond})
	defer hub.Close()

	key := StreamKey{DeviceID: "tiandy-vui", Channel: 0, Stream: 1}
	subMSE, err := hub.Subscribe(context.Background(), key, ModeFMP4)
	if err != nil {
		t.Fatalf("subscribe fmp4: %v", err)
	}
	defer subMSE.Close()
	subRaw, err := hub.Subscribe(context.Background(), key, ModeRaw)
	if err != nil {
		t.Fatalf("subscribe raw: %v", err)
	}
	defer subRaw.Close()

	// 1. IDR(25fps VUI) + P + IDR(24fps VUI toggle) + P -> MUST emit ONLY 1 init / 1 raw config!
	src.frames <- dahua.MediaFrame{Kind: dahua.FrameVideo, Codec: dahua.CodecH265, IsKeyframe: true, TimestampMs: 0, Payload: idr25}
	src.frames <- dahua.MediaFrame{Kind: dahua.FrameVideo, Codec: dahua.CodecH265, IsKeyframe: false, TimestampMs: 40, Payload: pFrame}
	src.frames <- dahua.MediaFrame{Kind: dahua.FrameVideo, Codec: dahua.CodecH265, IsKeyframe: true, TimestampMs: 80, Payload: idr24}
	src.frames <- dahua.MediaFrame{Kind: dahua.FrameVideo, Codec: dahua.CodecH265, IsKeyframe: false, TimestampMs: 120, Payload: pFrame}

	initsMSE := 0
	chunksMSE := 0
	for chunksMSE < 4 {
		p := waitPacket(t, subMSE.Packets())
		if p.IsText {
			continue
		}
		switch p.Payload[0] {
		case TagFMP4Init:
			initsMSE++
		case TagFMP4Chunk:
			chunksMSE++
		}
	}
	if initsMSE != 1 {
		t.Fatalf("expected exactly 1 fMP4 init across VUI-only SPS toggle, got %d", initsMSE)
	}

	rawCfgs := 0
	rawFrames := 0
	for rawFrames < 4 {
		p := waitPacket(t, subRaw.Packets())
		if p.IsText {
			continue
		}
		switch p.Payload[0] {
		case TagRawConfig:
			rawCfgs++
		case TagRawVideoKey, TagRawVideoDelta:
			rawFrames++
		}
	}
	if rawCfgs != 1 {
		t.Fatalf("expected exactly 1 raw config across VUI-only SPS toggle, got %d", rawCfgs)
	}

	// 2. Genuine resolution/SPS change (704x576 -> 640x360) MUST emit a fresh 0x01 init!
	src.frames <- dahua.MediaFrame{Kind: dahua.FrameVideo, Codec: dahua.CodecH265, IsKeyframe: true, TimestampMs: 160, Payload: idrAlt}
	gotNewInit := false
	for !gotNewInit {
		p := waitPacket(t, subMSE.Packets())
		if !p.IsText && p.Payload[0] == TagFMP4Init {
			gotNewInit = true
		}
	}
}

func TestTiandyAudioDropDoesNotNukeVideoAndTruncatedGOPWaitsForIDR(t *testing.T) {
	h265Key := mustDecodeB64(t, testH265KeyB64)
	h265P := mustDecodeB64(t, testH265PB64)
	g711 := bytes.Repeat([]byte{0xD5}, 320)

	// Part 1: Dropping G.711A audio packets on a full viewer queue must NOT trigger awaitingKey on video.
	src1 := newMockSource()
	hub1 := New(func(ctx context.Context, key StreamKey) (StreamSource, error) {
		return src1, nil
	}, Config{ViewerQueueSize: 4, IdleGrace: 50 * time.Millisecond})
	defer hub1.Close()

	key1 := StreamKey{DeviceID: "tiandy-audio-drop", Channel: 0, Stream: 1}
	sub1, err := hub1.Subscribe(context.Background(), key1, ModeFMP4)
	if err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	defer sub1.Close()

	// Send IDR + drain initial meta/init/IDR so viewer is active and not awaitingKey.
	src1.frames <- dahua.MediaFrame{Kind: dahua.FrameVideo, Codec: dahua.CodecH265, IsKeyframe: true, FPS: 25, TimestampMs: 0, Payload: h265Key}
	for {
		p := waitPacket(t, sub1.Packets())
		if !p.IsText && p.Payload[0] == TagFMP4Chunk && p.IsKeyframe {
			break
		}
	}
	// Send 1st G.711A and drain meta+audio so audio meta is already established.
	src1.frames <- dahua.MediaFrame{Kind: dahua.FrameAudio, Codec: dahua.CodecG711A, SampleRate: 8000, Channels: 1, TimestampMs: 0, Payload: g711}
	for {
		p := waitPacket(t, sub1.Packets())
		if !p.IsText && p.Payload[0] == TagG711A {
			break
		}
	}

	// Overflow the 4-slot queue strictly with G.711A audio frames while reader is paused.
	for i := 1; i <= 10; i++ {
		src1.frames <- dahua.MediaFrame{Kind: dahua.FrameAudio, Codec: dahua.CodecG711A, SampleRate: 8000, Channels: 1, TimestampMs: int64(i * 40), Payload: g711}
	}
	// Wait until pumpLoop has processed all 10 audio frames and recorded drops.
	dl := time.Now().Add(time.Second)
	for sub1.Stats().Dropped == 0 && time.Now().Before(dl) {
		time.Sleep(5 * time.Millisecond)
	}
	if sub1.Stats().Dropped == 0 {
		t.Fatal("expected G.711A overflow drops on 4-slot queue")
	}
	// Drain queued audio packets, then send a video P-frame: it MUST be delivered (NOT dropped by awaitingKey!).
	for len(sub1.Packets()) > 0 {
		<-sub1.Packets()
	}
	src1.frames <- dahua.MediaFrame{Kind: dahua.FrameVideo, Codec: dahua.CodecH265, IsKeyframe: false, FPS: 25, TimestampMs: 440, Payload: h265P}
	gotP := false
	waitEnd := time.Now().Add(time.Second)
	for !gotP && time.Now().Before(waitEnd) {
		p := waitPacket(t, sub1.Packets())
		if !p.IsText && p.Payload[0] == TagFMP4Chunk && !p.IsKeyframe {
			gotP = true
		}
	}
	if !gotP {
		t.Fatal("video P-frame was dropped after G.711A audio overflow")
	}

	// Part 2: Long HD GOP (> maxGOPPackets) must mark gopTruncated so late joiner awaits next IDR cleanly.
	src2 := newMockSource()
	hub2 := New(func(ctx context.Context, key StreamKey) (StreamSource, error) {
		return src2, nil
	}, Config{IdleGrace: 50 * time.Millisecond, ViewerQueueSize: 128})
	defer hub2.Close()

	key2 := StreamKey{DeviceID: "tiandy-long-gop", Channel: 0, Stream: 0}
	subFirst, err := hub2.Subscribe(context.Background(), key2, ModeFMP4)
	if err != nil {
		t.Fatalf("subFirst: %v", err)
	}
	defer subFirst.Close()

	// Drain subFirst continuously in background while pushing IDR + 70 P-frames (> maxGOPPackets=64).
	var firstChunks atomic.Int32
	drainDone := make(chan struct{})
	go func() {
		defer close(drainDone)
		for p := range subFirst.Packets() {
			if !p.IsText && p.Payload[0] == TagFMP4Chunk {
				firstChunks.Add(1)
			}
		}
	}()

	src2.frames <- dahua.MediaFrame{Kind: dahua.FrameVideo, Codec: dahua.CodecH265, IsKeyframe: true, FPS: 25, TimestampMs: 0, Payload: h265Key}
	for i := 1; i <= 70; i++ {
		src2.frames <- dahua.MediaFrame{Kind: dahua.FrameVideo, Codec: dahua.CodecH265, IsKeyframe: false, FPS: 25, TimestampMs: int64(i * 40), Payload: h265P}
	}
	dl2 := time.Now().Add(2 * time.Second)
	for firstChunks.Load() < 71 && time.Now().Before(dl2) {
		time.Sleep(5 * time.Millisecond)
	}
	if got := firstChunks.Load(); got < 71 {
		t.Fatalf("first viewer received %d chunks, want 71", got)
	}

	// Late joiner attaches mid-GOP (after frame 70): must receive meta + init, skip torn P-frames, and start on fresh IDR!
	subLate, err := hub2.Subscribe(context.Background(), key2, ModeFMP4)
	if err != nil {
		t.Fatalf("subLate: %v", err)
	}
	defer subLate.Close()

	src2.frames <- dahua.MediaFrame{Kind: dahua.FrameVideo, Codec: dahua.CodecH265, IsKeyframe: false, FPS: 25, TimestampMs: 2840, Payload: h265P}
	src2.frames <- dahua.MediaFrame{Kind: dahua.FrameVideo, Codec: dahua.CodecH265, IsKeyframe: true, FPS: 25, TimestampMs: 2880, Payload: h265Key}

	pMeta := waitPacket(t, subLate.Packets())
	if !pMeta.IsText {
		t.Fatalf("late joiner expected meta text first, got binary 0x%02x", pMeta.Payload[0])
	}
	pInit := waitPacket(t, subLate.Packets())
	if pInit.IsText || pInit.Payload[0] != TagFMP4Init {
		t.Fatalf("late joiner expected 0x01 init second, got text=%v tag=0x%02x", pInit.IsText, pInit.Payload[0])
	}
	pFirstChunk := waitPacket(t, subLate.Packets())
	if pFirstChunk.IsText || pFirstChunk.Payload[0] != TagFMP4Chunk || !pFirstChunk.IsKeyframe {
		t.Fatalf("late joiner must start on fresh IDR keyframe (no torn GOP P-frames!), got text=%v tag=0x%02x key=%v",
			pFirstChunk.IsText, pFirstChunk.Payload[0], pFirstChunk.IsKeyframe)
	}
	// Verify this is the fresh IDR (seq=73, not stale seq=1 from truncated GOP!).
	// mfhd seq sits inside moof right after [tag:1][moofHdr:8][mfhdHdr:8][ver+flags:4] => offset 21..25.
	if len(pFirstChunk.Payload) >= 25 {
		seq := binary.BigEndian.Uint32(pFirstChunk.Payload[21:25])
		if seq < 70 {
			t.Fatalf("late joiner received stale truncated GOP seq=%d instead of fresh IDR (>=70)", seq)
		}
	}

	subFirst.Close()
	<-drainDone
}
