package dahua

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/proxy"
)

const kbvisionFallbackPort = 8888

// PooledSession wraps a RealPlaySession backed either by a shared NVR Path A
// control connection or by a standalone fallback session. Calling Close stops
// this channel's stream and releases the underlying shared control connection
// immediately once the last active channel closes.
type PooledSession struct {
	*RealPlaySession
	release   func()
	closeOnce sync.Once
}

// Close closes this channel's RealPlaySession and releases its reference to
// any shared NVR control connection.
func (p *PooledSession) Close() error {
	if p == nil {
		return nil
	}
	var err error
	p.closeOnce.Do(func() {
		if p.RealPlaySession != nil {
			err = p.RealPlaySession.Close()
		}
		if p.release != nil {
			p.release()
		}
	})
	return err
}

type poolKey struct {
	host      string
	port      int
	credHash  [32]byte
	proxyHash [32]byte
}

func makePoolKey(host string, port int, user, pass string, proxyHash ...[32]byte) poolKey {
	if port <= 0 {
		port = 37777
	}
	h := sha256.Sum256([]byte(user + "\x00" + pass))
	var ph [32]byte
	if len(proxyHash) > 0 {
		ph = proxyHash[0]
	}
	return poolKey{host: host, port: port, credHash: h, proxyHash: ph}
}

type poolSlot struct {
	dialMu    sync.Mutex
	cur       *pooledConn
	pathBOnly bool
}

type pooledConn struct {
	slot       *poolSlot
	client     *Client
	usedPort   int
	kaInterval time.Duration

	mu        sync.Mutex
	refs      int
	retired   bool
	closed    bool
	kaStop    chan struct{}
	kaDone    chan struct{}
	kaRunning bool
}

func (pc *pooledConn) retain() bool {
	pc.mu.Lock()
	defer pc.mu.Unlock()
	if pc.closed || pc.retired {
		return false
	}
	pc.refs++
	if pc.refs == 1 && !pc.kaRunning {
		pc.startKeepaliveLocked()
	}
	return true
}

func (pc *pooledConn) startKeepaliveLocked() {
	interval := pc.kaInterval
	if interval <= 0 {
		interval = realPlayCtrlKeepaliveDelay
	}
	pc.kaStop = make(chan struct{})
	pc.kaDone = make(chan struct{})
	pc.kaRunning = true
	stopCh := pc.kaStop
	doneCh := pc.kaDone
	client := pc.client

	go func() {
		defer close(doneCh)
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-stopCh:
				return
			case <-t.C:
				if err := client.PingControl(3 * time.Second); err != nil {
					return
				}
			}
		}
	}()
}

func (pc *pooledConn) retire() {
	pc.slot.dialMu.Lock()
	if pc.slot.cur == pc {
		pc.slot.cur = nil
	}
	pc.slot.dialMu.Unlock()

	pc.mu.Lock()
	pc.retired = true
	pc.mu.Unlock()
}

func (pc *pooledConn) release() {
	var needClose bool
	var kaStop, kaDone chan struct{}

	pc.slot.dialMu.Lock()
	pc.mu.Lock()
	if pc.refs > 0 {
		pc.refs--
	}
	if pc.refs == 0 && !pc.closed {
		pc.closed = true
		pc.retired = true
		needClose = true
		if pc.slot.cur == pc {
			pc.slot.cur = nil
		}
		if pc.kaRunning {
			pc.kaRunning = false
			kaStop = pc.kaStop
			kaDone = pc.kaDone
		}
	}
	pc.mu.Unlock()
	pc.slot.dialMu.Unlock()

	if !needClose {
		return
	}
	if kaStop != nil {
		close(kaStop)
	}
	// Close the underlying TCP connection immediately so any in-flight
	// PingControl unblocks without waiting for a timeout, then wait for
	// the keepalive goroutine to exit cleanly.
	_ = pc.client.Close()
	if kaDone != nil {
		<-kaDone
	}
}

// RealPlayPool shares a single authenticated DVRIP control connection per
// Dahua/KBVision NVR across concurrent Path A (0xf4 Passive Sub-Channel) live
// streams, avoiding simultaneous-login caps on multi-channel NVRs.
//
// When a device does not support Path A or rejects additional passive
// sub-channels on a shared session, Open transparently falls back to a
// standalone OpenRealPlay session (which also supports Path B 0x11 and KBVision
// port 8888 fallback).
type RealPlayPool struct {
	ControlKeepaliveInterval time.Duration
	RealPlayOptions          RealPlayOptions

	mu     sync.Mutex
	slots  map[poolKey]*poolSlot
	closed bool
}

// NewRealPlayPool creates a new shared DVRIP RealPlay control-connection pool.
func NewRealPlayPool() *RealPlayPool {
	return &RealPlayPool{
		ControlKeepaliveInterval: realPlayCtrlKeepaliveDelay,
		slots:                    make(map[poolKey]*poolSlot),
	}
}

func (p *RealPlayPool) getSlot(key poolKey) (*poolSlot, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil, false
	}
	if p.slots == nil {
		p.slots = make(map[poolKey]*poolSlot)
	}
	sl, ok := p.slots[key]
	if !ok {
		sl = &poolSlot{}
		p.slots[key] = sl
	}
	return sl, true
}

// Open opens a live DVRIP RealPlay session for (host, port, channel, stream),
// reusing a pooled Path A control connection when supported and falling back to
// standalone OpenRealPlay (including Path B 0x11 and KBVision port 8888) when
// needed. Returns the active session and the actual TCP port that connected.
func (p *RealPlayPool) Open(
	ctx context.Context,
	host string,
	port int,
	user, pass string,
	channel, stream int,
	dialOpts DialOptions,
) (*PooledSession, int, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if port <= 0 {
		port = 37777
	}

	proxyHash := dialOpts.ProxyKey
	if proxyHash == ([32]byte{}) {
		if pURL, useProxy, err := proxy.EffectiveProxyForContext(ctx, host); useProxy && err == nil {
			proxyHash = proxy.KeyHash(pURL)
		}
	}
	key := makePoolKey(host, port, user, pass, proxyHash)
	slot, ok := p.getSlot(key)
	if !ok {
		return nil, port, fmt.Errorf("dahua: realplay pool closed")
	}

	rpOpts := p.RealPlayOptions
	kaInterval := p.ControlKeepaliveInterval
	if kaInterval <= 0 {
		kaInterval = realPlayCtrlKeepaliveDelay
	}

	// Attempt Path A on a shared control connection (with 1 redial retry if an
	// existing shared control socket broke underneath us).
	var pathAErr error
	for attempt := 0; attempt < 2; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, port, err
		}

		slot.dialMu.Lock()
		if slot.pathBOnly {
			slot.dialMu.Unlock()
			break
		}
		pc := slot.cur
		reused := false
		if pc != nil && pc.retain() {
			reused = true
			slot.dialMu.Unlock()
		} else {
			cli, usedPort, dialErr := dialDahuaWithKBVisionFallback(ctx, host, port, user, pass, dialOpts)
			if dialErr != nil {
				slot.dialMu.Unlock()
				return nil, port, dialErr
			}
			pc = &pooledConn{
				slot:       slot,
				client:     cli,
				usedPort:   usedPort,
				kaInterval: kaInterval,
			}
			pc.retain()
			slot.cur = pc
			slot.dialMu.Unlock()
		}

		sess, err := pc.client.RealPlayPathA(ctx, channel, stream, rpOpts)
		if err == nil {
			return &PooledSession{
				RealPlaySession: sess,
				release:         pc.release,
			}, pc.usedPort, nil
		}

		pathAErr = err
		if ctx.Err() != nil {
			pc.release()
			return nil, pc.usedPort, ctx.Err()
		}
		// Channel-level rejections (or auth/lockout errors) must return immediately
		// without poisoning slot.pathBOnly or falling through to standalone redial.
		if isChannelLevelRealPlayErr(err) || errors.Is(err, ErrAuthFailed) || errors.Is(err, ErrAccountLocked) {
			pc.release()
			return nil, pc.usedPort, err
		}
		if isConnBrokenErr(err) {
			pc.retire()
			pc.release()
			if reused {
				// Pooled connection went stale before we used it; redial once.
				continue
			}
			break
		}

		// Path A was rejected (e.g. legacy firmware without 0xf4 AddObject or
		// per-session passive subchannel limit). If this was a fresh connection
		// with no other active channels, remember pathBOnly to avoid wasting
		// Path A roundtrips on subsequent channels.
		if !reused {
			slot.dialMu.Lock()
			if slot.cur == pc {
				slot.pathBOnly = true
			}
			slot.dialMu.Unlock()
		}
		pc.release()
		break
	}

	// Fallback: standalone OpenRealPlay (fresh login -> Path A or Path B 0x11).
	sess, usedPort, err := openRealPlayWithKBVisionFallback(ctx, host, port, user, pass, channel, stream, dialOpts)
	if err != nil {
		if pathAErr != nil {
			return nil, usedPort, fmt.Errorf("dahua: realplay ch=%d stream=%d failed (pooled path A: %w; standalone: %w)", channel, stream, pathAErr, err)
		}
		return nil, usedPort, err
	}
	return &PooledSession{
		RealPlaySession: sess,
	}, usedPort, nil
}

// ActiveControlConns returns the count of currently open shared NVR control
// connections (for diagnostics and leak tests).
func (p *RealPlayPool) ActiveControlConns() int {
	p.mu.Lock()
	slots := make([]*poolSlot, 0, len(p.slots))
	for _, sl := range p.slots {
		slots = append(slots, sl)
	}
	p.mu.Unlock()

	count := 0
	for _, sl := range slots {
		sl.dialMu.Lock()
		if sl.cur != nil {
			count++
		}
		sl.dialMu.Unlock()
	}
	return count
}

// Close marks the pool closed and retires all cached slot references. Active
// PooledSessions still release and close their control connections on Close().
func (p *RealPlayPool) Close() {
	p.mu.Lock()
	p.closed = true
	slots := make([]*poolSlot, 0, len(p.slots))
	for _, sl := range p.slots {
		slots = append(slots, sl)
	}
	p.slots = nil
	p.mu.Unlock()

	for _, sl := range slots {
		sl.dialMu.Lock()
		pc := sl.cur
		sl.cur = nil
		sl.dialMu.Unlock()
		if pc != nil {
			pc.mu.Lock()
			pc.retired = true
			pc.mu.Unlock()
		}
	}
}

func isChannelLevelRealPlayErr(err error) bool {
	return errors.Is(err, ErrNoPermission) ||
		errors.Is(err, ErrNetForbidden) ||
		errors.Is(err, ErrChannelOffline) ||
		errors.Is(err, ErrUnsupportedStream) ||
		errors.Is(err, ErrInsufficientRes) ||
		errors.Is(err, ErrPreempted)
}

func dialDahuaWithKBVisionFallback(ctx context.Context, host string, port int, user, pass string, dialOpts DialOptions) (*Client, int, error) {
	if port <= 0 {
		port = 37777
	}
	cli, err := DialWithOptions(ctx, host, port, user, pass, dialOpts)
	if err == nil {
		return cli, port, nil
	}
	if port == 37777 && errors.Is(err, ErrDialUnreachable) && ctx.Err() == nil {
		fbCli, fbErr := DialWithOptions(ctx, host, kbvisionFallbackPort, user, pass, dialOpts)
		if fbErr == nil {
			return fbCli, kbvisionFallbackPort, nil
		}
		if errors.Is(fbErr, ErrAuthFailed) || errors.Is(fbErr, ErrAccountLocked) {
			return nil, kbvisionFallbackPort, fbErr
		}
	}
	return nil, port, err
}

func openRealPlayWithKBVisionFallback(ctx context.Context, host string, port int, user, pass string, channel, stream int, dialOpts DialOptions) (*RealPlaySession, int, error) {
	if port <= 0 {
		port = 37777
	}
	sess, err := OpenRealPlay(ctx, host, port, user, pass, channel, stream, dialOpts)
	if err == nil {
		return sess, port, nil
	}
	if port == 37777 && errors.Is(err, ErrDialUnreachable) && ctx.Err() == nil {
		fbSess, fbErr := OpenRealPlay(ctx, host, kbvisionFallbackPort, user, pass, channel, stream, dialOpts)
		if fbErr == nil {
			return fbSess, kbvisionFallbackPort, nil
		}
		if errors.Is(fbErr, ErrAuthFailed) || errors.Is(fbErr, ErrAccountLocked) {
			return nil, kbvisionFallbackPort, fbErr
		}
	}
	return nil, port, err
}
