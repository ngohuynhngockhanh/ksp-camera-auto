package mcp

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eclipse/paho.mqtt.golang/packets"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/eventbus"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/mqttrelay"
)

type mcpFakeBrokerMsg struct {
	ClientID string
	Topic    string
	Payload  []byte
	QoS      byte
	Retain   bool
}

type mcpFakeBroker struct {
	ln            net.Listener
	addr          string
	requirePrefix string

	mu      sync.Mutex
	conns   map[net.Conn]struct{}
	msgs    []mcpFakeBrokerMsg
	closed  bool
	wg      sync.WaitGroup
}

func newMCPFakeBroker(t *testing.T, requirePrefix string) *mcpFakeBroker {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("fake broker listen: %v", err)
	}
	b := &mcpFakeBroker{
		ln:            ln,
		addr:          ln.Addr().String(),
		requirePrefix: requirePrefix,
		conns:         make(map[net.Conn]struct{}),
	}
	b.wg.Add(1)
	go b.acceptLoop()
	t.Cleanup(b.Close)
	return b
}

func (b *mcpFakeBroker) Close() {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.closed = true
	conns := make([]net.Conn, 0, len(b.conns))
	for c := range b.conns {
		conns = append(conns, c)
	}
	b.mu.Unlock()
	_ = b.ln.Close()
	for _, c := range conns {
		_ = c.Close()
	}
	b.wg.Wait()
}

func (b *mcpFakeBroker) acceptLoop() {
	defer b.wg.Done()
	for {
		conn, err := b.ln.Accept()
		if err != nil {
			return
		}
		b.mu.Lock()
		if b.closed {
			b.mu.Unlock()
			_ = conn.Close()
			return
		}
		b.conns[conn] = struct{}{}
		b.mu.Unlock()
		b.wg.Add(1)
		go b.handleConn(conn)
	}
}

func (b *mcpFakeBroker) handleConn(conn net.Conn) {
	defer b.wg.Done()
	defer func() {
		b.mu.Lock()
		delete(b.conns, conn)
		b.mu.Unlock()
		_ = conn.Close()
	}()
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	pkt, err := packets.ReadPacket(conn)
	if err != nil {
		return
	}
	cp, ok := pkt.(*packets.ConnectPacket)
	if !ok {
		return
	}
	ack := packets.NewControlPacket(packets.Connack).(*packets.ConnackPacket)
	ack.ReturnCode = packets.Accepted
	if b.requirePrefix != "" && !strings.HasPrefix(cp.ClientIdentifier, b.requirePrefix) {
		ack.ReturnCode = packets.ErrRefusedNotAuthorised
	}
	_ = conn.SetWriteDeadline(time.Now().Add(3 * time.Second))
	if err := ack.Write(conn); err != nil || ack.ReturnCode != packets.Accepted {
		return
	}
	for {
		_ = conn.SetReadDeadline(time.Now().Add(15 * time.Second))
		p, err := packets.ReadPacket(conn)
		if err != nil {
			return
		}
		switch m := p.(type) {
		case *packets.PublishPacket:
			b.mu.Lock()
			b.msgs = append(b.msgs, mcpFakeBrokerMsg{
				ClientID: cp.ClientIdentifier,
				Topic:    m.TopicName,
				Payload:  append([]byte(nil), m.Payload...),
				QoS:      m.Qos,
				Retain:   m.Retain,
			})
			b.mu.Unlock()
			if m.Qos == 1 {
				pa := packets.NewControlPacket(packets.Puback).(*packets.PubackPacket)
				pa.MessageID = m.MessageID
				_ = conn.SetWriteDeadline(time.Now().Add(3 * time.Second))
				_ = pa.Write(conn)
			}
		case *packets.PingreqPacket:
			pr := packets.NewControlPacket(packets.Pingresp).(*packets.PingrespPacket)
			_ = conn.SetWriteDeadline(time.Now().Add(3 * time.Second))
			_ = pr.Write(conn)
		case *packets.DisconnectPacket:
			return
		}
	}
}

func (b *mcpFakeBroker) waitForTopic(t *testing.T, topic string, timeout time.Duration) mcpFakeBrokerMsg {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		b.mu.Lock()
		for _, m := range b.msgs {
			if m.Topic == topic {
				b.mu.Unlock()
				return m
			}
		}
		b.mu.Unlock()
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for topic %q on fake broker", topic)
	return mcpFakeBrokerMsg{}
}

type testMCPMQTTRelayAdapter struct {
	mu      sync.Mutex
	mgr     *mqttrelay.Manager
	cfgPath string
	fbCfg   config.Config
}

func (a *testMCPMQTTRelayAdapter) GetConfig() config.MQTTConfig { return a.mgr.Config() }
func (a *testMCPMQTTRelayAdapter) UpdateConfig(fn func(cur config.MQTTConfig) (config.MQTTConfig, error)) (config.MQTTConfig, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	cur := a.mgr.Config()
	next, err := fn(cur)
	if err != nil {
		return cur, err
	}
	if a.cfgPath != "" {
		if err := config.SaveMQTTConfig(a.cfgPath, next, a.fbCfg); err != nil {
			return cur, err
		}
	}
	a.mgr.SetConfig(next, a.fbCfg.Events)
	return a.mgr.Config(), nil
}
func (a *testMCPMQTTRelayAdapter) Statuses() []mqttrelay.ProfileStatus { return a.mgr.Statuses() }
func (a *testMCPMQTTRelayAdapter) ProfileStatus(id string) (mqttrelay.ProfileStatus, bool) {
	return a.mgr.ProfileStatus(id)
}
func (a *testMCPMQTTRelayAdapter) ConnectedCount() (int, int) { return a.mgr.ConnectedCount() }
func (a *testMCPMQTTRelayAdapter) TestProfile(ctx context.Context, p config.MQTTProfile) mqttrelay.TestResult {
	return a.mgr.TestProfile(ctx, p)
}
func (a *testMCPMQTTRelayAdapter) PreviewEvent(p config.MQTTProfile, ev eventbus.Event, dev *config.Device) mqttrelay.PreviewResult {
	return a.mgr.PreviewEvent(p, ev, dev)
}
func (a *testMCPMQTTRelayAdapter) RecentMessages(profileID string, limit int) []mqttrelay.RecentMessage {
	return a.mgr.RecentMessages(profileID, limit)
}
func (a *testMCPMQTTRelayAdapter) PublishManual(ctx context.Context, profileID, topic string, payload []byte, qos byte, retain bool) error {
	return a.mgr.PublishManual(ctx, profileID, topic, payload, qos, retain)
}

func callMQTTMCPTool(t *testing.T, srv *Server, name string, args map[string]any) ToolResult {
	t.Helper()
	rawArgs, err := json.Marshal(args)
	if err != nil {
		t.Fatalf("marshal args: %v", err)
	}
	p, _ := json.Marshal(ToolCallParams{Name: name, Arguments: rawArgs})
	resp, isNotif := srv.ProcessRequest(context.Background(), JSONRPCRequest{
		JSONRPC: JSONRPCVersion,
		ID:      1,
		Method:  "tools/call",
		Params:  p,
	})
	if isNotif {
		t.Fatalf("unexpected notification for %s", name)
	}
	if resp.Error != nil {
		t.Fatalf("JSON-RPC error calling %s: %+v", name, resp.Error)
	}
	res, ok := resp.Result.(ToolResult)
	if !ok || len(res.Content) == 0 {
		t.Fatalf("unexpected ToolResult for %s: %#v", name, resp.Result)
	}
	return res
}

func TestMCPTools_MQTT_UnboundReturnsCleanError(t *testing.T) {
	_, _, srv := newTestSetup(t)
	for _, tc := range []struct {
		name string
		args map[string]any
	}{
		{"kspcam_mqtt_status", map[string]any{}},
		{"kspcam_mqtt_profiles", map[string]any{"action": "list"}},
		{"kspcam_mqtt_test", map[string]any{"profile_id": "p1"}},
		{"kspcam_mqtt_preview", map[string]any{"profile_id": "p1"}},
		{"kspcam_mqtt_recent", map[string]any{}},
		{"kspcam_mqtt_publish", map[string]any{"profile_id": "p1", "topic": "a/b", "payload": "hi"}},
	} {
		res := callMQTTMCPTool(t, srv, tc.name, tc.args)
		if !res.IsError || !strings.Contains(res.Content[0].Text, "mqtt relay not bound") {
			t.Fatalf("%s unbound expected error 'mqtt relay not bound', got: %+v", tc.name, res)
		}
	}
}

func TestMCPTools_MQTT_EndToEnd(t *testing.T) {
	t.Setenv("KSPCAM_KEY", "mcp-mqtt-test-key")
	const prefixSecret = "mcpsec77"
	broker := newMCPFakeBroker(t, prefixSecret)

	cfg, inv, srv := newTestSetup(t)
	cfg.Events.BoxID = "box_mcp_01"
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	if err := cfg.Save(cfgPath); err != nil {
		t.Fatalf("save initial config: %v", err)
	}

	mgr := mqttrelay.New(mqttrelay.Options{
		BoxID:        "box_mcp_01",
		Version:      "test",
		DeviceLookup: inv.Get,
		DeviceList:   inv.List,
	})
	mgr.SetConfig(cfg.MQTT, cfg.Events)
	mgr.Start()
	t.Cleanup(mgr.Close)

	adapter := &testMCPMQTTRelayAdapter{
		mgr:     mgr,
		cfgPath: cfgPath,
		fbCfg:   *cfg,
	}
	srv.SetMQTTRelay(adapter)

	// 1. kspcam_mqtt_profiles upsert with preset="inut_industrial" + secret encryption & masking.
	upRes := callMQTTMCPTool(t, srv, "kspcam_mqtt_profiles", map[string]any{
		"action":        "upsert",
		"preset":        "inut_industrial",
		"relay_enabled": true,
		"site":          "xuong_mcp",
		"spool_dir":     filepath.Join(t.TempDir(), "spool"),
		"profile": map[string]any{
			"id":               "inut-mcp",
			"name":             "iNut MCP Broker",
			"enabled":          true,
			"broker_url":       "tcp://" + broker.addr,
			"client_id_prefix": prefixSecret,
			"password":         "unused_secret_pass_88",
		},
	})
	if upRes.IsError {
		t.Fatalf("upsert failed: %s", upRes.Content[0].Text)
	}
	txt := upRes.Content[0].Text
	if strings.Contains(txt, prefixSecret) || strings.Contains(txt, "unused_secret_pass_88") {
		t.Fatalf("kspcam_mqtt_profiles upsert leaked secret: %s", txt)
	}
	if !strings.Contains(txt, `"client_id_prefix_set": true`) || !strings.Contains(txt, `"password_set": true`) {
		t.Fatalf("expected *_set flags in upsert output: %s", txt)
	}

	// Verify enc: persistence on disk.
	rawYAML, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read config.yaml: %v", err)
	}
	if strings.Contains(string(rawYAML), prefixSecret) || !strings.Contains(string(rawYAML), "enc:") {
		t.Fatalf("expected enc: secret on disk without plaintext:\n%s", string(rawYAML))
	}

	// Re-upsert omitting secrets -> secrets preserved!
	up2Res := callMQTTMCPTool(t, srv, "kspcam_mqtt_profiles", map[string]any{
		"action": "upsert",
		"profile": map[string]any{
			"id":               "inut-mcp",
			"name":             "iNut MCP Broker v2",
			"enabled":          true,
			"preset":           "inut_industrial",
			"broker_url":       "tcp://" + broker.addr,
			"auth_mode":        "client_id_prefix",
			"client_id_prefix": "",
			"password":         "***",
			"qos":              1,
			"topic_prefix":     "inut/cam",
			"payload_preset":   "industrial_flat",
			"emit_scalar_state": true,
		},
	})
	if up2Res.IsError {
		t.Fatalf("re-upsert failed: %s", up2Res.Content[0].Text)
	}

	// Wait for worker connection.
	deadline := time.Now().Add(5 * time.Second)
	connected := false
	for time.Now().Before(deadline) {
		if st, ok := mgr.ProfileStatus("inut-mcp"); ok && st.Connected {
			connected = true
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !connected {
		t.Fatalf("expected inut-mcp to connect; statuses=%+v", mgr.Statuses())
	}

	// 2. kspcam_mqtt_status
	stRes := callMQTTMCPTool(t, srv, "kspcam_mqtt_status", map[string]any{})
	if stRes.IsError {
		t.Fatalf("kspcam_mqtt_status failed: %s", stRes.Content[0].Text)
	}
	var stPayload struct {
		Enabled   bool                      `json:"enabled"`
		Site      string                    `json:"site"`
		Connected int                       `json:"connected"`
		Total     int                       `json:"total"`
		Profiles  []mqttrelay.ProfileStatus `json:"profiles"`
	}
	if err := json.Unmarshal([]byte(stRes.Content[0].Text), &stPayload); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	if !stPayload.Enabled || stPayload.Site != "xuong_mcp" || stPayload.Connected != 1 || stPayload.Total != 1 {
		t.Fatalf("unexpected mqtt status: %+v", stPayload)
	}

	// 3. kspcam_mqtt_profiles list
	listRes := callMQTTMCPTool(t, srv, "kspcam_mqtt_profiles", map[string]any{"action": "list"})
	if listRes.IsError || strings.Contains(listRes.Content[0].Text, prefixSecret) {
		t.Fatalf("list failed or leaked secret: %s", listRes.Content[0].Text)
	}

	// 4. kspcam_mqtt_test (by profile_id AND by draft hydrating stored secret)
	tRes := callMQTTMCPTool(t, srv, "kspcam_mqtt_test", map[string]any{"profile_id": "inut-mcp"})
	if tRes.IsError || strings.Contains(tRes.Content[0].Text, prefixSecret) {
		t.Fatalf("kspcam_mqtt_test failed or leaked secret: %s", tRes.Content[0].Text)
	}
	var tr mqttrelay.TestResult
	_ = json.Unmarshal([]byte(tRes.Content[0].Text), &tr)
	if !tr.OK || tr.ResolvedTopic == "" || !strings.Contains(tr.ResolvedClientIDMasked, "***") {
		t.Fatalf("unexpected test result: %+v", tr)
	}

	draftTestRes := callMQTTMCPTool(t, srv, "kspcam_mqtt_test", map[string]any{
		"profile_id": "inut-mcp",
		"profile": map[string]any{
			"id":               "inut-mcp",
			"broker_url":       "tcp://" + broker.addr,
			"auth_mode":        "client_id_prefix",
			"client_id_prefix": "",
		},
	})
	var dtr mqttrelay.TestResult
	_ = json.Unmarshal([]byte(draftTestRes.Content[0].Text), &dtr)
	if draftTestRes.IsError || !dtr.OK || strings.Contains(draftTestRes.Content[0].Text, prefixSecret) {
		t.Fatalf("draft test hydration failed: %s", draftTestRes.Content[0].Text)
	}

	// 5. kspcam_mqtt_preview
	prevRes := callMQTTMCPTool(t, srv, "kspcam_mqtt_preview", map[string]any{
		"profile_id": "inut-mcp",
		"sample_event": map[string]any{
			"device_id":  "cam-01",
			"vendor":     "seetong",
			"channel":    1,
			"event_type": "intrusion",
			"state":      "start",
		},
	})
	if prevRes.IsError {
		t.Fatalf("kspcam_mqtt_preview failed: %s", prevRes.Content[0].Text)
	}
	var pr mqttrelay.PreviewResult
	_ = json.Unmarshal([]byte(prevRes.Content[0].Text), &pr)
	if !pr.Matched || !strings.HasSuffix(pr.Topic, "/cam-01/intrusion") || pr.ScalarTopic != pr.Topic+"/state" {
		t.Fatalf("unexpected preview result: %+v", pr)
	}

	// 6. kspcam_mqtt_publish (valid JSON object payload, wildcard rejection, >64KB rejection, QoS 2 rejection)
	pubRes := callMQTTMCPTool(t, srv, "kspcam_mqtt_publish", map[string]any{
		"profile_id": "inut-mcp",
		"topic":      "inut/cam/xuong_mcp/diag",
		"payload":    map[string]any{"hello": "mcp", "ok": true},
		"qos":        1,
		"retain":     false,
	})
	if pubRes.IsError {
		t.Fatalf("kspcam_mqtt_publish failed: %s", pubRes.Content[0].Text)
	}
	gotMsg := broker.waitForTopic(t, "inut/cam/xuong_mcp/diag", 4*time.Second)
	if !strings.Contains(string(gotMsg.Payload), `"hello":"mcp"`) {
		t.Fatalf("unexpected published payload on broker: %s", string(gotMsg.Payload))
	}

	// Reject wildcard topic
	badTopic := callMQTTMCPTool(t, srv, "kspcam_mqtt_publish", map[string]any{
		"profile_id": "inut-mcp",
		"topic":      "inut/cam/+/diag",
		"payload":    "test",
	})
	if !badTopic.IsError {
		t.Fatalf("expected wildcard topic rejection")
	}

	// Reject oversized (>64KB) payload
	bigPayload := strings.Repeat("A", mqttrelay.MaxManualPublishBytes+10)
	badSize := callMQTTMCPTool(t, srv, "kspcam_mqtt_publish", map[string]any{
		"profile_id": "inut-mcp",
		"topic":      "inut/cam/size",
		"payload":    bigPayload,
	})
	if !badSize.IsError {
		t.Fatalf("expected oversized payload rejection")
	}

	// Reject QoS 2
	badQoS := callMQTTMCPTool(t, srv, "kspcam_mqtt_publish", map[string]any{
		"profile_id": "inut-mcp",
		"topic":      "inut/cam/qos",
		"payload":    "hi",
		"qos":        2,
	})
	if !badQoS.IsError {
		t.Fatalf("expected QoS 2 rejection")
	}

	// 7. kspcam_mqtt_recent
	recRes := callMQTTMCPTool(t, srv, "kspcam_mqtt_recent", map[string]any{
		"profile_id": "inut-mcp",
		"limit":      10,
	})
	if recRes.IsError {
		t.Fatalf("kspcam_mqtt_recent failed: %s", recRes.Content[0].Text)
	}
	var recentPayload struct {
		Messages []mqttrelay.RecentMessage `json:"messages"`
	}
	_ = json.Unmarshal([]byte(recRes.Content[0].Text), &recentPayload)
	if len(recentPayload.Messages) == 0 {
		t.Fatalf("expected >=1 recent message after kspcam_mqtt_publish")
	}

	// 8. kspcam_mqtt_profiles toggle -> disables profile while keeping secrets.
	togRes := callMQTTMCPTool(t, srv, "kspcam_mqtt_profiles", map[string]any{
		"action": "toggle",
		"id":     "inut-mcp",
	})
	if togRes.IsError || !strings.Contains(togRes.Content[0].Text, `"enabled": false`) || !strings.Contains(togRes.Content[0].Text, `"client_id_prefix_set": true`) {
		t.Fatalf("toggle failed: %s", togRes.Content[0].Text)
	}

	// 9. kspcam_mqtt_profiles delete
	delRes := callMQTTMCPTool(t, srv, "kspcam_mqtt_profiles", map[string]any{
		"action": "delete",
		"id":     "inut-mcp",
	})
	if delRes.IsError {
		t.Fatalf("delete failed: %s", delRes.Content[0].Text)
	}
	if len(mgr.Config().Profiles) != 0 {
		t.Fatalf("expected 0 profiles after delete, got %d", len(mgr.Config().Profiles))
	}
}
