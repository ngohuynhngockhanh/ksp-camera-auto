package isapi

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestParseAlertXML(t *testing.T) {
	xmlData := `<?xml version="1.0" encoding="UTF-8"?>
<EventNotificationAlert version="2.0" xmlns="http://www.hikvision.com/ver20/XMLSchema">
  <ipAddress>192.168.77.205</ipAddress>
  <portNo>80</portNo>
  <protocol>HTTP</protocol>
  <channelID>0</channelID>
  <dynChannelID>4</dynChannelID>
  <dateTime>2026-12-08T02:35:00+07:00</dateTime>
  <activePostCount>2</activePostCount>
  <eventType>VMD</eventType>
  <eventState>active</eventState>
  <eventDescription>Motion alarm</eventDescription>
</EventNotificationAlert>`

	ev, err := ParseAlertXML([]byte(xmlData))
	if err != nil {
		t.Fatalf("ParseAlertXML: %v", err)
	}
	if ev.EventType != "VMD" || ev.EventState != "active" || ev.EventDescription != "Motion alarm" {
		t.Fatalf("unexpected fields: %+v", ev)
	}
	if ev.ChannelID != 4 {
		t.Fatalf("expected dynChannelID fallback 4, got %d", ev.ChannelID)
	}
	if ev.ActivePostCount != 2 {
		t.Fatalf("expected ActivePostCount 2, got %d", ev.ActivePostCount)
	}
	if ev.DateTime.Year() != 2026 || ev.DateTime.Month() != 12 || ev.DateTime.Day() != 8 {
		t.Fatalf("unexpected DateTime: %v", ev.DateTime)
	}
	if !strings.Contains(ev.RawXML, "<EventNotificationAlert") {
		t.Fatalf("expected RawXML populated")
	}

	if _, err := ParseAlertXML([]byte("")); err == nil {
		t.Fatal("expected error for empty XML")
	}
	if _, err := ParseAlertXML([]byte("<OtherRoot><eventType>VMD</eventType></OtherRoot>")); err == nil {
		t.Fatal("expected error for wrong root element")
	}
}

func TestSubscribeAlertStream_DigestMultipartJPEGAndHeartbeatFilter(t *testing.T) {
	origWindow := alertJPEGCoalesceWindow
	alertJPEGCoalesceWindow = 30 * time.Millisecond
	t.Cleanup(func() { alertJPEGCoalesceWindow = origWindow })

	const wantUser = "admin"
	const wantPass = "secret123"
	const realm = "IP Camera(TEST)"
	const nonce = "abcdef0123456789"
	fakeJPEG := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0xFF, 0xD9}

	var challenged atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ISAPI/Event/notification/alertStream" {
			http.NotFound(w, r)
			return
		}
		auth := r.Header.Get("Authorization")
		if !strings.HasPrefix(auth, "Digest ") || !strings.Contains(auth, `username="`+wantUser+`"`) {
			challenged.Store(true)
			w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Digest realm="%s", nonce="%s", qop="auth"`, realm, nonce))
			w.WriteHeader(http.StatusUnauthorized)
			return
		}

		// Intentionally exercise Hikvision's "boundary=--boundary" quirk alongside multipart/mixed.
		w.Header().Set("Content-Type", "multipart/mixed; boundary=--boundary")
		w.WriteHeader(http.StatusOK)
		flusher, _ := w.(http.Flusher)

		writePart := func(ct string, body []byte) {
			_, _ = fmt.Fprintf(w, "--boundary\r\nContent-Type: %s\r\nContent-Length: %d\r\n\r\n", ct, len(body))
			_, _ = w.Write(body)
			_, _ = w.Write([]byte("\r\n"))
			if flusher != nil {
				flusher.Flush()
			}
		}

		// 1. Keepalive videoloss heartbeat (must be dropped!).
		writePart("application/xml; charset=UTF-8", []byte(`<EventNotificationAlert xmlns="http://www.hikvision.com/ver20/XMLSchema"><channelID>1</channelID><dateTime>2026-12-08T02:35:00Z</dateTime><activePostCount>0</activePostCount><eventType>videoloss</eventType><eventState>inactive</eventState><eventDescription>videoloss alarm</eventDescription></EventNotificationAlert>`))

		// 2. Real VMD active alert + attached JPEG snapshot!
		writePart("application/xml; charset=UTF-8", []byte(`<EventNotificationAlert xmlns="http://www.hikvision.com/ver20/XMLSchema"><channelID>1</channelID><dateTime>2026-12-08T02:35:01Z</dateTime><activePostCount>1</activePostCount><eventType>VMD</eventType><eventState>active</eventState><eventDescription>Motion alarm</eventDescription></EventNotificationAlert>`))
		writePart("image/jpeg", fakeJPEG)

		// 3. Valid VMD inactive clear edge (must NOT be dropped!).
		writePart("application/xml", []byte(`<EventNotificationAlert xmlns="http://www.hikvision.com/ver20/XMLSchema"><channelID>1</channelID><dateTime>2026-12-08T02:35:05Z</dateTime><activePostCount>0</activePostCount><eventType>VMD</eventType><eventState>inactive</eventState><eventDescription>Motion alarm</eventDescription></EventNotificationAlert>`))

		// 4. Standalone linedetection alert with no JPEG.
		writePart("application/xml", []byte(`<EventNotificationAlert xmlns="http://www.hikvision.com/ver20/XMLSchema"><channelID>2</channelID><dateTime>2026-12-08T02:35:06Z</dateTime><activePostCount>1</activePostCount><eventType>linedetection</eventType><eventState>active</eventState><eventDescription>Line crossing</eventDescription></EventNotificationAlert>`))

		// Keep stream open until client cancels.
		<-r.Context().Done()
	}))
	defer srv.Close()

	host, portStr, _ := net.SplitHostPort(srv.Listener.Addr().String())
	port, _ := strconv.Atoi(portStr)
	cli := New(host, port, false, wantUser, wantPass, 3*time.Second)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var (
		mu     sync.Mutex
		events []AlertEvent
	)
	gotThree := make(chan struct{})
	errCh := make(chan error, 1)
	go func() {
		errCh <- cli.SubscribeAlertStream(ctx, func(ev AlertEvent) {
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
		t.Fatal("timed out waiting for 3 ISAPI alerts")
	}

	cancel()
	select {
	case err := <-errCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("SubscribeAlertStream did not exit on cancel")
	}

	if !challenged.Load() {
		t.Fatal("expected Digest 401 challenge handshake")
	}

	mu.Lock()
	defer mu.Unlock()
	if len(events) != 3 {
		t.Fatalf("expected 3 events (1 heartbeat dropped), got %d", len(events))
	}
	if events[0].EventType != "VMD" || events[0].EventState != "active" || events[0].ChannelID != 1 {
		t.Fatalf("unexpected event[0]: %+v", events[0])
	}
	if string(events[0].SnapshotJPEG) != string(fakeJPEG) {
		t.Fatalf("expected JPEG attached to event[0], got len=%d", len(events[0].SnapshotJPEG))
	}
	if events[1].EventType != "VMD" || events[1].EventState != "inactive" || events[1].ActivePostCount != 0 {
		t.Fatalf("expected VMD inactive clear edge preserved in event[1], got %+v", events[1])
	}
	if len(events[1].SnapshotJPEG) != 0 {
		t.Fatalf("event[1] should not have JPEG attached")
	}
	if events[2].EventType != "linedetection" || events[2].ChannelID != 2 {
		t.Fatalf("unexpected event[2]: %+v", events[2])
	}
}

func TestSubscribeAlertStream_NonHTTPTransportUnsupported(t *testing.T) {
	cli := NewWithTransport(&stubTransport{})
	err := cli.SubscribeAlertStream(context.Background(), nil)
	if !errors.Is(err, ErrAlertStreamUnsupported) {
		t.Fatalf("expected ErrAlertStreamUnsupported, got %v", err)
	}
}

type stubTransport struct{}

func (s *stubTransport) Do(ctx context.Context, method, path string, body []byte) ([]byte, error) {
	return nil, nil
}

func TestConfigureHttpHost_LosslessRMW(t *testing.T) {
	initialXML := `<?xml version="1.0" encoding="UTF-8"?>
<HttpHostNotificationList version="2.0" xmlns="http://www.hikvision.com/ver20/XMLSchema">
  <HttpHostNotification version="2.0" xmlns="http://www.hikvision.com/ver20/XMLSchema">
    <id>1</id>
    <url>/old/path</url>
    <protocolType>HTTP</protocolType>
    <parameterFormatType>XML</parameterFormatType>
    <addressingFormatType>ipaddress</addressingFormatType>
    <ipAddress>10.0.0.1</ipAddress>
    <portNo>80</portNo>
    <httpAuthenticationMethod>none</httpAuthenticationMethod>
    <SubscribeEvent><heartbeat>30</heartbeat></SubscribeEvent>
  </HttpHostNotification>
</HttpHostNotificationList>`

	var (
		mu      sync.Mutex
		lastPUT string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ISAPI/Event/notification/httpHosts" {
			http.NotFound(w, r)
			return
		}
		switch r.Method {
		case http.MethodGet:
			w.Header().Set("Content-Type", "application/xml")
			_, _ = w.Write([]byte(initialXML))
		case http.MethodPut:
			body, _ := io.ReadAll(r.Body)
			mu.Lock()
			lastPUT = string(body)
			mu.Unlock()
			w.Header().Set("Content-Type", "application/xml")
			_, _ = w.Write([]byte(`<ResponseStatus><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>`))
		}
	}))
	defer srv.Close()

	host, portStr, _ := net.SplitHostPort(srv.Listener.Addr().String())
	port, _ := strconv.Atoi(portStr)
	cli := New(host, port, false, "admin", "pass", 3*time.Second)

	// 1. Update with IPv4 target.
	if err := cli.ConfigureHttpHost(context.Background(), "192.168.1.50", 8090, "/api/events/webhook/hikvision?device_id=cam1", "http"); err != nil {
		t.Fatalf("ConfigureHttpHost IP: %v", err)
	}
	mu.Lock()
	put1 := lastPUT
	mu.Unlock()

	for _, want := range []string{
		"<id>1</id>",
		"<url>/api/events/webhook/hikvision?device_id=cam1</url>",
		"<protocolType>HTTP</protocolType>",
		"<addressingFormatType>ipaddress</addressingFormatType>",
		"<ipAddress>192.168.1.50</ipAddress>",
		"<portNo>8090</portNo>",
		"<parameterFormatType>XML</parameterFormatType>",
		"<SubscribeEvent><heartbeat>30</heartbeat></SubscribeEvent>",
	} {
		if !strings.Contains(put1, want) {
			t.Fatalf("PUT XML missing %q:\n%s", want, put1)
		}
	}

	// 2. Update with hostname + HTTPS.
	if err := cli.ConfigureHttpHost(context.Background(), "edge.local", 8443, "api/events/webhook/hikvision", "HTTPS"); err != nil {
		t.Fatalf("ConfigureHttpHost hostname: %v", err)
	}
	mu.Lock()
	put2 := lastPUT
	mu.Unlock()

	for _, want := range []string{
		"<url>/api/events/webhook/hikvision</url>",
		"<protocolType>HTTPS</protocolType>",
		"<addressingFormatType>hostname</addressingFormatType>",
		"<hostName>edge.local</hostName>",
		"<portNo>8443</portNo>",
	} {
		if !strings.Contains(put2, want) {
			t.Fatalf("PUT2 XML missing %q:\n%s", want, put2)
		}
	}
	if strings.Contains(put2, "<ipAddress>") {
		t.Fatalf("expected <ipAddress> removed when switching to hostname:\n%s", put2)
	}
}
