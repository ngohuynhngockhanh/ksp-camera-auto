package server

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/eventbus"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/seetong"
)

func newEventsV2TestServer(t *testing.T, eventsEnabled bool) (*Server, string, *http.Cookie, *http.Cookie) {
	t.Helper()
	t.Setenv("KSPCAM_KEY", t.Name()+"-v2-enc")
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	camPath := filepath.Join(dir, "cameras.yaml")

	initialYAML := fmt.Sprintf(`server:
  addr: ":2028"
  username: "admin"
  password: "admin-pw-%s"
  viewer_username: "viewer"
  viewer_password: "viewer-pw-%s"
cameras_file: %q
events:
  enabled: %v
  box_id: "box_v2_test"
custom_preserved: "keep-me-intact"
`, t.Name(), t.Name(), camPath, eventsEnabled)
	if err := os.WriteFile(cfgPath, []byte(initialYAML), 0o640); err != nil {
		t.Fatalf("write config.yaml: %v", err)
	}

	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	inv, err := config.LoadInventory(camPath)
	if err != nil {
		t.Fatalf("config.LoadInventory: %v", err)
	}
	srv, err := New(cfg, inv)
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	t.Cleanup(srv.Close)

	adminCookie := &http.Cookie{Name: sessionCookie, Value: srv.session.create("admin")}
	viewerCookie := &http.Cookie{Name: sessionCookie, Value: srv.session.create("viewer")}
	return srv, cfgPath, adminCookie, viewerCookie
}

func TestEventsV2ConfigPersistenceSecretMaskingAndRBAC(t *testing.T) {
	srv, cfgPath, adminCookie, viewerCookie := newEventsV2TestServer(t, false)
	h := srv.Handler()

	const (
		tgToken   = "777888999:AAH_super_secret_bot_token_1234"
		whSecret  = "whsec_very_secret_hmac_key_5678"
		hubSecret = "hubsec_secret_value_9999"
		mqttPass  = "mqtt_secret_pass_0000"
	)

	// 1. Viewer cannot read/write /api/events/config, /poll, /provision, or /test-sink.
	for _, tc := range []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/api/events/config", ""},
		{http.MethodPost, "/api/events/config", `{"enabled":true}`},
		{http.MethodPost, "/api/events/poll", `{}`},
		{http.MethodPost, "/api/events/provision", `{"id":"cam-1"}`},
		{http.MethodPost, "/api/events/test-sink", `{"sink":"telegram"}`},
	} {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		req.AddCookie(viewerCookie)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("viewer %s %s expected 403, got %d (%s)", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}

	// 2. Viewer CAN access GET /api/events/status, /list, and /snapshot (404 when missing).
	for _, tc := range []struct {
		path     string
		wantCode int
	}{
		{"/api/events/status", http.StatusOK},
		{"/api/events/list", http.StatusOK},
		{"/api/events/snapshot?id=nonexistent", http.StatusNotFound},
	} {
		req := httptest.NewRequest(http.MethodGet, tc.path, nil)
		req.AddCookie(viewerCookie)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != tc.wantCode {
			t.Fatalf("viewer GET %s expected %d, got %d (%s)", tc.path, tc.wantCode, rec.Code, rec.Body.String())
		}
	}

	// 3. Admin POST /api/events/config (snake_case) saves encrypted secrets to config.yaml and never leaks them.
	savePayload := map[string]any{
		"enabled":                   true,
		"cooldown_seconds":          7,
		"capture_snapshots":         true,
		"max_snapshot_cache":        15,
		"mqtt_enabled":              false,
		"mqtt_password":             mqttPass,
		"hub_secret":                hubSecret,
		"telegram_enabled":          true,
		"telegram_bot_token":        tgToken,
		"telegram_chat_id":          "-100123456",
		"telegram_event_types":      []string{"human", "intrusion"},
		"telegram_min_interval_sec": 15,
		"telegram_include_photo":    true,
		"webhook_enabled":           true,
		"webhook_url":               "https://example.invalid/hook",
		"webhook_secret":            whSecret,
		"webhook_event_types":       []string{"human", "vehicle"},
		"webhook_timeout_sec":       6,
	}
	b, _ := json.Marshal(savePayload)
	postReq := httptest.NewRequest(http.MethodPost, "/api/events/config", bytes.NewReader(b))
	postReq.AddCookie(adminCookie)
	postRec := httptest.NewRecorder()
	h.ServeHTTP(postRec, postReq)
	if postRec.Code != http.StatusOK {
		t.Fatalf("POST /api/events/config failed: %d %s", postRec.Code, postRec.Body.String())
	}
	for _, sec := range []string{tgToken, whSecret, hubSecret, mqttPass} {
		if strings.Contains(postRec.Body.String(), sec) {
			t.Fatalf("POST /api/events/config leaked secret %q in response!", sec)
		}
	}

	// Verify config.yaml on disk has enc: encrypted secrets and preserved unrelated keys.
	rawYAML, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read config.yaml: %v", err)
	}
	yamlStr := string(rawYAML)
	if !strings.Contains(yamlStr, "custom_preserved: \"keep-me-intact\"") && !strings.Contains(yamlStr, "custom_preserved: keep-me-intact") {
		t.Fatalf("SaveEventsConfig clobbered unrelated YAML field:\n%s", yamlStr)
	}
	for _, sec := range []string{tgToken, whSecret, hubSecret, mqttPass} {
		if strings.Contains(yamlStr, sec) {
			t.Fatalf("config.yaml stored plaintext secret %q:\n%s", sec, yamlStr)
		}
	}
	if !strings.Contains(yamlStr, "telegram_bot_token: enc:") || !strings.Contains(yamlStr, "webhook_secret: enc:") {
		t.Fatalf("expected enc: encrypted fields in config.yaml:\n%s", yamlStr)
	}

	// 4. GET /api/events/config returns "" for secrets + *_set == true.
	getReq := httptest.NewRequest(http.MethodGet, "/api/events/config", nil)
	getReq.AddCookie(adminCookie)
	getRec := httptest.NewRecorder()
	h.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET /api/events/config failed: %d", getRec.Code)
	}
	for _, sec := range []string{tgToken, whSecret, hubSecret, mqttPass, "enc:"} {
		if strings.Contains(getRec.Body.String(), sec) {
			t.Fatalf("GET /api/events/config leaked %q: %s", sec, getRec.Body.String())
		}
	}
	var gotCfg map[string]any
	if err := json.Unmarshal(getRec.Body.Bytes(), &gotCfg); err != nil {
		t.Fatalf("decode GET /api/events/config: %v", err)
	}
	for _, flag := range []string{"telegram_bot_token_set", "webhook_secret_set", "hub_secret_set", "mqtt_password_set"} {
		if gotCfg[flag] != true {
			t.Fatalf("expected %s=true, got %v (full=%s)", flag, gotCfg[flag], getRec.Body.String())
		}
	}

	// 5. Subsequent POST with "" / "***" / omitted secrets MUST preserve all existing secrets (PascalCase UI payload).
	patchBody := `{"Enabled":true,"CooldownSeconds":9,"TelegramBotToken":"","WebhookSecret":"***","MQTTPassword":""}`
	patchReq := httptest.NewRequest(http.MethodPost, "/api/events/config", strings.NewReader(patchBody))
	patchReq.AddCookie(adminCookie)
	patchRec := httptest.NewRecorder()
	h.ServeHTTP(patchRec, patchReq)
	if patchRec.Code != http.StatusOK {
		t.Fatalf("PATCH POST /api/events/config failed: %d %s", patchRec.Code, patchRec.Body.String())
	}
	liveCfg := srv.events.GetConfig()
	if liveCfg.CooldownSeconds != 9 {
		t.Fatalf("expected CooldownSeconds=9, got %d", liveCfg.CooldownSeconds)
	}
	if liveCfg.TelegramBotToken != tgToken || liveCfg.WebhookSecret != whSecret ||
		liveCfg.HubSecret != hubSecret || liveCfg.MQTTPassword != mqttPass {
		t.Fatalf("secrets were not preserved on empty/masked POST!")
	}
}

func TestEventsV2WebhooksAndSnapshotServing(t *testing.T) {
	srv, _, _, viewerCookie := newEventsV2TestServer(t, false)
	h := srv.Handler()

	// Seed inventory cameras for all 4 webhook vendors.
	_ = srv.inv.Upsert(config.Device{ID: "hik-nat", Name: "Hik Cổng", Vendor: config.VendorHikvision, Host: "10.99.0.10", Port: 80})
	_ = srv.inv.Upsert(config.Device{ID: "unv-1", Name: "Uniview Sân", Vendor: config.VendorUniview, Host: "10.99.0.11", Port: 80})
	_ = srv.inv.Upsert(config.Device{ID: "onvif-1", Name: "HeroSpeed Kho", Vendor: config.VendorONVIF, Host: "10.99.0.12", Port: 80})
	_ = srv.inv.Upsert(config.Device{ID: "rs-nat", Name: "Raysharp NVR", Vendor: config.VendorRaysharp, Host: "10.99.0.13", Port: 80})

	// 1. Unknown WAN request without token MUST be rejected (403).
	for _, p := range []string{
		"/api/events/webhook/hikvision",
		"/api/events/webhook/uniview",
		"/api/events/webhook/onvif",
		"/api/events/webhook/raysharp",
	} {
		req := httptest.NewRequest(http.MethodPost, p, strings.NewReader(`<EventNotificationAlert/>`))
		req.RemoteAddr = "198.51.100.88:55555"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("unauthenticated WAN %s expected 403, got %d", p, rec.Code)
		}
	}

	// Invalid token MUST fail closed even from private LAN!
	badTokReq := httptest.NewRequest(http.MethodPost, "/api/events/webhook/hikvision?device_id=hik-nat&token=deadbeef", strings.NewReader(`<EventNotificationAlert/>`))
	badTokReq.RemoteAddr = "192.168.1.50:55555"
	badTokRec := httptest.NewRecorder()
	h.ServeHTTP(badTokRec, badTokReq)
	if badTokRec.Code != http.StatusForbidden {
		t.Fatalf("invalid token from LAN expected 403, got %d", badTokRec.Code)
	}

	// 2. Hikvision multipart webhook (XML + JPEG + boundary=--boundary quirk) authenticated via NAT-safe HMAC token!
	fakeJPEG := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x42, 0x43, 0xFF, 0xD9}
	var mpBuf bytes.Buffer
	mpBuf.WriteString("--boundary\r\nContent-Type: application/xml\r\n\r\n")
	mpBuf.WriteString(`<EventNotificationAlert xmlns="http://www.hikvision.com/ver20/XMLSchema"><channelID>2</channelID><dateTime>2026-12-08T03:20:00Z</dateTime><activePostCount>0</activePostCount><eventType>videoloss</eventType><eventState>inactive</eventState></EventNotificationAlert>`)
	mpBuf.WriteString("\r\n--boundary\r\nContent-Type: application/xml\r\n\r\n")
	mpBuf.WriteString(`<EventNotificationAlert xmlns="http://www.hikvision.com/ver20/XMLSchema"><channelID>2</channelID><dateTime>2026-12-08T03:20:01Z</dateTime><activePostCount>1</activePostCount><eventType>linedetection</eventType><eventState>active</eventState><eventDescription>Line cross</eventDescription></EventNotificationAlert>`)
	mpBuf.WriteString("\r\n--boundary\r\nContent-Type: image/jpeg\r\n\r\n")
	mpBuf.Write(fakeJPEG)
	mpBuf.WriteString("\r\n--boundary--\r\n")

	hikTok := srv.webhookToken("hik-nat")
	hikReq := httptest.NewRequest(http.MethodPost, "/api/events/webhook/hikvision?device_id=hik-nat&token="+hikTok, &mpBuf)
	hikReq.RemoteAddr = "198.51.100.99:51234" // public WAN IP (proves NAT-safe token auth!)
	hikReq.Header.Set("Content-Type", "multipart/mixed; boundary=--boundary")
	hikRec := httptest.NewRecorder()
	h.ServeHTTP(hikRec, hikReq)
	if hikRec.Code != http.StatusOK {
		t.Fatalf("Hikvision tokenized webhook failed: %d %s", hikRec.Code, hikRec.Body.String())
	}
	var hikResp struct {
		OK       bool `json:"ok"`
		Ingested int  `json:"ingested"`
	}
	_ = json.Unmarshal(hikRec.Body.Bytes(), &hikResp)
	if !hikResp.OK || hikResp.Ingested != 1 {
		t.Fatalf("expected 1 ingested Hikvision alert (videoloss heartbeat dropped), got %+v", hikResp)
	}

	hikEvs := srv.events.ListEvents("hik-nat", "", 5)
	if len(hikEvs) != 1 || hikEvs[0].EventType != eventbus.EventLineCross || hikEvs[0].Channel != 2 || !hikEvs[0].HasSnapshot {
		t.Fatalf("unexpected Hikvision event: %+v", hikEvs)
	}

	// Viewer fetches GET /api/events/snapshot?id=<ev.ID> -> exact JPEG + Cache-Control!
	snapReq := httptest.NewRequest(http.MethodGet, hikEvs[0].SnapshotURL, nil)
	snapReq.AddCookie(viewerCookie)
	snapRec := httptest.NewRecorder()
	h.ServeHTTP(snapRec, snapReq)
	if snapRec.Code != http.StatusOK {
		t.Fatalf("GET /api/events/snapshot failed: %d %s", snapRec.Code, snapRec.Body.String())
	}
	if ct := snapRec.Header().Get("Content-Type"); ct != "image/jpeg" {
		t.Fatalf("expected Content-Type image/jpeg, got %q", ct)
	}
	if cc := snapRec.Header().Get("Cache-Control"); cc != "private, max-age=60" {
		t.Fatalf("expected Cache-Control private, max-age=60, got %q", cc)
	}
	if !bytes.Equal(snapRec.Body.Bytes(), fakeJPEG) {
		t.Fatalf("snapshot JPEG bytes mismatch")
	}

	// 3. Uniview LAPI JSON webhook with Base64 snapshot.
	unvBody := fmt.Sprintf(`{"AlarmInfo":{"AlarmType":"UltraMotionDetection","SubType":"Human","AlarmSrcID":0,"Status":1,"ImageData":%q}}`, base64.StdEncoding.EncodeToString(fakeJPEG))
	unvTok := srv.webhookToken("unv-1")
	unvReq := httptest.NewRequest(http.MethodPost, "/api/events/webhook/uniview?device_id=unv-1&token="+unvTok, strings.NewReader(unvBody))
	unvReq.RemoteAddr = "198.51.100.77:51234"
	unvRec := httptest.NewRecorder()
	h.ServeHTTP(unvRec, unvReq)
	if unvRec.Code != http.StatusOK {
		t.Fatalf("Uniview webhook failed: %d %s", unvRec.Code, unvRec.Body.String())
	}
	unvEvs := srv.events.ListEvents("unv-1", "", 5)
	if len(unvEvs) != 1 || unvEvs[0].EventType != eventbus.EventHuman || unvEvs[0].Channel != 1 {
		t.Fatalf("unexpected Uniview event: %+v", unvEvs)
	}

	// 4. ONVIF wsnt:Notify SOAP webhook.
	onvifSOAP := `<?xml version="1.0" encoding="UTF-8"?>
<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope" xmlns:wsnt="http://docs.oasis-open.org/wsn/b-2" xmlns:tt="http://www.onvif.org/ver10/schema">
  <s:Body>
    <wsnt:Notify>
      <wsnt:NotificationMessage>
        <wsnt:Topic Dialect="http://www.onvif.org/ver10/tev/topicExpression/ConcreteSet">tns1:RuleEngine/CellMotionDetector/Motion</wsnt:Topic>
        <wsnt:Message>
          <tt:Message UtcTime="2026-12-08T03:21:00Z" PropertyOperation="Changed">
            <tt:Source><tt:SimpleItem Name="VideoSourceConfigurationToken" Value="VideoSource_1"/></tt:Source>
            <tt:Data><tt:SimpleItem Name="IsMotion" Value="true"/></tt:Data>
          </tt:Message>
        </wsnt:Message>
      </wsnt:NotificationMessage>
    </wsnt:Notify>
  </s:Body>
</s:Envelope>`
	onvifTok := srv.webhookToken("onvif-1")
	onvifReq := httptest.NewRequest(http.MethodPost, "/api/events/webhook/onvif?device_id=onvif-1&token="+onvifTok, strings.NewReader(onvifSOAP))
	onvifReq.RemoteAddr = "198.51.100.66:51234"
	onvifRec := httptest.NewRecorder()
	h.ServeHTTP(onvifRec, onvifReq)
	if onvifRec.Code != http.StatusOK {
		t.Fatalf("ONVIF webhook failed: %d %s", onvifRec.Code, onvifRec.Body.String())
	}
	onvifEvs := srv.events.ListEvents("onvif-1", "", 5)
	if len(onvifEvs) != 1 || onvifEvs[0].EventType != eventbus.EventMotion || onvifEvs[0].State != eventbus.StateStart {
		t.Fatalf("unexpected ONVIF event: %+v", onvifEvs)
	}

	// 5. Raysharp tokenized webhook from NAT'd WAN IP attributes to rs-nat!
	rsTok := srv.webhookToken("rs-nat")
	rsBody := `{"channel":"CH1","event_type":"human_vehicle"}`
	rsReq := httptest.NewRequest(http.MethodPost, "/api/events/webhook/raysharp?device_id=rs-nat&token="+url.QueryEscape(rsTok), strings.NewReader(rsBody))
	rsReq.RemoteAddr = "198.51.100.55:51234"
	rsRec := httptest.NewRecorder()
	h.ServeHTTP(rsRec, rsReq)
	if rsRec.Code != http.StatusOK {
		t.Fatalf("Raysharp tokenized webhook failed: %d %s", rsRec.Code, rsRec.Body.String())
	}
	rsEvs := srv.events.ListEvents("rs-nat", "", 5)
	if len(rsEvs) != 1 || rsEvs[0].DeviceID != "rs-nat" {
		t.Fatalf("expected Raysharp tokenized webhook attributed to rs-nat, got %+v", rsEvs)
	}
}

func TestEventsV2ProvisionAndTestSink(t *testing.T) {
	srv, _, adminCookie, _ := newEventsV2TestServer(t, false)
	h := srv.Handler()

	// 1. Mock Uniview LAPI server for POST /api/events/provision.
	var gotUnvPath string
	unvSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/LAPI/V1.0/System/Event/Subscription" && r.Method == http.MethodPost {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			gotUnvPath, _ = body["URL"].(string)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"Response":{"ResponseCode":0,"StatusString":"Succeed","Data":{"ID":42}}}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer unvSrv.Close()
	unvHost, unvPortStr, _ := net.SplitHostPort(unvSrv.Listener.Addr().String())
	unvPort, _ := strconv.Atoi(unvPortStr)
	_ = srv.inv.Upsert(config.Device{
		ID:       "unv-prov",
		Name:     "Uniview Provision",
		Vendor:   config.VendorUniview,
		Host:     unvHost,
		Port:     unvPort,
		Username: "admin",
		Password: "pw1",
	})

	// 2. Mock Hikvision ISAPI server for POST /api/events/provision.
	var gotHikPutBody string
	hikSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ISAPI/Event/notification/httpHosts" {
			if r.Method == http.MethodGet {
				w.Header().Set("Content-Type", "application/xml")
				_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><HttpHostNotificationList><HttpHostNotification><id>1</id><url>/</url><protocolType>HTTP</protocolType><parameterFormatType>XML</parameterFormatType><addressingFormatType>ipaddress</addressingFormatType><ipAddress>0.0.0.0</ipAddress><portNo>80</portNo></HttpHostNotification></HttpHostNotificationList>`))
				return
			}
			if r.Method == http.MethodPut {
				b, _ := io.ReadAll(r.Body)
				gotHikPutBody = string(b)
				w.Header().Set("Content-Type", "application/xml")
				_, _ = w.Write([]byte(`<ResponseStatus><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>`))
				return
			}
		}
		http.NotFound(w, r)
	}))
	defer hikSrv.Close()
	hikHost, hikPortStr, _ := net.SplitHostPort(hikSrv.Listener.Addr().String())
	hikPort, _ := strconv.Atoi(hikPortStr)
	_ = srv.inv.Upsert(config.Device{
		ID:       "hik-prov",
		Name:     "Hik Provision",
		Vendor:   config.VendorHikvision,
		Host:     hikHost,
		Port:     hikPort,
		Username: "admin",
		Password: "pw1",
	})

	// Provision Uniview!
	provReq := httptest.NewRequest(http.MethodPost, "/api/events/provision",
		strings.NewReader(`{"id":"unv-prov","callback_host":"192.168.1.10","callback_port":2028}`))
	provReq.AddCookie(adminCookie)
	provRec := httptest.NewRecorder()
	h.ServeHTTP(provRec, provReq)
	if provRec.Code != http.StatusOK {
		t.Fatalf("POST /api/events/provision (uniview) failed: %d %s", provRec.Code, provRec.Body.String())
	}
	var provResp struct {
		OK             bool   `json:"ok"`
		Vendor         string `json:"vendor"`
		WebhookURL     string `json:"webhook_url"`
		SubscriptionID string `json:"subscription_id"`
	}
	_ = json.Unmarshal(provRec.Body.Bytes(), &provResp)
	if !provResp.OK || provResp.Vendor != "uniview" || provResp.SubscriptionID != "42" {
		t.Fatalf("unexpected uniview provision response: %+v", provResp)
	}
	if !strings.Contains(gotUnvPath, "/api/events/webhook/uniview?") || !strings.Contains(gotUnvPath, "token=") {
		t.Fatalf("expected tokenized uniview webhook path, got %q", gotUnvPath)
	}
	// Verify the provisioned URL's token is accepted immediately by the webhook handler!
	u, err := url.Parse(provResp.WebhookURL)
	if err != nil {
		t.Fatalf("parse provisioned URL: %v", err)
	}
	verifyReq := httptest.NewRequest(http.MethodPost, u.RequestURI(), strings.NewReader(`{"AlarmInfo":{"AlarmType":"MotionDetection","AlarmSrcID":0,"Status":1}}`))
	verifyReq.RemoteAddr = "198.51.100.12:40000"
	verifyRec := httptest.NewRecorder()
	h.ServeHTTP(verifyRec, verifyReq)
	if verifyRec.Code != http.StatusOK {
		t.Fatalf("provisioned webhook URL rejected: %d %s", verifyRec.Code, verifyRec.Body.String())
	}

	// Provision Hikvision!
	hikProvReq := httptest.NewRequest(http.MethodPost, "/api/events/provision",
		strings.NewReader(`{"id":"hik-prov","callback_host":"192.168.1.10","callback_port":2028}`))
	hikProvReq.AddCookie(adminCookie)
	hikProvRec := httptest.NewRecorder()
	h.ServeHTTP(hikProvRec, hikProvReq)
	if hikProvRec.Code != http.StatusOK {
		t.Fatalf("POST /api/events/provision (hikvision) failed: %d %s", hikProvRec.Code, hikProvRec.Body.String())
	}
	if !strings.Contains(gotHikPutBody, "/api/events/webhook/hikvision?") {
		t.Fatalf("expected Hikvision PUT body to contain webhook path, got:\n%s", gotHikPutBody)
	}

	// 3. Test POST /api/events/test-sink (Telegram & HMAC Webhook).
	const tgToken = "555666:AAH_test_token_no_leak"
	const whSecret = "test_hmac_secret_xyz"
	var (
		tgHits       atomic.Int32
		tgFailNext   atomic.Bool
		whHits       atomic.Int32
		whSigValid   atomic.Bool
		whBodyMu     sync.Mutex
		whLastHeader string
	)
	tgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tgHits.Add(1)
		if !strings.HasSuffix(r.URL.Path, "/sendMessage") {
			http.NotFound(w, r)
			return
		}
		if tgFailNext.Load() {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"ok":false,"description":"Bad Request: chat not found"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":1}}`))
	}))
	defer tgSrv.Close()
	srv.telegramTestAPIBase = tgSrv.URL

	whSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		whHits.Add(1)
		body, _ := io.ReadAll(r.Body)
		sig := r.Header.Get("X-Kspcam-Signature")
		mac := hmac.New(sha256.New, []byte(whSecret))
		_, _ = mac.Write(body)
		want := "sha256=" + hex.EncodeToString(mac.Sum(nil))
		whBodyMu.Lock()
		whLastHeader = sig
		whBodyMu.Unlock()
		if hmac.Equal([]byte(sig), []byte(want)) {
			whSigValid.Store(true)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer whSrv.Close()

	cfg := srv.events.GetConfig()
	cfg.TelegramEnabled = true
	cfg.TelegramBotToken = tgToken
	cfg.TelegramChatID = "-100999"
	cfg.WebhookEnabled = true
	cfg.WebhookURL = whSrv.URL
	cfg.WebhookSecret = whSecret
	if err := srv.events.SetConfig(cfg); err != nil {
		t.Fatalf("SetConfig: %v", err)
	}

	// Telegram test-sink OK
	tgTestReq := httptest.NewRequest(http.MethodPost, "/api/events/test-sink", strings.NewReader(`{"sink":"telegram"}`))
	tgTestReq.AddCookie(adminCookie)
	tgTestRec := httptest.NewRecorder()
	h.ServeHTTP(tgTestRec, tgTestReq)
	if tgTestRec.Code != http.StatusOK || !strings.Contains(tgTestRec.Body.String(), `"ok":true`) {
		t.Fatalf("test-sink telegram failed: %d %s", tgTestRec.Code, tgTestRec.Body.String())
	}
	if tgHits.Load() != 1 {
		t.Fatalf("expected 1 telegram hit, got %d", tgHits.Load())
	}

	// Telegram failure MUST NOT leak token!
	tgFailNext.Store(true)
	tgFailReq := httptest.NewRequest(http.MethodPost, "/api/events/test-sink", strings.NewReader(`{"sink":"telegram"}`))
	tgFailReq.AddCookie(adminCookie)
	tgFailRec := httptest.NewRecorder()
	h.ServeHTTP(tgFailRec, tgFailReq)
	if tgFailRec.Code != http.StatusOK || !strings.Contains(tgFailRec.Body.String(), `"ok":false`) {
		t.Fatalf("expected ok:false on telegram failure: %d %s", tgFailRec.Code, tgFailRec.Body.String())
	}
	if strings.Contains(tgFailRec.Body.String(), tgToken) {
		t.Fatalf("test-sink leaked telegram token in error: %s", tgFailRec.Body.String())
	}

	// Webhook test-sink OK + valid HMAC signature!
	whTestReq := httptest.NewRequest(http.MethodPost, "/api/events/test-sink", strings.NewReader(`{"sink":"webhook"}`))
	whTestReq.AddCookie(adminCookie)
	whTestRec := httptest.NewRecorder()
	h.ServeHTTP(whTestRec, whTestReq)
	if whTestRec.Code != http.StatusOK || !strings.Contains(whTestRec.Body.String(), `"ok":true`) {
		t.Fatalf("test-sink webhook failed: %d %s", whTestRec.Code, whTestRec.Body.String())
	}
	if whHits.Load() != 1 || !whSigValid.Load() {
		whBodyMu.Lock()
		hdr := whLastHeader
		whBodyMu.Unlock()
		t.Fatalf("webhook signature check failed: hits=%d valid=%v header=%q", whHits.Load(), whSigValid.Load(), hdr)
	}
}

func TestEventsV2CameraCRUDSyncsCollectorsAndSeetongAIConfig(t *testing.T) {
	srv, _, adminCookie, _ := newEventsV2TestServer(t, true)
	h := srv.Handler()

	// Start a mock Seetong :8091 server supporting SmartPerimeter (1402/1403) + HumanForm (1417) + AlarmConfig (800).
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	var (
		stMu     sync.Mutex
		perimXML = `<SmartConfig>` +
			`<RegionDetection Enable="1" DetectionAttr="0" DetectionSens="55" DefDetectionSensRange="1,100" ShowAlarmCount="0" ShowAlarmLine="1" VideoResolution="1600*900" MaxCoordinateCapability="4" LineCoordinatesNum="4" LineCoordinates="[160,90],[1440,90],[1440,810],[160,810]," LightAlarmEnable="1" Lightduration="15" LightScheduleMode="1" LightAlarmPeriodNum="1" LightAlarmPeriod="[00:00:00-23:59:59]" EmailAlarmEnable="0" Emailduration="0" EmailScheduleMode="0" EmailAlarmPeriodNum="0" EmailAlarmPeriod="" AudioAlarmEnable="1" AudioAlarmTimes="3" AudioScheduleMode="1" AudioAlarmPeriodNum="1" AudioAlarmPeriod="[00:00:00-23:59:59]"/>` +
			`<CrossBoundaryDetection Enable="0" DetectionAttr="0" DetectionSens="50" DefDetectionSensRange="1,100" ShowAlarmCount="0" ShowAlarmLine="1" VideoResolution="1600*900" MaxCoordinateCapability="2" LineCoordinatesNum="2" LineCoordinates="[800,4],[800,900]," LightAlarmEnable="0" Lightduration="10" LightScheduleMode="0" LightAlarmPeriodNum="0" LightAlarmPeriod="" EmailAlarmEnable="0" Emailduration="0" EmailScheduleMode="0" EmailAlarmPeriodNum="0" EmailAlarmPeriod="" AudioAlarmEnable="0" AudioAlarmTimes="1" AudioScheduleMode="0" AudioAlarmPeriodNum="0" AudioAlarmPeriod=""/>` +
			`</SmartConfig>`
	)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				const sid = "SID-AI-1"
				for {
					raw, err := seetong.ReadFrame(c)
					if err != nil {
						return
					}
					env, err := seetong.DecodeEnvelope(raw)
					if err != nil {
						return
					}
					switch env.Header.MsgType {
					case seetong.MsgTypeUserAuth:
						_ = seetong.WriteFrame(c, seetong.BuildEnvelope(seetong.MsgTypeUserAuth, seetong.CodeUserAuth, 0, 0, sid,
							`<USER_AUTH_RESPONSE Sessionid="`+sid+`" Group="Administrator"/>`))
					case seetong.MsgTypeHeartbeat:
						_ = seetong.WriteFrame(c, seetong.BuildEnvelope(seetong.MsgTypeHeartbeat, "0", 0, 0, sid, `<HEARTBEAT/>`))
					case seetong.MsgTypeAlarm:
						_ = seetong.WriteFrame(c, seetong.BuildEnvelope(seetong.MsgTypeAlarm, env.Header.MsgCode, 0, 0, sid, `<ALARM_SUBSCRIBE Result="0"/>`))
					case seetong.MsgTypeConfigGet:
						stMu.Lock()
						curPerim := perimXML
						stMu.Unlock()
						switch env.Header.MsgCode {
						case seetong.CodeGetHumanFormDetect:
							_ = seetong.WriteFrame(c, seetong.BuildEnvelope(seetong.MsgTypeConfigGet, env.Header.MsgCode, 0, 0, sid,
								`<SmartConfig><HumanFormDetection Enable="1" DetectionSens="60" ShowAlarmCount="1" LightAlarmEnable="1" Lightduration="15" AudioAlarmEnable="1" AudioAlarmTimes="3"/></SmartConfig>`))
						case seetong.CodeGetVehicleDetect:
							_ = seetong.WriteFrame(c, seetong.BuildEnvelope(seetong.MsgTypeConfigGet, env.Header.MsgCode, 0, -1, sid, `<SmartConfig/>`))
						case seetong.CodeGetSmartPerimeter:
							_ = seetong.WriteFrame(c, seetong.BuildEnvelope(seetong.MsgTypeConfigGet, env.Header.MsgCode, 0, 0, sid, curPerim))
						case seetong.CodeGetVehiclePerimeter:
							_ = seetong.WriteFrame(c, seetong.BuildEnvelope(seetong.MsgTypeConfigGet, env.Header.MsgCode, 0, -1, sid, `<SmartConfig/>`))
						case seetong.CodeGetAlarmAll:
							_ = seetong.WriteFrame(c, seetong.BuildEnvelope(seetong.MsgTypeConfigGet, env.Header.MsgCode, 0, 0, sid,
								`<AlarmConfig><IotDefense DefenseSet="1"/><IotDriveAway IotAlarmTime="15" IotAlarmLightEnable="1" IotAlarmSoundEnable="1"/></AlarmConfig>`))
						case seetong.CodeGetLightAudioAlarm:
							_ = seetong.WriteFrame(c, seetong.BuildEnvelope(seetong.MsgTypeConfigGet, env.Header.MsgCode, 0, 0, sid,
								`<LightAudioAlarm LightAudioAlarmEnable="1"/>`))
						default:
							_ = seetong.WriteFrame(c, seetong.BuildEnvelope(seetong.MsgTypeConfigGet, env.Header.MsgCode, 0, -1, sid, `<Error/>`))
						}
					case seetong.MsgTypeConfigSet:
						if env.Header.MsgCode == seetong.CodeSetSmartPerimeter {
							stMu.Lock()
							perimXML = string(env.Body.InnerXML)
							stMu.Unlock()
						}
						_ = seetong.WriteFrame(c, seetong.BuildEnvelope(seetong.MsgTypeConfigSet, env.Header.MsgCode, 0, 0, sid, `<RESULT flag="0"/>`))
					}
				}
			}(conn)
		}
	}()

	stHost, stPortStr, _ := net.SplitHostPort(ln.Addr().String())
	stPort, _ := strconv.Atoi(stPortStr)

	// 1. POST /api/cameras adds Seetong camera -> SyncInventory starts its collector automatically!
	addBody := fmt.Sprintf(`{"name":"Seetong AI","host":%q,"port":%d,"vendor":"seetong","username":"admin","password":"pw1"}`, stHost, stPort)
	addReq := httptest.NewRequest(http.MethodPost, "/api/cameras", strings.NewReader(addBody))
	addReq.AddCookie(adminCookie)
	addRec := httptest.NewRecorder()
	h.ServeHTTP(addRec, addReq)
	if addRec.Code != http.StatusOK {
		t.Fatalf("POST /api/cameras failed: %d %s", addRec.Code, addRec.Body.String())
	}
	var added struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(addRec.Body.Bytes(), &added)
	if added.ID == "" {
		t.Fatalf("expected non-empty camera ID")
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		cols := srv.events.CollectorStatuses()
		if len(cols) == 1 && cols[0].DeviceID == added.ID {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if cols := srv.events.CollectorStatuses(); len(cols) != 1 || cols[0].DeviceID != added.ID {
		t.Fatalf("expected SyncInventory to start collector for %s, got %+v", added.ID, cols)
	}

	// 2. Verify /api/ai/capabilities, /api/ai/setting, /api/ai/linkage work cleanly with *seetongCamera!
	capReq := httptest.NewRequest(http.MethodGet, "/api/ai/capabilities?id="+url.QueryEscape(added.ID), nil)
	capReq.AddCookie(adminCookie)
	capRec := httptest.NewRecorder()
	h.ServeHTTP(capRec, capReq)
	if capRec.Code != http.StatusOK || !strings.Contains(capRec.Body.String(), "region_detection") {
		t.Fatalf("GET /api/ai/capabilities for Seetong failed: %d %s", capRec.Code, capRec.Body.String())
	}

	setReq := httptest.NewRequest(http.MethodPost, "/api/ai/setting", strings.NewReader(fmt.Sprintf(
		`{"id":%q,"channel":0,"ability":"region_detection","changes":{"sensitivity":75}}`, added.ID)))
	setReq.AddCookie(adminCookie)
	setRec := httptest.NewRecorder()
	h.ServeHTTP(setRec, setReq)
	if setRec.Code != http.StatusOK || !strings.Contains(setRec.Body.String(), `"sensitivity":75`) {
		t.Fatalf("POST /api/ai/setting for Seetong failed: %d %s", setRec.Code, setRec.Body.String())
	}

	linkReq := httptest.NewRequest(http.MethodPost, "/api/ai/linkage", strings.NewReader(fmt.Sprintf(
		`{"id":%q,"channel":0,"ability":"region_detection","changes":{"lightDuration":30}}`, added.ID)))
	linkReq.AddCookie(adminCookie)
	linkRec := httptest.NewRecorder()
	h.ServeHTTP(linkRec, linkReq)
	if linkRec.Code != http.StatusOK || !strings.Contains(linkRec.Body.String(), `"lightDuration":30`) {
		t.Fatalf("POST /api/ai/linkage for Seetong failed: %d %s", linkRec.Code, linkRec.Body.String())
	}

	// 3. POST /api/cameras/delete removes camera -> SyncInventory stops collector cleanly!
	delReq := httptest.NewRequest(http.MethodPost, "/api/cameras/delete", strings.NewReader(fmt.Sprintf(`{"id":%q}`, added.ID)))
	delReq.AddCookie(adminCookie)
	delRec := httptest.NewRecorder()
	h.ServeHTTP(delRec, delReq)
	if delRec.Code != http.StatusOK {
		t.Fatalf("POST /api/cameras/delete failed: %d %s", delRec.Code, delRec.Body.String())
	}
	if cols := srv.events.CollectorStatuses(); len(cols) != 0 {
		t.Fatalf("expected SyncInventory to stop deleted collector, got %+v", cols)
	}
}
