package dahua

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"
	"time"
)

func TestVideoColorObj(t *testing.T) {
	table := []any{
		[]any{map[string]any{"Brightness": float64(50)}},
	}
	obj, err := videoColorObj(table, 0)
	if err != nil {
		t.Fatalf("channel 0: %v", err)
	}
	if toInt(obj["Brightness"]) != 50 {
		t.Errorf("wrong brightness: %v", obj["Brightness"])
	}
	if _, err := videoColorObj(table, 5); err == nil {
		t.Error("expected out-of-range channel error")
	}
	empty := []any{[]any{}}
	if _, err := videoColorObj(empty, 0); err == nil {
		t.Error("expected error for empty color config array")
	}
}

func TestMergeNested(t *testing.T) {
	dst := map[string]any{
		"Flip": false,
		"NightOptions": map[string]any{
			"GainRed":   float64(50),
			"GainGreen": float64(50),
		},
	}
	src := map[string]any{
		"Flip": true,
		"NightOptions": map[string]any{
			"GainRed": float64(80),
		},
	}
	mergeNested(dst, src)
	if dst["Flip"] != true {
		t.Errorf("Flip not merged: %v", dst["Flip"])
	}
	night := dst["NightOptions"].(map[string]any)
	if toInt(night["GainRed"]) != 80 {
		t.Errorf("GainRed not merged: %v", night["GainRed"])
	}
	if toInt(night["GainGreen"]) != 50 {
		t.Errorf("GainGreen clobbered, want untouched 50: %v", night["GainGreen"])
	}
}

func TestMergeNestedReplacesArraysWholesale(t *testing.T) {
	dst := map[string]any{
		"NightOptions": map[string]any{
			"BacklightRegion": []any{float64(1), float64(2), float64(3), float64(4)},
		},
	}
	src := map[string]any{
		"NightOptions": map[string]any{
			"BacklightRegion": []any{float64(9), float64(9)},
		},
	}
	mergeNested(dst, src)
	region := dst["NightOptions"].(map[string]any)["BacklightRegion"].([]any)
	if len(region) != 2 {
		t.Fatalf("expected array replaced wholesale (len 2), got %v", region)
	}
}

func TestParseCapsLines(t *testing.T) {
	body := "caps.Flip=true\r\ncaps.Mirror=false\r\ncaps.WhiteBalance=2\r\n\r\n"
	caps := parseCapsLines(body)
	if caps["Flip"] != "true" {
		t.Errorf("Flip = %v", caps["Flip"])
	}
	if caps["Mirror"] != "false" {
		t.Errorf("Mirror = %v", caps["Mirror"])
	}
	if caps["WhiteBalance"] != "2" {
		t.Errorf("WhiteBalance = %v", caps["WhiteBalance"])
	}
}

func TestMergeNestedCoercesNumericStrings(t *testing.T) {
	dst := map[string]any{
		"DayNightColor": float64(1),
		"WhiteBalance":  "Auto",
	}
	src := map[string]any{
		"DayNightColor": "0",
		"WhiteBalance":  "Sunny",
	}
	mergeNested(dst, src)
	n, ok := dst["DayNightColor"].(float64)
	if !ok || n != 0 {
		t.Fatalf("expected DayNightColor coerced to float64(0), got %T(%v)", dst["DayNightColor"], dst["DayNightColor"])
	}
	if dst["WhiteBalance"] != "Sunny" {
		t.Fatalf("expected WhiteBalance string preserved, got %v", dst["WhiteBalance"])
	}
}

func TestGetVideoInputCapsPureDVRIP_CapsExThenCaps(t *testing.T) {
	var failCapsEx atomic.Bool
	var capsExCalls atomic.Int32
	var capsCalls atomic.Int32

	srv := startFakeDVRIPRPCServer(t, func(method string, object int64, params map[string]any) (any, any, any) {
		switch method {
		case "devVideoInput.getCapsEx":
			capsExCalls.Add(1)
			if failCapsEx.Load() {
				return false, nil, map[string]any{"code": 268632064, "message": "InterfaceNotFound"}
			}
			return true, map[string]any{
				"caps": map[string]any{
					"VideoInColor": map[string]any{
						"Brightness": true,
						"Style":      map[string]any{"SupportList": []any{"Gentle", "Standard", "Flamboyant"}},
					},
					"VideoImageControl": map[string]any{
						"Flip":     true,
						"Mirror":   true,
						"Rotate90": false,
					},
					"LightingControl": map[string]any{
						"LightTypeComplex": []any{"InfraredLight", "WhiteLight", "AIMixLight"},
					},
				},
			}, nil
		case "devVideoInput.getCaps":
			capsCalls.Add(1)
			return true, map[string]any{
				"caps": map[string]any{
					"Flip":         true,
					"Mirror":       false,
					"WhiteBalance": float64(2),
				},
			}, nil
		}
		return false, nil, map[string]any{"code": 268632064, "message": "InterfaceNotFound"}
	})

	host, portStr, _ := net.SplitHostPort(srv.addr)
	port, _ := strconv.Atoi(portStr)

	// 1. Primary path: devVideoInput.getCapsEx succeeds over pure DVRIP (zero HTTP).
	caps, err := GetVideoInputCapsWithPort(context.Background(), host, port, "admin", testFixtureCred, 0, 3*time.Second)
	if err != nil {
		t.Fatalf("GetVideoInputCapsWithPort (getCapsEx): %v", err)
	}
	if capsExCalls.Load() != 1 || capsCalls.Load() != 0 {
		t.Fatalf("expected getCapsEx=1 getCaps=0, got %d/%d", capsExCalls.Load(), capsCalls.Load())
	}
	if caps["Flip"] != true || caps["Mirror"] != true || caps["Rotate90"] != false {
		t.Fatalf("expected promoted VideoImageControl flags, got Flip=%v Mirror=%v Rotate90=%v", caps["Flip"], caps["Mirror"], caps["Rotate90"])
	}
	if _, ok := caps["LightingControl"].(map[string]any); !ok {
		t.Fatalf("expected nested LightingControl preserved, got %#v", caps["LightingControl"])
	}

	// 2. Fallback inside DVRIP: getCapsEx unsupported -> devVideoInput.getCaps succeeds.
	failCapsEx.Store(true)
	caps2, err := GetVideoInputCapsWithPort(context.Background(), host, port, "admin", testFixtureCred, 0, 3*time.Second)
	if err != nil {
		t.Fatalf("GetVideoInputCapsWithPort (getCaps fallback): %v", err)
	}
	if capsCalls.Load() != 1 {
		t.Fatalf("expected getCaps=1, got %d", capsCalls.Load())
	}
	if caps2["Flip"] != true || caps2["Mirror"] != false || toInt(caps2["WhiteBalance"]) != 2 {
		t.Fatalf("unexpected getCaps result: %#v", caps2)
	}
}

func TestGetVideoInputCapsFallbackUsesDiscoveredWebPort(t *testing.T) {
	var cgiHits atomic.Int32
	httpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cgiHits.Add(1)
		if r.URL.Path == "/cgi-bin/devVideoInput.cgi" && r.URL.Query().Get("action") == "getCaps" {
			_, _ = fmt.Fprint(w, "caps.Flip=true\r\ncaps.Rotate90=false\r\n")
			return
		}
		http.NotFound(w, r)
	}))
	defer httpSrv.Close()

	_, webPortStr, _ := net.SplitHostPort(httpSrv.Listener.Addr().String())
	webPort, _ := strconv.Atoi(webPortStr)

	dvripSrv := startFakeDVRIPRPCServer(t, func(method string, object int64, params map[string]any) (any, any, any) {
		if method == "configManager.getConfig" && anyString(params["name"]) == "Web" {
			return true, map[string]any{"table": map[string]any{"Enable": true, "Port": webPort}}, nil
		}
		return false, nil, map[string]any{"code": 268632064, "message": "InterfaceNotFound"}
	})
	host, dvripPortStr, _ := net.SplitHostPort(dvripSrv.addr)
	dvripPort, _ := strconv.Atoi(dvripPortStr)

	caps, err := GetVideoInputCapsWithPort(context.Background(), host, dvripPort, "admin", testFixtureCred, 0, 3*time.Second)
	if err != nil {
		t.Fatalf("GetVideoInputCapsWithPort CGI fallback via Web.Port=%d: %v", webPort, err)
	}
	if cgiHits.Load() != 1 || caps["Flip"] != "true" || caps["Rotate90"] != "false" {
		t.Fatalf("unexpected CGI fallback result: hits=%d caps=%#v", cgiHits.Load(), caps)
	}
}
