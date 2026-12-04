package dahua

import (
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
	"testing"
	"time"
)

// mockDVRIPServer simulates a Dahua/KBVision DVRIP device over loopback TCP
// supporting login (0xa001/0xa005), Path A (0xf4 AddObject/AckSubChannel/
// Monitor.General/DeleteObject + 0xbc media + 0x80 MakeKeyFrame + 0xa1 KA),
// and Path B (0x11 start/stop + optional 0xf1 sub-socket).
type mockDVRIPServer struct {
	t  *testing.T
	ln net.Listener

	sessionID uint32
	connIDRaw uint32 // returned in AddObject (may include high bits to test &0xffffff)

	rejectAddObject bool
	dropOnAddObject bool
	skipAckReply    bool
	skipMonReply    bool
	echoMakeKey0x80 bool
	sendEarly0xBC   bool
	expectF1Sub     bool
	mediaFrames     []dvripRawFrame

	mu               sync.Mutex
	loginHeaders     [][headerLen]byte
	ackBodies        []string
	monitorStartBody string
	monitorStopBody  string
	deleteObjectBody string
	makeKeyFramePkts [][]byte
	x11Packets       [][]byte
	f1Packets        [][]byte
	keepaliveCount   int
	mediaConnReady   chan net.Conn
	monitorStarted   chan struct{}
	teardownComplete chan struct{}
	serverDone       sync.WaitGroup
}

func newMockDVRIPServer(t *testing.T) *mockDVRIPServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	m := &mockDVRIPServer{
		t:                t,
		ln:               ln,
		sessionID:        0x12345678,
		connIDRaw:        0x05001234, // masked with 0xffffff -> 0x001234 = 4660
		mediaConnReady:   make(chan net.Conn, 4),
		monitorStarted:   make(chan struct{}, 4),
		teardownComplete: make(chan struct{}, 4),
	}
	m.serverDone.Add(1)
	go m.acceptLoop()
	t.Cleanup(func() {
		_ = m.ln.Close()
		m.serverDone.Wait()
	})
	return m
}

func (m *mockDVRIPServer) hostPort() (string, int) {
	h, pStr, err := net.SplitHostPort(m.ln.Addr().String())
	if err != nil {
		m.t.Fatalf("SplitHostPort: %v", err)
	}
	p, _ := strconv.Atoi(pStr)
	return h, p
}

func (m *mockDVRIPServer) acceptLoop() {
	defer m.serverDone.Done()
	for {
		conn, err := m.ln.Accept()
		if err != nil {
			return
		}
		m.serverDone.Add(1)
		go func(c net.Conn) {
			defer m.serverDone.Done()
			defer c.Close()
			m.handleConn(c)
		}(conn)
	}
}

func (m *mockDVRIPServer) handleConn(conn net.Conn) {
	hdr, body, err := readDVRIPFrame(conn, time.Now().Add(5*time.Second))
	if err != nil {
		return
	}

	switch hdr[0] {
	case 0xa0:
		m.handleControlConn(conn, hdr)
	case 0xf4:
		// 2nd TCP passive media sub-connection starting with AckSubChannel.
		m.handlePassiveMediaConn(conn, string(body))
	case 0xf1:
		// Legacy protoVer==5 0xf1 sub-socket.
		m.mu.Lock()
		cp := make([]byte, headerLen)
		copy(cp, hdr[:])
		m.f1Packets = append(m.f1Packets, cp)
		m.mu.Unlock()
		m.mediaConnReady <- conn
		// Keep socket open while streaming happens on trigger.
		<-m.monitorStarted
		m.streamMediaFrames(conn)
		_, _ = io.Copy(io.Discard, conn)
	}
}

func (m *mockDVRIPServer) handleControlConn(conn net.Conn, firstHdr [headerLen]byte) {
	if firstHdr[1] != 0x01 {
		return
	}
	// Reply to realm challenge.
	realmBody := []byte("Realm:Login to MOCKCAM\r\nRandom:987654\r\n\r\n")
	resp := make([]byte, headerLen+len(realmBody))
	resp[0] = 0xb0
	binary.LittleEndian.PutUint32(resp[4:8], uint32(len(realmBody)))
	copy(resp[headerLen:], realmBody)
	if _, err := conn.Write(resp); err != nil {
		return
	}

	// Read 0xa005 login request.
	loginHdr, _, err := readDVRIPFrame(conn, time.Now().Add(5*time.Second))
	if err != nil {
		return
	}
	m.mu.Lock()
	m.loginHeaders = append(m.loginHeaders, loginHdr)
	m.mu.Unlock()

	loginResp := make([]byte, headerLen)
	loginResp[0] = 0xb0
	loginResp[8], loginResp[9] = 0x00, 0x08
	binary.LittleEndian.PutUint32(loginResp[16:20], m.sessionID)
	if _, err := conn.Write(loginResp); err != nil {
		return
	}

	// Control loop.
	for {
		hdr, body, err := readDVRIPFrame(conn, time.Now().Add(5*time.Second))
		if err != nil {
			return
		}
		switch hdr[0] {
		case 0xf4:
			text := string(body)
			tx := paramValue(body, "TransactionID")
			switch {
			case strings.Contains(text, "Method:AddObject"):
				if m.dropOnAddObject {
					return // closes control socket abruptly
				}
				if m.rejectAddObject {
					_ = writeF4(conn, []byte(fmt.Sprintf("TransactionID:%s\r\nResult:false\r\nError:Unsupported\r\n\r\n", tx)), 2*time.Second)
					continue
				}
				reply := fmt.Sprintf("TransactionID:%s\r\nIP:0.0.0.0\r\nPort:0\r\nConnectionID:%d\r\n\r\n", tx, m.connIDRaw)
				_ = writeF4(conn, []byte(reply), 2*time.Second)

			case strings.Contains(text, "Monitor.General"):
				state := paramValue(body, "state")
				m.mu.Lock()
				if state == "1" {
					m.monitorStartBody = text
				} else {
					m.monitorStopBody = text
				}
				m.mu.Unlock()
				if !m.skipMonReply {
					_ = writeF4(conn, []byte(fmt.Sprintf("TransactionID:%s\r\nResult:true\r\n\r\n", tx)), 2*time.Second)
				}
				if state == "1" {
					select {
					case m.monitorStarted <- struct{}{}:
					default:
					}
				}

			case strings.Contains(text, "Method:DeleteObject"):
				m.mu.Lock()
				m.deleteObjectBody = text
				m.mu.Unlock()
				_ = writeF4(conn, []byte(fmt.Sprintf("TransactionID:%s\r\nResult:true\r\n\r\n", tx)), 2*time.Second)
				select {
				case m.teardownComplete <- struct{}{}:
				default:
				}
			}

		case 0x80:
			cp := make([]byte, headerLen)
			copy(cp, hdr[:])
			m.mu.Lock()
			m.makeKeyFramePkts = append(m.makeKeyFramePkts, cp)
			m.mu.Unlock()
			if m.echoMakeKey0x80 {
				ack := make([]byte, headerLen)
				ack[0] = 0x80
				ack[3] = 0x78
				_, _ = conn.Write(ack)
			}

		case 0x11:
			full := make([]byte, headerLen+len(body))
			copy(full[:headerLen], hdr[:])
			copy(full[headerLen:], body)
			m.mu.Lock()
			m.x11Packets = append(m.x11Packets, full)
			m.mu.Unlock()

			isStart := false
			if hdr[26] == 0x08 {
				isStart = strings.Contains(string(body), "Operate:1")
			} else {
				for i := 8; i < 24; i++ {
					if hdr[i] == 1 {
						isStart = true
						break
					}
				}
			}
			if isStart {
				if m.expectF1Sub {
					select {
					case m.monitorStarted <- struct{}{}:
					default:
					}
				} else {
					go m.streamMediaFrames(conn)
				}
			} else {
				select {
				case m.teardownComplete <- struct{}{}:
				default:
				}
			}

		case 0xa1:
			m.mu.Lock()
			m.keepaliveCount++
			m.mu.Unlock()
			echo := make([]byte, headerLen)
			echo[0] = 0xb1
			_, _ = conn.Write(echo)
		}
	}
}

func (m *mockDVRIPServer) handlePassiveMediaConn(conn net.Conn, ackBody string) {
	m.mu.Lock()
	m.ackBodies = append(m.ackBodies, ackBody)
	m.mu.Unlock()

	if m.sendEarly0xBC && len(m.mediaFrames) > 0 {
		m.writeRawFrame(conn, m.mediaFrames[0])
	} else if !m.skipAckReply {
		_ = writeF4(conn, []byte("TransactionID:0\r\nResult:true\r\n\r\n"), 2*time.Second)
	}

	// Wait for Monitor.General state:1 on control TCP, then push media frames.
	select {
	case <-m.monitorStarted:
	case <-time.After(3 * time.Second):
		return
	}

	startIdx := 0
	if m.sendEarly0xBC && len(m.mediaFrames) > 0 {
		startIdx = 1
	}
	for _, f := range m.mediaFrames[startIdx:] {
		m.writeRawFrame(conn, f)
	}

	// Read keepalives (0xa1) until client closes media socket.
	for {
		hdr, _, err := readDVRIPFrame(conn, time.Now().Add(3*time.Second))
		if err != nil {
			return
		}
		if hdr[0] == 0xa1 {
			m.mu.Lock()
			m.keepaliveCount++
			m.mu.Unlock()
			echo := make([]byte, headerLen)
			echo[0] = 0xb1
			_, _ = conn.Write(echo)
		}
	}
}

func (m *mockDVRIPServer) streamMediaFrames(conn net.Conn) {
	for _, f := range m.mediaFrames {
		m.writeRawFrame(conn, f)
	}
}

func (m *mockDVRIPServer) writeRawFrame(conn net.Conn, f dvripRawFrame) {
	hdr := f.hdr
	binary.LittleEndian.PutUint32(hdr[4:8], uint32(len(f.payload)))
	buf := make([]byte, headerLen+len(f.payload))
	copy(buf[:headerLen], hdr[:])
	copy(buf[headerLen:], f.payload)
	_, _ = conn.Write(buf)
}

func make0xBCFrame(status byte, hdr24 byte, payload []byte) dvripRawFrame {
	var f dvripRawFrame
	f.hdr[0] = 0xbc
	f.hdr[16] = status
	f.hdr[24] = hdr24
	f.payload = payload
	return f
}

func TestDialWithOptionsP2PModeAndCustomDialer(t *testing.T) {
	srv := newMockDVRIPServer(t)
	host, port := srv.hostPort()

	// 1. Default LAN mode -> hdr[0x1a] == 0x00
	c1, err := DialWithOptions(context.Background(), host, port, "admin", "secret", DialOptions{})
	if err != nil {
		t.Fatalf("LAN DialWithOptions: %v", err)
	}
	_ = c1.Close()

	// 2. P2PMode == true + custom DialFunc -> hdr[0x1a] == 0x09
	dialCalled := false
	customDial := func(ctx context.Context, network, addr string) (net.Conn, error) {
		dialCalled = true
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}
	c2, err := DialWithOptions(context.Background(), host, port, "admin", "secret", DialOptions{
		Dial:    customDial,
		P2PMode: true,
	})
	if err != nil {
		t.Fatalf("P2P DialWithOptions: %v", err)
	}
	_ = c2.Close()

	if !dialCalled {
		t.Fatalf("custom DialFunc was not invoked")
	}

	srv.mu.Lock()
	defer srv.mu.Unlock()
	if len(srv.loginHeaders) != 2 {
		t.Fatalf("got %d login headers, want 2", len(srv.loginHeaders))
	}
	if srv.loginHeaders[0][0x1a] != 0x00 {
		t.Errorf("LAN login hdr[0x1a]=0x%02x, want 0x00", srv.loginHeaders[0][0x1a])
	}
	if srv.loginHeaders[1][0x1a] != 0x09 {
		t.Errorf("P2P login hdr[0x1a]=0x%02x, want 0x09", srv.loginHeaders[1][0x1a])
	}

	// 3. Empty host must be rejected without dialing localhost.
	_, err = DialWithOptions(context.Background(), "   ", 37777, "admin", "secret", DialOptions{})
	if !errors.Is(err, ErrDialUnreachable) {
		t.Errorf("empty host got err=%v, want ErrDialUnreachable", err)
	}
}

func TestRealPlayPathAEndToEnd(t *testing.T) {
	srv := newMockDVRIPServer(t)
	pt := packDHAVTime(2026, 12, 4, 20, 0, 0)

	h265Key := buildTestDHAVPacket(0xFD, 2, 1, pt, 100,
		[]byte{0x80, 0, 160, 90, 0x81, 0, 0x0C, 25},
		[]byte{0, 0, 0, 1, 0x40, 0x01, 0x0C, 0, 0, 0, 1, 0x42, 0x01, 0x01, 0, 0, 0, 1, 0x44, 0x01, 0xC1, 0, 0, 0, 1, 0x26, 0x01, 0xAF})
	aacAudio := buildTestDHAVPacket(0xF0, 2, 2, pt, 120,
		[]byte{0x83, 1, 0x1A, 4},
		[]byte{0xFF, 0xF1, 0x50, 0x40, 0x01, 0x7F, 0xFC, 0x11, 0x22})
	h265Delta := buildTestDHAVPacket(0xFC, 2, 3, pt, 140, nil,
		[]byte{0, 0, 0, 1, 0x02, 0x01, 0x55})

	// Split the first DHAV frame across two 0xbc packets, interspersed with
	// a 0xb1 keepalive echo, a 0xbc JPEG snapshot (hdr[24]=0x0a), and a 0x14 status frame.
	var kaEcho dvripRawFrame
	kaEcho.hdr[0] = 0xb1
	srv.mediaFrames = []dvripRawFrame{
		kaEcho,
		make0xBCFrame(0x00, 0x0a, []byte{0xFF, 0xD8, 0xFF, 0xE0}), // snapshot -> must be skipped
		make0xBCFrame(0x14, 0x00, []byte("status-ignore")),        // hdr[16]=0x14 -> skip
		make0xBCFrame(0x00, 0x00, h265Key[:15]),
		make0xBCFrame(0x00, 0x00, append(h265Key[15:], aacAudio...)),
		make0xBCFrame(0x00, 0x00, h265Delta),
	}

	host, port := srv.hostPort()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	c, err := DialWithOptions(ctx, host, port, "admin", "pass", DialOptions{})
	if err != nil {
		t.Fatalf("DialWithOptions: %v", err)
	}
	defer c.Close()

	sess, err := c.RealPlayWithOptions(ctx, 2, 1, RealPlayOptions{
		KeepaliveInterval: 40 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("RealPlay: %v", err)
	}
	if sess.Path() != RealPlayPathA {
		t.Fatalf("got path=%v, want %v", sess.Path(), RealPlayPathA)
	}

	// Read 3 frames (H.265 keyframe, AAC audio, H.265 P-frame).
	var frames []MediaFrame
	for i := 0; i < 3; i++ {
		f, err := sess.ReadFrame(ctx)
		if err != nil {
			t.Fatalf("ReadFrame[%d]: %v", i, err)
		}
		frames = append(frames, f)
	}
	if frames[0].Kind != FrameVideo || frames[0].Codec != CodecH265 || !frames[0].IsKeyframe || frames[0].Width != 1280 || frames[0].Height != 720 {
		t.Errorf("frame[0] mismatch: %+v", frames[0])
	}
	if frames[1].Kind != FrameAudio || frames[1].Codec != CodecAAC || frames[1].SampleRate != 16000 {
		t.Errorf("frame[1] mismatch: %+v", frames[1])
	}
	if frames[2].Kind != FrameVideo || frames[2].Codec != CodecH265 || frames[2].IsKeyframe {
		t.Errorf("frame[2] mismatch: %+v", frames[2])
	}
	if sess.BytesReceived() != uint64(len(h265Key)+len(aacAudio)+len(h265Delta)) {
		t.Errorf("BytesReceived=%d, want %d", sess.BytesReceived(), len(h265Key)+len(aacAudio)+len(h265Delta))
	}

	// Trigger explicit MakeKeyFrame + let at least one 0xa1 keepalive tick fire.
	if err := sess.MakeKeyFrame(); err != nil {
		t.Fatalf("MakeKeyFrame: %v", err)
	}
	time.Sleep(80 * time.Millisecond)

	// Clean teardown.
	if err := sess.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	select {
	case <-srv.teardownComplete:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for DeleteObject teardown")
	}

	srv.mu.Lock()
	defer srv.mu.Unlock()

	if len(srv.ackBodies) != 1 {
		t.Fatalf("got %d AckSubChannel bodies, want 1", len(srv.ackBodies))
	}
	if paramValue([]byte(srv.ackBodies[0]), "SessionID") != strconv.FormatUint(uint64(srv.sessionID), 10) {
		t.Errorf("AckSubChannel SessionID mismatch: %q", srv.ackBodies[0])
	}
	// 0x05001234 & 0x00ffffff == 0x1234 == 4660.
	if paramValue([]byte(srv.ackBodies[0]), "ConnectionID") != "4660" {
		t.Errorf("AckSubChannel ConnectionID not masked with 0xffffff: %q", srv.ackBodies[0])
	}
	if paramValue([]byte(srv.monitorStartBody), "channel") != "2" ||
		paramValue([]byte(srv.monitorStartBody), "state") != "1" ||
		paramValue([]byte(srv.monitorStartBody), "stream") != "1" ||
		paramValue([]byte(srv.monitorStartBody), "ConnectionID") != "4660" {
		t.Errorf("Monitor.General start mismatch: %q", srv.monitorStartBody)
	}
	if paramValue([]byte(srv.monitorStopBody), "state") != "0" ||
		paramValue([]byte(srv.monitorStopBody), "channel") != "2" {
		t.Errorf("Monitor.General stop mismatch: %q", srv.monitorStopBody)
	}
	if paramValue([]byte(srv.deleteObjectBody), "ConnectionID") != "4660" {
		t.Errorf("DeleteObject mismatch: %q", srv.deleteObjectBody)
	}
	if len(srv.makeKeyFramePkts) < 2 {
		t.Fatalf("expected >= 2 MakeKeyFrame packets (auto + explicit), got %d", len(srv.makeKeyFramePkts))
	}
	mk := srv.makeKeyFramePkts[0]
	if mk[0] != 0x80 || mk[8] != 0 || mk[9] != 2 || mk[12] != 1 {
		t.Errorf("MakeKeyFrame sub1 bytes wrong: [0]=0x%02x [8]=%d [9]=%d [12]=%d", mk[0], mk[8], mk[9], mk[12])
	}
	if srv.keepaliveCount < 1 {
		t.Errorf("expected >= 1 0xa1 keepalive on media socket, got %d", srv.keepaliveCount)
	}
}

func TestRealPlayPathAEarly0xBCAndNoAckReply(t *testing.T) {
	t.Run("early_0xbc_before_ack_reply", func(t *testing.T) {
		srv := newMockDVRIPServer(t)
		srv.sendEarly0xBC = true
		pt := packDHAVTime(2026, 12, 4, 20, 0, 0)
		f1 := buildTestDHAVPacket(0xFD, 0, 1, pt, 10, []byte{0x81, 0, 2, 25}, []byte{0, 0, 0, 1, 0x65, 1})
		f2 := buildTestDHAVPacket(0xFC, 0, 2, pt, 50, nil, []byte{0, 0, 0, 1, 0x41, 2})
		srv.mediaFrames = []dvripRawFrame{
			make0xBCFrame(0x00, 0x00, f1),
			make0xBCFrame(0x00, 0x00, f2),
		}

		host, port := srv.hostPort()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		sess, err := OpenRealPlay(ctx, host, port, "admin", "pass", 0, 0)
		if err != nil {
			t.Fatalf("OpenRealPlay: %v", err)
		}
		defer sess.Close()

		got1, err := sess.ReadFrame(ctx)
		if err != nil || !got1.IsKeyframe || got1.Sequence != 1 {
			t.Fatalf("early frame lost or corrupted: f=%+v err=%v", got1, err)
		}
		got2, err := sess.ReadFrame(ctx)
		if err != nil || got2.Sequence != 2 {
			t.Fatalf("second frame mismatch: f=%+v err=%v", got2, err)
		}
	})

	t.Run("no_ack_reply_tolerated", func(t *testing.T) {
		srv := newMockDVRIPServer(t)
		srv.skipAckReply = true
		pt := packDHAVTime(2026, 12, 4, 20, 0, 0)
		f1 := buildTestDHAVPacket(0xFD, 0, 7, pt, 10, []byte{0x81, 0, 2, 25}, []byte{0, 0, 0, 1, 0x65, 7})
		srv.mediaFrames = []dvripRawFrame{make0xBCFrame(0x00, 0x00, f1)}

		host, port := srv.hostPort()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		c, err := DialWithOptions(ctx, host, port, "admin", "pass", DialOptions{})
		if err != nil {
			t.Fatalf("DialWithOptions: %v", err)
		}
		defer c.Close()

		sess, err := c.RealPlayWithOptions(ctx, 0, 0, RealPlayOptions{AckWaitTimeout: 60 * time.Millisecond})
		if err != nil {
			t.Fatalf("RealPlayWithOptions: %v", err)
		}
		defer sess.Close()
		got, err := sess.ReadFrame(ctx)
		if err != nil || got.Sequence != 7 {
			t.Fatalf("got seq=%d err=%v, want seq=7", got.Sequence, err)
		}
	})
}

func TestRealPlayHdr16StatusErrors(t *testing.T) {
	cases := []struct {
		code byte
		want error
	}{
		{0x01, ErrNoPermission},
		{0x02, ErrUnsupportedStream},
		{0x03, ErrInsufficientRes},
		{0x04, ErrGetDataFailed},
		{0x0b, ErrPreempted},
		{0x0c, ErrNetForbidden},
		{0x10, ErrChannelOffline},
	}

	for _, tc := range cases {
		t.Run(fmt.Sprintf("code_0x%02x", tc.code), func(t *testing.T) {
			srv := newMockDVRIPServer(t)
			srv.mediaFrames = []dvripRawFrame{make0xBCFrame(tc.code, 0x00, []byte{1, 2, 3})}
			host, port := srv.hostPort()
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()

			sess, err := OpenRealPlay(ctx, host, port, "admin", "pass", 0, 1)
			if err != nil {
				t.Fatalf("OpenRealPlay: %v", err)
			}
			defer sess.Close()

			_, err = sess.ReadFrame(ctx)
			if !errors.Is(err, tc.want) {
				t.Fatalf("got err=%v, want %v", err, tc.want)
			}
		})
	}
}

func TestRealPlayEncryptedStreamError(t *testing.T) {
	srv := newMockDVRIPServer(t)
	pt := packDHAVTime(2026, 12, 4, 20, 0, 0)
	encPkt := buildTestDHAVPacket(0xFD, 0, 1, pt, 10, []byte{0xB5, 0x04, 0x01, 0x00}, []byte{0xDE, 0xAD})
	srv.mediaFrames = []dvripRawFrame{make0xBCFrame(0x00, 0x00, encPkt)}

	host, port := srv.hostPort()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	sess, err := OpenRealPlay(ctx, host, port, "admin", "pass", 0, 0)
	if err != nil {
		t.Fatalf("OpenRealPlay: %v", err)
	}
	defer sess.Close()

	_, err = sess.ReadFrame(ctx)
	if !errors.Is(err, ErrEncryptedStream) {
		t.Fatalf("got err=%v, want ErrEncryptedStream", err)
	}
}

func TestRealPlayPathBFallbackOnAddObjectReject(t *testing.T) {
	srv := newMockDVRIPServer(t)
	srv.rejectAddObject = true
	pt := packDHAVTime(2026, 12, 4, 21, 0, 0)
	h264Key := buildTestDHAVPacket(0xFD, 3, 42, pt, 333, []byte{0x80, 0, 80, 45, 0x81, 0, 2, 20}, []byte{0, 0, 0, 1, 0x65, 0x99})
	srv.mediaFrames = []dvripRawFrame{make0xBCFrame(0x00, 0x00, h264Key)}

	host, port := srv.hostPort()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	c, err := DialWithOptions(ctx, host, port, "admin", "pass", DialOptions{})
	if err != nil {
		t.Fatalf("DialWithOptions: %v", err)
	}
	defer c.Close()

	sess, err := c.RealPlay(ctx, 3, 1)
	if err != nil {
		t.Fatalf("RealPlay fallback failed: %v", err)
	}
	if sess.Path() != RealPlayPathB {
		t.Fatalf("got path=%v, want %v", sess.Path(), RealPlayPathB)
	}

	f, err := sess.ReadFrame(ctx)
	if err != nil {
		t.Fatalf("ReadFrame on Path B: %v", err)
	}
	if f.Codec != CodecH264 || !f.IsKeyframe || f.Sequence != 42 || f.Width != 640 || f.Height != 360 {
		t.Errorf("Path B frame mismatch: %+v", f)
	}

	if err := sess.Close(); err != nil {
		t.Fatalf("Close Path B: %v", err)
	}
	select {
	case <-srv.teardownComplete:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for Path B 0x11 stop")
	}

	srv.mu.Lock()
	defer srv.mu.Unlock()
	if len(srv.x11Packets) != 2 {
		t.Fatalf("got %d 0x11 packets, want 2 (start+stop)", len(srv.x11Packets))
	}
	startPkt := srv.x11Packets[0]
	if len(startPkt) != 48 || startPkt[0] != 0x11 || startPkt[3] != 0x01 || startPkt[8+3] != 1 || startPkt[32+3] != 1 {
		t.Errorf("Path B start 0x11 wrong: len=%d [0]=0x%02x [3]=0x%02x [11]=%d [35]=%d",
			len(startPkt), startPkt[0], startPkt[3], startPkt[11], startPkt[35])
	}
	stopPkt := srv.x11Packets[1]
	if stopPkt[0] != 0x11 || stopPkt[8+3] != 0 {
		t.Errorf("Path B stop 0x11 wrong: [0]=0x%02x [11]=%d", stopPkt[0], stopPkt[11])
	}
}

type trackingConn struct {
	net.Conn
	onClose func()
	once    sync.Once
}

func (c *trackingConn) Close() error {
	c.once.Do(c.onClose)
	return c.Conn.Close()
}

func TestRealPlayPathBFallbackOnControlDropRedial(t *testing.T) {
	srv := newMockDVRIPServer(t)
	srv.dropOnAddObject = true
	pt := packDHAVTime(2026, 12, 4, 21, 0, 0)
	pkt := buildTestDHAVPacket(0xFD, 0, 9, pt, 100, []byte{0x81, 0, 0x0C, 25}, []byte{0, 0, 0, 1, 0x26, 0x01})
	srv.mediaFrames = []dvripRawFrame{make0xBCFrame(0x00, 0x00, pkt)}

	var connMu sync.Mutex
	var opened, closed int
	trackDial := func(ctx context.Context, network, addr string) (net.Conn, error) {
		raw, err := (&net.Dialer{}).DialContext(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		connMu.Lock()
		opened++
		connMu.Unlock()
		return &trackingConn{
			Conn: raw,
			onClose: func() {
				connMu.Lock()
				closed++
				connMu.Unlock()
			},
		}, nil
	}

	host, port := srv.hostPort()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	sess, err := OpenRealPlay(ctx, host, port, "admin", "pass", 0, 0, DialOptions{Dial: trackDial})
	if err != nil {
		t.Fatalf("OpenRealPlay redial fallback failed: %v", err)
	}
	if sess.Path() != RealPlayPathB {
		_ = sess.Close()
		t.Fatalf("got path=%v, want %v", sess.Path(), RealPlayPathB)
	}
	// Original broken control conn must already be closed right after redial.
	connMu.Lock()
	openedBeforeClose, closedBeforeClose := opened, closed
	connMu.Unlock()
	if openedBeforeClose != 2 || closedBeforeClose != 1 {
		_ = sess.Close()
		t.Fatalf("FD leak on Path B redial: opened=%d closed=%d before Close (want 2, 1)", openedBeforeClose, closedBeforeClose)
	}

	f, err := sess.ReadFrame(ctx)
	if err != nil || f.Codec != CodecH265 || f.Sequence != 9 {
		_ = sess.Close()
		t.Fatalf("got frame=%+v err=%v", f, err)
	}
	if err := sess.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	connMu.Lock()
	openedAfter, closedAfter := opened, closed
	connMu.Unlock()
	if openedAfter != closedAfter {
		t.Fatalf("FD leak after Close: opened=%d closed=%d", openedAfter, closedAfter)
	}
}

func TestRealPlayPathBWithF1SubSocket(t *testing.T) {
	srv := newMockDVRIPServer(t)
	srv.rejectAddObject = true
	srv.expectF1Sub = true
	pt := packDHAVTime(2026, 12, 4, 21, 0, 0)
	pkt := buildTestDHAVPacket(0xFD, 4, 77, pt, 50, []byte{0x81, 0, 2, 25}, []byte{0, 0, 0, 1, 0x65, 0x77})
	srv.mediaFrames = []dvripRawFrame{make0xBCFrame(0x00, 0x00, pkt)}

	host, port := srv.hostPort()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	c, err := DialWithOptions(ctx, host, port, "admin", "pass", DialOptions{})
	if err != nil {
		t.Fatalf("DialWithOptions: %v", err)
	}
	defer c.Close()

	sess, err := c.RealPlayWithOptions(ctx, 4, 0, RealPlayOptions{UseF1SubSocket: true})
	if err != nil {
		t.Fatalf("RealPlayWithOptions F1: %v", err)
	}
	defer sess.Close()

	f, err := sess.ReadFrame(ctx)
	if err != nil || f.Sequence != 77 {
		t.Fatalf("ReadFrame F1: f=%+v err=%v", f, err)
	}

	srv.mu.Lock()
	defer srv.mu.Unlock()
	if len(srv.f1Packets) != 1 {
		t.Fatalf("expected 1 0xf1 attach packet, got %d", len(srv.f1Packets))
	}
	f1 := srv.f1Packets[0]
	gotSess := binary.LittleEndian.Uint32(f1[8:12])
	// 0xf1 is 1-based (channel 4 -> 5).
	if f1[0] != 0xf1 || gotSess != srv.sessionID || f1[12] != 0x01 || f1[13] != 5 {
		t.Errorf("0xf1 attach wrong: [0]=0x%02x sess=0x%x [12]=0x%02x [13]=%d", f1[0], gotSess, f1[12], f1[13])
	}
}

func TestPacketBuildersWireLayout(t *testing.T) {
	// 0x80 MakeKeyFrame: main stream (0) writes ch&0xff to [8]; sub stream (>0) writes to [9].
	mkMain := buildMakeKeyFramePacket(0x0105, 0)
	if len(mkMain) != 32 || mkMain[0] != 0x80 || mkMain[2] != 0x01 || mkMain[8] != 0x05 || mkMain[9] != 0 || mkMain[12] != 0 {
		t.Errorf("MakeKeyFrame main wrong: %x", mkMain)
	}
	mkSub := buildMakeKeyFramePacket(0x0105, 2)
	if len(mkSub) != 32 || mkSub[0] != 0x80 || mkSub[2] != 0x01 || mkSub[8] != 0 || mkSub[9] != 0x05 || mkSub[12] != 2 {
		t.Errorf("MakeKeyFrame sub wrong: %x", mkSub)
	}

	// 0x11 Variant B2 for channel >= 16.
	b2 := buildMonitorX11Packet(16, 1, true)
	if b2[0] != 0x11 || b2[3] != 0x01 || b2[26] != 0x08 {
		t.Errorf("0x11 B2 header wrong: %x", b2[:32])
	}
	wantBody := "ChannelName:16\r\nStream:1\r\nOperate:1\r\nProtocol:tcp\r\n\r\n"
	if !bytes.Equal(b2[32:], []byte(wantBody)) {
		t.Errorf("0x11 B2 body=%q, want %q", string(b2[32:]), wantBody)
	}
}

func TestRealPlayConcurrentMakeKeyFrameAndClose(t *testing.T) {
	srv := newMockDVRIPServer(t)
	pt := packDHAVTime(2026, 12, 4, 21, 0, 0)
	// Include junk bytes + skipped 0xF1 data frame + valid H.265 frame so
	// DemuxerStats() is mutated by ReadFrame concurrently with stats polling.
	junkAndFrames := append([]byte{0xAA, 0xBB},
		buildTestDHAVPacket(0xF1, 0, 1, pt, 10, nil, []byte("aux"))...)
	junkAndFrames = append(junkAndFrames,
		buildTestDHAVPacket(0xFD, 0, 2, pt, 40, []byte{0x81, 0, 0x0C, 25}, []byte{0, 0, 0, 1, 0x26, 0x01})...)
	srv.mediaFrames = []dvripRawFrame{make0xBCFrame(0x00, 0x00, junkAndFrames)}

	host, port := srv.hostPort()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	sess, err := OpenRealPlay(ctx, host, port, "admin", "pass", 0, 1)
	if err != nil {
		t.Fatalf("OpenRealPlay: %v", err)
	}

	readDone := make(chan error, 1)
	go func() {
		for {
			if _, err := sess.ReadFrame(ctx); err != nil {
				readDone <- err
				return
			}
		}
	}()

	stopPoll := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stopPoll:
				return
			default:
				_, _ = sess.DemuxerStats()
				_ = sess.BytesReceived()
			}
		}
	}()
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = sess.MakeKeyFrame()
		}()
	}
	time.Sleep(30 * time.Millisecond)
	if err := sess.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	// Idempotent second Close must not panic or hang.
	if err := sess.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	close(stopPoll)
	wg.Wait()

	resyncB, skipped := sess.DemuxerStats()
	if resyncB != 2 || skipped != 1 {
		t.Errorf("DemuxerStats = (%d, %d), want (2, 1)", resyncB, skipped)
	}

	select {
	case err := <-readDone:
		if !errors.Is(err, io.EOF) {
			t.Errorf("ReadFrame after Close got %v, want io.EOF", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ReadFrame did not unblock after Close()")
	}
}

func TestRealPlayP2PReusesControlAddrForSubChannel(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	host, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(portStr)

	var dialedAddrs []string
	var dialMu sync.Mutex
	customDial := func(ctx context.Context, network, addr string) (net.Conn, error) {
		dialMu.Lock()
		dialedAddrs = append(dialedAddrs, addr)
		dialMu.Unlock()
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		// Control conn
		c1, err := ln.Accept()
		if err != nil {
			return
		}
		defer c1.Close()
		_, _, _ = readDVRIPFrame(c1, time.Now().Add(2*time.Second))
		rb := []byte("Realm:Login to P2PCAM\r\nRandom:1111\r\n\r\n")
		r := make([]byte, headerLen+len(rb))
		r[0] = 0xb0
		binary.LittleEndian.PutUint32(r[4:8], uint32(len(rb)))
		copy(r[headerLen:], rb)
		_, _ = c1.Write(r)
		_, _, _ = readDVRIPFrame(c1, time.Now().Add(2*time.Second))
		lr := make([]byte, headerLen)
		lr[0] = 0xb0
		lr[8], lr[9] = 0x00, 0x08
		binary.LittleEndian.PutUint32(lr[16:20], 42)
		_, _ = c1.Write(lr)

		// AddObject returns unreachable LAN IP + different port; P2PMode must ignore
		// them and dial the control proxy addr instead.
		_, _, _ = readDVRIPFrame(c1, time.Now().Add(2*time.Second))
		_ = writeF4(c1, []byte("TransactionID:1\r\nIP:192.168.99.99\r\nPort:37777\r\nConnectionID:99\r\n\r\n"), 2*time.Second)

		// Accept 2nd TCP sub-channel on the SAME listener.
		c2, err := ln.Accept()
		if err != nil {
			return
		}
		defer c2.Close()
		_, _, _ = readDVRIPFrame(c2, time.Now().Add(2*time.Second))
		_ = writeF4(c2, []byte("TransactionID:0\r\nResult:true\r\n\r\n"), 2*time.Second)

		// Monitor.General
		_, _, _ = readDVRIPFrame(c1, time.Now().Add(2*time.Second))
		_ = writeF4(c1, []byte("TransactionID:2\r\nResult:true\r\n\r\n"), 2*time.Second)

		// Consume MakeKeyFrame / teardown briefly.
		for i := 0; i < 4; i++ {
			hdr, _, err := readDVRIPFrame(c1, time.Now().Add(1*time.Second))
			if err != nil {
				return
			}
			if hdr[0] == 0xf4 {
				_ = writeF4(c1, []byte("Result:true\r\n\r\n"), time.Second)
			}
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sess, err := OpenRealPlay(ctx, host, port, "admin", "pass", 0, 1, DialOptions{
		Dial:    customDial,
		P2PMode: true,
	})
	if err != nil {
		t.Fatalf("OpenRealPlay P2P: %v", err)
	}
	_ = sess.Close()
	<-done

	dialMu.Lock()
	defer dialMu.Unlock()
	if len(dialedAddrs) != 2 {
		t.Fatalf("expected 2 dial calls (control + media), got %d (%v)", len(dialedAddrs), dialedAddrs)
	}
	wantAddr := ln.Addr().String()
	if dialedAddrs[0] != wantAddr || dialedAddrs[1] != wantAddr {
		t.Errorf("P2P sub-channel did not reuse control addr %s: got %v", wantAddr, dialedAddrs)
	}
}

// TestRealPlayPathASilentMonitorGeneralAnd0x80Echo reproduces real Dahua DH-H5AE
// (FW 2.860.100Z000.0.R) behavior: AddObject replies OK, Monitor.General sends
// NO 0xf4 reply on control TCP (immediately pushing 0xbc on the 2nd TCP socket),
// and 0x80 MakeKeyFrame echoes a 32-byte 0x80 frame on control TCP that
// DeleteObject must skip during clean Close().
func TestRealPlayPathASilentMonitorGeneralAnd0x80Echo(t *testing.T) {
	srv := newMockDVRIPServer(t)
	srv.skipMonReply = true
	srv.echoMakeKey0x80 = true
	pt := packDHAVTime(2026, 12, 4, 22, 0, 0)
	h265Key := buildTestDHAVPacket(0xFD, 0, 1, pt, 100,
		[]byte{0x82, 0, 0, 0, 0x40, 0x0B, 0x54, 0x06, 0x81, 0, 0x0C, 30}, // 2880x1620 H.265 30fps
		[]byte{0, 0, 0, 1, 0x40, 0x01, 0x0C, 0, 0, 0, 1, 0x42, 0x01, 0x01, 0, 0, 0, 1, 0x44, 0x01, 0xC1, 0, 0, 0, 1, 0x26, 0x01, 0xAF})
	srv.mediaFrames = []dvripRawFrame{make0xBCFrame(0x00, 0x00, h265Key)}

	host, port := srv.hostPort()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	sess, err := OpenRealPlay(ctx, host, port, "admin", "pass", 0, 0)
	if err != nil {
		t.Fatalf("OpenRealPlay silent Monitor.General: %v", err)
	}
	if sess.Path() != RealPlayPathA {
		t.Fatalf("got path=%v, want %v", sess.Path(), RealPlayPathA)
	}

	f, err := sess.ReadFrame(ctx)
	if err != nil {
		t.Fatalf("ReadFrame: %v", err)
	}
	if f.Codec != CodecH265 || f.Width != 2880 || f.Height != 1620 || !f.IsKeyframe {
		t.Errorf("frame mismatch: %+v", f)
	}

	tClose := time.Now()
	if err := sess.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if time.Since(tClose) > 500*time.Millisecond {
		t.Errorf("Close took %v (expected fast teardown without stalling on Monitor.General reply)", time.Since(tClose))
	}
	select {
	case <-srv.teardownComplete:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for DeleteObject teardown after 0x80 echo")
	}
}

// TestRealPlayPathASilentDropFallsBackToPathB verifies that when a device
// accepts AddObject but ignores Monitor.General (sending neither a 0xf4 reply
// nor any 0xbc media on the sub-socket), RealPlay falls back cleanly to Path B.
func TestRealPlayPathASilentDropFallsBackToPathB(t *testing.T) {
	srv := newMockDVRIPServer(t)
	srv.skipMonReply = true
	// No media frames until Path B triggers streamMediaFrames? Give srv 1 frame
	// ONLY on Path B by leaving mediaFrames empty initially? Simpler: check that
	// Path A fails when sub-socket gets nothing -> falls back to Path B 0x11!
	host, port := srv.hostPort()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	c, err := DialWithOptions(ctx, host, port, "admin", "pass", DialOptions{})
	if err != nil {
		t.Fatalf("DialWithOptions: %v", err)
	}
	defer c.Close()

	sess, err := c.RealPlayWithOptions(ctx, 0, 1, RealPlayOptions{
		PathATimeout:   120 * time.Millisecond,
		AckWaitTimeout: 40 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("RealPlayWithOptions fallback: %v", err)
	}
	defer sess.Close()
	if sess.Path() != RealPlayPathB {
		t.Fatalf("got path=%v, want %v when Path A sub-socket stays silent", sess.Path(), RealPlayPathB)
	}
}
