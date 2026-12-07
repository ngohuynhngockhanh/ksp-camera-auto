package isapi

import (
	"context"
	"encoding/xml"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func newTestISAPIClientFromURL(t *testing.T, rawURL string) *Client {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("parse url: %v", err)
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatalf("parse port: %v", err)
	}
	return New(u.Hostname(), port, u.Scheme == "https", "admin", t.Name(), 5*time.Second)
}

func TestPrivacyMaskISAPI_BottomLeftYAxisFlipAndRoundTrip(t *testing.T) {
	var (
		mu          sync.Mutex
		deleteCalls int
		lastPutXML  string
		currentXML  = `<?xml version="1.0" encoding="UTF-8" ?>
<PrivacyMask version="2.0" xmlns="http://www.isapi.org/ver20/XMLSchema">
<enabled>true</enabled>
<normalizedScreenSize>
<normalizedScreenWidth>704</normalizedScreenWidth>
<normalizedScreenHeight>576</normalizedScreenHeight>
</normalizedScreenSize>
<PrivacyMaskRegionList version="2.0" xmlns="http://www.isapi.org/ver20/XMLSchema">
<PrivacyMaskRegion>
<id>1</id>
<enabled>true</enabled>
<RegionCoordinatesList>
<RegionCoordinates><positionX>0</positionX><positionY>576</positionY></RegionCoordinates>
<RegionCoordinates><positionX>352</positionX><positionY>576</positionY></RegionCoordinates>
<RegionCoordinates><positionX>352</positionX><positionY>288</positionY></RegionCoordinates>
<RegionCoordinates><positionX>0</positionX><positionY>288</positionY></RegionCoordinates>
</RegionCoordinatesList>
<maskType>gray</maskType>
</PrivacyMaskRegion>
</PrivacyMaskRegionList>
</PrivacyMask>`
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/ISAPI/System/Video/inputs/channels/1/privacyMask":
			w.Header().Set("Content-Type", "application/xml")
			_, _ = w.Write([]byte(currentXML))
		case r.Method == http.MethodDelete && r.URL.Path == "/ISAPI/System/Video/inputs/channels/1/privacyMask/regions":
			deleteCalls++
			w.Header().Set("Content-Type", "application/xml")
			_, _ = w.Write([]byte(`<ResponseStatus><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>`))
		case r.Method == http.MethodPut && r.URL.Path == "/ISAPI/System/Video/inputs/channels/1/privacyMask":
			body, _ := io.ReadAll(r.Body)
			lastPutXML = string(body)
			currentXML = lastPutXML
			w.Header().Set("Content-Type", "application/xml")
			_, _ = w.Write([]byte(`<ResponseStatus><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cli := newTestISAPIClientFromURL(t, srv.URL)
	ctx := context.Background()

	// 1. GET must convert ISAPI bottom-left Y [288..576] -> top-left Y=0, H=288 (top-left quadrant!).
	pm, err := cli.GetPrivacyMask(ctx, 1)
	if err != nil {
		t.Fatalf("GetPrivacyMask: %v", err)
	}
	if !pm.Enabled || pm.CanvasW != 704 || pm.CanvasH != 576 || pm.MaxZones != 4 || len(pm.Zones) != 1 {
		t.Fatalf("unexpected GetPrivacyMask: %+v", pm)
	}
	wantTL := PrivacyMaskZone{X: 0, Y: 0, W: 352, H: 288}
	if pm.Zones[0] != wantTL {
		t.Fatalf("zone[0] = %+v, want top-left quadrant %+v", pm.Zones[0], wantTL)
	}

	// 2. PUT 2 zones: top-left {10, 20, 100, 80} and bottom-right {504, 476, 200, 100}.
	en := true
	two := []PrivacyMaskZone{
		{X: 10, Y: 20, W: 100, H: 80},   // top-left y=[20..100] -> bottom-left positionY=[476..556]
		{X: 504, Y: 476, W: 200, H: 100}, // bottom-right y=[476..576] -> bottom-left positionY=[0..100]
	}
	pm2, err := cli.SetPrivacyMask(ctx, 1, &en, &two)
	if err != nil {
		t.Fatalf("SetPrivacyMask 2 zones: %v", err)
	}
	if !pm2.Enabled || len(pm2.Zones) != 2 || pm2.Zones[0] != two[0] || pm2.Zones[1] != two[1] {
		t.Fatalf("read-back 2 zones = %+v, want %+v", pm2.Zones, two)
	}

	mu.Lock()
	putBody := lastPutXML
	del1 := deleteCalls
	mu.Unlock()
	if del1 != 1 {
		t.Fatalf("expected 1 DELETE .../regions before PUT, got %d", del1)
	}
	// Verify root version/xmlns, normalizedScreenSize, maskType, 1-based IDs, and exact bottom-left coords!
	if !strings.Contains(putBody, `version="2.0" xmlns="http://www.isapi.org/ver20/XMLSchema"`) {
		t.Fatalf("root version/xmlns not preserved: %s", putBody)
	}
	if !strings.Contains(putBody, "<maskType>gray</maskType>") {
		t.Fatalf("maskType not preserved: %s", putBody)
	}
	var doc privacyMaskDoc
	if err := xml.Unmarshal([]byte(putBody), &doc); err != nil {
		t.Fatalf("unmarshal PUT XML: %v", err)
	}
	if len(doc.RegionList.Regions) != 2 || doc.RegionList.Regions[0].ID != 1 || doc.RegionList.Regions[1].ID != 2 {
		t.Fatalf("expected 1-based IDs 1,2; got %+v", doc.RegionList.Regions)
	}
	pts0 := doc.RegionList.Regions[0].Coordinates.Points
	wantPts0 := []privacyMaskPointXML{
		{X: 10, Y: 556},  // TL (576 - 20 = 556)
		{X: 110, Y: 556}, // TR
		{X: 110, Y: 476}, // BR (576 - 100 = 476)
		{X: 10, Y: 476},  // BL
	}
	if len(pts0) != 4 || pts0[0] != wantPts0[0] || pts0[1] != wantPts0[1] || pts0[2] != wantPts0[2] || pts0[3] != wantPts0[3] {
		t.Fatalf("region 1 wire points = %+v, want %+v", pts0, wantPts0)
	}
	pts1 := doc.RegionList.Regions[1].Coordinates.Points
	wantPts1 := []privacyMaskPointXML{
		{X: 504, Y: 100}, // TL (576 - 476 = 100)
		{X: 704, Y: 100}, // TR
		{X: 704, Y: 0},   // BR (576 - 576 = 0)
		{X: 504, Y: 0},   // BL
	}
	if len(pts1) != 4 || pts1[0] != wantPts1[0] || pts1[1] != wantPts1[1] || pts1[2] != wantPts1[2] || pts1[3] != wantPts1[3] {
		t.Fatalf("region 2 wire points = %+v, want %+v", pts1, wantPts1)
	}

	// 3. Toggle enabled=false WITHOUT zones -> must NOT call DELETE and must preserve both zones!
	off := false
	pmOff, err := cli.SetPrivacyMask(ctx, 1, &off, nil)
	if err != nil {
		t.Fatalf("SetPrivacyMask disable only: %v", err)
	}
	if pmOff.Enabled || len(pmOff.Zones) != 2 {
		t.Fatalf("expected disabled with 2 preserved zones, got %+v", pmOff)
	}
	mu.Lock()
	delAfterToggle := deleteCalls
	mu.Unlock()
	if delAfterToggle != 1 {
		t.Fatalf("toggle-only should not DELETE regions, got %d deletes", delAfterToggle)
	}

	// 4. Shrink 2 -> 1 -> 0 zones.
	one := []PrivacyMaskZone{{X: 10, Y: 20, W: 100, H: 80}}
	pm1, err := cli.SetPrivacyMask(ctx, 1, &en, &one)
	if err != nil || !pm1.Enabled || len(pm1.Zones) != 1 || pm1.Zones[0] != one[0] {
		t.Fatalf("shrink 2->1 = %+v, err=%v", pm1, err)
	}
	empty := []PrivacyMaskZone{}
	pm0, err := cli.SetPrivacyMask(ctx, 1, &off, &empty)
	if err != nil || pm0.Enabled || len(pm0.Zones) != 0 {
		t.Fatalf("shrink 1->0 = %+v, err=%v", pm0, err)
	}
}

func TestPrivacyMaskISAPI_InputProxyFallbackAndDeleteNotSupported(t *testing.T) {
	var (
		mu        sync.Mutex
		proxyXML  = `<?xml version="1.0" encoding="UTF-8"?><PrivacyMask version="2.0" xmlns="http://www.isapi.org/ver20/XMLSchema"><enabled>false</enabled><normalizedScreenSize><normalizedScreenWidth>1000</normalizedScreenWidth><normalizedScreenHeight>1000</normalizedScreenHeight></normalizedScreenSize><PrivacyMaskRegionList/></PrivacyMask>`
		putPath   string
		delCalled bool
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.URL.Path == "/ISAPI/System/Video/inputs/channels/10/privacyMask":
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`<ResponseStatus><statusCode>4</statusCode><statusString>Invalid Operation</statusString><subStatusCode>notSupport</subStatusCode></ResponseStatus>`))
		case r.Method == http.MethodGet && r.URL.Path == "/ISAPI/ContentMgmt/InputProxy/channels/10/video/privacyMask":
			_, _ = w.Write([]byte(proxyXML))
		case r.Method == http.MethodDelete && r.URL.Path == "/ISAPI/ContentMgmt/InputProxy/channels/10/video/privacyMask/regions":
			delCalled = true
			// Older firmware that rejects DELETE .../regions with 404/notSupport
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`<ResponseStatus><statusCode>4</statusCode><statusString>Invalid Operation</statusString><subStatusCode>notSupport</subStatusCode></ResponseStatus>`))
		case r.Method == http.MethodPut && r.URL.Path == "/ISAPI/ContentMgmt/InputProxy/channels/10/video/privacyMask":
			putPath = r.URL.Path
			body, _ := io.ReadAll(r.Body)
			proxyXML = string(body)
			_, _ = w.Write([]byte(`<ResponseStatus><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cli := newTestISAPIClientFromURL(t, srv.URL)
	ctx := context.Background()

	en := true
	zones := []PrivacyMaskZone{{X: 100, Y: 50, W: 300, H: 200}}
	pm, err := cli.SetPrivacyMask(ctx, 10, &en, &zones)
	if err != nil {
		t.Fatalf("SetPrivacyMask InputProxy fallback: %v", err)
	}
	if !pm.Enabled || pm.CanvasW != 1000 || pm.CanvasH != 1000 || len(pm.Zones) != 1 || pm.Zones[0] != zones[0] {
		t.Fatalf("unexpected InputProxy read-back: %+v", pm)
	}
	mu.Lock()
	defer mu.Unlock()
	if !delCalled || putPath != "/ISAPI/ContentMgmt/InputProxy/channels/10/video/privacyMask" {
		t.Fatalf("delCalled=%v putPath=%q", delCalled, putPath)
	}
}

func TestPrivacyMaskISAPI_ErrorClassification(t *testing.T) {
	t.Run("lowPrivilege_on_PUT", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet {
				_, _ = w.Write([]byte(`<PrivacyMask version="2.0" xmlns="http://www.isapi.org/ver20/XMLSchema"><enabled>false</enabled><normalizedScreenSize><normalizedScreenWidth>704</normalizedScreenWidth><normalizedScreenHeight>576</normalizedScreenHeight></normalizedScreenSize><PrivacyMaskRegionList/></PrivacyMask>`))
				return
			}
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`<ResponseStatus version="1.0" xmlns="http://www.hikvision.com/ver20/XMLSchema"><statusCode>4</statusCode><statusString>Invalid Operation</statusString><subStatusCode>lowPrivilege</subStatusCode></ResponseStatus>`))
		}))
		defer srv.Close()

		cli := newTestISAPIClientFromURL(t, srv.URL)
		en := true
		zones := []PrivacyMaskZone{{X: 0, Y: 0, W: 100, H: 100}}
		_, err := cli.SetPrivacyMask(context.Background(), 1, &en, &zones)
		if !errors.Is(err, ErrLowPrivilege) {
			t.Fatalf("expected ErrLowPrivilege, got %v", err)
		}
	})

	t.Run("notSupport_both_paths", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`<ResponseStatus><statusCode>4</statusCode><statusString>Invalid Operation</statusString><subStatusCode>notSupport</subStatusCode></ResponseStatus>`))
		}))
		defer srv.Close()

		cli := newTestISAPIClientFromURL(t, srv.URL)
		_, err := cli.GetPrivacyMask(context.Background(), 1)
		if !errors.Is(err, ErrPrivacyMaskUnsupported) {
			t.Fatalf("expected ErrPrivacyMaskUnsupported, got %v", err)
		}
	})

	t.Run("master_enabled_skips_disabled_region_slot", func(t *testing.T) {
		doc := `<?xml version="1.0" encoding="UTF-8"?>
<PrivacyMask version="2.0" xmlns="http://www.isapi.org/ver20/XMLSchema">
<enabled>true</enabled>
<normalizedScreenSize><normalizedScreenWidth>704</normalizedScreenWidth><normalizedScreenHeight>576</normalizedScreenHeight></normalizedScreenSize>
<PrivacyMaskRegionList>
  <PrivacyMaskRegion><id>1</id><enabled>true</enabled><RegionCoordinatesList>
    <RegionCoordinates><positionX>0</positionX><positionY>576</positionY></RegionCoordinates>
    <RegionCoordinates><positionX>100</positionX><positionY>576</positionY></RegionCoordinates>
    <RegionCoordinates><positionX>100</positionX><positionY>476</positionY></RegionCoordinates>
    <RegionCoordinates><positionX>0</positionX><positionY>476</positionY></RegionCoordinates>
  </RegionCoordinatesList></PrivacyMaskRegion>
  <PrivacyMaskRegion><id>2</id><enabled>false</enabled><RegionCoordinatesList>
    <RegionCoordinates><positionX>200</positionX><positionY>300</positionY></RegionCoordinates>
    <RegionCoordinates><positionX>300</positionX><positionY>300</positionY></RegionCoordinates>
    <RegionCoordinates><positionX>300</positionX><positionY>200</positionY></RegionCoordinates>
    <RegionCoordinates><positionX>200</positionX><positionY>200</positionY></RegionCoordinates>
  </RegionCoordinatesList></PrivacyMaskRegion>
</PrivacyMaskRegionList>
</PrivacyMask>`
		parsed, err := parsePrivacyMaskXML([]byte(doc))
		if err != nil {
			t.Fatalf("parsePrivacyMaskXML: %v", err)
		}
		if !parsed.mask.Enabled || len(parsed.mask.Zones) != 1 || parsed.mask.Zones[0] != (PrivacyMaskZone{X: 0, Y: 0, W: 100, H: 100}) {
			t.Fatalf("expected only enabled region 1, got %+v", parsed.mask)
		}
	})
}
