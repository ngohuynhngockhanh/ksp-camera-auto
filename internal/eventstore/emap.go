package eventstore

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// EmapFloor represents one uploaded floorplan image.
type EmapFloor struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	ImagePath string `json:"image_path"`
	Width     int    `json:"width"`
	Height    int    `json:"height"`
	SortOrder int    `json:"sort_order"`
	CreatedAt int64  `json:"created_at"`
	UpdatedAt int64  `json:"updated_at"`
}

// EmapPin places a camera/channel with FOV cone metadata on an EmapFloor.
type EmapPin struct {
	ID        string  `json:"id"`
	FloorID   string  `json:"floor_id"`
	DeviceID  string  `json:"device_id"`
	Channel   int     `json:"channel"`
	Label     string  `json:"label,omitempty"`
	XNorm     float64 `json:"x_norm"`
	YNorm     float64 `json:"y_norm"`
	AngleDeg  float64 `json:"angle_deg"`
	FOVDeg    float64 `json:"fov_deg"`
	RangeNorm float64 `json:"range_norm"`
	ZoneName  string  `json:"zone_name,omitempty"`
}

// JourneyQuery controls cross-camera E-Map path replay queries.
type JourneyQuery struct {
	Plate         string
	TrackID       string
	EventType     string
	FromUnix      int64
	ToUnix        int64
	MaxGapMinutes int
	Limit         int
}

// JourneyStop is one ordered waypoint along an E-Map path replay (#1 -> #2 -> #3).
type JourneyStop struct {
	Seq         int     `json:"seq"`
	EventID     string  `json:"event_id"`
	TSUnix      int64   `json:"ts_unix"`
	TSISO       string  `json:"ts_iso"`
	FloorID     string  `json:"floor_id"`
	PinID       string  `json:"pin_id"`
	DeviceID    string  `json:"device_id"`
	Channel     int     `json:"channel"`
	Label       string  `json:"label"`
	XNorm       float64 `json:"x_norm"`
	YNorm       float64 `json:"y_norm"`
	EventType   string  `json:"event_type"`
	Plate       string  `json:"plate,omitempty"`
	TrackID     string  `json:"track_id,omitempty"`
	Summary     string  `json:"summary,omitempty"`
	SnapshotURL string  `json:"snapshot_url,omitempty"`
}

func (s *Store) UpsertFloor(ctx context.Context, f EmapFloor) (EmapFloor, error) {
	if strings.TrimSpace(f.ID) == "" || strings.TrimSpace(f.Name) == "" {
		return EmapFloor{}, fmt.Errorf("eventstore: floor id and name are required")
	}
	now := time.Now().UTC().Unix()
	if f.CreatedAt <= 0 {
		f.CreatedAt = now
	}
	f.UpdatedAt = now
	if f.Width <= 0 {
		f.Width = 1920
	}
	if f.Height <= 0 {
		f.Height = 1080
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO emap_floors (id, name, image_path, width, height, sort_order, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			name       = excluded.name,
			image_path = CASE WHEN excluded.image_path <> '' THEN excluded.image_path ELSE emap_floors.image_path END,
			width      = excluded.width,
			height     = excluded.height,
			sort_order = excluded.sort_order,
			updated_at = excluded.updated_at`,
		f.ID, f.Name, f.ImagePath, f.Width, f.Height, f.SortOrder, f.CreatedAt, f.UpdatedAt,
	)
	return f, err
}

func (s *Store) ListFloors(ctx context.Context) ([]EmapFloor, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, name, image_path, width, height, sort_order, created_at, updated_at
		FROM emap_floors ORDER BY sort_order ASC, created_at ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]EmapFloor, 0)
	for rows.Next() {
		var f EmapFloor
		if err := rows.Scan(&f.ID, &f.Name, &f.ImagePath, &f.Width, &f.Height, &f.SortOrder, &f.CreatedAt, &f.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func (s *Store) GetFloor(ctx context.Context, id string) (EmapFloor, error) {
	var f EmapFloor
	err := s.db.QueryRowContext(ctx, `
		SELECT id, name, image_path, width, height, sort_order, created_at, updated_at
		FROM emap_floors WHERE id = ?`, strings.TrimSpace(id)).
		Scan(&f.ID, &f.Name, &f.ImagePath, &f.Width, &f.Height, &f.SortOrder, &f.CreatedAt, &f.UpdatedAt)
	return f, err
}

func (s *Store) DeleteFloor(ctx context.Context, id string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := s.db.ExecContext(ctx, `DELETE FROM emap_floors WHERE id = ?`, strings.TrimSpace(id))
	return err
}

func (s *Store) UpsertPin(ctx context.Context, p EmapPin) (EmapPin, error) {
	if strings.TrimSpace(p.ID) == "" || strings.TrimSpace(p.FloorID) == "" || strings.TrimSpace(p.DeviceID) == "" {
		return EmapPin{}, fmt.Errorf("eventstore: pin id, floor_id, and device_id are required")
	}
	if p.FOVDeg <= 0 {
		p.FOVDeg = 75
	}
	if p.RangeNorm <= 0 {
		p.RangeNorm = 0.16
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO emap_pins (id, floor_id, device_id, channel, label, x_norm, y_norm, angle_deg, fov_deg, range_norm, zone_name)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			floor_id   = excluded.floor_id,
			device_id  = excluded.device_id,
			channel    = excluded.channel,
			label      = excluded.label,
			x_norm     = excluded.x_norm,
			y_norm     = excluded.y_norm,
			angle_deg  = excluded.angle_deg,
			fov_deg    = excluded.fov_deg,
			range_norm = excluded.range_norm,
			zone_name  = excluded.zone_name`,
		p.ID, p.FloorID, p.DeviceID, p.Channel, p.Label, p.XNorm, p.YNorm, p.AngleDeg, p.FOVDeg, p.RangeNorm, p.ZoneName,
	)
	return p, err
}

func (s *Store) ListPins(ctx context.Context, floorID string) ([]EmapPin, error) {
	var (
		rows interface {
			Next() bool
			Scan(dest ...any) error
			Close() error
			Err() error
		}
		err error
	)
	if fid := strings.TrimSpace(floorID); fid != "" {
		rows, err = s.db.QueryContext(ctx, `
			SELECT id, floor_id, device_id, channel, label, x_norm, y_norm, angle_deg, fov_deg, range_norm, zone_name
			FROM emap_pins WHERE floor_id = ? ORDER BY id ASC`, fid)
	} else {
		rows, err = s.db.QueryContext(ctx, `
			SELECT id, floor_id, device_id, channel, label, x_norm, y_norm, angle_deg, fov_deg, range_norm, zone_name
			FROM emap_pins ORDER BY floor_id ASC, id ASC`)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]EmapPin, 0)
	for rows.Next() {
		var p EmapPin
		if err := rows.Scan(&p.ID, &p.FloorID, &p.DeviceID, &p.Channel, &p.Label, &p.XNorm, &p.YNorm, &p.AngleDeg, &p.FOVDeg, &p.RangeNorm, &p.ZoneName); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) DeletePin(ctx context.Context, id string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := s.db.ExecContext(ctx, `DELETE FROM emap_pins WHERE id = ?`, strings.TrimSpace(id))
	return err
}

// QueryJourney chains events across E-Map pinned cameras in chronological order (#1 -> #2 -> #3).
func (s *Store) QueryJourney(ctx context.Context, q JourneyQuery) ([]JourneyStop, error) {
	limit := q.Limit
	if limit <= 0 || limit > 600 {
		limit = 200
	}
	var where []string
	var args []any
	if pl := NormalizePlate(q.Plate); pl != "" {
		where = append(where, "UPPER(REPLACE(REPLACE(REPLACE(e.plate, '-', ''), '.', ''), ' ', '')) = ?")
		args = append(args, pl)
	}
	if tid := strings.TrimSpace(q.TrackID); tid != "" {
		where = append(where, "e.track_id = ?")
		args = append(args, tid)
	}
	if et := strings.TrimSpace(q.EventType); et != "" {
		where = append(where, "e.event_type = ?")
		args = append(args, et)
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
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, `
		SELECT e.id, e.ts_unix, e.ts_iso, p.floor_id, p.id, e.device_id, e.channel,
		       CASE WHEN p.label <> '' THEN p.label ELSE e.device_name END,
		       p.x_norm, p.y_norm, e.event_type, e.plate, e.track_id, e.summary, e.has_snapshot
		FROM security_events e
		JOIN emap_pins p ON p.device_id = e.device_id AND (p.channel = e.channel OR p.channel = 0)`+whereClause+`
		ORDER BY e.ts_unix ASC, e.rowid ASC
		LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	maxGapSec := int64(q.MaxGapMinutes) * 60
	var stops []JourneyStop
	var prevTS int64
	seq := 0
	for rows.Next() {
		var st JourneyStop
		var hasSnap int
		if err := rows.Scan(
			&st.EventID, &st.TSUnix, &st.TSISO, &st.FloorID, &st.PinID,
			&st.DeviceID, &st.Channel, &st.Label, &st.XNorm, &st.YNorm,
			&st.EventType, &st.Plate, &st.TrackID, &st.Summary, &hasSnap,
		); err != nil {
			return nil, err
		}
		if hasSnap != 0 {
			st.SnapshotURL = "/api/events/snapshot?id=" + st.EventID
		}
		if maxGapSec > 0 && prevTS > 0 && (st.TSUnix-prevTS) > maxGapSec {
			// Still include in ordered list; reset sequence group marker if needed later.
		}
		seq++
		st.Seq = seq
		prevTS = st.TSUnix
		stops = append(stops, st)
	}
	if stops == nil {
		stops = []JourneyStop{}
	}
	return stops, rows.Err()
}
