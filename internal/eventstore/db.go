// Package eventstore provides pure-Go (CGO_ENABLED=0, modernc.org/sqlite) WAL
// persistence for kspcam security events (with Vietnamese FTS5 đ/Đ -> d/D
// folding), admin audit logs, E-Map floorplans/pins, LPR barrier plates, and
// 16x9 hourly spatial heatmaps.
package eventstore

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

// Options tunes retention and row ceilings for ARM edge storage safety.
type Options struct {
	RetentionDays int
	MaxEvents     int
	MaxAuditRows  int
}

// Store wraps the SQLite WAL database connection and write serialization lock.
type Store struct {
	db      *sql.DB
	dbPath  string
	opts    Options
	writeMu sync.Mutex
}

const schemaSQL = `
CREATE TABLE IF NOT EXISTS security_events (
  id             TEXT PRIMARY KEY,
  box_id         TEXT NOT NULL DEFAULT '',
  device_id      TEXT NOT NULL,
  device_name    TEXT NOT NULL DEFAULT '',
  vendor         TEXT NOT NULL DEFAULT '',
  host           TEXT NOT NULL DEFAULT '',
  channel        INTEGER NOT NULL DEFAULT 0,
  event_type     TEXT NOT NULL,
  sub_type       TEXT NOT NULL DEFAULT '',
  state          TEXT NOT NULL DEFAULT 'pulse',
  source         TEXT NOT NULL DEFAULT '',
  summary        TEXT NOT NULL DEFAULT '',
  summary_folded TEXT NOT NULL DEFAULT '',
  plate          TEXT NOT NULL DEFAULT '',
  track_id       TEXT NOT NULL DEFAULT '',
  confidence     REAL NOT NULL DEFAULT 0,
  direction      TEXT NOT NULL DEFAULT '',
  feedback       TEXT NOT NULL DEFAULT '',
  feedback_by    TEXT NOT NULL DEFAULT '',
  has_snapshot   INTEGER NOT NULL DEFAULT 0,
  snapshot_path  TEXT NOT NULL DEFAULT '',
  metadata_json  TEXT NOT NULL DEFAULT '{}',
  ts_unix        INTEGER NOT NULL,
  ts_iso         TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_events_ts       ON security_events(ts_unix DESC);
CREATE INDEX IF NOT EXISTS idx_events_dev_ts   ON security_events(device_id, ts_unix DESC);
CREATE INDEX IF NOT EXISTS idx_events_type_ts  ON security_events(event_type, ts_unix DESC);
CREATE INDEX IF NOT EXISTS idx_events_plate_ts ON security_events(plate, ts_unix DESC) WHERE plate <> '';

CREATE VIRTUAL TABLE IF NOT EXISTS events_fts USING fts5(
  device_name,
  event_type,
  plate,
  summary,
  summary_folded,
  content='security_events',
  content_rowid='rowid',
  tokenize='unicode61 remove_diacritics 2'
);
CREATE TRIGGER IF NOT EXISTS events_ai AFTER INSERT ON security_events BEGIN
  INSERT INTO events_fts(rowid, device_name, event_type, plate, summary, summary_folded)
  VALUES (new.rowid, new.device_name, new.event_type, new.plate, new.summary, new.summary_folded);
END;
CREATE TRIGGER IF NOT EXISTS events_ad AFTER DELETE ON security_events BEGIN
  INSERT INTO events_fts(events_fts, rowid, device_name, event_type, plate, summary, summary_folded)
  VALUES ('delete', old.rowid, old.device_name, old.event_type, old.plate, old.summary, old.summary_folded);
END;
CREATE TRIGGER IF NOT EXISTS events_au AFTER UPDATE ON security_events BEGIN
  INSERT INTO events_fts(events_fts, rowid, device_name, event_type, plate, summary, summary_folded)
  VALUES ('delete', old.rowid, old.device_name, old.event_type, old.plate, old.summary, old.summary_folded);
  INSERT INTO events_fts(rowid, device_name, event_type, plate, summary, summary_folded)
  VALUES (new.rowid, new.device_name, new.event_type, new.plate, new.summary, new.summary_folded);
END;

CREATE TABLE IF NOT EXISTS audit_logs (
  id          INTEGER PRIMARY KEY AUTOINCREMENT,
  ts_unix     INTEGER NOT NULL,
  ts_iso      TEXT NOT NULL,
  actor       TEXT NOT NULL,
  role        TEXT NOT NULL DEFAULT '',
  client_ip   TEXT NOT NULL DEFAULT '',
  action      TEXT NOT NULL,
  target      TEXT NOT NULL DEFAULT '',
  ok          INTEGER NOT NULL DEFAULT 1,
  detail      TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_audit_ts ON audit_logs(ts_unix DESC);

CREATE TABLE IF NOT EXISTS emap_floors (
  id          TEXT PRIMARY KEY,
  name        TEXT NOT NULL,
  image_path  TEXT NOT NULL,
  width       INTEGER NOT NULL DEFAULT 1920,
  height      INTEGER NOT NULL DEFAULT 1080,
  sort_order  INTEGER NOT NULL DEFAULT 0,
  created_at  INTEGER NOT NULL,
  updated_at  INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS emap_pins (
  id          TEXT PRIMARY KEY,
  floor_id    TEXT NOT NULL REFERENCES emap_floors(id) ON DELETE CASCADE,
  device_id   TEXT NOT NULL,
  channel     INTEGER NOT NULL DEFAULT 0,
  label       TEXT NOT NULL DEFAULT '',
  x_norm      REAL NOT NULL,
  y_norm      REAL NOT NULL,
  angle_deg   REAL NOT NULL DEFAULT 0,
  fov_deg     REAL NOT NULL DEFAULT 75,
  range_norm  REAL NOT NULL DEFAULT 0.16,
  zone_name   TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_emap_pins_floor ON emap_pins(floor_id);

CREATE TABLE IF NOT EXISTS barrier_plates (
  plate_norm  TEXT PRIMARY KEY,
  plate_raw   TEXT NOT NULL,
  list_type   TEXT NOT NULL CHECK (list_type IN ('whitelist','blacklist','vip')),
  owner_name  TEXT NOT NULL DEFAULT '',
  note        TEXT NOT NULL DEFAULT '',
  expires_at  INTEGER NOT NULL DEFAULT 0,
  created_at  INTEGER NOT NULL,
  updated_at  INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS heatmap_hourly (
  device_id   TEXT NOT NULL,
  channel     INTEGER NOT NULL DEFAULT 0,
  hour_bucket INTEGER NOT NULL,
  grid_json   TEXT NOT NULL,
  PRIMARY KEY (device_id, channel, hour_bucket)
);
`

// Open initializes (or creates) the SQLite WAL database at dbPath and runs idempotent migrations.
func Open(dbPath string, opts Options) (*Store, error) {
	p := strings.TrimSpace(dbPath)
	if p == "" {
		return nil, fmt.Errorf("eventstore: empty dbPath")
	}
	if p != ":memory:" && !strings.HasPrefix(p, "file:") {
		dir := filepath.Dir(p)
		if dir != "" && dir != "." {
			if err := os.MkdirAll(dir, 0o750); err != nil {
				return nil, fmt.Errorf("eventstore: mkdir %s: %w", dir, err)
			}
		}
	}

	if opts.RetentionDays <= 0 {
		opts.RetentionDays = 30
	}
	if opts.MaxEvents <= 0 {
		opts.MaxEvents = 50000
	}
	if opts.MaxAuditRows <= 0 {
		opts.MaxAuditRows = 20000
	}

	// Build DSN with per-connection _pragma parameters so every pooled SQLite
	// connection enforces foreign_keys=ON, busy_timeout, synchronous, and WAL.
	dsn := p
	if p != ":memory:" {
		sep := "?"
		if strings.Contains(dsn, "?") {
			sep = "&"
		}
		dsn = dsn + sep + "_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=journal_size_limit(16777216)"
	}

	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("eventstore: open sqlite: %w", err)
	}
	// Single-writer friendly pool with concurrent WAL readers.
	// An in-memory SQLite DB must keep a single connection so all queries share the same schema.
	if p == ":memory:" {
		db.SetMaxOpenConns(1)
		db.SetMaxIdleConns(1)
	} else {
		db.SetMaxOpenConns(4)
		db.SetMaxIdleConns(2)
	}

	pragmas := []string{
		"PRAGMA foreign_keys=ON;",
		"PRAGMA busy_timeout=5000;",
		"PRAGMA synchronous=NORMAL;",
	}
	if p != ":memory:" {
		pragmas = append(pragmas,
			"PRAGMA journal_mode=WAL;",
			"PRAGMA journal_size_limit=16777216;",
		)
	}
	for _, pr := range pragmas {
		if _, err := db.Exec(pr); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("eventstore: pragma %q: %w", pr, err)
		}
	}

	if _, err := db.Exec(schemaSQL); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("eventstore: migrate schema: %w", err)
	}

	return &Store{
		db:     db,
		dbPath: p,
		opts:   opts,
	}, nil
}

// Close closes the underlying SQLite connection cleanly.
func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

// DB exposes the underlying *sql.DB for advanced read-only reports/diagnostics.
func (s *Store) DB() *sql.DB {
	if s == nil {
		return nil
	}
	return s.db
}

// Path returns the configured database path.
func (s *Store) Path() string {
	if s == nil {
		return ""
	}
	return s.dbPath
}

// Prune enforces time-based and row-count retention ceilings across security_events,
// audit_logs, and heatmap_hourly to protect flash/SD storage on constrained ARM boxes.
func (s *Store) Prune(ctx context.Context) error {
	if s == nil || s.db == nil {
		return nil
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	cutoff := time.Now().AddDate(0, 0, -s.opts.RetentionDays).Unix()
	if _, err := s.db.ExecContext(ctx, `DELETE FROM security_events WHERE ts_unix < ?`, cutoff); err != nil {
		return fmt.Errorf("prune old events: %w", err)
	}
	if _, err := s.db.ExecContext(ctx, `
		DELETE FROM security_events WHERE rowid IN (
			SELECT rowid FROM security_events ORDER BY ts_unix DESC LIMIT -1 OFFSET ?
		)`, s.opts.MaxEvents); err != nil {
		return fmt.Errorf("prune max events: %w", err)
	}
	if _, err := s.db.ExecContext(ctx, `
		DELETE FROM audit_logs WHERE id IN (
			SELECT id FROM audit_logs ORDER BY ts_unix DESC, id DESC LIMIT -1 OFFSET ?
		)`, s.opts.MaxAuditRows); err != nil {
		return fmt.Errorf("prune audit logs: %w", err)
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM heatmap_hourly WHERE hour_bucket < ?`, cutoff); err != nil {
		return fmt.Errorf("prune heatmaps: %w", err)
	}
	return nil
}
