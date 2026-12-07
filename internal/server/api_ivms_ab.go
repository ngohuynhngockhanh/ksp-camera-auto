package server

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/camera"
)

// registerIVMSABRoutes mounts the Phase A, B, and C iVMS-4200 configuration
// routes onto mux using the exact requireAuth + 8MiB body cap middleware
// convention from server.go.
func (s *Server) registerIVMSABRoutes(mux *http.ServeMux) {
	if mux == nil {
		return
	}
	api := func(h http.HandlerFunc) http.Handler {
		return s.requireAuth(limitBody(8<<20, h))
	}
	mux.Handle("/api/record-schedule", api(s.handleRecordSchedule))
	mux.Handle("/api/storage/property", api(s.handleStorageProperty))
	mux.Handle("/api/storage/mode", api(s.handleStorageProperty))
	mux.Handle("/api/audio", api(s.handleHikAudioFallback))
	mux.Handle("/api/osd-config", api(s.handleOSDConfig))
	mux.Handle("/api/privacy-mask", api(s.handlePrivacyMask))
	mux.Handle("/api/motion", api(s.handleMotion))
}

// writeIVMSCameraErr maps camera capability/validation/transport errors onto
// consistent HTTP status codes (400 invalid param, 403 authority denied, 501 unsupported, 502 gateway).
func writeIVMSCameraErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, camera.ErrInvalidParam):
		writeErr(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, camera.ErrAuthorityDenied):
		writeErr(w, http.StatusForbidden, err.Error())
	case errors.Is(err, camera.ErrUnsupported):
		writeErr(w, http.StatusNotImplemented, err.Error())
	default:
		writeErr(w, http.StatusBadGateway, err.Error())
	}
}

// --- Phase A: Recording Schedule & Storage Property ---

// handleRecordSchedule handles GET /api/record-schedule?id=&channel=&timeoutSeconds=
// and POST /api/record-schedule for cameras implementing camera.RecordScheduleManager.
func (s *Server) handleRecordSchedule(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.handleRecordScheduleGet(w, r)
	case http.MethodPost:
		s.handleRecordScheduleSet(w, r)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) handleRecordScheduleGet(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	id := q.Get("id")
	channel := atoiDefault(q.Get("channel"), 0)
	timeoutSeconds := atoiDefault(q.Get("timeoutSeconds"), 0)

	cam, ctx, cancel, ok := s.openDeviceCamera(w, r, id, timeoutSeconds)
	if !ok {
		return
	}
	defer cancel()
	defer cam.Close()

	rm, ok := cam.(camera.RecordScheduleManager)
	if !ok {
		writeErr(w, http.StatusNotImplemented, notDahuaErr)
		return
	}
	info, err := rm.GetRecordSchedule(ctx, channel)
	if err != nil {
		writeIVMSCameraErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

type recordScheduleSetReq struct {
	ID             string `json:"id"`
	Channel        int    `json:"channel"`
	TimeoutSeconds int    `json:"timeoutSeconds"`
	camera.RecordScheduleUpdate
}

func (s *Server) handleRecordScheduleSet(w http.ResponseWriter, r *http.Request) {
	var req recordScheduleSetReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	cam, ctx, cancel, ok := s.openDeviceCamera(w, r, req.ID, req.TimeoutSeconds)
	if !ok {
		return
	}
	defer cancel()
	defer cam.Close()

	rm, ok := cam.(camera.RecordScheduleManager)
	if !ok {
		writeErr(w, http.StatusNotImplemented, notDahuaErr)
		return
	}
	info, err := rm.SetRecordSchedule(ctx, req.Channel, req.RecordScheduleUpdate)
	if err != nil {
		writeIVMSCameraErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "schedule": info})
}

type storagePropertyReq struct {
	ID             string `json:"id"`
	HDNo           int    `json:"hdNo"`
	Attr           int    `json:"attr"`
	Name           string `json:"name,omitempty"`
	WorkMode       string `json:"workMode,omitempty"`
	Recycle        *bool  `json:"recycle,omitempty"`
	TimeoutSeconds int    `json:"timeoutSeconds"`
}

// handleStorageProperty handles POST /api/storage/property (and alias
// /api/storage/mode) to update an SD card or HDD bay's R/W attribute
// (0=ReadWrite, 1=Redundancy, 2=ReadOnly or named disk + workMode) and optional
// overwrite/recycle flag.
func (s *Server) handleStorageProperty(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req storagePropertyReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	cam, ctx, cancel, ok := s.openDeviceCamera(w, r, req.ID, req.TimeoutSeconds)
	if !ok {
		return
	}
	defer cancel()
	defer cam.Close()

	if req.Name != "" && req.WorkMode != "" {
		wm, ok := cam.(camera.StorageWorkModeManager)
		if !ok {
			writeErr(w, http.StatusNotImplemented, notDahuaErr)
			return
		}
		if err := wm.SetStorageWorkMode(ctx, req.Name, req.WorkMode); err != nil {
			writeIVMSCameraErr(w, err)
			return
		}
		if req.Recycle != nil {
			if rm, ok := cam.(camera.RecordScheduleManager); ok {
				if _, err := rm.SetRecordSchedule(ctx, 0, camera.RecordScheduleUpdate{RecycleRecord: req.Recycle}); err != nil {
					writeIVMSCameraErr(w, err)
					return
				}
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "name": req.Name, "workMode": req.WorkMode})
		return
	}

	rm, ok := cam.(camera.RecordScheduleManager)
	if !ok {
		writeErr(w, http.StatusNotImplemented, notDahuaErr)
		return
	}
	if err := rm.SetStorageProperty(ctx, req.HDNo, req.Attr, req.Recycle); err != nil {
		writeIVMSCameraErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// --- Phase B: Hikvision / EZVIZ Audio & Alarm Sound ---

// handleHikAudioFallback serves GET/POST /api/audio for cameras implementing
// camera.HikAudioManager (Hikvision/EZVIZ Port 8000/8443). It works both as the
// standalone /api/audio handler and as a delegation helper from any future
// vendor-dispatching handleAudio.
func (s *Server) handleHikAudioFallback(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.handleHikAudioGet(w, r)
	case http.MethodPost:
		s.handleHikAudioSet(w, r)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) handleHikAudioGet(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	id := q.Get("id")
	channel := atoiDefault(q.Get("channel"), 0)
	timeoutSeconds := atoiDefault(q.Get("timeoutSeconds"), 0)

	cam, ctx, cancel, ok := s.openDeviceCamera(w, r, id, timeoutSeconds)
	if !ok {
		return
	}
	defer cancel()
	defer cam.Close()

	am, ok := cam.(camera.HikAudioManager)
	if !ok {
		writeErr(w, http.StatusNotImplemented, notDahuaErr)
		return
	}
	cfg, err := am.GetHikAudio(ctx, channel)
	if err != nil {
		writeIVMSCameraErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, cfg)
}

type hikAudioSetReq struct {
	ID             string `json:"id"`
	Channel        int    `json:"channel"`
	TimeoutSeconds int    `json:"timeoutSeconds"`
	camera.HikAudioUpdate
}

func (s *Server) handleHikAudioSet(w http.ResponseWriter, r *http.Request) {
	var req hikAudioSetReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	cam, ctx, cancel, ok := s.openDeviceCamera(w, r, req.ID, req.TimeoutSeconds)
	if !ok {
		return
	}
	defer cancel()
	defer cam.Close()

	am, ok := cam.(camera.HikAudioManager)
	if !ok {
		writeErr(w, http.StatusNotImplemented, notDahuaErr)
		return
	}
	cfg, err := am.SetHikAudio(ctx, req.Channel, req.HikAudioUpdate)
	if err != nil {
		writeIVMSCameraErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "audio": cfg})
}

// --- Phase C: Full OSD, EZVIZ Logo Watermark, Privacy Mask & Motion Detection ---

// handleOSDConfig handles GET/POST /api/osd-config for cameras implementing
// camera.OSDConfigManager.
func (s *Server) handleOSDConfig(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.handleOSDConfigGet(w, r)
	case http.MethodPost:
		s.handleOSDConfigSet(w, r)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) handleOSDConfigGet(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	id := q.Get("id")
	channel := atoiDefault(q.Get("channel"), 0)
	timeoutSeconds := atoiDefault(q.Get("timeoutSeconds"), 0)

	cam, ctx, cancel, ok := s.openDeviceCamera(w, r, id, timeoutSeconds)
	if !ok {
		return
	}
	defer cancel()
	defer cam.Close()

	om, ok := cam.(camera.OSDConfigManager)
	if !ok {
		writeErr(w, http.StatusNotImplemented, notDahuaErr)
		return
	}
	info, err := om.GetOSDConfig(ctx, channel)
	if err != nil {
		writeIVMSCameraErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

type osdConfigSetReq struct {
	ID             string `json:"id"`
	Channel        int    `json:"channel"`
	TimeoutSeconds int    `json:"timeoutSeconds"`
	camera.OSDConfigUpdate
}

func (s *Server) handleOSDConfigSet(w http.ResponseWriter, r *http.Request) {
	var req osdConfigSetReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	cam, ctx, cancel, ok := s.openDeviceCamera(w, r, req.ID, req.TimeoutSeconds)
	if !ok {
		return
	}
	defer cancel()
	defer cam.Close()

	om, ok := cam.(camera.OSDConfigManager)
	if !ok {
		writeErr(w, http.StatusNotImplemented, notDahuaErr)
		return
	}
	info, err := om.SetOSDConfig(ctx, req.Channel, req.OSDConfigUpdate)
	if err != nil {
		writeIVMSCameraErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "osd": info})
}

// handlePrivacyMask handles GET/POST /api/privacy-mask for cameras implementing
// camera.PrivacyMaskManager.
func (s *Server) handlePrivacyMask(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.handlePrivacyMaskGet(w, r)
	case http.MethodPost:
		s.handlePrivacyMaskSet(w, r)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) handlePrivacyMaskGet(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	id := q.Get("id")
	channel := atoiDefault(q.Get("channel"), 0)
	timeoutSeconds := atoiDefault(q.Get("timeoutSeconds"), 0)

	cam, ctx, cancel, ok := s.openDeviceCamera(w, r, id, timeoutSeconds)
	if !ok {
		return
	}
	defer cancel()
	defer cam.Close()

	pm, ok := cam.(camera.PrivacyMaskManager)
	if !ok {
		writeErr(w, http.StatusNotImplemented, notDahuaErr)
		return
	}
	cfg, err := pm.GetPrivacyMask(ctx, channel)
	if err != nil {
		writeIVMSCameraErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, cfg)
}

type privacyMaskSetReq struct {
	ID             string `json:"id"`
	Channel        int    `json:"channel"`
	TimeoutSeconds int    `json:"timeoutSeconds"`
	camera.PrivacyMaskUpdate
}

func (s *Server) handlePrivacyMaskSet(w http.ResponseWriter, r *http.Request) {
	var req privacyMaskSetReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	cam, ctx, cancel, ok := s.openDeviceCamera(w, r, req.ID, req.TimeoutSeconds)
	if !ok {
		return
	}
	defer cancel()
	defer cam.Close()

	pm, ok := cam.(camera.PrivacyMaskManager)
	if !ok {
		writeErr(w, http.StatusNotImplemented, notDahuaErr)
		return
	}
	cfg, err := pm.SetPrivacyMask(ctx, req.Channel, req.PrivacyMaskUpdate)
	if err != nil {
		writeIVMSCameraErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "privacyMask": cfg})
}

// handleMotion handles GET/POST /api/motion for cameras implementing
// camera.MotionManager.
func (s *Server) handleMotion(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.handleMotionGet(w, r)
	case http.MethodPost:
		s.handleMotionSet(w, r)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) handleMotionGet(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	id := q.Get("id")
	channel := atoiDefault(q.Get("channel"), 0)
	timeoutSeconds := atoiDefault(q.Get("timeoutSeconds"), 0)

	cam, ctx, cancel, ok := s.openDeviceCamera(w, r, id, timeoutSeconds)
	if !ok {
		return
	}
	defer cancel()
	defer cam.Close()

	mm, ok := cam.(camera.MotionManager)
	if !ok {
		writeErr(w, http.StatusNotImplemented, notDahuaErr)
		return
	}
	info, err := mm.GetMotionConfig(ctx, channel)
	if err != nil {
		writeIVMSCameraErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

type motionSetReq struct {
	ID             string `json:"id"`
	Channel        int    `json:"channel"`
	TimeoutSeconds int    `json:"timeoutSeconds"`
	camera.MotionConfigUpdate
}

func (s *Server) handleMotionSet(w http.ResponseWriter, r *http.Request) {
	var req motionSetReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	cam, ctx, cancel, ok := s.openDeviceCamera(w, r, req.ID, req.TimeoutSeconds)
	if !ok {
		return
	}
	defer cancel()
	defer cam.Close()

	mm, ok := cam.(camera.MotionManager)
	if !ok {
		writeErr(w, http.StatusNotImplemented, notDahuaErr)
		return
	}
	info, err := mm.SetMotionConfig(ctx, req.Channel, req.MotionConfigUpdate)
	if err != nil {
		writeIVMSCameraErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "motion": info})
}
