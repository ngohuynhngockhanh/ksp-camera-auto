package seetong

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/proxy"
)

const (
	// defaultMuxHeartbeatInterval is the periodic AUXPTZ_HEARTBEAT_MESSAGE
	// keepalive cadence sent while one or more alarm subscribers are attached.
	defaultMuxHeartbeatInterval = 20 * time.Second

	// alarmSubBufferSize bounds per-subscriber buffered alarms so a slow
	// consumer can never block the shared :8091 reader loop or stall RPCs.
	alarmSubBufferSize = 64
)

// subscribeAckGrace is how long ensureAlarmSubscribed waits for an optional
// ALARM_MESSAGE / CMD_ALARM_SUBSCRIBE reply before treating silent TCP ACK as
// subscribed. Real Seetong TR38Y22 & TR38Y51 comm_server firmware accepts
// CMD_ALARM_SUBSCRIBE without emitting a reply envelope (verified via live
// :8091 wire trace), while older/mock peers may reply immediately.
var subscribeAckGrace = 350 * time.Millisecond

type alarmReadyKey struct{}

// WithAlarmReady attaches an optional callback invoked by SubscribeAlarms once
// TCP :8091 login and CMD_ALARM_SUBSCRIBE have succeeded (never before).
func WithAlarmReady(ctx context.Context, fn func()) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if fn == nil {
		return ctx
	}
	return context.WithValue(ctx, alarmReadyKey{}, fn)
}

func fireAlarmReady(ctx context.Context) {
	if ctx == nil {
		return
	}
	if fn, ok := ctx.Value(alarmReadyKey{}).(func()); ok && fn != nil {
		fn()
	}
}

type muxKey struct {
	host      string
	port      int
	credHash  [32]byte
	proxyHash [32]byte
}

func makeMuxKey(host string, port int, user, pass string, proxyHash [32]byte) muxKey {
	if port <= 0 {
		port = DefaultPort
	}
	h := sha256.Sum256([]byte(user + "\x00" + pass))
	return muxKey{
		host:      strings.TrimSpace(host),
		port:      port,
		credHash:  h,
		proxyHash: proxyHash,
	}
}

func resolveMuxProxyHash(ctx context.Context, host string) [32]byte {
	if ctx == nil {
		return [32]byte{}
	}
	if pURL, useProxy, err := proxy.EffectiveProxyForContext(ctx, host); useProxy && err == nil {
		return proxy.KeyHash(pURL)
	}
	return [32]byte{}
}

type muxSlot struct {
	dialMu sync.Mutex
	cur    *muxConn
}

func (s *muxSlot) retireIfCurrent(mc *muxConn) {
	s.dialMu.Lock()
	if s.cur == mc {
		s.cur = nil
	}
	s.dialMu.Unlock()
}

type muxReply struct {
	env    *Envelope
	alarms []AlarmReport
	err    error
}

type pendingRPC struct {
	wantType string
	wantCode string
	ch       chan muxReply
	alarms   []AlarmReport
}

type alarmSub struct {
	id uint64
	ch chan AlarmEvent
}

// muxConn owns one authenticated TCP 8091 session shared between any number of
// long-lived alarm subscribers and serialized config/PTZ/ForceIFrame RPCs.
//
// Strict lock ordering (never invert):
//
//	pool.mu -> (none)
//	slot.dialMu -> mc.mu
//	mc.rpcMu -> mc.mu / mc.writeMu
//	mc.mu (leaf)
//	mc.writeMu (leaf)
type muxConn struct {
	slot       *muxSlot
	conn       net.Conn
	sessionID  string
	userGroup  string
	kaInterval time.Duration

	rpcMu   sync.Mutex
	writeMu sync.Mutex

	mu         sync.Mutex
	rpcRefs    int
	subs       map[uint64]*alarmSub
	nextSubID  uint64
	pending    *pendingRPC
	subscribed bool
	retired    bool
	closed     bool
	deadErr    error

	kaRunning bool
	kaStop    chan struct{}
	kaDone    chan struct{}

	deadOnce   sync.Once
	deadCh     chan struct{}
	readerDone chan struct{}
}

func newMuxConn(slot *muxSlot, conn net.Conn, sessionID, userGroup string, kaInterval time.Duration) *muxConn {
	if kaInterval <= 0 {
		kaInterval = defaultMuxHeartbeatInterval
	}
	mc := &muxConn{
		slot:       slot,
		conn:       conn,
		sessionID:  sessionID,
		userGroup:  userGroup,
		kaInterval: kaInterval,
		subs:       make(map[uint64]*alarmSub),
		deadCh:     make(chan struct{}),
		readerDone: make(chan struct{}),
	}
	go mc.readLoop()
	return mc
}

func (mc *muxConn) isDead() bool {
	mc.mu.Lock()
	defer mc.mu.Unlock()
	return mc.closed || mc.retired || mc.deadErr != nil
}

func (mc *muxConn) getDeadErr() error {
	mc.mu.Lock()
	defer mc.mu.Unlock()
	return mc.deadErr
}

// retainRPC increments the active RPC lease count if mc is still alive.
// Caller must hold slot.dialMu.
func (mc *muxConn) retainRPC() bool {
	mc.mu.Lock()
	defer mc.mu.Unlock()
	if mc.closed || mc.retired || mc.deadErr != nil {
		return false
	}
	mc.rpcRefs++
	return true
}

// addSub attaches an alarm subscriber and starts periodic keepalives if mc is
// still alive. Caller must hold slot.dialMu.
func (mc *muxConn) addSub() (*alarmSub, bool) {
	mc.mu.Lock()
	defer mc.mu.Unlock()
	if mc.closed || mc.retired || mc.deadErr != nil {
		return nil, false
	}
	mc.nextSubID++
	sub := &alarmSub{
		id: mc.nextSubID,
		ch: make(chan AlarmEvent, alarmSubBufferSize),
	}
	mc.subs[sub.id] = sub
	if !mc.kaRunning {
		mc.startKeepaliveLocked()
	}
	return sub, true
}

func (mc *muxConn) startKeepaliveLocked() {
	interval := mc.kaInterval
	if interval <= 0 {
		interval = defaultMuxHeartbeatInterval
	}
	mc.kaStop = make(chan struct{})
	mc.kaDone = make(chan struct{})
	mc.kaRunning = true
	stopCh := mc.kaStop
	doneCh := mc.kaDone
	go mc.keepaliveLoop(interval, stopCh, doneCh)
}

func (mc *muxConn) keepaliveLoop(interval time.Duration, stopCh <-chan struct{}, doneCh chan<- struct{}) {
	defer close(doneCh)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	hbFrame := BuildEnvelope(MsgTypeHeartbeat, "0", 0, 0, mc.sessionID, `<HEARTBEAT/>`)
	for {
		select {
		case <-stopCh:
			return
		case <-mc.deadCh:
			return
		case <-ticker.C:
			if mc.isDead() {
				return
			}
			mc.writeMu.Lock()
			if mc.isDead() {
				mc.writeMu.Unlock()
				return
			}
			_ = mc.conn.SetWriteDeadline(time.Now().Add(3 * time.Second))
			err := WriteFrame(mc.conn, hbFrame)
			_ = mc.conn.SetWriteDeadline(time.Time{})
			mc.writeMu.Unlock()
			if err != nil {
				mc.fail(err)
				return
			}
		}
	}
}

func (mc *muxConn) readLoop() {
	defer close(mc.readerDone)

	for {
		raw, err := ReadFrame(mc.conn)
		if err != nil {
			mc.markDead(err)
			return
		}
		env, err := DecodeEnvelope(raw)
		if err != nil {
			mc.markDead(err)
			return
		}

		// 1. Unsolicited alarm push -> dispatch non-blockingly to all alarm
		// subscribers AND attach to any in-flight RPC so legacy SetAlarmHandler
		// callers observe alarms deterministically before RoundTrip returns.
		if isUnsolicitedAlarm(env) {
			rep, perr := parseAlarmFromEnvelope(env)
			if perr != nil || rep == nil {
				continue
			}
			mc.mu.Lock()
			if mc.pending != nil {
				mc.pending.alarms = append(mc.pending.alarms, *rep)
			}
			subs := make([]*alarmSub, 0, len(mc.subs))
			for _, sub := range mc.subs {
				subs = append(subs, sub)
			}
			mc.mu.Unlock()

			for _, sub := range subs {
				pushAlarmNonBlocking(sub.ch, *rep)
			}
			continue
		}

		// 2. Unsolicited heartbeat push -> drop cleanly.
		if strings.EqualFold(env.Header.MsgType, MsgTypeHeartbeat) {
			continue
		}

		// 3. RPC reply -> route to the serialized in-flight pending RPC.
		mc.mu.Lock()
		p := mc.pending
		var matched *pendingRPC
		if p != nil {
			typeMatch := p.wantType == "" || strings.EqualFold(env.Header.MsgType, p.wantType)
			codeMatch := p.wantCode == "" || strings.EqualFold(env.Header.MsgCode, p.wantCode)
			if typeMatch && codeMatch {
				matched = p
				mc.pending = nil
			}
		}
		mc.mu.Unlock()

		if matched != nil {
			matched.ch <- muxReply{
				env:    env,
				alarms: matched.alarms,
			}
		}
	}
}

func pushAlarmNonBlocking(ch chan AlarmEvent, ev AlarmEvent) {
	select {
	case ch <- ev:
		return
	default:
	}
	// Buffer full: drop oldest event so live alarms stay fresh without ever
	// blocking the shared :8091 reader loop.
	select {
	case <-ch:
	default:
	}
	select {
	case ch <- ev:
	default:
	}
}

// markDead transitions mc to dead after a fatal read/parse error, wakes any
// pending RPC, signals subscribers via deadCh, and detaches mc from slot.cur.
func (mc *muxConn) markDead(err error) {
	if err == nil {
		err = io.EOF
	}
	mc.mu.Lock()
	if mc.deadErr == nil {
		mc.deadErr = err
	}
	mc.retired = true
	p := mc.pending
	mc.pending = nil
	deadErr := mc.deadErr
	mc.mu.Unlock()

	mc.deadOnce.Do(func() {
		close(mc.deadCh)
	})
	if p != nil {
		p.ch <- muxReply{alarms: p.alarms, err: deadErr}
	}
	mc.slot.retireIfCurrent(mc)
	_ = mc.conn.Close()
}

// fail closes the socket to unblock readLoop and marks mc dead with err.
func (mc *muxConn) fail(err error) {
	mc.markDead(err)
}

func (mc *muxConn) retire() {
	mc.slot.retireIfCurrent(mc)
	mc.mu.Lock()
	mc.retired = true
	mc.mu.Unlock()
}

// releaseRPC decrements active RPC leases and closes the underlying TCP socket
// immediately once both rpcRefs and alarm subscribers reach zero.
func (mc *muxConn) releaseRPC() {
	var needClose bool
	var kaStop, kaDone chan struct{}

	mc.slot.dialMu.Lock()
	mc.mu.Lock()
	if mc.rpcRefs > 0 {
		mc.rpcRefs--
	}
	if mc.rpcRefs == 0 && len(mc.subs) == 0 && !mc.closed {
		mc.closed = true
		mc.retired = true
		needClose = true
		if mc.slot.cur == mc {
			mc.slot.cur = nil
		}
		if mc.kaRunning {
			mc.kaRunning = false
			kaStop = mc.kaStop
			kaDone = mc.kaDone
		}
	}
	mc.mu.Unlock()
	mc.slot.dialMu.Unlock()

	if !needClose {
		return
	}
	mc.shutdownResources(kaStop, kaDone)
}

// removeSub detaches one alarm subscriber; stops keepalive when the last
// subscriber leaves and closes the TCP socket immediately if zero RPC leases
// remain as well.
func (mc *muxConn) removeSub(id uint64) {
	var needClose bool
	var kaStop, kaDone chan struct{}

	mc.slot.dialMu.Lock()
	mc.mu.Lock()
	delete(mc.subs, id)
	if len(mc.subs) == 0 && mc.kaRunning {
		mc.kaRunning = false
		kaStop = mc.kaStop
		kaDone = mc.kaDone
	}
	if mc.rpcRefs == 0 && len(mc.subs) == 0 && !mc.closed {
		mc.closed = true
		mc.retired = true
		needClose = true
		if mc.slot.cur == mc {
			mc.slot.cur = nil
		}
	}
	mc.mu.Unlock()
	mc.slot.dialMu.Unlock()

	if kaStop != nil {
		close(kaStop)
	}
	if needClose {
		mc.shutdownResources(nil, kaDone)
		return
	}
	if kaDone != nil {
		<-kaDone
	}
}

func (mc *muxConn) shutdownResources(kaStop, kaDone chan struct{}) {
	if kaStop != nil {
		close(kaStop)
	}
	mc.deadOnce.Do(func() {
		close(mc.deadCh)
	})
	_ = mc.conn.Close()
	if kaDone != nil {
		<-kaDone
	}
	<-mc.readerDone
}

// roundTrip executes one serialized request/response exchange on mc.
func (mc *muxConn) roundTrip(ctx context.Context, timeout time.Duration, msgType, msgCode string, channel int, bodyXML string) (*Envelope, []AlarmReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if timeout <= 0 {
		timeout = DefaultTimeout
	}

	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}

	mc.rpcMu.Lock()
	defer mc.rpcMu.Unlock()

	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}

	mc.mu.Lock()
	if mc.closed || mc.deadErr != nil {
		err := mc.deadErr
		if err == nil {
			err = io.EOF
		}
		mc.mu.Unlock()
		return nil, nil, err
	}
	p := &pendingRPC{
		wantType: msgType,
		wantCode: msgCode,
		ch:       make(chan muxReply, 1),
	}
	mc.pending = p
	mc.mu.Unlock()

	waitDur := timeout
	if dl, ok := ctx.Deadline(); ok {
		if rem := time.Until(dl); rem < waitDur {
			waitDur = rem
		}
	}
	if waitDur <= 0 {
		mc.clearPending(p)
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		return nil, nil, context.DeadlineExceeded
	}

	req := BuildEnvelope(msgType, msgCode, channel, 0, mc.sessionID, bodyXML)
	mc.writeMu.Lock()
	_ = mc.conn.SetWriteDeadline(time.Now().Add(waitDur))
	writeErr := WriteFrame(mc.conn, req)
	_ = mc.conn.SetWriteDeadline(time.Time{})
	mc.writeMu.Unlock()

	if writeErr != nil {
		alarms := mc.clearPending(p)
		mc.fail(writeErr)
		if ctx.Err() != nil {
			return nil, alarms, ctx.Err()
		}
		return nil, alarms, writeErr
	}

	timer := time.NewTimer(waitDur)
	defer timer.Stop()

	select {
	case rep := <-p.ch:
		return rep.env, rep.alarms, rep.err
	case <-ctx.Done():
		alarms := mc.clearPending(p)
		mc.fail(ctx.Err())
		return nil, alarms, ctx.Err()
	case <-timer.C:
		alarms := mc.clearPending(p)
		mc.fail(context.DeadlineExceeded)
		return nil, alarms, context.DeadlineExceeded
	}
}

func (mc *muxConn) clearPending(p *pendingRPC) []AlarmReport {
	mc.mu.Lock()
	defer mc.mu.Unlock()
	if mc.pending == p {
		mc.pending = nil
	}
	return p.alarms
}

// ensureAlarmSubscribed sends ALARM_MESSAGE / CMD_ALARM_SUBSCRIBE once per
// authenticated muxConn session.
//
// Live wire verification on Seetong TR38Y22 & TR38Y51 shows that comm_server
// accepts CMD_ALARM_SUBSCRIBE silently without sending a reply frame (whereas
// some firmwares and mocks return <ALARM_SUBSCRIBE Result="0"/>). Therefore we
// wait briefly (subscribeAckGrace) for an optional reply: an immediate reply
// with flag < 0 is surfaced as ProtocolError, while silence on a live socket
// cleanly marks the session subscribed WITHOUT failing the shared :8091 socket
// or holding rpcMu across DefaultTimeout.
func (mc *muxConn) ensureAlarmSubscribed(ctx context.Context, timeout time.Duration) ([]AlarmReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	mc.mu.Lock()
	if mc.subscribed {
		mc.mu.Unlock()
		return nil, nil
	}
	mc.mu.Unlock()

	mc.rpcMu.Lock()
	defer mc.rpcMu.Unlock()

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	mc.mu.Lock()
	if mc.subscribed {
		mc.mu.Unlock()
		return nil, nil
	}
	if mc.closed || mc.deadErr != nil {
		err := mc.deadErr
		if err == nil {
			err = io.EOF
		}
		mc.mu.Unlock()
		return nil, err
	}
	p := &pendingRPC{
		wantType: MsgTypeAlarm,
		wantCode: CodeAlarmSubscribe,
		ch:       make(chan muxReply, 1),
	}
	mc.pending = p
	mc.mu.Unlock()

	writeDur := timeout
	if writeDur <= 0 {
		writeDur = DefaultTimeout
	}
	if dl, ok := ctx.Deadline(); ok {
		if rem := time.Until(dl); rem < writeDur {
			writeDur = rem
		}
	}
	if writeDur <= 0 {
		alarms := mc.clearPending(p)
		if ctx.Err() != nil {
			return alarms, ctx.Err()
		}
		return alarms, context.DeadlineExceeded
	}

	req := BuildEnvelope(MsgTypeAlarm, CodeAlarmSubscribe, 0, 0, mc.sessionID, `<ALARM_SUBSCRIBE Enable="1"/>`)
	mc.writeMu.Lock()
	_ = mc.conn.SetWriteDeadline(time.Now().Add(writeDur))
	writeErr := WriteFrame(mc.conn, req)
	_ = mc.conn.SetWriteDeadline(time.Time{})
	mc.writeMu.Unlock()

	if writeErr != nil {
		alarms := mc.clearPending(p)
		mc.fail(writeErr)
		if ctx.Err() != nil {
			return alarms, ctx.Err()
		}
		return alarms, writeErr
	}

	ackWait := subscribeAckGrace
	if ackWait <= 0 {
		ackWait = 350 * time.Millisecond
	}
	if writeDur < ackWait {
		ackWait = writeDur
	}

	timer := time.NewTimer(ackWait)
	defer timer.Stop()

	select {
	case rep := <-p.ch:
		if rep.err != nil {
			return rep.alarms, rep.err
		}
		if flag := rep.env.FlagInt(); flag < 0 {
			return rep.alarms, &ProtocolError{
				MsgType: MsgTypeAlarm,
				MsgCode: CodeAlarmSubscribe,
				MsgFlag: flag,
				Detail:  strings.TrimSpace(string(sanitizeXMLBytes(rep.env.Body.InnerXML))),
			}
		}
		mc.mu.Lock()
		mc.subscribed = true
		mc.mu.Unlock()
		return rep.alarms, nil

	case <-mc.deadCh:
		alarms := mc.clearPending(p)
		err := mc.getDeadErr()
		if err == nil {
			err = io.EOF
		}
		return alarms, err

	case <-ctx.Done():
		alarms := mc.clearPending(p)
		return alarms, ctx.Err()

	case <-timer.C:
		alarms := mc.clearPending(p)
		if mc.isDead() {
			err := mc.getDeadErr()
			if err == nil {
				err = io.EOF
			}
			return alarms, err
		}
		mc.mu.Lock()
		mc.subscribed = true
		mc.mu.Unlock()
		return alarms, nil
	}
}

// SharedPool manages one shared persistent TCP 8091 session per unique
// (host, port, credentials, proxy) target so long-lived alarm subscriptions
// and short-lived config/PTZ/ForceIFrame RPCs never collide on Seetong's
// single-session comm_server.
type SharedPool struct {
	// HeartbeatInterval controls how often AUXPTZ_HEARTBEAT_MESSAGE keepalives
	// are transmitted while at least one alarm subscriber is attached.
	// Defaults to 20s when <= 0.
	HeartbeatInterval time.Duration

	mu     sync.Mutex
	slots  map[muxKey]*muxSlot
	closed bool
}

// NewSharedPool creates an isolated shared single-session TCP 8091 pool.
func NewSharedPool() *SharedPool {
	return &SharedPool{
		HeartbeatInterval: defaultMuxHeartbeatInterval,
		slots:             make(map[muxKey]*muxSlot),
	}
}

var (
	defaultPoolOnce sync.Once
	defaultPoolInst *SharedPool
)

// DefaultSharedPool returns the process-wide shared TCP 8091 mux pool used
// automatically by seetong.New / camera.Open / ForceIFrame and
// SubscribeAlarmsShared.
func DefaultSharedPool() *SharedPool {
	defaultPoolOnce.Do(func() {
		defaultPoolInst = NewSharedPool()
	})
	return defaultPoolInst
}

// NewClient constructs a lazy Client bound to this SharedPool.
func (p *SharedPool) NewClient(host string, port int, username, password string, timeout time.Duration) *Client {
	c := New(host, port, username, password, timeout)
	c.pool = p
	return c
}

func (p *SharedPool) getSlot(key muxKey) (*muxSlot, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil, false
	}
	if p.slots == nil {
		p.slots = make(map[muxKey]*muxSlot)
	}
	sl, ok := p.slots[key]
	if !ok {
		sl = &muxSlot{}
		p.slots[key] = sl
	}
	return sl, true
}

func (p *SharedPool) heartbeatInterval() time.Duration {
	if p.HeartbeatInterval > 0 {
		return p.HeartbeatInterval
	}
	return defaultMuxHeartbeatInterval
}

// acquireRPC acquires an RPC lease on the shared :8091 session for the target,
// dialing and authenticating if no active session exists.
func (p *SharedPool) acquireRPC(
	ctx context.Context,
	host string,
	port int,
	user, pass string,
	timeout time.Duration,
	dialer func(ctx context.Context, network, addr string) (net.Conn, error),
	forceFresh bool,
) (*muxConn, []AlarmReport, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if port <= 0 {
		port = DefaultPort
	}
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	host = strings.TrimSpace(host)
	if host == "" {
		return nil, nil, false, fmt.Errorf("seetong: empty host")
	}

	key := makeMuxKey(host, port, user, pass, resolveMuxProxyHash(ctx, host))
	slot, ok := p.getSlot(key)
	if !ok {
		return nil, nil, false, fmt.Errorf("seetong: shared pool closed")
	}

	slot.dialMu.Lock()
	defer slot.dialMu.Unlock()

	if forceFresh && slot.cur != nil {
		// Only retire an existing session on explicit Login() when no alarm
		// subscribers depend on it; otherwise reuse the healthy shared socket.
		slot.cur.mu.Lock()
		hasSubs := len(slot.cur.subs) > 0
		if !hasSubs {
			slot.cur.retired = true
		}
		slot.cur.mu.Unlock()
		if !hasSubs {
			slot.cur = nil
		}
	}

	if slot.cur != nil && slot.cur.retainRPC() {
		return slot.cur, nil, true, nil
	}

	conn, sid, grp, preAlarms, err := dialAndAuthSeetong(ctx, host, port, user, pass, timeout, dialer)
	if err != nil {
		return nil, preAlarms, false, err
	}
	mc := newMuxConn(slot, conn, sid, grp, p.heartbeatInterval())
	mc.retainRPC()
	slot.cur = mc
	return mc, preAlarms, false, nil
}

// SubscribeAlarms attaches an alarm listener to this pool's shared single-session
// TCP 8091 connection for (host, port, user, pass), sends CMD_ALARM_SUBSCRIBE,
// keeps the session alive with periodic AUXPTZ_HEARTBEAT_MESSAGE frames, and
// streams parsed AlarmEvent notifications to emit until ctx is cancelled or the
// connection fails.
func (p *SharedPool) SubscribeAlarms(
	ctx context.Context,
	host string,
	port int,
	user, pass string,
	dialer func(ctx context.Context, network, addr string) (net.Conn, error),
	emit func(AlarmEvent),
) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if port <= 0 {
		port = DefaultPort
	}
	host = strings.TrimSpace(host)
	if host == "" {
		return fmt.Errorf("seetong: empty host")
	}

	key := makeMuxKey(host, port, user, pass, resolveMuxProxyHash(ctx, host))
	slot, ok := p.getSlot(key)
	if !ok {
		return fmt.Errorf("seetong: shared pool closed")
	}

	var (
		mc        *muxConn
		sub       *alarmSub
		preAlarms []AlarmReport
	)

	slot.dialMu.Lock()
	if slot.cur != nil {
		if s, retained := slot.cur.addSub(); retained {
			mc = slot.cur
			sub = s
		}
	}
	if mc == nil {
		conn, sid, grp, alarms, err := dialAndAuthSeetong(ctx, host, port, user, pass, DefaultTimeout, dialer)
		if err != nil {
			slot.dialMu.Unlock()
			return err
		}
		preAlarms = alarms
		mc = newMuxConn(slot, conn, sid, grp, p.heartbeatInterval())
		s, retained := mc.addSub()
		if !retained {
			slot.dialMu.Unlock()
			mc.fail(io.EOF)
			return io.EOF
		}
		sub = s
		slot.cur = mc
	}
	slot.dialMu.Unlock()

	defer mc.removeSub(sub.id)

	// Deliver any pre-auth alarms received during login.
	for _, a := range preAlarms {
		if emit != nil {
			emit(a)
		}
	}

	// Ensure CMD_ALARM_SUBSCRIBE is active on the shared session.
	if subAlarms, err := mc.ensureAlarmSubscribed(ctx, DefaultTimeout); err != nil {
		return err
	} else {
		for _, a := range subAlarms {
			if emit != nil {
				emit(a)
			}
		}
	}
	fireAlarmReady(ctx)

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case ev := <-sub.ch:
			if emit != nil {
				emit(ev)
			}
		case <-mc.deadCh:
			// Drain any buffered alarms already queued before socket drop.
			for {
				select {
				case ev := <-sub.ch:
					if emit != nil {
						emit(ev)
					}
				default:
					err := mc.getDeadErr()
					if err == nil {
						err = io.EOF
					}
					return err
				}
			}
		}
	}
}

// SubscribeAlarmsShared attaches an alarm listener to the process-wide shared
// single-session TCP 8091 pool (DefaultSharedPool) so EventBus alarm streaming
// shares the exact same TCP 8091 socket as camera.Open(), PTZ, AI config, and
// ForceIFrame RPCs without session collisions.
func SubscribeAlarmsShared(
	ctx context.Context,
	host string,
	port int,
	user, pass string,
	dialer func(ctx context.Context, network, addr string) (net.Conn, error),
	emit func(AlarmEvent),
) error {
	return DefaultSharedPool().SubscribeAlarms(ctx, host, port, user, pass, dialer, emit)
}

// ActiveConns returns the count of currently active pooled :8091 connections
// (useful for diagnostics and leak tests).
func (p *SharedPool) ActiveConns() int {
	p.mu.Lock()
	slots := make([]*muxSlot, 0, len(p.slots))
	for _, sl := range p.slots {
		slots = append(slots, sl)
	}
	p.mu.Unlock()

	count := 0
	for _, sl := range slots {
		sl.dialMu.Lock()
		if sl.cur != nil && !sl.cur.isDead() {
			count++
		}
		sl.dialMu.Unlock()
	}
	return count
}

// ActiveSubscribers returns the total number of active alarm subscribers across
// all slots in this pool.
func (p *SharedPool) ActiveSubscribers() int {
	p.mu.Lock()
	slots := make([]*muxSlot, 0, len(p.slots))
	for _, sl := range p.slots {
		slots = append(slots, sl)
	}
	p.mu.Unlock()

	total := 0
	for _, sl := range slots {
		sl.dialMu.Lock()
		mc := sl.cur
		if mc != nil {
			mc.mu.Lock()
			total += len(mc.subs)
			mc.mu.Unlock()
		}
		sl.dialMu.Unlock()
	}
	return total
}

// Close marks the pool closed and retires all cached slot references. Any
// active leases/subscribers close their sockets on release.
func (p *SharedPool) Close() {
	p.mu.Lock()
	p.closed = true
	slots := make([]*muxSlot, 0, len(p.slots))
	for _, sl := range p.slots {
		slots = append(slots, sl)
	}
	p.slots = nil
	p.mu.Unlock()

	for _, sl := range slots {
		sl.dialMu.Lock()
		mc := sl.cur
		sl.cur = nil
		sl.dialMu.Unlock()
		if mc != nil {
			mc.fail(net.ErrClosed)
		}
	}
}

// dialAndAuthSeetong dials TCP 8091 and performs the synchronous
// USER_AUTH_MESSAGE handshake before handing the authenticated socket to the
// mux reader loop.
func dialAndAuthSeetong(
	ctx context.Context,
	host string,
	port int,
	user, pass string,
	timeout time.Duration,
	dialer func(ctx context.Context, network, addr string) (net.Conn, error),
) (net.Conn, string, string, []AlarmReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	addr := net.JoinHostPort(host, strconv.Itoa(port))
	dialFn := dialer
	if dialFn == nil {
		dialFn = proxy.DialContextWithTimeoutFunc(timeout)
	}

	dialCtx := ctx
	var cancel context.CancelFunc
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		dialCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}

	conn, err := dialFn(dialCtx, "tcp", addr)
	if err != nil {
		return nil, "", "", nil, fmt.Errorf("seetong: dial %s: %w", addr, err)
	}
	if tc, ok := conn.(*net.TCPConn); ok {
		_ = tc.SetNoDelay(true)
	}

	deadline := time.Now().Add(timeout)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	_ = conn.SetDeadline(deadline)
	var hsDone atomic.Bool
	stopCancel := bindContextCancel(ctx, func() {
		if !hsDone.Load() {
			_ = conn.SetDeadline(time.Now())
		}
	})
	abort := func(cause error, alarms []AlarmReport) (net.Conn, string, string, []AlarmReport, error) {
		hsDone.Store(true)
		stopCancel()
		_ = conn.Close()
		return nil, "", "", alarms, cause
	}

	authBody := fmt.Sprintf(`<USER_AUTH_PARAM Username="%s" Password="%s" AuthMethod="1"/>`,
		EscapeXMLAttr(user), EscapeXMLAttr(pass))
	req := BuildEnvelope(MsgTypeUserAuth, CodeUserAuth, 0, 0, "", authBody)
	if err := WriteFrame(conn, req); err != nil {
		if ctx.Err() != nil {
			return abort(ctx.Err(), nil)
		}
		return abort(fmt.Errorf("seetong: login %s: %w", addr, err), nil)
	}

	var alarms []AlarmReport
	var env *Envelope
	for i := 0; i < maxUnsolicitedSkip; i++ {
		raw, rerr := ReadFrame(conn)
		if rerr != nil {
			if ctx.Err() != nil {
				return abort(ctx.Err(), alarms)
			}
			return abort(fmt.Errorf("seetong: login %s: %w", addr, rerr), alarms)
		}
		decEnv, derr := DecodeEnvelope(raw)
		if derr != nil {
			return abort(fmt.Errorf("seetong: login %s: %w", addr, derr), alarms)
		}
		if isUnsolicitedAlarm(decEnv) {
			if rep, perr := parseAlarmFromEnvelope(decEnv); perr == nil && rep != nil {
				alarms = append(alarms, *rep)
			}
			continue
		}
		if strings.EqualFold(decEnv.Header.MsgType, MsgTypeHeartbeat) {
			continue
		}
		if strings.EqualFold(decEnv.Header.MsgType, MsgTypeUserAuth) {
			env = decEnv
			break
		}
	}
	if env == nil {
		return abort(fmt.Errorf("seetong: login %s: exceeded %d unsolicited frames waiting for auth reply", addr, maxUnsolicitedSkip), alarms)
	}

	if env.FlagInt() < 0 {
		return abort(fmt.Errorf("%w: flag=%d", ErrAuthFailed, env.FlagInt()), alarms)
	}

	elems, parseErr := parseXMLFragment(env.Body.InnerXML)
	if parseErr != nil {
		return abort(fmt.Errorf("%w: malformed auth response: %v", ErrAuthFailed, parseErr), alarms)
	}
	respEl := findElem(elems, "USER_AUTH_RESPONSE")
	sessionID := ""
	group := ""
	if respEl != nil {
		sessionID = strings.TrimSpace(respEl.AttrOr("Sessionid", ""))
		group = strings.TrimSpace(respEl.AttrOr("Group", ""))
		if res := strings.ToLower(strings.TrimSpace(respEl.AttrOr("Result", ""))); res == "fail" || res == "failed" || res == "error" || res == "false" {
			return abort(fmt.Errorf("%w: result=%s", ErrAuthFailed, res), alarms)
		}
	}
	if sessionID == "" {
		sessionID = strings.TrimSpace(env.Header.SessionID)
	}
	if sessionID == "" || sessionID == "0" {
		return abort(fmt.Errorf("%w: empty session id", ErrAuthFailed), alarms)
	}

	hsDone.Store(true)
	stopCancel()
	if ctx.Err() != nil {
		_ = conn.Close()
		return nil, "", "", alarms, ctx.Err()
	}
	_ = conn.SetDeadline(time.Time{})

	return conn, sessionID, group, alarms, nil
}
