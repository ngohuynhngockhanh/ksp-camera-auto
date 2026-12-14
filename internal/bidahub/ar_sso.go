package bidahub

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

const (
	// DefaultARBaseURL is the default public base URL for the iNut AR Billiard Admin service.
	DefaultARBaseURL = "https://ar.a.inut.io.vn"
	// DefaultARAdminTokenFile is the default on-disk path for the shared AR admin token.
	DefaultARAdminTokenFile = "/opt/inut-ar-billiard/admin.token"

	arSSODomainSeparator = "inut-ar-admin-sso-v1:"
	arSSOTicketPrefix    = "sso1."
	arSSOTicketTTL       = 60 * time.Second
)

type arSSOClaims struct {
	Iss string `json:"iss"`
	Sub string `json:"sub"`
	Jti string `json:"jti"`
	Tab string `json:"tab"`
	Iat int64  `json:"iat"`
	Exp int64  `json:"exp"`
}

// resolveARAdminToken resolves the AR admin HMAC secret on demand:
// 1. Direct override s.cfg.ARAdminToken if non-empty.
// 2. Otherwise read and trim s.cfg.ARAdminTokenFile so token rotation works without restart.
func (s *Server) resolveARAdminToken() (string, error) {
	if tok := strings.TrimSpace(s.cfg.ARAdminToken); tok != "" {
		return tok, nil
	}
	tokenFile := strings.TrimSpace(s.cfg.ARAdminTokenFile)
	if tokenFile == "" {
		return "", errors.New("ar admin token file path is empty")
	}
	raw, err := os.ReadFile(tokenFile)
	if err != nil {
		return "", fmt.Errorf("read ar admin token file: %w", err)
	}
	tok := strings.TrimSpace(string(raw))
	if tok == "" {
		return "", errors.New("ar admin token file is empty")
	}
	return tok, nil
}

func randomHex16() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// mintARSSOTicket creates a short-lived (60s) single-use HMAC-SHA256 signed SSO ticket.
func mintARSSOTicket(username, tab, adminToken string, now time.Time) (ticket string, expUnix int64, err error) {
	secret := strings.TrimSpace(adminToken)
	if secret == "" {
		return "", 0, errors.New("empty ar admin token")
	}
	jti, err := randomHex16()
	if err != nil {
		return "", 0, fmt.Errorf("generate jti: %w", err)
	}
	nowUTC := now.UTC()
	iat := nowUTC.Unix()
	exp := nowUTC.Add(arSSOTicketTTL).Unix()

	claims := arSSOClaims{
		Iss: "inut-bida-hub",
		Sub: username,
		Jti: jti,
		Tab: tab,
		Iat: iat,
		Exp: exp,
	}
	payloadJSON, err := json.Marshal(claims)
	if err != nil {
		return "", 0, fmt.Errorf("marshal claims: %w", err)
	}
	payloadB64 := base64.RawURLEncoding.EncodeToString(payloadJSON)

	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(arSSODomainSeparator + payloadB64))
	sigB64 := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))

	return arSSOTicketPrefix + payloadB64 + "." + sigB64, exp, nil
}

func (s *Server) handleARAdminSSO(w http.ResponseWriter, r *http.Request, principal *authPrincipal) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")

	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{
			"error": "method_not_allowed",
		})
		return
	}

	if principal == nil || (principal.Role != "superadmin" && principal.Role != "admin") {
		writeJSON(w, http.StatusForbidden, map[string]any{
			"error":   "forbidden",
			"message": "Chỉ tài khoản quản trị (admin) mới có quyền mở trang Quản trị AR.",
		})
		return
	}

	asJSON := wantsJSON(r) || strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("format")), "json")

	adminToken, err := s.resolveARAdminToken()
	if err != nil {
		if asJSON {
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{
				"ok":      false,
				"error":   "ar_admin_token_unavailable",
				"message": "Không tìm thấy hoặc không đọc được admin.token của dịch vụ AR.",
			})
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`<!doctype html><html lang="vi"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>AR Admin SSO Unavailable</title><style>body{font-family:system-ui,-apple-system,sans-serif;background:#071a24;color:#f2fbfc;display:flex;align-items:center;justify-content:center;min-height:100vh;margin:0;padding:24px}.card{max-width:480px;background:#0b2230;border:1px solid rgba(143,225,239,0.22);border-radius:12px;padding:24px}h1{margin:0 0 10px;font-size:18px;color:#f4a11a}p{margin:0;color:#a4bdc5;line-height:1.5}</style></head><body><div class="card"><h1>Không thể khởi tạo 1-Click AR Admin SSO</h1><p>Dịch vụ chưa cấu hình hoặc không đọc được tệp <code>admin.token</code> của AR Admin. Vui lòng kiểm tra cấu hình <code>INUT_AR_ADMIN_TOKEN_FILE</code> trên máy chủ Hub.</p></div></body></html>`))
		return
	}

	tab := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("tab")))
	if tab != "fleet" {
		tab = "proshop"
	}

	ticket, expUnix, err := mintARSSOTicket(principal.Username, tab, adminToken, time.Now().UTC())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{
			"ok":    false,
			"error": "ar_sso_mint_failed",
		})
		return
	}

	baseURL := strings.TrimSpace(s.cfg.ARBaseURL)
	if baseURL == "" {
		baseURL = DefaultARBaseURL
	}
	redirectURL := strings.TrimRight(baseURL, "/") + "/admin/sso?ticket=" + url.QueryEscape(ticket)

	if asJSON {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":           true,
			"redirect_url": redirectURL,
			"expires_at":   expUnix,
		})
		return
	}

	http.Redirect(w, r, redirectURL, http.StatusSeeOther)
}
