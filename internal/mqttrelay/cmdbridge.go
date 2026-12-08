package mqttrelay

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
)

const (
	cmdMaxConcurrency = 2
	cmdExecTimeout    = 8 * time.Second
)

// knownCommandActions is the strict built-in action catalog permitted by the
// Phase 3 opt-in 2-way Command Bridge.
var knownCommandActions = map[string]struct{}{
	"status":             {},
	"poll_now":           {},
	"snapshot":           {},
	"deterrence_trigger": {},
	"defense_arm":        {},
	"ptz_preset":         {},
}

// CommandEnvelope is the JSON payload accepted on <cmd_prefix>/<action>.
type CommandEnvelope struct {
	RequestID    string         `json:"request_id,omitempty"`
	ID           string         `json:"id,omitempty"`
	Action       string         `json:"action,omitempty"`
	DeviceID     string         `json:"device_id,omitempty"`
	Channel      int            `json:"channel,omitempty"`
	Params       map[string]any `json:"params,omitempty"`
	TS           int64          `json:"ts,omitempty"`
	TSISO        string         `json:"ts_iso,omitempty"`
	Nonce        string         `json:"nonce,omitempty"`
	Sig          string         `json:"sig,omitempty"`
}

// CommandAck is published to <cmd_prefix>/ack after processing a command.
type CommandAck struct {
	BoxID     string `json:"box_id"`
	RequestID string `json:"request_id,omitempty"`
	Action    string `json:"action"`
	DeviceID  string `json:"device_id,omitempty"`
	Channel   int    `json:"channel,omitempty"`
	OK        bool   `json:"ok"`
	Message   string `json:"message,omitempty"`
	Result    any    `json:"result,omitempty"`
	Error     string `json:"error,omitempty"`
	LatencyMS int64  `json:"latency_ms"`
	TS        int64  `json:"ts"`
	TSISO     string `json:"ts_iso"`
}

// SignCommand computes the canonical hex HMAC-SHA256 signature for an inbound
// command envelope when Commands.HMACSecret is configured.
func SignCommand(secret, requestID, action, deviceID string, channel int, ts int64) string {
	canonical := fmt.Sprintf("%s|%s|%s|%d|%d",
		strings.TrimSpace(requestID),
		strings.ToLower(strings.TrimSpace(action)),
		strings.TrimSpace(deviceID),
		channel,
		ts,
	)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(canonical))
	return hex.EncodeToString(mac.Sum(nil))
}

type commandBridge struct {
	profileID  string
	boxID      string
	cmdPrefix  string
	ackTopic   string
	allowed    map[string]struct{}
	hmacSecret string
	maxAge     time.Duration
	qos        byte

	handler   CommandHandler
	telemetry func() TelemetrySnapshot
	publishFn func(topic string, qos byte, retain bool, payload []byte)
	onAudit   func(entry CommandAuditEntry, executed bool)
	nowFn     func() time.Time

	sem      chan struct{}
	replayMu sync.Mutex
	seen     map[string]time.Time
}

func newCommandBridge(
	p config.MQTTProfile,
	boxID string,
	site string,
	handler CommandHandler,
	telemetry func() TelemetrySnapshot,
	publishFn func(topic string, qos byte, retain bool, payload []byte),
	onAudit func(entry CommandAuditEntry, executed bool),
	nowFn func() time.Time,
) *commandBridge {
	if !p.Commands.Enabled || len(p.Commands.AllowedActions) == 0 {
		return nil
	}
	allowed := make(map[string]struct{})
	for _, raw := range p.Commands.AllowedActions {
		a := strings.ToLower(strings.TrimSpace(raw))
		if _, known := knownCommandActions[a]; known {
			allowed[a] = struct{}{}
		}
	}
	if len(allowed) == 0 {
		return nil
	}

	prefix := resolveCommandPrefix(p, boxID, site)
	maxAgeSec := p.Commands.MaxAgeSec
	if maxAgeSec <= 0 {
		maxAgeSec = 60
	}
	qos := byte(p.QoS)
	if qos > 1 {
		qos = 1
	}

	return &commandBridge{
		profileID:  p.ID,
		boxID:      boxID,
		cmdPrefix:  prefix,
		ackTopic:   prefix + "/ack",
		allowed:    allowed,
		hmacSecret: decryptSecret(p.Commands.HMACSecret),
		maxAge:     time.Duration(maxAgeSec) * time.Second,
		qos:        qos,
		handler:    handler,
		telemetry:  telemetry,
		publishFn:  publishFn,
		onAudit:    onAudit,
		nowFn:      nowFn,
		sem:        make(chan struct{}, cmdMaxConcurrency),
		seen:       make(map[string]time.Time),
	}
}

func (cb *commandBridge) subscribeTopic() string {
	return cb.cmdPrefix + "/+"
}

func (cb *commandBridge) now() time.Time {
	if cb.nowFn != nil {
		return cb.nowFn().UTC()
	}
	return time.Now().UTC()
}

// handleMessage processes one inbound MQTT command message safely.
func (cb *commandBridge) handleMessage(ctx context.Context, msg mqtt.Message) {
	if msg == nil {
		return
	}
	topic := msg.Topic()
	// Ignore our own ACK topic if the broker echoes subscriptions on <cmd_prefix>/+.
	if topic == cb.ackTopic || strings.HasPrefix(topic, cb.cmdPrefix+"/snapshot/") {
		return
	}

	started := cb.now()
	topicAction := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(topic, cb.cmdPrefix+"/")))

	// 1. STRICT RETAIN DROP: immediately reject any retained command packet to
	//    prevent stale siren/PTZ/arm triggers upon reconnect.
	if msg.Retained() {
		cb.recordAudit(CommandAuditEntry{
			ProfileID: cb.profileID,
			TS:        started,
			Action:    topicAction,
			Topic:     topic,
			OK:        false,
			Error:     "retained command rejected",
		}, false)
		return
	}

	// 2. Parse JSON envelope (bounded size check).
	payload := msg.Payload()
	if len(payload) > 16*1024 {
		cb.rejectAndAck(started, "", topicAction, "", 0, topic, "command payload exceeds 16KB limit")
		return
	}

	var env CommandEnvelope
	if len(strings.TrimSpace(string(payload))) > 0 {
		if err := json.Unmarshal(payload, &env); err != nil {
			cb.rejectAndAck(started, "", topicAction, "", 0, topic, "invalid JSON command payload")
			return
		}
	}

	reqID := strings.TrimSpace(env.RequestID)
	if reqID == "" {
		reqID = strings.TrimSpace(env.ID)
	}

	action := strings.ToLower(strings.TrimSpace(env.Action))
	if action == "" {
		action = topicAction
	} else if topicAction != "" && !strings.Contains(topicAction, "/") && action != topicAction {
		cb.rejectAndAck(started, reqID, action, env.DeviceID, env.Channel, topic, "envelope action does not match topic action")
		return
	}

	// 3. Validate action allowlist (built-in catalog AND profile allowed_actions).
	if _, ok := cb.allowed[action]; !ok {
		cb.rejectAndAck(started, reqID, action, env.DeviceID, env.Channel, topic, fmt.Sprintf("action %q is not allowed", action))
		return
	}

	// 4. Enforce timestamp freshness (±MaxAgeSec).
	tsUnix := env.TS
	if tsUnix == 0 && strings.TrimSpace(env.TSISO) != "" {
		if parsed, err := time.Parse(time.RFC3339, strings.TrimSpace(env.TSISO)); err == nil {
			tsUnix = parsed.Unix()
		}
	}
	if tsUnix <= 0 {
		cb.rejectAndAck(started, reqID, action, env.DeviceID, env.Channel, topic, "missing command timestamp (ts)")
		return
	}
	cmdTime := time.Unix(tsUnix, 0).UTC()
	age := started.Sub(cmdTime)
	if age < 0 {
		age = -age
	}
	if age > cb.maxAge {
		cb.rejectAndAck(started, reqID, action, env.DeviceID, env.Channel, topic, fmt.Sprintf("command timestamp outside freshness window (%ds)", int(cb.maxAge.Seconds())))
		return
	}

	// 5. Optional HMAC-SHA256 verification.
	if cb.hmacSecret != "" {
		sig := strings.ToLower(strings.TrimSpace(env.Sig))
		if sig == "" {
			cb.rejectAndAck(started, reqID, action, env.DeviceID, env.Channel, topic, "missing HMAC signature (sig)")
			return
		}
		expected := SignCommand(cb.hmacSecret, reqID, action, env.DeviceID, env.Channel, tsUnix)
		if !hmac.Equal([]byte(sig), []byte(expected)) {
			cb.rejectAndAck(started, reqID, action, env.DeviceID, env.Channel, topic, "invalid HMAC signature")
			return
		}
	}

	// 6. Anti-replay check (within 2 * MaxAgeSec window).
	replayKey := cb.buildReplayKey(reqID, env.Nonce, action, env.DeviceID, env.Channel, tsUnix, payload)
	if !cb.markSeen(replayKey, started) {
		cb.rejectAndAck(started, reqID, action, env.DeviceID, env.Channel, topic, "duplicate replay command rejected")
		return
	}

	// 7. Bounded 2-slot concurrency semaphore (non-blocking).
	select {
	case cb.sem <- struct{}{}:
		defer func() { <-cb.sem }()
	default:
		cb.rejectAndAck(started, reqID, action, env.DeviceID, env.Channel, topic, "command concurrency limit reached")
		return
	}

	// 8. Execute command under 8-second timeout.
	execCtx, cancel := context.WithTimeout(ctx, cmdExecTimeout)
	defer cancel()

	req := CommandRequest{
		ProfileID: cb.profileID,
		RequestID: reqID,
		Action:    action,
		DeviceID:  strings.TrimSpace(env.DeviceID),
		Channel:   env.Channel,
		Params:    env.Params,
		Timestamp: cmdTime,
	}

	var (
		res CommandResult
		err error
	)
	if cb.handler != nil {
		res, err = cb.handler(execCtx, req)
	} else if action == "status" && cb.telemetry != nil {
		res = CommandResult{Data: cb.telemetry(), Message: "ok"}
	} else {
		err = fmt.Errorf("no command handler registered for action %q", action)
	}

	finished := cb.now()
	latencyMS := finished.Sub(started).Milliseconds()
	if latencyMS < 0 {
		latencyMS = 0
	}

	if err != nil {
		errMsg := redactSecrets(err.Error(), cb.hmacSecret)
		cb.sendAck(CommandAck{
			BoxID:     cb.boxID,
			RequestID: reqID,
			Action:    action,
			DeviceID:  req.DeviceID,
			Channel:   req.Channel,
			OK:        false,
			Error:     errMsg,
			LatencyMS: latencyMS,
			TS:        finished.Unix(),
			TSISO:     finished.Format(time.RFC3339),
		})
		cb.recordAudit(CommandAuditEntry{
			ProfileID: cb.profileID,
			TS:        finished,
			RequestID: reqID,
			Action:    action,
			DeviceID:  req.DeviceID,
			Channel:   req.Channel,
			Topic:     topic,
			OK:        false,
			Error:     errMsg,
			LatencyMS: latencyMS,
		}, true)
		return
	}

	// Optional snapshot binary delivery for "snapshot" action.
	if action == "snapshot" && len(res.SnapshotBytes) > 0 && cb.publishFn != nil {
		devSlug := sanitizeTopicSegment(req.DeviceID)
		if devSlug == "" {
			devSlug = "default"
		}
		snapTopic := cb.cmdPrefix + "/snapshot/" + devSlug
		if ValidateTopic(snapTopic) == nil {
			cb.publishFn(snapTopic, 0, false, res.SnapshotBytes)
		}
	}

	cb.sendAck(CommandAck{
		BoxID:     cb.boxID,
		RequestID: reqID,
		Action:    action,
		DeviceID:  req.DeviceID,
		Channel:   req.Channel,
		OK:        true,
		Message:   res.Message,
		Result:    res.Data,
		LatencyMS: latencyMS,
		TS:        finished.Unix(),
		TSISO:     finished.Format(time.RFC3339),
	})
	cb.recordAudit(CommandAuditEntry{
		ProfileID: cb.profileID,
		TS:        finished,
		RequestID: reqID,
		Action:    action,
		DeviceID:  req.DeviceID,
		Channel:   req.Channel,
		Topic:     topic,
		OK:        true,
		LatencyMS: latencyMS,
	}, true)
}

func (cb *commandBridge) buildReplayKey(reqID, nonce, action, deviceID string, channel int, ts int64, raw []byte) string {
	if reqID != "" || nonce != "" {
		return fmt.Sprintf("%s|%s|%s|%s|%d|%d", reqID, nonce, action, deviceID, channel, ts)
	}
	sum := sha256.Sum256(raw)
	return fmt.Sprintf("hash|%s|%d|%s", action, ts, hex.EncodeToString(sum[:12]))
}

func (cb *commandBridge) markSeen(key string, now time.Time) bool {
	cb.replayMu.Lock()
	defer cb.replayMu.Unlock()

	expiry := cb.maxAge * 2
	if expiry < time.Minute {
		expiry = time.Minute
	}
	if prev, ok := cb.seen[key]; ok && now.Sub(prev) < expiry {
		return false
	}
	if len(cb.seen) > 1024 {
		for k, ts := range cb.seen {
			if now.Sub(ts) >= expiry {
				delete(cb.seen, k)
			}
		}
	}
	cb.seen[key] = now
	return true
}

func (cb *commandBridge) rejectAndAck(ts time.Time, reqID, action, deviceID string, channel int, topic, reason string) {
	cb.sendAck(CommandAck{
		BoxID:     cb.boxID,
		RequestID: reqID,
		Action:    action,
		DeviceID:  deviceID,
		Channel:   channel,
		OK:        false,
		Error:     reason,
		TS:        ts.Unix(),
		TSISO:     ts.Format(time.RFC3339),
	})
	cb.recordAudit(CommandAuditEntry{
		ProfileID: cb.profileID,
		TS:        ts,
		RequestID: reqID,
		Action:    action,
		DeviceID:  deviceID,
		Channel:   channel,
		Topic:     topic,
		OK:        false,
		Error:     reason,
	}, false)
}

func (cb *commandBridge) sendAck(ack CommandAck) {
	if cb.publishFn == nil {
		return
	}
	data, err := json.Marshal(ack)
	if err != nil {
		return
	}
	cb.publishFn(cb.ackTopic, cb.qos, false, data)
}

func (cb *commandBridge) recordAudit(entry CommandAuditEntry, executed bool) {
	if cb.onAudit != nil {
		cb.onAudit(entry, executed)
	}
}
