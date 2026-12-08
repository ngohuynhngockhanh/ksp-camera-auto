package eventbus

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/hik"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/hik8000"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/isapi"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/onvif"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/proxy"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/raysharp"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/seetong"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/tiandy"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/tplink"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/tvt"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/xiongmai"
)

const (
	collectorDialTimeout = 10 * time.Second
	kbvisionDahuaPort    = 8888
)

// Package-level tunables overridable by unit tests without touching production defaults.
var (
	raysharpPollInterval       = 2 * time.Second
	hikPort8000FallbackPort    = hik8000.DefaultPort
	hikPort8000FallbackTLSPort = hik8000.DefaultTLSPort
	hikISAPIFallbackPort       = 80
	tiandyNVSSPortOverride     = 0
	tplinkDefaultONVIFPort     = tplink.DefaultONVIFPort
)

func init() {
	RegisterAllVendorCollectors()
}

// RegisterAllVendorCollectors idempotently registers all 10 vendor notification
// collectors (plus common OEM vendor aliases) and the universal ONVIF PullPoint
// fallback collector against the global EventBus registry.
//
// Callers (e.g. server.New) may invoke RegisterAllVendorCollectors() explicitly
// after package initialization to ensure the session-reusing Raysharp collector
// supersedes any default init-time registration.
func RegisterAllVendorCollectors() {
	// 1. Dahua / KBVision / Imou — native DVRIP :37777 (:8888 fallback) eventManager.attach
	RegisterCollector(string(config.VendorDahua), collectDahua)
	RegisterCollector("kbvision", collectDahua)
	RegisterCollector("imou", collectDahua)

	// 2. Hikvision / EZVIZ — ISAPI alertStream -> Port 8000/8443 binary alarm -> ONVIF
	RegisterCollector(string(config.VendorHikvision), collectHikvision)
	RegisterCollector("ezviz", collectHikvision)

	// 3. Tiandy — NVSS :3001/:3000 binary alarm -> ONVIF fallback (legacy :8081)
	RegisterCollector(string(config.VendorTiandy), collectTiandy)

	// 4. Seetong / Topsee — shared single-session :8091 mux pool (NEVER ONVIF fallback)
	RegisterCollector(string(config.VendorSeetong), collectSeetong)
	RegisterCollector("topsee", collectSeetong)

	// 5. Xiongmai / XMEye / iCSee — Sofia :34567 GUARD_REQ 1500 -> ALARM_REQ 1504
	RegisterCollector(string(config.VendorXiongmai), collectXiongmai)
	RegisterCollector("xmeye", collectXiongmai)
	RegisterCollector("icsee", collectXiongmai)

	// 6. Raysharp — session-reusing /API/Event/Check loop (keeps Cookie + CSRF alive)
	RegisterCollector(string(config.VendorRaysharp), collectRaysharp)

	// 7. TVT / Secuvision — WebSocket alarm -> ONVIF fallback on ErrAuthorityDenied/unsupported
	RegisterCollector(string(config.VendorTVT), collectTVT)
	RegisterCollector("secuvision", collectTVT)

	// 8. Uniview / Uniarch — outbound ONVIF PullPoint fallback (LAN push uses /api/events/webhook/uniview)
	RegisterCollector(string(config.VendorUniview), collectUniview)
	RegisterCollector("uniarch", collectUniview)

	// 9. TP-Link VIGI / Tapo — outbound ONVIF PullPoint fallback (tries :2020)
	RegisterCollector(string(config.VendorTPLink), collectTPLink)
	RegisterCollector("tapo", collectTPLink)
	RegisterCollector("vigi", collectTPLink)

	// 10. Universal ONVIF PullPoint fallback collector
	RegisterFallbackCollector(collectONVIFFallback)
}

func routerDialerForDevice(ctx context.Context, dev config.Device, timeout time.Duration) *proxy.RouterDialer {
	if timeout <= 0 {
		timeout = collectorDialTimeout
	}
	return proxy.NewRouterDialer(proxy.EffectiveConfig(ctx), dev.Proxy, timeout)
}

func zeroBasedChannelTo1Based(ch0 int) int {
	if ch0 < 0 {
		return 0
	}
	return ch0 + 1
}

func formatEventTimestamp(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// connectedGate reports (mode, true, nil) at most once — strictly after the
// underlying vendor login + subscribe handshake completes (via With*Ready) or
// upon the first emitted event. Holding mu across onStatus guarantees Stop()
// never races with Supervisor state transitions after CollectorFunc returns.
type connectedGate struct {
	mu     sync.Mutex
	done   bool
	marked bool
	mode   string
	onStat func(string, bool, error)
}

func newConnectedGate(mode string, onStatus func(string, bool, error)) *connectedGate {
	return &connectedGate{
		mode:   mode,
		onStat: onStatus,
	}
}

func (g *connectedGate) MarkConnected() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.done || g.marked {
		return
	}
	g.marked = true
	if g.onStat != nil {
		g.onStat(g.mode, true, nil)
	}
}

func (g *connectedGate) WasConnected() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.marked
}

func (g *connectedGate) Stop() {
	g.mu.Lock()
	g.done = true
	g.mu.Unlock()
}

// ============================================================================
// 1. Dahua / KBVision / Imou (DVRIP :37777 / :8888 eventManager.attach)
// ============================================================================

func collectDahua(
	ctx context.Context,
	dev config.Device,
	emit func(Event),
	onStatus func(mode string, connected bool, err error),
) error {
	port := dev.Port
	if port <= 0 {
		port = config.DefaultPortForVendor(config.VendorDahua)
	}
	rd := routerDialerForDevice(ctx, dev, collectorDialTimeout)
	pURL, useProxy, resolveErr := rd.Resolve(dev.Host)
	var proxyKey [32]byte
	if useProxy && resolveErr == nil {
		proxyKey = proxy.KeyHash(pURL)
	}
	dialOpts := dahua.DialOptions{
		Dial:     rd.DialContext,
		Proxied:  useProxy,
		ProxyKey: proxyKey,
		Timeout:  collectorDialTimeout,
	}

	cl, err := dahua.DialWithOptions(ctx, dev.Host, port, dev.Username, dev.Password, dialOpts)
	if err != nil && port != kbvisionDahuaPort && errors.Is(err, dahua.ErrDialUnreachable) && !IsAuthError(err) && ctx.Err() == nil {
		cl2, err2 := dahua.DialWithOptions(ctx, dev.Host, kbvisionDahuaPort, dev.Username, dev.Password, dialOpts)
		if err2 == nil {
			cl, err = cl2, nil
		} else if errors.Is(err2, dahua.ErrAuthFailed) || errors.Is(err2, dahua.ErrAccountLocked) {
			err = err2
		}
	}
	if err != nil {
		return err
	}
	defer func() { _ = cl.Close() }()

	gate := newConnectedGate("native_stream", onStatus)
	defer gate.Stop()

	subCtx := dahua.WithEventReady(ctx, gate.MarkConnected)
	return cl.SubscribeEvents(subCtx, []string{"All"}, func(a dahua.AlarmEvent) {
		gate.MarkConnected()
		evType := NormalizeEventType(a.Code)
		state := NormalizeEventState(a.Action)
		summary := strings.TrimSpace(a.Code)
		if summary != "" && state != "" {
			summary = fmt.Sprintf("%s (%s)", summary, state)
		}
		emit(Event{
			DeviceID:   dev.ID,
			DeviceName: dev.Name,
			Vendor:     string(dev.Vendor),
			Host:       dev.Host,
			Channel:    zeroBasedChannelTo1Based(a.Index),
			EventType:  evType,
			RawSubType: a.Code,
			State:      state,
			Source:     "stream",
			Summary:    summary,
			Timestamp:  formatEventTimestamp(a.Time),
			Metadata:   a.Data,
		})
	})
}

// ============================================================================
// 2. Hikvision / EZVIZ (ISAPI alertStream -> Port 8000/8443 -> ONVIF fallback)
// ============================================================================

func collectHikvision(
	ctx context.Context,
	dev config.Device,
	emit func(Event),
	onStatus func(mode string, connected bool, err error),
) error {
	rd := routerDialerForDevice(ctx, dev, collectorDialTimeout)

	// If device is explicitly configured on Port 8000 or TLS 8443, run binary
	// Port 8000 alarm channel first; if unreachable/unsupported on Port 8000,
	// try ISAPI HTTP alertStream on port 80 before falling back to ONVIF.
	if dev.Port == hik8000.DefaultPort || dev.Port == hik8000.DefaultTLSPort {
		p8kPort := hikPort8000FallbackPort
		tlsPort := hikPort8000FallbackTLSPort
		useTLS := dev.Port == hik8000.DefaultTLSPort
		if p8kPort <= 0 {
			p8kPort = hik8000.DefaultPort
		}
		if tlsPort <= 0 {
			tlsPort = hik8000.DefaultTLSPort
		}
		wasConn, err := runHikPort8000(ctx, dev, rd, p8kPort, tlsPort, useTLS, emit, onStatus)
		if err == nil || ctx.Err() != nil {
			return err
		}
		if wasConn || errors.Is(err, hik8000.ErrAuthFailed) || errors.Is(err, hik8000.ErrUserLocked) || IsAuthError(err) {
			return err
		}
		isapiPort := hikISAPIFallbackPort
		if isapiPort > 0 {
			wasISAPI, isapiErr := runHikISAPIAlertStream(ctx, dev, rd, isapiPort, emit, onStatus)
			if isapiErr == nil || ctx.Err() != nil {
				return isapiErr
			}
			if wasISAPI || errors.Is(isapiErr, isapi.ErrUnauthorized) || IsAuthError(isapiErr) {
				return isapiErr
			}
			return fmt.Errorf("hikvision port8000 (%v) and isapi:%d (%v): %w", err, isapiPort, isapiErr, ErrFallbackToONVIF)
		}
		return fmt.Errorf("hikvision port8000 (%v): %w", err, ErrFallbackToONVIF)
	}

	// Primary path: ISAPI HTTP(S) /ISAPI/Event/notification/alertStream.
	httpPort := dev.Port
	if httpPort <= 0 {
		httpPort = config.DefaultPortForVendor(config.VendorHikvision)
	}
	wasAlertConnected, isapiErr := runHikISAPIAlertStream(ctx, dev, rd, httpPort, emit, onStatus)

	if isapiErr == nil || ctx.Err() != nil {
		return isapiErr
	}
	// Never downgrade on explicit 401 Unauthorized / auth errors (avoids locking out Hikvision accounts)
	// or when an active alertStream simply dropped mid-stream (retry alertStream first).
	if wasAlertConnected || errors.Is(isapiErr, isapi.ErrUnauthorized) || IsAuthError(isapiErr) {
		return isapiErr
	}

	// Secondary path: pure-Go Port 8000 / TLS 8443 binary alarm channel (e.g. EZVIZ
	// or cameras with HTTP ISAPI disabled/404).
	if shouldTryHikPort8000Fallback(isapiErr) {
		p8kPort := hikPort8000FallbackPort
		tlsPort := hikPort8000FallbackTLSPort
		if p8kPort <= 0 {
			p8kPort = hik8000.DefaultPort
		}
		if tlsPort <= 0 {
			tlsPort = hik8000.DefaultTLSPort
		}
		wasP8kConn, p8kErr := runHikPort8000(ctx, dev, rd, p8kPort, tlsPort, false, emit, onStatus)
		if p8kErr == nil || ctx.Err() != nil {
			return p8kErr
		}
		if wasP8kConn || errors.Is(p8kErr, hik8000.ErrAuthFailed) || errors.Is(p8kErr, hik8000.ErrUserLocked) || IsAuthError(p8kErr) {
			return p8kErr
		}
		return fmt.Errorf("hikvision isapi (%v) and port8000 (%v): %w", isapiErr, p8kErr, ErrFallbackToONVIF)
	}

	return fmt.Errorf("hikvision isapi (%v): %w", isapiErr, ErrFallbackToONVIF)
}

func runHikISAPIAlertStream(
	ctx context.Context,
	dev config.Device,
	rd *proxy.RouterDialer,
	httpPort int,
	emit func(Event),
	onStatus func(mode string, connected bool, err error),
) (wasConnected bool, err error) {
	cl := hik.DialWithDialer(dev.Host, httpPort, httpPort == 443, dev.Username, dev.Password, collectorDialTimeout, rd.DialContext)

	alertGate := newConnectedGate("native_stream", onStatus)
	defer func() {
		wasConnected = alertGate.WasConnected()
		alertGate.Stop()
	}()

	subCtx := isapi.WithAlertReady(ctx, alertGate.MarkConnected)
	err = cl.SubscribeAlertStream(subCtx, func(a hik.AlertEvent) {
		alertGate.MarkConnected()
		evType := NormalizeEventType(a.EventType)
		state := NormalizeEventState(a.EventState)
		summary := strings.TrimSpace(a.EventDescription)
		if summary == "" {
			summary = strings.TrimSpace(a.EventType)
		}
		var snap []byte
		if len(a.SnapshotJPEG) > 0 {
			snap = append([]byte(nil), a.SnapshotJPEG...)
		}
		emit(Event{
			DeviceID:      dev.ID,
			DeviceName:    dev.Name,
			Vendor:        string(dev.Vendor),
			Host:          dev.Host,
			Channel:       a.ChannelID,
			EventType:     evType,
			RawSubType:    a.EventType,
			State:         state,
			Source:        "stream",
			Summary:       summary,
			Timestamp:     formatEventTimestamp(a.DateTime),
			SnapshotBytes: snap,
			Metadata: map[string]any{
				"active_post_count": a.ActivePostCount,
			},
		})
	})
	return alertGate.WasConnected(), err
}

func shouldTryHikPort8000Fallback(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, isapi.ErrAlertStreamUnsupported) {
		return true
	}
	var stErr *isapi.HTTPStatusError
	if errors.As(err, &stErr) {
		// 404/403/405/501/500/503 -> ISAPI alertStream unavailable; never 401!
		return stErr.StatusCode != 401
	}
	// Dial failure / connection refused / EOF / timeout before stream start.
	return true
}

func runHikPort8000(
	ctx context.Context,
	dev config.Device,
	rd *proxy.RouterDialer,
	plainPort, tlsPort int,
	useTLS bool,
	emit func(Event),
	onStatus func(mode string, connected bool, err error),
) (wasConnected bool, err error) {
	gate := newConnectedGate("native_stream", onStatus)
	defer func() {
		wasConnected = gate.WasConnected()
		gate.Stop()
	}()

	opts := hik.Port8000AlarmOptions{
		Host:     dev.Host,
		Port:     plainPort,
		TLSPort:  tlsPort,
		UseTLS:   useTLS,
		AutoTLS:  true,
		Username: dev.Username,
		Password: dev.Password,
		Timeout:  collectorDialTimeout,
		DialFunc: hik8000.WrapDialContext(rd.DialContext),
	}
	subCtx := hik.WithPort8000AlarmReady(ctx, gate.MarkConnected)
	err = hik.SubscribePort8000Alarms(subCtx, opts, func(pe hik.Port8000AlarmEvent) {
		gate.MarkConnected()
		evType := NormalizeEventType(pe.EventType)
		summary := strings.TrimSpace(pe.RuleName)
		if summary == "" {
			summary = strings.TrimSpace(pe.EventType)
		}
		meta := map[string]any{
			"command":    fmt.Sprintf("0x%x", pe.Command),
			"alarm_type": pe.AlarmType,
		}
		if pe.DiskNumber > 0 {
			meta["disk_number"] = pe.DiskNumber
		}
		if pe.InputNumber > 0 {
			meta["input_number"] = pe.InputNumber
		}
		if pe.RuleName != "" {
			meta["rule_name"] = pe.RuleName
		}
		emit(Event{
			DeviceID:   dev.ID,
			DeviceName: dev.Name,
			Vendor:     string(dev.Vendor),
			Host:       dev.Host,
			Channel:    pe.ChannelID,
			EventType:  evType,
			RawSubType: pe.EventType,
			State:      StateStart,
			Source:     "stream",
			Summary:    summary,
			Timestamp:  formatEventTimestamp(pe.Time),
			Metadata:   meta,
		})
	})
	return gate.WasConnected(), err
}

// ============================================================================
// 3. Tiandy (NVSS :3001/:3000 -> ONVIF fallback for legacy :8081)
// ============================================================================

func collectTiandy(
	ctx context.Context,
	dev config.Device,
	emit func(Event),
	onStatus func(mode string, connected bool, err error),
) error {
	rd := routerDialerForDevice(ctx, dev, collectorDialTimeout)
	nvssPort := tiandyNVSSPortOverride
	if nvssPort <= 0 && (dev.Port == tiandy.DefaultSDKPort || dev.Port == tiandy.FallbackSDKPort) {
		nvssPort = dev.Port
	}

	gate := newConnectedGate("native_stream", onStatus)
	subCtx := tiandy.WithAlarmReady(ctx, gate.MarkConnected)
	err := tiandy.SubscribeNVSSAlarms(subCtx, dev.Host, nvssPort, dev.Username, dev.Password, rd.DialContext, func(a tiandy.AlarmEvent) {
		gate.MarkConnected()
		state := StateStart
		if !a.Active {
			state = StateEnd
		}
		evType := NormalizeEventType(a.Type)
		emit(Event{
			DeviceID:   dev.ID,
			DeviceName: dev.Name,
			Vendor:     string(dev.Vendor),
			Host:       dev.Host,
			Channel:    zeroBasedChannelTo1Based(a.Channel),
			EventType:  evType,
			RawSubType: a.Type,
			State:      state,
			Source:     "stream",
			Summary:    strings.TrimSpace(a.Type),
			Timestamp:  formatEventTimestamp(a.Time),
			Metadata: map[string]any{
				"raw_line": a.RawLine,
			},
		})
	})
	wasConn := gate.WasConnected()
	gate.Stop()

	if err == nil || ctx.Err() != nil {
		return err
	}
	if wasConn || errors.Is(err, tiandy.ErrAuthFailed) || errors.Is(err, tiandy.ErrAccountLocked) || IsAuthError(err) {
		return err
	}
	return fmt.Errorf("tiandy nvss (%v): %w", err, ErrFallbackToONVIF)
}

// ============================================================================
// 4. Seetong / Topsee (shared :8091 mux pool — NEVER fall back to ONVIF!)
// ============================================================================

func collectSeetong(
	ctx context.Context,
	dev config.Device,
	emit func(Event),
	onStatus func(mode string, connected bool, err error),
) error {
	port := dev.Port
	if port <= 0 {
		port = seetong.DefaultPort
	}
	rd := routerDialerForDevice(ctx, dev, collectorDialTimeout)

	gate := newConnectedGate("native_stream", onStatus)
	defer gate.Stop()

	// Seetong ONVIF PullPoint is a dead 1970-01-01 stub on real hardware; never
	// return ErrFallbackToONVIF here — always keep retrying the shared :8091 mux.
	subCtx := seetong.WithAlarmReady(ctx, gate.MarkConnected)
	return seetong.SubscribeAlarmsShared(subCtx, dev.Host, port, dev.Username, dev.Password, rd.DialContext, func(a seetong.AlarmEvent) {
		gate.MarkConnected()
		evType := strings.TrimSpace(a.CanonicalEventType())
		if evType == "" {
			evType = NormalizeEventType(a.AlarmData)
		}
		state := strings.TrimSpace(a.State)
		if state == "" {
			state = a.NormalizedState()
		}
		state = NormalizeEventState(state)
		summary := strings.TrimSpace(a.AlarmData)
		if summary == "" && a.AlarmCode != "" {
			summary = "Alarm " + a.AlarmCode
		}
		meta := map[string]any{
			"alarm_code": a.AlarmCode,
			"alarm_flag": a.AlarmFlag,
		}
		if a.AlarmLevel != "" {
			meta["alarm_level"] = a.AlarmLevel
		}
		if a.AlarmData != "" {
			meta["alarm_data"] = a.AlarmData
		}
		emit(Event{
			DeviceID:   dev.ID,
			DeviceName: dev.Name,
			Vendor:     string(dev.Vendor),
			Host:       dev.Host,
			Channel:    zeroBasedChannelTo1Based(a.Channel),
			EventType:  evType,
			RawSubType: a.AlarmData,
			State:      state,
			Source:     "stream",
			Summary:    summary,
			Timestamp:  strings.TrimSpace(a.Timestamp),
			Metadata:   meta,
		})
	})
}

// ============================================================================
// 5. Xiongmai / XMEye / iCSee (Sofia :34567 GUARD_REQ 1500 -> ALARM_REQ 1504)
// ============================================================================

func collectXiongmai(
	ctx context.Context,
	dev config.Device,
	emit func(Event),
	onStatus func(mode string, connected bool, err error),
) error {
	rd := routerDialerForDevice(ctx, dev, collectorDialTimeout)
	cl := xiongmai.New(dev.Host, dev.Port, dev.Username, dev.Password, collectorDialTimeout)
	cl.SetDialContext(rd.DialContext)
	defer func() { _ = cl.Close() }()

	gate := newConnectedGate("native_stream", onStatus)
	defer gate.Stop()

	subCtx := xiongmai.WithAlarmReady(ctx, gate.MarkConnected)
	return cl.SubscribeAlarms(subCtx, func(a xiongmai.AlarmEvent) {
		gate.MarkConnected()
		evType := NormalizeEventType(a.Event)
		state := NormalizeEventState(a.Status)
		ts := formatEventTimestamp(a.Time)
		if ts == "" {
			ts = strings.TrimSpace(a.StartTime)
		}
		emit(Event{
			DeviceID:   dev.ID,
			DeviceName: dev.Name,
			Vendor:     string(dev.Vendor),
			Host:       dev.Host,
			Channel:    zeroBasedChannelTo1Based(a.Channel),
			EventType:  evType,
			RawSubType: a.Event,
			State:      state,
			Source:     "stream",
			Summary:    strings.TrimSpace(a.Event),
			Timestamp:  ts,
			Metadata:   a.Ext,
		})
	})
}

// ============================================================================
// 6. Raysharp (session-reusing PollEventCheckLoop — keeps Cookie + CSRF alive)
// ============================================================================

func collectRaysharp(
	ctx context.Context,
	dev config.Device,
	emit func(Event),
	onStatus func(mode string, connected bool, err error),
) error {
	rd := routerDialerForDevice(ctx, dev, collectorDialTimeout)
	cl := raysharp.New(dev.Host, dev.Port, dev.Username, dev.Password, collectorDialTimeout)
	cl.SetDialContext(rd.DialContext)
	defer func() { _ = cl.Close() }()

	if err := cl.EnsureSession(ctx); err != nil {
		return err
	}

	gate := newConnectedGate("longpoll", onStatus)
	defer gate.Stop()
	gate.MarkConnected()

	interval := raysharpPollInterval
	if interval <= 0 {
		interval = 2 * time.Second
	}

	return cl.PollEventCheckLoop(ctx, interval, func(item raysharp.CheckEventItem) {
		gate.MarkConnected()
		evType := NormalizeEventType(item.EventType)
		rawSub := strings.TrimSpace(item.RawSubType)
		if rawSub == "" {
			rawSub = item.EventType
		}
		emit(Event{
			DeviceID:      dev.ID,
			DeviceName:    dev.Name,
			Vendor:        string(dev.Vendor),
			Host:          dev.Host,
			Channel:       zeroBasedChannelTo1Based(item.Channel),
			ChannelKey:    item.ChannelKey,
			ChannelName:   item.ChannelName,
			EventType:     evType,
			RawSubType:    rawSub,
			State:         StatePulse,
			Source:        "longpoll",
			Timestamp:     item.Timestamp,
			SnapshotB64:   item.SnapshotB64,
			BackgroundB64: item.BackgroundB64,
			Metadata:      item.Metadata,
		})
	})
}

// ============================================================================
// 7. TVT / Secuvision (WebSocket alarm -> ONVIF fallback on ErrAuthorityDenied)
// ============================================================================

func collectTVT(
	ctx context.Context,
	dev config.Device,
	emit func(Event),
	onStatus func(mode string, connected bool, err error),
) error {
	rd := routerDialerForDevice(ctx, dev, collectorDialTimeout)
	cl := tvt.New(dev.Host, dev.Port, dev.Username, dev.Password, collectorDialTimeout)
	cl.SetDialContext(rd.DialContext)
	defer func() { _ = cl.Close() }()

	gate := newConnectedGate("native_stream", onStatus)
	subCtx := tvt.WithAlarmReady(ctx, gate.MarkConnected)
	err := cl.SubscribeAlarms(subCtx, func(a tvt.AlarmEvent) {
		gate.MarkConnected()
		evType := NormalizeEventType(a.Type)
		state := NormalizeEventState(a.Status)
		summary := strings.TrimSpace(a.Type)
		if a.ObjectType != "" {
			summary = fmt.Sprintf("%s (%s)", summary, a.ObjectType)
		}
		emit(Event{
			DeviceID:   dev.ID,
			DeviceName: dev.Name,
			Vendor:     string(dev.Vendor),
			Host:       dev.Host,
			Channel:    zeroBasedChannelTo1Based(a.Channel),
			ChannelKey: a.ChannelID,
			EventType:  evType,
			SubType:    a.ObjectType,
			RawSubType: a.Type,
			State:      state,
			Source:     "stream",
			Summary:    summary,
			Timestamp:  formatEventTimestamp(a.Time),
			Metadata:   a.Raw,
		})
	})
	gate.Stop()

	if err == nil || ctx.Err() != nil {
		return err
	}
	if errors.Is(err, tvt.ErrAuthorityDenied) || errors.Is(err, tvt.ErrUnsupported) {
		return fmt.Errorf("tvt native alarm (%v): %w", err, ErrFallbackToONVIF)
	}
	return err
}

// ============================================================================
// 8. Uniview / Uniarch & 9. TP-Link VIGI / Tapo (outbound ONVIF fallback)
// ============================================================================

func collectUniview(
	_ context.Context,
	_ config.Device,
	_ func(Event),
	_ func(mode string, connected bool, err error),
) error {
	return ErrFallbackToONVIF
}

func collectTPLink(
	_ context.Context,
	_ config.Device,
	_ func(Event),
	_ func(mode string, connected bool, err error),
) error {
	return ErrFallbackToONVIF
}

// ============================================================================
// 10. Universal ONVIF PullPoint Fallback Collector
// ============================================================================

func onvifCandidatePorts(dev config.Device) []int {
	v := strings.ToLower(strings.TrimSpace(string(dev.Vendor)))
	var raw []int
	switch v {
	case string(config.VendorTPLink), "tapo", "vigi":
		tpPort := tplinkDefaultONVIFPort
		if tpPort <= 0 {
			tpPort = tplink.DefaultONVIFPort
		}
		if dev.Port > 0 && dev.Port != 443 && dev.Port != 80 && dev.Port != tpPort {
			raw = []int{dev.Port, tpPort}
		} else if dev.Port == 80 {
			raw = []int{tpPort, 80}
		} else {
			raw = []int{tpPort, onvif.DefaultPort}
		}
	case string(config.VendorHikvision), "ezviz":
		if dev.Port <= 0 || dev.Port == hik8000.DefaultPort || dev.Port == hik8000.DefaultTLSPort {
			raw = []int{onvif.DefaultPort}
		} else {
			raw = []int{dev.Port}
		}
	case string(config.VendorDahua), "kbvision", "imou":
		if dev.Port <= 0 || dev.Port == 37777 || dev.Port == kbvisionDahuaPort {
			raw = []int{onvif.DefaultPort}
		} else {
			raw = []int{dev.Port}
		}
	case string(config.VendorTiandy):
		if dev.Port <= 0 || dev.Port == tiandy.DefaultSDKPort || dev.Port == tiandy.FallbackSDKPort || dev.Port == 554 {
			raw = []int{onvif.DefaultPort, 8081}
		} else {
			raw = []int{dev.Port}
		}
	case string(config.VendorXiongmai), "xmeye", "icsee":
		if dev.Port <= 0 || dev.Port == xiongmai.DefaultSofiaPort {
			raw = []int{8899, onvif.DefaultPort}
		} else {
			raw = []int{dev.Port}
		}
	default:
		if dev.Port > 0 {
			raw = []int{dev.Port}
		} else {
			raw = []int{onvif.DefaultPort}
		}
	}

	seen := make(map[int]struct{}, len(raw))
	out := make([]int, 0, len(raw))
	for _, p := range raw {
		if p <= 0 || p > 65535 {
			continue
		}
		if _, dup := seen[p]; dup {
			continue
		}
		seen[p] = struct{}{}
		out = append(out, p)
	}
	if len(out) == 0 {
		out = []int{onvif.DefaultPort}
	}
	return out
}

func collectONVIFFallback(
	ctx context.Context,
	dev config.Device,
	emit func(Event),
	onStatus func(mode string, connected bool, err error),
) error {
	rd := routerDialerForDevice(ctx, dev, collectorDialTimeout)
	ports := onvifCandidatePorts(dev)

	var lastErr error
	for _, port := range ports {
		if err := ctx.Err(); err != nil {
			return err
		}
		cl := onvif.New(dev.Host, port, dev.Username, dev.Password, collectorDialTimeout)
		cl.SetDialContext(rd.DialContext)

		gate := newConnectedGate("onvif_pull", onStatus)
		subCtx := onvif.WithPullPointReady(ctx, gate.MarkConnected)
		err := cl.SubscribePullPoint(subCtx, func(ne onvif.NotificationEvent) {
			gate.MarkConnected()
			evType := strings.TrimSpace(ne.CanonicalType)
			if evType == "" {
				evType = NormalizeEventType(ne.Topic)
			}
			if evType == "" || evType == "unknown" {
				evType = NormalizeEventType(ne.RawTopic)
			}
			state := NormalizeEventState(ne.State)
			rawSub := strings.TrimSpace(ne.RawTopic)
			if rawSub == "" {
				rawSub = strings.TrimSpace(ne.Topic)
			}
			meta := map[string]any{}
			if ne.Topic != "" {
				meta["topic"] = ne.Topic
			}
			if ne.SourceName != "" {
				meta["source_name"] = ne.SourceName
				meta["source_value"] = ne.SourceValue
			}
			if ne.DataName != "" {
				meta["data_name"] = ne.DataName
				meta["data_value"] = ne.DataValue
			}
			if len(meta) == 0 {
				meta = nil
			}
			emit(Event{
				DeviceID:   dev.ID,
				DeviceName: dev.Name,
				Vendor:     string(dev.Vendor),
				Host:       dev.Host,
				Channel:    ne.ChannelHint,
				EventType:  evType,
				RawSubType: rawSub,
				State:      state,
				Source:     "onvif",
				Summary:    strings.TrimSpace(ne.Topic),
				Timestamp:  formatEventTimestamp(ne.Time),
				Metadata:   meta,
			})
		})
		wasConn := gate.WasConnected()
		gate.Stop()
		_ = cl.Close()

		if err == nil || ctx.Err() != nil {
			return err
		}
		// Cleanly stop retrying on permanent ONVIF PullPoint unsupported / gSOAP fault
		// (Supervisor parks the worker in "unsupported" without emitting false offline alerts).
		if errors.Is(err, onvif.ErrPullPointUnsupported) {
			return fmt.Errorf("onvif pullpoint unsupported on port %d: %v: %w", port, err, ErrFallbackToONVIF)
		}
		if errors.Is(err, onvif.ErrPullMessagesFault) {
			return fmt.Errorf("onvif pullmessages fault on port %d (provision webhook push): %v: %w", port, err, ErrFallbackToONVIF)
		}
		// Never iterate extra ports on explicit auth/lockout errors.
		if errors.Is(err, onvif.ErrAuthFailed) || errors.Is(err, onvif.ErrAccountLocked) || errors.Is(err, onvif.ErrAuthorityDenied) || IsAuthError(err) {
			return err
		}
		if wasConn {
			return err
		}
		lastErr = err
	}
	return lastErr
}
