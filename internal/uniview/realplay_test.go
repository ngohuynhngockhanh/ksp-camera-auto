package uniview

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func setTestRealPlayCred(o *RealPlayOptions, cred string) {
	o.Password = cred
}

func newTestClientForServer(t *testing.T, srv *httptest.Server, isNVR bool) *Client {
	t.Helper()
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatalf("parse server URL: %v", err)
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatalf("parse server port: %v", err)
	}
	opts := RealPlayOptions{
		Host:    u.Hostname(),
		Port:    port,
		User:    testFixtureUser,
		IsNVR:   isNVR,
		Timeout: 5 * time.Second,
	}
	setTestRealPlayCred(&opts, testFixtureCred)
	cli, err := NewRealPlayClient(opts)
	if err != nil {
		t.Fatalf("NewRealPlayClient: %v", err)
	}
	t.Cleanup(func() { _ = cli.Close() })
	return cli
}

func TestForceIFramePutDigestAndNVRChannel(t *testing.T) {
	const realm = "UNV-LAPI"
	const nonce = "forceiframe01"

	var mu sync.Mutex
	var gotPaths []string
	var gotMethods []string
	var gotBodies []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		if !verifyDigestHeader(auth, r.Method, r.URL.RequestURI(), testFixtureUser, testFixtureCred, nonce, realm, "SHA-256") {
			w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Digest realm="%s", nonce="%s", algorithm=SHA-256, qop="auth"`, realm, nonce))
			w.WriteHeader(http.StatusUnauthorized)
			writeLAPI(w, 401, "Unauthorized", nil)
			return
		}
		rawBody, _ := io.ReadAll(r.Body)
		mu.Lock()
		gotMethods = append(gotMethods, r.Method)
		gotPaths = append(gotPaths, r.URL.Path)
		gotBodies = append(gotBodies, strings.TrimSpace(string(rawBody)))
		mu.Unlock()

		switch r.URL.Path {
		case "/LAPI/V1.0/System/DeviceBasicInfo":
			writeLAPI(w, 0, "Succeed", map[string]any{"DeviceModel": "IPC2124LE"})
		case "/LAPI/V1.0/Channels/0/Media/Video/Streams/0/ForceIFrame":
			if r.Method != http.MethodPut {
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			writeLAPI(w, 0, "Succeed", map[string]any{})
		case "/LAPI/V1.0/Channels/2/Media/Video/Streams/1/ForceIFrame":
			if r.Method != http.MethodPut {
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			writeLAPI(w, 0, "Succeed", map[string]any{})
		default:
			w.WriteHeader(http.StatusNotFound)
			writeLAPI(w, 404, "Not Found", nil)
		}
	}))
	defer srv.Close()

	ctx := context.Background()

	// 1. Standalone IPC (ch0=0 -> /Channels/0/.../Streams/0/ForceIFrame via PUT {}).
	ipc := newTestClientForServer(t, srv, false)
	if err := ipc.ForceIFrame(ctx, 0, 0); err != nil {
		t.Fatalf("IPC ForceIFrame: %v", err)
	}

	// 2. NVR (ch0=1 -> /Channels/2/.../Streams/1/ForceIFrame via PUT {} with Digest prefetch).
	nvr := newTestClientForServer(t, srv, true)
	if err := nvr.ForceIFrame(ctx, 1, 1); err != nil {
		t.Fatalf("NVR ForceIFrame: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	sawIPC, sawNVR := false, false
	for i, p := range gotPaths {
		if p == "/LAPI/V1.0/Channels/0/Media/Video/Streams/0/ForceIFrame" && gotMethods[i] == http.MethodPut && gotBodies[i] == "{}" {
			sawIPC = true
		}
		if p == "/LAPI/V1.0/Channels/2/Media/Video/Streams/1/ForceIFrame" && gotMethods[i] == http.MethodPut && gotBodies[i] == "{}" {
			sawNVR = true
		}
	}
	if !sawIPC || !sawNVR {
		t.Fatalf("expected IPC and NVR PUT ForceIFrame calls, got methods=%v paths=%v bodies=%v", gotMethods, gotPaths, gotBodies)
	}
}

func TestForceIFrameAutoChannelZeroToOneFallback(t *testing.T) {
	var ch0Hits, ch1Hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/LAPI/V1.0/Channels/0/Media/Video/Streams/0/ForceIFrame":
			ch0Hits.Add(1)
			w.WriteHeader(http.StatusNotFound)
			writeLAPI(w, 404, "Not Found", nil)
		case "/LAPI/V1.0/Channels/1/Media/Video/Streams/0/ForceIFrame":
			ch1Hits.Add(1)
			writeLAPI(w, 0, "Succeed", map[string]any{})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cl := newTestClientForServer(t, srv, false)
	if err := cl.ForceIFrame(context.Background(), 0, 0); err != nil {
		t.Fatalf("ForceIFrame 0->1 fallback failed: %v", err)
	}
	if ch0Hits.Load() != 1 || ch1Hits.Load() != 1 {
		t.Fatalf("expected ch0=1 ch1=1 hits, got ch0=%d ch1=%d", ch0Hits.Load(), ch1Hits.Load())
	}
	if !cl.IsNVR() || cl.ChannelBase() != 1 {
		t.Fatalf("expected NVR channel base 1 cached after 0->1 fallback, got isNVR=%v base=%d", cl.IsNVR(), cl.ChannelBase())
	}
	// Second call should go straight to /Channels/1 without retrying /Channels/0.
	if err := cl.ForceIFrame(context.Background(), 0, 0); err != nil {
		t.Fatalf("second ForceIFrame failed: %v", err)
	}
	if ch0Hits.Load() != 1 || ch1Hits.Load() != 2 {
		t.Fatalf("expected cached ch1 direct call (ch0=1 ch1=2), got ch0=%d ch1=%d", ch0Hits.Load(), ch1Hits.Load())
	}
}

func TestForceIFrame405FallbackToPostAndCache(t *testing.T) {
	var putHits, postHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/LAPI/V1.0/System/DeviceBasicInfo":
			writeLAPI(w, 0, "Succeed", map[string]any{"DeviceModel": "IPC3614"})
		case "/LAPI/V1.0/Channels/0/Media/Video/Streams/0/ForceIFrame":
			if r.Method == http.MethodPut {
				putHits.Add(1)
				w.WriteHeader(http.StatusMethodNotAllowed)
				writeLAPI(w, 405, "Method Not Allowed", nil)
				return
			}
			if r.Method == http.MethodPost {
				postHits.Add(1)
				writeLAPI(w, 0, "Succeed", map[string]any{})
				return
			}
			w.WriteHeader(http.StatusMethodNotAllowed)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cl := newTestClientForServer(t, srv, false)
	ctx := context.Background()
	if err := cl.ForceIFrame(ctx, 0, 0); err != nil {
		t.Fatalf("first ForceIFrame (405->POST): %v", err)
	}
	if putHits.Load() != 1 || postHits.Load() != 1 {
		t.Fatalf("expected 1 PUT + 1 POST, got put=%d post=%d", putHits.Load(), postHits.Load())
	}

	// Subsequent call should reuse cached POST preference without issuing another PUT.
	if err := cl.ForceIFrame(ctx, 0, 0); err != nil {
		t.Fatalf("second ForceIFrame (cached POST): %v", err)
	}
	if putHits.Load() != 1 || postHits.Load() != 2 {
		t.Fatalf("expected cached POST (put=1 post=2), got put=%d post=%d", putHits.Load(), postHits.Load())
	}
}

func TestForceIFrame404UnsupportedCache(t *testing.T) {
	var forceHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/LAPI/V1.0/System/DeviceBasicInfo":
			writeLAPI(w, 0, "Succeed", map[string]any{"DeviceModel": "IPC2122"})
		default:
			if strings.HasSuffix(r.URL.Path, "/ForceIFrame") {
				forceHits.Add(1)
			}
			w.WriteHeader(http.StatusNotFound)
			writeLAPI(w, 404, "Not Found", nil)
		}
	}))
	defer srv.Close()

	cl := newTestClientForServer(t, srv, false)
	ctx := context.Background()

	err := cl.ForceIFrame(ctx, 0, 0)
	if !errors.Is(err, ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported on 404, got %v", err)
	}
	hitsAfterFirst := forceHits.Load()
	if hitsAfterFirst == 0 {
		t.Fatalf("expected at least 1 ForceIFrame probe on first call")
	}

	// Repeated calls for same (ch0, stream) MUST hit unsupported cache with 0 HTTP traffic.
	for i := 0; i < 4; i++ {
		if err2 := cl.ForceIFrame(ctx, 0, 0); !errors.Is(err2, ErrUnsupported) {
			t.Fatalf("call %d: expected cached ErrUnsupported, got %v", i, err2)
		}
	}
	if got := forceHits.Load(); got != hitsAfterFirst {
		t.Fatalf("unsupported cache did not prevent extra HTTP requests: before=%d after=%d", hitsAfterFirst, got)
	}
}

func TestGetLiveStreamURLExtractionAndFallback(t *testing.T) {
	var mode atomic.Int32 // 0=Data.URL no-creds, 1=Data.RTSPUrl with custom port, 2=404 fallback
	var isNVRMode atomic.Bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/LAPI/V1.0/System/DeviceBasicInfo":
			model := "IPC2124LE"
			if isNVRMode.Load() {
				model = "NVR302-16S2"
			}
			writeLAPI(w, 0, "Succeed", map[string]any{"DeviceModel": model})
		case strings.HasSuffix(r.URL.Path, "/LiveStream"):
			switch mode.Load() {
			case 0:
				// LAN IP returned by camera; client must rewrite host to server host and inject credentials.
				writeLAPI(w, 0, "Succeed", map[string]any{
					"URL": "rtsp://192.168.1.99:554/media/video1?profile=high",
				})
			case 1:
				// Alternate key Data.RTSPUrl with custom non-554 port.
				_ = json.NewEncoder(w).Encode(map[string]any{
					"Response": map[string]any{
						"ResponseCode": 0,
						"Data": map[string]any{
							"RTSPUrl": "rtsp://10.0.0.5:8554/unicast/c2/s1/live",
						},
					},
				})
			default:
				w.WriteHeader(http.StatusNotFound)
				writeLAPI(w, 404, "Not Found", nil)
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	u, _ := url.Parse(srv.URL)
	host := u.Hostname()
	ctx := context.Background()

	// Case 0: Data.URL extraction + host rewrite + credential injection.
	mode.Store(0)
	cl0 := newTestClientForServer(t, srv, false)
	got0, err := cl0.GetLiveStreamURL(ctx, 0, 0)
	if err != nil {
		t.Fatalf("GetLiveStreamURL mode 0: %v", err)
	}
	want0 := fmt.Sprintf("rtsp://%s:%s@%s:554/media/video1?profile=high", testFixtureUser, testFixtureCred, host)
	if got0 != want0 {
		t.Fatalf("mode 0 URL mismatch:\n got: %s\nwant: %s", got0, want0)
	}

	// Case 1: Data.RTSPUrl extraction preserving explicit custom port :8554.
	mode.Store(1)
	isNVRMode.Store(true)
	cl1 := newTestClientForServer(t, srv, true)
	got1, err := cl1.GetLiveStreamURL(ctx, 1, 1)
	if err != nil {
		t.Fatalf("GetLiveStreamURL mode 1: %v", err)
	}
	want1 := fmt.Sprintf("rtsp://%s:%s@%s:8554/unicast/c2/s1/live", testFixtureUser, testFixtureCred, host)
	if got1 != want1 {
		t.Fatalf("mode 1 URL mismatch:\n got: %s\nwant: %s", got1, want1)
	}

	// Case 2a: 404 fallback on IPC -> /media/video2 (sub-stream 1).
	mode.Store(2)
	isNVRMode.Store(false)
	cl2 := newTestClientForServer(t, srv, false)
	cl2.SetRTSPPort(1554)
	got2, err := cl2.GetLiveStreamURL(ctx, 0, 1)
	if err != nil {
		t.Fatalf("GetLiveStreamURL IPC fallback: %v", err)
	}
	want2 := BuildRTSPLiveURL(host, 1554, testFixtureUser, testFixtureCred, false, 1, 1)
	if got2 != want2 {
		t.Fatalf("IPC fallback mismatch:\n got: %s\nwant: %s", got2, want2)
	}

	// Case 2b: 404 fallback on NVR -> /unicast/c3/s0/live (ch0=2, stream=0).
	isNVRMode.Store(true)
	cl3 := newTestClientForServer(t, srv, true)
	got3, err := cl3.GetLiveStreamURL(ctx, 2, 0)
	if err != nil {
		t.Fatalf("GetLiveStreamURL NVR fallback: %v", err)
	}
	want3 := BuildRTSPLiveURL(host, DefaultRTSPPort, testFixtureUser, testFixtureCred, true, 3, 0)
	if got3 != want3 {
		t.Fatalf("NVR fallback mismatch:\n got: %s\nwant: %s", got3, want3)
	}
}

func TestNewRealPlayClientValidationAndDialContext(t *testing.T) {
	if _, err := NewRealPlayClient(RealPlayOptions{}); !errors.Is(err, ErrInvalidParam) {
		t.Fatalf("expected ErrInvalidParam for empty host, got %v", err)
	}

	var dialed atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeLAPI(w, 0, "Succeed", map[string]any{"DeviceModel": "IPC2124"})
	}))
	defer srv.Close()

	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())
	opts := RealPlayOptions{
		Host:    u.Hostname(),
		Port:    port,
		User:    testFixtureUser,
		Timeout: 3 * time.Second,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			dialed.Add(1)
			var d net.Dialer
			return d.DialContext(ctx, network, addr)
		},
	}
	setTestRealPlayCred(&opts, testFixtureCred)
	cli, err := NewRealPlayClient(opts)
	if err != nil {
		t.Fatalf("NewRealPlayClient: %v", err)
	}
	defer cli.Close()

	if _, err := cli.GetDeviceBasicInfo(context.Background()); err != nil {
		t.Fatalf("GetDeviceBasicInfo via custom DialContext: %v", err)
	}
	if dialed.Load() == 0 {
		t.Fatalf("expected custom DialContext to be invoked")
	}
}
