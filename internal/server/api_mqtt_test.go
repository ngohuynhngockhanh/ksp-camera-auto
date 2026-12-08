package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eclipse/paho.mqtt.golang/packets"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/camera"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/eventbus"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/mqttrelay"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/raysharp"
)

// ============================================================================
// Pure-Go Fake MQTT v3.1.1 Broker for Server Integration Tests
// ============================================================================

type testBrokerMsg struct {
	ClientID string
	Topic    string
	Payload  []byte
	QoS      byte
	Retain   bool
}

type testBrokerClient struct {
	clientID string
	conn     net.Conn
	writeMu  sync.Mutex
	subs     []string
}

func (c *testBrokerClient) writePkt(p packets.ControlPacket) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_ = c.conn.SetWriteDeadline(time.Now().Add(3 * time.Second))
	return p.Write(c.conn)
}

type testMQTTBroker struct {
	ln            net.Listener
	addr          string
	requirePrefix string
	requireUser   string
	requirePass   string

	mu      sync.Mutex
	clients map[net.Conn]*testBrokerClient
	msgs    []testBrokerMsg
	subs    []string
	closed  bool
	wg      sync.WaitGroup
}

func newTestMQTTBroker(t *testing.T, requirePrefix, requireUser, requirePass string) *testMQTTBroker {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("fake broker listen: %v", err)
	}
	b := &testMQTTBroker{
		ln:            ln,
		addr:          ln.Addr().String(),
		requirePrefix: requirePrefix,
		requireUser:   requireUser,
		requirePass:   requirePass,
		clients:       make(map[net.Conn]*testBrokerClient),
	}
	b.wg.Add(1)
	go b.acceptLoop()
	t.Cleanup(b.Close)
	return b
}

func (b *testMQTTBroker) Close() {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.closed = true
	conns := make([]net.Conn, 0, len(b.clients))
	for c := range b.clients {
		conns = append(conns, c)
	}
	b.mu.Unlock()
	_ = b.ln.Close()
	for _, c := range conns {
		_ = c.Close()
	}
	b.wg.Wait()
}

func (b *testMQTTBroker) acceptLoop() {
	defer b.wg.Done()
	for {
		conn, err := b.ln.Accept()
		if err != nil {
			return
		}
		b.wg.Add(1)
		go b.handleConn(conn)
	}
}

func (b *testMQTTBroker) handleConn(conn net.Conn) {
	defer b.wg.Done()
	defer func() {
		b.mu.Lock()
		delete(b.clients, conn)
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
	if b.requireUser != "" && (cp.Username != b.requireUser || string(cp.Password) != b.requirePass) {
		ack.ReturnCode = packets.ErrRefusedNotAuthorised
	}
	cl := &testBrokerClient{clientID: cp.ClientIdentifier, conn: conn}
	if err := cl.writePkt(ack); err != nil || ack.ReturnCode != packets.Accepted {
		return
	}

	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.clients[conn] = cl
	b.mu.Unlock()

	for {
		_ = conn.SetReadDeadline(time.Now().Add(15 * time.Second))
		p, err := packets.ReadPacket(conn)
		if err != nil {
			return
		}
		switch m := p.(type) {
		case *packets.PublishPacket:
			msg := testBrokerMsg{
				ClientID: cl.clientID,
				Topic:    m.TopicName,
				Payload:  append([]byte(nil), m.Payload...),
				QoS:      m.Qos,
				Retain:   m.Retain,
			}
			b.mu.Lock()
			b.msgs = append(b.msgs, msg)
			b.mu.Unlock()
			if m.Qos == 1 {
				pa := packets.NewControlPacket(packets.Puback).(*packets.PubackPacket)
				pa.MessageID = m.MessageID
				_ = cl.writePkt(pa)
			}
		case *packets.SubscribePacket:
			b.mu.Lock()
			cl.subs = append(cl.subs, m.Topics...)
			b.subs = append(b.subs, m.Topics...)
			b.mu.Unlock()
			sa := packets.NewControlPacket(packets.Suback).(*packets.SubackPacket)
			sa.MessageID = m.MessageID
			sa.ReturnCodes = make([]byte, len(m.Topics))
			for i, q := range m.Qoss {
				if q > 1 {
					q = 1
				}
				sa.ReturnCodes[i] = q
			}
			_ = cl.writePkt(sa)
		case *packets.PingreqPacket:
			pr := packets.NewControlPacket(packets.Pingresp).(*packets.PingrespPacket)
			_ = cl.writePkt(pr)
		case *packets.DisconnectPacket:
			return
		}
	}
}

func (b *testMQTTBroker) messages() []testBrokerMsg {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]testBrokerMsg, len(b.msgs))
	copy(out, b.msgs)
	return out
}

func (b *testMQTTBroker) waitForMessage(t *testing.T, pred func(testBrokerMsg) bool, timeout time.Duration) testBrokerMsg {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		for _, m := range b.messages() {
			if pred(m) {
				return m
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for broker message (have %d msgs: %+v)", len(b.messages()), b.messages())
	return testBrokerMsg{}
}

func (b *testMQTTBroker) waitForSub(t *testing.T, filter string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		b.mu.Lock()
		for _, s := range b.subs {
			if s == filter {
				b.mu.Unlock()
				return
			}
		}
		b.mu.Unlock()
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for MQTT subscribe %q", filter)
}

func (b *testMQTTBroker) publishToAll(topic string, payload []byte, qos byte, retain bool) {
	b.mu.Lock()
	clients := make([]*testBrokerClient, 0, len(b.clients))
	for _, cl := range b.clients {
		clients = append(clients, cl)
	}
	b.mu.Unlock()

	for i, cl := range clients {
		pub := packets.NewControlPacket(packets.Publish).(*packets.PublishPacket)
		pub.TopicName = topic
		pub.Payload = append([]byte(nil), payload...)
		pub.Qos = qos
		pub.Retain = retain
		if qos > 0 {
			pub.MessageID = uint16(100 + i)
		}
		_ = cl.writePkt(pub)
	}
}

// ============================================================================
// Mock Camera for Phase 3 Command Bridge Tests
// ============================================================================

type mockMQTTCmdCamera struct {
	mu           sync.Mutex
	snapJPEG     []byte
	detTarget    string
	detEnable    bool
	detCh        int
	aiAbility    string
	aiChanges    map[string]any
	aiCh         int
	ptzCode      string
	ptzPreset    int
	ptzStart     bool
	ptzCh        int
	deterCalls   int
	defenseCalls int
	ptzCalls     int
}

func (m *mockMQTTCmdCamera) Probe(context.Context) ([]camera.StreamInfo, error) { return nil, nil }
func (m *mockMQTTCmdCamera) Apply(context.Context, camera.Profile, func(camera.StepResult)) []camera.StepResult {
	return nil
}
func (m *mockMQTTCmdCamera) ChangePassword(context.Context, string, string) error { return nil }
func (m *mockMQTTCmdCamera) Snapshot(context.Context, int, int) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]byte(nil), m.snapJPEG...), nil
}
func (m *mockMQTTCmdCamera) ChannelInfo(context.Context, int) (string, []string, []bool, bool, error) {
	return "Ch1", nil, nil, false, nil
}
func (m *mockMQTTCmdCamera) SetChannelName(context.Context, int, string) error { return nil }
func (m *mockMQTTCmdCamera) SetOSDLines(context.Context, int, []string, []bool) (int, error) {
	return 0, nil
}
func (m *mockMQTTCmdCamera) Close() error { return nil }

func (m *mockMQTTCmdCamera) GetDeterrence(context.Context, int) (camera.DeterrenceInfo, error) {
	return camera.DeterrenceInfo{Supported: true}, nil
}

func (m *mockMQTTCmdCamera) TriggerDeterrence(_ context.Context, ch int, target string, enable bool) (camera.DeterrenceInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.deterCalls++
	m.detCh = ch
	m.detTarget = target
	m.detEnable = enable
	return camera.DeterrenceInfo{
		Supported:        true,
		SupportedLight:   true,
		SupportedSpeaker: true,
		LightOn:          target == "white_light" && enable,
		SpeakerOn:        target == "speaker" && enable,
	}, nil
}

func (m *mockMQTTCmdCamera) GetChnSmart(context.Context) ([]raysharp.ChannelSmartSummary, error) {
	return nil, nil
}
func (m *mockMQTTCmdCamera) GetAISetting(context.Context, int, string) (map[string]any, map[string]any, error) {
	return map[string]any{}, map[string]any{}, nil
}
func (m *mockMQTTCmdCamera) SetAISetting(_ context.Context, ch int, ability string, changes map[string]any) (map[string]any, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.defenseCalls++
	m.aiCh = ch
	m.aiAbility = ability
	m.aiChanges = changes
	return changes, nil
}
func (m *mockMQTTCmdCamera) GetAIAlarmLinkage(context.Context, int, string) (map[string]any, error) {
	return map[string]any{}, nil
}
func (m *mockMQTTCmdCamera) SetAIAlarmLinkage(context.Context, int, string, map[string]any) (map[string]any, error) {
	return map[string]any{}, nil
}
func (m *mockMQTTCmdCamera) ConfigureEventPush(context.Context, bool, string, int, string) error {
	return nil
}

func (m *mockMQTTCmdCamera) PTZMove(_ context.Context, ch int, code string, speed int, start bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ptzCalls++
	m.ptzCh = ch
	m.ptzCode = code
	m.ptzPreset = speed
	m.ptzStart = start
	return nil
}

var (
	_ camera.Camera            = (*mockMQTTCmdCamera)(nil)
	_ camera.DeterrenceManager = (*mockMQTTCmdCamera)(nil)
	_ camera.AIConfig          = (*mockMQTTCmdCamera)(nil)
	_ camera.PTZControl        = (*mockMQTTCmdCamera)(nil)
)

// ============================================================================
// Tests
// ============================================================================

func TestMQTTAPI_RBACAndViewerRedaction(t *testing.T) {
	srv, _, adminCookie, viewerCookie := newEventsV2TestServer(t, false)
	h := srv.Handler()

	const (
		secPass   = "BrokerPass_VerySecret_11"
		secPrefix = "PrefixSecret_22"
		secAPI    = "DCSecretAPI_33"
		secHMAC   = "CmdHMACSecret_44"
	)

	// 1. Unauthenticated requests get 401 on all 7 MQTT endpoints.
	for _, tc := range []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/api/mqtt/profiles", ""},
		{http.MethodPost, "/api/mqtt/profiles", `{}`},
		{http.MethodDelete, "/api/mqtt/profiles?id=p1", ""},
		{http.MethodPost, "/api/mqtt/config", `{}`},
		{http.MethodPost, "/api/mqtt/test", `{}`},
		{http.MethodPost, "/api/mqtt/preview", `{}`},
		{http.MethodPost, "/api/mqtt/profiles/reconnect", `{}`},
		{http.MethodPost, "/api/mqtt/profiles/flush-spool", `{}`},
		{http.MethodGet, "/api/mqtt/recent", ""},
	} {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		req.Header.Set("Accept", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("unauth %s %s expected 401, got %d (%s)", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}

	// 2. Admin saves a profile carrying all 4 secrets.
	createBody, _ := json.Marshal(map[string]any{
		"profile": map[string]any{
			"id":               "sec-broker",
			"name":             "Secret Broker",
			"enabled":          false,
			"preset":           "inut_industrial",
			"broker_url":       "tcp://10.99.88.77:1993",
			"auth_mode":        "client_id_prefix",
			"client_id_prefix": secPrefix,
			"username":         "hidden_user",
			"password":         secPass,
			"station_name":     "station_x",
			"api_secret":       secAPI,
			"commands": map[string]any{
				"enabled":         false,
				"hmac_secret":     secHMAC,
				"allowed_actions": []string{"status"},
			},
		},
	})
	req := httptest.NewRequest(http.MethodPost, "/api/mqtt/profiles", bytes.NewReader(createBody))
	req.AddCookie(adminCookie)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin POST /api/mqtt/profiles failed: %d %s", rec.Code, rec.Body.String())
	}

	// 3. Viewer is 403 Forbidden on every mutating or admin-diagnostic endpoint.
	for _, tc := range []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodPost, "/api/mqtt/profiles", `{"profile":{"id":"x","broker_url":"tcp://127.0.0.1:1883"}}`},
		{http.MethodDelete, "/api/mqtt/profiles?id=sec-broker", ""},
		{http.MethodPost, "/api/mqtt/config", `{"enabled":true}`},
		{http.MethodPost, "/api/mqtt/test", `{"profile_id":"sec-broker"}`},
		{http.MethodPost, "/api/mqtt/preview", `{"profile_id":"sec-broker"}`},
		{http.MethodPost, "/api/mqtt/profiles/reconnect", `{"id":"sec-broker"}`},
		{http.MethodPost, "/api/mqtt/profiles/flush-spool", `{"id":"sec-broker"}`},
		{http.MethodGet, "/api/mqtt/recent", ""},
	} {
		vReq := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		vReq.AddCookie(viewerCookie)
		vRec := httptest.NewRecorder()
		h.ServeHTTP(vRec, vReq)
		if vRec.Code != http.StatusForbidden {
			t.Fatalf("viewer %s %s expected 403, got %d (%s)", tc.method, tc.path, vRec.Code, vRec.Body.String())
		}
	}

	// 4. Viewer CAN call GET /api/mqtt/profiles, but receives strictly redacted status-only data.
	vReq := httptest.NewRequest(http.MethodGet, "/api/mqtt/profiles", nil)
	vReq.AddCookie(viewerCookie)
	vRec := httptest.NewRecorder()
	h.ServeHTTP(vRec, vReq)
	if vRec.Code != http.StatusOK {
		t.Fatalf("viewer GET /api/mqtt/profiles expected 200, got %d (%s)", vRec.Code, vRec.Body.String())
	}
	vBody := vRec.Body.String()
	for _, forbidden := range []string{secPass, secPrefix, secAPI, secHMAC, "10.99.88.77", "hidden_user", "spool_dir", "station_x"} {
		if strings.Contains(vBody, forbidden) {
			t.Fatalf("viewer GET /api/mqtt/profiles leaked sensitive field %q in body: %s", forbidden, vBody)
		}
	}
	var viewerResp struct {
		Redacted bool `json:"redacted"`
		Profiles []struct {
			ID     string `json:"id"`
			Status struct {
				State string `json:"state"`
			} `json:"status"`
		} `json:"profiles"`
	}
	if err := json.Unmarshal(vRec.Body.Bytes(), &viewerResp); err != nil {
		t.Fatalf("decode viewer response: %v", err)
	}
	if !viewerResp.Redacted || len(viewerResp.Profiles) != 1 || viewerResp.Profiles[0].ID != "sec-broker" {
		t.Fatalf("unexpected viewer response: %+v", viewerResp)
	}
}

func TestMQTTAPI_ConfigCRUD_SecretPreservation_AndEncPersistence(t *testing.T) {
	srv, cfgPath, adminCookie, _ := newEventsV2TestServer(t, false)
	h := srv.Handler()

	spoolDir := filepath.Join(t.TempDir(), "mqtt-spool")
	const (
		secPass   = "SuperSecretPass_AA11"
		secPrefix = "PrefixToken_BB22"
		secAPI    = "DCAPISecret_CC33"
		secHMAC   = "HMACSigningKey_DD44"
	)

	// 1. Update global MQTT config via POST /api/mqtt/config.
	cfgBody, _ := json.Marshal(map[string]any{
		"enabled":   true,
		"site":      "xuong_a",
		"spool_dir": spoolDir,
	})
	req := httptest.NewRequest(http.MethodPost, "/api/mqtt/config", bytes.NewReader(cfgBody))
	req.AddCookie(adminCookie)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/mqtt/config failed: %d %s", rec.Code, rec.Body.String())
	}
	var cfgResp struct {
		OK       bool   `json:"ok"`
		Enabled  bool   `json:"enabled"`
		Site     string `json:"site"`
		SpoolDir string `json:"spool_dir"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &cfgResp); err != nil {
		t.Fatalf("decode /api/mqtt/config response: %v", err)
	}
	if !cfgResp.OK || !cfgResp.Enabled || cfgResp.Site != "xuong_a" || cfgResp.SpoolDir != spoolDir {
		t.Fatalf("unexpected /api/mqtt/config response: %+v", cfgResp)
	}

	// 2. Upsert profile (wrapped {profile: ...}) with all 4 secrets.
	p1Body, _ := json.Marshal(map[string]any{
		"profile": map[string]any{
			"id":                "inut-main",
			"name":              "iNut Main",
			"enabled":           false,
			"preset":            "inut_industrial",
			"broker_url":        "tcp://127.0.0.1:1993",
			"auth_mode":         "client_id_prefix",
			"client_id_prefix":  secPrefix,
			"username":          "u1",
			"password":          secPass,
			"station_name":      "st1",
			"api_secret":        secAPI,
			"payload_preset":    "industrial_flat",
			"emit_scalar_state": true,
			"commands": map[string]any{
				"enabled":         false,
				"hmac_secret":     secHMAC,
				"allowed_actions": []string{"status"},
			},
		},
	})
	upReq := httptest.NewRequest(http.MethodPost, "/api/mqtt/profiles", bytes.NewReader(p1Body))
	upReq.AddCookie(adminCookie)
	upRec := httptest.NewRecorder()
	h.ServeHTTP(upRec, upReq)
	if upRec.Code != http.StatusOK {
		t.Fatalf("POST /api/mqtt/profiles failed: %d %s", upRec.Code, upRec.Body.String())
	}
	for _, sec := range []string{secPass, secPrefix, secAPI, secHMAC} {
		if strings.Contains(upRec.Body.String(), sec) {
			t.Fatalf("POST /api/mqtt/profiles leaked secret %q!", sec)
		}
	}
	var upResp struct {
		OK      bool `json:"ok"`
		Profile struct {
			ID                string `json:"id"`
			Password          string `json:"password"`
			ClientIDPrefix    string `json:"client_id_prefix"`
			APISecret         string `json:"api_secret"`
			PasswordSet       bool   `json:"password_set"`
			ClientIDPrefixSet bool   `json:"client_id_prefix_set"`
			APISecretSet      bool   `json:"api_secret_set"`
			HMACSecretSet     bool   `json:"hmac_secret_set"`
			Commands          struct {
				HMACSecret    string `json:"hmac_secret"`
				HMACSecretSet bool   `json:"hmac_secret_set"`
			} `json:"commands"`
		} `json:"profile"`
	}
	if err := json.Unmarshal(upRec.Body.Bytes(), &upResp); err != nil {
		t.Fatalf("decode upsert response: %v", err)
	}
	if !upResp.OK || upResp.Profile.Password != "" || upResp.Profile.ClientIDPrefix != "" ||
		upResp.Profile.APISecret != "" || upResp.Profile.Commands.HMACSecret != "" ||
		!upResp.Profile.PasswordSet || !upResp.Profile.ClientIDPrefixSet ||
		!upResp.Profile.APISecretSet || !upResp.Profile.HMACSecretSet || !upResp.Profile.Commands.HMACSecretSet {
		t.Fatalf("unexpected masked profile response: %+v", upResp)
	}

	// 3. Verify config.yaml on disk uses enc: ciphertexts and preserved unrelated keys.
	rawYAML, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read config.yaml: %v", err)
	}
	yamlStr := string(rawYAML)
	if !strings.Contains(yamlStr, "custom_preserved: \"keep-me-intact\"") && !strings.Contains(yamlStr, "keep-me-intact") {
		t.Fatalf("SaveMQTTConfig clobbered unrelated YAML key:\n%s", yamlStr)
	}
	for _, sec := range []string{secPass, secPrefix, secAPI, secHMAC} {
		if strings.Contains(yamlStr, sec) {
			t.Fatalf("config.yaml stored plaintext secret %q!\n%s", sec, yamlStr)
		}
	}
	if strings.Count(yamlStr, "enc:") < 4 {
		t.Fatalf("expected >=4 enc: encrypted fields in config.yaml:\n%s", yamlStr)
	}

	// 4. Re-save profile via flat JSON omitting/masking secrets -> all 4 secrets preserved!
	flatBody, _ := json.Marshal(map[string]any{
		"id":               "inut-main",
		"name":             "iNut Main Renamed",
		"enabled":          false,
		"preset":           "inut_industrial",
		"broker_url":       "tcp://127.0.0.1:1993",
		"auth_mode":        "client_id_prefix",
		"client_id_prefix": "",
		"password":         "***",
		"api_secret":       "",
		"commands": map[string]any{
			"enabled":     false,
			"hmac_secret": "***",
		},
	})
	up2Req := httptest.NewRequest(http.MethodPost, "/api/mqtt/profiles", bytes.NewReader(flatBody))
	up2Req.AddCookie(adminCookie)
	up2Rec := httptest.NewRecorder()
	h.ServeHTTP(up2Rec, up2Req)
	if up2Rec.Code != http.StatusOK {
		t.Fatalf("flat re-save failed: %d %s", up2Rec.Code, up2Rec.Body.String())
	}

	// Reload from disk via config.Load and assert decrypted secrets survived intact!
	reloaded, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("config.Load after re-save: %v", err)
	}
	if len(reloaded.MQTT.Profiles) != 1 {
		t.Fatalf("expected 1 profile on disk, got %d", len(reloaded.MQTT.Profiles))
	}
	got := reloaded.MQTT.Profiles[0]
	if got.Name != "iNut Main Renamed" || got.Password != secPass || got.ClientIDPrefix != secPrefix ||
		got.APISecret != secAPI || got.Commands.HMACSecret != secHMAC {
		t.Fatalf("preserved secrets mismatch after flat re-save: %+v", got)
	}

	// 5. Validation error on invalid profile returns 400 and never leaks secret.
	badBody, _ := json.Marshal(map[string]any{
		"profile": map[string]any{
			"id":        "bad-one",
			"broker_url": "ftp://invalid-scheme:1234",
			"auth_mode": "standard",
			"password":  "LeakCheckPassword999",
		},
	})
	badReq := httptest.NewRequest(http.MethodPost, "/api/mqtt/profiles", bytes.NewReader(badBody))
	badReq.AddCookie(adminCookie)
	badRec := httptest.NewRecorder()
	h.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid broker_url, got %d (%s)", badRec.Code, badRec.Body.String())
	}
	if strings.Contains(badRec.Body.String(), "LeakCheckPassword999") {
		t.Fatalf("validation error leaked password: %s", badRec.Body.String())
	}

	// 6. Delete profile via JSON body {id} and verify removal.
	delReq := httptest.NewRequest(http.MethodDelete, "/api/mqtt/profiles", strings.NewReader(`{"id":"inut-main"}`))
	delReq.AddCookie(adminCookie)
	delRec := httptest.NewRecorder()
	h.ServeHTTP(delRec, delReq)
	if delRec.Code != http.StatusOK {
		t.Fatalf("DELETE /api/mqtt/profiles failed: %d %s", delRec.Code, delRec.Body.String())
	}
	// Second delete -> 404.
	del2Req := httptest.NewRequest(http.MethodDelete, "/api/mqtt/profiles?id=inut-main", nil)
	del2Req.AddCookie(adminCookie)
	del2Rec := httptest.NewRecorder()
	h.ServeHTTP(del2Rec, del2Req)
	if del2Rec.Code != http.StatusNotFound {
		t.Fatalf("second DELETE expected 404, got %d", del2Rec.Code)
	}
}

func TestMQTTAPI_TestProfile_Preview_Reconnect_FlushSpool_Recent_AndTestSink(t *testing.T) {
	const prefixSecret = "inutsec99"
	broker := newTestMQTTBroker(t, prefixSecret, "", "")
	srv, _, adminCookie, _ := newEventsV2TestServer(t, true)
	h := srv.Handler()

	// Enable master relay + add profile connected to fake local broker.
	upBody, _ := json.Marshal(map[string]any{
		"enabled":   true,
		"site":      "nha_may_1",
		"spool_dir": filepath.Join(t.TempDir(), "spool"),
		"profile": map[string]any{
			"id":                "ind-1",
			"name":              "Industrial Local Test",
			"enabled":           true,
			"preset":            "inut_industrial",
			"broker_url":        "tcp://" + broker.addr,
			"auth_mode":         "client_id_prefix",
			"client_id_prefix":  prefixSecret,
			"qos":               1,
			"topic_prefix":      "inut/cam",
			"topic_template":    "{prefix}/{site}/{box_id}/{device_id}/{canonical_type}",
			"payload_preset":    "industrial_flat",
			"emit_scalar_state": true,
			"snapshot_policy":   "url_only",
			"spool_enabled":     true,
		},
	})
	upReq := httptest.NewRequest(http.MethodPost, "/api/mqtt/profiles", bytes.NewReader(upBody))
	upReq.AddCookie(adminCookie)
	upRec := httptest.NewRecorder()
	h.ServeHTTP(upRec, upReq)
	if upRec.Code != http.StatusOK {
		t.Fatalf("upsert active profile failed: %d %s", upRec.Code, upRec.Body.String())
	}

	// Wait until worker connects.
	deadline := time.Now().Add(5 * time.Second)
	connected := false
	for time.Now().Before(deadline) {
		if st, ok := srv.mqttRelay.ProfileStatus("ind-1"); ok && st.Connected {
			connected = true
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !connected {
		t.Fatalf("expected ind-1 worker to connect; status=%+v", srv.mqttRelay.Statuses())
	}

	// 1. POST /api/mqtt/test by profile_id -> succeeds without leaking prefixSecret.
	testReq := httptest.NewRequest(http.MethodPost, "/api/mqtt/test", strings.NewReader(`{"profile_id":"ind-1"}`))
	testReq.AddCookie(adminCookie)
	testRec := httptest.NewRecorder()
	h.ServeHTTP(testRec, testReq)
	if testRec.Code != http.StatusOK {
		t.Fatalf("POST /api/mqtt/test failed: %d %s", testRec.Code, testRec.Body.String())
	}
	if strings.Contains(testRec.Body.String(), prefixSecret) {
		t.Fatalf("POST /api/mqtt/test leaked client_id_prefix secret: %s", testRec.Body.String())
	}
	var tr mqttrelay.TestResult
	if err := json.Unmarshal(testRec.Body.Bytes(), &tr); err != nil {
		t.Fatalf("decode test result: %v", err)
	}
	if !tr.OK || tr.ResolvedTopic == "" || tr.ScalarTopic == "" || !strings.Contains(tr.ResolvedClientIDMasked, "***") {
		t.Fatalf("unexpected test result: %+v", tr)
	}

	// 2. POST /api/mqtt/test with draft profile omitting secret + matching profile_id -> hydrates stored secret!
	draftBody, _ := json.Marshal(map[string]any{
		"profile_id": "ind-1",
		"profile": map[string]any{
			"id":               "ind-1",
			"broker_url":       "tcp://" + broker.addr,
			"auth_mode":        "client_id_prefix",
			"client_id_prefix": "",
			"qos":              1,
			"topic_prefix":     "inut/cam",
			"payload_preset":   "industrial_flat",
		},
	})
	dReq := httptest.NewRequest(http.MethodPost, "/api/mqtt/test", bytes.NewReader(draftBody))
	dReq.AddCookie(adminCookie)
	dRec := httptest.NewRecorder()
	h.ServeHTTP(dRec, dReq)
	if dRec.Code != http.StatusOK {
		t.Fatalf("draft test failed: %d %s", dRec.Code, dRec.Body.String())
	}
	var dtr mqttrelay.TestResult
	_ = json.Unmarshal(dRec.Body.Bytes(), &dtr)
	if !dtr.OK || strings.Contains(dRec.Body.String(), prefixSecret) {
		t.Fatalf("draft secret hydration test failed: %+v (raw=%s)", dtr, dRec.Body.String())
	}

	// 3. POST /api/mqtt/test with wrong secret -> ok:false and secret redacted.
	wrongBody, _ := json.Marshal(map[string]any{
		"profile": map[string]any{
			"id":               "wrong-test",
			"broker_url":       "tcp://" + broker.addr,
			"auth_mode":        "client_id_prefix",
			"client_id_prefix": "badprefix_secret777",
		},
	})
	wReq := httptest.NewRequest(http.MethodPost, "/api/mqtt/test", bytes.NewReader(wrongBody))
	wReq.AddCookie(adminCookie)
	wRec := httptest.NewRecorder()
	h.ServeHTTP(wRec, wReq)
	var wtr mqttrelay.TestResult
	_ = json.Unmarshal(wRec.Body.Bytes(), &wtr)
	if wtr.OK || wtr.Error == "" || strings.Contains(wRec.Body.String(), "badprefix_secret777") {
		t.Fatalf("expected failed auth test without secret leak, got: %+v", wtr)
	}

	// 4. POST /api/mqtt/preview (matched + unmatched route).
	prevBody, _ := json.Marshal(map[string]any{
		"profile": map[string]any{
			"id":                "prev-1",
			"topic_prefix":      "inut/cam",
			"topic_template":    "{prefix}/{site}/{box_id}/{device_id}/{canonical_type}",
			"payload_preset":    "industrial_flat",
			"emit_scalar_state": true,
			"routes": []map[string]any{
				{
					"name":        "Human Only",
					"enabled":     true,
					"event_types": []string{"human"},
				},
			},
		},
		"sample_event": map[string]any{
			"device_id":  "cam-gate",
			"vendor":     "dahua",
			"channel":    1,
			"event_type": "human",
			"state":      "start",
		},
	})
	pReq := httptest.NewRequest(http.MethodPost, "/api/mqtt/preview", bytes.NewReader(prevBody))
	pReq.AddCookie(adminCookie)
	pRec := httptest.NewRecorder()
	h.ServeHTTP(pRec, pReq)
	if pRec.Code != http.StatusOK {
		t.Fatalf("POST /api/mqtt/preview failed: %d %s", pRec.Code, pRec.Body.String())
	}
	var pr mqttrelay.PreviewResult
	_ = json.Unmarshal(pRec.Body.Bytes(), &pr)
	if !pr.Matched || pr.RuleName != "Human Only" || !strings.HasSuffix(pr.Topic, "/cam-gate/human") ||
		pr.ScalarTopic != pr.Topic+"/state" || pr.PayloadBytes == 0 {
		t.Fatalf("unexpected preview result: %+v", pr)
	}

	// Unmatched event preview (motion filtered out by Human Only route).
	prevUnmatch := strings.ReplaceAll(string(prevBody), `"human"`, `"motion"`)
	prevUnmatch = strings.Replace(prevUnmatch, `"event_types":["motion"]`, `"event_types":["human"]`, 1)
	puReq := httptest.NewRequest(http.MethodPost, "/api/mqtt/preview", strings.NewReader(prevUnmatch))
	puReq.AddCookie(adminCookie)
	puRec := httptest.NewRecorder()
	h.ServeHTTP(puRec, puReq)
	var pur mqttrelay.PreviewResult
	_ = json.Unmarshal(puRec.Body.Bytes(), &pur)
	if pur.Matched {
		t.Fatalf("expected motion event to be unmatched, got: %+v", pur)
	}

	// 5. Real EventBus publish -> broker receives JSON + /state AND GET /api/mqtt/recent records it!
	srv.events.Publish(eventbus.Event{
		DeviceID:   "cam-gate",
		DeviceName: "Gate Cam",
		Vendor:     "dahua",
		Host:       "192.168.1.50",
		Channel:    1,
		EventType:  eventbus.EventHuman,
		State:      eventbus.StateStart,
		Source:     "stream",
		Summary:    "Human detected at gate",
	})
	broker.waitForMessage(t, func(m testBrokerMsg) bool {
		return strings.HasSuffix(m.Topic, "/cam-gate/human/state") && string(m.Payload) == "1"
	}, 4*time.Second)

	recReq := httptest.NewRequest(http.MethodGet, "/api/mqtt/recent?profile_id=ind-1&limit=10", nil)
	recReq.AddCookie(adminCookie)
	recRec := httptest.NewRecorder()
	h.ServeHTTP(recRec, recReq)
	if recRec.Code != http.StatusOK {
		t.Fatalf("GET /api/mqtt/recent failed: %d %s", recRec.Code, recRec.Body.String())
	}
	var recentResp struct {
		Messages []mqttrelay.RecentMessage `json:"messages"`
	}
	_ = json.Unmarshal(recRec.Body.Bytes(), &recentResp)
	if len(recentResp.Messages) == 0 {
		t.Fatalf("expected recent MQTT messages after publish, got 0")
	}

	// 6. Reconnect & Flush-Spool endpoints (200 on active, 404 on unknown).
	for _, ep := range []string{"/api/mqtt/profiles/reconnect", "/api/mqtt/profiles/flush-spool"} {
		r1 := httptest.NewRequest(http.MethodPost, ep, strings.NewReader(`{"id":"ind-1"}`))
		r1.AddCookie(adminCookie)
		w1 := httptest.NewRecorder()
		h.ServeHTTP(w1, r1)
		if w1.Code != http.StatusOK {
			t.Fatalf("POST %s active expected 200, got %d (%s)", ep, w1.Code, w1.Body.String())
		}

		r2 := httptest.NewRequest(http.MethodPost, ep, strings.NewReader(`{"id":"does-not-exist"}`))
		r2.AddCookie(adminCookie)
		w2 := httptest.NewRecorder()
		h.ServeHTTP(w2, r2)
		if w2.Code != http.StatusNotFound {
			t.Fatalf("POST %s unknown expected 404, got %d", ep, w2.Code)
		}
	}

	// 7. POST /api/events/test-sink with sink="mqtt" (auto-picks enabled profile or explicit profile_id).
	for _, body := range []string{`{"sink":"mqtt"}`, `{"sink":"mqtt","profile_id":"ind-1"}`} {
		tsReq := httptest.NewRequest(http.MethodPost, "/api/events/test-sink", strings.NewReader(body))
		tsReq.AddCookie(adminCookie)
		tsRec := httptest.NewRecorder()
		h.ServeHTTP(tsRec, tsReq)
		if tsRec.Code != http.StatusOK {
			t.Fatalf("POST /api/events/test-sink %s failed: %d %s", body, tsRec.Code, tsRec.Body.String())
		}
		if strings.Contains(tsRec.Body.String(), prefixSecret) {
			t.Fatalf("test-sink mqtt leaked secret!")
		}
		var tsResp struct {
			OK        bool   `json:"ok"`
			ProfileID string `json:"profile_id"`
		}
		_ = json.Unmarshal(tsRec.Body.Bytes(), &tsResp)
		if !tsResp.OK || tsResp.ProfileID != "ind-1" {
			t.Fatalf("unexpected test-sink mqtt response for %s: %s", body, tsRec.Body.String())
		}
	}
}

func TestMQTTAPI_CameraTagsAndInventoryPublish(t *testing.T) {
	broker := newTestMQTTBroker(t, "", "", "")
	srv, _, adminCookie, _ := newEventsV2TestServer(t, false)
	h := srv.Handler()

	// Enable profile with publish_inventory=true.
	upBody, _ := json.Marshal(map[string]any{
		"enabled": true,
		"site":    "kho_b",
		"profile": map[string]any{
			"id":                "inv-broker",
			"name":              "Inventory Broker",
			"enabled":           true,
			"broker_url":        "tcp://" + broker.addr,
			"auth_mode":         "none",
			"topic_prefix":      "inut/cam",
			"publish_inventory": true,
		},
	})
	req := httptest.NewRequest(http.MethodPost, "/api/mqtt/profiles", bytes.NewReader(upBody))
	req.AddCookie(adminCookie)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("setup inventory profile failed: %d %s", rec.Code, rec.Body.String())
	}

	// Wait for initial retained inventory publish on connect.
	broker.waitForMessage(t, func(m testBrokerMsg) bool {
		return strings.HasSuffix(m.Topic, "/inventory") && m.Retain
	}, 4*time.Second)

	// 1. Add camera with optional tags via POST /api/cameras.
	camBody := `{
		"id": "cam-tag-1",
		"name": "Cổng Kho B",
		"host": "192.168.10.21",
		"port": 37777,
		"vendor": "dahua",
		"username": "admin",
		"password": "CamPasswordNeverInMQTT!",
		"tags": ["cong_chinh", "khu_b", "cong_chinh", "  "]
	}`
	cReq := httptest.NewRequest(http.MethodPost, "/api/cameras", strings.NewReader(camBody))
	cReq.AddCookie(adminCookie)
	cRec := httptest.NewRecorder()
	h.ServeHTTP(cRec, cReq)
	if cRec.Code != http.StatusOK {
		t.Fatalf("POST /api/cameras failed: %d %s", cRec.Code, cRec.Body.String())
	}
	var camView deviceView
	_ = json.Unmarshal(cRec.Body.Bytes(), &camView)
	if len(camView.Tags) != 2 || camView.Tags[0] != "cong_chinh" || camView.Tags[1] != "khu_b" {
		t.Fatalf("expected deduped tags [cong_chinh khu_b], got %+v", camView.Tags)
	}

	// Verify PublishInventoryNow() pushed retained inventory containing cam-tag-1 + tags and ZERO password!
	invMsg := broker.waitForMessage(t, func(m testBrokerMsg) bool {
		return strings.HasSuffix(m.Topic, "/inventory") && m.Retain && strings.Contains(string(m.Payload), "cam-tag-1")
	}, 4*time.Second)
	if !strings.Contains(string(invMsg.Payload), "cong_chinh") || !strings.Contains(string(invMsg.Payload), "khu_b") {
		t.Fatalf("inventory payload missing camera tags: %s", string(invMsg.Payload))
	}
	if strings.Contains(string(invMsg.Payload), "CamPasswordNeverInMQTT!") {
		t.Fatalf("CRITICAL: inventory payload leaked camera password: %s", string(invMsg.Payload))
	}

	// 2. Updating camera without tags field preserves existing tags (backward-compatible!).
	updBody := `{"id":"cam-tag-1","name":"Cổng Kho B (Renamed)","host":"192.168.10.21","port":37777,"vendor":"dahua"}`
	uReq := httptest.NewRequest(http.MethodPost, "/api/cameras", strings.NewReader(updBody))
	uReq.AddCookie(adminCookie)
	uRec := httptest.NewRecorder()
	h.ServeHTTP(uRec, uReq)
	if uRec.Code != http.StatusOK {
		t.Fatalf("update camera failed: %d %s", uRec.Code, uRec.Body.String())
	}
	var updView deviceView
	_ = json.Unmarshal(uRec.Body.Bytes(), &updView)
	if len(updView.Tags) != 2 || updView.Tags[0] != "cong_chinh" {
		t.Fatalf("updating camera without tags wiped tags: %+v", updView.Tags)
	}

	// 3. Deleting camera triggers PublishInventoryNow() without deleted camera.
	dReq := httptest.NewRequest(http.MethodPost, "/api/cameras/delete", strings.NewReader(`{"id":"cam-tag-1"}`))
	dReq.AddCookie(adminCookie)
	dRec := httptest.NewRecorder()
	h.ServeHTTP(dRec, dReq)
	if dRec.Code != http.StatusOK {
		t.Fatalf("delete camera failed: %d %s", dRec.Code, dRec.Body.String())
	}
	broker.waitForMessage(t, func(m testBrokerMsg) bool {
		return strings.HasSuffix(m.Topic, "/inventory") && m.Retain &&
			strings.Contains(string(m.Payload), `"count":0`) && !strings.Contains(string(m.Payload), "cam-tag-1")
	}, 4*time.Second)
}

func TestMQTTAPI_LegacyEventsConfigSync(t *testing.T) {
	broker := newTestMQTTBroker(t, "", "", "")
	host, portStr, err := net.SplitHostPort(broker.addr)
	if err != nil {
		t.Fatalf("split host port: %v", err)
	}
	port, _ := strconv.Atoi(portStr)

	srv, _, adminCookie, _ := newEventsV2TestServer(t, true)
	h := srv.Handler()

	// Enable legacy events.mqtt_* via POST /api/events/config (with multi-broker mqtt disabled & 0 profiles).
	evBody, _ := json.Marshal(map[string]any{
		"enabled":           true,
		"mqtt_enabled":      true,
		"mqtt_broker_host":  host,
		"mqtt_broker_port":  port,
		"mqtt_topic_prefix": "kspcam/legacy",
	})
	req := httptest.NewRequest(http.MethodPost, "/api/events/config", bytes.NewReader(evBody))
	req.AddCookie(adminCookie)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/events/config failed: %d %s", rec.Code, rec.Body.String())
	}

	deadline := time.Now().Add(5 * time.Second)
	legacyOK := false
	for time.Now().Before(deadline) {
		if st, ok := srv.mqttRelay.ProfileStatus("legacy-default"); ok && st.Connected {
			legacyOK = true
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !legacyOK {
		t.Fatalf("expected legacy-default virtual profile to connect after /api/events/config; statuses=%+v", srv.mqttRelay.Statuses())
	}

	srv.events.Publish(eventbus.Event{
		DeviceID:  "cam-leg",
		Vendor:    "hikvision",
		Host:      "192.168.1.20",
		Channel:   1,
		EventType: eventbus.EventVehicle,
		State:     eventbus.StateStart,
		Source:    "stream",
	})
	broker.waitForMessage(t, func(m testBrokerMsg) bool {
		return strings.HasPrefix(m.Topic, "kspcam/legacy/") && strings.HasSuffix(m.Topic, "/cam-leg/ch1/vehicle")
	}, 4*time.Second)
}

func TestMQTTAPI_Phase3CommandBridge_AllActions(t *testing.T) {
	const (
		cmdPrefix  = "inut/cam/xuong/box_v2_test/cmd"
		hmacSecret = "Phase3HMACSecret_XYZ99"
	)
	fakeJPEG := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0xFF, 0xD9}
	mockCam := &mockMQTTCmdCamera{snapJPEG: fakeJPEG}

	origOpen := openCamera
	openCamera = func(context.Context, config.Device, time.Duration) (camera.Camera, error) {
		return mockCam, nil
	}
	t.Cleanup(func() { openCamera = origOpen })

	broker := newTestMQTTBroker(t, "", "", "")
	srv, _, adminCookie, _ := newEventsV2TestServer(t, true)
	h := srv.Handler()

	// Register target camera in inventory.
	if err := srv.inv.Upsert(config.Device{
		ID:       "cam-cmd-1",
		Name:     "Cam Cmd 1",
		Host:     "192.168.1.77",
		Port:     37777,
		Vendor:   config.VendorDahua,
		Username: "admin",
		Password: "pw",
	}); err != nil {
		t.Fatalf("inv.Upsert: %v", err)
	}

	// Configure active MQTT profile with Phase 3 Command Bridge enabled for all 6 actions.
	upBody, _ := json.Marshal(map[string]any{
		"enabled": true,
		"site":    "xuong",
		"profile": map[string]any{
			"id":         "cmd-broker",
			"name":       "Cmd Broker",
			"enabled":    true,
			"broker_url": "tcp://" + broker.addr,
			"auth_mode":  "none",
			"qos":        1,
			"commands": map[string]any{
				"enabled":      true,
				"topic_prefix": cmdPrefix,
				"hmac_secret":  hmacSecret,
				"max_age_sec":  60,
				"allowed_actions": []string{
					"status",
					"poll_now",
					"snapshot",
					"deterrence_trigger",
					"defense_arm",
					"ptz_preset",
				},
			},
		},
	})
	req := httptest.NewRequest(http.MethodPost, "/api/mqtt/profiles", bytes.NewReader(upBody))
	req.AddCookie(adminCookie)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("setup cmd profile failed: %d %s", rec.Code, rec.Body.String())
	}

	broker.waitForSub(t, cmdPrefix+"/+", 5*time.Second)

	sendSignedCmd := func(reqID, action, devID string, ch int, params map[string]any, retain bool, overrideSig string) {
		ts := time.Now().UTC().Unix()
		sig := mqttrelay.SignCommand(hmacSecret, reqID, action, devID, ch, ts)
		if overrideSig != "" {
			sig = overrideSig
		}
		env := mqttrelay.CommandEnvelope{
			RequestID: reqID,
			Action:    action,
			DeviceID:  devID,
			Channel:   ch,
			Params:    params,
			TS:        ts,
			Sig:       sig,
		}
		b, _ := json.Marshal(env)
		broker.publishToAll(cmdPrefix+"/"+action, b, 1, retain)
	}

	waitAck := func(reqID string) mqttrelay.CommandAck {
		t.Helper()
		m := broker.waitForMessage(t, func(msg testBrokerMsg) bool {
			if msg.Topic != cmdPrefix+"/ack" {
				return false
			}
			var ack mqttrelay.CommandAck
			return json.Unmarshal(msg.Payload, &ack) == nil && ack.RequestID == reqID
		}, 5*time.Second)
		var ack mqttrelay.CommandAck
		_ = json.Unmarshal(m.Payload, &ack)
		return ack
	}

	// 1. status
	sendSignedCmd("req-status", "status", "", 0, nil, false, "")
	ack := waitAck("req-status")
	if !ack.OK || ack.Action != "status" || ack.Result == nil {
		t.Fatalf("status command failed: %+v", ack)
	}

	// 2. poll_now
	sendSignedCmd("req-poll", "poll_now", "", 0, nil, false, "")
	ack = waitAck("req-poll")
	if !ack.OK || ack.Action != "poll_now" {
		t.Fatalf("poll_now command failed: %+v", ack)
	}

	// 3. snapshot -> delivers raw JPEG on <cmd_prefix>/snapshot/cam-cmd-1 + ACK with bytes!
	sendSignedCmd("req-snap", "snapshot", "cam-cmd-1", 1, nil, false, "")
	snapMsg := broker.waitForMessage(t, func(msg testBrokerMsg) bool {
		return msg.Topic == cmdPrefix+"/snapshot/cam-cmd-1"
	}, 5*time.Second)
	if !bytes.Equal(snapMsg.Payload, fakeJPEG) {
		t.Fatalf("snapshot JPEG mismatch: got %x want %x", snapMsg.Payload, fakeJPEG)
	}
	ack = waitAck("req-snap")
	if !ack.OK || ack.Action != "snapshot" {
		t.Fatalf("snapshot ACK failed: %+v", ack)
	}

	// 4. deterrence_trigger
	sendSignedCmd("req-det", "deterrence_trigger", "cam-cmd-1", 0, map[string]any{"target": "white_light", "enable": true}, false, "")
	ack = waitAck("req-det")
	if !ack.OK {
		t.Fatalf("deterrence_trigger ACK failed: %+v", ack)
	}
	mockCam.mu.Lock()
	if mockCam.deterCalls != 1 || mockCam.detTarget != "white_light" || !mockCam.detEnable {
		mockCam.mu.Unlock()
		t.Fatalf("mock camera did not record deterrence_trigger: calls=%d target=%q enable=%v", mockCam.deterCalls, mockCam.detTarget, mockCam.detEnable)
	}
	mockCam.mu.Unlock()

	// 5. defense_arm
	sendSignedCmd("req-def", "defense_arm", "cam-cmd-1", 0, map[string]any{"enable": true}, false, "")
	ack = waitAck("req-def")
	if !ack.OK {
		t.Fatalf("defense_arm ACK failed: %+v", ack)
	}
	mockCam.mu.Lock()
	if mockCam.defenseCalls != 1 || mockCam.aiAbility != "iot_defense" || mockCam.aiChanges["enable"] != true {
		mockCam.mu.Unlock()
		t.Fatalf("mock camera did not record defense_arm: calls=%d ability=%q changes=%+v", mockCam.defenseCalls, mockCam.aiAbility, mockCam.aiChanges)
	}
	mockCam.mu.Unlock()

	// 6. ptz_preset
	sendSignedCmd("req-ptz", "ptz_preset", "cam-cmd-1", 0, map[string]any{"preset_id": 7}, false, "")
	ack = waitAck("req-ptz")
	if !ack.OK {
		t.Fatalf("ptz_preset ACK failed: %+v", ack)
	}
	mockCam.mu.Lock()
	if mockCam.ptzCalls != 1 || mockCam.ptzCode != "GotoPreset" || mockCam.ptzPreset != 7 || !mockCam.ptzStart {
		mockCam.mu.Unlock()
		t.Fatalf("mock camera did not record ptz_preset: calls=%d code=%q preset=%d start=%v", mockCam.ptzCalls, mockCam.ptzCode, mockCam.ptzPreset, mockCam.ptzStart)
	}
	mockCam.mu.Unlock()

	// 7. Invalid HMAC rejected cleanly without secret leakage.
	sendSignedCmd("req-bad-sig", "status", "", 0, nil, false, "deadbeef0000")
	ack = waitAck("req-bad-sig")
	if ack.OK || !strings.Contains(ack.Error, "HMAC") || strings.Contains(ack.Error, hmacSecret) {
		t.Fatalf("expected invalid HMAC rejection without leak, got: %+v", ack)
	}

	// 8. Retained command is dropped immediately (never executes PTZ again!).
	sendSignedCmd("req-retained", "ptz_preset", "cam-cmd-1", 0, map[string]any{"preset_id": 9}, true, "")
	time.Sleep(150 * time.Millisecond)
	mockCam.mu.Lock()
	if mockCam.ptzCalls != 1 {
		mockCam.mu.Unlock()
		t.Fatalf("retained ptz_preset command should have been dropped, but ptzCalls=%d", mockCam.ptzCalls)
	}
	mockCam.mu.Unlock()
}

func TestMQTTAPI_MethodNotAllowed(t *testing.T) {
	srv, _, adminCookie, _ := newEventsV2TestServer(t, false)
	h := srv.Handler()

	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodPut, "/api/mqtt/profiles"},
		{http.MethodDelete, "/api/mqtt/config"},
		{http.MethodGet, "/api/mqtt/test"},
		{http.MethodGet, "/api/mqtt/preview"},
		{http.MethodPost, "/api/mqtt/recent"},
		{http.MethodGet, "/api/mqtt/profiles/reconnect"},
		{http.MethodGet, "/api/mqtt/profiles/flush-spool"},
	} {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		req.AddCookie(adminCookie)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("%s %s expected 405, got %d", tc.method, tc.path, rec.Code)
		}
	}
}

func TestMQTTAPI_TestSinkInvalidSinkStill400(t *testing.T) {
	srv, _, adminCookie, _ := newEventsV2TestServer(t, false)
	h := srv.Handler()

	req := httptest.NewRequest(http.MethodPost, "/api/events/test-sink", strings.NewReader(`{"sink":"sms"}`))
	req.AddCookie(adminCookie)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid sink, got %d (%s)", rec.Code, rec.Body.String())
	}
	_ = fmt.Sprint(rec.Body.String())
}
