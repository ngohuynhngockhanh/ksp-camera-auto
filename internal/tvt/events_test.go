package tvt

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestSubscribeAlarms_ONVIFOnlyReturnsAuthorityDenied(t *testing.T) {
	var wsAttempted atomic.Bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/reqLogin":
			w.Header().Set("Content-Type", "application/xml")
			_, _ = w.Write([]byte(`<?xml version="1.0" encoding="utf-8"?><response version="1.0" systemType="NVMS-9000"><status>success</status><content><nonce>NONCE123</nonce><sessionId>{SID-RTSP}</sessionId><token>TOK-1</token></content></response>`))
		case "/doLogin":
			// Typical field TVT NVR response for "rtsp" ONVIF-only account (536870948).
			w.Header().Set("Content-Type", "application/xml")
			_, _ = w.Write([]byte(`<?xml version="1.0" encoding="utf-8"?><response version="1.0" systemType="NVMS-9000"><status>failed</status><errorCode>536870948</errorCode></response>`))
		case "/onvif/device_service":
			w.Header().Set("Content-Type", "application/soap+xml")
			_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><tds:GetDeviceInformationResponse xmlns:tds="http://www.onvif.org/ver10/device/wsdl"><tds:Manufacturer>TVT</tds:Manufacturer><tds:Model>NVR-0816B2-16P</tds:Model><tds:FirmwareVersion>1.4.8</tds:FirmwareVersion><tds:SerialNumber>SN001</tds:SerialNumber></tds:GetDeviceInformationResponse></s:Body></s:Envelope>`))
		case "/requestWebsocketConnection":
			wsAttempted.Store(true)
			http.Error(w, "should not connect", http.StatusForbidden)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	host, portStr, _ := net.SplitHostPort(srv.Listener.Addr().String())
	port, _ := strconv.Atoi(portStr)
	cli := New(host, port, "rtsp", "rtsp123", 3*time.Second)
	defer cli.Close()

	err := cli.SubscribeAlarms(context.Background(), nil)
	if !errors.Is(err, ErrAuthorityDenied) {
		t.Fatalf("expected ErrAuthorityDenied for ONVIF-only rtsp account, got %v", err)
	}
	if !cli.IsONVIFOnly() {
		t.Fatal("expected client.IsONVIFOnly() == true")
	}
	if wsAttempted.Load() {
		t.Fatal("WebSocket must NOT be attempted for ONVIF-only accounts")
	}
}

func TestSubscribeAlarms_WebAdminWebSocketStream(t *testing.T) {
	origPing := tvtEventPingInterval
	tvtEventPingInterval = 40 * time.Millisecond
	t.Cleanup(func() { tvtEventPingInterval = origPing })

	const ch2GUID = "{22222222-2222-2222-2222-222222222222}"
	var (
		gotSub   atomic.Bool
		gotUnsub atomic.Bool
		unsubCh  = make(chan struct{})
	)
	var unsubOnce sync.Once

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/reqLogin":
			w.Header().Set("Content-Type", "application/xml")
			_, _ = w.Write([]byte(`<?xml version="1.0" encoding="utf-8"?><response version="1.0" systemType="NVMS-9000"><status>success</status><content><nonce>NONCE999</nonce><sessionId>{SID-ADMIN}</sessionId><token>TOK-ADMIN</token></content></response>`))
		case "/doLogin":
			w.Header().Set("Content-Type", "application/xml")
			_, _ = w.Write([]byte(`<?xml version="1.0" encoding="utf-8"?><response version="1.0" systemType="NVMS-9000"><status>success</status><content><sessionKey></sessionKey><securityVer>1</securityVer></content></response>`))
		case "/queryDevList":
			w.Header().Set("Content-Type", "application/xml")
			_, _ = w.Write([]byte(`<?xml version="1.0" encoding="utf-8"?><response version="1.0" systemType="NVMS-9000"><status>success</status><content><item id="{11111111-1111-1111-1111-111111111111}"><name>Ch1</name></item><item id="` + ch2GUID + `"><name>Ch2</name></item></content></response>`))
		case "/doLogout":
			w.Header().Set("Content-Type", "application/xml")
			_, _ = w.Write([]byte(`<?xml version="1.0" encoding="utf-8"?><response version="1.0" systemType="NVMS-9000"><status>success</status></response>`))
		case "/requestWebsocketConnection":
			if !strings.Contains(r.Header.Get("Cookie"), "sessionId=SID-ADMIN") {
				http.Error(w, "missing session cookie", http.StatusUnauthorized)
				return
			}
			conn, err := websocket.Accept(w, r, nil)
			if err != nil {
				return
			}
			defer conn.CloseNow()

			wsCtx := r.Context()
			_ = conn.Write(wsCtx, websocket.MessageText, []byte(`{"url":"/device/create_connection#response","data":{"code":0}}`))

			// Read /device/alarm/subscribe.
			_, rawSub, err := conn.Read(wsCtx)
			if err != nil {
				return
			}
			var subEnv struct {
				URL string `json:"url"`
			}
			if json.Unmarshal(rawSub, &subEnv) == nil && subEnv.URL == "/device/alarm/subscribe" {
				gotSub.Store(true)
			}
			_ = conn.Write(wsCtx, websocket.MessageText, []byte(`{"url":"/device/alarm/subscribe#response","data":{"code":0}}`))

			// Push 1: JSON batch alarm referencing GUID for channel 2 (0-based 1) + objectType.
			_ = conn.Write(wsCtx, websocket.MessageText, []byte(`{"url":"/device/alarm/report","data":{"alarms":[{"alarmType":"motion","status":"start","chlId":"`+ch2GUID+`","objectType":"person","time":"2026-12-08 02:50:00"}]}}`))
			// Push 2: JSON single clear edge.
			_ = conn.Write(wsCtx, websocket.MessageText, []byte(`{"url":"/device/alarm/report","data":{"alarmType":"tripwire","status":"stop","channel":1}}`))
			// Push 3: XML alarm frame.
			_ = conn.Write(wsCtx, websocket.MessageText, []byte(`<alarmStatus><alarmType>perimeter</alarmType><chlId>3</chlId><status>start</status></alarmStatus>`))

			// Wait for /device/alarm/unsubscribe.
			for {
				_, msg, rerr := conn.Read(wsCtx)
				if rerr != nil {
					return
				}
				var env struct {
					URL string `json:"url"`
				}
				if json.Unmarshal(msg, &env) == nil && env.URL == "/device/alarm/unsubscribe" {
					gotUnsub.Store(true)
					unsubOnce.Do(func() { close(unsubCh) })
					return
				}
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	host, portStr, _ := net.SplitHostPort(srv.Listener.Addr().String())
	port, _ := strconv.Atoi(portStr)
	cli := New(host, port, "admin", "admin123", 3*time.Second)
	defer cli.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var (
		mu     sync.Mutex
		events []AlarmEvent
	)
	gotThree := make(chan struct{})
	errCh := make(chan error, 1)
	go func() {
		errCh <- cli.SubscribeAlarms(ctx, func(ev AlarmEvent) {
			mu.Lock()
			events = append(events, ev)
			n := len(events)
			mu.Unlock()
			if n == 3 {
				close(gotThree)
			}
		})
	}()

	select {
	case <-gotThree:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for 3 TVT WebSocket alarms")
	}

	cancel()
	select {
	case err := <-errCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("SubscribeAlarms did not exit on cancel")
	}

	select {
	case <-unsubCh:
	case <-time.After(2 * time.Second):
		t.Fatal("expected /device/alarm/unsubscribe on cancel")
	}

	if !gotSub.Load() || !gotUnsub.Load() {
		t.Fatalf("expected subscribe+unsubscribe, got sub=%v unsub=%v", gotSub.Load(), gotUnsub.Load())
	}

	mu.Lock()
	defer mu.Unlock()
	if len(events) != 3 {
		t.Fatalf("expected 3 events, got %d", len(events))
	}
	if events[0].Type != "motion" || events[0].Status != "start" || events[0].Channel != 1 || events[0].ObjectType != "person" {
		t.Fatalf("unexpected event[0]: %+v", events[0])
	}
	if events[1].Type != "tripwire" || events[1].Status != "end" || events[1].Channel != 0 {
		t.Fatalf("unexpected event[1]: %+v", events[1])
	}
	if events[2].Type != "perimeter" || events[2].Status != "start" || events[2].Channel != 2 {
		t.Fatalf("unexpected event[2]: %+v", events[2])
	}
}

func TestSubscribeAlarms_UnsupportedWSResponse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/reqLogin":
			_, _ = w.Write([]byte(`<?xml version="1.0" encoding="utf-8"?><response version="1.0" systemType="NVMS-9000"><status>success</status><content><nonce>N1</nonce><sessionId>{SID-1}</sessionId><token>T1</token></content></response>`))
		case "/doLogin":
			_, _ = w.Write([]byte(`<?xml version="1.0" encoding="utf-8"?><response version="1.0" systemType="NVMS-9000"><status>success</status><content></content></response>`))
		case "/requestWebsocketConnection":
			conn, err := websocket.Accept(w, r, nil)
			if err != nil {
				return
			}
			defer conn.CloseNow()
			_ = conn.Write(r.Context(), websocket.MessageText, []byte(`{"url":"/device/create_connection#response","data":{"code":0}}`))
			_, _, _ = conn.Read(r.Context())
			_ = conn.Write(r.Context(), websocket.MessageText, []byte(`{"url":"/device/alarm/subscribe#response","data":{"code":404}}`))
			time.Sleep(50 * time.Millisecond)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	host, portStr, _ := net.SplitHostPort(srv.Listener.Addr().String())
	port, _ := strconv.Atoi(portStr)
	cli := New(host, port, "admin", "pass", 3*time.Second)
	defer cli.Close()

	err := cli.SubscribeAlarms(context.Background(), nil)
	if !errors.Is(err, ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported for WS 404 subscribe response, got %v", err)
	}
}
