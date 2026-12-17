package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/reports"
)

func (s *Server) parseReportRange(r *http.Request) (fromUnix, toUnix int64, deviceID string, err error) {
	q := r.URL.Query()
	deviceID = firstNonEmpty(q.Get("device"), q.Get("device_id"), q.Get("deviceId"))

	fromUnix, err = parseFlexibleUnix(q.Get("from"))
	if err != nil {
		return 0, 0, "", fmt.Errorf("from: %w", err)
	}
	toUnix, err = parseFlexibleUnix(q.Get("to"))
	if err != nil {
		return 0, 0, "", fmt.Errorf("to: %w", err)
	}
	if fromUnix == 0 && toUnix == 0 {
		if hRaw := strings.TrimSpace(q.Get("hours")); hRaw != "" {
			if hours, hErr := strconv.Atoi(hRaw); hErr == nil && hours > 0 {
				if hours > 720 {
					hours = 720
				}
				toUnix = time.Now().UTC().Unix()
				fromUnix = toUnix - int64(hours)*3600 + 1
			}
		}
	}
	return fromUnix, toUnix, deviceID, nil
}

func (s *Server) handleReportsSummary(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	fromUnix, toUnix, deviceID, err := s.parseReportRange(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	sum, err := reports.ComputeSummary(r.Context(), s.EventStore(), reports.SummaryQuery{
		DeviceID: deviceID,
		FromUnix: fromUnix,
		ToUnix:   toUnix,
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":           true,
		"from_unix":    sum.FromUnix,
		"to_unix":      sum.ToUnix,
		"from_iso":     sum.FromISO,
		"to_iso":       sum.ToISO,
		"device_id":    sum.DeviceID,
		"total_events": sum.TotalEvents,
		"hourly":       sum.Hourly,
		"by_type":      sum.ByType,
		"by_device":    sum.ByDevice,
		"accuracy":     sum.Accuracy,
		"traffic":      sum.Traffic,
	})
}

func (s *Server) handleReportsHeatmap(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	fromUnix, toUnix, deviceID, err := s.parseReportRange(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	ch := -1 // aggregate all channels of the device unless explicitly specified
	if rawCh := strings.TrimSpace(r.URL.Query().Get("channel")); rawCh != "" {
		parsed, pErr := strconv.Atoi(rawCh)
		if pErr != nil || parsed < 0 {
			writeErr(w, http.StatusBadRequest, "channel không hợp lệ")
			return
		}
		ch = parsed
	}
	hm, err := reports.ComputeHeatmap(r.Context(), s.EventStore(), deviceID, ch, fromUnix, toUnix)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"device_id":  hm.DeviceID,
		"channel":    hm.Channel,
		"from_unix":  hm.FromUnix,
		"to_unix":    hm.ToUnix,
		"cols":       hm.Cols,
		"rows":       hm.Rows,
		"cells":      hm.Cells,
		"normalized": hm.Normalized,
		"max_value":  hm.MaxValue,
		"total_hits": hm.TotalHits,
	})
}

func (s *Server) handleReportsExport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	format := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format")))
	if format == "" {
		format = "csv"
	}
	if format != "csv" && format != "html" {
		writeErr(w, http.StatusBadRequest, "format phải là 'csv' hoặc 'html'")
		return
	}
	fromUnix, toUnix, deviceID, err := s.parseReportRange(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	sum, err := reports.ComputeSummary(r.Context(), s.EventStore(), reports.SummaryQuery{
		DeviceID: deviceID,
		FromUnix: fromUnix,
		ToUnix:   toUnix,
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}

	dateTag := time.Now().UTC().Format("20060102")
	switch format {
	case "csv":
		data, err := reports.ExportCSV(sum)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", "kspcam_analytics_"+dateTag+".csv"))
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(data)

	case "html":
		data, err := reports.ExportHTML(sum)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(data)
	}
}

func (s *Server) handleReportsShiftSend(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	var req struct {
		Hours        int    `json:"hours"`
		SiteName     string `json:"site_name"`
		PreviewOnly  bool   `json:"preview_only"`
		SendTelegram *bool  `json:"send_telegram"`
		ChatID       string `json:"chat_id"`
	}
	if r.Body != nil {
		raw, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if len(strings.TrimSpace(string(raw))) > 0 {
			if err := json.Unmarshal(raw, &req); err != nil {
				writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
				return
			}
		}
	}
	hours := req.Hours
	if hours <= 0 {
		hours = 24
	}
	if hours > 168 {
		hours = 168
	}

	now := time.Now().UTC()
	sum, err := reports.ComputeSummary(r.Context(), s.EventStore(), reports.SummaryQuery{
		FromUnix: now.Unix() - int64(hours)*3600 + 1,
		ToUnix:   now.Unix(),
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}

	camsTotal, camsOnline := s.countCameraOnlineStats()
	diskTotalGB, diskUsedGB, diskUsedPct := readStorageUsageGB()

	boxID := firstNonEmpty(s.cfg.VMSUplink.BoxID, s.cfg.Events.BoxID, "kspcam-box")
	siteName := firstNonEmpty(req.SiteName, s.cfg.VMSUplink.BoxName, boxID)

	rep := reports.BuildShiftReport(reports.ShiftReportInput{
		BoxID:         boxID,
		SiteName:      siteName,
		PeriodHours:   hours,
		GeneratedAt:   now,
		CamerasTotal:  camsTotal,
		CamerasOnline: camsOnline,
		DiskTotalGB:   diskTotalGB,
		DiskUsedGB:    diskUsedGB,
		DiskUsedPct:   diskUsedPct,
		Summary:       sum,
	})

	wantSend := !req.PreviewOnly
	if req.SendTelegram != nil {
		wantSend = *req.SendTelegram
	}

	evCfg := s.cfg.Events
	if s.events != nil {
		evCfg = s.events.GetConfig()
	}
	botToken := decryptRuntimeSecret(evCfg.TelegramBotToken)
	chatID := firstNonEmpty(req.ChatID, evCfg.TelegramChatID)

	if !wantSend || botToken == "" || chatID == "" {
		reason := "preview_only"
		if wantSend && (botToken == "" || chatID == "") {
			reason = "telegram_not_configured"
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":           true,
			"sent":         false,
			"preview_only": true,
			"reason":       reason,
			"report":       rep,
		})
		return
	}

	sendCtx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	if err := reports.SendShiftReportTelegram(sendCtx, nil, s.telegramTestAPIBase, botToken, chatID, rep); err != nil {
		s.recordW4Audit(r, "reports.shift_send", chatID, false, err.Error())
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":     false,
			"sent":   false,
			"error":  err.Error(),
			"report": rep,
		})
		return
	}

	s.recordW4Audit(r, "reports.shift_send", chatID, true, fmt.Sprintf("hours=%d alerts=%d", hours, rep.TotalAlerts))
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":     true,
		"sent":   true,
		"report": rep,
	})
}

func (s *Server) countCameraOnlineStats() (total, online int) {
	if s.inv == nil {
		return 0, 0
	}
	devs := s.inv.List()
	total = len(devs)
	if total == 0 {
		return 0, 0
	}
	if s.events != nil {
		statuses := s.events.CollectorStatuses()
		if len(statuses) > 0 {
			statusMap := make(map[string]bool, len(statuses))
			for _, cs := range statuses {
				statusMap[cs.DeviceID] = cs.Connected
			}
			for _, d := range devs {
				if conn, known := statusMap[d.ID]; known {
					if conn {
						online++
					}
				} else {
					// Devices without an event collector (e.g. passive/NVR) count as configured online unless errored.
					online++
				}
			}
			return total, online
		}
	}
	return total, total
}
