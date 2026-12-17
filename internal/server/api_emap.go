package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"math"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/eventbus"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/eventstore"
)

const (
	maxEmapImageBytes      = 5 << 20 // strict 5 MiB floorplan limit
	maxEmapUploadBodyBytes = 6 << 20 // 5 MiB image + multipart/JSON envelope
)

var (
	pngMagic  = []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}
	jpegMagic = []byte{0xFF, 0xD8, 0xFF}
)

func (s *Server) emapUploadsDir() string {
	return filepath.Join(s.w4UploadsDir(), "emap")
}

func randomHexID(prefix string) string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return prefix + "_" + hex.EncodeToString(b[:])
}

// validateFloorImage enforces strict PNG/JPG magic-byte verification, <=5 MiB
// cap, and real image header decoding (rejects SVG, HTML, WebP, scripts, etc.).
func validateFloorImage(raw []byte) (ext string, contentType string, width, height int, err error) {
	if len(raw) == 0 {
		return "", "", 0, 0, errors.New("tệp ảnh bản đồ trống")
	}
	if len(raw) > maxEmapImageBytes {
		return "", "", 0, 0, errors.New("ảnh bản đồ vượt quá giới hạn 5 MiB")
	}
	switch {
	case len(raw) >= len(pngMagic) && bytes.Equal(raw[:len(pngMagic)], pngMagic):
		ext = ".png"
		contentType = "image/png"
	case len(raw) >= len(jpegMagic) && bytes.Equal(raw[:len(jpegMagic)], jpegMagic):
		ext = ".jpg"
		contentType = "image/jpeg"
	default:
		return "", "", 0, 0, errors.New("chỉ chấp nhận ảnh bản đồ định dạng PNG hoặc JPG hợp lệ (magic-byte)")
	}
	cfg, format, decErr := image.DecodeConfig(bytes.NewReader(raw))
	if decErr != nil {
		return "", "", 0, 0, fmt.Errorf("ảnh bản đồ %s bị lỗi cấu trúc: %w", ext, decErr)
	}
	if (ext == ".png" && format != "png") || (ext == ".jpg" && format != "jpeg") {
		return "", "", 0, 0, errors.New("định dạng ảnh không khớp chữ ký tệp")
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > 16384 || cfg.Height > 16384 {
		return "", "", 0, 0, errors.New("kích thước ảnh bản đồ không hợp lệ")
	}
	return ext, contentType, cfg.Width, cfg.Height, nil
}

type emapFloorView struct {
	eventstore.EmapFloor
	ImageURL string `json:"image_url"`
}

func toEmapFloorView(f eventstore.EmapFloor) emapFloorView {
	return emapFloorView{
		EmapFloor: f,
		ImageURL:  "/api/emap/floors/" + f.ID + "/image",
	}
}

func (s *Server) handleEmapFloors(w http.ResponseWriter, r *http.Request) {
	st := s.EventStore()
	if st == nil {
		writeErr(w, http.StatusServiceUnavailable, "event store chưa được kích hoạt")
		return
	}

	switch r.Method {
	case http.MethodGet:
		floors, err := st.ListFloors(r.Context())
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		views := make([]emapFloorView, 0, len(floors))
		for _, f := range floors {
			views = append(views, toEmapFloorView(f))
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":     true,
			"floors": views,
		})

	case http.MethodPost:
		s.handleEmapFloorUpsert(w, r, st)

	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) handleEmapFloorUpsert(w http.ResponseWriter, r *http.Request, st *eventstore.Store) {
	var (
		id        string
		name      string
		width     int
		height    int
		sortOrder int
		imgBytes  []byte
	)

	ct := strings.ToLower(r.Header.Get("Content-Type"))
	if strings.HasPrefix(ct, "multipart/form-data") {
		if err := r.ParseMultipartForm(maxEmapUploadBodyBytes); err != nil {
			writeErr(w, http.StatusRequestEntityTooLarge, "tệp tải lên vượt quá giới hạn 5 MiB hoặc lỗi multipart")
			return
		}
		id = strings.TrimSpace(r.FormValue("id"))
		name = strings.TrimSpace(r.FormValue("name"))
		width = atoiDefault(r.FormValue("width"), 0)
		height = atoiDefault(r.FormValue("height"), 0)
		sortOrder = atoiDefault(r.FormValue("sort_order"), atoiDefault(r.FormValue("sortOrder"), 0))

		file, _, fErr := r.FormFile("image")
		if fErr != nil {
			file, _, fErr = r.FormFile("file")
		}
		if fErr == nil {
			raw, rErr := io.ReadAll(io.LimitReader(file, maxEmapImageBytes+1))
			_ = file.Close()
			if rErr != nil {
				writeErr(w, http.StatusBadRequest, "không thể đọc tệp ảnh: "+rErr.Error())
				return
			}
			if len(raw) > maxEmapImageBytes {
				writeErr(w, http.StatusRequestEntityTooLarge, "ảnh bản đồ vượt quá giới hạn 5 MiB")
				return
			}
			imgBytes = raw
		}
	} else {
		var req struct {
			ID         string `json:"id"`
			Name       string `json:"name"`
			ImageB64   string `json:"image_b64"`
			ImageBase6 string `json:"imageBase64"`
			Width      int    `json:"width"`
			Height     int    `json:"height"`
			SortOrder  int    `json:"sort_order"`
			SortOrderC int    `json:"sortOrder"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
			return
		}
		id = strings.TrimSpace(req.ID)
		name = strings.TrimSpace(req.Name)
		width = req.Width
		height = req.Height
		sortOrder = req.SortOrder
		if sortOrder == 0 {
			sortOrder = req.SortOrderC
		}
		b64 := strings.TrimSpace(req.ImageB64)
		if b64 == "" {
			b64 = strings.TrimSpace(req.ImageBase6)
		}
		if b64 != "" {
			// Strip optional data URI prefix "data:image/png;base64,"
			if idx := strings.Index(b64, ","); idx >= 0 && strings.HasPrefix(strings.ToLower(b64[:idx]), "data:image/") {
				b64 = b64[idx+1:]
			}
			dec, err := base64.StdEncoding.DecodeString(b64)
			if err != nil {
				writeErr(w, http.StatusBadRequest, "image_b64 không hợp lệ: "+err.Error())
				return
			}
			if len(dec) > maxEmapImageBytes {
				writeErr(w, http.StatusRequestEntityTooLarge, "ảnh bản đồ vượt quá giới hạn 5 MiB")
				return
			}
			imgBytes = dec
		}
	}

	if name == "" {
		writeErr(w, http.StatusBadRequest, "tên tầng / bản đồ (name) là bắt buộc")
		return
	}
	if id == "" {
		id = randomHexID("floor")
	}
	if !safeW4IDRe.MatchString(id) {
		writeErr(w, http.StatusBadRequest, "id bản đồ không hợp lệ (chỉ cho phép chữ, số, _, -, .)")
		return
	}

	var imagePath string
	if len(imgBytes) > 0 {
		ext, _, imgW, imgH, err := validateFloorImage(imgBytes)
		if err != nil {
			code := http.StatusBadRequest
			if strings.Contains(err.Error(), "5 MiB") {
				code = http.StatusRequestEntityTooLarge
			}
			writeErr(w, code, err.Error())
			return
		}
		if width <= 0 {
			width = imgW
		}
		if height <= 0 {
			height = imgH
		}
		emapDir := s.emapUploadsDir()
		if err := os.MkdirAll(emapDir, 0o755); err != nil {
			writeErr(w, http.StatusInternalServerError, "không thể tạo thư mục lưu bản đồ: "+err.Error())
			return
		}
		// Remove alternate extension if replacing PNG with JPG or vice versa.
		for _, oldExt := range []string{".png", ".jpg"} {
			if oldExt != ext {
				_ = os.Remove(filepath.Join(emapDir, id+oldExt))
			}
		}
		dst := filepath.Join(emapDir, id+ext)
		if err := os.WriteFile(dst, imgBytes, 0o640); err != nil {
			writeErr(w, http.StatusInternalServerError, "lưu ảnh bản đồ thất bại: "+err.Error())
			return
		}
		imagePath = path.Join("emap", id+ext)
	} else {
		// Require existing floor image when updating metadata without a new upload.
		existing, err := st.GetFloor(r.Context(), id)
		if err != nil {
			writeErr(w, http.StatusBadRequest, "cần tải lên ảnh PNG hoặc JPG cho bản đồ mới")
			return
		}
		imagePath = existing.ImagePath
		if width <= 0 {
			width = existing.Width
		}
		if height <= 0 {
			height = existing.Height
		}
	}

	saved, err := st.UpsertFloor(r.Context(), eventstore.EmapFloor{
		ID:        id,
		Name:      name,
		ImagePath: imagePath,
		Width:     width,
		Height:    height,
		SortOrder: sortOrder,
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.recordW4Audit(r, "emap.floor.upsert", saved.ID, true, saved.Name)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":    true,
		"floor": toEmapFloorView(saved),
	})
}

func (s *Server) handleEmapFloorSubpath(w http.ResponseWriter, r *http.Request) {
	st := s.EventStore()
	if st == nil {
		writeErr(w, http.StatusServiceUnavailable, "event store chưa được kích hoạt")
		return
	}

	rest := strings.TrimPrefix(r.URL.Path, "/api/emap/floors/")
	rest = strings.Trim(rest, "/")
	if rest == "" {
		writeErr(w, http.StatusBadRequest, "thiếu mã bản đồ")
		return
	}
	parts := strings.Split(rest, "/")
	floorID := parts[0]
	if !safeW4IDRe.MatchString(floorID) {
		writeErr(w, http.StatusBadRequest, "mã bản đồ không hợp lệ")
		return
	}

	// GET /api/emap/floors/{id}/image
	if len(parts) == 2 && parts[1] == "image" {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		fl, err := st.GetFloor(r.Context(), floorID)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				writeErr(w, http.StatusNotFound, "không tìm thấy bản đồ")
				return
			}
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		fullPath, ok := s.resolveSafeEmapImagePath(fl.ImagePath)
		if !ok {
			writeErr(w, http.StatusNotFound, "ảnh bản đồ không tồn tại")
			return
		}
		raw, err := os.ReadFile(fullPath)
		if err != nil {
			writeErr(w, http.StatusNotFound, "ảnh bản đồ không tồn tại")
			return
		}
		ct := "image/jpeg"
		if strings.HasSuffix(strings.ToLower(fullPath), ".png") {
			ct = "image/png"
		}
		w.Header().Set("Content-Type", ct)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "private, max-age=300")
		w.WriteHeader(http.StatusOK)
		if r.Method != http.MethodHead {
			_, _ = w.Write(raw)
		}
		return
	}

	if len(parts) != 1 {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}

	switch r.Method {
	case http.MethodGet:
		fl, err := st.GetFloor(r.Context(), floorID)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				writeErr(w, http.StatusNotFound, "không tìm thấy bản đồ")
				return
			}
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":    true,
			"floor": toEmapFloorView(fl),
		})

	case http.MethodDelete:
		fl, err := st.GetFloor(r.Context(), floorID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		if err := st.DeleteFloor(r.Context(), floorID); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		if fl.ImagePath != "" {
			if fullPath, ok := s.resolveSafeEmapImagePath(fl.ImagePath); ok {
				_ = os.Remove(fullPath)
			}
		}
		s.recordW4Audit(r, "emap.floor.delete", floorID, true, fl.Name)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": floorID})

	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) resolveSafeEmapImagePath(rel string) (string, bool) {
	cleaned := filepath.Clean(filepath.FromSlash(strings.TrimSpace(rel)))
	if cleaned == "" || cleaned == "." || strings.HasPrefix(cleaned, "..") || filepath.IsAbs(cleaned) {
		return "", false
	}
	baseDir, err := filepath.Abs(s.emapUploadsDir())
	if err != nil {
		return "", false
	}
	// Accept either "emap/<file>" or "<file>" relative to uploadsDir.
	candidate := filepath.Join(s.w4UploadsDir(), cleaned)
	if !strings.HasPrefix(filepath.ToSlash(cleaned), "emap/") {
		candidate = filepath.Join(baseDir, filepath.Base(cleaned))
	}
	absCand, err := filepath.Abs(candidate)
	if err != nil {
		return "", false
	}
	if !strings.HasPrefix(absCand, baseDir+string(filepath.Separator)) {
		return "", false
	}
	return absCand, true
}

// --- E-Map Camera FOV Pins ---

type emapPinReq struct {
	ID        string   `json:"id"`
	FloorID   string   `json:"floor_id"`
	FloorIDC  string   `json:"floorId"`
	DeviceID  string   `json:"device_id"`
	DeviceIDC string   `json:"deviceId"`
	CameraID  string   `json:"camera_id"`
	CameraIDC string   `json:"cameraId"`
	Channel   int      `json:"channel"`
	Label     string   `json:"label"`
	XNorm     *float64 `json:"x_norm"`
	XNormC    *float64 `json:"xNorm"`
	X         *float64 `json:"x"`
	YNorm     *float64 `json:"y_norm"`
	YNormC    *float64 `json:"yNorm"`
	Y         *float64 `json:"y"`
	AngleDeg  *float64 `json:"angle_deg"`
	AngleDegC *float64 `json:"angleDeg"`
	Angle     *float64 `json:"angle"`
	FOVDeg    *float64 `json:"fov_deg"`
	FOVDegC   *float64 `json:"fovDeg"`
	FOV       *float64 `json:"fov"`
	RangeNorm *float64 `json:"range_norm"`
	RangeC    *float64 `json:"rangeNorm"`
	Range     *float64 `json:"range"`
	ZoneName  string   `json:"zone_name"`
	ZoneNameC string   `json:"zoneName"`
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func firstFloat(def float64, vals ...*float64) float64 {
	for _, v := range vals {
		if v != nil && !math.IsNaN(*v) && !math.IsInf(*v, 0) {
			return *v
		}
	}
	return def
}

func clampRange(v, minV, maxV float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < minV {
		return minV
	}
	if v > maxV {
		return maxV
	}
	return v
}

func (s *Server) handleEmapPins(w http.ResponseWriter, r *http.Request) {
	st := s.EventStore()
	if st == nil {
		writeErr(w, http.StatusServiceUnavailable, "event store chưa được kích hoạt")
		return
	}

	switch r.Method {
	case http.MethodGet:
		q := r.URL.Query()
		floorID := firstNonEmpty(q.Get("floor_id"), q.Get("floorId"))
		pins, err := st.ListPins(r.Context(), floorID)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":   true,
			"pins": pins,
		})

	case http.MethodPost:
		var req emapPinReq
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
			return
		}
		floorID := firstNonEmpty(req.FloorID, req.FloorIDC)
		devID := firstNonEmpty(req.DeviceID, req.DeviceIDC, req.CameraID, req.CameraIDC)
		if floorID == "" || devID == "" {
			writeErr(w, http.StatusBadRequest, "floor_id và device_id (hoặc camera_id) là bắt buộc")
			return
		}
		if _, err := st.GetFloor(r.Context(), floorID); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				writeErr(w, http.StatusNotFound, "không tìm thấy tầng bản đồ "+floorID)
				return
			}
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		pinID := strings.TrimSpace(req.ID)
		if pinID == "" {
			pinID = randomHexID("pin")
		}
		if !safeW4IDRe.MatchString(pinID) {
			writeErr(w, http.StatusBadRequest, "id pin không hợp lệ")
			return
		}

		angle := math.Mod(firstFloat(0, req.AngleDeg, req.AngleDegC, req.Angle), 360)
		if angle < 0 {
			angle += 360
		}
		pin := eventstore.EmapPin{
			ID:        pinID,
			FloorID:   floorID,
			DeviceID:  devID,
			Channel:   req.Channel,
			Label:     strings.TrimSpace(req.Label),
			XNorm:     clampRange(firstFloat(0.5, req.XNorm, req.XNormC, req.X), 0, 1),
			YNorm:     clampRange(firstFloat(0.5, req.YNorm, req.YNormC, req.Y), 0, 1),
			AngleDeg:  angle,
			FOVDeg:    clampRange(firstFloat(75, req.FOVDeg, req.FOVDegC, req.FOV), 10, 360),
			RangeNorm: clampRange(firstFloat(0.16, req.RangeNorm, req.RangeC, req.Range), 0.02, 1.0),
			ZoneName:  firstNonEmpty(req.ZoneName, req.ZoneNameC),
		}
		if pin.Label == "" && s.inv != nil {
			if d, ok := s.inv.Get(devID); ok && d.Name != "" {
				pin.Label = d.Name
			}
		}
		saved, err := st.UpsertPin(r.Context(), pin)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		s.recordW4Audit(r, "emap.pin.upsert", saved.ID, true, fmt.Sprintf("floor=%s device=%s", saved.FloorID, saved.DeviceID))
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":  true,
			"pin": saved,
		})

	case http.MethodDelete:
		pinID := strings.TrimSpace(r.URL.Query().Get("id"))
		if pinID == "" {
			writeErr(w, http.StatusBadRequest, "thiếu id pin cần xóa")
			return
		}
		if err := st.DeletePin(r.Context(), pinID); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		s.recordW4Audit(r, "emap.pin.delete", pinID, true, "")
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": pinID})

	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) handleEmapPinSubpath(w http.ResponseWriter, r *http.Request) {
	st := s.EventStore()
	if st == nil {
		writeErr(w, http.StatusServiceUnavailable, "event store chưa được kích hoạt")
		return
	}
	if r.Method != http.MethodDelete {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	pinID := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/emap/pins/"), "/")
	if pinID == "" || strings.Contains(pinID, "/") || !safeW4IDRe.MatchString(pinID) {
		writeErr(w, http.StatusBadRequest, "id pin không hợp lệ")
		return
	}
	if err := st.DeletePin(r.Context(), pinID); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.recordW4Audit(r, "emap.pin.delete", pinID, true, "")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": pinID})
}

// --- Cross-Camera Path Replay (GET /api/emap/journey) ---

type emapJourneyStopView struct {
	eventstore.JourneyStop
	GapSeconds   int64 `json:"gap_seconds"`
	SegmentIndex int   `json:"segment_index"`
}

func (s *Server) handleEmapJourney(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	st := s.EventStore()
	if st == nil {
		writeErr(w, http.StatusServiceUnavailable, "event store chưa được kích hoạt")
		return
	}

	q := r.URL.Query()
	plate := strings.TrimSpace(q.Get("plate"))
	person := strings.TrimSpace(q.Get("person"))
	trackID := firstNonEmpty(q.Get("track_id"), q.Get("trackId"))
	eventType := firstNonEmpty(q.Get("event_type"), q.Get("eventType"))
	maxGapMin := atoiDefault(firstNonEmpty(q.Get("max_gap_min"), q.Get("maxGapMinutes")), 15)
	if maxGapMin < 0 {
		maxGapMin = 0
	}
	limit := atoiDefault(q.Get("limit"), 200)

	fromUnix, err := parseFlexibleUnix(q.Get("from"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "from: "+err.Error())
		return
	}
	toUnix, err := parseFlexibleUnix(q.Get("to"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "to: "+err.Error())
		return
	}

	jq := eventstore.JourneyQuery{
		Plate:         plate,
		TrackID:       trackID,
		EventType:     eventType,
		FromUnix:      fromUnix,
		ToUnix:        toUnix,
		MaxGapMinutes: maxGapMin,
		Limit:         limit,
	}

	// If caller supplied person= without track_id=, first try as ReID track_id;
	// if no stops match, fall back to Vietnamese FTS5 person search joined with pins.
	var stops []eventstore.JourneyStop
	if person != "" && trackID == "" {
		jqTry := jq
		jqTry.TrackID = person
		stops, err = st.QueryJourney(r.Context(), jqTry)
		if err == nil && len(stops) == 0 {
			stops, err = queryJourneyByPersonText(r.Context(), st, person, jq)
		}
	} else {
		stops, err = st.QueryJourney(r.Context(), jq)
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}

	views := make([]emapJourneyStopView, 0, len(stops))
	pathParts := make([]string, 0, len(stops))
	maxGapSec := int64(maxGapMin) * 60
	segIdx := 1
	var prevTS int64
	for i, stp := range stops {
		var gap int64
		if i > 0 && prevTS > 0 {
			gap = stp.TSUnix - prevTS
			if maxGapSec > 0 && gap > maxGapSec {
				segIdx++
			}
		}
		prevTS = stp.TSUnix
		views = append(views, emapJourneyStopView{
			JourneyStop:  stp,
			GapSeconds:   gap,
			SegmentIndex: segIdx,
		})
		lbl := stp.Label
		if lbl == "" {
			lbl = stp.DeviceID
		}
		pathParts = append(pathParts, fmt.Sprintf("#%d %s", stp.Seq, lbl))
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":           true,
		"count":        len(views),
		"max_gap_min":  maxGapMin,
		"stops":        views,
		"path_summary": strings.Join(pathParts, " -> "),
	})
}

func queryJourneyByPersonText(ctx context.Context, st *eventstore.Store, person string, base eventstore.JourneyQuery) ([]eventstore.JourneyStop, error) {
	pins, err := st.ListPins(ctx, "")
	if err != nil || len(pins) == 0 {
		return []eventstore.JourneyStop{}, err
	}
	pinByDevCh := make(map[string]eventstore.EmapPin, len(pins))
	pinByDevAny := make(map[string]eventstore.EmapPin, len(pins))
	for _, p := range pins {
		pinByDevCh[fmt.Sprintf("%s|%d", p.DeviceID, p.Channel)] = p
		if _, ok := pinByDevAny[p.DeviceID]; !ok || p.Channel == 0 {
			pinByDevAny[p.DeviceID] = p
		}
	}

	sq := eventstore.SearchQuery{
		Plate:     base.Plate,
		EventType: base.EventType,
		FromUnix:  base.FromUnix,
		ToUnix:    base.ToUnix,
		Limit:     base.Limit,
	}
	lower := strings.ToLower(strings.TrimSpace(person))
	if lower == "true" || lower == "1" || lower == "any" {
		if sq.EventType == "" {
			sq.EventType = eventbus.EventHuman
		}
	} else {
		sq.Query = person
	}
	res, err := st.SearchEvents(ctx, sq)
	if err != nil {
		return nil, err
	}
	// SearchEvents returns newest first; sort chronologically for #1 -> #2 -> #3 path replay.
	items := res.Items
	sort.Slice(items, func(i, j int) bool {
		if items[i].TSUnix != items[j].TSUnix {
			return items[i].TSUnix < items[j].TSUnix
		}
		return items[i].ID < items[j].ID
	})
	stops := make([]eventstore.JourneyStop, 0, len(items))
	seq := 0
	for _, ev := range items {
		pin, ok := pinByDevCh[fmt.Sprintf("%s|%d", ev.DeviceID, ev.Channel)]
		if !ok {
			pin, ok = pinByDevAny[ev.DeviceID]
		}
		if !ok {
			continue
		}
		seq++
		lbl := pin.Label
		if lbl == "" {
			lbl = ev.DeviceName
		}
		snapURL := ""
		if ev.HasSnapshot {
			snapURL = "/api/events/snapshot?id=" + ev.ID
		}
		stops = append(stops, eventstore.JourneyStop{
			Seq:         seq,
			EventID:     ev.ID,
			TSUnix:      ev.TSUnix,
			TSISO:       ev.TSISO,
			FloorID:     pin.FloorID,
			PinID:       pin.ID,
			DeviceID:    ev.DeviceID,
			Channel:     ev.Channel,
			Label:       lbl,
			XNorm:       pin.XNorm,
			YNorm:       pin.YNorm,
			EventType:   ev.EventType,
			Plate:       ev.Plate,
			TrackID:     ev.TrackID,
			Summary:     ev.Summary,
			SnapshotURL: snapURL,
		})
	}
	return stops, nil
}

// --- Hierarchical Topology Tree (GET /api/topology) ---

type TopologyCameraNode struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	Vendor         string   `json:"vendor"`
	Host           string   `json:"host"`
	Port           int      `json:"port"`
	IsNVR          bool     `json:"is_nvr"`
	NVRID          string   `json:"nvr_id,omitempty"`
	NVRChannel     int      `json:"nvr_channel,omitempty"`
	Model          string   `json:"model,omitempty"`
	Tags           []string `json:"tags,omitempty"`
	EmapPinned     bool     `json:"emap_pinned"`
	EmapFloorID    string   `json:"emap_floor_id,omitempty"`
	EmapPinID      string   `json:"emap_pin_id,omitempty"`
	LiveHubStatus  string   `json:"livehub_status"`
	AIStatus       string   `json:"ai_status"`
	AIConnected    bool     `json:"ai_connected"`
	AIMode         string   `json:"ai_mode,omitempty"`
	AIEvents24h    int      `json:"ai_events_24h"`
	AILastEventAt  string   `json:"ai_last_event_at,omitempty"`
	AILastError    string   `json:"ai_last_error,omitempty"`
}

type TopologyNVRNode struct {
	TopologyCameraNode
	Channels []TopologyCameraNode `json:"channels"`
}

type TopologyBoxNode struct {
	BoxID             string               `json:"box_id"`
	BoxName           string               `json:"box_name"`
	Version           string               `json:"version"`
	EventStoreEnabled bool                 `json:"eventstore_enabled"`
	EventsEnabled     bool                 `json:"events_enabled"`
	LiveHubActive     int                  `json:"livehub_active_streams"`
	LiveHubViewers    int                  `json:"livehub_total_viewers"`
	LiveHubMaxStreams int                  `json:"livehub_max_streams"`
	NVRs              []TopologyNVRNode    `json:"nvrs"`
	DirectCameras     []TopologyCameraNode `json:"direct_cameras"`
}

type TopologySiteNode struct {
	Site  string            `json:"site"`
	Boxes []TopologyBoxNode `json:"boxes"`
}

type TopologyGraphNode struct {
	ID     string `json:"id"`
	Type   string `json:"type"` // site | box | nvr | camera
	Label  string `json:"label"`
	Status string `json:"status"`
}

type TopologyGraphEdge struct {
	From string `json:"from"`
	To   string `json:"to"`
	Rel  string `json:"rel"` // hosts | manages | linked_nvr
}

type TopologyResponse struct {
	OK           bool                `json:"ok"`
	BoxID        string              `json:"box_id"`
	GeneratedAt  string              `json:"generated_at"`
	TotalDevices int                 `json:"total_devices"`
	TotalNVRs    int                 `json:"total_nvrs"`
	TotalCameras int                 `json:"total_cameras"`
	Tree         []TopologySiteNode  `json:"tree"`
	Nodes        []TopologyGraphNode `json:"nodes"`
	Edges        []TopologyGraphEdge `json:"edges"`
}

func (s *Server) handleTopology(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	writeJSON(w, http.StatusOK, s.buildTopology(r.Context()))
}

func extractDeviceSite(d config.Device, defaultSite string) string {
	for _, raw := range d.Tags {
		t := strings.TrimSpace(raw)
		low := strings.ToLower(t)
		if strings.HasPrefix(low, "site:") {
			if v := strings.TrimSpace(t[5:]); v != "" {
				return v
			}
		}
		if strings.HasPrefix(low, "location:") {
			if v := strings.TrimSpace(t[9:]); v != "" {
				return v
			}
		}
	}
	return defaultSite
}

func (s *Server) buildTopology(ctx context.Context) TopologyResponse {
	boxID := firstNonEmpty(s.cfg.VMSUplink.BoxID, s.cfg.Events.BoxID, "kspcam-box")
	boxName := firstNonEmpty(s.cfg.VMSUplink.BoxName, boxID)
	defaultSite := "Default Site"

	var devices []config.Device
	if s.inv != nil {
		devices = s.inv.List()
	}

	// Collect AI collector runtime statuses.
	aiByDev := make(map[string]eventbus.CollectorStatus)
	eventsEnabled := false
	if s.events != nil {
		eventsEnabled = s.events.GetConfig().Enabled
		for _, cs := range s.events.CollectorStatuses() {
			aiByDev[cs.DeviceID] = cs
		}
	}

	// Collect E-Map pins & 24h event counts per device from EventStore.
	pinByDev := make(map[string]eventstore.EmapPin)
	events24hByDev := make(map[string]int)
	if st := s.EventStore(); st != nil {
		if pins, err := st.ListPins(ctx, ""); err == nil {
			for _, p := range pins {
				if _, ok := pinByDev[p.DeviceID]; !ok {
					pinByDev[p.DeviceID] = p
				}
			}
		}
		if db := st.DB(); db != nil {
			cutoff := time.Now().UTC().Unix() - 24*3600
			if rows, err := db.QueryContext(ctx, `SELECT device_id, COUNT(*) FROM security_events WHERE ts_unix >= ? GROUP BY device_id`, cutoff); err == nil {
				for rows.Next() {
					var devID string
					var cnt int
					if rows.Scan(&devID, &cnt) == nil {
						events24hByDev[devID] = cnt
					}
				}
				_ = rows.Close()
			}
		}
	}

	// Collect LiveHub summary stats.
	var liveActive, liveViewers, liveMax int
	liveStatusLabel := "standby"
	if s.liveHub != nil {
		hs := s.liveHub.Stats()
		liveActive = hs.ActiveStreams
		liveViewers = hs.TotalViewers
		liveMax = hs.MaxStreams
		if liveActive > 0 {
			liveStatusLabel = "active"
		}
	}

	// Identify NVRs (either flagged IsNVR or referenced as NVRID by another device).
	referencedNVRs := make(map[string]bool)
	for _, d := range devices {
		if d.NVRID != "" && d.NVRID != d.ID {
			referencedNVRs[d.NVRID] = true
		}
	}

	buildCamNode := func(d config.Device) TopologyCameraNode {
		name := d.Name
		if name == "" {
			name = d.ID
		}
		node := TopologyCameraNode{
			ID:            d.ID,
			Name:          name,
			Vendor:        string(d.Vendor),
			Host:          d.Host,
			Port:          d.Port,
			IsNVR:         d.IsNVR || referencedNVRs[d.ID],
			NVRID:         d.NVRID,
			NVRChannel:    d.NVRChannel,
			Model:         d.Model,
			Tags:          append([]string(nil), d.Tags...),
			LiveHubStatus: liveStatusLabel,
			AIStatus:      "idle",
			AIEvents24h:   events24hByDev[d.ID],
		}
		if pin, ok := pinByDev[d.ID]; ok {
			node.EmapPinned = true
			node.EmapFloorID = pin.FloorID
			node.EmapPinID = pin.ID
		}
		if cs, ok := aiByDev[d.ID]; ok {
			node.AIConnected = cs.Connected
			node.AIMode = cs.Mode
			node.AILastError = cs.LastError
			if !cs.LastEventAt.IsZero() {
				node.AILastEventAt = cs.LastEventAt.UTC().Format(time.RFC3339)
			}
			if cs.Connected {
				node.AIStatus = "online"
			} else if cs.LastError != "" {
				node.AIStatus = "error"
			} else {
				node.AIStatus = "offline"
			}
		} else if node.AIEvents24h > 0 {
			node.AIStatus = "active_24h"
		}
		return node
	}

	// Group by site -> NVR vs direct cameras.
	siteNamesSet := make(map[string]struct{})
	nvrNodesBySite := make(map[string]map[string]*TopologyNVRNode)
	nvrSiteLookup := make(map[string]string)
	var directBySite = make(map[string][]TopologyCameraNode)

	for _, d := range devices {
		if d.IsNVR || referencedNVRs[d.ID] {
			site := extractDeviceSite(d, defaultSite)
			siteNamesSet[site] = struct{}{}
			if nvrNodesBySite[site] == nil {
				nvrNodesBySite[site] = make(map[string]*TopologyNVRNode)
			}
			nvrNodesBySite[site][d.ID] = &TopologyNVRNode{
				TopologyCameraNode: buildCamNode(d),
				Channels:           []TopologyCameraNode{},
			}
			nvrSiteLookup[d.ID] = site
		}
	}

	totalNVRs := len(nvrSiteLookup)
	totalCams := 0
	for _, d := range devices {
		if d.IsNVR || referencedNVRs[d.ID] {
			continue
		}
		totalCams++
		camNode := buildCamNode(d)
		if d.NVRID != "" {
			if nvrSite, ok := nvrSiteLookup[d.NVRID]; ok {
				nvrNodesBySite[nvrSite][d.NVRID].Channels = append(nvrNodesBySite[nvrSite][d.NVRID].Channels, camNode)
				continue
			}
		}
		site := extractDeviceSite(d, defaultSite)
		siteNamesSet[site] = struct{}{}
		directBySite[site] = append(directBySite[site], camNode)
	}

	if len(siteNamesSet) == 0 {
		siteNamesSet[defaultSite] = struct{}{}
	}
	siteNames := make([]string, 0, len(siteNamesSet))
	for sn := range siteNamesSet {
		siteNames = append(siteNames, sn)
	}
	sort.Strings(siteNames)

	var (
		tree  []TopologySiteNode
		nodes []TopologyGraphNode
		edges []TopologyGraphEdge
	)
	for _, sn := range siteNames {
		siteNodeID := "site:" + sn
		boxNodeID := "box:" + boxID + ":" + sn
		nodes = append(nodes,
			TopologyGraphNode{ID: siteNodeID, Type: "site", Label: sn, Status: "online"},
			TopologyGraphNode{ID: boxNodeID, Type: "box", Label: boxName, Status: "online"},
		)
		edges = append(edges, TopologyGraphEdge{From: siteNodeID, To: boxNodeID, Rel: "hosts"})

		nvrs := make([]TopologyNVRNode, 0, len(nvrNodesBySite[sn]))
		for _, nvr := range nvrNodesBySite[sn] {
			sort.Slice(nvr.Channels, func(i, j int) bool {
				if nvr.Channels[i].NVRChannel != nvr.Channels[j].NVRChannel {
					return nvr.Channels[i].NVRChannel < nvr.Channels[j].NVRChannel
				}
				return nvr.Channels[i].ID < nvr.Channels[j].ID
			})
			nvrs = append(nvrs, *nvr)
		}
		sort.Slice(nvrs, func(i, j int) bool { return nvrs[i].ID < nvrs[j].ID })

		for _, nvr := range nvrs {
			nodes = append(nodes, TopologyGraphNode{ID: nvr.ID, Type: "nvr", Label: nvr.Name, Status: nvr.AIStatus})
			edges = append(edges, TopologyGraphEdge{From: boxNodeID, To: nvr.ID, Rel: "manages"})
			for _, ch := range nvr.Channels {
				nodes = append(nodes, TopologyGraphNode{ID: ch.ID, Type: "camera", Label: ch.Name, Status: ch.AIStatus})
				edges = append(edges, TopologyGraphEdge{From: nvr.ID, To: ch.ID, Rel: "linked_nvr"})
			}
		}

		direct := directBySite[sn]
		if direct == nil {
			direct = []TopologyCameraNode{}
		}
		sort.Slice(direct, func(i, j int) bool { return direct[i].ID < direct[j].ID })
		for _, cam := range direct {
			nodes = append(nodes, TopologyGraphNode{ID: cam.ID, Type: "camera", Label: cam.Name, Status: cam.AIStatus})
			edges = append(edges, TopologyGraphEdge{From: boxNodeID, To: cam.ID, Rel: "manages"})
		}

		tree = append(tree, TopologySiteNode{
			Site: sn,
			Boxes: []TopologyBoxNode{
				{
					BoxID:             boxID,
					BoxName:           boxName,
					Version:           s.version,
					EventStoreEnabled: s.EventStore() != nil,
					EventsEnabled:     eventsEnabled,
					LiveHubActive:     liveActive,
					LiveHubViewers:    liveViewers,
					LiveHubMaxStreams: liveMax,
					NVRs:              nvrs,
					DirectCameras:     direct,
				},
			},
		})
	}

	return TopologyResponse{
		OK:           true,
		BoxID:        boxID,
		GeneratedAt:  time.Now().UTC().Format(time.RFC3339),
		TotalDevices: len(devices),
		TotalNVRs:    totalNVRs,
		TotalCameras: totalCams,
		Tree:         tree,
		Nodes:        nodes,
		Edges:        edges,
	}
}
