package mqttrelay

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
)

func TestCommandBridgeRetainedDropAllowlistHMACReplayConcurrencyAckAndAudit(t *testing.T) {
	broker := newFakeMQTTBroker(t, fakeBrokerConfig{})
	const hmacSecret = "cmd-bridge-super-secret-hmac"
	const cmdPrefix = "inut/cam/site1/box-cmd/cmd"
	const ackTopic = cmdPrefix + "/ack"

	var (
		handlerCalls atomic.Int32
		slowBlockCh  = make(chan struct{})
		slowStarted  = make(chan struct{}, 4)
		mu           sync.Mutex
		seenActions  []string
	)
	fakeJPEG := []byte{0xff, 0xd8, 0xff, 0xe0, 0x01, 0x02, 0xff, 0xd9}

	mgr := New(Options{
		BoxID: "box-cmd",
		CommandHandler: func(ctx context.Context, req CommandRequest) (CommandResult, error) {
			handlerCalls.Add(1)
			mu.Lock()
			seenActions = append(seenActions, req.Action+":"+req.RequestID)
			mu.Unlock()

			switch req.Action {
			case "snapshot":
				return CommandResult{
					Message:       "captured",
					Data:          map[string]any{"bytes": len(fakeJPEG)},
					SnapshotBytes: fakeJPEG,
				}, nil
			case "deterrence_trigger":
				slowStarted <- struct{}{}
				select {
				case <-slowBlockCh:
					return CommandResult{Message: "siren triggered"}, nil
				case <-ctx.Done():
					return CommandResult{}, ctx.Err()
				}
			default:
				return CommandResult{Message: "ok", Data: map[string]any{"action": req.Action}}, nil
			}
		},
	})
	mgr.backoffBase = 20 * time.Millisecond
	defer mgr.Close()

	mgr.SetConfig(config.MQTTConfig{
		Enabled: true,
		Site:    "site1",
		Profiles: []config.MQTTProfile{
			{
				ID:        "cmd-prof",
				Enabled:   true,
				Preset:    "inut_industrial",
				BrokerURL: broker.TCPURL(),
				QoS:       1,
				Commands: MQTTCommandConfigHelper(cmdPrefix, hmacSecret, []string{
					"status", "poll_now", "snapshot", "deterrence_trigger",
				}, 60),
			},
		},
	}, config.EventsConfig{})
	mgr.Start()

	waitUntil(t, 3*time.Second, "command bridge subscribed to <cmd_prefix>/+", func() bool {
		return broker.HasSubscriber(cmdPrefix + "/+")
	})

	nowTS := time.Now().UTC().Unix()
	makeEnv := func(reqID, action, devID string, ch int, ts int64, sign bool) []byte {
		env := CommandEnvelope{
			RequestID: reqID,
			Action:    action,
			DeviceID:  devID,
			Channel:   ch,
			TS:        ts,
		}
		if sign {
			env.Sig = SignCommand(hmacSecret, reqID, action, devID, ch, ts)
		}
		b, _ := json.Marshal(env)
		return b
	}

	findAck := func(reqID string) (CommandAck, bool) {
		for _, m := range broker.Messages() {
			if m.Topic != ackTopic {
				continue
			}
			var ack CommandAck
			if json.Unmarshal(m.Payload, &ack) == nil && ack.RequestID == reqID {
				return ack, true
			}
		}
		return CommandAck{}, false
	}

	// 1. RETAINED command MUST be dropped immediately (handler NEVER invoked!).
	broker.PublishFromBroker(cmdPrefix+"/status", makeEnv("req-retained", "status", "", 0, nowTS, true), 1, true)
	waitUntil(t, 2*time.Second, "retained drop recorded in audit", func() bool {
		for _, a := range mgr.CommandAudit("cmd-prof", 20) {
			if strings.Contains(a.Error, "retained") {
				return true
			}
		}
		return false
	})
	if handlerCalls.Load() != 0 {
		t.Fatalf("retained command invoked handler! calls=%d", handlerCalls.Load())
	}

	// 2. Disallowed action (ptz_preset not in profile AllowedActions) -> ACK error, handler NOT called.
	broker.PublishFromBroker(cmdPrefix+"/ptz_preset", makeEnv("req-disallowed", "ptz_preset", "cam-1", 1, nowTS, true), 1, false)
	waitUntil(t, 2*time.Second, "disallowed action ACK received", func() bool {
		ack, ok := findAck("req-disallowed")
		return ok && !ack.OK && strings.Contains(ack.Error, "not allowed")
	})

	// 3. Stale timestamp (> 60s old) -> rejected.
	broker.PublishFromBroker(cmdPrefix+"/status", makeEnv("req-stale", "status", "", 0, nowTS-120, true), 1, false)
	waitUntil(t, 2*time.Second, "stale timestamp ACK received", func() bool {
		ack, ok := findAck("req-stale")
		return ok && !ack.OK && strings.Contains(ack.Error, "freshness")
	})

	// 4. Invalid / missing HMAC signature -> rejected.
	broker.PublishFromBroker(cmdPrefix+"/status", makeEnv("req-nosig", "status", "", 0, nowTS, false), 1, false)
	waitUntil(t, 2*time.Second, "missing HMAC ACK received", func() bool {
		ack, ok := findAck("req-nosig")
		return ok && !ack.OK && strings.Contains(ack.Error, "HMAC")
	})
	badSigEnv := CommandEnvelope{RequestID: "req-badsig", Action: "status", TS: nowTS, Sig: "deadbeef"}
	badBytes, _ := json.Marshal(badSigEnv)
	broker.PublishFromBroker(cmdPrefix+"/status", badBytes, 1, false)
	waitUntil(t, 2*time.Second, "invalid HMAC ACK received", func() bool {
		ack, ok := findAck("req-badsig")
		return ok && !ack.OK && strings.Contains(ack.Error, "HMAC")
	})
	if handlerCalls.Load() != 0 {
		t.Fatalf("rejected commands should not have called handler, got %d", handlerCalls.Load())
	}

	// 5. Valid signed "snapshot" command -> executes handler, publishes JPEG to <cmd_prefix>/snapshot/<dev>, sends OK ACK!
	snapPayload := makeEnv("req-snap-1", "snapshot", "cam-gate:80", 1, nowTS, true)
	broker.PublishFromBroker(cmdPrefix+"/snapshot", snapPayload, 1, false)
	waitUntil(t, 2*time.Second, "snapshot ACK + binary JPEG received", func() bool {
		ack, ok := findAck("req-snap-1")
		if !ok || !ack.OK {
			return false
		}
		for _, m := range broker.Messages() {
			if m.Topic == cmdPrefix+"/snapshot/cam-gate_80" && bytes.Equal(m.Payload, fakeJPEG) && m.QoS == 0 && !m.Retain {
				return true
			}
		}
		return false
	})

	// 6. Replay of exact same signed command -> rejected!
	broker.PublishFromBroker(cmdPrefix+"/snapshot", snapPayload, 1, false)
	waitUntil(t, 2*time.Second, "replay rejection ACK received", func() bool {
		count := 0
		for _, m := range broker.Messages() {
			if m.Topic != ackTopic {
				continue
			}
			var ack CommandAck
			if json.Unmarshal(m.Payload, &ack) == nil && ack.RequestID == "req-snap-1" && !ack.OK && strings.Contains(ack.Error, "replay") {
				count++
			}
		}
		return count == 1
	})

	// 7. 2-slot concurrency semaphore: launch 2 slow commands -> 3rd concurrent command immediately rejected!
	broker.PublishFromBroker(cmdPrefix+"/deterrence_trigger", makeEnv("req-slow-1", "deterrence_trigger", "cam-1", 1, nowTS, true), 1, false)
	broker.PublishFromBroker(cmdPrefix+"/deterrence_trigger", makeEnv("req-slow-2", "deterrence_trigger", "cam-2", 1, nowTS, true), 1, false)
	for i := 0; i < 2; i++ {
		select {
		case <-slowStarted:
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for slow command #%d to start", i+1)
		}
	}
	broker.PublishFromBroker(cmdPrefix+"/deterrence_trigger", makeEnv("req-slow-3", "deterrence_trigger", "cam-3", 1, nowTS, true), 1, false)
	waitUntil(t, 2*time.Second, "3rd concurrent command rejected by 2-slot semaphore", func() bool {
		ack, ok := findAck("req-slow-3")
		return ok && !ack.OK && strings.Contains(ack.Error, "concurrency")
	})

	// Release slow commands -> both complete with OK ACKs.
	close(slowBlockCh)
	waitUntil(t, 2*time.Second, "both slow commands completed OK", func() bool {
		a1, ok1 := findAck("req-slow-1")
		a2, ok2 := findAck("req-slow-2")
		return ok1 && a1.OK && ok2 && a2.OK
	})

	// 8. Verify live metrics (CommandsExecuted == 3) and CommandAudit ring (capped at 50, newest-first).
	st, ok := mgr.ProfileStatus("cmd-prof")
	if !ok || st.CommandsExecuted != 3 || st.LastCmdAt.IsZero() {
		t.Fatalf("unexpected command status counters: %+v", st)
	}
	audit := mgr.CommandAudit("cmd-prof", 50)
	if len(audit) < 9 {
		t.Fatalf("expected >= 9 audit entries (drops + rejects + execs), got %d", len(audit))
	}
}

func TestCommandBridgeOptInDisabledByDefault(t *testing.T) {
	broker := newFakeMQTTBroker(t, fakeBrokerConfig{})
	const cmdPrefix = "inut/cam/site1/box-optin/cmd"

	mgr := New(Options{BoxID: "box-optin"})
	mgr.backoffBase = 20 * time.Millisecond
	defer mgr.Close()

	mgr.SetConfig(config.MQTTConfig{
		Enabled: true,
		Site:    "site1",
		Profiles: []config.MQTTProfile{
			{
				ID:        "no-cmd",
				Enabled:   true,
				Preset:    "inut_industrial",
				BrokerURL: broker.TCPURL(),
				Commands: config.MQTTCommandConfig{
					Enabled:        false, // Disabled -> MUST NOT subscribe!
					TopicPrefix:    cmdPrefix,
					AllowedActions: []string{"status"},
				},
			},
		},
	}, config.EventsConfig{})
	mgr.Start()

	waitUntil(t, 3*time.Second, "no-cmd profile connected", func() bool {
		c, _ := mgr.ConnectedCount()
		return c == 1
	})
	time.Sleep(60 * time.Millisecond)
	if broker.HasSubscriber(cmdPrefix + "/+") {
		t.Fatalf("command bridge subscribed despite Commands.Enabled == false")
	}
}

func MQTTCommandConfigHelper(prefix, secret string, allowed []string, maxAge int) config.MQTTCommandConfig {
	return config.MQTTCommandConfig{
		Enabled:        true,
		TopicPrefix:    prefix,
		AllowedActions: allowed,
		HMACSecret:     secret,
		MaxAgeSec:      maxAge,
	}
}
