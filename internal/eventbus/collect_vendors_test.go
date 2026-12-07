package eventbus

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/seetong"
)

func hostPortOf(t *testing.T, addr string) (string, int) {
	t.Helper()
	h, pStr, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatalf("SplitHostPort(%q): %v", addr, err)
	}
	p, err := strconv.Atoi(pStr)
	if err != nil {
		t.Fatalf("Atoi(%q): %v", pStr, err)
	}
	return h, p
}

func TestRegisterAllVendorCollectorsIdempotentAndComplete(t *testing.T) {
	RegisterAllVendorCollectors()
	RegisterAllVendorCollectors()

	expectedVendors := []string{
		"dahua", "kbvision", "imou",
		"hikvision", "ezviz",
		"tiandy",
		"seetong", "topsee",
		"xiongmai", "xmeye", "icsee",
		"raysharp",
		"tvt", "secuvision",
		"uniview", "uniarch",
		"tplink", "tapo", "vigi",
	}

	globalRegMu.RLock()
	defer globalRegMu.RUnlock()
	for _, v := range expectedVendors {
		if globalCollectors[v] == nil {
			t.Fatalf("expected collector registered for vendor %q", v)
		}
	}
	if globalFallbackFn == nil {
		t.Fatal("expected global ONVIF fallback collector registered")
	}
	if funcPtr(globalCollectors["raysharp"]) != funcPtr(collectRaysharp) {
		t.Fatal("expected raysharp collector to be session-reusing collectRaysharp, not legacy default")
	}
}

func TestONVIFCandidatePorts(t *testing.T) {
	cases := []struct {
		name string
		dev  config.Device
		want []int
	}{
		{
			name: "tplink HTTPS 443 tries 2020 first",
			dev:  config.Device{Vendor: config.VendorTPLink, Port: 443},
			want: []int{2020, 80},
		},
		{
			name: "tplink zero port tries 2020 first",
			dev:  config.Device{Vendor: config.VendorTPLink, Port: 0},
			want: []int{2020, 80},
		},
		{
			name: "tplink custom port tries custom then 2020",
			dev:  config.Device{Vendor: config.VendorTPLink, Port: 18080},
			want: []int{18080, 2020},
		},
		{
			name: "hikvision port 8000 maps to 80",
			dev:  config.Device{Vendor: config.VendorHikvision, Port: 8000},
			want: []int{80},
		},
		{
			name: "dahua port 37777 maps to 80",
			dev:  config.Device{Vendor: config.VendorDahua, Port: 37777},
			want: []int{80},
		},
		{
			name: "tiandy port 3001 tries 80 and 8081",
			dev:  config.Device{Vendor: config.VendorTiandy, Port: 3001},
			want: []int{80, 8081},
		},
		{
			name: "xiongmai port 34567 tries 8899 and 80",
			dev:  config.Device{Vendor: config.VendorXiongmai, Port: 34567},
			want: []int{8899, 80},
		},
		{
			name: "generic onvif custom port preserved",
			dev:  config.Device{Vendor: config.VendorONVIF, Port: 8080},
			want: []int{8080},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := onvifCandidatePorts(tc.dev)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("onvifCandidatePorts(%+v) = %v, want %v", tc.dev, got, tc.want)
			}
		})
	}
}

func TestCollectHikvisionAlertStreamPreservesJPEGInLRU(t *testing.T) {
	RegisterAllVendorCollectors()
	fakeJPEG := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x01, 0x02, 0xFF, 0xD9}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ISAPI/Event/notification/alertStream" {
			http.NotFound(w, r)
			return
		}
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Digest ") {
			w.Header().Set("WWW-Authenticate", `Digest realm="HIK", nonce="n-hik-1", qop="auth"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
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

		writePart("application/xml", []byte(`<EventNotificationAlert xmlns="http://www.hikvision.com/ver20/XMLSchema"><channelID>2</channelID><dateTime>2026-12-08T03:10:00Z</dateTime><activePostCount>1</activePostCount><eventType>VMD</eventType><eventState>active</eventState><eventDescription>Motion on CH2</eventDescription></EventNotificationAlert>`))
		writePart("image/jpeg", fakeJPEG)
		<-r.Context().Done()
	}))
	defer srv.Close()

	host, port := hostPortOf(t, srv.Listener.Addr().String())
	inv, err := config.LoadInventory(filepath.Join(t.TempDir(), "cameras.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	_ = inv.Upsert(config.Device{
		ID:       "hik-1",
		Name:     "Hik Entrance",
		Vendor:   config.VendorHikvision,
		Host:     host,
		Port:     port,
		Username: "admin",
		Password: "pw1",
	})

	bus := New(config.EventsConfig{
		Enabled:          true,
		BoxID:            "box-hik",
		CaptureSnapshots: false,
		MaxSnapshotCache: 10,
	}, inv)
	defer bus.Close()
	bus.Start(context.Background())

	waitUntil(t, 4*time.Second, "hikvision alert event with cached JPEG", func() bool {
		evs := bus.ListEvents("hik-1", "", 10)
		return len(evs) >= 1
	})

	evs := bus.ListEvents("hik-1", "", 10)
	ev := evs[0]
	if ev.EventType != EventMotion || ev.State != StateStart || ev.Channel != 2 {
		t.Fatalf("unexpected hik event: %+v", ev)
	}
	if !ev.HasSnapshot || ev.SnapshotURL != "/api/events/snapshot?id="+ev.ID {
		t.Fatalf("expected HasSnapshot + SnapshotURL, got %+v", ev)
	}
	gotJPG, ok := bus.GetSnapshot(ev.ID)
	if !ok || !bytes.Equal(gotJPG, fakeJPEG) {
		t.Fatalf("LRU snapshot mismatch: ok=%v len=%d", ok, len(gotJPG))
	}
}

func TestCollectHikvisionISAPI404FallsBackToONVIF(t *testing.T) {
	RegisterAllVendorCollectors()

	// Allocate an immediately-closed port so Port 8000 fallback fails fast with ECONNREFUSED.
	deadLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, deadPort := hostPortOf(t, deadLn.Addr().String())
	_ = deadLn.Close()

	origP8K := hikPort8000FallbackPort
	origP8KTLS := hikPort8000FallbackTLSPort
	hikPort8000FallbackPort = deadPort
	hikPort8000FallbackTLSPort = deadPort
	t.Cleanup(func() {
		hikPort8000FallbackPort = origP8K
		hikPort8000FallbackTLSPort = origP8KTLS
	})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer srv.Close()

	host, port := hostPortOf(t, srv.Listener.Addr().String())
	dev := config.Device{
		ID:       "hik-fallback",
		Name:     "Hik 404",
		Vendor:   config.VendorHikvision,
		Host:     host,
		Port:     port,
		Username: "admin",
		Password: "pw1",
	}

	err = collectHikvision(context.Background(), dev, func(Event) {}, func(string, bool, error) {})
	if !errors.Is(err, ErrFallbackToONVIF) {
		t.Fatalf("expected ErrFallbackToONVIF when ISAPI 404 and Port 8000 unreachable, got %v", err)
	}
}

func TestCollectRaysharpReusesSessionAcrossTicks(t *testing.T) {
	RegisterAllVendorCollectors()
	origPoll := raysharpPollInterval
	raysharpPollInterval = 40 * time.Millisecond
	t.Cleanup(func() { raysharpPollInterval = origPoll })

	var (
		loginCount atomic.Int32
		checkCount atomic.Int32
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/API/Web/Login":
			if !strings.HasPrefix(r.Header.Get("Authorization"), "Digest ") {
				w.Header().Set("WWW-Authenticate", `Digest realm="Raysharp", nonce="n-rs", qop="auth"`)
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			loginCount.Add(1)
			w.Header().Set("Set-Cookie", "session_80=SESS-RS; Path=/")
			w.Header().Set("X-csrftoken", "CSRF-RS")
			_, _ = w.Write([]byte(`{"result":"success","data":{}}`))
		case "/API/Event/Check":
			if r.Header.Get("X-csrftoken") != "CSRF-RS" || r.Header.Get("Cookie") != "session_80=SESS-RS" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			n := checkCount.Add(1)
			if n == 1 {
				_, _ = w.Write([]byte(`{"result":"success","data":{"reader_id":7,"sequence":1,"lap_number":0,"alarm_list":[{"time":"2026-12-08 03:11:00","channel_alarm":[{"channel":"CH1","channel_name":"Front","motion_alarm":true}]}]}}`))
				return
			}
			_, _ = w.Write([]byte(fmt.Sprintf(`{"result":"success","data":{"reader_id":7,"sequence":%d,"lap_number":0,"alarm_list":[]}}`, n)))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	host, port := hostPortOf(t, srv.Listener.Addr().String())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var (
		mu  sync.Mutex
		evs []Event
	)
	done := make(chan error, 1)
	go func() {
		done <- collectRaysharp(ctx, config.Device{
			ID:       "rs-1",
			Name:     "Raysharp NVR",
			Vendor:   config.VendorRaysharp,
			Host:     host,
			Port:     port,
			Username: "admin",
			Password: "pw1",
		}, func(ev Event) {
			mu.Lock()
			evs = append(evs, ev)
			mu.Unlock()
		}, func(string, bool, error) {})
	}()

	waitUntil(t, 3*time.Second, "at least 3 Raysharp poll ticks", func() bool {
		return checkCount.Load() >= 3
	})
	cancel()
	<-done

	if got := loginCount.Load(); got != 1 {
		t.Fatalf("expected exactly 1 Raysharp login across %d ticks, got %d", checkCount.Load(), got)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(evs) < 1 || evs[0].EventType != EventMotion || evs[0].Channel != 1 {
		t.Fatalf("unexpected Raysharp events: %+v", evs)
	}
}

func TestCollectSeetongSharedMuxAndNeverONVIFFallback(t *testing.T) {
	RegisterAllVendorCollectors()

	// 1. Unreachable Seetong MUST NEVER return ErrFallbackToONVIF!
	deadLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	deadHost, deadPort := hostPortOf(t, deadLn.Addr().String())
	_ = deadLn.Close()

	err = collectSeetong(context.Background(), config.Device{
		ID:       "st-dead",
		Vendor:   config.VendorSeetong,
		Host:     deadHost,
		Port:     deadPort,
		Username: "admin",
		Password: "pw1",
	}, func(Event) {}, func(string, bool, error) {})
	if err == nil {
		t.Fatal("expected error for unreachable Seetong")
	}
	if errors.Is(err, ErrFallbackToONVIF) {
		t.Fatalf("Seetong MUST NEVER fall back to ONVIF, got %v", err)
	}

	// 2. Live mock Seetong :8091 server pushing start (Alarm_flag="1") and end ("0").
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		const sid = "SES-TEST-1"
		for {
			raw, err := seetong.ReadFrame(conn)
			if err != nil {
				return
			}
			env, err := seetong.DecodeEnvelope(raw)
			if err != nil {
				return
			}
			switch env.Header.MsgType {
			case seetong.MsgTypeUserAuth:
				resp := seetong.BuildEnvelope(seetong.MsgTypeUserAuth, seetong.CodeUserAuth, 0, 0, sid,
					`<USER_AUTH_RESPONSE Sessionid="`+sid+`" Group="Administrator"/>`)
				_ = seetong.WriteFrame(conn, resp)
			case seetong.MsgTypeAlarm:
				if env.Header.MsgCode == seetong.CodeAlarmSubscribe {
					resp := seetong.BuildEnvelope(seetong.MsgTypeAlarm, seetong.CodeAlarmSubscribe, 0, 0, sid,
						`<ALARM_SUBSCRIBE Result="0"/>`)
					_ = seetong.WriteFrame(conn, resp)
					startFrame := seetong.BuildEnvelope(seetong.MsgTypeAlarmReport, seetong.CodeReportAlarm, 0, 0, sid,
						`<ALARM_INFO Alarm_code="40" Alarm_flag="1" Alarm_level="1" Alarm_data="HumanFormAlarmOn"/><ALARM_TIME Year="2026" Month="12" Day="8" Hour="3" Minute="15" Second="1"/>`)
					endFrame := seetong.BuildEnvelope(seetong.MsgTypeAlarmReport, seetong.CodeReportAlarm, 0, 0, sid,
						`<ALARM_INFO Alarm_code="40" Alarm_flag="0" Alarm_level="1" Alarm_data="HumanFormAlarmOff"/><ALARM_TIME Year="2026" Month="12" Day="8" Hour="3" Minute="15" Second="3"/>`)
					_ = seetong.WriteFrame(conn, startFrame)
					_ = seetong.WriteFrame(conn, endFrame)
				}
			case seetong.MsgTypeHeartbeat:
				resp := seetong.BuildEnvelope(seetong.MsgTypeHeartbeat, "0", 0, 0, sid, `<HEARTBEAT/>`)
				_ = seetong.WriteFrame(conn, resp)
			}
		}
	}()

	host, port := hostPortOf(t, ln.Addr().String())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var (
		mu  sync.Mutex
		evs []Event
	)
	done := make(chan error, 1)
	go func() {
		done <- collectSeetong(ctx, config.Device{
			ID:       "st-live",
			Name:     "Seetong Hall",
			Vendor:   config.VendorSeetong,
			Host:     host,
			Port:     port,
			Username: "admin",
			Password: "pw1",
		}, func(ev Event) {
			mu.Lock()
			evs = append(evs, ev)
			mu.Unlock()
		}, func(string, bool, error) {})
	}()

	waitUntil(t, 3*time.Second, "seetong start+end events", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(evs) >= 2
	})
	cancel()
	<-done

	mu.Lock()
	defer mu.Unlock()
	if evs[0].EventType != EventHuman || evs[0].State != StateStart || evs[0].Channel != 1 {
		t.Fatalf("unexpected seetong start event: %+v", evs[0])
	}
	if evs[1].EventType != EventHuman || evs[1].State != StateEnd || evs[1].Channel != 1 {
		t.Fatalf("unexpected seetong end event: %+v", evs[1])
	}
}

func TestCollectTVTAuthorityDeniedAndTiandyAndUniviewTPLinkFallbackToONVIF(t *testing.T) {
	RegisterAllVendorCollectors()

	// 1. Uniview & TP-Link immediately return ErrFallbackToONVIF.
	if err := collectUniview(context.Background(), config.Device{Vendor: config.VendorUniview}, nil, nil); !errors.Is(err, ErrFallbackToONVIF) {
		t.Fatalf("uniview expected ErrFallbackToONVIF, got %v", err)
	}
	if err := collectTPLink(context.Background(), config.Device{Vendor: config.VendorTPLink}, nil, nil); !errors.Is(err, ErrFallbackToONVIF) {
		t.Fatalf("tplink expected ErrFallbackToONVIF, got %v", err)
	}

	// 2. Tiandy unreachable NVSS -> ErrFallbackToONVIF.
	deadLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	deadHost, deadPort := hostPortOf(t, deadLn.Addr().String())
	_ = deadLn.Close()
	origTiandy := tiandyNVSSPortOverride
	tiandyNVSSPortOverride = deadPort
	t.Cleanup(func() { tiandyNVSSPortOverride = origTiandy })

	if err := collectTiandy(context.Background(), config.Device{
		ID:       "tiandy-legacy",
		Vendor:   config.VendorTiandy,
		Host:     deadHost,
		Port:     8081,
		Username: "admin",
		Password: "pw1",
	}, func(Event) {}, func(string, bool, error) {}); !errors.Is(err, ErrFallbackToONVIF) {
		t.Fatalf("tiandy unreachable expected ErrFallbackToONVIF, got %v", err)
	}

	// 3. TVT ONVIF-only account (rejects /doLogin XML, answers ONVIF) -> ErrAuthorityDenied -> ErrFallbackToONVIF!
	tvtSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/reqLogin":
			w.Header().Set("Content-Type", "application/xml")
			_, _ = w.Write([]byte(`<?xml version="1.0" encoding="utf-8"?><response version="1.0" systemType="NVMS-9000"><status>success</status><content><nonce>NONCE123</nonce><sessionId>{SID-RTSP}</sessionId><token>TOK-1</token></content></response>`))
		case "/doLogin":
			w.Header().Set("Content-Type", "application/xml")
			_, _ = w.Write([]byte(`<?xml version="1.0" encoding="utf-8"?><response version="1.0" systemType="NVMS-9000"><status>failed</status><errorCode>536870948</errorCode></response>`))
		case "/onvif/device_service":
			w.Header().Set("Content-Type", "application/soap+xml")
			_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><tds:GetDeviceInformationResponse xmlns:tds="http://www.onvif.org/ver10/device/wsdl"><tds:Manufacturer>TVT</tds:Manufacturer><tds:Model>NVR</tds:Model><tds:FirmwareVersion>1.4.8</tds:FirmwareVersion><tds:SerialNumber>SN1</tds:SerialNumber></tds:GetDeviceInformationResponse></s:Body></s:Envelope>`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer tvtSrv.Close()
	tvtHost, tvtPort := hostPortOf(t, tvtSrv.Listener.Addr().String())
	err = collectTVT(context.Background(), config.Device{
		ID:       "tvt-rtsp",
		Vendor:   config.VendorTVT,
		Host:     tvtHost,
		Port:     tvtPort,
		Username: "rtsp",
		Password: "pw1",
	}, func(Event) {}, func(string, bool, error) {})
	if !errors.Is(err, ErrFallbackToONVIF) {
		t.Fatalf("tvt ONVIF-only account expected ErrFallbackToONVIF, got %v", err)
	}
}

func TestCollectONVIFFallbackStopsCleanlyOnPullPointUnsupported(t *testing.T) {
	RegisterAllVendorCollectors()

	var pullCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		s := string(body)
		w.Header().Set("Content-Type", "application/soap+xml; charset=utf-8")
		switch {
		case strings.Contains(s, "GetSystemDateAndTime"):
			_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><tds:GetSystemDateAndTimeResponse xmlns:tds="http://www.onvif.org/ver10/device/wsdl"><tds:SystemDateAndTime><tt:UTCDateTime xmlns:tt="http://www.onvif.org/ver10/schema"><tt:Time><tt:Hour>3</tt:Hour><tt:Minute>0</tt:Minute><tt:Second>0</tt:Second></tt:Time><tt:Date><tt:Year>2026</tt:Year><tt:Month>12</tt:Month><tt:Day>8</tt:Day></tt:Date></tt:UTCDateTime></tds:SystemDateAndTime></tds:GetSystemDateAndTimeResponse></s:Body></s:Envelope>`))
		case strings.Contains(s, "GetServices"):
			_, _ = fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><tds:GetServicesResponse xmlns:tds="http://www.onvif.org/ver10/device/wsdl"><tds:Service><tds:Namespace>http://www.onvif.org/ver10/events/wsdl</tds:Namespace><tds:XAddr>http://%s/onvif/event_service</tds:XAddr><tds:Capabilities><tev:Capabilities xmlns:tev="http://www.onvif.org/ver10/events/wsdl" WSPullPointSupport="false" MaxPullPoints="0"/></tds:Capabilities></tds:Service></tds:GetServicesResponse></s:Body></s:Envelope>`, r.Host)
		case strings.Contains(s, "CreatePullPointSubscription"):
			pullCalls.Add(1)
			w.WriteHeader(http.StatusInternalServerError)
		default:
			_, _ = fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><tev:GetServiceCapabilitiesResponse xmlns:tev="http://www.onvif.org/ver10/events/wsdl"><tev:Capabilities WSPullPointSupport="false" MaxPullPoints="0"/></tev:GetServiceCapabilitiesResponse></s:Body></s:Envelope>`)
		}
	}))
	defer srv.Close()

	host, port := hostPortOf(t, srv.Listener.Addr().String())
	origTPPort := tplinkDefaultONVIFPort
	tplinkDefaultONVIFPort = port
	t.Cleanup(func() { tplinkDefaultONVIFPort = origTPPort })

	inv, err := config.LoadInventory(filepath.Join(t.TempDir(), "cameras.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	// TP-Link configured with HTTPS :443 -> collectTPLink falls back to ONVIF -> tries tplinkDefaultONVIFPort!
	_ = inv.Upsert(config.Device{
		ID:       "tp-unsupported",
		Name:     "Tapo No-PullPoint",
		Vendor:   config.VendorTPLink,
		Host:     host,
		Port:     443,
		Username: "admin",
		Password: "pw1",
	})

	bus := New(config.EventsConfig{Enabled: true, BoxID: "box-onvif"}, inv)
	defer bus.Close()
	bus.Start(context.Background())

	waitUntil(t, 3*time.Second, "supervisor parks unsupported ONVIF worker", func() bool {
		cols := bus.CollectorStatuses()
		return len(cols) == 1 && cols[0].Mode == "unsupported"
	})

	cols := bus.CollectorStatuses()
	if cols[0].Reconnects != 0 {
		t.Fatalf("expected 0 reconnect loops when ONVIF PullPoint is unsupported, got %d", cols[0].Reconnects)
	}
	if pullCalls.Load() != 0 {
		t.Fatalf("expected 0 CreatePullPointSubscription calls when WSPullPointSupport=false, got %d", pullCalls.Load())
	}
}

func TestCollectorRespectsPerDeviceProxyDialer(t *testing.T) {
	RegisterAllVendorCollectors()

	var proxyHits atomic.Int32
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodConnect {
			proxyHits.Add(1)
		}
		http.Error(w, "proxy test stop", http.StatusBadGateway)
	}))
	defer proxySrv.Close()

	dev := config.Device{
		ID:       "dahua-proxied",
		Name:     "Remote Dahua",
		Vendor:   config.VendorDahua,
		Host:     "198.51.100.44",
		Port:     37777,
		Username: "admin",
		Password: "pw1",
		Proxy:    proxySrv.URL,
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = collectDahua(ctx, dev, func(Event) {}, func(string, bool, error) {})
	if proxyHits.Load() < 1 {
		t.Fatalf("expected collectDahua to dial via device proxy %s, got %d CONNECT requests", proxySrv.URL, proxyHits.Load())
	}
}
