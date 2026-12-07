package xiongmai

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
)

const testRealPlayFixtureCred = "xm-live-fixture-cred-01"

func buildXMTestIFrame(codecByte, fps, w8, h8 byte, tm time.Time, payload []byte) []byte {
	hdr := make([]byte, 16)
	copy(hdr[0:4], []byte{0x00, 0x00, 0x01, 0xFC})
	hdr[4] = codecByte
	hdr[5] = fps
	hdr[6] = w8
	hdr[7] = h8
	binary.LittleEndian.PutUint32(hdr[8:12], EncodeXMTimestamp(tm))
	binary.LittleEndian.PutUint32(hdr[12:16], uint32(len(payload)))
	return append(hdr, payload...)
}

func buildXMTestPFrame(payload []byte) []byte {
	hdr := make([]byte, 8)
	copy(hdr[0:4], []byte{0x00, 0x00, 0x01, 0xFD})
	binary.LittleEndian.PutUint32(hdr[4:8], uint32(len(payload)))
	return append(hdr, payload...)
}

func buildXMTestExtPFrame(payload []byte) []byte {
	hdr := make([]byte, 16)
	copy(hdr[0:4], []byte{0x00, 0x00, 0x01, 0xFB})
	binary.LittleEndian.PutUint32(hdr[12:16], uint32(len(payload)))
	return append(hdr, payload...)
}

func buildXMTestAudioFrame(codecByte, rateByte byte, payload []byte) []byte {
	hdr := make([]byte, 8)
	copy(hdr[0:4], []byte{0x00, 0x00, 0x01, 0xFA})
	hdr[4] = codecByte
	hdr[5] = rateByte
	binary.LittleEndian.PutUint16(hdr[6:8], uint16(len(payload)))
	return append(hdr, payload...)
}

func buildXMTestInfoFrame(payload []byte) []byte {
	hdr := make([]byte, 8)
	copy(hdr[0:4], []byte{0x00, 0x00, 0x01, 0xF9})
	binary.LittleEndian.PutUint16(hdr[6:8], uint16(len(payload)))
	return append(hdr, payload...)
}

func wrapHisiAudioBlock(raw []byte) []byte {
	hdr := []byte{0x00, 0x01, byte(len(raw) / 2), 0x00}
	return append(hdr, raw...)
}

func buildTestADTSAAC(srIdx byte, channels byte, rawBody []byte) []byte {
	frameLen := 7 + len(rawBody)
	hdr := make([]byte, 7)
	hdr[0] = 0xFF
	hdr[1] = 0xF1 // MPEG-4, no CRC
	hdr[2] = (1 << 6) | ((srIdx & 0x0F) << 2) | ((channels >> 2) & 0x01)
	hdr[3] = ((channels & 0x03) << 6) | byte((frameLen>>11)&0x03)
	hdr[4] = byte((frameLen >> 3) & 0xFF)
	hdr[5] = byte(((frameLen & 0x07) << 5) | 0x1F)
	hdr[6] = 0xFC
	return append(hdr, rawBody...)
}

func TestXMLiveDemuxerH264H265AudioAndChunkBoundaries(t *testing.T) {
	tNow := time.Date(2026, 12, 7, 18, 30, 0, 0, time.Local)

	h264Key := []byte{
		0x00, 0x00, 0x00, 0x01, 0x67, 0x64, 0x00, 0x28, 0xAC, 0xD9,
		0x00, 0x00, 0x00, 0x01, 0x68, 0xEE, 0x3C, 0xB0,
		0x00, 0x00, 0x00, 0x01, 0x65, 0x88, 0x84, 0x00, 0x11, 0x22,
	}
	h264P := []byte{0x00, 0x00, 0x00, 0x01, 0x21, 0x9A, 0x01, 0x02, 0x03}
	h264ExtP := []byte{0x00, 0x00, 0x00, 0x01, 0x41, 0x9B, 0x04, 0x05}

	rawG711A := bytes.Repeat([]byte{0xD5, 0x55}, 80) // 160 bytes
	hisiSingle := wrapHisiAudioBlock(rawG711A)
	hisiDouble := append(wrapHisiAudioBlock(rawG711A), wrapHisiAudioBlock(rawG711A)...)
	rawG711U := bytes.Repeat([]byte{0x7F, 0xFF}, 80)
	adtsAAC := buildTestADTSAAC(8, 1, bytes.Repeat([]byte{0xAA}, 25)) // 32B (even) srIdx=8 -> 16000Hz mono
	adtsAACRawOdd := buildTestADTSAAC(3, 2, bytes.Repeat([]byte{0xBB}, 24)) // 31B (odd) raw ADTS srIdx=3 -> 48000Hz stereo

	var wire bytes.Buffer
	// Leading garbage bytes to exercise resync accounting.
	wire.Write([]byte{0xDE, 0xAD, 0xBE, 0xEF, 0x00, 0x00, 0x01, 0x10, 0x99})
	wire.Write(buildXMTestIFrame(0x02, 13, 0xF0, 0x87, tNow, h264Key)) // 1920x1080 @ 13fps
	wire.Write(buildXMTestInfoFrame([]byte{0x01, 0x02, 0x03, 0x04}))
	wire.Write(buildXMTestAudioFrame(0x0E, 0x02, hisiSingle)) // G.711A 8kHz single Hisi block
	wire.Write(buildXMTestPFrame(h264P))
	wire.Write(buildXMTestAudioFrame(0x0E, 0x02, hisiDouble)) // G.711A 8kHz double Hisi block
	wire.Write(buildXMTestExtPFrame(h264ExtP))
	wire.Write(buildXMTestAudioFrame(0x0A, 0x04, rawG711U))                    // G.711U 16kHz raw
	wire.Write(buildXMTestAudioFrame(0x16, 0x04, wrapHisiAudioBlock(adtsAAC))) // ADTS AAC 16kHz wrapped in Hisi
	wire.Write(buildXMTestAudioFrame(0x00, 0x00, adtsAACRawOdd))               // Raw odd-length ADTS AAC 48kHz stereo (codec sniffed from ADTS)

	for _, step := range []int{1, 3, 7, 13, 29, wire.Len()} {
		d := NewXMLiveDemuxer(2)
		raw := wire.Bytes()
		var got []dahua.MediaFrame
		for off := 0; off < len(raw); off += step {
			end := off + step
			if end > len(raw) {
				end = len(raw)
			}
			got = append(got, d.Feed(raw[off:end])...)
		}

		if len(got) != 8 {
			t.Fatalf("step=%d: got %d frames, want 8", step, len(got))
		}
		if d.ResyncBytes() != 9 {
			t.Fatalf("step=%d: ResyncBytes=%d, want 9", step, d.ResyncBytes())
		}

		// Frame 0: H.264 I-frame emitted immediately (zero GOP buffering).
		f0 := got[0]
		if f0.Kind != dahua.FrameVideo || f0.Codec != dahua.CodecH264 || !f0.IsKeyframe {
			t.Fatalf("step=%d: f0=%+v", step, f0)
		}
		if f0.Width != 1920 || f0.Height != 1080 || f0.FPS != 13 || f0.Channel != 2 {
			t.Fatalf("step=%d: f0 dims=%dx%d fps=%d ch=%d", step, f0.Width, f0.Height, f0.FPS, f0.Channel)
		}
		if !bytes.Equal(f0.Payload, h264Key) {
			t.Fatalf("step=%d: f0 payload mismatch", step)
		}

		// Frame 1: G.711A with single Hisi 4-byte header stripped.
		f1 := got[1]
		if f1.Kind != dahua.FrameAudio || f1.Codec != dahua.CodecG711A || f1.SampleRate != 8000 || f1.Channels != 1 {
			t.Fatalf("step=%d: f1=%+v", step, f1)
		}
		if !bytes.Equal(f1.Payload, rawG711A) {
			t.Fatalf("step=%d: f1 len=%d want %d (Hisi header not stripped)", step, len(f1.Payload), len(rawG711A))
		}

		// Frame 2: H.264 P-frame (0xFD).
		f2 := got[2]
		if f2.Kind != dahua.FrameVideo || f2.Codec != dahua.CodecH264 || f2.IsKeyframe || !bytes.Equal(f2.Payload, h264P) {
			t.Fatalf("step=%d: f2=%+v", step, f2)
		}
		if f2.TimestampMs <= f0.TimestampMs {
			t.Fatalf("step=%d: non-monotonic video ts: %d <= %d", step, f2.TimestampMs, f0.TimestampMs)
		}

		// Frame 3: G.711A with 2 concatenated Hisi blocks stripped -> 320 bytes.
		f3 := got[3]
		if f3.Kind != dahua.FrameAudio || f3.Codec != dahua.CodecG711A || len(f3.Payload) != 320 {
			t.Fatalf("step=%d: f3 kind=%v codec=%v len=%d", step, f3.Kind, f3.Codec, len(f3.Payload))
		}
		if f3.TimestampMs <= f1.TimestampMs {
			t.Fatalf("step=%d: non-monotonic audio ts: %d <= %d", step, f3.TimestampMs, f1.TimestampMs)
		}

		// Frame 4: Extended P-frame (0xFB).
		f4 := got[4]
		if f4.Kind != dahua.FrameVideo || f4.Codec != dahua.CodecH264 || f4.IsKeyframe || !bytes.Equal(f4.Payload, h264ExtP) {
			t.Fatalf("step=%d: f4=%+v", step, f4)
		}

		// Frame 5: Raw G.711U 16kHz.
		f5 := got[5]
		if f5.Kind != dahua.FrameAudio || f5.Codec != dahua.CodecG711U || f5.SampleRate != 16000 || !bytes.Equal(f5.Payload, rawG711U) {
			t.Fatalf("step=%d: f5=%+v", step, f5)
		}

		// Frame 6: ADTS AAC 16kHz mono (Hisi header stripped + ADTS parsed).
		f6 := got[6]
		if f6.Kind != dahua.FrameAudio || f6.Codec != dahua.CodecAAC || f6.SampleRate != 16000 || f6.Channels != 1 || !bytes.Equal(f6.Payload, adtsAAC) {
			t.Fatalf("step=%d: f6=%+v", step, f6)
		}

		// Frame 7: Raw odd-length ADTS AAC 48kHz stereo (codec sniffed from ADTS).
		f7 := got[7]
		if f7.Kind != dahua.FrameAudio || f7.Codec != dahua.CodecAAC || f7.SampleRate != 48000 || f7.Channels != 2 || !bytes.Equal(f7.Payload, adtsAACRawOdd) {
			t.Fatalf("step=%d: f7=%+v", step, f7)
		}
	}

	// Verify H.265 auto-detection:
	// (a) via header codec byte 0x03 + IDR_N_LP (0x28), and
	// (b) via Annex-B VPS+SPS+PPS overriding quirky header byte 0x02.
	h265Key := []byte{
		0x00, 0x00, 0x00, 0x01, 0x40, 0x01, 0x0C, 0x01,
		0x00, 0x00, 0x00, 0x01, 0x42, 0x01, 0x01, 0x01,
		0x00, 0x00, 0x00, 0x01, 0x44, 0x01, 0xC1, 0x73,
		0x00, 0x00, 0x00, 0x01, 0x28, 0x01, 0xAF, 0x08,
	}
	h265IDROnly := []byte{0x00, 0x00, 0x00, 0x01, 0x28, 0x01, 0xAF, 0x08}
	h265P := []byte{0x00, 0x00, 0x00, 0x01, 0x02, 0x01, 0xBB, 0xCC}

	d1 := NewXMLiveDemuxer(0)
	frames1 := d1.Feed(append(buildXMTestIFrame(0x03, 20, 0xA0, 0x5A, tNow, h265IDROnly), buildXMTestPFrame(h265P)...))
	if len(frames1) != 2 || frames1[0].Codec != dahua.CodecH265 || frames1[1].Codec != dahua.CodecH265 {
		t.Fatalf("H.265 codec byte 0x03 detection failed: %+v", frames1)
	}
	if frames1[0].Width != 1280 || frames1[0].Height != 720 || frames1[0].FPS != 20 {
		t.Fatalf("H.265 header metadata mismatch: %+v", frames1[0])
	}

	d2 := NewXMLiveDemuxer(0)
	frames2 := d2.Feed(append(buildXMTestIFrame(0x02, 15, 0xF0, 0x87, tNow, h265Key), buildXMTestPFrame(h265P)...))
	if len(frames2) != 2 || frames2[0].Codec != dahua.CodecH265 || frames2[1].Codec != dahua.CodecH265 {
		t.Fatalf("H.265 Annex-B VPS/SPS/PPS override failed: %+v", frames2)
	}
}

type mockSofiaRealPlayServer struct {
	ln          net.Listener
	expectedPwd string
	loginRet    int
	claimRet    int
	startRet    int
	forceRet    int
	aliveSec    int
	mediaChunks [][]byte
	keepOpen    bool

	mu          sync.Mutex
	order       []string
	claimCh     int
	claimStream string
	startCh     int
	startStream string
	forceCount  int
	stopCount   int
	logoutCount int
	kaCount     atomic.Int32

	wg sync.WaitGroup
}

func startMockSofiaRealPlayServer(t *testing.T, srv *mockSofiaRealPlayServer) *mockSofiaRealPlayServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	srv.ln = ln
	if srv.loginRet == 0 {
		srv.loginRet = RetOK
	}
	if srv.claimRet == 0 {
		srv.claimRet = RetOK
	}
	if srv.startRet == 0 {
		srv.startRet = RetOK
	}
	if srv.forceRet == 0 {
		srv.forceRet = RetOK
	}
	if srv.aliveSec == 0 {
		srv.aliveSec = 20
	}

	dataConnCh := make(chan net.Conn, 4)

	srv.wg.Add(1)
	go func() {
		defer srv.wg.Done()
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			srv.wg.Add(1)
			go func(c net.Conn) {
				defer srv.wg.Done()
				defer c.Close()
				for {
					hdr, body, err := readSofiaPacketAlloc(c)
					if err != nil {
						return
					}
					var req map[string]any
					_ = json.Unmarshal(bytes.TrimRight(body, "\x00\r\n "), &req)

					switch hdr.MessageID {
					case MsgLoginReq:
						srv.recordEvent("login")
						ret := srv.loginRet
						if ret == RetOK && srv.expectedPwd != "" {
							gotHash, _ := req["PassWord"].(string)
							if gotHash != MD5_8(srv.expectedPwd) {
								ret = RetBadPassword
							}
						}
						rsp, _ := json.Marshal(map[string]any{
							"Ret":           ret,
							"SessionID":     "0x00000042",
							"ChannelNum":    16,
							"DeviceType":    "NVR",
							"AliveInterval": srv.aliveSec,
						})
						_, _ = c.Write(encodeSofiaPacket(0x42, hdr.SequenceNumber, MsgLoginRsp, append(rsp, '\n', 0)))
						if ret != RetOK {
							return
						}

					case MsgKeepAliveReq:
						srv.kaCount.Add(1)
						rsp, _ := json.Marshal(map[string]any{
							"Name":      "KeepAlive",
							"Ret":       RetOK,
							"SessionID": "0x00000042",
						})
						_, _ = c.Write(encodeSofiaPacket(0x42, hdr.SequenceNumber, MsgKeepAliveRsp, append(rsp, '\n', 0)))

					case MsgMonitorClaim:
						op, _ := req["OPMonitor"].(map[string]any)
						param, _ := op["Parameter"].(map[string]any)
						srv.mu.Lock()
						srv.order = append(srv.order, "claim")
						srv.claimCh = intFieldAny(param, "Channel")
						srv.claimStream = stringFieldAny(param, "StreamType")
						srv.mu.Unlock()

						rsp, _ := json.Marshal(map[string]any{
							"Name":      "OPMonitor",
							"Ret":       srv.claimRet,
							"SessionID": "0x00000042",
						})
						_, _ = c.Write(encodeSofiaPacket(0x42, hdr.SequenceNumber, MsgMonitorClaimRsp, append(rsp, '\n', 0)))
						if srv.claimRet != RetOK {
							return
						}
						dataConnCh <- c
						// Hold data socket open until client closes.
						_, _ = io.Copy(io.Discard, c)
						return

					case MsgMonitorReq:
						op, _ := req["OPMonitor"].(map[string]any)
						action, _ := op["Action"].(string)
						param, _ := op["Parameter"].(map[string]any)

						switch action {
						case "Start":
							srv.mu.Lock()
							srv.order = append(srv.order, "start")
							srv.startCh = intFieldAny(param, "Channel")
							srv.startStream = stringFieldAny(param, "StreamType")
							srv.mu.Unlock()

							rsp, _ := json.Marshal(map[string]any{
								"Name":      "OPMonitor",
								"Ret":       srv.startRet,
								"SessionID": "0x00000042",
							})
							_, _ = c.Write(encodeSofiaPacket(0x42, hdr.SequenceNumber, MsgMonitorRsp, append(rsp, '\n', 0)))

							if srv.startRet == RetOK {
								select {
								case dc := <-dataConnCh:
									go func(streamConn net.Conn) {
										for i, chunk := range srv.mediaChunks {
											if _, err := streamConn.Write(encodeSofiaPacket(0x42, uint32(i+1), MsgMonitorData, chunk)); err != nil {
												return
											}
										}
										if !srv.keepOpen {
											_ = streamConn.Close()
										}
									}(dc)
								case <-time.After(2 * time.Second):
								}
							}

						case "ForceIFrame":
							srv.mu.Lock()
							srv.order = append(srv.order, "force_iframe")
							srv.forceCount++
							srv.mu.Unlock()
							rsp, _ := json.Marshal(map[string]any{
								"Name":      "OPMonitor",
								"Ret":       srv.forceRet,
								"SessionID": "0x00000042",
							})
							_, _ = c.Write(encodeSofiaPacket(0x42, hdr.SequenceNumber, MsgMonitorRsp, append(rsp, '\n', 0)))

						case "Stop":
							srv.mu.Lock()
							srv.order = append(srv.order, "stop")
							srv.stopCount++
							srv.mu.Unlock()
							rsp, _ := json.Marshal(map[string]any{
								"Name":      "OPMonitor",
								"Ret":       RetOK,
								"SessionID": "0x00000042",
							})
							_, _ = c.Write(encodeSofiaPacket(0x42, hdr.SequenceNumber, MsgMonitorRsp, append(rsp, '\n', 0)))
						}

					case MsgLogoutReq:
						srv.mu.Lock()
						srv.order = append(srv.order, "logout")
						srv.logoutCount++
						srv.mu.Unlock()
						return
					}
				}
			}(conn)
		}
	}()
	return srv
}

func (s *mockSofiaRealPlayServer) recordEvent(ev string) {
	s.mu.Lock()
	s.order = append(s.order, ev)
	s.mu.Unlock()
}

func (s *mockSofiaRealPlayServer) hostPort() (string, int) {
	addr := s.ln.Addr().(*net.TCPAddr)
	return addr.IP.String(), addr.Port
}

func (s *mockSofiaRealPlayServer) close() {
	_ = s.ln.Close()
	s.wg.Wait()
}

func TestOpenRealPlayH264AudioKeepAliveForceIFrameAndCleanClose(t *testing.T) {
	baseGoroutines := runtime.NumGoroutine()
	tNow := time.Date(2026, 12, 7, 19, 0, 0, 0, time.Local)

	h264Key := []byte{
		0x00, 0x00, 0x00, 0x01, 0x67, 0x64, 0x00, 0x33, 0xAC, 0x15,
		0x00, 0x00, 0x00, 0x01, 0x68, 0xEE, 0x3C, 0xB0,
		0x00, 0x00, 0x00, 0x01, 0x65, 0x88, 0x80, 0x01, 0x02, 0x03, 0x04,
	}
	h264P := []byte{0x00, 0x00, 0x00, 0x01, 0x21, 0x9A, 0xAA, 0xBB, 0xCC}
	g711aRaw := bytes.Repeat([]byte{0xD5, 0x2A}, 80)

	var stream bytes.Buffer
	stream.Write(buildXMTestIFrame(0x02, 13, 0xF0, 0x87, tNow, h264Key))
	stream.Write(buildXMTestAudioFrame(0x0E, 0x02, wrapHisiAudioBlock(g711aRaw)))
	stream.Write(buildXMTestPFrame(h264P))
	raw := stream.Bytes()

	// Split across multiple MsgMonitorData (1412) packets just like real 32 KiB NVR chunks.
	chunks := [][]byte{
		raw[:24],
		raw[24:64],
		raw[64:],
	}

	srv := startMockSofiaRealPlayServer(t, &mockSofiaRealPlayServer{
		expectedPwd: testRealPlayFixtureCred,
		mediaChunks: chunks,
		keepOpen:    true,
	})
	defer srv.close()

	host, port := srv.hostPort()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	sess, err := OpenRealPlay(ctx, RealPlayOptions{
		Host:              host,
		Port:              port,
		Username:          "admin",
		Password:          testRealPlayFixtureCred,
		Timeout:           3 * time.Second,
		KeepAliveInterval: 30 * time.Millisecond,
		ReadIdleTimeout:   2 * time.Second,
	}, 2, 0)
	if err != nil {
		t.Fatalf("OpenRealPlay: %v", err)
	}

	if sess.Channel() != 2 || sess.Stream() != 0 || sess.StreamType() != "Main" {
		t.Fatalf("unexpected session metadata: ch=%d stream=%d type=%q", sess.Channel(), sess.Stream(), sess.StreamType())
	}
	if sess.LoginInfo().ChannelNum != 16 {
		t.Fatalf("LoginInfo ChannelNum=%d, want 16", sess.LoginInfo().ChannelNum)
	}

	// Read 3 frames: I-frame -> G.711A Audio -> P-frame.
	f0, err := sess.ReadFrame(ctx)
	if err != nil {
		t.Fatalf("ReadFrame 0: %v", err)
	}
	if f0.Kind != dahua.FrameVideo || f0.Codec != dahua.CodecH264 || !f0.IsKeyframe || f0.Width != 1920 || f0.Height != 1080 {
		t.Fatalf("unexpected frame 0: %+v", f0)
	}
	if !bytes.Equal(f0.Payload, h264Key) {
		t.Fatalf("frame 0 payload mismatch")
	}

	f1, err := sess.ReadFrame(ctx)
	if err != nil {
		t.Fatalf("ReadFrame 1: %v", err)
	}
	if f1.Kind != dahua.FrameAudio || f1.Codec != dahua.CodecG711A || f1.SampleRate != 8000 || !bytes.Equal(f1.Payload, g711aRaw) {
		t.Fatalf("unexpected audio frame 1: %+v", f1)
	}

	f2, err := sess.ReadFrame(ctx)
	if err != nil {
		t.Fatalf("ReadFrame 2: %v", err)
	}
	if f2.Kind != dahua.FrameVideo || f2.Codec != dahua.CodecH264 || f2.IsKeyframe || !bytes.Equal(f2.Payload, h264P) {
		t.Fatalf("unexpected frame 2: %+v", f2)
	}
	if sess.BytesReceived() == 0 {
		t.Fatal("expected BytesReceived > 0")
	}

	// Wait for at least 1 background KeepAlive (MsgID 1006) tick.
	deadline := time.Now().Add(500 * time.Millisecond)
	for srv.kaCount.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if srv.kaCount.Load() < 1 {
		t.Fatalf("expected >=1 background KeepAlive tick, got %d", srv.kaCount.Load())
	}

	// Trigger MakeKeyFrame -> OPMonitor ForceIFrame (1410).
	if err := sess.MakeKeyFrame(); err != nil {
		t.Fatalf("MakeKeyFrame: %v", err)
	}

	// Clean idempotent Close().
	if err := sess.Close(); err != nil {
		t.Fatalf("Close #1: %v", err)
	}
	if err := sess.Close(); err != nil {
		t.Fatalf("Close #2: %v", err)
	}
	if err := sess.MakeKeyFrame(); !errors.Is(err, ErrRealPlayClosed) {
		t.Fatalf("MakeKeyFrame after Close = %v, want ErrRealPlayClosed", err)
	}

	// Allow server handler goroutine to process Stop+Logout.
	deadline = time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		srv.mu.Lock()
		done := srv.stopCount >= 1 && srv.logoutCount >= 1
		srv.mu.Unlock()
		if done {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	srv.mu.Lock()
	order := append([]string(nil), srv.order...)
	claimCh, claimStream := srv.claimCh, srv.claimStream
	startCh, startStream := srv.startCh, srv.startStream
	forceCount, stopCount, logoutCount := srv.forceCount, srv.stopCount, srv.logoutCount
	srv.mu.Unlock()

	if len(order) < 3 || order[0] != "login" || order[1] != "claim" || order[2] != "start" {
		t.Fatalf("wrong Sofia handshake order: %v (want login -> claim -> start)", order)
	}
	if claimCh != 2 || claimStream != "Main" || startCh != 2 || startStream != "Main" {
		t.Fatalf("unexpected channel/stream: claim=(%d,%s) start=(%d,%s)", claimCh, claimStream, startCh, startStream)
	}
	if forceCount != 1 || stopCount != 1 || logoutCount != 1 {
		t.Fatalf("unexpected op counts: force=%d stop=%d logout=%d", forceCount, stopCount, logoutCount)
	}

	// Verify no goroutine leaks after closing server and session.
	srv.close()
	deadline = time.Now().Add(500 * time.Millisecond)
	for runtime.NumGoroutine() > baseGoroutines+2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := runtime.NumGoroutine(); got > baseGoroutines+2 {
		t.Fatalf("potential goroutine leak: before=%d after=%d", baseGoroutines, got)
	}
}

func TestOpenRealPlayH265Extra1CustomDialerAndUnsupportedForceIFrame(t *testing.T) {
	tNow := time.Date(2026, 12, 7, 19, 5, 0, 0, time.Local)
	h265Key := []byte{
		0x00, 0x00, 0x00, 0x01, 0x40, 0x01, 0x0C, 0x01,
		0x00, 0x00, 0x00, 0x01, 0x42, 0x01, 0x01, 0x01,
		0x00, 0x00, 0x00, 0x01, 0x44, 0x01, 0xC1, 0x73,
		0x00, 0x00, 0x00, 0x01, 0x26, 0x01, 0xAF, 0x08,
	}
	h265P := []byte{0x00, 0x00, 0x00, 0x01, 0x02, 0x01, 0x33, 0x44}

	var stream bytes.Buffer
	stream.Write(buildXMTestIFrame(0x03, 15, 0xA0, 0x5A, tNow, h265Key))
	stream.Write(buildXMTestPFrame(h265P))

	srv := startMockSofiaRealPlayServer(t, &mockSofiaRealPlayServer{
		expectedPwd: testRealPlayFixtureCred,
		forceRet:    RetNoSupport, // Verify harmless fallback when ForceIFrame is unsupported.
		mediaChunks: [][]byte{stream.Bytes()},
		keepOpen:    true,
	})
	defer srv.close()

	host, port := srv.hostPort()
	var dialedAddrs []string
	var dialMu sync.Mutex
	customDial := func(ctx context.Context, network, addr string) (net.Conn, error) {
		dialMu.Lock()
		dialedAddrs = append(dialedAddrs, addr)
		dialMu.Unlock()
		// Reroute canonical :34567 to our mock ephemeral port to also test Port:80 -> 34567 mapping!
		var d net.Dialer
		return d.DialContext(ctx, network, srv.ln.Addr().String())
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Use Client.OpenRealPlay configured with Port: 80 (HTTP port in cameras.yaml) ->
	// must automatically target DefaultSofiaPort (34567) via DialContext for both sockets.
	cli := New(host, 80, "admin", testRealPlayFixtureCred, 3*time.Second)
	cli.SetDialContext(customDial)
	sess, err := cli.OpenRealPlay(ctx, 1, 1)
	if err != nil {
		t.Fatalf("Client.OpenRealPlay: %v", err)
	}
	defer sess.Close()
	_ = port

	dialMu.Lock()
	if len(dialedAddrs) != 2 || !strings.HasSuffix(dialedAddrs[0], ":34567") || !strings.HasSuffix(dialedAddrs[1], ":34567") {
		dialMu.Unlock()
		t.Fatalf("expected 2 dials to :34567 via DialContext, got %v", dialedAddrs)
	}
	dialMu.Unlock()

	f0, err := sess.ReadFrame(ctx)
	if err != nil {
		t.Fatalf("ReadFrame 0: %v", err)
	}
	if f0.Kind != dahua.FrameVideo || f0.Codec != dahua.CodecH265 || !f0.IsKeyframe || f0.Width != 1280 || f0.Height != 720 {
		t.Fatalf("unexpected H.265 keyframe: %+v", f0)
	}
	f1, err := sess.ReadFrame(ctx)
	if err != nil {
		t.Fatalf("ReadFrame 1: %v", err)
	}
	if f1.Kind != dahua.FrameVideo || f1.Codec != dahua.CodecH265 || f1.IsKeyframe {
		t.Fatalf("unexpected H.265 P-frame: %+v", f1)
	}

	// Ret=102 on ForceIFrame must degrade harmlessly to nil.
	if err := sess.MakeKeyFrame(); err != nil {
		t.Fatalf("MakeKeyFrame expected harmless nil on RetNoSupport, got %v", err)
	}

	srv.mu.Lock()
	if srv.claimStream != "Extra1" || srv.startStream != "Extra1" {
		srv.mu.Unlock()
		t.Fatalf("expected Extra1 stream, got claim=%q start=%q", srv.claimStream, srv.startStream)
	}
	srv.mu.Unlock()
}

func TestOpenRealPlayAuthErrorsAndConcurrentCloseUnblocksReadFrame(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// 1. Wrong password -> ErrAuthFailed.
	srvAuth := startMockSofiaRealPlayServer(t, &mockSofiaRealPlayServer{
		expectedPwd: testRealPlayFixtureCred,
	})
	host, port := srvAuth.hostPort()
	_, err := OpenRealPlay(ctx, RealPlayOptions{
		Host:     host,
		Port:     port,
		Username: "admin",
		Password: testRealPlayFixtureCred + "-wrong",
	}, 0, 0)
	srvAuth.close()
	if !errors.Is(err, ErrAuthFailed) {
		t.Fatalf("wrong cred error = %v, want ErrAuthFailed", err)
	}

	// 2. RSA-hardened device (Ret=205) -> ErrRSAHandshakeRequired.
	srvRSA := startMockSofiaRealPlayServer(t, &mockSofiaRealPlayServer{
		loginRet: RetRSARequired,
	})
	host, port = srvRSA.hostPort()
	_, err = OpenRealPlay(ctx, RealPlayOptions{
		Host:     host,
		Port:     port,
		Username: "admin",
		Password: testRealPlayFixtureCred,
	}, 0, 0)
	srvRSA.close()
	if !errors.Is(err, ErrRSAHandshakeRequired) {
		t.Fatalf("Ret=205 error = %v, want ErrRSAHandshakeRequired", err)
	}

	// 3. Quiet stream: concurrent Close() must unblock ReadFrame immediately without race.
	srvQuiet := startMockSofiaRealPlayServer(t, &mockSofiaRealPlayServer{
		expectedPwd: testRealPlayFixtureCred,
		keepOpen:    true,
	})
	defer srvQuiet.close()
	host, port = srvQuiet.hostPort()

	sess, err := OpenRealPlay(ctx, RealPlayOptions{
		Host:              host,
		Port:              port,
		Username:          "admin",
		Password:          testRealPlayFixtureCred,
		KeepAliveInterval: 25 * time.Millisecond,
		ReadIdleTimeout:   5 * time.Second,
	}, 0, 0)
	if err != nil {
		t.Fatalf("OpenRealPlay quiet: %v", err)
	}

	readErrCh := make(chan error, 1)
	go func() {
		_, rerr := sess.ReadFrame(ctx)
		readErrCh <- rerr
	}()

	time.Sleep(40 * time.Millisecond)
	closeStart := time.Now()
	if err := sess.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	select {
	case rerr := <-readErrCh:
		if !errors.Is(rerr, io.EOF) {
			t.Fatalf("ReadFrame after Close = %v, want io.EOF", rerr)
		}
	case <-time.After(1 * time.Second):
		t.Fatal("ReadFrame did not unblock promptly on Close()")
	}
	if time.Since(closeStart) > 500*time.Millisecond {
		t.Fatalf("Close took too long: %v", time.Since(closeStart))
	}
}
