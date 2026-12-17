package eventstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode"
)

// StoredEvent is the canonical persisted row in security_events & events_fts.
type StoredEvent struct {
	ID           string         `json:"id"`
	BoxID        string         `json:"box_id"`
	DeviceID     string         `json:"device_id"`
	DeviceName   string         `json:"device_name,omitempty"`
	Vendor       string         `json:"vendor,omitempty"`
	Host         string         `json:"host,omitempty"`
	Channel      int            `json:"channel"`
	EventType    string         `json:"event_type"`
	SubType      string         `json:"sub_type,omitempty"`
	State        string         `json:"state,omitempty"`
	Source       string         `json:"source,omitempty"`
	Summary      string         `json:"summary,omitempty"`
	Plate        string         `json:"plate,omitempty"`
	TrackID      string         `json:"track_id,omitempty"`
	Confidence   float64        `json:"confidence,omitempty"`
	Direction    string         `json:"direction,omitempty"`
	Feedback     string         `json:"feedback,omitempty"`
	FeedbackBy   string         `json:"feedback_by,omitempty"`
	HasSnapshot  bool           `json:"has_snapshot,omitempty"`
	SnapshotPath string         `json:"snapshot_path,omitempty"`
	Metadata     map[string]any `json:"metadata,omitempty"`
	TSUnix       int64          `json:"ts_unix"`
	TSISO        string         `json:"ts_iso"`
}

// SearchQuery defines structured + Vietnamese FTS5 filters for SearchEvents.
type SearchQuery struct {
	Query     string
	DeviceID  string
	EventType string
	Plate     string
	Feedback  string
	FromUnix  int64
	ToUnix    int64
	Limit     int
	Offset    int
}

// SearchResult wraps paged search hits.
type SearchResult struct {
	Total int           `json:"total"`
	Items []StoredEvent `json:"items"`
}

var vietRuneFold = map[rune]rune{
	'đ': 'd', 'Đ': 'd',
	'à': 'a', 'á': 'a', 'ạ': 'a', 'ả': 'a', 'ã': 'a',
	'â': 'a', 'ầ': 'a', 'ấ': 'a', 'ậ': 'a', 'ẩ': 'a', 'ẫ': 'a',
	'ă': 'a', 'ằ': 'a', 'ắ': 'a', 'ặ': 'a', 'ẳ': 'a', 'ẵ': 'a',
	'À': 'a', 'Á': 'a', 'Ạ': 'a', 'Ả': 'a', 'Ã': 'a',
	'Â': 'a', 'Ầ': 'a', 'Ấ': 'a', 'Ậ': 'a', 'Ẩ': 'a', 'Ẫ': 'a',
	'Ă': 'a', 'Ằ': 'a', 'Ắ': 'a', 'Ặ': 'a', 'Ẳ': 'a', 'Ẵ': 'a',
	'è': 'e', 'é': 'e', 'ẹ': 'e', 'ẻ': 'e', 'ẽ': 'e',
	'ê': 'e', 'ề': 'e', 'ế': 'e', 'ệ': 'e', 'ể': 'e', 'ễ': 'e',
	'È': 'e', 'É': 'e', 'Ẹ': 'e', 'Ẻ': 'e', 'Ẽ': 'e',
	'Ê': 'e', 'Ề': 'e', 'Ế': 'e', 'Ệ': 'e', 'Ể': 'e', 'Ễ': 'e',
	'ì': 'i', 'í': 'i', 'ị': 'i', 'ỉ': 'i', 'ĩ': 'i',
	'Ì': 'i', 'Í': 'i', 'Ị': 'i', 'Ỉ': 'i', 'Ĩ': 'i',
	'ò': 'o', 'ó': 'o', 'ọ': 'o', 'ỏ': 'o', 'õ': 'o',
	'ô': 'o', 'ồ': 'o', 'ố': 'o', 'ộ': 'o', 'ổ': 'o', 'ỗ': 'o',
	'ơ': 'o', 'ờ': 'o', 'ớ': 'o', 'ợ': 'o', 'ở': 'o', 'ỡ': 'o',
	'Ò': 'o', 'Ó': 'o', 'Ọ': 'o', 'Ỏ': 'o', 'Õ': 'o',
	'Ô': 'o', 'Ồ': 'o', 'Ố': 'o', 'Ộ': 'o', 'Ổ': 'o', 'Ỗ': 'o',
	'Ơ': 'o', 'Ờ': 'o', 'Ớ': 'o', 'Ợ': 'o', 'Ở': 'o', 'Ỡ': 'o',
	'ù': 'u', 'ú': 'u', 'ụ': 'u', 'ủ': 'u', 'ũ': 'u',
	'ư': 'u', 'ừ': 'u', 'ứ': 'u', 'ự': 'u', 'ử': 'u', 'ữ': 'u',
	'Ù': 'u', 'Ú': 'u', 'Ụ': 'u', 'Ủ': 'u', 'Ũ': 'u',
	'Ư': 'u', 'Ừ': 'u', 'Ứ': 'u', 'Ự': 'u', 'Ử': 'u', 'Ữ': 'u',
	'ỳ': 'y', 'ý': 'y', 'ỵ': 'y', 'ỷ': 'y', 'ỹ': 'y',
	'Ỳ': 'y', 'Ý': 'y', 'Ỵ': 'y', 'Ỷ': 'y', 'Ỹ': 'y',
}

// FoldVietnamese lowers and folds all Vietnamese diacritics AND explicitly maps
// đ/Đ -> d (which SQLite unicode61 remove_diacritics 2 alone fails to fold).
// Handles both precomposed (NFC) and decomposed (NFD combining marks) input.
func FoldVietnamese(s string) string {
	if s == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if unicode.Is(unicode.Mn, r) {
			// Drop NFD combining accent marks.
			continue
		}
		if mapped, ok := vietRuneFold[r]; ok {
			b.WriteRune(mapped)
			continue
		}
		b.WriteRune(unicode.ToLower(r))
	}
	return b.String()
}

// buildFTSMatchExpr turns arbitrary user text into a safe, injection-proof
// FTS5 MATCH expression operating on folded Vietnamese tokens (prefix-matched).
func buildFTSMatchExpr(raw string) string {
	folded := FoldVietnamese(raw)
	var tokens []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() > 0 {
			tokens = append(tokens, cur.String())
			cur.Reset()
		}
	}
	for _, r := range folded {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' {
			cur.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()
	if len(tokens) == 0 {
		return ""
	}
	parts := make([]string, 0, len(tokens))
	for _, tok := range tokens {
		parts = append(parts, fmt.Sprintf(`"%s"*`, tok))
	}
	return strings.Join(parts, " AND ")
}

func buildSummaryFolded(ev StoredEvent) string {
	parts := []string{
		ev.DeviceName,
		ev.DeviceID,
		ev.EventType,
		ev.SubType,
		ev.Plate,
		NormalizePlate(ev.Plate),
		ev.Direction,
		ev.Summary,
	}
	return strings.TrimSpace(FoldVietnamese(strings.Join(parts, " ")))
}

// InsertEvent upserts one security event and updates events_fts via SQLite triggers.
func (s *Store) InsertEvent(ctx context.Context, ev StoredEvent) error {
	if s == nil || s.db == nil {
		return nil
	}
	if strings.TrimSpace(ev.ID) == "" {
		return fmt.Errorf("eventstore: event id is required")
	}
	if ev.TSUnix <= 0 {
		if parsed, err := time.Parse(time.RFC3339, ev.TSISO); err == nil {
			ev.TSUnix = parsed.Unix()
		} else {
			now := time.Now().UTC()
			ev.TSUnix = now.Unix()
			if ev.TSISO == "" {
				ev.TSISO = now.Format(time.RFC3339)
			}
		}
	}
	if ev.TSISO == "" {
		ev.TSISO = time.Unix(ev.TSUnix, 0).UTC().Format(time.RFC3339)
	}
	if ev.State == "" {
		ev.State = "pulse"
	}
	metaJSON := "{}"
	if len(ev.Metadata) > 0 {
		if b, err := json.Marshal(ev.Metadata); err == nil {
			metaJSON = string(b)
		}
	}
	folded := buildSummaryFolded(ev)
	hasSnap := 0
	if ev.HasSnapshot {
		hasSnap = 1
	}

	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO security_events (
			id, box_id, device_id, device_name, vendor, host, channel,
			event_type, sub_type, state, source, summary, summary_folded,
			plate, track_id, confidence, direction, feedback, feedback_by,
			has_snapshot, snapshot_path, metadata_json, ts_unix, ts_iso
		) VALUES (
			?, ?, ?, ?, ?, ?, ?,
			?, ?, ?, ?, ?, ?,
			?, ?, ?, ?, ?, ?,
			?, ?, ?, ?, ?
		)
		ON CONFLICT(id) DO UPDATE SET
			summary        = excluded.summary,
			summary_folded = excluded.summary_folded,
			has_snapshot   = MAX(security_events.has_snapshot, excluded.has_snapshot),
			snapshot_path  = CASE WHEN excluded.snapshot_path <> '' THEN excluded.snapshot_path ELSE security_events.snapshot_path END,
			metadata_json  = excluded.metadata_json
	`,
		ev.ID, ev.BoxID, ev.DeviceID, ev.DeviceName, ev.Vendor, ev.Host, ev.Channel,
		ev.EventType, ev.SubType, ev.State, ev.Source, ev.Summary, folded,
		ev.Plate, ev.TrackID, ev.Confidence, ev.Direction, ev.Feedback, ev.FeedbackBy,
		hasSnap, ev.SnapshotPath, metaJSON, ev.TSUnix, ev.TSISO,
	)
	return err
}

// ValidEventFeedback reports whether fb is an accepted operator/Telegram feedback label.
func ValidEventFeedback(fb string) bool {
	switch fb {
	case "", "confirmed", "false_positive", "known_person", "guest":
		return true
	default:
		return false
	}
}

// UpdateEventFeedback sets operator/Telegram verification feedback on an event.
func (s *Store) UpdateEventFeedback(ctx context.Context, eventID, feedback, actor string) (StoredEvent, error) {
	if !ValidEventFeedback(feedback) {
		return StoredEvent{}, fmt.Errorf("eventstore: invalid feedback %q", feedback)
	}
	s.writeMu.Lock()
	res, err := s.db.ExecContext(ctx,
		`UPDATE security_events SET feedback = ?, feedback_by = ? WHERE id = ?`,
		feedback, strings.TrimSpace(actor), strings.TrimSpace(eventID),
	)
	s.writeMu.Unlock()
	if err != nil {
		return StoredEvent{}, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return StoredEvent{}, sql.ErrNoRows
	}
	return s.GetEvent(ctx, eventID)
}

// GetEvent fetches a single event by ID.
func (s *Store) GetEvent(ctx context.Context, eventID string) (StoredEvent, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT id, box_id, device_id, device_name, vendor, host, channel,
		       event_type, sub_type, state, source, summary,
		       plate, track_id, confidence, direction, feedback, feedback_by,
		       has_snapshot, snapshot_path, metadata_json, ts_unix, ts_iso
		FROM security_events WHERE id = ?`, strings.TrimSpace(eventID))
	return scanStoredEvent(row)
}

// SearchEvents runs full-text Vietnamese search (with đ/Đ -> d/D folding) combined with structured filters.
func (s *Store) SearchEvents(ctx context.Context, q SearchQuery) (SearchResult, error) {
	if s == nil || s.db == nil {
		return SearchResult{Items: []StoredEvent{}}, nil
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

	var joins string
	var where []string
	var args []any

	if matchExpr := buildFTSMatchExpr(q.Query); matchExpr != "" {
		joins = " JOIN events_fts f ON f.rowid = e.rowid "
		where = append(where, "events_fts MATCH ?")
		args = append(args, matchExpr)
	}
	if dev := strings.TrimSpace(q.DeviceID); dev != "" {
		where = append(where, "e.device_id = ?")
		args = append(args, dev)
	}
	if et := strings.TrimSpace(q.EventType); et != "" {
		where = append(where, "e.event_type = ?")
		args = append(args, et)
	}
	if pl := NormalizePlate(q.Plate); pl != "" {
		where = append(where, "(UPPER(REPLACE(REPLACE(REPLACE(e.plate, '-', ''), '.', ''), ' ', '')) LIKE ?)")
		args = append(args, "%"+pl+"%")
	}
	if fb := strings.TrimSpace(q.Feedback); fb != "" {
		where = append(where, "e.feedback = ?")
		args = append(args, fb)
	}
	if q.FromUnix > 0 {
		where = append(where, "e.ts_unix >= ?")
		args = append(args, q.FromUnix)
	}
	if q.ToUnix > 0 {
		where = append(where, "e.ts_unix <= ?")
		args = append(args, q.ToUnix)
	}

	whereClause := ""
	if len(where) > 0 {
		whereClause = " WHERE " + strings.Join(where, " AND ")
	}

	var total int
	countSQL := "SELECT COUNT(*) FROM security_events e" + joins + whereClause
	if err := s.db.QueryRowContext(ctx, countSQL, args...).Scan(&total); err != nil {
		return SearchResult{}, fmt.Errorf("eventstore: count search: %w", err)
	}

	querySQL := `
		SELECT e.id, e.box_id, e.device_id, e.device_name, e.vendor, e.host, e.channel,
		       e.event_type, e.sub_type, e.state, e.source, e.summary,
		       e.plate, e.track_id, e.confidence, e.direction, e.feedback, e.feedback_by,
		       e.has_snapshot, e.snapshot_path, e.metadata_json, e.ts_unix, e.ts_iso
		FROM security_events e` + joins + whereClause + `
		ORDER BY e.ts_unix DESC, e.rowid DESC
		LIMIT ? OFFSET ?`
	queryArgs := append(append([]any{}, args...), limit, offset)
	rows, err := s.db.QueryContext(ctx, querySQL, queryArgs...)
	if err != nil {
		return SearchResult{}, fmt.Errorf("eventstore: query search: %w", err)
	}
	defer rows.Close()

	items := make([]StoredEvent, 0)
	for rows.Next() {
		ev, err := scanStoredEvent(rows)
		if err != nil {
			return SearchResult{}, err
		}
		items = append(items, ev)
	}
	if err := rows.Err(); err != nil {
		return SearchResult{}, err
	}
	return SearchResult{Total: total, Items: items}, nil
}

// EventsSinceID returns events inserted strictly after lastEventID (oldest first) for SSE cursor replay.
func (s *Store) EventsSinceID(ctx context.Context, lastEventID string, limit int) ([]StoredEvent, error) {
	if s == nil || s.db == nil || strings.TrimSpace(lastEventID) == "" {
		return nil, nil
	}
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	var anchorRowID int64
	if err := s.db.QueryRowContext(ctx, `SELECT rowid FROM security_events WHERE id = ?`, strings.TrimSpace(lastEventID)).Scan(&anchorRowID); err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, box_id, device_id, device_name, vendor, host, channel,
		       event_type, sub_type, state, source, summary,
		       plate, track_id, confidence, direction, feedback, feedback_by,
		       has_snapshot, snapshot_path, metadata_json, ts_unix, ts_iso
		FROM security_events
		WHERE rowid > ?
		ORDER BY rowid ASC
		LIMIT ?`, anchorRowID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]StoredEvent, 0)
	for rows.Next() {
		ev, err := scanStoredEvent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, ev)
	}
	return out, rows.Err()
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanStoredEvent(sc rowScanner) (StoredEvent, error) {
	var ev StoredEvent
	var hasSnap int
	var metaJSON string
	err := sc.Scan(
		&ev.ID, &ev.BoxID, &ev.DeviceID, &ev.DeviceName, &ev.Vendor, &ev.Host, &ev.Channel,
		&ev.EventType, &ev.SubType, &ev.State, &ev.Source, &ev.Summary,
		&ev.Plate, &ev.TrackID, &ev.Confidence, &ev.Direction, &ev.Feedback, &ev.FeedbackBy,
		&hasSnap, &ev.SnapshotPath, &metaJSON, &ev.TSUnix, &ev.TSISO,
	)
	if err != nil {
		return StoredEvent{}, err
	}
	ev.HasSnapshot = hasSnap != 0
	if metaJSON != "" && metaJSON != "{}" {
		_ = json.Unmarshal([]byte(metaJSON), &ev.Metadata)
	}
	return ev, nil
}
