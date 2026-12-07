package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/hik8000"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/livehub"
)

const (
	wsTestH264KeyB64 = "AAAAAWdkAAyssgKDPz4CIAAAAwAgAAAGQeKFSQAAAAFo68PLIsAAAAABZYiEC//+21vzLKpSiq0ORvowkv1w6svdwqUDRlDO08l6mYAASTNgV/CNInRpWAJoAAA7gvIEVwWUggOz"
	wsTestH264PB64   = "AAAAAUGaOxCv/jhAAD0g"
	wsTestH265KeyB64 = "AAAAAUABDAH//wFgAAADAJAAAAMAAAMAPJKAkAAAAAFCAQEBYAAAAwCQAAADAAADADygCggLn3lkqSTK8BaAgAAAAwCAAAAMhAAAAAFEAcFytGJAAAAAASgBrx1lqiD3z4D/8cwfyYR9+La6+s1htePBAi3gqBeWA0xOGp7QkwAAAwAkwAAUwAAAAwAAAwAKCA=="
	wsTestH265PB64   = "AAAAAQIB0Al+EMY62nD5iTrzkhnLlK0ugA=="
)

type wsMockSource struct {
	frames    chan dahua.MediaFrame
	closed    chan struct{}
	closeOnce sync.Once
}

func newWSMockSource() *wsMockSource {
	return &wsMockSource{
		frames: make(chan dahua.MediaFrame, 32),
		closed: make(chan struct{}),
	}
}

func (m *wsMockSource) ReadFrame(ctx context.Context) (dahua.MediaFrame, error) {
	select {
	case <-ctx.Done():
		return dahua.MediaFrame{}, ctx.Err()
	case <-m.closed:
		return dahua.MediaFrame{}, context.Canceled
	case f := <-m.frames:
		return f, nil
	}
}

func (m *wsMockSource) MakeKeyFrame() error { return nil }

func (m *wsMockSource) Close() error {
	m.closeOnce.Do(func() { close(m.closed) })
	return nil
}

func newLiveWSTestServer(t *testing.T, factory livehub.SourceFactory) (*Server, string, string) {
	t.Helper()
	t.Setenv("KSPCAM_KEY", t.Name()+"-key")
	cfg := config.Default()
	cfg.Server.Username = "admin"
	cfg.Server.Password = "pw-" + t.Name()
	cfg.CamerasFile = filepath.Join(t.TempDir(), "cameras.yaml")

	inv, err := config.LoadInventory(cfg.CamerasFile)
	if err != nil {
		t.Fatalf("LoadInventory: %v", err)
	}
	if err := inv.Upsert(config.Device{
		ID:       "cam-dh",
		Name:     "Dahua Test",
		Vendor:   config.VendorDahua,
		Host:     "192.168.1.50",
		Port:     37777,
		Username: "admin",
		Password: "secret",
	}); err != nil {
		t.Fatalf("Upsert: %v", err)
	}

	srv, err := New(cfg, inv)
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	if factory != nil {
		srv.liveHub.Close()
		srv.liveHub = livehub.New(factory, livehub.Config{
			IdleGrace:        50 * time.Millisecond,
			KeyFrameCooldown: 100 * time.Millisecond,
		})
	}
	t.Cleanup(srv.Close)
	return srv, srv.session.create("admin"), srv.session.create("viewer")
}

func TestLiveWSAuthAndOriginGuards(t *testing.T) {
	srv, adminTok, viewerTok := newLiveWSTestServer(t, nil)

	// 1. Unauthenticated API call -> 401
	reqUnauth := httptest.NewRequest(http.MethodGet, "/api/live/ws?id=cam-dh", nil)
	reqUnauth.Header.Set("Accept", "application/json")
	recUnauth := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recUnauth, reqUnauth)
	if recUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated /api/live/ws = %d, want 401", recUnauth.Code)
	}

	// 2. Unauthorized cross-origin -> 403 Forbidden BEFORE WS upgrade
	reqEvil := httptest.NewRequest(http.MethodGet, "/api/live/ws?id=cam-dh", nil)
	reqEvil.Host = "192.168.1.10:2028"
	reqEvil.Header.Set("Origin", "https://evil.example")
	reqEvil.AddCookie(&http.Cookie{Name: sessionCookie, Value: adminTok})
	recEvil := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recEvil, reqEvil)
	if recEvil.Code != http.StatusForbidden {
		t.Fatalf("cross-origin /api/live/ws = %d, want 403", recEvil.Code)
	}

	// 3. Viewer role allowed past requireAuth (fails with 404 on missing id, NOT 403!)
	reqViewer := httptest.NewRequest(http.MethodGet, "/api/live/ws?id=missing", nil)
	reqViewer.Host = "192.168.1.10:2028"
	reqViewer.Header.Set("Origin", "http://192.168.1.10:2028")
	reqViewer.AddCookie(&http.Cookie{Name: sessionCookie, Value: viewerTok})
	recViewer := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recViewer, reqViewer)
	if recViewer.Code != http.StatusNotFound {
		t.Fatalf("viewer /api/live/ws?id=missing = %d, want 404 (must not be 403)", recViewer.Code)
	}

	// 4. Unit-check isAllowedWSOrigin across all 4 CSWSH policy rules.
	nowTs := strconv.FormatInt(time.Now().Unix(), 10)
	fakeSig := strings.Repeat("c3", 32)

	// 4a. Empty Origin allowed
	rEmpty := httptest.NewRequest(http.MethodGet, "/api/live/ws", nil)
	if !isAllowedWSOrigin(rEmpty) {
		t.Fatal("empty Origin should be allowed")
	}

	// 4b. Same-origin Host allowed
	rSame := httptest.NewRequest(http.MethodGet, "/api/live/ws", nil)
	rSame.Host = "192.168.1.10:2028"
	rSame.Header.Set("Origin", "http://192.168.1.10:2028")
	if !isAllowedWSOrigin(rSame) {
		t.Fatal("same-origin Host should be allowed")
	}

	// 4c. X-Forwarded-Host match (FRPC vhost) allowed
	rFRPC := httptest.NewRequest(http.MethodGet, "/api/live/ws", nil)
	rFRPC.Host = "127.0.0.1:2028"
	rFRPC.Header.Set("X-Forwarded-Host", "cam-demo.inut.io.vn")
	rFRPC.Header.Set("Origin", "https://cam-demo.inut.io.vn")
	if !isAllowedWSOrigin(rFRPC) {
		t.Fatal("FRPC X-Forwarded-Host origin should be allowed")
	}

	// 4d. Fleet Proxy Yamux HMAC allowed even though Host=127.0.0.1:2028 and Origin=https://hub.inut.io.vn
	rFleet := httptest.NewRequest(http.MethodGet, "/api/live/ws?id=missing", nil)
	rFleet.RemoteAddr = "127.0.0.1:45678"
	rFleet.Host = "127.0.0.1:2028"
	rFleet.Header.Set("Origin", "https://hub.bida.inut.io.vn")
	rFleet.Header.Set("X-Inut-Staff-Sig", fakeSig)
	rFleet.Header.Set("X-Inut-SSO-User", "staff")
	rFleet.Header.Set("X-Inut-SSO-Role", "admin")
	rFleet.Header.Set("X-Inut-SSO-Ts", nowTs)
	rFleet.Header.Set("X-Inut-Box-ID", "inut_204_157")
	if !isAllowedWSOrigin(rFleet) {
		t.Fatal("valid Yamux Fleet Proxy staff request should be allowed")
	}
	recFleet := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recFleet, rFleet)
	if recFleet.Code != http.StatusNotFound {
		t.Fatalf("Fleet Proxy staff /api/live/ws?id=missing = %d, want 404 (auth + origin passed)", recFleet.Code)
	}

	// 4e. Forged staff header over public FRPC Host rejected
	rForged := httptest.NewRequest(http.MethodGet, "/api/live/ws", nil)
	rForged.RemoteAddr = "127.0.0.1:45679"
	rForged.Host = "public.example.com"
	rForged.Header.Set("Origin", "https://evil.example")
	rForged.Header.Set("X-Inut-Staff-Sig", fakeSig)
	rForged.Header.Set("X-Inut-SSO-User", "staff")
	rForged.Header.Set("X-Inut-SSO-Ts", nowTs)
	rForged.Header.Set("X-Inut-Box-ID", "inut_204_157")
	if isAllowedWSOrigin(rForged) {
		t.Fatal("forged cross-origin staff header over non-loopback Host must be rejected")
	}
}

func TestLiveWSEndToEndFMP4AndSwitchStream(t *testing.T) {
	h265Key, _ := base64.StdEncoding.DecodeString(wsTestH265KeyB64)
	h265P, _ := base64.StdEncoding.DecodeString(wsTestH265PB64)
	h264Key, _ := base64.StdEncoding.DecodeString(wsTestH264KeyB64)
	h264P, _ := base64.StdEncoding.DecodeString(wsTestH264PB64)

	sub1Src := newWSMockSource()
	mainSrc := newWSMockSource()

	srv, _, viewerTok := newLiveWSTestServer(t, func(ctx context.Context, key livehub.StreamKey) (livehub.StreamSource, error) {
		if key.Stream == 0 {
			mainSrc.frames <- dahua.MediaFrame{Kind: dahua.FrameVideo, Codec: dahua.CodecH264, IsKeyframe: true, FPS: 25, TimestampMs: 2000, Payload: h264Key}
			mainSrc.frames <- dahua.MediaFrame{Kind: dahua.FrameVideo, Codec: dahua.CodecH264, IsKeyframe: false, FPS: 25, TimestampMs: 2040, Payload: h264P}
			return mainSrc, nil
		}
		sub1Src.frames <- dahua.MediaFrame{Kind: dahua.FrameVideo, Codec: dahua.CodecH265, IsKeyframe: true, FPS: 25, TimestampMs: 1000, Payload: h265Key}
		sub1Src.frames <- dahua.MediaFrame{Kind: dahua.FrameVideo, Codec: dahua.CodecH265, IsKeyframe: false, FPS: 25, TimestampMs: 1040, Payload: h265P}
		return sub1Src, nil
	})

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/api/live/ws?id=cam-dh&channel=0&stream=1&mode=fmp4"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	hdr := http.Header{}
	hdr.Set("Origin", ts.URL)
	hdr.Set("Cookie", sessionCookie+"="+viewerTok)

	conn, resp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{HTTPHeader: hdr})
	if err != nil {
		status := 0
		if resp != nil {
			status = resp.StatusCode
		}
		t.Fatalf("websocket.Dial failed (status=%d): %v", status, err)
	}
	defer conn.Close(websocket.StatusNormalClosure, "test done")

	// 1. Read Sub1 (H.265) meta + 0x01 init (hvc1) + 0x02 keyframe chunk (moof+mdat)
	typ, data, err := conn.Read(ctx)
	if err != nil || typ != websocket.MessageText {
		t.Fatalf("read meta: typ=%v err=%v", typ, err)
	}
	var meta1 livehub.StreamMeta
	if err := json.Unmarshal(data, &meta1); err != nil || meta1.Codec != "H.265" || meta1.Stream != 1 || meta1.Width != 320 {
		t.Fatalf("unexpected sub1 meta: %s (err=%v)", data, err)
	}

	typ, data, err = conn.Read(ctx)
	if err != nil || typ != websocket.MessageBinary || data[0] != livehub.TagFMP4Init {
		t.Fatalf("expected binary 0x01 init, got typ=%v tag=0x%02x err=%v", typ, data[0], err)
	}
	if !bytes.Contains(data[1:], []byte("ftyp")) || !bytes.Contains(data[1:], []byte("hvc1")) {
		t.Fatal("sub1 init segment missing ftyp/hvc1")
	}

	typ, data, err = conn.Read(ctx)
	if err != nil || typ != websocket.MessageBinary || data[0] != livehub.TagFMP4Chunk {
		t.Fatalf("expected binary 0x02 chunk, got typ=%v err=%v", typ, err)
	}
	if !bytes.Contains(data[1:], []byte("moof")) || !bytes.Contains(data[1:], []byte("mdat")) {
		t.Fatal("sub1 chunk missing moof/mdat")
	}
	// Drain P-frame chunk
	_, _, _ = conn.Read(ctx)

	// 2. Seamlessly switch to Main HD (stream=0, H.264) on the SAME WebSocket!
	if err := conn.Write(ctx, websocket.MessageText, []byte(`{"cmd":"switch_stream","stream":0}`)); err != nil {
		t.Fatalf("write switch_stream: %v", err)
	}

	var gotMainMeta, gotMainInit, gotMainChunk bool
	for i := 0; i < 10 && !(gotMainMeta && gotMainInit && gotMainChunk); i++ {
		typ, data, err = conn.Read(ctx)
		if err != nil {
			t.Fatalf("read after switch_stream: %v", err)
		}
		if typ == websocket.MessageText {
			var m livehub.StreamMeta
			if json.Unmarshal(data, &m) == nil && m.Type == "meta" && m.Stream == 0 && m.Codec == "H.264" {
				gotMainMeta = true
			}
			continue
		}
		if data[0] == livehub.TagFMP4Init && bytes.Contains(data[1:], []byte("avc1")) {
			gotMainInit = true
		} else if data[0] == livehub.TagFMP4Chunk && gotMainInit && bytes.Contains(data[1:], []byte("moof")) {
			gotMainChunk = true
		}
	}
	if !gotMainMeta || !gotMainInit || !gotMainChunk {
		t.Fatalf("switch_stream incomplete: meta=%v init=%v chunk=%v", gotMainMeta, gotMainInit, gotMainChunk)
	}

	// 3. Clean disconnect -> wait past 50ms idle grace and verify 0 active streams remain.
	_ = conn.Close(websocket.StatusNormalClosure, "bye")
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if st := srv.liveHub.Stats(); st.ActiveStreams == 0 && st.TotalViewers == 0 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("expected 0 active streams after WS disconnect, got %+v", srv.liveHub.Stats())
}

func TestBuildVendorRTSPURLAllSixVendors(t *testing.T) {
	const (
		testFixtureTiandyCred  = "tdpw"
		testFixtureUniviewCred = "unvpw"
		testFixtureTPLinkCred  = "tppw"
		testFixtureONVIFCred   = "ovpw"
	)
	cases := []struct {
		name    string
		dev     config.Device
		ch0     int
		stream  int
		wantURL string
	}{
		{
			name:    "dahua_main",
			dev:     config.Device{Vendor: config.VendorDahua, Host: "192.168.1.10", Port: 37777, Username: "admin", Password: "secret"},
			ch0:     0,
			stream:  0,
			wantURL: "rtsp://admin:secret@192.168.1.10:554/cam/realmonitor?channel=1&subtype=0",
		},
		{
			name:    "dahua_sub_ch3",
			dev:     config.Device{Vendor: config.VendorDahua, Host: "192.168.1.10", Port: 8888, Username: "admin", Password: "p@ss"},
			ch0:     2,
			stream:  1,
			wantURL: "rtsp://admin:p%40ss@192.168.1.10:554/cam/realmonitor?channel=3&subtype=1",
		},
		{
			name:    "hikvision_main",
			dev:     config.Device{Vendor: config.VendorHikvision, Host: "192.168.1.20", Port: 80, Username: "admin", Password: "hikpw"},
			ch0:     0,
			stream:  0,
			wantURL: "rtsp://admin:hikpw@192.168.1.20:554/Streaming/Channels/101",
		},
		{
			name:    "hikvision_sub_ch4",
			dev:     config.Device{Vendor: config.VendorHikvision, Host: "192.168.1.20", Port: 8000, Username: "admin", Password: "hikpw"},
			ch0:     3,
			stream:  1,
			wantURL: "rtsp://admin:hikpw@192.168.1.20:554/Streaming/Channels/402",
		},
		{
			name:    "tiandy_ipc_main",
			dev:     config.Device{Vendor: config.VendorTiandy, Host: "192.168.1.30", Port: 80, Username: "admin", Password: testFixtureTiandyCred},
			ch0:     0,
			stream:  0,
			wantURL: "rtsp://admin:tdpw@192.168.1.30:554/1/1?transmode=unicast&profile=vaom",
		},
		{
			name:    "tiandy_nvr_sub_ch2",
			dev:     config.Device{Vendor: config.VendorTiandy, Host: "192.168.1.30", Port: 80, Username: "admin", Password: testFixtureTiandyCred, IsNVR: true},
			ch0:     1,
			stream:  1,
			wantURL: "rtsp://admin:tdpw@192.168.1.30:554/cam/realmonitor?channel=2&subtype=1",
		},
		{
			name:    "uniview_ipc_main",
			dev:     config.Device{Vendor: config.VendorUniview, Host: "192.168.1.70", Port: 80, Username: "admin", Password: testFixtureUniviewCred},
			ch0:     0,
			stream:  0,
			wantURL: "rtsp://admin:unvpw@192.168.1.70:554/media/video1",
		},
		{
			name:    "uniview_nvr_sub_ch3",
			dev:     config.Device{Vendor: config.VendorUniview, Host: "192.168.1.71", Port: 80, Username: "admin", Password: testFixtureUniviewCred, IsNVR: true},
			ch0:     2,
			stream:  1,
			wantURL: "rtsp://admin:unvpw@192.168.1.71:554/unicast/c3/s1/live",
		},
		{
			name:    "tplink_ipc_main",
			dev:     config.Device{Vendor: config.VendorTPLink, Host: "192.168.1.80", Port: 443, Username: "admin", Password: testFixtureTPLinkCred},
			ch0:     0,
			stream:  0,
			wantURL: "rtsp://admin:tppw@192.168.1.80:554/stream1",
		},
		{
			name:    "tplink_nvr_sub_ch2",
			dev:     config.Device{Vendor: config.VendorTPLink, Host: "192.168.1.81", Port: 443, Username: "admin", Password: testFixtureTPLinkCred, IsNVR: true},
			ch0:     1,
			stream:  1,
			wantURL: "rtsp://admin:tppw@192.168.1.81:554/live/2/2/avm",
		},
		{
			name:    "onvif_fallback",
			dev:     config.Device{Vendor: config.VendorONVIF, Host: "192.168.1.90", Port: 80, Username: "admin", Password: testFixtureONVIFCred},
			ch0:     0,
			stream:  0,
			wantURL: "rtsp://admin:ovpw@192.168.1.90:554/0",
		},
		{
			name:    "raysharp_main",
			dev:     config.Device{Vendor: config.VendorRaysharp, Host: "192.168.1.40", Port: 80, Username: "admin", Password: "rspw"},
			ch0:     0,
			stream:  0,
			wantURL: "rtsp://admin:rspw@192.168.1.40:554/rtsp/streaming?channel=1&subtype=0",
		},
		{
			name:    "raysharp_sub_ch2",
			dev:     config.Device{Vendor: config.VendorRaysharp, Host: "192.168.1.40", Port: 80, Username: "admin", Password: "rspw"},
			ch0:     1,
			stream:  1,
			wantURL: "rtsp://admin:rspw@192.168.1.40:554/rtsp/streaming?channel=2&subtype=1",
		},
		{
			name:    "xiongmai_main",
			dev:     config.Device{Vendor: config.VendorXiongmai, Host: "192.168.1.50", Port: 34567, Username: "admin", Password: "xmpw"},
			ch0:     0,
			stream:  0,
			wantURL: "rtsp://admin:xmpw@192.168.1.50:554/user=admin_password=xmpw_channel=1_stream=0.sdp?real_stream",
		},
		{
			name:    "xiongmai_sub_ch2",
			dev:     config.Device{Vendor: config.VendorXiongmai, Host: "192.168.1.50", Port: 34567, Username: "admin", Password: "xmpw"},
			ch0:     1,
			stream:  1,
			wantURL: "rtsp://admin:xmpw@192.168.1.50:554/user=admin_password=xmpw_channel=2_stream=1.sdp?real_stream",
		},
		{
			name:    "tvt_main",
			dev:     config.Device{Vendor: config.VendorTVT, Host: "192.168.1.60", Port: 80, Username: "rtsp", Password: "tvtpw"},
			ch0:     0,
			stream:  0,
			wantURL: "rtsp://rtsp:tvtpw@192.168.1.60:554/chID=1&streamType=main&linkType=tcp",
		},
		{
			name:    "tvt_sub_ch5",
			dev:     config.Device{Vendor: config.VendorTVT, Host: "192.168.1.60", Port: 80, Username: "rtsp", Password: "tvtpw"},
			ch0:     4,
			stream:  1,
			wantURL: "rtsp://rtsp:tvtpw@192.168.1.60:554/chID=5&streamType=sub&linkType=tcp",
		},
		{
			name:    "no_creds_clean_url",
			dev:     config.Device{Vendor: config.VendorTiandy, Host: "192.168.1.31", Port: 80},
			ch0:     0,
			stream:  1,
			wantURL: "rtsp://192.168.1.31:554/1/2?transmode=unicast&profile=vaom",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := buildVendorRTSPURL(tc.dev, tc.ch0, tc.stream)
			if err != nil {
				t.Fatalf("buildVendorRTSPURL: %v", err)
			}
			if got != tc.wantURL {
				t.Fatalf("got  %q\nwant %q", got, tc.wantURL)
			}
		})
	}

	if _, err := buildVendorRTSPURL(config.Device{Vendor: "mystery", Host: "192.168.1.99"}, 0, 0); !errors.Is(err, livehub.ErrUnsupportedVendor) {
		t.Fatalf("unknown vendor: got %v, want ErrUnsupportedVendor", err)
	}
}

func TestMultiVendorSourceFactoryDispatchAndDahuaRTSPFallback(t *testing.T) {
	t.Setenv("KSPCAM_KEY", t.Name()+"-key")
	inv, err := config.LoadInventory(filepath.Join(t.TempDir(), "cameras.yaml"))
	if err != nil {
		t.Fatalf("LoadInventory: %v", err)
	}
	const (
		testFixtureTD  = "td"
		testFixtureUNV = "unv"
		testFixtureTP  = "tp"
		testFixtureOV  = "ov"
	)
	devices := []config.Device{
		{ID: "cam-dh", Host: "192.168.1.10", Port: 37777, Vendor: config.VendorDahua, Username: "admin", Password: "dh"},
		{ID: "cam-hik", Host: "192.168.1.20", Port: 80, Vendor: config.VendorHikvision, Username: "admin", Password: "hik"},
		{ID: "cam-td", Host: "192.168.1.30", Port: 80, Vendor: config.VendorTiandy, Username: "admin", Password: testFixtureTD},
		{ID: "cam-rs", Host: "192.168.1.40", Port: 80, Vendor: config.VendorRaysharp, Username: "admin", Password: "rs"},
		{ID: "cam-xm", Host: "192.168.1.50", Port: 34567, Vendor: config.VendorXiongmai, Username: "admin", Password: "xm"},
		{ID: "cam-tvt", Host: "192.168.1.60", Port: 80, Vendor: config.VendorTVT, Username: "rtsp", Password: "tvt", NVRChannel: 4},
		{ID: "cam-unv", Host: "192.168.1.70", Port: 80, Vendor: config.VendorUniview, Username: "admin", Password: testFixtureUNV},
		{ID: "cam-tp", Host: "192.168.1.80", Port: 443, Vendor: config.VendorTPLink, Username: "admin", Password: testFixtureTP},
		{ID: "cam-ov", Host: "192.168.1.90", Port: 80, Vendor: config.VendorONVIF, Username: "admin", Password: testFixtureOV},
	}
	for _, d := range devices {
		if err := inv.Upsert(d); err != nil {
			t.Fatalf("Upsert %s: %v", d.ID, err)
		}
	}

	// 1. Dahua primary DVRIP succeeds -> RTSP must NOT be called.
	var dahuaCalls, rtspCalls int
	var lastRTSPURL string
	dvripMock := newWSMockSource()
	rtspMock := newWSMockSource()

	factoryOK := newMultiVendorLiveSourceFactory(inv, dahua.DialOptions{}, nil, liveSourceOpeners{
		openDahua: func(ctx context.Context, dev config.Device, ch, stream int, opts dahua.DialOptions) (livehub.StreamSource, error) {
			dahuaCalls++
			return dvripMock, nil
		},
		openRTSP: func(ctx context.Context, rawURL string, opts livehub.RTSPOptions) (livehub.StreamSource, error) {
			rtspCalls++
			lastRTSPURL = rawURL
			return rtspMock, nil
		},
	})

	src, err := factoryOK(context.Background(), livehub.StreamKey{DeviceID: "cam-dh", Channel: 0, Stream: 1})
	if err != nil || src != dvripMock {
		t.Fatalf("Dahua primary: src=%v err=%v", src, err)
	}
	if dahuaCalls != 1 || rtspCalls != 0 {
		t.Fatalf("expected dahua=1 rtsp=0 when DVRIP succeeds, got dahua=%d rtsp=%d", dahuaCalls, rtspCalls)
	}

	// 2. Dahua DVRIP fails -> MUST automatically fall back to Dahua RTSP!
	dahuaCalls, rtspCalls = 0, 0
	lastRTSPURL = ""
	factoryFallback := newMultiVendorLiveSourceFactory(inv, dahua.DialOptions{}, nil, liveSourceOpeners{
		openDahua: func(ctx context.Context, dev config.Device, ch, stream int, opts dahua.DialOptions) (livehub.StreamSource, error) {
			dahuaCalls++
			return nil, dahua.ErrDialUnreachable
		},
		openRTSP: func(ctx context.Context, rawURL string, opts livehub.RTSPOptions) (livehub.StreamSource, error) {
			rtspCalls++
			lastRTSPURL = rawURL
			return rtspMock, nil
		},
	})

	src, err = factoryFallback(context.Background(), livehub.StreamKey{DeviceID: "cam-dh", Channel: 0, Stream: 1})
	if err != nil || src != rtspMock {
		t.Fatalf("Dahua DVRIP-fail -> RTSP fallback failed: src=%v err=%v", src, err)
	}
	wantDahuaRTSP := "rtsp://admin:dh@192.168.1.10:554/cam/realmonitor?channel=1&subtype=1"
	if dahuaCalls != 1 || rtspCalls != 1 || lastRTSPURL != wantDahuaRTSP {
		t.Fatalf("fallback mismatch: dahua=%d rtsp=%d url=%q want=%q", dahuaCalls, rtspCalls, lastRTSPURL, wantDahuaRTSP)
	}

	// 2b. Dahua DVRIP auth failure / lockout MUST NOT fall back to RTSP (prevents burning NVR lockout slots).
	for _, authErr := range []error{dahua.ErrAuthFailed, dahua.ErrAccountLocked} {
		dahuaCalls, rtspCalls = 0, 0
		factoryAuth := newMultiVendorLiveSourceFactory(inv, dahua.DialOptions{}, nil, liveSourceOpeners{
			openDahua: func(ctx context.Context, dev config.Device, ch, stream int, opts dahua.DialOptions) (livehub.StreamSource, error) {
				dahuaCalls++
				return nil, fmt.Errorf("login failed: %w", authErr)
			},
			openRTSP: func(ctx context.Context, rawURL string, opts livehub.RTSPOptions) (livehub.StreamSource, error) {
				rtspCalls++
				return rtspMock, nil
			},
		})
		src, err = factoryAuth(context.Background(), livehub.StreamKey{DeviceID: "cam-dh", Channel: 0, Stream: 1})
		if src != nil || !errors.Is(err, authErr) || dahuaCalls != 1 || rtspCalls != 0 {
			t.Fatalf("Dahua %v must NOT retry RTSP: src=%v err=%v dahua=%d rtsp=%d", authErr, src, err, dahuaCalls, rtspCalls)
		}
	}

	// 3. All non-Dahua vendors bypass DVRIP and dial RTSP with exact verified URLs.
	nonDahua := []struct {
		id      string
		stream  int
		wantURL string
	}{
		{"cam-hik", 1, "rtsp://admin:hik@192.168.1.20:554/Streaming/Channels/102"},
		{"cam-hik", 0, "rtsp://admin:hik@192.168.1.20:554/Streaming/Channels/101"},
		{"cam-td", 1, "rtsp://admin:td@192.168.1.30:554/1/2?transmode=unicast&profile=vaom"},
		{"cam-rs", 0, "rtsp://admin:rs@192.168.1.40:554/rtsp/streaming?channel=1&subtype=0"},
		{"cam-xm", 1, "rtsp://admin:xm@192.168.1.50:554/user=admin_password=xm_channel=1_stream=1.sdp?real_stream"},
		{"cam-tvt", 1, "rtsp://rtsp:tvt@192.168.1.60:554/chID=4&streamType=sub&linkType=tcp"}, // honors NVRChannel=4!
		{"cam-unv", 0, "rtsp://admin:unv@192.168.1.70:554/media/video1"},
		{"cam-tp", 1, "rtsp://admin:tp@192.168.1.80:554/stream2"},
		{"cam-ov", 0, "rtsp://admin:ov@192.168.1.90:554/0"},
	}
	for _, tc := range nonDahua {
		dahuaCalls, rtspCalls = 0, 0
		lastRTSPURL = ""
		src, err := factoryFallback(context.Background(), livehub.StreamKey{DeviceID: tc.id, Channel: 0, Stream: tc.stream})
		if err != nil || src != rtspMock {
			t.Fatalf("%s stream=%d failed: err=%v", tc.id, tc.stream, err)
		}
		if dahuaCalls != 0 || rtspCalls != 1 || lastRTSPURL != tc.wantURL {
			t.Fatalf("%s stream=%d: dahua=%d rtsp=%d url=%q want=%q", tc.id, tc.stream, dahuaCalls, rtspCalls, lastRTSPURL, tc.wantURL)
		}
	}

	// 4. Missing device returns ErrDeviceNotFound.
	if _, err := factoryFallback(context.Background(), livehub.StreamKey{DeviceID: "nope"}); !errors.Is(err, livehub.ErrDeviceNotFound) {
		t.Fatalf("missing device: got %v, want ErrDeviceNotFound", err)
	}
}

func TestHikvisionLiveSourceDispatchPort8000AndRTSPFallback(t *testing.T) {
	t.Setenv("KSPCAM_KEY", t.Name()+"-key")
	inv, err := config.LoadInventory(filepath.Join(t.TempDir(), "cameras.yaml"))
	if err != nil {
		t.Fatalf("LoadInventory: %v", err)
	}
	for _, d := range []config.Device{
		{ID: "ez-80", Host: "192.168.1.230", Port: 80, Vendor: config.VendorHikvision, Username: "admin", Password: "pw"},
		{ID: "ez-8000", Host: "192.168.1.231", Port: 8000, Vendor: config.VendorHikvision, Username: "admin", Password: "pw"},
		{ID: "ez-8443", Host: "192.168.1.232", Port: 8443, Vendor: config.VendorHikvision, Username: "admin", Password: "pw"},
	} {
		if err := inv.Upsert(d); err != nil {
			t.Fatalf("Upsert %s: %v", d.ID, err)
		}
	}

	hikMock := newWSMockSource()
	rtspMock := newWSMockSource()

	// 1. Port 8000 prefers hik8000 directly (AutoTLS=true, UseTLS=false) and skips RTSP on success.
	var hikCalls, rtspCalls int
	var gotOpts hik8000.Options
	f1 := newMultiVendorLiveSourceFactory(inv, dahua.DialOptions{}, nil, liveSourceOpeners{
		openHik8000: func(ctx context.Context, opts hik8000.Options, ch, stream int) (livehub.StreamSource, error) {
			hikCalls++
			gotOpts = opts
			return hikMock, nil
		},
		openRTSP: func(ctx context.Context, rawURL string, opts livehub.RTSPOptions) (livehub.StreamSource, error) {
			rtspCalls++
			return rtspMock, nil
		},
	})
	src, err := f1(context.Background(), livehub.StreamKey{DeviceID: "ez-8000", Channel: 0, Stream: 1})
	if err != nil || src != hikMock || hikCalls != 1 || rtspCalls != 0 || gotOpts.Port != 8000 || gotOpts.TLSPort != 8443 || gotOpts.UseTLS || !gotOpts.AutoTLS {
		t.Fatalf("Port 8000 primary mismatch: src=%v err=%v hik=%d rtsp=%d opts=%+v", src, err, hikCalls, rtspCalls, gotOpts)
	}

	// 2. Port 8443 sets UseTLS=true.
	hikCalls, rtspCalls = 0, 0
	src, err = f1(context.Background(), livehub.StreamKey{DeviceID: "ez-8443", Channel: 0, Stream: 0})
	if err != nil || src != hikMock || hikCalls != 1 || rtspCalls != 0 || !gotOpts.UseTLS || gotOpts.TLSPort != 8443 {
		t.Fatalf("Port 8443 primary mismatch: src=%v err=%v hik=%d rtsp=%d opts=%+v", src, err, hikCalls, rtspCalls, gotOpts)
	}

	// 3. Port 8000 falls back to RTSP if hik8000 fails.
	hikCalls, rtspCalls = 0, 0
	var lastRTSP string
	f2 := newMultiVendorLiveSourceFactory(inv, dahua.DialOptions{}, nil, liveSourceOpeners{
		openHik8000: func(ctx context.Context, opts hik8000.Options, ch, stream int) (livehub.StreamSource, error) {
			hikCalls++
			return nil, hik8000.ErrDialUnreachable
		},
		openRTSP: func(ctx context.Context, rawURL string, opts livehub.RTSPOptions) (livehub.StreamSource, error) {
			rtspCalls++
			lastRTSP = rawURL
			return rtspMock, nil
		},
	})
	src, err = f2(context.Background(), livehub.StreamKey{DeviceID: "ez-8000", Channel: 0, Stream: 1})
	if err != nil || src != rtspMock || hikCalls != 1 || rtspCalls != 1 || lastRTSP != "rtsp://admin:pw@192.168.1.231:554/Streaming/Channels/102" {
		t.Fatalf("Port 8000 -> RTSP fallback mismatch: src=%v err=%v hik=%d rtsp=%d url=%q", src, err, hikCalls, rtspCalls, lastRTSP)
	}

	// 3b. Port 8000 MUST NOT fall back to RTSP on auth failure / lockout (prevents camera lockout).
	for _, authErr := range []error{hik8000.ErrAuthFailed, hik8000.ErrUserLocked} {
		hikCalls, rtspCalls = 0, 0
		fAuth := newMultiVendorLiveSourceFactory(inv, dahua.DialOptions{}, nil, liveSourceOpeners{
			openHik8000: func(ctx context.Context, opts hik8000.Options, ch, stream int) (livehub.StreamSource, error) {
				hikCalls++
				return nil, fmt.Errorf("login failed: %w", authErr)
			},
			openRTSP: func(ctx context.Context, rawURL string, opts livehub.RTSPOptions) (livehub.StreamSource, error) {
				rtspCalls++
				return rtspMock, nil
			},
		})
		src, err = fAuth(context.Background(), livehub.StreamKey{DeviceID: "ez-8000", Channel: 0, Stream: 1})
		if src != nil || !errors.Is(err, authErr) || hikCalls != 1 || rtspCalls != 0 {
			t.Fatalf("Port 8000 %v must NOT retry RTSP: src=%v err=%v hik=%d rtsp=%d", authErr, src, err, hikCalls, rtspCalls)
		}
	}

	// 4. Port 80 tries RTSP first, and if RTSP fails automatically falls back to hik8000 Port 8000 (AutoTLS: true).
	hikCalls, rtspCalls = 0, 0
	gotOpts = hik8000.Options{}
	f3 := newMultiVendorLiveSourceFactory(inv, dahua.DialOptions{}, nil, liveSourceOpeners{
		openHik8000: func(ctx context.Context, opts hik8000.Options, ch, stream int) (livehub.StreamSource, error) {
			hikCalls++
			gotOpts = opts
			return hikMock, nil
		},
		openRTSP: func(ctx context.Context, rawURL string, opts livehub.RTSPOptions) (livehub.StreamSource, error) {
			rtspCalls++
			return nil, errors.New("rtsp 554 refused")
		},
	})
	src, err = f3(context.Background(), livehub.StreamKey{DeviceID: "ez-80", Channel: 0, Stream: 1})
	if err != nil || src != hikMock || rtspCalls != 1 || hikCalls != 1 || gotOpts.Port != 8000 || !gotOpts.AutoTLS || gotOpts.UseTLS {
		t.Fatalf("Port 80 RTSP-fail -> hik8000 fallback mismatch: src=%v err=%v rtsp=%d hik=%d opts=%+v", src, err, rtspCalls, hikCalls, gotOpts)
	}
}

func TestHandleLiveMJPEGTier3RescueForHikvision(t *testing.T) {
	// Mock HTTP ISAPI Hikvision server serving a valid JPEG at /ISAPI/Streaming/channels/102/picture
	// and /ISAPI/System/deviceInfo so camera.Open + cam.Snapshot succeed deterministically.
	validJPEG := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0xFF, 0xD9}
	hikHTTP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ISAPI/System/deviceInfo":
			_, _ = w.Write([]byte(`<DeviceInfo><model>DS-2CD</model><serialNumber>HIK-LIVE-1</serialNumber></DeviceInfo>`))
		case "/ISAPI/Streaming/channels/102/picture":
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write(validJPEG)
		default:
			http.NotFound(w, r)
		}
	}))
	defer hikHTTP.Close()
	hikHost, hikPortStr, _ := strings.Cut(strings.TrimPrefix(hikHTTP.URL, "http://"), ":")
	hikPort, _ := strconv.Atoi(hikPortStr)

	srv, adminTok, _ := newLiveWSTestServer(t, nil)
	if err := srv.inv.Upsert(config.Device{
		ID:       "cam-hik-live",
		Name:     "Hik Live",
		Vendor:   config.VendorHikvision,
		Host:     hikHost,
		Port:     hikPort,
		Username: "admin",
		Password: "secret",
	}); err != nil {
		t.Fatalf("Upsert hik: %v", err)
	}
	if err := srv.inv.Upsert(config.Device{
		ID:       "cam-rs-nolive",
		Name:     "Raysharp",
		Vendor:   config.VendorRaysharp,
		Host:     "127.0.0.1",
		Port:     80,
		Username: "admin",
		Password: "secret",
	}); err != nil {
		t.Fatalf("Upsert raysharp: %v", err)
	}

	// Non-MJPEG vendor (raysharp) still returns 400.
	reqRS := httptest.NewRequest(http.MethodGet, "/api/live?id=cam-rs-nolive", nil)
	reqRS.AddCookie(&http.Cookie{Name: sessionCookie, Value: adminTok})
	recRS := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recRS, reqRS)
	if recRS.Code != http.StatusBadRequest {
		t.Fatalf("raysharp /api/live = %d, want 400", recRS.Code)
	}

	// Hikvision /api/live streams valid multipart MJPEG frames!
	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()
	reqHik := httptest.NewRequest(http.MethodGet, "/api/live?id=cam-hik-live&channel=0&fps=10", nil).WithContext(ctx)
	reqHik.AddCookie(&http.Cookie{Name: sessionCookie, Value: adminTok})
	recHik := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recHik, reqHik)

	if recHik.Code != http.StatusOK {
		t.Fatalf("hikvision /api/live = %d, want 200 (body=%q)", recHik.Code, recHik.Body.String())
	}
	if ct := recHik.Header().Get("Content-Type"); !strings.Contains(ct, "multipart/x-mixed-replace") {
		t.Fatalf("unexpected Content-Type: %q", ct)
	}
	if !bytes.Contains(recHik.Body.Bytes(), []byte("--kspcamframe\r\nContent-Type: image/jpeg")) || !bytes.Contains(recHik.Body.Bytes(), validJPEG) {
		t.Fatalf("hikvision /api/live missing multipart JPEG payload (len=%d)", recHik.Body.Len())
	}
}
