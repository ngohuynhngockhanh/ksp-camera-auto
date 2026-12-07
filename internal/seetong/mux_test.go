package seetong

import (
	"context"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// mockMuxServer enforces single-session tracking and lets tests push live
// ALARM_REPORT_MESSAGE frames asynchronously on the active socket while
// handling concurrent serialized RPCs and heartbeat keepalives.
type mockMuxServer struct {
	ln          net.Listener
	totalConns  atomic.Int32
	activeConns atomic.Int32
	heartbeats  atomic.Int32
	subscribes  atomic.Int32
	rpcsHandled atomic.Int32

	mu            sync.Mutex
	curConn       net.Conn
	writeMu       sync.Mutex
	pushDone      chan struct{}
	silentSubMode atomic.Bool // simulates real TR38Y22/TR38Y51 firmware sending no reply to CMD_ALARM_SUBSCRIBE
}

func newMockMuxServer(t *testing.T) *mockMuxServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen mux mock: %v", err)
	}
	s := &mockMuxServer{ln: ln}
	go s.serve()
	t.Cleanup(func() { _ = ln.Close() })
	return s
}

func (s *mockMuxServer) hostPort() (string, int) {
	addr := s.ln.Addr().(*net.TCPAddr)
	return addr.IP.String(), addr.Port
}

func (s *mockMuxServer) serve() {
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		s.totalConns.Add(1)
		s.activeConns.Add(1)
		s.mu.Lock()
		s.curConn = conn
		s.mu.Unlock()
		go s.handleConn(conn)
	}
}

func (s *mockMuxServer) pushAlarm(code, flag, data string) error {
	s.mu.Lock()
	c := s.curConn
	s.mu.Unlock()
	if c == nil {
		return fmt.Errorf("no active conn")
	}
	body := fmt.Sprintf(`<ALARM_INFO Alarm_code="%s" Alarm_flag="%s" Alarm_level="1" Alarm_data="%s" Alarm_absTime="1796695805"/><ALARM_TIME Year="2026" Month="12" Day="8" Hour="3" Minute="0" Second="1"/>`,
		code, flag, data)
	frame := BuildEnvelope(MsgTypeAlarmReport, CodeReportAlarm, 0, 0, "SES-MUX-1", body)
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return WriteFrame(c, frame)
}

func (s *mockMuxServer) dropCurrentConn() {
	s.mu.Lock()
	c := s.curConn
	s.mu.Unlock()
	if c != nil {
		_ = c.Close()
	}
}

func (s *mockMuxServer) handleConn(conn net.Conn) {
	defer func() {
		_ = conn.Close()
		s.activeConns.Add(-1)
		s.mu.Lock()
		if s.curConn == conn {
			s.curConn = nil
		}
		s.mu.Unlock()
	}()

	const sid = "SES-MUX-1"
	for {
		raw, err := ReadFrame(conn)
		if err != nil {
			return
		}
		env, err := DecodeEnvelope(raw)
		if err != nil {
			return
		}

		if env.Header.MsgType == MsgTypeHeartbeat {
			s.heartbeats.Add(1)
			// Echo heartbeat back like live firmware so reader drops it cleanly.
			s.writeMu.Lock()
			_ = WriteFrame(conn, BuildEnvelope(MsgTypeHeartbeat, "0", 0, 0, sid, `<HEARTBEAT/>`))
			s.writeMu.Unlock()
			continue
		}

		if env.Header.MsgType == MsgTypeUserAuth {
			s.writeMu.Lock()
			err = WriteFrame(conn, BuildEnvelope(MsgTypeUserAuth, CodeUserAuth, 0, 0, sid,
				`<USER_AUTH_RESPONSE Sessionid="`+sid+`" Group="Administrator"/>`))
			s.writeMu.Unlock()
			if err != nil {
				return
			}
			continue
		}

		s.rpcsHandled.Add(1)
		body := ""
		flag := 0
		switch env.Header.MsgType {
		case MsgTypeAlarm:
			if env.Header.MsgCode == CodeAlarmSubscribe {
				s.subscribes.Add(1)
				if s.silentSubMode.Load() {
					// Real TR38Y22 / TR38Y51 comm_server accepts CMD_ALARM_SUBSCRIBE
					// without emitting a reply frame.
					continue
				}
				body = `<ALARM_SUBSCRIBE Result="0"/>`
			}
		case MsgTypeControl:
			switch env.Header.MsgCode {
			case CodeCtrlSerialNumber:
				body = `<SerialInfo SerialNumber="0C02AFE9E70D3AD4"/>`
			case CodeCtrlForceIFrame:
				body = `<RESPONSE_PARAM Result="0"/>`
			case CodeCtrlVersionInfo:
				body = `<VersionInfo DeviceIdentify="TR38Y22-ONVIF-P2P" FileSystemVersion="V1.0.1.203"/>`
			default:
				flag = -1
			}
		case MsgTypePTZ:
			body = `<PTZ Result="0"/>`
		case MsgTypeConfigGet:
			switch env.Header.MsgCode {
			case CodeGetHumanFormDetect:
				body = `<SmartConfig><HumanFormDetection Enable="1" DetectionSens="30"/></SmartConfig>`
			default:
				flag = -1
			}
		default:
			flag = -1
		}

		// Interleave an unsolicited heartbeat right before every RPC reply to
		// verify the dedicated reader loop strips it without disturbing RPCs.
		s.writeMu.Lock()
		_ = WriteFrame(conn, BuildEnvelope(MsgTypeHeartbeat, "0", 0, 0, sid, `<HEARTBEAT/>`))
		err = WriteFrame(conn, BuildEnvelope(env.Header.MsgType, env.Header.MsgCode, env.ChannelInt(), flag, sid, body))
		s.writeMu.Unlock()
		if err != nil {
			return
		}
	}
}

func TestSharedMuxConcurrentAlarmsAndRPCsSingleSocket(t *testing.T) {
	srv := newMockMuxServer(t)
	host, port := srv.hostPort()

	pool := NewSharedPool()
	pool.HeartbeatInterval = 35 * time.Millisecond
	defer pool.Close()

	subCtx, subCancel := context.WithCancel(context.Background())
	defer subCancel()

	var (
		evMu   sync.Mutex
		events []AlarmEvent
	)
	subErrCh := make(chan error, 1)
	go func() {
		subErrCh <- pool.SubscribeAlarms(subCtx, host, port, sampleUser, sampleCred, nil, func(ev AlarmEvent) {
			evMu.Lock()
			events = append(events, ev)
			evMu.Unlock()
		})
	}()

	// Wait until alarm subscriber is connected and CMD_ALARM_SUBSCRIBE succeeded.
	deadline := time.Now().Add(3 * time.Second)
	for srv.subscribes.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if srv.subscribes.Load() != 1 {
		t.Fatalf("expected 1 CMD_ALARM_SUBSCRIBE, got %d", srv.subscribes.Load())
	}

	// Run 6 concurrent RPC clients (config + PTZ + ForceIFrame) while server
	// pushes interleaved start + clear alarm frames over the EXACT SAME socket!
	var wg sync.WaitGroup
	rpcErrCh := make(chan error, 24)

	// Push 10 live alarm edges asynchronously (alternating start & clear).
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 10; i++ {
			if i%2 == 0 {
				_ = srv.pushAlarm("14", "1", "motion detect")
			} else {
				_ = srv.pushAlarm("14", "0", "motion detect")
			}
			time.Sleep(5 * time.Millisecond)
		}
		_ = srv.pushAlarm("40", "1", "HumanFormAlarmOn")
		_ = srv.pushAlarm("40", "0", "HumanFormAlarmOff")
	}()

	for w := 0; w < 6; w++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			cli := pool.NewClient(host, port, sampleUser, sampleCred, 3*time.Second)
			defer cli.Close()
			ctx := context.Background()
			if _, err := cli.GetSerialNumber(ctx); err != nil {
				rpcErrCh <- fmt.Errorf("worker %d serial: %w", idx, err)
				return
			}
			if _, err := cli.GetHumanFormDetection(ctx); err != nil {
				rpcErrCh <- fmt.Errorf("worker %d humanForm: %w", idx, err)
				return
			}
			if err := cli.PTZMove(ctx, "up", 4, 4); err != nil {
				rpcErrCh <- fmt.Errorf("worker %d ptz: %w", idx, err)
				return
			}
			if err := cli.ForceIFrame(ctx, 0, 0); err != nil {
				rpcErrCh <- fmt.Errorf("worker %d forceIFrame: %w", idx, err)
				return
			}
		}(w)
	}

	wg.Wait()
	close(rpcErrCh)
	for err := range rpcErrCh {
		t.Fatalf("concurrent RPC over shared mux failed: %v", err)
	}

	// Verify STRICTLY ONE TCP connection was ever opened!
	if got := srv.totalConns.Load(); got != 1 {
		t.Fatalf("expected strictly 1 shared TCP :8091 connection, got %d", got)
	}
	if got := pool.ActiveConns(); got != 1 {
		t.Fatalf("expected 1 active pooled conn while subscriber attached, got %d", got)
	}

	// Wait for all 12 pushed alarms and at least 1 periodic heartbeat.
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		evMu.Lock()
		n := len(events)
		evMu.Unlock()
		if n >= 12 && srv.heartbeats.Load() >= 1 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	evMu.Lock()
	gotEvents := append([]AlarmEvent(nil), events...)
	evMu.Unlock()
	if len(gotEvents) != 12 {
		t.Fatalf("received %d alarm events, want 12", len(gotEvents))
	}
	startCount, endCount := 0, 0
	for _, ev := range gotEvents {
		if ev.IsActive() && ev.State == "start" {
			startCount++
		} else if !ev.IsActive() && ev.State == "end" {
			endCount++
		} else {
			t.Errorf("inconsistent IsActive/State on %+v", ev)
		}
	}
	if startCount != 6 || endCount != 6 {
		t.Errorf("start=%d end=%d, want 6/6", startCount, endCount)
	}
	if srv.heartbeats.Load() < 1 {
		t.Errorf("expected periodic AUXPTZ_HEARTBEAT_MESSAGE keepalives, got 0")
	}

	// Cancel subscriber -> zero subscribers & zero RPC refs -> socket MUST close immediately!
	subCancel()
	if err := <-subErrCh; err != context.Canceled {
		t.Fatalf("SubscribeAlarms exit err = %v, want context.Canceled", err)
	}
	deadline = time.Now().Add(2 * time.Second)
	for (pool.ActiveConns() > 0 || srv.activeConns.Load() > 0) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if pool.ActiveConns() != 0 || pool.ActiveSubscribers() != 0 || srv.activeConns.Load() != 0 {
		t.Fatalf("expected clean idle teardown (poolConns=%d subs=%d srvActive=%d)",
			pool.ActiveConns(), pool.ActiveSubscribers(), srv.activeConns.Load())
	}
}

func TestSharedMuxSlowSubscriberDoesNotBlockRPCsAndDropWakesSub(t *testing.T) {
	srv := newMockMuxServer(t)
	host, port := srv.hostPort()

	pool := NewSharedPool()
	defer pool.Close()

	blockEmit := make(chan struct{})
	emitStarted := make(chan struct{}, 1)
	subCtx, subCancel := context.WithCancel(context.Background())
	defer subCancel()

	subErrCh := make(chan error, 1)
	go func() {
		subErrCh <- pool.SubscribeAlarms(subCtx, host, port, sampleUser, sampleCred, nil, func(ev AlarmEvent) {
			select {
			case emitStarted <- struct{}{}:
			default:
			}
			<-blockEmit
		})
	}()

	deadline := time.Now().Add(2 * time.Second)
	for srv.subscribes.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}

	// Flood more alarms than alarmSubBufferSize while subscriber callback is blocked.
	for i := 0; i < alarmSubBufferSize+20; i++ {
		_ = srv.pushAlarm("14", "1", "motion detect")
	}
	<-emitStarted

	// Concurrent RPC MUST still complete rapidly despite blocked alarm callback!
	cli := pool.NewClient(host, port, sampleUser, sampleCred, 2*time.Second)
	defer cli.Close()
	sn, err := cli.GetSerialNumber(context.Background())
	if err != nil || sn != "0C02AFE9E70D3AD4" {
		t.Fatalf("RPC blocked by slow subscriber: sn=%q err=%v", sn, err)
	}
	if srv.totalConns.Load() != 1 {
		t.Fatalf("expected 1 shared socket, got %d", srv.totalConns.Load())
	}

	// Unblock subscriber, then simulate camera dropping TCP connection -> subscriber exits with error.
	close(blockEmit)
	srv.dropCurrentConn()

	select {
	case err := <-subErrCh:
		if err == nil {
			t.Fatalf("expected error from SubscribeAlarms after socket drop")
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("SubscribeAlarms did not wake after socket drop")
	}

	// Subsequent RPC auto-reconnects cleanly on a fresh socket!
	if sn2, err := cli.GetSerialNumber(context.Background()); err != nil || sn2 != "0C02AFE9E70D3AD4" {
		t.Fatalf("auto-reconnect RPC after socket drop failed: sn=%q err=%v", sn2, err)
	}
	if srv.totalConns.Load() != 2 {
		t.Fatalf("expected 2 total conns after drop+reconnect, got %d", srv.totalConns.Load())
	}
}

// TestSharedMuxSilentAlarmSubscribe mirrors real Seetong TR38Y22 & TR38Y51
// comm_server firmware, which silently accepts CMD_ALARM_SUBSCRIBE without
// sending any reply envelope. Verifies SubscribeAlarms marks ready cleanly
// after subscribeAckGrace without failing the shared :8091 socket or stalling
// concurrent config RPCs.
func TestSharedMuxSilentAlarmSubscribe(t *testing.T) {
	origGrace := subscribeAckGrace
	subscribeAckGrace = 40 * time.Millisecond
	t.Cleanup(func() { subscribeAckGrace = origGrace })

	srv := newMockMuxServer(t)
	srv.silentSubMode.Store(true)
	host, port := srv.hostPort()

	pool := NewSharedPool()
	pool.HeartbeatInterval = 50 * time.Millisecond
	defer pool.Close()

	readyCh := make(chan struct{}, 1)
	evCh := make(chan AlarmEvent, 4)

	subCtx, subCancel := context.WithCancel(context.Background())
	defer subCancel()
	subCtx = WithAlarmReady(subCtx, func() {
		select {
		case readyCh <- struct{}{}:
		default:
		}
	})

	subErrCh := make(chan error, 1)
	go func() {
		subErrCh <- pool.SubscribeAlarms(subCtx, host, port, sampleUser, sampleCred, nil, func(ev AlarmEvent) {
			evCh <- ev
		})
	}()

	select {
	case <-readyCh:
	case err := <-subErrCh:
		t.Fatalf("SubscribeAlarms exited unexpectedly on silent firmware: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for silent CMD_ALARM_SUBSCRIBE readiness")
	}

	// Concurrent config RPC MUST succeed immediately on the SAME shared socket!
	cli := pool.NewClient(host, port, sampleUser, sampleCred, 2*time.Second)
	defer cli.Close()
	hf, err := cli.GetHumanFormDetection(context.Background())
	if err != nil || !hf.Enable {
		t.Fatalf("concurrent GetHumanFormDetection failed while silent mux active: hf=%+v err=%v", hf, err)
	}
	if srv.totalConns.Load() != 1 {
		t.Fatalf("expected 1 shared socket on silent subscribe + concurrent RPC, got %d", srv.totalConns.Load())
	}

	// Live alarm pushed on the silent-subscribed socket must arrive cleanly!
	if err := srv.pushAlarm("40", "1", "HumanFormAlarmOn"); err != nil {
		t.Fatalf("pushAlarm: %v", err)
	}
	select {
	case ev := <-evCh:
		if !ev.IsHumanForm() || ev.State != "start" {
			t.Fatalf("unexpected alarm event: %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for live alarm on silent-subscribed mux")
	}

	subCancel()
	<-subErrCh
}
