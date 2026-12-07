package hik

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"sync"
	"testing"
	"time"
)

func TestClientPrivacyMaskRoundTripAndSentinels(t *testing.T) {
	var (
		mu      sync.Mutex
		mode    = "ok"
		xmlBody = `<?xml version="1.0" encoding="UTF-8"?>
<PrivacyMask version="2.0" xmlns="http://www.isapi.org/ver20/XMLSchema">
<enabled>false</enabled>
<normalizedScreenSize><normalizedScreenWidth>704</normalizedScreenWidth><normalizedScreenHeight>576</normalizedScreenHeight></normalizedScreenSize>
<PrivacyMaskRegionList version="2.0" xmlns="http://www.isapi.org/ver20/XMLSchema"></PrivacyMaskRegionList>
</PrivacyMask>`
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch mode {
		case "lowpriv":
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`<ResponseStatus><statusCode>4</statusCode><statusString>Invalid Operation</statusString><subStatusCode>lowPrivilege</subStatusCode></ResponseStatus>`))
			return
		case "unsup":
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`<ResponseStatus><statusCode>4</statusCode><statusString>Invalid Operation</statusString><subStatusCode>notSupport</subStatusCode></ResponseStatus>`))
			return
		}
		switch r.Method {
		case http.MethodGet:
			_, _ = w.Write([]byte(xmlBody))
		case http.MethodDelete:
			_, _ = w.Write([]byte(`<ResponseStatus><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>`))
		case http.MethodPut:
			b, _ := io.ReadAll(r.Body)
			xmlBody = string(b)
			_, _ = w.Write([]byte(`<ResponseStatus><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>`))
		}
	}))
	defer srv.Close()

	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())
	cli := Dial(u.Hostname(), port, false, "admin", t.Name(), 3*time.Second)
	defer cli.Close()

	ctx := context.Background()
	en := true
	zones := []PrivacyMaskZone{{X: 20, Y: 30, W: 140, H: 90}}
	got, err := cli.SetPrivacyMask(ctx, 1, &en, &zones)
	if err != nil || !got.Enabled || len(got.Zones) != 1 || got.Zones[0] != zones[0] {
		t.Fatalf("SetPrivacyMask = (%+v, %v), want %+v", got, err, zones)
	}

	mu.Lock()
	mode = "lowpriv"
	mu.Unlock()
	if _, err := cli.GetPrivacyMask(ctx, 1); !errors.Is(err, ErrLowPrivilege) {
		t.Fatalf("expected ErrLowPrivilege, got %v", err)
	}

	mu.Lock()
	mode = "unsup"
	mu.Unlock()
	if _, err := cli.GetPrivacyMask(ctx, 1); !errors.Is(err, ErrPrivacyMaskUnsupported) {
		t.Fatalf("expected ErrPrivacyMaskUnsupported, got %v", err)
	}
}
