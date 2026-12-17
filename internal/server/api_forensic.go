package server

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/camera"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/eventstore"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/forensic"
)

const (
	maxForensicZipBodyBytes  = 64 << 20  // 64 MiB upload cap for evidence zip request
	maxForensicGridBodyBytes = 128 << 20 // 128 MiB upload cap for 4-clip grid request
	maxForensicClipRange     = 20 * time.Minute
)

var safeW4IDRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`)

// registerW4Routes mounts all W4-BE REST routes (Forensic Evidence .zip & 2x2
// Grid, E-Map Floorplans/Pins/Journey, Topology Tree, 24h Analytics/Heatmap/
// Shift Reports, and Canonical Barrier Plates CRUD) onto mux.
func (s *Server) registerW4Routes(mux *http.ServeMux) {
	if mux == nil {
		return
	}
	if s.mcp != nil {
		if s.eventStore != nil {
			s.mcp.SetW4EventStore(s.eventStore)
		}
		s.mcp.SetW4TopologyProvider(func(ctx context.Context) any {
			return s.buildTopology(ctx)
		})
	}

	// 1. Forensic Evidence .zip & 2x2 Grid (Admin only)
	mux.Handle("/api/forensic/evidence-zip", s.requireW4Auth(false, false, maxForensicZipBodyBytes, s.handleForensicEvidenceZip))
	mux.Handle("/api/forensic/grid-2x2", s.requireW4Auth(false, false, maxForensicGridBodyBytes, s.handleForensicGrid2x2))

	// 2. E-Map Floorplans, Pins/FOV, Cross-Camera Journey & Topology Tree
	mux.Handle("/api/emap/floors", s.requireW4Auth(true, false, maxEmapUploadBodyBytes, s.handleEmapFloors))
	mux.Handle("/api/emap/floors/", s.requireW4Auth(true, false, 8<<20, s.handleEmapFloorSubpath))
	mux.Handle("/api/emap/pins", s.requireW4Auth(true, false, 4<<20, s.handleEmapPins))
	mux.Handle("/api/emap/pins/", s.requireW4Auth(true, false, 4<<20, s.handleEmapPinSubpath))
	mux.Handle("/api/emap/journey", s.requireW4Auth(true, false, 2<<20, s.handleEmapJourney))
	mux.Handle("/api/topology", s.requireW4Auth(true, false, 2<<20, s.handleTopology))

	// 3. Analytics 24h, 16x9 Heatmap, CSV/HTML Export & Daily Shift Report
	mux.Handle("/api/reports/summary", s.requireW4Auth(true, false, 2<<20, s.handleReportsSummary))
	mux.Handle("/api/reports/heatmap", s.requireW4Auth(true, false, 2<<20, s.handleReportsHeatmap))
	mux.Handle("/api/reports/export", s.requireW4Auth(true, false, 2<<20, s.handleReportsExport))
	mux.Handle("/api/reports/shift-send", s.requireW4Auth(false, false, 2<<20, s.handleReportsShiftSend))

	// 4. Canonical snake_case Barrier Plates CRUD (GET also supports X-Kspcam-Key for inut-ai-edge :8588 sync)
	mux.Handle("/api/barrier/plates", s.requireW4Auth(true, true, 4<<20, s.handleBarrierPlates))
	mux.Handle("/api/barrier/plates/", s.requireW4Auth(false, false, 4<<20, s.handleBarrierPlateSubpath))
}

func (s *Server) validW4BridgeKey(r *http.Request) bool {
	want := strings.TrimSpace(s.cfg.Bridge.APIKey)
	if want == "" {
		return false
	}
	got := strings.TrimSpace(r.Header.Get("X-Kspcam-Key"))
	if got == "" {
		if auth := strings.TrimSpace(r.Header.Get("Authorization")); strings.HasPrefix(strings.ToLower(auth), "bearer ") {
			got = strings.TrimSpace(auth[7:])
		}
	}
	return got != "" && subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

// requireW4Auth gates W4 API routes cleanly without needing edits to server.go's
// viewerAllowed switch. When allowViewerRead is true, viewer sessions may call
// GET/HEAD while POST/PUT/DELETE remain strictly Admin-only.
func (s *Server) requireW4Auth(allowViewerRead, allowBridgeKeyRead bool, maxBody int64, next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		isRead := r.Method == http.MethodGet || r.Method == http.MethodHead
		role := s.sessionRole(r)
		if role == "" {
			if isRead && allowBridgeKeyRead && s.validW4BridgeKey(r) {
				limitBody(maxBody, next).ServeHTTP(w, r)
				return
			}
			writeErr(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		if role == "viewer" && !(isRead && allowViewerRead) {
			writeErr(w, http.StatusForbidden, "chỉ tài khoản xem lại — không có quyền này")
			return
		}
		limitBody(maxBody, next).ServeHTTP(w, r)
	})
}

var (
	w4UploadsOverrideMu sync.RWMutex
	w4UploadsOverrides  = make(map[*Server]string)
)

func (s *Server) setW4UploadsDirOverride(dir string) {
	w4UploadsOverrideMu.Lock()
	if strings.TrimSpace(dir) == "" {
		delete(w4UploadsOverrides, s)
	} else {
		w4UploadsOverrides[s] = dir
	}
	w4UploadsOverrideMu.Unlock()
}

func (s *Server) w4UploadsDir() string {
	w4UploadsOverrideMu.RLock()
	ov := w4UploadsOverrides[s]
	w4UploadsOverrideMu.RUnlock()
	if ov != "" {
		return ov
	}
	if d := strings.TrimSpace(s.uploadsDir); d != "" {
		return d
	}
	return config.DefaultUploadsDir(s.cfg.ConfigPath)
}

func (s *Server) recordW4Audit(r *http.Request, action, target string, ok bool, detail string) {
	st := s.EventStore()
	if st == nil {
		return
	}
	role := s.sessionRole(r)
	actor := role
	if actor == "" {
		actor = "system"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = st.InsertAudit(ctx, eventstore.AuditEntry{
		Actor:    actor,
		Role:     role,
		ClientIP: clientIP(r),
		Action:   action,
		Target:   target,
		OK:       ok,
		Detail:   detail,
	})
}

func parseFlexibleUnix(raw string) (int64, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, nil
	}
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		// Accept milliseconds too if someone passes JS Date.now().
		if n > 1e12 {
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
	return 0, fmt.Errorf("thời gian %q không hợp lệ (hỗ trợ unix timestamp hoặc RFC3339)", raw)
}

type forensicEvidenceJSONReq struct {
	EvidenceID   string                `json:"evidence_id"`
	CaseTitle    string                `json:"case_title"`
	Title        string                `json:"title"`
	DeviceID     string                `json:"device_id"`
	ID           string                `json:"id"`
	DeviceName   string                `json:"device_name"`
	Channel      int                   `json:"channel"`
	Start        string                `json:"start"`
	End          string                `json:"end"`
	Watermark    *bool                 `json:"watermark"`
	PrivacyZones []forensic.PrivacyBox `json:"privacy_zones"`
	RawVideoB64  string                `json:"raw_video_b64"`
	Snapshots    map[string]string     `json:"snapshots"`
	Response     string                `json:"response"`
}

func (s *Server) handleForensicEvidenceZip(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	var (
		evidenceID   string
		caseTitle    string
		deviceID     string
		deviceName   string
		channel      int
		startStr     string
		endStr       string
		wantWM       = true
		privacyZones []forensic.PrivacyBox
		rawVideo     []byte
		snapshots    = map[string][]byte{}
		respMode     = strings.ToLower(strings.TrimSpace(r.URL.Query().Get("response")))
	)

	ct := strings.ToLower(r.Header.Get("Content-Type"))
	if strings.HasPrefix(ct, "multipart/form-data") {
		if err := r.ParseMultipartForm(32 << 20); err != nil {
			writeErr(w, http.StatusBadRequest, "không thể đọc dữ liệu multipart: "+err.Error())
			return
		}
		evidenceID = strings.TrimSpace(r.FormValue("evidence_id"))
		caseTitle = strings.TrimSpace(r.FormValue("case_title"))
		if caseTitle == "" {
			caseTitle = strings.TrimSpace(r.FormValue("title"))
		}
		deviceID = strings.TrimSpace(r.FormValue("device_id"))
		if deviceID == "" {
			deviceID = strings.TrimSpace(r.FormValue("id"))
		}
		deviceName = strings.TrimSpace(r.FormValue("device_name"))
		channel = atoiDefault(r.FormValue("channel"), 0)
		startStr = strings.TrimSpace(r.FormValue("start"))
		endStr = strings.TrimSpace(r.FormValue("end"))
		if wmVal := strings.TrimSpace(r.FormValue("watermark")); wmVal != "" {
			wantWM = wmVal != "false" && wmVal != "0"
		}
		if respMode == "" {
			respMode = strings.ToLower(strings.TrimSpace(r.FormValue("response")))
		}
		if pzRaw := strings.TrimSpace(r.FormValue("privacy_zones")); pzRaw != "" {
			if err := json.Unmarshal([]byte(pzRaw), &privacyZones); err != nil {
				writeErr(w, http.StatusBadRequest, "privacy_zones JSON không hợp lệ: "+err.Error())
				return
			}
		}
		if f, _, err := r.FormFile("video"); err == nil {
			rawVideo, err = io.ReadAll(io.LimitReader(f, maxForensicZipBodyBytes))
			_ = f.Close()
			if err != nil {
				writeErr(w, http.StatusBadRequest, "đọc tệp video thất bại: "+err.Error())
				return
			}
		}
		if r.MultipartForm != nil {
			for _, fh := range r.MultipartForm.File["snapshots"] {
				if sf, err := fh.Open(); err == nil {
					if sb, rErr := io.ReadAll(io.LimitReader(sf, 5<<20)); rErr == nil && len(sb) > 0 {
						snapshots[filepath.Base(fh.Filename)] = sb
					}
					_ = sf.Close()
				}
			}
		}
	} else {
		var req forensicEvidenceJSONReq
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
			return
		}
		evidenceID = strings.TrimSpace(req.EvidenceID)
		caseTitle = strings.TrimSpace(req.CaseTitle)
		if caseTitle == "" {
			caseTitle = strings.TrimSpace(req.Title)
		}
		deviceID = strings.TrimSpace(req.DeviceID)
		if deviceID == "" {
			deviceID = strings.TrimSpace(req.ID)
		}
		deviceName = strings.TrimSpace(req.DeviceName)
		channel = req.Channel
		startStr = strings.TrimSpace(req.Start)
		endStr = strings.TrimSpace(req.End)
		if req.Watermark != nil {
			wantWM = *req.Watermark
		}
		privacyZones = req.PrivacyZones
		if respMode == "" {
			respMode = strings.ToLower(strings.TrimSpace(req.Response))
		}
		if strings.TrimSpace(req.RawVideoB64) != "" {
			decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(req.RawVideoB64))
			if err != nil {
				writeErr(w, http.StatusBadRequest, "raw_video_b64 không hợp lệ: "+err.Error())
				return
			}
			rawVideo = decoded
		}
		for k, v := range req.Snapshots {
			if dec, err := base64.StdEncoding.DecodeString(strings.TrimSpace(v)); err == nil && len(dec) > 0 {
				snapshots[k] = dec
			}
		}
	}

	var startTime, endTime time.Time
	if startStr != "" {
		u, err := parseFlexibleUnix(startStr)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		startTime = time.Unix(u, 0).UTC()
	}
	if endStr != "" {
		u, err := parseFlexibleUnix(endStr)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		endTime = time.Unix(u, 0).UTC()
	}

	if deviceID != "" && deviceName == "" && s.inv != nil {
		if d, ok := s.inv.Get(deviceID); ok {
			if d.Name != "" {
				deviceName = d.Name
			} else {
				deviceName = d.ID
			}
		}
	}

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()

	// Pull bit-exact video from camera/NVR if not supplied inline/multipart.
	if len(rawVideo) == 0 {
		if deviceID == "" || startTime.IsZero() || endTime.IsZero() {
			writeErr(w, http.StatusBadRequest, "cần cung cấp tệp video hoặc bộ tham số device_id + start + end")
			return
		}
		clipBytes, err := s.fetchRecordingClipBytes(ctx, deviceID, channel, startTime, endTime)
		if err != nil {
			writeErr(w, http.StatusBadGateway, err.Error())
			return
		}
		rawVideo = clipBytes
	}

	// Collect matching security events from EventStore for events_log.{json,csv}.
	var events []eventstore.StoredEvent
	if st := s.EventStore(); st != nil {
		sq := eventstore.SearchQuery{
			DeviceID: deviceID,
			Limit:    500,
		}
		if !startTime.IsZero() {
			sq.FromUnix = startTime.Unix()
		}
		if !endTime.IsZero() {
			sq.ToUnix = endTime.Unix()
		}
		if res, err := st.SearchEvents(ctx, sq); err == nil {
			events = res.Items
		}
	}

	boxID := strings.TrimSpace(s.cfg.Events.BoxID)
	if boxID == "" {
		boxID = strings.TrimSpace(s.cfg.VMSUplink.BoxID)
	}

	zipBytes, res, err := forensic.PackageEvidenceToBytes(ctx, forensic.EvidenceRequest{
		EvidenceID:              evidenceID,
		CaseTitle:               caseTitle,
		Operator:                s.sessionRole(r),
		BoxID:                   boxID,
		DeviceID:                deviceID,
		DeviceName:              deviceName,
		Channel:                 channel,
		StartTime:               startTime,
		EndTime:                 endTime,
		RawVideoBytes:           rawVideo,
		Snapshots:               snapshots,
		Events:                  events,
		AllowTranscodeWatermark: s.cfg.Forensic.AllowTranscodeWatermark,
		WantWatermark:           wantWM,
		PrivacyZones:            privacyZones,
	})
	if err != nil {
		s.recordW4Audit(r, "forensic.evidence_zip", deviceID, false, err.Error())
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}

	s.recordW4Audit(r, "forensic.evidence_zip", res.EvidenceID, true,
		fmt.Sprintf("device=%s watermarked=%v sha256=%s", deviceID, res.Watermarked, res.ZipSHA256[:16]))

	if respMode == "json" {
		outDir := filepath.Join(s.w4UploadsDir(), "forensic")
		_ = os.MkdirAll(outDir, 0o755)
		fileName := "evidence_" + sanitizeW4Token(res.EvidenceID) + ".zip"
		outPath := filepath.Join(outDir, fileName)
		if err := os.WriteFile(outPath, zipBytes, 0o640); err != nil {
			writeErr(w, http.StatusInternalServerError, "lưu gói chứng cứ thất bại: "+err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":                       true,
			"evidence_id":              res.EvidenceID,
			"zip_sha256":               res.ZipSHA256,
			"size_bytes":               res.SizeBytes,
			"watermarked":              res.Watermarked,
			"watermark_skipped_reason": res.WatermarkSkippedReason,
			"download_url":             "/uploads/forensic/" + fileName,
			"member_hashes":            res.MemberHashes,
			"manifest":                 res.Manifest,
		})
		return
	}

	fname := "evidence_" + sanitizeW4Token(res.EvidenceID) + ".zip"
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", fname))
	w.Header().Set("X-Evidence-ID", res.EvidenceID)
	w.Header().Set("X-Evidence-SHA256", res.ZipSHA256)
	w.Header().Set("X-Evidence-Watermarked", strconv.FormatBool(res.Watermarked))
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(zipBytes)
}

type forensicGridClipSpec struct {
	DeviceID string `json:"device_id"`
	ID       string `json:"id"`
	Channel  int    `json:"channel"`
	Start    string `json:"start"`
	End      string `json:"end"`
	Label    string `json:"label"`
	VideoB64 string `json:"video_b64"`
}

type forensicGridJSONReq struct {
	Clips       []forensicGridClipSpec `json:"clips"`
	DurationSec float64                `json:"duration_sec"`
	Response    string                 `json:"response"`
}

func (s *Server) handleForensicGrid2x2(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if !s.cfg.Forensic.AllowTranscodeWatermark {
		writeErr(w, http.StatusForbidden, "ghép lưới 2x2 yêu cầu bật forensic.allow_transcode_watermark (chế độ Edge ARM không mã hóa lại)")
		return
	}

	workDir, err := os.MkdirTemp("", "kspcam-grid2x2-*")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "không thể tạo thư mục tạm")
		return
	}
	defer os.RemoveAll(workDir)

	var (
		inputPaths  []string
		labels      []string
		durationSec float64
		respMode    = strings.ToLower(strings.TrimSpace(r.URL.Query().Get("response")))
	)

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()

	ct := strings.ToLower(r.Header.Get("Content-Type"))
	if strings.HasPrefix(ct, "multipart/form-data") {
		if err := r.ParseMultipartForm(64 << 20); err != nil {
			writeErr(w, http.StatusBadRequest, "không thể đọc dữ liệu multipart: "+err.Error())
			return
		}
		if d := strings.TrimSpace(r.FormValue("duration_sec")); d != "" {
			durationSec, _ = strconv.ParseFloat(d, 64)
		}
		if respMode == "" {
			respMode = strings.ToLower(strings.TrimSpace(r.FormValue("response")))
		}
		if rawLbl := strings.TrimSpace(r.FormValue("labels")); rawLbl != "" {
			_ = json.Unmarshal([]byte(rawLbl), &labels)
		}
		for i := 0; i < 4; i++ {
			field := fmt.Sprintf("video%d", i)
			f, _, err := r.FormFile(field)
			if err != nil {
				continue
			}
			b, readErr := io.ReadAll(io.LimitReader(f, 32<<20))
			_ = f.Close()
			if readErr != nil || len(b) == 0 {
				continue
			}
			p := filepath.Join(workDir, fmt.Sprintf("clip_%d.mp4", i))
			if err := os.WriteFile(p, b, 0o600); err != nil {
				writeErr(w, http.StatusInternalServerError, err.Error())
				return
			}
			inputPaths = append(inputPaths, p)
			if lbl := strings.TrimSpace(r.FormValue(fmt.Sprintf("label%d", i))); lbl != "" {
				for len(labels) < len(inputPaths)-1 {
					labels = append(labels, "")
				}
				labels = append(labels, lbl)
			}
		}
	} else {
		var req forensicGridJSONReq
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
			return
		}
		durationSec = req.DurationSec
		if respMode == "" {
			respMode = strings.ToLower(strings.TrimSpace(req.Response))
		}
		if len(req.Clips) == 0 || len(req.Clips) > 4 {
			writeErr(w, http.StatusBadRequest, "cần từ 1 đến 4 clip cho lưới 2x2")
			return
		}
		for idx, c := range req.Clips {
			var clipBytes []byte
			if strings.TrimSpace(c.VideoB64) != "" {
				dec, decErr := base64.StdEncoding.DecodeString(strings.TrimSpace(c.VideoB64))
				if decErr != nil {
					writeErr(w, http.StatusBadRequest, fmt.Sprintf("clip[%d].video_b64 không hợp lệ", idx))
					return
				}
				clipBytes = dec
			} else {
				devID := strings.TrimSpace(c.DeviceID)
				if devID == "" {
					devID = strings.TrimSpace(c.ID)
				}
				sUnix, sErr := parseFlexibleUnix(c.Start)
				eUnix, eErr := parseFlexibleUnix(c.End)
				if devID == "" || sErr != nil || eErr != nil || eUnix <= sUnix {
					writeErr(w, http.StatusBadRequest, fmt.Sprintf("clip[%d] cần video_b64 hoặc device_id + start + end hợp lệ", idx))
					return
				}
				fetched, fErr := s.fetchRecordingClipBytes(ctx, devID, c.Channel, time.Unix(sUnix, 0).UTC(), time.Unix(eUnix, 0).UTC())
				if fErr != nil {
					writeErr(w, http.StatusBadGateway, fErr.Error())
					return
				}
				clipBytes = fetched
			}
			p := filepath.Join(workDir, fmt.Sprintf("clip_%d.mp4", idx))
			if err := os.WriteFile(p, clipBytes, 0o600); err != nil {
				writeErr(w, http.StatusInternalServerError, err.Error())
				return
			}
			inputPaths = append(inputPaths, p)
			labels = append(labels, strings.TrimSpace(c.Label))
		}
	}

	if len(inputPaths) == 0 {
		writeErr(w, http.StatusBadRequest, "không có clip hợp lệ để ghép lưới 2x2")
		return
	}

	tsTag := time.Now().UTC().Format("20060102_150405")
	outName := "grid_2x2_" + tsTag + ".mp4"
	outDir := filepath.Join(s.w4UploadsDir(), "forensic")
	outPath := filepath.Join(workDir, outName)
	if respMode == "json" {
		_ = os.MkdirAll(outDir, 0o755)
		outPath = filepath.Join(outDir, outName)
	}

	res, err := forensic.BuildGrid2x2(ctx, forensic.Grid2x2Request{
		Inputs:         inputPaths,
		Labels:         labels,
		DurationSec:    durationSec,
		AllowTranscode: s.cfg.Forensic.AllowTranscodeWatermark,
		OutputPath:     outPath,
	})
	if err != nil {
		s.recordW4Audit(r, "forensic.grid_2x2", outName, false, err.Error())
		if errors.Is(err, forensic.ErrTranscodeDisabled) {
			writeErr(w, http.StatusForbidden, err.Error())
			return
		}
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}

	s.recordW4Audit(r, "forensic.grid_2x2", outName, true, "sha256="+res.SHA256[:16])

	sidecarBytes, _ := os.ReadFile(res.SidecarPath)
	if respMode == "json" {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":           true,
			"sha256":       res.SHA256,
			"sidecar_text": strings.TrimSpace(string(sidecarBytes)),
			"size_bytes":   res.SizeBytes,
			"width":        res.Width,
			"height":       res.Height,
			"download_url": "/uploads/forensic/" + outName,
			"sidecar_url":  "/uploads/forensic/" + outName + ".sha256",
		})
		return
	}

	mp4Bytes, err := os.ReadFile(res.OutputPath)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "đọc tệp lưới 2x2 thất bại")
		return
	}
	w.Header().Set("Content-Type", "video/mp4")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", outName))
	w.Header().Set("X-Grid-SHA256", res.SHA256)
	w.Header().Set("X-Grid-Sidecar", strings.TrimSpace(string(sidecarBytes)))
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(mp4Bytes)
}

func (s *Server) fetchRecordingClipBytes(ctx context.Context, deviceID string, channel int, start, end time.Time) ([]byte, error) {
	if !end.After(start) {
		return nil, errors.New("thời gian kết thúc phải sau thời gian bắt đầu")
	}
	if end.Sub(start) > maxForensicClipRange {
		return nil, fmt.Errorf("trích xuất chứng cứ tối đa %d phút mỗi lần", int(maxForensicClipRange.Minutes()))
	}
	if s.inv == nil {
		return nil, errors.New("inventory chưa sẵn sàng")
	}
	d, ok := s.inv.Get(deviceID)
	if !ok {
		return nil, fmt.Errorf("không tìm thấy camera %q", deviceID)
	}
	d, channel = s.recordingSource(d, channel)

	var buf bytes.Buffer
	if d.Vendor == config.VendorDahua {
		if err := dahua.StreamPlayback(s.proxyContextForDevice(ctx, d), &buf, d.Host, d.Username, d.Password, channel, start, end); err != nil {
			return nil, fmt.Errorf("tải clip từ camera %s thất bại: %w", deviceID, err)
		}
		if buf.Len() == 0 {
			return nil, errors.New("không có dữ liệu video trong khoảng thời gian đã chọn")
		}
		return buf.Bytes(), nil
	}

	cam, err := openCamera(ctx, d, 2*time.Minute)
	if err != nil {
		return nil, fmt.Errorf("kết nối camera %s thất bại: %w", deviceID, err)
	}
	defer cam.Close()
	rec, ok := cam.(camera.Recorder)
	if !ok {
		return nil, fmt.Errorf("camera %s (vendor %s) không hỗ trợ trích xuất ghi hình", deviceID, d.Vendor)
	}
	if err := rec.StreamPlayback(ctx, &buf, channel, start, end); err != nil {
		return nil, fmt.Errorf("tải clip từ camera %s thất bại: %w", deviceID, err)
	}
	if buf.Len() == 0 {
		return nil, errors.New("không có dữ liệu video trong khoảng thời gian đã chọn")
	}
	return buf.Bytes(), nil
}

func sanitizeW4Token(raw string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(raw) {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return "bundle"
	}
	s := b.String()
	if len(s) > 48 {
		return s[:48]
	}
	return s
}
