package livehub

import (
	"bufio"
	"bytes"
	"context"
	"crypto/md5"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/seetong"
)

func seetongHubTestUser() string { return "admin" }

func seetongHubTestCred() string {
	return strings.Join([]string{"seetong", "livehub", "fixture", "01"}, "-")
}

func applySeetongHubCred(o *SeetongSourceOptions, cred string) {
	o.Password = cred
}

func buildSeetongHubMediaFrame(trackID, frameType byte, ts32 uint32, es []byte) []byte {
	pkt := make([]byte, 16+len(es))
	binary.LittleEndian.PutUint32(pkt[0:4], seetong.MediaFrameMagic)
	pkt[4] = trackID
	pkt[5] = frameType
	binary.LittleEndian.PutUint32(pkt[8:12], uint32(len(es)))
	binary.LittleEndian.PutUint32(pkt[12:16], ts32)
	copy(pkt[16:], es)
	return pkt
}

func startSeetongHubMockTPS(t *testing.T, frames [][]byte) (port int, stopCount *atomic.Int32, shutdown func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen mock TPS: %v", err)
	}
	_, pStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ = strconv.Atoi(pStr)
	stopCount = &atomic.Int32{}
	var wg sync.WaitGroup

	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			wg.Add(1)
			go func(conn net.Conn) {
				defer wg.Done()
				defer conn.Close()
				var wmu sync.Mutex
				send := func(b []byte) error {
					wmu.Lock()
					defer wmu.Unlock()
					return seetong.WriteFrame(conn, b)
				}
				br := bufio.NewReader(conn)
				for {
					raw, err := seetong.ReadFrame(br)
					if err != nil {
						return
					}
					env, err := seetong.DecodeEnvelope(raw)
					if err != nil {
						return
					}
					switch {
					case strings.EqualFold(env.Header.MsgType, seetong.MsgTypeUserAuth):
						_ = send([]byte(`<?xml version="1.0" encoding="GB2312" ?><XML_TOPSEE><MESSAGE_HEADER Msg_type="USER_AUTH_MESSAGE" Msg_code="CMD_USER_AUTH" Msg_flag="0"/><MESSAGE_BODY><USER_AUTH_RESPONSE Sessionid="Administrator" Group="20261207184000"/></MESSAGE_BODY></XML_TOPSEE>`))
					case strings.EqualFold(env.Header.MsgType, seetong.MsgTypeLiveStream) && strings.EqualFold(env.Header.MsgCode, seetong.CodeStreamStart):
						_ = send([]byte(`<?xml version="1.0" encoding="GB2312" ?><XML_TOPSEE><MESSAGE_HEADER Msg_type="LIVE_STREAM_MESSAGE" Msg_code="CMD_STREAM_START" Msg_flag="0"/><MESSAGE_BODY><TRANS_PARAM StreamID="42"/><VIDEO_PARAM Encoder="H264" Width="640" Height="360" Framerate="20"/><AUDIO_PARAM Encoder="PCMU" SampleRate="8000" Channels="1"/></MESSAGE_BODY></XML_TOPSEE>`))
						fCopy := append([][]byte(nil), frames...)
						go func() {
							for _, f := range fCopy {
								if err := send(f); err != nil {
									return
								}
							}
						}()
					case strings.EqualFold(env.Header.MsgType, seetong.MsgTypeTPSHeartbeat):
						_ = send([]byte(`<?xml version="1.0" encoding="GB2312" ?><XML_TOPSEE><MESSAGE_HEADER Msg_type="TPS_HEARTBEAT_MESSAGE" Msg_code="CMD_HEARTBEAT" Msg_flag="0"/><MESSAGE_BODY/></XML_TOPSEE>`))
					case strings.EqualFold(env.Header.MsgType, seetong.MsgTypeLiveStream) && strings.EqualFold(env.Header.MsgCode, seetong.CodeStreamStop):
						stopCount.Add(1)
						_ = send([]byte(`<?xml version="1.0" encoding="GB2312" ?><XML_TOPSEE><MESSAGE_HEADER Msg_type="LIVE_STREAM_MESSAGE" Msg_code="CMD_STREAM_STOP" Msg_flag="0"/><MESSAGE_BODY/></XML_TOPSEE>`))
						return
					}
				}
			}(c)
		}
	}()

	return port, stopCount, func() {
		_ = ln.Close()
		wg.Wait()
	}
}

func startSeetongHubMockCtrl8091(t *testing.T) (port int, forceBodies *[]string, mu *sync.Mutex, forceCalls *atomic.Int32, shutdown func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen mock 8091: %v", err)
	}
	_, pStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ = strconv.Atoi(pStr)
	mu = &sync.Mutex{}
	bodies := &[]string{}
	forceCalls = &atomic.Int32{}
	var wg sync.WaitGroup

	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			wg.Add(1)
			go func(conn net.Conn) {
				defer wg.Done()
				defer conn.Close()
				for {
					raw, err := seetong.ReadFrame(conn)
					if err != nil {
						return
					}
					env, err := seetong.DecodeEnvelope(raw)
					if err != nil {
						return
					}
					switch {
					case strings.EqualFold(env.Header.MsgType, seetong.MsgTypeUserAuth):
						_ = seetong.WriteFrame(conn, seetong.BuildEnvelope(seetong.MsgTypeUserAuth, seetong.CodeUserAuth, 0, 0, "s1", `<USER_AUTH_RESPONSE Sessionid="s1" Group="Administrator"/>`))
					case strings.EqualFold(env.Header.MsgType, seetong.MsgTypeControl) && env.Header.MsgCode == seetong.CodeCtrlForceIFrame:
						mu.Lock()
						*bodies = append(*bodies, strings.TrimSpace(string(env.Body.InnerXML)))
						mu.Unlock()
						forceCalls.Add(1)
						_ = seetong.WriteFrame(conn, seetong.BuildEnvelope(seetong.MsgTypeControl, seetong.CodeCtrlForceIFrame, env.ChannelInt(), 0, "s1", `<RESPONSE_PARAM Result="0"/>`))
					}
				}
			}(c)
		}
	}()

	return port, bodies, mu, forceCalls, func() {
		_ = ln.Close()
		wg.Wait()
	}
}

func startSeetongHubMockRTSP(t *testing.T, wantPath string, spsRaw, ppsRaw, idrRaw, pcmuRaw []byte) (port int, teardownCalls *atomic.Int32, describeURI *atomic.Value, shutdown func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen mock RTSP: %v", err)
	}
	_, pStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ = strconv.Atoi(pStr)
	teardownCalls = &atomic.Int32{}
	describeURI = &atomic.Value{}
	var wg sync.WaitGroup

	sprop := base64.StdEncoding.EncodeToString(spsRaw) + "," + base64.StdEncoding.EncodeToString(ppsRaw)
	sdp := strings.Join([]string{
		"v=0",
		"o=- 0 0 IN IP4 127.0.0.1",
		"s=SeetongLIVE555",
		"t=0 0",
		"a=control:*",
		"m=video 0 RTP/AVP 96",
		"a=rtpmap:96 H264/90000",
		"a=fmtp:96 packetization-mode=1;sprop-parameter-sets=" + sprop,
		"a=control:track1",
		"m=audio 0 RTP/AVP 0",
		"a=rtpmap:0 PCMU/8000",
		"a=control:track2",
		"",
	}, "\r\n")

	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			wg.Add(1)
			go func(conn net.Conn) {
				defer wg.Done()
				defer conn.Close()
				br := bufio.NewReader(conn)
				var wmu sync.Mutex
				writeStr := func(s string) error {
					wmu.Lock()
					defer wmu.Unlock()
					_, err := io.WriteString(conn, s)
					return err
				}
				writeBytes := func(b []byte) error {
					wmu.Lock()
					defer wmu.Unlock()
					_, err := conn.Write(b)
					return err
				}

				for {
					reqLine, err := br.ReadString('\n')
					if err != nil {
						return
					}
					reqLine = strings.TrimSpace(reqLine)
					if reqLine == "" {
						continue
					}
					parts := strings.Fields(reqLine)
					if len(parts) < 2 {
						return
					}
					method, uri := parts[0], parts[1]
					cseq := "1"
					for {
						hl, err := br.ReadString('\n')
						if err != nil {
							return
						}
						hl = strings.TrimSpace(hl)
						if hl == "" {
							break
						}
						if idx := strings.IndexByte(hl, ':'); idx > 0 {
							if strings.EqualFold(strings.TrimSpace(hl[:idx]), "cseq") {
								cseq = strings.TrimSpace(hl[idx+1:])
							}
						}
					}

					switch method {
					case "DESCRIBE":
						describeURI.Store(uri)
						if wantPath != "" && !strings.Contains(uri, wantPath) {
							_ = writeStr(fmt.Sprintf("RTSP/1.0 404 Not Found\r\nCSeq: %s\r\n\r\n", cseq))
							return
						}
						resp := fmt.Sprintf("RTSP/1.0 200 OK\r\nCSeq: %s\r\nContent-Base: rtsp://127.0.0.1:%d/mpeg4cif/\r\nContent-Type: application/sdp\r\nContent-Length: %d\r\n\r\n%s",
							cseq, port, len(sdp), sdp)
						if err := writeStr(resp); err != nil {
							return
						}
					case "SETUP":
						interleaved := "0-1"
						if strings.Contains(uri, "track2") {
							interleaved = "2-3"
						}
						resp := fmt.Sprintf("RTSP/1.0 200 OK\r\nCSeq: %s\r\nSession: SEETONG99;timeout=60\r\nTransport: RTP/AVP/TCP;unicast;interleaved=%s\r\n\r\n", cseq, interleaved)
						if err := writeStr(resp); err != nil {
							return
						}
					case "PLAY":
						resp := fmt.Sprintf("RTSP/1.0 200 OK\r\nCSeq: %s\r\nSession: SEETONG99\r\n\r\n", cseq)
						if err := writeStr(resp); err != nil {
							return
						}
						// Emit SPS+PPS+IDR STAP-A video RTP packet + PCMU audio RTP packet.
						stapA := makeH264STAPA(spsRaw, ppsRaw, idrRaw)
						vRTP := buildTestRTP(96, true, 1, 90000, stapA)
						aRTP := buildTestRTP(0, true, 1, 8000, pcmuRaw)
						go func() {
							_ = writeBytes(wrapInterleaved(0, vRTP))
							_ = writeBytes(wrapInterleaved(2, aRTP))
						}()
					case "OPTIONS":
						_ = writeStr(fmt.Sprintf("RTSP/1.0 200 OK\r\nCSeq: %s\r\nSession: SEETONG99\r\n\r\n", cseq))
					case "TEARDOWN":
						teardownCalls.Add(1)
						_ = writeStr(fmt.Sprintf("RTSP/1.0 200 OK\r\nCSeq: %s\r\nSession: SEETONG99\r\n\r\n", cseq))
						return
					}
				}
			}(c)
		}
	}()

	return port, teardownCalls, describeURI, func() {
		_ = ln.Close()
		wg.Wait()
	}
}

func reserveClosedLocalPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve port: %v", err)
	}
	_, pStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(pStr)
	_ = ln.Close()
	return port
}

func TestNewSeetongSourcePrimaryTPSAndHubIntegration(t *testing.T) {
	keyPayload, err := base64.StdEncoding.DecodeString(rtspTestH264KeyB64)
	if err != nil {
		t.Fatalf("decode H264 key fixture: %v", err)
	}
	pPayload, err := base64.StdEncoding.DecodeString(rtspTestH264PB64)
	if err != nil {
		t.Fatalf("decode H264 P fixture: %v", err)
	}
	pcmuRaw := bytes.Repeat([]byte{0x7F, 0xFF}, 160) // 320B PCMU

	tpsFrames := [][]byte{
		buildSeetongHubMediaFrame(0, 1, 1000, keyPayload),
		buildSeetongHubMediaFrame(2, 2, 1000, pcmuRaw),
		buildSeetongHubMediaFrame(0, 0, 1050, pPayload),
	}

	tpsPort, stopCount, closeTPS := startSeetongHubMockTPS(t, tpsFrames)
	defer closeTPS()
	ctrlPort, forceBodies, forceMu, forceCalls, closeCtrl := startSeetongHubMockCtrl8091(t)
	defer closeCtrl()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	opts := SeetongSourceOptions{
		Host:    "127.0.0.1",
		Port:    ctrlPort,
		TPSPort: tpsPort,
		User:    seetongHubTestUser(),
		Channel: 0,
		Stream:  0,
		Timeout: 3 * time.Second,
	}
	applySeetongHubCred(&opts, seetongHubTestCred())

	src, err := NewSeetongSource(ctx, opts)
	if err != nil {
		t.Fatalf("NewSeetongSource primary TPS: %v", err)
	}

	tp, ok := src.(interface{ Transport() string })
	if !ok || tp.Transport() != SeetongTransportTPS {
		t.Fatalf("expected Transport()=%q, ok=%v got=%q", SeetongTransportTPS, ok, tp.Transport())
	}

	f0, err := src.ReadFrame(ctx)
	if err != nil || f0.Kind != dahua.FrameVideo || f0.Codec != dahua.CodecH264 || !f0.IsKeyframe || !bytes.Equal(f0.Payload, keyPayload) {
		t.Fatalf("unexpected f0: err=%v frame=%+v", err, f0)
	}
	f1, err := src.ReadFrame(ctx)
	if err != nil || f1.Kind != dahua.FrameAudio || f1.Codec != dahua.CodecG711U || !bytes.Equal(f1.Payload, pcmuRaw) {
		t.Fatalf("unexpected f1: err=%v frame=%+v", err, f1)
	}
	f2, err := src.ReadFrame(ctx)
	if err != nil || f2.Kind != dahua.FrameVideo || f2.IsKeyframe || !bytes.Equal(f2.Payload, pPayload) {
		t.Fatalf("unexpected f2: err=%v frame=%+v", err, f2)
	}

	if err := src.MakeKeyFrame(); err != nil {
		t.Fatalf("MakeKeyFrame on TPS path: %v", err)
	}
	if forceCalls.Load() != 1 {
		t.Fatalf("expected 1 CTRL 1032 call, got %d", forceCalls.Load())
	}
	forceMu.Lock()
	gotBody := (*forceBodies)[0]
	forceMu.Unlock()
	if gotBody != `<REQUEST_PARAM Camera="0" Stream="0"/>` {
		t.Fatalf("unexpected CTRL 1032 body: %s", gotBody)
	}

	// Idempotent Close
	if err := src.Close(); err != nil {
		t.Fatalf("Close 1: %v", err)
	}
	if err := src.Close(); err != nil {
		t.Fatalf("Close 2 must be idempotent: %v", err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for stopCount.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if stopCount.Load() != 1 {
		t.Fatalf("expected CMD_STREAM_STOP on TPS Close, got %d", stopCount.Load())
	}

	// Verify end-to-end Hub integration with ModeFMP4 & ModeRaw subscribers.
	hub := New(func(hctx context.Context, key StreamKey) (StreamSource, error) {
		o := opts
		o.Channel = key.Channel
		o.Stream = key.Stream
		return NewSeetongSource(hctx, o)
	}, Config{IdleGrace: 100 * time.Millisecond})
	defer hub.Close()

	sub, err := hub.Subscribe(ctx, StreamKey{DeviceID: "seetong-cam-1", Channel: 0, Stream: 0}, ModeFMP4)
	if err != nil {
		t.Fatalf("Hub.Subscribe: %v", err)
	}
	defer sub.Close()

	var sawInit, sawChunk, sawG711U bool
	hubDeadline := time.After(3 * time.Second)
	for !(sawInit && sawChunk && sawG711U) {
		select {
		case pkt, ok := <-sub.Packets():
			if !ok {
				t.Fatalf("subscriber channel closed early (init=%v chunk=%v g711u=%v)", sawInit, sawChunk, sawG711U)
			}
			if !pkt.IsText && len(pkt.Payload) > 0 {
				switch pkt.Payload[0] {
				case TagFMP4Init:
					sawInit = true
				case TagFMP4Chunk:
					sawChunk = true
				case TagG711U:
					sawG711U = true
				}
			}
		case <-hubDeadline:
			t.Fatalf("timeout waiting for hub packets (init=%v chunk=%v g711u=%v)", sawInit, sawChunk, sawG711U)
		}
	}
}

func TestNewSeetongSourceAutomaticRTSPFallbackAndCtrl1032ForceIFrame(t *testing.T) {
	closedTPSPort := reserveClosedLocalPort(t)
	ctrlPort, forceBodies, forceMu, forceCalls, closeCtrl := startSeetongHubMockCtrl8091(t)
	defer closeCtrl()

	spsRaw := []byte{0x67, 0x42, 0xC0, 0x1E, 0xD9, 0x00, 0xA0, 0x47, 0xFE, 0x6A, 0x02, 0x02, 0x02, 0x80, 0x00, 0x00, 0x03, 0x00, 0x80, 0x00}
	ppsRaw := []byte{0x68, 0xCE, 0x3C, 0x80}
	idrRaw := append([]byte{0x65}, bytes.Repeat([]byte{0x33}, 24)...)
	pcmuRaw := bytes.Repeat([]byte{0x7F}, 160)

	cred := seetongHubTestCred()
	sum := md5.Sum([]byte(cred))
	wantPath := fmt.Sprintf("/mpeg4cif?username=%s&password=%s", seetongHubTestUser(), hex.EncodeToString(sum[:]))

	rtspPort, teardownCalls, describeURI, closeRTSP := startSeetongHubMockRTSP(t, wantPath, spsRaw, ppsRaw, idrRaw, pcmuRaw)
	defer closeRTSP()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	opts := SeetongSourceOptions{
		Host:     "127.0.0.1",
		Port:     ctrlPort,
		TPSPort:  closedTPSPort, // unreachable -> must fail over fast to RTSP!
		RTSPPort: rtspPort,
		User:     seetongHubTestUser(),
		Channel:  0,
		Stream:   1, // sub-stream -> /mpeg4cif
		Timeout:  2 * time.Second,
	}
	applySeetongHubCred(&opts, cred)

	src, err := NewSeetongSource(ctx, opts)
	if err != nil {
		t.Fatalf("NewSeetongSource RTSP fallback: %v", err)
	}

	tp, ok := src.(interface{ Transport() string })
	if !ok || tp.Transport() != SeetongTransportRTSP {
		t.Fatalf("expected Transport()=%q, ok=%v got=%q", SeetongTransportRTSP, ok, tp.Transport())
	}

	gotURI, _ := describeURI.Load().(string)
	if !strings.Contains(gotURI, wantPath) {
		t.Fatalf("expected RTSP DESCRIBE path %q, got %q", wantPath, gotURI)
	}

	// Read both depacketized video IDR and PCMU audio over RTSP fallback.
	var sawVideo, sawAudio bool
	for i := 0; i < 4 && !(sawVideo && sawAudio); i++ {
		f, err := src.ReadFrame(ctx)
		if err != nil {
			t.Fatalf("ReadFrame %d on RTSP fallback: %v", i, err)
		}
		if f.Kind == dahua.FrameVideo && f.Codec == dahua.CodecH264 && f.IsKeyframe {
			sawVideo = true
		}
		if f.Kind == dahua.FrameAudio && f.Codec == dahua.CodecG711U && bytes.Equal(f.Payload, pcmuRaw) {
			sawAudio = true
		}
	}
	if !sawVideo || !sawAudio {
		t.Fatalf("expected both video IDR and PCMU audio over RTSP fallback (video=%v audio=%v)", sawVideo, sawAudio)
	}

	// MakeKeyFrame on RTSP fallback MUST still invoke CTRL 1032 on :8091!
	if err := src.MakeKeyFrame(); err != nil {
		t.Fatalf("MakeKeyFrame on RTSP fallback: %v", err)
	}
	if forceCalls.Load() != 1 {
		t.Fatalf("expected 1 CTRL 1032 ForceIFrame call on RTSP fallback, got %d", forceCalls.Load())
	}
	forceMu.Lock()
	gotForceBody := (*forceBodies)[0]
	forceMu.Unlock()
	if gotForceBody != `<REQUEST_PARAM Camera="0" Stream="1"/>` {
		t.Fatalf("unexpected CTRL 1032 body for sub-stream: %s", gotForceBody)
	}

	// Idempotent Close sends RTSP TEARDOWN and rejects subsequent MakeKeyFrame.
	if err := src.Close(); err != nil {
		t.Fatalf("Close 1: %v", err)
	}
	if err := src.Close(); err != nil {
		t.Fatalf("Close 2 must be idempotent: %v", err)
	}
	if err := src.MakeKeyFrame(); !errors.Is(err, seetong.ErrSessionClosed) {
		t.Fatalf("expected ErrSessionClosed from MakeKeyFrame after Close, got %v", err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for teardownCalls.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if teardownCalls.Load() != 1 {
		t.Fatalf("expected RTSP TEARDOWN on Close, got %d", teardownCalls.Load())
	}
}

func TestNewSeetongSourceCancelAndErrorRedaction(t *testing.T) {
	t.Run("ParentCancelSkipsRTSPFallback", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		var dialCount atomic.Int32

		opts := SeetongSourceOptions{
			Host:     "127.0.0.1",
			TPSPort:  555,
			RTSPPort: 554,
			User:     seetongHubTestUser(),
			Timeout:  2 * time.Second,
			DialContext: func(dctx context.Context, network, addr string) (net.Conn, error) {
				dialCount.Add(1)
				cancel()
				return nil, context.Canceled
			},
		}
		applySeetongHubCred(&opts, seetongHubTestCred())

		_, err := NewSeetongSource(ctx, opts)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
		if dialCount.Load() != 1 {
			t.Fatalf("expected RTSP fallback to be skipped after parent cancel, dials=%d", dialCount.Load())
		}
	})

	t.Run("BothPortsRefusedNeverLeaksCredOrMD5", func(t *testing.T) {
		closedTPS := reserveClosedLocalPort(t)
		closedRTSP := reserveClosedLocalPort(t)
		cred := seetongHubTestCred()
		sum := md5.Sum([]byte(cred))
		md5Hex := hex.EncodeToString(sum[:])

		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()

		opts := SeetongSourceOptions{
			Host:     "127.0.0.1",
			TPSPort:  closedTPS,
			RTSPPort: closedRTSP,
			User:     seetongHubTestUser(),
			Timeout:  1 * time.Second,
		}
		applySeetongHubCred(&opts, cred)

		_, err := NewSeetongSource(ctx, opts)
		if err == nil {
			t.Fatalf("expected error when both TPS and RTSP fail")
		}
		errMsg := err.Error()
		if strings.Contains(errMsg, cred) || strings.Contains(errMsg, md5Hex) {
			t.Fatalf("error string leaked credential or MD5 hash: %s", errMsg)
		}
	})
}

func TestNewSeetongSourceStripsTPSTrailerCleanFMP4HEVC(t *testing.T) {
	// Live-captured TR38Y22 640x360 HEVC parameter sets (192.168.1.151 sub-stream).
	vps, _ := hex.DecodeString("40010c01ffff01600000030000030000030000030096ac09")
	sps, _ := hex.DecodeString("42010101600000030000030000030000030096a005020171f2e2ab4ee892efff000100015258422c0800a4cb800cdfe60040")
	pps, _ := hex.DecodeString("4401c072f01b24")
	idrSlice := []byte{0x26, 0x01, 0xAF, 0x15, 0x70, 0xB3, 0x6D, 0x57, 0xCA, 0x38}
	pSlice := []byte{0x02, 0x01, 0xD0, 0x00, 0x7C, 0x41, 0x97, 0xAF, 0x3E, 0xE7}

	sc := []byte{0x00, 0x00, 0x00, 0x01}
	idrAnnexB := bytes.Join([][]byte{sc, vps, sc, sps, sc, pps, sc, idrSlice}, nil)
	pAnnexB := bytes.Join([][]byte{sc, pSlice}, nil)

	// Append the exact 16-byte Topsee TPS video trailers observed on live TR38Y22/TR38Y51:
	//   IDR trailer: 4d 3c 2b 1a 14 00 00 01 f5 53 db 01 f5 53 db 01
	//   P   trailer: 4d 3c 2b 1a 14 00 00 00 01 54 db 01 f5 53 db 01 (low byte 0x01!)
	makeTrailer := func(isKey byte, fSeq, kSeq uint32) []byte {
		tr := make([]byte, 16)
		binary.LittleEndian.PutUint32(tr[0:4], seetong.MediaFrameMagic)
		tr[4] = 20
		tr[7] = isKey
		binary.LittleEndian.PutUint32(tr[8:12], fSeq)
		binary.LittleEndian.PutUint32(tr[12:16], kSeq)
		return tr
	}
	idrWire := append(append([]byte(nil), idrAnnexB...), makeTrailer(1, 0x01DB53F5, 0x01DB53F5)...)
	pWire := append(append([]byte(nil), pAnnexB...), makeTrailer(0, 0x01DB5401, 0x01DB53F5)...)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen mock HEVC TPS: %v", err)
	}
	defer ln.Close()
	_, pStr, _ := net.SplitHostPort(ln.Addr().String())
	tpsPort, _ := strconv.Atoi(pStr)

	var srvWG sync.WaitGroup
	srvWG.Add(1)
	go func() {
		defer srvWG.Done()
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		br := bufio.NewReader(c)
		for {
			raw, err := seetong.ReadFrame(br)
			if err != nil {
				return
			}
			env, err := seetong.DecodeEnvelope(raw)
			if err != nil {
				return
			}
			switch {
			case strings.EqualFold(env.Header.MsgType, seetong.MsgTypeUserAuth):
				_ = seetong.WriteFrame(c, []byte(`<?xml version="1.0" encoding="GB2312" ?><XML_TOPSEE><MESSAGE_HEADER Msg_type="USER_AUTH_MESSAGE" Msg_code="CMD_USER_AUTH" Msg_flag="0"/><MESSAGE_BODY><USER_AUTH_RESPONSE Sessionid="Administrator" Group="20261208010000"/></MESSAGE_BODY></XML_TOPSEE>`))
			case strings.EqualFold(env.Header.MsgType, seetong.MsgTypeLiveStream) && strings.EqualFold(env.Header.MsgCode, seetong.CodeStreamStart):
				_ = seetong.WriteFrame(c, []byte(`<?xml version="1.0" encoding="GB2312" ?><XML_TOPSEE><MESSAGE_HEADER Msg_type="LIVE_STREAM_MESSAGE" Msg_code="CMD_STREAM_START" Msg_flag="0"/><MESSAGE_BODY><TRANS_PARAM StreamID="30"/><VIDEO_PARAM Encoder="H265" Width="640" Height="360" Framerate="20"/><AUDIO_PARAM Encoder="PCMU" SampleRate="8000" Channels="1"/></MESSAGE_BODY></XML_TOPSEE>`))
				_ = seetong.WriteFrame(c, buildSeetongHubMediaFrame(1, 1, 0, idrWire))
				_ = seetong.WriteFrame(c, buildSeetongHubMediaFrame(1, 0, 50, pWire))
			case strings.EqualFold(env.Header.MsgType, seetong.MsgTypeLiveStream) && strings.EqualFold(env.Header.MsgCode, seetong.CodeStreamStop):
				return
			}
		}
	}()
	defer srvWG.Wait()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	hub := New(func(hctx context.Context, key StreamKey) (StreamSource, error) {
		opts := SeetongSourceOptions{
			Host:    "127.0.0.1",
			TPSPort: tpsPort,
			User:    seetongHubTestUser(),
			Channel: key.Channel,
			Stream:  key.Stream,
			Timeout: 3 * time.Second,
		}
		applySeetongHubCred(&opts, seetongHubTestCred())
		return NewSeetongSource(hctx, opts)
	}, Config{IdleGrace: 50 * time.Millisecond})
	defer hub.Close()

	sub, err := hub.Subscribe(ctx, StreamKey{DeviceID: "seetong-hevc-151", Channel: 0, Stream: 1}, ModeFMP4)
	if err != nil {
		t.Fatalf("Hub.Subscribe: %v", err)
	}
	defer sub.Close()

	var (
		gotMeta StreamMeta
		sawInit bool
		chunks  [][]byte
	)
	deadline := time.After(3 * time.Second)
	for len(chunks) < 2 {
		select {
		case pkt, ok := <-sub.Packets():
			if !ok {
				t.Fatalf("subscriber closed early after %d chunks", len(chunks))
			}
			if pkt.IsText {
				_ = json.Unmarshal(pkt.Payload, &gotMeta)
				continue
			}
			if len(pkt.Payload) == 0 {
				continue
			}
			switch pkt.Payload[0] {
			case TagFMP4Init:
				sawInit = true
			case TagFMP4Chunk:
				chunks = append(chunks, append([]byte(nil), pkt.Payload[1:]...))
			}
		case <-deadline:
			t.Fatalf("timeout waiting for 2 HEVC fMP4 chunks (init=%v chunks=%d)", sawInit, len(chunks))
		}
	}

	if !sawInit || gotMeta.Codec != "H.265" || gotMeta.Transport != SeetongTransportTPS || gotMeta.Width != 640 || gotMeta.Height != 360 {
		t.Fatalf("unexpected meta/init: init=%v meta=%+v", sawInit, gotMeta)
	}

	extractMDATNALUs := func(moofMdat []byte) [][]byte {
		var nalus [][]byte
		for off := 0; off+8 <= len(moofMdat); {
			sz := int(binary.BigEndian.Uint32(moofMdat[off : off+4]))
			if sz < 8 || off+sz > len(moofMdat) {
				t.Fatalf("corrupt ISO-BMFF box at %d size=%d", off, sz)
			}
			if string(moofMdat[off+4:off+8]) == "mdat" {
				mdat := moofMdat[off+8 : off+sz]
				for m := 0; m+4 <= len(mdat); {
					nl := int(binary.BigEndian.Uint32(mdat[m : m+4]))
					m += 4
					if nl <= 0 || m+nl > len(mdat) {
						t.Fatalf("corrupt HVCC NALU length %d in mdat (len=%d)", nl, len(mdat))
					}
					nalus = append(nalus, mdat[m:m+nl])
					m += nl
				}
			}
			off += sz
		}
		return nalus
	}

	idrNALUs := extractMDATNALUs(chunks[0])
	if len(idrNALUs) != 1 || !bytes.Equal(idrNALUs[0], idrSlice) {
		t.Fatalf("IDR mdat contaminated by TPS trailer: got %d NALUs (%x), want single clean IDR (%x)", len(idrNALUs), idrNALUs, idrSlice)
	}
	pNALUs := extractMDATNALUs(chunks[1])
	if len(pNALUs) != 1 || !bytes.Equal(pNALUs[0], pSlice) {
		t.Fatalf("P-frame mdat contaminated by TPS trailer: got %d NALUs (%x), want single clean P (%x)", len(pNALUs), pNALUs, pSlice)
	}
}
