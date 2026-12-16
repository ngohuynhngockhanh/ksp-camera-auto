package server

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/ipprotect"
)

func TestKspcamIPProtectionMiddlewareAndGzip(t *testing.T) {
	srv, _ := newSecurityTestServer(t)
	h := srv.Handler()

	// 1. /robots.txt & /.well-known/ai.txt are public 200 OK even without session cookie
	for _, p := range []string{"/robots.txt", "/.well-known/ai.txt"} {
		req := httptest.NewRequest(http.MethodGet, "https://store-demo.video.io.vn"+p, nil)
		req.RemoteAddr = "203.0.113.55:40000"
		req.Header.Set("User-Agent", "GPTBot/1.0")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s = %d, want 200", p, rec.Code)
		}
		if rec.Header().Get("X-Robots-Tag") != ipprotect.HeaderRobotsTagValue {
			t.Errorf("X-Robots-Tag mismatch on %s", p)
		}
		if rec.Header().Get("X-Copyright-Owner") != ipprotect.HeaderCopyrightOwnerValue {
			t.Errorf("X-Copyright-Owner mismatch on %s", p)
		}
	}

	// 2. *.map always returns 403 Forbidden
	for _, p := range []string{"/app.js.map", "/ui-core.js.map", "/js/phase1-boot.js.map"} {
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:2028"+p, nil)
		req.RemoteAddr = "127.0.0.1:40001"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("GET %s = %d, want 403", p, rec.Code)
		}
	}

	// 3. Non-loopback AI crawler on /login or / -> 403 Forbidden
	for _, p := range []string{"/", "/login", "/ui-core.js"} {
		req := httptest.NewRequest(http.MethodGet, "https://store-demo.video.io.vn"+p, nil)
		req.RemoteAddr = "203.0.113.55:40000"
		req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; ClaudeBot/1.0)")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("non-loopback ClaudeBot GET %s = %d, want 403", p, rec.Code)
		}
	}

	// 4. GET /login supports gzip compression and sets IP protection headers
	reqLogin := httptest.NewRequest(http.MethodGet, "https://store-demo.video.io.vn/login", nil)
	reqLogin.RemoteAddr = "203.0.113.55:40000"
	reqLogin.Header.Set("User-Agent", "Zalo/24.11.01")
	reqLogin.Header.Set("Accept-Encoding", "gzip")
	recLogin := httptest.NewRecorder()
	h.ServeHTTP(recLogin, reqLogin)
	if recLogin.Code != http.StatusOK {
		t.Fatalf("Zalo GET /login = %d, want 200", recLogin.Code)
	}
	if recLogin.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("expected Content-Encoding: gzip on /login, got %q", recLogin.Header().Get("Content-Encoding"))
	}
	gr, err := gzip.NewReader(recLogin.Body)
	if err != nil {
		t.Fatalf("gzip.NewReader(/login): %v", err)
	}
	body, err := io.ReadAll(gr)
	_ = gr.Close()
	if err != nil || !strings.Contains(string(body), "ksp-camera-auto") {
		t.Fatalf("gunzipped /login invalid (len=%d, err=%v)", len(body), err)
	}

	// 5. /healthz and /mcp are never blocked by UA filter
	reqHealth := httptest.NewRequest(http.MethodGet, "https://store-demo.video.io.vn/healthz", nil)
	reqHealth.RemoteAddr = "203.0.113.55:40000"
	reqHealth.Header.Set("User-Agent", "Scrapy/2.11.0")
	recHealth := httptest.NewRecorder()
	h.ServeHTTP(recHealth, reqHealth)
	if recHealth.Code != http.StatusOK {
		t.Fatalf("GET /healthz with Scrapy = %d, want 200", recHealth.Code)
	}
}
