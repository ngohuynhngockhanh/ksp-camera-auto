package eventstore

import (
	"context"
	"strings"
	"time"
)

// AuditEntry records one administrative or automation action in audit_logs.
type AuditEntry struct {
	ID       int64  `json:"id"`
	TSUnix   int64  `json:"ts_unix"`
	TSISO    string `json:"ts_iso"`
	Actor    string `json:"actor"`
	Role     string `json:"role,omitempty"`
	ClientIP string `json:"client_ip,omitempty"`
	Action   string `json:"action"`
	Target   string `json:"target,omitempty"`
	OK       bool   `json:"ok"`
	Detail   string `json:"detail,omitempty"`
}

// AuditQuery filters persistent admin audit logs.
type AuditQuery struct {
	Actor    string
	Action   string
	FromUnix int64
	ToUnix   int64
	Limit    int
	Offset   int
}

// InsertAudit writes one redacted audit log entry.
func (s *Store) InsertAudit(ctx context.Context, e AuditEntry) error {
	if s == nil || s.db == nil {
		return nil
	}
	now := time.Now().UTC()
	if e.TSUnix <= 0 {
		e.TSUnix = now.Unix()
	}
	if e.TSISO == "" {
		e.TSISO = time.Unix(e.TSUnix, 0).UTC().Format(time.RFC3339)
	}
	if strings.TrimSpace(e.Actor) == "" {
		e.Actor = "system"
	}
	okInt := 0
	if e.OK {
		okInt = 1
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO audit_logs (ts_unix, ts_iso, actor, role, client_ip, action, target, ok, detail)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		e.TSUnix, e.TSISO, e.Actor, e.Role, e.ClientIP, e.Action, e.Target, okInt, e.Detail,
	)
	return err
}

// QueryAuditLogs returns total count and paged audit log rows newest-first.
func (s *Store) QueryAuditLogs(ctx context.Context, q AuditQuery) (int, []AuditEntry, error) {
	if s == nil || s.db == nil {
		return 0, []AuditEntry{}, nil
	}
	limit := q.Limit
	if limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}
	offset := q.Offset
	if offset < 0 {
		offset = 0
	}

	var where []string
	var args []any
	if a := strings.TrimSpace(q.Actor); a != "" {
		where = append(where, "actor = ?")
		args = append(args, a)
	}
	if act := strings.TrimSpace(q.Action); act != "" {
		where = append(where, "action LIKE ?")
		args = append(args, act+"%")
	}
	if q.FromUnix > 0 {
		where = append(where, "ts_unix >= ?")
		args = append(args, q.FromUnix)
	}
	if q.ToUnix > 0 {
		where = append(where, "ts_unix <= ?")
		args = append(args, q.ToUnix)
	}
	whereClause := ""
	if len(where) > 0 {
		whereClause = " WHERE " + strings.Join(where, " AND ")
	}

	var total int
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM audit_logs"+whereClause, args...).Scan(&total); err != nil {
		return 0, nil, err
	}

	qArgs := append(append([]any{}, args...), limit, offset)
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, ts_unix, ts_iso, actor, role, client_ip, action, target, ok, detail
		FROM audit_logs`+whereClause+`
		ORDER BY ts_unix DESC, id DESC
		LIMIT ? OFFSET ?`, qArgs...)
	if err != nil {
		return 0, nil, err
	}
	defer rows.Close()

	items := make([]AuditEntry, 0)
	for rows.Next() {
		var e AuditEntry
		var okInt int
		if err := rows.Scan(&e.ID, &e.TSUnix, &e.TSISO, &e.Actor, &e.Role, &e.ClientIP, &e.Action, &e.Target, &okInt, &e.Detail); err != nil {
			return 0, nil, err
		}
		e.OK = okInt != 0
		items = append(items, e)
	}
	return total, items, rows.Err()
}
