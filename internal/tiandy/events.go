package tiandy

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/proxy"
)

// AlarmEvent represents one unsolicited real-time alarm pushed by a Tiandy IPC
// or NVR over the NVSS binary TCP (:3001 / :3000, magic 0xF5EAF5F1) channel.
type AlarmEvent struct {
	Type    string    `json:"type"`    // e.g. "MD", "VMD", "SMD_ALARM_AREA", "VCA", "VIDEOLOST", "AUDIO", "DISK"
	Channel int       `json:"channel"` // 0-based Tiandy channel index
	Active  bool      `json:"active"`  // true = alarm triggered/start, false = alarm cleared/end
	RawLine string    `json:"rawLine,omitempty"`
	Time    time.Time `json:"time"`
}

// nvssEventHeartbeatInterval controls the 20-byte empty NVSS command heartbeat
// period on the alarm TCP socket (default 5s per live-verified NVSS protocol).
var nvssEventHeartbeatInterval = defaultRealPlayHeartbeat

type alarmReadyKey struct{}

// WithAlarmReady attaches an optional callback invoked by SubscribeNVSSAlarms
// only after NVSS TCP dial and 2-step salted MD5 login succeed.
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

// SubscribeNVSSAlarms dials a Tiandy IPC/NVR on TCP port (defaulting to 3001
// with fallback to 3000 when port <= 0), authenticates via the 2-step salted
// MD5 NVSS login handshake, sends periodic 20-byte empty heartbeats every 5s,
// and streams unsolicited tab-delimited INNER\tALARM\t<TYPE>\t<ch>\t<state>
// notifications to emit until ctx is cancelled or the connection closes.
//
// Tiandy NVSS supports multiple concurrent sessions, so this dedicated alarm
// connection does not collide with livehub RealPlay or HTTP ISAPI/CGI traffic.
func SubscribeNVSSAlarms(
	ctx context.Context,
	host string,
	port int,
	user, pass string,
	dialFn func(ctx context.Context, network, addr string) (net.Conn, error),
	emit func(AlarmEvent),
) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	host = strings.TrimSpace(host)
	if host == "" {
		return fmt.Errorf("tiandy: SubscribeNVSSAlarms host is required: %w", ErrInvalidParam)
	}

	timeout := defaultRealPlayTimeout
	if dialFn == nil {
		dialFn = proxy.DialContextWithTimeoutFunc(timeout)
	}

	ports := candidateRealPlayPorts(port)
	var (
		conn      net.Conn
		cmdSeq    uint16
		loginMeta nvssLoginMeta
		lastErr   error
	)
	for i, p := range ports {
		if err := ctx.Err(); err != nil {
			return err
		}
		dl := effectiveDeadline(ctx, timeout)
		cc, seq, m, err := loginNVSS(ctx, dialFn, host, p, user, pass, dl)
		if err == nil {
			conn = cc
			cmdSeq = seq
			loginMeta = m
			lastErr = nil
			break
		}
		lastErr = err
		if errors.Is(err, ErrAuthFailed) || errors.Is(err, ErrAccountLocked) || ctx.Err() != nil {
			return err
		}
		if i+1 >= len(ports) {
			return err
		}
	}
	if lastErr != nil {
		return lastErr
	}
	defer func() { _ = conn.Close() }()
	fireAlarmReady(ctx)

	var (
		writeMu sync.Mutex
		hbErrMu sync.Mutex
		hbErr   error
	)
	hbInterval := nvssEventHeartbeatInterval
	if hbInterval <= 0 {
		hbInterval = defaultRealPlayHeartbeat
	}

	hbStop := make(chan struct{})
	hbDone := make(chan struct{})
	go func() {
		defer close(hbDone)
		ticker := time.NewTicker(hbInterval)
		defer ticker.Stop()
		for {
			select {
			case <-hbStop:
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
				writeMu.Lock()
				cmdSeq++
				if cmdSeq == 0 {
					cmdSeq = 1
				}
				pkt := encodeNVSSCmd(cmdSeq, nil)
				_ = conn.SetWriteDeadline(time.Now().Add(3 * time.Second))
				werr := writeAll(conn, pkt)
				_ = conn.SetWriteDeadline(time.Time{})
				writeMu.Unlock()
				if werr != nil {
					hbErrMu.Lock()
					hbErr = fmt.Errorf("tiandy nvss alarm heartbeat: %w", werr)
					hbErrMu.Unlock()
					_ = conn.SetReadDeadline(time.Now())
					return
				}
			}
		}
	}()

	stopCancel := context.AfterFunc(ctx, func() {
		_ = conn.SetDeadline(time.Now())
	})
	defer func() {
		stopCancel()
		close(hbStop)
		_ = conn.Close()
		<-hbDone
	}()

	br := loginMeta.br
	if br == nil {
		br = bufio.NewReaderSize(conn, 16*1024)
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		magic, body, rerr := readNVSSPacket(br)
		if rerr != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			hbErrMu.Lock()
			he := hbErr
			hbErrMu.Unlock()
			if he != nil {
				return he
			}
			return fmt.Errorf("tiandy nvss alarm read: %w", rerr)
		}
		if magic != nvssMagicCmd || len(body) == 0 {
			continue
		}
		for _, fields := range parseNVSSCommands(body) {
			if ev, ok := ParseNVSSAlarmLine(fields); ok {
				if emit != nil {
					emit(ev)
				}
			}
		}
	}
}

// SubscribeNVSSAlarms is a convenience method on Client that delegates to the
// package-level SubscribeNVSSAlarms using the client's host, SDK port,
// credentials, and DialContext.
func (c *Client) SubscribeNVSSAlarms(ctx context.Context, emit func(AlarmEvent)) error {
	if c == nil {
		return fmt.Errorf("tiandy: nil client: %w", ErrInvalidParam)
	}
	c.mu.Lock()
	host := c.host
	port := 0
	if c.port == DefaultSDKPort || c.port == FallbackSDKPort {
		port = c.port
	}
	user := c.user
	pass := c.pass
	dialFn := c.dialContext
	c.mu.Unlock()
	return SubscribeNVSSAlarms(ctx, host, port, user, pass, dialFn, emit)
}

// ParseNVSSAlarmLine parses one tab-delimited NVSS command line into an
// AlarmEvent when it contains the "INNER\tALARM\t<TYPE>..." sequence (with or
// without leading "<ip>\tIP" or "PROXY" prefixes).
func ParseNVSSAlarmLine(rawFields []string) (AlarmEvent, bool) {
	if len(rawFields) < 3 {
		return AlarmEvent{}, false
	}
	idx := -1
	for i := 0; i+2 < len(rawFields); i++ {
		if strings.EqualFold(strings.TrimSpace(rawFields[i]), "INNER") &&
			strings.EqualFold(strings.TrimSpace(rawFields[i+1]), "ALARM") {
			idx = i
			break
		}
	}
	if idx < 0 {
		return AlarmEvent{}, false
	}

	evType := strings.ToUpper(strings.TrimSpace(rawFields[idx+2]))
	if evType == "" {
		return AlarmEvent{}, false
	}

	ch := 0
	if idx+3 < len(rawFields) {
		if n, err := strconv.Atoi(strings.TrimSpace(rawFields[idx+3])); err == nil && n >= 0 {
			ch = n
		}
	}

	active := true
	if idx+4 < len(rawFields) {
		active = parseNVSSAlarmActive(rawFields[idx+4])
	}

	return AlarmEvent{
		Type:    evType,
		Channel: ch,
		Active:  active,
		RawLine: strings.Join(rawFields, "\t"),
		Time:    time.Now(),
	}, true
}

func parseNVSSAlarmActive(s string) bool {
	s = strings.ToLower(strings.TrimSpace(s))
	switch s {
	case "0", "false", "off", "stop", "end", "inactive", "clear":
		return false
	case "1", "true", "on", "start", "active":
		return true
	default:
		if n, err := strconv.Atoi(s); err == nil {
			return n != 0
		}
		return true
	}
}
