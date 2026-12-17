package reports

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"
)

const defaultTelegramAPIBase = "https://api.telegram.org"

// ShiftReportInput supplies operational metrics for building a Vietnamese Daily Shift Report.
type ShiftReportInput struct {
	BoxID         string
	SiteName      string
	PeriodHours   int
	GeneratedAt   time.Time
	CamerasTotal  int
	CamerasOnline int
	DiskTotalGB   int
	DiskUsedGB    int
	DiskUsedPct   int
	Summary       SummaryReport
}

// ShiftReport is the structured + formatted Vietnamese Daily Shift Report.
type ShiftReport struct {
	GeneratedAt         string         `json:"generated_at"`
	BoxID               string         `json:"box_id"`
	SiteName            string         `json:"site_name"`
	PeriodHours         int            `json:"period_hours"`
	CamerasTotal        int            `json:"cameras_total"`
	CamerasOnline       int            `json:"cameras_online"`
	CameraOnlineRatePct float64        `json:"camera_online_rate_pct"`
	DiskTotalGB         int            `json:"disk_total_gb"`
	DiskUsedGB          int            `json:"disk_used_gb"`
	DiskUsedPct         int            `json:"disk_used_pct"`
	TotalAlerts         int            `json:"total_alerts"`
	ByType              map[string]int `json:"by_type"`
	Traffic             TrafficStats   `json:"traffic"`
	Accuracy            AIAccuracy     `json:"accuracy"`
	TelegramHTML        string         `json:"telegram_html"`
	PlainText           string         `json:"plain_text"`
}

// BuildShiftReport formats a Vietnamese Daily Shift Report with camera online
// rate, disk usage stats, total alerts, AI accuracy, and IN/OUT traffic.
func BuildShiftReport(in ShiftReportInput) ShiftReport {
	gen := in.GeneratedAt
	if gen.IsZero() {
		gen = time.Now().UTC()
	}
	hours := in.PeriodHours
	if hours <= 0 {
		hours = 24
	}
	site := strings.TrimSpace(in.SiteName)
	if site == "" {
		site = strings.TrimSpace(in.BoxID)
	}
	if site == "" {
		site = "KSP Camera System"
	}

	onlineRate := 0.0
	if in.CamerasTotal > 0 {
		onlineRate = round1(100.0 * float64(in.CamerasOnline) / float64(in.CamerasTotal))
	}

	byType := make(map[string]int, len(in.Summary.ByType))
	type kv struct {
		k string
		v int
	}
	sorted := make([]kv, 0, len(in.Summary.ByType))
	for k, v := range in.Summary.ByType {
		byType[k] = v
		sorted = append(sorted, kv{k: k, v: v})
	}
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].v != sorted[j].v {
			return sorted[i].v > sorted[j].v
		}
		return sorted[i].k < sorted[j].k
	})

	localTime := gen.In(DefaultICT).Format("02/01/2006 15:04 (GMT+7)")

	var tg strings.Builder
	fmt.Fprintf(&tg, "<b>BÁO CÁO CA VẬN HÀNH (%d GIỜ)</b>\n", hours)
	fmt.Fprintf(&tg, "Trạm: <b>%s</b>\n", html.EscapeString(site))
	fmt.Fprintf(&tg, "Thời gian: <i>%s</i>\n\n", html.EscapeString(localTime))
	fmt.Fprintf(&tg, "• <b>Camera trực tuyến:</b> %d/%d (%.1f%%)\n", in.CamerasOnline, in.CamerasTotal, onlineRate)
	if in.DiskTotalGB > 0 {
		fmt.Fprintf(&tg, "• <b>Lưu trữ đĩa/thẻ:</b> %d/%d GB (%d%%)\n", in.DiskUsedGB, in.DiskTotalGB, in.DiskUsedPct)
	} else {
		fmt.Fprintf(&tg, "• <b>Lưu trữ đĩa/thẻ:</b> %d%% đã dùng\n", in.DiskUsedPct)
	}
	fmt.Fprintf(&tg, "• <b>Tổng cảnh báo:</b> %d sự kiện\n", in.Summary.TotalEvents)
	if in.Summary.Accuracy.RatedTotal > 0 {
		fmt.Fprintf(&tg, "• <b>Độ chính xác AI:</b> %.1f%% (%d đúng, %d báo giả)\n",
			in.Summary.Accuracy.AccuracyPct, in.Summary.Accuracy.Confirmed, in.Summary.Accuracy.FalsePositive)
	}
	fmt.Fprintf(&tg, "• <b>Lưu lượng Tripwire:</b> Vào %d | Ra %d (Chênh lệch %+d)\n",
		in.Summary.Traffic.In, in.Summary.Traffic.Out, in.Summary.Traffic.Net)

	if len(sorted) > 0 {
		tg.WriteString("\n<b>Chi tiết cảnh báo:</b>\n")
		limit := len(sorted)
		if limit > 8 {
			limit = 8
		}
		for i := 0; i < limit; i++ {
			fmt.Fprintf(&tg, "  - %s: %d\n", html.EscapeString(sorted[i].k), sorted[i].v)
		}
	}

	var plain strings.Builder
	fmt.Fprintf(&plain, "BÁO CÁO CA VẬN HÀNH (%d GIỜ) — %s\n", hours, site)
	fmt.Fprintf(&plain, "Thời gian: %s\n", localTime)
	fmt.Fprintf(&plain, "- Camera trực tuyến: %d/%d (%.1f%%)\n", in.CamerasOnline, in.CamerasTotal, onlineRate)
	fmt.Fprintf(&plain, "- Lưu trữ đĩa/thẻ: %d/%d GB (%d%%)\n", in.DiskUsedGB, in.DiskTotalGB, in.DiskUsedPct)
	fmt.Fprintf(&plain, "- Tổng cảnh báo: %d\n", in.Summary.TotalEvents)
	fmt.Fprintf(&plain, "- Độ chính xác AI: %.1f%% (%d đúng / %d báo giả)\n",
		in.Summary.Accuracy.AccuracyPct, in.Summary.Accuracy.Confirmed, in.Summary.Accuracy.FalsePositive)
	fmt.Fprintf(&plain, "- Lưu lượng Tripwire: Vào %d | Ra %d (Chênh lệch %+d)\n",
		in.Summary.Traffic.In, in.Summary.Traffic.Out, in.Summary.Traffic.Net)

	return ShiftReport{
		GeneratedAt:         gen.UTC().Format(time.RFC3339),
		BoxID:               in.BoxID,
		SiteName:            site,
		PeriodHours:         hours,
		CamerasTotal:        in.CamerasTotal,
		CamerasOnline:       in.CamerasOnline,
		CameraOnlineRatePct: onlineRate,
		DiskTotalGB:         in.DiskTotalGB,
		DiskUsedGB:          in.DiskUsedGB,
		DiskUsedPct:         in.DiskUsedPct,
		TotalAlerts:         in.Summary.TotalEvents,
		ByType:              byType,
		Traffic:             in.Summary.Traffic,
		Accuracy:            in.Summary.Accuracy,
		TelegramHTML:        tg.String(),
		PlainText:           plain.String(),
	}
}

// SendShiftReportTelegram delivers rep.TelegramHTML to a configured Telegram chat.
// Never echoes botToken in returned error strings.
func SendShiftReportTelegram(ctx context.Context, cl *http.Client, apiBase, botToken, chatID string, rep ShiftReport) error {
	token := strings.TrimSpace(botToken)
	chat := strings.TrimSpace(chatID)
	if token == "" || chat == "" {
		return errors.New("chưa cấu hình Telegram Bot Token hoặc Chat ID")
	}
	base := strings.TrimRight(strings.TrimSpace(apiBase), "/")
	if base == "" {
		base = defaultTelegramAPIBase
	}
	if cl == nil {
		cl = &http.Client{Timeout: 10 * time.Second}
	}

	payload, err := json.Marshal(map[string]any{
		"chat_id":    chat,
		"text":       rep.TelegramHTML,
		"parse_mode": "HTML",
	})
	if err != nil {
		return err
	}
	endpoint := fmt.Sprintf("%s/bot%s/sendMessage", base, token)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return errors.New("không thể khởi tạo yêu cầu gửi báo cáo Telegram")
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := cl.Do(req)
	if err != nil {
		return fmt.Errorf("gửi báo cáo Telegram thất bại: %s", strings.ReplaceAll(err.Error(), token, "***"))
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))

	var tgResp struct {
		OK          bool   `json:"ok"`
		Description string `json:"description"`
	}
	_ = json.Unmarshal(body, &tgResp)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || (len(body) > 0 && !tgResp.OK) {
		desc := strings.TrimSpace(tgResp.Description)
		if desc == "" {
			desc = fmt.Sprintf("HTTP %d", resp.StatusCode)
		}
		return fmt.Errorf("Telegram từ chối báo cáo ca (%s)", desc)
	}
	return nil
}
