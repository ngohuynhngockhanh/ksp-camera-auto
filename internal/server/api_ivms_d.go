package server

import (
	"encoding/json"
	"net/http"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/camera"
)

// registerIVMSDRoutes mounts the Phase D iVMS-4200 configuration routes onto
// mux using the exact requireAuth + 8MiB body cap middleware convention.
func (s *Server) registerIVMSDRoutes(mux *http.ServeMux) {
	if mux == nil {
		return
	}
	api := func(h http.HandlerFunc) http.Handler {
		return s.requireAuth(limitBody(8<<20, h))
	}
	mux.Handle("/api/exceptions", api(s.handleExceptions))
	mux.Handle("/api/ezviz-cloud", api(s.handleEzvizCloud))
	mux.Handle("/api/cloud-p2p", api(s.handleEzvizCloud))
	mux.Handle("/api/network-advanced", api(s.handleNetworkAdvanced))
	mux.Handle("/api/security", api(s.handleSecurity))
	mux.Handle("/api/capabilities", api(s.handleCapabilities))
}

// --- Phase D.1: Exception Alarm Linkages (/api/exceptions) ---

func (s *Server) handleExceptions(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.handleExceptionsGet(w, r)
	case http.MethodPost:
		s.handleExceptionsSet(w, r)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) handleExceptionsGet(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	cam, ctx, cancel, ok := s.openDeviceCamera(w, r, q.Get("id"), atoiDefault(q.Get("timeoutSeconds"), 0))
	if !ok {
		return
	}
	defer cancel()
	defer cam.Close()

	em, ok := cam.(camera.ExceptionManager)
	if !ok {
		writeErr(w, http.StatusNotImplemented, notDahuaErr)
		return
	}
	cfg, err := em.GetExceptions(ctx)
	if err != nil {
		writeIVMSCameraErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, cfg)
}

type exceptionsSetReq struct {
	ID             string `json:"id"`
	TimeoutSeconds int    `json:"timeoutSeconds"`
	camera.ExceptionsUpdate
}

func (s *Server) handleExceptionsSet(w http.ResponseWriter, r *http.Request) {
	var req exceptionsSetReq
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

	em, ok := cam.(camera.ExceptionManager)
	if !ok {
		writeErr(w, http.StatusNotImplemented, notDahuaErr)
		return
	}
	cfg, err := em.SetExceptions(ctx, req.ExceptionsUpdate)
	if err != nil {
		writeIVMSCameraErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "exceptions": cfg})
}

// --- Phase D.2: EZVIZ / Hik-Connect Cloud Access (/api/ezviz-cloud) ---

func (s *Server) handleEzvizCloud(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.handleEzvizCloudGet(w, r)
	case http.MethodPost:
		s.handleEzvizCloudSet(w, r)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) handleEzvizCloudGet(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	cam, ctx, cancel, ok := s.openDeviceCamera(w, r, q.Get("id"), atoiDefault(q.Get("timeoutSeconds"), 0))
	if !ok {
		return
	}
	defer cancel()
	defer cam.Close()

	cm, ok := cam.(camera.EzvizCloudManager)
	if !ok {
		writeErr(w, http.StatusNotImplemented, notDahuaErr)
		return
	}
	info, err := cm.GetEzvizCloud(ctx)
	if err != nil {
		writeIVMSCameraErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

type ezvizCloudSetReq struct {
	ID             string `json:"id"`
	TimeoutSeconds int    `json:"timeoutSeconds"`
	camera.EzvizCloudUpdate
}

func (s *Server) handleEzvizCloudSet(w http.ResponseWriter, r *http.Request) {
	var req ezvizCloudSetReq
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

	cm, ok := cam.(camera.EzvizCloudManager)
	if !ok {
		writeErr(w, http.StatusNotImplemented, notDahuaErr)
		return
	}
	info, err := cm.SetEzvizCloud(ctx, req.EzvizCloudUpdate)
	if err != nil {
		writeIVMSCameraErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "cloud": info})
}

// --- Phase D.3: Service Ports, MTU & UPnP / NAT (/api/network-advanced) ---

func (s *Server) handleNetworkAdvanced(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.handleNetworkAdvancedGet(w, r)
	case http.MethodPost:
		s.handleNetworkAdvancedSet(w, r)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) handleNetworkAdvancedGet(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	cam, ctx, cancel, ok := s.openDeviceCamera(w, r, q.Get("id"), atoiDefault(q.Get("timeoutSeconds"), 0))
	if !ok {
		return
	}
	defer cancel()
	defer cam.Close()

	nm, ok := cam.(camera.NetworkAdvancedManager)
	if !ok {
		writeErr(w, http.StatusNotImplemented, notDahuaErr)
		return
	}
	info, err := nm.GetNetworkAdvanced(ctx)
	if err != nil {
		writeIVMSCameraErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

type networkAdvancedSetReq struct {
	ID             string `json:"id"`
	TimeoutSeconds int    `json:"timeoutSeconds"`
	camera.NetworkAdvancedUpdate
}

func (s *Server) handleNetworkAdvancedSet(w http.ResponseWriter, r *http.Request) {
	var req networkAdvancedSetReq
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

	nm, ok := cam.(camera.NetworkAdvancedManager)
	if !ok {
		writeErr(w, http.StatusNotImplemented, notDahuaErr)
		return
	}
	info, rebootRecommended, err := nm.SetNetworkAdvanced(ctx, req.NetworkAdvancedUpdate)
	if err != nil {
		writeIVMSCameraErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                true,
		"networkAdvanced":   info,
		"rebootRecommended": rebootRecommended,
	})
}

// --- Phase D.4: Security Hardening & Device Name (/api/security) ---

func (s *Server) handleSecurity(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.handleSecurityGet(w, r)
	case http.MethodPost:
		s.handleSecuritySet(w, r)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) handleSecurityGet(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	cam, ctx, cancel, ok := s.openDeviceCamera(w, r, q.Get("id"), atoiDefault(q.Get("timeoutSeconds"), 0))
	if !ok {
		return
	}
	defer cancel()
	defer cam.Close()

	sm, ok := cam.(camera.SecurityManager)
	if !ok {
		writeErr(w, http.StatusNotImplemented, notDahuaErr)
		return
	}
	info, err := sm.GetSecurityConfig(ctx)
	if err != nil {
		writeIVMSCameraErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

type securitySetReq struct {
	ID             string `json:"id"`
	TimeoutSeconds int    `json:"timeoutSeconds"`
	camera.SecurityConfigUpdate
}

func (s *Server) handleSecuritySet(w http.ResponseWriter, r *http.Request) {
	var req securitySetReq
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

	sm, ok := cam.(camera.SecurityManager)
	if !ok {
		writeErr(w, http.StatusNotImplemented, notDahuaErr)
		return
	}
	info, err := sm.SetSecurityConfig(ctx, req.SecurityConfigUpdate)
	if err != nil {
		writeIVMSCameraErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "security": info})
}

// --- Phase D.5: Dynamic Per-SKU Device Capabilities (/api/capabilities) ---

func (s *Server) handleCapabilities(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	q := r.URL.Query()
	cam, ctx, cancel, ok := s.openDeviceCamera(w, r, q.Get("id"), atoiDefault(q.Get("timeoutSeconds"), 0))
	if !ok {
		return
	}
	defer cancel()
	defer cam.Close()

	cm, ok := cam.(camera.CapabilitiesManager)
	if !ok {
		writeErr(w, http.StatusNotImplemented, notDahuaErr)
		return
	}
	info, err := cm.GetDeviceCapabilities(ctx)
	if err != nil {
		writeIVMSCameraErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}
