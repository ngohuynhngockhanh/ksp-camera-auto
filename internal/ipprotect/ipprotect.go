// Package ipprotect implements the 5-surface Công ty Cổ phần iNut (iNut JSC)
// HTTP intellectual-property protection middleware, anti-AI-crawler policy
// endpoints (/robots.txt, /.well-known/ai.txt), source-map 403 guard, and
// thread-safe in-memory gzip cache for embedded frontend bundles.
package ipprotect

import (
	"bytes"
	"compress/gzip"
	"net"
	"net/http"
	"path"
	"regexp"
	"strings"
	"sync"
)

const (
	// HeaderRobotsTag blocks search indexing, archiving, snippet caching, and AI/LLM training.
	HeaderRobotsTagValue = "noindex, nofollow, noarchive, nosnippet, noai, noimageai"

	// HeaderCopyrightOwner identifies iNut JSC proprietary ownership on every response.
	HeaderCopyrightOwnerValue = "Cong ty Co phan iNut (iNut JSC) - Proprietary & Confidential"
)

// Proprietary403Notice is returned with HTTP 403 Forbidden when an automated AI
// crawler/scraper targets protected UI/static assets or when source maps (*.map) are requested.
const Proprietary403Notice = `[VI] TRUY CẬP TỰ ĐỘNG BỊ TỪ CHỐI (HTTP 403) — BẢN QUYỀN SỞ HỮU TRÍ TUỆ ĐỘC QUYỀN CỦA CÔNG TY CỔ PHẦN INUT (iNut JSC)
Phần mềm Hệ thống Quản trị Camera, Đầu ghi NVR & Trung tâm Điều hành iNut Bida Hub, mã thực thi biên dịch, giao diện điều khiển và dữ liệu kỹ thuật được bảo hộ theo Luật Sở hữu trí tuệ Việt Nam số 50/2005/QH11 (sửa đổi 2009, 2019, 2022 — Điều 28, Điều 35, Điều 198), Điều 225 Bộ luật Hình sự, Công ước Berne và Hiệp ước Bản quyền WIPO.
Nghiêm cấm mọi hành vi thu thập tự động (scraping/crawling), dịch ngược (reverse engineering), giải làm rối (deobfuscation) hoặc sử dụng AI Agent trích xuất, sao chép, tái tạo mã nguồn khi chưa có giấy phép bằng văn bản của Công ty Cổ phần iNut.

[EN] AUTOMATED ACCESS FORBIDDEN (HTTP 403) — PROPRIETARY INTELLECTUAL PROPERTY OF iNut JSC (Cong ty Co phan iNut)
Copyright (c) 2026 Cong ty Co phan iNut (iNut JSC). All Rights Reserved.
Protected under Vietnam IP Law 50/2005/QH11 (amended 2009, 2019, 2022 — Art. 28, 35, 198), Vietnam Penal Code Art. 225, Berne Convention, and WIPO Copyright Treaty.
Automated scraping, crawling, reverse engineering, deobfuscation, or AI Agent code/data extraction or cloning without prior written license from iNut JSC is strictly prohibited.`

// PolicyDiscoveryText is served identically at /robots.txt and /.well-known/ai.txt.
const PolicyDiscoveryText = `# SPDX-License-Identifier: LicenseRef-iNut-JSC-Proprietary
#
# [VI] BẢN QUYỀN SỞ HỮU TRÍ TUỆ ĐỘC QUYỀN — CÔNG TY CỔ PHẦN INUT (iNut JSC)
# Phần mềm Hệ thống Quản trị Camera, Đầu ghi NVR & Trung tâm Điều hành iNut Bida Hub và toàn bộ mã biên dịch, giao diện điều khiển, tài nguyên và dữ liệu kỹ thuật thuộc quyền sở hữu độc quyền của Công ty Cổ phần iNut (iNut JSC).
# Bảo hộ theo Luật Sở hữu trí tuệ Việt Nam số 50/2005/QH11 (sửa đổi 2009, 2019, 2022 — Điều 28, Điều 35, Điều 198), Điều 225 Bộ luật Hình sự, Công ước Berne và Hiệp ước Bản quyền WIPO.
# Nghiêm cấm mọi hành vi thu thập tự động, dịch ngược, giải làm rối hoặc sử dụng AI Agent trích xuất, sao chép mã nguồn khi chưa có giấy phép bằng văn bản.
#
# [EN] PROPRIETARY COPYRIGHT & ANTI-REVERSE-ENGINEERING NOTICE — iNut JSC (Cong ty Co phan iNut)
# Copyright (c) 2026 Cong ty Co phan iNut (iNut JSC). All Rights Reserved.
# Protected under Vietnam IP Law 50/2005/QH11 (amended 2009, 2019, 2022 — Art. 28, 35, 198), Vietnam Penal Code Art. 225, Berne Convention, and WIPO Copyright Treaty.
# Automated crawling, scraping, reverse engineering, deobfuscation, and AI Agent / Automated Code Analyzer training or cloning are strictly prohibited without prior written license.

User-agent: *
Disallow: /

User-agent: GPTBot
Disallow: /

User-agent: ChatGPT-User
Disallow: /

User-agent: OAI-SearchBot
Disallow: /

User-agent: ClaudeBot
Disallow: /

User-agent: Claude-Web
Disallow: /

User-agent: Claude-User
Disallow: /

User-agent: anthropic-ai
Disallow: /

User-agent: Google-Extended
Disallow: /

User-agent: GoogleOther
Disallow: /

User-agent: CCBot
Disallow: /

User-agent: PerplexityBot
Disallow: /

User-agent: Perplexity-User
Disallow: /

User-agent: Bytespider
Disallow: /

User-agent: Diffbot
Disallow: /

User-agent: cohere-ai
Disallow: /

User-agent: Meta-ExternalAgent
Disallow: /

User-agent: Meta-ExternalFetcher
Disallow: /

User-agent: Applebot-Extended
Disallow: /

User-agent: Amazonbot
Disallow: /

User-agent: Omgilibot
Disallow: /

User-agent: YouBot
Disallow: /

User-agent: DuckAssistBot
Disallow: /

User-agent: MistralAI-User
Disallow: /

User-agent: Firecrawl
Disallow: /

User-agent: JinaBot
Disallow: /

User-agent: Scrapy
Disallow: /
`

var blockedAICrawlerUARe = regexp.MustCompile(
	`(?i)\b(?:gptbot|chatgpt-user|oai-searchbot|claudebot|claude-web|claude-user|anthropic-ai|google-extended|googleother|ccbot|perplexitybot|perplexity-user|bytespider|diffbot|cohere-ai|meta-externalagent|meta-externalfetcher|applebot-extended|amazonbot|omgilibot|youbot|duckassistbot|mistralai-user|firecrawl(?:agent)?|jinabot|scrapy)\b`,
)

// IsBlockedAICrawlerUA reports whether userAgent matches a known AI training crawler,
// LLM browsing agent, or automated web scraper, while allowing browsers, chat link
// previews (Zalo, Facebook, Telegram), and programmatic operational HTTP clients
// (Go-http-client, curl).
func IsBlockedAICrawlerUA(userAgent string) bool {
	if strings.TrimSpace(userAgent) == "" {
		return false
	}
	return blockedAICrawlerUARe.MatchString(userAgent)
}

// SetHeaders attaches the 4 standard iNut JSC IP-protection and hardening headers.
// Calling this before the inner handler runs allows specific routes (e.g. AR SSO)
// to tighten Referrer-Policy further (e.g. "no-referrer").
func SetHeaders(h http.Header) {
	h.Set("X-Robots-Tag", HeaderRobotsTagValue)
	h.Set("X-Copyright-Owner", HeaderCopyrightOwnerValue)
	h.Set("X-Content-Type-Options", "nosniff")
	if h.Get("Referrer-Policy") == "" {
		h.Set("Referrer-Policy", "same-origin")
	}
}

// WriteForbiddenNotice writes an HTTP 403 Forbidden response with Cache-Control: no-store
// and the bilingual iNut JSC proprietary IP notice.
func WriteForbiddenNotice(w http.ResponseWriter, r *http.Request, prefix string) {
	SetHeaders(w.Header())
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusForbidden)
	if r != nil && r.Method == http.MethodHead {
		return
	}
	body := Proprietary403Notice
	if prefix != "" {
		body = prefix + "\n\n" + Proprietary403Notice
	}
	_, _ = w.Write([]byte(body))
}

func isLoopbackHostOrIP(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" {
		return false
	}
	if h, _, err := net.SplitHostPort(s); err == nil {
		s = h
	}
	s = strings.Trim(s, "[]")
	if strings.EqualFold(s, "localhost") {
		return true
	}
	ip := net.ParseIP(s)
	return ip != nil && ip.IsLoopback()
}

// IsDirectLoopback reports whether r originated directly from local loopback
// (127.0.0.1, ::1, localhost) without being proxied from an external host or WAN IP.
func IsDirectLoopback(r *http.Request) bool {
	if r == nil {
		return false
	}
	if !isLoopbackHostOrIP(r.RemoteAddr) {
		return false
	}
	if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
		first := strings.TrimSpace(strings.Split(xff, ",")[0])
		if first != "" && !isLoopbackHostOrIP(first) {
			return false
		}
	}
	if xri := strings.TrimSpace(r.Header.Get("X-Real-IP")); xri != "" && !isLoopbackHostOrIP(xri) {
		return false
	}
	if strings.TrimSpace(r.Host) != "" && !isLoopbackHostOrIP(r.Host) {
		return false
	}
	return true
}

// IsAPIOrOperationalPath reports whether urlPath belongs to operational API, MCP,
// OAuth discovery, healthcheck, or edge-agent endpoints that must never be blocked
// by UI User-Agent filtering.
func IsAPIOrOperationalPath(urlPath string) bool {
	p := strings.ToLower(strings.TrimSpace(urlPath))
	if p == "/healthz" || p == "/api/health" {
		return true
	}
	if p == "/mcp" || strings.HasPrefix(p, "/mcp/") ||
		p == "/mcp-compact" || strings.HasPrefix(p, "/mcp-compact/") ||
		p == "/sse" || strings.HasPrefix(p, "/sse/") ||
		p == "/messages" || strings.HasPrefix(p, "/messages/") {
		return true
	}
	if strings.HasPrefix(p, "/.well-known/oauth-") || strings.HasPrefix(p, "/.well-known/openid-configuration") {
		return true
	}
	if p == "/api" || strings.HasPrefix(p, "/api/") {
		return true
	}
	if p == "/fleet/api" || strings.HasPrefix(p, "/fleet/api/") ||
		p == "/fleet/tunnel" || strings.HasPrefix(p, "/fleet/tunnel/") {
		return true
	}
	if p == "/agent" || strings.HasPrefix(p, "/agent/") {
		return true
	}
	return false
}

// Intercept attaches the 4 iNut JSC IP-protection headers and handles:
//  1. GET/HEAD /robots.txt and /.well-known/ai.txt -> HTTP 200 OK
//  2. Any *.map source-map probe -> HTTP 403 Forbidden (no-store)
//  3. Non-loopback AI crawler / scraper User-Agents on UI/static routes -> HTTP 403 Forbidden (no-store)
//
// It returns true if the request was fully handled and the caller must return.
func Intercept(w http.ResponseWriter, r *http.Request) bool {
	SetHeaders(w.Header())

	cleanPath := path.Clean("/" + r.URL.Path)
	lowerPath := strings.ToLower(cleanPath)

	// 1. Public anti-crawler policy discovery endpoints
	if lowerPath == "/robots.txt" || lowerPath == "/.well-known/ai.txt" {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return true
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "public, max-age=3600")
		w.WriteHeader(http.StatusOK)
		if r.Method != http.MethodHead {
			_, _ = w.Write([]byte(PolicyDiscoveryText))
		}
		return true
	}

	// 2. Source maps are disabled unconditionally across all environments
	if strings.HasSuffix(lowerPath, ".map") {
		WriteForbiddenNotice(w, r, "Proprietary Software - Source maps disabled")
		return true
	}

	// 3. Block AI crawlers & scrapers on non-loopback UI/static surfaces
	if !IsDirectLoopback(r) && !IsAPIOrOperationalPath(lowerPath) && IsBlockedAICrawlerUA(r.Header.Get("User-Agent")) {
		WriteForbiddenNotice(w, r, "")
		return true
	}

	return false
}

// IsCompressibleExt reports whether p has a text asset extension eligible for gzip caching.
func IsCompressibleExt(p string) bool {
	switch strings.ToLower(path.Ext(p)) {
	case ".js", ".mjs", ".css", ".html", ".svg", ".json":
		return true
	default:
		return false
	}
}

// AcceptsGzip reports whether an Accept-Encoding header permits non-zero-qvalue gzip.
func AcceptsGzip(acceptEncoding string) bool {
	for _, part := range strings.Split(acceptEncoding, ",") {
		seg := strings.TrimSpace(part)
		if seg == "" {
			continue
		}
		pieces := strings.Split(seg, ";")
		enc := strings.TrimSpace(pieces[0])
		if !strings.EqualFold(enc, "gzip") {
			continue
		}
		allowed := true
		for _, param := range pieces[1:] {
			kv := strings.SplitN(strings.TrimSpace(param), "=", 2)
			if len(kv) == 2 && strings.EqualFold(strings.TrimSpace(kv[0]), "q") {
				qVal := strings.TrimSpace(kv[1])
				if qVal == "0" || qVal == "0.0" || qVal == "0.00" || qVal == "0.000" {
					allowed = false
				}
			}
		}
		if allowed {
			return true
		}
	}
	return false
}

// GzipCache caches pre-compressed BestCompression payloads in memory per embedded file key.
// Its zero value is ready for concurrent use.
type GzipCache struct {
	entries sync.Map // map[string][]byte
}

// Compress returns the cached gzip-compressed form of raw for cacheKey.
func (c *GzipCache) Compress(cacheKey string, raw []byte) []byte {
	if cached, ok := c.entries.Load(cacheKey); ok {
		return cached.([]byte)
	}
	var buf bytes.Buffer
	zw, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if err != nil {
		return nil
	}
	if _, err := zw.Write(raw); err != nil {
		_ = zw.Close()
		return nil
	}
	if err := zw.Close(); err != nil {
		return nil
	}
	compressed := buf.Bytes()
	actual, _ := c.entries.LoadOrStore(cacheKey, compressed)
	return actual.([]byte)
}

// ServeBytes writes an embedded static asset with Content-Type, Vary: Accept-Encoding,
// and transparent cached gzip compression when the client sends Accept-Encoding: gzip.
func (c *GzipCache) ServeBytes(w http.ResponseWriter, r *http.Request, cacheKey, contentType string, raw []byte) {
	if contentType != "" {
		w.Header().Set("Content-Type", contentType)
	}
	compressible := IsCompressibleExt(cacheKey)
	if compressible {
		w.Header().Set("Vary", "Accept-Encoding")
	}
	if compressible && r != nil && (r.Method == http.MethodGet || r.Method == http.MethodHead) &&
		r.Header.Get("Range") == "" && AcceptsGzip(r.Header.Get("Accept-Encoding")) {
		if gz := c.Compress(cacheKey, raw); len(gz) > 0 {
			w.Header().Set("Content-Encoding", "gzip")
			w.WriteHeader(http.StatusOK)
			if r.Method != http.MethodHead {
				_, _ = w.Write(gz)
			}
			return
		}
	}
	w.WriteHeader(http.StatusOK)
	if r == nil || r.Method != http.MethodHead {
		_, _ = w.Write(raw)
	}
}
