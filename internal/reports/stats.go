// Package reports computes 24-hour analytics summaries, 16x9 spatial heatmaps,
// CSV/HTML exports, and Vietnamese Daily Shift Reports backed by internal/eventstore.
package reports

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"html/template"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/eventstore"
)

// DefaultICT is Vietnam Standard Time (GMT+7) used for human-readable report labels.
var DefaultICT = time.FixedZone("ICT", 7*3600)

// SummaryQuery configures a 24h (or custom window) analytics aggregation.
type SummaryQuery struct {
	DeviceID string
	FromUnix int64
	ToUnix   int64
	Location *time.Location
}

// HourlyBucket holds aggregated event and tripwire traffic totals for one hour.
type HourlyBucket struct {
	HourUnix   int64          `json:"hour_unix"`
	Label      string         `json:"label"`
	Total      int            `json:"total"`
	ByType     map[string]int `json:"by_type,omitempty"`
	TrafficIn  int            `json:"traffic_in"`
	TrafficOut int            `json:"traffic_out"`
}

// AIAccuracy aggregates operator/Telegram verification feedback on AI alerts.
type AIAccuracy struct {
	Confirmed     int     `json:"confirmed"`
	FalsePositive int     `json:"false_positive"`
	KnownPerson   int     `json:"known_person"`
	Guest         int     `json:"guest"`
	Unreviewed    int     `json:"unreviewed"`
	RatedTotal    int     `json:"rated_total"`
	AccuracyPct   float64 `json:"accuracy_pct"`
}

// TrafficStats holds directional IN/OUT totals from tripwire_count events.
type TrafficStats struct {
	In    int `json:"in"`
	Out   int `json:"out"`
	Net   int `json:"net"`
	Total int `json:"total"`
}

// SummaryReport is the JSON/export DTO returned by /api/reports/summary.
type SummaryReport struct {
	FromUnix    int64          `json:"from_unix"`
	ToUnix      int64          `json:"to_unix"`
	FromISO     string         `json:"from_iso"`
	ToISO       string         `json:"to_iso"`
	DeviceID    string         `json:"device_id,omitempty"`
	TotalEvents int            `json:"total_events"`
	Hourly      []HourlyBucket `json:"hourly"`
	ByType      map[string]int `json:"by_type"`
	ByDevice    map[string]int `json:"by_device"`
	Accuracy    AIAccuracy     `json:"accuracy"`
	Traffic     TrafficStats   `json:"traffic"`
}

// HeatmapReport is the 16x9 (144-cell) spatial activity heatmap returned by /api/reports/heatmap.
type HeatmapReport struct {
	DeviceID   string    `json:"device_id,omitempty"`
	Channel    int       `json:"channel"`
	FromUnix   int64     `json:"from_unix"`
	ToUnix     int64     `json:"to_unix"`
	Cols       int       `json:"cols"`
	Rows       int       `json:"rows"`
	Cells      []int     `json:"cells"`
	Normalized []float64 `json:"normalized"`
	MaxValue   int       `json:"max_value"`
	TotalHits  int       `json:"total_hits"`
}

func round1(v float64) float64 {
	return math.Round(v*10) / 10
}

func normalizeSummaryRange(q SummaryQuery) (fromUnix, toUnix int64, loc *time.Location) {
	loc = q.Location
	if loc == nil {
		loc = DefaultICT
	}
	now := time.Now().UTC().Unix()
	toUnix = q.ToUnix
	if toUnix <= 0 {
		toUnix = now
	}
	fromUnix = q.FromUnix
	if fromUnix <= 0 || fromUnix >= toUnix {
		// Default 24-hour rolling window aligned cleanly.
		fromUnix = toUnix - 24*3600 + 1
	}
	// Cap maximum span to 31 days to prevent memory spikes on Edge ARM boxes.
	const maxSpan = 31 * 24 * 3600
	if toUnix-fromUnix > maxSpan {
		fromUnix = toUnix - maxSpan
	}
	return fromUnix, toUnix, loc
}

// ComputeSummary aggregates 24h (or custom-window) hourly event counts,
// AI accuracy metrics from feedback labels, and IN/OUT traffic from tripwire_count events.
func ComputeSummary(ctx context.Context, store *eventstore.Store, q SummaryQuery) (SummaryReport, error) {
	fromUnix, toUnix, loc := normalizeSummaryRange(q)
	devID := strings.TrimSpace(q.DeviceID)

	startHour := fromUnix - (fromUnix % 3600)
	endHour := toUnix - (toUnix % 3600)
	if endHour < startHour {
		endHour = startHour
	}
	numBuckets := int((endHour-startHour)/3600) + 1
	// Ensure default 24h query spans at most 24 buckets when aligned, cap at 168 hourly buckets.
	if q.FromUnix <= 0 && q.ToUnix <= 0 && numBuckets > 24 {
		startHour = endHour - 23*3600
		numBuckets = 24
	}
	if numBuckets > 168 {
		startHour = endHour - 167*3600
		numBuckets = 168
	}

	buckets := make([]HourlyBucket, numBuckets)
	bucketIdx := make(map[int64]int, numBuckets)
	for i := 0; i < numBuckets; i++ {
		h := startHour + int64(i)*3600
		buckets[i] = HourlyBucket{
			HourUnix: h,
			Label:    time.Unix(h, 0).In(loc).Format("15:04"),
			ByType:   make(map[string]int),
		}
		bucketIdx[h] = i
	}

	rep := SummaryReport{
		FromUnix: fromUnix,
		ToUnix:   toUnix,
		FromISO:  time.Unix(fromUnix, 0).UTC().Format(time.RFC3339),
		ToISO:    time.Unix(toUnix, 0).UTC().Format(time.RFC3339),
		DeviceID: devID,
		Hourly:   buckets,
		ByType:   make(map[string]int),
		ByDevice: make(map[string]int),
	}

	if store == nil || store.DB() == nil {
		return rep, nil
	}

	var where []string
	var args []any
	where = append(where, "ts_unix >= ?", "ts_unix <= ?")
	args = append(args, fromUnix, toUnix)
	if devID != "" {
		where = append(where, "device_id = ?")
		args = append(args, devID)
	}

	query := `SELECT device_id, event_type, direction, feedback, metadata_json, ts_unix
	          FROM security_events
	          WHERE ` + strings.Join(where, " AND ") + `
	          ORDER BY ts_unix ASC`

	rows, err := store.DB().QueryContext(ctx, query, args...)
	if err != nil {
		return rep, fmt.Errorf("reports: query summary: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var (
			dID, evType, dir, fb, metaJSON string
			tsUnix                         int64
		)
		if err := rows.Scan(&dID, &evType, &dir, &fb, &metaJSON, &tsUnix); err != nil {
			return rep, fmt.Errorf("reports: scan summary row: %w", err)
		}
		rep.TotalEvents++
		evTypeNorm := strings.ToLower(strings.TrimSpace(evType))
		if evTypeNorm == "" {
			evTypeNorm = "unknown"
		}
		rep.ByType[evTypeNorm]++
		if dID != "" {
			rep.ByDevice[dID]++
		}

		// Feedback / AI Accuracy accounting.
		switch strings.ToLower(strings.TrimSpace(fb)) {
		case "":
			rep.Accuracy.Unreviewed++
		case "confirmed":
			rep.Accuracy.Confirmed++
		case "false_positive", "false_alarm":
			rep.Accuracy.FalsePositive++
		case "known_person", "family":
			rep.Accuracy.KnownPerson++
		case "guest":
			rep.Accuracy.Guest++
		default:
			rep.Accuracy.Unreviewed++
		}

		// Tripwire IN/OUT traffic accounting.
		inDelta, outDelta := extractTripwireDeltas(evTypeNorm, dir, metaJSON)
		rep.Traffic.In += inDelta
		rep.Traffic.Out += outDelta

		hBucket := tsUnix - (tsUnix % 3600)
		if idx, ok := bucketIdx[hBucket]; ok {
			b := &rep.Hourly[idx]
			b.Total++
			b.ByType[evTypeNorm]++
			b.TrafficIn += inDelta
			b.TrafficOut += outDelta
		}
	}
	if err := rows.Err(); err != nil {
		return rep, fmt.Errorf("reports: iterate summary: %w", err)
	}

	positive := rep.Accuracy.Confirmed + rep.Accuracy.KnownPerson + rep.Accuracy.Guest
	rep.Accuracy.RatedTotal = positive + rep.Accuracy.FalsePositive
	if rep.Accuracy.RatedTotal > 0 {
		rep.Accuracy.AccuracyPct = round1(100.0 * float64(positive) / float64(rep.Accuracy.RatedTotal))
	}
	rep.Traffic.Net = rep.Traffic.In - rep.Traffic.Out
	rep.Traffic.Total = rep.Traffic.In + rep.Traffic.Out

	return rep, nil
}

func extractTripwireDeltas(evTypeNorm, dir, metaJSON string) (inDelta, outDelta int) {
	if evTypeNorm != "tripwire_count" {
		return 0, 0
	}
	if metaJSON != "" && metaJSON != "{}" {
		var meta map[string]any
		if json.Unmarshal([]byte(metaJSON), &meta) == nil {
			di := metaInt(meta, "delta_in", "in_delta")
			do := metaInt(meta, "delta_out", "out_delta")
			if di > 0 || do > 0 {
				return di, do
			}
			if dir == "" {
				if s, ok := meta["direction"].(string); ok {
					dir = s
				}
			}
		}
	}
	switch strings.ToLower(strings.TrimSpace(dir)) {
	case "in", "enter", "entry":
		return 1, 0
	case "out", "exit", "leave":
		return 0, 1
	default:
		return 0, 0
	}
}

func metaInt(m map[string]any, keys ...string) int {
	for _, k := range keys {
		switch v := m[k].(type) {
		case float64:
			if v > 0 {
				return int(v)
			}
		case int:
			if v > 0 {
				return v
			}
		case int64:
			if v > 0 {
				return int(v)
			}
		}
	}
	return 0
}

// ComputeHeatmap aggregates 16x9 (144 cells) spatial motion/AI activity buckets from eventstore.
func ComputeHeatmap(ctx context.Context, store *eventstore.Store, deviceID string, channel int, fromUnix, toUnix int64) (HeatmapReport, error) {
	if toUnix <= 0 {
		toUnix = time.Now().UTC().Unix()
	}
	if fromUnix <= 0 || fromUnix > toUnix {
		fromUnix = toUnix - 24*3600
	}
	cells, err := store.QueryHeatmap16x9(ctx, deviceID, channel, fromUnix, toUnix)
	if err != nil {
		return HeatmapReport{}, fmt.Errorf("reports: query heatmap: %w", err)
	}
	if len(cells) != eventstore.HeatmapCells {
		cells = make([]int, eventstore.HeatmapCells)
	}
	maxVal := 0
	total := 0
	for _, c := range cells {
		if c > maxVal {
			maxVal = c
		}
		if c > 0 {
			total += c
		}
	}
	norm := make([]float64, eventstore.HeatmapCells)
	if maxVal > 0 {
		for i, c := range cells {
			norm[i] = math.Round((float64(c)/float64(maxVal))*1000) / 1000
		}
	}
	return HeatmapReport{
		DeviceID:   strings.TrimSpace(deviceID),
		Channel:    channel,
		FromUnix:   fromUnix,
		ToUnix:     toUnix,
		Cols:       16,
		Rows:       9,
		Cells:      cells,
		Normalized: norm,
		MaxValue:   maxVal,
		TotalHits:  total,
	}, nil
}

// ExportCSV renders the hourly breakdown and summary metrics into UTF-8 CSV (with Excel BOM).
func ExportCSV(summary SummaryReport) ([]byte, error) {
	var buf bytes.Buffer
	buf.Write([]byte{0xEF, 0xBB, 0xBF})
	cw := csv.NewWriter(&buf)
	if err := cw.Write([]string{
		"hour_iso", "label", "total_events", "traffic_in", "traffic_out", "by_type_json",
	}); err != nil {
		return nil, err
	}
	for _, b := range summary.Hourly {
		byTypeBytes, _ := json.Marshal(b.ByType)
		row := []string{
			time.Unix(b.HourUnix, 0).UTC().Format(time.RFC3339),
			b.Label,
			strconv.Itoa(b.Total),
			strconv.Itoa(b.TrafficIn),
			strconv.Itoa(b.TrafficOut),
			string(byTypeBytes),
		}
		if err := cw.Write(row); err != nil {
			return nil, err
		}
	}
	cw.Flush()
	if err := cw.Error(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

type exportTypeRow struct {
	Type  string
	Count int
}

type exportHTMLData struct {
	Summary  SummaryReport
	TypeRows []exportTypeRow
}

var analyticsExportHTMLTmpl = template.Must(template.New("analytics_report").Parse(`<!DOCTYPE html>
<html lang="vi">
<head>
<meta charset="utf-8">
<title>Báo cáo Phân tích An ninh — {{.Summary.FromISO}}</title>
<style>
  body { font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, sans-serif; color: #0f172a; margin: 24px; line-height: 1.5; }
  h1 { font-size: 20px; border-bottom: 2px solid #0f172a; padding-bottom: 8px; }
  h2 { font-size: 15px; margin-top: 20px; }
  .kpi-grid { display: grid; grid-template-columns: repeat(4, 1fr); gap: 12px; margin: 14px 0; }
  .kpi { border: 1px solid #cbd5e1; border-radius: 8px; padding: 12px; background: #f8fafc; }
  .kpi .val { font-size: 22px; font-weight: 700; color: #0284c7; }
  .kpi .lbl { font-size: 12px; color: #475569; }
  table { width: 100%; border-collapse: collapse; margin-top: 8px; font-size: 13px; }
  th, td { border: 1px solid #cbd5e1; padding: 6px 8px; text-align: left; }
  th { background: #f1f5f9; }
</style>
</head>
<body>
  <h1>BÁO CÁO PHÂN TÍCH AN NINH &amp; LƯU LƯỢNG</h1>
  <p><strong>Khung thời gian (UTC):</strong> {{.Summary.FromISO}} → {{.Summary.ToISO}}{{if .Summary.DeviceID}} &bull; <strong>Camera:</strong> {{.Summary.DeviceID}}{{end}}</p>
  <div class="kpi-grid">
    <div class="kpi"><div class="val">{{.Summary.TotalEvents}}</div><div class="lbl">Tổng sự kiện</div></div>
    <div class="kpi"><div class="val">{{.Summary.Accuracy.AccuracyPct}}%</div><div class="lbl">Độ chính xác AI ({{.Summary.Accuracy.Confirmed}} đúng / {{.Summary.Accuracy.FalsePositive}} báo giả)</div></div>
    <div class="kpi"><div class="val">{{.Summary.Traffic.In}}</div><div class="lbl">Lượt VÀO (Tripwire IN)</div></div>
    <div class="kpi"><div class="val">{{.Summary.Traffic.Out}}</div><div class="lbl">Lượt RA (Tripwire OUT)</div></div>
  </div>
  <h2>Phân loại sự kiện</h2>
  <table>
    <thead><tr><th>Loại sự kiện</th><th>Số lượng</th></tr></thead>
    <tbody>
      {{range .TypeRows}}
      <tr><td>{{.Type}}</td><td>{{.Count}}</td></tr>
      {{else}}
      <tr><td colspan="2">Chưa có sự kiện nào trong khung thời gian này.</td></tr>
      {{end}}
    </tbody>
  </table>
  <h2>Thống kê theo giờ</h2>
  <table>
    <thead><tr><th>Khung giờ</th><th>Tổng sự kiện</th><th>Vào (IN)</th><th>Ra (OUT)</th></tr></thead>
    <tbody>
      {{range .Summary.Hourly}}
      <tr><td>{{.Label}}</td><td>{{.Total}}</td><td>{{.TrafficIn}}</td><td>{{.TrafficOut}}</td></tr>
      {{end}}
    </tbody>
  </table>
</body>
</html>
`))

// ExportHTML renders a printable Vietnamese HTML analytics report.
func ExportHTML(summary SummaryReport) ([]byte, error) {
	rows := make([]exportTypeRow, 0, len(summary.ByType))
	for k, v := range summary.ByType {
		rows = append(rows, exportTypeRow{Type: k, Count: v})
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].Count != rows[j].Count {
			return rows[i].Count > rows[j].Count
		}
		return rows[i].Type < rows[j].Type
	})
	var buf bytes.Buffer
	if err := analyticsExportHTMLTmpl.Execute(&buf, exportHTMLData{
		Summary:  summary,
		TypeRows: rows,
	}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
