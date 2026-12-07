package tvt

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"
)

const (
	maxTVTEventWSFrameBytes = 2 << 20 // 2 MiB safety cap
	tvtEventUnsubTimeout    = 500 * time.Millisecond
)

// tvtEventPingInterval controls WebSocket keepalive ping cadence during
// SubscribeAlarms. Package-level var so tests can exercise keepalive ticks quickly.
var tvtEventPingInterval = 20 * time.Second

// AlarmEvent represents one real-time alarm pushed by a TVT / Secuvision
// NVMS-9000 recorder or IP camera over its session WebSocket.
type AlarmEvent struct {
	Type       string         `json:"type"`                 // e.g. "motion", "tripwire", "perimeter", "diskFull", "videoloss"
	Status     string         `json:"status"`               // e.g. "start", "end", "pulse"
	Channel    int            `json:"channel"`              // 0-based channel index (-1 for system alarms)
	ChannelID  string         `json:"channelId,omitempty"`  // raw NVMS-9000 channel GUID or numeric id
	ObjectType string         `json:"objectType,omitempty"` // optional FW 1.4.10+ object filter ("person", "car", "motor")
	Raw        map[string]any `json:"raw,omitempty"`
	Time       time.Time      `json:"time"`
}

// SubscribeAlarms streams real-time NVMS-9000 alarms over the Web Admin
// session WebSocket (/requestWebsocketConnection?sessionID=...).
//
// Accounts that lack NVMS-9000 Web Admin privileges (such as field "rtsp"
// ONVIF-only accounts where /doLogin fails and ensureAuth falls back to ONVIF)
// immediately receive a wrapped ErrAuthorityDenied so callers can fall back
// cleanly to ONVIF PullPoint without attempting WebSocket connections.
type alarmReadyKey struct{}

// WithAlarmReady attaches an optional callback invoked by SubscribeAlarms only
// after NVMS-9000 WebSocket upgrade and /device/alarm/subscribe succeed.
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
		return fmt.Errorf("tvt SubscribeAlarms: nil client: %w", ErrInvalidParam)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	if err := c.ensureAuth(ctx); err != nil {
		return err
	}
	if c.IsONVIFOnly() || !c.IsXMLAuthed() {
		return fmt.Errorf("tvt SubscribeAlarms: web admin session required (ONVIF-only account): %w", ErrAuthorityDenied)
	}

	// Best-effort preload of channel GUID -> 0-based channel mapping before
	// entering the WebSocket streaming loop.
	c.mu.Lock()
	loaded := c.chIDLoaded
	c.mu.Unlock()
	if !loaded {
		c.loadChannelIDCache(ctx)
	}

	c.mu.Lock()
	sid := c.sessionID
	base := c.baseURL
	var transport http.RoundTripper
	if c.httpClient != nil {
		transport = c.httpClient.Transport
	}
	timeout := c.timeout
	c.mu.Unlock()

	if sid == "" {
		return fmt.Errorf("tvt SubscribeAlarms: %w: missing sessionID", ErrSessionTimeout)
	}
	if timeout <= 0 {
		timeout = defaultRealPlayTimeout
	}

	wsBase := base
	switch {
	case strings.HasPrefix(wsBase, "https://"):
		wsBase = "wss://" + strings.TrimPrefix(wsBase, "https://")
	case strings.HasPrefix(wsBase, "http://"):
		wsBase = "ws://" + strings.TrimPrefix(wsBase, "http://")
	default:
		wsBase = "ws://" + wsBase
	}
	wsURL := fmt.Sprintf("%s/requestWebsocketConnection?sessionID=%s",
		strings.TrimRight(wsBase, "/"), url.QueryEscape(sid))

	hsCtx, hsCancel := context.WithTimeout(ctx, timeout)
	defer hsCancel()

	headers := http.Header{}
	headers.Set("Cookie", "sessionId="+sid)
	wsHTTPClient := &http.Client{Transport: transport}

	conn, resp, err := websocket.Dial(hsCtx, wsURL, &websocket.DialOptions{
		HTTPClient: wsHTTPClient,
		HTTPHeader: headers,
	})
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if resp != nil {
			if resp.StatusCode == http.StatusForbidden {
				return fmt.Errorf("tvt SubscribeAlarms ws HTTP 403: %w", ErrAuthorityDenied)
			}
			if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusNotImplemented {
				return fmt.Errorf("tvt SubscribeAlarms ws HTTP %d: %w", resp.StatusCode, ErrUnsupported)
			}
		}
		return fmt.Errorf("tvt SubscribeAlarms ws dial: %w", err)
	}
	conn.SetReadLimit(maxTVTEventWSFrameBytes)

	// Wait for /device/create_connection#response (collecting any early alarm
	// notifications if the device pushes immediately after upgrade).
	earlyEvents, err := c.waitAlarmWSCreateConnection(hsCtx, conn)
	if err != nil {
		_ = conn.CloseNow()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}

	subReq, err := json.Marshal(map[string]any{
		"url": "/device/alarm/subscribe",
		"basic": map[string]any{
			"ver":   "1.0",
			"time":  time.Now().UnixMilli(),
			"id":    1,
			"nonce": randomNonce31(),
		},
		"data": map[string]any{
			"enable": true,
		},
	})
	if err != nil {
		_ = conn.CloseNow()
		return err
	}
	if err := conn.Write(hsCtx, websocket.MessageText, subReq); err != nil {
		_ = conn.CloseNow()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("tvt SubscribeAlarms write subscribe: %w", err)
	}
	fireAlarmReady(ctx)

	if emit != nil {
		for _, ev := range earlyEvents {
			emit(ev)
		}
	}

	// Background keepalive ping and graceful shutdown coordinator.
	// coder/websocket closes the underlying connection immediately if Read's
	// context cancels, so we keep a dedicated readCtx and — on caller ctx.Done() —
	// send /device/alarm/unsubscribe + StatusNormalClosure BEFORE cancelling readCtx.
	pingInterval := tvtEventPingInterval
	if pingInterval <= 0 {
		pingInterval = 20 * time.Second
	}
	readCtx, readCancel := context.WithCancel(context.Background())
	defer readCancel()

	shutdownStop := make(chan struct{})
	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
		ticker := time.NewTicker(pingInterval)
		defer ticker.Stop()
		for {
			select {
			case <-shutdownStop:
				return
			case <-ctx.Done():
				unsubCtx, unsubCancel := context.WithTimeout(context.Background(), tvtEventUnsubTimeout)
				unsubReq, _ := json.Marshal(map[string]any{
					"url":  "/device/alarm/unsubscribe",
					"data": map[string]any{"enable": false},
				})
				_ = conn.Write(unsubCtx, websocket.MessageText, unsubReq)
				unsubCancel()
				_ = conn.Close(websocket.StatusNormalClosure, "done")
				readCancel()
				return
			case <-ticker.C:
				pCtx, pCancel := context.WithTimeout(ctx, 3*time.Second)
				_ = conn.Ping(pCtx)
				pCancel()
			}
		}
	}()

	var loopErr error
	for {
		msgType, frame, rerr := conn.Read(readCtx)
		if rerr != nil {
			if ctx.Err() != nil {
				loopErr = ctx.Err()
			} else {
				loopErr = fmt.Errorf("tvt SubscribeAlarms ws read: %w", rerr)
			}
			break
		}
		if msgType != websocket.MessageText && msgType != websocket.MessageBinary {
			continue
		}
		trimmed := bytes.TrimSpace(frame)
		if len(trimmed) == 0 {
			continue
		}
		// Check explicit subscribe-response rejection (e.g. unsupported/no-permission).
		if err := checkTVTAlarmControlError(trimmed); err != nil {
			loopErr = err
			break
		}
		evs := c.parseTVTWSAlarmFrame(trimmed)
		if emit != nil {
			for _, ev := range evs {
				emit(ev)
			}
		}
	}

	close(shutdownStop)
	<-shutdownDone
	if !errors.Is(loopErr, context.Canceled) && !errors.Is(loopErr, context.DeadlineExceeded) {
		_ = conn.CloseNow()
	}
	return loopErr
}

func (c *Client) waitAlarmWSCreateConnection(ctx context.Context, conn *websocket.Conn) ([]AlarmEvent, error) {
	var early []AlarmEvent
	for i := 0; i < maxRealPlayHandshakeSkipped; i++ {
		msgType, raw, err := conn.Read(ctx)
		if err != nil {
			return early, fmt.Errorf("tvt SubscribeAlarms create_connection read: %w", err)
		}
		if msgType != websocket.MessageText {
			continue
		}
		var env previewControlEnvelope
		if json.Unmarshal(raw, &env) != nil {
			continue
		}
		if env.URL == "/device/create_connection#response" {
			if code, ok := parsePreviewCode(env.Data.Code); ok && code != 0 && code != 200 {
				return early, mapTVTAlarmWSCode("create_connection", code)
			}
			if code, ok := parsePreviewCode(env.Code); ok && code != 0 && code != 200 {
				return early, mapTVTAlarmWSCode("create_connection", code)
			}
			return early, nil
		}
		early = append(early, c.parseTVTWSAlarmFrame(raw)...)
	}
	return early, fmt.Errorf("tvt SubscribeAlarms: missing /device/create_connection#response")
}

func checkTVTAlarmControlError(raw []byte) error {
	if len(raw) == 0 || raw[0] != '{' {
		return nil
	}
	var env previewControlEnvelope
	if json.Unmarshal(raw, &env) != nil {
		return nil
	}
	if !strings.HasSuffix(env.URL, "#response") {
		return nil
	}
	if code, ok := parsePreviewCode(env.Data.Code); ok && code != 0 && code != 200 {
		return mapTVTAlarmWSCode(env.URL, code)
	}
	if code, ok := parsePreviewCode(env.Code); ok && code != 0 && code != 200 {
		return mapTVTAlarmWSCode(env.URL, code)
	}
	return nil
}

func mapTVTAlarmWSCode(action string, code int64) error {
	switch code {
	case 403, 536870953:
		return fmt.Errorf("tvt %s: %w (code=%d)", action, ErrAuthorityDenied, code)
	case 404, 405, 501:
		return fmt.Errorf("tvt %s: %w (code=%d)", action, ErrUnsupported, code)
	default:
		return mapPreviewError(action, code)
	}
}

func (c *Client) parseTVTWSAlarmFrame(raw []byte) []AlarmEvent {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil
	}
	if trimmed[0] == '<' {
		return c.parseTVTAlarmXML(trimmed)
	}
	if trimmed[0] != '{' {
		return nil
	}

	var top map[string]any
	if err := json.Unmarshal(trimmed, &top); err != nil {
		return nil
	}
	urlStr, _ := top["url"].(string)
	if strings.HasSuffix(urlStr, "#response") {
		return nil
	}

	now := time.Now()
	var out []AlarmEvent

	// Unwrap "data" envelope when present.
	if dataMap, ok := top["data"].(map[string]any); ok {
		for _, listKey := range []string{"alarms", "alarmList", "events", "list", "items"} {
			if arr, ok := dataMap[listKey].([]any); ok {
				for _, item := range arr {
					if m, ok := item.(map[string]any); ok {
						if ev, ok := c.decodeTVTAlarmMap(m, now); ok {
							out = append(out, ev)
						}
					}
				}
				if len(out) > 0 {
					return out
				}
			}
		}
		if ev, ok := c.decodeTVTAlarmMap(dataMap, now); ok {
			return []AlarmEvent{ev}
		}
	}

	if ev, ok := c.decodeTVTAlarmMap(top, now); ok {
		return []AlarmEvent{ev}
	}
	return nil
}

func (c *Client) decodeTVTAlarmMap(m map[string]any, fallbackTime time.Time) (AlarmEvent, bool) {
	evType := tvtFirstString(m, "alarmType", "alarm_type", "eventType", "event_type", "type")
	if evType == "" {
		return AlarmEvent{}, false
	}

	status := tvtFirstString(m, "status", "state", "action", "alarmStatus", "alarm_status")
	if status == "" {
		if active, ok := m["active"].(bool); ok {
			if active {
				status = "start"
			} else {
				status = "end"
			}
		} else {
			status = "start"
		}
	} else {
		status = normalizeTVTAlarmStatus(status)
	}

	chID := tvtFirstString(m, "chlId", "chl_id", "channelId", "channel_id", "channelGUID")
	ch0 := c.resolveTVTChannel0(chID, m)
	objType := tvtFirstString(m, "objectType", "object_type", "targetType", "target_type")

	evTime := fallbackTime
	if ts := tvtFirstString(m, "time", "alarmTime", "alarm_time", "timestamp"); ts != "" {
		for _, layout := range []string{time.RFC3339, "2006-01-02 15:04:05", "2006-01-02T15:04:05"} {
			if t, err := time.ParseInLocation(layout, ts, time.Local); err == nil {
				evTime = t
				break
			}
		}
	} else if f, ok := m["timestamp"].(float64); ok && f > 1_000_000_000 {
		if f > 1_000_000_000_000 {
			evTime = time.UnixMilli(int64(f))
		} else {
			evTime = time.Unix(int64(f), 0)
		}
	}

	return AlarmEvent{
		Type:       evType,
		Status:     status,
		Channel:    ch0,
		ChannelID:  chID,
		ObjectType: objType,
		Raw:        m,
		Time:       evTime,
	}, true
}

func (c *Client) parseTVTAlarmXML(raw []byte) []AlarmEvent {
	var doc struct {
		Items []struct {
			Type       string `xml:"alarmType"`
			EventType  string `xml:"eventType"`
			Status     string `xml:"status"`
			ChlID      string `xml:"chlId"`
			Channel    string `xml:"channel"`
			ObjectType string `xml:"objectType"`
			Time       string `xml:"time"`
		} `xml:"item"`
		Type       string `xml:"alarmType"`
		EventType  string `xml:"eventType"`
		Status     string `xml:"status"`
		ChlID      string `xml:"chlId"`
		Channel    string `xml:"channel"`
		ObjectType string `xml:"objectType"`
		Time       string `xml:"time"`
	}
	if err := xml.Unmarshal(raw, &doc); err != nil {
		return nil
	}
	now := time.Now()
	var out []AlarmEvent
	add := func(typ, evTyp, st, chID, chStr, obj, ts string) {
		t := strings.TrimSpace(typ)
		if t == "" {
			t = strings.TrimSpace(evTyp)
		}
		if t == "" {
			return
		}
		m := map[string]any{"alarmType": t}
		if chStr != "" {
			m["channel"] = chStr
		}
		evTime := now
		if ts != "" {
			for _, layout := range []string{time.RFC3339, "2006-01-02 15:04:05"} {
				if parsed, err := time.ParseInLocation(layout, strings.TrimSpace(ts), time.Local); err == nil {
					evTime = parsed
					break
				}
			}
		}
		out = append(out, AlarmEvent{
			Type:       t,
			Status:     normalizeTVTAlarmStatus(st),
			Channel:    c.resolveTVTChannel0(strings.TrimSpace(chID), m),
			ChannelID:  strings.TrimSpace(chID),
			ObjectType: strings.TrimSpace(obj),
			Raw:        m,
			Time:       evTime,
		})
	}
	if len(doc.Items) > 0 {
		for _, it := range doc.Items {
			add(it.Type, it.EventType, it.Status, it.ChlID, it.Channel, it.ObjectType, it.Time)
		}
		return out
	}
	add(doc.Type, doc.EventType, doc.Status, doc.ChlID, doc.Channel, doc.ObjectType, doc.Time)
	return out
}

func (c *Client) resolveTVTChannel0(chID string, m map[string]any) int {
	if chID != "" {
		c.mu.Lock()
		ch0, ok := c.idToCh0[chID]
		c.mu.Unlock()
		if ok {
			return ch0
		}
		if n, err := strconv.Atoi(chID); err == nil && n > 0 {
			return n - 1
		}
	}
	for _, k := range []string{"channel", "channelNo", "chlNo", "chlIndex"} {
		if v, ok := m[k]; ok {
			switch x := v.(type) {
			case float64:
				if int(x) > 0 {
					return int(x) - 1
				}
				return int(x)
			case string:
				if n, err := strconv.Atoi(strings.TrimSpace(x)); err == nil {
					if n > 0 {
						return n - 1
					}
					return n
				}
			}
		}
	}
	return -1
}

func normalizeTVTAlarmStatus(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "1", "true", "on", "start", "active", "begin", "alarm":
		return "start"
	case "0", "false", "off", "stop", "end", "inactive", "clear", "normal":
		return "end"
	default:
		return strings.ToLower(strings.TrimSpace(s))
	}
}

func tvtFirstString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k].(string); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
