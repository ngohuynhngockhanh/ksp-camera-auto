package dahua

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// multiChMockNVR simulates a Dahua multi-channel NVR supporting:
//   - Concurrent Path A passive subchannels keyed by unique ConnectionID
//   - Per-channel media frames or error statuses
//   - Optional maxLoginLimit to prove RealPlayPool shares 1 login across channels
//   - Control keepalive (0xa1 -> 0xb1) counting
//   - Path B fallback when rejectAddObject is enabled
type multiChMockNVR struct {
	t               *testing.T
	ln              net.Listener
	maxLogins       int
	rejectAddObject bool
	forbidChF4      map[int]bool
	offlineChF4     map[int]bool
	delayAddObjCh   chan struct{}
	statusByCh      map[int]byte

	mu               sync.Mutex
	loginCount       int
	activeLogins     int
	ctrlKeepalives   int
	makeKeyFrames    int
	nextConnID       atomic.Uint32
	pendingSubConns  map[uint32]chan int // connID -> channel selected by Monitor.General
	subConnsByConnID map[uint32]net.Conn
	stopCh           chan struct{}
	wg               sync.WaitGroup
}

func newMultiChMockNVR(t *testing.T) *multiChMockNVR {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	m := &multiChMockNVR{
		t:                t,
		ln:               ln,
		forbidChF4:       make(map[int]bool),
		offlineChF4:      make(map[int]bool),
		statusByCh:       make(map[int]byte),
		pendingSubConns:  make(map[uint32]chan int),
		subConnsByConnID: make(map[uint32]net.Conn),
		stopCh:           make(chan struct{}),
	}
	m.nextConnID.Store(100)
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			m.wg.Add(1)
			go func(conn net.Conn) {
				defer m.wg.Done()
				defer conn.Close()
				m.handleConn(conn)
			}(c)
		}
	}()
	t.Cleanup(func() {
		close(m.stopCh)
		_ = ln.Close()
		m.wg.Wait()
	})
	return m
}

func (m *multiChMockNVR) hostPort() (string, int) {
	h, ps, _ := net.SplitHostPort(m.ln.Addr().String())
	p, _ := strconv.Atoi(ps)
	return h, p
}

func (m *multiChMockNVR) handleConn(conn net.Conn) {
	hdr, body, err := readDVRIPFrame(conn, time.Now().Add(5*time.Second))
	if err != nil {
		return
	}
	switch hdr[0] {
	case 0xa0:
		m.handleControl(conn, hdr)
	case 0xf4:
		m.handleSubConn(conn, body)
	}
}

func (m *multiChMockNVR) handleControl(conn net.Conn, first [headerLen]byte) {
	if first[1] != 0x01 {
		return
	}
	realm := []byte("Realm:Login to MULTINVR\r\nRandom:123456\r\n\r\n")
	r := make([]byte, headerLen+len(realm))
	r[0] = 0xb0
	binary.LittleEndian.PutUint32(r[4:8], uint32(len(realm)))
	copy(r[headerLen:], realm)
	if _, err := conn.Write(r); err != nil {
		return
	}

	if _, _, err := readDVRIPFrame(conn, time.Now().Add(5*time.Second)); err != nil {
		return
	}

	m.mu.Lock()
	if m.maxLogins > 0 && m.activeLogins >= m.maxLogins {
		m.mu.Unlock()
		fail := make([]byte, headerLen)
		fail[0] = 0xb0
		fail[8], fail[9] = 0x03, 0x03 // user already logged in
		_, _ = conn.Write(fail)
		return
	}
	m.loginCount++
	m.activeLogins++
	m.mu.Unlock()

	defer func() {
		m.mu.Lock()
		m.activeLogins--
		m.mu.Unlock()
	}()

	okResp := make([]byte, headerLen)
	okResp[0] = 0xb0
	okResp[8], okResp[9] = 0x00, 0x08
	binary.LittleEndian.PutUint32(okResp[16:20], 0xCAFE0001)
	if _, err := conn.Write(okResp); err != nil {
		return
	}

	for {
		hdr, body, err := readDVRIPFrame(conn, time.Now().Add(5*time.Second))
		if err != nil {
			return
		}
		switch hdr[0] {
		case 0xa1:
			m.mu.Lock()
			m.ctrlKeepalives++
			m.mu.Unlock()
			echo := make([]byte, headerLen)
			echo[0] = 0xb1
			_, _ = conn.Write(echo)

		case 0x80:
			m.mu.Lock()
			m.makeKeyFrames++
			m.mu.Unlock()

		case 0xf4:
			text := string(body)
			tx := paramValue(body, "TransactionID")
			switch {
			case strings.Contains(text, "Method:AddObject"):
				m.mu.Lock()
				delayCh := m.delayAddObjCh
				m.mu.Unlock()
				if delayCh != nil {
					select {
					case <-delayCh:
					case <-m.stopCh:
						return
					}
				}
				if m.rejectAddObject {
					_ = writeF4(conn, []byte(fmt.Sprintf("TransactionID:%s\r\nResult:false\r\nError:Unsupported\r\n\r\n", tx)), 2*time.Second)
					continue
				}
				cid := m.nextConnID.Add(1)
				m.mu.Lock()
				m.pendingSubConns[cid] = make(chan int, 1)
				m.mu.Unlock()
				reply := fmt.Sprintf("TransactionID:%s\r\nIP:0.0.0.0\r\nPort:0\r\nConnectionID:%d\r\n\r\n", tx, cid)
				_ = writeF4(conn, []byte(reply), 2*time.Second)

			case strings.Contains(text, "Monitor.General"):
				ch, _ := strconv.Atoi(paramValue(body, "channel"))
				cid64, _ := strconv.ParseUint(paramValue(body, "ConnectionID"), 10, 32)
				cid := uint32(cid64)
				state := paramValue(body, "state")
				if state == "1" && m.forbidChF4[ch] {
					_ = writeF4(conn, []byte(fmt.Sprintf("TransactionID:%s\r\nResult:false\r\nError:NoPermission\r\n\r\n", tx)), 2*time.Second)
					continue
				}
				if state == "1" && m.offlineChF4[ch] {
					_ = writeF4(conn, []byte(fmt.Sprintf("TransactionID:%s\r\nResult:false\r\nErrorCode:16\r\n\r\n", tx)), 2*time.Second)
					continue
				}
				_ = writeF4(conn, []byte(fmt.Sprintf("TransactionID:%s\r\nResult:true\r\n\r\n", tx)), 2*time.Second)
				if state == "1" {
					m.mu.Lock()
					chSig := m.pendingSubConns[cid]
					m.mu.Unlock()
					if chSig != nil {
						select {
						case chSig <- ch:
						default:
						}
					}
				}

			case strings.Contains(text, "Method:DeleteObject"):
				_ = writeF4(conn, []byte(fmt.Sprintf("TransactionID:%s\r\nResult:true\r\n\r\n", tx)), 2*time.Second)
			}

		case 0x11:
			// Path B fallback stream on control socket.
			var dhav bytesBuilder
			dhav.writeFakeH264DHAV(0)
			frame := make([]byte, headerLen+len(dhav.buf))
			frame[0] = 0xbc
			binary.LittleEndian.PutUint32(frame[4:8], uint32(len(dhav.buf)))
			copy(frame[headerLen:], dhav.buf)
			_, _ = conn.Write(frame)
		}
	}
}

func (m *multiChMockNVR) handleSubConn(conn net.Conn, ackBody []byte) {
	cid64, _ := strconv.ParseUint(paramValue(ackBody, "ConnectionID"), 10, 32)
	cid := uint32(cid64)
	_ = writeF4(conn, []byte("TransactionID:0\r\nResult:true\r\n\r\n"), 2*time.Second)

	m.mu.Lock()
	chSig := m.pendingSubConns[cid]
	m.mu.Unlock()
	if chSig == nil {
		return
	}

	var ch int
	select {
	case ch = <-chSig:
	case <-m.stopCh:
		return
	case <-time.After(3 * time.Second):
		return
	}

	if st, hasErr := m.statusByCh[ch]; hasErr && st != 0 {
		errHdr := make([]byte, headerLen)
		errHdr[0] = 0xbc
		errHdr[16] = st
		_, _ = conn.Write(errHdr)
		return
	}

	var dhav bytesBuilder
	dhav.writeFakeH264DHAV(byte(ch))
	frame := make([]byte, headerLen+len(dhav.buf))
	frame[0] = 0xbc
	binary.LittleEndian.PutUint32(frame[4:8], uint32(len(dhav.buf)))
	copy(frame[headerLen:], dhav.buf)
	if _, err := conn.Write(frame); err != nil {
		return
	}

	// Keep open reading keepalives until client closes.
	for {
		if _, _, err := readDVRIPFrame(conn, time.Now().Add(5*time.Second)); err != nil {
			return
		}
	}
}

type bytesBuilder struct{ buf []byte }

func (b *bytesBuilder) writeFakeH264DHAV(ch byte) {
	payload := []byte{
		0x00, 0x00, 0x00, 0x01, 0x67, 0x42, 0x00, 0x1E,
		0x00, 0x00, 0x00, 0x01, 0x68, 0xCE, 0x3C, 0x80,
		0x00, 0x00, 0x00, 0x01, 0x65, 0x88, 0x84, 0x21,
	}
	ext := []byte{0x81, 0x00, 0x02, 25} // H.264, 25fps
	frameLen := uint32(dhavStdHeaderLen + len(ext) + len(payload) + dhavFooterLen)
	pkt := make([]byte, frameLen)
	copy(pkt[0:4], dhavHeadMagic)
	pkt[4] = 0xFD // video keyframe
	pkt[6] = ch
	binary.LittleEndian.PutUint32(pkt[12:16], frameLen)
	pkt[22] = byte(len(ext))
	var sum byte
	for i := 0; i < dhavStdHeaderLen-1; i++ {
		sum += pkt[i]
	}
	pkt[dhavStdHeaderLen-1] = sum
	copy(pkt[dhavStdHeaderLen:], ext)
	copy(pkt[dhavStdHeaderLen+len(ext):], payload)
	foot := pkt[frameLen-dhavFooterLen:]
	copy(foot[0:4], dhavTailMagic)
	binary.LittleEndian.PutUint32(foot[4:8], frameLen)
	b.buf = append(b.buf, pkt...)
}

func TestRealPlayPoolSharesSingleLoginAcrossChannelsAndCleansUp(t *testing.T) {
	nvr := newMultiChMockNVR(t)
	nvr.maxLogins = 1 // Enforce single simultaneous login limit!
	host, port := nvr.hostPort()

	pool := NewRealPlayPool()
	pool.ControlKeepaliveInterval = 40 * time.Millisecond
	defer pool.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Open 4 channels concurrently against an NVR that only allows 1 login!
	const numCh = 4
	sessions := make([]*PooledSession, numCh)
	var wg sync.WaitGroup
	errs := make([]error, numCh)
	for i := 0; i < numCh; i++ {
		wg.Add(1)
		go func(ch int) {
			defer wg.Done()
			s, _, err := pool.Open(ctx, host, port, "admin", "pw", ch, 0, DialOptions{Timeout: 3 * time.Second})
			if err != nil {
				errs[ch] = err
				return
			}
			sessions[ch] = s
			fr, err := s.ReadFrame(ctx)
			if err != nil {
				errs[ch] = fmt.Errorf("ch %d ReadFrame: %w", ch, err)
				return
			}
			if fr.Kind != FrameVideo || !fr.IsKeyframe || int(fr.Channel) != ch {
				errs[ch] = fmt.Errorf("ch %d unexpected frame: %+v", ch, fr)
			}
		}(i)
	}
	wg.Wait()
	for ch, err := range errs {
		if err != nil {
			t.Fatalf("ch %d failed: %v", ch, err)
		}
	}

	// Wait briefly to verify control keepalive fires on the shared control conn.
	time.Sleep(110 * time.Millisecond)

	nvr.mu.Lock()
	logins := nvr.loginCount
	ka := nvr.ctrlKeepalives
	mk := nvr.makeKeyFrames
	nvr.mu.Unlock()
	if logins != 1 {
		t.Fatalf("expected exactly 1 shared NVR login across %d channels, got %d", numCh, logins)
	}
	if ka == 0 {
		t.Fatalf("expected control-socket keepalives > 0, got 0")
	}
	if mk < numCh {
		t.Fatalf("expected >=%d MakeKeyFrame requests, got %d", numCh, mk)
	}
	if got := pool.ActiveControlConns(); got != 1 {
		t.Fatalf("expected 1 active control conn, got %d", got)
	}

	// Close all sessions -> control connection must close immediately.
	for _, s := range sessions {
		_ = s.Close()
	}
	if got := pool.ActiveControlConns(); got != 0 {
		t.Fatalf("expected 0 active control conns after closing all sessions, got %d", got)
	}
}

func TestRealPlayPoolPermissionDeniedAndPathBFallback(t *testing.T) {
	// 1. Explicit 0xf4 NoPermission must surface ErrNoPermission cleanly.
	nvr := newMultiChMockNVR(t)
	nvr.forbidChF4[2] = true
	host, port := nvr.hostPort()

	pool := NewRealPlayPool()
	defer pool.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	_, _, err := pool.Open(ctx, host, port, "admin", "pw", 2, 0, DialOptions{Timeout: 3 * time.Second})
	if !errors.Is(err, ErrNoPermission) {
		t.Fatalf("expected ErrNoPermission for forbidden channel, got: %v", err)
	}
	if got := pool.ActiveControlConns(); got != 0 {
		t.Fatalf("expected control conn cleaned up on 0-ref error, got %d", got)
	}

	// 2. Legacy device rejecting 0xf4 AddObject falls back cleanly to Path B (0x11).
	legacy := newMultiChMockNVR(t)
	legacy.rejectAddObject = true
	lHost, lPort := legacy.hostPort()

	sess, _, err := pool.Open(ctx, lHost, lPort, "admin", "pw", 0, 0, DialOptions{Timeout: 3 * time.Second})
	if err != nil {
		t.Fatalf("Path B fallback failed: %v", err)
	}
	defer sess.Close()
	if sess.Path() != RealPlayPathB {
		t.Fatalf("expected RealPlayPathB, got %s", sess.Path())
	}
	fr, err := sess.ReadFrame(ctx)
	if err != nil || fr.Kind != FrameVideo {
		t.Fatalf("Path B ReadFrame failed: fr=%+v err=%v", fr, err)
	}
}

func TestRealPlayPoolOfflineFirstChannelDoesNotPoisonPathA(t *testing.T) {
	nvr := newMultiChMockNVR(t)
	nvr.maxLogins = 1
	nvr.offlineChF4[5] = true
	host, port := nvr.hostPort()

	pool := NewRealPlayPool()
	defer pool.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// 1. Opening an offline channel FIRST on a fresh NVR login must return
	//    ErrChannelOffline without poisoning slot.pathBOnly!
	_, _, err := pool.Open(ctx, host, port, "admin", "pw", 5, 0, DialOptions{Timeout: 3 * time.Second})
	if !errors.Is(err, ErrChannelOffline) {
		t.Fatalf("expected ErrChannelOffline, got: %v", err)
	}
	if got := pool.ActiveControlConns(); got != 0 {
		t.Fatalf("expected control conn released after offline error, got %d", got)
	}

	// 2. Subsequent healthy channels MUST still use shared Path A on 1 single login!
	s0, _, err := pool.Open(ctx, host, port, "admin", "pw", 0, 0, DialOptions{Timeout: 3 * time.Second})
	if err != nil {
		t.Fatalf("open ch 0 after offline ch 5: %v", err)
	}
	defer s0.Close()
	s1, _, err := pool.Open(ctx, host, port, "admin", "pw", 1, 0, DialOptions{Timeout: 3 * time.Second})
	if err != nil {
		t.Fatalf("open ch 1 after offline ch 5: %v", err)
	}
	defer s1.Close()

	if s0.Path() != RealPlayPathA || s1.Path() != RealPlayPathA {
		t.Fatalf("expected Path A for both healthy channels, got s0=%s s1=%s", s0.Path(), s1.Path())
	}
	if got := pool.ActiveControlConns(); got != 1 {
		t.Fatalf("expected 1 shared active control conn, got %d", got)
	}
}

func TestCallF4ContextCancelResetsSharedControlConnDeadline(t *testing.T) {
	nvr := newMultiChMockNVR(t)
	nvr.maxLogins = 1
	host, port := nvr.hostPort()

	pool := NewRealPlayPool()
	defer pool.Close()

	ctx := context.Background()
	// Open ch 0 to establish a shared control conn.
	s0, _, err := pool.Open(ctx, host, port, "admin", "pw", 0, 0, DialOptions{Timeout: 3 * time.Second})
	if err != nil {
		t.Fatalf("open ch 0: %v", err)
	}
	defer s0.Close()

	// Stall AddObject while ch 1 cancels its context mid-callF4ContextLocked.
	gate := make(chan struct{})
	nvr.mu.Lock()
	nvr.delayAddObjCh = gate
	nvr.mu.Unlock()
	cancelCtx, cancel := context.WithTimeout(ctx, 60*time.Millisecond)
	defer cancel()
	_, _, err = pool.Open(cancelCtx, host, port, "admin", "pw", 1, 0, DialOptions{Timeout: 3 * time.Second})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded on cancelled ch 1, got: %v", err)
	}
	// Unblock the stalled AddObject reply on the mock server; shared control
	// conn MUST NOT have a stuck past deadline and MUST cleanly serve ch 2!
	nvr.mu.Lock()
	nvr.delayAddObjCh = nil
	nvr.mu.Unlock()
	close(gate)

	s2, _, err := pool.Open(ctx, host, port, "admin", "pw", 2, 0, DialOptions{Timeout: 3 * time.Second})
	if err != nil {
		t.Fatalf("open ch 2 after cancelled ch 1 failed (stale deadline?): %v", err)
	}
	defer s2.Close()
	fr, err := s2.ReadFrame(ctx)
	if err != nil || fr.Kind != FrameVideo || fr.Channel != 2 {
		t.Fatalf("ch 2 ReadFrame failed: fr=%+v err=%v", fr, err)
	}
}
