package ipprotect_test

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/ipprotect"
)

func newProtectedTestHandler() http.Handler {
	var cache ipprotect.GzipCache
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ipprotect.Intercept(w, r) {
			return
		}
		switch r.URL.Path {
		case "/healthz":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("ok"))
		case "/mcp", "/api/cameras", "/fleet/api/summary", "/agent/ping":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
		case "/static/app.js":
			cache.ServeBytes(w, r, "static/app.js", "application/javascript; charset=utf-8", []byte("console.info('inut');"))
		default:
			cache.ServeBytes(w, r, "index.html", "text/html; charset=utf-8", []byte("<!doctype html><html><body>ok</body></html>"))
		}
	})
}

func TestProtectionHeadersAndDiscoveryEndpoints(t *testing.T) {
	h := newProtectedTestHandler()

	for _, p := range []string{"/robots.txt", "/.well-known/ai.txt"} {
		req := httptest.NewRequest(http.MethodGet, "https://hub.inut.io.vn"+p, nil)
		req.RemoteAddr = "203.0.113.10:51234"
		req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; GPTBot/1.0; +https://openai.com/gptbot)")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s with GPTBot = %d, want 200", p, rec.Code)
		}
		if got := rec.Header().Get("X-Robots-Tag"); got != ipprotect.HeaderRobotsTagValue {
			t.Errorf("%s X-Robots-Tag = %q, want %q", p, got, ipprotect.HeaderRobotsTagValue)
		}
		if got := rec.Header().Get("X-Copyright-Owner"); got != ipprotect.HeaderCopyrightOwnerValue {
			t.Errorf("%s X-Copyright-Owner = %q", p, got)
		}
		if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
			t.Errorf("%s X-Content-Type-Options = %q", p, got)
		}
		if got := rec.Header().Get("Referrer-Policy"); got != "same-origin" {
			t.Errorf("%s Referrer-Policy = %q", p, got)
		}
		body := rec.Body.String()
		for _, want := range []string{"User-agent: GPTBot", "User-agent: ClaudeBot", "Disallow: /", "50/2005/QH11"} {
			if !strings.Contains(body, want) {
				t.Errorf("%s missing %q", p, want)
			}
		}
	}
}

func TestSourceMapAlwaysForbidden403(t *testing.T) {
	h := newProtectedTestHandler()

	for _, p := range []string{"/static/app.js.map", "/ui-core.js.map", "/css/style.css.MAP"} {
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:2090"+p, nil)
		req.RemoteAddr = "127.0.0.1:44444"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusForbidden {
			t.Fatalf("GET %s = %d, want 403", p, rec.Code)
		}
		if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
			t.Errorf("GET %s Cache-Control = %q, want no-store", p, cc)
		}
		if !strings.Contains(rec.Body.String(), "50/2005/QH11") {
			t.Errorf("GET %s missing statutory 403 notice", p)
		}
	}
}

func TestAICrawlerBlockingAndAllowlist(t *testing.T) {
	h := newProtectedTestHandler()

	blockedUAs := []string{
		"Mozilla/5.0 (compatible; GPTBot/1.0)",
		"ChatGPT-User/1.0",
		"OAI-SearchBot/1.0",
		"ClaudeBot/1.0",
		"Claude-Web/1.0",
		"Claude-User/1.0",
		"anthropic-ai",
		"Google-Extended",
		"GoogleOther",
		"CCBot/2.0",
		"PerplexityBot/1.0",
		"Perplexity-User/1.0",
		"Bytespider",
		"Diffbot",
		"cohere-ai",
		"Meta-ExternalAgent/1.1",
		"Meta-ExternalFetcher/1.1",
		"Applebot-Extended/1.0",
		"Amazonbot/0.1",
		"Omgilibot/1.0",
		"YouBot/1.0",
		"DuckAssistBot/1.0",
		"MistralAI-User/1.0",
		"FirecrawlAgent",
		"Firecrawl/1.0",
		"JinaBot/1.0",
		"Scrapy/2.11.0",
	}
	// Note: test exact word-boundary bots from spec
	specBots := []string{
		"GPTBot/1.0", "ChatGPT-User", "OAI-SearchBot", "ClaudeBot", "Claude-Web", "Claude-User",
		"anthropic-ai", "Google-Extended", "GoogleOther", "CCBot", "PerplexityBot", "Perplexity-User",
		"Bytespider", "Diffbot", "cohere-ai", "Meta-ExternalAgent", "Meta-ExternalFetcher",
		"Applebot-Extended", "Amazonbot", "Omgilibot", "YouBot", "DuckAssistBot", "MistralAI-User",
		"Firecrawl", "JinaBot", "Scrapy",
	}
	_ = blockedUAs

	for _, ua := range specBots {
		// Non-loopback UI request -> 403
		req := httptest.NewRequest(http.MethodGet, "https://hub.inut.io.vn/login", nil)
		req.RemoteAddr = "198.51.100.25:41234"
		req.Header.Set("User-Agent", ua)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Errorf("non-loopback UI GET /login with UA %q = %d, want 403", ua, rec.Code)
		}

		// Direct loopback request -> 200 (allowed)
		reqLocal := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:2090/login", nil)
		reqLocal.RemoteAddr = "127.0.0.1:41234"
		reqLocal.Header.Set("User-Agent", ua)
		recLocal := httptest.NewRecorder()
		h.ServeHTTP(recLocal, reqLocal)
		if recLocal.Code != http.StatusOK {
			t.Errorf("loopback GET /login with UA %q = %d, want 200", ua, recLocal.Code)
		}

		// Operational / API / MCP / healthz routes -> 200 (allowed)
		for _, opPath := range []string{"/healthz", "/mcp", "/api/cameras", "/fleet/api/summary", "/agent/ping"} {
			reqOp := httptest.NewRequest(http.MethodGet, "https://hub.inut.io.vn"+opPath, nil)
			reqOp.RemoteAddr = "198.51.100.25:41234"
			reqOp.Header.Set("User-Agent", ua)
			recOp := httptest.NewRecorder()
			h.ServeHTTP(recOp, reqOp)
			if recOp.Code != http.StatusOK {
				t.Errorf("operational path %s with UA %q = %d, want 200", opPath, ua, recOp.Code)
			}
		}
	}

	// Allowed social previews, browsers, and CLI HTTP clients on non-loopback UI routes -> 200
	allowedUAs := []string{
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/131.0.0.0 Safari/537.36",
		"ZaloPC-win32-24g",
		"Zalo/24.11.01",
		"facebookexternalhit/1.1 (+http://www.facebook.com/externalhit_uatext.php)",
		"Facebot",
		"TelegramBot (like TwitterBot)",
		"Go-http-client/1.1",
		"curl/8.5.0",
	}
	for _, ua := range allowedUAs {
		req := httptest.NewRequest(http.MethodGet, "https://hub.inut.io.vn/static/app.js", nil)
		req.RemoteAddr = "198.51.100.88:50000"
		req.Header.Set("User-Agent", ua)
		req.Header.Set("Accept-Encoding", "gzip")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Errorf("allowed UA %q on /static/app.js = %d, want 200", ua, rec.Code)
		}
		if rec.Header().Get("Content-Encoding") != "gzip" {
			t.Errorf("expected Content-Encoding: gzip for UA %q", ua)
		}
		gr, err := gzip.NewReader(rec.Body)
		if err != nil {
			t.Fatalf("gzip.NewReader: %v", err)
		}
		raw, err := io.ReadAll(gr)
		_ = gr.Close()
		if err != nil || string(raw) != "console.info('inut');" {
			t.Fatalf("unexpected gunzipped body: %q (err=%v)", string(raw), err)
		}
	}
}
