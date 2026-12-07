package livehub

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"os"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/xiongmai"
)

const testXMHubFixtureCred = "xm-livehub-fixture-cred-01"

func encodeTestSofiaPkt(sessID, seq uint32, msgID uint16, body []byte) []byte {
	pkt := make([]byte, 20+len(body))
	pkt[0] = 0xFF
	pkt[1] = 0x01
	binary.LittleEndian.PutUint32(pkt[4:8], sessID)
	binary.LittleEndian.PutUint32(pkt[8:12], seq)
	binary.LittleEndian.PutUint16(pkt[14:16], msgID)
	binary.LittleEndian.PutUint32(pkt[16:20], uint32(len(body)))
	copy(pkt[20:], body)
	return pkt
}

func readTestSofiaPkt(r io.Reader) (uint16, uint32, []byte, error) {
	var hdr [20]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return 0, 0, nil, err
	}
	seq := binary.LittleEndian.Uint32(hdr[8:12])
	msgID := binary.LittleEndian.Uint16(hdr[14:16])
	dlen := binary.LittleEndian.Uint32(hdr[16:20])
	body := make([]byte, dlen)
	if dlen > 0 {
		if _, err := io.ReadFull(r, body); err != nil {
			return 0, 0, nil, err
		}
	}
	return msgID, seq, body, nil
}

func buildXMHubTestMedia() ([]byte, []byte, []byte, []byte) {
	// Valid minimal H.264 Baseline SPS/PPS + IDR + P-frame (parseable by fmp4.Muxer).
	sps := []byte{0x00, 0x00, 0x00, 0x01, 0x67, 0x42, 0xC0, 0x1E, 0xD9, 0x00, 0xA0, 0x47, 0xFE, 0x6A, 0x02, 0x02, 0x02, 0x80, 0x00, 0x00, 0x03, 0x00, 0x80, 0x00}
	pps := []byte{0x00, 0x00, 0x00, 0x01, 0x68, 0xCE, 0x3C, 0x80}
	idr := append([]byte{0x00, 0x00, 0x00, 0x01, 0x65}, bytes.Repeat([]byte{0x33}, 32)...)
	keyPayload := append(append(append([]byte(nil), sps...), pps...), idr...)
	pPayload := append([]byte{0x00, 0x00, 0x00, 0x01, 0x41}, bytes.Repeat([]byte{0x44}, 16)...)
	g711aRaw := bytes.Repeat([]byte{0xD5, 0x55}, 80) // 160 bytes G.711A

	var wire bytes.Buffer
	// 16B I-frame header (00 00 01 FC)
	iHdr := make([]byte, 16)
	copy(iHdr[0:4], []byte{0x00, 0x00, 0x01, 0xFC})
	iHdr[4] = 0x02 // H.264
	iHdr[5] = 15   // fps
	iHdr[6] = 0x50 // 640
	iHdr[7] = 0x2D // 360
	binary.LittleEndian.PutUint32(iHdr[8:12], xiongmai.EncodeXMTimestamp(time.Date(2026, 12, 7, 19, 10, 0, 0, time.Local)))
	binary.LittleEndian.PutUint32(iHdr[12:16], uint32(len(keyPayload)))
	wire.Write(iHdr)
	wire.Write(keyPayload)

	// 8B Audio header (00 00 01 FA) with 4B Hisilicon subheader
	hisiAudio := append([]byte{0x00, 0x01, byte(len(g711aRaw) / 2), 0x00}, g711aRaw...)
	aHdr := make([]byte, 8)
	copy(aHdr[0:4], []byte{0x00, 0x00, 0x01, 0xFA})
	aHdr[4] = 0x0E // G.711A
	aHdr[5] = 0x02 // 8000 Hz
	binary.LittleEndian.PutUint16(aHdr[6:8], uint16(len(hisiAudio)))
	wire.Write(aHdr)
	wire.Write(hisiAudio)

	// 8B P-frame header (00 00 01 FD)
	pHdr := make([]byte, 8)
	copy(pHdr[0:4], []byte{0x00, 0x00, 0x01, 0xFD})
	binary.LittleEndian.PutUint32(pHdr[4:8], uint32(len(pPayload)))
	wire.Write(pHdr)
	wire.Write(pPayload)

	return wire.Bytes(), keyPayload, pPayload, g711aRaw
}

func startMockXiongmaiHubServer(t *testing.T, media []byte) (port int, stats *xmMockHubStats, shutdown func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	_, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ = strconv.Atoi(portStr)

	stats = &xmMockHubStats{}
	dataConnCh := make(chan net.Conn, 4)
	var wg sync.WaitGroup

	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			wg.Add(1)
			go func(c net.Conn) {
				defer wg.Done()
				defer c.Close()
				for {
					msgID, seq, body, err := readTestSofiaPkt(c)
					if err != nil {
						return
					}
					var req map[string]any
					_ = json.Unmarshal(bytes.TrimRight(body, "\x00\r\n "), &req)

					switch msgID {
					case xiongmai.MsgLoginReq:
						gotHash, _ := req["PassWord"].(string)
						if gotHash != xiongmai.MD5_8(testXMHubFixtureCred) {
							rsp, _ := json.Marshal(map[string]any{"Ret": xiongmai.RetBadPassword})
							_, _ = c.Write(encodeTestSofiaPkt(0, seq, xiongmai.MsgLoginRsp, append(rsp, '\n', 0)))
							return
						}
						rsp, _ := json.Marshal(map[string]any{
							"Ret":           xiongmai.RetOK,
							"SessionID":     "0x00000055",
							"ChannelNum":    8,
							"AliveInterval": 20,
						})
						_, _ = c.Write(encodeTestSofiaPkt(0x55, seq, xiongmai.MsgLoginRsp, append(rsp, '\n', 0)))

					case xiongmai.MsgKeepAliveReq:
						rsp, _ := json.Marshal(map[string]any{"Name": "KeepAlive", "Ret": xiongmai.RetOK, "SessionID": "0x00000055"})
						_, _ = c.Write(encodeTestSofiaPkt(0x55, seq, xiongmai.MsgKeepAliveRsp, append(rsp, '\n', 0)))

					case xiongmai.MsgMonitorClaim:
						op, _ := req["OPMonitor"].(map[string]any)
						param, _ := op["Parameter"].(map[string]any)
						if ch, ok := param["Channel"].(float64); ok {
							stats.claimCh.Store(int32(ch))
						}
						if st, ok := param["StreamType"].(string); ok {
							stats.mu.Lock()
							stats.claimStream = st
							stats.mu.Unlock()
						}
						rsp, _ := json.Marshal(map[string]any{"Name": "OPMonitor", "Ret": xiongmai.RetOK, "SessionID": "0x00000055"})
						_, _ = c.Write(encodeTestSofiaPkt(0x55, seq, xiongmai.MsgMonitorClaimRsp, append(rsp, '\n', 0)))
						dataConnCh <- c
						_, _ = io.Copy(io.Discard, c)
						return

					case xiongmai.MsgMonitorReq:
						op, _ := req["OPMonitor"].(map[string]any)
						action, _ := op["Action"].(string)
						rsp, _ := json.Marshal(map[string]any{"Name": "OPMonitor", "Ret": xiongmai.RetOK, "SessionID": "0x00000055"})
						_, _ = c.Write(encodeTestSofiaPkt(0x55, seq, xiongmai.MsgMonitorRsp, append(rsp, '\n', 0)))
						switch action {
						case "Start":
							select {
							case dc := <-dataConnCh:
								go func(sc net.Conn) {
									_, _ = sc.Write(encodeTestSofiaPkt(0x55, 1, xiongmai.MsgMonitorData, media))
								}(dc)
							case <-time.After(2 * time.Second):
							}
						case "ForceIFrame":
							stats.forceCalls.Add(1)
						case "Stop":
							stats.stopCalls.Add(1)
						}

					case xiongmai.MsgLogoutReq:
						stats.logoutCalls.Add(1)
						return
					}
				}
			}(conn)
		}
	}()

	return port, stats, func() {
		_ = ln.Close()
		wg.Wait()
	}
}

type xmMockHubStats struct {
	claimCh     atomic.Int32
	mu          sync.Mutex
	claimStream string
	forceCalls  atomic.Int32
	stopCalls   atomic.Int32
	logoutCalls atomic.Int32
}

func TestNewXiongmaiSourceStreamsFramesKeyFrameAndCleanClose(t *testing.T) {
	wire, keyPayload, pPayload, g711aRaw := buildXMHubTestMedia()
	port, stats, shutdown := startMockXiongmaiHubServer(t, wire)
	defer shutdown()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	src, err := NewXiongmaiSource(ctx, xiongmai.RealPlayOptions{
		Host:     "127.0.0.1",
		Port:     port,
		Username: "admin",
		Password: testXMHubFixtureCred,
		Timeout:  3 * time.Second,
	}, 3, 1) // 0-based ch=3, stream=1 (Extra1)
	if err != nil {
		t.Fatalf("NewXiongmaiSource: %v", err)
	}

	if gotCh := stats.claimCh.Load(); gotCh != 3 {
		t.Fatalf("expected 0-based Xiongmai channel 3 on wire, got %d", gotCh)
	}
	stats.mu.Lock()
	gotStream := stats.claimStream
	stats.mu.Unlock()
	if gotStream != "Extra1" {
		t.Fatalf("expected StreamType=Extra1, got %q", gotStream)
	}

	f0, err := src.ReadFrame(ctx)
	if err != nil {
		t.Fatalf("ReadFrame 0: %v", err)
	}
	if f0.Kind != dahua.FrameVideo || f0.Codec != dahua.CodecH264 || !f0.IsKeyframe || !bytes.Equal(f0.Payload, keyPayload) {
		t.Fatalf("unexpected first frame: %+v", f0)
	}

	f1, err := src.ReadFrame(ctx)
	if err != nil {
		t.Fatalf("ReadFrame 1: %v", err)
	}
	if f1.Kind != dahua.FrameAudio || f1.Codec != dahua.CodecG711A || !bytes.Equal(f1.Payload, g711aRaw) {
		t.Fatalf("unexpected audio frame: %+v", f1)
	}

	f2, err := src.ReadFrame(ctx)
	if err != nil {
		t.Fatalf("ReadFrame 2: %v", err)
	}
	if f2.Kind != dahua.FrameVideo || f2.Codec != dahua.CodecH264 || f2.IsKeyframe || !bytes.Equal(f2.Payload, pPayload) {
		t.Fatalf("unexpected delta frame: %+v", f2)
	}

	if err := src.MakeKeyFrame(); err != nil {
		t.Fatalf("MakeKeyFrame: %v", err)
	}
	if got := stats.forceCalls.Load(); got != 1 {
		t.Fatalf("expected ForceIFrame called once, got %d", got)
	}

	if err := src.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	deadline := time.Now().Add(500 * time.Millisecond)
	for (stats.stopCalls.Load() < 1 || stats.logoutCalls.Load() < 1) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if stats.stopCalls.Load() != 1 || stats.logoutCalls.Load() != 1 {
		t.Fatalf("expected Stop=1 Logout=1 on Close(), got Stop=%d Logout=%d", stats.stopCalls.Load(), stats.logoutCalls.Load())
	}
}

func TestNewXiongmaiSourceEndToEndWithLiveHub(t *testing.T) {
	wire, _, _, _ := buildXMHubTestMedia()
	port, _, shutdown := startMockXiongmaiHubServer(t, wire)
	defer shutdown()

	factory := func(ctx context.Context, key StreamKey) (StreamSource, error) {
		return NewXiongmaiSource(ctx, xiongmai.RealPlayOptions{
			Host:     "127.0.0.1",
			Port:     port,
			Username: "admin",
			Password: testXMHubFixtureCred,
			Timeout:  3 * time.Second,
		}, key.Channel, key.Stream)
	}

	hub := New(factory, Config{
		IdleGrace:        50 * time.Millisecond,
		KeyFrameCooldown: 50 * time.Millisecond,
	})
	defer hub.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	key := StreamKey{DeviceID: "xm-nvr-93", Channel: 1, Stream: 0}
	subFMP4, err := hub.Subscribe(ctx, key, ModeFMP4)
	if err != nil {
		t.Fatalf("Subscribe fmp4: %v", err)
	}
	defer subFMP4.Close()

	subRaw, err := hub.Subscribe(ctx, key, ModeRaw)
	if err != nil {
		t.Fatalf("Subscribe raw: %v", err)
	}
	defer subRaw.Close()

	var sawInit, sawFMP4Chunk, sawG711A bool
	deadline := time.After(3 * time.Second)
	for !(sawInit && sawFMP4Chunk && sawG711A) {
		select {
		case pkt, ok := <-subFMP4.Packets():
			if !ok {
				t.Fatal("fmp4 viewer channel closed unexpectedly")
			}
			if !pkt.IsText && len(pkt.Payload) > 0 {
				switch pkt.Payload[0] {
				case TagFMP4Init:
					sawInit = true
				case TagFMP4Chunk:
					sawFMP4Chunk = true
				case TagG711A:
					sawG711A = true
				}
			}
		case <-deadline:
			t.Fatalf("timed out waiting for fmp4 packets: init=%v chunk=%v g711a=%v", sawInit, sawFMP4Chunk, sawG711A)
		}
	}

	var sawRawCfg, sawRawKey, sawRawDelta bool
	deadlineRaw := time.After(3 * time.Second)
	for !(sawRawCfg && sawRawKey && sawRawDelta) {
		select {
		case pkt, ok := <-subRaw.Packets():
			if !ok {
				t.Fatal("raw viewer channel closed unexpectedly")
			}
			if !pkt.IsText && len(pkt.Payload) > 0 {
				switch pkt.Payload[0] {
				case TagRawConfig:
					sawRawCfg = true
				case TagRawVideoKey:
					sawRawKey = true
				case TagRawVideoDelta:
					sawRawDelta = true
				}
			}
		case <-deadlineRaw:
			t.Fatalf("timed out waiting for raw packets: cfg=%v key=%v delta=%v", sawRawCfg, sawRawKey, sawRawDelta)
		}
	}
}

// TestNewXiongmaiSourceLiveInventorySmoke runs a 100% read-only live Sofia :34567
// verification when XM_LIVE_VERIFY_INVENTORY points to a cameras.yaml file.
// Credentials are never logged. Skipped during normal unit test runs.
func TestNewXiongmaiSourceLiveInventorySmoke(t *testing.T) {
	invPath := os.Getenv("XM_LIVE_VERIFY_INVENTORY")
	if invPath == "" {
		t.Skip("set XM_LIVE_VERIFY_INVENTORY to run live read-only Xiongmai RealPlay verification")
	}

	inv, err := config.LoadInventory(invPath)
	if err != nil {
		t.Fatalf("LoadInventory: %v", err)
	}
	var target config.Device
	var found bool
	for _, d := range inv.List() {
		if d.Vendor == config.VendorXiongmai && d.IsNVR {
			target = d
			found = true
			break
		}
	}
	if !found {
		for _, d := range inv.List() {
			if d.Vendor == config.VendorXiongmai {
				target = d
				found = true
				break
			}
		}
	}
	if !found {
		t.Fatalf("no xiongmai device found in %s", invPath)
	}

	ch0 := 0
	if target.IsNVR {
		ch0 = 1 // CH02 (0-based ch=1) is typically online on Dragon Billiards NVR
	}
	if envCh := os.Getenv("XM_LIVE_VERIFY_CH0"); envCh != "" {
		if parsed, perr := strconv.Atoi(envCh); perr == nil && parsed >= 0 {
			ch0 = parsed
		}
	}

	opts := xiongmai.RealPlayOptions{
		Host:     target.Host,
		Port:     target.Port,
		Username: target.Username,
		Password: target.Password,
		Timeout:  8 * time.Second,
	}

	for _, st := range []struct {
		idx  int
		name string
	}{{0, "Main"}, {1, "Extra1"}} {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		tStart := time.Now()
		src, err := NewXiongmaiSource(ctx, opts, ch0, st.idx)
		if err != nil {
			cancel()
			t.Fatalf("NewXiongmaiSource host=%s ch=%d stream=%s: %v", target.Host, ch0, st.name, err)
		}
		openDur := time.Since(tStart)

		var firstFrameDur, firstIDRDur time.Duration
		var iFrames, pFrames, audioFrames int
		var videoCodec, audioCodec string
		var width, height, fps int

		for i := 0; i < 16; i++ {
			f, rerr := src.ReadFrame(ctx)
			if rerr != nil {
				_ = src.Close()
				cancel()
				t.Fatalf("ReadFrame[%d] stream=%s: %v", i, st.name, rerr)
			}
			if firstFrameDur == 0 {
				firstFrameDur = time.Since(tStart)
			}
			switch f.Kind {
			case dahua.FrameVideo:
				videoCodec = f.Codec.String()
				if f.IsKeyframe {
					iFrames++
					if firstIDRDur == 0 {
						firstIDRDur = time.Since(tStart)
					}
					if f.Width > 0 {
						width = f.Width
						height = f.Height
					}
					if f.FPS > 0 {
						fps = f.FPS
					}
				} else {
					pFrames++
				}
			case dahua.FrameAudio:
				audioFrames++
				audioCodec = f.Codec.String()
			}
		}

		tForce := time.Now()
		if err := src.MakeKeyFrame(); err != nil {
			_ = src.Close()
			cancel()
			t.Fatalf("MakeKeyFrame stream=%s: %v", st.name, err)
		}
		forceDur := time.Since(tForce)

		if err := src.Close(); err != nil {
			cancel()
			t.Fatalf("Close stream=%s: %v", st.name, err)
		}
		cancel()

		if iFrames == 0 || pFrames == 0 {
			t.Fatalf("stream=%s expected both I and P frames, got I=%d P=%d", st.name, iFrames, pFrames)
		}
		t.Logf("LIVE %s ch=%d %s: open=%v first_frame=%v first_idr=%v force_iframe=%v codec=%s %dx%d@%dfps I=%d P=%d Audio=%d(%s)",
			target.Host, ch0, st.name,
			openDur.Round(time.Millisecond),
			firstFrameDur.Round(time.Millisecond),
			firstIDRDur.Round(time.Millisecond),
			forceDur.Round(time.Millisecond),
			videoCodec, width, height, fps, iFrames, pFrames, audioFrames, audioCodec)
	}

	// Verify live Hub muxing (fMP4 + WebCodecs Raw) from real camera frames.
	hub := New(func(ctx context.Context, key StreamKey) (StreamSource, error) {
		return NewXiongmaiSource(ctx, opts, key.Channel, key.Stream)
	}, Config{IdleGrace: 50 * time.Millisecond})
	defer hub.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	tHub := time.Now()
	subFMP4, err := hub.Subscribe(ctx, StreamKey{DeviceID: target.ID, Channel: ch0, Stream: 1}, ModeFMP4)
	if err != nil {
		t.Fatalf("Hub Subscribe fmp4: %v", err)
	}
	defer subFMP4.Close()

	var metaJSON string
	var initBytes, chunkCount int
	var firstChunkDur time.Duration
	for chunkCount < 5 {
		select {
		case pkt, ok := <-subFMP4.Packets():
			if !ok {
				t.Fatal("live hub fmp4 closed early")
			}
			if pkt.IsText {
				metaJSON = string(pkt.Payload)
			} else if len(pkt.Payload) > 0 {
				switch pkt.Payload[0] {
				case TagFMP4Init:
					initBytes = len(pkt.Payload) - 1
				case TagFMP4Chunk:
					if firstChunkDur == 0 {
						firstChunkDur = time.Since(tHub)
					}
					chunkCount++
				}
			}
		case <-ctx.Done():
			t.Fatalf("timed out waiting for live fMP4 chunks (init=%d chunks=%d)", initBytes, chunkCount)
		}
	}
	if initBytes == 0 || chunkCount < 5 {
		t.Fatalf("incomplete live fMP4 output: init=%d chunks=%d", initBytes, chunkCount)
	}
	t.Logf("LIVE HUB fMP4 %s ch=%d Extra1: init=%dB chunks=%d first_chunk=%v meta=%s",
		target.Host, ch0, initBytes, chunkCount, firstChunkDur.Round(time.Millisecond), metaJSON)
}
