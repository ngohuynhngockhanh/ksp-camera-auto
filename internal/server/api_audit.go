package server

import (
	"context"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/eventstore"
)

var auditSecretKVRe = regexp.MustCompile(`(?i)\b(password|pass|pin|pin_hash|token|bot_token|secret|api_key|apikey|hmac_secret|pairing_token)\s*[:=]\s*[^\s,;]+`)

// redactAuditDetail ensures secrets, PINs, passwords, and tokens never land in audit_logs.
func redactAuditDetail(detail string) string {
	trimmed := strings.TrimSpace(detail)
	if trimmed == "" {
		return ""
	}
	redacted := auditSecretKVRe.ReplaceAllString(trimmed, "$1=***")
	if len(redacted) > 512 {
		redacted = redacted[:512] + "..."
	}
	return redacted
}

func (s *Server) auditActor(r *http.Request) (actor, role, ip string) {
	if r == nil {
		return "system", "system", ""
	}
	role = s.sessionRole(r)
	ip = clientIP(r)
	if u := strings.TrimSpace(r.Header.Get("X-Inut-SSO-User")); u != "" {
		return u, role, ip
	}
	if u, _, ok := r.BasicAuth(); ok && strings.TrimSpace(u) != "" {
		return strings.TrimSpace(u), role, ip
	}
	if role == "admin" {
		if strings.TrimSpace(s.cfg.Server.Username) != "" {
			return s.cfg.Server.Username, role, ip
		}
		return "admin", role, ip
	}
	if role == "viewer" {
		if strings.TrimSpace(s.cfg.Server.ViewerUsername) != "" {
			return s.cfg.Server.ViewerUsername, role, ip
		}
		return "viewer", role, ip
	}
	return "anonymous", role, ip
}

// recordAudit writes a redacted administrative or security audit entry to EventStore.
func (s *Server) recordAudit(r *http.Request, action, target string, ok bool, detail string) {
	if s == nil || s.EventStore() == nil {
		return
	}
	actor, role, ip := s.auditActor(r)
	s.recordAuditEntry(context.Background(), actor, role, ip, action, target, ok, detail)
}

func (s *Server) recordAuditEntry(ctx context.Context, actor, role, ip, action, target string, ok bool, detail string) {
	st := s.EventStore()
	if st == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	writeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	now := time.Now().UTC()
	_ = st.InsertAudit(writeCtx, eventstore.AuditEntry{
		TSUnix:   now.Unix(),
		TSISO:    now.Format(time.RFC3339),
		Actor:    strings.TrimSpace(actor),
		Role:     strings.TrimSpace(role),
		ClientIP: strings.TrimSpace(ip),
		Action:   strings.TrimSpace(action),
		Target:   strings.TrimSpace(target),
		OK:       ok,
		Detail:   redactAuditDetail(detail),
	})
}

// parseFlexibleUnix parses either a Unix integer timestamp (seconds or milliseconds)
// or an RFC3339 / ISO date-time timestamp string. Returns (0, nil) when raw is empty.
func parseFlexibleUnix(raw string) (int64, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, nil
	}
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		if n > 1_000_000_000_000 { // milliseconds -> seconds
			n /= 1000
		}
		return n, nil
	}
	for _, layout := range []string{
		time.RFC3339,
		time.RFC3339Nano,
		"2006-01-02T15:04:05",
		"2006-01-02 15:04:05",
		"2006-01-02T15:04",
		"2006-01-02 15:04",
		"2006-01-02",
	} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC().Unix(), nil
		}
	}
	return 0, strconv.ErrSyntax
}

// handleAuditLogs serves GET /api/audit/logs (Admin only).
func (s *Server) handleAuditLogs(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if s.sessionRole(r) != "admin" {
		writeErr(w, http.StatusForbidden, "chỉ quản trị viên mới được xem nhật ký kiểm toán")
		return
	}
	st := s.EventStore()
	if st == nil {
		writeErr(w, http.StatusServiceUnavailable, "kho lưu trữ sự kiện SQLite đang tắt")
		return
	}

	q := r.URL.Query()
	fromUnix, err := parseFlexibleUnix(q.Get("from"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "tham số 'from' không hợp lệ (dùng Unix giây hoặc RFC3339)")
		return
	}
	toUnix, err := parseFlexibleUnix(q.Get("to"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "tham số 'to' không hợp lệ (dùng Unix giây hoặc RFC3339)")
		return
	}
	limit := atoiDefault(q.Get("limit"), 100)
	if limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}
	offset := atoiDefault(q.Get("offset"), 0)
	if offset < 0 {
		offset = 0
	}

	total, items, err := st.QueryAuditLogs(r.Context(), eventstore.AuditQuery{
		Actor:    strings.TrimSpace(q.Get("actor")),
		Action:   strings.TrimSpace(q.Get("action")),
		FromUnix: fromUnix,
		ToUnix:   toUnix,
		Limit:    limit,
		Offset:   offset,
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "lỗi truy vấn nhật ký kiểm toán: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"total":  total,
		"items":  items,
		"limit":  limit,
		"offset": offset,
	})
}
