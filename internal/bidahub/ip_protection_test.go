package bidahub

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/ipprotect"
)

func TestBidaHubIPProtectionMiddlewareAndGzip(t *testing.T) {
	srv, _ := newTestHubServer(t)

	// 1. /robots.txt & /.well-known/ai.txt -> 200 OK even for external GPTBot
	for _, p := range []string{"/robots.txt", "/.well-known/ai.txt"} {
		req := httptest.NewRequest(http.MethodGet, "https://hub.inut.io.vn"+p, nil)
		req.RemoteAddr = "203.0.113.77:51000"
		req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; GPTBot/1.0)")
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s = %d, want 200", p, rec.Code)
		}
		if rec.Header().Get("X-Robots-Tag") != ipprotect.HeaderRobotsTagValue {
			t.Errorf("X-Robots-Tag mismatch on %s", p)
		}
		if rec.Header().Get("X-Copyright-Owner") != ipprotect.HeaderCopyrightOwnerValue {
			t.Errorf("X-Copyright-Owner mismatch on %s", p)
		}
		if !strings.Contains(rec.Body.String(), "Disallow: /") {
			t.Errorf("%s missing Disallow: /", p)
		}
	}

	// 2. *.map -> 403 Forbidden (Cache-Control: no-store)
	for _, p := range []string{"/static/app.js.map", "/app.js.map", "/static/style.css.map"} {
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:2090"+p, nil)
		req.RemoteAddr = "127.0.0.1:42000"
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("GET %s = %d, want 403", p, rec.Code)
		}
		if rec.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("GET %s Cache-Control = %q, want no-store", p, rec.Header().Get("Cache-Control"))
		}
	}

	// 3. Non-loopback GPTBot on UI/static routes -> 403 Forbidden
	for _, p := range []string{"/", "/login", "/static/app.js", "/static/style.css"} {
		req := httptest.NewRequest(http.MethodGet, "https://hub.inut.io.vn"+p, nil)
		req.RemoteAddr = "203.0.113.88:52000"
		req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; GPTBot/1.0)")
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("non-loopback GPTBot GET %s = %d, want 403", p, rec.Code)
		}
	}

	// 4. Loopback & Zalo/Telegram/Go-http-client/curl on UI/API/healthz -> allowed
	for _, ua := range []string{"Zalo/24.11.01", "TelegramBot (like TwitterBot)", "facebookexternalhit/1.1", "Go-http-client/1.1", "curl/8.5.0"} {
		req := httptest.NewRequest(http.MethodGet, "https://hub.inut.io.vn/login", nil)
		req.RemoteAddr = "203.0.113.88:52000"
		req.Header.Set("User-Agent", ua)
		req.Header.Set("Accept-Encoding", "gzip")
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("allowed UA %q GET /login = %d, want 200", ua, rec.Code)
		}
		if rec.Header().Get("Content-Encoding") != "gzip" {
			t.Fatalf("expected gzip Content-Encoding on /login, got %q", rec.Header().Get("Content-Encoding"))
		}
		gr, err := gzip.NewReader(rec.Body)
		if err != nil {
			t.Fatalf("gzip.NewReader(/login): %v", err)
		}
		body, err := io.ReadAll(gr)
		_ = gr.Close()
		if err != nil || !strings.Contains(string(body), "<html") {
			t.Fatalf("unexpected gunzipped /login html (len=%d, err=%v)", len(body), err)
		}
	}

	// 5. Healthcheck & MCP never blocked even for non-loopback bot UA
	reqHealth := httptest.NewRequest(http.MethodGet, "https://hub.inut.io.vn/healthz", nil)
	reqHealth.RemoteAddr = "203.0.113.88:52000"
	reqHealth.Header.Set("User-Agent", "ClaudeBot/1.0")
	recHealth := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recHealth, reqHealth)
	if recHealth.Code != http.StatusOK {
		t.Fatalf("GET /healthz with ClaudeBot = %d, want 200", recHealth.Code)
	}
}
