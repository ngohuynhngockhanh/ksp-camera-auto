package eventstore

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode"
)

// BarrierPlate uses canonical snake_case JSON shared 1:1 with inut-ai-edge barrier.py (#23 Fix #4).
type BarrierPlate struct {
	PlateNorm string `json:"plate_norm"`
	PlateRaw  string `json:"plate_raw"`
	ListType  string `json:"list_type"` // "whitelist" | "blacklist" | "vip"
	OwnerName string `json:"owner_name,omitempty"`
	Note      string `json:"note,omitempty"`
	ExpiresAt int64  `json:"expires_at"`
	CreatedAt int64  `json:"created_at,omitempty"`
	UpdatedAt int64  `json:"updated_at"`
}

// NormalizePlate strips separators/whitespace and uppercases alphanumeric characters
// (e.g. "30A-123.45" -> "30A12345").
func NormalizePlate(raw string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(strings.TrimSpace(raw)) {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else if !unicode.IsSpace(r) && r != '-' && r != '.' && r != '_' {
			continue
		}
	}
	return b.String()
}

// ValidBarrierListType reports whether listType is whitelist, blacklist, or vip.
func ValidBarrierListType(listType string) bool {
	switch strings.ToLower(strings.TrimSpace(listType)) {
	case "whitelist", "blacklist", "vip":
		return true
	default:
		return false
	}
}

func (s *Store) UpsertPlate(ctx context.Context, p BarrierPlate) (BarrierPlate, error) {
	if p.PlateRaw == "" {
		p.PlateRaw = p.PlateNorm
	}
	p.PlateNorm = NormalizePlate(p.PlateRaw)
	if p.PlateNorm == "" {
		return BarrierPlate{}, fmt.Errorf("eventstore: invalid empty plate")
	}
	p.ListType = strings.ToLower(strings.TrimSpace(p.ListType))
	if !ValidBarrierListType(p.ListType) {
		return BarrierPlate{}, fmt.Errorf("eventstore: invalid list_type %q (must be whitelist, blacklist, or vip)", p.ListType)
	}
	now := time.Now().UTC().Unix()
	if p.CreatedAt <= 0 {
		p.CreatedAt = now
	}
	p.UpdatedAt = now

	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO barrier_plates (plate_norm, plate_raw, list_type, owner_name, note, expires_at, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(plate_norm) DO UPDATE SET
			plate_raw  = excluded.plate_raw,
			list_type  = excluded.list_type,
			owner_name = excluded.owner_name,
			note       = excluded.note,
			expires_at = excluded.expires_at,
			updated_at = excluded.updated_at`,
		p.PlateNorm, p.PlateRaw, p.ListType, p.OwnerName, p.Note, p.ExpiresAt, p.CreatedAt, p.UpdatedAt,
	)
	return p, err
}

func (s *Store) ListPlates(ctx context.Context, listType string) ([]BarrierPlate, error) {
	lt := strings.ToLower(strings.TrimSpace(listType))
	var (
		rows interface {
			Next() bool
			Scan(dest ...any) error
			Close() error
			Err() error
		}
		err error
	)
	if lt != "" {
		rows, err = s.db.QueryContext(ctx, `
			SELECT plate_norm, plate_raw, list_type, owner_name, note, expires_at, created_at, updated_at
			FROM barrier_plates WHERE list_type = ? ORDER BY updated_at DESC`, lt)
	} else {
		rows, err = s.db.QueryContext(ctx, `
			SELECT plate_norm, plate_raw, list_type, owner_name, note, expires_at, created_at, updated_at
			FROM barrier_plates ORDER BY updated_at DESC`)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]BarrierPlate, 0)
	for rows.Next() {
		var p BarrierPlate
		if err := rows.Scan(&p.PlateNorm, &p.PlateRaw, &p.ListType, &p.OwnerName, &p.Note, &p.ExpiresAt, &p.CreatedAt, &p.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) GetPlate(ctx context.Context, plate string) (BarrierPlate, error) {
	norm := NormalizePlate(plate)
	var p BarrierPlate
	err := s.db.QueryRowContext(ctx, `
		SELECT plate_norm, plate_raw, list_type, owner_name, note, expires_at, created_at, updated_at
		FROM barrier_plates WHERE plate_norm = ?`, norm).
		Scan(&p.PlateNorm, &p.PlateRaw, &p.ListType, &p.OwnerName, &p.Note, &p.ExpiresAt, &p.CreatedAt, &p.UpdatedAt)
	return p, err
}

func (s *Store) DeletePlate(ctx context.Context, plate string) error {
	norm := NormalizePlate(plate)
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := s.db.ExecContext(ctx, `DELETE FROM barrier_plates WHERE plate_norm = ?`, norm)
	return err
}
