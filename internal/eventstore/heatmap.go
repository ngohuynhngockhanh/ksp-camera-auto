package eventstore

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

const HeatmapCells = 16 * 9 // 144 cells (16 columns x 9 rows)

// UpsertHeatmapBucket stores or sums a 144-cell (16x9) spatial activity grid for one hourly bucket.
func (s *Store) UpsertHeatmapBucket(ctx context.Context, deviceID string, channel int, hourBucket int64, grid []int, accumulate bool) error {
	if s == nil || s.db == nil {
		return nil
	}
	dev := strings.TrimSpace(deviceID)
	if dev == "" {
		return fmt.Errorf("eventstore: device_id required for heatmap")
	}
	if len(grid) != HeatmapCells {
		return fmt.Errorf("eventstore: heatmap grid must have %d cells, got %d", HeatmapCells, len(grid))
	}
	// Truncate timestamp to hourly boundary.
	hourBucket = hourBucket - (hourBucket % 3600)

	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	out := make([]int, HeatmapCells)
	copy(out, grid)

	if accumulate {
		var existingJSON string
		if err := s.db.QueryRowContext(ctx,
			`SELECT grid_json FROM heatmap_hourly WHERE device_id = ? AND channel = ? AND hour_bucket = ?`,
			dev, channel, hourBucket,
		).Scan(&existingJSON); err == nil {
			var prev []int
			if json.Unmarshal([]byte(existingJSON), &prev) == nil && len(prev) == HeatmapCells {
				for i := 0; i < HeatmapCells; i++ {
					out[i] += prev[i]
				}
			}
		}
	}

	b, err := json.Marshal(out)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `
		INSERT INTO heatmap_hourly (device_id, channel, hour_bucket, grid_json)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(device_id, channel, hour_bucket) DO UPDATE SET grid_json = excluded.grid_json`,
		dev, channel, hourBucket, string(b),
	)
	return err
}

// QueryHeatmap16x9 aggregates all 16x9 heatmap buckets matching optional device/channel within [fromUnix, toUnix].
func (s *Store) QueryHeatmap16x9(ctx context.Context, deviceID string, channel int, fromUnix, toUnix int64) ([]int, error) {
	agg := make([]int, HeatmapCells)
	if s == nil || s.db == nil {
		return agg, nil
	}
	var where []string
	var args []any
	if dev := strings.TrimSpace(deviceID); dev != "" {
		where = append(where, "device_id = ?")
		args = append(args, dev)
		if channel >= 0 {
			where = append(where, "channel = ?")
			args = append(args, channel)
		}
	}
	if fromUnix > 0 {
		where = append(where, "hour_bucket >= ?")
		args = append(args, fromUnix-(fromUnix%3600))
	}
	if toUnix > 0 {
		where = append(where, "hour_bucket <= ?")
		args = append(args, toUnix)
	}
	whereClause := ""
	if len(where) > 0 {
		whereClause = " WHERE " + strings.Join(where, " AND ")
	}
	rows, err := s.db.QueryContext(ctx, `SELECT grid_json FROM heatmap_hourly`+whereClause, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var cells []int
		if json.Unmarshal([]byte(raw), &cells) == nil && len(cells) == HeatmapCells {
			for i := 0; i < HeatmapCells; i++ {
				agg[i] += cells[i]
			}
		}
	}
	return agg, rows.Err()
}
