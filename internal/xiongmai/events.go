package xiongmai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"
)

// Sofia binary TCP :34567 alarm subscription message IDs (live-verified on
// Xiongmai IPC and 32CH NVR hardware).
const (
	MsgGuardReq   uint16 = 1500 // GUARD_REQ
	MsgGuardRsp   uint16 = 1501 // GUARD_RSP (Ret=100)
	MsgUnguardReq uint16 = 1502 // UNGUARD_REQ
	MsgUnguardRsp uint16 = 1503 // UNGUARD_RSP
	MsgAlarmReq   uint16 = 1504 // ALARM_REQ (unsolicited AlarmInfo push)
)

const (
	defaultSofiaAlarmKeepAlive = 20 * time.Second
	sofiaUnguardTimeout        = 1500 * time.Millisecond
)

// sofiaAlarmKeepAliveOverride allows tests to speed up MsgKeepAliveReq ticks
// without altering the public SubscribeAlarms signature.
var sofiaAlarmKeepAliveOverride time.Duration

// AlarmEvent represents one unsolicited Sofia ALARM_REQ (1504) AlarmInfo
// notification from a Xiongmai / XMEye / iCSee IPC or NVR.
type AlarmEvent struct {
	Event     string         `json:"event"`               // e.g. "VideoMotion", "HumanDectionNVRNew", "VideoBlind", "StorageNotExist"
	Status    string         `json:"status"`              // e.g. "Start", "Stop"
	Channel   int            `json:"channel"`             // 0-based channel index
	StartTime string         `json:"startTime,omitempty"` // raw device timestamp string
	Ext       map[string]any `json:"ext,omitempty"`       // extra AlarmInfo fields (Descrip, ExtInfo, etc.)
	Time      time.Time      `json:"time"`
}

// SubscribeAlarms opens a dedicated Sofia TCP :34567 session using this
// Client's host, credentials, and DialContext, sends GUARD_REQ (1500) and
// verifies GUARD_RSP (1501, Ret=100), streams unsolicited ALARM_REQ (1504)
// AlarmInfo payloads to emit, sends periodic KeepAlive (1006) packets at
// AliveInterval (fallback 20s), and sends UNGUARD_REQ (1502) + Logout on ctx
// cancellation.
//
// Dedicated sessions are multi-session safe on Xiongmai IPCs and 32CH NVRs,
// so concurrent config/PTZ/RealPlay calls on the same device are unaffected.
type alarmReadyKey struct{}

// WithAlarmReady attaches an optional callback invoked by SubscribeAlarms only
// after Sofia login and GUARD_RSP (1501 Ret=100) succeed.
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

func (c *Client) SubscribeAlarms(ctx context.Context, emit func(AlarmEvent)) error {
	if c == nil {
		return errors.New("xiongmai: nil client")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	c.mu.Lock()
	host := c.host
	port := c.port
	user := c.username
	pass := c.password
	timeout := c.timeout
	dialFn := c.dialContext
	c.mu.Unlock()

	if port <= 0 || port == 80 || port == 443 {
		port = DefaultSofiaPort
	}
	if user == "" {
		user = "admin"
	}

	tr := NewSofiaTCPTransport(host, port, user, pass, timeout)
	if dialFn != nil {
		tr.SetDialContext(dialFn)
	}
	info, err := tr.Login(ctx)
	if err != nil {
		_ = tr.Close()
		return err
	}
	defer func() { _ = tr.Close() }()

	// Grab underlying socket/session state from this dedicated Sofia transport.
	tr.mu.Lock()
	conn := tr.conn
	sessID := tr.sessionID
	sessHex := tr.sessHex
	seq := tr.seq
	tr.mu.Unlock()
	if conn == nil {
		return ErrDialUnreachable
	}

	var writeMu sync.Mutex
	sendPacket := func(msgID uint16, payload map[string]any, writeTimeout time.Duration) error {
		rawJSON, merr := json.Marshal(payload)
		if merr != nil {
			return merr
		}
		body := append(rawJSON, '\n', 0x00)
		writeMu.Lock()
		curSeq := seq
		seq++
		pkt := encodeSofiaPacket(sessID, curSeq, msgID, body)
		if writeTimeout > 0 {
			_ = conn.SetWriteDeadline(time.Now().Add(writeTimeout))
		}
		_, werr := conn.Write(pkt)
		if writeTimeout > 0 {
			_ = conn.SetWriteDeadline(time.Time{})
		}
		writeMu.Unlock()
		return werr
	}

	// Step 1: Send GUARD_REQ (1500) and verify GUARD_RSP (1501 Ret=100).
	guardDL := time.Now().Add(timeout)
	if cdl, ok := ctx.Deadline(); ok && cdl.Before(guardDL) {
		guardDL = cdl
	}
	stopGuardCancel := context.AfterFunc(ctx, func() {
		_ = conn.SetDeadline(time.Now())
	})
	if err := sendPacket(MsgGuardReq, map[string]any{"Name": "", "SessionID": sessHex}, time.Until(guardDL)); err != nil {
		stopGuardCancel()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("xiongmai GUARD_REQ write: %w", err)
	}

	var earlyEvents []AlarmEvent
	guarded := false
	for !guarded {
		hdr, payload, rerr := readSofiaFullPacket(conn, guardDL)
		if rerr != nil {
			stopGuardCancel()
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("xiongmai GUARD_RSP read: %w", rerr)
		}
		switch hdr.MessageID {
		case MsgKeepAliveRsp:
			continue
		case MsgAlarmReq:
			if ev, ok := ParseAlarmInfo(payload); ok {
				earlyEvents = append(earlyEvents, ev)
			}
		case MsgGuardRsp:
			ret := extractRet(payload)
			if ret != 0 && !IsRetSuccess(ret) {
				stopGuardCancel()
				return &RetError{Op: "Guard", Ret: ret}
			}
			guarded = true
		}
	}
	stopGuardCancel()
	_ = conn.SetDeadline(time.Time{})
	fireAlarmReady(ctx)

	if emit != nil {
		for _, ev := range earlyEvents {
			emit(ev)
		}
	}

	// Step 2: Background KeepAlive (1006) writer every AliveInterval (fallback 20s).
	kaInterval := defaultSofiaAlarmKeepAlive
	if info != nil && info.AliveInterval > 0 {
		kaInterval = time.Duration(info.AliveInterval) * time.Second
	}
	if sofiaAlarmKeepAliveOverride > 0 {
		kaInterval = sofiaAlarmKeepAliveOverride
	}

	kaStop := make(chan struct{})
	kaDone := make(chan struct{})
	var (
		kaErrMu sync.Mutex
		kaErr   error
	)
	go func() {
		defer close(kaDone)
		ticker := time.NewTicker(kaInterval)
		defer ticker.Stop()
		for {
			select {
			case <-kaStop:
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
				werr := sendPacket(MsgKeepAliveReq, map[string]any{
					"Name":      "KeepAlive",
					"SessionID": sessHex,
				}, 3*time.Second)
				if werr != nil {
					kaErrMu.Lock()
					kaErr = fmt.Errorf("xiongmai alarm keepalive: %w", werr)
					kaErrMu.Unlock()
					_ = conn.SetReadDeadline(time.Now())
					return
				}
			}
		}
	}()

	stopCancel := context.AfterFunc(ctx, func() {
		_ = conn.SetReadDeadline(time.Now())
	})

	var loopErr error
	for {
		if ctx.Err() != nil {
			loopErr = ctx.Err()
			break
		}
		hdr, payload, rerr := readSofiaFullPacket(conn, time.Time{})
		if rerr != nil {
			if ctx.Err() != nil {
				loopErr = ctx.Err()
				break
			}
			kaErrMu.Lock()
			ke := kaErr
			kaErrMu.Unlock()
			if ke != nil {
				loopErr = ke
				break
			}
			loopErr = fmt.Errorf("xiongmai alarm read: %w", rerr)
			break
		}
		if hdr.MessageID == MsgKeepAliveRsp {
			continue
		}
		if hdr.MessageID == MsgAlarmReq {
			if ev, ok := ParseAlarmInfo(payload); ok && emit != nil {
				emit(ev)
			}
		}
	}

	stopCancel()
	close(kaStop)
	<-kaDone

	// Clear cancellation deadline and send clean UNGUARD_REQ (1502) before Close logs out.
	_ = conn.SetDeadline(time.Time{})
	if errors.Is(loopErr, context.Canceled) || errors.Is(loopErr, context.DeadlineExceeded) {
		_ = sendPacket(MsgUnguardReq, map[string]any{"Name": "", "SessionID": sessHex}, sofiaUnguardTimeout)
		// Synchronize seq back onto tr so Close()'s MsgLogoutReq uses the next sequence number.
		tr.mu.Lock()
		tr.seq = seq
		tr.mu.Unlock()
	}
	return loopErr
}

// readSofiaFullPacket reads one logical Sofia packet (reassembling multi-chunk
// TotalPacket > 1 responses) and decodes its JSON body into a map.
func readSofiaFullPacket(conn io.Reader, deadline time.Time) (sofiaHeader, map[string]any, error) {
	if c, ok := conn.(interface{ SetReadDeadline(time.Time) error }); ok {
		_ = c.SetReadDeadline(deadline)
	}
	var assembled bytes.Buffer
	var firstHdr sofiaHeader
	for {
		hdr, err := readSofiaHeader(conn)
		if err != nil {
			return sofiaHeader{}, nil, err
		}
		if hdr.DataLength > maxSofiaPayloadBytes {
			return hdr, nil, fmt.Errorf("xiongmai sofia payload too large (%d bytes)", hdr.DataLength)
		}
		chunk := make([]byte, hdr.DataLength)
		if hdr.DataLength > 0 {
			if _, err := io.ReadFull(conn, chunk); err != nil {
				return hdr, nil, err
			}
		}
		if assembled.Len() == 0 {
			firstHdr = hdr
		}
		assembled.Write(chunk)
		if hdr.TotalPacket <= 1 || int(hdr.CurPacket)+1 >= int(hdr.TotalPacket) {
			break
		}
	}
	clean := bytes.TrimRight(assembled.Bytes(), "\x00\r\n ")
	if len(clean) == 0 {
		return firstHdr, map[string]any{"Ret": RetOK}, nil
	}
	var out map[string]any
	if err := json.Unmarshal(clean, &out); err != nil {
		return firstHdr, nil, fmt.Errorf("xiongmai sofia decode msg=%d: %w", firstHdr.MessageID, err)
	}
	return firstHdr, out, nil
}

// ParseAlarmInfo decodes a Sofia ALARM_REQ (1504) JSON map (either wrapped
// under "AlarmInfo" or flat at top level) into an AlarmEvent.
func ParseAlarmInfo(payload map[string]any) (AlarmEvent, bool) {
	if len(payload) == 0 {
		return AlarmEvent{}, false
	}
	src := payload
	if nested, ok := payload["AlarmInfo"].(map[string]any); ok && len(nested) > 0 {
		src = nested
	}

	eventName := stringFieldAny(src, "Event", "event")
	status := stringFieldAny(src, "Status", "status")
	if eventName == "" && status == "" {
		return AlarmEvent{}, false
	}

	ch := intFieldAny(src, "Channel", "channel")
	startTime := stringFieldAny(src, "StartTime", "startTime", "Time")

	evTime := time.Now()
	if startTime != "" {
		for _, layout := range []string{"2006-01-02 15:04:05", time.RFC3339, "2006-01-02T15:04:05"} {
			if t, err := time.ParseInLocation(layout, startTime, time.Local); err == nil {
				evTime = t
				break
			}
		}
	}

	var ext map[string]any
	for k, v := range src {
		switch k {
		case "Event", "event", "Status", "status", "Channel", "channel", "StartTime", "startTime", "SessionID", "Name":
			continue
		default:
			if ext == nil {
				ext = make(map[string]any)
			}
			ext[k] = v
		}
	}

	return AlarmEvent{
		Event:     eventName,
		Status:    status,
		Channel:   ch,
		StartTime: startTime,
		Ext:       ext,
		Time:      evTime,
	}, true
}
