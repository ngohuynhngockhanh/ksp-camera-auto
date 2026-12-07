package dahua

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const testFixtureCred = "fixture-cred-only"

func TestParseNTPConfigLines(t *testing.T) {
	v := parseConfigLines("table.NTP.Enable=true\r\ntable.NTP.Address=time.google.com\r\ntable.NTP.TimeZone=12\r\n")
	if v["Enable"] != "true" || v["Address"] != "time.google.com" || v["TimeZone"] != "12" {
		t.Fatalf("unexpected config: %#v", v)
	}
}

func TestGetSetTimeConfigPureDVRIP_ZeroHTTP80(t *testing.T) {
	var mu sync.Mutex
	curTime := "2026-12-07 10:18:31"
	ntpTable := map[string]any{
		"Enable":       false,
		"Address":      "clock.isc.org",
		"Port":         float64(123),
		"TimeZone":     float64(12),
		"UpdatePeriod": float64(10),
		"TimeZoneDesc": "",
		"KeepExtra":    "preserved",
	}
	localesTable := map[string]any{
		"DSTEnable":  false,
		"TimeFormat": "dd-MM-yyyy HH:mm:ss",
		"DSTStart":   map[string]any{"Month": float64(3), "Week": float64(2), "Day": float64(0), "Hour": float64(2), "Minute": float64(0)},
		"DSTEnd":     map[string]any{"Month": float64(11), "Week": float64(1), "Day": float64(0), "Hour": float64(2), "Minute": float64(0)},
	}
	var ntpAdjusted atomic.Int32

	srv := startFakeDVRIPRPCServer(t, func(method string, object int64, params map[string]any) (any, any, any) {
		mu.Lock()
		defer mu.Unlock()
		switch method {
		case "global.getCurrentTime":
			return true, map[string]any{"time": curTime, "utc": 1796613511}, nil
		case "global.setCurrentTime":
			if s, ok := params["time"].(string); ok {
				curTime = s
			}
			return true, nil, nil
		case "configManager.getConfig":
			switch anyString(params["name"]) {
			case "NTP":
				return true, map[string]any{"table": deepCopyMap(ntpTable)}, nil
			case "Locales":
				return true, map[string]any{"table": deepCopyMap(localesTable)}, nil
			case "Web":
				return true, map[string]any{"table": map[string]any{"Enable": true, "Port": 81}}, nil
			}
		case "configManager.setConfig":
			tbl, _ := params["table"].(map[string]any)
			switch anyString(params["name"]) {
			case "NTP":
				ntpTable = deepCopyMap(tbl)
				return true, nil, nil
			case "Locales":
				localesTable = deepCopyMap(tbl)
				return true, nil, nil
			}
		case "netApp.adjustTimeWithNTP":
			ntpAdjusted.Add(1)
			return true, nil, nil
		case "netApp.getLastStatusWithNTP":
			return true, map[string]any{"Info": map[string]any{"LastStatus": true, "Time": "2026-12-07 09:29:20"}}, nil
		}
		return false, nil, map[string]any{"code": 268632064, "message": "InterfaceNotFound"}
	})

	host, portStr, _ := net.SplitHostPort(srv.addr)
	port, _ := strconv.Atoi(portStr)
	ctx := context.Background()

	// 1. Package-level GetTimeConfigWithPort over pure DVRIP (no HTTP :80 exists!).
	got, err := GetTimeConfigWithPort(ctx, host, port, "live", testFixtureCred)
	if err != nil {
		t.Fatalf("GetTimeConfigWithPort: %v", err)
	}
	if got.CurrentTime != "2026-12-07 10:18:31" || got.NTPAddress != "clock.isc.org" || got.TimeZone != 12 || got.UpdatePeriod != 10 {
		t.Fatalf("unexpected TimeConfig: %+v", got)
	}
	if got.ZoneAndDST == nil || got.ZoneAndDST.TimeZoneIndex != 12 || got.ZoneAndDST.DSTEnable || got.ZoneAndDST.TimeFormat != "dd-MM-yyyy HH:mm:ss" {
		t.Fatalf("unexpected ZoneAndDST: %+v", got.ZoneAndDST)
	}
	if got.ZoneAndDST.DSTStart == nil || got.ZoneAndDST.DSTStart.Month != 3 || got.ZoneAndDST.DSTStart.Week != 2 {
		t.Fatalf("unexpected DSTStart: %+v", got.ZoneAndDST.DSTStart)
	}

	// 2. Package-level SetTimeConfigWithPort updates clock + NTP + Locales while preserving unknown NTP fields.
	upd := TimeConfig{
		CurrentTime:  "2026-12-07 12:00:00",
		NTPEnable:    true,
		NTPAddress:   "0.vn.pool.ntp.org",
		NTPPort:      123,
		UpdatePeriod: 60,
		TimeZone:     12,
		TimeZoneDesc: "Bangkok",
		ZoneAndDST: &ZoneAndDST{
			TimeZoneIndex: 12,
			DSTEnable:     true,
			DSTBiasMin:    60,
			TimeFormat:    "yyyy-MM-dd HH:mm:ss",
			DSTStart:      &DSTTimePoint{Month: 4, Week: 1, Day: 0, Hour: 3, Minute: 0},
			DSTEnd:        &DSTTimePoint{Month: 10, Week: 4, Day: 0, Hour: 3, Minute: 0},
		},
	}
	if err := SetTimeConfigWithPort(ctx, host, port, "live", testFixtureCred, upd); err != nil {
		t.Fatalf("SetTimeConfigWithPort: %v", err)
	}

	got2, err := GetTimeConfigWithPort(ctx, host, port, "live", testFixtureCred)
	if err != nil {
		t.Fatalf("GetTimeConfigWithPort after set: %v", err)
	}
	if got2.CurrentTime != "2026-12-07 12:00:00" || !got2.NTPEnable || got2.NTPAddress != "0.vn.pool.ntp.org" || got2.TimeZoneDesc != "Bangkok" {
		t.Fatalf("post-set TimeConfig mismatch: %+v", got2)
	}
	if got2.ZoneAndDST == nil || !got2.ZoneAndDST.DSTEnable || got2.ZoneAndDST.DSTBiasMin != 60 || got2.ZoneAndDST.TimeFormat != "yyyy-MM-dd HH:mm:ss" {
		t.Fatalf("post-set ZoneAndDST mismatch: %+v", got2.ZoneAndDST)
	}
	if got2.ZoneAndDST.DSTStart == nil || got2.ZoneAndDST.DSTStart.Month != 4 {
		t.Fatalf("post-set DSTStart mismatch: %+v", got2.ZoneAndDST.DSTStart)
	}
	mu.Lock()
	if ntpTable["KeepExtra"] != "preserved" {
		t.Fatalf("GET-modify-SET clobbered unrelated NTP field: %#v", ntpTable)
	}
	mu.Unlock()

	// 3. Invalid datetime must fail fast before any RPC.
	if err := SetTimeConfigWithPort(ctx, host, port, "live", testFixtureCred, TimeConfig{CurrentTime: "not-a-date"}); err == nil {
		t.Fatal("expected invalid datetime error")
	}

	// 4. Client direct helpers: GetWebPort, AdjustTimeWithNTP, GetLastNTPStatus, GetZoneAndDST/SetZoneAndDST.
	cl, err := Dial(srv.addr, "live", testFixtureCred, 3*time.Second)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer cl.Close()

	wp, err := cl.GetWebPort()
	if err != nil || wp != 81 {
		t.Fatalf("GetWebPort = (%d, %v), want (81, nil)", wp, err)
	}
	if err := cl.AdjustTimeWithNTP(ctx); err != nil {
		t.Fatalf("AdjustTimeWithNTP: %v", err)
	}
	if ntpAdjusted.Load() != 1 {
		t.Fatalf("expected adjustTimeWithNTP count 1, got %d", ntpAdjusted.Load())
	}
	st, err := cl.GetLastNTPStatus(ctx)
	if err != nil || !st.LastStatus || st.Time != "2026-12-07 09:29:20" {
		t.Fatalf("GetLastNTPStatus = (%+v, %v)", st, err)
	}
	z, err := cl.SetZoneAndDST(ctx, ZoneAndDST{TimeZoneIndex: 14, DSTEnable: false, TimeFormat: "dd-MM-yyyy HH:mm:ss"})
	if err != nil || z.TimeZoneIndex != 14 || z.DSTEnable {
		t.Fatalf("SetZoneAndDST = (%+v, %v)", z, err)
	}
}

func TestTimeConfigFallbackUsesDiscoveredWebPort(t *testing.T) {
	var cgiHits atomic.Int32
	var lastSetTime string
	var mu sync.Mutex

	httpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cgiHits.Add(1)
		q := r.URL.Query()
		switch r.URL.Path {
		case "/cgi-bin/global.cgi":
			switch q.Get("action") {
			case "getCurrentTime":
				_, _ = fmt.Fprint(w, "result=2026-12-07 11:22:33\r\n")
			case "setCurrentTime":
				mu.Lock()
				lastSetTime = q.Get("time")
				mu.Unlock()
				_, _ = fmt.Fprint(w, "OK\r\n")
			}
		case "/cgi-bin/configManager.cgi":
			if q.Get("action") == "getConfig" && q.Get("name") == "NTP" {
				_, _ = fmt.Fprint(w, "table.NTP.Enable=true\r\ntable.NTP.Address=pool.ntp.org\r\ntable.NTP.Port=123\r\ntable.NTP.UpdatePeriod=30\r\ntable.NTP.TimeZone=12\r\n")
			} else if q.Get("action") == "getConfig" && q.Get("name") == "Locales" {
				_, _ = fmt.Fprint(w, "table.Locales.DSTEnable=false\r\ntable.Locales.TimeFormat=yyyy-MM-dd HH:mm:ss\r\n")
			} else if q.Get("action") == "setConfig" {
				_, _ = fmt.Fprint(w, "OK\r\n")
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer httpSrv.Close()

	_, webPortStr, _ := net.SplitHostPort(httpSrv.Listener.Addr().String())
	webPort, _ := strconv.Atoi(webPortStr)

	// DVRIP server rejects global.getCurrentTime / setCurrentTime, but advertises Web.Port = webPort (NOT 80!).
	dvripSrv := startFakeDVRIPRPCServer(t, func(method string, object int64, params map[string]any) (any, any, any) {
		if method == "configManager.getConfig" && anyString(params["name"]) == "Web" {
			return true, map[string]any{"table": map[string]any{"Enable": true, "Port": webPort}}, nil
		}
		return false, nil, map[string]any{"code": 268632064, "message": "InterfaceNotFound"}
	})

	host, dvripPortStr, _ := net.SplitHostPort(dvripSrv.addr)
	dvripPort, _ := strconv.Atoi(dvripPortStr)

	cfg, err := GetTimeConfigWithPort(context.Background(), host, dvripPort, "admin", testFixtureCred)
	if err != nil {
		t.Fatalf("GetTimeConfigWithPort CGI fallback via Web.Port=%d failed: %v", webPort, err)
	}
	if cfg.CurrentTime != "2026-12-07 11:22:33" || !cfg.NTPEnable || cfg.NTPAddress != "pool.ntp.org" {
		t.Fatalf("unexpected fallback TimeConfig: %+v", cfg)
	}
	if cgiHits.Load() == 0 {
		t.Fatal("expected HTTP CGI fallback to hit discovered Web.Port")
	}

	if err := SetTimeConfigWithPort(context.Background(), host, dvripPort, "admin", testFixtureCred, TimeConfig{
		CurrentTime: "2026-12-07 14:00:00",
		NTPEnable:   true,
		NTPAddress:  "time.google.com",
	}); err != nil {
		t.Fatalf("SetTimeConfigWithPort CGI fallback via Web.Port=%d failed: %v", webPort, err)
	}
	mu.Lock()
	gotSet := lastSetTime
	mu.Unlock()
	if gotSet != "2026-12-07 14:00:00" {
		t.Fatalf("CGI setCurrentTime = %q, want 2026-12-07 14:00:00", gotSet)
	}
}

func TestTimeConfigAuthFailureDoesNotFallback(t *testing.T) {
	addr, attempts := startCountingLoginErrServer(t, 0x01, 0x00, nil)
	host, portStr, _ := net.SplitHostPort(addr)
	port, _ := strconv.Atoi(portStr)

	if _, err := GetTimeConfigWithPort(context.Background(), host, port, "admin", testFixtureCred); !errors.Is(err, ErrAuthFailed) {
		t.Fatalf("GetTimeConfigWithPort err=%v, want ErrAuthFailed", err)
	}
	if attempts.Load() != 1 {
		t.Fatalf("expected strictly 1 login attempt, got %d", attempts.Load())
	}

	attempts.Store(0)
	if err := SetTimeConfigWithPort(context.Background(), host, port, "admin", testFixtureCred, TimeConfig{NTPEnable: true}); !errors.Is(err, ErrAuthFailed) {
		t.Fatalf("SetTimeConfigWithPort err=%v, want ErrAuthFailed", err)
	}
	if attempts.Load() != 1 {
		t.Fatalf("expected strictly 1 login attempt, got %d", attempts.Load())
	}
}

func deepCopyMap(m map[string]any) map[string]any {
	b, _ := json.Marshal(m)
	var out map[string]any
	_ = json.Unmarshal(b, &out)
	return out
}
