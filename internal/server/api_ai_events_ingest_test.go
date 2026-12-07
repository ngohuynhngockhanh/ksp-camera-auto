package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/eventbus"
)

type ingestResponse struct {
	OK           bool     `json:"ok"`
	Accepted     int      `json:"accepted"`
	Deduplicated int      `json:"deduplicated"`
	IDs          []string `json:"ids"`
	Error        string   `json:"error"`
}

func newEventsIngestTestServer(t *testing.T, configure func(*config.Config)) (*Server, string) {
	t.Helper()
	t.Setenv("KSPCAM_KEY", t.Name()+"-enc")
	bridgeTok := "ingest-key-" + strings.ReplaceAll(t.Name(), "/", "_")

	cfg := config.Default()
	cfg.Server.Username = "admin"
	cfg.Server.Password = "pw-" + t.Name()
	cfg.Bridge.APIKey = bridgeTok
	cfg.Events.Enabled = false // disable Raysharp poller loop in unit tests
	cfg.Events.BoxID = "inut_test_box"
	cfg.Events.MaxRetainedEvents = 50
	cfg.CamerasFile = filepath.Join(t.TempDir(), "cameras.yaml")

	if configure != nil {
		configure(&cfg)
	}

	inv, err := config.LoadInventory(cfg.CamerasFile)
	if err != nil {
		t.Fatalf("LoadInventory: %v", err)
	}
	camCred := "cam-val-" + t.Name()
	if err := inv.Upsert(config.Device{
		ID:       "cam-inv-01",
		Name:     "Cong Chinh 01",
		Vendor:   config.VendorDahua,
		Host:     "192.168.1.101",
		Port:     37777,
		Username: "admin",
		Password: camCred,
	}); err != nil {
		t.Fatalf("Upsert device: %v", err)
	}

	srv, err := New(cfg, inv)
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	t.Cleanup(srv.Close)
	return srv, bridgeTok
}

func doIngestRequest(srv *Server, method, body string, opts func(*http.Request)) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "http://127.0.0.1:2028/api/events/ingest", strings.NewReader(body))
	req.RemoteAddr = "127.0.0.1:54321"
	req.Header.Set("Content-Type", "application/json")
	if opts != nil {
		opts(req)
	}
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	return rec
}

func TestEventsIngestSingleEventAndDefaults(t *testing.T) {
	srv, key := newEventsIngestTestServer(t, nil)

	subCh, unsub := srv.events.Subscribe()
	defer unsub()

	before := time.Now().UTC().Truncate(time.Second)

	// 1. Minimal single event -> defaults populated & delivered to subscriber.
	payload := `{
		"device_id": "cam-edge-01",
		"event_type": "license_plate",
		"channel": 2,
		"metadata": {"plate": "51G-123.45", "confidence": 0.97}
	}`
	rec := doIngestRequest(srv, http.MethodPost, payload, func(r *http.Request) {
		r.Header.Set("X-Kspcam-Key", key)
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d (body=%s)", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("expected Cache-Control=no-store, got %q", got)
	}

	var resp ingestResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v (body=%s)", err, rec.Body.String())
	}
	if !resp.OK || resp.Accepted != 1 || len(resp.IDs) != 1 || !strings.HasPrefix(resp.IDs[0], "ev_") {
		t.Fatalf("unexpected ingest response: %+v", resp)
	}

	select {
	case ev := <-subCh:
		if ev.ID != resp.IDs[0] {
			t.Fatalf("subscriber ID=%q != response ID=%q", ev.ID, resp.IDs[0])
		}
		if ev.DeviceID != "cam-edge-01" || ev.EventType != "license_plate" || ev.Channel != 2 {
			t.Fatalf("unexpected core fields: %+v", ev)
		}
		if ev.Source != "inut-ai-edge" {
			t.Fatalf("expected default source=inut-ai-edge, got %q", ev.Source)
		}
		if ev.Vendor != "ai-edge" {
			t.Fatalf("expected default vendor=ai-edge, got %q", ev.Vendor)
		}
		if ev.BoxID != "inut_test_box" {
			t.Fatalf("expected box_id=inut_test_box, got %q", ev.BoxID)
		}
		parsedTS, err := time.Parse(time.RFC3339, ev.Timestamp)
		if err != nil {
			t.Fatalf("expected RFC3339 timestamp, got %q: %v", ev.Timestamp, err)
		}
		if parsedTS.Before(before) || parsedTS.After(time.Now().UTC().Add(5*time.Second)) {
			t.Fatalf("timestamp %v out of expected window [%v, now+5s]", parsedTS, before)
		}
		if ev.Metadata["plate"] != "51G-123.45" {
			t.Fatalf("unexpected metadata: %+v", ev.Metadata)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for ingested event on subscriber")
	}

	// Verify retained in Bus.ListEvents.
	listed := srv.events.ListEvents("cam-edge-01", "license_plate", 10)
	if len(listed) != 1 || listed[0].ID != resp.IDs[0] {
		t.Fatalf("unexpected ListEvents result: %+v", listed)
	}

	// 2. Explicit fields preserved (no overwrite of id/source/vendor/timestamp).
	explicitTS := "2026-12-07T10:11:12Z"
	explicitPayload := fmt.Sprintf(`{
		"id": "custom-ev-42",
		"device_id": "cam-inv-01",
		"event_type": "face_detection",
		"raw_sub_type": "vip_match",
		"channel": 1,
		"source": "deepstream-xavier",
		"vendor": "custom-ai",
		"timestamp": %q,
		"snapshot_b64": "ZmFrZS1qcGVn"
	}`, explicitTS)
	rec2 := doIngestRequest(srv, http.MethodPost, explicitPayload, func(r *http.Request) {
		r.Header.Set("X-Kspcam-Key", key)
	})
	if rec2.Code != http.StatusOK {
		t.Fatalf("explicit event expected 200, got %d (body=%s)", rec2.Code, rec2.Body.String())
	}
	var resp2 ingestResponse
	if err := json.Unmarshal(rec2.Body.Bytes(), &resp2); err != nil {
		t.Fatalf("decode resp2: %v", err)
	}
	if !resp2.OK || resp2.Accepted != 1 || len(resp2.IDs) != 1 || resp2.IDs[0] != "custom-ev-42" {
		t.Fatalf("unexpected resp2: %+v", resp2)
	}

	select {
	case ev := <-subCh:
		if ev.ID != "custom-ev-42" || ev.Source != "deepstream-xavier" || ev.Vendor != "custom-ai" || ev.Timestamp != explicitTS {
			t.Fatalf("caller-provided fields were overwritten: %+v", ev)
		}
		// Inventory enrichment for empty device_name/host.
		if ev.DeviceName != "Cong Chinh 01" || ev.Host != "192.168.1.101" {
			t.Fatalf("expected inventory enrichment for cam-inv-01, got name=%q host=%q", ev.DeviceName, ev.Host)
		}
		if ev.SnapshotB64 != "ZmFrZS1qcGVn" || ev.RawSubType != "vip_match" {
			t.Fatalf("expected snapshot and raw_sub_type preserved: %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for explicit event on subscriber")
	}

	// 3. Inventory device with empty vendor still defaults vendor to "ai-edge".
	invDefaultPayload := `{"device_id":"cam-inv-01","event_type":"intrusion","channel":1}`
	rec3 := doIngestRequest(srv, http.MethodPost, invDefaultPayload, func(r *http.Request) {
		r.Header.Set("X-Kspcam-Key", key)
	})
	if rec3.Code != http.StatusOK {
		t.Fatalf("inv default expected 200, got %d: %s", rec3.Code, rec3.Body.String())
	}
	select {
	case ev := <-subCh:
		if ev.Vendor != "ai-edge" || ev.Source != "inut-ai-edge" {
			t.Fatalf("expected ai-edge/inut-ai-edge defaults even for inventory device, got vendor=%q source=%q", ev.Vendor, ev.Source)
		}
		if ev.DeviceName != "Cong Chinh 01" || ev.Host != "192.168.1.101" {
			t.Fatalf("expected inventory name/host enrichment, got name=%q host=%q", ev.DeviceName, ev.Host)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for inv default event")
	}
}

func TestEventsIngestBatchAtomicAndDedup(t *testing.T) {
	srv, key := newEventsIngestTestServer(t, nil)

	subCh, unsub := srv.events.Subscribe()
	defer unsub()

	// 1. Valid batch of 3 events.
	batchPayload := `{
		"events": [
			{"device_id": "cam-01", "channel": 1, "event_type": "human_vehicle"},
			{"device_id": "cam-02", "channel": 2, "event_type": "license_plate", "metadata": {"plate": "30H-999.99"}},
			{"id": "batch-ev-3", "device_id": "cam-03", "channel": 3, "event_type": "line_crossing", "source": "sidecar-v2", "vendor": "jetson-ai"}
		]
	}`
	rec := doIngestRequest(srv, http.MethodPost, batchPayload, func(r *http.Request) {
		r.Header.Set("X-Kspcam-Key", key)
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("batch expected 200, got %d (body=%s)", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("expected Cache-Control=no-store, got %q", rec.Header().Get("Cache-Control"))
	}

	var resp ingestResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode batch response: %v", err)
	}
	if !resp.OK || resp.Accepted != 3 || len(resp.IDs) != 3 {
		t.Fatalf("unexpected batch response: %+v", resp)
	}
	if resp.IDs[2] != "batch-ev-3" || resp.IDs[0] == resp.IDs[1] {
		t.Fatalf("unexpected batch IDs: %+v", resp.IDs)
	}

	gotEvents := make([]eventbus.Event, 0, 3)
	for i := 0; i < 3; i++ {
		select {
		case ev := <-subCh:
			gotEvents = append(gotEvents, ev)
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for batch event %d", i)
		}
	}
	if gotEvents[0].ID != resp.IDs[0] || gotEvents[0].Source != "inut-ai-edge" || gotEvents[0].Vendor != "ai-edge" {
		t.Fatalf("unexpected batch event[0]: %+v", gotEvents[0])
	}
	if gotEvents[1].ID != resp.IDs[1] || gotEvents[1].Metadata["plate"] != "30H-999.99" {
		t.Fatalf("unexpected batch event[1]: %+v", gotEvents[1])
	}
	if gotEvents[2].ID != "batch-ev-3" || gotEvents[2].Source != "sidecar-v2" || gotEvents[2].Vendor != "jetson-ai" {
		t.Fatalf("unexpected batch event[2]: %+v", gotEvents[2])
	}

	// 2. Partially invalid batch MUST fail atomically (400) without publishing event[0].
	badBatch := `{
		"events": [
			{"device_id": "cam-atomic-1", "event_type": "motion"},
			{"device_id": "cam-atomic-2"}
		]
	}`
	recBad := doIngestRequest(srv, http.MethodPost, badBatch, func(r *http.Request) {
		r.Header.Set("X-Kspcam-Key", key)
	})
	if recBad.Code != http.StatusBadRequest {
		t.Fatalf("partially invalid batch expected 400, got %d (body=%s)", recBad.Code, recBad.Body.String())
	}
	select {
	case ev := <-subCh:
		t.Fatalf("partially invalid batch must not publish any event, got: %+v", ev)
	case <-time.After(50 * time.Millisecond):
	}

	// 3. Duplicate burst within 5s is deduplicated cleanly with non-null ids array.
	dupPayload := `{"device_id":"cam-dup","channel":1,"event_type":"motion","timestamp":"2026-12-07T12:00:00Z"}`
	recFirst := doIngestRequest(srv, http.MethodPost, dupPayload, func(r *http.Request) {
		r.Header.Set("X-Kspcam-Key", key)
	})
	if recFirst.Code != http.StatusOK {
		t.Fatalf("first dup event = %d", recFirst.Code)
	}
	<-subCh

	recSecond := doIngestRequest(srv, http.MethodPost, dupPayload, func(r *http.Request) {
		r.Header.Set("X-Kspcam-Key", key)
	})
	if recSecond.Code != http.StatusOK {
		t.Fatalf("second dup event = %d (body=%s)", recSecond.Code, recSecond.Body.String())
	}
	if !strings.Contains(recSecond.Body.String(), `"ids":[]`) {
		t.Fatalf("expected non-null empty ids array on dedup, got: %s", recSecond.Body.String())
	}
	var dupResp ingestResponse
	if err := json.Unmarshal(recSecond.Body.Bytes(), &dupResp); err != nil {
		t.Fatalf("decode dupResp: %v", err)
	}
	if !dupResp.OK || dupResp.Accepted != 0 || dupResp.Deduplicated != 1 || len(dupResp.IDs) != 0 {
		t.Fatalf("unexpected dedup response: %+v", dupResp)
	}
}

func TestEventsIngestAuthorization(t *testing.T) {
	shinobiTok := "sh-hdr-" + t.Name()
	srvWithKey, bridgeKey := newEventsIngestTestServer(t, func(cfg *config.Config) {
		cfg.Bridge.Enabled = false // ingest must work even if NVR playback bridge is disabled
		cfg.Shinobi.APIKey = shinobiTok
	})
	adminTok := srvWithKey.session.create("admin")
	viewerTok := srvWithKey.session.create("viewer")
	nowTs := strconv.FormatInt(time.Now().Unix(), 10)
	fakeHexSig := strings.Repeat("c4", 32)

	seq := 0
	makePayload := func() string {
		seq++
		return fmt.Sprintf(`{"device_id":"cam-auth-%d","event_type":"motion"}`, seq)
	}

	keyCases := []struct {
		name       string
		remoteAddr string
		host       string
		headers    map[string]string
		cookieTok  string
		wantCode   int
	}{
		{
			name:       "WAN unauthenticated rejected",
			remoteAddr: "198.51.100.22:55555",
			host:       "ksp-cam-inut-204-157.video.io.vn",
			wantCode:   http.StatusUnauthorized,
		},
		{
			name:       "FRPC proxied WAN rejected",
			remoteAddr: "127.0.0.1:41235",
			host:       "ksp-cam-inut-204-157.video.io.vn",
			headers:    map[string]string{"X-Forwarded-For": "198.51.100.22"},
			wantCode:   http.StatusUnauthorized,
		},
		{
			name:       "LAN without key rejected when bridge key configured",
			remoteAddr: "192.168.1.50:50000",
			host:       "192.168.1.10:2028",
			wantCode:   http.StatusUnauthorized,
		},
		{
			name:       "loopback without key rejected when bridge key configured",
			remoteAddr: "127.0.0.1:41234",
			host:       "127.0.0.1:2028",
			wantCode:   http.StatusUnauthorized,
		},
		{
			name:       "invalid X-Kspcam-Key rejected",
			remoteAddr: "127.0.0.1:41234",
			host:       "127.0.0.1:2028",
			headers:    map[string]string{"X-Kspcam-Key": "wrong-key"},
			wantCode:   http.StatusUnauthorized,
		},
		{
			name:       "invalid Bearer token rejected",
			remoteAddr: "192.168.1.50:50000",
			host:       "192.168.1.10:2028",
			headers:    map[string]string{"Authorization": "Bearer wrong-token"},
			wantCode:   http.StatusUnauthorized,
		},
		{
			name:       "valid X-Kspcam-Key from WAN allowed",
			remoteAddr: "198.51.100.22:55556",
			host:       "ksp-cam-inut-204-157.video.io.vn",
			headers:    map[string]string{"X-Kspcam-Key": bridgeKey},
			wantCode:   http.StatusOK,
		},
		{
			name:       "valid Authorization Bearer from LAN allowed",
			remoteAddr: "192.168.1.88:55557",
			host:       "192.168.1.10:2028",
			headers:    map[string]string{"Authorization": "Bearer " + bridgeKey},
			wantCode:   http.StatusOK,
		},
		{
			name:       "valid X-Hub-Key matching shinobi key allowed",
			remoteAddr: "77.88.208.8:55558",
			host:       "77.88.204.157:2028",
			headers:    map[string]string{"X-Hub-Key": shinobiTok},
			wantCode:   http.StatusOK,
		},
		{
			name:       "admin session cookie allowed",
			remoteAddr: "198.51.100.22:55559",
			host:       "ksp-cam-inut-204-157.video.io.vn",
			cookieTok:  adminTok,
			wantCode:   http.StatusOK,
		},
		{
			name:       "viewer session cookie rejected 403",
			remoteAddr: "127.0.0.1:41236",
			host:       "127.0.0.1:2028",
			cookieTok:  viewerTok,
			wantCode:   http.StatusForbidden,
		},
		{
			name:       "authentic Yamux local staff proxy allowed",
			remoteAddr: "127.0.0.1:41237",
			host:       "127.0.0.1:2028",
			headers: map[string]string{
				"X-Inut-Staff-Sig": fakeHexSig,
				"X-Inut-SSO-User":  "admin",
				"X-Inut-SSO-Role":  "admin",
				"X-Inut-SSO-Ts":    nowTs,
				"X-Inut-Box-ID":    "inut_test_box",
			},
			wantCode: http.StatusOK,
		},
		{
			name:       "forged staff proxy over FRPC public Host rejected",
			remoteAddr: "127.0.0.1:41238",
			host:       "ksp-cam-inut-204-157.video.io.vn",
			headers: map[string]string{
				"X-Forwarded-For":  "198.51.100.22",
				"X-Inut-Staff-Sig": fakeHexSig,
				"X-Inut-SSO-User":  "admin",
				"X-Inut-SSO-Role":  "admin",
				"X-Inut-SSO-Ts":    nowTs,
				"X-Inut-Box-ID":    "inut_test_box",
			},
			wantCode: http.StatusUnauthorized,
		},
	}

	for _, tc := range keyCases {
		t.Run("with_key/"+tc.name, func(t *testing.T) {
			rec := doIngestRequest(srvWithKey, http.MethodPost, makePayload(), func(r *http.Request) {
				r.RemoteAddr = tc.remoteAddr
				r.Host = tc.host
				for k, v := range tc.headers {
					r.Header.Set(k, v)
				}
				if tc.cookieTok != "" {
					r.AddCookie(&http.Cookie{Name: sessionCookie, Value: tc.cookieTok})
				}
			})
			if rec.Code != tc.wantCode {
				t.Fatalf("expected %d, got %d (body=%s)", tc.wantCode, rec.Code, rec.Body.String())
			}
			if rec.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("expected Cache-Control=no-store, got %q", rec.Header().Get("Cache-Control"))
			}
		})
	}

	// Server with NO Bridge.APIKey configured -> direct loopback allowed, everything else denied fail-closed.
	srvNoKey, _ := newEventsIngestTestServer(t, func(cfg *config.Config) {
		cfg.Bridge.APIKey = ""
		cfg.Shinobi.APIKey = ""
		cfg.MCP.APIKey = ""
	})

	noKeyCases := []struct {
		name       string
		remoteAddr string
		host       string
		headers    map[string]string
		wantCode   int
	}{
		{
			name:       "direct IPv4 loopback allowed",
			remoteAddr: "127.0.0.1:50001",
			host:       "127.0.0.1:2028",
			wantCode:   http.StatusOK,
		},
		{
			name:       "direct IPv6 loopback allowed",
			remoteAddr: "[::1]:50002",
			host:       "[::1]:2028",
			wantCode:   http.StatusOK,
		},
		{
			name:       "direct localhost Host allowed",
			remoteAddr: "127.0.0.1:50003",
			host:       "localhost:2028",
			wantCode:   http.StatusOK,
		},
		{
			name:       "loopback with public FRPC Host (even without XFF) rejected",
			remoteAddr: "127.0.0.1:50004",
			host:       "ksp-cam-inut-204-157.video.io.vn",
			wantCode:   http.StatusUnauthorized,
		},
		{
			name:       "loopback with X-Forwarded-For rejected",
			remoteAddr: "127.0.0.1:50005",
			host:       "127.0.0.1:2028",
			headers:    map[string]string{"X-Forwarded-For": "198.51.100.22"},
			wantCode:   http.StatusUnauthorized,
		},
		{
			name:       "loopback with X-Real-IP rejected",
			remoteAddr: "127.0.0.1:50006",
			host:       "127.0.0.1:2028",
			headers:    map[string]string{"X-Real-IP": "192.168.1.99"},
			wantCode:   http.StatusUnauthorized,
		},
		{
			name:       "loopback with Forwarded header rejected",
			remoteAddr: "127.0.0.1:50007",
			host:       "127.0.0.1:2028",
			headers:    map[string]string{"Forwarded": "for=198.51.100.22"},
			wantCode:   http.StatusUnauthorized,
		},
		{
			name:       "loopback with invalid explicit X-Kspcam-Key rejected fail-closed",
			remoteAddr: "127.0.0.1:50008",
			host:       "127.0.0.1:2028",
			headers:    map[string]string{"X-Kspcam-Key": "bogus-key"},
			wantCode:   http.StatusUnauthorized,
		},
		{
			name:       "unauthenticated LAN rejected",
			remoteAddr: "192.168.1.88:50009",
			host:       "192.168.1.10:2028",
			wantCode:   http.StatusUnauthorized,
		},
		{
			name:       "unauthenticated public WAN rejected",
			remoteAddr: "198.51.100.22:50010",
			host:       "ksp-cam-inut-204-157.video.io.vn",
			wantCode:   http.StatusUnauthorized,
		},
	}

	for _, tc := range noKeyCases {
		t.Run("no_key/"+tc.name, func(t *testing.T) {
			rec := doIngestRequest(srvNoKey, http.MethodPost, makePayload(), func(r *http.Request) {
				r.RemoteAddr = tc.remoteAddr
				r.Host = tc.host
				for k, v := range tc.headers {
					r.Header.Set(k, v)
				}
			})
			if rec.Code != tc.wantCode {
				t.Fatalf("expected %d, got %d (body=%s)", tc.wantCode, rec.Code, rec.Body.String())
			}
		})
	}
}

func TestEventsIngestValidationAndSizeLimits(t *testing.T) {
	srv, key := newEventsIngestTestServer(t, nil)

	subCh, unsub := srv.events.Subscribe()
	defer unsub()

	// Method not allowed for authenticated GET.
	recGet := doIngestRequest(srv, http.MethodGet, "", func(r *http.Request) {
		r.Header.Set("X-Kspcam-Key", key)
	})
	if recGet.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET expected 405, got %d", recGet.Code)
	}
	if recGet.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("GET 405 expected Cache-Control=no-store, got %q", recGet.Header().Get("Cache-Control"))
	}

	badPayloads := []struct {
		name string
		body string
	}{
		{name: "empty body", body: ""},
		{name: "whitespace body", body: "   \n\t  "},
		{name: "malformed json", body: `{"device_id": "cam-1"`},
		{name: "json array", body: `[{"device_id":"cam-1","event_type":"motion"}]`},
		{name: "json null", body: `null`},
		{name: "json string", body: `"hello"`},
		{name: "trailing json object", body: `{"device_id":"cam-1","event_type":"motion"}{"device_id":"cam-2","event_type":"motion"}`},
		{name: "trailing garbage", body: `{"device_id":"cam-1","event_type":"motion"} trailing`},
		{name: "unknown field single", body: `{"device_id":"cam-1","event_type":"motion","unexpected":true}`},
		{name: "unknown top-level field batch", body: `{"events":[{"device_id":"cam-1","event_type":"motion"}],"extra":1}`},
		{name: "unknown item field batch", body: `{"events":[{"device_id":"cam-1","event_type":"motion","bad":1}]}`},
		{name: "empty batch array", body: `{"events":[]}`},
		{name: "null batch array", body: `{"events":null}`},
		{name: "null element in batch", body: `{"events":[null]}`},
		{name: "missing device_id", body: `{"event_type":"motion"}`},
		{name: "blank device_id", body: `{"device_id":"   ","event_type":"motion"}`},
		{name: "missing event_type", body: `{"device_id":"cam-1"}`},
		{name: "blank event_type", body: `{"device_id":"cam-1","event_type":"  "}`},
		{name: "negative channel", body: `{"device_id":"cam-1","event_type":"motion","channel":-1}`},
		{name: "wrong channel type", body: `{"device_id":"cam-1","event_type":"motion","channel":"one"}`},
		{name: "wrong metadata type", body: `{"device_id":"cam-1","event_type":"motion","metadata":"not-a-map"}`},
	}

	for _, tc := range badPayloads {
		t.Run(tc.name, func(t *testing.T) {
			rec := doIngestRequest(srv, http.MethodPost, tc.body, func(r *http.Request) {
				r.Header.Set("X-Kspcam-Key", key)
			})
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("expected 400, got %d (body=%s)", rec.Code, rec.Body.String())
			}
			if rec.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("expected Cache-Control=no-store, got %q", rec.Header().Get("Cache-Control"))
			}
		})
	}

	// Oversized payload (> 4 MiB) -> 413 Request Entity Too Large.
	oversized := `{"device_id":"cam-big","event_type":"license_plate","snapshot_b64":"` +
		strings.Repeat("A", int(maxEventsIngestBodyBytes)+1024) + `"}`
	recBig := doIngestRequest(srv, http.MethodPost, oversized, func(r *http.Request) {
		r.Header.Set("X-Kspcam-Key", key)
	})
	if recBig.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized body expected 413, got %d (body=%s)", recBig.Code, recBig.Body.String())
	}
	if recBig.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("413 expected Cache-Control=no-store, got %q", recBig.Header().Get("Cache-Control"))
	}

	// Ensure none of the rejected payloads published anything.
	select {
	case ev := <-subCh:
		t.Fatalf("rejected payloads must not publish events, got: %+v", ev)
	case <-time.After(50 * time.Millisecond):
	}

	// Valid payload carrying a ~1 MiB base64 snapshot succeeds (200 OK).
	okBig := `{"device_id":"cam-snap","event_type":"license_plate","snapshot_b64":"` +
		strings.Repeat("B", 1<<20) + `"}`
	recOKBig := doIngestRequest(srv, http.MethodPost, okBig, func(r *http.Request) {
		r.Header.Set("X-Kspcam-Key", key)
	})
	if recOKBig.Code != http.StatusOK {
		t.Fatalf("1 MiB valid payload expected 200, got %d (body=%s)", recOKBig.Code, recOKBig.Body.String())
	}
	select {
	case ev := <-subCh:
		if ev.DeviceID != "cam-snap" || len(ev.SnapshotB64) != 1<<20 {
			t.Fatalf("unexpected large snapshot event: dev=%q snapLen=%d", ev.DeviceID, len(ev.SnapshotB64))
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for large snapshot event")
	}
}

func TestEventsIngestFlowsToHubAndEventsList(t *testing.T) {
	var (
		hubMu     sync.Mutex
		hubEvents []eventbus.Event
	)
	hubSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/agent/events" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		var body struct {
			BoxID  string           `json:"box_id"`
			Events []eventbus.Event `json:"events"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		hubMu.Lock()
		hubEvents = append(hubEvents, body.Events...)
		hubMu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer hubSrv.Close()

	hubTok := "hb-hdr-" + t.Name()
	srv, key := newEventsIngestTestServer(t, func(cfg *config.Config) {
		cfg.Events.HubPushEnabled = true
		cfg.Events.HubURL = hubSrv.URL
		cfg.Events.HubSecret = hubTok
	})
	adminTok := srv.session.create("admin")

	payload := `{"device_id":"cam-hub-1","channel":1,"event_type":"license_plate","metadata":{"plate":"59A-888.88"}}`
	rec := doIngestRequest(srv, http.MethodPost, payload, func(r *http.Request) {
		r.Header.Set("X-Kspcam-Key", key)
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("ingest failed: %d %s", rec.Code, rec.Body.String())
	}
	var resp ingestResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode ingest resp: %v", err)
	}

	// Verify REST GET /api/events/list exposes the ingested event.
	listReq := httptest.NewRequest(http.MethodGet, "/api/events/list?device_id=cam-hub-1&event_type=license_plate", nil)
	listReq.AddCookie(&http.Cookie{Name: sessionCookie, Value: adminTok})
	listRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(listRec, listReq)
	if listRec.Code != http.StatusOK {
		t.Fatalf("GET /api/events/list = %d: %s", listRec.Code, listRec.Body.String())
	}
	var listBody struct {
		Events []eventbus.Event `json:"events"`
	}
	if err := json.Unmarshal(listRec.Body.Bytes(), &listBody); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if len(listBody.Events) != 1 || listBody.Events[0].ID != resp.IDs[0] {
		t.Fatalf("unexpected /api/events/list payload: %+v", listBody.Events)
	}

	// Verify async push to inut-bida-hub received the exact event.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		hubMu.Lock()
		n := len(hubEvents)
		hubMu.Unlock()
		if n >= 1 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	hubMu.Lock()
	defer hubMu.Unlock()
	if len(hubEvents) != 1 || hubEvents[0].ID != resp.IDs[0] || hubEvents[0].Source != "inut-ai-edge" || hubEvents[0].Vendor != "ai-edge" {
		t.Fatalf("unexpected hub pushed events: %+v", hubEvents)
	}

	// Verify batch over maxEventsIngestBatch is rejected cleanly.
	var tooManyBuf bytes.Buffer
	tooManyBuf.WriteString(`{"events":[`)
	for i := 0; i < maxEventsIngestBatch+1; i++ {
		if i > 0 {
			tooManyBuf.WriteByte(',')
		}
		fmt.Fprintf(&tooManyBuf, `{"device_id":"c","event_type":"m","channel":%d}`, i)
	}
	tooManyBuf.WriteString(`]}`)
	recMany := doIngestRequest(srv, http.MethodPost, tooManyBuf.String(), func(r *http.Request) {
		r.Header.Set("X-Kspcam-Key", key)
	})
	if recMany.Code != http.StatusBadRequest {
		t.Fatalf("oversized batch expected 400, got %d: %s", recMany.Code, recMany.Body.String())
	}
}
