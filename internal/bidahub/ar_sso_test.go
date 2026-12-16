package bidahub

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func verifyARSSORedirectTicket(t *testing.T, redirectURL, expectedBase, expectedSub, expectedTab, secret string) arSSOClaims {
	t.Helper()

	u, err := url.Parse(redirectURL)
	if err != nil {
		t.Fatalf("url.Parse(%q) failed: %v", redirectURL, err)
	}
	wantPrefix := strings.TrimRight(expectedBase, "/") + "/admin/sso"
	if got := u.Scheme + "://" + u.Host + u.Path; got != wantPrefix {
		t.Fatalf("expected redirect base %q, got %q", wantPrefix, got)
	}

	ticket := u.Query().Get("ticket")
	parts := strings.Split(ticket, ".")
	if len(parts) != 3 || parts[0] != "sso1" {
		t.Fatalf("expected ticket format sso1.<payload>.<sig>, got %q", ticket)
	}
	payloadB64, sigB64 := parts[1], parts[2]

	mac := hmac.New(sha256.New, []byte(strings.TrimSpace(secret)))
	_, _ = mac.Write([]byte("inut-ar-admin-sso-v1:" + payloadB64))
	wantSig := mac.Sum(nil)

	gotSig, err := base64.RawURLEncoding.DecodeString(sigB64)
	if err != nil {
		t.Fatalf("decode sigB64 failed: %v", err)
	}
	if !hmac.Equal(gotSig, wantSig) {
		t.Fatalf("HMAC signature mismatch")
	}

	rawClaims, err := base64.RawURLEncoding.DecodeString(payloadB64)
	if err != nil {
		t.Fatalf("decode payloadB64 failed: %v", err)
	}
	var claims arSSOClaims
	if err := json.Unmarshal(rawClaims, &claims); err != nil {
		t.Fatalf("unmarshal claims failed: %v", err)
	}

	if claims.Iss != "inut-bida-hub" {
		t.Errorf("expected iss=inut-bida-hub, got %q", claims.Iss)
	}
	if claims.Sub != expectedSub {
		t.Errorf("expected sub=%q, got %q", expectedSub, claims.Sub)
	}
	if len(claims.Jti) != 32 {
		t.Errorf("expected 32-char hex jti, got %q (len=%d)", claims.Jti, len(claims.Jti))
	} else if _, err := hex.DecodeString(claims.Jti); err != nil {
		t.Errorf("expected valid hex jti, got %q: %v", claims.Jti, err)
	}
	if claims.Tab != expectedTab {
		t.Errorf("expected tab=%q, got %q", expectedTab, claims.Tab)
	}
	if claims.Exp-claims.Iat != 60 {
		t.Errorf("expected 60s TTL (exp-iat=60), got iat=%d exp=%d", claims.Iat, claims.Exp)
	}
	return claims
}

func TestARAdminSSO_SuperadminRedirectAndRotation(t *testing.T) {
	tokenDir := t.TempDir()
	tokenFile := filepath.Join(tokenDir, "admin.token")
	const initialSecret = "  ar-secret-token-v1-abc123  \n"
	if err := os.WriteFile(tokenFile, []byte(initialSecret), 0o600); err != nil {
		t.Fatalf("write tokenFile: %v", err)
	}

	srv, _ := newTestHubServer(t, func(cfg *Config) {
		cfg.ARBaseURL = "https://ar.a.inut.io.vn/"
		cfg.ARAdminTokenFile = tokenFile
	})

	adminCookie := loginAndGetSessionCookie(t, srv, testAdminUser, testAdminPass, "198.51.100.10:1234")

	// 1. Default tab=proshop via /fleet/api/ar-admin/sso -> 303 See Other
	rec, _ := doHubRequest(t, srv, http.MethodGet, "/fleet/api/ar-admin/sso", nil, map[string]string{
		"Cookie": adminCookie.String(),
	})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("expected 303 See Other, got %d body=%s", rec.Code, rec.Body.String())
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("expected Cache-Control=no-store, got %q", cc)
	}
	if rp := rec.Header().Get("Referrer-Policy"); rp != "no-referrer" {
		t.Errorf("expected Referrer-Policy=no-referrer, got %q", rp)
	}
	loc := rec.Header().Get("Location")
	c1 := verifyARSSORedirectTicket(t, loc, "https://ar.a.inut.io.vn", testAdminUser, "proshop", initialSecret)

	// 2. tab=fleet via /api/ar-admin/sso, plus unknown tab fallback to proshop
	recFleet, _ := doHubRequest(t, srv, http.MethodGet, "/api/ar-admin/sso?tab=FLEET", nil, map[string]string{
		"Cookie": adminCookie.String(),
	})
	if recFleet.Code != http.StatusSeeOther {
		t.Fatalf("expected 303 See Other for tab=fleet, got %d", recFleet.Code)
	}
	c2 := verifyARSSORedirectTicket(t, recFleet.Header().Get("Location"), "https://ar.a.inut.io.vn", testAdminUser, "fleet", initialSecret)
	if c1.Jti == c2.Jti {
		t.Errorf("expected unique jti per minted ticket, got duplicate %q", c1.Jti)
	}

	recInvalidTab, _ := doHubRequest(t, srv, http.MethodGet, "/fleet/api/ar-admin/sso?tab=unknown", nil, map[string]string{
		"Cookie": adminCookie.String(),
	})
	if recInvalidTab.Code != http.StatusSeeOther {
		t.Fatalf("expected 303 See Other for unknown tab, got %d", recInvalidTab.Code)
	}
	verifyARSSORedirectTicket(t, recInvalidTab.Header().Get("Location"), "https://ar.a.inut.io.vn", testAdminUser, "proshop", initialSecret)

	// 3. On-demand token rotation without restarting Server
	const rotatedSecret = "ar-secret-token-v2-rotated"
	if err := os.WriteFile(tokenFile, []byte(rotatedSecret+"\n"), 0o600); err != nil {
		t.Fatalf("rotate tokenFile: %v", err)
	}
	recRotated, _ := doHubRequest(t, srv, http.MethodGet, "/fleet/api/ar-admin/sso?tab=proshop", nil, map[string]string{
		"Cookie": adminCookie.String(),
	})
	if recRotated.Code != http.StatusSeeOther {
		t.Fatalf("expected 303 after token rotation, got %d", recRotated.Code)
	}
	verifyARSSORedirectTicket(t, recRotated.Header().Get("Location"), "https://ar.a.inut.io.vn", testAdminUser, "proshop", rotatedSecret)
}

func TestARAdminSSO_JSONFormat(t *testing.T) {
	const directToken = "direct-ar-admin-secret"
	srv, _ := newTestHubServer(t, func(cfg *Config) {
		cfg.ARBaseURL = "https://ar.custom.example"
		cfg.ARAdminToken = directToken
		cfg.ARAdminTokenFile = "/nonexistent/ignored.token"
	})

	// format=json query parameter
	recQuery, bodyQuery := doHubRequest(t, srv, http.MethodGet, "/fleet/api/ar-admin/sso?tab=fleet&format=json", nil, nil)
	if recQuery.Code != http.StatusOK {
		t.Fatalf("expected 200 OK with format=json, got %d body=%s", recQuery.Code, recQuery.Body.String())
	}
	if okVal, _ := bodyQuery["ok"].(bool); !okVal {
		t.Fatalf("expected ok=true, got %#v", bodyQuery)
	}
	redirectURL, _ := bodyQuery["redirect_url"].(string)
	claims := verifyARSSORedirectTicket(t, redirectURL, "https://ar.custom.example", testAdminUser, "fleet", directToken)
	expFloat, _ := bodyQuery["expires_at"].(float64)
	if int64(expFloat) != claims.Exp {
		t.Errorf("expected expires_at=%d, got %v", claims.Exp, bodyQuery["expires_at"])
	}

	// Accept: application/json header
	recAccept, bodyAccept := doHubRequest(t, srv, http.MethodGet, "/api/ar-admin/sso", nil, map[string]string{
		"Accept": "application/json",
	})
	if recAccept.Code != http.StatusOK {
		t.Fatalf("expected 200 OK with Accept: application/json, got %d", recAccept.Code)
	}
	redirectAccept, _ := bodyAccept["redirect_url"].(string)
	verifyARSSORedirectTicket(t, redirectAccept, "https://ar.custom.example", testAdminUser, "proshop", directToken)
}

func TestARAdminSSO_AuthAndPermissions(t *testing.T) {
	srv, _ := newTestHubServer(t, func(cfg *Config) {
		cfg.ARAdminToken = "test-ar-token"
	})

	// 1. Unauthenticated -> 401
	for _, path := range []string{"/fleet/api/ar-admin/sso", "/api/ar-admin/sso"} {
		recUnauth, bodyUnauth := doHubRequest(t, srv, http.MethodGet, path, nil, map[string]string{
			"NO_AUTH": "1",
		})
		if recUnauth.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 for unauthenticated %s, got %d", path, recUnauth.Code)
		}
		if errCode, _ := bodyUnauth["error"].(string); errCode != "unauthorized" {
			t.Errorf("expected error=unauthorized, got %#v", bodyUnauth)
		}
	}

	// 2. Viewer role -> 403 Forbidden
	viewerCookie := loginAndGetSessionCookie(t, srv, testViewerUser, testViewerPass, "198.51.100.20:2345")
	for _, path := range []string{"/fleet/api/ar-admin/sso?tab=proshop", "/api/ar-admin/sso?tab=fleet&format=json"} {
		recViewer, bodyViewer := doHubRequest(t, srv, http.MethodGet, path, nil, map[string]string{
			"Cookie": viewerCookie.String(),
		})
		if recViewer.Code != http.StatusForbidden {
			t.Fatalf("expected 403 Forbidden for viewer on %s, got %d body=%s", path, recViewer.Code, recViewer.Body.String())
		}
		if errCode, _ := bodyViewer["error"].(string); errCode != "forbidden" {
			t.Errorf("expected error=forbidden, got %#v", bodyViewer)
		}
		msg, _ := bodyViewer["message"].(string)
		if !strings.Contains(msg, "Chỉ tài khoản quản trị (admin)") {
			t.Errorf("expected Vietnamese admin-only message, got %q", msg)
		}
	}
}

func TestARAdminSSO_MissingTokenUnavailable(t *testing.T) {
	missingPath := filepath.Join(t.TempDir(), "does-not-exist.token")
	srv, _ := newTestHubServer(t, func(cfg *Config) {
		cfg.ARAdminToken = ""
		cfg.ARAdminTokenFile = missingPath
	})

	// JSON format -> 503 JSON
	recJSON, bodyJSON := doHubRequest(t, srv, http.MethodGet, "/fleet/api/ar-admin/sso?format=json", nil, nil)
	if recJSON.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 for missing token (JSON), got %d", recJSON.Code)
	}
	if okVal, _ := bodyJSON["ok"].(bool); okVal {
		t.Errorf("expected ok=false, got %#v", bodyJSON)
	}
	if errCode, _ := bodyJSON["error"].(string); errCode != "ar_admin_token_unavailable" {
		t.Errorf("expected error=ar_admin_token_unavailable, got %#v", bodyJSON)
	}

	// Browser non-JSON -> 503 HTML Vietnamese message
	recHTML, _ := doHubRequest(t, srv, http.MethodGet, "/fleet/api/ar-admin/sso", nil, nil)
	if recHTML.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 for missing token (HTML), got %d", recHTML.Code)
	}
	if !strings.Contains(recHTML.Body.String(), "admin.token") {
		t.Errorf("expected HTML error message to mention admin.token, got %q", recHTML.Body.String())
	}
}

func TestARAdminSSO_EmbeddedUIContract(t *testing.T) {
	srv, _ := newTestHubServer(t)

	recHTML, _ := doHubRequest(t, srv, http.MethodGet, "/", nil, nil)
	if recHTML.Code != http.StatusOK {
		t.Fatalf("GET / failed: %d", recHTML.Code)
	}
	html := recHTML.Body.String()
	for _, token := range []string{
		`id="nav-ar-proshop"`,
		`href="/fleet/api/ar-admin/sso?tab=proshop"`,
		`id="btn-ar-proshop-sso"`,
		`id="btn-ar-fleet-sso"`,
		`href="/fleet/api/ar-admin/sso?tab=fleet"`,
		`data-admin-only="1"`,
	} {
		if !strings.Contains(html, token) {
			t.Errorf("index.html missing expected AR SSO token %q", token)
		}
	}

	recJS, _ := doHubRequest(t, srv, http.MethodGet, "/static/app.js", nil, map[string]string{"NO_AUTH": "1"})
	if recJS.Code != http.StatusOK {
		t.Fatalf("GET /static/app.js failed: %d", recJS.Code)
	}
	js := recJS.Body.String()
	if !isProdObf {
		for _, token := range []string{
			"/api/auth/me",
			"authRole",
			`data-admin-only="1"`,
			"ext_sso",
			"/fleet/api/ar-admin/sso?tab=proshop",
			"/fleet/api/ar-admin/sso?tab=fleet",
		} {
			if !strings.Contains(js, token) {
				t.Errorf("app.js missing expected AR SSO token %q", token)
			}
		}
	} else {
		if !strings.HasPrefix(js, "/*!") || !strings.Contains(js, "LicenseRef-iNut-JSC-Proprietary") {
			t.Errorf("prod_obf app.js missing iNut JSC copyright banner")
		}
	}

	recCSS, _ := doHubRequest(t, srv, http.MethodGet, "/static/style.css", nil, map[string]string{"NO_AUTH": "1"})
	if recCSS.Code != http.StatusOK {
		t.Fatalf("GET /static/style.css failed: %d", recCSS.Code)
	}
	css := recCSS.Body.String()
	for _, token := range []string{".nav-tab-ar-sso", ".nav-badge-ar", ".btn-amber"} {
		if !strings.Contains(css, token) {
			t.Errorf("style.css missing expected class %q", token)
		}
	}
}
