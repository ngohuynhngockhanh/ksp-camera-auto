package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/camera"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
)

const restoreSafeConfirmToken = "RESTORE_EXCEPT_NETWORK"

// registerSmartPSSRoutes mounts the Pure-Go Dahua/KBVision/Imou SmartPSS REST
// routes onto mux using the standard requireAuth + 8MiB body cap middleware.
func (s *Server) registerSmartPSSRoutes(mux *http.ServeMux) {
	if mux == nil {
		return
	}
	api := func(h http.HandlerFunc) http.Handler {
		return s.requireAuth(limitBody(8<<20, h))
	}
	mux.Handle("/api/ptz/presets", api(s.handlePTZPresets))
	mux.Handle("/api/storage/smart", api(s.handleStorageSmart))
	mux.Handle("/api/system/telemetry", api(s.handleSystemTelemetry))
	mux.Handle("/api/smd", api(s.handleSMD))
	mux.Handle("/api/deterrence", api(s.handleDeterrence))
	mux.Handle("/api/ptz/imou-extras", api(s.handleImouPTZExtras))
	mux.Handle("/api/nvr/channels/live", api(s.handleNVRChannelsLive))
	mux.Handle("/api/nvr/channels/discover", api(s.handleNVRChannelsDiscover))
	mux.Handle("/api/nvr/channels/manage", api(s.handleNVRChannelsManage))
	mux.Handle("/api/device-logs", api(s.handleDeviceLogs))
	mux.Handle("/api/users-sessions", api(s.handleUsersSessions))
	mux.Handle("/api/users-sessions/kick", api(s.handleUsersSessionsKick))
	mux.Handle("/api/users-sessions/user", api(s.handleUsersSessionsUser))
	mux.Handle("/api/config/backup", api(s.handleConfigBackup))
	mux.Handle("/api/config/restore-safe", api(s.handleConfigRestoreSafe))
}

// --- PTZ Presets List (GET /api/ptz/presets) ---

func (s *Server) handlePTZPresets(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	q := r.URL.Query()
	id := q.Get("id")
	reqChannel := atoiDefault(q.Get("channel"), 0)
	cam, channel, ctx, cancel, ok := s.openDeviceCameraForChannel(w, r, id, reqChannel, atoiDefault(q.Get("timeoutSeconds"), 0))
	if !ok {
		return
	}
	defer cancel()
	defer cam.Close()

	pm, ok := cam.(camera.PTZPresetManager)
	if !ok {
		writeErr(w, http.StatusNotImplemented, "thiết bị không hỗ trợ đọc danh sách điểm đặt sẵn PTZ")
		return
	}
	presets, err := pm.GetPTZPresets(ctx, channel)
	if err != nil {
		writeIVMSCameraErr(w, err)
		return
	}
	if presets == nil {
		presets = []camera.PTZPresetInfo{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id":      id,
		"channel": channel,
		"presets": presets,
	})
}

// --- 1. HDD S.M.A.R.T. & SD CID Health (GET /api/storage/smart) ---

func (s *Server) handleStorageSmart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	q := r.URL.Query()
	id := q.Get("id")
	cam, ctx, cancel, ok := s.openDeviceCamera(w, r, id, atoiDefault(q.Get("timeoutSeconds"), 0))
	if !ok {
		return
	}
	defer cancel()
	defer cam.Close()

	hd, ok := cam.(camera.HDDHealthDevice)
	if !ok {
		writeErr(w, http.StatusNotImplemented, "thiết bị không hỗ trợ đọc sức khỏe ổ cứng S.M.A.R.T.")
		return
	}
	disks, err := hd.GetHDDHealth(ctx)
	if err != nil {
		writeIVMSCameraErr(w, err)
		return
	}
	if disks == nil {
		disks = []camera.HDDHealthInfo{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id":    id,
		"disks": disks,
	})
}

// --- 2. System Telemetry (GET /api/system/telemetry) ---

func (s *Server) handleSystemTelemetry(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	q := r.URL.Query()
	id := q.Get("id")
	cam, ctx, cancel, ok := s.openDeviceCamera(w, r, id, atoiDefault(q.Get("timeoutSeconds"), 0))
	if !ok {
		return
	}
	defer cancel()
	defer cam.Close()

	td, ok := cam.(camera.SystemTelemetryDevice)
	if !ok {
		writeErr(w, http.StatusNotImplemented, "thiết bị không hỗ trợ đọc tài nguyên hệ thống")
		return
	}
	info, err := td.GetSystemTelemetry(ctx)
	if err != nil {
		writeIVMSCameraErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		ID string `json:"id"`
		camera.SystemTelemetryInfo
	}{
		ID:                  id,
		SystemTelemetryInfo: info,
	})
}

// --- 3. Smart Motion Detection (GET/POST /api/smd) ---

func (s *Server) handleSMD(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.handleSMDGet(w, r)
	case http.MethodPost:
		s.handleSMDSet(w, r)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) handleSMDGet(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	cam, ctx, cancel, ok := s.openDeviceCamera(w, r, q.Get("id"), atoiDefault(q.Get("timeoutSeconds"), 0))
	if !ok {
		return
	}
	defer cancel()
	defer cam.Close()

	sm, ok := cam.(camera.SMDManager)
	if !ok {
		writeErr(w, http.StatusNotImplemented, "thiết bị không hỗ trợ Smart Motion Detection (SMD)")
		return
	}
	info, err := sm.GetSMD(ctx, atoiDefault(q.Get("channel"), 0))
	if err != nil {
		writeIVMSCameraErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

type smdSetReq struct {
	ID             string `json:"id"`
	Channel        int    `json:"channel"`
	TimeoutSeconds int    `json:"timeoutSeconds"`
	camera.SMDConfigUpdate
}

func (s *Server) handleSMDSet(w http.ResponseWriter, r *http.Request) {
	var req smdSetReq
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

	sm, ok := cam.(camera.SMDManager)
	if !ok {
		writeErr(w, http.StatusNotImplemented, "thiết bị không hỗ trợ Smart Motion Detection (SMD)")
		return
	}
	info, err := sm.SetSMD(ctx, req.Channel, req.SMDConfigUpdate)
	if err != nil {
		writeIVMSCameraErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		OK  bool                 `json:"ok"`
		SMD camera.SMDConfigInfo `json:"smd"`
		camera.SMDConfigInfo
	}{
		OK:            true,
		SMD:           info,
		SMDConfigInfo: info,
	})
}

// --- 4. Active Deterrence (GET/POST /api/deterrence) ---

func (s *Server) handleDeterrence(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.handleDeterrenceGet(w, r)
	case http.MethodPost:
		s.handleDeterrenceTrigger(w, r)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) handleDeterrenceGet(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	cam, ctx, cancel, ok := s.openDeviceCamera(w, r, q.Get("id"), atoiDefault(q.Get("timeoutSeconds"), 0))
	if !ok {
		return
	}
	defer cancel()
	defer cam.Close()

	dm, ok := cam.(camera.DeterrenceManager)
	if !ok {
		writeErr(w, http.StatusNotImplemented, "thiết bị không hỗ trợ răn đe chủ động (Active Deterrence)")
		return
	}
	info, err := dm.GetDeterrence(ctx, atoiDefault(q.Get("channel"), 0))
	if err != nil {
		writeIVMSCameraErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

const (
	deterrencePulseMinMs     = 200
	deterrencePulseMaxMs     = 10000
	deterrencePulseDefaultMs = 1500
)

var errDeterrenceDeviceNotFound = errors.New("device not found")

type alarmOutTriggerer interface {
	TriggerAlarmOut(ctx context.Context, channel int, enable bool, pulseMs int) error
}

// NormalizeDeterrenceTarget canonicalizes deterrence targets for /api/deterrence
// and /api/vms/deterrence:
//   - "white_light" (aliases: "light", "whitelight", "spotlight")
//   - "speaker" (aliases: "siren", "alarm")
//   - "alarm_out" (aliases: "alarmout", "relay", "barrier")
func NormalizeDeterrenceTarget(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "white_light", "whitelight", "light", "spotlight":
		return "white_light", nil
	case "speaker", "siren", "alarm":
		return "speaker", nil
	case "alarm_out", "alarmout", "relay", "barrier":
		return "alarm_out", nil
	default:
		return "", fmt.Errorf("target %q must be white_light, speaker, or alarm_out: %w", raw, camera.ErrInvalidParam)
	}
}

// ClampDeterrencePulseMs clamps an optional relay pulse duration into [200, 10000] ms
// (defaulting to 1500 ms when <= 0).
func ClampDeterrencePulseMs(pulseMs int) int {
	if pulseMs <= 0 {
		return deterrencePulseDefaultMs
	}
	if pulseMs < deterrencePulseMinMs {
		return deterrencePulseMinMs
	}
	if pulseMs > deterrencePulseMaxMs {
		return deterrencePulseMaxMs
	}
	return pulseMs
}

type deterrenceTriggerReq struct {
	ID             string `json:"id"`
	Channel        int    `json:"channel"`
	Target         string `json:"target"`
	Enable         bool   `json:"enable"`
	PulseMs        int    `json:"pulseMs,omitempty"`
	TimeoutSeconds int    `json:"timeoutSeconds"`
}

// DeterrenceResult is returned by Server.triggerDeterrence (shared by
// POST /api/deterrence and /api/vms/deterrence).
type DeterrenceResult struct {
	Target  string                `json:"target"`
	Enable  bool                  `json:"enable"`
	PulseMs int                   `json:"pulseMs,omitempty"`
	Info    camera.DeterrenceInfo `json:"deterrence"`
}

// triggerDeterrence validates and executes an Active Deterrence or relay
// alarm_out action on a configured camera.
func (s *Server) triggerDeterrence(ctx context.Context, req deterrenceTriggerReq) (DeterrenceResult, error) {
	normTarget, err := NormalizeDeterrenceTarget(req.Target)
	if err != nil {
		return DeterrenceResult{}, err
	}
	effPulseMs := 0
	if normTarget == "alarm_out" && req.Enable {
		effPulseMs = ClampDeterrencePulseMs(req.PulseMs)
	} else if req.PulseMs > 0 {
		effPulseMs = ClampDeterrencePulseMs(req.PulseMs)
	}

	d, found := s.inv.Get(strings.TrimSpace(req.ID))
	if !found {
		return DeterrenceResult{}, errDeterrenceDeviceNotFound
	}
	to := s.reqTimeout(req.TimeoutSeconds)
	callCtx, cancel := context.WithTimeout(ctx, to)
	defer cancel()

	cam, err := openCamera(callCtx, d, to)
	if err != nil {
		return DeterrenceResult{}, err
	}
	defer cam.Close()

	if normTarget == "alarm_out" {
		if ao, ok := cam.(alarmOutTriggerer); ok {
			if err := ao.TriggerAlarmOut(callCtx, req.Channel, req.Enable, effPulseMs); err != nil {
				return DeterrenceResult{}, err
			}
			var info camera.DeterrenceInfo
			if dm, ok := cam.(camera.DeterrenceManager); ok {
				if cur, gerr := dm.GetDeterrence(callCtx, req.Channel); gerr == nil {
					info = cur
				}
			}
			return DeterrenceResult{
				Target:  normTarget,
				Enable:  req.Enable,
				PulseMs: effPulseMs,
				Info:    info,
			}, nil
		}
		if dm, ok := cam.(camera.DeterrenceManager); ok {
			info, err := dm.TriggerDeterrence(callCtx, req.Channel, normTarget, req.Enable)
			if err != nil {
				if errors.Is(err, camera.ErrInvalidParam) {
					return DeterrenceResult{}, fmt.Errorf("thiết bị chưa hỗ trợ ngõ ra relay alarm_out: %w", camera.ErrUnsupported)
				}
				return DeterrenceResult{}, err
			}
			if req.Enable && effPulseMs > 0 {
				s.scheduleAlarmOutPulseOff(d, req.Channel, effPulseMs, to)
			}
			return DeterrenceResult{
				Target:  normTarget,
				Enable:  req.Enable,
				PulseMs: effPulseMs,
				Info:    info,
			}, nil
		}
		return DeterrenceResult{}, fmt.Errorf("thiết bị không hỗ trợ ngõ ra relay alarm_out: %w", camera.ErrUnsupported)
	}

	dm, ok := cam.(camera.DeterrenceManager)
	if !ok {
		return DeterrenceResult{}, fmt.Errorf("thiết bị không hỗ trợ răn đe chủ động (Active Deterrence): %w", camera.ErrUnsupported)
	}
	info, err := dm.TriggerDeterrence(callCtx, req.Channel, normTarget, req.Enable)
	if err != nil {
		return DeterrenceResult{}, err
	}
	return DeterrenceResult{
		Target:  normTarget,
		Enable:  req.Enable,
		PulseMs: effPulseMs,
		Info:    info,
	}, nil
}

func (s *Server) scheduleAlarmOutPulseOff(d config.Device, channel, pulseMs int, timeout time.Duration) {
	stopCh := s.uploadsStop
	go func() {
		timer := time.NewTimer(time.Duration(pulseMs) * time.Millisecond)
		defer timer.Stop()
		if stopCh != nil {
			select {
			case <-stopCh:
				return
			case <-timer.C:
			}
		} else {
			<-timer.C
		}
		offCtx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		cam, err := openCamera(offCtx, d, timeout)
		if err != nil {
			return
		}
		defer cam.Close()
		if dm, ok := cam.(camera.DeterrenceManager); ok {
			_, _ = dm.TriggerDeterrence(offCtx, channel, "alarm_out", false)
		}
	}()
}

func (s *Server) handleDeterrenceTrigger(w http.ResponseWriter, r *http.Request) {
	var req deterrenceTriggerReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if strings.TrimSpace(req.Target) == "" {
		writeErr(w, http.StatusBadRequest, "target is required (white_light, speaker, or alarm_out)")
		return
	}
	res, err := s.triggerDeterrence(r.Context(), req)
	if err != nil {
		if errors.Is(err, errDeterrenceDeviceNotFound) {
			writeErr(w, http.StatusNotFound, "device not found")
			return
		}
		writeIVMSCameraErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		OK         bool                  `json:"ok"`
		Target     string                `json:"target"`
		PulseMs    int                   `json:"pulseMs,omitempty"`
		Deterrence camera.DeterrenceInfo `json:"deterrence"`
		camera.DeterrenceInfo
	}{
		OK:             true,
		Target:         res.Target,
		PulseMs:        res.PulseMs,
		Deterrence:     res.Info,
		DeterrenceInfo: res.Info,
	})
}

// --- 5. Imou PTZ Extras (GET/POST /api/ptz/imou-extras) ---

func (s *Server) handleImouPTZExtras(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.handleImouPTZExtrasGet(w, r)
	case http.MethodPost:
		s.handleImouPTZExtrasSet(w, r)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) handleImouPTZExtrasGet(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	cam, effChannel, ctx, cancel, ok := s.openDeviceCameraForChannel(w, r, q.Get("id"), atoiDefault(q.Get("channel"), 0), atoiDefault(q.Get("timeoutSeconds"), 0))
	if !ok {
		return
	}
	defer cancel()
	defer cam.Close()

	im, ok := cam.(camera.ImouPTZExtrasManager)
	if !ok {
		writeErr(w, http.StatusNotImplemented, "thiết bị không hỗ trợ Imou PTZ Extras")
		return
	}
	info, err := im.GetImouPTZExtras(ctx, effChannel)
	if err != nil {
		writeIVMSCameraErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

type imouPTZExtrasSetReq struct {
	ID             string `json:"id"`
	Channel        int    `json:"channel"`
	TimeoutSeconds int    `json:"timeoutSeconds"`
	camera.ImouPTZExtrasUpdate
}

func (s *Server) handleImouPTZExtrasSet(w http.ResponseWriter, r *http.Request) {
	var req imouPTZExtrasSetReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	cam, effChannel, ctx, cancel, ok := s.openDeviceCameraForChannel(w, r, req.ID, req.Channel, req.TimeoutSeconds)
	if !ok {
		return
	}
	defer cancel()
	defer cam.Close()

	im, ok := cam.(camera.ImouPTZExtrasManager)
	if !ok {
		writeErr(w, http.StatusNotImplemented, "thiết bị không hỗ trợ Imou PTZ Extras")
		return
	}
	info, err := im.SetImouPTZExtras(ctx, effChannel, req.ImouPTZExtrasUpdate)
	if err != nil {
		writeIVMSCameraErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		OK         bool                     `json:"ok"`
		ImouExtras camera.ImouPTZExtrasInfo `json:"imouExtras"`
		camera.ImouPTZExtrasInfo
	}{
		OK:                true,
		ImouExtras:        info,
		ImouPTZExtrasInfo: info,
	})
}

// --- 6. NVR Live Channels, LAN Discovery & Channel Management ---

func (s *Server) handleNVRChannelsLive(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	q := r.URL.Query()
	id := q.Get("id")
	cam, ctx, cancel, ok := s.openDeviceCamera(w, r, id, atoiDefault(q.Get("timeoutSeconds"), 0))
	if !ok {
		return
	}
	defer cancel()
	defer cam.Close()

	nm, ok := cam.(camera.NVRChannelManager)
	if !ok {
		writeErr(w, http.StatusNotImplemented, "thiết bị không hỗ trợ đọc trạng thái kênh NVR trực tiếp")
		return
	}
	info, err := nm.GetNVRChannelsLive(ctx)
	if err != nil {
		writeIVMSCameraErr(w, err)
		return
	}
	if info.Channels == nil {
		info.Channels = []camera.NVRChannelLiveInfo{}
	}
	writeJSON(w, http.StatusOK, struct {
		ID string `json:"id"`
		camera.NVRChannelsLiveInfo
	}{
		ID:                  id,
		NVRChannelsLiveInfo: info,
	})
}

type nvrDiscoverReq struct {
	ID             string `json:"id"`
	IPBegin        string `json:"ipBegin,omitempty"`
	IPEnd          string `json:"ipEnd,omitempty"`
	TimeoutSeconds int    `json:"timeoutSeconds,omitempty"`
}

func (s *Server) handleNVRChannelsDiscover(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req nvrDiscoverReq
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

	nm, ok := cam.(camera.NVRChannelManager)
	if !ok {
		writeErr(w, http.StatusNotImplemented, "thiết bị không hỗ trợ quét camera LAN từ NVR")
		return
	}
	devices, err := nm.DiscoverNVRCameras(ctx, req.IPBegin, req.IPEnd, req.TimeoutSeconds)
	if err != nil {
		writeIVMSCameraErr(w, err)
		return
	}
	if devices == nil {
		devices = []camera.NVRDiscoveredCamera{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id":      req.ID,
		"devices": devices,
	})
}

type nvrManageReq struct {
	ID             string `json:"id"`
	Action         string `json:"action"`
	Channel        int    `json:"channel"`
	Name           string `json:"name,omitempty"`
	IP             string `json:"ip,omitempty"`
	Port           int    `json:"port,omitempty"`
	HTTPPort       int    `json:"httpPort,omitempty"`
	RTSPPort       int    `json:"rtspPort,omitempty"`
	Protocol       string `json:"protocol,omitempty"`
	Vendor         string `json:"vendor,omitempty"`
	Username       string `json:"username,omitempty"`
	Password       string `json:"password,omitempty"`
	RemoteChannel  int    `json:"remoteChannel,omitempty"`
	Enable         *bool  `json:"enable,omitempty"`
	TimeoutSeconds int    `json:"timeoutSeconds,omitempty"`
}

func (s *Server) handleNVRChannelsManage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req nvrManageReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	action := strings.ToLower(strings.TrimSpace(req.Action))
	if action != "add" && action != "update" && action != "delete" {
		writeErr(w, http.StatusBadRequest, "action must be add, update, or delete")
		return
	}
	if req.Channel < 0 {
		writeErr(w, http.StatusBadRequest, "channel must be >= 0")
		return
	}
	cam, ctx, cancel, ok := s.openDeviceCamera(w, r, req.ID, req.TimeoutSeconds)
	if !ok {
		return
	}
	defer cancel()
	defer cam.Close()

	nm, ok := cam.(camera.NVRChannelManager)
	if !ok {
		writeErr(w, http.StatusNotImplemented, "thiết bị không hỗ trợ quản lý kênh NVR")
		return
	}
	err := nm.ManageNVRChannel(ctx, camera.NVRChannelManageRequest{
		Action:        action,
		Channel:       req.Channel,
		Name:          req.Name,
		IP:            req.IP,
		Port:          req.Port,
		HTTPPort:      req.HTTPPort,
		RTSPPort:      req.RTSPPort,
		Protocol:      req.Protocol,
		Vendor:        req.Vendor,
		Username:      req.Username,
		Password:      req.Password,
		RemoteChannel: req.RemoteChannel,
		Enable:        req.Enable,
	})
	if err != nil {
		writeIVMSCameraErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"action":  action,
		"channel": req.Channel,
	})
}

// --- 7. Device Audit Logs (GET /api/device-logs) ---

func parseSmartPSSTimeParam(raw string) (time.Time, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}, nil
	}
	for _, layout := range []string{
		time.RFC3339,
		"2006-01-02 15:04:05",
		"2006-01-02T15:04:05",
		"2006-01-02T15:04",
		"2006-01-02 15:04",
		"2006-01-02",
	} {
		if layout == time.RFC3339 {
			if t, err := time.Parse(layout, s); err == nil {
				return t, nil
			}
		} else {
			if t, err := time.ParseInLocation(layout, s, time.Local); err == nil {
				return t, nil
			}
		}
	}
	return time.Time{}, camera.ErrInvalidParam
}

func (s *Server) handleDeviceLogs(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	q := r.URL.Query()
	id := q.Get("id")
	start, err := parseSmartPSSTimeParam(q.Get("start"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid start time format")
		return
	}
	end, err := parseSmartPSSTimeParam(q.Get("end"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid end time format")
		return
	}
	limit := atoiDefault(q.Get("limit"), 100)
	if limit <= 0 {
		limit = 100
	}
	if limit > 5000 {
		limit = 5000
	}

	cam, ctx, cancel, ok := s.openDeviceCamera(w, r, id, atoiDefault(q.Get("timeoutSeconds"), 0))
	if !ok {
		return
	}
	defer cancel()
	defer cam.Close()

	lr, ok := cam.(camera.DeviceLogReader)
	if !ok {
		writeErr(w, http.StatusNotImplemented, "thiết bị không hỗ trợ tra cứu nhật ký hệ thống")
		return
	}
	logs, err := lr.QueryDeviceLogs(ctx, start, end, limit)
	if err != nil {
		writeIVMSCameraErr(w, err)
		return
	}
	if logs == nil {
		logs = []camera.DeviceLogItem{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id":    id,
		"total": len(logs),
		"logs":  logs,
	})
}

// --- 8. Users, Groups & Active Sessions (/api/users-sessions*) ---

func (s *Server) handleUsersSessions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	q := r.URL.Query()
	id := q.Get("id")
	cam, ctx, cancel, ok := s.openDeviceCamera(w, r, id, atoiDefault(q.Get("timeoutSeconds"), 0))
	if !ok {
		return
	}
	defer cancel()
	defer cam.Close()

	um, ok := cam.(camera.UsersSessionsManager)
	if !ok {
		writeErr(w, http.StatusNotImplemented, "thiết bị không hỗ trợ quản lý tài khoản và phiên đăng nhập")
		return
	}
	info, err := um.GetUsersAndSessions(ctx)
	if err != nil {
		writeIVMSCameraErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		ID string `json:"id"`
		camera.UsersSessionsInfo
	}{
		ID:                id,
		UsersSessionsInfo: info,
	})
}

type kickSessionReq struct {
	ID             string `json:"id"`
	SessionID      int64  `json:"sessionId"`
	TimeoutSeconds int    `json:"timeoutSeconds,omitempty"`
}

func (s *Server) handleUsersSessionsKick(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req kickSessionReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if req.SessionID <= 0 {
		writeErr(w, http.StatusBadRequest, "sessionId must be > 0")
		return
	}
	cam, ctx, cancel, ok := s.openDeviceCamera(w, r, req.ID, req.TimeoutSeconds)
	if !ok {
		return
	}
	defer cancel()
	defer cam.Close()

	um, ok := cam.(camera.UsersSessionsManager)
	if !ok {
		writeErr(w, http.StatusNotImplemented, "thiết bị không hỗ trợ ngắt phiên đăng nhập")
		return
	}
	if err := um.KickSession(ctx, req.SessionID); err != nil {
		writeIVMSCameraErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"sessionId": req.SessionID,
	})
}

type manageUserReq struct {
	ID             string   `json:"id"`
	Action         string   `json:"action"`
	Name           string   `json:"name"`
	Password       string   `json:"password,omitempty"`
	Group          string   `json:"group,omitempty"`
	Memo           string   `json:"memo,omitempty"`
	AuthorityList  []string `json:"authorityList,omitempty"`
	Sharable       bool     `json:"sharable,omitempty"`
	TimeoutSeconds int      `json:"timeoutSeconds,omitempty"`
}

func (s *Server) handleUsersSessionsUser(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req manageUserReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	action := strings.ToLower(strings.TrimSpace(req.Action))
	name := strings.TrimSpace(req.Name)
	if action != "create" && action != "delete" {
		writeErr(w, http.StatusBadRequest, "action must be create or delete")
		return
	}
	if name == "" {
		writeErr(w, http.StatusBadRequest, "name is required")
		return
	}
	if action == "create" && req.Password == "" {
		writeErr(w, http.StatusBadRequest, "password is required when creating a user")
		return
	}
	cam, ctx, cancel, ok := s.openDeviceCamera(w, r, req.ID, req.TimeoutSeconds)
	if !ok {
		return
	}
	defer cancel()
	defer cam.Close()

	um, ok := cam.(camera.UsersSessionsManager)
	if !ok {
		writeErr(w, http.StatusNotImplemented, "thiết bị không hỗ trợ quản lý tài khoản")
		return
	}
	err := um.ManageUser(ctx, camera.ManageUserRequest{
		Action:        action,
		Name:          name,
		Password:      req.Password,
		Group:         req.Group,
		Memo:          req.Memo,
		AuthorityList: req.AuthorityList,
		Sharable:      req.Sharable,
	})
	if err != nil {
		writeIVMSCameraErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":     true,
		"action": action,
		"name":   name,
	})
}

// --- 9. Config Backup & Safe Network-Preserving Restore ---

type configBackupReq struct {
	ID             string `json:"id"`
	TimeoutSeconds int    `json:"timeoutSeconds,omitempty"`
}

func (s *Server) handleConfigBackup(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req configBackupReq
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

	cb, ok := cam.(camera.ConfigBackupRestoreManager)
	if !ok {
		writeErr(w, http.StatusNotImplemented, "thiết bị không hỗ trợ sao lưu cấu hình")
		return
	}
	meta, err := cb.ExportConfigBackup(ctx)
	if err != nil {
		writeIVMSCameraErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		ID string `json:"id"`
		camera.ConfigBackupInfo
	}{
		ID:               req.ID,
		ConfigBackupInfo: meta,
	})
}

type configRestoreSafeReq struct {
	ID             string   `json:"id"`
	Confirm        string   `json:"confirm"`
	PreserveTables []string `json:"preserveTables,omitempty"`
	TimeoutSeconds int      `json:"timeoutSeconds,omitempty"`
}

func (s *Server) handleConfigRestoreSafe(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req configRestoreSafeReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if req.Confirm != restoreSafeConfirmToken {
		writeErr(w, http.StatusBadRequest, "confirm must equal RESTORE_EXCEPT_NETWORK")
		return
	}
	cam, ctx, cancel, ok := s.openDeviceCamera(w, r, req.ID, req.TimeoutSeconds)
	if !ok {
		return
	}
	defer cancel()
	defer cam.Close()

	cb, ok := cam.(camera.ConfigBackupRestoreManager)
	if !ok {
		writeErr(w, http.StatusNotImplemented, "thiết bị không hỗ trợ khôi phục cấu hình an toàn")
		return
	}
	preserved, err := cb.RestoreConfigSafe(ctx, req.PreserveTables)
	if err != nil {
		writeIVMSCameraErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":              true,
		"id":              req.ID,
		"preservedTables": preserved,
	})
}
