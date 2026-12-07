package livehub

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/fmp4"
)

const (
	unvLiveTestUser = "admin"
	unvLiveTestCred = "unv-livehub-fixture-cred"
)

func setUniviewSourceCred(o *UniviewSourceOptions, cred string) {
	o.Password = cred
}

func setMockRTSPServerCred(cfg *mockRTSPConfig, mode, user, cred string) {
	cfg.authMode = mode
	cfg.username = user
	cfg.password = cred
}

func buildTestH264G711ASDPAndFrames(t *testing.T) (sdp string, idr []byte, pSlice []byte, pcmA []byte) {
	t.Helper()
	h264Key := mustDecodeB64(t, rtspTestH264KeyB64)
	h264P := mustDecodeB64(t, rtspTestH264PB64)
	sps, pps := fmp4.ExtractH264ParamSets(h264Key)
	keyNALUs := fmp4.SplitAnnexB(h264Key)
	pNALUs := fmp4.SplitAnnexB(h264P)
	idr = keyNALUs[len(keyNALUs)-1]
	pSlice = pNALUs[len(pNALUs)-1]
	pcmA = bytes.Repeat([]byte{0xD5}, 160)
	sdp = strings.Join([]string{
		"v=0",
		"m=video 0 RTP/AVP 96",
		"a=rtpmap:96 H264/90000",
		fmt.Sprintf("a=fmtp:96 sprop-parameter-sets=%s,%s",
			base64.StdEncoding.EncodeToString(sps), base64.StdEncoding.EncodeToString(pps)),
		"a=control:track1",
		"m=audio 0 RTP/AVP 8",
		"a=rtpmap:8 PCMA/8000",
		"a=control:track2",
		"",
	}, "\r\n")
	return sdp, idr, pSlice, pcmA
}

func TestNewUniviewSourceLiveStreamForceIFrameAndHubFanOut(t *testing.T) {
	sdp, idr, pSlice, pcmA := buildTestH264G711ASDPAndFrames(t)

	rtspCfg := mockRTSPConfig{
		sdp: sdp,
		onPlay: func(conn net.Conn, writeMu *sync.Mutex) {
			writeMu.Lock()
			_, _ = conn.Write(wrapInterleaved(0, buildTestRTP(96, true, 1, 90000, idr)))
			_, _ = conn.Write(wrapInterleaved(2, buildTestRTP(8, true, 1, 8000, pcmA)))
			_, _ = conn.Write(wrapInterleaved(0, buildTestRTP(96, true, 2, 93600, pSlice)))
			writeMu.Unlock()
			time.Sleep(40 * time.Millisecond)
			writeMu.Lock()
			_, _ = conn.Write(wrapInterleaved(0, buildTestRTP(96, true, 3, 97200, pSlice)))
			writeMu.Unlock()
		},
	}
	setMockRTSPServerCred(&rtspCfg, "digest_qop", unvLiveTestUser, unvLiveTestCred)
	rtspSrv := startMockRTSPServer(t, rtspCfg)
	_, rtspPortStr, _ := net.SplitHostPort(rtspSrv.addr())
	rtspPort, _ := strconv.Atoi(rtspPortStr)

	var forceHits atomic.Int32
	var liveStreamHits atomic.Int32
	lapiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		respOK := func(data any) {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Response": map[string]any{
					"ResponseCode":   0,
					"ResponseString": "Succeed",
					"Data":           data,
				},
			})
		}
		switch {
		case r.URL.Path == "/LAPI/V1.0/System/DeviceBasicInfo":
			respOK(map[string]any{"DeviceModel": "IPC2124LE"})
		case r.URL.Path == "/LAPI/V1.0/Channels/0/Media/Video/Streams/0/LiveStream":
			liveStreamHits.Add(1)
			respOK(map[string]any{
				"URL": fmt.Sprintf("rtsp://192.168.1.50:%d/media/video1", rtspPort),
			})
		case r.URL.Path == "/LAPI/V1.0/Channels/0/Media/Video/Streams/0/ForceIFrame":
			forceHits.Add(1)
			respOK(map[string]any{})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer lapiSrv.Close()

	lu, _ := url.Parse(lapiSrv.URL)
	httpPort, _ := strconv.Atoi(lu.Port())

	var dialHits atomic.Int32
	opts := UniviewSourceOptions{
		Host:     lu.Hostname(),
		Port:     httpPort,
		RTSPPort: rtspPort,
		User:     unvLiveTestUser,
		Channel:  0,
		Stream:   0,
		Timeout:  3 * time.Second,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			dialHits.Add(1)
			var d net.Dialer
			return d.DialContext(ctx, network, addr)
		},
	}
	setUniviewSourceCred(&opts, unvLiveTestCred)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// 1. Direct StreamSource check.
	src, err := NewUniviewSource(ctx, opts)
	if err != nil {
		t.Fatalf("NewUniviewSource: %v", err)
	}
	type transporter interface{ Transport() string }
	tr, ok := src.(transporter)
	if !ok || tr.Transport() != UniviewTransportRTSPLAPI {
		t.Fatalf("expected Transport()=%q, got ok=%v val=%q", UniviewTransportRTSPLAPI, ok, tr.Transport())
	}
	if dialHits.Load() < 2 {
		t.Fatalf("expected DialContext used for both LAPI and RTSP, got %d dials", dialHits.Load())
	}
	if liveStreamHits.Load() == 0 {
		t.Fatalf("expected LAPI LiveStream probe to be called")
	}

	// Wait for best-effort async ForceIFrame right after open.
	waitDeadline := time.Now().Add(1 * time.Second)
	for time.Now().Before(waitDeadline) && forceHits.Load() < 1 {
		time.Sleep(10 * time.Millisecond)
	}
	if forceHits.Load() < 1 {
		t.Fatalf("expected automatic async ForceIFrame after open, got %d hits", forceHits.Load())
	}

	// Read frames (video IDR + G.711A audio + P-frame).
	f0, err := src.ReadFrame(ctx)
	if err != nil {
		t.Fatalf("ReadFrame keyframe: %v", err)
	}
	if f0.Kind != dahua.FrameVideo || f0.Codec != dahua.CodecH264 || !f0.IsKeyframe {
		t.Fatalf("unexpected keyframe: %+v", f0)
	}
	f1, err := src.ReadFrame(ctx)
	if err != nil {
		t.Fatalf("ReadFrame audio: %v", err)
	}
	if f1.Kind != dahua.FrameAudio || f1.Codec != dahua.CodecG711A || !bytes.Equal(f1.Payload, pcmA) {
		t.Fatalf("unexpected audio frame: kind=%v codec=%v len=%d", f1.Kind, f1.Codec, len(f1.Payload))
	}
	f2, err := src.ReadFrame(ctx)
	if err != nil {
		t.Fatalf("ReadFrame P-frame: %v", err)
	}
	if f2.Kind != dahua.FrameVideo || f2.IsKeyframe {
		t.Fatalf("unexpected P-frame: kind=%v key=%v", f2.Kind, f2.IsKeyframe)
	}

	beforeMake := forceHits.Load()
	if err := src.MakeKeyFrame(); err != nil {
		t.Fatalf("MakeKeyFrame: %v", err)
	}
	if forceHits.Load() <= beforeMake {
		t.Fatalf("expected MakeKeyFrame to invoke LAPI ForceIFrame (before=%d after=%d)", beforeMake, forceHits.Load())
	}

	// Idempotent Close.
	if err := src.Close(); err != nil {
		t.Fatalf("Close 1: %v", err)
	}
	if err := src.Close(); err != nil {
		t.Fatalf("Close 2: %v", err)
	}

	// 2. End-to-end Hub fMP4 fan-out.
	hub := New(func(ctx context.Context, key StreamKey) (StreamSource, error) {
		o := opts
		o.Channel = key.Channel
		o.Stream = key.Stream
		return NewUniviewSource(ctx, o)
	}, Config{IdleGrace: 50 * time.Millisecond})
	defer hub.Close()

	sub, err := hub.Subscribe(ctx, StreamKey{DeviceID: "unv-ipc-1", Channel: 0, Stream: 0}, ModeFMP4)
	if err != nil {
		t.Fatalf("Hub.Subscribe: %v", err)
	}
	defer sub.Close()

	var sawInit, sawChunk, sawG711A bool
	end := time.Now().Add(3 * time.Second)
	for !(sawInit && sawChunk && sawG711A) && time.Now().Before(end) {
		select {
		case pkt, ok := <-sub.Packets():
			if !ok {
				t.Fatalf("viewer closed prematurely (init=%v chunk=%v g711a=%v)", sawInit, sawChunk, sawG711A)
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
			t.Fatalf("timeout waiting for Uniview Hub fMP4 fan-out (init=%v chunk=%v g711a=%v)", sawInit, sawChunk, sawG711A)
		}
	}
}

func TestNewUniviewSourceUnsupportedForceIFrameCacheAndFallbackPath(t *testing.T) {
	sdp, idr, _, _ := buildTestH264G711ASDPAndFrames(t)

	rtspSrv := startMockRTSPServer(t, mockRTSPConfig{
		sdp: sdp,
		onPlay: func(conn net.Conn, writeMu *sync.Mutex) {
			writeMu.Lock()
			_, _ = conn.Write(wrapInterleaved(0, buildTestRTP(96, true, 1, 90000, idr)))
			writeMu.Unlock()
		},
	})
	_, rtspPortStr, _ := net.SplitHostPort(rtspSrv.addr())
	rtspPort, _ := strconv.Atoi(rtspPortStr)

	var forceHits atomic.Int32
	lapiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/ForceIFrame") {
			forceHits.Add(1)
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer lapiSrv.Close()

	lu, _ := url.Parse(lapiSrv.URL)
	httpPort, _ := strconv.Atoi(lu.Port())

	opts := UniviewSourceOptions{
		Host:     lu.Hostname(),
		Port:     httpPort,
		RTSPPort: rtspPort,
		User:     unvLiveTestUser,
		Channel:  1, // ch0=1 -> NVR /unicast/c2/s1/live
		Stream:   1,
		IsNVR:    true,
		Timeout:  3 * time.Second,
	}
	setUniviewSourceCred(&opts, unvLiveTestCred)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	src, err := NewUniviewSource(ctx, opts)
	if err != nil {
		t.Fatalf("NewUniviewSource NVR fallback: %v", err)
	}
	defer src.Close()

	// Verify RTSP DESCRIBE used NVR fallback path /unicast/c2/s1/live.
	rtspSrv.mu.Lock()
	uris := append([]string(nil), rtspSrv.uris...)
	rtspSrv.mu.Unlock()
	matchedPath := false
	for _, uri := range uris {
		if strings.HasSuffix(uri, "/unicast/c2/s1/live") {
			matchedPath = true
			break
		}
	}
	if !matchedPath {
		t.Fatalf("expected NVR RTSP fallback path /unicast/c2/s1/live, got uris=%v", uris)
	}

	// Wait briefly for initial async ForceIFrame to finish caching unsupported.
	waitEnd := time.Now().Add(1 * time.Second)
	for time.Now().Before(waitEnd) && forceHits.Load() == 0 {
		time.Sleep(10 * time.Millisecond)
	}
	// MakeKeyFrame must return nil and cache forceIFrameUnsupported so LAPI is not spammed.
	if err := src.MakeKeyFrame(); err != nil {
		t.Fatalf("MakeKeyFrame on 404 device: %v", err)
	}
	hitsAfterCache := forceHits.Load()
	for i := 0; i < 5; i++ {
		if err := src.MakeKeyFrame(); err != nil {
			t.Fatalf("MakeKeyFrame repeat %d: %v", i, err)
		}
	}
	if got := forceHits.Load(); got != hitsAfterCache {
		t.Fatalf("expected forceIFrameUnsupported cache to stop HTTP spam (before=%d after=%d)", hitsAfterCache, got)
	}
}
