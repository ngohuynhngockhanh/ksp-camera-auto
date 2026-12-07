package seetong

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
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
)

func rpTestUser() string { return "admin" }

func rpTestCred() string {
	return strings.Join([]string{"seetong", "tps", "fixture", "01"}, "-")
}

func rpBadCred() string {
	return strings.Join([]string{"wrong", "tps", "fixture", "99"}, "-")
}

func applyRPCred(o *RealPlayOptions, cred string) {
	o.Password = cred
}

func buildTPSMediaFrame(trackID, frameType byte, ts32 uint32, es []byte, overrideDataLen ...uint32) []byte {
	dlen := uint32(len(es))
	if len(overrideDataLen) > 0 {
		dlen = overrideDataLen[0]
	}
	pkt := make([]byte, tpsMediaHeaderSize+len(es))
	binary.LittleEndian.PutUint32(pkt[0:4], MediaFrameMagic)
	pkt[4] = trackID
	pkt[5] = frameType
	binary.LittleEndian.PutUint32(pkt[8:12], dlen)
	binary.LittleEndian.PutUint32(pkt[12:16], ts32)
	copy(pkt[tpsMediaHeaderSize:], es)
	return pkt
}

type mockTPSServerConfig struct {
	validUser         string
	validCred         string
	swapAuthFields    bool
	missingAuthResp   bool
	preAuthStaleFrame bool
	preAuthAlarm      bool
	preAuthHeartbeat  bool
	rejectStart       bool
	streamID          string
	videoParamXML     string
	audioParamXML     string
	framesToSend      [][]byte // outer frame payloads (binary 0x1A2B3C4D or XML)
	holdOpen          bool
}

type mockTPSServer struct {
	ln   net.Listener
	port int
	cfg  mockTPSServerConfig

	mu             sync.Mutex
	startBodyXML   string
	stopBodyXML    string
	heartbeatCount atomic.Int32
	stopCount      atomic.Int32
	stopCh         chan struct{}

	wg sync.WaitGroup
}

func startMockTPSServer(t *testing.T, cfg mockTPSServerConfig) *mockTPSServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen mock TPS: %v", err)
	}
	_, pStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(pStr)
	if cfg.validUser == "" {
		cfg.validUser = rpTestUser()
	}
	if cfg.validCred == "" {
		cfg.validCred = rpTestCred()
	}
	if cfg.streamID == "" {
		cfg.streamID = "30"
	}

	s := &mockTPSServer{
		ln:     ln,
		port:   port,
		cfg:    cfg,
		stopCh: make(chan struct{}),
	}

	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			s.wg.Add(1)
			go s.serveConn(conn)
		}
	}()
	return s
}

func (s *mockTPSServer) Close() {
	_ = s.ln.Close()
	select {
	case <-s.stopCh:
	default:
		close(s.stopCh)
	}
	s.wg.Wait()
}

func (s *mockTPSServer) serveConn(conn net.Conn) {
	defer s.wg.Done()
	defer conn.Close()

	var writeMu sync.Mutex
	send := func(payload []byte) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		return WriteFrame(conn, payload)
	}

	br := bufio.NewReader(conn)
	authed := false

	for {
		raw, err := ReadFrame(br)
		if err != nil {
			return
		}
		env, err := DecodeEnvelope(raw)
		if err != nil {
			return
		}

		switch {
		case strings.EqualFold(env.Header.MsgType, MsgTypeUserAuth):
			elems, _ := parseXMLFragment(env.Body.InnerXML)
			param := findElem(elems, "USER_AUTH_PARAM")
			gotUser := param.AttrOr("Username", "")
			gotCred := param.AttrOr("Password", "")

			if s.cfg.preAuthStaleFrame {
				stale := buildTPSMediaFrame(0, 0, 999, []byte{0x00, 0x00, 0x00, 0x01, 0x02, 0x01, 0xAA})
				_ = send(stale)
			}
			if s.cfg.preAuthHeartbeat {
				_ = send(buildTPSEnvelope(MsgTypeTPSHeartbeat, CodeHeartbeat, ""))
			}
			if s.cfg.preAuthAlarm {
				_ = send(BuildEnvelope(MsgTypeAlarmReport, CodeReportAlarm, 0, 0, "", `<AlarmInfo Type="HumanFormAlarmOn"/>`))
			}

			if gotUser != s.cfg.validUser || gotCred != s.cfg.validCred {
				_ = send([]byte(`<?xml version="1.0" encoding="GB2312" ?><XML_TOPSEE><MESSAGE_HEADER Msg_type="USER_AUTH_MESSAGE" Msg_code="CMD_USER_AUTH" Msg_flag="-1"/><MESSAGE_BODY><ENCRYPT KeyTypeVer="0"/></MESSAGE_BODY></XML_TOPSEE>`))
				continue
			}

			authed = true
			if s.cfg.missingAuthResp {
				_ = send([]byte(`<?xml version="1.0" encoding="GB2312" ?><XML_TOPSEE><MESSAGE_HEADER Msg_type="USER_AUTH_MESSAGE" Msg_code="CMD_USER_AUTH" Msg_flag="0"/><MESSAGE_BODY><OTHER_TAG/></MESSAGE_BODY></XML_TOPSEE>`))
				continue
			}
			if s.cfg.swapAuthFields {
				// TR38Y22 live quirk: Sessionid holds group name, Group holds timestamp session.
				_ = send([]byte(`<?xml version="1.0" encoding="GB2312" ?><XML_TOPSEE><MESSAGE_HEADER Msg_type="USER_AUTH_MESSAGE" Msg_code="CMD_USER_AUTH" Msg_flag="0"/><MESSAGE_BODY><USER_AUTH_RESPONSE Sessionid="Administrator" Group="20261207183000"/></MESSAGE_BODY></XML_TOPSEE>`))
			} else {
				_ = send([]byte(`<?xml version="1.0" encoding="GB2312" ?><XML_TOPSEE><MESSAGE_HEADER Msg_type="USER_AUTH_MESSAGE" Msg_code="CMD_USER_AUTH" Msg_flag="0"/><MESSAGE_BODY><USER_AUTH_RESPONSE Sessionid="20261207183000" Group="Administrator"/></MESSAGE_BODY></XML_TOPSEE>`))
			}

		case strings.EqualFold(env.Header.MsgType, MsgTypeLiveStream) && strings.EqualFold(env.Header.MsgCode, CodeStreamStart):
			if !authed {
				_ = send([]byte(`<?xml version="1.0" encoding="GB2312" ?><XML_TOPSEE><MESSAGE_HEADER Msg_type="LIVE_STREAM_MESSAGE" Msg_code="CMD_STREAM_START" Msg_flag="-1"/><MESSAGE_BODY/></XML_TOPSEE>`))
				continue
			}
			s.mu.Lock()
			s.startBodyXML = string(env.Body.InnerXML)
			s.mu.Unlock()

			if s.cfg.rejectStart {
				_ = send([]byte(`<?xml version="1.0" encoding="GB2312" ?><XML_TOPSEE><MESSAGE_HEADER Msg_type="LIVE_STREAM_MESSAGE" Msg_code="CMD_STREAM_START" Msg_flag="-1"/><MESSAGE_BODY><ERROR Desc="busy"/></MESSAGE_BODY></XML_TOPSEE>`))
				continue
			}

			body := fmt.Sprintf(`<TRANS_PARAM StreamID="%s" VideoStream="0" AudioEnable="1" UseTcp="1" AudioPort="8091"/>`, EscapeXMLAttr(s.cfg.streamID))
			if s.cfg.videoParamXML != "" {
				body += s.cfg.videoParamXML
			}
			if s.cfg.audioParamXML != "" {
				body += s.cfg.audioParamXML
			}
			_ = send([]byte(`<?xml version="1.0" encoding="GB2312" ?><XML_TOPSEE><MESSAGE_HEADER Msg_type="LIVE_STREAM_MESSAGE" Msg_code="CMD_STREAM_START" Msg_flag="0"/><MESSAGE_BODY>` + body + `</MESSAGE_BODY></XML_TOPSEE>`))

			// Stream frames asynchronously so server continues processing heartbeats & CMD_STREAM_STOP.
			frames := append([][]byte(nil), s.cfg.framesToSend...)
			go func() {
				for _, f := range frames {
					if err := send(f); err != nil {
						return
					}
				}
			}()

		case strings.EqualFold(env.Header.MsgType, MsgTypeTPSHeartbeat):
			s.heartbeatCount.Add(1)
			_ = send([]byte(`<?xml version="1.0" encoding="GB2312" ?><XML_TOPSEE><MESSAGE_HEADER Msg_type="TPS_HEARTBEAT_MESSAGE" Msg_code="CMD_HEARTBEAT" Msg_flag="0"/><MESSAGE_BODY/></XML_TOPSEE>`))

		case strings.EqualFold(env.Header.MsgType, MsgTypeLiveStream) && strings.EqualFold(env.Header.MsgCode, CodeStreamStop):
			s.mu.Lock()
			s.stopBodyXML = string(env.Body.InnerXML)
			s.mu.Unlock()
			s.stopCount.Add(1)
			_ = send([]byte(`<?xml version="1.0" encoding="GB2312" ?><XML_TOPSEE><MESSAGE_HEADER Msg_type="LIVE_STREAM_MESSAGE" Msg_code="CMD_STREAM_STOP" Msg_flag="0"/><MESSAGE_BODY/></XML_TOPSEE>`))
			if !s.cfg.holdOpen {
				return
			}
		}
	}
}

type mockCtrl8091Server struct {
	ln            net.Listener
	port          int
	validUser     string
	validCred     string
	rejectIPCAlt  bool
	activeConns   atomic.Int32
	maxConcurrent atomic.Int32
	totalConns    atomic.Int32

	mu            sync.Mutex
	forceBodies   []string
	forceChannels []int
	wg            sync.WaitGroup
}

func startMockCtrl8091Server(t *testing.T, rejectIPCAlt bool) *mockCtrl8091Server {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen mock 8091: %v", err)
	}
	_, pStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(pStr)
	s := &mockCtrl8091Server{
		ln:           ln,
		port:         port,
		validUser:    rpTestUser(),
		validCred:    rpTestCred(),
		rejectIPCAlt: rejectIPCAlt,
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			s.wg.Add(1)
			go s.serve(c)
		}
	}()
	return s
}

func (s *mockCtrl8091Server) Close() {
	_ = s.ln.Close()
	s.wg.Wait()
}

func (s *mockCtrl8091Server) serve(c net.Conn) {
	defer s.wg.Done()
	defer c.Close()

	s.totalConns.Add(1)
	cur := s.activeConns.Add(1)
	for {
		prev := s.maxConcurrent.Load()
		if cur <= prev || s.maxConcurrent.CompareAndSwap(prev, cur) {
			break
		}
	}
	defer s.activeConns.Add(-1)

	for {
		raw, err := ReadFrame(c)
		if err != nil {
			return
		}
		env, err := DecodeEnvelope(raw)
		if err != nil {
			return
		}
		switch {
		case strings.EqualFold(env.Header.MsgType, MsgTypeUserAuth):
			elems, _ := parseXMLFragment(env.Body.InnerXML)
			p := findElem(elems, "USER_AUTH_PARAM")
			if p.AttrOr("Username", "") != s.validUser || p.AttrOr("Password", "") != s.validCred {
				_ = WriteFrame(c, BuildEnvelope(MsgTypeUserAuth, CodeUserAuth, 0, -1, "", `<ENCRYPT KeyTypeVer="0"/>`))
				continue
			}
			_ = WriteFrame(c, BuildEnvelope(MsgTypeUserAuth, CodeUserAuth, 0, 0, "sess-8091", `<USER_AUTH_RESPONSE Sessionid="sess-8091" Group="Administrator"/>`))

		case strings.EqualFold(env.Header.MsgType, MsgTypeControl) && env.Header.MsgCode == CodeCtrlForceIFrame:
			body := strings.TrimSpace(string(env.Body.InnerXML))
			s.mu.Lock()
			s.forceBodies = append(s.forceBodies, body)
			s.forceChannels = append(s.forceChannels, env.ChannelInt())
			s.mu.Unlock()

			// Simulate TR38Y51 IPC rejecting StreamIndex/ChannelId on IPC calls.
			if s.rejectIPCAlt && (strings.Contains(body, "StreamIndex=") || strings.Contains(body, "ChannelId=")) {
				_ = WriteFrame(c, BuildEnvelope(MsgTypeControl, CodeCtrlForceIFrame, env.ChannelInt(), -1, "sess-8091", `<ERROR Desc="invalid_param"/>`))
				continue
			}
			_ = WriteFrame(c, BuildEnvelope(MsgTypeControl, CodeCtrlForceIFrame, env.ChannelInt(), 0, "sess-8091", `<RESPONSE_PARAM Result="0"/>`))
		}
	}
}

func TestOpenRealPlayH265AndPCMUWithPreAuthStaleFrameAndSwappedSession(t *testing.T) {
	hevcIDR := bytes.Join([][]byte{
		{0x00, 0x00, 0x00, 0x01, 0x40, 0x01, 0x0C, 0x01}, // VPS
		{0x00, 0x00, 0x00, 0x01, 0x42, 0x01, 0x01, 0x01}, // SPS
		{0x00, 0x00, 0x00, 0x01, 0x44, 0x01, 0xC1, 0x72}, // PPS
		{0x00, 0x00, 0x00, 0x01, 0x4E, 0x01, 0x05, 0x02}, // Prefix SEI
		{0x00, 0x00, 0x00, 0x01, 0x26, 0x01, 0xAF, 0x88}, // IDR_W_RADL
	}, nil)
	hevcPWithSEI := bytes.Join([][]byte{
		{0x00, 0x00, 0x00, 0x01, 0x4E, 0x01, 0x05, 0x02}, // Prefix SEI 4e 01
		{0x00, 0x00, 0x00, 0x01, 0x02, 0x01, 0xD0, 0x11}, // TRAIL_R
	}, nil)
	// Raw 320B G.711 PCMU intentionally beginning with 0x00,0x01,0xA0,0x00 to
	// verify Seetong does NOT strip a Hisilicon header.
	pcmuRaw := append([]byte{0x00, 0x01, 0xA0, 0x00}, bytes.Repeat([]byte{0x7F, 0xFF}, 158)...)

	srv := startMockTPSServer(t, mockTPSServerConfig{
		swapAuthFields:    true,
		preAuthStaleFrame: true,
		preAuthHeartbeat:  true,
		preAuthAlarm:      true,
		streamID:          "30",
		videoParamXML:     `<VIDEO_PARAM Encoder="H265" Width="2560" Height="1440" Framerate="20" Bitrate="3000000" Config=""/>`,
		audioParamXML:     `<AUDIO_PARAM Encoder="PCMU" SampleRate="8000" SampleWidth="16" Channels="1" Bitrate="64000"/>`,
		framesToSend: [][]byte{
			buildTPSMediaFrame(0, 1, 1000, hevcIDR),
			buildTPSEnvelope(MsgTypeTPSHeartbeat, CodeHeartbeat, ""), // interleaved XML skipped cleanly
			buildTPSMediaFrame(2, 2, 5000, pcmuRaw),
			buildTPSMediaFrame(0, 0, 1050, hevcPWithSEI),
		},
	})
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	opts := RealPlayOptions{
		Host:    "127.0.0.1",
		TPSPort: srv.port,
		User:    rpTestUser(),
		Timeout: 3 * time.Second,
	}
	applyRPCred(&opts, rpTestCred())

	sess, err := OpenRealPlay(ctx, opts, 0, 0)
	if err != nil {
		t.Fatalf("OpenRealPlay: %v", err)
	}

	if sess.StreamID() != "30" {
		t.Fatalf("expected StreamID=30, got %q", sess.StreamID())
	}
	if sess.VideoCodec() != dahua.CodecH265 || sess.AudioCodec() != dahua.CodecG711U {
		t.Fatalf("unexpected codecs: video=%v audio=%v", sess.VideoCodec(), sess.AudioCodec())
	}
	if sess.Width() != 2560 || sess.Height() != 1440 || sess.FPS() != 20 {
		t.Fatalf("unexpected video dims: %dx%d@%d", sess.Width(), sess.Height(), sess.FPS())
	}

	// Verify IPC CMD_STREAM_START omitted ChannelId.
	srv.mu.Lock()
	startXML := srv.startBodyXML
	srv.mu.Unlock()
	if strings.Contains(startXML, "ChannelId=") {
		t.Fatalf("IPC channel=0 must omit ChannelId, got %s", startXML)
	}
	if !strings.Contains(startXML, `VideoStream="0"`) || !strings.Contains(startXML, `UseTcp="1"`) {
		t.Fatalf("unexpected STREAM_START_PARAM: %s", startXML)
	}

	// Frame 0: H.265 IDR.
	f0, err := sess.ReadFrame(ctx)
	if err != nil {
		t.Fatalf("ReadFrame 0: %v", err)
	}
	if f0.Kind != dahua.FrameVideo || f0.Codec != dahua.CodecH265 || !f0.IsKeyframe {
		t.Fatalf("unexpected f0: %+v", f0)
	}
	if f0.Width != 2560 || f0.Height != 1440 || f0.TimestampMs != 1000 || !bytes.Equal(f0.Payload, hevcIDR) {
		t.Fatalf("unexpected f0 metadata/payload: w=%d h=%d ts=%d len=%d", f0.Width, f0.Height, f0.TimestampMs, len(f0.Payload))
	}

	// Frame 1: Raw 320B PCMU audio (XML heartbeat before it was skipped cleanly).
	f1, err := sess.ReadFrame(ctx)
	if err != nil {
		t.Fatalf("ReadFrame 1: %v", err)
	}
	if f1.Kind != dahua.FrameAudio || f1.Codec != dahua.CodecG711U {
		t.Fatalf("unexpected f1: %+v", f1)
	}
	if f1.SampleRate != 8000 || f1.Channels != 1 || f1.TimestampMs != 5000 || !bytes.Equal(f1.Payload, pcmuRaw) {
		t.Fatalf("unexpected f1 audio fields: sr=%d ch=%d ts=%d len=%d", f1.SampleRate, f1.Channels, f1.TimestampMs, len(f1.Payload))
	}

	// Frame 2: H.265 P-frame starting with 4E 01 SEI.
	f2, err := sess.ReadFrame(ctx)
	if err != nil {
		t.Fatalf("ReadFrame 2: %v", err)
	}
	if f2.Kind != dahua.FrameVideo || f2.Codec != dahua.CodecH265 || f2.IsKeyframe {
		t.Fatalf("unexpected f2: kind=%v codec=%v key=%v", f2.Kind, f2.Codec, f2.IsKeyframe)
	}
	if f2.TimestampMs != 1050 || !bytes.Equal(f2.Payload, hevcPWithSEI) {
		t.Fatalf("unexpected f2 ts/payload: ts=%d len=%d", f2.TimestampMs, len(f2.Payload))
	}
	if sess.BytesReceived() == 0 {
		t.Fatalf("expected non-zero BytesReceived")
	}

	if err := sess.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// Wait briefly for server goroutine to record CMD_STREAM_STOP.
	deadline := time.Now().Add(2 * time.Second)
	for srv.stopCount.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if srv.stopCount.Load() != 1 {
		t.Fatalf("expected CMD_STREAM_STOP count=1, got %d", srv.stopCount.Load())
	}
	srv.mu.Lock()
	stopXML := srv.stopBodyXML
	srv.mu.Unlock()
	if !strings.Contains(stopXML, `StreamID="30"`) || !strings.Contains(stopXML, `UseTcp="1"`) {
		t.Fatalf("unexpected CMD_STREAM_STOP body: %s", stopXML)
	}
}

func TestOpenRealPlayCodecMatrixAndSniffingAndAudioDefaults(t *testing.T) {
	t.Run("H265+_TR38Y51_PCMA_And_DataLenClamp", func(t *testing.T) {
		es := []byte{0x00, 0x00, 0x00, 0x01, 0x40, 0x01, 0x0C, 0x01, 0x00, 0x00, 0x00, 0x01, 0x26, 0x01, 0xAA}
		pcma := bytes.Repeat([]byte{0xD5}, 160)
		// Deliberately set dataLen larger than actual bytes (9999) on video frame to verify clamp,
		// and smaller (160 with 4 trailing pad bytes) on audio frame to verify exact slice.
		paddedAudio := append(append([]byte(nil), pcma...), 0xDE, 0xAD, 0xBE, 0xEF)

		srv := startMockTPSServer(t, mockTPSServerConfig{
			videoParamXML: `<VIDEO_PARAM Encoder="H265+" Width="2560" Height="1440" Framerate="25"/>`,
			audioParamXML: `<AUDIO_PARAM Encoder="PCMA" SampleRate="8000" Channels="1"/>`,
			framesToSend: [][]byte{
				buildTPSMediaFrame(0, 1, 200, es, 9999),
				buildTPSMediaFrame(2, 2, 240, paddedAudio, 160),
			},
		})
		defer srv.Close()

		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		opts := RealPlayOptions{Host: "127.0.0.1", TPSPort: srv.port, User: rpTestUser(), Timeout: 2 * time.Second}
		applyRPCred(&opts, rpTestCred())

		sess, err := OpenRealPlay(ctx, opts, 0, 0)
		if err != nil {
			t.Fatalf("OpenRealPlay: %v", err)
		}
		defer sess.Close()

		fv, err := sess.ReadFrame(ctx)
		if err != nil {
			t.Fatalf("ReadFrame video: %v", err)
		}
		if fv.Codec != dahua.CodecH265 || !fv.IsKeyframe || !bytes.Equal(fv.Payload, es) {
			t.Fatalf("unexpected H265+ frame: %+v", fv)
		}

		fa, err := sess.ReadFrame(ctx)
		if err != nil {
			t.Fatalf("ReadFrame audio: %v", err)
		}
		if fa.Kind != dahua.FrameAudio || fa.Codec != dahua.CodecG711A || !bytes.Equal(fa.Payload, pcma) {
			t.Fatalf("unexpected PCMA frame: codec=%v len=%d", fa.Codec, len(fa.Payload))
		}
	})

	t.Run("H264_And_AAC_Audio", func(t *testing.T) {
		h264Key := bytes.Join([][]byte{
			{0x00, 0x00, 0x00, 0x01, 0x67, 0x42, 0xC0, 0x1E},
			{0x00, 0x00, 0x00, 0x01, 0x68, 0xCE, 0x3C, 0x80},
			{0x00, 0x00, 0x00, 0x01, 0x65, 0x88, 0x84, 0x21},
		}, nil)
		// Valid minimal 11-byte ADTS AAC frame (16000 Hz idx=8, 1 ch).
		adts := []byte{0xFF, 0xF1, 0x60, 0x40, 0x01, 0x7F, 0xFC, 0x11, 0x22, 0x33, 0x44}

		srv := startMockTPSServer(t, mockTPSServerConfig{
			videoParamXML: `<VIDEO_PARAM Encoder="H264" Width="640" Height="360" Framerate="15"/>`,
			audioParamXML: `<AUDIO_PARAM Encoder="AAC" SampleRate="16000" Channels="1"/>`,
			framesToSend: [][]byte{
				buildTPSMediaFrame(1, 1, 500, h264Key),
				buildTPSMediaFrame(3, 2, 520, adts),
			},
		})
		defer srv.Close()

		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		opts := RealPlayOptions{Host: "127.0.0.1", TPSPort: srv.port, User: rpTestUser(), Timeout: 2 * time.Second}
		applyRPCred(&opts, rpTestCred())

		sess, err := OpenRealPlay(ctx, opts, 0, 1)
		if err != nil {
			t.Fatalf("OpenRealPlay: %v", err)
		}
		defer sess.Close()

		fv, err := sess.ReadFrame(ctx)
		if err != nil || fv.Codec != dahua.CodecH264 || !fv.IsKeyframe || fv.Width != 640 || fv.Height != 360 {
			t.Fatalf("unexpected H264 frame: err=%v frame=%+v", err, fv)
		}
		fa, err := sess.ReadFrame(ctx)
		if err != nil || fa.Kind != dahua.FrameAudio || fa.Codec != dahua.CodecAAC || fa.SampleRate != 16000 || fa.Channels != 1 || !bytes.Equal(fa.Payload, adts) {
			t.Fatalf("unexpected AAC frame: err=%v frame=%+v", err, fa)
		}
	})

	t.Run("UnknownEncoder_SniffAnnexB_And_OmittedAudioParam", func(t *testing.T) {
		// Encoder is unknown ("CUSTOM"), and AUDIO_PARAM is completely omitted.
		// Video frame starts with HEVC Prefix SEI (4E 01) + TRAIL_R (02 01) P-frame,
		// followed by HEVC IDR_N_LP (28 01) with frameType=0 to test IDR fallback detection!
		seiP := []byte{0x00, 0x00, 0x00, 0x01, 0x4E, 0x01, 0x05, 0x01, 0x00, 0x00, 0x00, 0x01, 0x02, 0x01, 0xEE}
		idrNLP := []byte{0x00, 0x00, 0x00, 0x01, 0x40, 0x01, 0x0C, 0x00, 0x00, 0x00, 0x01, 0x28, 0x01, 0xAF}
		rawG711 := bytes.Repeat([]byte{0x55}, 320)

		srv := startMockTPSServer(t, mockTPSServerConfig{
			videoParamXML: `<VIDEO_PARAM Encoder="CUSTOM" Width="1920" Height="1080"/>`,
			audioParamXML: "", // omitted!
			framesToSend: [][]byte{
				buildTPSMediaFrame(0, 0, 100, seiP),
				buildTPSMediaFrame(0, 0, 140, idrNLP), // frameType=0, Annex-B IDR_N_LP must still mark IsKeyframe=true!
				buildTPSMediaFrame(2, 2, 180, rawG711),
			},
		})
		defer srv.Close()

		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		opts := RealPlayOptions{Host: "127.0.0.1", TPSPort: srv.port, User: rpTestUser(), Timeout: 2 * time.Second}
		applyRPCred(&opts, rpTestCred())

		sess, err := OpenRealPlay(ctx, opts, 0, 0)
		if err != nil {
			t.Fatalf("OpenRealPlay: %v", err)
		}
		defer sess.Close()

		f0, err := sess.ReadFrame(ctx)
		if err != nil || f0.Codec != dahua.CodecH265 || f0.IsKeyframe {
			t.Fatalf("expected H265 non-keyframe for 4e 01 SEI P-frame, got err=%v codec=%v key=%v", err, f0.Codec, f0.IsKeyframe)
		}
		f1, err := sess.ReadFrame(ctx)
		if err != nil || f1.Codec != dahua.CodecH265 || !f1.IsKeyframe {
			t.Fatalf("expected H265 keyframe for IDR_N_LP 28 01, got err=%v codec=%v key=%v", err, f1.Codec, f1.IsKeyframe)
		}
		f2, err := sess.ReadFrame(ctx)
		if err != nil || f2.Kind != dahua.FrameAudio || f2.Codec != dahua.CodecG711U || f2.SampleRate != 8000 || f2.Channels != 1 {
			t.Fatalf("expected default G711U 8000Hz 1ch audio, got err=%v frame=%+v", err, f2)
		}
	})
}

func TestOpenRealPlayNVRChannelId(t *testing.T) {
	srv := startMockTPSServer(t, mockTPSServerConfig{
		videoParamXML: `<VIDEO_PARAM Encoder="H264" Width="1280" Height="720"/>`,
	})
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	opts := RealPlayOptions{Host: "127.0.0.1", TPSPort: srv.port, User: rpTestUser(), Timeout: 2 * time.Second}
	applyRPCred(&opts, rpTestCred())

	sess, err := OpenRealPlay(ctx, opts, 3, 1)
	if err != nil {
		t.Fatalf("OpenRealPlay NVR: %v", err)
	}
	defer sess.Close()

	srv.mu.Lock()
	startXML := srv.startBodyXML
	srv.mu.Unlock()
	if !strings.Contains(startXML, `VideoStream="1"`) || !strings.Contains(startXML, `ChannelId="3"`) {
		t.Fatalf("expected NVR VideoStream=1 & ChannelId=3, got %s", startXML)
	}
}

func TestOpenRealPlayAuthAndStartRejections(t *testing.T) {
	t.Run("WrongPasswordReturnsErrAuthFailed", func(t *testing.T) {
		srv := startMockTPSServer(t, mockTPSServerConfig{})
		defer srv.Close()

		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		opts := RealPlayOptions{Host: "127.0.0.1", TPSPort: srv.port, User: rpTestUser(), Timeout: 2 * time.Second}
		applyRPCred(&opts, rpBadCred())

		_, err := OpenRealPlay(ctx, opts, 0, 0)
		if !errors.Is(err, ErrAuthFailed) {
			t.Fatalf("expected ErrAuthFailed, got %v", err)
		}
	})

	t.Run("MissingAuthResponseElement", func(t *testing.T) {
		srv := startMockTPSServer(t, mockTPSServerConfig{missingAuthResp: true})
		defer srv.Close()

		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		opts := RealPlayOptions{Host: "127.0.0.1", TPSPort: srv.port, User: rpTestUser(), Timeout: 2 * time.Second}
		applyRPCred(&opts, rpTestCred())

		_, err := OpenRealPlay(ctx, opts, 0, 0)
		if !errors.Is(err, ErrAuthFailed) {
			t.Fatalf("expected ErrAuthFailed on missing USER_AUTH_RESPONSE, got %v", err)
		}
	})

	t.Run("StreamStartRejected", func(t *testing.T) {
		srv := startMockTPSServer(t, mockTPSServerConfig{rejectStart: true})
		defer srv.Close()

		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		opts := RealPlayOptions{Host: "127.0.0.1", TPSPort: srv.port, User: rpTestUser(), Timeout: 2 * time.Second}
		applyRPCred(&opts, rpTestCred())

		_, err := OpenRealPlay(ctx, opts, 0, 0)
		if !errors.Is(err, ErrDeviceRejected) {
			t.Fatalf("expected ErrDeviceRejected, got %v", err)
		}
	})
}

func TestRealPlayTimestamp32WrapSeparateVideoAudio(t *testing.T) {
	vPkt := []byte{0x00, 0x00, 0x00, 0x01, 0x65, 0x88, 0x84}
	aPkt := bytes.Repeat([]byte{0x7F}, 160)

	srv := startMockTPSServer(t, mockTPSServerConfig{
		videoParamXML: `<VIDEO_PARAM Encoder="H264"/>`,
		audioParamXML: `<AUDIO_PARAM Encoder="PCMU" SampleRate="8000" Channels="1"/>`,
		framesToSend: [][]byte{
			buildTPSMediaFrame(0, 1, 0xFFFFFFE0, vPkt), // 4294967264
			buildTPSMediaFrame(2, 2, 50000, aPkt),      // independent audio clock: 50000
			buildTPSMediaFrame(0, 0, 0x00000008, vPkt), // wrap +40ms -> 4294967304
			buildTPSMediaFrame(2, 2, 50040, aPkt),      // audio +40ms -> 50040
			buildTPSMediaFrame(0, 0, 0x00000000, vPkt), // minor backward jitter (-8ms) -> stay monotonic 4294967304
			buildTPSMediaFrame(0, 0, 0x00000030, vPkt), // +40ms from 0x08 -> 4294967344
			buildTPSMediaFrame(2, 2, 0, aPkt),          // large encoder reset (>5s back) -> re-anchor, monotonic 50040
			buildTPSMediaFrame(2, 2, 40, aPkt),         // +40ms from reset -> 50080
		},
	})
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	opts := RealPlayOptions{Host: "127.0.0.1", TPSPort: srv.port, User: rpTestUser(), Timeout: 2 * time.Second}
	applyRPCred(&opts, rpTestCred())

	sess, err := OpenRealPlay(ctx, opts, 0, 0)
	if err != nil {
		t.Fatalf("OpenRealPlay: %v", err)
	}
	defer sess.Close()

	var videoTS, audioTS []int64
	for i := 0; i < 8; i++ {
		f, err := sess.ReadFrame(ctx)
		if err != nil {
			t.Fatalf("ReadFrame %d: %v", i, err)
		}
		if f.Kind == dahua.FrameVideo {
			videoTS = append(videoTS, f.TimestampMs)
		} else if f.Kind == dahua.FrameAudio {
			audioTS = append(audioTS, f.TimestampMs)
		}
	}

	wantVideo := []int64{4294967264, 4294967304, 4294967304, 4294967344}
	if len(videoTS) != len(wantVideo) {
		t.Fatalf("videoTS len=%d want %d: %v", len(videoTS), len(wantVideo), videoTS)
	}
	for i := range wantVideo {
		if videoTS[i] != wantVideo[i] {
			t.Fatalf("videoTS[%d]=%d want %d (all=%v)", i, videoTS[i], wantVideo[i], videoTS)
		}
	}

	wantAudio := []int64{50000, 50040, 50040, 50080}
	if len(audioTS) != len(wantAudio) {
		t.Fatalf("audioTS len=%d want %d: %v", len(audioTS), len(wantAudio), audioTS)
	}
	for i := range wantAudio {
		if audioTS[i] != wantAudio[i] {
			t.Fatalf("audioTS[%d]=%d want %d (all=%v)", i, audioTS[i], wantAudio[i], audioTS)
		}
	}

	// Verify independent 32-bit wraparound on audio unwrapper directly.
	var au ts32Unwrapper
	if got := au.Unwrap(0xFFFFFFF0); got != 4294967280 {
		t.Fatalf("audio wrap init=%d", got)
	}
	if got := au.Unwrap(0x00000018); got != 4294967320 {
		t.Fatalf("audio wrap +40ms=%d want 4294967320", got)
	}
}

func TestRealPlayKeepaliveHeartbeatAndIdempotentClose(t *testing.T) {
	srv := startMockTPSServer(t, mockTPSServerConfig{
		videoParamXML: `<VIDEO_PARAM Encoder="H265"/>`,
	})
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	opts := RealPlayOptions{
		Host:              "127.0.0.1",
		TPSPort:           srv.port,
		User:              rpTestUser(),
		Timeout:           2 * time.Second,
		HeartbeatInterval: 35 * time.Millisecond,
	}
	applyRPCred(&opts, rpTestCred())

	sess, err := OpenRealPlay(ctx, opts, 0, 0)
	if err != nil {
		t.Fatalf("OpenRealPlay: %v", err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for srv.heartbeatCount.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(15 * time.Millisecond)
	}
	if got := srv.heartbeatCount.Load(); got < 2 {
		t.Fatalf("expected >= 2 TPS_HEARTBEAT_MESSAGE keepalives, got %d", got)
	}

	if err := sess.Close(); err != nil {
		t.Fatalf("first Close: %v", err)
	}
	if err := sess.Close(); err != nil {
		t.Fatalf("second Close must be idempotent: %v", err)
	}
	if err := sess.MakeKeyFrame(); !errors.Is(err, ErrSessionClosed) {
		t.Fatalf("expected ErrSessionClosed from MakeKeyFrame after Close, got %v", err)
	}
	if _, err := sess.ReadFrame(ctx); !errors.Is(err, io.EOF) {
		t.Fatalf("expected io.EOF from ReadFrame after Close, got %v", err)
	}
}

func TestForceIFrameIPCAndNVRAndEphemeralConcurrentMakeKeyFrame(t *testing.T) {
	// Reject StreamIndex/ChannelId on IPC mock (mimicking TR38Y51 strict IPC behavior).
	ipcSrv := startMockCtrl8091Server(t, true)
	defer ipcSrv.Close()

	nvrSrv := startMockCtrl8091Server(t, false)
	defer nvrSrv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// 1. Direct Client.ForceIFrame IPC (channel <= 0)
	ipcCli := New("127.0.0.1", ipcSrv.port, rpTestUser(), rpTestCred(), 2*time.Second)
	defer ipcCli.Close()
	if err := ipcCli.ForceIFrame(ctx, 0, 1); err != nil {
		t.Fatalf("IPC Client.ForceIFrame: %v", err)
	}
	ipcSrv.mu.Lock()
	gotIPC := append([]string(nil), ipcSrv.forceBodies...)
	ipcSrv.mu.Unlock()
	if len(gotIPC) != 1 || gotIPC[0] != `<REQUEST_PARAM Camera="0" Stream="1"/>` {
		t.Fatalf("unexpected IPC CTRL 1032 XML: %v", gotIPC)
	}
	// Release Step 1's pooled :8091 lease so Step 3 exercises a fresh dial through opts.DialContext.
	_ = ipcCli.Close()

	// 2. Direct Client.ForceIFrame NVR (channel > 0)
	nvrCli := New("127.0.0.1", nvrSrv.port, rpTestUser(), rpTestCred(), 2*time.Second)
	defer nvrCli.Close()
	if err := nvrCli.ForceIFrame(ctx, 4, 0); err != nil {
		t.Fatalf("NVR Client.ForceIFrame: %v", err)
	}
	nvrSrv.mu.Lock()
	gotNVR := append([]string(nil), nvrSrv.forceBodies...)
	nvrSrv.mu.Unlock()
	if len(gotNVR) != 1 || gotNVR[0] != `<REQUEST_PARAM Camera="0" StreamIndex="0" ChannelId="4"/>` {
		t.Fatalf("unexpected NVR CTRL 1032 XML: %v", gotNVR)
	}

	// 3. RealPlaySession.MakeKeyFrame() concurrent calls over ephemeral :8091
	tpsSrv := startMockTPSServer(t, mockTPSServerConfig{
		videoParamXML: `<VIDEO_PARAM Encoder="H265"/>`,
	})
	defer tpsSrv.Close()

	var dialAddrsMu sync.Mutex
	var dialAddrs []string
	opts := RealPlayOptions{
		Host:               "127.0.0.1",
		Port:               ipcSrv.port,
		TPSPort:            tpsSrv.port,
		User:               rpTestUser(),
		Timeout:            2 * time.Second,
		ForceIFrameTimeout: 2 * time.Second,
		DialContext: func(dctx context.Context, network, addr string) (net.Conn, error) {
			dialAddrsMu.Lock()
			dialAddrs = append(dialAddrs, addr)
			dialAddrsMu.Unlock()
			var d net.Dialer
			return d.DialContext(dctx, network, addr)
		},
	}
	applyRPCred(&opts, rpTestCred())

	sess, err := OpenRealPlay(ctx, opts, 0, 0)
	if err != nil {
		t.Fatalf("OpenRealPlay: %v", err)
	}
	defer sess.Close()

	// Fire 4 concurrent MakeKeyFrame calls; session forceMu must serialize them
	// and close each ephemeral :8091 connection immediately.
	var wg sync.WaitGroup
	errCh := make(chan error, 4)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errCh <- sess.MakeKeyFrame()
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		if err != nil {
			t.Fatalf("concurrent MakeKeyFrame failed: %v", err)
		}
	}

	// Close the persistent ipcCli so we can verify 0 lingering ephemeral :8091 conns.
	_ = ipcCli.Close()
	deadline := time.Now().Add(2 * time.Second)
	for ipcSrv.activeConns.Load() > 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if active := ipcSrv.activeConns.Load(); active != 0 {
		t.Fatalf("expected 0 lingering :8091 sessions after ephemeral MakeKeyFrame, got %d", active)
	}

	dialAddrsMu.Lock()
	gotDials := append([]string(nil), dialAddrs...)
	dialAddrsMu.Unlock()
	wantTPS := fmt.Sprintf("127.0.0.1:%d", tpsSrv.port)
	wantCtrl := fmt.Sprintf("127.0.0.1:%d", ipcSrv.port)
	sawTPS, sawCtrl := false, false
	for _, a := range gotDials {
		if a == wantTPS {
			sawTPS = true
		}
		if a == wantCtrl {
			sawCtrl = true
		}
	}
	if !sawTPS || !sawCtrl {
		t.Fatalf("expected DialContext to observe both %s and %s, got %v", wantTPS, wantCtrl, gotDials)
	}
}

func TestRealPlayReadFrameContextCancellationRecoversCleanly(t *testing.T) {
	// Custom listener that completes handshake, waits for signal before sending frame.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	_, pStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(pStr)

	sendFrameCh := make(chan struct{})
	doneSrv := make(chan struct{})
	go func() {
		defer close(doneSrv)
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		br := bufio.NewReader(c)
		// Auth
		if _, err := ReadFrame(br); err != nil {
			return
		}
		_ = WriteFrame(c, []byte(`<XML_TOPSEE><MESSAGE_HEADER Msg_type="USER_AUTH_MESSAGE" Msg_code="CMD_USER_AUTH" Msg_flag="0"/><MESSAGE_BODY><USER_AUTH_RESPONSE Sessionid="1" Group="Administrator"/></MESSAGE_BODY></XML_TOPSEE>`))
		// Stream start
		if _, err := ReadFrame(br); err != nil {
			return
		}
		_ = WriteFrame(c, []byte(`<XML_TOPSEE><MESSAGE_HEADER Msg_type="LIVE_STREAM_MESSAGE" Msg_code="CMD_STREAM_START" Msg_flag="0"/><MESSAGE_BODY><TRANS_PARAM StreamID="7"/><VIDEO_PARAM Encoder="H264"/></MESSAGE_BODY></XML_TOPSEE>`))

		<-sendFrameCh
		pkt := buildTPSMediaFrame(0, 1, 777, []byte{0x00, 0x00, 0x00, 0x01, 0x67, 0x42, 0x00, 0x1E, 0x00, 0x00, 0x00, 0x01, 0x65, 0x88})
		_ = WriteFrame(c, pkt)
		// Keep socket open until client closes.
		_, _ = io.Copy(io.Discard, br)
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	opts := RealPlayOptions{
		Host:    "127.0.0.1",
		TPSPort: port,
		User:    rpTestUser(),
		Timeout: 2 * time.Second,
	}
	applyRPCred(&opts, rpTestCred())

	var releaseOnce sync.Once
	releaseServer := func() {
		releaseOnce.Do(func() { close(sendFrameCh) })
	}

	sess, err := OpenRealPlay(ctx, opts, 0, 0)
	if err != nil {
		releaseServer()
		<-doneSrv
		t.Fatalf("OpenRealPlay: %v", err)
	}
	defer func() {
		releaseServer()
		_ = sess.Close()
		<-doneSrv
	}()

	// Cancel a blocked ReadFrame after 60ms.
	readCtx, readCancel := context.WithTimeout(ctx, 60*time.Millisecond)
	_, err = sess.ReadFrame(readCtx)
	readCancel()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded on cancelled read, got %v", err)
	}

	// Now unblock server frame and verify subsequent ReadFrame succeeds cleanly.
	releaseServer()
	f, err := sess.ReadFrame(ctx)
	if err != nil {
		t.Fatalf("subsequent ReadFrame after cancel failed: %v", err)
	}
	if f.Kind != dahua.FrameVideo || f.Codec != dahua.CodecH264 || !f.IsKeyframe || f.TimestampMs != 777 {
		t.Fatalf("unexpected recovered frame: %+v", f)
	}
}

func TestClassifyTPSAnnexBEdgeCases(t *testing.T) {
	cases := []struct {
		name      string
		payload   []byte
		hint      dahua.CodecType
		wantCodec dahua.CodecType
		wantIDR   bool
	}{
		{
			name:      "HEVC_SEI_4E01_and_TRAIL_R_never_H264",
			payload:   []byte{0x00, 0x00, 0x00, 0x01, 0x4E, 0x01, 0x05, 0x01, 0x00, 0x00, 0x01, 0x02, 0x01, 0xAA},
			hint:      dahua.CodecUnknown,
			wantCodec: dahua.CodecH265,
			wantIDR:   false,
		},
		{
			name:      "HEVC_IDR_N_LP_2801_never_H264_PPS",
			payload:   []byte{0x00, 0x00, 0x00, 0x01, 0x28, 0x01, 0xAF, 0x00},
			hint:      dahua.CodecUnknown,
			wantCodec: dahua.CodecH265,
			wantIDR:   true,
		},
		{
			name:      "HEVC_VPS_SPS_PPS_IDR",
			payload:   []byte{0x00, 0x00, 0x00, 0x01, 0x40, 0x01, 0x00, 0x00, 0x00, 0x01, 0x42, 0x01, 0x00, 0x00, 0x00, 0x01, 0x44, 0x01, 0x00, 0x00, 0x00, 0x01, 0x26, 0x01},
			hint:      dahua.CodecUnknown,
			wantCodec: dahua.CodecH265,
			wantIDR:   true,
		},
		{
			name:      "H264_SPS_PPS_IDR",
			payload:   []byte{0x00, 0x00, 0x00, 0x01, 0x67, 0x42, 0xC0, 0x1E, 0x00, 0x00, 0x01, 0x68, 0xCE, 0x3C, 0x00, 0x00, 0x00, 0x01, 0x65, 0x88},
			hint:      dahua.CodecUnknown,
			wantCodec: dahua.CodecH264,
			wantIDR:   true,
		},
		{
			name:      "H264_NonIDR_PFrame",
			payload:   []byte{0x00, 0x00, 0x00, 0x01, 0x41, 0x9A, 0x24, 0x6C},
			hint:      dahua.CodecH264,
			wantCodec: dahua.CodecH264,
			wantIDR:   false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotCodec, gotIDR := classifyTPSAnnexB(tc.payload, tc.hint)
			if gotCodec != tc.wantCodec || gotIDR != tc.wantIDR {
				t.Fatalf("classifyTPSAnnexB() = (%v, %v), want (%v, %v)", gotCodec, gotIDR, tc.wantCodec, tc.wantIDR)
			}
		})
	}
}

func buildTPSVideoTrailer(fps byte, isKey byte, frameSeq, keySeq uint32) []byte {
	tr := make([]byte, tpsVideoTrailerSize)
	binary.LittleEndian.PutUint32(tr[0:4], MediaFrameMagic)
	tr[4] = fps
	tr[5] = 0
	tr[6] = 0
	tr[7] = isKey
	binary.LittleEndian.PutUint32(tr[8:12], frameSeq)
	binary.LittleEndian.PutUint32(tr[12:16], keySeq)
	return tr
}

func TestStripTPSVideoTrailerUnitCases(t *testing.T) {
	esIDR := []byte{0x00, 0x00, 0x00, 0x01, 0x26, 0x01, 0xAF, 0x15, 0x70, 0xB3}
	esP := []byte{0x00, 0x00, 0x00, 0x01, 0x02, 0x01, 0xD0, 0x00, 0x7C, 0x41}

	cases := []struct {
		name      string
		in        []byte
		wantStrip bool
	}{
		{
			name:      "TR38Y22_HEVC_IDR_ForbiddenZeroBit_Trailer",
			in:        append(append([]byte(nil), esIDR...), buildTPSVideoTrailer(20, 1, 0x01DB53F5, 0x01DB53F5)...),
			wantStrip: true,
		},
		{
			name:      "TR38Y22_HEVC_P_LowByte01_FakeStartCode_Trailer",
			in:        append(append([]byte(nil), esP...), buildTPSVideoTrailer(20, 0, 0x01DB5401, 0x01DB53F5)...),
			wantStrip: true,
		},
		{
			name:      "TR38Y51_H265Plus_IDR_25fps_Trailer",
			in:        append(append([]byte(nil), esIDR...), buildTPSVideoTrailer(25, 1, 0x01DB5B70, 0x01DB5B70)...),
			wantStrip: true,
		},
		{
			name:      "PFrame_Uint32_SeqWrap_Trailer",
			in:        append(append([]byte(nil), esP...), buildTPSVideoTrailer(15, 0, 0x00000005, 0xFFFFFFF0)...),
			wantStrip: true,
		},
		{
			name:      "ZeroSeq_FirstIDR_Trailer",
			in:        append(append([]byte(nil), esIDR...), buildTPSVideoTrailer(30, 1, 0, 0)...),
			wantStrip: true,
		},
		{
			name:      "PlainES_WithoutTrailer_Untouched",
			in:        append([]byte(nil), esIDR...),
			wantStrip: false,
		},
		{
			name: "InvalidReservedByte5_NotStripped",
			in: func() []byte {
				tr := buildTPSVideoTrailer(20, 1, 100, 100)
				tr[5] = 0x01
				return append(append([]byte(nil), esIDR...), tr...)
			}(),
			wantStrip: false,
		},
		{
			name: "InvalidKeyFlag2_NotStripped",
			in: func() []byte {
				tr := buildTPSVideoTrailer(20, 2, 100, 100)
				return append(append([]byte(nil), esIDR...), tr...)
			}(),
			wantStrip: false,
		},
		{
			name:      "KeyFlag1_MismatchedSeqs_NotStripped",
			in:        append(append([]byte(nil), esIDR...), buildTPSVideoTrailer(20, 1, 101, 100)...),
			wantStrip: false,
		},
		{
			name:      "KeyFlag0_BackwardsKeySeq_NotStripped",
			in:        append(append([]byte(nil), esP...), buildTPSVideoTrailer(20, 0, 100, 105)...),
			wantStrip: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := stripTPSVideoTrailer(tc.in)
			if tc.wantStrip {
				if len(got) != len(tc.in)-tpsVideoTrailerSize {
					t.Fatalf("expected 16B trailer stripped: got len=%d, in len=%d", len(got), len(tc.in))
				}
				if !bytes.Equal(got, tc.in[:len(tc.in)-tpsVideoTrailerSize]) {
					t.Fatalf("stripped payload mismatch")
				}
			} else {
				if !bytes.Equal(got, tc.in) {
					t.Fatalf("expected input untouched, got len=%d want len=%d", len(got), len(tc.in))
				}
			}
		})
	}
}

func TestOpenRealPlayStripsTPSVideoTrailerAndPreservesAudio(t *testing.T) {
	hevcIDR := bytes.Join([][]byte{
		{0x00, 0x00, 0x00, 0x01, 0x40, 0x01, 0x0C, 0x01}, // VPS
		{0x00, 0x00, 0x00, 0x01, 0x42, 0x01, 0x01, 0x01}, // SPS
		{0x00, 0x00, 0x00, 0x01, 0x44, 0x01, 0xC0, 0x72}, // PPS
		{0x00, 0x00, 0x00, 0x01, 0x26, 0x01, 0xAF, 0x15, 0x70, 0xB3},
	}, nil)
	hevcP := []byte{0x00, 0x00, 0x00, 0x01, 0x02, 0x01, 0xD0, 0x03, 0x3C, 0x41}

	// Live-observed TR38Y22 trailers:
	// - IDR trailer has 00 00 01 at [5:8] followed by f5 53 db 01 (forbidden_zero_bit=1!)
	// - P-frame trailer with frameSeq=0x012601 -> bytes 01 26 01 00 where 00 00 01 26 01
	//   would falsely mimic an HEVC IDR_W_RADL if not stripped BEFORE classifyTPSAnnexB!
	idrWithTrailer := append(append([]byte(nil), hevcIDR...), buildTPSVideoTrailer(20, 1, 0x01DB53F5, 0x01DB53F5)...)
	pWithFakeIDRTrailer := append(append([]byte(nil), hevcP...), buildTPSVideoTrailer(20, 0, 0x02012601, 0x020125F0)...)
	// Trailer-only 16-byte video frame must be skipped cleanly without emitting an empty frame.
	emptyTrailerOnly := buildTPSVideoTrailer(20, 0, 0x02012602, 0x020125F0)
	// Audio frame whose tail happens to look like a 16-byte trailer must NEVER be stripped.
	pcmuWithMagicTail := append(bytes.Repeat([]byte{0x7F}, 304), buildTPSVideoTrailer(20, 1, 0x01DB53F5, 0x01DB53F5)...)

	srv := startMockTPSServer(t, mockTPSServerConfig{
		swapAuthFields: true,
		streamID:       "30",
		videoParamXML:  `<VIDEO_PARAM Encoder="H265" Width="640" Height="360" Framerate="20" Bitrate="500000" Config=""/>`,
		audioParamXML:  `<AUDIO_PARAM Encoder="PCMU" SampleRate="8000" SampleWidth="16" Channels="1" Bitrate="64000"/>`,
		framesToSend: [][]byte{
			buildTPSMediaFrame(1, 1, 0, idrWithTrailer),
			buildTPSMediaFrame(1, 0, 49, emptyTrailerOnly),
			buildTPSMediaFrame(1, 0, 50, pWithFakeIDRTrailer),
			buildTPSMediaFrame(3, 2, 50, pcmuWithMagicTail),
		},
	})
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	opts := RealPlayOptions{
		Host:    "127.0.0.1",
		TPSPort: srv.port,
		User:    rpTestUser(),
		Timeout: 3 * time.Second,
	}
	applyRPCred(&opts, rpTestCred())

	sess, err := OpenRealPlay(ctx, opts, 0, 1)
	if err != nil {
		t.Fatalf("OpenRealPlay: %v", err)
	}
	defer sess.Close()

	// 1. IDR frame must have trailer completely removed.
	f0, err := sess.ReadFrame(ctx)
	if err != nil {
		t.Fatalf("ReadFrame 0: %v", err)
	}
	if f0.Kind != dahua.FrameVideo || f0.Codec != dahua.CodecH265 || !f0.IsKeyframe {
		t.Fatalf("unexpected f0: kind=%v codec=%v key=%v", f0.Kind, f0.Codec, f0.IsKeyframe)
	}
	if !bytes.Equal(f0.Payload, hevcIDR) {
		t.Fatalf("IDR payload still contains trailer: got %x, want %x", f0.Payload, hevcIDR)
	}

	// 2. Empty trailer-only video frame must be skipped, and P-frame must strip trailer
	// BEFORE classifyTPSAnnexB so fake 00 00 01 26 01 does not set IsKeyframe=true.
	f1, err := sess.ReadFrame(ctx)
	if err != nil {
		t.Fatalf("ReadFrame 1: %v", err)
	}
	if f1.Kind != dahua.FrameVideo || f1.Codec != dahua.CodecH265 || f1.IsKeyframe {
		t.Fatalf("expected non-keyframe H265 P-frame, got kind=%v codec=%v key=%v", f1.Kind, f1.Codec, f1.IsKeyframe)
	}
	if f1.TimestampMs != 50 || !bytes.Equal(f1.Payload, hevcP) {
		t.Fatalf("P-frame payload mismatch: ts=%d got %x, want %x", f1.TimestampMs, f1.Payload, hevcP)
	}

	// 3. Audio frame must preserve all 320 bytes verbatim even if its tail matches magic.
	f2, err := sess.ReadFrame(ctx)
	if err != nil {
		t.Fatalf("ReadFrame 2: %v", err)
	}
	if f2.Kind != dahua.FrameAudio || f2.Codec != dahua.CodecG711U || !bytes.Equal(f2.Payload, pcmuWithMagicTail) {
		t.Fatalf("audio payload was unexpectedly modified: len=%d want %d", len(f2.Payload), len(pcmuWithMagicTail))
	}
}
