package talk

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/proxy"
)

const (
	// DefaultMaxBroadcastTargets caps simultaneous PTT/tone fan-out cameras.
	DefaultMaxBroadcastTargets = 16
	// HardMaxBroadcastTargets prevents accidental LAN/CPU overload even if misconfigured.
	HardMaxBroadcastTargets = 64

	perTargetQueueCap = 32 // ~640ms of 20ms audio frames before dropping stale audio
)

// OpenOptions configures how a talk Session is opened for one device.
type OpenOptions struct {
	Channel            int // 0-based camera channel
	PreferredTransport TransportKind
	PreferredCodec     Codec
	Timeout            time.Duration
	DialContext        func(ctx context.Context, network, addr string) (net.Conn, error)
}

// Capabilities describes a device's pure-Go 2-way audio support matrix.
type Capabilities struct {
	DeviceID   string          `json:"id"`
	Vendor     string          `json:"vendor"`
	Supported  bool            `json:"supported"`
	Transports []TransportKind `json:"transports"`
	Codec      Codec           `json:"codec"`
	SampleRate int             `json:"sampleRate"`
}

// DeviceCapabilities returns the ordered pure-Go talk transports supported for dev.
func DeviceCapabilities(dev config.Device) Capabilities {
	var transports []TransportKind
	defaultCodec := CodecPCMA

	switch dev.Vendor {
	case config.VendorHikvision:
		transports = []TransportKind{TransportHikISAPI, TransportRTSPBackchannel}
		defaultCodec = CodecPCMU
	case config.VendorDahua:
		transports = []TransportKind{TransportRTSPBackchannel, TransportDahuaDVRIP}
		defaultCodec = CodecPCMA
	case config.VendorXiongmai:
		transports = []TransportKind{TransportXMeyeOPTalk, TransportRTSPBackchannel}
		defaultCodec = CodecPCMA
	default:
		transports = []TransportKind{TransportRTSPBackchannel}
		defaultCodec = CodecPCMA
	}
	return Capabilities{
		DeviceID:   dev.ID,
		Vendor:     string(dev.Vendor),
		Supported:  len(transports) > 0 && strings.TrimSpace(dev.Host) != "",
		Transports: transports,
		Codec:      defaultCodec,
		SampleRate: DefaultSampleRate,
	}
}

// BuildDeviceRTSPURL builds the default RTSP stream URI used for ONVIF RTSP Backchannel.
func BuildDeviceRTSPURL(dev config.Device, channel0 int) string {
	ch1 := channel0 + 1
	if ch1 < 1 {
		ch1 = 1
	}
	rtspPort := dev.RTSPPort
	if rtspPort <= 0 || rtspPort > 65535 {
		rtspPort = 554
	}
	var path string
	switch dev.Vendor {
	case config.VendorHikvision:
		path = fmt.Sprintf("/Streaming/Channels/%d", ch1*100+1)
	case config.VendorDahua:
		path = fmt.Sprintf("/cam/realmonitor?channel=%d&subtype=0", ch1)
	case config.VendorRaysharp:
		path = fmt.Sprintf("/rtsp/streaming?channel=%d&subtype=0", ch1)
	case config.VendorUniview:
		path = fmt.Sprintf("/media/video%d", ch1)
	case config.VendorTPLink:
		path = "/stream1"
	default:
		path = "/0"
	}
	u := &url.URL{
		Scheme: "rtsp",
		Host:   net.JoinHostPort(strings.TrimSpace(dev.Host), strconv.Itoa(rtspPort)),
	}
	return u.String() + path
}

// OpenerFunc dials a talk Session for a single device (injectable in unit tests).
type OpenerFunc func(ctx context.Context, dev config.Device, opts OpenOptions) (Session, error)

// OpenDeviceTalk opens a pure-Go talk Session for dev using vendor-appropriate
// transport ordering with clean fallback.
func OpenDeviceTalk(ctx context.Context, dev config.Device, opts OpenOptions) (Session, error) {
	if strings.TrimSpace(dev.Host) == "" {
		return nil, errors.New("talk: device host is empty")
	}
	if opts.Timeout <= 0 {
		opts.Timeout = 8 * time.Second
	}
	if opts.DialContext == nil {
		opts.DialContext = proxy.DialContext
	}

	caps := DeviceCapabilities(dev)
	order := caps.Transports
	if opts.PreferredTransport != "" {
		order = []TransportKind{opts.PreferredTransport}
	}

	var errs []string
	for _, kind := range order {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var (
			sess Session
			err  error
		)
		switch kind {
		case TransportHikISAPI:
			httpPort := dev.Port
			if httpPort <= 0 || httpPort == 8000 || httpPort == 554 {
				httpPort = 80
			}
			sess, err = OpenHikISAPITalk(ctx, HikISAPITalkOptions{
				Host:        dev.Host,
				Port:        httpPort,
				HTTPS:       httpPort == 443 || httpPort == 8443,
				Channel:     opts.Channel + 1,
				Username:    dev.Username,
				Password:    dev.Password,
				Codec:       opts.PreferredCodec,
				Timeout:     opts.Timeout,
				DialContext: opts.DialContext,
			})
		case TransportRTSPBackchannel:
			sess, err = OpenRTSPBackchannel(ctx, RTSPBackchannelOptions{
				RTSPURL:     BuildDeviceRTSPURL(dev, opts.Channel),
				Username:    dev.Username,
				Password:    dev.Password,
				Timeout:     opts.Timeout,
				DialContext: opts.DialContext,
			})
		case TransportDahuaDVRIP:
			port := dev.Port
			if port <= 0 || port == 80 || port == 554 {
				port = dahuaDefaultPort
			}
			sess, err = OpenDahuaDVRIPTalk(ctx, DahuaDVRIPTalkOptions{
				Host:        dev.Host,
				Port:        port,
				Channel:     opts.Channel,
				Username:    dev.Username,
				Password:    dev.Password,
				Codec:       opts.PreferredCodec,
				Timeout:     opts.Timeout,
				DialContext: opts.DialContext,
			})
		case TransportXMeyeOPTalk:
			sess, err = OpenXMeyeOPTalk(ctx, XMeyeOPTalkOptions{
				Host:        dev.Host,
				Port:        dev.Port,
				Username:    dev.Username,
				Password:    dev.Password,
				Codec:       opts.PreferredCodec,
				Timeout:     opts.Timeout,
				DialContext: opts.DialContext,
			})
		default:
			err = fmt.Errorf("unsupported transport %q", kind)
		}
		if err == nil {
			return sess, nil
		}
		errs = append(errs, fmt.Sprintf("%s: %v", kind, err))
	}
	return nil, fmt.Errorf("talk: all transports failed for %s (%s)", dev.ID, strings.Join(errs, "; "))
}

// TargetStatus summarizes connection/delivery state for one broadcast target.
type TargetStatus struct {
	ID        string        `json:"id"`
	Transport TransportKind `json:"transport,omitempty"`
	Codec     Codec         `json:"codec,omitempty"`
	OK        bool          `json:"ok"`
	Error     string        `json:"err,omitempty"`
	Dropped   uint64        `json:"dropped,omitempty"`
}

// Broadcaster fans out PCM16 / G.711 audio concurrently to up to maxTargets
// camera talk sessions with strict per-target error isolation and bounded queues.
type Broadcaster struct {
	maxTargets int

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu      sync.Mutex
	closed  bool
	targets []*broadcastTarget
	results []TargetStatus
}

type broadcastTarget struct {
	id      string
	sess    Session
	ch      chan []byte // pre-encoded G.711 frames in sess.Codec()
	dropped atomic.Uint64

	mu     sync.Mutex
	failed bool
	errMsg string
}

// ClampMaxTargets normalizes maxTargets into [1, HardMaxBroadcastTargets] (default 16).
func ClampMaxTargets(maxTargets int) int {
	if maxTargets <= 0 {
		return DefaultMaxBroadcastTargets
	}
	if maxTargets > HardMaxBroadcastTargets {
		return HardMaxBroadcastTargets
	}
	return maxTargets
}

// NewBroadcaster opens talk sessions concurrently to devices (bounded by maxTargets).
// Targets that fail to connect are isolated and recorded in Status() without aborting
// healthy targets; returns ErrNoActiveTargets only if zero devices succeeded.
func NewBroadcaster(ctx context.Context, devices []config.Device, opts OpenOptions, maxTargets int, opener OpenerFunc) (*Broadcaster, []TargetStatus, error) {
	limit := ClampMaxTargets(maxTargets)
	if len(devices) == 0 {
		return nil, nil, errors.New("talk: at least one target device is required")
	}
	if len(devices) > limit {
		return nil, nil, fmt.Errorf("%w: requested %d, max %d", ErrTooManyTargets, len(devices), limit)
	}
	if opener == nil {
		opener = OpenDeviceTalk
	}

	bCtx, cancel := context.WithCancel(context.Background())
	results := make([]TargetStatus, len(devices))
	opened := make([]*broadcastTarget, len(devices))

	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	for i, dev := range devices {
		wg.Add(1)
		go func(idx int, d config.Device) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			sess, err := opener(ctx, d, opts)
			if err != nil {
				results[idx] = TargetStatus{
					ID:    d.ID,
					OK:    false,
					Error: err.Error(),
				}
				return
			}
			results[idx] = TargetStatus{
				ID:        d.ID,
				Transport: sess.Transport(),
				Codec:     sess.Codec(),
				OK:        true,
			}
			opened[idx] = &broadcastTarget{
				id:   d.ID,
				sess: sess,
				ch:   make(chan []byte, perTargetQueueCap),
			}
		}(i, dev)
	}
	wg.Wait()

	b := &Broadcaster{
		maxTargets: limit,
		ctx:        bCtx,
		cancel:     cancel,
		results:    results,
	}
	for _, t := range opened {
		if t == nil {
			continue
		}
		b.targets = append(b.targets, t)
		b.wg.Add(1)
		go b.runTarget(t)
	}
	if len(b.targets) == 0 {
		cancel()
		return nil, results, ErrNoActiveTargets
	}
	return b, results, nil
}

func (b *Broadcaster) runTarget(t *broadcastTarget) {
	defer b.wg.Done()
	defer func() {
		_ = t.sess.Close()
	}()
	for {
		select {
		case <-b.ctx.Done():
			return
		case frame, ok := <-t.ch:
			if !ok {
				return
			}
			if err := t.sess.WriteAudio(b.ctx, frame); err != nil {
				t.mu.Lock()
				t.failed = true
				t.errMsg = err.Error()
				t.mu.Unlock()
				return
			}
		}
	}
}

// WritePCM16 encodes mono 8 kHz PCM16 samples into each target's negotiated G.711
// codec (PCMA/PCMU) and enqueues frames non-blockingly across all healthy targets.
// One stalled or errored target never blocks delivery to remaining targets.
func (b *Broadcaster) WritePCM16(samples []int16) error {
	if len(samples) == 0 {
		return nil
	}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return ErrSessionClosed
	}
	targets := b.targets
	b.mu.Unlock()

	var pcma, pcmu []byte
	active := 0
	for _, t := range targets {
		t.mu.Lock()
		failed := t.failed
		t.mu.Unlock()
		if failed {
			continue
		}
		active++
		var encoded []byte
		if t.sess.Codec() == CodecPCMU {
			if pcmu == nil {
				pcmu = EncodeMuLaw(samples)
			}
			encoded = pcmu
		} else {
			if pcma == nil {
				pcma = EncodeALaw(samples)
			}
			encoded = pcma
		}
		select {
		case t.ch <- encoded:
		default:
			t.dropped.Add(1)
		}
	}
	if active == 0 {
		return ErrNoActiveTargets
	}
	return nil
}

// ActiveCount returns the number of currently healthy talk targets.
func (b *Broadcaster) ActiveCount() int {
	b.mu.Lock()
	targets := b.targets
	b.mu.Unlock()
	n := 0
	for _, t := range targets {
		t.mu.Lock()
		if !t.failed {
			n++
		}
		t.mu.Unlock()
	}
	return n
}

// Status returns a snapshot of all target statuses (including runtime write errors).
func (b *Broadcaster) Status() []TargetStatus {
	b.mu.Lock()
	out := make([]TargetStatus, len(b.results))
	copy(out, b.results)
	byID := make(map[string]*broadcastTarget, len(b.targets))
	for _, t := range b.targets {
		byID[t.id] = t
	}
	b.mu.Unlock()

	for i := range out {
		if t, ok := byID[out[i].ID]; ok {
			out[i].Dropped = t.dropped.Load()
			t.mu.Lock()
			if t.failed {
				out[i].OK = false
				out[i].Error = t.errMsg
			}
			t.mu.Unlock()
		}
	}
	return out
}

// Close shuts down all target goroutines and closes every underlying camera session.
func (b *Broadcaster) Close() error {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil
	}
	b.closed = true
	b.mu.Unlock()

	b.cancel()
	b.wg.Wait()
	return nil
}

// BroadcastTone opens talk sessions to devices concurrently, streams a pure-Go
// deterrence alert tone (default 587 Hz, 1500ms) with per-target isolation, and
// closes all sessions cleanly.
func BroadcastTone(
	ctx context.Context,
	devices []config.Device,
	opts OpenOptions,
	freqHz float64,
	durationMs int,
	maxTargets int,
	frameInterval time.Duration,
	opener OpenerFunc,
) ([]TargetStatus, error) {
	limit := ClampMaxTargets(maxTargets)
	if len(devices) == 0 {
		return nil, errors.New("talk: at least one target device is required")
	}
	if len(devices) > limit {
		return nil, fmt.Errorf("%w: requested %d, max %d", ErrTooManyTargets, len(devices), limit)
	}
	if opener == nil {
		opener = OpenDeviceTalk
	}

	pcm := GenerateTonePCM16(freqHz, durationMs, DefaultSampleRate, DefaultToneGain)
	results := make([]TargetStatus, len(devices))

	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	for i, dev := range devices {
		wg.Add(1)
		go func(idx int, d config.Device) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			sess, err := opener(ctx, d, opts)
			if err != nil {
				results[idx] = TargetStatus{ID: d.ID, OK: false, Error: err.Error()}
				return
			}
			defer func() { _ = sess.Close() }()

			if err := StreamPCM16(ctx, sess, pcm, frameInterval); err != nil {
				results[idx] = TargetStatus{
					ID:        d.ID,
					Transport: sess.Transport(),
					Codec:     sess.Codec(),
					OK:        false,
					Error:     err.Error(),
				}
				return
			}
			results[idx] = TargetStatus{
				ID:        d.ID,
				Transport: sess.Transport(),
				Codec:     sess.Codec(),
				OK:        true,
			}
		}(i, dev)
	}
	wg.Wait()

	okCount := 0
	for _, r := range results {
		if r.OK {
			okCount++
		}
	}
	if okCount == 0 {
		return results, ErrNoActiveTargets
	}
	return results, nil
}
