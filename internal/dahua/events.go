package dahua

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"
)

// AlarmEvent represents one real-time event notification pushed by a Dahua,
// KBVision, or Imou device over DVRIP (:37777) eventManager.attach.
type AlarmEvent struct {
	Code   string         `json:"code"`
	Action string         `json:"action"` // e.g. "Start", "Stop", "Pulse"
	Index  int            `json:"index"`  // 0-based channel/alarm index
	Data   map[string]any `json:"data,omitempty"`
	Time   time.Time      `json:"time"`
}

// eventKeepAliveInterval controls how often SubscribeEvents writes a 32-byte
// DVRIP 0xa1 keepalive frame on the dedicated event socket. Package-level var
// so unit tests can exercise keepalive ticks quickly.
var eventKeepAliveInterval = 20 * time.Second

type eventReadyKey struct{}

// WithEventReady attaches an optional callback invoked by SubscribeEvents only
// after both eventManager.factory.instance and eventManager.attach succeed.
func WithEventReady(ctx context.Context, fn func()) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if fn == nil {
		return ctx
	}
	return context.WithValue(ctx, eventReadyKey{}, fn)
}

func fireEventReady(ctx context.Context) {
	if ctx == nil {
		return
	}
	if fn, ok := ctx.Value(eventReadyKey{}).(func()); ok && fn != nil {
		fn()
	}
}

const (
	eventDetachTimeout = 2 * time.Second
	eventSetupTimeout  = 8 * time.Second
)

// SubscribeEvents attaches to the device's DVRIP (:37777) event stream via
// eventManager.factory.instance -> eventManager.attach (defaulting to ["All"]
// when codes is empty), invokes emit for every unsolicited event notification,
// sends periodic 0xa1 DVRIP keepalive frames so the socket never idles out,
// and cleanly calls eventManager.detach + eventManager.destroy when ctx is
// cancelled.
//
// Because DVRIP event notifications share the underlying TCP stream with RPC
// replies, callers should open a dedicated Client via DialWithOptions (Dahua,
// KBVision, and Imou devices support multiple concurrent DVRIP sessions).
func (c *Client) SubscribeEvents(ctx context.Context, codes []string, emit func(AlarmEvent)) error {
	if c == nil || c.conn == nil {
		return net.ErrClosed
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	subCodes := normalizeEventCodes(codes)

	setupTimeout := c.timeout
	if setupTimeout <= 0 {
		setupTimeout = eventSetupTimeout
	}

	var writeMu sync.Mutex
	var earlyEvents []AlarmEvent

	// Step 1: eventManager.factory.instance -> acquire object handle.
	instResp, evs, err := c.eventCallRPC(ctx, &writeMu, "eventManager.factory.instance", nil, nil, setupTimeout)
	earlyEvents = append(earlyEvents, evs...)
	if err != nil {
		return fmt.Errorf("dahua eventManager.factory.instance: %w", err)
	}
	if !instResp.ok() {
		return fmt.Errorf("dahua eventManager.factory.instance failed: %s", eventRespErr(instResp))
	}
	var objID int64
	if err := json.Unmarshal(instResp.Result, &objID); err != nil || objID == 0 {
		return fmt.Errorf("dahua eventManager.factory.instance: invalid handle (result=%s)", strings.TrimSpace(string(instResp.Result)))
	}

	var sid int64
	attached := false

	// Always clean up the eventManager handle on exit when the socket is still usable.
	cleanup := func() {
		detachCtx, cancel := context.WithTimeout(context.Background(), eventDetachTimeout)
		defer cancel()
		if attached {
			detachParams := map[string]any{}
			if sid != 0 {
				detachParams["SID"] = sid
			} else {
				detachParams["codes"] = subCodes
			}
			_, _, _ = c.eventCallRPC(detachCtx, &writeMu, "eventManager.detach", detachParams, &objID, eventDetachTimeout)
		}
		_, _, _ = c.eventCallRPC(detachCtx, &writeMu, "eventManager.destroy", nil, &objID, eventDetachTimeout)
	}

	// Step 2: eventManager.attach with requested event codes (default ["All"]).
	attachResp, evs, err := c.eventCallRPC(ctx, &writeMu, "eventManager.attach", map[string]any{"codes": subCodes}, &objID, setupTimeout)
	earlyEvents = append(earlyEvents, evs...)
	if err != nil {
		if ctx.Err() != nil {
			cleanup()
			return ctx.Err()
		}
		cleanup()
		return fmt.Errorf("dahua eventManager.attach: %w", err)
	}
	if !attachResp.ok() {
		cleanup()
		return fmt.Errorf("dahua eventManager.attach failed: %s", eventRespErr(attachResp))
	}
	attached = true
	sid = extractEventSID(attachResp.Params)
	fireEventReady(ctx)

	if emit != nil {
		for _, ev := range earlyEvents {
			emit(ev)
		}
	}

	// Step 3: background periodic 0xa1 keepalive writer (writes only; the main
	// loop below is the sole reader on c.conn so there are no concurrent reads).
	kaInterval := eventKeepAliveInterval
	if kaInterval <= 0 {
		kaInterval = 20 * time.Second
	}
	kaStop := make(chan struct{})
	kaDone := make(chan struct{})
	var kaErrMu sync.Mutex
	var kaErr error

	go func() {
		defer close(kaDone)
		ticker := time.NewTicker(kaInterval)
		defer ticker.Stop()
		var ka [headerLen]byte
		ka[0] = 0xa1
		for {
			select {
			case <-kaStop:
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
				writeMu.Lock()
				_ = c.conn.SetWriteDeadline(time.Now().Add(3 * time.Second))
				_, werr := c.conn.Write(ka[:])
				_ = c.conn.SetWriteDeadline(time.Time{})
				writeMu.Unlock()
				if werr != nil {
					kaErrMu.Lock()
					kaErr = fmt.Errorf("dahua event keepalive write: %w", werr)
					kaErrMu.Unlock()
					// Wake the blocked reader immediately.
					_ = c.conn.SetReadDeadline(time.Now())
					return
				}
			}
		}
	}()

	stopCancel := bindContextCancel(ctx, func() {
		_ = c.conn.SetReadDeadline(time.Now())
	})

	var loopErr error
	for {
		if ctx.Err() != nil {
			loopErr = ctx.Err()
			break
		}
		hdr, body, rerr := c.readEventFrame(time.Time{})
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
			loopErr = fmt.Errorf("dahua event stream read: %w", rerr)
			break
		}
		if hdr[0] == 0xb1 || hdr[0] == 0x80 || hdr[0] == 0xa1 {
			continue
		}
		if hdr[0] != 0xf6 || len(body) == 0 {
			continue
		}
		jsonBody, _ := splitDVRIPJSONAndBinary(hdr[:], body)
		jsonBody = bytesTrimNull(jsonBody)
		if len(jsonBody) == 0 {
			continue
		}
		evs := parseDahuaEventFrame(jsonBody)
		if emit != nil {
			for _, ev := range evs {
				emit(ev)
			}
		}
	}

	stopCancel()
	close(kaStop)
	<-kaDone

	// Clear any cancellation deadline before sending detach + destroy.
	_ = c.conn.SetDeadline(time.Time{})
	if errors.Is(loopErr, context.Canceled) || errors.Is(loopErr, context.DeadlineExceeded) {
		cleanup()
	}
	return loopErr
}

func normalizeEventCodes(codes []string) []string {
	out := make([]string, 0, len(codes))
	for _, code := range codes {
		if trimmed := strings.TrimSpace(code); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	if len(out) == 0 {
		return []string{"All"}
	}
	return out
}

func eventRespErr(r rpcResp) string {
	if msg := r.errMessage(); msg != "" {
		return msg
	}
	return fmt.Sprintf("result=%s", strings.TrimSpace(string(r.Result)))
}

func extractEventSID(raw json.RawMessage) int64 {
	if len(raw) == 0 {
		return 0
	}
	var obj map[string]any
	if json.Unmarshal(raw, &obj) != nil {
		return 0
	}
	for _, k := range []string{"SID", "sid", "Sid"} {
		if v, ok := obj[k]; ok {
			if n, ok := anyToInt64(v); ok {
				return n
			}
		}
	}
	return 0
}

// eventCallRPC sends one \xf6 JSON-RPC request under writeMu and reads frames
// until the response matching reqID arrives, capturing any interleaved event
// notifications that arrive before the RPC response.
func (c *Client) eventCallRPC(
	ctx context.Context,
	writeMu *sync.Mutex,
	method string,
	params any,
	object *int64,
	timeout time.Duration,
) (rpcResp, []AlarmEvent, error) {
	if err := ctx.Err(); err != nil {
		return rpcResp{}, nil, err
	}
	if timeout <= 0 {
		timeout = eventSetupTimeout
	}
	dl := time.Now().Add(timeout)
	if cdl, ok := ctx.Deadline(); ok && cdl.Before(dl) {
		dl = cdl
	}

	writeMu.Lock()
	c.id++
	reqID := c.id
	env := map[string]any{
		"method":  method,
		"params":  params, // explicit JSON null when nil — required by Dahua NVRs (e.g. DH-NVR4232-HDS2)
		"id":      reqID,
		"session": c.sessionID,
	}
	if object != nil {
		env["object"] = *object
	}
	payload, err := json.Marshal(env)
	if err != nil {
		writeMu.Unlock()
		return rpcResp{}, nil, err
	}
	frame := make([]byte, headerLen+len(payload))
	binary.BigEndian.PutUint32(frame[0:4], 0xf6000000)
	binary.LittleEndian.PutUint32(frame[4:8], uint32(len(payload)))
	binary.LittleEndian.PutUint32(frame[8:12], reqID)
	binary.LittleEndian.PutUint32(frame[16:20], uint32(len(payload)))
	binary.LittleEndian.PutUint32(frame[24:28], c.sessionID)
	copy(frame[headerLen:], payload)

	stopWrite := bindContextCancel(ctx, func() {
		_ = c.conn.SetWriteDeadline(time.Now())
	})
	_ = c.conn.SetWriteDeadline(dl)
	_, werr := c.conn.Write(frame)
	_ = c.conn.SetWriteDeadline(time.Time{})
	stopWrite()
	writeMu.Unlock()

	if werr != nil {
		if ctx.Err() != nil {
			return rpcResp{}, nil, ctx.Err()
		}
		return rpcResp{}, nil, fmt.Errorf("write %s: %w", method, werr)
	}

	stopRead := bindContextCancel(ctx, func() {
		_ = c.conn.SetReadDeadline(time.Now())
	})
	defer func() {
		stopRead()
		_ = c.conn.SetReadDeadline(time.Time{})
	}()

	var early []AlarmEvent
	for {
		hdr, body, rerr := c.readEventFrame(dl)
		if rerr != nil {
			if ctx.Err() != nil {
				return rpcResp{}, early, ctx.Err()
			}
			return rpcResp{}, early, rerr
		}
		if hdr[0] == 0xb1 || hdr[0] == 0x80 || hdr[0] == 0xa1 {
			continue
		}
		if hdr[0] != 0xf6 {
			continue
		}
		jsonBody, binData := splitDVRIPJSONAndBinary(hdr[:], body)
		jsonBody = bytesTrimNull(jsonBody)
		if len(jsonBody) == 0 {
			continue
		}

		// Check if this \xf6 packet is an unsolicited push notification rather
		// than the reply to our RPC request.
		var probe struct {
			Method string `json:"method"`
			ID     int    `json:"id"`
		}
		if json.Unmarshal(jsonBody, &probe) == nil && probe.Method != "" && uint32(probe.ID) != reqID {
			early = append(early, parseDahuaEventFrame(jsonBody)...)
			continue
		}

		var resp rpcResp
		if err := json.Unmarshal(jsonBody, &resp); err != nil {
			return rpcResp{}, early, fmt.Errorf("decode %s response: %w (raw: %.200s)", method, err, jsonBody)
		}
		resp.Binary = binData
		if uint32(resp.ID) == reqID || resp.ID == 0 {
			return resp, early, nil
		}
	}
}

// readEventFrame reads a complete DVRIP frame (including fragmented \xf6 JSON
// continuations) using deadline (zero time means no read deadline).
func (c *Client) readEventFrame(deadline time.Time) ([headerLen]byte, []byte, error) {
	var hdr [headerLen]byte
	_ = c.conn.SetReadDeadline(deadline)
	if _, err := io.ReadFull(c.conn, hdr[:]); err != nil {
		return hdr, nil, fmt.Errorf("read header: %w", err)
	}
	chunk := binary.LittleEndian.Uint32(hdr[4:8])
	if chunk == 0 {
		return hdr, nil, nil
	}
	if chunk > maxFrame {
		return hdr, nil, fmt.Errorf("frame too large: chunk=%d", chunk)
	}
	payload := make([]byte, chunk)
	if _, err := io.ReadFull(c.conn, payload); err != nil {
		return hdr, nil, fmt.Errorf("read payload: %w", err)
	}
	if hdr[0] == 0xf6 {
		jsonLen := binary.LittleEndian.Uint32(hdr[16:20])
		binLen := binary.LittleEndian.Uint32(hdr[20:24])
		if jsonLen > maxFrame || binLen > maxFrame || uint64(jsonLen)+uint64(binLen) > maxFrame {
			return hdr, nil, fmt.Errorf("json frame too large: jsonLen=%d binLen=%d", jsonLen, binLen)
		}
		total := jsonLen + binLen
		for uint32(len(payload)) < total {
			contDL := deadline
			if contDL.IsZero() {
				contDL = time.Now().Add(5 * time.Second)
			}
			_ = c.conn.SetReadDeadline(contDL)
			var ch [headerLen]byte
			if _, err := io.ReadFull(c.conn, ch[:]); err != nil {
				return hdr, nil, fmt.Errorf("read continuation header: %w", err)
			}
			cn := binary.LittleEndian.Uint32(ch[4:8])
			if cn == 0 {
				break
			}
			if cn > maxFrame || uint32(len(payload))+cn > maxFrame {
				return hdr, nil, fmt.Errorf("continuation frame too large: %d", cn)
			}
			p := make([]byte, cn)
			if _, err := io.ReadFull(c.conn, p); err != nil {
				return hdr, nil, fmt.Errorf("read continuation payload: %w", err)
			}
			payload = append(payload, p...)
		}
	}
	return hdr, payload, nil
}

// parseDahuaEventFrame decodes unsolicited Dahua DVRIP event notifications
// (client.notifyEventStream / eventManager.notify) in both batch eventList and
// single-object params forms.
func parseDahuaEventFrame(jsonBody []byte) []AlarmEvent {
	var env struct {
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
	}
	if err := json.Unmarshal(jsonBody, &env); err != nil {
		return nil
	}
	if len(env.Params) == 0 {
		return nil
	}
	// Accept eventManager.notify, client.notifyEventStream, or any notify* method.
	lowMethod := strings.ToLower(strings.TrimSpace(env.Method))
	if lowMethod != "" && !strings.Contains(lowMethod, "notify") && !strings.Contains(lowMethod, "event") {
		return nil
	}

	var paramsObj map[string]any
	if err := json.Unmarshal(env.Params, &paramsObj); err != nil || len(paramsObj) == 0 {
		return nil
	}

	now := time.Now()
	var out []AlarmEvent

	// Batch form: params.eventList / params.EventList / params.events
	for _, listKey := range []string{"eventList", "EventList", "events", "Events"} {
		if rawList, ok := paramsObj[listKey].([]any); ok {
			for _, item := range rawList {
				if m, ok := item.(map[string]any); ok {
					if ev, ok := decodeDahuaEventMap(m, now); ok {
						out = append(out, ev)
					}
				}
			}
			if len(out) > 0 {
				return out
			}
		}
	}

	// Single-event form: params itself has Code / Action / Index / Data.
	if ev, ok := decodeDahuaEventMap(paramsObj, now); ok {
		out = append(out, ev)
	}
	return out
}

func decodeDahuaEventMap(m map[string]any, fallbackTime time.Time) (AlarmEvent, bool) {
	code := firstString(m, "Code", "code")
	action := firstString(m, "Action", "action")
	if code == "" && action == "" {
		return AlarmEvent{}, false
	}

	idx := 0
	for _, k := range []string{"Index", "index", "Channel", "channel"} {
		if v, ok := m[k]; ok {
			if n, ok := anyToInt64(v); ok {
				idx = int(n)
				break
			}
		}
	}

	var data map[string]any
	for _, k := range []string{"Data", "data"} {
		if dm, ok := m[k].(map[string]any); ok {
			data = dm
			break
		}
	}

	evTime := parseDahuaEventTime(m, data, fallbackTime)
	return AlarmEvent{
		Code:   code,
		Action: action,
		Index:  idx,
		Data:   data,
		Time:   evTime,
	}, true
}

func parseDahuaEventTime(m, data map[string]any, fallback time.Time) time.Time {
	sources := []map[string]any{m, data}
	for _, src := range sources {
		if src == nil {
			continue
		}
		for _, k := range []string{"UTC", "utc", "Time", "time", "RealUTC"} {
			v, ok := src[k]
			if !ok {
				continue
			}
			if n, ok := anyToInt64(v); ok && n > 1_000_000_000 {
				if n > 1_000_000_000_000 {
					return time.UnixMilli(n)
				}
				return time.Unix(n, 0)
			}
			if s, ok := v.(string); ok {
				if t, ok := parseFlexibleTimestamp(s); ok {
					return t
				}
			}
		}
	}
	return fallback
}

func parseFlexibleTimestamp(s string) (time.Time, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, false
	}
	for _, layout := range []string{
		time.RFC3339,
		time.RFC3339Nano,
		"2006-01-02 15:04:05",
		"2006-01-02T15:04:05",
	} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

func firstString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if s, ok := m[k].(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

func anyToInt64(v any) (int64, bool) {
	switch x := v.(type) {
	case float64:
		return int64(x), true
	case int:
		return int64(x), true
	case int64:
		return x, true
	case json.Number:
		n, err := x.Int64()
		return n, err == nil
	case string:
		n, err := strconv.ParseInt(strings.TrimSpace(x), 10, 64)
		return n, err == nil
	default:
		return 0, false
	}
}
